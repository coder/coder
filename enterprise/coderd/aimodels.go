package coderd

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	agplcoderd "github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

// errAIModelExists reports that the organization already has an active AI
// Governance model for the provider and model.
var errAIModelExists = xerrors.New("AI Governance model already exists")

// aiModelFieldError is a problem with one request field that only the
// transaction can detect, such as a provider deleted before the save.
type aiModelFieldError struct {
	status     int
	message    string
	validation codersdk.ValidationError
}

func (e *aiModelFieldError) Error() string {
	return e.message + " " + e.validation.Detail
}

// aiModelConfigurationError wraps the failure to create one Coder Agents
// configuration, so the response can name the configuration.
type aiModelConfigurationError struct {
	index int
	err   error
}

func (e *aiModelConfigurationError) Error() string {
	return fmt.Sprintf("create Coder Agents configuration %d: %s", e.index, e.err)
}

func (e *aiModelConfigurationError) Unwrap() error { return e.err }

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Create an AI Governance model
// @Description Creates an AI Governance model, its organization price and its Coder Agents configurations in one save. Nothing is saved if any part fails.
// @ID create-organization-ai-model
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param request body codersdk.CreateAIModelRequest true "Model to create"
// @Success 201 {object} codersdk.AIModel
// @Router /api/experimental/organizations/{organization}/ai/models [post]
// @x-apidocgen {"skip": true}
func (api *API) createOrganizationAIModel(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	apiKey := httpmw.APIKey(r)
	org := httpmw.OrganizationParam(r)
	logger := api.Logger.With(
		slog.F("organization_id", org.ID),
		slog.F("user_id", apiKey.UserID),
	)

	// The Coder Agents configurations are audited separately, as when they
	// are created on their own.
	auditor := api.AGPL.Auditor.Load()
	aReq, commitAudit := audit.InitRequest[database.AIModel](rw, &audit.RequestParams{
		Audit:          *auditor,
		Log:            api.Logger,
		Request:        r,
		Action:         database.AuditActionCreate,
		OrganizationID: org.ID,
	})
	defer commitAudit()

	// dbauthz enforces the same check, but checking here first answers with
	// 403 before any validation or write.
	if !api.Authorize(r, policy.ActionCreate, rbac.ResourceAIModelConfig.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.CreateAIModelRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	logger = logger.With(
		slog.F("provider_id", req.ProviderID),
		slog.F("model", req.Model),
	)

	// Validate the whole request before writing anything, and report every
	// problem at once so the page can show each on its field.
	configParams, validations := validateCreateAIModel(org.ID, apiKey.UserID, req)
	if len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid AI model.",
			Validations: validations,
		})
		return
	}

	if !api.authorizeCreateAIModel(rw, r, org.ID, req.Price) {
		return
	}

	// Coder Agents configurations keep their own permission. Without it, the
	// save is refused as a whole rather than creating only the AI Governance
	// model.
	if len(configParams) > 0 && !api.Authorize(r, policy.ActionCreate, rbac.ResourceChatModelConfig.InOrg(org.ID)) {
		const detail = "Remove the Coder Agents configurations and try again, or ask an administrator for access."
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message:     "You can't create Coder Agents configurations in this organization.",
			Detail:      detail,
			Validations: []codersdk.ValidationError{{Field: "coder_agents_configurations", Detail: detail}},
		})
		return
	}

	var result aiModelCreateResult
	// The chat model config write lock serializes this save with every other
	// model config write in the organization, which the Coder Agents
	// configurations need and the AI Governance insert relies on.
	err := api.AGPL.WithChatModelConfigWriteLock(ctx, org.ID, func(tx database.Store) error {
		var err error
		result, err = createAIModelInTx(ctx, tx, org.ID, apiKey.UserID, req, configParams)
		return err
	})
	if err != nil {
		writeCreateAIModelError(ctx, rw, logger, org, req, err)
		return
	}

	aReq.New = result.model
	api.auditCreatedAIModelOrgPrice(ctx, r, apiKey.UserID, result)
	for _, config := range result.configs {
		api.AGPL.AfterChatModelConfigCreated(ctx, r, apiKey.UserID, config)
	}

	// Read the model back so the response has the same shape as the list
	// and get endpoints.
	models, err := organizationAIModels(ctx, api.Database, database.GetAIModelsParams{
		OrganizationID: org.ID,
		States:         []string{string(codersdk.AIModelStateActive)},
		ID:             uuid.NullUUID{UUID: result.model.ID, Valid: true},
		ProviderID:     uuid.NullUUID{},
		Model:          sql.NullString{},
	})
	if err == nil && len(models) == 0 {
		err = xerrors.New("created model not found")
	}
	if err != nil {
		logger.Error(ctx, "read created ai model", slog.F("ai_model_id", result.model.ID), slog.Error(err))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "The AI model was created, but reading it back failed.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusCreated, models[0])
}

// authorizeCreateAIModel checks, before anything is written, the permissions
// that the save and the read-back need beyond ai_model_config:create. Without
// this, a custom role with only create would fail partway through, or after
// the model is saved. It writes a 403 and returns false when one is missing.
func (api *API) authorizeCreateAIModel(rw http.ResponseWriter, r *http.Request, organizationID uuid.UUID, price *codersdk.AIModelTokenPrices) bool {
	object := rbac.ResourceAIModelConfig.InOrg(organizationID)
	if !api.Authorize(r, policy.ActionRead, object) {
		httpapi.Write(r.Context(), rw, http.StatusForbidden, codersdk.Response{
			Message: "You can't read AI models in this organization.",
			Detail:  "Creating a model also needs permission to read AI models. Ask an administrator for access.",
		})
		return false
	}
	if aiModelPriceSet(price) && !api.Authorize(r, policy.ActionUpdate, object) {
		httpapi.Write(r.Context(), rw, http.StatusForbidden, codersdk.Response{
			Message: "You can't set AI model prices in this organization.",
			Detail:  "Remove the price and try again, or ask an administrator for access.",
		})
		return false
	}
	return true
}

// auditCreatedAIModelOrgPrice records the price set at creation, as setting
// it on the model page does, so every org price change is in the audit log
// the same way. It must run after the save commits.
func (api *API) auditCreatedAIModelOrgPrice(ctx context.Context, r *http.Request, userID uuid.UUID, result aiModelCreateResult) {
	if result.price == nil {
		return
	}
	audit.BackgroundAudit(context.WithoutCancel(ctx), &audit.BackgroundAuditParams[database.AuditableAIModelOrgPrice]{
		Audit:          *api.AGPL.Auditor.Load(),
		Log:            api.Logger,
		UserID:         userID,
		RequestID:      httpmw.RequestID(r),
		Status:         http.StatusCreated,
		IP:             r.RemoteAddr,
		UserAgent:      r.UserAgent(),
		Action:         database.AuditActionWrite,
		OrganizationID: result.model.OrganizationID,
		New:            result.model.AuditableOrgPrice(result.providerName, *result.price),
	})
}

// aiModelCreateResult is what createAIModelInTx wrote.
type aiModelCreateResult struct {
	model        database.AIModel
	providerName string
	// price is the organization price stored with the model, or nil when
	// none was set.
	price   *database.AIModelOrgPrice
	configs []agplcoderd.CreatedChatModelConfig
}

// createAIModelInTx writes the AI Governance model, its organization price and
// its Coder Agents configurations. tx must hold the organization's chat model
// config write lock. configParams[i] belongs to
// req.CoderAgentsConfigurations[i].
func createAIModelInTx(
	ctx context.Context,
	tx database.Store,
	organizationID uuid.UUID,
	userID uuid.UUID,
	req codersdk.CreateAIModelRequest,
	configParams []database.InsertChatModelConfigParams,
) (aiModelCreateResult, error) {
	var result aiModelCreateResult
	provider, err := lockAIModelProvider(ctx, tx, req.ProviderID)
	if err != nil {
		return result, err
	}
	// An AI Governance model may use a disabled provider. Coder Agents
	// configurations may not, as when they are created on their own.
	if len(configParams) > 0 && !provider.Enabled {
		return result, newAIModelProviderError("Provider is disabled. Enable it, or remove the Coder Agents configurations.")
	}

	result.model, err = insertAIModel(ctx, tx, database.InsertAIModelParams{
		OrganizationID: organizationID,
		ProviderID:     req.ProviderID,
		Model:          req.Model,
		DisplayName:    req.DisplayName,
	})
	if err != nil {
		return result, err
	}
	result.providerName = provider.Name
	// Without a price the model has no price row, so the site-wide price
	// applies.
	if aiModelPriceSet(req.Price) {
		price, err := insertAIModelOrgPrice(ctx, tx, result.model.ID, userID, *req.Price)
		if err != nil {
			return result, err
		}
		result.price = &price
	}

	// Each configuration finds the model inserted above through
	// EnsureActiveAIModel, so it links to it.
	result.configs = make([]agplcoderd.CreatedChatModelConfig, 0, len(configParams))
	for i, params := range configParams {
		config, err := agplcoderd.CreateChatModelConfigInTx(ctx, tx, params, req.CoderAgentsConfigurations[i].ModelConfig)
		if err != nil {
			return result, &aiModelConfigurationError{index: i, err: err}
		}
		result.configs = append(result.configs, config)
	}
	return result, nil
}

// lockAIModelProvider locks the provider so it can't be deleted or disabled
// before the save commits.
func lockAIModelProvider(ctx context.Context, tx database.Store, providerID uuid.UUID) (database.AIProviderSummary, error) {
	//nolint:gocritic // The provider fetch only reads the redacted descriptor fields.
	provider, err := tx.GetAIProviderSummaryByIDForReferenceLock(dbauthz.AsAIProviderMetadataReader(ctx), providerID)
	if xerrors.Is(err, sql.ErrNoRows) {
		return provider, newAIModelProviderError("Provider does not exist or has been deleted.")
	}
	if err != nil {
		return provider, xerrors.Errorf("lock AI provider: %w", err)
	}
	return provider, nil
}

func newAIModelProviderError(detail string) *aiModelFieldError {
	return &aiModelFieldError{
		status:     http.StatusBadRequest,
		message:    "Invalid AI model.",
		validation: codersdk.ValidationError{Field: "provider_id", Detail: detail},
	}
}

// insertAIModel inserts an active AI Governance model, and returns
// errAIModelExists when the organization already has one for the provider and
// model.
func insertAIModel(ctx context.Context, tx database.Store, arg database.InsertAIModelParams) (database.AIModel, error) {
	row, err := tx.InsertAIModel(ctx, arg)
	if database.IsUniqueViolation(err, database.UniqueAIModelsActiveKey) {
		return database.AIModel{}, errAIModelExists
	}
	if err != nil {
		return database.AIModel{}, xerrors.Errorf("insert AI model: %w", err)
	}
	return row, nil
}

// aiModelPriceSet reports whether price sets at least one token price.
func aiModelPriceSet(price *codersdk.AIModelTokenPrices) bool {
	return price != nil && (price.InputPrice != nil || price.OutputPrice != nil || price.CacheReadPrice != nil || price.CacheWritePrice != nil)
}

// insertAIModelOrgPrice stores the model's first organization price and
// returns it. A missing token price is stored as NULL, never as 0.
func insertAIModelOrgPrice(ctx context.Context, tx database.Store, modelID, userID uuid.UUID, price codersdk.AIModelTokenPrices) (database.AIModelOrgPrice, error) {
	inserted, err := tx.InsertAIModelOrgPrice(ctx, database.InsertAIModelOrgPriceParams{
		AIModelID:       modelID,
		InputPrice:      aiModelNullPrice(price.InputPrice),
		OutputPrice:     aiModelNullPrice(price.OutputPrice),
		CacheReadPrice:  aiModelNullPrice(price.CacheReadPrice),
		CacheWritePrice: aiModelNullPrice(price.CacheWritePrice),
		CreatedBy:       uuid.NullUUID{UUID: userID, Valid: userID != uuid.Nil},
	})
	if err != nil {
		return database.AIModelOrgPrice{}, xerrors.Errorf("insert AI model org price: %w", err)
	}
	return inserted, nil
}

func aiModelNullPrice(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

// validateCreateAIModel reports every problem with req and builds the insert
// parameters for its Coder Agents configurations. Field names are JSON paths
// into the request, such as "coder_agents_configurations[1].context_limit".
func validateCreateAIModel(
	organizationID uuid.UUID,
	userID uuid.UUID,
	req codersdk.CreateAIModelRequest,
) ([]database.InsertChatModelConfigParams, []codersdk.ValidationError) {
	var validations []codersdk.ValidationError
	if req.ProviderID == uuid.Nil {
		validations = append(validations, codersdk.ValidationError{
			Field:  "provider_id",
			Detail: "Provider is required.",
		})
	}
	if req.Model == "" {
		validations = append(validations, codersdk.ValidationError{
			Field:  "model",
			Detail: "Model identifier is required.",
		})
	}
	validations = append(validations, validateAIModelPrice(req.Price)...)

	// Every configuration inherits the model identifier, so an empty one
	// would fail each configuration the same way. Its error above is enough;
	// the configurations are checked once it is set.
	if req.Model == "" {
		return nil, validations
	}
	configParams, configValidations := prepareAIModelConfigurations(organizationID, userID, req)
	return configParams, append(validations, configValidations...)
}

// validateAIModelPrice reports negative prices. A nil price is not set.
func validateAIModelPrice(price *codersdk.AIModelTokenPrices) []codersdk.ValidationError {
	if price == nil {
		return nil
	}
	var validations []codersdk.ValidationError
	for _, p := range []struct {
		name  string
		value *int64
	}{
		{"input_price", price.InputPrice},
		{"output_price", price.OutputPrice},
		{"cache_read_price", price.CacheReadPrice},
		{"cache_write_price", price.CacheWritePrice},
	} {
		if p.value != nil && *p.value < 0 {
			validations = append(validations, codersdk.ValidationError{
				Field:  "price." + p.name,
				Detail: "Price must not be negative.",
			})
		}
	}
	return validations
}

// prepareAIModelConfigurations builds the insert parameters for each Coder
// Agents configuration, which take the provider, model and fallback display
// name from the AI Governance model.
func prepareAIModelConfigurations(
	organizationID uuid.UUID,
	userID uuid.UUID,
	req codersdk.CreateAIModelRequest,
) ([]database.InsertChatModelConfigParams, []codersdk.ValidationError) {
	var validations []codersdk.ValidationError
	configParams := make([]database.InsertChatModelConfigParams, 0, len(req.CoderAgentsConfigurations))
	for i, config := range req.CoderAgentsConfigurations {
		params, invalid := agplcoderd.PrepareChatModelConfigInsert(organizationID, userID, codersdk.CreateChatModelRequest{
			AIProviderID:         &req.ProviderID,
			Model:                req.Model,
			DisplayName:          cmp.Or(strings.TrimSpace(config.DisplayName), req.DisplayName),
			Enabled:              config.Enabled,
			ContextLimit:         config.ContextLimit,
			CompressionThreshold: config.CompressionThreshold,
			ModelConfig:          config.ModelConfig,
		})
		if invalid != nil {
			validations = append(validations, codersdk.ValidationError{
				Field:  fmt.Sprintf("coder_agents_configurations[%d].%s", i, invalid.Field),
				Detail: strings.TrimSpace(invalid.Message + " " + invalid.Detail),
			})
			continue
		}
		configParams = append(configParams, params)
	}
	return configParams, validations
}

// writeCreateAIModelError writes the response for a failed create transaction.
func writeCreateAIModelError(
	ctx context.Context,
	rw http.ResponseWriter,
	logger slog.Logger,
	org database.Organization,
	req codersdk.CreateAIModelRequest,
	err error,
) {
	var fieldErr *aiModelFieldError
	var configErr *aiModelConfigurationError
	switch {
	case errors.As(err, &fieldErr):
		httpapi.Write(ctx, rw, fieldErr.status, codersdk.Response{
			Message:     fieldErr.message,
			Validations: []codersdk.ValidationError{fieldErr.validation},
		})
	case xerrors.Is(err, errAIModelExists):
		detail := fmt.Sprintf("This model already exists in %s.", org.Name)
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message:     "AI model already exists.",
			Detail:      detail,
			Validations: []codersdk.ValidationError{{Field: "model", Detail: detail}},
		})
	case errors.As(err, &configErr):
		writeCreateAIModelConfigurationError(ctx, rw, logger, configErr)
	case dbauthz.IsNotAuthorizedError(err):
		httpapi.Forbidden(rw)
	default:
		logger.Error(ctx, "failed to create ai model", slog.Error(err),
			slog.F("coder_agents_configurations", len(req.CoderAgentsConfigurations)),
		)
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error creating AI model.",
			Detail:  err.Error(),
		})
	}
}

// writeCreateAIModelConfigurationError writes the Coder Agents error response
// for one configuration, naming the configuration in its validations.
func writeCreateAIModelConfigurationError(ctx context.Context, rw http.ResponseWriter, logger slog.Logger, configErr *aiModelConfigurationError) {
	status, resp := agplcoderd.ChatModelConfigWriteErrorResponse(configErr.err, "Failed to create Coder Agents configuration.")
	switch {
	case status >= http.StatusInternalServerError:
		logger.Error(ctx, "create coder agents configuration for ai model",
			slog.F("configuration_index", configErr.index),
			slog.Error(configErr.err),
		)
	case status == http.StatusBadRequest || status == http.StatusConflict:
		resp.Validations = append(resp.Validations, codersdk.ValidationError{
			Field:  fmt.Sprintf("coder_agents_configurations[%d]", configErr.index),
			Detail: strings.TrimSpace(resp.Message + " " + resp.Detail),
		})
	}
	httpapi.Write(ctx, rw, status, resp)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary List AI Governance models
// @Description Returns the organization's active AI Governance models. Each model lists the Coder Agents configurations that serve it and that the caller can read.
// @Description provider_id and model select one model and must be provided together.
// @ID list-organization-ai-models
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param provider_id query string false "Provider ID" format(uuid)
// @Param model query string false "Model identifier"
// @Success 200 {array} codersdk.AIModel
// @Router /api/experimental/organizations/{organization}/ai/models [get]
// @x-apidocgen {"skip": true}
func (api *API) listOrganizationAIModels(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	logger := api.Logger.With(slog.F("organization_id", org.ID))

	// dbauthz enforces the same check, but checking here first answers with
	// 403 instead of an internal error.
	if !api.Authorize(r, policy.ActionRead, rbac.ResourceAIModelConfig.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	query := r.URL.Query()
	parser := httpapi.NewQueryParamParser()
	providerID := parser.UUID(query, uuid.Nil, "provider_id")
	providerIDMalformed := len(parser.Errors) > 0
	model := strings.TrimSpace(parser.String(query, "", "model"))
	parser.ErrorExcessParams(query)
	if (query.Get("provider_id") == "") != (model == "") {
		parser.Errors = append(parser.Errors, codersdk.ValidationError{
			Field:  "provider_id",
			Detail: "provider_id and model must be provided together.",
		})
	} else if query.Get("provider_id") != "" && !providerIDMalformed && providerID == uuid.Nil {
		// Any spelling of the nil UUID would otherwise skip the filter.
		parser.Errors = append(parser.Errors, codersdk.ValidationError{
			Field:  "provider_id",
			Detail: "provider_id must not be the nil UUID.",
		})
	}
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid query parameters.",
			Validations: parser.Errors,
		})
		return
	}

	filtered := providerID != uuid.Nil
	// Only active models are listed. Retiring models is deferred, so the list
	// takes no state filter. A retired model is still returned by its ID.
	models, err := organizationAIModels(ctx, api.Database, database.GetAIModelsParams{
		OrganizationID: org.ID,
		States:         []string{string(codersdk.AIModelStateActive)},
		ID:             uuid.NullUUID{},
		ProviderID:     uuid.NullUUID{UUID: providerID, Valid: filtered},
		Model:          sql.NullString{String: model, Valid: filtered},
	})
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		logger.Error(ctx, "failed to list ai models", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, models)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Get AI Governance model
// @Description Returns one of the organization's AI Governance models, in any lifecycle state, with the Coder Agents configurations that serve it and that the caller can read.
// @Description As in the list, a model whose provider is deleted is not found unless a live Coder Agents configuration still serves it.
// @ID get-organization-ai-model
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param aimodel path string true "AI Governance model ID" format(uuid)
// @Success 200 {object} codersdk.AIModel
// @Router /api/experimental/organizations/{organization}/ai/models/{aimodel} [get]
// @x-apidocgen {"skip": true}
func (api *API) organizationAIModel(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)

	if !api.Authorize(r, policy.ActionRead, rbac.ResourceAIModelConfig.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}
	id, ok := httpmw.ParseUUIDParam(rw, r, "aimodel")
	if !ok {
		return
	}
	logger := api.Logger.With(slog.F("organization_id", org.ID), slog.F("ai_model_id", id))

	// A model is named by its ID here, so every state is selected.
	rows, err := api.Database.GetAIModels(ctx, database.GetAIModelsParams{
		OrganizationID: org.ID,
		States:         []string{string(codersdk.AIModelStateActive), string(codersdk.AIModelStateRetired)},
		ID:             uuid.NullUUID{UUID: id, Valid: true},
		ProviderID:     uuid.NullUUID{},
		Model:          sql.NullString{},
	})
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		logger.Error(ctx, "failed to get ai model", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	if len(rows) == 0 {
		httpapi.ResourceNotFound(rw)
		return
	}
	// GetChatModelConfigsByAIModelID returns only the configurations the
	// caller can read.
	configs, err := api.Database.GetChatModelConfigsByAIModelID(ctx, id)
	if err != nil {
		logger.Error(ctx, "failed to get coder agents configurations", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, convertAIModel(rows[0], configs))
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Set AI Governance model organization price
// @Description Sets the organization's price for an active model whose provider is not deleted. The price replaces any site-wide price for the model in the organization, and is used as a whole: a price left unset is not filled in from the site-wide price. Every price must be given, as null when it is not known, and at least one must be set; remove the price with DELETE instead.
// @ID set-organization-ai-model-price
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param aimodel path string true "AI Governance model ID" format(uuid)
// @Param request body codersdk.AIModelTokenPrices true "Organization price"
// @Success 200 {object} codersdk.AIModel
// @Router /api/experimental/organizations/{organization}/ai/models/{aimodel}/price [put]
// @x-apidocgen {"skip": true}
func (api *API) putOrganizationAIModelPrice(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org, id, ok := api.authorizeAIModelPriceChange(rw, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(rw, r.Body, codersdk.MaxAIModelPricesBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAIModelPricesBodyReadError(ctx, rw, err)
		return
	}
	var req codersdk.AIModelTokenPrices
	var keys aiModelPriceKeys
	err = json.Unmarshal(body, &req)
	if err == nil {
		err = json.Unmarshal(body, &keys)
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Request body must be valid JSON.",
			Detail:  err.Error(),
		})
		return
	}
	if validations := validateAIModelOrgPrice(req, keys); len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid organization price.",
			Validations: validations,
		})
		return
	}
	api.changeOrganizationAIModelPrice(rw, r, org, id, database.AuditActionWrite, req)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Remove AI Governance model organization price
// @Description Removes the organization's price for an active model whose provider is not deleted, so the site-wide price applies again. The model is kept. Removing a price that is not set succeeds without a change.
// @ID delete-organization-ai-model-price
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param aimodel path string true "AI Governance model ID" format(uuid)
// @Success 200 {object} codersdk.AIModel
// @Router /api/experimental/organizations/{organization}/ai/models/{aimodel}/price [delete]
// @x-apidocgen {"skip": true}
func (api *API) deleteOrganizationAIModelPrice(rw http.ResponseWriter, r *http.Request) {
	org, id, ok := api.authorizeAIModelPriceChange(rw, r)
	if !ok {
		return
	}
	// Prices are insert-only, so removing one stores a price with every
	// field unset. The model is kept, so the removal is audited as a write:
	// a delete would read as the model being deleted.
	api.changeOrganizationAIModelPrice(rw, r, org, id, database.AuditActionWrite, codersdk.AIModelTokenPrices{})
}

// authorizeAIModelPriceChange checks that the caller can read and update the
// organization's AI Governance models, and returns the organization and the
// model ID from the path. The response holds the model, so read is needed
// as well as update.
func (api *API) authorizeAIModelPriceChange(rw http.ResponseWriter, r *http.Request) (database.Organization, uuid.UUID, bool) {
	org := httpmw.OrganizationParam(r)
	object := rbac.ResourceAIModelConfig.InOrg(org.ID)
	if !api.Authorize(r, policy.ActionRead, object) || !api.Authorize(r, policy.ActionUpdate, object) {
		httpapi.Forbidden(rw)
		return database.Organization{}, uuid.Nil, false
	}
	id, ok := httpmw.ParseUUIDParam(rw, r, "aimodel")
	if !ok {
		return database.Organization{}, uuid.Nil, false
	}
	return org, id, true
}

// validateAIModelOrgPrice checks that every price key is present, that no
// price is negative and that at least one is set. An organization price is
// used as a whole, so a left-out key would bill that price at $0.
func validateAIModelOrgPrice(prices codersdk.AIModelTokenPrices, keys aiModelPriceKeys) []codersdk.ValidationError {
	var validations []codersdk.ValidationError
	set := false
	for _, p := range []struct {
		field string
		value *int64
	}{
		{"input_price", prices.InputPrice},
		{"output_price", prices.OutputPrice},
		{"cache_read_price", prices.CacheReadPrice},
		{"cache_write_price", prices.CacheWritePrice},
	} {
		if _, ok := keys[p.field]; !ok {
			validations = append(validations, codersdk.ValidationError{
				Field:  p.field,
				Detail: "Price is required. Use 'null' for a price that is not known.",
			})
		}
		if p.value == nil {
			continue
		}
		set = true
		if *p.value < 0 {
			validations = append(validations, codersdk.ValidationError{
				Field:  p.field,
				Detail: "Price must not be negative.",
			})
		}
	}
	if !set && len(validations) == 0 {
		validations = append(validations, codersdk.ValidationError{
			Field:  "input_price",
			Detail: "Set at least one price. To remove the organization price, use DELETE.",
		})
	}
	return validations
}

// errAIModelNotPriceable means the model is not an active model of the
// organization with a provider that is not deleted.
var errAIModelNotPriceable = xerrors.New("ai model cannot be priced")

// changeOrganizationAIModelPrice stores prices as the model's organization
// price, audits the change and responds with the model. Storing the price
// in effect again is not a change, so it stores and audits nothing.
func (api *API) changeOrganizationAIModelPrice(
	rw http.ResponseWriter,
	r *http.Request,
	org database.Organization,
	id uuid.UUID,
	action database.AuditAction,
	prices codersdk.AIModelTokenPrices,
) {
	ctx := r.Context()
	apiKey := httpmw.APIKey(r)
	logger := api.Logger.With(slog.F("organization_id", org.ID), slog.F("ai_model_id", id))
	aReq, commitAudit := audit.InitRequestWithCancel[database.AuditableAIModelOrgPrice](rw, &audit.RequestParams{
		Audit:          *api.AGPL.Auditor.Load(),
		Log:            api.Logger,
		Request:        r,
		Action:         action,
		OrganizationID: org.ID,
	})
	defer commitAudit(true)

	input, output := aiModelNullPrice(prices.InputPrice), aiModelNullPrice(prices.OutputPrice)
	cacheRead, cacheWrite := aiModelNullPrice(prices.CacheReadPrice), aiModelNullPrice(prices.CacheWritePrice)

	// The audit diff is set only after the transaction commits, so a
	// rolled-back change is not audited. The response is read in the same
	// transaction, so a failure to build it leaves the price unchanged.
	var (
		changed           bool
		previous, updated database.AuditableAIModelOrgPrice
		model             codersdk.AIModel
	)
	err := api.Database.InTx(func(tx database.Store) error {
		changed = false
		previous = database.AuditableAIModelOrgPrice{}
		readModel := func() error {
			models, err := organizationAIModels(ctx, tx, database.GetAIModelsParams{
				OrganizationID: org.ID,
				States:         []string{string(codersdk.AIModelStateActive)},
				ID:             uuid.NullUUID{UUID: id, Valid: true},
				ProviderID:     uuid.NullUUID{},
				Model:          sql.NullString{},
			})
			if err != nil {
				return xerrors.Errorf("get ai model after changing its org price: %w", err)
			}
			if len(models) == 0 {
				return xerrors.New("ai model not found after changing its org price")
			}
			model = models[0]
			return nil
		}
		// The per-model lock serializes reading the price being replaced
		// with storing its replacement.
		if err := tx.AcquireLock(ctx, database.LockIDAIModelOrgPrice(id)); err != nil {
			return xerrors.Errorf("acquire ai model org price lock: %w", err)
		}
		rows, err := tx.GetAIModels(ctx, database.GetAIModelsParams{
			OrganizationID: org.ID,
			States:         []string{string(codersdk.AIModelStateActive)},
			ID:             uuid.NullUUID{UUID: id, Valid: true},
			ProviderID:     uuid.NullUUID{},
			Model:          sql.NullString{},
		})
		if err != nil {
			return xerrors.Errorf("get ai model: %w", err)
		}
		if len(rows) == 0 || rows[0].ProviderDeleted {
			return errAIModelNotPriceable
		}
		row := rows[0]
		previous = row.AIModel.AuditableOrgPrice(row.ProviderName, database.AIModelOrgPrice{
			InputPrice:      row.InputPrice,
			OutputPrice:     row.OutputPrice,
			CacheReadPrice:  row.CacheReadPrice,
			CacheWritePrice: row.CacheWritePrice,
		})
		if row.InputPrice == input && row.OutputPrice == output && row.CacheReadPrice == cacheRead && row.CacheWritePrice == cacheWrite {
			return readModel()
		}
		// The insert checks the model and its provider again, under row
		// locks, in case either changed since the read above.
		inserted, err := tx.InsertActiveAIModelOrgPrice(ctx, database.InsertActiveAIModelOrgPriceParams{
			InputPrice:      input,
			OutputPrice:     output,
			CacheReadPrice:  cacheRead,
			CacheWritePrice: cacheWrite,
			CreatedBy:       uuid.NullUUID{UUID: apiKey.UserID, Valid: true},
			AIModelID:       id,
			OrganizationID:  org.ID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return errAIModelNotPriceable
		}
		if err != nil {
			return xerrors.Errorf("insert ai model org price: %w", err)
		}
		updated = row.AIModel.AuditableOrgPrice(row.ProviderName, inserted)
		changed = true
		return readModel()
	}, nil)
	if err != nil && previous.AIModelID != uuid.Nil {
		// The model was found, so record the failed attempt with its status
		// code. The price didn't change, so the entry has no diff.
		aReq.Old = previous
		aReq.New = previous
	}
	if errors.Is(err, errAIModelNotPriceable) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		logger.Error(ctx, "failed to change ai model org price", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	if changed {
		aReq.Old = previous
		aReq.New = updated
	} else {
		commitAudit(false)
	}
	httpapi.Write(ctx, rw, http.StatusOK, model)
}

// organizationAIModels returns the models that match params, each with the
// Coder Agents configurations that serve it and that the caller can read.
func organizationAIModels(ctx context.Context, db database.Store, params database.GetAIModelsParams) ([]codersdk.AIModel, error) {
	rows, err := db.GetAIModels(ctx, params)
	if err != nil {
		return nil, xerrors.Errorf("get ai models: %w", err)
	}
	if len(rows) == 0 {
		return []codersdk.AIModel{}, nil
	}

	// GetChatModelConfigs returns only the configurations the caller can read.
	configs, err := db.GetChatModelConfigs(ctx, params.OrganizationID)
	if err != nil {
		return nil, xerrors.Errorf("get coder agents configurations: %w", err)
	}
	configsByModel := make(map[uuid.UUID][]database.ChatModelConfig)
	for _, config := range configs {
		if config.AIModelID.Valid {
			configsByModel[config.AIModelID.UUID] = append(configsByModel[config.AIModelID.UUID], config)
		}
	}

	models := make([]codersdk.AIModel, 0, len(rows))
	for _, row := range rows {
		models = append(models, convertAIModel(row, configsByModel[row.AIModel.ID]))
	}
	return models, nil
}

func convertAIModel(row database.GetAIModelsRow, configs []database.ChatModelConfig) codersdk.AIModel {
	price := func(v sql.NullInt64) *int64 {
		if !v.Valid {
			return nil
		}
		return &v.Int64
	}
	model := codersdk.AIModel{
		ID:             row.AIModel.ID,
		OrganizationID: row.AIModel.OrganizationID,
		Provider: codersdk.AIModelProvider{
			ID:          row.AIModel.ProviderID,
			Name:        row.ProviderName,
			DisplayName: db2sdk.AIProviderDisplayName(row.ProviderName, row.ProviderDisplayName),
			Type:        codersdk.AIProviderType(row.ProviderType),
			Deleted:     row.ProviderDeleted,
			Enabled:     row.ProviderEnabled,
		},
		Model:       row.AIModel.Model,
		DisplayName: row.AIModel.DisplayName,
		State:       codersdk.AIModelState(row.AIModel.State),
		OrgPrice: codersdk.AIModelTokenPrices{
			InputPrice:      price(row.InputPrice),
			OutputPrice:     price(row.OutputPrice),
			CacheReadPrice:  price(row.CacheReadPrice),
			CacheWritePrice: price(row.CacheWritePrice),
		},
		PriceSource:               codersdk.AIModelEffectivePriceSourceNone,
		CoderAgentsConfigurations: make([]codersdk.ChatModel, 0, len(configs)),
		CreatedAt:                 row.AIModel.CreatedAt,
		UpdatedAt:                 row.AIModel.UpdatedAt,
	}
	if row.OrgPriceID.Valid {
		model.OrgPriceID = &row.OrgPriceID.UUID
	}
	if row.SiteWideSource != "" {
		model.SiteWidePrice = &codersdk.AIModelTokenPrices{
			InputPrice:      price(row.SiteWideInputPrice),
			OutputPrice:     price(row.SiteWideOutputPrice),
			CacheReadPrice:  price(row.SiteWideCacheReadPrice),
			CacheWritePrice: price(row.SiteWideCacheWritePrice),
		}
		switch row.SiteWideSource {
		case string(database.AIModelPriceSourceCustom):
			model.PriceSource = codersdk.AIModelEffectivePriceSourceCustom
		case string(database.AIModelPriceSourceDefault):
			model.PriceSource = codersdk.AIModelEffectivePriceSourceDefault
		}
	}
	// An organization price applies when the model is active and the price
	// sets any price, matching GetAIModelPriceForProvider. A row with every
	// price nil clears it. A retired model keeps its recorded price, but the
	// site-wide price applies.
	orgPriceSet := row.InputPrice.Valid || row.OutputPrice.Valid || row.CacheReadPrice.Valid || row.CacheWritePrice.Valid
	if orgPriceSet && model.State == codersdk.AIModelStateActive {
		model.PriceSource = codersdk.AIModelEffectivePriceSourceOrganization
	}
	// A deleted provider serves no requests, so none of its prices apply.
	// The recorded prices are still returned.
	if row.ProviderDeleted {
		model.PriceSource = codersdk.AIModelEffectivePriceSourceNone
	}
	for _, config := range configs {
		model.CoderAgentsConfigurations = append(model.CoderAgentsConfigurations,
			agplcoderd.ChatModelConfigToSDK(config, row.ProviderType))
	}
	return model
}
