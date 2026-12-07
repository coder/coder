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
// in one organization. Models are retired, never deleted, so anything that
// references a model keeps its meaning.
type AIModel struct {
	ID             uuid.UUID       `json:"id" format:"uuid"`
	OrganizationID uuid.UUID       `json:"organization_id" format:"uuid"`
	Provider       AIModelProvider `json:"provider"`
	Model          string          `json:"model"`
	// DisplayName is empty when the model has none.
	DisplayName string       `json:"display_name"`
	State       AIModelState `json:"state"`
	// OrgPriceID identifies the organization price in effect. It is nil when
	// the organization never set a price for the model.
	OrgPriceID *uuid.UUID `json:"org_price_id" format:"uuid"`
	// OrgPrice is the organization's price. When every price is nil, the
	// site-wide price applies.
	OrgPrice AIModelTokenPrices `json:"org_price"`
	// PriceSource is where the price in effect for the model comes from. It
	// is none when the provider is deleted, whatever prices are recorded.
	PriceSource AIModelEffectivePriceSource `json:"price_source"`
	// SiteWidePrice is the site-wide price for the provider's type, preferring
	// a custom price over the price book. It applies when the organization sets
	// no price, and it is nil when there is none.
	SiteWidePrice *AIModelTokenPrices `json:"site_wide_price"`
	// CoderAgentsConfigurations lists the Coder Agents configurations that
	// serve the model, limited to those the caller can read.
	CoderAgentsConfigurations []ChatModel `json:"coder_agents_configurations"`
	CreatedAt                 time.Time   `json:"created_at" format:"date-time"`
	UpdatedAt                 time.Time   `json:"updated_at" format:"date-time"`
}

// AIModelState is the lifecycle state of an AI Governance model.
type AIModelState string

const (
	// AIModelStateActive is a model in use. An organization has at most one
	// active model per provider and model identifier.
	AIModelStateActive AIModelState = "active"
	// AIModelStateRetired is a model kept for history.
	AIModelStateRetired AIModelState = "retired"
)

// AIModelProvider summarizes the configured AI provider that serves an AI
// Governance model.
type AIModelProvider struct {
	ID uuid.UUID `json:"id" format:"uuid"`
	// Name is unique among providers that are not deleted.
	Name string `json:"name"`
	// DisplayName is empty when the provider has none.
	DisplayName string         `json:"display_name"`
	Type        AIProviderType `json:"type"`
	// Deleted is true when the provider is deleted. Its models stay listed.
	Deleted bool `json:"deleted"`
}

// AIModelTokenPrices are a model's token prices, in integer micro-units per
// million tokens. A nil price is not set. A price is used as a whole: its nil
// prices are not filled in from a less specific price. 0 declares the token
// type free of charge.
type AIModelTokenPrices struct {
	InputPrice      *int64 `json:"input_price"`
	OutputPrice     *int64 `json:"output_price"`
	CacheReadPrice  *int64 `json:"cache_read_price"`
	CacheWritePrice *int64 `json:"cache_write_price"`
}

// AIModelEffectivePriceSource is where the price in effect for an AI
// Governance model comes from. It is distinct from AIModelPriceSource, which
// is where a stored site-wide price came from.
type AIModelEffectivePriceSource string

const (
	// AIModelEffectivePriceSourceOrganization is the organization's price.
	AIModelEffectivePriceSourceOrganization AIModelEffectivePriceSource = "organization"
	// AIModelEffectivePriceSourceCustom is a site-wide price set through the
	// API.
	AIModelEffectivePriceSourceCustom AIModelEffectivePriceSource = "custom"
	// AIModelEffectivePriceSourceDefault is a site-wide price from the
	// embedded price book.
	AIModelEffectivePriceSourceDefault AIModelEffectivePriceSource = "default"
	// AIModelEffectivePriceSourceNone means no price applies to the model,
	// either because none is set or because its provider is deleted.
	AIModelEffectivePriceSourceNone AIModelEffectivePriceSource = "none"
)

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

// AIModelsFilter narrows the AI Governance models listed. ProviderID and
// Model select one model and must be set together. State selects the
// lifecycle state, and the zero value lists active models.
//
// @typescript-ignore AIModelsFilter
type AIModelsFilter struct {
	ProviderID uuid.UUID
	Model      string
	State      AIModelState
}

func (f AIModelsFilter) asRequestOption() RequestOption {
	return func(r *http.Request) {
		q := r.URL.Query()
		if f.ProviderID != uuid.Nil {
			q.Set("provider_id", f.ProviderID.String())
		}
		if f.Model != "" {
			q.Set("model", f.Model)
		}
		if f.State != "" {
			q.Set("state", string(f.State))
		}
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

// AIModel returns one of the organization's AI Governance models, in any
// state.
func (c *ExperimentalClient) AIModel(ctx context.Context, organization, id uuid.UUID) (AIModel, error) {
	res, err := c.Request(ctx, http.MethodGet,
		fmt.Sprintf("/api/experimental/organizations/%s/ai/models/%s", organization.String(), id.String()),
		nil,
	)
	if err != nil {
		return AIModel{}, xerrors.Errorf("make request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AIModel{}, ReadBodyAsError(res)
	}
	var model AIModel
	return model, ReadBodyAsJSON(res, &model)
}
