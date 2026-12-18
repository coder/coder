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
		require.Empty(t, parsed.Query().Get(appurl.SubdomainProxyAPIKeyParam))
		require.Equal(t, "1", parsed.Query().Get("x"))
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
			// An older coderd issues tokens without a sharing level.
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
				tok.SharingLevel = codersdk.WorkspaceAppSharingLevelOrganization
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
