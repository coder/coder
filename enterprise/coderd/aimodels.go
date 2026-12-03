package coderd

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/google/uuid"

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

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary List AI Governance models
// @Description Returns the organization's AI Governance models, one per provider and model. A model is listed when it has an AI Gateway model config in the organization or Coder Agents configurations that the caller can read. Each model lists those Coder Agents configurations.
// @Description provider_id and model select one model and must be provided together. When both are omitted, every model is listed.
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
	model := strings.TrimSpace(parser.String(query, "", "model"))
	parser.ErrorExcessParams(query)
	if (providerID == uuid.Nil) != (model == "") {
		parser.Errors = append(parser.Errors, codersdk.ValidationError{
			Field:  "provider_id",
			Detail: "provider_id and model must be provided together.",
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

	// GetChatModelConfigs returns only the configurations the caller can read.
	agentsConfigs, err := api.Database.GetChatModelConfigs(ctx, org.ID)
	if err != nil {
		logger.Error(ctx, "failed to list coder agents configurations", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	agentsByModel := make(map[aiModelKey][]database.ChatModelConfig)
	var agentsProviderIDs []uuid.UUID
	var agentsModels []string
	for _, config := range agentsConfigs {
		if !config.AIProviderID.Valid {
			continue
		}
		key := aiModelKey{providerID: config.AIProviderID.UUID, model: config.Model}
		if filtered && key != (aiModelKey{providerID: providerID, model: model}) {
			continue
		}
		if _, ok := agentsByModel[key]; !ok {
			agentsProviderIDs = append(agentsProviderIDs, key.providerID)
			agentsModels = append(agentsModels, key.model)
		}
		agentsByModel[key] = append(agentsByModel[key], config)
	}

	rows, err := api.Database.ListOrganizationAIModels(ctx, database.ListOrganizationAIModelsParams{
		OrganizationID:    org.ID,
		ProviderID:        uuid.NullUUID{UUID: providerID, Valid: filtered},
		Model:             sql.NullString{String: model, Valid: filtered},
		AgentsProviderIds: agentsProviderIDs,
		AgentsModels:      agentsModels,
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

	models := make([]codersdk.AIModel, 0, len(rows))
	for _, row := range rows {
		agents := agentsByModel[aiModelKey{providerID: row.ProviderID, model: row.Model}]
		models = append(models, convertAIModel(org.ID, row, agents))
	}
	httpapi.Write(ctx, rw, http.StatusOK, models)
}

// aiModelKey identifies an AI Governance model within an organization.
type aiModelKey struct {
	providerID uuid.UUID
	model      string
}

func convertAIModel(organizationID uuid.UUID, row database.ListOrganizationAIModelsRow, agents []database.ChatModelConfig) codersdk.AIModel {
	price := func(v sql.NullInt64) *int64 {
		if !v.Valid {
			return nil
		}
		return &v.Int64
	}
	model := codersdk.AIModel{
		OrganizationID: organizationID,
		Provider: codersdk.AIModelProvider{
			ID:          row.ProviderID,
			Name:        row.ProviderName,
			DisplayName: row.ProviderDisplayName.String,
			Type:        codersdk.AIProviderType(row.ProviderType),
			Deleted:     row.ProviderDeleted,
		},
		Model:                     row.Model,
		PriceSource:               codersdk.AIModelEffectivePriceSourceNone,
		CoderAgentsConfigurations: make([]codersdk.ChatModel, 0, len(agents)),
	}
	if row.SiteWideSource != "" {
		model.SiteWidePrice = &codersdk.AIModelTokenPrices{
			InputPrice:      price(row.SiteWideInputPrice),
			OutputPrice:     price(row.SiteWideOutputPrice),
			CacheReadPrice:  price(row.SiteWideCacheReadPrice),
			CacheWritePrice: price(row.SiteWideCacheWritePrice),
		}
		model.PriceSource = codersdk.AIModelEffectivePriceSource(row.SiteWideSource)
	}
	if row.ConfigID.Valid {
		config := &codersdk.AIModelGatewayConfig{
			ID:          row.ConfigID.UUID,
			DisplayName: row.ConfigDisplayName.String,
			Price: codersdk.AIModelTokenPrices{
				InputPrice:      price(row.ConfigInputPrice),
				OutputPrice:     price(row.ConfigOutputPrice),
				CacheReadPrice:  price(row.ConfigCacheReadPrice),
				CacheWritePrice: price(row.ConfigCacheWritePrice),
			},
			CreatedAt: row.ConfigCreatedAt.Time,
			UpdatedAt: row.ConfigUpdatedAt.Time,
		}
		model.GatewayConfig = config
		// An organization price applies when it sets any price, matching
		// GetAIModelPriceForProvider.
		if row.ConfigInputPrice.Valid || row.ConfigOutputPrice.Valid ||
			row.ConfigCacheReadPrice.Valid || row.ConfigCacheWritePrice.Valid {
			model.PriceSource = codersdk.AIModelEffectivePriceSourceOrganization
		}
	}
	for _, config := range agents {
		model.CoderAgentsConfigurations = append(model.CoderAgentsConfigurations,
			agplcoderd.ChatModelConfigToSDK(config, row.ProviderType))
	}
	return model
}
