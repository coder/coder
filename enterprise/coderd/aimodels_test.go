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

func TestCreateOrganizationAIModel(t *testing.T) {
	t.Parallel()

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
	ownerExp := codersdk.NewExperimentalClient(ownerClient)
	otherOrg := coderdenttest.CreateOrganization(t, ownerClient, coderdenttest.CreateOrganizationOptions{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{
		Name:    "anthropic-prod",
		Type:    database.AIProviderTypeAnthropic,
		Enabled: true,
	})
	disabledProvider := dbgen.AIProvider(t, db, database.AIProvider{
		Name: "anthropic-off",
		Type: database.AIProviderTypeAnthropic,
	})
	// dbgen treats Enabled: false as unset, so disable it afterwards.
	disabledProvider, err := db.UpdateAIProvider(testutil.Context(t, testutil.WaitShort), database.UpdateAIProviderParams{
		ID:      disabledProvider.ID,
		Type:    disabledProvider.Type,
		Icon:    disabledProvider.Icon,
		BaseUrl: disabledProvider.BaseUrl,
		Enabled: false,
	})
	require.NoError(t, err)

	validationFields := func(t *testing.T, err error) []string {
		t.Helper()
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		fields := make([]string, 0, len(sdkErr.Validations))
		for _, v := range sdkErr.Validations {
			fields = append(fields, v.Field)
		}
		return fields
	}

	t.Run("CreatesModelPriceAndConfigurations", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		got, err := ownerExp.CreateAIModel(ctx, owner.OrganizationID, codersdk.CreateAIModelRequest{
			ProviderID:  provider.ID,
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

		found, err := ownerExp.AIModels(ctx, owner.OrganizationID, codersdk.AIModelsFilter{ProviderID: provider.ID, Model: "claude-full"})
		require.NoError(t, err)
		require.Len(t, found, 1)
		require.Equal(t, got.ID, found[0].ID)
		require.Len(t, found[0].CoderAgentsConfigurations, 2)

		var configAudits int
		for _, l := range auditor.AuditLogs() {
			if l.ResourceType == database.ResourceTypeChatModelConfig && l.Action == database.AuditActionCreate &&
				(l.ResourceID == got.CoderAgentsConfigurations[0].ID || l.ResourceID == got.CoderAgentsConfigurations[1].ID) {
				configAudits++
			}
		}
		require.Equal(t, 2, configAudits)
	})

	// A configuration that fails inside the transaction undoes the AI
	// Governance model and the configurations created before it.
	t.Run("SavesNothingWhenAConfigurationFails", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := ownerExp.CreateAIModel(ctx, owner.OrganizationID, codersdk.CreateAIModelRequest{
			ProviderID: provider.ID,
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
		require.Equal(t, []string{"coder_agents_configurations[1]"}, validationFields(t, err))

		found, err := ownerExp.AIModels(ctx, owner.OrganizationID, codersdk.AIModelsFilter{ProviderID: provider.ID, Model: "claude-rollback"})
		require.NoError(t, err)
		require.Empty(t, found)
		configs, err := db.GetChatModelConfigsByOrganization(ctx, owner.OrganizationID)
		require.NoError(t, err)
		for _, c := range configs {
			require.NotEqual(t, "claude-rollback", c.Model)
		}
	})

	t.Run("Duplicate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		req := codersdk.CreateAIModelRequest{ProviderID: provider.ID, Model: "claude-dup"}
		_, err := ownerExp.CreateAIModel(ctx, owner.OrganizationID, req)
		require.NoError(t, err)

		_, err = ownerExp.CreateAIModel(ctx, owner.OrganizationID, req)
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusConflict, sdkErr.StatusCode())
		require.Equal(t, []string{"model"}, validationFields(t, err))
	})

	t.Run("Invalid", func(t *testing.T) {
		t.Parallel()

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
					ProviderID: provider.ID,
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
					ProviderID:                disabledProvider.ID,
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
				_, err := ownerExp.CreateAIModel(ctx, owner.OrganizationID, tc.req)
				var sdkErr *codersdk.Error
				require.ErrorAs(t, err, &sdkErr)
				require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
				require.Equal(t, tc.wantFields, validationFields(t, err))
			})
		}
	})

	t.Run("RoleAccess", func(t *testing.T) {
		t.Parallel()
		orgAdminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgAdmin(owner.OrganizationID))
		orgAuditorClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgAuditor(owner.OrganizationID))
		memberClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID)
		otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, otherOrg.ID, rbac.ScopedRoleOrgAdmin(otherOrg.ID))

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

				_, err := client.CreateAIModel(ctx, owner.OrganizationID, codersdk.CreateAIModelRequest{
					ProviderID:                provider.ID,
					Model:                     model,
					CoderAgentsConfigurations: tc.configurations,
				})
				if tc.wantCreate != 0 {
					var sdkErr *codersdk.Error
					require.ErrorAs(t, err, &sdkErr)
					require.Equal(t, tc.wantCreate, sdkErr.StatusCode())
				} else {
					require.NoError(t, err)
				}

				_, err = client.AIModels(ctx, owner.OrganizationID, codersdk.AIModelsFilter{ProviderID: provider.ID, Model: model})
				if tc.wantLookup != 0 {
					var sdkErr *codersdk.Error
					require.ErrorAs(t, err, &sdkErr)
					require.Equal(t, tc.wantLookup, sdkErr.StatusCode())
				} else {
					require.NoError(t, err)
				}
			})
		}
	})
}
