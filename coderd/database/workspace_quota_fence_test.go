package database_test

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/testutil"
)

// TestWorkspaceQuotaFenceTriggers covers when the database bumps an owner's
// workspace quota fence row.
func TestWorkspaceQuotaFenceTriggers(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	owner := dbgen.User(t, db, database.User{})
	newOwner := dbgen.User(t, db, database.User{})
	orgID := dbfake.Organization(t, db).Members(owner, newOwner).Do().Org.ID

	fenceVersion := func(ownerID uuid.UUID) (int64, bool) {
		t.Helper()
		var version int64
		err := sqlDB.QueryRowContext(ctx, `
			SELECT version FROM workspace_quota_fences
			WHERE owner_id = $1 AND organization_id = $2
		`, ownerID, orgID).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false
		}
		require.NoError(t, err)
		return version, true
	}
	setCost := func(buildID uuid.UUID, cost int32) {
		t.Helper()
		require.NoError(t, db.UpdateWorkspaceBuildCostByID(ctx, database.UpdateWorkspaceBuildCostByIDParams{ID: buildID, DailyCost: cost}))
	}
	ws := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: orgID, OwnerID: owner.ID}).Do()

	_, ok := fenceVersion(owner.ID)
	require.False(t, ok)

	// A cost change creates the row, then bumps it.
	setCost(ws.Build.ID, 5)
	version, ok := fenceVersion(owner.ID)
	require.True(t, ok)
	require.Zero(t, version)
	setCost(ws.Build.ID, 7)
	version, _ = fenceVersion(owner.ID)
	require.EqualValues(t, 1, version)

	// A write that keeps the cost does not.
	setCost(ws.Build.ID, 7)
	version, _ = fenceVersion(owner.ID)
	require.EqualValues(t, 1, version)

	// An owner change bumps the new owner's row only, at commit.
	owned := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: orgID, OwnerID: newOwner.ID}).Do()
	setCost(owned.Build.ID, 3)
	newOwnerVersion, ok := fenceVersion(newOwner.ID)
	require.True(t, ok)

	claim, err := sqlDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = claim.Rollback() }()
	_, err = claim.ExecContext(ctx, `UPDATE workspaces SET owner_id = $1 WHERE id = $2`, newOwner.ID, ws.Workspace.ID)
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `
		SELECT 1 FROM workspace_quota_fences
		WHERE owner_id = $1 AND organization_id = $2
		FOR UPDATE NOWAIT
	`, newOwner.ID, orgID)
	require.NoError(t, err, "the owner change locked the new owner's fence row before it committed")
	require.NoError(t, claim.Commit())

	version, _ = fenceVersion(newOwner.ID)
	require.Equal(t, newOwnerVersion+1, version)
	version, _ = fenceVersion(owner.ID)
	require.EqualValues(t, 1, version)
}
