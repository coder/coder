package coderd_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v43/github"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/oidctest"
	"github.com/coder/coder/v2/coderd/cryptokeys"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/promoauth"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/agentsdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestExternalAuthByID(t *testing.T) {
	t.Parallel()
	t.Run("PKCEMissing", func(t *testing.T) {
		t.Parallel()
		const providerID = "fake-github"
		fake := oidctest.NewFakeIDP(t, oidctest.WithServing())

		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{
				fake.ExternalAuthConfig(t, providerID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderGitHub.String()
					cfg.CodeChallengeMethodsSupported = []promoauth.Oauth2PKCEChallengeMethod{}
				}),
			},
		})
		coderdtest.CreateFirstUser(t, client)
		auth, err := client.ExternalAuthByID(context.Background(), providerID)
		require.NoError(t, err)
		require.False(t, auth.Authenticated)
	})
	t.Run("Unauthenticated", func(t *testing.T) {
		t.Parallel()
		const providerID = "fake-github"
		fake := oidctest.NewFakeIDP(t, oidctest.WithServing())

		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{
				fake.ExternalAuthConfig(t, providerID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderGitHub.String()
				}),
			},
		})
		coderdtest.CreateFirstUser(t, client)
		auth, err := client.ExternalAuthByID(context.Background(), providerID)
		require.NoError(t, err)
		require.False(t, auth.Authenticated)
	})
	t.Run("AuthenticatedNoUser", func(t *testing.T) {
		// Ensures that a provider that can't obtain a user can
		// still return that the provider is authenticated.
		t.Parallel()
		const providerID = "fake-azure"
		fake := oidctest.NewFakeIDP(t, oidctest.WithServing())

		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{
				// AzureDevops doesn't have a user endpoint!
				fake.ExternalAuthConfig(t, providerID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderAzureDevops.String()
				}),
			},
		})

		coderdtest.CreateFirstUser(t, client)
		fake.ExternalLogin(t, client)

		auth, err := client.ExternalAuthByID(context.Background(), providerID)
		require.NoError(t, err)
		require.True(t, auth.Authenticated)
	})
	t.Run("AuthenticatedWithUser", func(t *testing.T) {
		t.Parallel()
		const providerID = "fake-github"
		fake := oidctest.NewFakeIDP(t, oidctest.WithServing())
		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{
				fake.ExternalAuthConfig(t, providerID, &oidctest.ExternalAuthConfigOptions{
					ValidatePayload: func(_ string) (interface{}, int, error) {
						return github.User{
							Login:     github.String("kyle"),
							AvatarURL: github.String("https://avatars.githubusercontent.com/u/12345678?v=4"),
						}, 0, nil
					},
				}, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderGitHub.String()
				}),
			},
		})

		coderdtest.CreateFirstUser(t, client)
		// Login to external auth provider
		fake.ExternalLogin(t, client)

		auth, err := client.ExternalAuthByID(context.Background(), providerID)
		require.NoError(t, err)
		require.True(t, auth.Authenticated)
		require.NotNil(t, auth.User)
		require.Equal(t, "kyle", auth.User.Login)
		require.True(t, auth.SupportsRevocation, "the provider has a revoke URL")
	})
	t.Run("ExpiredToken", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			noRefresh   bool
			readOnlyKey bool
			// validateFails makes the provider fail the validation that
			// follows the refresh.
			validateFails bool
			authenticated bool
		}{
			{name: "Refreshed", authenticated: true},
			// The refreshed token is saved before it is validated.
			{name: "RefreshedThenValidateFails", validateFails: true, authenticated: true},
			// The dashboard starts a new sign-in on this answer, so it must
			// not be an error.
			{name: "RefreshDisabled", noRefresh: true},
			// A refresh writes the link, which this key cannot do.
			{name: "ReadOnlyKey", readOnlyKey: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				const providerID = "fake-github"
				fake := oidctest.NewFakeIDP(t, oidctest.WithServing())
				var failValidation atomic.Bool
				owner, db := coderdtest.NewWithDatabase(t, &coderdtest.Options{
					ExternalAuthConfigs: []*externalauth.Config{
						fake.ExternalAuthConfig(t, providerID, &oidctest.ExternalAuthConfigOptions{
							ValidatePayload: func(string) (any, int, error) {
								if failValidation.CompareAndSwap(true, false) {
									return nil, http.StatusInternalServerError, nil
								}
								return github.User{}, 0, nil
							},
						}, func(cfg *externalauth.Config) {
							cfg.Type = codersdk.EnhancedExternalAuthProviderGitHub.String()
							cfg.NoRefresh = tc.noRefresh
						}),
					},
				})
				first := coderdtest.CreateFirstUser(t, owner)
				client, user := coderdtest.CreateAnotherUser(t, owner, first.OrganizationID)
				fake.ExternalLogin(t, client)

				ctx := testutil.Context(t, testutil.WaitLong)
				dbCtx := dbauthz.As(ctx, coderdtest.AuthzUserSubject(user))
				link, err := db.GetExternalAuthLink(dbCtx, database.GetExternalAuthLinkParams{
					ProviderID: providerID,
					UserID:     user.ID,
				})
				require.NoError(t, err)
				_, err = db.UpdateExternalAuthLink(dbCtx, database.UpdateExternalAuthLinkParams{
					ProviderID:        link.ProviderID,
					UserID:            link.UserID,
					UpdatedAt:         dbtime.Now(),
					OAuthAccessToken:  link.OAuthAccessToken,
					OAuthRefreshToken: link.OAuthRefreshToken,
					OAuthExpiry:       dbtime.Now().Add(-time.Hour),
					OAuthExtra:        link.OAuthExtra,
				})
				require.NoError(t, err)

				if tc.readOnlyKey {
					token, err := client.CreateToken(ctx, codersdk.Me, codersdk.CreateTokenRequest{
						Scopes: []codersdk.APIKeyScope{codersdk.APIKeyScopeUserReadPersonal},
					})
					require.NoError(t, err)
					client = codersdk.New(client.URL)
					client.SetSessionToken(token.Key)
				}

				failValidation.Store(tc.validateFails)
				auth, err := client.ExternalAuthByID(ctx, providerID)
				require.NoError(t, err)
				require.Equal(t, tc.authenticated, auth.Authenticated)
			})
		}
	})
	t.Run("AuthenticatedWithInstalls", func(t *testing.T) {
		t.Parallel()
		const providerID = "fake-github"
		fake := oidctest.NewFakeIDP(t, oidctest.WithServing())

		// routes includes a route for /install that returns a list of installations
		routes := (&oidctest.ExternalAuthConfigOptions{
			ValidatePayload: func(_ string) (interface{}, int, error) {
				return github.User{
					Login:     github.String("kyle"),
					AvatarURL: github.String("https://avatars.githubusercontent.com/u/12345678?v=4"),
				}, 0, nil
			},
		}).AddRoute("/installs", func(_ string, rw http.ResponseWriter, r *http.Request) {
			httpapi.Write(r.Context(), rw, http.StatusOK, struct {
				Installations []github.Installation `json:"installations"`
			}{
				Installations: []github.Installation{{
					ID: github.Int64(12345678),
					Account: &github.User{
						Login: github.String("coder"),
					},
				}},
			})
		})
		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{
				fake.ExternalAuthConfig(t, providerID, routes, func(cfg *externalauth.Config) {
					cfg.AppInstallationsURL = strings.TrimSuffix(cfg.ValidateURL, "/") + "/installs"
					cfg.Type = codersdk.EnhancedExternalAuthProviderGitHub.String()
				}),
			},
		})

		coderdtest.CreateFirstUser(t, client)
		fake.ExternalLogin(t, client)

		auth, err := client.ExternalAuthByID(context.Background(), providerID)
		require.NoError(t, err)
		require.True(t, auth.Authenticated)
		require.NotNil(t, auth.User)
		require.Equal(t, "kyle", auth.User.Login)
		require.NotNil(t, auth.AppInstallations)
		require.Len(t, auth.AppInstallations, 1)
	})
}

// TestExternalAuthManagement is for testing the apis interacting with
// external auths from the user perspective. We assume the external auth
// will always work, so we can test the managing apis like unlinking and
// listing.
func TestExternalAuthManagement(t *testing.T) {
	t.Parallel()
	t.Run("ListProviders", func(t *testing.T) {
		t.Parallel()
		const githubID = "fake-github"
		const gitlabID = "fake-gitlab"
		const slackID = "fake-slack"
		const azureID = "fake-azure"
		ghRevokeCalled := false
		slRevokeCalled := false
		azRevokeCalled := false

		ghRevoke := func() (int, error) {
			ghRevokeCalled = true
			return http.StatusNoContent, nil
		}
		slRevoke := func() (int, error) {
			slRevokeCalled = true
			return http.StatusOK, nil
		}
		azRevoke := func() (int, error) {
			azRevokeCalled = true
			return http.StatusForbidden, xerrors.New("some error")
		}

		github := oidctest.NewFakeIDP(t, oidctest.WithServing(), oidctest.WithRevokeTokenGitHub(ghRevoke))
		gitlab := oidctest.NewFakeIDP(t, oidctest.WithServing())
		slack := oidctest.NewFakeIDP(t, oidctest.WithServing(), oidctest.WithRevokeTokenRFC(slRevoke))
		azure := oidctest.NewFakeIDP(t, oidctest.WithServing(), oidctest.WithRevokeTokenRFC(azRevoke))

		owner := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{
				github.ExternalAuthConfig(t, githubID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderGitHub.String()
				}),
				gitlab.ExternalAuthConfig(t, gitlabID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderGitLab.String()
				}),
				slack.ExternalAuthConfig(t, slackID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderSlack.String()
					cfg.RevokeURL = ""
				}),
				azure.ExternalAuthConfig(t, azureID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderAzureDevopsEntra.String()
				}),
			},
		})
		ownerUser := coderdtest.CreateFirstUser(t, owner)
		// Just a regular user
		client, _ := coderdtest.CreateAnotherUser(t, owner, ownerUser.OrganizationID)
		ctx := testutil.Context(t, testutil.WaitLong)

		// List auths without any links.
		list, err := client.ListExternalAuths(ctx)
		require.NoError(t, err)
		require.Len(t, list.Providers, 4)
		require.Len(t, list.Links, 0)

		// Log into github and slack
		github.ExternalLogin(t, client)
		slack.ExternalLogin(t, client)
		azure.ExternalLogin(t, client)

		list, err = client.ListExternalAuths(ctx)
		require.NoError(t, err)
		require.Len(t, list.Providers, 4)
		require.Len(t, list.Links, 3)
		require.True(t, slices.ContainsFunc(list.Links, func(l codersdk.ExternalAuthLink) bool { return l.ProviderID == githubID }))
		require.True(t, slices.ContainsFunc(list.Links, func(l codersdk.ExternalAuthLink) bool { return l.ProviderID == slackID }))
		require.True(t, slices.ContainsFunc(list.Links, func(l codersdk.ExternalAuthLink) bool { return l.ProviderID == azureID }))
		require.False(t, ghRevokeCalled)
		require.False(t, slRevokeCalled)
		require.False(t, azRevokeCalled)

		// Unlink
		r, err := client.UnlinkExternalAuthByID(ctx, githubID)
		require.NoError(t, err)
		require.True(t, r.TokenRevoked)
		require.Empty(t, r.TokenRevocationError)
		require.True(t, ghRevokeCalled)

		r, err = client.UnlinkExternalAuthByID(ctx, slackID)
		require.NoError(t, err)
		require.False(t, r.TokenRevoked)
		require.Empty(t, r.TokenRevocationError)
		require.False(t, slRevokeCalled)

		r, err = client.UnlinkExternalAuthByID(ctx, azureID)
		require.NoError(t, err)
		require.False(t, r.TokenRevoked)
		require.Contains(t, r.TokenRevocationError, "some error")
		require.True(t, azRevokeCalled)

		list, err = client.ListExternalAuths(ctx)
		require.NoError(t, err)
		require.Len(t, list.Providers, 4)
		require.Len(t, list.Links, 0)
	})
	t.Run("RefreshAllProviders", func(t *testing.T) {
		t.Parallel()
		const githubID = "fake-github"
		const gitlabID = "fake-gitlab"

		githubCalled := false
		githubApp := oidctest.NewFakeIDP(t, oidctest.WithServing(), oidctest.WithRefresh(func(_ string) error {
			githubCalled = true
			return nil
		}))
		gitlabCalled := false
		gitlab := oidctest.NewFakeIDP(t, oidctest.WithServing(), oidctest.WithRefresh(func(_ string) error {
			gitlabCalled = true
			return nil
		}))

		owner, db := coderdtest.NewWithDatabase(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{
				githubApp.ExternalAuthConfig(t, githubID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderGitHub.String()
				}),
				gitlab.ExternalAuthConfig(t, gitlabID, nil, func(cfg *externalauth.Config) {
					cfg.Type = codersdk.EnhancedExternalAuthProviderGitLab.String()
				}),
			},
		})
		ownerUser := coderdtest.CreateFirstUser(t, owner)
		// Just a regular user
		client, user := coderdtest.CreateAnotherUser(t, owner, ownerUser.OrganizationID)
		ctx := testutil.Context(t, testutil.WaitLong)

		// Log into github & gitlab
		githubApp.ExternalLogin(t, client)
		gitlab.ExternalLogin(t, client)

		links, err := db.GetExternalAuthLinksByUserID(
			dbauthz.As(ctx, coderdtest.AuthzUserSubject(user)), user.ID)
		require.NoError(t, err)
		require.Len(t, links, 2)

		// Expire the links
		for _, l := range links {
			_, err := db.UpdateExternalAuthLink(dbauthz.As(ctx, coderdtest.AuthzUserSubject(user)), database.UpdateExternalAuthLinkParams{
				ProviderID:        l.ProviderID,
				UserID:            l.UserID,
				UpdatedAt:         dbtime.Now(),
				OAuthAccessToken:  l.OAuthAccessToken,
				OAuthRefreshToken: l.OAuthRefreshToken,
				OAuthExpiry:       time.Now().Add(time.Hour * -1),
				OAuthExtra:        l.OAuthExtra,
			})
			require.NoErrorf(t, err, "expire key for %s", l.ProviderID)
		}

		list, err := client.ListExternalAuths(ctx)
		require.NoError(t, err)
		require.Len(t, list.Links, 2)
		require.True(t, githubCalled, "github should be refreshed")
		require.True(t, gitlabCalled, "gitlab should be refreshed")
	})
}

func TestExternalAuthDevice(t *testing.T) {
	t.Parallel()
	// This is an example test on how to do device auth flow using our fake idp.
	t.Run("WithFakeIDP", func(t *testing.T) {
		t.Parallel()
		fake := oidctest.NewFakeIDP(t, oidctest.WithServing())
		externalID := "fake-idp"
		cfg := fake.ExternalAuthConfig(t, externalID, &oidctest.ExternalAuthConfigOptions{
			UseDeviceAuth: true,
		})

		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{cfg},
		})
		coderdtest.CreateFirstUser(t, client)
		// Login!
		fake.DeviceLogin(t, client, externalID)

		extAuth, err := client.ExternalAuthByID(context.Background(), externalID)
		require.NoError(t, err)
		require.True(t, extAuth.Authenticated)
	})

	t.Run("NotSupported", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{{
				ID: "test",
			}},
		})
		coderdtest.CreateFirstUser(t, client)
		_, err := client.ExternalAuthDeviceByID(context.Background(), "test")
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
	})
	t.Run("FetchCode", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpapi.Write(r.Context(), w, http.StatusOK, codersdk.ExternalAuthDevice{
				UserCode: "hey",
			})
		}))
		defer srv.Close()
		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{{
				ID: "test",
				DeviceAuth: &externalauth.DeviceAuth{
					ClientID: "test",
					CodeURL:  srv.URL,
					Scopes:   []string{"repo"},
				},
			}},
		})
		coderdtest.CreateFirstUser(t, client)
		device, err := client.ExternalAuthDeviceByID(context.Background(), "test")
		require.NoError(t, err)
		require.Equal(t, "hey", device.UserCode)
	})
	t.Run("ExchangeCode", func(t *testing.T) {
		t.Parallel()
		resp := externalauth.ExchangeDeviceCodeResponse{
			Error: "authorization_pending",
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpapi.Write(r.Context(), w, http.StatusOK, resp)
		}))
		defer srv.Close()
		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{{
				ID: "test",
				DeviceAuth: &externalauth.DeviceAuth{
					ClientID: "test",
					TokenURL: srv.URL,
					Scopes:   []string{"repo"},
				},
			}},
		})
		coderdtest.CreateFirstUser(t, client)
		err := client.ExternalAuthDeviceExchange(context.Background(), "test", codersdk.ExternalAuthDeviceExchange{
			DeviceCode: "hey",
		})
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
		require.Equal(t, "authorization_pending", sdkErr.Detail)

		resp = externalauth.ExchangeDeviceCodeResponse{
			AccessToken: "hey",
		}

		err = client.ExternalAuthDeviceExchange(context.Background(), "test", codersdk.ExternalAuthDeviceExchange{
			DeviceCode: "hey",
		})
		require.NoError(t, err)

		auth, err := client.ExternalAuthByID(context.Background(), "test")
		require.NoError(t, err)
		require.True(t, auth.Authenticated)
	})
	t.Run("TooManyRequests", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			// Github returns an html payload for this error.
			_, _ = w.Write([]byte(`Please wait a few minutes before you try again`))
		}))
		defer srv.Close()
		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{{
				ID: "test",
				DeviceAuth: &externalauth.DeviceAuth{
					ClientID: "test",
					CodeURL:  srv.URL,
					Scopes:   []string{"repo"},
				},
			}},
		})
		coderdtest.CreateFirstUser(t, client)
		_, err := client.ExternalAuthDeviceByID(context.Background(), "test")
		require.ErrorContains(t, err, "rate limit hit")
	})

	// If we forget to add the accept header, we get a form encoded body instead.
	t.Run("FormEncodedBody", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
			_, _ = w.Write([]byte(url.Values{"access_token": {"hey"}}.Encode()))
		}))
		defer srv.Close()
		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{{
				ID: "test",
				DeviceAuth: &externalauth.DeviceAuth{
					ClientID: "test",
					CodeURL:  srv.URL,
					Scopes:   []string{"repo"},
				},
			}},
		})
		coderdtest.CreateFirstUser(t, client)
		_, err := client.ExternalAuthDeviceByID(context.Background(), "test")
		require.Error(t, err)
		require.ErrorContains(t, err, "is form-url encoded")
	})
}

func TestExternalAuthConnectForUser(t *testing.T) {
	t.Parallel()

	const (
		browserID   = "browser"
		otherID     = "other-browser"
		deviceID    = "device"
		githubID    = "github"
		gitlabID    = "gitlab"
		statePrefix = "account-"
		redirect    = "/settings/account"
		startPath   = "/external-auth/" + browserID + "/callback"
		// providerLogin is the provider account that every flow signs in as.
		providerLogin = "ci-bot"
	)

	var exchangedCodes, exchangedDeviceCodes sync.Map
	deviceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exchangedDeviceCodes.Store(r.URL.Query().Get("device_code"), struct{}{})
		httpapi.Write(r.Context(), w, http.StatusOK, externalauth.ExchangeDeviceCodeResponse{AccessToken: "device-token"})
	}))
	t.Cleanup(deviceServer.Close)
	validateServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpapi.Write(r.Context(), w, http.StatusOK, github.User{Login: github.String(providerLogin)})
	}))
	t.Cleanup(validateServer.Close)
	githubType := codersdk.EnhancedExternalAuthProviderGitHub.String()
	browserConfig := func(id string) *externalauth.Config {
		return &externalauth.Config{
			InstrumentedOAuth2Config:      exchangeRecorder{&testutil.OAuth2Config{}, &exchangedCodes},
			ID:                            id,
			Type:                          githubType,
			ValidateURL:                   validateServer.URL,
			CodeChallengeMethodsSupported: []promoauth.Oauth2PKCEChallengeMethod{promoauth.PKCEChallengeMethodSha256},
			RefreshGroup:                  new(singleflight.Group),
		}
	}

	// typedConfig puts every authorize parameter in the redirect, as a real
	// provider's config does.
	typedConfig := func(id string, providerType codersdk.EnhancedExternalAuthProvider) *externalauth.Config {
		return &externalauth.Config{
			InstrumentedOAuth2Config: promoauth.NewFactory(prometheus.NewRegistry()).New(id, &oauth2.Config{
				Endpoint: oauth2.Endpoint{AuthURL: "https://provider.example.com/authorize"},
			}),
			ID:   id,
			Type: providerType.String(),
		}
	}

	mAudit := audit.NewMock()
	ownerClient, db := coderdtest.NewWithDatabase(t, &coderdtest.Options{
		Auditor: mAudit,
		ExternalAuthConfigs: []*externalauth.Config{
			browserConfig(browserID),
			browserConfig(otherID),
			typedConfig(githubID, codersdk.EnhancedExternalAuthProviderGitHub),
			typedConfig(gitlabID, codersdk.EnhancedExternalAuthProviderGitLab),
			{
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       deviceID,
				Type:                     githubType,
				ValidateURL:              validateServer.URL,
				DeviceAuth:               &externalauth.DeviceAuth{ClientID: "test", TokenURL: deviceServer.URL},
				RefreshGroup:             new(singleflight.Group),
			},
		},
	})
	owner := coderdtest.CreateFirstUser(t, ownerClient)
	orgID := owner.OrganizationID
	userAdminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, orgID, rbac.RoleUserAdmin())
	orgAdminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, orgID, rbac.ScopedRoleOrgAdmin(orgID))
	memberClient, member := coderdtest.CreateAnotherUser(t, ownerClient, orgID)
	// The API creates a service account only with a license.
	newServiceAccount := func(t *testing.T) (*codersdk.Client, database.User) {
		t.Helper()
		serviceAccount := dbgen.User(t, db, database.User{IsServiceAccount: true})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgID, UserID: serviceAccount.ID})
		_, token := dbgen.APIKey(t, db, database.APIKey{UserID: serviceAccount.ID})
		return codersdk.New(ownerClient.URL, codersdk.WithSessionToken(token)), serviceAccount
	}

	newBrowser := func(t *testing.T, client *codersdk.Client) *codersdk.Client {
		t.Helper()
		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		browser := codersdk.New(client.URL, codersdk.WithSessionToken(client.SessionToken()))
		browser.HTTPClient.Jar = jar
		browser.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		return browser
	}
	authorizeURL := func(ctx context.Context, t *testing.T, browser *codersdk.Client, startURL string, opts ...codersdk.RequestOption) *url.URL {
		t.Helper()
		res, err := browser.Request(ctx, http.MethodGet, startURL, nil, opts...)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusTemporaryRedirect, res.StatusCode)
		authURL, err := res.Location()
		require.NoError(t, err)
		return authURL
	}
	getStart := func(ctx context.Context, t *testing.T, browser *codersdk.Client, startURL string, opts ...codersdk.RequestOption) string {
		t.Helper()
		return authorizeURL(ctx, t, browser, startURL, opts...).Query().Get("state")
	}
	// postStart sends the request without the cookies of the browser, as a
	// command-line client does, and then opens the URL in the browser.
	postStart := func(ctx context.Context, t *testing.T, browser *codersdk.Client, providerID, user string) string {
		t.Helper()
		apiClient := codersdk.New(browser.URL, codersdk.WithSessionToken(browser.SessionToken()))
		resp, err := apiClient.UserExternalAuthConnect(ctx, user, providerID, codersdk.ExternalAuthConnectRequest{Redirect: redirect})
		require.NoError(t, err)
		return getStart(ctx, t, browser, resp.URL)
	}
	// Each flow has its own state, so the code tells the flows apart.
	codeOf := func(state string) string {
		return "code-" + state
	}
	callback := func(ctx context.Context, t *testing.T, browser *codersdk.Client, providerID, state string) (int, string) {
		t.Helper()
		res, err := browser.Request(ctx, http.MethodGet, "/external-auth/"+providerID+"/callback", nil,
			codersdk.WithQueryParam("code", codeOf(state)),
			codersdk.WithQueryParam("state", state),
		)
		require.NoError(t, err)
		defer res.Body.Close()
		return res.StatusCode, res.Header.Get("Location")
	}
	// connectBrowser starts the flow as starter and finishes it in a browser
	// that shares only the user with starter: it has its own session.
	connectBrowser := func(ctx context.Context, t *testing.T, starter *codersdk.Client, user string) {
		t.Helper()
		me, err := starter.User(ctx, codersdk.Me)
		require.NoError(t, err)
		_, session := dbgen.APIKey(t, db, database.APIKey{UserID: me.ID})
		browser := newBrowser(t, codersdk.New(starter.URL, codersdk.WithSessionToken(session)))
		resp, err := starter.UserExternalAuthConnect(ctx, user, browserID, codersdk.ExternalAuthConnectRequest{Redirect: redirect})
		require.NoError(t, err)
		status, location := callback(ctx, t, browser, browserID, getStart(ctx, t, browser, resp.URL))
		require.Equal(t, http.StatusTemporaryRedirect, status)
		require.Equal(t, redirect, location)
	}
	connectDevice := func(ctx context.Context, t *testing.T, starter *codersdk.Client, user string) {
		t.Helper()
		require.NoError(t, starter.UserExternalAuthDeviceExchange(ctx, user, deviceID, codersdk.ExternalAuthDeviceExchange{
			DeviceCode: uuid.NewString(),
		}))
	}
	connected := func(ctx context.Context, t *testing.T, client *codersdk.Client, providerID string) bool {
		t.Helper()
		auth, err := client.ExternalAuthByID(ctx, providerID)
		require.NoError(t, err)
		return auth.Authenticated
	}

	t.Run("Saves", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name       string
			starter    *codersdk.Client
			providerID string
			connect    func(ctx context.Context, t *testing.T, starter *codersdk.Client, user string)
		}{
			{"OwnerBrowser", ownerClient, browserID, connectBrowser},
			{"UserAdminBrowser", userAdminClient, browserID, connectBrowser},
			{"OwnerDevice", ownerClient, deviceID, connectDevice},
			{"UserAdminDevice", userAdminClient, deviceID, connectDevice},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				accountClient, account := newServiceAccount(t)
				tc.connect(ctx, t, tc.starter, account.ID.String())

				require.True(t, connected(ctx, t, accountClient, tc.providerID))
				require.False(t, connected(ctx, t, tc.starter, tc.providerID),
					"the user who connects for a service account must not get the link")

				auth, err := tc.starter.UserExternalAuthByID(ctx, account.ID.String(), tc.providerID)
				require.NoError(t, err)
				require.True(t, auth.Authenticated)
				require.NotNil(t, auth.User, "the starter must see which provider account the link uses")
				require.Equal(t, providerLogin, auth.User.Login)
			})
		}

		t.Run("MemberForItself", func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			connectBrowser(ctx, t, memberClient, codersdk.Me)
			require.True(t, connected(ctx, t, memberClient, browserID))
		})
	})

	t.Run("HostPrefixCookie", func(t *testing.T) {
		t.Parallel()

		dv := coderdtest.DeploymentValues(t)
		dv.HTTPCookies = codersdk.HTTPCookieConfig{EnableHostPrefix: true, Secure: true}
		client := coderdtest.New(t, &coderdtest.Options{
			DeploymentValues:    dv,
			ExternalAuthConfigs: []*externalauth.Config{browserConfig(browserID)},
		})
		coderdtest.CreateFirstUser(t, client)

		ctx := testutil.Context(t, testutil.WaitLong)
		browser := newBrowser(t, client)
		resp, err := client.UserExternalAuthConnect(ctx, codersdk.Me, browserID, codersdk.ExternalAuthConnectRequest{Redirect: redirect})
		require.NoError(t, err)
		state := getStart(ctx, t, browser, resp.URL)

		var connectCookies []string
		for _, cookie := range browser.HTTPClient.Jar.Cookies(client.URL) {
			if strings.HasSuffix(cookie.Name, codersdk.ExternalAuthConnectCookie) {
				connectCookies = append(connectCookies, cookie.Name)
			}
		}
		require.Equal(t, []string{"__Host-" + codersdk.ExternalAuthConnectCookie}, connectCookies)

		// Another host of the same site can set a cookie with the plain
		// name. Its longer path makes the browser send it first.
		browser.HTTPClient.Jar.SetCookies(client.URL, []*http.Cookie{{
			Name:  codersdk.ExternalAuthConnectCookie,
			Value: "planted",
			Path:  startPath,
		}})
		status, _ := callback(ctx, t, browser, browserID, state)
		require.Equal(t, http.StatusTemporaryRedirect, status)
		require.True(t, connected(ctx, t, client, browserID))
	})

	// Without a redirect the browser lands on the page that shows the link.
	// The page of the caller's own link starts a sign-in for the caller when
	// there is no link, so another account's link has its own page.
	t.Run("StartWithoutRedirect", func(t *testing.T) {
		t.Parallel()

		_, account := newServiceAccount(t)
		for _, tc := range []struct {
			name    string
			client  *codersdk.Client
			user    string
			landing string
		}{
			{"ForServiceAccount", ownerClient, account.ID.String(), "/external-auth/" + browserID + "/users/" + account.Username},
			{"ForItself", memberClient, codersdk.Me, "/external-auth/" + browserID + "?redirected=true"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				browser := newBrowser(t, tc.client)
				resp, err := browser.UserExternalAuthConnect(ctx, tc.user, browserID, codersdk.ExternalAuthConnectRequest{})
				require.NoError(t, err)
				status, location := callback(ctx, t, browser, browserID, getStart(ctx, t, browser, resp.URL))
				require.Equal(t, http.StatusTemporaryRedirect, status)
				require.Equal(t, tc.landing, location)
			})
		}
	})

	t.Run("AccountPicker", func(t *testing.T) {
		t.Parallel()

		_, account := newServiceAccount(t)
		for _, tc := range []struct {
			name       string
			providerID string
			connect    bool
			prompt     string
		}{
			{"GitHubConnect", githubID, true, "select_account"},
			{"GitHubDashboardSignIn", githubID, false, ""},
			// GitLab refuses select_account when the scope includes openid.
			{"GitLabConnect", gitlabID, true, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				browser := newBrowser(t, ownerClient)
				startURL := "/external-auth/" + tc.providerID + "/callback"
				if tc.connect {
					resp, err := browser.UserExternalAuthConnect(ctx, account.ID.String(), tc.providerID, codersdk.ExternalAuthConnectRequest{})
					require.NoError(t, err)
					startURL = resp.URL
				}
				require.Equal(t, tc.prompt, authorizeURL(ctx, t, browser, startURL).Query().Get("prompt"))
			})
		}
	})

	t.Run("StartRejected", func(t *testing.T) {
		t.Parallel()

		_, account := newServiceAccount(t)
		for _, tc := range []struct {
			name       string
			client     *codersdk.Client
			account    uuid.UUID
			providerID string
			status     int
		}{
			{"OrgAdminForServiceAccount", orgAdminClient, account.ID, browserID, http.StatusForbidden},
			{"OwnerForAnotherPerson", ownerClient, member.ID, browserID, http.StatusBadRequest},
			{"OwnerOnDeviceProvider", ownerClient, account.ID, deviceID, http.StatusBadRequest},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				res, err := tc.client.Request(ctx, http.MethodPost,
					fmt.Sprintf("/api/v2/users/%s/external-auth/%s/connect", tc.account, tc.providerID),
					codersdk.ExternalAuthConnectRequest{})
				require.NoError(t, err)
				defer res.Body.Close()
				require.Equal(t, tc.status, res.StatusCode)
			})
		}
	})

	t.Run("ReadRejected", func(t *testing.T) {
		t.Parallel()

		_, account := newServiceAccount(t)
		for _, tc := range []struct {
			name    string
			client  *codersdk.Client
			account uuid.UUID
			status  int
		}{
			{"OrgAdminForServiceAccount", orgAdminClient, account.ID, http.StatusForbidden},
			// The permission that lets a User Admin connect a service
			// account also covers an Owner, who is a person.
			{"UserAdminForOwner", userAdminClient, owner.UserID, http.StatusBadRequest},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				_, err := tc.client.UserExternalAuthByID(ctx, tc.account.String(), browserID)
				var sdkErr *codersdk.Error
				require.ErrorAs(t, err, &sdkErr)
				require.Equal(t, tc.status, sdkErr.StatusCode())
			})
		}
	})

	t.Run("StartURLRejected", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name   string
			opener *codersdk.Client
			signed bool
			status int
		}{
			{"WithoutSignedFlow", userAdminClient, false, http.StatusBadRequest},
			{"AnotherUserSignedIn", ownerClient, true, http.StatusForbidden},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				_, account := newServiceAccount(t)
				resp, err := userAdminClient.UserExternalAuthConnect(ctx, account.ID.String(), browserID, codersdk.ExternalAuthConnectRequest{})
				require.NoError(t, err)
				startURL, err := url.Parse(resp.URL)
				require.NoError(t, err)
				if !tc.signed {
					query := startURL.Query()
					query.Del("connect")
					startURL.RawQuery = query.Encode()
				}

				res, err := newBrowser(t, tc.opener).Request(ctx, http.MethodGet, startURL.String(), nil)
				require.NoError(t, err)
				defer res.Body.Close()
				require.Equal(t, tc.status, res.StatusCode)
				flowCookies := append(codersdk.OAuth2FlowCookies(), codersdk.ExternalAuthConnectCookie)
				require.False(t, slices.ContainsFunc(res.Cookies(), func(cookie *http.Cookie) bool {
					return slices.Contains(flowCookies, cookie.Name)
				}), "a refused flow must not start in this browser")
			})
		}
	})

	t.Run("DeviceRejected", func(t *testing.T) {
		t.Parallel()

		accountClient, account := newServiceAccount(t)
		personClient, person := coderdtest.CreateAnotherUser(t, ownerClient, orgID)
		for _, tc := range []struct {
			name          string
			client        *codersdk.Client
			accountClient *codersdk.Client
			account       uuid.UUID
			status        int
		}{
			{"OrgAdminForServiceAccount", orgAdminClient, accountClient, account.ID, http.StatusForbidden},
			{"OwnerForAnotherPerson", ownerClient, personClient, person.ID, http.StatusBadRequest},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				deviceCode := uuid.NewString()
				err := tc.client.UserExternalAuthDeviceExchange(ctx, tc.account.String(), deviceID, codersdk.ExternalAuthDeviceExchange{
					DeviceCode: deviceCode,
				})
				var sdkErr *codersdk.Error
				require.ErrorAs(t, err, &sdkErr)
				require.Equal(t, tc.status, sdkErr.StatusCode())
				_, exchanged := exchangedDeviceCodes.Load(deviceCode)
				require.False(t, exchanged, "a refused request must not spend the device code")
				require.False(t, connected(ctx, t, tc.accountClient, deviceID))
			})
		}
	})

	t.Run("CallbackRejected", func(t *testing.T) {
		t.Parallel()

		type flow struct {
			starter codersdk.User
			account database.User
			browser *codersdk.Client
		}
		for _, tc := range []struct {
			name        string
			start       func(ctx context.Context, t *testing.T, f *flow) string
			status      int
			keepsCookie bool
		}{
			{"NoCookie", func(ctx context.Context, t *testing.T, f *flow) string {
				state := postStart(ctx, t, f.browser, browserID, f.account.ID.String())
				f.browser.HTTPClient.Jar.SetCookies(f.browser.URL, []*http.Cookie{{
					Name: codersdk.ExternalAuthConnectCookie, Path: "/", MaxAge: -1,
				}})
				return state
			}, http.StatusBadRequest, false},
			{"AlteredCookie", func(ctx context.Context, t *testing.T, f *flow) string {
				state := postStart(ctx, t, f.browser, browserID, f.starter.ID.String())
				for _, cookie := range f.browser.HTTPClient.Jar.Cookies(f.browser.URL) {
					if cookie.Name != codersdk.ExternalAuthConnectCookie {
						continue
					}
					segments := strings.Split(cookie.Value, ".")
					payload, err := base64.RawURLEncoding.DecodeString(segments[1])
					require.NoError(t, err)
					altered := strings.Replace(string(payload), `"account_id":"`+f.starter.ID.String(), `"account_id":"`+f.account.ID.String(), 1)
					require.NotEqual(t, string(payload), altered)
					segments[1] = base64.RawURLEncoding.EncodeToString([]byte(altered))
					f.browser.HTTPClient.Jar.SetCookies(f.browser.URL, []*http.Cookie{{
						Name: codersdk.ExternalAuthConnectCookie, Value: strings.Join(segments, "."), Path: "/",
					}})
				}
				return state
			}, http.StatusBadRequest, true},
			{"CookieOfAnotherProvider", func(ctx context.Context, t *testing.T, f *flow) string {
				return postStart(ctx, t, f.browser, otherID, f.account.ID.String())
			}, http.StatusBadRequest, true},
			{"CookieOfAnotherState", func(ctx context.Context, t *testing.T, f *flow) string {
				postStart(ctx, t, f.browser, browserID, f.account.ID.String())
				state := statePrefix + uuid.NewString()
				f.browser.HTTPClient.Jar.SetCookies(f.browser.URL, []*http.Cookie{{
					Name: codersdk.OAuth2StateCookie, Value: state, Path: "/",
				}})
				return state
			}, http.StatusBadRequest, true},
			{"AnotherUserSignedIn", func(ctx context.Context, t *testing.T, f *flow) string {
				state := postStart(ctx, t, f.browser, browserID, f.account.ID.String())
				f.browser.SetSessionToken(ownerClient.SessionToken())
				return state
			}, http.StatusForbidden, false},
			{"StarterLostPermission", func(ctx context.Context, t *testing.T, f *flow) string {
				state := postStart(ctx, t, f.browser, browserID, f.account.ID.String())
				_, err := ownerClient.UpdateUserRoles(ctx, f.starter.ID.String(), codersdk.UpdateRoles{Roles: []string{}})
				require.NoError(t, err)
				return state
			}, http.StatusForbidden, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx := testutil.Context(t, testutil.WaitLong)
				starterClient, starter := coderdtest.CreateAnotherUser(t, ownerClient, orgID, rbac.RoleUserAdmin())
				_, account := newServiceAccount(t)
				f := &flow{starter: starter, account: account, browser: newBrowser(t, starterClient)}
				state := tc.start(ctx, t, f)

				status, _ := callback(ctx, t, f.browser, browserID, state)
				require.Equal(t, tc.status, status)
				_, err := db.GetExternalAuthLink(dbauthz.AsSystemRestricted(ctx), database.GetExternalAuthLinkParams{
					ProviderID: browserID,
					UserID:     account.ID,
				})
				require.ErrorIs(t, err, sql.ErrNoRows)
				require.False(t, connected(ctx, t, f.browser, browserID), "a refused flow must not fall back to the caller")
				_, exchanged := exchangedCodes.Load(codeOf(state))
				require.False(t, exchanged, "a refused flow must not spend the authorization code")
				keptCookie := slices.ContainsFunc(f.browser.HTTPClient.Jar.Cookies(f.browser.URL), func(cookie *http.Cookie) bool {
					return cookie.Name == codersdk.ExternalAuthConnectCookie
				})
				require.Equal(t, tc.keepsCookie, keptCookie, "a refused flow must delete its own cookie and no other flow's")
			})
		}
	})

	t.Run("ExpiredFlow", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		clock := quartz.NewMock(t)
		client := coderdtest.New(t, &coderdtest.Options{
			Clock:               clock,
			ExternalAuthConfigs: []*externalauth.Config{browserConfig(browserID)},
		})
		firstUser := coderdtest.CreateFirstUser(t, client)
		browser := newBrowser(t, client)
		state := postStart(ctx, t, browser, browserID, firstUser.UserID.String())

		// Token validation allows one minute of leeway after the expiry.
		clock.Advance(cryptokeys.ExternalAuthConnectTokenDuration + 2*time.Minute)
		status, _ := callback(ctx, t, browser, browserID, state)
		require.Equal(t, http.StatusBadRequest, status)
		require.False(t, connected(ctx, t, client, browserID))
	})

	t.Run("GetStartSavesForCaller", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		callerClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, orgID, rbac.RoleUserAdmin())
		accountClient, account := newServiceAccount(t)
		browser := newBrowser(t, callerClient)
		postStart(ctx, t, browser, browserID, account.ID.String())

		state := getStart(ctx, t, browser, startPath)
		require.False(t, strings.HasPrefix(state, statePrefix))
		status, _ := callback(ctx, t, browser, browserID, state)
		require.Equal(t, http.StatusTemporaryRedirect, status)
		require.True(t, connected(ctx, t, callerClient, browserID))
		require.False(t, connected(ctx, t, accountClient, browserID))
	})

	t.Run("DeleteForUser", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		adminClient, admin := coderdtest.CreateAnotherUser(t, ownerClient, orgID, rbac.RoleOwner())
		accountClient, account := coderdtest.CreateAnotherUser(t, ownerClient, orgID)
		_, unlinked := coderdtest.CreateAnotherUser(t, ownerClient, orgID)
		connectDevice(ctx, t, adminClient, admin.ID.String())
		connectDevice(ctx, t, accountClient, codersdk.Me)

		// A caller without permission must not learn whether a link exists.
		for _, userID := range []uuid.UUID{account.ID, unlinked.ID} {
			_, err := orgAdminClient.UnlinkUserExternalAuthByID(ctx, userID.String(), deviceID)
			var sdkErr *codersdk.Error
			require.ErrorAs(t, err, &sdkErr)
			require.Equal(t, http.StatusForbidden, sdkErr.StatusCode())
		}
		require.True(t, connected(ctx, t, accountClient, deviceID))

		_, err := adminClient.UnlinkUserExternalAuthByID(ctx, account.ID.String(), deviceID)
		require.NoError(t, err)
		require.False(t, connected(ctx, t, accountClient, deviceID))
		require.True(t, connected(ctx, t, adminClient, deviceID))
	})

	t.Run("Audit", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		accountClient, account := newServiceAccount(t)

		connectBrowser(ctx, t, ownerClient, account.ID.String())
		connectBrowser(ctx, t, ownerClient, account.ID.String())
		connectDevice(ctx, t, ownerClient, account.ID.String())
		_, err := ownerClient.UnlinkUserExternalAuthByID(ctx, account.ID.String(), browserID)
		require.NoError(t, err)
		accountBrowser := newBrowser(t, accountClient)
		status, _ := callback(ctx, t, accountBrowser, browserID, getStart(ctx, t, accountBrowser, startPath))
		require.Equal(t, http.StatusTemporaryRedirect, status)

		type entry struct {
			action   database.AuditAction
			provider string
			login    string
			actor    uuid.UUID
		}
		var entries []entry
		for _, log := range mAudit.AuditLogs() {
			if log.ResourceType != database.ResourceTypeExternalAuthLink || log.ResourceTarget != account.Username {
				continue
			}
			var fields struct {
				ProviderID    string `json:"provider_id"`
				ProviderLogin string `json:"provider_login"`
			}
			require.NoError(t, json.Unmarshal(log.AdditionalFields, &fields))
			entries = append(entries, entry{log.Action, fields.ProviderID, fields.ProviderLogin, log.UserID})
		}
		require.Equal(t, []entry{
			{database.AuditActionCreate, browserID, providerLogin, owner.UserID},
			{database.AuditActionWrite, browserID, providerLogin, owner.UserID},
			{database.AuditActionCreate, deviceID, providerLogin, owner.UserID},
			{database.AuditActionDelete, browserID, "", owner.UserID},
			{database.AuditActionCreate, browserID, providerLogin, account.ID},
		}, entries)
	})
}

// nolint:bodyclose
func TestExternalAuthCallback(t *testing.T) {
	t.Parallel()
	t.Run("NoMatchingConfig", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			IncludeProvisionerDaemon: true,
			ExternalAuthConfigs:      []*externalauth.Config{},
		})
		user := coderdtest.CreateFirstUser(t, client)
		authToken := uuid.NewString()
		version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
			Parse:          echo.ParseComplete,
			ProvisionPlan:  echo.PlanComplete,
			ProvisionGraph: echo.ProvisionGraphWithAgent(authToken),
		})
		template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
		coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
		workspace := coderdtest.CreateWorkspace(t, client, template.ID)
		coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)

		agentClient := agentsdk.New(client.URL, agentsdk.WithFixedToken(authToken))
		_, err := agentClient.ExternalAuth(context.Background(), agentsdk.ExternalAuthRequest{
			Match: "github.com",
		})
		var apiError *codersdk.Error
		require.ErrorAs(t, err, &apiError)
		require.Equal(t, http.StatusNotFound, apiError.StatusCode())
	})
	t.Run("ReturnsURL", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			IncludeProvisionerDaemon: true,
			ExternalAuthConfigs: []*externalauth.Config{{
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       "github",
				Regex:                    regexp.MustCompile(`github\.com`),
				Type:                     codersdk.EnhancedExternalAuthProviderGitHub.String(),
				RefreshGroup:             new(singleflight.Group),
			}},
		})
		user := coderdtest.CreateFirstUser(t, client)
		authToken := uuid.NewString()
		version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
			Parse:          echo.ParseComplete,
			ProvisionPlan:  echo.PlanComplete,
			ProvisionGraph: echo.ProvisionGraphWithAgent(authToken),
		})
		template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
		coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
		workspace := coderdtest.CreateWorkspace(t, client, template.ID)
		coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)

		agentClient := agentsdk.New(client.URL, agentsdk.WithFixedToken(authToken))
		token, err := agentClient.ExternalAuth(context.Background(), agentsdk.ExternalAuthRequest{
			Match: "github.com/asd/asd",
		})
		require.NoError(t, err)
		require.True(t, strings.HasSuffix(token.URL, fmt.Sprintf("/external-auth/%s", "github")), token.URL)
	})
	t.Run("UnauthorizedCallback", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			IncludeProvisionerDaemon: true,
			ExternalAuthConfigs: []*externalauth.Config{{
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       "github",
				Regex:                    regexp.MustCompile(`github\.com`),
				Type:                     codersdk.EnhancedExternalAuthProviderGitHub.String(),
				RefreshGroup:             new(singleflight.Group),
			}},
		})
		resp := coderdtest.RequestExternalAuthCallback(t, "github", client)
		require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	})
	t.Run("AuthorizedCallback", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			IncludeProvisionerDaemon: true,
			ExternalAuthConfigs: []*externalauth.Config{{
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       "github",
				Regex:                    regexp.MustCompile(`github\.com`),
				Type:                     codersdk.EnhancedExternalAuthProviderGitHub.String(),
				RefreshGroup:             new(singleflight.Group),
			}},
		})
		_ = coderdtest.CreateFirstUser(t, client)
		resp := coderdtest.RequestExternalAuthCallback(t, "github", client)
		require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
		location, err := resp.Location()
		require.NoError(t, err)
		require.Equal(t, "/external-auth/github", location.Path)

		// Callback again to simulate updating the token.
		resp = coderdtest.RequestExternalAuthCallback(t, "github", client)
		require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	})

	// Login routes accept merge states and share the state cookie with
	// external auth callbacks, which do not.
	t.Run("RejectsMergeStateFromLogin", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			GithubOAuth2Config: &coderd.GithubOAuth2Config{
				OAuth2Config: &testutil.OAuth2Config{},
			},
			ExternalAuthConfigs: []*externalauth.Config{{
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       "github",
				Regex:                    regexp.MustCompile(`github\.com`),
				Type:                     codersdk.EnhancedExternalAuthProviderGitHub.String(),
				RefreshGroup:             new(singleflight.Group),
			}},
		})
		_ = coderdtest.CreateFirstUser(t, client)

		state := httpmw.OAuth2MergeStatePrefix + uuid.NewString()
		browser := newOAuth2Browser(t)
		res := oauth2BrowserGet(t, browser, client, "/api/v2/users/oauth2/github/callback", url.Values{"oidc_merge_state": {state}}, "")
		require.Equal(t, http.StatusTemporaryRedirect, res.StatusCode)

		res = oauth2BrowserGet(t, browser, client, "/external-auth/github/callback", url.Values{"code": {"code"}, "state": {state}}, client.SessionToken())
		require.Equal(t, http.StatusUnauthorized, res.StatusCode)
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Contains(t, string(body), "State is not valid for this callback.")

		ctx := testutil.Context(t, testutil.WaitShort)
		auth, err := client.ExternalAuthByID(ctx, "github")
		require.NoError(t, err)
		require.False(t, auth.Authenticated, "external auth must not be linked")
	})

	t.Run("CustomRedirect", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			IncludeProvisionerDaemon: true,
			ExternalAuthConfigs: []*externalauth.Config{{
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       "github",
				Regex:                    regexp.MustCompile(`github\.com`),
				Type:                     codersdk.EnhancedExternalAuthProviderGitHub.String(),
				RefreshGroup:             new(singleflight.Group),
			}},
		})
		maliciousHost := "https://malicious.com"
		expectedURI := "/some/path?param=1"
		_ = coderdtest.CreateFirstUser(t, client)
		resp := coderdtest.RequestExternalAuthCallback(t, "github", client, func(req *http.Request) {
			req.AddCookie(&http.Cookie{
				Name:  codersdk.OAuth2RedirectCookie,
				Value: maliciousHost + expectedURI,
			})
		})
		require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
		location, err := resp.Location()
		require.NoError(t, err)
		require.Equal(t, expectedURI, location.RequestURI())
		require.Equal(t, client.URL.Host, location.Host)
		require.NotContains(t, location.String(), maliciousHost)
	})

	t.Run("NoAccountLookup", func(t *testing.T) {
		t.Parallel()

		var validations atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			validations.Add(1)
		}))
		defer srv.Close()
		client := coderdtest.New(t, &coderdtest.Options{
			ExternalAuthConfigs: []*externalauth.Config{{
				ValidateURL:              srv.URL,
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       "gitlab",
				Type:                     codersdk.EnhancedExternalAuthProviderGitLab.String(),
				RefreshGroup:             new(singleflight.Group),
			}},
		})
		_ = coderdtest.CreateFirstUser(t, client)

		resp := coderdtest.RequestExternalAuthCallback(t, "gitlab", client)
		require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
		require.Zero(t, validations.Load(), "this provider type cannot name the account")
	})

	t.Run("ValidateURL", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		srv := httptest.NewServer(nil)
		defer srv.Close()
		client := coderdtest.New(t, &coderdtest.Options{
			IncludeProvisionerDaemon: true,
			ExternalAuthConfigs: []*externalauth.Config{{
				ValidateURL:              srv.URL,
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       "github",
				Regex:                    regexp.MustCompile(`github\.com`),
				Type:                     codersdk.EnhancedExternalAuthProviderGitHub.String(),
				RefreshGroup:             new(singleflight.Group),
			}},
		})
		user := coderdtest.CreateFirstUser(t, client)
		authToken := uuid.NewString()
		version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
			Parse:          echo.ParseComplete,
			ProvisionPlan:  echo.PlanComplete,
			ProvisionGraph: echo.ProvisionGraphWithAgent(authToken),
		})
		template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
		coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
		workspace := coderdtest.CreateWorkspace(t, client, template.ID)
		coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)

		agentClient := agentsdk.New(client.URL, agentsdk.WithFixedToken(authToken))

		resp := coderdtest.RequestExternalAuthCallback(t, "github", client)
		require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)

		// If the validation URL says unauthorized, the callback
		// URL to re-authenticate should be returned.
		srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		})
		res, err := agentClient.ExternalAuth(ctx, agentsdk.ExternalAuthRequest{
			Match: "github.com/asd/asd",
		})
		require.NoError(t, err)
		require.NotEmpty(t, res.URL)

		// If the validation URL gives a non-OK status code, this
		// should be treated as an internal server error.
		srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("Something went wrong!"))
		})
		_, err = agentClient.ExternalAuth(ctx, agentsdk.ExternalAuthRequest{
			Match: "github.com/asd/asd",
		})
		var apiError *codersdk.Error
		require.ErrorAs(t, err, &apiError)
		require.Equal(t, http.StatusInternalServerError, apiError.StatusCode())
		require.Equal(t, "validate external auth token: status 400: body: Something went wrong!", apiError.Detail)
	})

	t.Run("ExpiredNoRefresh", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			IncludeProvisionerDaemon: true,
			ExternalAuthConfigs: []*externalauth.Config{{
				InstrumentedOAuth2Config: &testutil.OAuth2Config{
					Token: &oauth2.Token{
						AccessToken:  "token",
						RefreshToken: "something",
						Expiry:       dbtime.Now().Add(-time.Hour),
					},
				},
				ID:           "github",
				Regex:        regexp.MustCompile(`github\.com`),
				Type:         codersdk.EnhancedExternalAuthProviderGitHub.String(),
				NoRefresh:    true,
				RefreshGroup: new(singleflight.Group),
			}},
		})
		user := coderdtest.CreateFirstUser(t, client)
		authToken := uuid.NewString()
		version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
			Parse:          echo.ParseComplete,
			ProvisionPlan:  echo.PlanComplete,
			ProvisionGraph: echo.ProvisionGraphWithAgent(authToken),
		})
		template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
		coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
		workspace := coderdtest.CreateWorkspace(t, client, template.ID)
		coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)

		agentClient := agentsdk.New(client.URL, agentsdk.WithFixedToken(authToken))

		token, err := agentClient.ExternalAuth(context.Background(), agentsdk.ExternalAuthRequest{
			Match: "github.com/asd/asd",
		})
		require.NoError(t, err)
		require.NotEmpty(t, token.URL)

		// In the configuration, we set our OAuth provider
		// to return an expired token. Coder consumes this
		// and stores it.
		resp := coderdtest.RequestExternalAuthCallback(t, "github", client)
		require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)

		// Because the token is expired and `NoRefresh` is specified,
		// a redirect URL should be returned again.
		token, err = agentClient.ExternalAuth(context.Background(), agentsdk.ExternalAuthRequest{
			Match: "github.com/asd/asd",
		})
		require.NoError(t, err)
		require.NotEmpty(t, token.URL)
	})

	t.Run("FullFlow", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, &coderdtest.Options{
			IncludeProvisionerDaemon: true,
			ExternalAuthConfigs: []*externalauth.Config{{
				InstrumentedOAuth2Config: &testutil.OAuth2Config{},
				ID:                       "github",
				Regex:                    regexp.MustCompile(`github\.com`),
				Type:                     codersdk.EnhancedExternalAuthProviderGitHub.String(),
				RefreshGroup:             new(singleflight.Group),
			}},
		})
		user := coderdtest.CreateFirstUser(t, client)
		authToken := uuid.NewString()
		version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
			Parse:          echo.ParseComplete,
			ProvisionPlan:  echo.PlanComplete,
			ProvisionGraph: echo.ProvisionGraphWithAgent(authToken),
		})
		template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
		coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
		workspace := coderdtest.CreateWorkspace(t, client, template.ID)
		coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)

		agentClient := agentsdk.New(client.URL, agentsdk.WithFixedToken(authToken))

		token, err := agentClient.ExternalAuth(context.Background(), agentsdk.ExternalAuthRequest{
			Match: "github.com/asd/asd",
		})
		require.NoError(t, err)
		require.NotEmpty(t, token.URL)

		// Start waiting for the token callback...
		tokenChan := make(chan agentsdk.ExternalAuthResponse, 1)
		go func() {
			token, err := agentClient.ExternalAuth(context.Background(), agentsdk.ExternalAuthRequest{
				Match:  "github.com/asd/asd",
				Listen: true,
			})
			assert.NoError(t, err)
			tokenChan <- token
		}()

		time.Sleep(250 * time.Millisecond)

		resp := coderdtest.RequestExternalAuthCallback(t, "github", client)
		require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
		token = <-tokenChan
		require.Equal(t, "access_token", token.Username)

		token, err = agentClient.ExternalAuth(context.Background(), agentsdk.ExternalAuthRequest{
			Match: "github.com/asd/asd",
		})
		require.NoError(t, err)
	})
	t.Run("AgentAPIKeyScope", func(t *testing.T) {
		t.Parallel()

		for _, tt := range []struct {
			apiKeyScope  string
			expectsError bool
		}{
			{apiKeyScope: "all", expectsError: false},
			{apiKeyScope: "no_user_data", expectsError: true},
		} {
			t.Run(tt.apiKeyScope, func(t *testing.T) {
				t.Parallel()

				client := coderdtest.New(t, &coderdtest.Options{
					IncludeProvisionerDaemon: true,
					ExternalAuthConfigs: []*externalauth.Config{{
						InstrumentedOAuth2Config: &testutil.OAuth2Config{},
						ID:                       "github",
						Regex:                    regexp.MustCompile(`github\.com`),
						Type:                     codersdk.EnhancedExternalAuthProviderGitHub.String(),
						RefreshGroup:             new(singleflight.Group),
					}},
				})
				user := coderdtest.CreateFirstUser(t, client)
				authToken := uuid.NewString()
				version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
					Parse:          echo.ParseComplete,
					ProvisionPlan:  echo.PlanComplete,
					ProvisionGraph: echo.ProvisionGraphWithAgentAndAPIKeyScope(authToken, tt.apiKeyScope),
				})
				template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
				coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
				workspace := coderdtest.CreateWorkspace(t, client, template.ID)
				coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)

				agentClient := agentsdk.New(client.URL, agentsdk.WithFixedToken(authToken))

				token, err := agentClient.ExternalAuth(t.Context(), agentsdk.ExternalAuthRequest{
					Match: "github.com/asd/asd",
				})

				if tt.expectsError {
					require.Error(t, err)
					var sdkErr *codersdk.Error
					require.ErrorAs(t, err, &sdkErr)
					require.Equal(t, http.StatusForbidden, sdkErr.StatusCode())
					return
				}

				require.NoError(t, err)
				require.NotEmpty(t, token.URL)

				// Start waiting for the token callback...
				tokenChan := make(chan agentsdk.ExternalAuthResponse, 1)
				go func() {
					token, err := agentClient.ExternalAuth(t.Context(), agentsdk.ExternalAuthRequest{
						Match:  "github.com/asd/asd",
						Listen: true,
					})
					assert.NoError(t, err)
					tokenChan <- token
				}()

				time.Sleep(250 * time.Millisecond)

				resp := coderdtest.RequestExternalAuthCallback(t, "github", client)
				require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)

				token = <-tokenChan
				require.Equal(t, "access_token", token.Username)

				token, err = agentClient.ExternalAuth(t.Context(), agentsdk.ExternalAuthRequest{
					Match: "github.com/asd/asd",
				})
				require.NoError(t, err)
			})
		}
	})
}

// exchangeRecorder records the authorization codes that it exchanges.
type exchangeRecorder struct {
	*testutil.OAuth2Config
	codes *sync.Map
}

func (c exchangeRecorder) Exchange(ctx context.Context, code string, opts ...oauth2.AuthCodeOption) (*oauth2.Token, error) {
	c.codes.Store(code, struct{}{})
	return c.OAuth2Config.Exchange(ctx, code, opts...)
}
