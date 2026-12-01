package coderd

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	agplcoderd "github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

// errAIModelExists reports that the organization already has a live AI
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

	// TODO(AIGOV-771): audit the AI Governance model with
	// audit.InitRequest[database.AuditableAIModelConfig] and
	// database.AuditActionCreate, so the org audit log names the model by
	// provider and model and shows its price. This needs:
	//   - a migration adding 'ai_model_config' to the resource_type enum,
	//   - database.AuditableAIModelConfig, which carries the provider name,
	//   - its cases in coderd/audit/request.go and the Auditable union,
	//   - its row in enterprise/audit/table.go,
	//   - codersdk.ResourceTypeAIModelConfig.
	// The Coder Agents configurations are audited below as today.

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

	// Coder Agents configurations keep their own permission. Without it, the
	// save is refused as a whole rather than creating only the AI Governance
	// model.
	if len(configParams) > 0 && !api.Authorize(r, policy.ActionCreate, rbac.ResourceChatModelConfig.InOrg(org.ID)) {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "You can't create Coder Agents configurations in this organization.",
			Detail:  "Remove the Coder Agents configurations and try again, or ask an administrator for access.",
		})
		return
	}

	var result aiModelCreateResult
	// The chat model config write lock serializes this save with every other
	// model config write in the organization, which the Coder Agents
	// configurations need and the AI Governance insert relies on.
	err := api.AGPL.WithChatModelConfigWriteLock(ctx, org.ID, func(tx database.Store) error {
		var err error
		result, err = createAIModelInTx(ctx, tx, org.ID, req, configParams)
		return err
	})
	if err != nil {
		writeCreateAIModelError(ctx, rw, logger, org, req, err)
		return
	}

	configs := make([]codersdk.ChatModel, 0, len(result.configs))
	for _, config := range result.configs {
		api.AGPL.AfterChatModelConfigCreated(ctx, r, apiKey.UserID, config)
		configs = append(configs, agplcoderd.ChatModelConfigToSDK(config.Config, config.ProviderType))
	}

	// TODO(AIGOV-771): drop once the audit entry above exists. Until then,
	// this is the only record of who created the model.
	logger.Info(ctx, "ai model created",
		slog.F("ai_model_id", result.model.ID),
		slog.F("priced", aiModelHasPrice(result.model)),
		slog.F("coder_agents_configurations", len(result.configs)),
	)

	httpapi.Write(ctx, rw, http.StatusCreated, convertAIModel(result.model, req.DisplayName, configs))
}

// aiModelCreateResult is what createAIModelInTx wrote.
type aiModelCreateResult struct {
	model   database.AIModelConfig
	configs []agplcoderd.CreatedChatModelConfig
}

// createAIModelInTx writes the AI Governance model and its Coder Agents
// configurations. tx must hold the organization's chat model config write
// lock. configParams[i] belongs to req.CoderAgentsConfigurations[i].
func createAIModelInTx(
	ctx context.Context,
	tx database.Store,
	organizationID uuid.UUID,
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

	result.model, err = insertOrganizationAIModelConfig(ctx, tx, insertOrganizationAIModelConfigParams{
		OrganizationID:  organizationID,
		ProviderID:      req.ProviderID,
		Model:           req.Model,
		DisplayName:     req.DisplayName,
		InputPrice:      aiModelNullPrice(req.Price, func(p codersdk.AIModelTokenPrices) *int64 { return p.InputPrice }),
		OutputPrice:     aiModelNullPrice(req.Price, func(p codersdk.AIModelTokenPrices) *int64 { return p.OutputPrice }),
		CacheReadPrice:  aiModelNullPrice(req.Price, func(p codersdk.AIModelTokenPrices) *int64 { return p.CacheReadPrice }),
		CacheWritePrice: aiModelNullPrice(req.Price, func(p codersdk.AIModelTokenPrices) *int64 { return p.CacheWritePrice }),
	})
	if err != nil {
		return result, err
	}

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
func lockAIModelProvider(ctx context.Context, tx database.Store, providerID uuid.UUID) (database.AIProvider, error) {
	//nolint:gocritic // The provider fetch only reads the redacted descriptor fields.
	provider, err := tx.GetAIProviderByIDForReferenceLock(dbauthz.AsChatd(ctx), providerID)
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
		status, resp := agplcoderd.ChatModelConfigWriteErrorResponse(configErr.err, "Failed to create Coder Agents configuration.")
		field := fmt.Sprintf("coder_agents_configurations[%d]", configErr.index)
		switch {
		case status >= http.StatusInternalServerError:
			logger.Error(ctx, "create coder agents configuration for ai model",
				slog.F("configuration_index", configErr.index),
				slog.Error(configErr.err),
			)
		case status == http.StatusBadRequest || status == http.StatusConflict:
			resp.Validations = append(resp.Validations, codersdk.ValidationError{
				Field:  field,
				Detail: strings.TrimSpace(resp.Message + " " + resp.Detail),
			})
		}
		httpapi.Write(ctx, rw, status, resp)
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

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary List AI Governance models
// @Description Returns the organization's AI Governance model for one provider and model, as a list of zero or one model. Each model lists the Coder Agents configurations that use the same provider and model and that the caller can read.
// @ID list-organization-ai-models
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param provider_id query string true "Provider ID" format(uuid)
// @Param model query string true "Model identifier"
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

	// TODO(AIGOV-769): make both parameters optional filters on a full list.
	query := r.URL.Query()
	parser := httpapi.NewQueryParamParser().RequiredNotEmpty("provider_id", "model")
	providerID := parser.UUID(query, uuid.Nil, "provider_id")
	model := strings.TrimSpace(parser.String(query, "", "model"))
	parser.ErrorExcessParams(query)
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid query parameters.",
			Validations: parser.Errors,
		})
		return
	}
	logger = logger.With(slog.F("provider_id", providerID), slog.F("model", model))

	row, err := api.Database.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: org.ID,
		ProviderID:     providerID,
		Model:          model,
	})
	if xerrors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusOK, []codersdk.AIModel{})
		return
	}
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		logger.Error(ctx, "failed to get ai model", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	configs, err := api.linkedCoderAgentsConfigurations(ctx, row)
	if err != nil {
		logger.Error(ctx, "list coder agents configurations for ai model", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}

	// TODO(AIGOV-771): read the display name from the row once
	// ai_model_configs has the column.
	httpapi.Write(ctx, rw, http.StatusOK, []codersdk.AIModel{convertAIModel(row, "", configs)})
}

// linkedCoderAgentsConfigurations returns the Coder Agents configurations
// that use the AI Governance model's provider and model, limited to those the
// caller can read.
//
// TODO(AIGOV-770): replace the in-memory filter with a query on
// (organization_id, ai_provider_id, model), backed by the index AIGOV-770
// adds.
func (api *API) linkedCoderAgentsConfigurations(ctx context.Context, row database.AIModelConfig) ([]codersdk.ChatModel, error) {
	all, err := api.Database.GetChatModelConfigs(ctx, row.OrganizationID)
	if err != nil {
		return nil, xerrors.Errorf("get chat model configs: %w", err)
	}
	var providerType database.AIProviderType
	out := []codersdk.ChatModel{}
	for _, config := range all {
		if config.AIProviderID.UUID != row.ProviderID || config.Model != row.Model {
			continue
		}
		if providerType == "" {
			//nolint:gocritic // The provider fetch only reads the redacted descriptor fields.
			provider, err := api.Database.GetAIProviderByID(dbauthz.AsChatd(ctx), row.ProviderID)
			if err != nil {
				return nil, xerrors.Errorf("get AI provider: %w", err)
			}
			providerType = provider.Type
		}
		out = append(out, agplcoderd.ChatModelConfigToSDK(config, providerType))
	}
	return out, nil
}

// insertOrganizationAIModelConfigParams mirrors the parameters sqlc would
// generate for InsertOrganizationAIModelConfig.
type insertOrganizationAIModelConfigParams struct {
	OrganizationID  uuid.UUID
	ProviderID      uuid.UUID
	Model           string
	DisplayName     string
	InputPrice      sql.NullInt64
	OutputPrice     sql.NullInt64
	CacheReadPrice  sql.NullInt64
	CacheWritePrice sql.NullInt64
}

// insertOrganizationAIModelConfig inserts a live AI Governance model, and
// returns errAIModelExists when the organization already has one for the
// provider and model.
//
// TODO(AIGOV-771): replace with a generated query, and add the display_name
// column:
//
//	-- name: InsertOrganizationAIModelConfig :one
//	INSERT INTO ai_model_configs (
//		organization_id, provider_id, model, display_name,
//		input_price, output_price, cache_read_price, cache_write_price
//	) VALUES (
//		@organization_id, @provider_id, @model, @display_name,
//		@input_price, @output_price, @cache_read_price, @cache_write_price
//	)
//	RETURNING *;
//
// Its dbauthz method checks ai_model_config:create in the organization. A
// duplicate then fails on the partial unique index, and the caller maps
// UniqueAIModelConfigsOrganizationProviderModelUnique to errAIModelExists.
//
// Until then this reads, upserts and reads again. That is safe only because
// tx holds the organization's InChatModelConfigWriteTx lock and nothing else
// writes ai_model_configs outside tests. The stand-in also needs
// ai_model_config:read and ai_model_config:update, which organization admins
// and owners hold. DisplayName is not stored.
func insertOrganizationAIModelConfig(ctx context.Context, tx database.Store, arg insertOrganizationAIModelConfigParams) (database.AIModelConfig, error) {
	key := database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: arg.OrganizationID,
		ProviderID:     arg.ProviderID,
		Model:          arg.Model,
	}
	_, err := tx.GetOrganizationAIProviderModelConfig(ctx, key)
	if err == nil {
		return database.AIModelConfig{}, errAIModelExists
	}
	if !xerrors.Is(err, sql.ErrNoRows) {
		return database.AIModelConfig{}, xerrors.Errorf("check for existing AI model: %w", err)
	}

	err = tx.UpsertOrganizationAIProviderModelConfig(ctx, database.UpsertOrganizationAIProviderModelConfigParams{
		OrganizationID:  arg.OrganizationID,
		ProviderID:      arg.ProviderID,
		Model:           arg.Model,
		InputPrice:      arg.InputPrice,
		OutputPrice:     arg.OutputPrice,
		CacheReadPrice:  arg.CacheReadPrice,
		CacheWritePrice: arg.CacheWritePrice,
	})
	if database.IsUniqueViolation(err, database.UniqueAIModelConfigsOrganizationProviderModelUnique) {
		return database.AIModelConfig{}, errAIModelExists
	}
	if err != nil {
		return database.AIModelConfig{}, xerrors.Errorf("insert AI model: %w", err)
	}

	row, err := tx.GetOrganizationAIProviderModelConfig(ctx, key)
	if err != nil {
		return database.AIModelConfig{}, xerrors.Errorf("read inserted AI model: %w", err)
	}
	return row, nil
}

// aiModelNullPrice returns one price from the request. A missing price is
// stored as NULL, never as 0, so that a model with no price set falls back to
// the site-wide price.
func aiModelNullPrice(prices *codersdk.AIModelTokenPrices, get func(codersdk.AIModelTokenPrices) *int64) sql.NullInt64 {
	if prices == nil {
		return sql.NullInt64{}
	}
	v := get(*prices)
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

func aiModelHasPrice(row database.AIModelConfig) bool {
	return row.InputPrice.Valid || row.OutputPrice.Valid || row.CacheReadPrice.Valid || row.CacheWritePrice.Valid
}

func convertAIModel(row database.AIModelConfig, displayName string, configs []codersdk.ChatModel) codersdk.AIModel {
	price := func(v sql.NullInt64) *int64 {
		if !v.Valid {
			return nil
		}
		return &v.Int64
	}
	return codersdk.AIModel{
		ID:             row.ID,
		OrganizationID: row.OrganizationID,
		ProviderID:     row.ProviderID,
		Model:          row.Model,
		DisplayName:    displayName,
		Price: codersdk.AIModelTokenPrices{
			InputPrice:      price(row.InputPrice),
			OutputPrice:     price(row.OutputPrice),
			CacheReadPrice:  price(row.CacheReadPrice),
			CacheWritePrice: price(row.CacheWritePrice),
		},
		CoderAgentsConfigurations: configs,
		CreatedAt:                 row.CreatedAt,
		UpdatedAt:                 row.UpdatedAt,
	}
}
