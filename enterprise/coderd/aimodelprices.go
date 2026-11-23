package coderd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/aibridge/prices/pricebook"
	"github.com/coder/coder/v2/coderd/aibridge/prices/providers"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
)

// aiModelPriceSources lists the accepted source filters.
var aiModelPriceSources = []string{
	string(codersdk.AIModelPriceSourceFilterDefault),
	string(codersdk.AIModelPriceSourceFilterCustom),
	string(codersdk.AIModelPriceSourceFilterAll),
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary List AI model prices
// @ID list-ai-model-prices
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param provider query string false "Only return prices for this provider"
// @Param model query string false "Only return prices for this model"
// @Param source query string false "Only return prices from this source, or all to return every price a model holds" Enums(default,custom,all)
// @Success 200 {array} codersdk.AIModelPrice
// @Router /api/experimental/ai/model-prices [get]
// @x-apidocgen {"skip": true}
func (api *API) listAIModelPrices(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	provider := r.URL.Query().Get("provider")
	if provider != "" && !slices.Contains(providers.Supported, database.AIProviderType(provider)) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid AI model price provider.",
			Validations: []codersdk.ValidationError{{
				Field:  "provider",
				Detail: fmt.Sprintf("Provider %q is not supported. Supported providers: %s.", provider, strings.Join(providers.SupportedStrings(), ", ")),
			}},
		})
		return
	}

	// An absent source leaves the listing unfiltered.
	source := r.URL.Query().Get("source")
	if source != "" && !slices.Contains(aiModelPriceSources, source) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid AI model price source.",
			Validations: []codersdk.ValidationError{{
				Field:  "source",
				Detail: fmt.Sprintf("Source %q is not supported. Supported sources: %s.", source, strings.Join(aiModelPriceSources, ", ")),
			}},
		})
		return
	}

	dbPrices, err := api.Database.GetAIModelPrices(ctx, database.GetAIModelPricesParams{
		Provider: provider,
		Model:    r.URL.Query().Get("model"),
		Source:   source,
	})
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "list ai model prices", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	prices, err := db2sdk.AIModelPrices(dbPrices)
	if err != nil {
		api.Logger.Error(ctx, "convert ai model prices", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, prices)
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary Upsert AI model prices
// @ID upsert-ai-model-prices
// @Security CoderSessionToken
// @Accept json
// @Tags Enterprise
// @Param request body codersdk.UpsertAIModelPricesRequest true "Prices to set"
// @Success 204
// @Router /api/experimental/ai/model-prices [post]
// @x-apidocgen {"skip": true}
func (api *API) upsertAIModelPrices(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	r.Body = http.MaxBytesReader(rw, r.Body, codersdk.MaxAIModelPricesBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAIModelPricesBodyReadError(ctx, rw, err)
		return
	}
	var req codersdk.UpsertAIModelPricesRequest
	priceKeys, err := decodeAIModelPricesBody(body, &req)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Request body must be valid JSON.",
			Detail:  err.Error(),
		})
		return
	}

	// Validate the whole request before writing anything, so a single bad
	// price cannot leave the table half-updated.
	validations := validateAIModelPrices(req.Prices, priceKeys)
	if len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid AI model prices.",
			Validations: validations,
		})
		return
	}

	// The batch upsert reads the rows as a JSON array in the embedded price
	// seed's wire format.
	seed, err := json.Marshal(aiModelPriceSeed(req.Prices))
	if err != nil {
		api.Logger.Error(ctx, "marshal ai model prices", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	err = api.Database.UpsertAIModelPrices(ctx, database.UpsertAIModelPricesParams{
		Seed:   seed,
		Source: database.AIModelPriceSourceCustom,
	})
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		api.Logger.Error(ctx, "upsert ai model prices", slog.Error(err),
			slog.F("user_id", httpmw.APIKey(r).UserID),
			slog.F("count", len(req.Prices)),
		)
		httpapi.InternalServerError(rw, err)
		return
	}

	// Model prices feed cost reporting and budget enforcement, so record who
	// changed how many.
	// TODO(ssncferreira): replace with audit logging once ai_model_price is an
	// auditable resource (AIGOV-590).
	api.Logger.Info(ctx, "ai model prices updated",
		slog.F("user_id", httpmw.APIKey(r).UserID),
		slog.F("count", len(req.Prices)),
	)

	rw.WriteHeader(http.StatusNoContent)
}

// writeAIModelPricesBodyReadError writes the response for a request body that
// could not be read: 413 when it is over the size limit, 400 otherwise.
func writeAIModelPricesBodyReadError(ctx context.Context, rw http.ResponseWriter, err error) {
	if maxBytesErr, ok := errors.AsType[*http.MaxBytesError](err); ok {
		httpapi.Write(ctx, rw, http.StatusRequestEntityTooLarge, codersdk.Response{
			Message: "Request body too large.",
			Detail:  maxBytesErr.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
		Message: "Failed to read request body.",
		Detail:  err.Error(),
	})
}

// aiModelPriceKeys holds the JSON keys present in one model price, so that
// validation can tell {"input_price": null} (price unknown) apart from {}
// (price left out). Decoding into *int64 gives nil for both.
type aiModelPriceKeys map[string]json.RawMessage

// decodeAIModelPricesBody decodes a site-wide upsert body into req, and returns
// the keys present in each element of its prices array, in the same order.
func decodeAIModelPricesBody(body []byte, req *codersdk.UpsertAIModelPricesRequest) ([]aiModelPriceKeys, error) {
	if err := json.Unmarshal(body, req); err != nil {
		return nil, xerrors.Errorf("decode prices: %w", err)
	}
	var keys struct {
		Prices []aiModelPriceKeys `json:"prices"`
	}
	if err := json.Unmarshal(body, &keys); err != nil {
		return nil, xerrors.Errorf("decode price keys: %w", err)
	}
	return keys.Prices, nil
}

// modelKey identifies a priced model.
type modelKey struct {
	provider string
	model    string
}

// validateAIModelPrices reports every problem with the requested prices: a
// supported provider, a model, all four price keys, non-negative prices with
// at least one set, positive and strictly ascending tier thresholds, and no
// repeated model. The 1h price and tiers are optional.
func validateAIModelPrices(requested []codersdk.AIModelPriceUpsert, keys []aiModelPriceKeys) []codersdk.ValidationError {
	if len(requested) == 0 {
		return []codersdk.ValidationError{{
			Field:  "prices",
			Detail: "At least one model price is required.",
		}}
	}

	supportedProviders := strings.Join(providers.SupportedStrings(), ", ")
	seen := make(map[modelKey]struct{}, len(requested))
	var validations []codersdk.ValidationError

	for i, price := range requested {
		field := fmt.Sprintf("prices[%d]", i)

		// Provider and model identify the row, so report them first.
		switch {
		case price.Provider == "":
			validations = append(validations, codersdk.ValidationError{
				Field:  field + ".provider",
				Detail: fmt.Sprintf("Provider is required. Supported providers: %s.", supportedProviders),
			})
		case !slices.Contains(providers.Supported, database.AIProviderType(price.Provider)):
			validations = append(validations, codersdk.ValidationError{
				Field:  field + ".provider",
				Detail: fmt.Sprintf("Provider %q is not supported. Supported providers: %s.", price.Provider, supportedProviders),
			})
		}
		if price.Model == "" {
			validations = append(validations, codersdk.ValidationError{
				Field:  field + ".model",
				Detail: "Model is required.",
			})
		}
		validations = append(validations, validateAIModelPriceValues(field, keysAt(keys, i), aiModelTokenPrices{
			Input:      price.InputPrice,
			Output:     price.OutputPrice,
			CacheRead:  price.CacheReadPrice,
			CacheWrite: price.CacheWritePrice,
		})...)
		validations = append(validations, validateOptionalAIModelPrices(field, price)...)

		key := modelKey{provider: price.Provider, model: price.Model}
		if _, duplicate := seen[key]; duplicate {
			validations = append(validations, codersdk.ValidationError{
				Field:  field,
				Detail: fmt.Sprintf("%s/%s appears more than once.", price.Provider, price.Model),
			})
		}
		seen[key] = struct{}{}
	}

	return validations
}

// keysAt returns the keys present in the i-th requested price. Both are
// decoded from the same body, so the index always exists. It is
// bounds-checked anyway rather than risk a panic.
func keysAt(keys []aiModelPriceKeys, i int) aiModelPriceKeys {
	if i < len(keys) {
		return keys[i]
	}
	return nil
}

// aiModelTokenPrices holds the four token prices of one model price. Fields are
// set by name, so prices cannot be passed in the wrong order.
type aiModelTokenPrices struct {
	Input      *int64
	Output     *int64
	CacheRead  *int64
	CacheWrite *int64
}

// validateAIModelPriceValues reports problems with the four prices of one
// model price: every price key present, no negative price, and at least one
// price set. field is where the model price sits in the request, such as
// "prices[0]", and prefixes each reported field.
func validateAIModelPriceValues(field string, keys aiModelPriceKeys, prices aiModelTokenPrices) []codersdk.ValidationError {
	named := []struct {
		name  string
		value *int64
	}{
		{"input_price", prices.Input},
		{"output_price", prices.Output},
		{"cache_read_price", prices.CacheRead},
		{"cache_write_price", prices.CacheWrite},
	}

	var validations []codersdk.ValidationError
	var present, populated int
	for _, p := range named {
		if _, ok := keys[p.name]; ok {
			present++
		}
		if p.value == nil {
			continue
		}
		populated++
		if *p.value < 0 {
			validations = append(validations, codersdk.ValidationError{
				Field:  field + "." + p.name,
				Detail: "Price must not be negative.",
			})
		}
	}

	// An upsert sets all four columns, so an absent key would clear that
	// price rather than leave it alone.
	if present > 0 && present < len(named) {
		for _, p := range named {
			if _, ok := keys[p.name]; ok {
				continue
			}
			validations = append(validations, codersdk.ValidationError{
				Field:  field + "." + p.name,
				Detail: "Price is required. Use 'null' for a price that is not known.",
			})
		}
	}

	// An all-null price creates a row that computes zero cost, so the model
	// stops counting as unpriced without being priced. The price book skips
	// such models rather than seeding a row for them.
	if populated == 0 {
		validations = append(validations, codersdk.ValidationError{
			Field:  field,
			Detail: "At least one price must be set. Use 0 to declare a model free of charge.",
		})
	}

	return validations
}

// EXPERIMENTAL: this endpoint is experimental and is subject to change.
//
// @Summary List organization unpriced AI models
// @Description Returns one page of the requested models, for each provider, with token usage recorded without a price in the organization over the period, most unpriced tokens first. Only models without a price now are returned. A model has a price when it has a site-wide price for the provider's type or an organization price for the provider. Usage is attributed to the organization through its effective group.
// @Description The optional period_start and period_end query parameters bound the period and are interpreted as UTC. They must be provided together and span at most 31 days. When both are omitted, the current budget period is used.
// @Description The response carries the number of models over every page.
// @Description Unknown query parameters are rejected.
// @ID list-organization-unpriced-ai-models
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param organization path string true "Organization ID" format(uuid)
// @Param period_start query string false "Inclusive lower bound (RFC3339)" format(date-time)
// @Param period_end query string false "Exclusive upper bound (RFC3339)" format(date-time)
// @Param limit query int false "Page size (default 10, maximum 100)"
// @Param offset query int false "Page offset"
// @Success 200 {object} codersdk.UnpricedAIModels
// @Router /api/experimental/organizations/{organization}/ai/model-prices/unpriced [get]
// @x-apidocgen {"skip": true}
func (api *API) organizationUnpricedAIModels(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org := httpmw.OrganizationParam(r)
	logger := api.Logger.With(slog.F("organization_id", org.ID))

	// dbauthz enforces the same read on the organization's prices, but checking
	// here first answers with 403 instead of an internal error.
	if !api.Authorize(r, policy.ActionRead, rbac.ResourceAIModelConfig.InOrg(org.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	parser := httpapi.NewQueryParamParser()
	page := parseOrganizationAISpendPage(parser, r.URL.Query())
	period, ok := api.aiSpendRetainedPeriod(ctx, rw, r, parser)
	if !ok {
		return
	}
	logger = logger.With(
		slog.F("period_start", period.start),
		slog.F("period_end", period.end),
	)

	params := database.GetUnpricedAIModelsParams{
		OrganizationID:     uuid.NullUUID{UUID: org.ID, Valid: true},
		PeriodStart:        period.start,
		PeriodEnd:          period.end,
		PriceableProviders: providers.SupportedStrings(),
		// #nosec G115 - The limit is capped at maxOrganizationAISpendLimit.
		LimitOpt: int32(page.Limit),
		// #nosec G115 - The offset is parsed as a positive int32.
		OffsetOpt: int32(page.Offset),
	}
	rows, err := api.Database.GetUnpricedAIModels(ctx, params)
	if err != nil {
		logger.Error(ctx, "failed to list unpriced AI models", slog.Error(err))
		httpapi.InternalServerError(rw, err)
		return
	}
	// Every row carries the count, so a page past the last model has no row to
	// carry it. Read it from the first page instead.
	counted := rows
	if len(rows) == 0 && page.Offset > 0 {
		params.LimitOpt, params.OffsetOpt = 1, 0
		counted, err = api.Database.GetUnpricedAIModels(ctx, params)
		if err != nil {
			logger.Error(ctx, "failed to count unpriced AI models", slog.Error(err))
			httpapi.InternalServerError(rw, err)
			return
		}
	}

	resp := codersdk.UnpricedAIModels{
		AISpendPeriodWindow: codersdk.AISpendPeriodWindow{PeriodStart: period.start, PeriodEnd: period.end},
		Models:              slice.List(rows, db2sdk.UnpricedAIModel),
	}
	if len(counted) > 0 {
		resp.Count = counted[0].Count
	}
	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// aiModelPriceSeed converts requested prices to price book rows, the format
// the batch upsert reads, so the request's flat 1h cache write price and tiers
// are stored as pricing_extras.
func aiModelPriceSeed(requested []codersdk.AIModelPriceUpsert) []pricebook.Row {
	rows := make([]pricebook.Row, 0, len(requested))
	for _, price := range requested {
		tiers := make([]pricebook.Tier, 0, len(price.Tiers))
		for _, tier := range price.Tiers {
			tiers = append(tiers, pricebook.Tier{
				ThresholdTokens: tier.ThresholdTokens,
				Prices: pricebook.TierPrices{
					Input:        tier.InputPrice,
					Output:       tier.OutputPrice,
					CacheRead:    tier.CacheReadPrice,
					CacheWrite:   tier.CacheWritePrice,
					CacheWrite1h: tier.CacheWrite1hPrice,
				},
			})
		}
		rows = append(rows, pricebook.Row{
			Provider:        price.Provider,
			Model:           price.Model,
			InputPrice:      price.InputPrice,
			OutputPrice:     price.OutputPrice,
			CacheReadPrice:  price.CacheReadPrice,
			CacheWritePrice: price.CacheWritePrice,
			PricingExtras:   pricebook.NewPricingExtras(price.CacheWrite1hPrice, tiers),
		})
	}
	return rows
}

// The cost calculation reads tiers in threshold order, so the request must
// list them that way.
func validateOptionalAIModelPrices(field string, price codersdk.AIModelPriceUpsert) []codersdk.ValidationError {
	var validations []codersdk.ValidationError
	negative := func(name string, value *int64) {
		if value != nil && *value < 0 {
			validations = append(validations, codersdk.ValidationError{
				Field:  name,
				Detail: "Price must not be negative.",
			})
		}
	}
	negative(field+".cache_write_1h_price", price.CacheWrite1hPrice)
	for j, tier := range price.Tiers {
		tierField := fmt.Sprintf("%s.tiers[%d]", field, j)
		switch {
		case tier.ThresholdTokens <= 0:
			validations = append(validations, codersdk.ValidationError{
				Field:  tierField + ".threshold_tokens",
				Detail: "Threshold must be positive.",
			})
		case j > 0 && tier.ThresholdTokens <= price.Tiers[j-1].ThresholdTokens:
			validations = append(validations, codersdk.ValidationError{
				Field:  tierField + ".threshold_tokens",
				Detail: "Tier thresholds must be strictly ascending.",
			})
		}
		negative(tierField+".input_price", tier.InputPrice)
		negative(tierField+".output_price", tier.OutputPrice)
		negative(tierField+".cache_read_price", tier.CacheReadPrice)
		negative(tierField+".cache_write_price", tier.CacheWritePrice)
		negative(tierField+".cache_write_1h_price", tier.CacheWrite1hPrice)
	}
	return validations
}
