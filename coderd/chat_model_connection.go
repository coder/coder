package coderd

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/aibridged"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/codersdk"
)

// chatModelTestTimeout bounds one model connection test, including the
// provider reload, so an upstream that never answers reports unreachable.
const chatModelTestTimeout = time.Minute

// @Summary Test an AI model configuration
// @Description Sends one small request for a model configuration through the embedded AI Gateway of the control plane replica that handles the call, as a chat turn would, and reports whether the provider accepted it. The configuration does not need to be saved.
// @Description The request uses the provider's central credentials, never the caller's own key, and counts toward the caller's AI usage and budget like any other request. A failed test returns 200 with a status that describes the failure.
// @Description Requires permission to create or update chat model configurations in the organization.
// @ID test-an-ai-model-configuration
// @Security CoderSessionToken
// @Tags Chats
// @Accept json
// @Produce json
// @Param organization path string true "Organization ID, name, or `default` for the default organization."
// @Param request body codersdk.TestChatModelRequest true "Model configuration to test."
// @Success 200 {object} codersdk.ChatModelTestResult
// @Router /api/v2/organizations/{organization}/chats/models/test [post]
func (api *API) testChatModelConfig(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	apiKey := httpmw.APIKey(r)
	organization := httpmw.OrganizationParam(r)

	modelConfigs := rbac.ResourceChatModelConfig.InOrg(organization.ID)
	if !api.Authorize(r, policy.ActionCreate, modelConfigs) && !api.Authorize(r, policy.ActionUpdate, modelConfigs) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.TestChatModelRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if req.AIProviderID == uuid.Nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{Message: "AI provider ID is required."})
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{Message: "Model is required."})
		return
	}
	if err := validateChatModelCallConfig(req.ModelConfig); err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid model config.",
			Detail:  err.Error(),
		})
		return
	}

	//nolint:gocritic // The provider fetch only reads the redacted descriptor fields.
	provider, err := api.Database.GetAIProviderSummaryByID(dbauthz.AsAIProviderMetadataReader(ctx), req.AIProviderID)
	if err != nil {
		if xerrors.Is(err, sql.ErrNoRows) {
			writeChatProviderPreconditionError(ctx, rw, errChatProviderMissing)
			return
		}
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to get AI provider.",
			Detail:  err.Error(),
		})
		return
	}
	if !chatprovider.AgentsSupportsProvider(string(provider.Type)) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Coder Agents cannot use this AI provider type.",
			Detail:  string(provider.Type),
		})
		return
	}
	if err := validateChatModelConfigProviderModel(provider, req.ModelConfig); err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, err.Response)
		return
	}

	result, err := api.runChatModelTest(ctx, apiKey.UserID, organization.ID, provider, model, req.ModelConfig)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to test the model.",
			Detail:  err.Error(),
		})
		return
	}

	api.chatModelTestsTotal.WithLabelValues(string(result.Status)).Inc()
	api.Logger.Info(ctx, "chat model connection test",
		slog.F("user_id", apiKey.UserID),
		slog.F("organization_id", organization.ID),
		slog.F("ai_provider_id", provider.ID),
		slog.F("ai_provider_name", provider.Name),
		slog.F("model", model),
		slog.F("status", result.Status),
		slog.F("upstream_status_code", result.StatusCode),
	)
	httpapi.Write(ctx, rw, http.StatusOK, result)
}

// runChatModelTest returns the outcome of testing the model, or an error when
// the test could not run.
func (api *API) runChatModelTest(
	ctx context.Context,
	userID uuid.UUID,
	organizationID uuid.UUID,
	provider database.AIProviderSummary,
	model string,
	callConfig *codersdk.ChatModelCallConfig,
) (codersdk.ChatModelTestResult, error) {
	if api.chatDaemon == nil {
		return chatModelTestGatewayUnavailable(), nil
	}
	if !provider.Enabled {
		return codersdk.ChatModelTestResult{
			Status:  codersdk.ChatModelTestStatusProviderDisabled,
			Message: "The AI provider is disabled. Enable it to test its models.",
		}, nil
	}
	if !provider.HasKey && !provider.KeylessAuth {
		return codersdk.ChatModelTestResult{
			Status:  codersdk.ChatModelTestStatusNoCentralCredential,
			Message: "AI Gateway holds no credentials for this provider, so only users' own API keys can use it. Add an API key to the provider to test it.",
		}, nil
	}
	// AI Gateway rejects a request for an organization the user is not a
	// member of, with an error that does not say why.
	orgs, err := api.Database.GetOrganizationsByUserID(ctx, database.GetOrganizationsByUserIDParams{
		UserID:  userID,
		Deleted: sql.NullBool{Bool: false, Valid: true},
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return codersdk.ChatModelTestResult{}, xerrors.Errorf("get organizations for user: %w", err)
	}
	if !slices.ContainsFunc(orgs, func(org database.Organization) bool { return org.ID == organizationID }) {
		return codersdk.ChatModelTestResult{
			Status:  codersdk.ChatModelTestStatusNotOrganizationMember,
			Message: "You must be a member of this organization to test its models, because the test request runs as you.",
		}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, chatModelTestTimeout)
	defer cancel()

	// The provider may have been saved a moment ago. Reload this server's
	// gateway so the request uses the saved settings.
	outcomes, err := api.ReloadAIGatewayProviders(ctx)
	if errors.Is(err, ErrAIGatewayNotRunning) {
		return chatModelTestGatewayUnavailable(), nil
	}
	if err != nil {
		return codersdk.ChatModelTestResult{}, xerrors.Errorf("reload AI Gateway providers: %w", err)
	}
	if slices.ContainsFunc(outcomes, func(outcome aibridged.ProviderOutcome) bool {
		return outcome.Name == provider.Name && outcome.Status == aibridged.ProviderStatusError
	}) {
		// The build error is logged by the gateway. It is not returned
		// because it can quote the provider's settings.
		return codersdk.ChatModelTestResult{
			Status:  codersdk.ChatModelTestStatusProviderError,
			Message: "AI Gateway could not load this provider's settings. Check the coderd logs for the cause.",
		}, nil
	}

	var parsedConfig codersdk.ChatModelCallConfig
	if callConfig != nil {
		parsedConfig = *callConfig
	}
	classified, err := api.chatDaemon.TestModelConnection(ctx, chatd.ModelConnectionTest{
		UserID:         userID,
		OrganizationID: organizationID,
		Provider:       provider,
		Model:          model,
		CallConfig:     parsedConfig,
	})
	if err != nil {
		return codersdk.ChatModelTestResult{}, err
	}
	return chatModelTestResultFromClassification(classified), nil
}

func chatModelTestGatewayUnavailable() codersdk.ChatModelTestResult {
	return codersdk.ChatModelTestResult{
		Status:  codersdk.ChatModelTestStatusGatewayUnavailable,
		Message: "The embedded AI Gateway is not running, so models cannot be tested.",
	}
}

// chatModelTestResultFromClassification maps a classified test failure to a
// result. The zero classification is a successful test.
func chatModelTestResultFromClassification(classified chaterror.ClassifiedError) codersdk.ChatModelTestResult {
	if classified.Kind == "" {
		return codersdk.ChatModelTestResult{Status: codersdk.ChatModelTestStatusOK}
	}
	result := codersdk.ChatModelTestResult{
		Message:    classified.Message,
		Detail:     classified.Detail,
		StatusCode: classified.StatusCode,
	}
	switch {
	case classified.Kind == codersdk.ChatErrorKindUsageLimit && classified.AIGatewayBudget:
		result.Status = codersdk.ChatModelTestStatusBudgetExceeded
	case classified.Kind == codersdk.ChatErrorKindAuth && classified.StatusCode == http.StatusForbidden:
		result.Status = codersdk.ChatModelTestStatusModelAccessDenied
	case classified.Kind == codersdk.ChatErrorKindAuth:
		result.Status = codersdk.ChatModelTestStatusCredentialsRejected
	case classified.Kind == codersdk.ChatErrorKindConfig, classified.StatusCode == http.StatusNotFound:
		result.Status = codersdk.ChatModelTestStatusModelNotFound
	case classified.Kind == codersdk.ChatErrorKindRateLimit, classified.Kind == codersdk.ChatErrorKindOverloaded:
		result.Status = codersdk.ChatModelTestStatusRateLimited
	case classified.Kind == codersdk.ChatErrorKindTimeout, classified.Kind == codersdk.ChatErrorKindStreamSilenceTimeout:
		result.Status = codersdk.ChatModelTestStatusUnreachable
	case classified.Kind == codersdk.ChatErrorKindProviderDisabled:
		result.Status = codersdk.ChatModelTestStatusProviderDisabled
	default:
		result.Status = codersdk.ChatModelTestStatusProviderError
	}
	if classified.Kind == codersdk.ChatErrorKindAuth {
		// Providers can quote part of a rejected key.
		result.Detail = ""
	}
	return result
}
