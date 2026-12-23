package cli_test

import (
	"bytes"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli"
	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/telemetry"
	"github.com/coder/coder/v2/testutil"
)

func TestServerMigrationPreflightCheck(t *testing.T) {
	t.Parallel()

	t.Run("UpToDate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		connectionURL, err := dbtestutil.Open(t)
		require.NoError(t, err)
		sqlDB, err := sql.Open("postgres", connectionURL)
		require.NoError(t, err)
		defer sqlDB.Close()
		db := database.New(sqlDB)
		deploymentID := uuid.NewString()
		require.NoError(t, db.InsertDeploymentID(ctx, deploymentID))
		require.NoError(t, db.UpsertTelemetryItem(ctx, database.UpsertTelemetryItemParams{
			Key:   string(telemetry.TelemetryItemKeyTelemetryEnabled),
			Value: "true",
		}))
		telemetryURL, _, snapshots := mockTelemetryServer(t)

		inv, _ := clitest.New(t, "server", "migration-preflight-check", "--postgres-url", connectionURL, "--telemetry", "--telemetry-url", telemetryURL.String())
		var stdout bytes.Buffer
		inv.Stdout = &stdout
		require.NoError(t, inv.WithContext(ctx).Run())
		require.Equal(t, "No pending migrations.\n", stdout.String())
		snapshot := testutil.RequireReceive(ctx, t, snapshots)
		require.Equal(t, deploymentID, snapshot.DeploymentID)
		require.Len(t, snapshot.MigrationPreflightChecks, 1)
		require.Equal(t, telemetry.MigrationPreflightResultOK, snapshot.MigrationPreflightChecks[0].Result)
	})

	t.Run("Dirty", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		connectionURL, err := dbtestutil.Open(t)
		require.NoError(t, err)
		sqlDB, err := sql.Open("postgres", connectionURL)
		require.NoError(t, err)
		defer sqlDB.Close()
		_, err = sqlDB.ExecContext(ctx, `UPDATE schema_migrations SET version = 546, dirty = true`)
		require.NoError(t, err)

		inv, _ := clitest.New(t, "server", "migration-preflight-check", "--postgres-url", connectionURL)
		var stdout bytes.Buffer
		inv.Stdout = &stdout
		require.ErrorIs(t, inv.WithContext(ctx).Run(), cli.ErrSilent)
		require.Equal(t, "Cannot run preflight check: database schema is dirty at version 546. Contact Coder support.\n", stdout.String())
	})
}
