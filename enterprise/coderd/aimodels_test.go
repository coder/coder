package coderd_test

import (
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
			},
		},
	})
	otherOrg := coderdenttest.CreateOrganization(t, ownerClient, coderdenttest.CreateOrganizationOptions{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Name: "anthropic-prod", Type: database.AIProviderTypeAnthropic})
	disabledProvider := dbgen.AIProvider(t, db, database.AIProvider{Name: "anthropic-off", Type: database.AIProviderTypeAnthropic})
	// dbgen treats Enabled: false as unset, so disable it afterwards.
	disabledProvider, err := db.UpdateAIProvider(testutil.Context(t, testutil.WaitShort), database.UpdateAIProviderParams{
		ID:      disabledProvider.ID,
		Type:    disabledProvider.Type,
		Icon:    disabledProvider.Icon,
		BaseUrl: disabledProvider.BaseUrl,
		Enabled: false,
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
	require.Equal(t, codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](3_000_000)}, got.Price)
	require.Len(t, got.CoderAgentsConfigurations, 2)
	require.Equal(t, "Claude", got.CoderAgentsConfigurations[0].DisplayName, "a blank configuration name falls back to the model's")
	require.Equal(t, "Claude (large)", got.CoderAgentsConfigurations[1].DisplayName)

	found, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-full"})
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, got.ID, found[0].ID)
	require.Equal(t, "Claude", found[0].DisplayName)
	require.Len(t, found[0].CoderAgentsConfigurations, 2)

	created := map[uuid.UUID]bool{}
	for _, l := range s.auditor.AuditLogs() {
		if l.Action != database.AuditActionCreate {
			continue
		}
		if l.ResourceType == database.ResourceTypeChatModelConfig || l.ResourceType == database.ResourceTypeAIModelConfig {
			created[l.ResourceID] = true
		}
	}
	require.True(t, created[got.ID], "the AI Governance model is audited")
	require.True(t, created[got.CoderAgentsConfigurations[0].ID])
	require.True(t, created[got.CoderAgentsConfigurations[1].ID])
}

// A configuration that fails inside the transaction undoes the AI Governance
// model and the configurations created before it.
func TestCreateOrganizationAIModelRollback(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	_, err := s.owner.CreateAIModel(ctx, s.orgID, codersdk.CreateAIModelRequest{
		ProviderID: s.provider.ID,
		Model:      "claude-rollback",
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

func TestOrganizationAIModelsRoleAccess(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	orgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAdmin(s.orgID))
	orgAuditorClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAuditor(s.orgID))
	memberClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID)
	otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.otherOrgID, rbac.ScopedRoleOrgAdmin(s.otherOrgID))

	cases := []struct {
		name           string
		client         *codersdk.Client
		wantCreate     int // zero means the request succeeds
		wantLookup     int // zero means the request succeeds
		configurations []codersdk.CreateAIModelCoderAgentsConfiguration
	}{
		{name: "OrgAdmin", client: orgAdminClient, configurations: []codersdk.CreateAIModelCoderAgentsConfiguration{{ContextLimit: ptr.Ref[int64](200_000)}}},
		{name: "OrgAuditor", client: orgAuditorClient, wantCreate: http.StatusForbidden},
		{name: "Member", client: memberClient, wantCreate: http.StatusForbidden, wantLookup: http.StatusForbidden},
		// An admin of another organization cannot see this one, so it is not found.
		{name: "OtherOrgAdmin", client: otherOrgAdminClient, wantCreate: http.StatusNotFound, wantLookup: http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			client := codersdk.NewExperimentalClient(tc.client)
			model := "claude-role-" + tc.name

			_, err := client.CreateAIModel(ctx, s.orgID, codersdk.CreateAIModelRequest{
				ProviderID:                s.provider.ID,
				Model:                     model,
				CoderAgentsConfigurations: tc.configurations,
			})
			requireAIModelStatus(t, err, tc.wantCreate)

			_, err = client.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: model})
			requireAIModelStatus(t, err, tc.wantLookup)
		})
	}
}
