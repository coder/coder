package coderd

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/apikey"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/workspaceapps"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
)

// @Summary Get applications host
// @Description Returns the wildcard hostname that Coder uses for subdomain workspace apps, or an empty `host` when the deployment doesn't set one.
// @Description Deprecated. Use `GET /api/v2/regions` and read the `wildcard_hostname` of the primary workspace proxy instead.
// @ID get-applications-host
// @Security CoderSessionToken
// @Produce json
// @Tags Applications
// @Success 200 {object} codersdk.AppHostResponse
// @Router /api/v2/applications/host [get]
// @Deprecated use api/v2/regions and see the primary proxy.
func (api *API) appHost(rw http.ResponseWriter, r *http.Request) {
	httpapi.Write(r.Context(), rw, http.StatusOK, codersdk.AppHostResponse{
		Host: api.subdomainAppHost(),
	})
}

// subdomainAppHost returns the primary wildcard app host, with the access URL
// port when the wildcard has no port. The frontend frames apps on this host. It
// returns an empty string when no wildcard access URL is configured.
func (api *API) subdomainAppHost() string {
	return appurl.SubdomainAppHost(api.AppHostname, api.AccessURL)
}

// workspaceApplicationAuth is an endpoint on the main router that handles
// redirects from the subdomain handler.
//
// This endpoint is under /api so we don't return the friendly error page here.
// Any errors on this endpoint should be errors that are unlikely to happen
// in production unless the user messes with the URL.
//
// @Summary Sign in to workspace apps
// @Description Signs workspace apps in to your account with a new API key, then sends you on to `redirect_uri`.
// @Description For subdomain apps, it redirects to a sign-in host under the same wildcard app hostname, which sets the app session cookie and then redirects to `redirect_uri`. For path apps on a workspace proxy, it redirects to the proxy access URL with the path and query of `redirect_uri` and the encrypted API key added to the query.
// @Description The key can only connect to workspace apps, and it expires when your session does or after the default session duration, whichever comes first.
// @Description Redirects you to the login page when you aren't signed in.
// @ID sign-in-to-workspace-apps
// @Security CoderSessionToken
// @Tags Applications
// @Param redirect_uri query string false "URL to redirect to. The route returns `400` without it, and the URL must be the primary wildcard app hostname, a workspace proxy access URL, or a workspace proxy wildcard app hostname, and must not be a reserved hostname such as `coder-signin`."
// @Success 303
// @Router /api/v2/applications/auth-redirect [get]
func (api *API) workspaceApplicationAuth(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	apiKey := httpmw.APIKey(r)
	if !api.Authorize(r, policy.ActionCreate, apiKey) {
		httpapi.ResourceNotFound(rw)
		return
	}

	// Get the redirect URI from the query parameters and parse it.
	redirectURI := r.URL.Query().Get(workspaceapps.RedirectURIQueryParam)
	if redirectURI == "" {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Missing redirect_uri query parameter.",
		})
		return
	}
	u, err := url.Parse(redirectURI)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid redirect_uri query parameter.",
			Detail:  err.Error(),
		})
		return
	}

	target, err := api.validWorkspaceAppRedirect(ctx, u.Host, ValidWorkspaceAppHostnameOpts{
		// Allow all hosts except primary access URL since we don't need app
		// tokens on the primary dashboard URL.
		AllowPrimaryAccessURL: false,
		AllowPrimaryWildcard:  true,
		AllowProxyAccessURL:   true,
		AllowProxyWildcard:    true,
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to verify redirect_uri query parameter.",
			Detail:  err.Error(),
		})
		return
	}
	if target.scheme == "" {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid redirect_uri.",
			Detail:  "The redirect_uri query parameter must be the primary wildcard app hostname, a workspace proxy access URL or a workspace proxy wildcard app hostname.",
		})
		return
	}
	u.Scheme = target.scheme

	// Refuse a redirect to a reserved host, such as the sign-in host itself.
	if target.pattern != nil {
		label, _ := appurl.ExecuteHostnamePattern(target.pattern, strings.ToLower(u.Host))
		if appurl.IsReservedHostnameLabel(label) {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Invalid redirect_uri.",
				Detail:  "The redirect_uri query parameter must be a workspace app URL.",
			})
			return
		}
	}

	key, err := api.createAppConnectKey(ctx, apiKey)
	if errors.Is(err, apikey.ErrExceedsCaller) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to create API key.",
			Detail:  err.Error(),
		})
		return
	}

	var (
		payload  jwtutils.Claims
		location url.URL
	)
	if target.pattern != nil {
		// Subdomain apps sign in on their wildcard's sign-in host, so the key
		// never reaches a host that serves app content. The sign-in host
		// takes its port from the configuration, so the redirect URI cannot
		// choose where the key is sent.
		signInHost := appurl.SignInHost(target.host)
		signIn := workspaceapps.AppSignInPayload{
			Host:        signInHost,
			RedirectURI: u.String(),
			APIKey:      key,
		}
		signIn.Fill(api.Clock.Now())
		payload = signIn
		location = url.URL{Scheme: u.Scheme, Host: signInHost, Path: "/"}
	} else {
		// Path apps use a host-only cookie, so the proxy access URL redeems
		// the key itself. Only the path and query come from the redirect URI.
		location = url.URL{
			Scheme:   u.Scheme,
			Host:     target.host,
			Path:     u.Path,
			RawPath:  u.RawPath,
			RawQuery: u.RawQuery,
		}
		pathPayload := workspaceapps.EncryptedAPIKeyPayload{
			Host:   location.Host,
			APIKey: key,
		}
		pathPayload.Fill(api.Clock.Now())
		payload = pathPayload
	}
	encryptedAPIKey, err := jwtutils.Encrypt(ctx, api.AppEncryptionKeyCache, payload)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to encrypt API key.",
			Detail:  err.Error(),
		})
		return
	}

	q := location.Query()
	q.Set(appurl.SubdomainProxyAPIKeyParam, encryptedAPIKey)
	location.RawQuery = q.Encode()
	http.Redirect(rw, r, location.String(), http.StatusSeeOther)
}

// createAppConnectKey creates an application_connect-scoped API key for the
// user of apiKey that expires with apiKey, but no later than the default
// session duration from now.
func (api *API) createAppConnectKey(ctx context.Context, apiKey database.APIKey) (string, error) {
	exp := apiKey.ExpiresAt
	lifetimeSeconds := apiKey.LifetimeSeconds
	if exp.IsZero() || time.Until(exp) > api.DeploymentValues.Sessions.DefaultDuration.Value() {
		exp = dbtime.Now().Add(api.DeploymentValues.Sessions.DefaultDuration.Value())
		lifetimeSeconds = int64(api.DeploymentValues.Sessions.DefaultDuration.Value().Seconds())
	}
	cookie, _, err := api.createAPIKey(ctx, apiKey, apikey.CreateParams{
		UserID:          apiKey.UserID,
		LoginType:       database.LoginTypePassword,
		DefaultLifetime: api.DeploymentValues.Sessions.DefaultDuration.Value(),
		ExpiresAt:       exp,
		LifetimeSeconds: lifetimeSeconds,
		Scopes:          database.APIKeyScopes{database.ApiKeyScopeCoderApplicationConnect},
	})
	if err != nil {
		return "", err
	}
	return cookie.Value, nil
}

type ValidWorkspaceAppHostnameOpts struct {
	AllowPrimaryAccessURL bool
	AllowPrimaryWildcard  bool
	AllowProxyAccessURL   bool
	AllowProxyWildcard    bool
}

// ValidWorkspaceAppHostname checks if the given host is a valid workspace app
// hostname based on the provided options. It returns a scheme to force on
// success. If the hostname is not valid or doesn't match, an empty string is
// returned. Any error returned is a 500 error.
//
// For hosts that match a wildcard app hostname, the scheme is forced to be the
// corresponding access URL scheme.
func (api *API) ValidWorkspaceAppHostname(ctx context.Context, host string, opts ValidWorkspaceAppHostnameOpts) (string, error) {
	target, err := api.validWorkspaceAppRedirect(ctx, host, opts)
	return target.scheme, err
}

// workspaceAppRedirect is the configured host that a redirect URI's host
// matched.
type workspaceAppRedirect struct {
	// scheme is the scheme to force on the redirect URI. It is empty if no
	// configured host matched.
	scheme string
	// host is the access URL host or the wildcard app hostname, such as
	// "*.apps.example.com:8443", that matched, with the port its apps are
	// served on.
	host string
	// pattern is the compiled wildcard app hostname, or nil if an access URL
	// matched.
	pattern *regexp.Regexp
}

// validWorkspaceAppRedirect is ValidWorkspaceAppHostname that also returns
// the configured host that host matched.
func (api *API) validWorkspaceAppRedirect(ctx context.Context, host string, opts ValidWorkspaceAppHostnameOpts) (workspaceAppRedirect, error) {
	if opts.AllowPrimaryAccessURL && (host == api.AccessURL.Hostname() || host == api.AccessURL.Host) {
		// Force the redirect URI to have the same scheme as the access URL for
		// security purposes.
		return workspaceAppRedirect{scheme: api.AccessURL.Scheme, host: api.AccessURL.Host}, nil
	}

	// The wildcard patterns are lowercase. A redirect URI keeps the case of
	// the wildcard it was built from, which can be mixed.
	host = strings.ToLower(host)

	// A proxy access URL can also match the primary wildcard, such as
	// proxy.apps.example.com under *.apps.example.com, and wins because it
	// reaches the proxy. Between wildcards, the more specific one wins, and
	// the primary wins a tie.
	var proxy workspaceAppRedirect
	if opts.AllowProxyAccessURL || opts.AllowProxyWildcard {
		var err error
		proxy, err = api.matchWorkspaceProxyHost(ctx, host, opts)
		if err != nil || (proxy.scheme != "" && proxy.pattern == nil) {
			return proxy, err
		}
	}

	if opts.AllowPrimaryWildcard && api.AppHostnameRegex != nil {
		_, ok := appurl.ExecuteHostnamePattern(api.AppHostnameRegex, host)
		if ok && (proxy.pattern == nil || len(api.AppHostnameRegex.String()) >= len(proxy.pattern.String())) {
			// Force the redirect URI to have the same scheme as the access URL
			// for security purposes. Apps are served on the access URL's port
			// unless the wildcard has its own.
			return workspaceAppRedirect{
				scheme:  api.AccessURL.Scheme,
				host:    appurl.SubdomainAppHost(api.AppHostname, api.AccessURL),
				pattern: api.AppHostnameRegex,
			}, nil
		}
	}

	return proxy, nil
}

// matchWorkspaceProxyHost returns the workspace proxy access URL or wildcard
// app hostname that host, in lowercase, matches. An access URL match wins over any wildcard,
// and a longer wildcard over a shorter one. The scheme is empty if no proxy
// matches.
func (api *API) matchWorkspaceProxyHost(ctx context.Context, host string, opts ValidWorkspaceAppHostnameOpts) (workspaceAppRedirect, error) {
	// Proxies are few, and matching them here, with the same patterns the
	// proxies route with, handles ports and case that a SQL match does not.
	//nolint:gocritic // system query
	proxies, err := api.Database.GetWorkspaceProxies(dbauthz.AsSystemRestricted(ctx))
	if err != nil {
		return workspaceAppRedirect{}, xerrors.Errorf("get workspace proxies: %w", err)
	}

	var best workspaceAppRedirect
	for _, proxy := range proxies {
		// A proxy that has not registered yet has no access URL.
		proxyURL, err := url.Parse(proxy.Url)
		if err != nil || proxyURL.Host == "" {
			continue
		}
		// Force the redirect URI to use the same scheme as the proxy access
		// URL for security purposes.
		if opts.AllowProxyAccessURL && appurl.HostnamesMatch(proxyURL.Host, host) {
			return workspaceAppRedirect{scheme: proxyURL.Scheme, host: proxyURL.Host}, nil
		}
		if !opts.AllowProxyWildcard || proxy.WildcardHostname == "" {
			continue
		}
		// Registration already compiled the pattern, so this does not fail.
		pattern, err := appurl.CompileHostnamePattern(proxy.WildcardHostname)
		if err != nil {
			continue
		}
		if _, ok := appurl.ExecuteHostnamePattern(pattern, host); !ok {
			continue
		}
		// Both *.example.com and *-eu.example.com match app-eu.example.com.
		// The longer pattern is the more specific one.
		if best.pattern == nil || len(pattern.String()) > len(best.pattern.String()) {
			best = workspaceAppRedirect{scheme: proxyURL.Scheme, host: proxy.WildcardHostname, pattern: pattern}
		}
	}
	return best, nil
}
