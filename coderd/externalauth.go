package coderd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/oauth2"
	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/cryptokeys"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/cryptorand"
)

const externalAuthConnectStatePrefix = httpmw.OAuth2ConnectStatePrefix

// externalAuthConnectConfig asks GitHub for its account picker when a flow
// starts from the connect route. GitHub otherwise reuses the browser's
// session and earlier approval, and the token of whoever is signed in there
// is saved without a screen. Other providers get no prompt, because some
// refuse the request when they cannot honor the value.
type externalAuthConnectConfig struct {
	*externalauth.Config
}

func (c *externalAuthConnectConfig) AuthCodeURL(state string, opts ...oauth2.AuthCodeOption) string {
	if c.Type == codersdk.EnhancedExternalAuthProviderGitHub.String() && strings.HasPrefix(state, externalAuthConnectStatePrefix) {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "select_account"))
	}
	return c.Config.AuthCodeURL(state, opts...)
}

type externalAuthConnectClaims struct {
	jwtutils.RegisteredClaims

	AccountID  uuid.UUID `json:"account_id"`
	StartedBy  uuid.UUID `json:"started_by"`
	ProviderID string    `json:"provider_id"`
	State      string    `json:"state"`
}

// @Summary Get external auth by ID
// @Description Returns whether you are linked to an external authentication provider, such as GitHub or GitLab, and whether the link's token is still valid.
// @Description The response also lists the provider's app installations, when it supports them, and whether the provider supports the device flow.
// @Description Returns an unauthenticated result instead of an error when you have no link.
// @ID get-external-auth-by-id
// @Security CoderSessionToken
// @Tags Git
// @Produce json
// @Param externalauth path string true "ID of the external authentication provider, as configured for the deployment." format(string)
// @Success 200 {object} codersdk.ExternalAuth
// @Router /api/v2/external-auth/{externalauth} [get]
func (api *API) externalAuthByID(w http.ResponseWriter, r *http.Request) {
	api.readExternalAuthLink(w, r, httpmw.APIKey(r).UserID)
}

// @Summary Get external auth for user
// @Description Returns whether the user is linked to the external authentication provider and whether the link's token is still valid.
// @Description For a provider of the type `github`, `user` is the provider account that the link uses, when the provider reports it.
// @Description The user must be you or a service account.
// @Description Use it to check which provider account you connected for a service account.
// @Description Returns an unauthenticated result instead of an error when the user has no link.
// @ID get-external-auth-for-user
// @Security CoderSessionToken
// @Tags Git
// @Produce json
// @Param user path string true "User ID, name, or me"
// @Param externalauth path string true "Git Provider ID" format(string)
// @Success 200 {object} codersdk.ExternalAuth
// @Router /api/v2/users/{user}/external-auth/{externalauth} [get]
func (api *API) userExternalAuth(w http.ResponseWriter, r *http.Request) {
	user := httpmw.UserParam(r)
	if _, ok := api.authorizeConnectionAccount(w, r, user.ID); !ok {
		return
	}
	api.readExternalAuthLink(w, r, user.ID)
}

func (api *API) readExternalAuthLink(w http.ResponseWriter, r *http.Request, userID uuid.UUID) {
	config := httpmw.ExternalAuthParam(r)
	ctx := r.Context()

	res := codersdk.ExternalAuth{
		Authenticated:      false,
		Device:             config.DeviceAuth != nil,
		AppInstallURL:      config.AppInstallURL,
		DisplayName:        config.DisplayName,
		SupportsRevocation: config.RevokeURL != "",
		AppInstallations:   []codersdk.ExternalAuthAppInstallation{},
	}

	link, err := api.Database.GetExternalAuthLink(ctx, database.GetExternalAuthLinkParams{
		ProviderID: config.ID,
		UserID:     userID,
	})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			httpapi.Write(ctx, w, http.StatusInternalServerError, codersdk.Response{
				Message: "Failed to get external auth link.",
				Detail:  err.Error(),
			})
			return
		}

		httpapi.Write(ctx, w, http.StatusOK, res)
		return
	}
	// An expired token that can be refreshed is still a working link.
	// RefreshToken can return the refreshed link together with an error, so
	// the validation below decides whether the link works.
	if !link.OAuthToken().Valid() {
		link, err = config.RefreshToken(ctx, api.Database, link)
		if err != nil {
			api.Logger.Debug(ctx, "refresh external auth token", slog.Error(err))
		}
	}
	var eg errgroup.Group
	eg.Go(func() (err error) {
		res.Authenticated, res.User, err = config.ValidateToken(ctx, link.OAuthToken())
		return err
	})
	eg.Go(func() (err error) {
		res.AppInstallations, res.AppInstallable, err = config.AppInstallations(ctx, link.OAuthAccessToken)
		return err
	})
	err = eg.Wait()
	if err != nil {
		httpapi.Write(ctx, w, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to validate token.",
			Detail:  err.Error(),
		})
		return
	}
	if res.AppInstallations == nil {
		res.AppInstallations = []codersdk.ExternalAuthAppInstallation{}
	}
	httpapi.Write(ctx, w, http.StatusOK, res)
}

// @Summary Connect external auth for user
// @Description Starts the OAuth2 flow that connects an external authentication provider for the user and returns the URL to open in a browser.
// @Description The user must be you or a service account.
// @Description A service account cannot log in to the dashboard, so you connect the provider for the service account.
// @Description Open the URL in a browser that is logged in to Coder as the user who sent this request.
// @Description For a provider that uses the device flow, the route returns a 400 status code: use the device route instead.
// @ID connect-external-auth-for-user
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Git
// @Param user path string true "User ID, name, or me"
// @Param externalauth path string true "Git Provider ID" format(string)
// @Param request body codersdk.ExternalAuthConnectRequest true "Connect request"
// @Success 200 {object} codersdk.ExternalAuthConnectResponse
// @Router /api/v2/users/{user}/external-auth/{externalauth}/connect [post]
func (api *API) postUserExternalAuthConnect(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	config := httpmw.ExternalAuthParam(r)
	user := httpmw.UserParam(r)

	if _, ok := api.authorizeConnectionAccount(rw, r, user.ID); !ok {
		return
	}

	var req codersdk.ExternalAuthConnectRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if config.DeviceAuth != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Git auth provider uses the device flow.",
		})
		return
	}

	state, err := cryptorand.String(32)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error generating state string.",
			Detail:  err.Error(),
		})
		return
	}
	state = externalAuthConnectStatePrefix + state

	now := api.Clock.Now()
	token, err := jwtutils.Sign(ctx, api.ExternalAuthConnectKeyCache, &externalAuthConnectClaims{
		RegisteredClaims: jwtutils.RegisteredClaims{
			Issuer:    api.DeploymentID,
			Expiry:    jwt.NewNumericDate(now.Add(cryptokeys.ExternalAuthConnectTokenDuration)),
			NotBefore: jwt.NewNumericDate(now.Add(-time.Second)),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        uuid.NewString(),
		},
		AccountID:  user.ID,
		StartedBy:  httpmw.APIKey(r).UserID,
		ProviderID: config.ID,
		State:      state,
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error signing state jwt.",
			Detail:  err.Error(),
		})
		return
	}

	startURL, err := api.AccessURL.Parse(fmt.Sprintf("/external-auth/%s/callback", config.ID))
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to parse access URL.",
			Detail:  err.Error(),
		})
		return
	}
	query := url.Values{
		"oidc_merge_state": {state},
		"connect":          {token},
	}
	if req.Redirect != "" {
		query.Set("redirect", httpapi.SafeRedirectPath(req.Redirect))
	}
	startURL.RawQuery = query.Encode()

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.ExternalAuthConnectResponse{URL: startURL.String()})
}

// deleteExternalAuthByID only deletes the link on the Coder side, does not revoke the token on the provider side.
//
// @Summary Delete external auth user link by ID
// @Description Deletes your link to an external authentication provider.
// @Description Coder then tries to revoke the token at the provider, and `token_revoked` says whether that worked.
// @Description Returns `404` if you have no link to the provider.
// @ID delete-external-auth-user-link-by-id
// @Security CoderSessionToken
// @Tags Git
// @Produce json
// @Param externalauth path string true "ID of the external authentication provider, as configured for the deployment." format(string)
// @Success 200 {object} codersdk.DeleteExternalAuthByIDResponse
// @Router /api/v2/external-auth/{externalauth} [delete]
func (api *API) deleteExternalAuthByID(w http.ResponseWriter, r *http.Request) {
	api.deleteExternalAuthLink(w, r, httpmw.APIKey(r).UserID, httpmw.UserAuthorization(r.Context()).FriendlyName)
}

// @Summary Delete external auth link for user
// @Description Deletes the user's link to the external authentication provider and, when the provider supports it, revokes the token at the provider.
// @Description The response reports whether the token was revoked.
// @Description Use it to disconnect a provider for another user, such as a service account.
// @ID delete-external-auth-link-for-user
// @Security CoderSessionToken
// @Tags Git
// @Produce json
// @Param user path string true "User ID, name, or me"
// @Param externalauth path string true "Git Provider ID" format(string)
// @Success 200 {object} codersdk.DeleteExternalAuthByIDResponse
// @Router /api/v2/users/{user}/external-auth/{externalauth} [delete]
func (api *API) deleteUserExternalAuth(w http.ResponseWriter, r *http.Request) {
	user := httpmw.UserParam(r)
	if !api.Authorize(r, policy.ActionUpdatePersonal, user) {
		httpapi.Forbidden(w)
		return
	}
	api.deleteExternalAuthLink(w, r, user.ID, user.Username)
}

func (api *API) deleteExternalAuthLink(w http.ResponseWriter, r *http.Request, userID uuid.UUID, username string) {
	config := httpmw.ExternalAuthParam(r)
	ctx := r.Context()
	aReq, commitAudit := api.auditExternalAuthLink(w, r, database.AuditActionDelete, &externalAuthLinkAuditFields{ProviderID: config.ID})
	defer commitAudit()

	link, err := api.Database.GetExternalAuthLink(ctx, database.GetExternalAuthLinkParams{
		ProviderID: config.ID,
		UserID:     userID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpapi.ResourceNotFound(w)
			return
		}
		httpapi.Write(ctx, w, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to get external auth link during deletion.",
			Detail:  err.Error(),
		})
		return
	}
	aReq.Old = link.Auditable(username)

	err = api.Database.DeleteExternalAuthLink(ctx, database.DeleteExternalAuthLinkParams{
		ProviderID: config.ID,
		UserID:     userID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpapi.ResourceNotFound(w)
			return
		}
		httpapi.Write(ctx, w, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to delete external auth link.",
			Detail:  err.Error(),
		})
		return
	}

	ok, err := config.RevokeToken(ctx, link)
	resp := codersdk.DeleteExternalAuthByIDResponse{TokenRevoked: ok}

	if err != nil {
		resp.TokenRevocationError = err.Error()
	}
	httpapi.Write(ctx, w, http.StatusOK, resp)
}

// @Summary Post external auth device by ID
// @Description Finishes the device flow by exchanging the `device_code` for a token and linking it to your account, which creates the link or replaces the existing one.
// @Description Call it after the person has entered the `user_code` at the provider, and poll no faster than the `interval`, in seconds, that `GET /api/v2/external-auth/{externalauth}/device` returned.
// @Description Returns `400` if the provider rejects the code, for example because authorization is still pending, or doesn't support the device flow.
// @ID post-external-auth-device-by-id
// @Security CoderSessionToken
// @Tags Git
// @Param externalauth path string true "ID of the external authentication provider, as configured for the deployment." format(string)
// @Success 204
// @Router /api/v2/external-auth/{externalauth}/device [post]
func (api *API) postExternalAuthDeviceByID(rw http.ResponseWriter, r *http.Request) {
	api.exchangeExternalAuthDevice(rw, r, httpmw.APIKey(r).UserID, httpmw.UserAuthorization(r.Context()).FriendlyName)
}

// @Summary Post external auth device for user
// @Description Exchanges a device code for a token of the external authentication provider and saves the token as the user's link to the provider.
// @Description The user must be you or a service account.
// @Description Use this route to finish a device flow for a service account after you enter the user code at the provider.
// @Description For a provider that does not use the device flow, the route returns a 400 status code.
// @ID post-external-auth-device-for-user
// @Security CoderSessionToken
// @Accept json
// @Tags Git
// @Param user path string true "User ID, name, or me"
// @Param externalauth path string true "Git Provider ID" format(string)
// @Param request body codersdk.ExternalAuthDeviceExchange true "Device exchange request"
// @Success 204
// @Router /api/v2/users/{user}/external-auth/{externalauth}/device [post]
func (api *API) postUserExternalAuthDevice(rw http.ResponseWriter, r *http.Request) {
	user := httpmw.UserParam(r)
	if _, ok := api.authorizeConnectionAccount(rw, r, user.ID); !ok {
		return
	}
	api.exchangeExternalAuthDevice(rw, r, user.ID, user.Username)
}

func (api *API) exchangeExternalAuthDevice(rw http.ResponseWriter, r *http.Request, userID uuid.UUID, username string) {
	ctx := r.Context()
	config := httpmw.ExternalAuthParam(r)
	auditFields := &externalAuthLinkAuditFields{ProviderID: config.ID}
	aReq, commitAudit := api.auditExternalAuthLink(rw, r, database.AuditActionWrite, auditFields)
	defer commitAudit()

	var req codersdk.ExternalAuthDeviceExchange
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if config.DeviceAuth == nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Git auth provider does not support device flow.",
		})
		return
	}

	token, err := config.DeviceAuth.ExchangeDeviceCode(ctx, req.DeviceCode)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Failed to exchange device code.",
			Detail:  err.Error(),
		})
		return
	}

	// No extra data from device auth!
	if !api.saveExternalAuthLink(rw, r, aReq, config.ID, userID, username, token, pqtype.NullRawMessage{}) {
		return
	}
	auditFields.ProviderLogin = externalAuthProviderLogin(ctx, config, token)
	rw.WriteHeader(http.StatusNoContent)
}

// @Summary Get external auth device by ID.
// @Description Starts the device flow for an external authentication provider by requesting a device code from the provider.
// @Description Show the `user_code` and `verification_uri` to the person linking their account, then call `POST /api/v2/external-auth/{externalauth}/device` with the `device_code` to finish.
// @Description Returns `400` if the provider doesn't support the device flow.
// @ID get-external-auth-device-by-id
// @Security CoderSessionToken
// @Produce json
// @Tags Git
// @Param externalauth path string true "ID of the external authentication provider, as configured for the deployment." format(string)
// @Success 200 {object} codersdk.ExternalAuthDevice
// @Router /api/v2/external-auth/{externalauth}/device [get]
func (*API) externalAuthDeviceByID(rw http.ResponseWriter, r *http.Request) {
	config := httpmw.ExternalAuthParam(r)
	ctx := r.Context()

	if config.DeviceAuth == nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Git auth device flow not supported.",
		})
		return
	}

	deviceAuth, err := config.DeviceAuth.AuthorizeDevice(r.Context())
	if err != nil {
		httpapi.Write(r.Context(), rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to authorize device.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, deviceAuth)
}

func (api *API) externalAuthCallback(externalAuthConfig *externalauth.Config) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		var (
			ctx   = r.Context()
			state = httpmw.OAuth2(r)
		)
		auditFields := &externalAuthLinkAuditFields{ProviderID: externalAuthConfig.ID}
		aReq, commitAudit := api.auditExternalAuthLink(rw, r, database.AuditActionWrite, auditFields)
		defer commitAudit()

		accountID, username := httpmw.APIKey(r).UserID, httpmw.UserAuthorization(ctx).FriendlyName
		if account, ok := ctx.Value(externalAuthConnectAccountKey{}).(externalAuthConnectAccount); ok {
			accountID, username = account.id, account.username
		}

		extra, err := externalAuthConfig.GenerateTokenExtra(state.Token)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Failed to generate token extra.",
				Detail:  err.Error(),
			})
			return
		}
		if !api.saveExternalAuthLink(rw, r, aReq, externalAuthConfig.ID, accountID, username, state.Token, extra) {
			return
		}
		auditFields.ProviderLogin = externalAuthProviderLogin(ctx, externalAuthConfig, state.Token)

		redirect := state.Redirect
		if redirect == "" {
			// This is a nicely rendered screen on the frontend. Passing the query param lets the
			// FE know not to enter the authentication loop again, and instead display an error.
			redirect = fmt.Sprintf("/external-auth/%s?redirected=true", externalAuthConfig.ID)
			if accountID != httpmw.APIKey(r).UserID {
				// That screen shows the link of the caller and signs the
				// caller in when there is none. This one shows the account's.
				redirect = fmt.Sprintf("/external-auth/%s/users/%s", externalAuthConfig.ID, url.PathEscape(username))
			}
		}
		redirect = httpapi.SafeRedirectPath(redirect)
		http.Redirect(rw, r, redirect, http.StatusTemporaryRedirect)
	}
}

type externalAuthConnectAccount struct {
	id       uuid.UUID
	username string
}

type externalAuthConnectAccountKey struct{}

// externalAuthConnectFlow handles a flow that the connect endpoint started
// for a named account. The start URL carries the signed flow. The browser
// that opens it keeps the flow as a cookie, and the callback saves the link
// for the account in that cookie. A state without the prefix always saves
// for the caller, whatever cookie an abandoned flow left behind. This must
// run before the OAuth2 middleware, so that a refused flow is neither
// redirected to the provider nor has its code exchanged.
func (api *API) externalAuthConnectFlow(providerID string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			query := r.URL.Query()
			starting := query.Get("code") == ""
			state, token := query.Get("state"), ""
			if starting {
				state, token = query.Get("oidc_merge_state"), query.Get("connect")
			} else if cookie, err := r.Cookie(codersdk.ExternalAuthConnectCookie); err == nil {
				token = cookie.Value
			}
			if !strings.HasPrefix(state, externalAuthConnectStatePrefix) {
				next.ServeHTTP(rw, r)
				return
			}

			var claims externalAuthConnectClaims
			err := jwtutils.Verify(ctx, api.ExternalAuthConnectKeyCache, token, &claims, jwtutils.WithVerifyExpected(jwt.Expected{
				Issuer: api.DeploymentID,
				Time:   api.Clock.Now(),
			}))
			if err == nil && (claims.State != state || claims.ProviderID != providerID) {
				err = xerrors.New("flow is for another state or provider")
			}
			if err != nil {
				api.Logger.Debug(ctx, "external auth connect flow does not match the request", slog.Error(err))
				httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
					Message: "This external auth flow is missing or expired. Start it again.",
				})
				return
			}
			setCookie := func(value string, maxAge int) {
				http.SetCookie(rw, api.DeploymentValues.HTTPCookies.Apply(&http.Cookie{
					Name:     codersdk.ExternalAuthConnectCookie,
					Value:    value,
					Path:     "/",
					MaxAge:   maxAge,
					HttpOnly: true,
				}))
			}
			if !starting {
				// A cookie that fails the checks above may belong to a newer
				// flow, so only the flow that owns the cookie clears it.
				setCookie("", -1)
			}
			username, ok := api.authorizeConnectionCallback(rw, r, claims.StartedBy, claims.AccountID)
			if !ok {
				return
			}
			if starting {
				setCookie(token, int(cryptokeys.ExternalAuthConnectTokenDuration.Seconds()))
			}
			next.ServeHTTP(rw, r.WithContext(context.WithValue(ctx, externalAuthConnectAccountKey{}, externalAuthConnectAccount{
				id:       claims.AccountID,
				username: username,
			})))
		})
	}
}

// saveExternalAuthLink saves the token as the link of the user. It writes the
// response when it returns false.
func (api *API) saveExternalAuthLink(rw http.ResponseWriter, r *http.Request, aReq *audit.Request[database.AuditableExternalAuthLink], providerID string, userID uuid.UUID, username string, token *oauth2.Token, extra pqtype.NullRawMessage) bool {
	ctx := r.Context()
	oldLink, err := api.Database.GetExternalAuthLink(ctx, database.GetExternalAuthLinkParams{
		ProviderID: providerID,
		UserID:     userID,
	})
	var newLink database.ExternalAuthLink
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Failed to get external auth link.",
				Detail:  err.Error(),
			})
			return false
		}

		aReq.Action = database.AuditActionCreate
		newLink, err = api.Database.InsertExternalAuthLink(ctx, database.InsertExternalAuthLinkParams{
			ProviderID:             providerID,
			UserID:                 userID,
			CreatedAt:              dbtime.Now(),
			UpdatedAt:              dbtime.Now(),
			OAuthAccessToken:       token.AccessToken,
			OAuthAccessTokenKeyID:  sql.NullString{}, // dbcrypt will set as required
			OAuthRefreshToken:      token.RefreshToken,
			OAuthRefreshTokenKeyID: sql.NullString{}, // dbcrypt will set as required
			OAuthExpiry:            token.Expiry,
			OAuthExtra:             extra,
			OAuthExtraKeyID:        sql.NullString{}, // dbcrypt will set as required
		})
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Failed to insert external auth link.",
				Detail:  err.Error(),
			})
			return false
		}
	} else {
		aReq.Old = oldLink.Auditable(username)
		newLink, err = api.Database.UpdateExternalAuthLink(ctx, database.UpdateExternalAuthLinkParams{
			ProviderID:                providerID,
			UserID:                    userID,
			UpdatedAt:                 dbtime.Now(),
			OAuthAccessToken:          token.AccessToken,
			OAuthAccessTokenKeyID:     sql.NullString{}, // dbcrypt will update as required
			OAuthRefreshToken:         token.RefreshToken,
			OAuthRefreshTokenKeyID:    sql.NullString{}, // dbcrypt will update as required
			OAuthExpiry:               token.Expiry,
			OAuthExtra:                extra,
			OAuthExtraKeyID:           sql.NullString{}, // dbcrypt will update as required
			OauthRefreshFailureReason: "",
			RefreshLeaseExpiresAt:     sql.NullTime{},
		})
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Failed to update external auth link.",
				Detail:  err.Error(),
			})
			return false
		}
	}
	aReq.New = newLink.Auditable(username)
	return true
}

type externalAuthLinkAuditFields struct {
	ProviderID string `json:"provider_id"`
	// ProviderLogin is the provider account that a connect linked. A link
	// stores only tokens, so this entry is the lasting record of the account.
	ProviderLogin string `json:"provider_login,omitempty"`
}

// externalAuthProviderLogin returns the login of the provider account that
// owns the token, or "" when the provider does not name the account. The
// link is already saved, so a failure must not fail the request.
func externalAuthProviderLogin(ctx context.Context, config *externalauth.Config, token *oauth2.Token) string {
	if !config.ReportsUser() {
		return ""
	}
	_, user, err := config.ValidateToken(ctx, token)
	if err != nil || user == nil {
		return ""
	}
	return user.Login
}

func (api *API) auditExternalAuthLink(rw http.ResponseWriter, r *http.Request, action database.AuditAction, fields *externalAuthLinkAuditFields) (*audit.Request[database.AuditableExternalAuthLink], func()) {
	return audit.InitRequest[database.AuditableExternalAuthLink](rw, &audit.RequestParams{
		Audit:            *api.Auditor.Load(),
		Log:              api.Logger,
		Request:          r,
		Action:           action,
		AdditionalFields: fields,
	})
}

// listUserExternalAuths lists all external auths available to a user and
// their auth links if they exist.
//
// @Summary Get user external auths
// @Description Returns the external authentication providers configured for the deployment and your links to them.
// @Description The call also tries to refresh each link's token, and the response reports whether each link is still `authenticated`.
// @ID get-user-external-auths
// @Security CoderSessionToken
// @Produce json
// @Tags Git
// @Success 200 {object} codersdk.ExternalAuthLink
// @Router /api/v2/external-auth [get]
func (api *API) listUserExternalAuths(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := httpmw.APIKey(r)

	links, err := api.Database.GetExternalAuthLinksByUserID(ctx, key.UserID)
	if err != nil {
		if httpapi.Is404Error(err) {
			httpapi.ResourceNotFound(rw)
			return
		}
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user's external auths.",
			Detail:  err.Error(),
		})
		return
	}

	// This process of authenticating each external link increases the
	// response time. However, it is necessary to more correctly debug
	// authentication issues.
	// We can do this in parallel if we want to speed it up.
	configs := make(map[string]*externalauth.Config)
	for _, cfg := range api.ExternalAuthConfigs {
		configs[cfg.ID] = cfg
	}
	// Check if the links are authenticated.
	linkMeta := make(map[string]db2sdk.ExternalAuthMeta)
	for i, link := range links {
		if link.OAuthAccessToken != "" {
			cfg, ok := configs[link.ProviderID]
			if ok {
				newLink, err := cfg.RefreshToken(ctx, api.Database, link)
				meta := db2sdk.ExternalAuthMeta{
					Authenticated: err == nil,
				}
				if err != nil {
					meta.ValidateError = err.Error()
				}
				linkMeta[link.ProviderID] = meta

				// Update the link if it was potentially refreshed.
				if err == nil {
					links[i] = newLink
				}
			}
		}
	}

	// Note: It would be really nice if we could cfg.Validate() the links and
	// return their authenticated status. To do this, we would also have to
	// refresh expired tokens too. For now, I do not want to cause the excess
	// traffic on this request, so the user will have to do this with a separate
	// call.
	httpapi.Write(ctx, rw, http.StatusOK, codersdk.ListUserExternalAuthResponse{
		Providers: ExternalAuthConfigs(api.ExternalAuthConfigs),
		Links:     db2sdk.ExternalAuths(links, linkMeta),
	})
}

func ExternalAuthConfigs(auths []*externalauth.Config) []codersdk.ExternalAuthLinkProvider {
	out := make([]codersdk.ExternalAuthLinkProvider, 0, len(auths))
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		out = append(out, ExternalAuthConfig(auth))
	}
	return out
}

func ExternalAuthConfig(cfg *externalauth.Config) codersdk.ExternalAuthLinkProvider {
	return codersdk.ExternalAuthLinkProvider{
		ID:                            cfg.ID,
		Type:                          cfg.Type,
		Device:                        cfg.DeviceAuth != nil,
		DisplayName:                   cfg.DisplayName,
		DisplayIcon:                   cfg.DisplayIcon,
		AllowRefresh:                  !cfg.NoRefresh,
		AllowValidate:                 cfg.ValidateURL != "",
		SupportsRevocation:            cfg.RevokeURL != "",
		CodeChallengeMethodsSupported: slice.ToStrings(cfg.CodeChallengeMethodsSupported),
	}
}
