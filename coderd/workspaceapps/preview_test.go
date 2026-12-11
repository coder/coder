package workspaceapps_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"strings"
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
	"github.com/coder/coder/v2/coderd/x/previewhost"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
)

const (
	previewDashboard = "https://dashboard.test.coder.com"
	previewPattern   = "*--apps.test.coder.com"
	previewHost      = "preview--8080--agent--workspace--user--apps.test.coder.com"
	previewCSP       = "sandbox allow-scripts allow-same-origin allow-forms allow-modals allow-downloads; " +
		"default-src 'self' 'unsafe-inline' 'unsafe-eval' data: blob:; frame-src 'self'; " +
		"object-src 'none'; form-action 'self'; frame-ancestors 'self' " + previewDashboard
)

// addPolicyHeaders adds a host-only cookie, which the policy keeps, and
// headers the policy removes.
func addPolicyHeaders(h http.Header) {
	h.Add("Set-Cookie", "host=1; Path=/")
	h.Add("Set-Cookie", "wide=1; Path=/; Domain=test.coder.com")
	h.Set("Clear-Site-Data", `"cookies"`)
	h.Set("Link", "<https://other.example.com/x.js>; rel=preload; as=script")
}

// requirePolicyApplied asserts that h carries the preview CSP once and only
// the host-only cookie of addPolicyHeaders.
func requirePolicyApplied(t *testing.T, h http.Header) {
	t.Helper()
	require.Equal(t, []string{previewCSP}, h.Values("Content-Security-Policy"))
	require.Equal(t, []string{"host=1; Path=/"}, h.Values("Set-Cookie"))
	require.Empty(t, h.Values("Clear-Site-Data"))
	require.Empty(t, h.Values("Link"))
}

func previewUpstream(t *testing.T) *url.URL {
	t.Helper()

	r := chi.NewRouter()
	r.Get("/", func(rw http.ResponseWriter, _ *http.Request) {
		addPolicyHeaders(rw.Header())
		rw.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = rw.Write([]byte("preview"))
	})
	r.Get("/cookies", func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write([]byte(r.Header.Get("Cookie")))
	})
	r.Get("/xfh", func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write([]byte(strings.Join(r.Header.Values(httpapi.XForwardedHostHeader), ",")))
	})
	r.Get("/early-hints", func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Link", "<https://other.example.com/x.js>; rel=preload; as=script")
		rw.WriteHeader(http.StatusEarlyHints)
		rw.Header().Del("Link")
		_, _ = rw.Write([]byte("preview"))
	})
	r.Get("/ws", func(rw http.ResponseWriter, r *http.Request) {
		addPolicyHeaders(rw.Header())
		conn, err := websocket.Accept(rw, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		typ, msg, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		_ = conn.Write(r.Context(), typ, msg)
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	return u
}

func newPreviewServer(t *testing.T, accessURL string, provider workspaceapps.SignedTokenProvider, upstream *url.URL, keycache jwtutils.StaticKey) *httptest.Server {
	t.Helper()
	return newPreviewServerWithCookies(t, accessURL, codersdk.HTTPCookieConfig{}, provider, upstream, keycache)
}

// newPreviewServerWithCookies runs the cookie middleware in front of the
// server, as coderd does.
func newPreviewServerWithCookies(t *testing.T, accessURL string, cookies codersdk.HTTPCookieConfig, provider workspaceapps.SignedTokenProvider, upstream *url.URL, keycache jwtutils.StaticKey) *httptest.Server {
	t.Helper()

	dashboardURL, err := url.Parse(previewDashboard)
	require.NoError(t, err)
	serverURL, err := url.Parse(accessURL)
	require.NoError(t, err)
	hostnameRegex, err := appurl.CompileHostnamePattern(previewPattern)
	require.NoError(t, err)
	hosting, err := previewhost.Strict(previewPattern, serverURL, dashboardURL)
	require.NoError(t, err)
	srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
		Logger:                   testutil.Logger(t),
		DashboardURL:             dashboardURL,
		AccessURL:                serverURL,
		Hostname:                 previewPattern,
		HostnameRegex:            hostnameRegex,
		PreviewHosts:             hosting,
		RealIPConfig:             &httpmw.RealIPConfig{},
		SignedTokenProvider:      provider,
		AgentProvider:            &fakeAgentProvider{upstream: upstream},
		APIKeyEncryptionKeycache: keycache,
		CookiesConfig:            cookies,
	})
	ts := httptest.NewServer(cookies.Middleware(httpmw.ExtractRealIP(srv.RealIPConfig)(srv.HandleSubdomain()(http.NotFoundHandler()))))
	t.Cleanup(ts.Close)
	return ts
}

// previewToken returns a signed token for the port preview on host, or nil
// when host does not parse.
func previewToken(host string) *workspaceapps.SignedToken {
	app, err := appurl.ParseSubdomainAppURL(strings.TrimSuffix(host, "--apps.test.coder.com"))
	if err != nil {
		return nil
	}
	port := strings.TrimPrefix(app.AppSlugOrPort, "preview--")
	return &workspaceapps.SignedToken{
		Request: workspaceapps.Request{
			AccessMethod:      workspaceapps.AccessMethodSubdomain,
			BasePath:          "/",
			UsernameOrID:      app.Username,
			WorkspaceNameOrID: app.WorkspaceName,
			AgentNameOrID:     app.AgentName,
			AppSlugOrPort:     app.AppSlugOrPort,
		},
		AppURL: "http://127.0.0.1:" + port,
	}
}

// Every response on a preview host carries the preview CSP, whether coderd
// wrote it or the preview server did.
func TestServePreviewPolicy(t *testing.T) {
	t.Parallel()

	upstream := previewUpstream(t)
	keycache := jwtutils.StaticKey{ID: "test", Key: generateSecret(t, 32)}
	signIn := func(host string, issuedAt time.Time) jwtutils.Claims {
		payload := workspaceapps.PreviewSignInPayload{Host: host, SessionToken: "preview-api-key"}
		payload.Fill(issuedAt)
		return payload
	}
	// The smuggled app key payload, given the preview's host, differs only
	// in its audience.
	appKey := struct {
		workspaceapps.EncryptedAPIKeyPayload
		Host string `json:"host"`
	}{Host: previewHost}
	appKey.APIKey = "preview-api-key"
	appKey.Fill(time.Now())
	for _, tc := range []struct {
		name         string
		host         string
		path         string
		header       http.Header
		signIn       jwtutils.Claims
		signedOut    bool
		deadUpstream bool
		corsBehavior codersdk.CORSBehavior
		wantStatus   int
		wantLocation string
		wantCookie   string
	}{
		{name: "Proxied", wantStatus: http.StatusOK},
		{name: "ProxiedPassthruTemplate", corsBehavior: codersdk.CORSBehaviorPassthru, wantStatus: http.StatusOK},
		{name: "ProxiedAfterEarlyHints", path: "/early-hints", wantStatus: http.StatusOK},
		{name: "ServiceWorker", header: http.Header{"Service-Worker": {"script"}}, wantStatus: http.StatusForbidden},
		{
			name:       "FromOtherPreview",
			header:     http.Header{"Origin": {"https://preview--3000--agent--workspace--user--apps.test.coder.com"}},
			wantStatus: http.StatusForbidden,
		},
		{
			// Under this suffix pattern, an app whose slug is "preview" on an
			// agent named "3000" has five "--" parts before the domain.
			name:       "FromAppNamedPreview",
			header:     http.Header{"Origin": {"https://preview--3000--workspace--user--apps.test.coder.com"}},
			wantStatus: http.StatusOK,
		},
		{name: "PrefixedHost", host: "x---" + previewHost, wantStatus: http.StatusBadRequest},
		{name: "DirectOpen", header: http.Header{"Sec-Fetch-Dest": {"document"}}, wantStatus: http.StatusForbidden},
		{name: "NoFetchMetadata", header: http.Header{"Sec-Fetch-Dest": nil}, wantStatus: http.StatusForbidden},
		{
			name:         "SignIn",
			path:         "/docs/?page=2",
			signIn:       signIn(previewHost, time.Now()),
			wantStatus:   http.StatusSeeOther,
			wantLocation: "/docs/?page=2",
			wantCookie:   "__Host-coder_preview_session_token=preview-api-key; Path=/; HttpOnly; Secure",
		},
		{
			name:         "SignInKeepsEscapes",
			path:         "/a%2Fb.html?x=1",
			signIn:       signIn(previewHost, time.Now()),
			wantStatus:   http.StatusSeeOther,
			wantLocation: "/a%2Fb.html?x=1",
			wantCookie:   "__Host-coder_preview_session_token=preview-api-key; Path=/; HttpOnly; Secure",
		},
		// A Location starting with "//" or an escaped "/" would name another
		// host.
		{
			name:         "SignInLeadingSlashes",
			path:         "//evil.example.com/x",
			signIn:       signIn(previewHost, time.Now()),
			wantStatus:   http.StatusSeeOther,
			wantLocation: "/evil.example.com/x",
			wantCookie:   "__Host-coder_preview_session_token=preview-api-key; Path=/; HttpOnly; Secure",
		},
		{
			name:         "SignInEscapedLeadingSlashes",
			path:         "/%2F%2Fevil.example.com/x",
			signIn:       signIn(previewHost, time.Now()),
			wantStatus:   http.StatusSeeOther,
			wantLocation: "/evil.example.com/x",
			wantCookie:   "__Host-coder_preview_session_token=preview-api-key; Path=/; HttpOnly; Secure",
		},
		{name: "SignInAsDocument", header: http.Header{"Sec-Fetch-Dest": {"document"}}, signIn: signIn(previewHost, time.Now()), wantStatus: http.StatusForbidden},
		{name: "SignInForOtherHost", signIn: signIn("preview--3000--agent--workspace--user--apps.test.coder.com", time.Now()), wantStatus: http.StatusBadRequest},
		{name: "SignInForOtherPort", signIn: signIn(previewHost+":8443", time.Now()), wantStatus: http.StatusBadRequest},
		// A host:port split of this host gives this preview's host.
		{name: "SignInForHostEndingInOtherHost", signIn: signIn(previewHost+":1--workspace--other--apps.test.coder.com", time.Now()), wantStatus: http.StatusBadRequest},
		{name: "SignInExpired", signIn: signIn(previewHost, time.Now().Add(-2*time.Minute)), wantStatus: http.StatusBadRequest},
		{name: "SignInWithAppKey", signIn: appKey, wantStatus: http.StatusBadRequest},
		{name: "SmuggledAPIKey", path: "/?" + appurl.SubdomainProxyAPIKeyParam + "=x", wantStatus: http.StatusBadRequest},
		{name: "SignedOut", signedOut: true, wantStatus: http.StatusUnauthorized},
		{name: "AgentUnreachable", deadUpstream: true, wantStatus: http.StatusBadGateway},
		{name: "ReservedPort", host: "preview--4--agent--workspace--user--apps.test.coder.com", wantStatus: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			host := previewHost
			if tc.host != "" {
				host = tc.host
			}
			token := previewToken(host)
			if token != nil {
				token.CORSBehavior = tc.corsBehavior
			}
			provider := &fakeSignedTokenProvider{token: token}
			if tc.signedOut {
				// Workspace proxies copy coderd's error page into the map.
				provider = &fakeSignedTokenProvider{issue: func(rw http.ResponseWriter, _ workspaceapps.IssueTokenRequest) {
					rw.Header()["Content-Type"] = []string{"text/html; charset=utf-8"}
					rw.WriteHeader(http.StatusUnauthorized)
				}}
			}
			target := upstream
			if tc.deadUpstream {
				target = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
			}
			ts := newPreviewServer(t, previewDashboard, provider, target, keycache)

			path := tc.path
			if tc.signIn != nil {
				token, err := jwtutils.Encrypt(ctx, keycache, tc.signIn)
				require.NoError(t, err)
				u, err := url.Parse(path)
				require.NoError(t, err)
				q := u.Query()
				q.Set(previewhost.SignInParam, token)
				u.RawQuery = q.Encode()
				path = u.String()
			}
			var interim []int
			trace := &httptrace.ClientTrace{Got1xxResponse: func(code int, _ textproto.MIMEHeader) error {
				interim = append(interim, code)
				return nil
			}}
			req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, ts.URL+path, nil)
			require.NoError(t, err)
			req.Host = host
			req.Header.Set("Sec-Fetch-Dest", "iframe")
			for key, values := range tc.header {
				req.Header[key] = values
			}
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}
			res, err := client.Do(req)
			require.NoError(t, err)
			defer res.Body.Close()

			body, _ := io.ReadAll(res.Body)
			require.Equal(t, tc.wantStatus, res.StatusCode, string(body))
			require.Equal(t, []string{previewCSP}, res.Header.Values("Content-Security-Policy"))
			require.Empty(t, interim, "interim responses must not reach the browser")
			require.Empty(t, res.Header.Values("Link"))
			require.Equal(t, tc.wantLocation, res.Header.Get("Location"))
			if tc.wantCookie != "" {
				require.Equal(t, []string{tc.wantCookie}, res.Header.Values("Set-Cookie"))
				require.Equal(t, "no-referrer", res.Header.Get("Referrer-Policy"))
			} else if tc.wantStatus != http.StatusOK {
				require.Empty(t, res.Header.Values("Set-Cookie"), "a refused request must not reach the preview server")
			}
			if tc.wantStatus == http.StatusOK && tc.path == "" {
				requirePolicyApplied(t, res.Header)
				require.Empty(t, res.Header.Get("Access-Control-Allow-Origin"))
			}
		})
	}

	t.Run("WebSocket", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		ts := newPreviewServer(t, previewDashboard, &fakeSignedTokenProvider{token: previewToken(previewHost)}, upstream, keycache)
		//nolint:bodyclose // The response to a successful dial has no body.
		conn, res, err := websocket.Dial(ctx, strings.Replace(ts.URL, "http", "ws", 1)+"/ws", &websocket.DialOptions{
			// Chromium sends no fetch metadata with a WebSocket handshake.
			Host: previewHost,
		})
		require.NoError(t, err)
		defer conn.CloseNow()
		require.Equal(t, http.StatusSwitchingProtocols, res.StatusCode)
		requirePolicyApplied(t, res.Header)

		require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte("hello")))
		_, msg, err := conn.Read(ctx)
		require.NoError(t, err)
		require.Equal(t, "hello", string(msg))
	})
}

// Browsers send no fetch metadata to a plain-HTTP host other than localhost,
// so a framed preview there is refused with the fix rather than as a direct
// open.
func TestServePreviewWithoutFetchMetadata(t *testing.T) {
	t.Parallel()

	const directOpen = "Previews open only inside a Coder chat. Open this preview from its chat."
	for _, tc := range []struct {
		name      string
		accessURL string
		pattern   string
		host      string
		want      string
	}{
		{"PlainHTTP", "http://coder.example.com", "*.apps.example.com", "preview--8080--agent--workspace--user.apps.example.com", "Previews need an HTTPS access URL."},
		{"HTTPS", "https://coder.example.com", "*.apps.example.com", "preview--8080--agent--workspace--user.apps.example.com", directOpen},
		{"Localhost", "http://localhost:3000", "*.localhost:3000", "preview--8080--agent--workspace--user.localhost:3000", directOpen},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			accessURL, err := url.Parse(tc.accessURL)
			require.NoError(t, err)
			hostnameRegex, err := appurl.CompileHostnamePattern(tc.pattern)
			require.NoError(t, err)
			hosting, err := previewhost.Strict(tc.pattern, accessURL, accessURL)
			require.NoError(t, err)
			srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
				Logger:              testutil.Logger(t),
				DashboardURL:        accessURL,
				AccessURL:           accessURL,
				Hostname:            tc.pattern,
				HostnameRegex:       hostnameRegex,
				PreviewHosts:        hosting,
				RealIPConfig:        &httpmw.RealIPConfig{},
				SignedTokenProvider: &fakeSignedTokenProvider{},
			})

			req := httptest.NewRequestWithContext(testutil.Context(t, testutil.WaitShort), http.MethodGet, "/", nil)
			req.Host = tc.host
			rec := httptest.NewRecorder()
			srv.HandleSubdomain()(http.NotFoundHandler()).ServeHTTP(rec, req)
			require.Equal(t, http.StatusForbidden, rec.Code)
			require.Contains(t, rec.Body.String(), tc.want)
		})
	}
}

// Over HTTPS the preview session cookie is Secure and host-prefixed even with
// the deployment's secure cookie flag off. On plain HTTP it keeps the bare
// name and follows that flag. The deployment's host prefix setting changes
// neither name. A preview host accepts only the name it sets, and neither
// name reaches the preview server.
func TestServePreviewSessionCookie(t *testing.T) {
	t.Parallel()

	upstream := previewUpstream(t)
	keycache := jwtutils.StaticKey{ID: "test", Key: generateSecret(t, 32)}
	const hostPrefixed = previewhost.HostSessionCookieName
	for _, tc := range []struct {
		name       string
		scheme     string
		cookies    codersdk.HTTPCookieConfig
		wantCookie string
		otherName  string
	}{
		{
			name:       "HTTPS",
			scheme:     "https",
			wantCookie: hostPrefixed + "=preview-api-key; Path=/; HttpOnly; Secure",
			otherName:  codersdk.PreviewSessionTokenCookie,
		},
		{
			name:       "HTTPSWithHostPrefix",
			scheme:     "https",
			cookies:    codersdk.HTTPCookieConfig{EnableHostPrefix: true},
			wantCookie: hostPrefixed + "=preview-api-key; Path=/; HttpOnly; Secure",
			otherName:  codersdk.PreviewSessionTokenCookie,
		},
		{
			name:       "HTTP",
			scheme:     "http",
			wantCookie: codersdk.PreviewSessionTokenCookie + "=preview-api-key; Path=/; HttpOnly",
			otherName:  hostPrefixed,
		},
		{
			name:       "HTTPWithSecureCookies",
			scheme:     "http",
			cookies:    codersdk.HTTPCookieConfig{Secure: true},
			wantCookie: codersdk.PreviewSessionTokenCookie + "=preview-api-key; Path=/; HttpOnly; Secure",
			otherName:  hostPrefixed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			get := func(provider workspaceapps.SignedTokenProvider, path string, cookies ...*http.Cookie) (int, http.Header, string) {
				t.Helper()
				ts := newPreviewServerWithCookies(t, tc.scheme+"://dashboard.test.coder.com", tc.cookies, provider, upstream, keycache)
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+path, nil)
				require.NoError(t, err)
				req.Host = previewHost
				req.Header.Set("Sec-Fetch-Dest", "iframe")
				for _, cookie := range cookies {
					req.AddCookie(cookie)
				}
				// The server's own client: other tests closing their servers close
				// idle connections on the default transport.
				client := ts.Client()
				client.CheckRedirect = func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				}
				res, err := client.Do(req)
				require.NoError(t, err)
				defer res.Body.Close()
				body, err := io.ReadAll(res.Body)
				require.NoError(t, err)
				return res.StatusCode, res.Header, string(body)
			}

			payload := workspaceapps.PreviewSignInPayload{Host: previewHost, SessionToken: "preview-api-key"}
			payload.Fill(time.Now())
			signInToken, err := jwtutils.Encrypt(ctx, keycache, payload)
			require.NoError(t, err)
			status, header, body := get(&fakeSignedTokenProvider{}, "/?"+previewhost.SignInParam+"="+url.QueryEscape(signInToken))
			require.Equal(t, http.StatusSeeOther, status, body)
			require.Equal(t, []string{tc.wantCookie}, header.Values("Set-Cookie"))
			session := (&http.Response{Header: header}).Cookies()[0]

			// The fake provider answers with the session it was handed.
			echoSession := &fakeSignedTokenProvider{issue: func(rw http.ResponseWriter, req workspaceapps.IssueTokenRequest) {
				rw.WriteHeader(http.StatusUnauthorized)
				_, _ = rw.Write([]byte(req.SessionToken))
			}}
			_, _, body = get(echoSession, "/", session)
			require.Equal(t, "preview-api-key", body)
			_, _, body = get(echoSession, "/", &http.Cookie{Name: tc.otherName, Value: "other-api-key"})
			require.Empty(t, body)

			status, _, body = get(&fakeSignedTokenProvider{token: previewToken(previewHost)}, "/cookies",
				&http.Cookie{Name: hostPrefixed, Value: "a"},
				&http.Cookie{Name: codersdk.PreviewSessionTokenCookie, Value: "b"},
				&http.Cookie{Name: "page", Value: "c"},
			)
			require.Equal(t, http.StatusOK, status)
			require.Equal(t, "page=c", body)
		})
	}
}

// A file preview reaches only its own files on the agent API, without the
// chat headers coderd adds to its own agent API requests.
func TestServeFilePreview(t *testing.T) {
	t.Parallel()

	agentAPI := chi.NewRouter()
	agentAPI.Get("/api/v0/previews/{id}/*", func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get(workspacesdk.CoderChatIDHeader) != "" ||
			r.Header.Get(workspacesdk.CoderToolCallIDHeader) != "" ||
			r.Header.Get(workspacesdk.CoderAncestorChatIDsHeader) != "" {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = rw.Write([]byte(chi.URLParam(r, "id")))
	})
	upstream := httptest.NewServer(agentAPI)
	t.Cleanup(upstream.Close)
	upstreamURL, err := url.Parse(upstream.URL)
	require.NoError(t, err)

	serve := func(t *testing.T, subdomain, path string, header http.Header) (int, string) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitShort)
		app, err := appurl.ParseSubdomainAppURL(subdomain)
		require.NoError(t, err)
		ts := newPreviewServer(t, previewDashboard, &fakeSignedTokenProvider{token: &workspaceapps.SignedToken{
			Request: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodSubdomain,
				BasePath:          "/",
				UsernameOrID:      app.Username,
				WorkspaceNameOrID: app.WorkspaceName,
				AgentNameOrID:     app.AgentName,
				AppSlugOrPort:     app.AppSlugOrPort,
			},
			AppURL: fmt.Sprintf("http://127.0.0.1:%d/api/v0/previews/0123abcd", workspacesdk.AgentHTTPAPIServerPort),
		}}, upstreamURL, jwtutils.StaticKey{})

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+path, nil)
		require.NoError(t, err)
		req.Host = subdomain + "--apps.test.coder.com"
		req.Header.Set("Sec-Fetch-Dest", "iframe")
		for key, values := range header {
			req.Header[key] = values
		}
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return res.StatusCode, string(body)
	}

	const filePreview = "preview--0123abcd--agent--workspace--user"
	for _, path := range []string{"/../../read-file", "/%2e%2e/%2e%2e/read-file", "/a%2f..%2f..%2f..%2fread-file", "/..%5C..%5Cread-file"} {
		status, body := serve(t, filePreview, path, nil)
		require.Equal(t, http.StatusOK, status, path)
		require.Equal(t, "0123abcd", body, path)
	}

	status, body := serve(t, filePreview, "/", http.Header{
		workspacesdk.CoderChatIDHeader:          {uuid.NewString()},
		workspacesdk.CoderToolCallIDHeader:      {uuid.NewString()},
		workspacesdk.CoderAncestorChatIDsHeader: {uuid.NewString()},
	})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "0123abcd", body)

	// Only a file preview may reach the agent API port.
	status, _ = serve(t, fmt.Sprintf("%d--agent--workspace--user", workspacesdk.AgentHTTPAPIServerPort), "/", nil)
	require.Equal(t, http.StatusBadRequest, status)
}

// Requests from a preview page to the user's other apps are refused before
// they act as the user, and a server without previews never serves one.
func TestHandleSubdomainPreviewIsolation(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	dashboardURL, err := url.Parse(previewDashboard)
	require.NoError(t, err)
	hostnameRegex, err := appurl.CompileHostnamePattern(previewPattern)
	require.NoError(t, err)
	provider := &fakeSignedTokenProvider{}
	srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
		Logger:              testutil.Logger(t),
		DashboardURL:        dashboardURL,
		AccessURL:           dashboardURL,
		Hostname:            previewPattern,
		HostnameRegex:       hostnameRegex,
		RealIPConfig:        &httpmw.RealIPConfig{},
		SignedTokenProvider: provider,
	})

	serve := func(host string, header http.Header) int {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/", nil)
		req.Host = host
		for key, values := range header {
			req.Header[key] = values
		}
		rec := httptest.NewRecorder()
		srv.HandleSubdomain()(http.NotFoundHandler()).ServeHTTP(rec, req)
		return rec.Code
	}

	fromPreview := http.Header{"Origin": {"https://" + previewHost}}
	require.Equal(t, http.StatusForbidden, serve("app--workspace--user--apps.test.coder.com", fromPreview))
	require.Equal(t, http.StatusBadRequest, serve(previewHost, http.Header{"Sec-Fetch-Dest": {"iframe"}}))
	require.Zero(t, provider.issueCalls)
	require.Zero(t, provider.fromRequestCalls)

	// A request from a non-preview origin still reaches the app's own auth.
	serve("app--workspace--user--apps.test.coder.com", http.Header{"Origin": {"https://other--workspace--user--apps.test.coder.com"}})
	require.Equal(t, 1, provider.issueCalls)
}

func TestHandleSubdomainPreviewForwardedHostIsolation(t *testing.T) {
	t.Parallel()

	trustedProxy := &httpmw.RealIPConfig{
		TrustedOrigins: []*net.IPNet{{
			IP:   net.ParseIP("10.0.0.1"),
			Mask: net.CIDRMask(32, 32),
		}},
	}
	dashboardURL, err := url.Parse(previewDashboard)
	require.NoError(t, err)
	hostnameRegex, err := appurl.CompileHostnamePattern(previewPattern)
	require.NoError(t, err)
	hosting, err := previewhost.Strict(previewPattern, dashboardURL, dashboardURL)
	require.NoError(t, err)

	t.Run("PreviewHostIgnoresSpoofedXForwardedHost", func(t *testing.T) {
		t.Parallel()
		upstream := previewUpstream(t)
		otherPreview := "preview--3000--agent--workspace--user--apps.test.coder.com"
		for _, tc := range []struct {
			name string
			xfh  []string
		}{
			{name: "RegularApp", xfh: []string{"app--workspace--user--apps.test.coder.com"}},
			{name: "Dashboard", xfh: []string{"dashboard.test.coder.com"}},
			{name: "OtherPreview", xfh: []string{otherPreview}},
			{name: "EmptyFirstLine", xfh: []string{"", "app--workspace--user--apps.test.coder.com"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitShort)
				var issued workspaceapps.IssueTokenRequest
				provider := &fakeSignedTokenProvider{
					token: previewToken(previewHost),
					issue: func(rw http.ResponseWriter, req workspaceapps.IssueTokenRequest) {
						issued = req
						rw.WriteHeader(http.StatusUnauthorized)
					},
				}
				srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
					Logger:              testutil.Logger(t),
					DashboardURL:        dashboardURL,
					AccessURL:           dashboardURL,
					Hostname:            previewPattern,
					HostnameRegex:       hostnameRegex,
					PreviewHosts:        hosting,
					RealIPConfig:        trustedProxy,
					SignedTokenProvider: provider,
					AgentProvider:       &fakeAgentProvider{upstream: upstream},
				})

				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://"+previewHost+"/xfh", nil)
				req.Host = previewHost
				req.RemoteAddr = "10.0.0.1:1234"
				req.Header.Set("Sec-Fetch-Dest", "iframe")
				req.Header[httpapi.XForwardedHostHeader] = tc.xfh
				nextCalled := false
				rec := httptest.NewRecorder()
				httpmw.ExtractRealIP(srv.RealIPConfig)(srv.HandleSubdomain()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					nextCalled = true
				}))).ServeHTTP(rec, req)

				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.False(t, nextCalled)
				require.Zero(t, provider.issueCalls, "spoofed XFH resolved to %+v", issued.AppRequest)
				require.Equal(t, []string{previewCSP}, rec.Header().Values("Content-Security-Policy"))
				require.Equal(t, previewHost, rec.Body.String())
			})
		}
	})

	t.Run("PreviewHostWithoutHostingFailsClosedWithSpoofedXForwardedHost", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		provider := &fakeSignedTokenProvider{}
		srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
			Logger:              testutil.Logger(t),
			DashboardURL:        dashboardURL,
			AccessURL:           dashboardURL,
			Hostname:            previewPattern,
			HostnameRegex:       hostnameRegex,
			RealIPConfig:        trustedProxy,
			SignedTokenProvider: provider,
		})

		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://"+previewHost+"/", nil)
		req.Host = previewHost
		req.RemoteAddr = "10.0.0.1:1234"
		req.Header.Set(httpapi.XForwardedHostHeader, "app--workspace--user--apps.test.coder.com")
		nextCalled := false
		rec := httptest.NewRecorder()
		srv.HandleSubdomain()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			nextCalled = true
		})).ServeHTTP(rec, req)

		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.False(t, nextCalled)
		require.Zero(t, provider.issueCalls)
		require.Zero(t, provider.fromRequestCalls)
	})

	t.Run("HostRewritingProxyRoutesValidPreviewXForwardedHost", func(t *testing.T) {
		t.Parallel()
		upstream := previewUpstream(t)

		t.Run("Authorized", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			provider := &fakeSignedTokenProvider{token: previewToken(previewHost)}
			srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
				Logger:              testutil.Logger(t),
				DashboardURL:        dashboardURL,
				AccessURL:           dashboardURL,
				Hostname:            previewPattern,
				HostnameRegex:       hostnameRegex,
				PreviewHosts:        hosting,
				RealIPConfig:        trustedProxy,
				SignedTokenProvider: provider,
				AgentProvider:       &fakeAgentProvider{upstream: upstream},
			})

			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://internal.local/xfh", nil)
			req.Host = "internal.local"
			req.RemoteAddr = "10.0.0.1:1234"
			req.Header.Set("Sec-Fetch-Dest", "iframe")
			req.Header.Set(httpapi.XForwardedHostHeader, previewHost)
			req.AddCookie(&http.Cookie{Name: previewhost.HostSessionCookieName, Value: "session"})
			nextCalled := false
			rec := httptest.NewRecorder()
			httpmw.ExtractRealIP(srv.RealIPConfig)(srv.HandleSubdomain()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				nextCalled = true
			}))).ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.False(t, nextCalled)
			require.Equal(t, []string{previewCSP}, rec.Header().Values("Content-Security-Policy"))
			require.Equal(t, previewHost, rec.Body.String())
		})

		t.Run("UnauthorizedPassesSessionCookieToProvider", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			var issued workspaceapps.IssueTokenRequest
			provider := &fakeSignedTokenProvider{
				issue: func(rw http.ResponseWriter, req workspaceapps.IssueTokenRequest) {
					issued = req
					rw.WriteHeader(http.StatusUnauthorized)
				},
			}
			srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
				Logger:              testutil.Logger(t),
				DashboardURL:        dashboardURL,
				AccessURL:           dashboardURL,
				Hostname:            previewPattern,
				HostnameRegex:       hostnameRegex,
				PreviewHosts:        hosting,
				RealIPConfig:        trustedProxy,
				SignedTokenProvider: provider,
				AgentProvider:       &fakeAgentProvider{upstream: upstream},
			})

			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://internal.local/", nil)
			req.Host = "internal.local"
			req.RemoteAddr = "10.0.0.1:1234"
			req.Header.Set("Sec-Fetch-Dest", "iframe")
			req.Header.Set(httpapi.XForwardedHostHeader, previewHost)
			req.AddCookie(&http.Cookie{Name: previewhost.HostSessionCookieName, Value: "mismatched-session"})
			nextCalled := false
			rec := httptest.NewRecorder()
			httpmw.ExtractRealIP(srv.RealIPConfig)(srv.HandleSubdomain()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				nextCalled = true
			}))).ServeHTTP(rec, req)

			require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
			require.False(t, nextCalled)
			require.Equal(t, 1, provider.issueCalls)
			require.Equal(t, "mismatched-session", issued.SessionToken)
			require.Equal(t, []string{previewCSP}, rec.Header().Values("Content-Security-Policy"))
		})
	})

	t.Run("PreviewCookieRejectedOnNonPreviewRoutes", func(t *testing.T) {
		t.Parallel()
		httpDashboardURL, err := url.Parse("http://dashboard.test.coder.com")
		require.NoError(t, err)
		httpHosting, err := previewhost.Strict(previewPattern, httpDashboardURL, httpDashboardURL)
		require.NoError(t, err)

		for _, tc := range []struct {
			name       string
			accessURL  *url.URL
			hosting    *previewhost.Hosts
			xfh        string
			cookieName string
			wantStatus int
			wantNext   bool
			wantIssue  int
		}{
			{
				name:       "HostPrefixedToRegularApp",
				accessURL:  dashboardURL,
				hosting:    hosting,
				xfh:        "app--workspace--user--apps.test.coder.com",
				cookieName: previewhost.HostSessionCookieName,
				wantStatus: http.StatusForbidden,
			},
			{
				name:       "HostPrefixedToDashboardPassesThrough",
				accessURL:  dashboardURL,
				hosting:    hosting,
				xfh:        "dashboard.test.coder.com",
				cookieName: previewhost.HostSessionCookieName,
				wantStatus: http.StatusNoContent,
				wantNext:   true,
			},
			{
				name:       "HostPrefixedWithoutHosting",
				accessURL:  dashboardURL,
				xfh:        "app--workspace--user--apps.test.coder.com",
				cookieName: previewhost.HostSessionCookieName,
				wantStatus: http.StatusForbidden,
			},
			{
				// An unprefixed cookie can be tossed via Domain on HTTPS or HTTP;
				// it must not lock out legitimate app or dashboard requests.
				name:       "UnprefixedCookieIgnoredOnHTTPS",
				accessURL:  dashboardURL,
				hosting:    hosting,
				xfh:        "app--workspace--user--apps.test.coder.com",
				cookieName: codersdk.PreviewSessionTokenCookie,
				wantStatus: http.StatusUnauthorized,
				wantIssue:  1,
			},
			{
				name:       "UnprefixedCookieIgnoredOnHTTP",
				accessURL:  httpDashboardURL,
				hosting:    httpHosting,
				xfh:        "app--workspace--user--apps.test.coder.com",
				cookieName: codersdk.PreviewSessionTokenCookie,
				wantStatus: http.StatusUnauthorized,
				wantIssue:  1,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitShort)
				provider := &fakeSignedTokenProvider{
					issue: func(rw http.ResponseWriter, _ workspaceapps.IssueTokenRequest) {
						rw.WriteHeader(http.StatusUnauthorized)
					},
				}
				srv := workspaceapps.NewServer(workspaceapps.ServerOptions{
					Logger:              testutil.Logger(t),
					DashboardURL:        tc.accessURL,
					AccessURL:           tc.accessURL,
					Hostname:            previewPattern,
					HostnameRegex:       hostnameRegex,
					PreviewHosts:        tc.hosting,
					RealIPConfig:        trustedProxy,
					SignedTokenProvider: provider,
				})

				// Simulate a Host-rewriting reverse proxy forwarding a preview's
				// host-only session cookie with a spoofed X-Forwarded-Host.
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, tc.accessURL.Scheme+"://internal.local/", nil)
				req.Host = "internal.local"
				req.RemoteAddr = "10.0.0.1:1234"
				req.Header.Set(httpapi.XForwardedHostHeader, tc.xfh)
				req.AddCookie(&http.Cookie{Name: tc.cookieName, Value: "session"})
				nextCalled := false
				rec := httptest.NewRecorder()
				srv.HandleSubdomain()(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
					nextCalled = true
					rw.WriteHeader(http.StatusNoContent)
				})).ServeHTTP(rec, req)

				require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
				require.Equal(t, tc.wantNext, nextCalled)
				require.Equal(t, tc.wantIssue, provider.issueCalls)
			})
		}
	})
}
