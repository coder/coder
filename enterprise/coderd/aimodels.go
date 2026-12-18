package coderd

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	agplcoderd "github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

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
	models, err := api.organizationAIModels(ctx, database.GetAIModelsParams{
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

// organizationAIModels returns the models that match params, each with the
// Coder Agents configurations that serve it and that the caller can read.
func (api *API) organizationAIModels(ctx context.Context, params database.GetAIModelsParams) ([]codersdk.AIModel, error) {
	rows, err := api.Database.GetAIModels(ctx, params)
	if err != nil {
		return nil, xerrors.Errorf("get ai models: %w", err)
	}
	if len(rows) == 0 {
		return []codersdk.AIModel{}, nil
	}

	// GetChatModelConfigs returns only the configurations the caller can read.
	configs, err := api.Database.GetChatModelConfigs(ctx, params.OrganizationID)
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
