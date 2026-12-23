package coderd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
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
	entaudit "github.com/coder/coder/v2/enterprise/audit"
	"github.com/coder/coder/v2/enterprise/audit/backends"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/testutil"
)

type aiModelsTest struct {
	db               database.Store
	sqlDB            *sql.DB
	ownerClient      *codersdk.Client
	owner            *codersdk.ExperimentalClient
	orgID            uuid.UUID
	otherOrgID       uuid.UUID
	provider         database.AIProvider
	disabledProvider database.AIProvider
}

// setupAIModelsTest starts a deployment entitled to AI Governance and audit
// logs, with an enabled and a disabled Anthropic provider and a second
// organization. Audit entries are written to the database, with their diffs.
func setupAIModelsTest(t *testing.T) aiModelsTest {
	t.Helper()

	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	auditor := entaudit.NewAuditor(db, entaudit.DefaultFilter, backends.NewPostgres(db, true))
	ownerClient, owner := coderdenttest.New(t, &coderdenttest.Options{
		AuditLogging: true,
		Options:      &coderdtest.Options{Database: db, Pubsub: ps, Auditor: auditor},
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{
				codersdk.FeatureTemplateRBAC:          1,
				codersdk.FeatureAIBridge:              1,
				codersdk.FeatureMultipleOrganizations: 1,
				codersdk.FeatureCustomRoles:           1,
				codersdk.FeatureAuditLog:              1,
			},
		},
	})
	otherOrg := coderdenttest.CreateOrganization(t, ownerClient, coderdenttest.CreateOrganizationOptions{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Name: "anthropic-prod", Type: database.AIProviderTypeAnthropic})
	disabledProvider := dbgen.AIProvider(t, db, database.AIProvider{Name: "anthropic-disabled", Type: database.AIProviderTypeAnthropic})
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
		sqlDB:            sqlDB,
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
	// A model of a deleted provider stays listed while a Coder Agents
	// configuration serves it, with its recorded price but no price in
	// effect. Without one, it is not listed.
	deletedProvider := dbgen.AIProvider(t, s.db, database.AIProvider{Name: "anthropic-old", Type: database.AIProviderTypeAnthropic})
	deletedServed := dbgen.ChatModelConfig(t, s.db, database.ChatModelConfig{
		OrganizationID: s.orgID,
		AIProviderID:   uuid.NullUUID{UUID: deletedProvider.ID, Valid: true},
		Model:          "claude-none",
	})
	deletedPrice := s.insertOrgPrice(t, deletedServed.AIModelID.UUID, price(4_000_000))
	s.insertModel(t, s.orgID, deletedProvider.ID, "claude-unserved")
	require.NoError(t, s.db.DeleteAIProviderByID(ctx, deletedProvider.ID))
	// Models of disabled providers stay listed, marked by their provider.
	disabledProvider := dbgen.AIProvider(t, s.db, database.AIProvider{Name: "anthropic-off", Type: database.AIProviderTypeAnthropic})
	_, err := s.db.UpdateAIProvider(ctx, database.UpdateAIProviderParams{
		ID:      disabledProvider.ID,
		Type:    disabledProvider.Type,
		Icon:    disabledProvider.Icon,
		BaseUrl: disabledProvider.BaseUrl,
		Enabled: false,
	})
	require.NoError(t, err)
	s.insertModel(t, s.orgID, disabledProvider.ID, "claude-disabled")
	// Retired models are not listed. Their organization price is kept but no
	// longer applies, so the site-wide price does.
	retired := s.insertModel(t, s.orgID, s.provider.ID, "claude-retired")
	retiredPrice := s.insertOrgPrice(t, retired.ID, price(6_000_000))
	s.insertSiteWidePrice(t, "claude-retired", database.AIModelPriceSourceDefault, 1_000_000)
	_, err = s.db.RetireAIModel(ctx, retired.ID)
	require.NoError(t, err)
	// Another organization's models are not listed.
	elsewhere := s.insertModel(t, s.otherOrgID, s.provider.ID, "claude-elsewhere")
	// A live provider's model with no price at all has no price in effect.
	s.insertModel(t, s.orgID, s.provider.ID, "claude-unpriced")
	// An openai-compat provider has no price book entries, so only an
	// organization price can apply.
	compatProvider := dbgen.AIProvider(t, s.db, database.AIProvider{Name: "compat", Type: database.AIProviderTypeOpenaiCompat})
	s.insertModel(t, s.orgID, compatProvider.ID, "compat-unpriced")
	compatPriced := s.insertModel(t, s.orgID, compatProvider.ID, "compat-priced")
	s.insertOrgPrice(t, compatPriced.ID, price(7_000_000))
	// An organization price of 0 is a price, not a cleared one.
	free := s.insertModel(t, s.orgID, s.provider.ID, "claude-free")
	s.insertOrgPrice(t, free.ID, price(0))
	s.insertSiteWidePrice(t, "claude-free", database.AIModelPriceSourceDefault, 1_000_000)
	// A deleted Coder Agents configuration no longer serves its model.
	liveConfig := dbgen.ChatModelConfig(t, s.db, database.ChatModelConfig{
		OrganizationID: s.orgID,
		AIProviderID:   uuid.NullUUID{UUID: s.provider.ID, Valid: true},
		Model:          "claude-reconfigured",
	})
	deletedConfig := dbgen.ChatModelConfig(t, s.db, database.ChatModelConfig{
		OrganizationID: s.orgID,
		AIProviderID:   uuid.NullUUID{UUID: s.provider.ID, Valid: true},
		Model:          "claude-reconfigured",
	})
	require.Equal(t, liveConfig.AIModelID, deletedConfig.AIModelID)
	_, err = s.db.DeleteChatModelConfigByID(ctx, deletedConfig.ID)
	require.NoError(t, err)

	models, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{})
	require.NoError(t, err)
	byModel := make(map[string]codersdk.AIModel, len(models))
	for _, model := range models {
		byModel[model.Model] = model
	}
	require.Len(t, byModel, 10)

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
	require.Len(t, got.CoderAgentsConfigurations, 1)
	require.NotContains(t, byModel, "claude-unserved")

	require.NotContains(t, byModel, "claude-retired")

	require.False(t, byModel["claude-disabled"].Provider.Enabled)
	require.True(t, byModel["claude-org"].Provider.Enabled)

	got = byModel["claude-unpriced"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceNone, got.PriceSource)
	require.Nil(t, got.SiteWidePrice)
	require.Nil(t, got.OrgPriceID)
	require.False(t, got.Provider.Deleted)

	got = byModel["compat-unpriced"]
	require.Equal(t, codersdk.AIProviderTypeOpenAICompat, got.Provider.Type)
	require.Equal(t, codersdk.AIModelEffectivePriceSourceNone, got.PriceSource)
	require.Nil(t, got.SiteWidePrice)
	got = byModel["compat-priced"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceOrganization, got.PriceSource)
	require.Nil(t, got.SiteWidePrice)

	got = byModel["claude-free"]
	require.Equal(t, codersdk.AIModelEffectivePriceSourceOrganization, got.PriceSource)
	require.Equal(t, ptr.Ref[int64](0), got.OrgPrice.InputPrice)

	got = byModel["claude-reconfigured"]
	require.Len(t, got.CoderAgentsConfigurations, 1)
	require.Equal(t, liveConfig.ID, got.CoderAgentsConfigurations[0].ID)
	// A provider without a display name shows its name, as in /ai/providers.
	require.Equal(t, s.provider.Name, byModel["claude-org"].Provider.DisplayName)

	t.Run("Filter", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		found, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-agents"})
		require.NoError(t, err)
		require.Len(t, found, 1)
		require.Equal(t, "claude-agents", found[0].Model)

		_, err = s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{Model: "claude-agents"})
		requireAIModelStatus(t, err, http.StatusBadRequest)

		for _, tc := range []struct {
			name       string
			rawQuery   string
			wantDetail string
		}{
			{name: "UnknownParam", rawQuery: "unknown=1", wantDetail: "not a valid query param"},
			// The list takes no state filter while retiring models is deferred.
			{name: "StateParam", rawQuery: "state=retired", wantDetail: "not a valid query param"},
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
		require.Equal(t, codersdk.AIModelStateRetired, found.State)
		require.Equal(t, codersdk.AIModelEffectivePriceSourceDefault, found.PriceSource)
		require.Equal(t, &retiredPrice.ID, found.OrgPriceID)
		require.Equal(t, ptr.Ref[int64](6_000_000), found.OrgPrice.InputPrice)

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
	orgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAdmin(s.orgID))
	orgAuditorClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAuditor(s.orgID))
	memberClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID)
	otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.otherOrgID, rbac.ScopedRoleOrgAdmin(s.otherOrgID))

	cases := []struct {
		name       string
		client     *codersdk.Client
		wantStatus int // zero means the request succeeds
	}{
		{name: "OrgAdmin", client: orgAdminClient},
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

// TestListOrganizationAIModelsCoderAgentsAccess checks that the list and get
// by ID both return only the Coder Agents configurations the caller can read.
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

	ids := func(configs []codersdk.ChatModel) []uuid.UUID {
		ids := make([]uuid.UUID, 0, len(configs))
		for _, config := range configs {
			ids = append(ids, config.ID)
		}
		return ids
	}
	// configIDs returns the configurations from get by ID and from the list,
	// which read them through different queries.
	configIDs := func(client *codersdk.ExperimentalClient) (byID, listed []uuid.UUID) {
		t.Helper()
		found, err := client.AIModel(ctx, s.orgID, hidden.AIModelID.UUID)
		require.NoError(t, err)
		models, err := client.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-shared"})
		require.NoError(t, err)
		require.Len(t, models, 1)
		return ids(found.CoderAgentsConfigurations), ids(models[0].CoderAgentsConfigurations)
	}
	byID, listed := configIDs(s.owner)
	require.ElementsMatch(t, []uuid.UUID{hidden.ID, sharedConfig.ID}, byID)
	require.ElementsMatch(t, []uuid.UUID{hidden.ID, sharedConfig.ID}, listed)
	byID, listed = configIDs(codersdk.NewExperimentalClient(readerClient))
	require.Equal(t, []uuid.UUID{sharedConfig.ID}, byID)
	require.Equal(t, []uuid.UUID{sharedConfig.ID}, listed)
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

// priceAuditLogs returns the audit entries for the model's price, keyed by
// entry ID.
func (s aiModelsTest) priceAuditLogs(t *testing.T, modelID uuid.UUID) map[uuid.UUID]database.AuditLog {
	t.Helper()
	rows, err := s.db.GetAuditLogsOffset(testutil.Context(t, testutil.WaitShort), database.GetAuditLogsOffsetParams{
		ResourceType: string(database.ResourceTypeAIModel),
		ResourceID:   modelID,
		LimitOpt:     100,
	})
	require.NoError(t, err)
	logs := make(map[uuid.UUID]database.AuditLog, len(rows))
	for _, row := range rows {
		logs[row.AuditLog.ID] = row.AuditLog
	}
	return logs
}

// newPriceAuditLog returns the only audit entry for the model's price that is
// not in seen, and adds it to seen.
func (s aiModelsTest) newPriceAuditLog(t *testing.T, modelID uuid.UUID, seen map[uuid.UUID]database.AuditLog) (database.AuditLog, audit.Map) {
	t.Helper()
	var added []database.AuditLog
	for id, log := range s.priceAuditLogs(t, modelID) {
		if _, ok := seen[id]; !ok {
			added = append(added, log)
			seen[id] = log
		}
	}
	require.Len(t, added, 1)
	var diff audit.Map
	require.NoError(t, json.Unmarshal(added[0].Diff, &diff))
	return added[0], diff
}

func TestOrganizationAIModelPrice(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	model := s.insertModel(t, s.orgID, s.provider.ID, "claude-priced")
	s.insertSiteWidePrice(t, "claude-priced", database.AIModelPriceSourceDefault, 1_000_000)
	seen := map[uuid.UUID]database.AuditLog{}

	// Setting a price replaces the site-wide price and audits a write with
	// the old and new prices in dollars. Unset prices stay unset.
	got, err := s.owner.SetAIModelOrgPrice(ctx, s.orgID, model.ID, codersdk.AIModelTokenPrices{
		InputPrice:     ptr.Ref[int64](3_000_000),
		CacheReadPrice: ptr.Ref[int64](75_000),
	})
	require.NoError(t, err)
	require.Equal(t, codersdk.AIModelEffectivePriceSourceOrganization, got.PriceSource)
	require.Equal(t, codersdk.AIModelTokenPrices{
		InputPrice:     ptr.Ref[int64](3_000_000),
		CacheReadPrice: ptr.Ref[int64](75_000),
	}, got.OrgPrice)
	log, diff := s.newPriceAuditLog(t, model.ID, seen)
	require.Equal(t, database.AuditActionWrite, log.Action)
	require.Equal(t, s.orgID, log.OrganizationID)
	require.Equal(t, s.provider.Name+"/claude-priced", log.ResourceTarget)
	require.Equal(t, audit.Map{
		"input_price":      {Old: "", New: "$3.00"},
		"cache_read_price": {Old: "", New: "$0.075"},
	}, diff)

	// Setting the same price again changes nothing and audits nothing.
	_, err = s.owner.SetAIModelOrgPrice(ctx, s.orgID, model.ID, got.OrgPrice)
	require.NoError(t, err)
	require.Len(t, s.priceAuditLogs(t, model.ID), len(seen))

	// A price of zero is a price, not a removal.
	zero := ptr.Ref[int64](0)
	got, err = s.owner.SetAIModelOrgPrice(ctx, s.orgID, model.ID, codersdk.AIModelTokenPrices{
		InputPrice: zero, OutputPrice: zero, CacheReadPrice: zero, CacheWritePrice: zero,
	})
	require.NoError(t, err)
	require.Equal(t, codersdk.AIModelEffectivePriceSourceOrganization, got.PriceSource)
	_, diff = s.newPriceAuditLog(t, model.ID, seen)
	require.Equal(t, audit.Map{
		"input_price":       {Old: "$3.00", New: "$0.00"},
		"output_price":      {Old: "", New: "$0.00"},
		"cache_read_price":  {Old: "$0.075", New: "$0.00"},
		"cache_write_price": {Old: "", New: "$0.00"},
	}, diff)

	// Removing the price keeps the model, brings back the site-wide price
	// and audits a write, as the model is not deleted.
	got, err = s.owner.DeleteAIModelOrgPrice(ctx, s.orgID, model.ID)
	require.NoError(t, err)
	require.Equal(t, model.ID, got.ID)
	require.Equal(t, codersdk.AIModelEffectivePriceSourceDefault, got.PriceSource)
	require.Equal(t, codersdk.AIModelTokenPrices{}, got.OrgPrice)
	log, diff = s.newPriceAuditLog(t, model.ID, seen)
	require.Equal(t, database.AuditActionWrite, log.Action)
	require.Equal(t, "$0.00", diff["input_price"].Old)
	require.Equal(t, "", diff["input_price"].New)

	// Removing a price that is not set changes nothing and audits nothing.
	_, err = s.owner.DeleteAIModelOrgPrice(ctx, s.orgID, model.ID)
	require.NoError(t, err)
	require.Len(t, s.priceAuditLogs(t, model.ID), len(seen))
}

func TestOrganizationAIModelPriceErrors(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	price := codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](1_000_000)}

	t.Run("Invalid", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		model := s.insertModel(t, s.orgID, s.provider.ID, "claude-invalid")
		for _, tc := range []struct {
			name      string
			prices    codersdk.AIModelTokenPrices
			wantField string
		}{
			{name: "Negative", prices: codersdk.AIModelTokenPrices{OutputPrice: ptr.Ref[int64](-1)}, wantField: "output_price"},
			// Removing a price is a DELETE, so a PUT must set one.
			{name: "Empty", prices: codersdk.AIModelTokenPrices{}, wantField: "input_price"},
		} {
			_, err := s.owner.SetAIModelOrgPrice(ctx, s.orgID, model.ID, tc.prices)
			requireAIModelStatus(t, err, http.StatusBadRequest)
			var sdkErr *codersdk.Error
			require.ErrorAs(t, err, &sdkErr)
			require.Len(t, sdkErr.Validations, 1, tc.name)
			require.Equal(t, tc.wantField, sdkErr.Validations[0].Field, tc.name)
		}

		// A left-out price would be stored as unset, so every key is
		// required, even when the given prices are valid.
		res, err := s.ownerClient.Request(ctx, http.MethodPut,
			fmt.Sprintf("/api/experimental/organizations/%s/ai/models/%s/price", s.orgID, model.ID),
			map[string]any{"input_price": 1_000_000, "output_price": nil},
		)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusBadRequest, res.StatusCode)
		var sdkErr *codersdk.Error
		require.ErrorAs(t, codersdk.ReadBodyAsError(res), &sdkErr)
		fields := make([]string, 0, len(sdkErr.Validations))
		for _, v := range sdkErr.Validations {
			fields = append(fields, v.Field)
		}
		require.ElementsMatch(t, []string{"cache_read_price", "cache_write_price"}, fields)
		require.Empty(t, s.priceAuditLogs(t, model.ID))

		res, err = s.ownerClient.Request(ctx, http.MethodPut,
			fmt.Sprintf("/api/experimental/organizations/%s/ai/models/%s/price", s.orgID, model.ID),
			[]byte(`{"input_price": 1,`),
		)
		require.NoError(t, err)
		defer res.Body.Close()
		require.ErrorAs(t, codersdk.ReadBodyAsError(res), &sdkErr)
		require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
		require.Equal(t, "Request body must be valid JSON.", sdkErr.Message)
	})

	// A change that fails after the model is found is audited with its
	// status code and no diff.
	t.Run("FailedAfterRead", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		deletedProvider := dbgen.AIProvider(t, s.db, database.AIProvider{Name: "anthropic-deleting", Type: database.AIProviderTypeAnthropic})
		model := s.insertModel(t, s.orgID, deletedProvider.ID, "claude-deleting")

		// Hold the provider deletion open, so the price change reads the
		// model and then waits to insert its price.
		deleted := make(chan struct{})
		release := make(chan struct{})
		releaseDelete := sync.OnceFunc(func() { close(release) })
		t.Cleanup(releaseDelete)
		deleteErr := make(chan error, 1)
		go func() {
			deleteErr <- s.db.InTx(func(tx database.Store) error {
				if err := tx.DeleteAIProviderByID(ctx, deletedProvider.ID); err != nil {
					return err
				}
				close(deleted)
				<-release
				return nil
			}, nil)
		}()
		testutil.TryReceive(ctx, t, deleted)

		setErr := make(chan error, 1)
		go func() {
			_, err := s.owner.SetAIModelOrgPrice(ctx, s.orgID, model.ID, price)
			setErr <- err
		}()
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			var waiting int
			err := s.sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock'
				AND query LIKE '%name: InsertActiveAIModelOrgPrice%'`).Scan(&waiting)
			return err == nil && waiting == 1
		}, testutil.IntervalFast, "the price change waits for the provider deletion")

		releaseDelete()
		require.NoError(t, testutil.TryReceive(ctx, t, deleteErr))
		requireAIModelStatus(t, testutil.TryReceive(ctx, t, setErr), http.StatusNotFound)
		log, diff := s.newPriceAuditLog(t, model.ID, map[uuid.UUID]database.AuditLog{})
		require.Equal(t, database.AuditActionWrite, log.Action)
		require.EqualValues(t, http.StatusNotFound, log.StatusCode)
		require.Empty(t, diff)
	})

	// Models that cannot be priced are not found, for both methods.
	t.Run("NotPriceable", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		retired := s.insertModel(t, s.orgID, s.provider.ID, "claude-retired-price")
		_, err := s.db.RetireAIModel(ctx, retired.ID)
		require.NoError(t, err)
		deletedProvider := dbgen.AIProvider(t, s.db, database.AIProvider{Name: "anthropic-gone", Type: database.AIProviderTypeAnthropic})
		onDeletedProvider := s.insertModel(t, s.orgID, deletedProvider.ID, "claude-deleted-provider")
		require.NoError(t, s.db.DeleteAIProviderByID(ctx, deletedProvider.ID))
		elsewhere := s.insertModel(t, s.otherOrgID, s.provider.ID, "claude-other-org")

		for name, id := range map[string]uuid.UUID{
			"Unknown":         uuid.New(),
			"Retired":         retired.ID,
			"DeletedProvider": onDeletedProvider.ID,
			"OtherOrg":        elsewhere.ID,
		} {
			_, err := s.owner.SetAIModelOrgPrice(ctx, s.orgID, id, price)
			requireAIModelStatus(t, err, http.StatusNotFound)
			_, err = s.owner.DeleteAIModelOrgPrice(ctx, s.orgID, id)
			requireAIModelStatus(t, err, http.StatusNotFound)
			require.Empty(t, s.priceAuditLogs(t, id), name)
		}
	})

	t.Run("Roles", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		model := s.insertModel(t, s.orgID, s.provider.ID, "claude-price-roles")
		orgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAdmin(s.orgID))
		orgAuditorClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAuditor(s.orgID))
		memberClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID)
		otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.otherOrgID, rbac.ScopedRoleOrgAdmin(s.otherOrgID))

		for _, tc := range []struct {
			name       string
			client     *codersdk.Client
			wantStatus int // zero means the request succeeds
		}{
			{name: "OrgAdmin", client: orgAdminClient},
			// Auditors read models but cannot change their prices.
			{name: "OrgAuditor", client: orgAuditorClient, wantStatus: http.StatusForbidden},
			{name: "Member", client: memberClient, wantStatus: http.StatusForbidden},
			{name: "OtherOrgAdmin", client: otherOrgAdminClient, wantStatus: http.StatusNotFound},
		} {
			client := codersdk.NewExperimentalClient(tc.client)
			_, err := client.SetAIModelOrgPrice(ctx, s.orgID, model.ID, price)
			requireAIModelStatus(t, err, tc.wantStatus)
			_, err = client.DeleteAIModelOrgPrice(ctx, s.orgID, model.ID)
			requireAIModelStatus(t, err, tc.wantStatus)
		}
	})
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

	logs, err := s.db.GetAuditLogsOffset(ctx, database.GetAuditLogsOffsetParams{
		Action:   string(database.AuditActionCreate),
		LimitOpt: 100,
	})
	require.NoError(t, err)
	created := map[uuid.UUID]database.ResourceType{}
	for _, l := range logs {
		created[l.AuditLog.ResourceID] = l.AuditLog.ResourceType
	}
	require.Equal(t, database.ResourceTypeAIModel, created[got.ID], "the AI Governance model is audited")
	for _, config := range got.CoderAgentsConfigurations {
		require.Equal(t, database.ResourceTypeChatModelConfig, created[config.ID])
	}

	// The price is audited as a price write, as when it is set on the model
	// page, so the model's audit entry doesn't need to carry it.
	var priceWrites []database.AuditLog
	for _, log := range s.priceAuditLogs(t, got.ID) {
		if log.Action == database.AuditActionWrite {
			priceWrites = append(priceWrites, log)
		}
	}
	require.Len(t, priceWrites, 1)
	require.Equal(t, s.orgID, priceWrites[0].OrganizationID)
	require.Equal(t, s.provider.Name+"/claude-full", priceWrites[0].ResourceTarget)
	var diff audit.Map
	require.NoError(t, json.Unmarshal(priceWrites[0].Diff, &diff))
	require.Equal(t, audit.Map{"input_price": {Old: "", New: "$3.00"}}, diff)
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
	for _, log := range s.priceAuditLogs(t, got.ID) {
		require.NotEqual(t, database.AuditActionWrite, log.Action, "no price was set, so none is audited")
	}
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

// A model on a disabled provider can be saved and priced, as long as it has no
// Coder Agents configurations.
func TestCreateOrganizationAIModelDisabledProvider(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	got, err := s.owner.CreateAIModel(ctx, s.orgID, codersdk.CreateAIModelRequest{
		ProviderID: s.disabledProvider.ID,
		Model:      "claude-disabled-provider",
		Price:      &codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](3_000_000)},
	})
	require.NoError(t, err)
	require.Equal(t, s.disabledProvider.ID, got.Provider.ID)
	require.NotNil(t, got.OrgPriceID)
	require.Empty(t, got.CoderAgentsConfigurations)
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

// A custom role needs read on AI models to get the created model back, and
// update to set its price. Missing either is refused before anything is
// saved, rather than failing after the model exists.
func TestCreateOrganizationAIModelCustomRoleAccess(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	clientWith := func(name string, actions ...codersdk.RBACAction) *codersdk.ExperimentalClient {
		t.Helper()
		role, err := s.ownerClient.CreateOrganizationRole(ctx, codersdk.Role{
			Name:           name,
			OrganizationID: s.orgID.String(),
			OrganizationPermissions: codersdk.CreatePermissions(map[codersdk.RBACResource][]codersdk.RBACAction{
				codersdk.ResourceAIModelConfig: actions,
			}),
		})
		require.NoError(t, err)
		client, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.RoleIdentifier{Name: role.Name, OrganizationID: s.orgID})
		return codersdk.NewExperimentalClient(client)
	}
	createOnly := clientWith("ai-model-create", codersdk.ActionCreate)
	createRead := clientWith("ai-model-create-read", codersdk.ActionCreate, codersdk.ActionRead)
	createReadUpdate := clientWith("ai-model-create-read-update", codersdk.ActionCreate, codersdk.ActionRead, codersdk.ActionUpdate)
	price := &codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](3_000_000)}
	configurations := []codersdk.CreateAIModelCoderAgentsConfiguration{{ContextLimit: ptr.Ref[int64](200_000)}}

	for _, tc := range []struct {
		name           string
		client         *codersdk.ExperimentalClient
		price          *codersdk.AIModelTokenPrices
		configurations []codersdk.CreateAIModelCoderAgentsConfiguration
		wantStatus     int // zero means the request succeeds
		wantFields     []string
	}{
		{name: "CreateOnly", client: createOnly, wantStatus: http.StatusForbidden},
		{name: "CreateReadNoPrice", client: createRead},
		{name: "CreateReadWithPrice", client: createRead, price: price, wantStatus: http.StatusForbidden},
		{name: "CreateReadUpdateWithPrice", client: createReadUpdate, price: price},
		// None of these roles may create Coder Agents configurations. The
		// field shows the endpoint refused before saving, not dbauthz mid-save.
		{name: "CreateReadWithConfigurations", client: createRead, configurations: configurations, wantStatus: http.StatusForbidden, wantFields: []string{"coder_agents_configurations"}},
	} {
		model := "claude-custom-role-" + tc.name
		_, err := tc.client.CreateAIModel(ctx, s.orgID, codersdk.CreateAIModelRequest{
			ProviderID:                s.provider.ID,
			Model:                     model,
			Price:                     tc.price,
			CoderAgentsConfigurations: tc.configurations,
		})
		if tc.wantStatus == 0 {
			require.NoError(t, err, tc.name)
		} else {
			requireAIModelError(t, err, tc.wantStatus, tc.wantFields...)
		}

		models, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: model})
		require.NoError(t, err, tc.name)
		if tc.wantStatus == 0 {
			require.Len(t, models, 1, tc.name)
		} else {
			require.Empty(t, models, "%s: a refused save writes nothing", tc.name)
		}
	}
}
