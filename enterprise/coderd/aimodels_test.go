package coderd_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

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
)

type aiModelsTest struct {
	db          database.Store
	ownerClient *codersdk.Client
	owner       *codersdk.ExperimentalClient
	orgID       uuid.UUID
	otherOrgID  uuid.UUID
	provider    database.AIProvider
}

// setupAIModelsTest starts a deployment entitled to AI Governance, with an
// Anthropic provider and a second organization.
func setupAIModelsTest(t *testing.T) aiModelsTest {
	t.Helper()

	db, ps := dbtestutil.NewDB(t)
	ownerClient, owner := coderdenttest.New(t, &coderdenttest.Options{
		Options: &coderdtest.Options{Database: db, Pubsub: ps},
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{
				codersdk.FeatureTemplateRBAC:          1,
				codersdk.FeatureAIBridge:              1,
				codersdk.FeatureMultipleOrganizations: 1,
			},
		},
	})
	otherOrg := coderdenttest.CreateOrganization(t, ownerClient, coderdenttest.CreateOrganizationOptions{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Name: "anthropic-prod", Type: database.AIProviderTypeAnthropic})

	return aiModelsTest{
		db:          db,
		ownerClient: ownerClient,
		owner:       codersdk.NewExperimentalClient(ownerClient),
		orgID:       owner.OrganizationID,
		otherOrgID:  otherOrg.ID,
		provider:    provider,
	}
}

// insertGatewayConfig stores an AI Gateway model config, bypassing the API.
func (s aiModelsTest) insertGatewayConfig(t *testing.T, orgID, providerID uuid.UUID, model string, inputPrice sql.NullInt64) database.AIModelConfig {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	err := s.db.UpsertOrganizationAIProviderModelConfig(ctx, database.UpsertOrganizationAIProviderModelConfigParams{
		OrganizationID: orgID,
		ProviderID:     providerID,
		Model:          model,
		InputPrice:     inputPrice,
	})
	require.NoError(t, err)
	row, err := s.db.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: orgID,
		ProviderID:     providerID,
		Model:          model,
	})
	require.NoError(t, err)
	return row
}

// insertSiteWidePrice stores a site-wide input price for the provider type.
func (s aiModelsTest) insertSiteWidePrice(t *testing.T, model string, source database.AIModelPriceSource, inputPrice int64) {
	t.Helper()
	seed, err := json.Marshal([]map[string]any{{
		"provider":    string(s.provider.Type),
		"model":       model,
		"input_price": inputPrice,
	}})
	require.NoError(t, err)
	err = s.db.UpsertAIModelPrices(testutil.Context(t, testutil.WaitShort), database.UpsertAIModelPricesParams{
		Seed:   seed,
		Source: source,
	})
	require.NoError(t, err)
}

func TestListOrganizationAIModels(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	// An organization price wins over the site-wide price.
	orgPriced := s.insertGatewayConfig(t, s.orgID, s.provider.ID, "claude-org", sql.NullInt64{Int64: 3_000_000, Valid: true})
	s.insertSiteWidePrice(t, "claude-org", database.AIModelPriceSourceDefault, 1_000_000)
	// A config without prices falls back to the site-wide price, and a
	// custom price wins over the price book.
	s.insertGatewayConfig(t, s.orgID, s.provider.ID, "claude-custom", sql.NullInt64{})
	s.insertSiteWidePrice(t, "claude-custom", database.AIModelPriceSourceDefault, 1_000_000)
	s.insertSiteWidePrice(t, "claude-custom", database.AIModelPriceSourceCustom, 2_000_000)
	// A model with only a Coder Agents configuration is listed too.
	agents := dbgen.ChatModelConfig(t, s.db, database.ChatModelConfig{
		OrganizationID: s.orgID,
		AIProviderID:   uuid.NullUUID{UUID: s.provider.ID, Valid: true},
		Model:          "claude-agents",
	})
	s.insertSiteWidePrice(t, "claude-agents", database.AIModelPriceSourceDefault, 1_000_000)
	// Models of deleted providers stay listed.
	deletedProvider := dbgen.AIProvider(t, s.db, database.AIProvider{Name: "anthropic-old", Type: database.AIProviderTypeAnthropic})
	s.insertGatewayConfig(t, s.orgID, deletedProvider.ID, "claude-none", sql.NullInt64{})
	require.NoError(t, s.db.DeleteAIProviderByID(ctx, deletedProvider.ID))
	// Another organization's models are not listed.
	s.insertGatewayConfig(t, s.otherOrgID, s.provider.ID, "claude-elsewhere", sql.NullInt64{})

	models, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{})
	require.NoError(t, err)
	byModel := make(map[string]codersdk.AIModel, len(models))
	for _, model := range models {
		byModel[model.Model] = model
	}
	require.Len(t, byModel, 4)

	got := byModel["claude-org"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceOrganization, got.PriceSource)
	require.NotNil(t, got.GatewayConfig)
	require.Equal(t, orgPriced.ID, got.GatewayConfig.ID)
	// Only input is priced; the rest stay unset, not 0.
	require.Equal(t, codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](3_000_000)}, got.GatewayConfig.Price)
	require.Equal(t, &codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](1_000_000)}, got.SiteWidePrice)

	got = byModel["claude-custom"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceCustom, got.PriceSource)
	require.Equal(t, ptr.Ref[int64](2_000_000), got.SiteWidePrice.InputPrice)

	got = byModel["claude-agents"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceDefault, got.PriceSource)
	require.Nil(t, got.GatewayConfig)
	require.Len(t, got.CoderAgentsConfigurations, 1)
	require.Equal(t, agents.ID, got.CoderAgentsConfigurations[0].ID)

	got = byModel["claude-none"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceNone, got.PriceSource)
	require.Nil(t, got.SiteWidePrice)
	require.True(t, got.Provider.Deleted)

	t.Run("Filter", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		found, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-agents"})
		require.NoError(t, err)
		require.Len(t, found, 1)
		require.Equal(t, "claude-agents", found[0].Model)
		require.Len(t, found[0].CoderAgentsConfigurations, 1)

		_, err = s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{Model: "claude-agents"})
		requireAIModelStatus(t, err, http.StatusBadRequest)
	})
}

// requireAIModelStatus checks that err is nil when wantStatus is zero, and
// that it carries wantStatus otherwise.
func requireAIModelStatus(t *testing.T, err error, wantStatus int) {
	t.Helper()
	if wantStatus == 0 {
		require.NoError(t, err)
		return
	}
	var sdkErr *codersdk.Error
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, wantStatus, sdkErr.StatusCode())
}

func TestListOrganizationAIModelsRoleAccess(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	s.insertGatewayConfig(t, s.orgID, s.provider.ID, "claude-roles", sql.NullInt64{})
	orgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAdmin(s.orgID))
	memberClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID)
	otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.otherOrgID, rbac.ScopedRoleOrgAdmin(s.otherOrgID))

	cases := []struct {
		name       string
		client     *codersdk.Client
		wantStatus int // zero means the request succeeds
	}{
		{name: "OrgAdmin", client: orgAdminClient},
		{name: "Member", client: memberClient, wantStatus: http.StatusForbidden},
		// An admin of another organization cannot see this one, so it is not found.
		{name: "OtherOrgAdmin", client: otherOrgAdminClient, wantStatus: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			_, err := codersdk.NewExperimentalClient(tc.client).AIModels(ctx, s.orgID, codersdk.AIModelsFilter{})
			requireAIModelStatus(t, err, tc.wantStatus)
		})
	}
}
