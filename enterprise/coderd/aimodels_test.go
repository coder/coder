package coderd_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/testutil"
)

type aiModelsTest struct {
	db               database.Store
	auditor          *audit.MockAuditor
	ownerClient      *codersdk.Client
	owner            *codersdk.ExperimentalClient
	orgID            uuid.UUID
	otherOrgID       uuid.UUID
	provider         database.AIProvider
	disabledProvider database.AIProvider
}

// setupAIModelsTest starts a deployment entitled to AI Governance, with an
// enabled and a disabled Anthropic provider and a second organization.
func setupAIModelsTest(t *testing.T) aiModelsTest {
	t.Helper()

	db, ps := dbtestutil.NewDB(t)
	auditor := audit.NewMock()
	ownerClient, owner := coderdenttest.New(t, &coderdenttest.Options{
		Options: &coderdtest.Options{Database: db, Pubsub: ps, Auditor: auditor},
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{
				codersdk.FeatureTemplateRBAC:          1,
				codersdk.FeatureAIBridge:              1,
				codersdk.FeatureMultipleOrganizations: 1,
				codersdk.FeatureCustomRoles:           1,
			},
		},
	})
	otherOrg := coderdenttest.CreateOrganization(t, ownerClient, coderdenttest.CreateOrganizationOptions{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Name: "anthropic-prod", Type: database.AIProviderTypeAnthropic})
	disabledProvider := dbgen.AIProvider(t, db, database.AIProvider{Name: "anthropic-off", Type: database.AIProviderTypeAnthropic})
	// dbgen treats Enabled: false as unset, so disable it afterwards.
	disabledProvider, err := db.UpdateAIProvider(testutil.Context(t, testutil.WaitShort), database.UpdateAIProviderParams{
		ID:            disabledProvider.ID,
		Type:          disabledProvider.Type,
		DisplayName:   disabledProvider.DisplayName,
		Icon:          disabledProvider.Icon,
		BaseUrl:       disabledProvider.BaseUrl,
		Settings:      disabledProvider.Settings,
		SettingsKeyID: disabledProvider.SettingsKeyID,
		Enabled:       false,
	})
	require.NoError(t, err)

	return aiModelsTest{
		db:               db,
		auditor:          auditor,
		ownerClient:      ownerClient,
		owner:            codersdk.NewExperimentalClient(ownerClient),
		orgID:            owner.OrganizationID,
		otherOrgID:       otherOrg.ID,
		provider:         provider,
		disabledProvider: disabledProvider,
	}
}

func (s aiModelsTest) insertModel(t *testing.T, orgID, providerID uuid.UUID, model string) database.AIModel {
	t.Helper()
	return dbgen.AIModel(t, s.db, database.AIModel{
		OrganizationID: orgID,
		ProviderID:     providerID,
		Model:          model,
		DisplayName:    "Claude",
	})
}

func (s aiModelsTest) insertOrgPrice(t *testing.T, modelID uuid.UUID, inputPrice sql.NullInt64) database.AIModelOrgPrice {
	t.Helper()
	return dbgen.AIModelOrgPrice(t, s.db, database.AIModelOrgPrice{AIModelID: modelID, InputPrice: inputPrice})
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
	price := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }

	// The newest organization price wins over older ones and the site-wide
	// price.
	orgPriced := s.insertModel(t, s.orgID, s.provider.ID, "claude-org")
	s.insertOrgPrice(t, orgPriced.ID, price(1_000_000))
	latest := s.insertOrgPrice(t, orgPriced.ID, price(3_000_000))
	s.insertSiteWidePrice(t, "claude-org", database.AIModelPriceSourceDefault, 1_000_000)
	// A cleared organization price falls back to the site-wide price, and a
	// custom price wins over the price book.
	cleared := s.insertModel(t, s.orgID, s.provider.ID, "claude-custom")
	s.insertOrgPrice(t, cleared.ID, price(5_000_000))
	s.insertOrgPrice(t, cleared.ID, sql.NullInt64{})
	s.insertSiteWidePrice(t, "claude-custom", database.AIModelPriceSourceDefault, 1_000_000)
	s.insertSiteWidePrice(t, "claude-custom", database.AIModelPriceSourceCustom, 2_000_000)
	// A Coder Agents configuration serves its own model.
	agents := dbgen.ChatModelConfig(t, s.db, database.ChatModelConfig{
		OrganizationID: s.orgID,
		AIProviderID:   uuid.NullUUID{UUID: s.provider.ID, Valid: true},
		Model:          "claude-agents",
	})
	s.insertSiteWidePrice(t, "claude-agents", database.AIModelPriceSourceDefault, 1_000_000)
	// Models of deleted providers stay listed, with their recorded price but
	// no price in effect.
	deletedProvider := dbgen.AIProvider(t, s.db, database.AIProvider{Name: "anthropic-old", Type: database.AIProviderTypeAnthropic})
	deletedModel := s.insertModel(t, s.orgID, deletedProvider.ID, "claude-none")
	deletedPrice := s.insertOrgPrice(t, deletedModel.ID, price(4_000_000))
	require.NoError(t, s.db.DeleteAIProviderByID(ctx, deletedProvider.ID))
	// Retired models are listed only on request.
	retired := s.insertModel(t, s.orgID, s.provider.ID, "claude-retired")
	_, err := s.db.RetireAIModel(ctx, retired.ID)
	require.NoError(t, err)
	// Another organization's models are not listed.
	elsewhere := s.insertModel(t, s.otherOrgID, s.provider.ID, "claude-elsewhere")

	models, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{})
	require.NoError(t, err)
	byModel := make(map[string]codersdk.AIModel, len(models))
	for _, model := range models {
		byModel[model.Model] = model
	}
	require.Len(t, byModel, 4)

	got := byModel["claude-org"]
	require.Equal(t, orgPriced.ID, got.ID)
	require.Equal(t, "Claude", got.DisplayName)
	require.Equal(t, codersdk.AIModelStateActive, got.State)
	require.Equal(t, codersdk.AIModelEffectivePriceSourceOrganization, got.PriceSource)
	require.Equal(t, &latest.ID, got.OrgPriceID)
	// Only input is priced; the rest stay unset, not 0.
	require.Equal(t, codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](3_000_000)}, got.OrgPrice)
	require.Equal(t, &codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](1_000_000)}, got.SiteWidePrice)

	got = byModel["claude-custom"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceCustom, got.PriceSource)
	require.NotNil(t, got.OrgPriceID)
	require.Equal(t, codersdk.AIModelTokenPrices{}, got.OrgPrice)
	require.Equal(t, ptr.Ref[int64](2_000_000), got.SiteWidePrice.InputPrice)

	got = byModel["claude-agents"]
	require.Equal(t, agents.AIModelID.UUID, got.ID)
	require.Equal(t, codersdk.AIModelEffectivePriceSourceDefault, got.PriceSource)
	require.Nil(t, got.OrgPriceID)
	require.Len(t, got.CoderAgentsConfigurations, 1)
	require.Equal(t, agents.ID, got.CoderAgentsConfigurations[0].ID)

	got = byModel["claude-none"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceNone, got.PriceSource)
	require.Equal(t, &deletedPrice.ID, got.OrgPriceID)
	require.Equal(t, ptr.Ref[int64](4_000_000), got.OrgPrice.InputPrice)
	require.Nil(t, got.SiteWidePrice)
	require.True(t, got.Provider.Deleted)

	t.Run("Retired", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		found, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{State: codersdk.AIModelStateRetired})
		require.NoError(t, err)
		require.Len(t, found, 1)
		require.Equal(t, retired.ID, found[0].ID)
		require.Equal(t, codersdk.AIModelStateRetired, found[0].State)
	})

	t.Run("Filter", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		found, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-agents"})
		require.NoError(t, err)
		require.Len(t, found, 1)
		require.Equal(t, "claude-agents", found[0].Model)

		_, err = s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{Model: "claude-agents"})
		requireAIModelStatus(t, err, http.StatusBadRequest)
		_, err = s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{State: "announced"})
		requireAIModelStatus(t, err, http.StatusBadRequest)

		for _, tc := range []struct {
			name       string
			rawQuery   string
			wantDetail string
		}{
			{name: "UnknownParam", rawQuery: "unknown=1", wantDetail: "not a valid query param"},
			{name: "NilProviderID", rawQuery: "provider_id=" + uuid.Nil.String() + "&model=claude-agents", wantDetail: "nil UUID"},
			{name: "NilProviderIDHex", rawQuery: "provider_id=00000000000000000000000000000000&model=claude-agents", wantDetail: "nil UUID"},
		} {
			res, err := s.owner.Request(ctx, http.MethodGet, "/api/experimental/organizations/"+s.orgID.String()+"/ai/models?"+tc.rawQuery, nil)
			require.NoError(t, err)
			err = codersdk.ReadBodyAsError(res)
			_ = res.Body.Close()
			requireAIModelStatus(t, err, http.StatusBadRequest)
			var sdkErr *codersdk.Error
			require.ErrorAs(t, err, &sdkErr)
			require.Len(t, sdkErr.Validations, 1, tc.name)
			require.Contains(t, sdkErr.Validations[0].Detail, tc.wantDetail, tc.name)
		}
	})

	t.Run("ByID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		// A model named by its ID is returned in any state.
		found, err := s.owner.AIModel(ctx, s.orgID, retired.ID)
		require.NoError(t, err)
		require.Equal(t, retired.ID, found.ID)

		_, err = s.owner.AIModel(ctx, s.orgID, elsewhere.ID)
		requireAIModelStatus(t, err, http.StatusNotFound)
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
	requireAIModelError(t, err, wantStatus)
}

// requireAIModelError checks the status and the validation field paths of a
// failed request.
func requireAIModelError(t *testing.T, err error, wantStatus int, wantFields ...string) {
	t.Helper()
	var sdkErr *codersdk.Error
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, wantStatus, sdkErr.StatusCode())
	if len(wantFields) == 0 {
		return
	}
	fields := make([]string, 0, len(sdkErr.Validations))
	for _, v := range sdkErr.Validations {
		fields = append(fields, v.Field)
	}
	require.Equal(t, wantFields, fields)
}

func TestListOrganizationAIModelsRoleAccess(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	model := s.insertModel(t, s.orgID, s.provider.ID, "claude-roles")
	orgAuditorClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAuditor(s.orgID))
	memberClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID)
	otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.otherOrgID, rbac.ScopedRoleOrgAdmin(s.otherOrgID))

	cases := []struct {
		name       string
		client     *codersdk.Client
		wantStatus int // zero means the request succeeds
	}{
		{name: "OrgAuditor", client: orgAuditorClient},
		{name: "Member", client: memberClient, wantStatus: http.StatusForbidden},
		// An admin of another organization cannot see this one, so it is not found.
		{name: "OtherOrgAdmin", client: otherOrgAdminClient, wantStatus: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			client := codersdk.NewExperimentalClient(tc.client)
			_, err := client.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{})
			requireAIModelStatus(t, err, tc.wantStatus)
			_, err = client.AIModel(ctx, s.orgID, model.ID)
			requireAIModelStatus(t, err, tc.wantStatus)
		})
	}
}

// TestListOrganizationAIModelsCoderAgentsAccess checks that a model lists only
// the Coder Agents configurations the caller can read.
func TestListOrganizationAIModelsCoderAgentsAccess(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	// The role reads AI Governance models but no Coder Agents configurations.
	role, err := s.ownerClient.CreateOrganizationRole(ctx, codersdk.Role{
		Name:           "ai-model-config-read-only",
		OrganizationID: s.orgID.String(),
		OrganizationPermissions: codersdk.CreatePermissions(map[codersdk.RBACResource][]codersdk.RBACAction{
			codersdk.ResourceAIModelConfig: {codersdk.ActionRead},
		}),
	})
	require.NoError(t, err)
	readerClient, reader := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.RoleIdentifier{Name: role.Name, OrganizationID: s.orgID})

	// Two configurations serve the same model. Only the shared one is
	// readable by the reader.
	key := database.ChatModelConfig{
		OrganizationID: s.orgID,
		AIProviderID:   uuid.NullUUID{UUID: s.provider.ID, Valid: true},
		Model:          "claude-shared",
		GroupACL:       database.ChatACL{},
	}
	hidden := dbgen.ChatModelConfig(t, s.db, key)
	shared := key
	shared.UserACL = database.ChatACL{reader.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}
	sharedConfig := dbgen.ChatModelConfig(t, s.db, shared)
	require.Equal(t, hidden.AIModelID, sharedConfig.AIModelID)

	configIDs := func(client *codersdk.ExperimentalClient) []uuid.UUID {
		t.Helper()
		found, err := client.AIModel(ctx, s.orgID, hidden.AIModelID.UUID)
		require.NoError(t, err)
		ids := make([]uuid.UUID, 0, len(found.CoderAgentsConfigurations))
		for _, config := range found.CoderAgentsConfigurations {
			ids = append(ids, config.ID)
		}
		return ids
	}
	require.ElementsMatch(t, []uuid.UUID{hidden.ID, sharedConfig.ID}, configIDs(s.owner))
	require.Equal(t, []uuid.UUID{sharedConfig.ID}, configIDs(codersdk.NewExperimentalClient(readerClient)))
}

func TestListOrganizationAIModelsRequiresLicense(t *testing.T) {
	t.Parallel()
	ownerClient, owner := coderdenttest.New(t, &coderdenttest.Options{
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{codersdk.FeatureTemplateRBAC: 1},
		},
	})
	ctx := testutil.Context(t, testutil.WaitLong)
	_, err := codersdk.NewExperimentalClient(ownerClient).AIModels(ctx, owner.OrganizationID, codersdk.AIModelsFilter{})
	requireAIModelStatus(t, err, http.StatusForbidden)
}

func TestCreateOrganizationAIModel(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	got, err := s.owner.CreateAIModel(ctx, s.orgID, codersdk.CreateAIModelRequest{
		ProviderID:  s.provider.ID,
		Model:       "claude-full",
		DisplayName: "Claude",
		// Only input is priced; the rest must stay unset, not become 0.
		Price: &codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](3_000_000)},
		CoderAgentsConfigurations: []codersdk.CreateAIModelCoderAgentsConfiguration{
			{ContextLimit: ptr.Ref[int64](200_000)},
			{DisplayName: "Claude (large)", ContextLimit: ptr.Ref[int64](1_000_000)},
		},
	})
	require.NoError(t, err)
	require.Equal(t, "Claude", got.DisplayName)
	require.Equal(t, codersdk.AIModelStateActive, got.State)
	require.Equal(t, codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](3_000_000)}, got.OrgPrice)
	require.NotNil(t, got.OrgPriceID)
	require.Equal(t, codersdk.AIModelEffectivePriceSourceOrganization, got.PriceSource)
	// Configurations are listed by ai_model_id, so this also checks that
	// both link to the new model.
	require.Len(t, got.CoderAgentsConfigurations, 2)
	names := []string{got.CoderAgentsConfigurations[0].DisplayName, got.CoderAgentsConfigurations[1].DisplayName}
	require.ElementsMatch(t, []string{"Claude", "Claude (large)"}, names, "a blank configuration name falls back to the model's")

	found, err := s.owner.AIModel(ctx, s.orgID, got.ID)
	require.NoError(t, err)
	require.Equal(t, got, found)

	created := map[uuid.UUID]database.ResourceType{}
	for _, l := range s.auditor.AuditLogs() {
		if l.Action == database.AuditActionCreate {
			created[l.ResourceID] = l.ResourceType
		}
	}
	require.Equal(t, database.ResourceTypeAIModel, created[got.ID], "the AI Governance model is audited")
	for _, config := range got.CoderAgentsConfigurations {
		require.Equal(t, database.ResourceTypeChatModelConfig, created[config.ID])
	}
}

// A model saved without a price has no organization price row, so the
// site-wide price applies.
func TestCreateOrganizationAIModelWithoutPrice(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	s.insertSiteWidePrice(t, "claude-unpriced", database.AIModelPriceSourceDefault, 1_000_000)

	got, err := s.owner.CreateAIModel(ctx, s.orgID, codersdk.CreateAIModelRequest{
		ProviderID: s.provider.ID,
		Model:      "claude-unpriced",
		Price:      &codersdk.AIModelTokenPrices{},
	})
	require.NoError(t, err)
	require.Nil(t, got.OrgPriceID)
	require.Equal(t, codersdk.AIModelEffectivePriceSourceDefault, got.PriceSource)
	require.Empty(t, got.CoderAgentsConfigurations)
}

// A configuration that fails inside the transaction undoes the AI Governance
// model, its price and the configurations created before it.
func TestCreateOrganizationAIModelRollback(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	_, err := s.owner.CreateAIModel(ctx, s.orgID, codersdk.CreateAIModelRequest{
		ProviderID: s.provider.ID,
		Model:      "claude-rollback",
		Price:      &codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](1)},
		CoderAgentsConfigurations: []codersdk.CreateAIModelCoderAgentsConfiguration{
			{ContextLimit: ptr.Ref[int64](200_000)},
			{
				ContextLimit: ptr.Ref[int64](200_000),
				// Valid on its own, but not for an Anthropic provider.
				ModelConfig: &codersdk.ChatModelCallConfig{ProviderOptions: &codersdk.ChatModelProviderOptions{
					OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ReasoningMode: ptr.Ref("pro")},
				}},
			},
		},
	})
	requireAIModelError(t, err, http.StatusBadRequest, "coder_agents_configurations[1]")

	found, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-rollback"})
	require.NoError(t, err)
	require.Empty(t, found)
	configs, err := s.db.GetChatModelConfigsByOrganization(ctx, s.orgID)
	require.NoError(t, err)
	require.Empty(t, configs)
}

func TestCreateOrganizationAIModelDuplicate(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	req := codersdk.CreateAIModelRequest{ProviderID: s.provider.ID, Model: "claude-dup"}
	_, err := s.owner.CreateAIModel(ctx, s.orgID, req)
	require.NoError(t, err)

	_, err = s.owner.CreateAIModel(ctx, s.orgID, req)
	requireAIModelError(t, err, http.StatusConflict, "model")
}

func TestCreateOrganizationAIModelInvalid(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)

	cases := []struct {
		name       string
		req        codersdk.CreateAIModelRequest
		wantFields []string
	}{
		{
			name:       "EmptyModelAndProvider",
			req:        codersdk.CreateAIModelRequest{Model: "  "},
			wantFields: []string{"provider_id", "model"},
		},
		{
			name: "NegativePriceAndBadConfiguration",
			req: codersdk.CreateAIModelRequest{
				ProviderID: s.provider.ID,
				Model:      "claude-invalid",
				Price:      &codersdk.AIModelTokenPrices{OutputPrice: ptr.Ref[int64](-1)},
				CoderAgentsConfigurations: []codersdk.CreateAIModelCoderAgentsConfiguration{
					{ContextLimit: ptr.Ref[int64](200_000)},
					{},
				},
			},
			wantFields: []string{"price.output_price", "coder_agents_configurations[1].context_limit"},
		},
		{
			name:       "UnknownProvider",
			req:        codersdk.CreateAIModelRequest{ProviderID: uuid.New(), Model: "claude-unknown"},
			wantFields: []string{"provider_id"},
		},
		{
			name: "DisabledProviderWithConfiguration",
			req: codersdk.CreateAIModelRequest{
				ProviderID:                s.disabledProvider.ID,
				Model:                     "claude-disabled",
				CoderAgentsConfigurations: []codersdk.CreateAIModelCoderAgentsConfiguration{{ContextLimit: ptr.Ref[int64](200_000)}},
			},
			wantFields: []string{"provider_id"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			_, err := s.owner.CreateAIModel(ctx, s.orgID, tc.req)
			requireAIModelError(t, err, http.StatusBadRequest, tc.wantFields...)
		})
	}
}

func TestCreateOrganizationAIModelRoleAccess(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	orgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAdmin(s.orgID))
	orgAuditorClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAuditor(s.orgID))
	memberClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID)
	otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.otherOrgID, rbac.ScopedRoleOrgAdmin(s.otherOrgID))

	cases := []struct {
		name           string
		client         *codersdk.Client
		wantStatus     int // zero means the request succeeds
		configurations []codersdk.CreateAIModelCoderAgentsConfiguration
	}{
		{name: "OrgAdmin", client: orgAdminClient, configurations: []codersdk.CreateAIModelCoderAgentsConfiguration{{ContextLimit: ptr.Ref[int64](200_000)}}},
		{name: "OrgAuditor", client: orgAuditorClient, wantStatus: http.StatusForbidden},
		{name: "Member", client: memberClient, wantStatus: http.StatusForbidden},
		// An admin of another organization cannot see this one, so it is not found.
		{name: "OtherOrgAdmin", client: otherOrgAdminClient, wantStatus: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			_, err := codersdk.NewExperimentalClient(tc.client).CreateAIModel(ctx, s.orgID, codersdk.CreateAIModelRequest{
				ProviderID:                s.provider.ID,
				Model:                     "claude-role-" + tc.name,
				CoderAgentsConfigurations: tc.configurations,
			})
			requireAIModelStatus(t, err, tc.wantStatus)
		})
	}
}
