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

	httpapi.Write(ctx, rw, http.StatusOK, []codersdk.AIModel{convertAIModel(row, configs)})
}

// linkedCoderAgentsConfigurations returns the Coder Agents configurations
// that use the AI Governance model's provider and model, limited to those the
// caller can read.
func (api *API) linkedCoderAgentsConfigurations(ctx context.Context, row database.AIModelConfig) ([]codersdk.ChatModel, error) {
	linked, err := api.Database.GetChatModelConfigsByAIProviderAndModel(ctx, database.GetChatModelConfigsByAIProviderAndModelParams{
		OrganizationID: row.OrganizationID,
		AIProviderID:   row.ProviderID,
		Model:          row.Model,
	})
	if err != nil {
		return nil, xerrors.Errorf("get chat model configs: %w", err)
	}
	out := make([]codersdk.ChatModel, 0, len(linked))
	if len(linked) == 0 {
		return out, nil
	}
	//nolint:gocritic // The provider fetch only reads the redacted descriptor fields.
	provider, err := api.Database.GetAIProviderByID(dbauthz.AsChatd(ctx), row.ProviderID)
	if err != nil {
		return nil, xerrors.Errorf("get AI provider: %w", err)
	}
	for _, config := range linked {
		out = append(out, agplcoderd.ChatModelConfigToSDK(config, provider.Type))
	}
	return out, nil
}

func convertAIModel(row database.AIModelConfig, configs []codersdk.ChatModel) codersdk.AIModel {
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
		DisplayName:    row.DisplayName,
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
