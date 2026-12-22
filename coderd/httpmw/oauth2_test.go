package httpmw_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/promoauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type testOAuth2Provider struct {
	t        testing.TB
	authOpts []oauth2.AuthCodeOption
}

func (p *testOAuth2Provider) AuthCodeURL(state string, opts ...oauth2.AuthCodeOption) string {
	assert.EqualValues(p.t, p.authOpts, opts)
	return "?state=" + url.QueryEscape(state)
}

func (*testOAuth2Provider) Exchange(_ context.Context, _ string, _ ...oauth2.AuthCodeOption) (*oauth2.Token, error) {
	return &oauth2.Token{
		AccessToken: "hello",
	}, nil
}

func (*testOAuth2Provider) TokenSource(_ context.Context, _ *oauth2.Token) oauth2.TokenSource {
	return nil
}

func newTestOAuth2Provider(t testing.TB, opts ...oauth2.AuthCodeOption) *testOAuth2Provider {
	return &testOAuth2Provider{
		t:        t,
		authOpts: opts,
	}
}

// nolint:bodyclose
func TestOAuth2(t *testing.T) {
	t.Parallel()
	t.Run("NotSetup", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "/", nil)
		res := httptest.NewRecorder()
		httpmw.ExtractOAuth2(nil, nil, codersdk.HTTPCookieConfig{}, nil, nil)(nil).ServeHTTP(res, req)
		require.Equal(t, http.StatusBadRequest, res.Result().StatusCode)
	})
	t.Run("RedirectWithoutCode", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "/?redirect="+url.QueryEscape("/dashboard"), nil)
		res := httptest.NewRecorder()
		tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline)
		httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{}, nil, nil)(nil).ServeHTTP(res, req)
		location := res.Header().Get("Location")
		if !assert.NotEmpty(t, location) {
			return
		}
		require.Len(t, res.Result().Cookies(), 2)
		cookie := res.Result().Cookies()[1]
		require.Equal(t, "/dashboard", cookie.Value)
	})
	t.Run("OnlyPathBaseRedirect", func(t *testing.T) {
		t.Parallel()
		// Construct a URI to a potentially malicious
		// site and assert that we omit the host
		// when redirecting the request.
		uri := &url.URL{
			Scheme:   "https",
			Host:     "some.bad.domain.com",
			Path:     "/sadf/asdfasdf",
			RawQuery: "foo=hello&bar=world",
		}
		expectedValue := uri.Path + "?" + uri.RawQuery
		req := httptest.NewRequest("GET", "/?redirect="+url.QueryEscape(uri.String()), nil)
		res := httptest.NewRecorder()
		tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline)
		httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{}, nil, nil)(nil).ServeHTTP(res, req)
		location := res.Header().Get("Location")
		if !assert.NotEmpty(t, location) {
			return
		}
		require.Len(t, res.Result().Cookies(), 2)
		cookie := res.Result().Cookies()[1]
		require.Equal(t, expectedValue, cookie.Value)
	})

	t.Run("NoState", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "/?code=something", nil)
		res := httptest.NewRecorder()
		tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline)
		httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{}, nil, nil)(nil).ServeHTTP(res, req)
		require.Equal(t, http.StatusBadRequest, res.Result().StatusCode)
	})
	t.Run("NoStateCookie", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "/?code=something&state=test", nil)
		res := httptest.NewRecorder()
		tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline)
		httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{}, nil, nil)(nil).ServeHTTP(res, req)
		require.Equal(t, http.StatusUnauthorized, res.Result().StatusCode)
	})
	t.Run("MismatchedState", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "/?code=something&state=test", nil)
		req.AddCookie(&http.Cookie{
			Name:  codersdk.OAuth2StateCookie,
			Value: "mismatch",
		})
		res := httptest.NewRecorder()
		tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline)
		httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{}, nil, nil)(nil).ServeHTTP(res, req)
		require.Equal(t, http.StatusUnauthorized, res.Result().StatusCode)
	})
	t.Run("ExchangeCodeAndState", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "/?code=test&state=something", nil)
		req.AddCookie(&http.Cookie{
			Name:  codersdk.OAuth2StateCookie,
			Value: "something",
		})
		req.AddCookie(&http.Cookie{
			Name:  "oauth_redirect",
			Value: "/dashboard",
		})
		res := httptest.NewRecorder()
		tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline)
		httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{}, nil, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			state := httpmw.OAuth2(r)
			require.Equal(t, "/dashboard", state.Redirect)
		})).ServeHTTP(res, req)
	})
	t.Run("CustomAuthCodeOptions", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest("GET", "/?redirect="+url.QueryEscape("/dashboard"), nil)
		res := httptest.NewRecorder()
		tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("foo", "bar"))
		authOpts := map[string]string{"foo": "bar"}
		httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{}, authOpts, nil)(nil).ServeHTTP(res, req)
		location := res.Header().Get("Location")
		// Ideally we would also assert that the location contains the query params
		// we set in the auth URL but this would essentially be testing the oauth2 package.
		// testOAuth2Provider does this job for us.
		require.NotEmpty(t, location)
	})
	t.Run("MergeStateRedirect", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			mergeState string
			opts       []httpmw.ExtractOAuth2Option
			wantState  bool
		}{
			{
				name:       "Allowed",
				mergeState: httpmw.OAuth2MergeStatePrefix + testutil.GetRandomName(t),
				opts:       []httpmw.ExtractOAuth2Option{httpmw.WithOAuth2MergeState()},
				wantState:  true,
			},
			{
				name:       "AllowedMissingPrefix",
				mergeState: testutil.GetRandomName(t),
				opts:       []httpmw.ExtractOAuth2Option{httpmw.WithOAuth2MergeState()},
			},
			{
				name:       "NotAllowed",
				mergeState: httpmw.OAuth2MergeStatePrefix + testutil.GetRandomName(t),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				req := httptest.NewRequest("GET", "/?oidc_merge_state="+url.QueryEscape(tc.mergeState)+"&redirect="+url.QueryEscape("/dashboard"), nil)
				res := httptest.NewRecorder()
				tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline)
				httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{
					Secure:   true,
					SameSite: "none",
				}, nil, nil, tc.opts...)(nil).ServeHTTP(res, req)
				require.Equal(t, http.StatusTemporaryRedirect, res.Result().StatusCode)

				var stateCookie *http.Cookie
				for _, cookie := range res.Result().Cookies() {
					if cookie.Name == codersdk.OAuth2StateCookie {
						stateCookie = cookie
					}
				}
				require.NotNil(t, stateCookie, "expected state cookie")
				require.True(t, stateCookie.Secure, "cookie set to secure")
				require.Equal(t, http.SameSiteNoneMode, stateCookie.SameSite, "same-site = none")
				if tc.wantState {
					require.Equal(t, tc.mergeState, stateCookie.Value)
				} else {
					require.NotEqual(t, tc.mergeState, stateCookie.Value)
					require.NotEmpty(t, stateCookie.Value)
				}
			})
		}
	})
	// The state cookie is shared by every OAuth2 route, so a callback can
	// receive a merge state with a matching cookie set by another route.
	t.Run("MergeStateCallback", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			opts     []httpmw.ExtractOAuth2Option
			wantCode int
		}{
			{
				name:     "Allowed",
				opts:     []httpmw.ExtractOAuth2Option{httpmw.WithOAuth2MergeState()},
				wantCode: http.StatusOK,
			},
			{
				name:     "NotAllowed",
				wantCode: http.StatusUnauthorized,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				state := httpmw.OAuth2MergeStatePrefix + testutil.GetRandomName(t)
				req := httptest.NewRequest("GET", "/?code=test&state="+url.QueryEscape(state), nil)
				req.AddCookie(&http.Cookie{
					Name:  codersdk.OAuth2StateCookie,
					Value: state,
				})
				res := httptest.NewRecorder()
				tp := newTestOAuth2Provider(t, oauth2.AccessTypeOffline)
				httpmw.ExtractOAuth2(tp, nil, codersdk.HTTPCookieConfig{}, nil, nil, tc.opts...)(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
					require.Equal(t, state, httpmw.OAuth2(r).StateString)
					rw.WriteHeader(http.StatusOK)
				})).ServeHTTP(res, req)
				require.Equal(t, tc.wantCode, res.Result().StatusCode)
			})
		}
	})
}

type callbackProvider struct {
	err error
}

func (*callbackProvider) AuthCodeURL(string, ...oauth2.AuthCodeOption) string {
	return ""
}

func (p *callbackProvider) Exchange(context.Context, string, ...oauth2.AuthCodeOption) (*oauth2.Token, error) {
	if p.err != nil {
		return nil, p.err
	}
	return &oauth2.Token{AccessToken: "hello"}, nil
}

func (*callbackProvider) TokenSource(context.Context, *oauth2.Token) oauth2.TokenSource {
	return nil
}

// flowCookies are the cookies the redirect leg of ExtractOAuth2 sets for one
// authorization flow.
var flowCookies = []string{
	codersdk.OAuth2StateCookie,
	codersdk.OAuth2RedirectCookie,
	codersdk.OAuth2PKCEVerifier,
}

//nolint:bodyclose // ResponseRecorder.Result bodies are in-memory and need no close.
func TestOAuth2CallbackFlowCookies(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		query       string
		exchangeErr error
		deviceFlow  bool
		wantStatus  int
		wantCleared bool
	}{
		{
			name:        "Success",
			query:       "code=test&state=s",
			wantStatus:  http.StatusOK,
			wantCleared: true,
		},
		{
			name:        "ProviderError",
			query:       "error=access_denied&state=s",
			wantStatus:  http.StatusBadRequest,
			wantCleared: true,
		},
		{
			name:        "ExchangeFails",
			query:       "code=test&state=s",
			exchangeErr: xerrors.New("invalid_grant"),
			wantStatus:  http.StatusInternalServerError,
			wantCleared: true,
		},
		{
			name:        "DeviceFlowSuccess",
			query:       "code=test&state=s",
			deviceFlow:  true,
			wantStatus:  http.StatusOK,
			wantCleared: true,
		},
		{
			name:        "DeviceFlowPending",
			query:       "code=test&state=s",
			exchangeErr: xerrors.New("authorization_pending"),
			deviceFlow:  true,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "DeviceFlowSlowDown",
			query:       "code=test&state=s",
			exchangeErr: xerrors.New("slow_down"),
			deviceFlow:  true,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "DeviceFlowExchangeFails",
			query:       "code=test&state=s",
			exchangeErr: xerrors.New("connection reset by peer"),
			deviceFlow:  true,
			wantStatus:  http.StatusInternalServerError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest("GET", "/?"+tc.query, nil)
			for _, name := range flowCookies {
				req.AddCookie(&http.Cookie{Name: name, Value: "s"})
			}
			var opts []httpmw.ExtractOAuth2Option
			if tc.deviceFlow {
				opts = append(opts, httpmw.WithOAuth2DeviceFlow())
			}
			res := httptest.NewRecorder()
			httpmw.ExtractOAuth2(&callbackProvider{err: tc.exchangeErr}, nil, codersdk.HTTPCookieConfig{}, nil, nil, opts...)(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				rw.WriteHeader(http.StatusOK)
			})).ServeHTTP(res, req)
			require.Equal(t, tc.wantStatus, res.Result().StatusCode)

			if !tc.wantCleared {
				require.Empty(t, res.Result().Cookies())
				return
			}
			expired := make(map[string]bool)
			for _, cookie := range res.Result().Cookies() {
				if cookie.MaxAge < 0 {
					expired[cookie.Name] = true
				}
			}
			for _, name := range flowCookies {
				require.True(t, expired[name], "cookie %q must be expired", name)
			}
		})
	}
}

// TestOAuth2HostPrefixFlowCookies runs the redirect and callback legs with
// host prefix cookies enabled.
//
//nolint:bodyclose // ResponseRecorder.Result bodies are in-memory and need no close.
func TestOAuth2HostPrefixFlowCookies(t *testing.T) {
	t.Parallel()

	const host = "coder.example.com"
	const callbackPath = "/api/v2/users/oidc/callback"
	cfg := codersdk.HTTPCookieConfig{EnableHostPrefix: true, Secure: true}
	var exchangeOpts []oauth2.AuthCodeOption
	tp := &exchangeAssertingProvider{
		t: t,
		onExchange: func(opts []oauth2.AuthCodeOption) {
			exchangeOpts = opts
		},
	}
	var gotState httpmw.OAuth2State
	handler := cfg.Middleware(httpmw.ExtractOAuth2(tp, nil, cfg, nil,
		[]promoauth.Oauth2PKCEChallengeMethod{promoauth.PKCEChallengeMethodSha256})(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		gotState = httpmw.OAuth2(r)
		rw.WriteHeader(http.StatusOK)
	})))

	req := httptest.NewRequest("GET", callbackPath+"?redirect="+url.QueryEscape("/dashboard"), nil)
	req.Host = host
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	require.Equal(t, http.StatusTemporaryRedirect, res.Result().StatusCode)

	set := make(map[string]*http.Cookie)
	for _, c := range res.Result().Cookies() {
		set[c.Name] = c
	}
	require.Len(t, set, len(flowCookies))
	for _, name := range flowCookies {
		c, ok := set["__Host-"+name]
		require.True(t, ok, "cookie %q must be set with the __Host- prefix", name)
		require.True(t, c.Secure, "cookie %q must be secure", name)
	}
	state := set["__Host-"+codersdk.OAuth2StateCookie].Value
	verifier := set["__Host-"+codersdk.OAuth2PKCEVerifier].Value

	// An unprefixed state cookie, as left from before the host prefix was
	// enabled, must be ignored.
	// It is sent first because r.Cookie returns the first match.
	req = httptest.NewRequest("GET", callbackPath+"?code=test&state="+url.QueryEscape(state), nil)
	req.Host = host
	req.AddCookie(&http.Cookie{Name: codersdk.OAuth2StateCookie, Value: "other-state"})
	for _, c := range res.Result().Cookies() {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	require.Equal(t, http.StatusOK, res.Result().StatusCode)
	require.Equal(t, state, gotState.StateString)
	require.Equal(t, "/dashboard", gotState.Redirect)
	require.Contains(t, exchangeOpts, oauth2.VerifierOption(verifier))
}

// exchangeAssertingProvider is a test OAuth2 provider that captures the
// options passed to Exchange so the test can assert on them.
type exchangeAssertingProvider struct {
	t          testing.TB
	onExchange func(opts []oauth2.AuthCodeOption)
}

func (*exchangeAssertingProvider) AuthCodeURL(state string, _ ...oauth2.AuthCodeOption) string {
	return "?state=" + url.QueryEscape(state)
}

func (p *exchangeAssertingProvider) Exchange(_ context.Context, _ string, opts ...oauth2.AuthCodeOption) (*oauth2.Token, error) {
	if p.onExchange != nil {
		p.onExchange(opts)
	}
	return &oauth2.Token{AccessToken: "hello"}, nil
}

func (*exchangeAssertingProvider) TokenSource(_ context.Context, _ *oauth2.Token) oauth2.TokenSource {
	return nil
}
