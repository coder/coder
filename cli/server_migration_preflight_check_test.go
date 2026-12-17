package cli_test

import (
	"bytes"
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/buildinfo"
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

		inv, _ := clitest.New(t, "server", "migration-preflight-check", "--postgres-url", connectionURL, "--telemetry=false")
		var stdout bytes.Buffer
		inv.Stdout = &stdout
		require.NoError(t, inv.WithContext(ctx).Run())
		require.Equal(t, "No pending migrations.\n", stdout.String())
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

		inv, _ := clitest.New(t, "server", "migration-preflight-check", "--postgres-url", connectionURL, "--telemetry=false")
		var stdout bytes.Buffer
		inv.Stdout = &stdout
		require.ErrorIs(t, inv.WithContext(ctx).Run(), cli.ErrSilent)
		require.Equal(t, "Cannot run preflight check: database schema is dirty at version 546. Contact Coder support.\n", stdout.String())
	})
}

func TestServerMigrationPreflightCheckTelemetry(t *testing.T) {
	t.Parallel()

	// setup returns a migrated database whose deployment has the given
	// telemetry_enabled item.
	setup := func(ctx context.Context, t *testing.T, telemetryEnabled string) (connectionURL string, sqlDB *sql.DB, deploymentID string) {
		t.Helper()
		connectionURL, err := dbtestutil.Open(t)
		require.NoError(t, err)
		sqlDB, err = sql.Open("postgres", connectionURL)
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB.Close() })
		db := database.New(sqlDB)
		deploymentID = uuid.NewString()
		require.NoError(t, db.InsertDeploymentID(ctx, deploymentID))
		require.NoError(t, db.UpsertTelemetryItem(ctx, database.UpsertTelemetryItemParams{
			Key:   string(telemetry.TelemetryItemKeyTelemetryEnabled),
			Value: telemetryEnabled,
		}))
		return connectionURL, sqlDB, deploymentID
	}

	t.Run("Pending", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		connectionURL, sqlDB, deploymentID := setup(ctx, t, "true")
		var latest int64
		require.NoError(t, sqlDB.QueryRowContext(ctx, `UPDATE schema_migrations SET version = version - 1 RETURNING version + 1`).Scan(&latest))
		telemetryURL, _, snapshots := mockTelemetryServer(t)

		inv, _ := clitest.New(t, "server", "migration-preflight-check", "--postgres-url", connectionURL, "--telemetry", "--telemetry-url", telemetryURL.String())
		require.NoError(t, inv.WithContext(ctx).Run())
		require.Equal(t, &telemetry.Snapshot{
			DeploymentID: deploymentID,
			MigrationPreflightChecks: []telemetry.MigrationPreflightCheck{{
				CoderVersion:  buildinfo.Version(),
				Result:        telemetry.MigrationPreflightResultOK,
				FromVersion:   new(latest - 1),
				TargetVersion: new(latest),
				PendingCount:  new(int64(1)),
				Conditions: telemetry.MigrationPreflightConditions{
					MigrationLockHeld:       new(false),
					VersionMismatchDetected: new(false),
				},
			}},
		}, testutil.RequireReceive(ctx, t, snapshots))
	})

	t.Run("Dirty", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		connectionURL, sqlDB, deploymentID := setup(ctx, t, "true")
		_, err := sqlDB.ExecContext(ctx, `UPDATE schema_migrations SET version = 546, dirty = true`)
		require.NoError(t, err)
		telemetryURL, _, snapshots := mockTelemetryServer(t)

		inv, _ := clitest.New(t, "server", "migration-preflight-check", "--postgres-url", connectionURL, "--telemetry", "--telemetry-url", telemetryURL.String())
		require.ErrorIs(t, inv.WithContext(ctx).Run(), cli.ErrSilent)
		require.Equal(t, &telemetry.Snapshot{
			DeploymentID: deploymentID,
			MigrationPreflightChecks: []telemetry.MigrationPreflightCheck{{
				CoderVersion: buildinfo.Version(),
				Result:       telemetry.MigrationPreflightResultDirty,
				FromVersion:  new(int64(546)),
				Conditions: telemetry.MigrationPreflightConditions{
					MigrationLockHeld: new(false),
				},
			}},
		}, testutil.RequireReceive(ctx, t, snapshots))
	})

	t.Run("Error", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		connectionURL, sqlDB, deploymentID := setup(ctx, t, "true")
		// A version this binary doesn't know fails the check.
		_, err := sqlDB.ExecContext(ctx, `UPDATE schema_migrations SET version = 999999`)
		require.NoError(t, err)
		telemetryURL, _, snapshots := mockTelemetryServer(t)

		inv, _ := clitest.New(t, "server", "migration-preflight-check", "--postgres-url", connectionURL, "--telemetry", "--telemetry-url", telemetryURL.String())
		require.ErrorContains(t, inv.WithContext(ctx).Run(), "999999")
		require.Equal(t, &telemetry.Snapshot{
			DeploymentID: deploymentID,
			MigrationPreflightChecks: []telemetry.MigrationPreflightCheck{{
				CoderVersion: buildinfo.Version(),
				Result:       telemetry.MigrationPreflightResultError,
			}},
		}, testutil.RequireReceive(ctx, t, snapshots))
	})

	for _, tc := range []struct {
		name             string
		telemetryEnabled string
		flag             string
	}{
		{name: "DisabledByFlag", telemetryEnabled: "true", flag: "--telemetry=false"},
		{name: "DisabledForDeployment", telemetryEnabled: "false", flag: "--telemetry=true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			connectionURL, _, _ := setup(ctx, t, tc.telemetryEnabled)
			telemetryURL, _, snapshots := mockTelemetryServer(t)

			inv, _ := clitest.New(t, "server", "migration-preflight-check", "--postgres-url", connectionURL, tc.flag, "--telemetry-url", telemetryURL.String())
			require.NoError(t, inv.WithContext(ctx).Run())
			// The command sends before it returns.
			require.Empty(t, snapshots)
		})
	}
}
