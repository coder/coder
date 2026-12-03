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
// in one organization. A model is listed when it has an AI Gateway model
// config, Coder Agents configurations, or both.
type AIModel struct {
	OrganizationID uuid.UUID       `json:"organization_id" format:"uuid"`
	Provider       AIModelProvider `json:"provider"`
	Model          string          `json:"model"`
	// GatewayConfig is the organization's AI Gateway model config. It is nil
	// when the model only has Coder Agents configurations.
	GatewayConfig *AIModelGatewayConfig `json:"gateway_config"`
	// PriceSource is where the price in effect for the model comes from.
	PriceSource AIModelEffectivePriceSource `json:"price_source"`
	// SiteWidePrice is the site-wide price for the provider's type, preferring
	// a custom price over the price book. It applies when the organization sets
	// no price, and it is nil when there is none.
	SiteWidePrice *AIModelTokenPrices `json:"site_wide_price"`
	// CoderAgentsConfigurations lists the Coder Agents configurations that use
	// the provider and model, limited to those the caller can read.
	CoderAgentsConfigurations []ChatModel `json:"coder_agents_configurations"`
}

// AIModelProvider summarizes the configured AI provider that serves an AI
// Governance model.
type AIModelProvider struct {
	ID uuid.UUID `json:"id" format:"uuid"`
	// Name is the provider's unique name.
	Name string `json:"name"`
	// DisplayName is empty when the provider has none.
	DisplayName string         `json:"display_name"`
	Type        AIProviderType `json:"type"`
	// Deleted is true when the provider is deleted. Its models stay listed.
	Deleted bool `json:"deleted"`
}

// AIModelGatewayConfig is an organization's AI Gateway model config for one
// AI Governance model.
type AIModelGatewayConfig struct {
	ID uuid.UUID `json:"id" format:"uuid"`
	// DisplayName is empty when the model has none.
	DisplayName string `json:"display_name"`
	// Price is the organization's price. When every price is nil, the
	// site-wide price applies.
	Price     AIModelTokenPrices `json:"price"`
	CreatedAt time.Time          `json:"created_at" format:"date-time"`
	UpdatedAt time.Time          `json:"updated_at" format:"date-time"`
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
	// AIModelEffectivePriceSourceOrganization is the organization's price in
	// its AI Gateway model config.
	AIModelEffectivePriceSourceOrganization AIModelEffectivePriceSource = "organization"
	// AIModelEffectivePriceSourceCustom is a site-wide price set through the
	// API.
	AIModelEffectivePriceSourceCustom AIModelEffectivePriceSource = "custom"
	// AIModelEffectivePriceSourceDefault is a site-wide price from the
	// embedded price book.
	AIModelEffectivePriceSourceDefault AIModelEffectivePriceSource = "default"
	// AIModelEffectivePriceSourceNone means the model has no price.
	AIModelEffectivePriceSourceNone AIModelEffectivePriceSource = "none"
)

// AIModelsFilter narrows the AI Governance models listed. ProviderID and
// Model select one model and must be set together. When both are zero, every
// model is listed.
//
// @typescript-ignore AIModelsFilter
type AIModelsFilter struct {
	ProviderID uuid.UUID
	Model      string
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
		r.URL.RawQuery = q.Encode()
	}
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
