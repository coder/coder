package coderd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	coderaudit "github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/audit"
	"github.com/coder/coder/v2/enterprise/audit/backends"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/testutil"
)

func TestWorkspaceActionsAudit(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	client, owner := coderdenttest.New(t, &coderdenttest.Options{
		AuditLogging: true,
		Options: &coderdtest.Options{
			Database: db,
			Pubsub:   ps,
			Auditor:  audit.NewAuditor(db, audit.DefaultFilter, backends.NewPostgres(db, true)),
		},
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{codersdk.FeatureAuditLog: 1},
		},
	})
	workspace := database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: owner.UserID}

	find := func(ctx context.Context, t *testing.T, id uuid.UUID, resource codersdk.ResourceType, action codersdk.AuditAction) codersdk.AuditLog {
		t.Helper()
		logs, err := client.AuditLogs(ctx, codersdk.AuditLogsRequest{
			SearchQuery: fmt.Sprintf("resource_id:%s username:%s action:%s resource_type:%s", id, coderdtest.FirstUserParams.Username, action, resource),
		})
		require.NoError(t, err)
		require.Len(t, logs.AuditLogs, 1, "expected a %s entry for %s", action, resource)
		log := logs.AuditLogs[0]
		require.NotNil(t, log.User)
		require.Equal(t, owner.UserID, log.User.ID)
		require.NotZero(t, log.Time)
		return log
	}

	t.Run("PortShare", func(t *testing.T) {
		t.Parallel()
		// Each parallel subtest gets its own context so that time spent
		// waiting to run does not count against its deadline.
		ctx := testutil.Context(t, testutil.WaitLong)

		r := dbfake.WorkspaceBuild(t, db, workspace).WithAgent().Do()
		req := codersdk.UpsertWorkspaceAgentPortShareRequest{
			AgentName:  r.Agents[0].Name,
			Port:       8080,
			ShareLevel: codersdk.WorkspaceAgentPortShareLevelAuthenticated,
			Protocol:   codersdk.WorkspaceAgentPortShareProtocolHTTP,
		}
		created, err := client.UpsertWorkspaceAgentPortShare(ctx, r.Workspace.ID, req)
		require.NoError(t, err)
		req.ShareLevel = codersdk.WorkspaceAgentPortShareLevelPublic
		req.Protocol = codersdk.WorkspaceAgentPortShareProtocolHTTPS
		updated, err := client.UpsertWorkspaceAgentPortShare(ctx, r.Workspace.ID, req)
		require.NoError(t, err)
		err = client.DeleteWorkspaceAgentPortShare(ctx, r.Workspace.ID, codersdk.DeleteWorkspaceAgentPortShareRequest{
			AgentName: req.AgentName, Port: req.Port,
		})
		require.NoError(t, err)

		for _, tc := range []struct {
			action codersdk.AuditAction
			share  codersdk.WorkspaceAgentPortShare
		}{
			{codersdk.AuditActionCreate, created},
			{codersdk.AuditActionWrite, updated},
			{codersdk.AuditActionDelete, updated},
		} {
			log := find(ctx, t, r.Workspace.ID, codersdk.ResourceTypeWorkspaceAgentPortShare, tc.action)
			require.Equal(t, fmt.Sprintf("/@%s/%s", coderdtest.FirstUserParams.Username, r.Workspace.Name), log.ResourceLink)
			var fields struct {
				codersdk.WorkspaceAgentPortShare
				WorkspaceOwner string `json:"workspace_owner"`
			}
			require.NoError(t, json.Unmarshal(log.AdditionalFields, &fields))
			require.Equal(t, coderdtest.FirstUserParams.Username, fields.WorkspaceOwner)
			require.Equal(t, tc.share, fields.WorkspaceAgentPortShare)
			if tc.action == codersdk.AuditActionWrite {
				require.Equal(t, codersdk.AuditDiffField{Old: "authenticated", New: "public"}, log.Diff["share_level"])
				require.Equal(t, codersdk.AuditDiffField{Old: "http", New: "https"}, log.Diff["protocol"])
			}
		}
	})

	t.Run("CancelBuild", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		r := dbfake.WorkspaceBuild(t, db, workspace).Pending().Do()
		secret := dbgen.WorkspaceSecret(t, db, database.WorkspaceSecret{
			WorkspaceID:      r.Workspace.ID,
			WorkspaceBuildID: r.Build.ID,
		})
		err := client.CancelWorkspaceBuild(ctx, r.Build.ID, codersdk.CancelWorkspaceBuildParams{})
		require.NoError(t, err)
		log := find(ctx, t, r.Build.ID, codersdk.ResourceTypeWorkspaceBuild, codersdk.AuditActionCancel)
		require.NotEmpty(t, log.ResourceLink)
		var fields coderaudit.AdditionalFields
		require.NoError(t, json.Unmarshal(log.AdditionalFields, &fields))
		require.Equal(t, r.Workspace.ID, fields.WorkspaceID)
		require.Len(t, fields.WorkspaceSecrets, 1)
		require.Equal(t, secret.Name, fields.WorkspaceSecrets[0].Name)
		require.NotContains(t, string(log.AdditionalFields), secret.Value.String)
	})
}
