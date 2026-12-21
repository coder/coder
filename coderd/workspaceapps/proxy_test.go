package workspaceapps_test

// App tests can be found in the apptest package.

import (
	"context"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/coderd/workspaceapps"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type fakeSignedTokenProvider struct {
	token            *workspaceapps.SignedToken
	fromRequestCalls int
	issueCalls       int
}

func (s *fakeSignedTokenProvider) FromRequest(_ *http.Request) (*workspaceapps.SignedToken, bool) {
	s.fromRequestCalls++
	return s.token, s.token != nil
}

func (s *fakeSignedTokenProvider) Issue(_ context.Context, _ http.ResponseWriter, _ *http.Request, _ workspaceapps.IssueTokenRequest) (*workspaceapps.SignedToken, string, bool) {
	s.issueCalls++
	return nil, "", false
}

func TestHandleSubdomain(t *testing.T) {
	t.Parallel()

	t.Run("IgnoresUntrustedForwardedHost", func(t *testing.T) {
		t.Parallel()

		hostnamePattern := "*--apps.test.coder.com"
		hostnameRegex, err := appurl.CompileHostnamePattern(hostnamePattern)
		require.NoError(t, err)

		dashboardURL, err := url.Parse("https://dashboard.test.coder.com")
		require.NoError(t, err)

		provider := &fakeSignedTokenProvider{}
		srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
			Logger:        testutil.Logger(t),
			DashboardURL:  dashboardURL,
			AccessURL:     dashboardURL,
			Hostname:      hostnamePattern,
			HostnameRegex: hostnameRegex,
			RealIPConfig: &httpmw.RealIPConfig{
				TrustedOrigins: []*net.IPNet{{
					IP:   net.ParseIP("10.0.0.1"),
					Mask: net.CIDRMask(32, 32),
				}},
			},
			SignedTokenProvider: provider,
		})

		forgedHost := appurl.ApplicationURL{
			AppSlugOrPort: "app",
			WorkspaceName: "workspace",
			Username:      "victim",
		}.String() + "--apps.test.coder.com"

		nextCalled := false
		next := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			nextCalled = true
		})

		// Given: a request with a forged X-Forwarded-Host set to a valid
		// app hostname, and an immediate peer outside the trusted proxy
		// config.
		req := httptest.NewRequest(http.MethodGet, "https://dashboard.test.coder.com/", nil)
		req.Header.Set(httpapi.XForwardedHostHeader, forgedHost)
		req.RemoteAddr = "17.18.19.20:1234"

		// When: HandleSubdomain runs.
		srv.HandleSubdomain()(next).ServeHTTP(httptest.NewRecorder(), req)

		// Then: it ignores untrusted X-Forwarded-Host, so the received
		// dashboard host is used, the request falls through to the next
		// handler, and the signed app token provider is never called.
		require.True(t, nextCalled)
		require.Zero(t, provider.fromRequestCalls)
		require.Zero(t, provider.issueCalls)
	})

	// An app host never redeems a smuggled API key: it redirects to strip the
	// key without setting a cookie. A path that smuggles a separate host (e.g.
	// "//evil.com") must redirect back to the current origin, not off-site. The
	// full path-sanitization matrix lives in Test_originLocalURL.
	t.Run("APIKeySmugglingStaysOnOrigin", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)

		hostnamePattern := "*--apps.test.coder.com"
		hostnameRegex, err := appurl.CompileHostnamePattern(hostnamePattern)
		require.NoError(t, err)

		dashboardURL, err := url.Parse("https://dashboard.test.coder.com")
		require.NoError(t, err)

		// StaticKey lets us mint a smuggled key the handler can decrypt.
		// A256GCMKW needs a 32-byte key.
		keycache := jwtutils.StaticKey{ID: "test", Key: generateSecret(t, 32)}
		payload := workspaceapps.EncryptedAPIKeyPayload{APIKey: "fake-api-key"}
		payload.Fill(time.Now())
		encryptedAPIKey, err := jwtutils.Encrypt(ctx, keycache, payload)
		require.NoError(t, err)

		srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
			Logger:        testutil.Logger(t),
			DashboardURL:  dashboardURL,
			AccessURL:     dashboardURL,
			Hostname:      hostnamePattern,
			HostnameRegex: hostnameRegex,
			RealIPConfig: &httpmw.RealIPConfig{
				TrustedOrigins: []*net.IPNet{{
					IP:   net.ParseIP("10.0.0.1"),
					Mask: net.CIDRMask(32, 32),
				}},
			},
			SignedTokenProvider:      &fakeSignedTokenProvider{},
			APIKeyEncryptionKeycache: keycache,
		})

		host := appurl.ApplicationURL{
			AppSlugOrPort: "app",
			WorkspaceName: "workspace",
			Username:      "user",
		}.String() + "--apps.test.coder.com"

		// Set r.URL.Path directly: the slash-collapsing middleware writes to chi's
		// RoutePath, not r.URL.Path, so the raw "//evil.com" survives to the handler.
		// "x=1" rides along to confirm unrelated params are preserved.
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/", nil)
		req.Host = host
		req.RemoteAddr = "10.0.0.1:1234"
		req.URL.Path = "//evil.com/phish"
		req.URL.RawQuery = url.Values{
			workspaceapps.SubdomainProxyAPIKeyParam: {encryptedAPIKey},
			"x":                                     {"1"},
		}.Encode()

		rec := httptest.NewRecorder()
		nextCalled := false
		next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			nextCalled = true
		})

		srv.HandleSubdomain()(next).ServeHTTP(rec, req)

		res := rec.Result()
		defer res.Body.Close()

		require.Equal(t, http.StatusSeeOther, res.StatusCode)
		require.False(t, nextCalled)
		require.Empty(t, res.Cookies())

		loc := res.Header.Get("Location")
		require.NotEmpty(t, loc)
		require.False(t, strings.HasPrefix(loc, "//"), "redirect %q must stay same-origin", loc)

		parsed, err := url.Parse(loc)
		require.NoError(t, err)
		require.Empty(t, parsed.Scheme, "redirect %q must not carry a scheme", loc)
		require.Empty(t, parsed.Host, "redirect %q must not carry a host", loc)

		// The smuggled key is stripped and unrelated query params survive.
		require.Empty(t, parsed.Query().Get(workspaceapps.SubdomainProxyAPIKeyParam))
		require.Equal(t, "1", parsed.Query().Get("x"))
	})

	// A browser that kept a host-only app cookie from before the wildcard
	// cookie had a Domain sends both, the stale one first.
	t.Run("ExpiresHostOnlyAppCookie", func(t *testing.T) {
		t.Parallel()

		hostnamePattern := "*--apps.test.coder.com:8443"
		hostnameRegex, err := appurl.CompileHostnamePattern(hostnamePattern)
		require.NoError(t, err)
		dashboardURL, err := url.Parse("https://dashboard.test.coder.com")
		require.NoError(t, err)

		srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
			Logger:              testutil.Logger(t),
			DashboardURL:        dashboardURL,
			AccessURL:           dashboardURL,
			Hostname:            hostnamePattern,
			HostnameRegex:       hostnameRegex,
			RealIPConfig:        &httpmw.RealIPConfig{},
			SignedTokenProvider: &fakeSignedTokenProvider{},
		})
		host := appurl.ApplicationURL{
			AppSlugOrPort: "app",
			WorkspaceName: "workspace",
			Username:      "user",
		}.String() + "--apps.test.coder.com:8443"
		cookieName := workspaceapps.SubdomainAppSessionTokenCookie(hostnamePattern)

		expired := func(values ...string) bool {
			req := httptest.NewRequest(http.MethodGet, "https://"+host+"/", nil)
			for _, value := range values {
				req.AddCookie(&http.Cookie{Name: cookieName, Value: value})
			}
			rec := httptest.NewRecorder()
			srv.HandleSubdomain()(http.NotFoundHandler()).ServeHTTP(rec, req)
			res := rec.Result()
			defer res.Body.Close()
			for _, cookie := range res.Cookies() {
				if cookie.Name == cookieName && cookie.MaxAge < 0 {
					require.Empty(t, cookie.Domain)
					return true
				}
			}
			return false
		}
		require.True(t, expired("stale-key", "fresh-key"))
		require.False(t, expired("fresh-key"))
	})
}

// Anyone can add the sign-in parameter to an app URL, and any user can get a
// current path app key. An app host logs at Warn only for a key in the shape
// an older coderd mints, with no host, so clients cannot fill the log.
func TestHandleSubdomainStrippedKeyLogLevel(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	const hostnamePattern = "*--apps.test.coder.com"
	hostnameRegex, err := appurl.CompileHostnamePattern(hostnamePattern)
	require.NoError(t, err)
	dashboardURL, err := url.Parse("https://dashboard.test.coder.com")
	require.NoError(t, err)
	keycache := jwtutils.StaticKey{ID: "test", Key: generateSecret(t, 32)}
	encrypt := func(payload workspaceapps.EncryptedAPIKeyPayload) string {
		payload.Fill(time.Now())
		encrypted, err := jwtutils.Encrypt(ctx, keycache, payload)
		require.NoError(t, err)
		return encrypted
	}
	host := appurl.ApplicationURL{
		AppSlugOrPort: "app",
		WorkspaceName: "workspace",
		Username:      "user",
	}.String() + "--apps.test.coder.com"

	for _, tc := range []struct {
		name  string
		value string
		warns int
	}{
		{name: "Garbage", value: "garbage", warns: 0},
		{name: "MintedWithoutHost", value: encrypt(workspaceapps.EncryptedAPIKeyPayload{APIKey: "fake-api-key"}), warns: 1},
		{name: "MintedWithHost", value: encrypt(workspaceapps.EncryptedAPIKeyPayload{Host: "proxy.test.coder.com", APIKey: "fake-api-key"}), warns: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := testutil.NewFakeSink(t)
			srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
				Logger:                   sink.Logger(),
				DashboardURL:             dashboardURL,
				AccessURL:                dashboardURL,
				Hostname:                 hostnamePattern,
				HostnameRegex:            hostnameRegex,
				RealIPConfig:             &httpmw.RealIPConfig{},
				SignedTokenProvider:      &fakeSignedTokenProvider{},
				APIKeyEncryptionKeycache: keycache,
			})
			req := httptest.NewRequest(http.MethodGet, "https://"+host+"/", nil)
			req.URL.RawQuery = url.Values{workspaceapps.SubdomainProxyAPIKeyParam: {tc.value}}.Encode()
			rec := httptest.NewRecorder()
			srv.HandleSubdomain()(http.NotFoundHandler()).ServeHTTP(rec, req)

			require.Equal(t, http.StatusSeeOther, rec.Code)
			warns := sink.Entries(func(e slog.SinkEntry) bool { return e.Level == slog.LevelWarn })
			require.Len(t, warns, tc.warns)
		})
	}
}

// A workspace proxy redeems a path app's key in place. It refuses a key from
// an older coderd (no host or ID), a key for another host, a request that is
// not a navigation, and a replay, and sets no cookie. A refusal that a reload
// can get past reloads without the key, and one that would repeat goes to
// the dashboard. Only a key from an older coderd is logged at Warn.
func TestPathAppSignIn(t *testing.T) {
	t.Parallel()

	const (
		proxyHost  = "proxy.test.coder.com"
		connectKey = "fake-connect-key"
		appPath    = "/@user/workspace/apps/app/"
	)
	dashboardURL, err := url.Parse("https://dashboard.test.coder.com")
	require.NoError(t, err)
	accessURL, err := url.Parse("https://" + proxyHost)
	require.NoError(t, err)
	keycache := jwtutils.StaticKey{ID: "test", Key: generateSecret(t, 32)}

	newServer := func(t *testing.T) (chi.Router, *testutil.FakeSink) {
		sink := testutil.NewFakeSink(t)
		srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
			Logger:                   sink.Logger(),
			DashboardURL:             dashboardURL,
			AccessURL:                accessURL,
			RealIPConfig:             &httpmw.RealIPConfig{},
			SignedTokenProvider:      &fakeSignedTokenProvider{},
			APIKeyEncryptionKeycache: keycache,
		})
		router := chi.NewRouter()
		srv.Attach(router)
		return router, sink
	}
	mint := func(t *testing.T, host string, clearID bool) string {
		payload := workspaceapps.EncryptedAPIKeyPayload{Host: host, APIKey: connectKey}
		payload.Fill(time.Now())
		if clearID {
			payload.ID = ""
		}
		encrypted, err := jwtutils.Encrypt(testutil.Context(t, testutil.WaitShort), keycache, payload)
		require.NoError(t, err)
		return encrypted
	}
	redeem := func(router chi.Router, host, encrypted string, header http.Header) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "https://"+host+appPath, nil)
		req.URL.RawQuery = url.Values{workspaceapps.SubdomainProxyAPIKeyParam: {encrypted}}.Encode()
		maps.Copy(req.Header, header)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	cookiesOf := func(rec *httptest.ResponseRecorder) []*http.Cookie {
		return (&http.Response{Header: rec.Header()}).Cookies()
	}
	requireSignedIn := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		require.Equal(t, http.StatusSeeOther, rec.Code)
		cookies := cookiesOf(rec)
		require.Len(t, cookies, 1)
		require.Equal(t, codersdk.PathAppSessionTokenCookie, cookies[0].Name)
		require.Equal(t, connectKey, cookies[0].Value)
	}
	requireRefused := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		require.Equal(t, http.StatusSeeOther, rec.Code)
		require.Empty(t, cookiesOf(rec))
		loc, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		require.Equal(t, appPath, loc.Path)
		require.False(t, loc.Query().Has(workspaceapps.SubdomainProxyAPIKeyParam))
	}
	requireSentToDashboard := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		require.Equal(t, http.StatusSeeOther, rec.Code)
		require.Empty(t, cookiesOf(rec))
		require.Equal(t, dashboardURL.String(), rec.Header().Get("Location"))
	}
	warnings := func(sink *testutil.FakeSink) []string {
		var messages []string
		for _, e := range sink.Entries(func(e slog.SinkEntry) bool { return e.Level == slog.LevelWarn }) {
			messages = append(messages, e.Message)
		}
		return messages
	}

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		router, sink := newServer(t)
		requireSignedIn(t, redeem(router, proxyHost, mint(t, proxyHost, false), nil))
		require.Empty(t, warnings(sink))
	})

	for _, tc := range []struct {
		name    string
		host    string
		clearID bool
	}{
		{name: "NoHost", host: ""},
		{name: "NoID", host: proxyHost, clearID: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			router, sink := newServer(t)
			requireSentToDashboard(t, redeem(router, proxyHost, mint(t, tc.host, tc.clearID), nil))
			require.Len(t, warnings(sink), 1)
			require.Contains(t, warnings(sink)[0], "upgrade coderd before workspace proxies")
		})
	}

	t.Run("WrongHost", func(t *testing.T) {
		t.Parallel()
		router, sink := newServer(t)
		requireSentToDashboard(t, redeem(router, "other.test.coder.com", mint(t, proxyHost, false), nil))
		require.Empty(t, warnings(sink))
	})

	t.Run("NotNavigation", func(t *testing.T) {
		t.Parallel()
		router, _ := newServer(t)
		encrypted := mint(t, proxyHost, false)
		requireRefused(t, redeem(router, proxyHost, encrypted, http.Header{"Sec-Fetch-Mode": {"cors"}}))
		// The refused request did not use up the key.
		requireSignedIn(t, redeem(router, proxyHost, encrypted, http.Header{"Sec-Fetch-Mode": {"navigate"}}))
	})

	t.Run("Replay", func(t *testing.T) {
		t.Parallel()
		router, _ := newServer(t)
		encrypted := mint(t, proxyHost, false)
		requireSignedIn(t, redeem(router, proxyHost, encrypted, nil))
		requireRefused(t, redeem(router, proxyHost, encrypted, nil))
	})
}

// A service worker stays installed in each visitor's browser and handles
// their later requests to its host, so a visitor admitted only by an app's
// sharing level is refused one, including from a cached token. Tokens without
// a sharing level, such as those from an older coderd, are refused too.
func TestHandleSubdomainServiceWorker(t *testing.T) {
	t.Parallel()

	const hostnamePattern = "*--apps.test.coder.com"
	hostnameRegex, err := appurl.CompileHostnamePattern(hostnamePattern)
	require.NoError(t, err)
	dashboardURL, err := url.Parse("https://dashboard.test.coder.com")
	require.NoError(t, err)

	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Service-Worker-Allowed", "/")
		_, _ = rw.Write([]byte("app ok"))
	}))
	t.Cleanup(upstream.Close)
	upstreamURL, err := url.Parse(upstream.URL)
	require.NoError(t, err)

	appHost := appurl.ApplicationURL{
		AppSlugOrPort: "app",
		WorkspaceName: "workspace",
		Username:      "user",
	}.String() + "--apps.test.coder.com"

	for _, tc := range []struct {
		name       string
		level      codersdk.WorkspaceAppSharingLevel
		header     string
		value      string
		wantStatus int
	}{
		{name: "OwnerAllowed", level: codersdk.WorkspaceAppSharingLevelOwner, header: "Service-Worker", value: "script", wantStatus: http.StatusOK},
		{name: "AuthenticatedRefused", level: codersdk.WorkspaceAppSharingLevelAuthenticated, header: "Service-Worker", value: "script", wantStatus: http.StatusForbidden},
		{name: "OrganizationRefused", level: codersdk.WorkspaceAppSharingLevelOrganization, header: "Service-Worker", value: "script", wantStatus: http.StatusForbidden},
		{name: "PublicRefused", level: codersdk.WorkspaceAppSharingLevelPublic, header: "Service-Worker", value: "script", wantStatus: http.StatusForbidden},
		{name: "FetchDestRefused", level: codersdk.WorkspaceAppSharingLevelPublic, header: "Sec-Fetch-Dest", value: "serviceworker", wantStatus: http.StatusForbidden},
		{name: "NoLevelRefused", header: "Service-Worker", value: "script", wantStatus: http.StatusForbidden},
		{name: "SharedPageAllowed", level: codersdk.WorkspaceAppSharingLevelPublic, header: "Sec-Fetch-Dest", value: "document", wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// The provider returns the token as if it came from the
			// request's cookie, so nothing is issued.
			provider := &fakeSignedTokenProvider{token: &workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodSubdomain,
					BasePath:          "/",
					UsernameOrID:      "user",
					WorkspaceNameOrID: "workspace",
					AppSlugOrPort:     "app",
				},
				AppURL:        "http://127.0.0.1",
				AdmittedLevel: tc.level,
			}}
			srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
				Logger:              testutil.Logger(t),
				DashboardURL:        dashboardURL,
				AccessURL:           dashboardURL,
				Hostname:            hostnamePattern,
				HostnameRegex:       hostnameRegex,
				RealIPConfig:        &httpmw.RealIPConfig{},
				SignedTokenProvider: provider,
				AgentProvider:       &fakeAgentProvider{upstream: upstreamURL},
			})

			req := httptest.NewRequest(http.MethodGet, "https://"+appHost+"/sw.js", nil)
			req.Header.Set(tc.header, tc.value)
			rec := httptest.NewRecorder()
			httpmw.ExtractRealIP(srv.RealIPConfig)(srv.HandleSubdomain()(http.NotFoundHandler())).ServeHTTP(rec, req)
			res := rec.Result()
			defer res.Body.Close()

			body, _ := io.ReadAll(res.Body)
			require.Equal(t, tc.wantStatus, res.StatusCode, string(body))
			require.Zero(t, provider.issueCalls)
			if tc.wantStatus == http.StatusOK {
				// A subdomain app may widen a service worker's scope: it
				// cannot leave the app's own origin.
				require.Equal(t, "/", res.Header.Get("Service-Worker-Allowed"))
				// No response can be taken from the HTTP cache as a worker
				// script for another visitor.
				require.Contains(t, res.Header.Values("Vary"), "Service-Worker")
			}
		})
	}
}

// The sign-in host trades a sign-in payload for the app session cookie on
// the whole wildcard and sends the browser to the app. It refuses payloads
// for other hosts, replays, non-navigation requests and other payload types.
func TestAppSignInHost(t *testing.T) {
	t.Parallel()

	const (
		hostnamePattern = "*--apps.test.coder.com"
		signInHost      = "coder-signin--apps.test.coder.com"
		connectKey      = "fake-connect-key"
	)
	hostnameRegex, err := appurl.CompileHostnamePattern(hostnamePattern)
	require.NoError(t, err)
	dashboardURL, err := url.Parse("https://dashboard.test.coder.com")
	require.NoError(t, err)
	appURL := "https://" + appurl.ApplicationURL{
		AppSlugOrPort: "app",
		WorkspaceName: "workspace",
		Username:      "user",
	}.String() + "--apps.test.coder.com/some/path?x=1"
	cookieName := workspaceapps.SubdomainAppSessionTokenCookie(hostnamePattern)

	keycache := jwtutils.StaticKey{ID: "test", Key: generateSecret(t, 32)}
	newServerFor := func(t *testing.T, pattern string, regex *regexp.Regexp) *workspaceapps.Server {
		return workspaceapps.NewServer(workspaceapps.ServerOptions{
			Logger:                   testutil.Logger(t),
			DashboardURL:             dashboardURL,
			AccessURL:                dashboardURL,
			Hostname:                 pattern,
			HostnameRegex:            regex,
			RealIPConfig:             &httpmw.RealIPConfig{},
			SignedTokenProvider:      &fakeSignedTokenProvider{},
			APIKeyEncryptionKeycache: keycache,
		})
	}
	newServer := func(t *testing.T) *workspaceapps.Server {
		return newServerFor(t, hostnamePattern, hostnameRegex)
	}
	mint := func(t *testing.T, host, redirectURI string) string {
		payload := workspaceapps.AppSignInPayload{Host: host, RedirectURI: redirectURI, APIKey: connectKey}
		payload.Fill(time.Now())
		encrypted, err := jwtutils.Encrypt(testutil.Context(t, testutil.WaitShort), keycache, payload)
		require.NoError(t, err)
		return encrypted
	}
	signIn := func(srv *workspaceapps.Server, method, host, encrypted string, header http.Header) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://"+host+"/", nil)
		req.URL.RawQuery = url.Values{workspaceapps.SubdomainProxyAPIKeyParam: {encrypted}}.Encode()
		maps.Copy(req.Header, header)
		rec := httptest.NewRecorder()
		srv.HandleSubdomain()(http.NotFoundHandler()).ServeHTTP(rec, req)
		return rec
	}
	cookiesOf := func(rec *httptest.ResponseRecorder) []*http.Cookie {
		return (&http.Response{Header: rec.Header()}).Cookies()
	}
	requireSignedIn := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		require.Equal(t, http.StatusSeeOther, rec.Code)
		require.Equal(t, appURL, rec.Header().Get("Location"))
		require.Equal(t, "no-referrer", rec.Header().Get("Referrer-Policy"))
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.Empty(t, rec.Header().Get("X-Frame-Options"), "sign-in responses must stay frameable")
		cookies := cookiesOf(rec)
		require.Len(t, cookies, 1)
		require.Equal(t, cookieName, cookies[0].Name)
		require.Equal(t, connectKey, cookies[0].Value)
		require.Equal(t, "test.coder.com", cookies[0].Domain)
		require.True(t, cookies[0].HttpOnly)
	}
	requireRefused := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Empty(t, cookiesOf(rec))
		require.Empty(t, rec.Header().Get("Location"))
	}

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		// The key parameter in the redirect URI is dropped.
		encrypted := mint(t, signInHost, appURL+"&"+workspaceapps.SubdomainProxyAPIKeyParam+"=x")
		requireSignedIn(t, signIn(srv, http.MethodGet, signInHost, encrypted, http.Header{
			"Sec-Fetch-Mode": {"navigate"},
			"Sec-Fetch-Dest": {"document"},
		}))
	})

	t.Run("FrameNavigation", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		requireSignedIn(t, signIn(srv, http.MethodGet, signInHost, mint(t, signInHost, appURL), http.Header{
			"Sec-Fetch-Mode": {"navigate"},
			"Sec-Fetch-Dest": {"iframe"},
		}))
	})

	t.Run("NoFetchMetadata", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		requireSignedIn(t, signIn(srv, http.MethodGet, signInHost, mint(t, signInHost, appURL), nil))
	})

	t.Run("HostCaseAndPortIgnored", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		requireSignedIn(t, signIn(srv, http.MethodGet, "CODER-SIGNIN--apps.test.coder.com:8443", mint(t, signInHost, appURL), nil))
	})

	// Cookies are not isolated by port, so a wildcard with a port still sets
	// the cookie on the whole wildcard, where the app hosts can read it.
	t.Run("WildcardPort", func(t *testing.T) {
		t.Parallel()
		const portPattern = hostnamePattern + ":8443"
		portRegex, err := appurl.CompileHostnamePattern(portPattern)
		require.NoError(t, err)
		srv := newServerFor(t, portPattern, portRegex)
		rec := signIn(srv, http.MethodGet, signInHost+":8443", mint(t, signInHost+":8443", appURL), nil)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		cookies := cookiesOf(rec)
		require.Len(t, cookies, 1)
		require.Equal(t, workspaceapps.SubdomainAppSessionTokenCookie(portPattern), cookies[0].Name)
		require.Equal(t, "test.coder.com", cookies[0].Domain)
	})

	// A proxy builds the redirect URI from its configured wildcard, which
	// can be mixed case, while the pattern matches lowercase hosts.
	t.Run("MixedCaseWildcard", func(t *testing.T) {
		t.Parallel()
		const mixedPattern = "*--Apps.test.coder.com"
		mixedRegex, err := appurl.CompileHostnamePattern(mixedPattern)
		require.NoError(t, err)
		redirectURL, err := workspaceapps.IssueTokenRequest{
			AppRequest: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodSubdomain,
				BasePath:          "/",
				UsernameOrID:      "user",
				WorkspaceNameOrID: "workspace",
				AppSlugOrPort:     "app",
			},
			PathAppBaseURL: dashboardURL.String(),
			AppHostname:    mixedPattern,
		}.AppBaseURL()
		require.NoError(t, err)
		require.Contains(t, redirectURL.Host, "--Apps.")

		srv := newServerFor(t, mixedPattern, mixedRegex)
		rec := signIn(srv, http.MethodGet, signInHost, mint(t, signInHost, redirectURL.String()), nil)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		require.Equal(t, redirectURL.String(), rec.Header().Get("Location"))
		require.Len(t, cookiesOf(rec), 1)
	})

	t.Run("Replay", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		encrypted := mint(t, signInHost, appURL)
		requireSignedIn(t, signIn(srv, http.MethodGet, signInHost, encrypted, nil))
		requireRefused(t, signIn(srv, http.MethodGet, signInHost, encrypted, nil))
	})

	t.Run("NotNavigation", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		encrypted := mint(t, signInHost, appURL)
		requireRefused(t, signIn(srv, http.MethodGet, signInHost, encrypted, http.Header{
			"Sec-Fetch-Mode": {"cors"},
			"Sec-Fetch-Dest": {"empty"},
		}))
		// The refused request did not use up the payload.
		requireSignedIn(t, signIn(srv, http.MethodGet, signInHost, encrypted, nil))
	})

	t.Run("NotGet", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		requireRefused(t, signIn(srv, http.MethodPost, signInHost, mint(t, signInHost, appURL), nil))
	})

	t.Run("WrongHost", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		requireRefused(t, signIn(srv, http.MethodGet, signInHost, mint(t, "coder-signin.proxy.test.coder.com", appURL), nil))
	})

	t.Run("RedirectNotAnApp", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		for _, redirectURI := range []string{
			"https://evil.com/",
			"https://" + signInHost + "/",
			"javascript://app--workspace--user--apps.test.coder.com/",
		} {
			requireRefused(t, signIn(srv, http.MethodGet, signInHost, mint(t, signInHost, redirectURI), nil))
		}
	})

	// Path apps redeem EncryptedAPIKeyPayload in place. The sign-in host
	// must not accept it, or a payload meant for a proxy access URL could
	// set the wildcard cookie.
	t.Run("PathAppPayload", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		payload := workspaceapps.EncryptedAPIKeyPayload{Host: signInHost, APIKey: connectKey}
		payload.Fill(time.Now())
		encrypted, err := jwtutils.Encrypt(testutil.Context(t, testutil.WaitShort), keycache, payload)
		require.NoError(t, err)
		requireRefused(t, signIn(srv, http.MethodGet, signInHost, encrypted, nil))
	})

	t.Run("Missing", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		requireRefused(t, signIn(srv, http.MethodGet, signInHost, "", nil))
	})
}

type fakeAgentProvider struct {
	workspaceapps.AgentProvider
	upstream *url.URL
}

func (p *fakeAgentProvider) ReverseProxy(targetURL, _ *url.URL, _ uuid.UUID, _ appurl.ApplicationURL, _ string) *httputil.ReverseProxy {
	target := *targetURL
	target.Host = p.upstream.Host
	return httputil.NewSingleHostReverseProxy(&target)
}
