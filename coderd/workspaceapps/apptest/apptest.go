package apptest

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptrace"
	"net/http/httputil"
	"net/textproto"
	"net/url"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/workspaceapps"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
)

// Run runs the entire workspace app test suite against deployments minted
// by the provided factory.
//
// appHostIsPrimary is true if the app host is also the primary coder API
// server. This disables any tests that test API passthrough or rely on the
// app server not being the API server.
// nolint:revive
func Run(t *testing.T, appHostIsPrimary bool, factory DeploymentFactory) {
	setupProxyTest := func(t *testing.T, opts *DeploymentOptions) *Details {
		return setupProxyTestWithFactory(t, factory, opts)
	}
	// signInHost returns the sign-in host, with the port the dashboard links
	// subdomain apps with.
	signInHost := func(d *Details) string {
		wildcard := d.Options.AppHost
		if appHostIsPrimary {
			wildcard = appurl.SubdomainAppHost(wildcard, d.SDKClient.URL)
		}
		return appurl.SignInHost(wildcard)
	}

	t.Run("ReconnectingPTY", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			// This might be our implementation, or ConPTY itself.  It's
			// difficult to find extensive tests for it, so it seems like it
			// could be either.
			t.Skip("ConPTY appears to be inconsistent on Windows.")
		}

		t.Run("OK", func(t *testing.T) {
			t.Parallel()
			appDetails := setupProxyTest(t, nil)

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			// Run the test against the path app hostname since that's where the
			// reconnecting-pty proxy server we want to test is mounted.
			client := appDetails.AppClient(t)
			testReconnectingPTY(ctx, t, client, appDetails.Agent.ID, "")
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("SignedTokenQueryParameter", func(t *testing.T) {
			t.Parallel()

			if appHostIsPrimary {
				t.Skip("Tickets are not used for terminal requests on the primary.")
			}

			appDetails := setupProxyTest(t, nil)

			u := *appDetails.PathAppBaseURL
			if u.Scheme == "http" {
				u.Scheme = "ws"
			} else {
				u.Scheme = "wss"
			}
			u.Path = fmt.Sprintf("/api/v2/workspaceagents/%s/pty", appDetails.Agent.ID.String())

			ctx := testutil.Context(t, testutil.WaitLong)
			issueRes, err := appDetails.SDKClient.IssueReconnectingPTYSignedToken(ctx, codersdk.IssueReconnectingPTYSignedTokenRequest{
				URL:     u.String(),
				AgentID: appDetails.Agent.ID,
			})
			require.NoError(t, err)

			// Make an unauthenticated client.
			unauthedAppClient := codersdk.New(appDetails.AppClient(t).URL)
			testReconnectingPTY(ctx, t, unauthedAppClient, appDetails.Agent.ID, issueRes.SignedToken)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("Exited", func(t *testing.T) {
			t.Parallel()
			appDetails := setupProxyTest(t, nil)
			ctx := testutil.Context(t, testutil.WaitLong)

			client := appDetails.AppClient(t)
			u, err := client.URL.Parse(fmt.Sprintf("/api/v2/workspaceagents/%s/pty", appDetails.Agent.ID))
			require.NoError(t, err)
			q := u.Query()
			q.Set("reconnect", uuid.NewString())
			q.Set("command", "exit 3")
			// Only the buffered backend reports exit codes.
			q.Set("backend_type", "buffered")
			u.RawQuery = q.Encode()

			//nolint:bodyclose // The websocket owns the response body.
			conn, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{
				HTTPClient: client.HTTPClient,
				HTTPHeader: http.Header{
					codersdk.SessionTokenHeader: []string{client.SessionToken()},
				},
			})
			require.NoError(t, err)

			// Reads fail, and close the connection, once coderd closes it.
			for {
				_, _, err = conn.Read(ctx)
				if err != nil {
					break
				}
			}
			var closeErr websocket.CloseError
			require.ErrorAs(t, err, &closeErr)
			require.Equal(t, workspacesdk.ReconnectingPTYExitedCloseCode, closeErr.Code)
			require.Equal(t, "3", closeErr.Reason)
		})
	})

	t.Run("WorkspaceAppsProxyPath", func(t *testing.T) {
		t.Parallel()

		t.Run("Disabled", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, &DeploymentOptions{
				DisablePathApps: true,
			})

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, appDetails.PathAppURL(appDetails.Apps.Owner).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusForbidden, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Contains(t, string(body), "Path-based applications are disabled")
			// Even though path-based apps are disabled, the request should indicate
			// that the workspace was used.
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		// Path apps share one origin, so a visitor who reaches a path app
		// only through its sharing level may not register a service worker,
		// and no path app may widen a worker's scope beyond its path.
		t.Run("ServiceWorker", func(t *testing.T) {
			t.Parallel()

			for _, pathAppSharing := range []bool{false, true} {
				t.Run(fmt.Sprintf("PathAppSharing=%t", pathAppSharing), func(t *testing.T) {
					t.Parallel()

					appDetails := setupProxyTest(t, &DeploymentOptions{
						DangerousAllowPathAppSharing: pathAppSharing,
						headers:                      http.Header{"Service-Worker-Allowed": {"/"}},
					})
					ctx := testutil.Context(t, testutil.WaitLong)
					client := appDetails.AppClient(t)

					status, header := serviceWorkerScriptStatus(ctx, t, client, appDetails.PathAppURL(appDetails.Apps.Owner).String())
					require.Equal(t, http.StatusOK, status)
					require.Empty(t, header.Get("Service-Worker-Allowed"))

					// The owner may register one on a public path app too.
					publicURL := appDetails.PathAppURL(appDetails.Apps.Public).String()
					status, _ = serviceWorkerScriptStatus(ctx, t, client, publicURL)
					require.Equal(t, http.StatusOK, status)

					if pathAppSharing {
						userClient, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
						userAppClient := appDetails.AppClient(t)
						userAppClient.SetSessionToken(userClient.SessionToken())
						status, _ = serviceWorkerScriptStatus(ctx, t, userAppClient, publicURL)
						require.Equal(t, http.StatusForbidden, status)
					}
				})
			}
		})

		t.Run("LoginWithoutAuthOnPrimary", func(t *testing.T) {
			t.Parallel()

			if !appHostIsPrimary {
				t.Skip("This test only applies when testing apps on the primary.")
			}

			appDetails := setupProxyTest(t, nil)
			unauthedClient := appDetails.AppClient(t)
			unauthedClient.SetSessionToken("")

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.PathAppURL(appDetails.Apps.Owner).String()
			resp, err := requestWithRetries(ctx, t, unauthedClient, http.MethodGet, u, nil)
			require.NoError(t, err)
			defer resp.Body.Close()

			require.Equal(t, http.StatusSeeOther, resp.StatusCode)
			loc, err := resp.Location()
			require.NoError(t, err)
			require.True(t, loc.Query().Has("message"))
			require.True(t, loc.Query().Has("redirect"))
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("LoginWithoutAuthOnProxy", func(t *testing.T) {
			t.Parallel()

			if appHostIsPrimary {
				t.Skip("This test only applies when testing apps on workspace proxies.")
			}

			appDetails := setupProxyTest(t, nil)
			unauthedClient := appDetails.AppClient(t)
			unauthedClient.SetSessionToken("")

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.PathAppURL(appDetails.Apps.Owner)
			resp, err := requestWithRetries(ctx, t, unauthedClient, http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()

			require.Equal(t, http.StatusSeeOther, resp.StatusCode)
			loc, err := resp.Location()
			require.NoError(t, err)
			require.Equal(t, appDetails.SDKClient.URL.Host, loc.Host)
			require.Equal(t, "/api/v2/applications/auth-redirect", loc.Path)

			redirectURIStr := loc.Query().Get("redirect_uri")
			require.NotEmpty(t, redirectURIStr)
			redirectURI, err := url.Parse(redirectURIStr)
			require.NoError(t, err)

			require.Equal(t, u.Scheme, redirectURI.Scheme)
			require.Equal(t, u.Host, redirectURI.Host)
			// TODO(@dean): I have no idea how but the trailing slash on this
			// request is getting stripped.
			require.Equal(t, u.Path, redirectURI.Path+"/")
			require.Equal(t, u.RawQuery, redirectURI.RawQuery)
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("NoAccessShould404", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			userClient, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			userAppClient := appDetails.AppClient(t)
			userAppClient.SetSessionToken(userClient.SessionToken())

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := requestWithRetries(ctx, t, userAppClient, http.MethodGet, appDetails.PathAppURL(appDetails.Apps.Owner).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusNotFound, resp.StatusCode)
			// TODO(cian): A blocked request should not count as workspace usage.
			// assertWorkspaceLastUsedAtNotUpdated(t, appDetails.AppClient(t), appDetails)
		})

		t.Run("RedirectsWithSlash", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.PathAppURL(appDetails.Apps.Owner)
			u.Path = strings.TrimSuffix(u.Path, "/")
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
			// TODO(cian): The initial redirect should not count as workspace usage.
			// assertWorkspaceLastUsedAtNotUpdated(t, appDetails.AppClient(t), appDetails)
		})

		t.Run("RedirectsWithQuery", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.PathAppURL(appDetails.Apps.Owner)
			u.RawQuery = ""
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
			loc, err := resp.Location()
			require.NoError(t, err)
			require.Equal(t, proxyTestAppQuery, loc.RawQuery)
			// TODO(cian): The initial redirect should not count as workspace usage.
			// assertWorkspaceLastUsedAtNotUpdated(t, appDetails.AppClient(t), appDetails)
		})

		t.Run("Proxies", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.PathAppURL(appDetails.Apps.Owner)
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			appTokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
			require.Equal(t, appTokenCookie.Path, u.Path, "incorrect path on app token cookie")

			// Ensure the signed app token cookie is valid.
			appTokenClient := appDetails.AppClient(t)
			appTokenClient.SetSessionToken("")
			appTokenClient.HTTPClient.Jar, err = cookiejar.New(nil)
			require.NoError(t, err)
			appTokenClient.HTTPClient.Jar.SetCookies(u, []*http.Cookie{appTokenCookie})

			resp, err = requestWithRetries(ctx, t, appTokenClient, http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("ProxiesHTTPS", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, &DeploymentOptions{
				ServeHTTPS: true,
			})

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.PathAppURL(appDetails.Apps.Owner)
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			appTokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
			require.Equal(t, appTokenCookie.Path, u.Path, "incorrect path on app token cookie")

			// Ensure the signed app token cookie is valid.
			appTokenClient := appDetails.AppClient(t)
			appTokenClient.SetSessionToken("")
			appTokenClient.HTTPClient.Jar, err = cookiejar.New(nil)
			require.NoError(t, err)
			appTokenClient.HTTPClient.Jar.SetCookies(u, []*http.Cookie{appTokenCookie})

			resp, err = requestWithRetries(ctx, t, appTokenClient, http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("BlocksMe", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			app := appDetails.Apps.Owner
			app.Username = codersdk.Me

			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, appDetails.PathAppURL(app).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusNotFound, resp.StatusCode)

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Contains(t, string(body), "must be accessed with the full username, not @me")
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("ForwardsIP", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, appDetails.PathAppURL(appDetails.Apps.Owner).String(), nil, func(r *http.Request) {
				r.Header.Set("Cf-Connecting-IP", "1.1.1.1")
			})
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, "1.1.1.1,127.0.0.1", resp.Header.Get("X-Forwarded-For"))
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("StripsSessionTokens", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, &DeploymentOptions{
				handler: echoAppAuthHandler,
			})
			assertSessionTokenStripped(t, appDetails.AppClient(t),
				appDetails.PathAppURL(appDetails.Apps.Owner), appDetails.SDKClient.SessionToken())
		})

		t.Run("ProxyError", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := appDetails.AppClient(t).Request(ctx, http.MethodGet, appDetails.PathAppURL(appDetails.Apps.Fake).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusBadGateway, resp.StatusCode)
			// An valid authenticated attempt to access a workspace app
			// should count as usage regardless of success.
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("NoProxyPort", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := appDetails.AppClient(t).Request(ctx, http.MethodGet, appDetails.PathAppURL(appDetails.Apps.Port).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			// TODO(@deansheather): This should be 400. There's a todo in the
			// resolve request code to fix this.
			require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("BadJWT", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.PathAppURL(appDetails.Apps.Owner)
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			appTokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
			require.Equal(t, appTokenCookie.Path, u.Path, "incorrect path on app token cookie")

			object, err := jose.ParseSigned(appTokenCookie.Value, []jose.SignatureAlgorithm{jwtutils.SigningAlgo})
			require.NoError(t, err)
			require.Len(t, object.Signatures, 1)

			// Parse the payload.
			var tok workspaceapps.SignedToken
			//nolint:gosec
			err = json.Unmarshal(object.UnsafePayloadWithoutVerification(), &tok)
			require.NoError(t, err)

			appTokenClient := appDetails.AppClient(t)
			apiKey := appTokenClient.SessionToken()
			appTokenClient.SetSessionToken("")
			appTokenClient.HTTPClient.Jar, err = cookiejar.New(nil)
			require.NoError(t, err)
			// Sign the token with an old-style key.
			appTokenCookie.Value = generateBadJWT(t, tok)
			appTokenClient.HTTPClient.Jar.SetCookies(u,
				[]*http.Cookie{
					appTokenCookie,
					{
						Name:  codersdk.PathAppSessionTokenCookie,
						Value: apiKey,
					},
				},
			)

			resp, err = requestWithRetries(ctx, t, appTokenClient, http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)

			// Since the old token is invalid, the signed app token cookie should have a new value.
			newTokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
			require.NotEqual(t, appTokenCookie.Value, newTokenCookie.Value)
		})
	})

	t.Run("WorkspaceApplicationSetCookie", func(t *testing.T) {
		t.Parallel()

		const theme = "theme=from-app; Path=/; SameSite=Lax"
		const prefixed = "__Host-app=from-app; Secure; Path=/; HttpOnly"
		subdomain := workspaceapps.SubdomainAppSessionTokenCookie(proxyTestSubdomainRaw)
		details := setupProxyTest(t, &DeploymentOptions{
			handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Set-Cookie", "coder_session_token=from-app; Path=/")
				w.WriteHeader(http.StatusEarlyHints)
				w.Header().Del("Set-Cookie")

				w.Header().Set("Access-Control-Allow-Origin", "https://example.com")
				w.Header().Add("Set-Cookie", theme)
				reserved := append(codersdk.OAuth2FlowCookies(), codersdk.SessionTokenCookie, subdomain, "coder_custom", "mcp_oauth2_state_test")
				for _, name := range reserved {
					w.Header().Add("Set-Cookie", name+"=from-app; Path=/")
					w.Header().Add("Set-Cookie", "__Host-"+name+"=from-app; Secure; Path=/")
				}
				w.Header().Add("Set-Cookie", "=coder_custom=from-app; Path=/")
				w.Header().Add("Set-Cookie", "oauth_state =from-app; Path=/")
				w.Header().Add("Set-Cookie", prefixed)
			}),
		})

		ctx := testutil.Context(t, testutil.WaitLong)
		check := func(u *url.URL, wantAllowOrigin string) {
			t.Helper()
			var interim []int
			ctx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{Got1xxResponse: func(code int, _ textproto.MIMEHeader) error {
				interim = append(interim, code)
				return nil
			}})
			resp, err := requestWithRetries(ctx, t, details.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			assert.Equal(t, wantAllowOrigin, resp.Header.Get("Access-Control-Allow-Origin"))

			assert.Empty(t, interim, "informational responses must not reach the client")
			var appCookies []string
			for _, line := range resp.Header.Values("Set-Cookie") {
				if strings.Contains(line, "=from-app;") {
					appCookies = append(appCookies, line)
				}
			}
			assert.Equal(t, []string{theme, prefixed}, appCookies)
			// The proxy's own signed app token must survive alongside the app cookies.
			mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
		}
		check(details.PathAppURL(details.Apps.Owner), "")
		check(details.SubdomainAppURL(details.Apps.Owner), "")

		_, err := details.SDKClient.UpdateTemplateMeta(ctx, details.Workspace.TemplateID, codersdk.UpdateTemplateMeta{
			CORSBehavior: new(codersdk.CORSBehaviorPassthru),
		})
		require.NoError(t, err)
		check(details.SubdomainAppURL(details.Apps.PublicCORSPassthru), "https://example.com")
	})

	t.Run("WorkspaceApplicationCORS", func(t *testing.T) {
		t.Parallel()

		const external = "https://example.com"

		unauthenticatedClient := func(t *testing.T, appDetails *Details) *codersdk.Client {
			c := appDetails.AppClient(t)
			c.SetSessionToken("")
			return c
		}

		authenticatedClient := func(t *testing.T, appDetails *Details) *codersdk.Client {
			uc, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			c := appDetails.AppClient(t)
			c.SetSessionToken(uc.SessionToken())
			return c
		}

		ownSubdomain := func(details *Details, app App) string {
			url := details.SubdomainAppURL(app)
			return url.Scheme + "://" + url.Host
		}

		externalOrigin := func(*Details, App) string {
			return external
		}

		tests := []struct {
			name                 string
			app                  func(details *Details) App
			client               func(t *testing.T, appDetails *Details) *codersdk.Client
			behavior             codersdk.CORSBehavior
			httpMethod           string
			origin               func(details *Details, app App) string
			expectedStatusCode   int
			checkRequestHeaders  func(t *testing.T, origin string, req http.Header)
			checkResponseHeaders func(t *testing.T, origin string, resp http.Header)
		}{
			// Public
			{ // fails
				// The default behavior is to accept preflight requests from the request origin if it matches the app's own subdomain.
				name:               "Default/Public/Preflight/Subdomain",
				app:                func(details *Details) App { return details.Apps.PublicCORSDefault },
				behavior:           codersdk.CORSBehaviorSimple,
				client:             unauthenticatedClient,
				httpMethod:         http.MethodOptions,
				origin:             ownSubdomain,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Contains(t, resp.Get("Access-Control-Allow-Methods"), http.MethodGet)
					assert.Equal(t, "true", resp.Get("Access-Control-Allow-Credentials"))
				},
			},
			{ // passes
				// The default behavior is to reject preflight requests from origins other than the app's own subdomain.
				name:               "Default/Public/Preflight/External",
				app:                func(details *Details) App { return details.Apps.PublicCORSDefault },
				behavior:           codersdk.CORSBehaviorSimple,
				client:             unauthenticatedClient,
				httpMethod:         http.MethodOptions,
				origin:             externalOrigin,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					// We don't add a valid Allow-Origin header for requests we won't proxy.
					assert.Empty(t, resp.Get("Access-Control-Allow-Origin"))
				},
			},
			{ // fails
				// A request without an Origin header would be rejected by an actual browser since it lacks CORS headers.
				name:               "Default/Public/GET/NoOrigin",
				app:                func(details *Details) App { return details.Apps.PublicCORSDefault },
				behavior:           codersdk.CORSBehaviorSimple,
				client:             unauthenticatedClient,
				origin:             func(*Details, App) string { return "" },
				httpMethod:         http.MethodGet,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Empty(t, resp.Get("Access-Control-Allow-Origin"))
					assert.Empty(t, resp.Get("Access-Control-Allow-Headers"))
					assert.Empty(t, resp.Get("Access-Control-Allow-Credentials"))
					// Added by the app handler.
					assert.Equal(t, "simple", resp.Get("X-CORS-Handler"))
				},
			},
			{ // fails
				// The passthru behavior will pass through the request headers to the upstream app.
				name:               "Passthru/Public/Preflight/Subdomain",
				app:                func(details *Details) App { return details.Apps.PublicCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             unauthenticatedClient,
				origin:             ownSubdomain,
				httpMethod:         http.MethodOptions,
				expectedStatusCode: http.StatusOK,
				checkRequestHeaders: func(t *testing.T, origin string, req http.Header) {
					assert.Equal(t, origin, req.Get("Origin"))
					assert.Equal(t, "GET", req.Get("Access-Control-Request-Method"))
				},
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Equal(t, http.MethodGet, resp.Get("Access-Control-Allow-Methods"))
					// Added by the app handler.
					assert.Equal(t, "passthru", resp.Get("X-CORS-Handler"))
				},
			},
			{ // fails
				// Identical to the previous test, but the origin is different.
				name:               "Passthru/Public/PreflightOther",
				app:                func(details *Details) App { return details.Apps.PublicCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             unauthenticatedClient,
				origin:             externalOrigin,
				httpMethod:         http.MethodOptions,
				expectedStatusCode: http.StatusOK,
				checkRequestHeaders: func(t *testing.T, origin string, req http.Header) {
					assert.Equal(t, origin, req.Get("Origin"))
					assert.Equal(t, "GET", req.Get("Access-Control-Request-Method"))
					assert.Equal(t, "X-Got-Host", req.Get("Access-Control-Request-Headers"))
				},
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Equal(t, http.MethodGet, resp.Get("Access-Control-Allow-Methods"))
					// Added by the app handler.
					assert.Equal(t, "passthru", resp.Get("X-CORS-Handler"))
				},
			},
			{
				// A request without an Origin header would be rejected by an actual browser since it lacks CORS headers.
				name:               "Passthru/Public/GET/NoOrigin",
				app:                func(details *Details) App { return details.Apps.PublicCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             unauthenticatedClient,
				origin:             func(*Details, App) string { return "" },
				httpMethod:         http.MethodGet,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Empty(t, resp.Get("Access-Control-Allow-Origin"))
					assert.Empty(t, resp.Get("Access-Control-Allow-Headers"))
					assert.Empty(t, resp.Get("Access-Control-Allow-Credentials"))
					// Added by the app handler.
					assert.Equal(t, "passthru", resp.Get("X-CORS-Handler"))
				},
			},
			// Authenticated
			{
				// Same behavior as Default/Public/Preflight/Subdomain.
				name:               "Default/Authenticated/Preflight/Subdomain",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSDefault },
				behavior:           codersdk.CORSBehaviorSimple,
				client:             authenticatedClient,
				origin:             ownSubdomain,
				httpMethod:         http.MethodOptions,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Contains(t, resp.Get("Access-Control-Allow-Methods"), http.MethodGet)
					assert.Equal(t, "true", resp.Get("Access-Control-Allow-Credentials"))
					assert.Equal(t, "X-Got-Host", resp.Get("Access-Control-Allow-Headers"))
				},
			},
			{
				// Same behavior as Default/Public/Preflight/External.
				name:               "Default/Authenticated/Preflight/External",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSDefault },
				behavior:           codersdk.CORSBehaviorSimple,
				client:             authenticatedClient,
				origin:             externalOrigin,
				httpMethod:         http.MethodOptions,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Empty(t, resp.Get("Access-Control-Allow-Origin"))
				},
			},
			{
				// An authenticated request to the app is allowed from its own subdomain.
				name:               "Default/Authenticated/GET/Subdomain",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSDefault },
				behavior:           codersdk.CORSBehaviorSimple,
				client:             authenticatedClient,
				origin:             ownSubdomain,
				httpMethod:         http.MethodGet,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Equal(t, "true", resp.Get("Access-Control-Allow-Credentials"))
					// Added by the app handler.
					assert.Equal(t, "simple", resp.Get("X-CORS-Handler"))
				},
			},
			{
				// An authenticated request to the app is allowed from an external origin.
				// The origin doesn't match the app's own subdomain, so the CORS headers are not added.
				name:               "Default/Authenticated/GET/External",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSDefault },
				behavior:           codersdk.CORSBehaviorSimple,
				client:             authenticatedClient,
				origin:             externalOrigin,
				httpMethod:         http.MethodGet,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Empty(t, resp.Get("Access-Control-Allow-Origin"))
					assert.Empty(t, resp.Get("Access-Control-Allow-Headers"))
					assert.Empty(t, resp.Get("Access-Control-Allow-Credentials"))
					// Added by the app handler.
					assert.Equal(t, "simple", resp.Get("X-CORS-Handler"))
				},
			},
			{
				// The request is rejected because the client is unauthenticated.
				name:               "Passthru/Unauthenticated/Preflight/Subdomain",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             unauthenticatedClient,
				origin:             ownSubdomain,
				httpMethod:         http.MethodOptions,
				expectedStatusCode: http.StatusSeeOther,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.NotEmpty(t, resp.Get("Location"))
				},
			},
			{
				// Same behavior as the above test, but the origin is different.
				name:               "Passthru/Unauthenticated/Preflight/External",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             unauthenticatedClient,
				origin:             externalOrigin,
				httpMethod:         http.MethodOptions,
				expectedStatusCode: http.StatusSeeOther,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.NotEmpty(t, resp.Get("Location"))
				},
			},
			{
				// The request is rejected because the client is unauthenticated.
				name:               "Passthru/Unauthenticated/GET/Subdomain",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             unauthenticatedClient,
				origin:             ownSubdomain,
				httpMethod:         http.MethodGet,
				expectedStatusCode: http.StatusSeeOther,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.NotEmpty(t, resp.Get("Location"))
				},
			},
			{
				// Same behavior as the above test, but the origin is different.
				name:               "Passthru/Unauthenticated/GET/External",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             unauthenticatedClient,
				origin:             externalOrigin,
				httpMethod:         http.MethodGet,
				expectedStatusCode: http.StatusSeeOther,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.NotEmpty(t, resp.Get("Location"))
				},
			},
			{
				// The request is allowed because the client is authenticated.
				name:               "Passthru/Authenticated/Preflight/Subdomain",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             authenticatedClient,
				origin:             ownSubdomain,
				httpMethod:         http.MethodOptions,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Equal(t, http.MethodGet, resp.Get("Access-Control-Allow-Methods"))
					// Added by the app handler.
					assert.Equal(t, "passthru", resp.Get("X-CORS-Handler"))
				},
			},
			{
				// Same behavior as the above test, but the origin is different.
				name:               "Passthru/Authenticated/Preflight/External",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             authenticatedClient,
				origin:             externalOrigin,
				httpMethod:         http.MethodOptions,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Equal(t, http.MethodGet, resp.Get("Access-Control-Allow-Methods"))
					// Added by the app handler.
					assert.Equal(t, "passthru", resp.Get("X-CORS-Handler"))
				},
			},
			{
				// The request is allowed because the client is authenticated.
				name:               "Passthru/Authenticated/GET/Subdomain",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             authenticatedClient,
				origin:             ownSubdomain,
				httpMethod:         http.MethodGet,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Equal(t, http.MethodGet, resp.Get("Access-Control-Allow-Methods"))
					// Added by the app handler.
					assert.Equal(t, "passthru", resp.Get("X-CORS-Handler"))
				},
			},
			{
				// Same behavior as the above test, but the origin is different.
				name:               "Passthru/Authenticated/GET/External",
				app:                func(details *Details) App { return details.Apps.AuthenticatedCORSPassthru },
				behavior:           codersdk.CORSBehaviorPassthru,
				client:             authenticatedClient,
				origin:             externalOrigin,
				httpMethod:         http.MethodGet,
				expectedStatusCode: http.StatusOK,
				checkResponseHeaders: func(t *testing.T, origin string, resp http.Header) {
					assert.Equal(t, origin, resp.Get("Access-Control-Allow-Origin"))
					assert.Equal(t, http.MethodGet, resp.Get("Access-Control-Allow-Methods"))
					// Added by the app handler.
					assert.Equal(t, "passthru", resp.Get("X-CORS-Handler"))
				},
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)

				// The app can be hit by more than one request at a time, so
				// guard the headers it records.
				var (
					reqHeadersMu sync.Mutex
					reqHeaders   http.Header
				)
				// Setup an HTTP handler which is the "app"; this handler conditionally responds
				// to requests based on the CORS behavior
				appDetails := setupProxyTest(t, &DeploymentOptions{
					handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						_, err := r.Cookie(codersdk.SessionTokenCookie)
						assert.ErrorIs(t, err, http.ErrNoCookie)

						// Store the request headers for later assertions
						reqHeadersMu.Lock()
						reqHeaders = r.Header.Clone()
						reqHeadersMu.Unlock()

						switch tc.behavior {
						case codersdk.CORSBehaviorPassthru:
							w.Header().Set("X-CORS-Handler", "passthru")

							// Only allow GET and OPTIONS requests
							if r.Method != http.MethodGet && r.Method != http.MethodOptions {
								w.WriteHeader(http.StatusMethodNotAllowed)
								return
							}

							// If the Origin header is present, add the CORS headers.
							if origin := r.Header.Get("Origin"); origin != "" {
								w.Header().Set("Access-Control-Allow-Credentials", "true")
								w.Header().Set("Access-Control-Allow-Origin", origin)
								w.Header().Set("Access-Control-Allow-Methods", http.MethodGet)
							}

							w.WriteHeader(http.StatusOK)
						case codersdk.CORSBehaviorSimple:
							w.Header().Set("X-CORS-Handler", "simple")
						}
					}),
				})

				// Update the template CORS behavior.
				b := tc.behavior
				template, err := appDetails.SDKClient.UpdateTemplateMeta(ctx, appDetails.Workspace.TemplateID, codersdk.UpdateTemplateMeta{
					CORSBehavior: &b,
				})
				require.NoError(t, err)
				require.Equal(t, tc.behavior, template.CORSBehavior)

				// Given: a client and a workspace app
				client := tc.client(t, appDetails)
				path := appDetails.SubdomainAppURL(tc.app(appDetails)).String()
				origin := tc.origin(appDetails, tc.app(appDetails))

				fmt.Println("method: ", tc.httpMethod)
				// When: a preflight request is made to an app with a specified CORS behavior
				resp, err := requestWithRetries(ctx, t, client, tc.httpMethod, path, nil, func(r *http.Request) {
					// Mimic non-browser clients that don't send the Origin header.
					if origin != "" {
						r.Header.Set("Origin", origin)
					}
					r.Header.Set("Access-Control-Request-Method", "GET")
					r.Header.Set("Access-Control-Request-Headers", "X-Got-Host")
				})
				require.NoError(t, err)
				defer resp.Body.Close()

				// Then: the request & response must match expectations
				assert.Equal(t, tc.expectedStatusCode, resp.StatusCode)
				assert.NoError(t, err)
				if tc.checkRequestHeaders != nil {
					reqHeadersMu.Lock()
					gotHeaders := reqHeaders
					reqHeadersMu.Unlock()
					tc.checkRequestHeaders(t, origin, gotHeaders)
				}
				tc.checkResponseHeaders(t, origin, resp.Header)
			})
		}
	})

	// Writes and WebSockets from origins the app's owner doesn't control
	// never reach a non-public app.
	t.Run("CrossOriginRequests", func(t *testing.T) {
		t.Parallel()

		echoHandler := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Upgrade") == "" {
				_, err := rw.Write([]byte(proxyTestAppBody))
				assert.NoError(t, err)
				return
			}
			// Coder checks the origin, so the app accepts any.
			conn, err := websocket.Accept(rw, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if !assert.NoError(t, err) {
				return
			}
			typ, msg, err := conn.Read(r.Context())
			if !assert.NoError(t, err) {
				return
			}
			assert.NoError(t, conn.Write(r.Context(), typ, msg))
			// The client closes the connection after reading the echo.
			_, _, err = conn.Read(r.Context())
			assert.Equal(t, websocket.StatusNormalClosure, websocket.CloseStatus(err))
		})

		originOf := func(u *url.URL) string {
			return u.Scheme + "://" + u.Host
		}
		// otherOwnersOrigin is the origin an app of another user would have.
		otherOwnersOrigin := func(details *Details) string {
			app := details.Apps.Owner
			app.Username = "other-user"
			return originOf(details.SubdomainAppURL(app))
		}
		post := func(t *testing.T, client *codersdk.Client, u *url.URL, origin string) (int, string) {
			t.Helper()
			ctx := testutil.Context(t, testutil.WaitLong)
			resp, err := requestWithRetries(ctx, t, client, http.MethodPost, u.String(), nil, func(r *http.Request) {
				if origin != "" {
					r.Header.Set("Origin", origin)
				}
			})
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			if resp.StatusCode == http.StatusForbidden {
				require.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
				if origin != "" {
					require.NotContains(t, string(body), origin)
				}
			}
			return resp.StatusCode, string(body)
		}

		appDetails := setupProxyTest(t, &DeploymentOptions{handler: echoHandler})

		for _, tc := range []struct {
			name   string
			url    func(*Details) *url.URL
			origin func(*Details) string
			want   int
		}{
			{
				name:   "Subdomain/OtherOwner",
				url:    func(d *Details) *url.URL { return d.SubdomainAppURL(d.Apps.Owner) },
				origin: otherOwnersOrigin,
				want:   http.StatusForbidden,
			},
			{
				name:   "Subdomain/SameHost",
				url:    func(d *Details) *url.URL { return d.SubdomainAppURL(d.Apps.Owner) },
				origin: func(d *Details) string { return originOf(d.SubdomainAppURL(d.Apps.Owner)) },
				want:   http.StatusOK,
			},
			{
				name:   "Subdomain/SameOwner",
				url:    func(d *Details) *url.URL { return d.SubdomainAppURL(d.Apps.Owner) },
				origin: func(d *Details) string { return originOf(d.SubdomainAppURL(d.Apps.Authenticated)) },
				want:   http.StatusOK,
			},
			{
				name:   "Subdomain/NoOrigin",
				url:    func(d *Details) *url.URL { return d.SubdomainAppURL(d.Apps.Owner) },
				origin: func(*Details) string { return "" },
				want:   http.StatusOK,
			},
			{
				name:   "Subdomain/Public",
				url:    func(d *Details) *url.URL { return d.SubdomainAppURL(d.Apps.Public) },
				origin: otherOwnersOrigin,
				want:   http.StatusOK,
			},
			{
				name:   "Subdomain/AuthenticatedApp/OtherOwner",
				url:    func(d *Details) *url.URL { return d.SubdomainAppURL(d.Apps.Authenticated) },
				origin: otherOwnersOrigin,
				want:   http.StatusForbidden,
			},
			{
				// A path app shares its host with the dashboard or the
				// proxy, so even the owner's subdomain apps are another
				// origin.
				name:   "Path/OwnersAppHost",
				url:    func(d *Details) *url.URL { return d.PathAppURL(d.Apps.Owner) },
				origin: func(d *Details) string { return originOf(d.SubdomainAppURL(d.Apps.Owner)) },
				want:   http.StatusForbidden,
			},
			{
				name: "Path/OwnersAppHostByID",
				url:  func(d *Details) *url.URL { return d.PathAppURL(d.Apps.Owner) },
				origin: func(d *Details) string {
					app := d.Apps.Owner
					app.Username = d.Me.ID.String()
					return originOf(d.SubdomainAppURL(app))
				},
				want: http.StatusForbidden,
			},
			{
				// Path app sharing is off, so the public level doesn't
				// apply to path apps.
				name:   "Path/PublicAppSharingDisabled",
				url:    func(d *Details) *url.URL { return d.PathAppURL(d.Apps.Public) },
				origin: otherOwnersOrigin,
				want:   http.StatusForbidden,
			},
			{
				name:   "Path/SameHost",
				url:    func(d *Details) *url.URL { return d.PathAppURL(d.Apps.Owner) },
				origin: func(d *Details) string { return originOf(d.PathAppBaseURL) },
				want:   http.StatusOK,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				origin := tc.origin(appDetails)
				status, body := post(t, appDetails.AppClient(t), tc.url(appDetails), origin)
				require.Equal(t, tc.want, status, body)
				if tc.want == http.StatusOK {
					require.Equal(t, proxyTestAppBody, body)
				}
			})
		}

		// The check depends on whether the app is public, not on how the
		// visitor was admitted. The workspace's own permissions admit its
		// owner, as in Subdomain/Public above, and users it is shared with at
		// the owner level, even on a public app.
		t.Run("Visitors", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			otherClient, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			otherAppClient := appDetails.AppClient(t)
			otherAppClient.SetSessionToken(otherClient.SessionToken())

			sharedClient, sharedUser := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			err := appDetails.SDKClient.UpdateWorkspaceACL(ctx, appDetails.Workspace.ID, codersdk.UpdateWorkspaceACL{
				UserRoles: map[string]codersdk.WorkspaceRole{sharedUser.ID.String(): codersdk.WorkspaceRoleUse},
			})
			require.NoError(t, err)
			sharedAppClient := appDetails.AppClient(t)
			sharedAppClient.SetSessionToken(sharedClient.SessionToken())

			anonClient := appDetails.AppClient(t)
			anonClient.SetSessionToken("")

			for _, tc := range []struct {
				name   string
				client *codersdk.Client
				app    App
				want   int
			}{
				{name: "Shared/Public", client: sharedAppClient, app: appDetails.Apps.Public, want: http.StatusOK},
				{name: "Shared/Owner", client: sharedAppClient, app: appDetails.Apps.Owner, want: http.StatusForbidden},
				{name: "Other/Public", client: otherAppClient, app: appDetails.Apps.Public, want: http.StatusOK},
				{name: "Other/Authenticated", client: otherAppClient, app: appDetails.Apps.Authenticated, want: http.StatusForbidden},
				{name: "Anonymous/Public", client: anonClient, app: appDetails.Apps.Public, want: http.StatusOK},
			} {
				status, body := post(t, tc.client, appDetails.SubdomainAppURL(tc.app), otherOwnersOrigin(appDetails))
				require.Equal(t, tc.want, status, "%s: %s", tc.name, body)
				if tc.want == http.StatusOK {
					require.Equal(t, proxyTestAppBody, body, tc.name)
				}
			}
		})

		t.Run("WebSocket", func(t *testing.T) {
			t.Parallel()
			client := appDetails.AppClient(t)
			u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
			// Wait for the app to be reachable before dialing.
			status, body := post(t, client, u, "")
			require.Equal(t, http.StatusOK, status, body)

			dial := func(ctx context.Context, origin string) (*websocket.Conn, *http.Response, error) {
				return websocket.Dial(ctx, u.String(), &websocket.DialOptions{
					HTTPClient: client.HTTPClient,
					HTTPHeader: http.Header{
						codersdk.SessionTokenHeader: {client.SessionToken()},
						"Origin":                    {origin},
					},
				})
			}

			t.Run("OtherOwner", func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				//nolint:bodyclose // The websocket owns the response body.
				_, resp, err := dial(ctx, otherOwnersOrigin(appDetails))
				require.Error(t, err)
				require.NotNil(t, resp)
				require.Equal(t, http.StatusForbidden, resp.StatusCode)
			})

			t.Run("SameHost", func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				//nolint:bodyclose // The websocket owns the response body.
				conn, _, err := dial(ctx, originOf(u))
				require.NoError(t, err)
				defer conn.Close(websocket.StatusNormalClosure, "")
				require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte("ping")))
				_, msg, err := conn.Read(ctx)
				require.NoError(t, err)
				require.Equal(t, "ping", string(msg))
			})
		})

		t.Run("DangerousAllowCrossOriginAppRequests", func(t *testing.T) {
			t.Parallel()
			details := setupProxyTest(t, &DeploymentOptions{DangerousAllowCrossOriginAppRequests: true})
			status, body := post(t, details.AppClient(t), details.SubdomainAppURL(details.Apps.Owner), otherOwnersOrigin(details))
			require.Equal(t, http.StatusOK, status, body)
		})
	})

	t.Run("WorkspaceApplicationAuth", func(t *testing.T) {
		t.Parallel()

		// A browser keeps the cookie that the sign-in host sets and sends it
		// to the app, also when the wildcard has a port or mixed case. The
		// redirect URI keeps the wildcard's case, as AppBaseURL builds it.
		for _, tc := range []struct {
			name           string
			appHost        string
			primaryAppHost string
		}{
			{name: "BrowserWildcardPort", appHost: "*.test.coder.com:4444", primaryAppHost: "*.test.coder.com:4444"},
			{name: "BrowserWildcardMixedCase", appHost: "*--Apps.Test.coder.com"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				appDetails := setupProxyTest(t, &DeploymentOptions{
					AppHost:        tc.appHost,
					PrimaryAppHost: tc.primaryAppHost,
				})
				browserSignIn(t, appDetails, signInHost(appDetails))
			})
		}

		// The OK test checks the entire end-to-end flow of authentication.
		t.Run("End-to-End", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)

			cases := []struct {
				name                   string
				appURL                 *url.URL
				sessionTokenCookieName string
			}{
				{
					name:                   "Subdomain",
					appURL:                 appDetails.SubdomainAppURL(appDetails.Apps.Owner),
					sessionTokenCookieName: codersdk.SubdomainAppSessionTokenCookie,
				},
				{
					name:                   "Path",
					appURL:                 appDetails.PathAppURL(appDetails.Apps.Owner),
					sessionTokenCookieName: codersdk.PathAppSessionTokenCookie,
				},
			}

			for _, c := range cases {
				if c.name == "Path" && appHostIsPrimary {
					// Workspace application auth does not apply to path apps
					// served from the primary access URL as no smuggling needs
					// to take place (they're already logged in with a session
					// token).
					continue
				}

				t.Run(c.name, func(t *testing.T) {
					t.Parallel()

					ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
					defer cancel()

					// Get the current user and API key.
					user, err := appDetails.SDKClient.User(ctx, codersdk.Me)
					require.NoError(t, err)
					currentAPIKey, err := appDetails.SDKClient.APIKeyByID(ctx, appDetails.FirstUser.UserID.String(), strings.Split(appDetails.SDKClient.SessionToken(), "-")[0])
					require.NoError(t, err)

					appClient := appDetails.AppClient(t)
					appClient.SetSessionToken("")

					// Try to load the application without authentication.
					u := *c.appURL
					u.Path = path.Join(u.Path, "/test")
					req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
					require.NoError(t, err)

					var resp *http.Response
					resp, err = doWithRetries(t, appClient, req)
					require.NoError(t, err)

					if !assert.Equal(t, http.StatusSeeOther, resp.StatusCode) {
						dump, err := httputil.DumpResponse(resp, true)
						require.NoError(t, err)
						t.Log(string(dump))
					}
					resp.Body.Close()

					// Check that the Location is correct.
					gotLocation, err := resp.Location()
					require.NoError(t, err)
					// This should always redirect to the primary access URL.
					require.Equal(t, appDetails.SDKClient.URL.Host, gotLocation.Host)
					require.Equal(t, "/api/v2/applications/auth-redirect", gotLocation.Path)
					require.Equal(t, u.String(), gotLocation.Query().Get("redirect_uri"))

					// Load the application auth-redirect endpoint.
					resp, err = requestWithRetries(ctx, t, appDetails.SDKClient, http.MethodGet, "/api/v2/applications/auth-redirect", nil, codersdk.WithQueryParam(
						"redirect_uri", u.String(),
					))
					require.NoError(t, err)
					defer resp.Body.Close()

					require.Equal(t, http.StatusSeeOther, resp.StatusCode)
					gotLocation, err = resp.Location()
					require.NoError(t, err)

					// Verify the API key is set.
					encryptedAPIKey := gotLocation.Query().Get(appurl.SubdomainProxyAPIKeyParam)
					require.NotEmpty(t, encryptedAPIKey, "no API key was set in the query parameters")

					if c.name == "Subdomain" {
						// Subdomain apps sign in on their wildcard's sign-in
						// host.
						require.Equal(t, u.Scheme, gotLocation.Scheme)
						require.Equal(t, signInHost(appDetails), gotLocation.Host)
						require.Equal(t, "/", gotLocation.Path)
					} else {
						// Path apps on a proxy redeem the key in place.
						want := u
						want.RawQuery = gotLocation.RawQuery
						require.Equal(t, want, *gotLocation)
					}

					signInURL := gotLocation.String()
					redeem := func(header http.Header) *http.Response {
						req, err := http.NewRequestWithContext(ctx, http.MethodGet, signInURL, nil)
						require.NoError(t, err)
						maps.Copy(req.Header, header)
						resp, err := doWithRetries(t, appClient, req)
						require.NoError(t, err)
						return resp
					}
					requireRefused := func(resp *http.Response) {
						t.Helper()
						requireNoAppSessionCookie(t, resp.Cookies())
						if c.name == "Subdomain" {
							require.Equal(t, http.StatusBadRequest, resp.StatusCode)
							return
						}
						// Path apps refuse with a redirect that drops the key.
						require.Equal(t, http.StatusSeeOther, resp.StatusCode)
						loc, err := resp.Location()
						require.NoError(t, err)
						require.False(t, loc.Query().Has(appurl.SubdomainProxyAPIKeyParam))
					}

					if c.name == "Path" {
						// A key minted for this proxy's host does not sign in
						// on another host. The app client reaches the proxy
						// whatever the host.
						otherHost := "localhost"
						if gotLocation.Hostname() == otherHost {
							otherHost = "127.0.0.1"
						}
						other := *gotLocation
						other.Host = net.JoinHostPort(otherHost, gotLocation.Port())
						req, err := http.NewRequestWithContext(ctx, http.MethodGet, other.String(), nil)
						require.NoError(t, err)
						resp, err := doWithRetries(t, appClient, req)
						require.NoError(t, err)
						resp.Body.Close()
						requireRefused(resp)
						// A reload would fail the same way, so it goes to
						// the dashboard instead.
						loc, err := resp.Location()
						require.NoError(t, err)
						require.Equal(t, appDetails.SDKClient.URL.Host, loc.Host)
					}

					// A fetch from a page is not a navigation, so it cannot
					// sign in, and it does not use up the key.
					fetchResp := redeem(http.Header{
						"Sec-Fetch-Mode": {"cors"},
						"Sec-Fetch-Dest": {"empty"},
					})
					defer fetchResp.Body.Close()
					requireRefused(fetchResp)

					// A navigation signs in, including one in a frame.
					t.Log("navigating to: ", signInURL)
					resp = redeem(http.Header{
						"Sec-Fetch-Mode": {"navigate"},
						"Sec-Fetch-Dest": {"iframe"},
					})
					defer resp.Body.Close()
					require.Equal(t, http.StatusSeeOther, resp.StatusCode)
					gotLocation, err = resp.Location()
					require.NoError(t, err)
					// The browser ends up at the app with no key in the URL.
					require.False(t, gotLocation.Query().Has(appurl.SubdomainProxyAPIKeyParam))
					if c.name == "Subdomain" {
						require.Equal(t, u.String(), gotLocation.String())
					}

					// The key signs in once.
					replayResp := redeem(nil)
					defer replayResp.Body.Close()
					requireRefused(replayResp)

					cookie := mustFindCookie(t, resp.Cookies(), c.sessionTokenCookieName)
					apiKey := cookie.Value

					// Fetch the API key from the API.
					apiKeyInfo, err := appDetails.SDKClient.APIKeyByID(ctx, appDetails.FirstUser.UserID.String(), strings.Split(apiKey, "-")[0])
					require.NoError(t, err)
					require.Equal(t, user.ID, apiKeyInfo.UserID)
					require.Equal(t, codersdk.LoginTypePassword, apiKeyInfo.LoginType)
					require.WithinDuration(t, currentAPIKey.ExpiresAt, apiKeyInfo.ExpiresAt, 5*time.Second)
					require.EqualValues(t, currentAPIKey.LifetimeSeconds, apiKeyInfo.LifetimeSeconds)

					// Verify the API key permissions
					appTokenAPIClient := codersdk.New(appDetails.SDKClient.URL)
					appTokenAPIClient.SetSessionToken(apiKey)
					appTokenAPIClient.HTTPClient.CheckRedirect = appDetails.SDKClient.HTTPClient.CheckRedirect
					appTokenAPIClient.HTTPClient.Transport = appDetails.SDKClient.HTTPClient.Transport

					var (
						canApplicationConnect = "can-create-application_connect"
						canReadUserMe         = "can-read-user-me"
					)
					authRes, err := appTokenAPIClient.AuthCheck(ctx, codersdk.AuthorizationRequest{
						Checks: map[string]codersdk.AuthorizationCheck{
							canApplicationConnect: {
								Object: codersdk.AuthorizationObject{
									ResourceType:   "workspace",
									OwnerID:        appDetails.FirstUser.UserID.String(),
									OrganizationID: appDetails.FirstUser.OrganizationID.String(),
								},
								Action: codersdk.ActionApplicationConnect,
							},
							canReadUserMe: {
								Object: codersdk.AuthorizationObject{
									ResourceType: "user",
									ResourceID:   appDetails.FirstUser.UserID.String(),
								},
								Action: codersdk.ActionRead,
							},
						},
					})
					require.NoError(t, err)

					require.True(t, authRes[canApplicationConnect])
					require.False(t, authRes[canReadUserMe])

					// Load the application page with the API key set.
					t.Log("navigating to: ", gotLocation.String())
					req, err = http.NewRequestWithContext(ctx, "GET", gotLocation.String(), nil)
					require.NoError(t, err)
					req.Header.Set(codersdk.SessionTokenHeader, apiKey)
					resp, err = doWithRetries(t, appClient, req)
					require.NoError(t, err)
					resp.Body.Close()
					require.Equal(t, http.StatusOK, resp.StatusCode)
				})

				t.Run("BadJWE", func(t *testing.T) {
					t.Parallel()

					ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
					defer cancel()

					currentKeyStr := appDetails.SDKClient.SessionToken()
					appClient := appDetails.AppClient(t)
					appClient.SetSessionToken("")
					u := *c.appURL
					u.Path = path.Join(u.Path, "/test")
					badToken := generateBadJWE(t, workspaceapps.EncryptedAPIKeyPayload{
						APIKey: currentKeyStr,
					})

					u.RawQuery = (url.Values{
						appurl.SubdomainProxyAPIKeyParam: {badToken},
					}).Encode()

					req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
					require.NoError(t, err)

					var resp *http.Response
					resp, err = doWithRetries(t, appClient, req)
					require.NoError(t, err)
					defer resp.Body.Close()
					if c.name == "Subdomain" {
						// App hosts never redeem a key.
						require.Equal(t, http.StatusSeeOther, resp.StatusCode)
						requireNoAppSessionCookie(t, resp.Cookies())
						loc, err := resp.Location()
						require.NoError(t, err)
						require.False(t, loc.Query().Has(appurl.SubdomainProxyAPIKeyParam))
						require.Equal(t, u.Path, loc.Path)

						// The sign-in host refuses a key it cannot decrypt.
						u.Host = signInHost(appDetails)
						u.Path = "/"
						req, err = http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
						require.NoError(t, err)
						resp, err = doWithRetries(t, appClient, req)
						require.NoError(t, err)
						defer resp.Body.Close()
						requireNoAppSessionCookie(t, resp.Cookies())
						require.Equal(t, http.StatusBadRequest, resp.StatusCode)
						body, err := io.ReadAll(resp.Body)
						require.NoError(t, err)
						require.Contains(t, string(body), "This app sign-in is invalid, expired or already used.")
						return
					}
					require.Equal(t, http.StatusBadRequest, resp.StatusCode)
					body, err := io.ReadAll(resp.Body)
					require.NoError(t, err)
					require.Contains(t, string(body), "Could not decrypt API key. Please remove the query parameter and try again.")
				})
			}
		})
	})

	t.Run("WorkspaceAppsProxySubdomainHostnamePrefix/OK", func(t *testing.T) {
		t.Parallel()

		appDetails := setupProxyTest(t, nil)

		// Try to load the owner app with a prefix.
		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()

		prefixedOwnerApp := appDetails.Apps.Owner
		prefixedOwnerApp.Prefix = "some---prefix---"

		u := appDetails.SubdomainAppURL(prefixedOwnerApp)
		require.Contains(t, u.Host, prefixedOwnerApp.Prefix)

		resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, resp.Header.Get("X-Got-Host"), u.Host)

		// Parse the returned signed token to verify that it contains the
		// prefix.
		appTokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)

		// Parse the JWT without verifying it (since we can't access the key
		// from this test).
		object, err := jose.ParseSigned(appTokenCookie.Value, []jose.SignatureAlgorithm{jwtutils.SigningAlgo})
		require.NoError(t, err)
		require.Len(t, object.Signatures, 1)

		// Parse the payload.
		var tok workspaceapps.SignedToken
		//nolint:gosec
		err = json.Unmarshal(object.UnsafePayloadWithoutVerification(), &tok)
		require.NoError(t, err)

		// Verify the prefix is in the token.
		require.Equal(t, prefixedOwnerApp.Prefix, tok.Prefix)

		// Ensure the signed app token cookie is valid by making a request with
		// it with no session token.
		appTokenClient := appDetails.AppClient(t)
		appTokenClient.SetSessionToken("")
		appTokenClient.HTTPClient.Jar, err = cookiejar.New(nil)
		require.NoError(t, err)
		appTokenClient.HTTPClient.Jar.SetCookies(u, []*http.Cookie{appTokenCookie})

		resp, err = requestWithRetries(ctx, t, appTokenClient, http.MethodGet, u.String(), nil)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, resp.Header.Get("X-Got-Host"), u.Host)
		assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
	})

	t.Run("WorkspaceAppsProxySubdomainHostnamePrefix/Different", func(t *testing.T) {
		t.Parallel()

		appDetails := setupProxyTest(t, nil)

		// Try to load the owner app with a prefix.
		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()

		prefixedOwnerApp := appDetails.Apps.Owner
		t.Log(appDetails.SubdomainAppURL(prefixedOwnerApp))
		prefixedOwnerApp.Prefix = "some---prefix---"
		t.Log(appDetails.SubdomainAppURL(prefixedOwnerApp))

		u := appDetails.SubdomainAppURL(prefixedOwnerApp)
		require.Contains(t, u.Host, prefixedOwnerApp.Prefix)

		resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		// Find the cookie.
		var appTokenCookie *http.Cookie
		for _, c := range resp.Cookies() {
			if c.Name == codersdk.SignedAppTokenCookie {
				appTokenCookie = c
				break
			}
		}
		require.NotNil(t, appTokenCookie, "no signed app token cookie in response")

		// Ensure the signed app token cookie is valid only for the given prefix
		// by making a request with it with no session token.
		appTokenClient := appDetails.AppClient(t)
		appTokenClient.SetSessionToken("")
		appTokenClient.HTTPClient.Jar, err = cookiejar.New(nil)
		require.NoError(t, err)
		appTokenClient.HTTPClient.Jar.SetCookies(u, []*http.Cookie{appTokenCookie})

		prefixedOwnerApp.Prefix = "different---"
		u = appDetails.SubdomainAppURL(prefixedOwnerApp)
		require.Contains(t, u.Host, prefixedOwnerApp.Prefix)

		resp, err = requestWithRetries(ctx, t, appTokenClient, http.MethodGet, u.String(), nil)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.NotEqual(t, http.StatusOK, resp.StatusCode)
		assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
	})

	// This test ensures that the subdomain handler does nothing if
	// --app-hostname is not set by the admin.
	t.Run("WorkspaceAppsProxySubdomainPassthrough", func(t *testing.T) {
		t.Parallel()
		if !appHostIsPrimary {
			t.Skip("app hostname does not serve API")
		}
		// No Hostname set.
		appDetails := setupProxyTest(t, &DeploymentOptions{
			AppHost:              "",
			DisableSubdomainApps: true,
			noWorkspace:          true,
		})

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()

		u := *appDetails.SDKClient.URL
		u.Host = "app--agent--workspace--username.test.coder.com"
		u.Path = "/api/v2/users/me"
		resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
		require.NoError(t, err)
		defer resp.Body.Close()

		// Should look like a codersdk.User response.
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var user codersdk.User
		err = json.NewDecoder(resp.Body).Decode(&user)
		require.NoError(t, err)
		require.Equal(t, appDetails.FirstUser.UserID, user.ID)
	})

	// This test ensures that the subdomain handler blocks the request if it
	// looks like a workspace app request but the configured app hostname
	// differs from the request, or the request is not a valid app subdomain but
	// the hostname matches.
	t.Run("WorkspaceAppsProxySubdomainBlocked", func(t *testing.T) {
		t.Parallel()

		appDetails := setupProxyTest(t, &DeploymentOptions{
			noWorkspace: true,
		})

		t.Run("InvalidSubdomain", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			host := strings.Replace(appDetails.Options.AppHost, "*", "not-an-app-subdomain", 1)
			uri := fmt.Sprintf("http://%s/api/v2/users/me", host)
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, uri, nil)
			require.NoError(t, err)
			defer resp.Body.Close()

			// Should have a HTML error response.
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Contains(t, string(body), "Could not parse subdomain application URL")
		})
	})

	t.Run("WorkspaceAppsProxySubdomain", func(t *testing.T) {
		t.Parallel()

		t.Run("NoAccessShould401", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			userClient, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			userAppClient := appDetails.AppClient(t)
			userAppClient.SetSessionToken(userClient.SessionToken())

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := requestWithRetries(ctx, t, userAppClient, http.MethodGet, appDetails.SubdomainAppURL(appDetails.Apps.Owner).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusNotFound, resp.StatusCode)
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		// Security (PLAT-260): must 404 when the URL username segment
		// names a different owner than the resolved workspace.
		t.Run("WorkspaceUUIDOwnerMismatchShould404", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			otherUserClient, otherUser := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			appClient := appDetails.AppClient(t)
			appClient.SetSessionToken(otherUserClient.SessionToken())

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			forgedApp := appDetails.Apps.Public
			forgedApp.Username = otherUser.Username
			forgedApp.WorkspaceName = appDetails.Workspace.ID.String()

			resp, err := requestWithRetries(ctx, t, appClient, http.MethodGet, appDetails.SubdomainAppURL(forgedApp).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusNotFound, resp.StatusCode)

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Contains(t, string(body), "404 - Application Not Found")
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("RedirectsWithSlash", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
			u.Path = ""
			u.RawQuery = ""
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)

			loc, err := resp.Location()
			require.NoError(t, err)
			require.Equal(t, appDetails.SubdomainAppURL(appDetails.Apps.Owner).Path, loc.Path)
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("RedirectsWithQuery", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
			u.RawQuery = ""
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)

			loc, err := resp.Location()
			require.NoError(t, err)
			require.Equal(t, appDetails.SubdomainAppURL(appDetails.Apps.Owner).RawQuery, loc.RawQuery)
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		// Another user's token must not reach the backend of a shared app,
		// which runs in a workspace that user does not own.
		t.Run("StripsSessionTokensFromOtherUser", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, &DeploymentOptions{
				handler: echoAppAuthHandler,
			})
			userClient, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			assertSessionTokenStripped(t, appDetails.AppClient(t),
				appDetails.SubdomainAppURL(appDetails.Apps.Authenticated), userClient.SessionToken())
		})

		// A service worker stays installed in each visitor's browser and
		// handles their later requests to its host, so only visitors the
		// workspace itself admits may register one.
		t.Run("ServiceWorker", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, &DeploymentOptions{
				headers: http.Header{"Service-Worker-Allowed": {"/"}},
			})
			ctx := testutil.Context(t, testutil.WaitLong)
			client := appDetails.AppClient(t)

			// The owner may register one at any sharing level, with any scope
			// on the app's own origin.
			for _, app := range []App{appDetails.Apps.Owner, appDetails.Apps.Authenticated, appDetails.Apps.Public} {
				status, header := serviceWorkerScriptStatus(ctx, t, client, appDetails.SubdomainAppURL(app).String())
				require.Equal(t, http.StatusOK, status, app.AppSlugOrPort)
				require.Equal(t, "/", header.Get("Service-Worker-Allowed"))
			}

			// A user who reaches an app only through its sharing level may
			// not.
			otherClient, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			otherAppClient := appDetails.AppClient(t)
			otherAppClient.SetSessionToken(otherClient.SessionToken())
			for _, app := range []App{appDetails.Apps.Authenticated, appDetails.Apps.Public} {
				status, _ := serviceWorkerScriptStatus(ctx, t, otherAppClient, appDetails.SubdomainAppURL(app).String())
				require.Equal(t, http.StatusForbidden, status, app.AppSlugOrPort)
			}

			// A user the workspace is shared with may, at any sharing level.
			sharedClient, sharedUser := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			err := appDetails.SDKClient.UpdateWorkspaceACL(ctx, appDetails.Workspace.ID, codersdk.UpdateWorkspaceACL{
				UserRoles: map[string]codersdk.WorkspaceRole{sharedUser.ID.String(): codersdk.WorkspaceRoleUse},
			})
			require.NoError(t, err)
			sharedAppClient := appDetails.AppClient(t)
			sharedAppClient.SetSessionToken(sharedClient.SessionToken())
			for _, app := range []App{appDetails.Apps.Owner, appDetails.Apps.Public} {
				status, _ := serviceWorkerScriptStatus(ctx, t, sharedAppClient, appDetails.SubdomainAppURL(app).String())
				require.Equal(t, http.StatusOK, status, app.AppSlugOrPort)
			}

			// An anonymous visitor to a public app may not.
			anonClient := appDetails.AppClient(t)
			anonClient.SetSessionToken("")
			status, _ := serviceWorkerScriptStatus(ctx, t, anonClient, appDetails.SubdomainAppURL(appDetails.Apps.Public).String())
			require.Equal(t, http.StatusForbidden, status)

			// The app's signed token cookie alone, with no session, still
			// allows a worker on an owner-level app.
			ownerURL := appDetails.SubdomainAppURL(appDetails.Apps.Owner).String()
			resp, err := requestWithRetries(ctx, t, client, http.MethodGet, ownerURL, nil)
			require.NoError(t, err)
			_ = resp.Body.Close()
			tokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
			status, _ = serviceWorkerScriptStatus(ctx, t, anonClient, ownerURL, tokenCookie)
			require.Equal(t, http.StatusOK, status)
		})

		t.Run("Proxies", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			appTokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
			require.Equal(t, appTokenCookie.Path, "/", "incorrect path on signed token cookie")

			// Ensure the signed app token cookie is valid.
			appTokenClient := appDetails.AppClient(t)
			appTokenClient.SetSessionToken("")
			appTokenClient.HTTPClient.Jar, err = cookiejar.New(nil)
			require.NoError(t, err)
			appTokenClient.HTTPClient.Jar.SetCookies(u, []*http.Cookie{appTokenCookie})

			resp, err = requestWithRetries(ctx, t, appTokenClient, http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("ProxiesHTTPS", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, &DeploymentOptions{
				ServeHTTPS: true,
			})
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			var appTokenCookie *http.Cookie
			for _, c := range resp.Cookies() {
				if c.Name == codersdk.SignedAppTokenCookie {
					appTokenCookie = c
					break
				}
			}
			require.NotNil(t, appTokenCookie, "no signed token cookie in response")
			require.Equal(t, appTokenCookie.Path, "/", "incorrect path on signed token cookie")

			// Ensure the signed app token cookie is valid.
			appTokenClient := appDetails.AppClient(t)
			appTokenClient.SetSessionToken("")
			appTokenClient.HTTPClient.Jar, err = cookiejar.New(nil)
			require.NoError(t, err)
			appTokenClient.HTTPClient.Jar.SetCookies(u, []*http.Cookie{appTokenCookie})

			resp, err = requestWithRetries(ctx, t, appTokenClient, http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("ProxiesPort", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, appDetails.SubdomainAppURL(appDetails.Apps.Port).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("ProxyError", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			resp, err := appDetails.AppClient(t).Request(ctx, http.MethodGet, appDetails.SubdomainAppURL(appDetails.Apps.Fake).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusBadGateway, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("ProxyPortMinimumError", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			app := appDetails.Apps.Port
			app.AppSlugOrPort = strconv.Itoa(workspacesdk.AgentMinimumListeningPort - 1)
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, appDetails.SubdomainAppURL(app).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()

			// Should have an error response.
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			var resBody codersdk.Response
			err = json.NewDecoder(resp.Body).Decode(&resBody)
			require.NoError(t, err)
			require.Contains(t, resBody.Message, "Coder reserves ports less than")
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("SuffixWildcardOK", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, &DeploymentOptions{
				AppHost: "*-suffix.test.coder.com",
			})

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
			t.Logf("url: %s", u)

			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("WildcardPortOK", func(t *testing.T) {
			t.Parallel()

			// Manually specifying a port should override the access url port on
			// the app host.
			appDetails := setupProxyTest(t, &DeploymentOptions{
				// Just throw both the wsproxy and primary to same url.
				AppHost:        "*.test.coder.com:4444",
				PrimaryAppHost: "*.test.coder.com:4444",
			})

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
			t.Logf("url: %s", u)
			require.Equal(t, "4444", u.Port(), "port should be 4444")

			// Assert the api response the UI uses has the port.
			apphost, err := appDetails.SDKClient.AppHost(ctx)
			require.NoError(t, err)
			require.Equal(t, "*.test.coder.com:4444", apphost.Host, "apphost has port")

			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("SuffixWildcardNotMatch", func(t *testing.T) {
			t.Parallel()

			t.Run("NoSuffix", func(t *testing.T) {
				t.Parallel()

				appDetails := setupProxyTest(t, &DeploymentOptions{
					AppHost: "*-suffix.test.coder.com",
				})

				ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
				defer cancel()

				u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
				// Replace the -suffix with nothing.
				u.Host = strings.Replace(u.Host, "-suffix", "", 1)
				t.Logf("url: %s", u)

				resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
				require.NoError(t, err)
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)

				// It's probably rendering the dashboard or a 404 page, so only
				// ensure that the body doesn't match.
				require.NotContains(t, string(body), proxyTestAppBody)
				assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
			})

			t.Run("DifferentSuffix", func(t *testing.T) {
				t.Parallel()

				appDetails := setupProxyTest(t, &DeploymentOptions{
					AppHost: "*-suffix.test.coder.com",
				})

				ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
				defer cancel()

				u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
				// Replace the -suffix with something else.
				u.Host = strings.Replace(u.Host, "-suffix", "-not-suffix", 1)
				t.Logf("url: %s", u)

				resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
				require.NoError(t, err)
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)

				// It's probably rendering the dashboard, so only ensure that the body
				// doesn't match.
				require.NotContains(t, string(body), proxyTestAppBody)
				assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
			})
		})

		t.Run("BadJWT", func(t *testing.T) {
			t.Parallel()

			appDetails := setupProxyTest(t, nil)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			u := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
			resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			appTokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
			require.Equal(t, appTokenCookie.Path, "/", "incorrect path on signed token cookie")

			object, err := jose.ParseSigned(appTokenCookie.Value, []jose.SignatureAlgorithm{jwtutils.SigningAlgo})
			require.NoError(t, err)
			require.Len(t, object.Signatures, 1)

			// Parse the payload.
			var tok workspaceapps.SignedToken
			//nolint:gosec
			err = json.Unmarshal(object.UnsafePayloadWithoutVerification(), &tok)
			require.NoError(t, err)

			appTokenClient := appDetails.AppClient(t)
			apiKey := appTokenClient.SessionToken()
			appTokenClient.SetSessionToken("")
			appTokenClient.HTTPClient.Jar, err = cookiejar.New(nil)
			require.NoError(t, err)
			// Sign the token with an old-style key.
			appTokenCookie.Value = generateBadJWT(t, tok)
			appTokenClient.HTTPClient.Jar.SetCookies(u,
				[]*http.Cookie{
					appTokenCookie,
					{
						Name:  codersdk.SessionTokenCookie,
						Value: apiKey,
					},
				},
			)

			// We should still be able to successfully proxy.
			resp, err = requestWithRetries(ctx, t, appTokenClient, http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, proxyTestAppBody, string(body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)

			// Since the old token is invalid, the signed app token cookie should have a new value.
			newTokenCookie := mustFindCookie(t, resp.Cookies(), codersdk.SignedAppTokenCookie)
			require.NotEqual(t, appTokenCookie.Value, newTokenCookie.Value)
		})
	})

	t.Run("PortSharing", func(t *testing.T) {
		t.Run("NoShare", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			appDetails := setupProxyTest(t, nil)
			userClient, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			userAppClient := appDetails.AppClient(t)
			userAppClient.SetSessionToken(userClient.SessionToken())

			resp, err := requestWithRetries(ctx, t, userAppClient, http.MethodGet, appDetails.SubdomainAppURL(appDetails.Apps.Port).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusNotFound, resp.StatusCode)
			assertWorkspaceLastUsedAtNotUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("AuthenticatedOK", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			appDetails := setupProxyTest(t, nil)
			port, err := strconv.ParseInt(appDetails.Apps.Port.AppSlugOrPort, 10, 32)
			require.NoError(t, err)
			// set the port we have to be shared with authenticated users
			_, err = appDetails.SDKClient.UpsertWorkspaceAgentPortShare(ctx, appDetails.Workspace.ID, codersdk.UpsertWorkspaceAgentPortShareRequest{
				AgentName:  proxyTestAgentName,
				Port:       int32(port),
				ShareLevel: codersdk.WorkspaceAgentPortShareLevelAuthenticated,
				Protocol:   codersdk.WorkspaceAgentPortShareProtocolHTTP,
			})
			require.NoError(t, err)

			userClient, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			userAppClient := appDetails.AppClient(t)
			userAppClient.SetSessionToken(userClient.SessionToken())

			resp, err := requestWithRetries(ctx, t, userAppClient, http.MethodGet, appDetails.SubdomainAppURL(appDetails.Apps.Port).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})

		t.Run("PublicOK", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			appDetails := setupProxyTest(t, nil)
			port, err := strconv.ParseInt(appDetails.Apps.Port.AppSlugOrPort, 10, 32)
			require.NoError(t, err)
			// set the port we have to be shared with public
			_, err = appDetails.SDKClient.UpsertWorkspaceAgentPortShare(ctx, appDetails.Workspace.ID, codersdk.UpsertWorkspaceAgentPortShareRequest{
				AgentName:  proxyTestAgentName,
				Port:       int32(port),
				ShareLevel: codersdk.WorkspaceAgentPortShareLevelPublic,
				Protocol:   codersdk.WorkspaceAgentPortShareProtocolHTTP,
			})
			require.NoError(t, err)

			publicAppClient := appDetails.AppClient(t)
			publicAppClient.SetSessionToken("")

			resp, err := requestWithRetries(ctx, t, publicAppClient, http.MethodGet, appDetails.SubdomainAppURL(appDetails.Apps.Port).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)

			// A shared port may not register a service worker.
			status, _ := serviceWorkerScriptStatus(ctx, t, publicAppClient, appDetails.SubdomainAppURL(appDetails.Apps.Port).String())
			require.Equal(t, http.StatusForbidden, status)
		})

		t.Run("HTTPS", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			appDetails := setupProxyTest(t, &DeploymentOptions{
				ServeHTTPS: true,
			})
			// using the fact that Apps.Port and Apps.PortHTTPS are the same port here
			port, err := strconv.ParseInt(appDetails.Apps.Port.AppSlugOrPort, 10, 32)
			require.NoError(t, err)
			_, err = appDetails.SDKClient.UpsertWorkspaceAgentPortShare(ctx, appDetails.Workspace.ID, codersdk.UpsertWorkspaceAgentPortShareRequest{
				AgentName:  proxyTestAgentName,
				Port:       int32(port),
				ShareLevel: codersdk.WorkspaceAgentPortShareLevelPublic,
				Protocol:   codersdk.WorkspaceAgentPortShareProtocolHTTPS,
			})
			require.NoError(t, err)

			publicAppClient := appDetails.AppClient(t)
			publicAppClient.SetSessionToken("")

			resp, err := requestWithRetries(ctx, t, publicAppClient, http.MethodGet, appDetails.SubdomainAppURL(appDetails.Apps.PortHTTPS).String(), nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertWorkspaceLastUsedAtUpdated(t, appDetails, testutil.WaitLong)
		})
	})

	t.Run("CORS", func(t *testing.T) {
		t.Parallel()

		// Set up test headers that should be returned by the app
		testHeaders := http.Header{
			"Access-Control-Allow-Origin":  []string{"*"},
			"Access-Control-Allow-Methods": []string{"GET, POST, OPTIONS"},
		}

		unauthenticatedClient := func(t *testing.T, appDetails *Details) *codersdk.Client {
			c := appDetails.AppClient(t)
			c.SetSessionToken("")
			return c
		}

		authenticatedClient := func(t *testing.T, appDetails *Details) *codersdk.Client {
			uc, _ := coderdtest.CreateAnotherUser(t, appDetails.SDKClient, appDetails.FirstUser.OrganizationID, rbac.RoleMember())
			c := appDetails.AppClient(t)
			c.SetSessionToken(uc.SessionToken())
			return c
		}

		ownerClient := func(t *testing.T, appDetails *Details) *codersdk.Client {
			c := appDetails.AppClient(t)                           // <-- Use same server as others
			c.SetSessionToken(appDetails.SDKClient.SessionToken()) // But with owner auth
			return c
		}

		tests := []struct {
			name                string
			shareLevel          codersdk.WorkspaceAgentPortShareLevel
			behavior            codersdk.CORSBehavior
			client              func(t *testing.T, appDetails *Details) *codersdk.Client
			expectedStatusCode  int
			expectedCORSHeaders bool
		}{
			// Public
			{
				name:                "Default/Public",
				shareLevel:          codersdk.WorkspaceAgentPortShareLevelPublic,
				behavior:            codersdk.CORSBehaviorSimple,
				expectedCORSHeaders: false,
				client:              unauthenticatedClient,
				expectedStatusCode:  http.StatusOK,
			},
			{ // fails
				name:                "Passthru/Public",
				shareLevel:          codersdk.WorkspaceAgentPortShareLevelPublic,
				behavior:            codersdk.CORSBehaviorPassthru,
				expectedCORSHeaders: true,
				client:              unauthenticatedClient,
				expectedStatusCode:  http.StatusOK,
			},
			// Authenticated
			{
				name:                "Default/Authenticated",
				shareLevel:          codersdk.WorkspaceAgentPortShareLevelAuthenticated,
				behavior:            codersdk.CORSBehaviorSimple,
				expectedCORSHeaders: false,
				client:              authenticatedClient,
				expectedStatusCode:  http.StatusOK,
			},
			{
				name:                "Passthru/Authenticated",
				shareLevel:          codersdk.WorkspaceAgentPortShareLevelAuthenticated,
				behavior:            codersdk.CORSBehaviorPassthru,
				expectedCORSHeaders: true,
				client:              authenticatedClient,
				expectedStatusCode:  http.StatusOK,
			},
			{
				// The CORS behavior will not affect unauthenticated requests.
				// The request will be redirected to the login page.
				name:                "Passthru/Unauthenticated",
				shareLevel:          codersdk.WorkspaceAgentPortShareLevelAuthenticated,
				behavior:            codersdk.CORSBehaviorPassthru,
				expectedCORSHeaders: false,
				client:              unauthenticatedClient,
				expectedStatusCode:  http.StatusSeeOther,
			},
			// Owner
			{
				name:                "Default/Owner",
				shareLevel:          codersdk.WorkspaceAgentPortShareLevelAuthenticated, // Owner is not a valid share level for ports.
				behavior:            codersdk.CORSBehaviorSimple,
				expectedCORSHeaders: false,
				client:              ownerClient,
				expectedStatusCode:  http.StatusOK,
			},
			{ // fails
				name:                "Passthru/Owner",
				shareLevel:          codersdk.WorkspaceAgentPortShareLevelAuthenticated, // Owner is not a valid share level for ports.
				behavior:            codersdk.CORSBehaviorPassthru,
				expectedCORSHeaders: true,
				client:              ownerClient,
				expectedStatusCode:  http.StatusOK,
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
				defer cancel()

				appDetails := setupProxyTest(t, &DeploymentOptions{
					headers: testHeaders,
				})
				port, err := strconv.ParseInt(appDetails.Apps.Port.AppSlugOrPort, 10, 32)
				require.NoError(t, err)

				// Update the template CORS behavior.
				b := tc.behavior
				template, err := appDetails.SDKClient.UpdateTemplateMeta(ctx, appDetails.Workspace.TemplateID, codersdk.UpdateTemplateMeta{
					CORSBehavior: &b,
				})
				require.NoError(t, err)
				require.Equal(t, tc.behavior, template.CORSBehavior)

				// Set the port we have to be shared.
				_, err = appDetails.SDKClient.UpsertWorkspaceAgentPortShare(ctx, appDetails.Workspace.ID, codersdk.UpsertWorkspaceAgentPortShareRequest{
					AgentName:  proxyTestAgentName,
					Port:       int32(port),
					ShareLevel: tc.shareLevel,
					Protocol:   codersdk.WorkspaceAgentPortShareProtocolHTTP,
				})
				require.NoError(t, err)

				client := tc.client(t, appDetails)

				resp, err := requestWithRetries(ctx, t, client, http.MethodGet, appDetails.SubdomainAppURL(appDetails.Apps.Port).String(), nil)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, tc.expectedStatusCode, resp.StatusCode)

				if tc.expectedCORSHeaders {
					require.Equal(t, testHeaders.Get("Access-Control-Allow-Origin"), resp.Header.Get("Access-Control-Allow-Origin"), "allow origin did not match")
					require.Equal(t, testHeaders.Get("Access-Control-Allow-Methods"), resp.Header.Get("Access-Control-Allow-Methods"), "allow methods did not match")
				} else {
					require.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
					require.Empty(t, resp.Header.Get("Access-Control-Allow-Methods"))
				}
			})
		}
	})

	t.Run("AppSharing", func(t *testing.T) {
		t.Parallel()

		setup := func(t *testing.T, allowPathAppSharing, allowSiteOwnerAccess bool) (appDetails *Details, workspace codersdk.Workspace, agnt codersdk.WorkspaceAgent, user codersdk.User, ownerClient *codersdk.Client, client *codersdk.Client, clientInOtherOrg *codersdk.Client, clientWithNoAuth *codersdk.Client) {
			//nolint:gosec
			const password = "SomeSecurePassword!"

			appDetails = setupProxyTest(t, &DeploymentOptions{
				DangerousAllowPathAppSharing:         allowPathAppSharing,
				DangerousAllowPathAppSiteOwnerAccess: allowSiteOwnerAccess,
				// we make the workspace below
				noWorkspace: true,
			})

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			testutil.Cleanup(t, cancel)

			// Create a template-admin user in the same org. We don't use an owner
			// since they have access to everything.
			ownerClient = appDetails.SDKClient
			user, err := ownerClient.CreateUserWithOrgs(ctx, codersdk.CreateUserRequestWithOrgs{
				Email:           "user@coder.com",
				Username:        "user",
				Password:        password,
				OrganizationIDs: []uuid.UUID{appDetails.FirstUser.OrganizationID},
			})
			require.NoError(t, err)

			_, err = ownerClient.UpdateUserRoles(ctx, user.ID.String(), codersdk.UpdateRoles{
				Roles: []string{"template-admin", "member"},
			})
			require.NoError(t, err)

			client = codersdk.New(ownerClient.URL)
			loginRes, err := client.LoginWithPassword(ctx, codersdk.LoginWithPasswordRequest{
				Email:    user.Email,
				Password: password,
			})
			require.NoError(t, err)
			client.SetSessionToken(loginRes.SessionToken)
			client.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			}
			forceURLTransport(t, client)

			// Create workspace.
			port := appServer(t, nil, false, nil)
			workspace, _ = createWorkspaceWithApps(t, client, user.OrganizationIDs[0], user, port, false)

			// Verify that the apps have the correct sharing levels set.
			workspaceBuild, err := client.WorkspaceBuild(ctx, workspace.LatestBuild.ID)
			require.NoError(t, err)
			require.NotEmpty(t, workspaceBuild.Resources, "workspace build has no resources")
			require.NotEmpty(t, workspaceBuild.Resources[0].Agents, "workspace build has no agents")
			agnt = workspaceBuild.Resources[0].Agents[0]
			found := map[string]codersdk.WorkspaceAppSharingLevel{}
			expected := map[string]codersdk.WorkspaceAppSharingLevel{
				proxyTestAppNameFake:                      codersdk.WorkspaceAppSharingLevelOwner,
				proxyTestAppNameOwner:                     codersdk.WorkspaceAppSharingLevelOwner,
				proxyTestAppNameAuthenticated:             codersdk.WorkspaceAppSharingLevelAuthenticated,
				proxyTestAppNamePublic:                    codersdk.WorkspaceAppSharingLevelPublic,
				proxyTestAppNameAuthenticatedCORSPassthru: codersdk.WorkspaceAppSharingLevelAuthenticated,
				proxyTestAppNamePublicCORSPassthru:        codersdk.WorkspaceAppSharingLevelPublic,
				proxyTestAppNameAuthenticatedCORSDefault:  codersdk.WorkspaceAppSharingLevelAuthenticated,
				proxyTestAppNamePublicCORSDefault:         codersdk.WorkspaceAppSharingLevelPublic,
			}
			for _, app := range agnt.Apps {
				found[app.DisplayName] = app.SharingLevel
			}
			require.Equal(t, expected, found, "apps have incorrect sharing levels")

			// Create a user in a different org.
			otherOrg, err := ownerClient.CreateOrganization(ctx, codersdk.CreateOrganizationRequest{
				Name: "a-different-org",
			})
			require.NoError(t, err)
			userInOtherOrg, err := ownerClient.CreateUserWithOrgs(ctx, codersdk.CreateUserRequestWithOrgs{
				Email:           "no-template-access@coder.com",
				Username:        "no-template-access",
				Password:        password,
				OrganizationIDs: []uuid.UUID{otherOrg.ID},
			})
			require.NoError(t, err)

			clientInOtherOrg = codersdk.New(client.URL)
			loginRes, err = clientInOtherOrg.LoginWithPassword(ctx, codersdk.LoginWithPasswordRequest{
				Email:    userInOtherOrg.Email,
				Password: password,
			})
			require.NoError(t, err)
			clientInOtherOrg.SetSessionToken(loginRes.SessionToken)
			clientInOtherOrg.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			}
			forceURLTransport(t, clientInOtherOrg)

			// Create an unauthenticated codersdk client.
			clientWithNoAuth = codersdk.New(client.URL)
			clientWithNoAuth.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			}
			forceURLTransport(t, clientWithNoAuth)

			return appDetails, workspace, agnt, user, ownerClient, client, clientInOtherOrg, clientWithNoAuth
		}

		verifyAccess := func(t *testing.T, appDetails *Details, isPathApp bool, username, workspaceName, agentName, appName string, client *codersdk.Client, shouldHaveAccess, shouldRedirectToLogin bool) {
			t.Helper()

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
			defer cancel()

			// If the client has a session token, we also want to check that a
			// scoped key works.
			sessionTokens := []string{client.SessionToken()}
			if client.SessionToken() != "" {
				token, err := client.CreateToken(ctx, codersdk.Me, codersdk.CreateTokenRequest{
					Scope: codersdk.APIKeyScopeApplicationConnect,
				})
				require.NoError(t, err)

				sessionTokens = append(sessionTokens, token.Key)
			}

			for i, sessionToken := range sessionTokens {
				msg := fmt.Sprintf("client %d", i)

				app := App{
					Username:      username,
					WorkspaceName: workspaceName,
					AgentName:     agentName,
					AppSlugOrPort: appName,
					Query:         proxyTestAppQuery,
				}
				u := appDetails.SubdomainAppURL(app)
				if isPathApp {
					u = appDetails.PathAppURL(app)
				}

				client := appDetails.AppClient(t)
				client.SetSessionToken(sessionToken)
				res, err := requestWithRetries(ctx, t, client, http.MethodGet, u.String(), nil)
				require.NoError(t, err, msg)

				dump, err := httputil.DumpResponse(res, true)
				_ = res.Body.Close()
				require.NoError(t, err, msg)
				t.Log(u)
				t.Logf("response dump: %s", dump)

				if !shouldHaveAccess {
					if shouldRedirectToLogin {
						assert.Equal(t, http.StatusSeeOther, res.StatusCode, "should not have access, expected See Other redirect. "+msg)
						location, err := res.Location()
						require.NoError(t, err, msg)

						expectedPath := "/login"
						if !isPathApp || !appHostIsPrimary {
							expectedPath = "/api/v2/applications/auth-redirect"
						}
						assert.Equal(t, expectedPath, location.Path, "should not have access, expected redirect to applicable login endpoint. "+msg)
					} else {
						// If the user doesn't have access we return 404 to avoid
						// leaking information about the existence of the app.
						assert.Equal(t, http.StatusNotFound, res.StatusCode, "should not have access, expected not found. "+msg)
					}
				}

				if shouldHaveAccess {
					assert.Equal(t, http.StatusOK, res.StatusCode, "should have access, expected ok. "+msg)
					assert.Contains(t, string(dump), "hello world", "should have access, expected hello world. "+msg)
				}
			}
		}

		testLevels := func(t *testing.T, isPathApp, pathAppSharingEnabled, siteOwnerPathAppAccessEnabled bool) {
			appDetails, workspace, agnt, user, ownerClient, client, clientInOtherOrg, clientWithNoAuth := setup(t, pathAppSharingEnabled, siteOwnerPathAppAccessEnabled)

			allowedUnlessSharingDisabled := !isPathApp || pathAppSharingEnabled
			siteOwnerCanAccess := !isPathApp || siteOwnerPathAppAccessEnabled
			siteOwnerCanAccessShared := siteOwnerCanAccess || pathAppSharingEnabled

			deploymentConfig, err := ownerClient.DeploymentConfig(context.Background())
			require.NoError(t, err)

			assert.Equal(t, pathAppSharingEnabled, deploymentConfig.Values.Dangerous.AllowPathAppSharing.Value())
			assert.Equal(t, siteOwnerPathAppAccessEnabled, deploymentConfig.Values.Dangerous.AllowPathAppSiteOwnerAccess.Value())

			t.Run("LevelOwner", func(t *testing.T) {
				t.Parallel()

				// Site owner should be able to access all workspaces if
				// enabled.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNameOwner, ownerClient, siteOwnerCanAccess, false)

				// Owner should be able to access their own workspace.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNameOwner, client, true, false)

				// Authenticated users should not have access to a workspace that
				// they do not own.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNameOwner, clientInOtherOrg, false, false)

				// Unauthenticated user should not have any access.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNameOwner, clientWithNoAuth, false, true)
			})

			t.Run("LevelAuthenticated", func(t *testing.T) {
				t.Parallel()

				// Site owner should be able to access all workspaces if
				// enabled.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNameAuthenticated, ownerClient, siteOwnerCanAccessShared, false)

				// Owner should be able to access their own workspace.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNameAuthenticated, client, true, false)

				// Authenticated users should be able to access the workspace.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNameAuthenticated, clientInOtherOrg, allowedUnlessSharingDisabled, false)

				// Unauthenticated user should not have any access.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNameAuthenticated, clientWithNoAuth, false, true)
			})

			t.Run("LevelPublic", func(t *testing.T) {
				t.Parallel()

				// Site owner should be able to access all workspaces if
				// enabled.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNamePublic, ownerClient, siteOwnerCanAccessShared, false)

				// Owner should be able to access their own workspace.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNamePublic, client, true, false)

				// Authenticated users should be able to access the workspace.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNamePublic, clientInOtherOrg, allowedUnlessSharingDisabled, false)

				// Unauthenticated user should be able to access the workspace.
				verifyAccess(t, appDetails, isPathApp, user.Username, workspace.Name, agnt.Name, proxyTestAppNamePublic, clientWithNoAuth, allowedUnlessSharingDisabled, !allowedUnlessSharingDisabled)
			})
		}

		t.Run("Path", func(t *testing.T) {
			t.Parallel()

			t.Run("Default", func(t *testing.T) {
				t.Parallel()
				testLevels(t, true, false, false)
			})

			t.Run("AppSharingEnabled", func(t *testing.T) {
				t.Parallel()
				testLevels(t, true, true, false)
			})

			t.Run("SiteOwnerAccessEnabled", func(t *testing.T) {
				t.Parallel()
				testLevels(t, true, false, true)
			})

			t.Run("BothEnabled", func(t *testing.T) {
				t.Parallel()
				testLevels(t, true, false, true)
			})
		})

		t.Run("Subdomain", func(t *testing.T) {
			t.Parallel()
			testLevels(t, false, false, false)
		})
	})

	t.Run("WorkspaceAppsNonCanonicalHeaders", func(t *testing.T) {
		t.Parallel()

		// Start a TCP server that manually parses the request. Golang's HTTP
		// server canonicalizes all HTTP request headers it receives, so we
		// can't use it to test that we forward non-canonical headers.
		// #nosec
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		go func() {
			for {
				c, err := ln.Accept()
				if xerrors.Is(err, net.ErrClosed) {
					return
				}
				require.NoError(t, err)

				go func() {
					s := bufio.NewScanner(c)

					// Read request line.
					assert.True(t, s.Scan())
					reqLine := s.Text()
					assert.True(t, strings.HasPrefix(reqLine, fmt.Sprintf("GET /?%s HTTP/1.1", proxyTestAppQuery)))

					// Read headers and discard them. We collect the
					// Sec-WebSocket-Key header (with a capital S) to respond
					// with.
					secWebSocketKey := "(none found)"
					for s.Scan() {
						if s.Text() == "" {
							break
						}

						line := strings.TrimSpace(s.Text())
						if strings.HasPrefix(line, "Sec-WebSocket-Key: ") {
							secWebSocketKey = strings.TrimPrefix(line, "Sec-WebSocket-Key: ")
						}
					}

					// Write response containing text/plain with the
					// Sec-WebSocket-Key header.
					res := fmt.Sprintf("HTTP/1.1 204 No Content\r\nSec-WebSocket-Key: %s\r\nConnection: close\r\n\r\n", secWebSocketKey)
					_, err = c.Write([]byte(res))
					assert.NoError(t, err)
					err = c.Close()
					assert.NoError(t, err)
				}()
			}
		}()
		testutil.Cleanup(t, func() {
			_ = ln.Close()
		})
		tcpAddr, ok := ln.Addr().(*net.TCPAddr)
		require.True(t, ok)

		appDetails := setupProxyTest(t, &DeploymentOptions{
			// #nosec G115 - Safe conversion as TCP port numbers are within uint16 range (0-65535)
			port: uint16(tcpAddr.Port),
		})

		cases := []struct {
			name string
			u    *url.URL
		}{
			{
				name: "ProxyPath",
				u:    appDetails.PathAppURL(appDetails.Apps.Owner),
			},
			{
				name: "ProxySubdomain",
				u:    appDetails.SubdomainAppURL(appDetails.Apps.Owner),
			},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
				defer cancel()

				req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.u.String(), nil)
				require.NoError(t, err)

				// Use a non-canonical header name. The S in Sec-WebSocket-Key should be
				// capitalized according to the websocket spec, but Golang will
				// lowercase it to match the HTTP/1 spec.
				//
				// Setting the header on the map directly will force the header to not
				// be canonicalized on the client, but it will be canonicalized on the
				// server.
				secWebSocketKey := "test-dean-was-here"
				req.Header["Sec-WebSocket-Key"] = []string{secWebSocketKey}
				req.Header.Set(codersdk.SessionTokenHeader, appDetails.SDKClient.SessionToken())

				resp, err := doWithRetries(t, appDetails.AppClient(t), req)
				require.NoError(t, err)
				defer resp.Body.Close()

				// The response should be a 204 No Content with the Sec-WebSocket-Key
				// header set to the value we sent.
				res, err := httputil.DumpResponse(resp, true)
				require.NoError(t, err)
				t.Log(string(res))
				require.Equal(t, http.StatusNoContent, resp.StatusCode)
				require.Equal(t, secWebSocketKey, resp.Header.Get("Sec-WebSocket-Key"))
			})
		}
	})

	t.Run("CORSHeadersStripped", func(t *testing.T) {
		t.Parallel()

		appDetails := setupProxyTest(t, &DeploymentOptions{
			headers: http.Header{
				"X-Foobar":                         []string{"baz"},
				"Access-Control-Allow-Origin":      []string{"http://localhost"},
				"access-control-allow-origin":      []string{"http://localhost"},
				"Access-Control-Allow-Credentials": []string{"true"},
				"Access-Control-Allow-Methods":     []string{"PUT"},
				"Access-Control-Allow-Headers":     []string{"X-Foobar"},
				"Vary": []string{
					"Origin",
					"origin",
					"Access-Control-Request-Headers",
					"access-Control-request-Headers",
					"Access-Control-Request-Methods",
					"ACCESS-CONTROL-REQUEST-METHODS",
					"X-Foobar",
				},
			},
		})

		appURL := appDetails.SubdomainAppURL(appDetails.Apps.Owner)

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()

		resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, appURL.String(), nil)
		require.NoError(t, err)
		defer resp.Body.Close()

		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, []string(nil), resp.Header.Values("Access-Control-Allow-Origin"))
		require.Equal(t, []string(nil), resp.Header.Values("Access-Control-Allow-Credentials"))
		require.Equal(t, []string(nil), resp.Header.Values("Access-Control-Allow-Methods"))
		require.Equal(t, []string(nil), resp.Header.Values("Access-Control-Allow-Headers"))
		// Somehow there are two "Origin"s in Vary even though there should only be
		// one (from the CORS middleware), even if you remove the headers being sent
		// above.  When I do nothing else but change the expected value below to
		// have two "Origin"s suddenly Vary only has one.  It is somehow always the
		// opposite of whatever I put for the expected.  So, reluctantly, remove
		// duplicate "Origin" values.
		var deduped []string
		var addedOrigin bool
		for _, value := range resp.Header.Values("Vary") {
			if value != "Origin" || !addedOrigin {
				if value == "Origin" {
					addedOrigin = true
				}
				deduped = append(deduped, value)
			}
		}
		// Every app response also varies on Service-Worker.
		require.Equal(t, []string{"Origin", "X-Foobar", "Service-Worker"}, deduped)
		require.Equal(t, []string{"baz"}, resp.Header.Values("X-Foobar"))
	})

	t.Run("ReportStats", func(t *testing.T) {
		t.Parallel()

		reporter := &fakeStatsReporter{}
		appDetails := setupProxyTest(t, &DeploymentOptions{
			StatsCollectorOptions: workspaceapps.StatsCollectorOptions{
				Reporter:       reporter,
				ReportInterval: time.Hour,
				RollupWindow:   time.Minute,
			},
		})

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()

		u := appDetails.PathAppURL(appDetails.Apps.Owner)
		resp, err := requestWithRetries(ctx, t, appDetails.AppClient(t), http.MethodGet, u.String(), nil)
		require.NoError(t, err)
		defer resp.Body.Close()
		_, err = io.Copy(io.Discard, resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var stats []workspaceapps.StatsReport
		require.Eventually(t, func() bool {
			// Keep flushing until we get a non-empty stats report.
			appDetails.FlushStats()
			stats = reporter.stats()
			return len(stats) > 0
		}, testutil.WaitLong, testutil.IntervalFast, "stats not reported")

		assert.Equal(t, workspaceapps.AccessMethodPath, stats[0].AccessMethod)
		assert.Equal(t, "test-app-owner", stats[0].SlugOrPort)
		assert.Equal(t, 1, stats[0].Requests)
	})

	t.Run("WorkspaceOffline", func(t *testing.T) {
		t.Parallel()

		appDetails := setupProxyTest(t, nil)

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
		defer cancel()

		_ = coderdtest.MustTransitionWorkspace(t, appDetails.SDKClient, appDetails.Workspace.ID, codersdk.WorkspaceTransitionStart, codersdk.WorkspaceTransitionStop)

		u := appDetails.PathAppURL(appDetails.Apps.Owner)
		resp, err := appDetails.AppClient(t).Request(ctx, http.MethodGet, u.String(), nil)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		require.Equal(t, "text/html; charset=utf-8", resp.Header.Get("Content-Type"))
	})
}

type fakeStatsReporter struct {
	mu sync.Mutex
	s  []workspaceapps.StatsReport
}

func (r *fakeStatsReporter) stats() []workspaceapps.StatsReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.s
}

func (r *fakeStatsReporter) ReportAppStats(_ context.Context, stats []workspaceapps.StatsReport) error {
	r.mu.Lock()
	r.s = append(r.s, stats...)
	r.mu.Unlock()
	return nil
}

func testReconnectingPTY(ctx context.Context, t *testing.T, client *codersdk.Client, agentID uuid.UUID, signedToken string) {
	opts := workspacesdk.WorkspaceAgentReconnectingPTYOpts{
		AgentID:   agentID,
		Reconnect: uuid.New(),
		Width:     80,
		Height:    80,
		// --norc disables executing .bashrc, which is often used to customize the bash prompt
		Command:     "bash --norc",
		SignedToken: signedToken,
	}
	matchPrompt := func(line string) bool {
		return strings.Contains(line, "$ ") || strings.Contains(line, "# ")
	}
	matchEchoCommand := func(line string) bool {
		return strings.Contains(line, "echo test")
	}
	matchEchoOutput := func(line string) bool {
		return strings.Contains(line, "test") && !strings.Contains(line, "echo")
	}
	matchExitCommand := func(line string) bool {
		return strings.Contains(line, "exit")
	}
	matchExitOutput := func(line string) bool {
		return strings.Contains(line, "exit") || strings.Contains(line, "logout")
	}

	conn, err := workspacesdk.New(client).AgentReconnectingPTY(ctx, opts)
	require.NoError(t, err)
	defer conn.Close()

	tr := testutil.NewTerminalReader(t, conn)
	// Wait for the prompt before writing commands.  If the command arrives before the prompt is written, screen
	// will sometimes put the command output on the same line as the command and the test will flake
	require.NoError(t, tr.ReadUntil(ctx, matchPrompt), "find prompt")

	data, err := json.Marshal(workspacesdk.ReconnectingPTYRequest{
		Data: "echo test\r",
	})
	require.NoError(t, err)
	_, err = conn.Write(data)
	require.NoError(t, err)

	require.NoError(t, tr.ReadUntil(ctx, matchEchoCommand), "find echo command")
	require.NoError(t, tr.ReadUntil(ctx, matchEchoOutput), "find echo output")

	// Exit should cause the connection to close.
	data, err = json.Marshal(workspacesdk.ReconnectingPTYRequest{
		Data: "exit\r",
	})
	require.NoError(t, err)
	_, err = conn.Write(data)
	require.NoError(t, err)

	// Once for the input and again for the output.
	require.NoError(t, tr.ReadUntil(ctx, matchExitCommand), "find exit command")
	require.NoError(t, tr.ReadUntil(ctx, matchExitOutput), "find exit output")

	// Ensure the connection closes.
	require.ErrorIs(t, tr.ReadUntil(ctx, nil), io.EOF)
}

// Accessing an app should update the workspace's LastUsedAt.
// NOTE: Despite our efforts with the flush channel, this is inherently racy when used with
// parallel tests on the same workspace/app.
//
// This function accepts a timeout duration instead of a context so that
// it always gets a fresh deadline. Callers often reuse a context that
// has already been partially consumed by a preceding HTTP request (e.g.
// proxying to a fake unreachable app), which can leave too little time
// for the Eventually loop below and cause flakes.
// echoAppAuthHandler echoes the auth-related parts of the request it received
// in response headers so tests can inspect what the proxy forwarded.
var echoAppAuthHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Got-Session-Token-Header", r.Header.Get(codersdk.SessionTokenHeader))
	w.Header().Set("X-Got-Raw-Query", r.URL.RawQuery)
	w.Header().Set("X-Got-Authorization", r.Header.Get("Authorization"))
	w.WriteHeader(http.StatusOK)
})

// assertSessionTokenStripped requests appURL authenticated with sessionToken,
// once in the Coder-Session-Token header and once in the coder_session_token
// query parameter, and asserts that the app served by echoAppAuthHandler
// received neither while the rest of the request arrived unchanged.
func assertSessionTokenStripped(t *testing.T, client *codersdk.Client, appURL *url.URL, sessionToken string) {
	t.Helper()

	// Only the token each case sets may authenticate the request.
	client.SetSessionToken("")

	// The app's own Authorization header must reach the backend.
	const appAuthorization = "Bearer app-owned-token"
	// Unsorted and with a literal comma, which url.Values.Encode would
	// sort and escape, so any re-encoding is detected.
	const appQuery = "query=true&foo=bar,baz&a=1"

	cases := []struct {
		name    string
		setAuth func(r *http.Request)
	}{
		{
			name: "Header",
			setAuth: func(r *http.Request) {
				r.Header.Set(codersdk.SessionTokenHeader, sessionToken)
			},
		},
		{
			name: "QueryParameter",
			setAuth: func(r *http.Request) {
				r.URL.RawQuery += "&" + codersdk.SessionTokenCookie + "=" + url.QueryEscape(sessionToken)
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)

			u := *appURL
			u.RawQuery = appQuery
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", appAuthorization)
			c.setAuth(req)

			resp, err := doWithRetries(t, client, req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			assert.Empty(t, resp.Header.Get("X-Got-Session-Token-Header"))
			assert.Equal(t, appQuery, resp.Header.Get("X-Got-Raw-Query"))
			assert.Equal(t, appAuthorization, resp.Header.Get("X-Got-Authorization"))
		})
	}
}

func assertWorkspaceLastUsedAtUpdated(t testing.TB, details *Details, timeout time.Duration) {
	t.Helper()

	ctx := testutil.Context(t, timeout)

	require.NotNil(t, details.Workspace, "can't assert LastUsedAt on a nil workspace!")
	before, err := details.SDKClient.Workspace(ctx, details.Workspace.ID)
	require.NoError(t, err)
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		// We may need to flush multiple times, since the stats from the app we are testing might be
		// collected asynchronously from when we see the connection close, and thus, could race
		// against being flushed.
		details.FlushStats()
		after, err := details.SDKClient.Workspace(ctx, details.Workspace.ID)
		return assert.NoError(t, err) && after.LastUsedAt.After(before.LastUsedAt)
	}, testutil.IntervalMedium)
}

// Except when it sometimes shouldn't (e.g. no access)
// NOTE: Despite our efforts with the flush channel, this is inherently racy when used with
// parallel tests on the same workspace/app.
//
// See assertWorkspaceLastUsedAtUpdated for why this takes a duration
// instead of a context.
func assertWorkspaceLastUsedAtNotUpdated(t testing.TB, details *Details, timeout time.Duration) {
	t.Helper()

	ctx := testutil.Context(t, timeout)

	require.NotNil(t, details.Workspace, "can't assert LastUsedAt on a nil workspace!")
	before, err := details.SDKClient.Workspace(ctx, details.Workspace.ID)
	require.NoError(t, err)
	details.FlushStats()
	after, err := details.SDKClient.Workspace(ctx, details.Workspace.ID)
	require.NoError(t, err)
	require.Equal(t, before.LastUsedAt, after.LastUsedAt, "workspace LastUsedAt updated when it should not have been")
}

func generateBadJWE(t *testing.T, claims interface{}) string {
	t.Helper()
	var buf [32]byte
	_, err := rand.Read(buf[:])
	require.NoError(t, err)
	encrypt, err := jose.NewEncrypter(
		jose.A256GCM,
		jose.Recipient{
			Algorithm: jose.A256GCMKW,
			Key:       buf[:],
		}, &jose.EncrypterOptions{
			Compression: jose.DEFLATE,
		},
	)
	require.NoError(t, err)
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	signed, err := encrypt.Encrypt(payload)
	require.NoError(t, err)
	compact, err := signed.CompactSerialize()
	require.NoError(t, err)
	return compact
}

// generateBadJWT generates a JWT with a random key. It's intended to emulate the old-style JWT's we generated.
func generateBadJWT(t *testing.T, claims interface{}) string {
	t.Helper()

	var buf [64]byte
	_, err := rand.Read(buf[:])
	require.NoError(t, err)
	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.HS512,
		Key:       buf[:],
	}, nil)
	require.NoError(t, err)
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	signed, err := signer.Sign(payload)
	require.NoError(t, err)
	compact, err := signed.CompactSerialize()
	require.NoError(t, err)
	return compact
}

// browserSignIn opens the owner's subdomain app the way a browser does,
// keeping cookies in a jar and sending the session only to the dashboard,
// and checks that it signs in through wantSignInHost.
func browserSignIn(t *testing.T, appDetails *Details, wantSignInHost string) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	appClient := appDetails.AppClient(t)
	appClient.SetSessionToken("")

	next := appDetails.SubdomainAppURL(appDetails.Apps.Owner)
	var visited []string
	for range 10 {
		// Browsers lowercase hostnames.
		next.Host = strings.ToLower(next.Host)
		visited = append(visited, next.Host)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, next.String(), nil)
		require.NoError(t, err)
		client := appClient
		if next.Host == appDetails.SDKClient.URL.Host {
			// Only the dashboard has the user's session.
			client = appDetails.SDKClient
			req.Header.Set(codersdk.SessionTokenHeader, client.SessionToken())
		}
		for _, cookie := range jar.Cookies(next) {
			req.AddCookie(cookie)
		}
		resp, err := doWithRetries(t, client, req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		jar.SetCookies(next, resp.Cookies())

		if resp.StatusCode != http.StatusSeeOther {
			require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
			require.Equal(t, proxyTestAppBody, string(body))
			// The app, auth-redirect, the sign-in host, the app.
			require.Len(t, visited, 4)
			require.Equal(t, wantSignInHost, visited[2])
			return
		}
		next, err = next.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
	}
	t.Fatalf("sign-in did not finish, visited %v", visited)
}

// serviceWorkerScriptStatus requests u the way a browser fetches a service
// worker script and returns the response's status and headers.
func serviceWorkerScriptStatus(ctx context.Context, t *testing.T, client *codersdk.Client, u string, cookies ...*http.Cookie) (int, http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	require.NoError(t, err)
	req.Header.Set("Service-Worker", "script")
	req.Header.Set("Sec-Fetch-Dest", "serviceworker")
	if token := client.SessionToken(); token != "" {
		req.Header.Set(codersdk.SessionTokenHeader, token)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	resp, err := doWithRetries(t, client, req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header
}

// requireNoAppSessionCookie fails if cookies set an app session token.
func requireNoAppSessionCookie(t *testing.T, cookies []*http.Cookie) {
	t.Helper()
	for _, cookie := range cookies {
		require.False(t, strings.HasPrefix(cookie.Name, codersdk.SubdomainAppSessionTokenCookie), "unexpected cookie %q", cookie.Name)
		require.NotEqual(t, codersdk.PathAppSessionTokenCookie, cookie.Name)
	}
}

func mustFindCookie(t *testing.T, cookies []*http.Cookie, prefix string) *http.Cookie {
	t.Helper()
	for _, cookie := range cookies {
		t.Logf("testing cookie against prefix %q: %q", prefix, cookie.Name)
		if strings.HasPrefix(cookie.Name, prefix) {
			t.Logf("cookie %q found", cookie.Name)
			return cookie
		}
	}
	t.Fatalf("cookie with prefix %q not found", prefix)
	return nil
}
