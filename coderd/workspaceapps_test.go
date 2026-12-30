package coderd_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/cryptokeys"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/coderd/workspaceapps"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestGetAppHost(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		accessURL   string
		appHostname string
		expected    string
	}{
		{
			name:        "OK",
			accessURL:   "https://test.coder.com",
			appHostname: "*.test.coder.com",
			expected:    "*.test.coder.com",
		},
		{
			name:        "None",
			accessURL:   "https://test.coder.com",
			appHostname: "",
			expected:    "",
		},
		{
			name:        "OKWithPort",
			accessURL:   "https://test.coder.com:8443",
			appHostname: "*.test.coder.com",
			expected:    "*.test.coder.com:8443",
		},
		{
			name:        "OKWithSuffix",
			accessURL:   "https://test.coder.com:8443",
			appHostname: "*--suffix.test.coder.com",
			expected:    "*--suffix.test.coder.com:8443",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			accessURL, err := url.Parse(c.accessURL)
			require.NoError(t, err)

			client := coderdtest.New(t, &coderdtest.Options{
				AccessURL:   accessURL,
				AppHostname: c.appHostname,
			})

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			// Should not leak to unauthenticated users.
			host, err := client.AppHost(ctx)
			require.Error(t, err)
			require.Equal(t, "", host.Host)

			_ = coderdtest.CreateFirstUser(t, client)
			host, err = client.AppHost(ctx)
			require.NoError(t, err)
			require.Equal(t, c.expected, host.Host)
		})
	}
}

func TestWorkspaceApplicationAuth(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		accessURL        string
		appHostname      string
		proxyURL         string
		proxyAppHostname string
		// otherProxyAppHostname adds a second proxy, inserted before the
		// first if otherProxyFirst is set, to show that the row order does
		// not decide which proxy a host belongs to.
		otherProxyAppHostname string
		otherProxyFirst       bool

		redirectURI    string
		expectRedirect string
		// expectSignInHost is the host auth-redirect sends the payload to.
		// It is empty when the payload goes to expectRedirect itself.
		expectSignInHost string
	}{
		{
			name:             "OK",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://something.test.coder.com",
			expectRedirect:   "https://something.test.coder.com",
			expectSignInHost: "coder-signin.test.coder.com",
		},
		{
			name:             "ProxyPathOK",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://proxy.test.coder.com/path",
			expectRedirect:   "https://proxy.test.coder.com/path",
		},
		{
			name:             "RejectProxyAccessURLPrefix",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://proxy.test.coder/path",
			expectRedirect:   "",
		},
		{
			name:             "ProxySubdomainOK",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://something.proxy.test.coder.com/path?yeah=true",
			expectRedirect:   "https://something.proxy.test.coder.com/path?yeah=true",
			expectSignInHost: "coder-signin.proxy.test.coder.com",
		},
		{
			name:             "ProxySubdomainSuffixOK",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*--suffix.proxy.test.coder.com",
			redirectURI:      "https://something--suffix.proxy.test.coder.com/",
			expectRedirect:   "https://something--suffix.proxy.test.coder.com/",
			expectSignInHost: "coder-signin--suffix.proxy.test.coder.com",
		},
		{
			name:             "NormalizeSchemePrimaryAppHostname",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "http://x.test.coder.com",
			expectRedirect:   "https://x.test.coder.com",
			expectSignInHost: "coder-signin.test.coder.com",
		},
		{
			name:             "NormalizeSchemeProxyAppHostname",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "http://x.proxy.test.coder.com",
			expectRedirect:   "https://x.proxy.test.coder.com",
			expectSignInHost: "coder-signin.proxy.test.coder.com",
		},
		// The sign-in host's port comes from the configuration, never from
		// the redirect URI.
		{
			name:             "SignInPortIgnoresRedirectPort",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://something.test.coder.com:8443/",
			expectRedirect:   "https://something.test.coder.com:8443/",
			expectSignInHost: "coder-signin.test.coder.com",
		},
		{
			name:             "SignInPortFromAccessURL",
			accessURL:        "https://test.coder.com:8443",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://something.test.coder.com:9999/",
			expectRedirect:   "https://something.test.coder.com:9999/",
			expectSignInHost: "coder-signin.test.coder.com:8443",
		},
		{
			name:             "ProxyWildcardPort",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com:8443",
			redirectURI:      "https://something.proxy.test.coder.com:9999/",
			expectRedirect:   "https://something.proxy.test.coder.com:9999/",
			expectSignInHost: "coder-signin.proxy.test.coder.com:8443",
		},
		{
			name:             "ProxyPathPortFromAccessURL",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com:8443",
			proxyAppHostname: "*.proxy.test.coder.com",
			// Only the path and query are taken from the redirect URI.
			redirectURI:    "https://user@proxy.test.coder.com:9999/path#fragment",
			expectRedirect: "https://proxy.test.coder.com:8443/path",
		},
		// Proxy wildcards under the primary wildcard sign in on the proxy,
		// whatever the case or port of the proxy's wildcard.
		{
			name:             "ProxyWildcardMixedCase",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://sydney.test.coder.com",
			proxyAppHostname: "*--Sydney.test.coder.com",
			redirectURI:      "https://app--ws--user--sydney.test.coder.com/",
			expectRedirect:   "https://app--ws--user--sydney.test.coder.com/",
			expectSignInHost: "coder-signin--sydney.test.coder.com",
		},
		{
			name:             "ProxyWildcardUppercaseRequestHost",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://sydney.test.coder.com",
			proxyAppHostname: "*--sydney.test.coder.com",
			redirectURI:      "https://app--ws--user--SYDNEY.test.coder.com/",
			expectRedirect:   "https://app--ws--user--SYDNEY.test.coder.com/",
			expectSignInHost: "coder-signin--sydney.test.coder.com",
		},
		{
			name:             "PrimaryUppercaseRequestHost",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://Something.Test.Coder.com/",
			expectRedirect:   "https://Something.Test.Coder.com/",
			expectSignInHost: "coder-signin.test.coder.com",
		},
		{
			name:             "ProxyWildcardPortUnderPrimary",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://sydney.test.coder.com:8443",
			proxyAppHostname: "*--sydney.test.coder.com:8443",
			redirectURI:      "https://app--ws--user--sydney.test.coder.com:8443/",
			expectRedirect:   "https://app--ws--user--sydney.test.coder.com:8443/",
			expectSignInHost: "coder-signin--sydney.test.coder.com:8443",
		},
		// A host matches the wildcard of the proxy that serves it, not of
		// another proxy whose wildcard contains it.
		{
			name:                  "NestedProxyOuterFirst",
			accessURL:             "https://test.coder.com",
			appHostname:           "*.test.coder.com",
			proxyURL:              "https://eu.proxy.test.coder.com",
			proxyAppHostname:      "*.eu.proxy.test.coder.com",
			otherProxyAppHostname: "*.proxy.test.coder.com",
			otherProxyFirst:       true,
			redirectURI:           "https://app.eu.proxy.test.coder.com/",
			expectRedirect:        "https://app.eu.proxy.test.coder.com/",
			expectSignInHost:      "coder-signin.eu.proxy.test.coder.com",
		},
		{
			name:                  "NestedProxyInnerFirst",
			accessURL:             "https://test.coder.com",
			appHostname:           "*.test.coder.com",
			proxyURL:              "https://eu.proxy.test.coder.com",
			proxyAppHostname:      "*.eu.proxy.test.coder.com",
			otherProxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:           "https://app.eu.proxy.test.coder.com/",
			expectRedirect:        "https://app.eu.proxy.test.coder.com/",
			expectSignInHost:      "coder-signin.eu.proxy.test.coder.com",
		},
		// When two proxy wildcards match a host, the more specific one wins.
		{
			name:                  "OverlappingProxyBroadFirst",
			accessURL:             "https://test.coder.com",
			appHostname:           "*.test.coder.com",
			proxyURL:              "https://eu.proxy.test.coder.com",
			proxyAppHostname:      "*-eu.proxy.test.coder.com",
			otherProxyAppHostname: "*.proxy.test.coder.com",
			otherProxyFirst:       true,
			redirectURI:           "https://app-eu.proxy.test.coder.com/",
			expectRedirect:        "https://app-eu.proxy.test.coder.com/",
			expectSignInHost:      "coder-signin-eu.proxy.test.coder.com",
		},
		{
			name:                  "OverlappingProxySpecificFirst",
			accessURL:             "https://test.coder.com",
			appHostname:           "*.test.coder.com",
			proxyURL:              "https://eu.proxy.test.coder.com",
			proxyAppHostname:      "*-eu.proxy.test.coder.com",
			otherProxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:           "https://app-eu.proxy.test.coder.com/",
			expectRedirect:        "https://app-eu.proxy.test.coder.com/",
			expectSignInHost:      "coder-signin-eu.proxy.test.coder.com",
		},
		// Between a proxy wildcard and the primary wildcard, the more
		// specific one wins, and the primary wins a tie.
		{
			name:             "PrimaryMoreSpecificThanProxy",
			accessURL:        "https://test.coder.com",
			appHostname:      "*--apps.test.coder.com",
			proxyURL:         "http://proxy.test.coder.com",
			proxyAppHostname: "*.test.coder.com",
			redirectURI:      "https://x--apps.test.coder.com/",
			expectRedirect:   "https://x--apps.test.coder.com/",
			expectSignInHost: "coder-signin--apps.test.coder.com",
		},
		{
			name:             "PrimaryWinsEqualWildcard",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "http://proxy.test.coder.com",
			proxyAppHostname: "*.test.coder.com",
			redirectURI:      "https://x.test.coder.com/",
			expectRedirect:   "https://x.test.coder.com/",
			expectSignInHost: "coder-signin.test.coder.com",
		},
		{
			name:             "RejectSignInHost",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://Coder-SignIn.test.coder.com/",
			expectRedirect:   "",
		},
		{
			name:             "RejectProxySignInHost",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://coder-signin.proxy.test.coder.com/",
			expectRedirect:   "",
		},
		{
			name:             "RejectLogoutHost",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://coder-logout.test.coder.com/",
			expectRedirect:   "",
		},
		{
			name:             "NoneError",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "",
			expectRedirect:   "",
		},
		{
			name:             "PrimaryAccessURLError",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://test.coder.com/",
			expectRedirect:   "",
		},
		{
			name:             "OtherError",
			accessURL:        "https://test.coder.com",
			appHostname:      "*.test.coder.com",
			proxyURL:         "https://proxy.test.coder.com",
			proxyAppHostname: "*.proxy.test.coder.com",
			redirectURI:      "https://example.com/",
			expectRedirect:   "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitMedium)
			logger := testutil.Logger(t)
			accessURL, err := url.Parse(c.accessURL)
			require.NoError(t, err)

			db, ps := dbtestutil.NewDB(t)
			fetcher := &cryptokeys.DBFetcher{
				DB: db,
			}

			kc, err := cryptokeys.NewEncryptionCache(ctx, logger, fetcher, codersdk.CryptoKeyFeatureWorkspaceAppsAPIKey)
			require.NoError(t, err)

			clock := quartz.NewMock(t)

			client := coderdtest.New(t, &coderdtest.Options{
				AccessURL:             accessURL,
				AppHostname:           c.appHostname,
				Database:              db,
				Pubsub:                ps,
				APIKeyEncryptionCache: kc,
				Clock:                 clock,
			})
			_ = coderdtest.CreateFirstUser(t, client)

			// Disable redirects.
			client.HTTPClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			}

			insertOtherProxy := func() {
				if c.otherProxyAppHostname != "" {
					_, _ = dbgen.WorkspaceProxy(t, db, database.WorkspaceProxy{
						Url:              "https://other.test.coder.com",
						WildcardHostname: c.otherProxyAppHostname,
					})
				}
			}
			if c.otherProxyFirst {
				insertOtherProxy()
			}
			_, _ = dbgen.WorkspaceProxy(t, db, database.WorkspaceProxy{
				Url:              c.proxyURL,
				WildcardHostname: c.proxyAppHostname,
			})
			if !c.otherProxyFirst {
				insertOtherProxy()
			}

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := client.Request(ctx, http.MethodGet, "/api/v2/applications/auth-redirect", nil, func(req *http.Request) {
				q := req.URL.Query()
				q.Set("redirect_uri", c.redirectURI)
				req.URL.RawQuery = q.Encode()
			})
			require.NoError(t, err)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusSeeOther {
				err = codersdk.ReadBodyAsError(resp)
				if c.expectRedirect == "" {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				return
			}
			if c.expectRedirect == "" {
				t.Fatal("expected a failure but got a success")
			}

			loc, err := resp.Location()
			require.NoError(t, err)
			q := loc.Query()

			// Verify the API key is set.
			encryptedAPIKey := loc.Query().Get(appurl.SubdomainProxyAPIKeyParam)
			require.NotEmpty(t, encryptedAPIKey, "no API key was set in the query parameters")
			q.Del(appurl.SubdomainProxyAPIKeyParam)
			loc.RawQuery = q.Encode()

			if c.expectSignInHost != "" {
				// Subdomain apps sign in on the sign-in host, which then
				// sends the browser to the app.
				require.Equal(t, "https://"+c.expectSignInHost+"/", loc.String())

				var payload workspaceapps.AppSignInPayload
				err = jwtutils.Decrypt(ctx, kc, encryptedAPIKey, &payload, jwtutils.WithDecryptExpected(jwt.Expected{
					Time: clock.Now(),
				}))
				require.NoError(t, err)
				require.Equal(t, c.expectSignInHost, payload.Host)
				require.Equal(t, c.expectRedirect, payload.RedirectURI)
				require.NotEmpty(t, payload.ID)
				return
			}

			// Strip the API key from the actual redirect URI and compare.
			require.Equal(t, c.expectRedirect, loc.String())

			var token workspaceapps.EncryptedAPIKeyPayload
			err = jwtutils.Decrypt(ctx, kc, encryptedAPIKey, &token, jwtutils.WithDecryptExpected(jwt.Expected{
				Time:        clock.Now(),
				AnyAudience: jwt.Audience{"wsproxy"},
				Issuer:      "coderd",
			}))
			require.NoError(t, err)
			require.Equal(t, jwt.NewNumericDate(clock.Now().Add(time.Minute)), token.Expiry)
			require.Equal(t, jwt.NewNumericDate(clock.Now().Add(-time.Minute)), token.NotBefore)
			require.Equal(t, loc.Host, token.Host)
			require.NotEmpty(t, token.ID)
		})
	}
}

// The reconnecting PTY token endpoint accepts a proxy's access URL but not its
// wildcard app hosts.
func TestValidWorkspaceAppHostnameProxyWildcard(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	_, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{Database: db, Pubsub: ps})
	_, _ = dbgen.WorkspaceProxy(t, db, database.WorkspaceProxy{
		Url:              "https://proxy.test.coder.com",
		WildcardHostname: "*.proxy.test.coder.com",
	})

	for _, allowWildcard := range []bool{false, true} {
		scheme, err := api.ValidWorkspaceAppHostname(ctx, "app.proxy.test.coder.com", coderd.ValidWorkspaceAppHostnameOpts{
			AllowProxyAccessURL: true,
			AllowProxyWildcard:  allowWildcard,
		})
		require.NoError(t, err)
		require.Equal(t, allowWildcard, scheme == "https", "allow wildcard %t gave scheme %q", allowWildcard, scheme)
	}
}

func TestWorkspaceApplicationAuthOAuth2Expiry(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, pubsub := dbtestutil.NewDB(t)
	accessURL, err := url.Parse("https://test.coder.com")
	require.NoError(t, err)
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database: db, Pubsub: pubsub, AccessURL: accessURL, AppHostname: "*.test.coder.com",
	})
	user := coderdtest.CreateFirstUser(t, client)
	app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{})
	parent, token := dbgen.APIKey(t, db, database.APIKey{
		UserID:          user.UserID,
		LoginType:       database.LoginTypeOAuth2ProviderApp,
		ExpiresAt:       time.Now().Add(30 * time.Minute),
		LifetimeSeconds: 86400,
	})
	dbgen.OAuth2ProviderAppToken(t, db, database.OAuth2ProviderAppToken{
		AppID: app.ID, APIKeyID: parent.ID, UserID: user.UserID,
	})
	caller := codersdk.New(client.URL, codersdk.WithSessionToken(token))
	caller.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// Repeated sign-ins must not collide on the per-user token name.
	for range 2 {
		resp, err := caller.Request(ctx, http.MethodGet, "/api/v2/applications/auth-redirect", nil,
			codersdk.WithQueryParam("redirect_uri", "https://app.test.coder.com"))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusSeeOther, resp.StatusCode)
		loc, err := resp.Location()
		require.NoError(t, err)
		var payload workspaceapps.AppSignInPayload
		err = jwtutils.Decrypt(ctx, api.AppEncryptionKeyCache, loc.Query().Get(appurl.SubdomainProxyAPIKeyParam), &payload)
		require.NoError(t, err)

		// Use the key before checking its expiry. A sliding session would
		// renew for 24 hours instead of expiring with the parent.
		derived := codersdk.New(client.URL, codersdk.WithSessionToken(payload.APIKey))
		_, err = derived.AppHost(ctx)
		require.NoError(t, err)
		id, _, _ := strings.Cut(payload.APIKey, "-")
		key, err := db.GetAPIKeyByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, database.APIKeyScopes{database.ApiKeyScopeCoderApplicationConnect}, key.Scopes)
		require.Equal(t, parent.ExpiresAt, key.ExpiresAt)
	}
}

func TestWorkspaceApplicationAuthScoped(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	accessURL, err := url.Parse("https://test.coder.com")
	require.NoError(t, err)
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		AccessURL:   accessURL,
		AppHostname: "*.test.coder.com",
	})
	user := coderdtest.CreateFirstUser(t, client)

	allow := []codersdk.APIAllowListTarget{
		codersdk.AllowResourceTarget(codersdk.ResourceWorkspace, uuid.New()),
		codersdk.AllowTypeTarget(codersdk.ResourceApiKey),
	}
	authRedirect := func(scopes ...codersdk.APIKeyScope) int {
		token, err := client.CreateToken(ctx, codersdk.Me, codersdk.CreateTokenRequest{Scopes: scopes, AllowList: allow})
		require.NoError(t, err)
		scoped := codersdk.New(client.URL, codersdk.WithSessionToken(token.Key))
		scoped.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := scoped.Request(ctx, http.MethodGet, "/api/v2/applications/auth-redirect", nil, func(req *http.Request) {
			req.URL.RawQuery = url.Values{"redirect_uri": {"https://app.test.coder.com"}}.Encode()
		})
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	require.Equal(t, http.StatusNotFound, authRedirect(codersdk.APIKeyScopeApiKeyCreate))
	require.Equal(t, http.StatusSeeOther, authRedirect(codersdk.APIKeyScopeCoderWorkspacesAccess, codersdk.APIKeyScopeApiKeyCreate))
	// Unnamed token keys would collide on the per-user name index.
	require.Equal(t, http.StatusSeeOther, authRedirect(codersdk.APIKeyScopeCoderWorkspacesAccess, codersdk.APIKeyScopeApiKeyCreate))

	//nolint:gocritic // Reading the minted key back.
	keys, err := api.Database.GetAPIKeysByUserID(dbauthz.AsSystemRestricted(ctx), database.GetAPIKeysByUserIDParams{
		LoginType: database.LoginTypeToken,
		UserID:    user.UserID,
	})
	require.NoError(t, err)
	idx := slices.IndexFunc(keys, func(k database.APIKey) bool {
		return k.Scopes.Has(database.ApiKeyScopeCoderApplicationConnect)
	})
	require.NotEqual(t, -1, idx, "no application_connect key minted")
	key, err := client.APIKeyByID(ctx, codersdk.Me, keys[idx].ID)
	require.NoError(t, err)
	require.ElementsMatch(t, allow, key.AllowList)
}
