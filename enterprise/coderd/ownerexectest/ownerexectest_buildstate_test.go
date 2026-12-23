package ownerexectest_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/testutil"
)

//nolint:paralleltest // Mutates global RBAC roles.
func TestBuildStateOwnerExecDisabled(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		allowTemplateAdminStatePull bool
		wantAllowed                 bool
	}{
		{name: "Refused", allowTemplateAdminStatePull: false, wantAllowed: false},
		{name: "AllowedWithTemplateAdminStatePull", allowTemplateAdminStatePull: true, wantAllowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dv := coderdtest.DeploymentValues(t)
			dv.DisableOwnerWorkspaceExec = true
			if tc.allowTemplateAdminStatePull {
				dv.Dangerous.AllowTemplateAdminStatePull = true
			}
			ownerClient, db, owner := coderdenttest.NewWithDatabase(t, &coderdenttest.Options{
				Options: &coderdtest.Options{DeploymentValues: dv},
			})
			_, member := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID)
			wantState := []byte("some state")
			r := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
				OrganizationID: owner.OrganizationID,
				OwnerID:        member.ID,
			}).Seed(database.WorkspaceBuild{}).ProvisionerState(wantState).Do()
			ctx := testutil.Context(t, testutil.WaitShort)

			// The owner can still read the build but cannot connect to
			// the workspace.
			_, err := ownerClient.WorkspaceBuild(ctx, r.Build.ID)
			require.NoError(t, err)

			got, err := ownerClient.WorkspaceBuildState(ctx, r.Build.ID)
			if tc.wantAllowed {
				require.NoError(t, err)
				require.Equal(t, wantState, got)
				return
			}
			var apiErr *codersdk.Error
			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, http.StatusForbidden, apiErr.StatusCode())
		})
	}
}
