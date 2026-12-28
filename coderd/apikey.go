package coderd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/apikey"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/telemetry"
	"github.com/coder/coder/v2/coderd/util/namesgenerator"
	"github.com/coder/coder/v2/codersdk"
)

// scopeDocsURL points at the scopes a token may request. The api_key_scope enum
// table in the API reference is a superset: it lists internal scopes too.
const scopeDocsURL = "https://coder.com/docs/reference/api-key-scopes"

// writeUnrequestableScope answers 400 for a scope name a token may not carry.
// It distinguishes an unknown name from an internal api_key_scope member and
// reports the relevant detail.
func writeUnrequestableScope(ctx context.Context, rw http.ResponseWriter, name rbac.ScopeName) {
	detail := fmt.Sprintf("unknown API key scope: %q. See %s for the scopes a token may request.", name, scopeDocsURL)
	if database.APIKeyScope(name).Valid() {
		detail = fmt.Sprintf("API key scope %q is internal and cannot be requested by a token. See %s for the scopes a token may request.", name, scopeDocsURL)
	}
	httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
		Message: "Failed to create API key.",
		Detail:  detail,
	})
}

func writeExceedsCaller(ctx context.Context, rw http.ResponseWriter, err error) {
	httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
		Message: "An API key cannot grant more than the API key creating it.",
		Detail:  err.Error(),
	})
}

// callerCanMintAPIKeys writes 403 and returns false when the request is
// authenticated with an OAuth2 provider app access token. Keys minted from
// such a token are not tied to the app, so revoking the app would not revoke
// them.
func (api *API) callerCanMintAPIKeys(ctx context.Context, rw http.ResponseWriter, r *http.Request) bool {
	caller := httpmw.APIKey(r)
	if caller.LoginType != database.LoginTypeOAuth2ProviderApp {
		return true
	}
	api.Logger.Warn(ctx, "disallowed creating api key with oauth2 provider app token",
		slog.F("user_id", caller.UserID), slog.F("api_key_id", caller.ID))
	httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
		Message: "OAuth2 provider app tokens cannot create API keys.",
	})
	return false
}

// Creates a new token API key with the given scope and lifetime.
//
// @Summary Create token API key
// @Description Creates an API token for the user and returns it in `key`, with the scopes, allow list, and lifetime you request.
// @Description Without `lifetime`, the token lasts for the deployment's default token lifetime, and `lifetime` can't exceed the deployment's maximum token lifetime, which is set separately for users with the Owner role.
// @Description The token can't grant more than the key you call with, and creating a token for another user requires permission to create API keys for that user.
// @Description If you authenticate with an OAuth2 provider access token, Coder returns HTTP 403 Forbidden.
// @ID create-token-api-key
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param request body codersdk.CreateTokenRequest true "Token to create. `lifetime` is a duration in nanoseconds. `scopes` lists the scopes to grant, from `GET /api/v2/auth/scopes`, and defaults to the scopes of the key you call with. `token_name` names the token, and a name is generated when you omit it. `allow_list` limits the resources the token can reach."
// @Success 201 {object} codersdk.GenerateAPIKeyResponse
// @Router /api/v2/users/{user}/keys/tokens [post]
func (api *API) postToken(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		user              = httpmw.UserParam(r)
		auditor           = api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.APIKey](rw, &audit.RequestParams{
			Audit:   *auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionCreate,
		})
	)
	aReq.Old = database.APIKey{}
	defer commitAudit()

	var createToken codersdk.CreateTokenRequest
	if !httpapi.Read(ctx, rw, r, &createToken) {
		return
	}

	// TODO(Cian): System users technically just have the 'member' role
	// and we don't want to disallow all members from creating API keys.
	if user.IsSystem {
		api.Logger.Warn(ctx, "disallowed creating api key for system user", slog.F("user_id", user.ID))
		httpapi.Forbidden(rw)
		return
	}
	if !api.callerCanMintAPIKeys(ctx, rw, r) {
		return
	}

	// This handler decides only which names may be requested. Rewriting an
	// accepted alias to the spelling the enum stores belongs to apikey.Generate,
	// which every caller goes through. The plural field wins when both are set.
	var scopes database.APIKeyScopes
	if len(createToken.Scopes) > 0 {
		scopes = make(database.APIKeyScopes, 0, len(createToken.Scopes))
		for _, s := range createToken.Scopes {
			name := rbac.ScopeName(s)
			if !rbac.IsExternalScope(name) {
				writeUnrequestableScope(ctx, rw, name)
				return
			}
			scopes = append(scopes, database.APIKeyScope(name))
		}
	} else if string(createToken.Scope) != "" {
		name := rbac.ScopeName(createToken.Scope)
		if !rbac.IsExternalScope(name) {
			writeUnrequestableScope(ctx, rw, name)
			return
		}
		scopes = database.APIKeyScopes{database.APIKeyScope(name)}
	}

	tokenName := namesgenerator.NameDigitWith("_")

	if len(createToken.TokenName) != 0 {
		tokenName = createToken.TokenName
	}

	params := apikey.CreateParams{
		UserID:          user.ID,
		LoginType:       database.LoginTypeToken,
		DefaultLifetime: api.DeploymentValues.Sessions.DefaultTokenDuration.Value(),
		Scopes:          scopes,
		TokenName:       tokenName,
	}

	if len(createToken.AllowList) > 0 {
		rbacAllowListElements := make([]rbac.AllowListElement, 0, len(createToken.AllowList))
		for _, t := range createToken.AllowList {
			entry, err := rbac.NewAllowListElement(string(t.Type), t.ID)
			if err != nil {
				httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
					Message: "Failed to create API key.",
					Detail:  err.Error(),
				})
				return
			}
			// A replica of the previous release fails to load an API key
			// whose allow list names a resource type it does not know.
			// chat_automation is new, so it stays out of allow lists
			// until a rolling upgrade can no longer meet such a replica.
			if entry.Type == rbac.ResourceChatAutomation.Type {
				httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
					Message: "Failed to create API key.",
					Detail:  "Resource type \"chat_automation\" cannot be used in an allow list yet.",
				})
				return
			}
			rbacAllowListElements = append(rbacAllowListElements, entry)
		}

		rbacAllowList, err := rbac.NormalizeAllowList(rbacAllowListElements)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Failed to create API key.",
				Detail:  err.Error(),
			})
			return
		}

		dbAllowList := make(database.AllowList, 0, len(rbacAllowList))
		for _, e := range rbacAllowList {
			dbAllowList = append(dbAllowList, rbac.AllowListElement{Type: e.Type, ID: e.ID})
		}

		params.AllowList = dbAllowList
	}

	if createToken.Lifetime != 0 {
		err := api.validateAPIKeyLifetime(ctx, user.ID, createToken.Lifetime)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Failed to validate create API key request.",
				Detail:  err.Error(),
			})
			return
		}
		params.ExpiresAt = dbtime.Now().Add(createToken.Lifetime)
		params.LifetimeSeconds = int64(createToken.Lifetime.Seconds())
	}

	cookie, key, err := api.createAPIKey(ctx, httpmw.APIKey(r), params)
	if err != nil {
		if errors.Is(err, apikey.ErrExceedsCaller) {
			writeExceedsCaller(ctx, rw, err)
			return
		}
		if database.IsUniqueViolation(err, database.UniqueIndexAPIKeyName) {
			httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
				Message: fmt.Sprintf("A token with name %q already exists.", tokenName),
				Validations: []codersdk.ValidationError{{
					Field:  "name",
					Detail: "This value is already in use and should be unique.",
				}},
			})
			return
		}
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to create API key.",
			Detail:  err.Error(),
		})
		return
	}
	aReq.New = *key
	httpapi.Write(ctx, rw, http.StatusCreated, codersdk.GenerateAPIKeyResponse{Key: cookie.Value})
}

// Creates a new session key, used for logging in via the CLI.
//
// @Summary Create new session key
// @Description Creates a session API key for the user, like the one the CLI uses to log in, and returns it in `key`.
// @Description The new key can't grant more than the key you call with, and creating a key for another user requires permission to create API keys for that user.
// @Description If you authenticate with an OAuth2 provider access token, Coder returns HTTP 403 Forbidden.
// @ID create-new-session-key
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 201 {object} codersdk.GenerateAPIKeyResponse
// @Router /api/v2/users/{user}/keys [post]
func (api *API) postAPIKey(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		user              = httpmw.UserParam(r)
		auditor           = api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.APIKey](rw, &audit.RequestParams{
			Audit:   *auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionCreate,
		})
	)
	aReq.Old = database.APIKey{}
	defer commitAudit()

	// TODO(Cian): System users technically just have the 'member' role
	// and we don't want to disallow all members from creating API keys.
	if user.IsSystem {
		api.Logger.Warn(ctx, "disallowed creating api key for system user", slog.F("user_id", user.ID))
		httpapi.Forbidden(rw)
		return
	}
	if !api.callerCanMintAPIKeys(ctx, rw, r) {
		return
	}

	cookie, key, err := api.createAPIKey(ctx, httpmw.APIKey(r), apikey.CreateParams{
		UserID:          user.ID,
		DefaultLifetime: api.DeploymentValues.Sessions.DefaultTokenDuration.Value(),
		LoginType:       database.LoginTypePassword,
		RemoteAddr:      r.RemoteAddr,
	})
	if errors.Is(err, apikey.ErrExceedsCaller) {
		writeExceedsCaller(ctx, rw, err)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to create API key.",
			Detail:  err.Error(),
		})
		return
	}

	aReq.New = *key
	// We intentionally do not set the cookie on the response here.
	// Setting the cookie will couple the browser session to the API
	// key we return here, meaning logging out of the website would
	// invalid your CLI key.
	httpapi.Write(ctx, rw, http.StatusCreated, codersdk.GenerateAPIKeyResponse{Key: cookie.Value})
}

// @Summary Get API key by ID
// @Description Returns the metadata of an API key by its ID, such as its scopes, expiry, and last use.
// @Description The response never includes the key secret.
// @Description You can read your own API keys, and reading another user's keys requires permission to read that user's API keys.
// @ID get-api-key-by-id
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param keyid path string true "ID of the API key, which is the part of the key before the hyphen." format(string)
// @Success 200 {object} codersdk.APIKey
// @Router /api/v2/users/{user}/keys/{keyid} [get]
func (api *API) apiKeyByID(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	keyID := chi.URLParam(r, "keyid")
	key, err := api.Database.GetAPIKeyByID(ctx, keyID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching API key.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, convertAPIKey(key))
}

// @Summary Get API key by token name
// @Description Returns the metadata of one of the user's API tokens by its token name, such as its scopes, expiry, and last use.
// @Description The response never includes the token secret.
// @Description You can read your own tokens, and reading another user's tokens requires permission to read that user's API keys.
// @ID get-api-key-by-token-name
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param keyname path string true "Name of the token, as set by `token_name` when you created it." format(string)
// @Success 200 {object} codersdk.APIKey
// @Router /api/v2/users/{user}/keys/tokens/{keyname} [get]
func (api *API) apiKeyByName(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx       = r.Context()
		user      = httpmw.UserParam(r)
		tokenName = chi.URLParam(r, "keyname")
	)

	token, err := api.Database.GetAPIKeyByName(ctx, database.GetAPIKeyByNameParams{
		TokenName: tokenName,
		UserID:    user.ID,
	})
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching API key.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, convertAPIKey(token))
}

// @Summary Get user tokens
// @Description Lists the user's API tokens, leaving out expired tokens unless `include_expired` is `true`.
// @Description Returns only the tokens you can read, so you can list your own tokens, and listing another user's tokens requires permission to read that user's API keys.
// @ID get-user-tokens
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {array} codersdk.APIKey
// @Param include_expired query bool false "Set to `true` to include expired tokens. The default is `false`."
// @Param include_all query bool false "Set to `true` to list the tokens of every user you can read instead of only this user's. The default is `false`."
// @Router /api/v2/users/{user}/keys/tokens [get]
func (api *API) tokens(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		user              = httpmw.UserParam(r)
		keys              []database.APIKey
		err               error
		queryStr          = r.URL.Query().Get("include_all")
		includeAll, _     = strconv.ParseBool(queryStr)
		expiredStr        = r.URL.Query().Get("include_expired")
		includeExpired, _ = strconv.ParseBool(expiredStr)
	)

	if includeAll {
		// get tokens for all users
		keys, err = api.Database.GetAPIKeysByLoginType(ctx, database.GetAPIKeysByLoginTypeParams{
			LoginType:      database.LoginTypeToken,
			IncludeExpired: includeExpired,
		})
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error fetching API keys.",
				Detail:  err.Error(),
			})
			return
		}
	} else {
		// get user's tokens only
		keys, err = api.Database.GetAPIKeysByUserID(ctx, database.GetAPIKeysByUserIDParams{LoginType: database.LoginTypeToken, UserID: user.ID, IncludeExpired: includeExpired})
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error fetching API keys.",
				Detail:  err.Error(),
			})
			return
		}
	}

	keys, err = AuthorizeFilter(api.HTTPAuth, r, policy.ActionRead, keys)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching keys.",
			Detail:  err.Error(),
		})
		return
	}

	var userIDs []uuid.UUID
	for _, key := range keys {
		userIDs = append(userIDs, key.UserID)
	}

	users, _ := api.Database.GetUsersByIDs(ctx, userIDs)
	usersByID := map[uuid.UUID]database.User{}
	for _, user := range users {
		usersByID[user.ID] = user
	}

	var apiKeys []codersdk.APIKeyWithOwner
	for _, key := range keys {
		if user, exists := usersByID[key.UserID]; exists {
			apiKeys = append(apiKeys, codersdk.APIKeyWithOwner{
				APIKey:   convertAPIKey(key),
				Username: user.Username,
			})
		} else {
			apiKeys = append(apiKeys, codersdk.APIKeyWithOwner{
				APIKey:   convertAPIKey(key),
				Username: "",
			})
		}
	}

	httpapi.Write(ctx, rw, http.StatusOK, apiKeys)
}

// @Summary Delete API key
// @Description Deletes an API key by its ID, so the key can no longer authenticate requests.
// @Description You can delete your own API keys, and deleting another user's key requires permission to delete that user's API keys.
// @ID delete-api-key
// @Security CoderSessionToken
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param keyid path string true "ID of the API key, which is the part of the key before the hyphen." format(string)
// @Success 204
// @Router /api/v2/users/{user}/keys/{keyid} [delete]
func (api *API) deleteAPIKey(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		keyID             = chi.URLParam(r, "keyid")
		auditor           = api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.APIKey](rw, &audit.RequestParams{
			Audit:   *auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionDelete,
		})
		key, err = api.Database.GetAPIKeyByID(ctx, keyID)
	)
	if err != nil {
		api.Logger.Warn(ctx, "get API Key for audit log")
	}
	aReq.Old = key
	defer commitAudit()

	err = api.Database.DeleteAPIKeyByID(ctx, keyID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error deleting API key.",
			Detail:  err.Error(),
		})
		return
	}

	rw.WriteHeader(http.StatusNoContent)
}

// @Summary Expire API key
// @Description Expires an API key immediately by setting its expiry to now, which keeps the key's record.
// @Description Does nothing when the key has already expired.
// @Description You can expire your own API keys, and expiring another user's key requires permission to update that user's API keys.
// @ID expire-api-key
// @Security CoderSessionToken
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param keyid path string true "ID of the API key, which is the part of the key before the hyphen." format(string)
// @Success 204
// @Failure 404 {object} codersdk.Response
// @Failure 500 {object} codersdk.Response
// @Router /api/v2/users/{user}/keys/{keyid}/expire [put]
func (api *API) expireAPIKey(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		keyID             = chi.URLParam(r, "keyid")
		auditor           = api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.APIKey](rw, &audit.RequestParams{
			Audit:   *auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionWrite,
		})
	)
	defer commitAudit()

	if err := api.Database.InTx(func(db database.Store) error {
		key, err := db.GetAPIKeyByID(ctx, keyID)
		if err != nil {
			return xerrors.Errorf("fetch API key: %w", err)
		}
		if !key.ExpiresAt.After(api.Clock.Now()) {
			return nil // Already expired
		}
		aReq.Old = key
		if err := db.UpdateAPIKeyByID(ctx, database.UpdateAPIKeyByIDParams{
			ID:        key.ID,
			LastUsed:  key.LastUsed,
			ExpiresAt: dbtime.Now(),
			IPAddress: key.IPAddress,
		}); err != nil {
			return xerrors.Errorf("expire API key: %w", err)
		}
		// Fetch the updated key for audit log.
		newKey, err := db.GetAPIKeyByID(ctx, keyID)
		if err != nil {
			api.Logger.Warn(ctx, "failed to fetch updated API key for audit log", slog.Error(err))
		} else {
			aReq.New = newKey
		}
		return nil
	}, nil); httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	} else if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error expiring API key.",
			Detail:  err.Error(),
		})
		return
	}

	rw.WriteHeader(http.StatusNoContent)
}

// @Summary Get token config
// @Description Returns the longest lifetime that a user's API tokens can have, in `max_token_lifetime`.
// @Description Users with the Owner role get the maximum admin token lifetime, and every other user gets the maximum token lifetime.
// @ID get-token-config
// @Security CoderSessionToken
// @Produce json
// @Tags General
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.TokenConfig
// @Router /api/v2/users/{user}/keys/tokens/tokenconfig [get]
func (api *API) tokenConfig(rw http.ResponseWriter, r *http.Request) {
	user := httpmw.UserParam(r)
	maxLifetime, err := api.getMaxTokenLifetime(r.Context(), user.ID)
	if err != nil {
		httpapi.Write(r.Context(), rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to get token configuration.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(
		r.Context(), rw, http.StatusOK,
		codersdk.TokenConfig{
			MaxTokenLifetime: maxLifetime,
		},
	)
}

func (api *API) validateAPIKeyLifetime(ctx context.Context, userID uuid.UUID, lifetime time.Duration) error {
	if lifetime <= 0 {
		return xerrors.New("lifetime must be positive number greater than 0")
	}

	maxLifetime, err := api.getMaxTokenLifetime(ctx, userID)
	if err != nil {
		return xerrors.Errorf("failed to get max token lifetime: %w", err)
	}

	if lifetime > maxLifetime {
		return xerrors.Errorf(
			"lifetime must be less than %v",
			maxLifetime,
		)
	}

	return nil
}

// getMaxTokenLifetime returns the maximum allowed token lifetime for a user.
// It distinguishes between regular users and owners.
func (api *API) getMaxTokenLifetime(ctx context.Context, userID uuid.UUID) (time.Duration, error) {
	subject, _, err := httpmw.UserRBACSubject(ctx, api.Database, userID, rbac.ScopeAll)
	if err != nil {
		return 0, xerrors.Errorf("failed to get user rbac subject: %w", err)
	}

	roles, err := subject.Roles.Expand()
	if err != nil {
		return 0, xerrors.Errorf("failed to expand user roles: %w", err)
	}

	maxLifetime := api.DeploymentValues.Sessions.MaximumTokenDuration.Value()
	for _, role := range roles {
		if role.Identifier.Name == codersdk.RoleOwner {
			// Owners have a different max lifetime.
			maxLifetime = api.DeploymentValues.Sessions.MaximumAdminTokenDuration.Value()
			break
		}
	}

	return maxLifetime, nil
}

// createAPIKey mints a key bounded by the caller's. Login flows have no caller
// and use createLoginAPIKey.
func (api *API) createAPIKey(ctx context.Context, caller database.APIKey, params apikey.CreateParams) (*http.Cookie, *database.APIKey, error) {
	params, err := apikey.InheritWithinCaller(caller, params)
	if err != nil {
		return nil, nil, err
	}
	return api.createLoginAPIKey(ctx, params)
}

func (api *API) createLoginAPIKey(ctx context.Context, params apikey.CreateParams) (*http.Cookie, *database.APIKey, error) {
	key, sessionToken, err := apikey.Generate(params)
	if err != nil {
		return nil, nil, xerrors.Errorf("generate API key: %w", err)
	}

	newkey, err := api.Database.InsertAPIKey(ctx, key)
	if err != nil {
		return nil, nil, xerrors.Errorf("insert API key: %w", err)
	}

	api.Telemetry.Report(&telemetry.Snapshot{
		APIKeys: []telemetry.APIKey{telemetry.ConvertAPIKey(newkey)},
	})

	return api.DeploymentValues.HTTPCookies.Apply(&http.Cookie{
		Name:     codersdk.SessionTokenCookie,
		Value:    sessionToken,
		Path:     "/",
		HttpOnly: true,
		// MaxAge is set so the browser persists the cookie to disk rather
		// than keeping it in memory as a session cookie. Standalone PWAs
		// (display: standalone) run in their own browser process, and
		// mobile OSes kill that process when the app is swiped away —
		// deleting in-memory cookies and forcing an unexpected login.
		//
		// We use a long static value (1 year) instead of the key's
		// LifetimeSeconds because the server refreshes the key's
		// ExpiresAt on activity but does not re-set the cookie. Tying
		// MaxAge to the key lifetime would cause the cookie to expire
		// client-side even when the server-side key is still valid.
		//
		// Security is not affected: the server validates ExpiresAt on
		// every request regardless of the cookie's MaxAge.
		MaxAge: int((365 * 24 * time.Hour).Seconds()),
	}), &newkey, nil
}
