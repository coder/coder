package workspaceapps_test

// App tests can be found in the apptest package.

import (
	"cmp"
	"context"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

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

	// After consuming a smuggled API key, the handler redirects to strip the key.
	// A path that smuggles a separate host (e.g. "//evil.com") must redirect back
	// to the current origin, not off-site. The full path-sanitization matrix lives
	// in Test_originLocalURL.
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

		// The key is consumed and a redirect is issued instead of proxying.
		require.Equal(t, http.StatusSeeOther, res.StatusCode)
		require.False(t, nextCalled)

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
			name:   "PublicApp",
			header: http.Header{"Origin": {otherOwnerOrigin}},
			token: func(tok *workspaceapps.SignedToken) {
				tok.AppSharingLevel = codersdk.WorkspaceAppSharingLevelPublic
			},
			want: http.StatusOK,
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
				UserID: ownerID,
				AppURL: upstream.URL,
			}
			if tc.path {
				token.AccessMethod = workspaceapps.AccessMethodPath
				token.BasePath = pathAppPath
			}
			if tc.token != nil {
				tc.token(token)
			}
			srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
				Logger:              testutil.Logger(t),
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
		})
	}
}
