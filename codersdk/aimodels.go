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
	// OrgPriceID identifies the organization's latest price row. It is nil
	// when the organization never set a price for the model, and it stays set
	// after the price is cleared, so read PriceSource to tell whether the
	// organization price applies.
	OrgPriceID *uuid.UUID `json:"org_price_id" format:"uuid"`
	// OrgPrice is the organization's latest recorded price. Read PriceSource
	// to tell whether it applies.
	OrgPrice AIModelTokenPrices `json:"org_price"`
	// PriceSource is where the price in effect for the model comes from. It
	// is none when the provider is deleted, whatever prices are recorded. A
	// retired model's organization price does not apply, so its source is the
	// site-wide price, or none.
	PriceSource AIModelEffectivePriceSource `json:"price_source"`
	// SiteWidePrice is the site-wide price for the provider's type, preferring
	// a custom price over the price book. It is nil when there is none. Read
	// PriceSource to tell whether it applies.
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
	// DisplayName is the provider's display name, or its name when it has
	// none.
	DisplayName string         `json:"display_name"`
	Type        AIProviderType `json:"type"`
	// Deleted is true when the provider is deleted. Its models stay listed
	// only while a Coder Agents configuration serves them.
	Deleted bool `json:"deleted"`
	// Enabled is false when the provider is disabled. Its models stay listed.
	Enabled bool `json:"enabled"`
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

// AIModelsFilter narrows the active AI Governance models listed. ProviderID
// and Model select one model and must be set together.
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

// AIModels returns the organization's active AI Governance models that match
// the filter.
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
// state. As in the list, a model whose provider is deleted is not found
// unless a live Coder Agents configuration still serves it.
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

// SetAIModelOrgPrice sets the organization's price for one of its active AI
// Governance models, and returns the model. At least one price must be set.
func (c *ExperimentalClient) SetAIModelOrgPrice(ctx context.Context, organization, id uuid.UUID, prices AIModelTokenPrices) (AIModel, error) {
	return c.changeAIModelOrgPrice(ctx, http.MethodPut, organization, id, prices)
}

// DeleteAIModelOrgPrice removes the organization's price for one of its
// active AI Governance models, so the site-wide price applies, and returns
// the model.
func (c *ExperimentalClient) DeleteAIModelOrgPrice(ctx context.Context, organization, id uuid.UUID) (AIModel, error) {
	return c.changeAIModelOrgPrice(ctx, http.MethodDelete, organization, id, nil)
}

func (c *ExperimentalClient) changeAIModelOrgPrice(ctx context.Context, method string, organization, id uuid.UUID, body any) (AIModel, error) {
	res, err := c.Request(ctx, method,
		fmt.Sprintf("/api/experimental/organizations/%s/ai/models/%s/price", organization.String(), id.String()),
		body,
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
