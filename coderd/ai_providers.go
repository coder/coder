package coderd

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	aibridgeutils "github.com/coder/coder/v2/aibridge/utils"
	"github.com/coder/coder/v2/coderd/aibridged"
	aibridgedproto "github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/coder/v2/coderd/aibridgedserver"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	coderpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
)

// aiProviderTestTimeout bounds the wait for an AI Gateway to report a test
// result. It exceeds the gateway's own limit on the request to the provider.
const aiProviderTestTimeout = 30 * time.Second

// aiProvidersHandler registers the HTTP routes for runtime AI provider
// configuration at /api/v2/ai/providers.
func aiProvidersHandler(api *API, middlewares ...func(http.Handler) http.Handler) func(r chi.Router) {
	return func(r chi.Router) {
		r.Use(middlewares...)
		r.Get("/", api.aiProvidersList)
		r.Post("/", api.aiProvidersCreate)
		r.Post("/test", api.aiProvidersTest)
		r.Route("/{idOrName}", func(r chi.Router) {
			r.Get("/", api.aiProvidersGet)
			r.Patch("/", api.aiProvidersUpdate)
			r.Delete("/", api.aiProvidersDelete)
		})
	}
}

// @Summary List AI providers
// @Description Returns every AI provider configured for the deployment, including disabled ones, with each API key masked.
// @Description Coder Agents and AI Gateway use these providers to reach model APIs.
// @Description Any authenticated user can list AI providers, but the `base_url`, `api_keys`, `settings`, and `status` fields are empty unless you have permission to read AI provider configuration.
// @ID list-ai-providers
// @Security CoderSessionToken
// @Produce json
// @Tags AI Providers
// @Param include_deleted query bool false "Include deleted providers, which are returned without configuration. Each name appears once: its live provider if one exists, otherwise the most recently updated deleted one."
// @Success 200 {array} codersdk.AIProvider
// @Router /api/v2/ai/providers [get]
func (api *API) aiProvidersList(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	parser := httpapi.NewQueryParamParser()
	includeDeleted := parser.Boolean(r.URL.Query(), false, "include_deleted")
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid query parameters.",
			Validations: parser.Errors,
		})
		return
	}

	summaries, err := api.Database.GetAIProviderSummaries(ctx, includeDeleted)
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "list AI providers", slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error listing AI providers.",
			Detail:  err.Error(),
		})
		return
	}

	withConfig, err := api.aiProvidersWithConfig(ctx)
	if err != nil && !dbauthz.IsNotAuthorizedError(err) {
		api.Logger.Error(ctx, "list AI provider configuration", slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error listing AI providers.",
			Detail:  err.Error(),
		})
		return
	}

	out := make([]codersdk.AIProvider, 0, len(summaries))
	for _, row := range summaries {
		sdk, ok := withConfig[row.ID]
		if !ok {
			sdk = db2sdk.AIProviderFromSummary(row)
		}
		out = append(out, sdk)
	}
	httpapi.Write(ctx, rw, http.StatusOK, out)
}

func (api *API) aiProvidersWithConfig(ctx context.Context) (map[uuid.UUID]codersdk.AIProvider, error) {
	rows, err := api.Database.GetAIProviders(ctx, database.GetAIProvidersParams{
		IncludeDisabled: true,
	})
	if err != nil {
		return nil, xerrors.Errorf("get AI providers: %w", err)
	}
	keysByProvider, err := loadAIProviderKeysByProvider(ctx, api.Database)
	if err != nil {
		return nil, xerrors.Errorf("load AI provider keys: %w", err)
	}

	namesByHost := buildHostnameCollisionMap(rows)
	out := make(map[uuid.UUID]codersdk.AIProvider, len(rows))
	for _, row := range rows {
		sdk, err := db2sdk.AIProvider(row, keysByProvider[row.ID])
		if err != nil {
			return nil, xerrors.Errorf("convert AI provider %s: %w", row.ID, err)
		}
		sdk.Status = api.aiProviderStatus(row, namesByHost)
		out[row.ID] = sdk
	}
	return out, nil
}

// @Summary Get an AI provider
// @Description Returns an AI provider's configuration and routing warnings, with each API key masked.
// @Description Requires permission to read AI providers.
// @ID get-an-ai-provider
// @Security CoderSessionToken
// @Produce json
// @Tags AI Providers
// @Param idOrName path string true "AI provider ID, or its name, which is lowercase letters, digits, and hyphens."
// @Success 200 {object} codersdk.AIProvider
// @Router /api/v2/ai/providers/{idOrName} [get]
func (api *API) aiProvidersGet(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	row, err := lookupAIProvider(ctx, api.Database, chi.URLParam(r, "idOrName"))
	if err != nil {
		writeAIProviderError(ctx, api.Logger, rw, err, "lookup AI provider", "Internal error fetching AI provider.")
		return
	}

	keys, err := api.Database.GetAIProviderKeysByProviderID(ctx, row.ID)
	if err != nil {
		api.Logger.Error(ctx, "fetch AI provider keys", slog.F("provider_id", row.ID), slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error loading AI provider keys.",
			Detail:  err.Error(),
		})
		return
	}

	sdk, err := db2sdk.AIProvider(row, keys)
	if err != nil {
		api.Logger.Error(ctx, "convert AI provider", slog.F("provider_id", row.ID), slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error converting AI provider.",
			Detail:  err.Error(),
		})
		return
	}
	sdk.Status = api.aiProviderStatusFromDB(ctx, row)
	httpapi.Write(ctx, rw, http.StatusOK, sdk)
}

// @Summary Create an AI provider
// @Description Creates an AI provider that Coder Agents and AI Gateway can use to reach a model API.
// @Description Set `type`, `name` (lowercase letters, digits, and single hyphens between words), `enabled`, and `base_url` (an absolute `http` or `https` URL), and optionally `api_keys`.
// @Description Providers of type `bedrock` use `settings` for credentials, so they don't accept `api_keys`.
// @Description Returns `409` when a provider with that name exists.
// @Description Requires permission to create AI providers.
// @ID create-an-ai-provider
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags AI Providers
// @Param request body codersdk.CreateAIProviderRequest true "AI provider to create."
// @Success 201 {object} codersdk.AIProvider
// @Router /api/v2/ai/providers [post]
func (api *API) aiProvidersCreate(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		auditor           = api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.AIProvider](rw, &audit.RequestParams{
			Audit:   *auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionCreate,
		})
	)
	defer commitAudit()

	// Provider configuration has side effects outside the database, notably
	// the Bedrock profile lookup below, so the permission is checked before
	// any of them rather than only by dbauthz on the write.
	if !api.Authorize(r, policy.ActionCreate, rbac.ResourceAIProvider) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.CreateAIProviderRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if validations := req.Validate(); len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid AI provider request.",
			Validations: validations,
		})
		return
	}

	// Generate the server-owned external ID when the provider assumes a role.
	ensureBedrockExternalID(&req.Settings)

	// Resolve application inference profile ARNs before storing them, so an
	// unresolvable profile is never written and the gateway never calls the
	// Bedrock control plane.
	resolved, err := resolveBedrockProfiles(ctx, req.Settings)
	if err != nil {
		api.writeAIProviderResolutionError(ctx, rw, err)
		return
	}
	applyBedrockResolution(&req.Settings, resolved)

	settings, err := encodeAIProviderSettings(req.Settings)
	if err != nil {
		api.Logger.Error(ctx, "encode AI provider settings", slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error encoding settings.",
			Detail:  err.Error(),
		})
		return
	}

	var (
		row  database.AIProvider
		keys []database.AIProviderKey
	)
	err = api.Database.InTx(func(tx database.Store) error {
		var txErr error
		row, txErr = tx.InsertAIProvider(ctx, database.InsertAIProviderParams{
			ID:          uuid.New(),
			Type:        database.AIProviderType(req.Type),
			Name:        req.Name,
			DisplayName: sql.NullString{String: req.DisplayName, Valid: req.DisplayName != ""},
			Icon:        req.Icon,
			Enabled:     req.Enabled,
			BaseUrl:     req.BaseURL,
			Settings:    settings,
			// SettingsKeyID is set by the dbcrypt wrapper.
			SettingsKeyID:       sql.NullString{},
			SupportsKeylessAuth: req.Settings.KeylessAuth(),
		})
		if txErr != nil {
			return txErr
		}

		keys, txErr = insertAIProviderKeys(ctx, tx, row.ID, req.APIKeys)
		return txErr
	}, &database.TxOptions{TxIdentifier: "create_ai_provider"})
	if err != nil {
		if database.IsUniqueViolation(err) {
			api.Logger.Warn(ctx, "create AI provider: duplicate name", slog.F("name", req.Name), slog.Error(err))
			httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
				Message: fmt.Sprintf("AI provider %q already exists.", req.Name),
				Detail:  err.Error(),
			})
			return
		}
		if dbauthz.IsNotAuthorizedError(err) {
			api.Logger.Error(ctx, "create AI provider", slog.Error(err))
			httpapi.Forbidden(rw)
			return
		}
		api.Logger.Error(ctx, "create AI provider", slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error creating AI provider.",
			Detail:  err.Error(),
		})
		return
	}
	aReq.New = row

	auditAIProviderKeyChanges(ctx, r, *auditor, api.Logger, aiProviderKeyChanges{Added: keys})
	api.publishAIProvidersChanged(ctx)

	sdk, err := db2sdk.AIProvider(row, keys)
	if err != nil {
		api.Logger.Error(ctx, "convert AI provider", slog.F("provider_id", row.ID), slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error converting AI provider.",
			Detail:  err.Error(),
		})
		return
	}
	sdk.Status = api.aiProviderStatusFromDB(ctx, row)
	httpapi.Write(ctx, rw, http.StatusCreated, sdk)
}

// @Summary Update an AI provider
// @Description Updates the fields you send on an AI provider, and leaves the rest as they are.
// @Description Send at least one field.
// @Description In `api_keys`, send the full set of keys to keep, each existing key by `id` and each new key as `api_key`, because Coder removes any existing key you leave out.
// @Description Requires permission to update AI providers.
// @ID update-an-ai-provider
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags AI Providers
// @Param idOrName path string true "AI provider ID, or its name, which is lowercase letters, digits, and hyphens."
// @Param request body codersdk.UpdateAIProviderRequest true "AI provider fields to change. Fields you leave out stay as they are."
// @Success 200 {object} codersdk.AIProvider
// @Router /api/v2/ai/providers/{idOrName} [patch]
func (api *API) aiProvidersUpdate(rw http.ResponseWriter, r *http.Request) {
	// keyOpsAudit attaches per-key add/remove/keep counts to the audit
	// entry. Keys live in a separate table, so a key-only PATCH would
	// otherwise produce an empty diff and hide rotation from the log.
	keyOpsAudit := &aiProviderKeyOpsAudit{}
	var (
		ctx               = r.Context()
		auditor           = api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.AIProvider](rw, &audit.RequestParams{
			Audit:            *auditor,
			Log:              api.Logger,
			Request:          r,
			Action:           database.AuditActionWrite,
			AdditionalFields: keyOpsAudit,
		})
	)
	defer commitAudit()

	// Matches the create path: the Bedrock profile lookup below runs before
	// dbauthz sees the write, so gate on the permission first.
	if !api.Authorize(r, policy.ActionUpdate, rbac.ResourceAIProvider) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.UpdateAIProviderRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if req.IsEmpty() {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "At least one field must be provided.",
		})
		return
	}
	if validations := req.Validate(); len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid AI provider request.",
			Validations: validations,
		})
		return
	}

	idOrName := chi.URLParam(r, "idOrName")

	// Resolve outside the transaction, because it calls AWS. The merge is
	// redone inside against the row that gets written; both merges take the
	// model identifiers from the patch, so they cannot disagree on them.
	var resolved map[string]string
	if req.Settings != nil {
		_, preview, err := lookupAndMergeSettings(ctx, api.Database, idOrName, req.Settings)
		if err != nil {
			writeAIProviderError(ctx, api.Logger, rw, err, "update AI provider", "Internal error updating AI provider.")
			return
		}
		resolved, err = resolveBedrockProfiles(ctx, preview)
		if err != nil {
			api.writeAIProviderResolutionError(ctx, rw, err)
			return
		}
	}

	var (
		updated    database.AIProvider
		keys       []database.AIProviderKey
		keyChanges aiProviderKeyChanges
	)
	err := api.Database.InTx(func(tx database.Store) error {
		old, merged, err := lookupAndMergeSettings(ctx, tx, idOrName, req.Settings)
		if err != nil {
			return err
		}
		aReq.Old = old

		if req.Settings != nil {
			if err := validateBedrockExternalIDUnchanged(merged, *req.Settings); err != nil {
				return err
			}
			applyBedrockResolution(&merged, resolved)
		}
		// Generate the server-owned external ID when the provider assumes a role
		// and lacks one.
		ensureBedrockExternalID(&merged)
		settings, err := encodeAIProviderSettings(merged)
		if err != nil {
			return xerrors.Errorf("encode settings: %w", err)
		}

		if req.APIKeys != nil && merged.Bedrock != nil && len(*req.APIKeys) > 0 {
			return errBedrockRejectsAPIKeys
		}

		if req.APIKeys != nil && old.Type == database.AIProviderTypeCopilot && len(*req.APIKeys) > 0 {
			return errCopilotRejectsAPIKeys
		}

		displayName := old.DisplayName
		if req.DisplayName != nil {
			// Empty string clears the column.
			displayName = sql.NullString{String: *req.DisplayName, Valid: *req.DisplayName != ""}
		}
		params := database.UpdateAIProviderParams{
			ID:          old.ID,
			Type:        old.Type,
			DisplayName: displayName,
			Icon:        ptr.NilToDefault(req.Icon, old.Icon),
			Enabled:     ptr.NilToDefault(req.Enabled, old.Enabled),
			BaseUrl:     ptr.NilToDefault(req.BaseURL, old.BaseUrl),
			Settings:    settings,
			// SettingsKeyID is set by the dbcrypt wrapper.
			SettingsKeyID:       sql.NullString{},
			SupportsKeylessAuth: merged.KeylessAuth(),
		}

		updated, err = tx.UpdateAIProvider(ctx, params)
		if err != nil {
			return xerrors.Errorf("update ai provider: %w", err)
		}
		aReq.New = updated

		if req.APIKeys != nil {
			var ops aiProviderKeyOpsAudit
			keys, ops, keyChanges, err = applyAIProviderKeyOps(ctx, tx, updated.ID, *req.APIKeys)
			if err != nil {
				return err
			}
			*keyOpsAudit = ops
			return nil
		}

		keys, err = tx.GetAIProviderKeysByProviderID(ctx, updated.ID)
		if err != nil {
			return xerrors.Errorf("load ai provider keys: %w", err)
		}
		return nil
	}, &database.TxOptions{TxIdentifier: "update_ai_provider"})
	if errors.Is(err, errBedrockRejectsAPIKeys) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Bedrock providers do not accept api_keys; configure access credentials via settings.",
		})
		return
	}
	if errors.Is(err, errCopilotRejectsAPIKeys) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Copilot providers do not accept api_keys; they authenticate via request-time GitHub OAuth tokens.",
		})
		return
	}
	if errors.Is(err, errAIProviderExternalIDReadOnly) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "The STS external ID is server-generated and cannot be changed.",
		})
		return
	}
	if errors.Is(err, errAIProviderKeyUnknown) {
		// Use the sentinel directly so the response message does not
		// leak the "execute transaction:" wrapper xerrors added on the
		// way out of InTx.
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: errAIProviderKeyUnknown.Error(),
			Detail:  err.Error(),
		})
		return
	}
	if err != nil {
		writeAIProviderError(ctx, api.Logger, rw, err, "update AI provider", "Internal error updating AI provider.")
		return
	}

	auditAIProviderKeyChanges(ctx, r, *auditor, api.Logger, keyChanges)
	api.publishAIProvidersChanged(ctx)

	sdk, err := db2sdk.AIProvider(updated, keys)
	if err != nil {
		api.Logger.Error(ctx, "convert AI provider", slog.F("provider_id", updated.ID), slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error converting AI provider.",
			Detail:  err.Error(),
		})
		return
	}
	sdk.Status = api.aiProviderStatusFromDB(ctx, updated)
	httpapi.Write(ctx, rw, http.StatusOK, sdk)
}

// @Summary Test an AI provider connection
// @Description Sends one request from an AI Gateway to the provider's API, using the configuration in the request, and reports whether the provider accepted it.
// @Description When the provider didn't accept it, `ok` is `false` and `message` says why.
// @Description Nothing is saved, so you can test changes before you save them.
// @Description To test API keys of a saved provider, set `provider_id` and reference each key by `id` in `api_keys`.
// @Description Providers of type `bedrock` and `copilot` can't be tested.
// @Description Returns `503` when no AI Gateway is available to run the test, and `504` when the AI Gateway doesn't report a result in time.
// @Description Requires permission to update AI providers.
// @ID test-an-ai-provider-connection
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags AI Providers
// @Param request body codersdk.TestAIProviderRequest true "AI provider configuration to test."
// @Success 200 {object} codersdk.TestAIProviderResponse
// @Router /api/v2/ai/providers/test [post]
func (api *API) aiProvidersTest(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// A test sends API keys, stored ones included, to the base URL in the
	// request, which is what updating a provider allows.
	if !api.Authorize(r, policy.ActionUpdate, rbac.ResourceAIProvider) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.TestAIProviderRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if validations := req.Validate(); len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid AI provider request.",
			Validations: validations,
		})
		return
	}

	keys, err := aiProviderTestKeys(ctx, api.Database, req)
	if errors.Is(err, errAIProviderKeyUnknown) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: errAIProviderKeyUnknown.Error(),
			Detail:  err.Error(),
		})
		return
	}
	if err != nil {
		writeAIProviderError(ctx, api.Logger, rw, err, "test AI provider", "Internal error testing AI provider.")
		return
	}

	provider := &aibridgedproto.AIProvider{
		Type:    string(req.Type),
		Enabled: true,
		BaseUrl: req.BaseURL,
		Keys:    keys,
	}
	if cp := req.Settings.ClaudePlatformAWS; cp != nil {
		provider.ClaudePlatformAws = &aibridgedproto.AIProviderKindClaudePlatformAWS{
			Region:      cp.Region,
			WorkspaceId: cp.WorkspaceID,
		}
	}

	testCtx, cancel := context.WithTimeout(ctx, aiProviderTestTimeout)
	defer cancel()
	result, err := api.AIProviderTests.Dispatch(testCtx, provider)
	if errors.Is(err, aibridgedserver.ErrNoGatewayAvailable) {
		httpapi.Write(ctx, rw, http.StatusServiceUnavailable, codersdk.Response{
			Message: "No AI Gateway is available to run the test.",
		})
		return
	}
	if err != nil {
		api.Logger.Warn(ctx, "test AI provider", slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusGatewayTimeout, codersdk.Response{
			Message: "AI Gateway did not report a test result in time.",
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.TestAIProviderResponse{
		OK:      result.GetOk(),
		Message: result.GetMessage(),
	})
}

// aiProviderTestKeys returns the plaintext API keys a test request refers to:
// keys of the saved provider by ID, and new keys as sent.
func aiProviderTestKeys(ctx context.Context, store database.Store, req codersdk.TestAIProviderRequest) ([]string, error) {
	stored := make(map[uuid.UUID]string)
	if req.ProviderID != uuid.Nil {
		// Fails for a deleted provider, whose keys are still stored.
		if _, err := store.GetAIProviderByID(ctx, req.ProviderID); err != nil {
			return nil, err
		}
		rows, err := store.GetAIProviderKeysByProviderID(ctx, req.ProviderID)
		if err != nil {
			return nil, xerrors.Errorf("load ai provider keys: %w", err)
		}
		for _, row := range rows {
			stored[row.ID] = row.APIKey
		}
	}

	keys := make([]string, 0, len(req.APIKeys))
	for _, m := range req.APIKeys {
		if m.APIKey != nil {
			keys = append(keys, *m.APIKey)
			continue
		}
		key, ok := stored[*m.ID]
		if !ok {
			return nil, xerrors.Errorf("%w: %s", errAIProviderKeyUnknown, *m.ID)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// @Summary Delete an AI provider
// @Description Deletes an AI provider.
// @Description To stop using a provider without deleting it, update it with `enabled` set to `false`.
// @Description Requires permission to delete AI providers.
// @ID delete-an-ai-provider
// @Security CoderSessionToken
// @Tags AI Providers
// @Param idOrName path string true "AI provider ID, or its name, which is lowercase letters, digits, and hyphens."
// @Success 204
// @Router /api/v2/ai/providers/{idOrName} [delete]
func (api *API) aiProvidersDelete(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		auditor           = api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.AIProvider](rw, &audit.RequestParams{
			Audit:   *auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionDelete,
		})
	)
	defer commitAudit()

	idOrName := chi.URLParam(r, "idOrName")

	err := api.Database.InTx(func(tx database.Store) error {
		row, err := lookupAIProvider(ctx, tx, idOrName)
		if err != nil {
			return err
		}
		aReq.Old = row

		// Soft-delete UPDATE; :exec, so re-deletion is a silent no-op.
		if err := tx.DeleteAIProviderByID(ctx, row.ID); err != nil {
			return xerrors.Errorf("delete ai provider: %w", err)
		}
		return nil
	}, &database.TxOptions{TxIdentifier: "delete_ai_provider"})
	if err != nil {
		writeAIProviderError(ctx, api.Logger, rw, err, "delete AI provider", "Internal error deleting AI provider.")
		return
	}

	api.publishAIProvidersChanged(ctx)

	rw.WriteHeader(http.StatusNoContent)
}

// publishAIProvidersChanged notifies subscribers (aibridged,
// aibridgeproxyd) that the live provider set changed and they
// should refetch from the database. Pubsub failures are logged but not
// propagated: subscribers refresh authoritatively from the DB, so a
// dropped notification only delays convergence.
func (api *API) publishAIProvidersChanged(ctx context.Context) {
	if api.Pubsub == nil {
		return
	}
	if err := api.Pubsub.Publish(coderpubsub.AIProvidersChangedChannel, nil); err != nil {
		api.Logger.Warn(ctx, "publish ai providers changed event", slog.Error(err))
	}
}

// errBedrockRejectsAPIKeys is the sentinel returned from inside the
// update transaction when a caller attempts to attach api_keys to a
// Bedrock-typed provider; the outer handler translates it into a 400.
var errBedrockRejectsAPIKeys = xerrors.New("bedrock providers do not accept api_keys")

// errCopilotRejectsAPIKeys is the sentinel returned from inside the
// update transaction when a caller attempts to attach api_keys to a
// Copilot-typed provider; the outer handler translates it into a 400.
// Copilot authenticates via request-time GitHub OAuth tokens.
var errCopilotRejectsAPIKeys = xerrors.New("copilot providers do not accept api_keys")

// errAIProviderExternalIDReadOnly is the sentinel returned from inside
// the update transaction when a patch tries to change the server-owned
// STS external ID; the outer handler translates it into a 400. A
// patch may echo the stored value but not set a different one.
var errAIProviderExternalIDReadOnly = xerrors.New("external_id is server-generated and cannot be changed")

// errAIProviderInvalidName is returned from lookupAIProvider when the
// idOrName parameter is neither a UUID nor a syntactically-valid name.
// The handler translates this into a 400 so an integrator gets a hint
// about the path shape instead of a misleading 404.
var errAIProviderInvalidName = xerrors.New("invalid provider id or name")

// lookupAIProvider resolves a UUID-or-name path parameter against a Store.
// Soft-deleted providers are not returned; lookup by name searches active
// rows only.
func lookupAIProvider(ctx context.Context, store database.Store, idOrName string) (database.AIProvider, error) {
	if id, err := uuid.Parse(idOrName); err == nil {
		row, err := store.GetAIProviderByID(ctx, id)
		if err != nil {
			return database.AIProvider{}, err
		}
		return row, nil
	}
	if !codersdk.AIProviderNameRegex.MatchString(idOrName) {
		// Bail before hitting the DB: the regex matches the CHECK
		// constraint on ai_providers.name, so a non-matching string
		// could not have been inserted.
		return database.AIProvider{}, errAIProviderInvalidName
	}
	return store.GetAIProviderByName(ctx, idOrName)
}

// buildHostnameCollisionMap returns a map from normalized hostname to
// the names of enabled, non-deleted providers sharing that hostname,
// in the order the database returned them (ORDER BY name ASC). The
// first name is the proxy winner and does not get a warning; later
// names do.
func buildHostnameCollisionMap(rows []database.AIProvider) map[string][]string {
	namesByHost := make(map[string][]string)
	for _, row := range rows {
		if !row.Enabled || row.Deleted {
			continue
		}
		host := aibridged.BaseURLHostname(row.BaseUrl)
		if host == "" {
			continue
		}
		namesByHost[host] = append(namesByHost[host], row.Name)
	}
	return namesByHost
}

// aiProviderStatus collects warnings for an AI provider.
func (api *API) aiProviderStatus(provider database.AIProvider, namesByHost map[string][]string) *codersdk.AIProviderStatus {
	var warnings []string
	if warning := api.proxyCollisionWarning(provider, namesByHost); warning != "" {
		warnings = append(warnings, warning)
	}
	if len(warnings) == 0 {
		return nil
	}
	return &codersdk.AIProviderStatus{Warnings: warnings}
}

// proxyCollisionWarning reports when another provider claims the proxy
// hostname first in database order.
func (api *API) proxyCollisionWarning(provider database.AIProvider, namesByHost map[string][]string) string {
	if !api.DeploymentValues.AI.BridgeProxyConfig.Enabled.Value() || !provider.Enabled || provider.Deleted {
		return ""
	}
	host := aibridged.BaseURLHostname(provider.BaseUrl)
	if host == "" {
		return ""
	}
	names := namesByHost[host]
	if len(names) < 2 || provider.Name == names[0] {
		return ""
	}
	return fmt.Sprintf("Hostname %q is claimed by provider %q. AI Gateway Proxy excludes this provider from proxy routing. The hostname collision does not affect direct routing (/api/v2/ai-gateway/%s/... endpoint).", host, names[0], provider.Name)
}

// aiProviderStatusFromDB loads status data for a single provider response.
func (api *API) aiProviderStatusFromDB(ctx context.Context, provider database.AIProvider) *codersdk.AIProviderStatus {
	rows, err := api.Database.GetAIProviders(ctx, database.GetAIProvidersParams{})
	if err != nil {
		api.Logger.Error(ctx, "load AI providers for status", slog.Error(err))
		return nil
	}
	return api.aiProviderStatus(provider, buildHostnameCollisionMap(rows))
}

type aiProviderValidationError struct {
	Validations []codersdk.ValidationError
}

func (*aiProviderValidationError) Error() string {
	return "invalid AI provider request"
}

// writeAIProviderError translates an error from the AI provider
// lookup/update/delete paths into the right HTTP status code. logMsg
// labels the log line for operator debugging, and userMsg is the
// internal-error response message shown to the API consumer when no
// more specific branch fires.
func writeAIProviderError(ctx context.Context, logger slog.Logger, rw http.ResponseWriter, err error, logMsg, userMsg string) {
	var validationErr *aiProviderValidationError
	if errors.As(err, &validationErr) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid AI provider request.",
			Validations: validationErr.Validations,
		})
		return
	}
	if errors.Is(err, errAIProviderInvalidName) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf("Invalid provider id or name: must be a UUID or match %s.", codersdk.AIProviderNameRegex),
		})
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if dbauthz.IsNotAuthorizedError(err) {
		logger.Error(ctx, logMsg, slog.Error(err))
		httpapi.Forbidden(rw)
		return
	}
	logger.Error(ctx, logMsg, slog.Error(err))
	httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
		Message: userMsg,
		Detail:  err.Error(),
	})
}

// loadAIProviderKeysByProvider fetches keys for every live provider in
// one query and buckets the rows by ProviderID, so the list handler
// can avoid an N+1 fetch. Soft-deleted providers' keys are excluded
// by the query.
func loadAIProviderKeysByProvider(ctx context.Context, store database.Store) (map[uuid.UUID][]database.AIProviderKey, error) {
	rows, err := store.GetAIProviderKeys(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID][]database.AIProviderKey, len(rows))
	for _, row := range rows {
		out[row.ProviderID] = append(out[row.ProviderID], row)
	}
	return out, nil
}

// insertAIProviderKeys writes a fresh set of key rows for a provider
// inside a transaction. It returns the inserted rows in insertion
// order so callers can render them in a response.
func insertAIProviderKeys(ctx context.Context, tx database.Store, providerID uuid.UUID, plaintexts []string) ([]database.AIProviderKey, error) {
	out := make([]database.AIProviderKey, 0, len(plaintexts))
	now := dbtime.Now()
	for _, key := range plaintexts {
		row, err := tx.InsertAIProviderKey(ctx, database.InsertAIProviderKeyParams{
			ID:         uuid.New(),
			ProviderID: providerID,
			APIKey:     key,
			// ApiKeyKeyID is set by the dbcrypt wrapper.
			ApiKeyKeyID: sql.NullString{},
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if err != nil {
			return nil, xerrors.Errorf("insert ai provider key: %w", err)
		}
		out = append(out, row)
	}
	return out, nil
}

// aiProviderKeyOpsAudit is serialized into the audit entry's
// additional_fields. Surfacing the per-key ID and masked secret for
// adds and removes gives operators a precise record of which keys
// rotated on a PATCH whose top-level diff would otherwise look empty.
// Kept is a count: a steady-state rotation commonly retains many keys,
// and per-entry detail there is noise.
type aiProviderKeyOpsAudit struct {
	Added   []aiProviderKeyOp `json:"added"`
	Removed []aiProviderKeyOp `json:"removed"`
	Kept    int               `json:"kept"`
}

// aiProviderKeyOp identifies a single key affected by a PATCH. Masked
// is the one-way rendering produced by aibridgeutils.MaskSecret, so
// plaintext never lands in the audit log.
type aiProviderKeyOp struct {
	ID     uuid.UUID `json:"id"`
	Masked string    `json:"masked"`
}

// aiProviderKeyChanges captures the rows added and removed by
// applyAIProviderKeyOps so the caller can emit one audit entry per
// affected key after the transaction commits.
type aiProviderKeyChanges struct {
	Added   []database.AIProviderKey
	Removed []database.AIProviderKey
}

// auditAIProviderKeyChanges emits one audit entry per added or removed
// key, attributed to the actor on the HTTP request. Per-key entries
// keep key rotation visible in the audit log because the parent
// AIProvider audit diff is empty for key-only PATCHes (keys live in a
// separate table).
//
// APIKey is replaced with the masked rendering before the row reaches
// the audit pipeline so plaintext keys never land in the diff or any
// audit backend, independent of the api_key column's audit policy.
func auditAIProviderKeyChanges(ctx context.Context, r *http.Request, auditor audit.Auditor, log slog.Logger, changes aiProviderKeyChanges) {
	if len(changes.Added) == 0 && len(changes.Removed) == 0 {
		return
	}
	key, ok := httpmw.APIKeyOptional(r)
	if !ok {
		return
	}
	requestID, _ := httpmw.RequestIDOptional(r)
	emit := func(action database.AuditAction, before, after database.AIProviderKey) {
		before.APIKey = aibridgeutils.MaskSecret(before.APIKey)
		after.APIKey = aibridgeutils.MaskSecret(after.APIKey)
		audit.BackgroundAudit(ctx, &audit.BackgroundAuditParams[database.AIProviderKey]{
			Audit:     auditor,
			Log:       log,
			UserID:    key.UserID,
			RequestID: requestID,
			Status:    http.StatusOK,
			IP:        r.RemoteAddr,
			UserAgent: r.UserAgent(),
			Action:    action,
			Old:       before,
			New:       after,
		})
	}
	for _, k := range changes.Removed {
		emit(database.AuditActionDelete, k, database.AIProviderKey{})
	}
	for _, k := range changes.Added {
		emit(database.AuditActionCreate, database.AIProviderKey{}, k)
	}
}

// applyAIProviderKeyOps reconciles a provider's keys against the
// supplied mutation list inside a transaction: kept-by-ID rows stay,
// rows whose ID is absent from the list are deleted, and entries
// carrying a plaintext APIKey are inserted as new rows. Caller is
// responsible for prior validation (XOR per entry, no duplicate IDs).
// IDs that do not belong to this provider return errAIProviderKeyUnknown.
func applyAIProviderKeyOps(ctx context.Context, tx database.Store, providerID uuid.UUID, muts []codersdk.AIProviderKeyMutation) ([]database.AIProviderKey, aiProviderKeyOpsAudit, aiProviderKeyChanges, error) {
	var (
		ops     aiProviderKeyOpsAudit
		changes aiProviderKeyChanges
	)
	existing, err := tx.GetAIProviderKeysByProviderID(ctx, providerID)
	if err != nil {
		return nil, ops, changes, xerrors.Errorf("load existing ai provider keys: %w", err)
	}
	existingByID := make(map[uuid.UUID]string, len(existing))
	for _, k := range existing {
		existingByID[k.ID] = k.APIKey
	}

	keep := make(map[uuid.UUID]struct{}, len(muts))
	seenKeys := make(map[string]int, len(muts))
	var inserts []string
	for i, m := range muts {
		var key string
		switch {
		case m.ID != nil:
			var ok bool
			key, ok = existingByID[*m.ID]
			if !ok {
				return nil, ops, changes, xerrors.Errorf("%w: %s", errAIProviderKeyUnknown, *m.ID)
			}
			keep[*m.ID] = struct{}{}
		case m.APIKey != nil:
			key = *m.APIKey
			inserts = append(inserts, key)
		}
		// Compare the final key set, not keys being removed by this patch.
		if validations := codersdk.ValidateAIProviderKeyUniqueness(key, "api_keys", seenKeys); len(validations) > 0 {
			return nil, ops, changes, &aiProviderValidationError{Validations: validations}
		}
		seenKeys[key] = i
	}

	for _, k := range existing {
		if _, ok := keep[k.ID]; ok {
			continue
		}
		if err := tx.DeleteAIProviderKey(ctx, k.ID); err != nil {
			return nil, ops, changes, xerrors.Errorf("delete ai provider key %s: %w", k.ID, err)
		}
		ops.Removed = append(ops.Removed, aiProviderKeyOp{ID: k.ID, Masked: aibridgeutils.MaskSecret(k.APIKey)})
		changes.Removed = append(changes.Removed, k)
	}

	added, err := insertAIProviderKeys(ctx, tx, providerID, inserts)
	if err != nil {
		return nil, ops, changes, err
	}
	for _, k := range added {
		ops.Added = append(ops.Added, aiProviderKeyOp{ID: k.ID, Masked: aibridgeutils.MaskSecret(k.APIKey)})
	}
	changes.Added = append(changes.Added, added...)
	ops.Kept = len(keep)

	out, err := tx.GetAIProviderKeysByProviderID(ctx, providerID)
	if err != nil {
		return nil, ops, changes, xerrors.Errorf("reload ai provider keys: %w", err)
	}
	return out, ops, changes, nil
}

// errAIProviderKeyUnknown is the sentinel returned by
// applyAIProviderKeyOps when a mutation references an ID that does not
// belong to the provider being patched; the outer handler translates it
// into a 400.
var errAIProviderKeyUnknown = xerrors.New("api_keys references an unknown id for this provider")

// encodeAIProviderSettings serializes a settings value into the
// discriminated JSON form stored in ai_providers.settings. Empty
// settings return an invalid sql.NullString so the row stores SQL NULL
// and skips dbcrypt encryption entirely.
func encodeAIProviderSettings(s codersdk.AIProviderSettings) (sql.NullString, error) {
	if s.IsZero() {
		return sql.NullString{}, nil
	}
	out, err := json.Marshal(s)
	if err != nil {
		return sql.NullString{}, err
	}
	return sql.NullString{String: string(out), Valid: true}, nil
}

// lookupAndMergeSettings loads a provider and merges patch onto its stored
// settings.
func lookupAndMergeSettings(ctx context.Context, db database.Store, idOrName string, patch *codersdk.AIProviderSettings) (database.AIProvider, codersdk.AIProviderSettings, error) {
	old, err := lookupAIProvider(ctx, db, idOrName)
	if err != nil {
		return database.AIProvider{}, codersdk.AIProviderSettings{}, err
	}
	// The dbcrypt wrapper has already decrypted the blob for us.
	settings, err := db2sdk.AIProviderSettings(old.Settings)
	if err != nil {
		return database.AIProvider{}, codersdk.AIProviderSettings{}, xerrors.Errorf("decode existing settings: %w", err)
	}
	if patch != nil {
		settings = mergeAIProviderSettings(settings, *patch)
		validations := settings.ValidateForType(codersdk.AIProviderType(old.Type))
		if settings.Bedrock != nil {
			validations = append(validations, settings.Bedrock.ValidateCredentials()...)
		}
		if len(validations) > 0 {
			return database.AIProvider{}, codersdk.AIProviderSettings{}, &aiProviderValidationError{Validations: validations}
		}
	}
	return old, settings, nil
}

// mergeAIProviderSettings overlays a patch onto an existing settings
// value. Write-only fields (the AWS AccessKey and AccessKeySecret) use
// pointers so the patch can distinguish "omitted, keep existing" (nil)
// from "explicitly clear" (pointer to empty string) - e.g. when an
// admin migrates from static AWS credentials to IAM role-based auth
// in a single PATCH.
//
// A patch replaces the variant wholesale rather than merging across
// variants: switching authentication method is a full reconfiguration, and
// carrying one variant's credentials into another would be meaningless.
func mergeAIProviderSettings(existing, patch codersdk.AIProviderSettings) codersdk.AIProviderSettings {
	switch {
	case patch.Bedrock != nil:
		merged := *patch.Bedrock
		if existing.Bedrock != nil {
			if merged.AccessKey == nil {
				merged.AccessKey = existing.Bedrock.AccessKey
			}
			if merged.AccessKeySecret == nil {
				merged.AccessKeySecret = existing.Bedrock.AccessKeySecret
			}
			// The external ID is server-owned and stable: carry the stored value
			// forward so a patch can't change it. A patch that sets a different
			// value is rejected upstream.
			merged.ExternalID = existing.Bedrock.ExternalID
		}
		return codersdk.AIProviderSettings{Bedrock: &merged}
	case patch.ClaudePlatformAWS != nil:
		return codersdk.AIProviderSettings{ClaudePlatformAWS: patch.ClaudePlatformAWS}
	default:
		// Patch carries no type-specific data; treat as a clear.
		return codersdk.AIProviderSettings{}
	}
}

// validateBedrockExternalIDUnchanged rejects a Bedrock patch that sets an
// STS external ID different from the stored one. A patch may echo the stored
// value, but not change it.
func validateBedrockExternalIDUnchanged(existing, patch codersdk.AIProviderSettings) error {
	stored := ""
	if existing.Bedrock != nil {
		stored = existing.Bedrock.ExternalID
	}
	provided := ""
	if patch.Bedrock != nil {
		provided = patch.Bedrock.ExternalID
	}
	if provided != "" && provided != stored {
		return errAIProviderExternalIDReadOnly
	}
	return nil
}

// ensureBedrockExternalID assigns a server-owned STS external ID to Bedrock
// settings when a role is configured and no ID exists yet.
func ensureBedrockExternalID(s *codersdk.AIProviderSettings) {
	if s.Bedrock == nil || s.Bedrock.RoleARN == "" || s.Bedrock.ExternalID != "" {
		return
	}
	s.Bedrock.ExternalID = rand.Text()
}
