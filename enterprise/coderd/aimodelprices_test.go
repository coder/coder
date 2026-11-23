package coderd_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
	"github.com/coder/serpent"
)

// setupAIModelPricesTest returns a client entitled to manage model prices.
func setupAIModelPricesTest(t *testing.T) (*codersdk.Client, codersdk.CreateFirstUserResponse) {
	t.Helper()

	return coderdenttest.New(t, &coderdenttest.Options{
		Options: &coderdtest.Options{SeedAIModelPrices: true},
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{
				codersdk.FeatureTemplateRBAC: 1,
				codersdk.FeatureAIBridge:     1,
			},
		},
	})
}

func newAIModelPrice(provider, model string, input int64) codersdk.AIModelPriceUpsert {
	return codersdk.AIModelPriceUpsert{
		Provider:   provider,
		Model:      model,
		InputPrice: &input,
	}
}

func TestUpsertAIModelPrices(t *testing.T) {
	t.Parallel()

	t.Run("LicenseEntitlement", func(t *testing.T) {
		t.Parallel()

		// Given: a deployment without the AI Bridge feature.
		ownerClient, _ := coderdenttest.New(t, &coderdenttest.Options{
			LicenseOptions: &coderdenttest.LicenseOptions{
				Features: license.Features{},
			},
		})
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: an owner sets a price for anthropic/my-model.
		//nolint:gocritic // Managing AI model prices is owner-only.
		err := codersdk.NewExperimentalClient(ownerClient).UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{newAIModelPrice("anthropic", "my-model", 100)},
		})

		// Then: RequireFeatureMW rejects it as a Premium feature.
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusForbidden, sdkErr.StatusCode())
		require.Contains(t, sdkErr.Message, "Premium feature")
	})
	t.Run("Forbidden", func(t *testing.T) {
		t.Parallel()

		// Given: a member without ai_model_price:update.
		ownerClient, owner := setupAIModelPricesTest(t)
		memberClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: they set a price for anthropic/my-model.
		err := codersdk.NewExperimentalClient(memberClient).UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{newAIModelPrice("anthropic", "my-model", 100)},
		})

		// Then: the request is forbidden by ai_model_price:update.
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusForbidden, sdkErr.StatusCode())
	})

	t.Run("RejectsAnOversizedBody", func(t *testing.T) {
		t.Parallel()

		// Given: an entitled deployment and a body over the size cap.
		ownerClient, _ := setupAIModelPricesTest(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		body := fmt.Sprintf(`{"prices":[{"provider":"anthropic","model":%q}]}`,
			strings.Repeat("a", codersdk.MaxAIModelPricesBytes))

		// When: the body is sent.
		//nolint:gocritic // Managing AI model prices is owner-only.
		res, err := ownerClient.Request(ctx, http.MethodPost,
			"/api/experimental/ai/model-prices", json.RawMessage(body))
		require.NoError(t, err)
		defer res.Body.Close()

		// Then: it is rejected before the body is decoded.
		require.Equal(t, http.StatusRequestEntityTooLarge, res.StatusCode)
	})

	t.Run("RejectsMalformedBody", func(t *testing.T) {
		t.Parallel()

		// Given: an entitled deployment.
		ownerClient, _ := setupAIModelPricesTest(t)

		tests := []struct {
			name       string
			body       string
			wantDetail string
		}{
			{
				name:       "NotAnArray",
				body:       `{"prices": "not-an-array"}`,
				wantDetail: "cannot unmarshal string",
			},
			{
				name:       "WrongFieldType",
				body:       `{"prices":[{"provider":"anthropic","model":"my-model","input_price":"abc","output_price":null,"cache_read_price":null,"cache_write_price":null}]}`,
				wantDetail: "input_price",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				// When: the body is sent. json.RawMessage marshals verbatim, so
				// it reaches the handler unchanged.
				//nolint:gocritic // Managing AI model prices is owner-only.
				res, err := ownerClient.Request(ctx, http.MethodPost,
					"/api/experimental/ai/model-prices", json.RawMessage(tt.body))
				require.NoError(t, err)
				defer res.Body.Close()

				// Then: the detail names the problem, since both decodes report
				// the same message.
				require.Equal(t, http.StatusBadRequest, res.StatusCode)
				var sdkErr *codersdk.Error
				require.ErrorAs(t, codersdk.ReadBodyAsError(res), &sdkErr)
				require.Equal(t, "Request body must be valid JSON.", sdkErr.Message)
				require.Contains(t, sdkErr.Detail, tt.wantDetail)
			})
		}
	})

	t.Run("RejectsInvalidPrices", func(t *testing.T) {
		t.Parallel()

		// Given: an entitled deployment.
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: an entry carries an empty model name.
		//nolint:gocritic // Managing AI model prices is owner-only.
		err := exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{newAIModelPrice("anthropic", "", 100)},
		})

		// Then: a 400 comes back naming the fields that failed.
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
		require.Equal(t, "Invalid AI model prices.", sdkErr.Message)
		require.NotEmpty(t, sdkErr.Validations)
	})

	// A rejected request must leave the table untouched, so a large document
	// cannot be applied halfway.
	t.Run("WritesNothingWhenAnyEntryIsInvalid", func(t *testing.T) {
		t.Parallel()

		// Given: the prices already stored.
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		ctx := testutil.Context(t, testutil.WaitLong)

		//nolint:gocritic // Managing AI model prices is owner-only.
		before, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{})
		require.NoError(t, err)

		// When: a document holds a valid good-model ahead of an entry with an
		// empty model name.
		err = exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{
				newAIModelPrice("anthropic", "good-model", 100),
				newAIModelPrice("anthropic", "", 100),
			},
		})
		require.Error(t, err)

		// Then: good-model is not written either, so the row count is unchanged.
		after, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{})
		require.NoError(t, err)
		require.Len(t, after, len(before), "no price should have been written")
	})

	t.Run("SetsPrices", func(t *testing.T) {
		t.Parallel()

		// Given: anthropic/my-model, which the price book does not cover.
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: it is priced with an input price only.
		//nolint:gocritic // Managing AI model prices is owner-only.
		require.NoError(t, exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{newAIModelPrice("anthropic", "my-model", 3_000_000)},
		}))

		// Then: the input price is stored and the other three are null.
		prices, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{
			Provider: "anthropic",
			Model:    "my-model",
		})
		require.NoError(t, err)
		require.Len(t, prices, 1)
		require.Equal(t, int64(3_000_000), *prices[0].InputPrice)
		require.Nil(t, prices[0].OutputPrice)
		require.Nil(t, prices[0].CacheReadPrice)
		require.Nil(t, prices[0].CacheWritePrice)
	})

	t.Run("SetsCacheWrite1hPriceAndTiers", func(t *testing.T) {
		t.Parallel()

		// Given: anthropic/my-model, which the price book does not cover.
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: it is priced with a 1h cache write price and a tier.
		price := newAIModelPrice("anthropic", "my-model", 3_000_000)
		price.CacheWrite1hPrice = ptr.Ref(int64(6_000_000))
		tiers := []codersdk.AIModelPriceTier{{
			ThresholdTokens:   200_000,
			InputPrice:        ptr.Ref(int64(6_000_000)),
			CacheWrite1hPrice: ptr.Ref(int64(12_000_000)),
		}}
		price.Tiers = tiers
		//nolint:gocritic // Managing AI model prices is owner-only.
		require.NoError(t, exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{price},
		}))

		// Then: both are listed back.
		prices, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{Provider: "anthropic", Model: "my-model"})
		require.NoError(t, err)
		require.Len(t, prices, 1)
		require.Equal(t, int64(6_000_000), *prices[0].CacheWrite1hPrice)
		require.Equal(t, tiers, prices[0].Tiers)

		// When: the model is priced again without them.
		require.NoError(t, exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{newAIModelPrice("anthropic", "my-model", 3_000_000)},
		}))

		// Then: both are cleared, and tiers list as empty rather than null.
		prices, err = exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{Provider: "anthropic", Model: "my-model"})
		require.NoError(t, err)
		require.Len(t, prices, 1)
		require.Nil(t, prices[0].CacheWrite1hPrice)
		require.NotNil(t, prices[0].Tiers)
		require.Empty(t, prices[0].Tiers)
	})

	t.Run("UpdatesAPriceItSet", func(t *testing.T) {
		t.Parallel()

		// Given: anthropic/my-model priced at 100 through this endpoint.
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		ctx := testutil.Context(t, testutil.WaitLong)

		//nolint:gocritic // Managing AI model prices is owner-only.
		require.NoError(t, exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{newAIModelPrice("anthropic", "my-model", 100)},
		}))

		// When: the same model is priced again at 200.
		require.NoError(t, exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{newAIModelPrice("anthropic", "my-model", 200)},
		}))

		// Then: the row is updated to 200.
		prices, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{
			Provider: "anthropic",
			Model:    "my-model",
		})
		require.NoError(t, err)
		require.Len(t, prices, 1)
		require.Equal(t, int64(200), *prices[0].InputPrice)
	})

	// anthropic/claude-opus-5 is covered by the seeded price book, so these
	// write over a price Coder ships.
	t.Run("OverridesAPriceBookModel", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name  string
			price codersdk.AIModelPriceUpsert
			want  codersdk.AIModelPrice
		}{
			{
				name: "ReplacesEveryPrice",
				price: codersdk.AIModelPriceUpsert{
					Provider: "anthropic", Model: "claude-opus-5",
					InputPrice:      ptr.Ref(int64(100)),
					OutputPrice:     ptr.Ref(int64(200)),
					CacheReadPrice:  ptr.Ref(int64(300)),
					CacheWritePrice: ptr.Ref(int64(400)),
				},
				want: codersdk.AIModelPrice{
					InputPrice:      ptr.Ref(int64(100)),
					OutputPrice:     ptr.Ref(int64(200)),
					CacheReadPrice:  ptr.Ref(int64(300)),
					CacheWritePrice: ptr.Ref(int64(400)),
				},
			},
			{
				name:  "StoresNullPricesAsNull",
				price: newAIModelPrice("anthropic", "claude-opus-5", 100),
				want: codersdk.AIModelPrice{
					InputPrice:      ptr.Ref(int64(100)),
					OutputPrice:     nil,
					CacheReadPrice:  nil,
					CacheWritePrice: nil,
				},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				// Given: a deployment holding the book's price for the model.
				ownerClient, _ := setupAIModelPricesTest(t)
				exp := codersdk.NewExperimentalClient(ownerClient)
				ctx := testutil.Context(t, testutil.WaitLong)

				//nolint:gocritic // Managing AI model prices is owner-only.
				seeded, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{
					Provider: "anthropic", Model: "claude-opus-5",
				})
				require.NoError(t, err)
				require.Len(t, seeded, 1)
				require.NotEqual(t, int64(100), *seeded[0].InputPrice)

				// When: it is priced through the endpoint.
				require.NoError(t, exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
					Prices: []codersdk.AIModelPriceUpsert{tt.price},
				}))

				// Then: the request is the price in effect, and nothing carries
				// over from the book.
				prices, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{
					Provider: "anthropic", Model: "claude-opus-5",
				})
				require.NoError(t, err)
				require.Len(t, prices, 1)
				require.Equal(t, tt.want.InputPrice, prices[0].InputPrice)
				require.Equal(t, tt.want.OutputPrice, prices[0].OutputPrice)
				require.Equal(t, tt.want.CacheReadPrice, prices[0].CacheReadPrice)
				require.Equal(t, tt.want.CacheWritePrice, prices[0].CacheWritePrice)
			})
		}
	})

	t.Run("StoresAModelNameWithASeparator", func(t *testing.T) {
		t.Parallel()

		// Given: an openrouter model whose ID carries a "/".
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: it is priced.
		//nolint:gocritic // Managing AI model prices is owner-only.
		require.NoError(t, exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{
				newAIModelPrice("openrouter", "anthropic/my-model", 100),
			},
		}))

		// Then: the row is stored under the full model name, and filtering on
		// it round-trips through the query parameter.
		prices, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{
			Provider: "openrouter", Model: "anthropic/my-model",
		})
		require.NoError(t, err)
		require.Len(t, prices, 1)
		require.Equal(t, "openrouter", prices[0].Provider)
		require.Equal(t, "anthropic/my-model", prices[0].Model)
		require.Equal(t, int64(100), *prices[0].InputPrice)
	})
}

func TestListAIModelPrices(t *testing.T) {
	t.Parallel()

	t.Run("ReturnsPriceBook", func(t *testing.T) {
		t.Parallel()

		// Given: a deployment seeded with the embedded price book at startup.
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: the prices are listed.
		//nolint:gocritic // Reading AI model prices is owner-only.
		prices, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{})
		require.NoError(t, err)
		require.NotEmpty(t, prices, "the embedded price book is seeded at startup")

		// Then: a model the book covers comes back with all four prices.
		seeded, err := exp.ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{
			Provider: "anthropic", Model: "claude-opus-5",
		})
		require.NoError(t, err)
		require.Len(t, seeded, 1)
		require.Equal(t, int64(5_000_000), *seeded[0].InputPrice)
		require.Equal(t, int64(25_000_000), *seeded[0].OutputPrice)
		require.Equal(t, int64(500_000), *seeded[0].CacheReadPrice)
		require.Equal(t, int64(6_250_000), *seeded[0].CacheWritePrice)
	})

	t.Run("RejectsUnsupportedProvider", func(t *testing.T) {
		t.Parallel()

		// Given: an entitled deployment.
		ownerClient, _ := setupAIModelPricesTest(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: the prices are listed with an unsupported provider type.
		//nolint:gocritic // Reading AI model prices is owner-only.
		_, err := codersdk.NewExperimentalClient(ownerClient).ListAIModelPrices(ctx,
			codersdk.AIModelPricesFilter{Provider: "unknown-provider"})

		// Then: a 400 comes back naming the field and supported provider types.
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
		require.Equal(t, "Invalid AI model price provider.", sdkErr.Message)
		require.Len(t, sdkErr.Validations, 1)
		require.Equal(t, "provider", sdkErr.Validations[0].Field)
		require.Equal(t, `Provider "unknown-provider" is not supported. Supported providers: anthropic, azure, bedrock, copilot, google, openai, openrouter, vercel.`, sdkErr.Validations[0].Detail)
	})

	t.Run("RejectsOpenAICompat", func(t *testing.T) {
		t.Parallel()

		// Given: an entitled deployment.
		ownerClient, _ := setupAIModelPricesTest(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: the prices are listed filtered by the openai-compat provider,
		// which is a generic passthrough excluded from model pricing.
		//nolint:gocritic // Reading AI model prices is owner-only.
		_, err := codersdk.NewExperimentalClient(ownerClient).ListAIModelPrices(ctx,
			codersdk.AIModelPricesFilter{Provider: "openai-compat"})

		// Then: a 400 comes back naming the field and supported provider types.
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
		require.Equal(t, "Invalid AI model price provider.", sdkErr.Message)
		require.Len(t, sdkErr.Validations, 1)
		require.Equal(t, "provider", sdkErr.Validations[0].Field)
		require.Equal(t, `Provider "openai-compat" is not supported. Supported providers: anthropic, azure, bedrock, copilot, google, openai, openrouter, vercel.`, sdkErr.Validations[0].Detail)
	})

	t.Run("RejectsAnUnknownSource", func(t *testing.T) {
		t.Parallel()

		// Given: an entitled deployment.
		ownerClient, _ := setupAIModelPricesTest(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: the prices are listed with a source outside the enum.
		//nolint:gocritic // Reading AI model prices is owner-only.
		_, err := codersdk.NewExperimentalClient(ownerClient).ListAIModelPrices(ctx,
			codersdk.AIModelPricesFilter{Source: "seeded"})

		// Then: a 400 comes back naming the field.
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
		require.Equal(t, "Invalid AI model price source.", sdkErr.Message)
		require.Len(t, sdkErr.Validations, 1)
		require.Equal(t, "source", sdkErr.Validations[0].Field)
	})

	t.Run("BySourceAllReportsEveryRow", func(t *testing.T) {
		t.Parallel()

		// Given: anthropic/claude-opus-5 priced by the seeded book and then
		// overridden, so it carries a row under each source.
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		ctx := testutil.Context(t, testutil.WaitLong)

		filter := codersdk.AIModelPricesFilter{Provider: "anthropic", Model: "claude-opus-5"}

		// The book's row is captured rather than hardcoded, so the assertion
		// survives a price book update.
		//nolint:gocritic // Managing AI model prices is owner-only.
		seeded, err := exp.ListAIModelPrices(ctx, filter)
		require.NoError(t, err)
		require.Len(t, seeded, 1)

		require.NoError(t, exp.UpsertAIModelPrices(ctx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{
				newAIModelPrice("anthropic", "claude-opus-5", 100),
			},
		}))

		// When: the model is listed under every source.
		filter.Source = codersdk.AIModelPriceSourceFilterAll
		prices, err := exp.ListAIModelPrices(ctx, filter)
		require.NoError(t, err)

		// Then: both rows come back, the custom price ahead of the book's. The
		// request set an input price only, so the other three are null.
		require.Len(t, prices, 2)
		require.Equal(t, codersdk.AIModelPriceSourceCustom, prices[0].Source)
		require.Equal(t, int64(100), *prices[0].InputPrice)
		require.Nil(t, prices[0].OutputPrice)
		require.Nil(t, prices[0].CacheReadPrice)
		require.Nil(t, prices[0].CacheWritePrice)
		require.Equal(t, seeded[0], prices[1])
	})

	t.Run("Filters", func(t *testing.T) {
		t.Parallel()

		// Given: two anthropic models, an openai model sharing a name with one
		// of them, and claude-opus-5, which the price book also carries. The
		// endpoint records every price it writes as custom, so only
		// claude-opus-5 holds a default price too.
		ownerClient, _ := setupAIModelPricesTest(t)
		exp := codersdk.NewExperimentalClient(ownerClient)
		setupCtx := testutil.Context(t, testutil.WaitLong)

		//nolint:gocritic // Managing AI model prices is owner-only.
		require.NoError(t, exp.UpsertAIModelPrices(setupCtx, codersdk.UpsertAIModelPricesRequest{
			Prices: []codersdk.AIModelPriceUpsert{
				newAIModelPrice("anthropic", "model-a", 1),
				newAIModelPrice("anthropic", "model-b", 2),
				{Provider: "openai", Model: "model-a", InputPrice: ptr.Ref(int64(3))},
				newAIModelPrice("anthropic", "claude-opus-5", 4),
			},
		}))

		tests := []struct {
			name   string
			filter codersdk.AIModelPricesFilter
			want   []string
		}{
			{
				name:   "NoFilter",
				filter: codersdk.AIModelPricesFilter{},
				want:   []string{"anthropic/model-a", "anthropic/model-b", "openai/model-a"},
			},
			{
				name:   "ByProvider",
				filter: codersdk.AIModelPricesFilter{Provider: "anthropic"},
				want:   []string{"anthropic/model-a", "anthropic/model-b"},
			},
			{
				name:   "ByModelSpansProviders",
				filter: codersdk.AIModelPricesFilter{Model: "model-a"},
				want:   []string{"anthropic/model-a", "openai/model-a"},
			},
			{
				name:   "ByProviderAndModel",
				filter: codersdk.AIModelPricesFilter{Provider: "anthropic", Model: "model-a"},
				want:   []string{"anthropic/model-a"},
			},
			{
				// The override is skipped, leaving the price book's row.
				name: "BySourceDefault",
				filter: codersdk.AIModelPricesFilter{
					Model:  "claude-opus-5",
					Source: codersdk.AIModelPriceSourceFilterDefault,
				},
				want: []string{"anthropic/claude-opus-5"},
			},
			{
				// The price book does not carry model-a, so filtering to it
				// leaves nothing.
				name: "BySourceDefaultMatchesNothing",
				filter: codersdk.AIModelPricesFilter{
					Model:  "model-a",
					Source: codersdk.AIModelPriceSourceFilterDefault,
				},
				want: nil,
			},
			{
				// These are the only prices set through the endpoint. The rest
				// of the table is the seeded price book.
				name:   "BySourceCustom",
				filter: codersdk.AIModelPricesFilter{Source: codersdk.AIModelPriceSourceFilterCustom},
				want: []string{
					"anthropic/claude-opus-5", "anthropic/model-a",
					"anthropic/model-b", "openai/model-a",
				},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				// When: the prices are listed with the filter.
				prices, err := exp.ListAIModelPrices(ctx, tt.filter)
				require.NoError(t, err)

				// Then: the expected models come back, and nothing outside the
				// filter does.
				got := make([]string, 0, len(prices))
				for _, price := range prices {
					got = append(got, price.Provider+"/"+price.Model)
					if tt.filter.Provider != "" {
						require.Equal(t, tt.filter.Provider, price.Provider)
					}
					if tt.filter.Model != "" {
						require.Equal(t, tt.filter.Model, price.Model)
					}
				}
				if len(tt.want) == 0 {
					require.Empty(t, got)
					return
				}
				require.Subset(t, got, tt.want)
			})
		}
	})

	t.Run("Forbidden", func(t *testing.T) {
		t.Parallel()

		// Given: a member without ai_model_price:read.
		ownerClient, owner := setupAIModelPricesTest(t)
		memberClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.RoleMember())
		ctx := testutil.Context(t, testutil.WaitLong)

		// When: they list the prices.
		_, err := codersdk.NewExperimentalClient(memberClient).ListAIModelPrices(ctx, codersdk.AIModelPricesFilter{})

		// Then: the request is forbidden by ai_model_price:read.
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusForbidden, sdkErr.StatusCode())
	})
}

func TestOrganizationUnpricedAIModels(t *testing.T) {
	t.Parallel()

	// Use fixed dates to keep every subtest deterministic.
	now := time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC)
	inMonth := time.Date(2026, time.March, 10, 8, 0, 0, 0, time.UTC)
	monthStart := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	monthEnd := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)

	clock := quartz.NewMock(t)
	clock.Set(now)
	db, ps := dbtestutil.NewDB(t)
	dv := coderdtest.DeploymentValues(t)
	dv.AI.BridgeConfig.Enabled = serpent.Bool(true)
	ownerClient, owner := coderdenttest.New(t, &coderdenttest.Options{
		Options: &coderdtest.Options{
			DeploymentValues:  dv,
			Database:          db,
			Pubsub:            ps,
			Clock:             clock,
			SeedAIModelPrices: true,
		},
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{
				codersdk.FeatureTemplateRBAC:          1,
				codersdk.FeatureAIBridge:              1,
				codersdk.FeatureMultipleOrganizations: 1,
			},
		},
	})
	group := dbgen.Group(t, db, database.Group{OrganizationID: owner.OrganizationID})
	otherOrg := coderdenttest.CreateOrganization(t, ownerClient, coderdenttest.CreateOrganizationOptions{})

	// Given unpriced usage of two models in the organization's group. The models
	// are not in the price book the deployment seeds at startup.
	provider := dbgen.AIProvider(t, db, database.AIProvider{
		Name:        "anthropic-prod",
		DisplayName: sql.NullString{String: "Anthropic", Valid: true},
		Icon:        "/icon/anthropic.svg",
		Type:        database.AIProviderTypeAnthropic,
	})
	unpricedModel := func(name string, inputTokens, outputTokens int64) codersdk.UnpricedAIModel {
		interception := dbgen.AIBridgeInterception(t, db, database.InsertAIBridgeInterceptionParams{
			InitiatorID: owner.UserID, Provider: string(provider.Type), ProviderName: provider.Name, Model: name, StartedAt: inMonth,
		}, nil)
		dbgen.AIBridgeTokenUsage(t, db, database.InsertAIBridgeTokenUsageParams{
			InterceptionID:   interception.ID,
			CreatedAt:        inMonth,
			EffectiveGroupID: uuid.NullUUID{UUID: group.ID, Valid: true},
			InputTokens:      inputTokens,
			OutputTokens:     outputTokens,
		})
		return codersdk.UnpricedAIModel{
			ProviderName:        "anthropic-prod",
			ProviderDisplayName: "Anthropic",
			ProviderIcon:        "/icon/anthropic.svg",
			ProviderType:        codersdk.AIProviderType(database.AIProviderTypeAnthropic),
			Model:               name,
			TokenCount:          inputTokens + outputTokens,
		}
	}
	model := unpricedModel("model-without-price", 300, 200)
	otherModel := unpricedModel("other-model-without-price", 100, 100)

	t.Run("DefaultPeriod", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// When listing without a period.
		got, err := codersdk.NewExperimentalClient(ownerClient).OrganizationUnpricedAIModels(ctx, owner.OrganizationID, codersdk.AISpendPeriodWindow{}, codersdk.OrganizationAISpendPage{})

		// Then the current month is applied and the models are listed.
		require.NoError(t, err)
		require.Equal(t, codersdk.UnpricedAIModels{
			AISpendPeriodWindow: codersdk.AISpendPeriodWindow{PeriodStart: monthStart, PeriodEnd: monthEnd},
			Count:               2,
			Models:              []codersdk.UnpricedAIModel{model, otherModel},
		}, got)
	})

	t.Run("ExplicitPeriodWithoutUsage", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		window := codersdk.AISpendPeriodWindow{PeriodStart: monthStart, PeriodEnd: inMonth.Add(-time.Hour)}

		// When listing a period that ends before the usage.
		got, err := codersdk.NewExperimentalClient(ownerClient).OrganizationUnpricedAIModels(ctx, owner.OrganizationID, window, codersdk.OrganizationAISpendPage{})

		// Then the applied period is echoed with no models.
		require.NoError(t, err)
		require.Equal(t, codersdk.UnpricedAIModels{
			AISpendPeriodWindow: window,
			Models:              []codersdk.UnpricedAIModel{},
		}, got)
	})

	t.Run("OtherOrganization", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// When listing another organization, which has no usage.
		got, err := codersdk.NewExperimentalClient(ownerClient).OrganizationUnpricedAIModels(ctx, otherOrg.ID, codersdk.AISpendPeriodWindow{}, codersdk.OrganizationAISpendPage{})

		// Then the usage of the first organization is not listed.
		require.NoError(t, err)
		require.Equal(t, codersdk.UnpricedAIModels{
			AISpendPeriodWindow: codersdk.AISpendPeriodWindow{PeriodStart: monthStart, PeriodEnd: monthEnd},
			Models:              []codersdk.UnpricedAIModel{},
		}, got)
	})

	t.Run("Pagination", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			page codersdk.OrganizationAISpendPage
			want []codersdk.UnpricedAIModel
		}{
			{
				name: "FirstPage",
				page: codersdk.OrganizationAISpendPage{Limit: 1},
				want: []codersdk.UnpricedAIModel{model},
			},
			{
				name: "SecondPage",
				page: codersdk.OrganizationAISpendPage{Limit: 1, Offset: 1},
				want: []codersdk.UnpricedAIModel{otherModel},
			},
			{
				// The count is still returned when the page has no models.
				name: "PastLastModel",
				page: codersdk.OrganizationAISpendPage{Limit: 1, Offset: 2},
				want: []codersdk.UnpricedAIModel{},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				// When listing one page of one model.
				got, err := codersdk.NewExperimentalClient(ownerClient).OrganizationUnpricedAIModels(ctx, owner.OrganizationID, codersdk.AISpendPeriodWindow{}, tc.page)

				// Then only the model on that page is listed, with the count of
				// every model.
				require.NoError(t, err)
				require.Equal(t, codersdk.UnpricedAIModels{
					AISpendPeriodWindow: codersdk.AISpendPeriodWindow{PeriodStart: monthStart, PeriodEnd: monthEnd},
					Count:               2,
					Models:              tc.want,
				}, got)
			})
		}
	})

	t.Run("Validation", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			params      map[string]string
			wantMessage string
		}{
			{
				name:        "UnknownParameter",
				params:      map[string]string{"model": "model-without-price"},
				wantMessage: "Query parameters have invalid values.",
			},
			{
				name:        "OnlyStart",
				params:      map[string]string{"period_start": monthStart.Format(time.RFC3339)},
				wantMessage: `Query parameters "period_start" and "period_end" must be provided together.`,
			},
			{
				// Token usage is subject to data retention, and the deployment keeps
				// the default 60d retention.
				name:        "BeforeRetention",
				params:      map[string]string{"period_start": monthStart.AddDate(0, -3, 0).Format(time.RFC3339), "period_end": monthStart.AddDate(0, -3, 1).Format(time.RFC3339)},
				wantMessage: "the configured AI Gateway data retention window",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				res, err := ownerClient.Request(ctx, http.MethodGet, fmt.Sprintf("/api/experimental/organizations/%s/ai/model-prices/unpriced", owner.OrganizationID), nil, func(r *http.Request) {
					q := r.URL.Query()
					for k, v := range tc.params {
						q.Set(k, v)
					}
					r.URL.RawQuery = q.Encode()
				})
				require.NoError(t, err)
				defer res.Body.Close()
				require.Equal(t, http.StatusBadRequest, res.StatusCode)
				var sdkErr *codersdk.Error
				require.ErrorAs(t, codersdk.ReadBodyAsError(res), &sdkErr)
				require.Contains(t, sdkErr.Message, tc.wantMessage)
			})
		}
	})

	// Only roles that can read the organization's prices can list its
	// unpriced models.
	t.Run("RoleAccess", func(t *testing.T) {
		t.Parallel()
		orgAdminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgAdmin(owner.OrganizationID))
		orgAuditorClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgAuditor(owner.OrganizationID))
		orgUserAdminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgUserAdmin(owner.OrganizationID))
		memberClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID)
		otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, otherOrg.ID, rbac.ScopedRoleOrgAdmin(otherOrg.ID))

		cases := []struct {
			name       string
			client     *codersdk.Client
			wantStatus int // zero means the request succeeds
		}{
			{name: "Owner", client: ownerClient},
			{name: "OrgAdmin", client: orgAdminClient},
			{name: "OrgAuditor", client: orgAuditorClient},
			{name: "OrgUserAdmin", client: orgUserAdminClient, wantStatus: http.StatusForbidden},
			{name: "Member", client: memberClient, wantStatus: http.StatusForbidden},
			// An admin of another organization cannot see this one, so it is not found.
			{name: "OtherOrgAdmin", client: otherOrgAdminClient, wantStatus: http.StatusNotFound},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				got, err := codersdk.NewExperimentalClient(tc.client).OrganizationUnpricedAIModels(ctx, owner.OrganizationID, codersdk.AISpendPeriodWindow{}, codersdk.OrganizationAISpendPage{})
				if tc.wantStatus != 0 {
					var sdkErr *codersdk.Error
					require.ErrorAs(t, err, &sdkErr)
					require.Equal(t, tc.wantStatus, sdkErr.StatusCode())
					return
				}
				require.NoError(t, err)
				require.Equal(t, []codersdk.UnpricedAIModel{model, otherModel}, got.Models)
			})
		}
	})
}
