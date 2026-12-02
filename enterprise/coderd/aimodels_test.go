package coderd_test

import (
	"database/sql"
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

// insertAIModel stores an AI Governance model in the organization, bypassing
// the API.
func (s aiModelsTest) insertAIModel(t *testing.T, model string, inputPrice sql.NullInt64) database.AIModelConfig {
	t.Helper()
	row, err := s.db.InsertOrganizationAIModelConfig(testutil.Context(t, testutil.WaitShort), database.InsertOrganizationAIModelConfigParams{
		OrganizationID: s.orgID,
		ProviderID:     s.provider.ID,
		Model:          model,
		DisplayName:    "Claude",
		InputPrice:     inputPrice,
	})
	require.NoError(t, err)
	return row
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

func TestListOrganizationAIModels(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	row := s.insertAIModel(t, "claude-lookup", sql.NullInt64{Int64: 3_000_000, Valid: true})
	linked := dbgen.ChatModelConfig(t, s.db, database.ChatModelConfig{
		OrganizationID: s.orgID,
		AIProviderID:   uuid.NullUUID{UUID: s.provider.ID, Valid: true},
		Model:          "claude-lookup",
	})
	// A configuration for another model is not linked.
	dbgen.ChatModelConfig(t, s.db, database.ChatModelConfig{
		OrganizationID: s.orgID,
		AIProviderID:   uuid.NullUUID{UUID: s.provider.ID, Valid: true},
		Model:          "claude-other",
	})

	found, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-lookup"})
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Equal(t, row.ID, found[0].ID)
	require.Equal(t, "Claude", found[0].DisplayName)
	// Only input is priced; the rest stay unset, not 0.
	require.Equal(t, codersdk.AIModelTokenPrices{InputPrice: ptr.Ref[int64](3_000_000)}, found[0].Price)
	require.Len(t, found[0].CoderAgentsConfigurations, 1)
	require.Equal(t, linked.ID, found[0].CoderAgentsConfigurations[0].ID)

	missing, err := s.owner.AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-missing"})
	require.NoError(t, err)
	require.Empty(t, missing)
}

func TestListOrganizationAIModelsRoleAccess(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	s.insertAIModel(t, "claude-roles", sql.NullInt64{})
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
			_, err := codersdk.NewExperimentalClient(tc.client).AIModels(ctx, s.orgID, codersdk.AIModelsFilter{ProviderID: s.provider.ID, Model: "claude-roles"})
			requireAIModelStatus(t, err, tc.wantStatus)
		})
	}
}
