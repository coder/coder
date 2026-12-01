package codersdk

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"
)

// AIModel is an AI Governance model: one model on one configured AI provider
// in one organization. It holds the organization's price for the model and
// lists the Coder Agents configurations that use the same provider and model.
type AIModel struct {
	ID             uuid.UUID `json:"id" format:"uuid"`
	OrganizationID uuid.UUID `json:"organization_id" format:"uuid"`
	ProviderID     uuid.UUID `json:"provider_id" format:"uuid"`
	Model          string    `json:"model"`
	// DisplayName is empty when the model has none.
	DisplayName string `json:"display_name"`
	// Price is the organization's price. When every price is nil, the
	// site-wide price applies.
	Price AIModelTokenPrices `json:"price"`
	// CoderAgentsConfigurations lists only the configurations the caller can
	// read.
	CoderAgentsConfigurations []ChatModel `json:"coder_agents_configurations"`
	CreatedAt                 time.Time   `json:"created_at" format:"date-time"`
	UpdatedAt                 time.Time   `json:"updated_at" format:"date-time"`
}

// AIModelTokenPrices are a model's token prices, in integer micro-units per
// million tokens. A nil price is not set. When every price is nil, the
// site-wide price applies. When only some are nil, those are unpriced, because
// a price is used as a whole and is not filled in from the site-wide price. 0
// declares the token type free of charge.
type AIModelTokenPrices struct {
	InputPrice      *int64 `json:"input_price"`
	OutputPrice     *int64 `json:"output_price"`
	CacheReadPrice  *int64 `json:"cache_read_price"`
	CacheWritePrice *int64 `json:"cache_write_price"`
}

// CreateAIModelRequest creates an AI Governance model, its organization price
// and its Coder Agents configurations in one save. Nothing is saved if any
// part fails.
type CreateAIModelRequest struct {
	ProviderID  uuid.UUID `json:"provider_id" format:"uuid"`
	Model       string    `json:"model"`
	DisplayName string    `json:"display_name,omitempty"`
	// Price is optional. Omit it, or leave every price nil, to use the
	// site-wide price.
	Price                     *AIModelTokenPrices                     `json:"price,omitempty"`
	CoderAgentsConfigurations []CreateAIModelCoderAgentsConfiguration `json:"coder_agents_configurations,omitempty"`
}

// CreateAIModelCoderAgentsConfiguration is one Coder Agents configuration to
// create with an AI Governance model. It takes the provider and model from the
// AI Governance model.
type CreateAIModelCoderAgentsConfiguration struct {
	// DisplayName falls back to the AI Governance model's display name.
	DisplayName          string               `json:"display_name,omitempty"`
	Enabled              *bool                `json:"enabled,omitempty"`
	ContextLimit         *int64               `json:"context_limit,omitempty"`
	CompressionThreshold *int32               `json:"compression_threshold,omitempty"`
	ModelConfig          *ChatModelCallConfig `json:"model_config,omitempty"`
}

// AIModelsFilter selects AI Governance models. ProviderID and Model are
// required.
//
// @typescript-ignore AIModelsFilter
type AIModelsFilter struct {
	ProviderID uuid.UUID
	Model      string
}

func (f AIModelsFilter) asRequestOption() RequestOption {
	return func(r *http.Request) {
		q := r.URL.Query()
		q.Set("provider_id", f.ProviderID.String())
		q.Set("model", f.Model)
		r.URL.RawQuery = q.Encode()
	}
}

// CreateAIModel creates an AI Governance model in the organization, with its
// price and Coder Agents configurations.
func (c *ExperimentalClient) CreateAIModel(ctx context.Context, organization uuid.UUID, req CreateAIModelRequest) (AIModel, error) {
	res, err := c.Request(ctx, http.MethodPost,
		fmt.Sprintf("/api/experimental/organizations/%s/ai/models", organization.String()),
		req,
	)
	if err != nil {
		return AIModel{}, xerrors.Errorf("make request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return AIModel{}, ReadBodyAsError(res)
	}
	var model AIModel
	return model, ReadBodyAsJSON(res, &model)
}

// AIModels returns the organization's AI Governance models that match the
// filter.
func (c *ExperimentalClient) AIModels(ctx context.Context, organization uuid.UUID, filter AIModelsFilter) ([]AIModel, error) {
	res, err := c.Request(ctx, http.MethodGet,
		fmt.Sprintf("/api/experimental/organizations/%s/ai/models", organization.String()),
		nil,
		filter.asRequestOption(),
	)
	if err != nil {
		return nil, xerrors.Errorf("make request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var models []AIModel
	return models, ReadBodyAsJSON(res, &models)
}
