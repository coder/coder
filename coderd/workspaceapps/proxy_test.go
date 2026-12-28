package workspaceapps_test

// App tests can be found in the apptest package.

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/agent/agenttest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/coderd/workspaceapps"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

type fakeSignedTokenProvider struct {
	token *workspaceapps.SignedToken
	// issue writes the error page Issue answers with.
	issue            func(rw http.ResponseWriter, req workspaceapps.IssueTokenRequest)
	fromRequestCalls int
	issueCalls       int
}

func (s *fakeSignedTokenProvider) FromRequest(_ *http.Request) (*workspaceapps.SignedToken, bool) {
	s.fromRequestCalls++
	return s.token, s.token != nil
}

func (s *fakeSignedTokenProvider) Issue(_ context.Context, rw http.ResponseWriter, _ *http.Request, req workspaceapps.IssueTokenRequest) (*workspaceapps.SignedToken, string, bool) {
	s.issueCalls++
	if s.issue != nil {
		s.issue(rw, req)
	}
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
			appurl.SubdomainProxyAPIKeyParam: {encryptedAPIKey},
			"x":                              {"1"},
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
		require.Empty(t, parsed.Query().Get(appurl.SubdomainProxyAPIKeyParam))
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
			req.URL.RawQuery = url.Values{appurl.SubdomainProxyAPIKeyParam: {tc.value}}.Encode()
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
		req.URL.RawQuery = url.Values{appurl.SubdomainProxyAPIKeyParam: {encrypted}}.Encode()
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
		require.False(t, loc.Query().Has(appurl.SubdomainProxyAPIKeyParam))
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
		req.URL.RawQuery = url.Values{appurl.SubdomainProxyAPIKeyParam: {encrypted}}.Encode()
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
		encrypted := mint(t, signInHost, appURL+"&"+appurl.SubdomainProxyAPIKeyParam+"=x")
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

// Through the real server, an app whose slug is "preview" keeps its hostnames
// with the experiment off or on, and its requests are not taken for a
// preview's, while a request from a preview host is still refused.
func TestHandleSubdomainAppNamedPreview(t *testing.T) {
	t.Parallel()

	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("Experiment=%t", enabled), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				_, _ = rw.Write([]byte("app ok"))
			}))
			t.Cleanup(upstream.Close)

			dv := coderdtest.DeploymentValues(t)
			dv.HTTPCookies.EnableHostPrefix = true
			if enabled {
				dv.Experiments = []string{string(codersdk.ExperimentOpenPreview)}
			}
			client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
				AppHostname:      "*.test.coder.com",
				DeploymentValues: dv,
			})
			first := coderdtest.CreateFirstUser(t, client)
			me, err := client.User(ctx, codersdk.Me)
			require.NoError(t, err)
			r := dbfake.WorkspaceBuild(t, api.Database, database.WorkspaceTable{
				Name:           "site",
				OwnerID:        me.ID,
				OrganizationID: first.OrganizationID,
			}).WithAgent(func(agents []*proto.Agent) []*proto.Agent {
				agents[0].Apps = []*proto.App{{Slug: "preview", Url: upstream.URL, Subdomain: true}}
				return agents
			}).Do()
			_ = agenttest.New(t, client.URL, r.AgentToken)
			coderdtest.NewWorkspaceAgentWaiter(t, client, r.Workspace.ID).Wait()

			appHost := "preview--dev--site--" + me.Username + ".test.coder.com"
			agentlessAppHost := "preview--site--" + me.Username + ".test.coder.com"
			previewHost := "preview--0123abcd--dev--site--" + me.Username + ".test.coder.com"
			pathApp := "/@" + me.Username + "/site.dev/apps/preview/"
			noRedirects := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}
			for _, tc := range []struct {
				name       string
				host       string
				path       string
				origin     string
				wantStatus int
			}{
				{name: "App", host: appHost, path: "/", wantStatus: http.StatusOK},
				{name: "AgentlessApp", host: agentlessAppHost, path: "/", wantStatus: http.StatusOK},
				{name: "AppFromApp", host: agentlessAppHost, path: "/", origin: appHost, wantStatus: http.StatusOK},
				{name: "AppFromPreview", host: appHost, path: "/", origin: previewHost, wantStatus: http.StatusForbidden},
				{name: "PathAppFromApp", path: pathApp, origin: appHost, wantStatus: http.StatusOK},
				{name: "PathAppFromPreview", path: pathApp, origin: previewHost, wantStatus: http.StatusForbidden},
			} {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.URL.String()+tc.path, nil)
				require.NoError(t, err)
				if tc.host != "" {
					req.Host = tc.host
				}
				req.Header.Set(codersdk.SessionTokenHeader, client.SessionToken())
				if tc.origin != "" {
					req.Header.Set(httpmw.OriginHeader, "http://"+tc.origin)
				}
				res, err := noRedirects.Do(req)
				require.NoError(t, err)
				body, err := io.ReadAll(res.Body)
				_ = res.Body.Close()
				require.NoError(t, err)
				require.Equal(t, tc.wantStatus, res.StatusCode, "%s: %s", tc.name, body)
				if tc.wantStatus == http.StatusOK {
					require.Equal(t, "app ok", string(body), tc.name)
				}
			}
		})
	}
}

// A preview host's signed-out page asks the dashboard that frames it to sign
// it in, and the preview CSP allows that inline script.
func TestPreviewSignedOutPage(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	dv := coderdtest.DeploymentValues(t)
	dv.Experiments = []string{string(codersdk.ExperimentOpenPreview)}
	dv.HTTPCookies.EnableHostPrefix = true
	client := coderdtest.New(t, &coderdtest.Options{
		AppHostname:      "*.test.coder.com",
		DeploymentValues: dv,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.URL.String()+"/", nil)
	require.NoError(t, err)
	req.Host = "preview--8080--dev--site--alice.test.coder.com"
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	require.NoError(t, err)

	require.Equal(t, http.StatusUnauthorized, res.StatusCode, string(body))
	csp := res.Header.Values("Content-Security-Policy")
	require.Len(t, csp, 1)
	require.Contains(t, csp[0], "'unsafe-inline'")
	dashboardOrigin := strings.TrimSuffix(client.URL.String(), "/")
	require.Contains(t, string(body), `<script>window.top.postMessage("coder-preview-sign-in-needed", "`+dashboardOrigin+`")</script>`)
}

// Without the experiment, or without --host-prefix-cookie, coderd builds no
// preview hosting, so a preview host gets the same response as any invalid app
// URL, without the preview policy. Only the missing cookie setting warns,
// because only it blocks an enabled experiment.
func TestPreviewHostsWithoutHosting(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		experiment bool
		hostPrefix bool
		wantWarn   int
	}{
		{name: "ExperimentOff", hostPrefix: true},
		{name: "NoHostPrefixCookie", experiment: true, wantWarn: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			sink := testutil.NewFakeSink(t)
			logger := sink.Logger(slog.LevelWarn)
			dv := coderdtest.DeploymentValues(t)
			dv.HTTPCookies.EnableHostPrefix = tc.hostPrefix
			if tc.experiment {
				dv.Experiments = []string{string(codersdk.ExperimentOpenPreview)}
			}
			client := coderdtest.New(t, &coderdtest.Options{
				AppHostname:      "*.test.coder.com",
				DeploymentValues: dv,
				Logger:           &logger,
			})
			require.Len(t, sink.Entries(func(e slog.SinkEntry) bool {
				return e.Level == slog.LevelWarn && e.Message == "workspace previews are unavailable"
			}), tc.wantWarn)

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.URL.String()+"/", nil)
			require.NoError(t, err)
			req.Host = "preview--8080--dev--site--alice.test.coder.com"
			req.Header.Set("Sec-Fetch-Dest", "iframe")
			res, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			body, err := io.ReadAll(res.Body)
			_ = res.Body.Close()
			require.NoError(t, err)

			require.Equal(t, http.StatusBadRequest, res.StatusCode, string(body))
			require.Contains(t, string(body), "Invalid Application URL")
			require.NotContains(t, string(body), "preview")
			require.Empty(t, res.Header.Values("Content-Security-Policy"))
		})
	}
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

// Writes and WebSockets reach a non-public app only from the app's own
// origin or another app of the same owner. The app tests' CrossOriginRequests
// cases cover the main paths end to end. These cases add origins, headers and
// tokens the app tests can't build.
func TestProxyWorkspaceAppCrossOrigin(t *testing.T) {
	t.Parallel()

	const (
		appHost          = "app--workspace--user--apps.test.coder.com"
		appSuffix        = "--apps.test.coder.com"
		otherOwner       = "someone"
		otherOwnerOrigin = "https://other--workspace--" + otherOwner + appSuffix
		pathAppPath      = "/@user/workspace/apps/app/"
		// rewrittenHost is the Host a reverse proxy sends when it rewrites
		// Host without setting X-Forwarded-Host.
		rewrittenHost = "coder.internal:8080"
	)
	ownerID := uuid.New()

	dashboardURL, err := url.Parse("https://dashboard.test.coder.com")
	require.NoError(t, err)
	hostnameRegex, err := appurl.CompileHostnamePattern("*" + appSuffix)
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		method string
		path   bool
		header http.Header
		token  func(*workspaceapps.SignedToken)
		want   int
		// allowOrigin means the response allows the request's origin
		// through CORS.
		allowOrigin bool
	}{
		{
			// An older coderd issues tokens without an app sharing level.
			name:   "OtherOwnerNoSharingLevel",
			header: http.Header{"Origin": {otherOwnerOrigin}},
			want:   http.StatusForbidden,
		},
		{
			name:   "OtherOwnerByID",
			header: http.Header{"Origin": {"https://other--workspace--" + uuid.NewString() + appSuffix}},
			want:   http.StatusForbidden,
		},
		{
			name:   "OtherOwnerOrganizationLevel",
			header: http.Header{"Origin": {otherOwnerOrigin}},
			token: func(tok *workspaceapps.SignedToken) {
				tok.AppSharingLevel = codersdk.WorkspaceAppSharingLevelOrganization
			},
			want: http.StatusForbidden,
		},
		{
			// The workspace's own permissions admit the owner at the owner
			// level, but the app is still public.
			name:   "PublicAppOwnerVisitor",
			header: http.Header{"Origin": {otherOwnerOrigin}},
			token: func(tok *workspaceapps.SignedToken) {
				tok.AdmittedLevel = codersdk.WorkspaceAppSharingLevelOwner
				tok.AppSharingLevel = codersdk.WorkspaceAppSharingLevelPublic
			},
			want: http.StatusOK,
		},
		{
			name:   "PublicAppOtherVisitor",
			header: http.Header{"Origin": {otherOwnerOrigin}},
			token: func(tok *workspaceapps.SignedToken) {
				tok.AdmittedLevel = codersdk.WorkspaceAppSharingLevelPublic
				tok.AppSharingLevel = codersdk.WorkspaceAppSharingLevelPublic
			},
			want: http.StatusOK,
		},
		{
			// A coderd that sets only the admitted level doesn't say whether
			// the app is public.
			name:   "AdmittedPublicNoAppSharingLevel",
			header: http.Header{"Origin": {otherOwnerOrigin}},
			token: func(tok *workspaceapps.SignedToken) {
				tok.AdmittedLevel = codersdk.WorkspaceAppSharingLevelPublic
			},
			want: http.StatusForbidden,
		},
		{
			name:   "OtherOwnerWebSocket",
			method: http.MethodGet,
			header: http.Header{
				"Origin":     {otherOwnerOrigin},
				"Connection": {"Upgrade"},
				"Upgrade":    {"websocket"},
			},
			token: func(tok *workspaceapps.SignedToken) {
				tok.AdmittedLevel = codersdk.WorkspaceAppSharingLevelOwner
				tok.AppSharingLevel = codersdk.WorkspaceAppSharingLevelAuthenticated
			},
			want: http.StatusForbidden,
		},
		{
			name:   "OtherOwnerPassthru",
			header: http.Header{"Origin": {otherOwnerOrigin}},
			token: func(tok *workspaceapps.SignedToken) {
				tok.CORSBehavior = codersdk.CORSBehaviorPassthru
			},
			want: http.StatusForbidden,
		},
		{
			name:   "OtherOwnerGet",
			method: http.MethodGet,
			header: http.Header{"Origin": {otherOwnerOrigin}},
			want:   http.StatusOK,
		},
		{
			name:   "SameOwnerMixedCase",
			header: http.Header{"Origin": {"https://other--workspace--User--APPS.test.coder.com"}},
			want:   http.StatusOK,
		},
		{
			name:        "SameOwnerByID",
			header:      http.Header{"Origin": {"https://other--workspace--" + ownerID.String() + appSuffix}},
			want:        http.StatusOK,
			allowOrigin: true,
		},
		{
			name:   "SameHostOtherScheme",
			header: http.Header{"Origin": {"ws://" + appHost}},
			want:   http.StatusForbidden,
		},
		{
			name:   "Dashboard",
			header: http.Header{"Origin": {dashboardURL.String()}},
			want:   http.StatusForbidden,
		},
		{
			name:   "InvalidOrigin",
			header: http.Header{"Origin": {"http://[::1"}},
			want:   http.StatusForbidden,
		},
		{
			name:   "SameHostWithPath",
			header: http.Header{"Origin": {"https://" + appHost + "/path"}},
			want:   http.StatusForbidden,
		},
		{
			name:   "DuplicateOrigin",
			header: http.Header{"Origin": {"https://" + appHost, otherOwnerOrigin}},
			want:   http.StatusForbidden,
		},
		{
			name: "DuplicateSecFetchSite",
			header: http.Header{
				"Origin":         {otherOwnerOrigin},
				"Sec-Fetch-Site": {"same-origin", "cross-site"},
			},
			want: http.StatusForbidden,
		},
		{
			name:   "Null",
			header: http.Header{"Origin": {"null"}},
			want:   http.StatusForbidden,
		},
		{
			name:   "NullSameOriginFetch",
			header: http.Header{"Origin": {"null"}, "Sec-Fetch-Site": {"same-origin"}},
			want:   http.StatusOK,
		},
		{
			name:   "PathAccessURLHost",
			path:   true,
			header: http.Header{"Origin": {dashboardURL.String()}},
			want:   http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			var upstreamHits atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				upstreamHits.Add(1)
				_, _ = rw.Write([]byte("ok"))
			}))
			t.Cleanup(upstream.Close)
			upstreamURL, err := url.Parse(upstream.URL)
			require.NoError(t, err)

			token := &workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodSubdomain,
					BasePath:          "/",
					UsernameOrID:      "user",
					WorkspaceNameOrID: "workspace",
					AppSlugOrPort:     "app",
				},
				UserID:      ownerID,
				WorkspaceID: uuid.New(),
				AgentID:     uuid.New(),
				AppURL:      upstream.URL,
			}
			if tc.path {
				token.AccessMethod = workspaceapps.AccessMethodPath
				token.BasePath = pathAppPath
			}
			if tc.token != nil {
				tc.token(token)
			}
			sink := testutil.NewFakeSink(t)
			srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
				Logger:              sink.Logger(),
				DashboardURL:        dashboardURL,
				AccessURL:           dashboardURL,
				Hostname:            "*" + appSuffix,
				HostnameRegex:       hostnameRegex,
				RealIPConfig:        &httpmw.RealIPConfig{},
				SignedTokenProvider: &fakeSignedTokenProvider{token: token},
				AgentProvider:       &fakeAgentProvider{upstream: upstreamURL},
			})

			host, handler := appHost, srv.HandleSubdomain()(http.NotFoundHandler())
			target := "/"
			if tc.path {
				router := chi.NewRouter()
				srv.Attach(router)
				host, handler, target = rewrittenHost, router, pathAppPath
			}
			req := httptest.NewRequestWithContext(ctx, cmp.Or(tc.method, http.MethodPost), "https://"+host+target, nil)
			req.Host = host
			maps.Copy(req.Header, tc.header)
			rec := httptest.NewRecorder()
			httpmw.ExtractRealIP(srv.RealIPConfig)(handler).ServeHTTP(rec, req)

			require.Equal(t, tc.want, rec.Code, rec.Body.String())
			require.NotContains(t, rec.Body.String(), otherOwner, "the refusal must not echo the origin")
			wantHits := int32(0)
			if tc.want == http.StatusOK {
				wantHits = 1
			}
			require.Equal(t, wantHits, upstreamHits.Load(), "refused requests must not reach the app")
			if tc.allowOrigin {
				require.Equal(t, tc.header.Get("Origin"), rec.Header().Get("Access-Control-Allow-Origin"))
			}

			refusals := sink.Entries(func(e slog.SinkEntry) bool {
				return e.Level == slog.LevelWarn && strings.Contains(e.Message, "refused cross-origin request")
			})
			if tc.want == http.StatusOK {
				require.Empty(t, refusals)
				return
			}
			require.Len(t, refusals, 1)
			require.Contains(t, refusals[0].Message, "--dangerous-allow-cross-origin-app-requests")
			require.Contains(t, refusals[0].Message, "control plane")
			require.Equal(t, token.AppSharingLevel == "", strings.Contains(refusals[0].Message, "older control plane"))
			require.Equal(t, slog.M(
				slog.F("method", req.Method),
				slog.F("origin", tc.header.Get("Origin")),
				slog.F("app", token.AppSlugOrPort),
				slog.F("username_or_id", token.UsernameOrID),
				slog.F("workspace_name_or_id", token.WorkspaceNameOrID),
				slog.F("workspace_id", token.WorkspaceID),
				slog.F("agent_id", token.AgentID),
			), refusals[0].Fields)
		})
	}
}
