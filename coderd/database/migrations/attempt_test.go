package migrations_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/buildinfo"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/testutil"
)

// attemptsFS is migrationFS with the migration that adds the attempt tables
// as step_1.
func attemptsFS(t *testing.T, stmts ...string) fstest.MapFS {
	t.Helper()
	tables, err := os.ReadFile("000650_database_migration_attempts.up.sql")
	require.NoError(t, err)
	return migrationFS(append([]string{string(tables)}, stmts...)...)
}

type attemptRow struct {
	CoderVersion   string
	Initial        int
	Target         int
	Final          sql.NullInt64
	Finished       bool
	Applied        int
	FailedVersion  sql.NullInt64
	FailedSQLState sql.NullString
	HasXID         bool
	XactStatus     sql.NullString
}

func attemptRows(t *testing.T, db *sql.DB) []attemptRow {
	t.Helper()
	rows, err := db.Query(`
		SELECT coder_version, initial_schema_version, target_schema_version,
			final_schema_version, finished_at IS NOT NULL, applied, failed_version,
			failed_sqlstate, transaction_id IS NOT NULL, transaction_status
		FROM database_migration_attempts
		ORDER BY started_at, initial_schema_version
	`)
	require.NoError(t, err)
	defer rows.Close()
	var got []attemptRow
	for rows.Next() {
		var a attemptRow
		require.NoError(t, rows.Scan(&a.CoderVersion, &a.Initial, &a.Target, &a.Final, &a.Finished,
			&a.Applied, &a.FailedVersion, &a.FailedSQLState, &a.HasXID, &a.XactStatus))
		got = append(got, a)
	}
	require.NoError(t, rows.Err())
	return got
}

// versionRows lists the recorded migrations as initial schema version of the
// attempt, version and name.
func versionRows(t *testing.T, db *sql.DB) [][3]any {
	t.Helper()
	rows, err := db.Query(`
		SELECT a.initial_schema_version, v.version, v.name
		FROM database_migration_versions v
		JOIN database_migration_attempts a ON a.id = v.attempt_id
		ORDER BY v.version
	`)
	require.NoError(t, err)
	defer rows.Close()
	var got [][3]any
	for rows.Next() {
		var (
			initial, version int
			name             string
		)
		require.NoError(t, rows.Scan(&initial, &version, &name))
		got = append(got, [3]any{initial, version, name})
	}
	require.NoError(t, rows.Err())
	return got
}

func TestAttempts(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	committed := sql.NullString{String: "committed", Valid: true}

	// The first run is the upgrade that adds the tables: its record is
	// written after it commits.
	t.Run("Committed", func(t *testing.T) {
		t.Parallel()
		db := testSQLDB(t)
		require.NoError(t, migrations.Up(db, migrations.WithFS(attemptsFS(t, `CREATE TABLE a (id int);`))))
		require.NoError(t, migrations.Up(db, migrations.WithFS(attemptsFS(t,
			`CREATE TABLE a (id int);`, `CREATE TABLE b (id int);`, `CREATE TABLE c (id int);`))))

		v := buildinfo.Version()
		require.Equal(t, []attemptRow{
			{CoderVersion: v, Initial: 0, Target: 2, Final: sql.NullInt64{Int64: 2, Valid: true}, Finished: true, Applied: 2, HasXID: true, XactStatus: committed},
			{CoderVersion: v, Initial: 2, Target: 4, Final: sql.NullInt64{Int64: 4, Valid: true}, Finished: true, Applied: 2, HasXID: true, XactStatus: committed},
		}, attemptRows(t, db))
		require.Equal(t, [][3]any{
			{0, 1, "step_1"}, {0, 2, "step_2"}, {2, 3, "step_3"}, {2, 4, "step_4"},
		}, versionRows(t, db))
	})

	t.Run("RolledBack", func(t *testing.T) {
		t.Parallel()
		db := testSQLDB(t)
		require.NoError(t, migrations.Up(db, migrations.WithFS(attemptsFS(t, `CREATE TABLE a (id int PRIMARY KEY);`))))
		err := migrations.Up(db, migrations.WithFS(attemptsFS(t,
			`CREATE TABLE a (id int PRIMARY KEY);`, `CREATE TABLE b (id int);`, `INSERT INTO a VALUES (1), (1);`)))
		require.Error(t, err)

		got := attemptRows(t, db)
		require.Len(t, got, 2)
		require.Equal(t, attemptRow{
			CoderVersion:   buildinfo.Version(),
			Initial:        2,
			Target:         4,
			Final:          sql.NullInt64{Int64: 2, Valid: true},
			Finished:       true,
			FailedVersion:  sql.NullInt64{Int64: 4, Valid: true},
			FailedSQLState: sql.NullString{String: "23505", Valid: true},
			HasXID:         true,
			XactStatus:     sql.NullString{String: "aborted", Valid: true},
		}, got[1])
		// Migrations of a rolled back attempt are not recorded.
		require.Len(t, versionRows(t, db), 2)
	})

	t.Run("NoChange", func(t *testing.T) {
		t.Parallel()
		db := testSQLDB(t)
		fsys := attemptsFS(t, `CREATE TABLE a (id int);`)
		require.NoError(t, migrations.Up(db, migrations.WithFS(fsys)))
		require.NoError(t, migrations.Up(db, migrations.WithFS(fsys)))
		require.Len(t, attemptRows(t, db), 1)
	})

	// A record whose instance was stopped gets only its transaction_status
	// on the next start, unless that transaction is still in progress.
	t.Run("Interrupted", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db := testSQLDB(t)
		require.NoError(t, migrations.Up(db, migrations.WithFS(attemptsFS(t))))

		insertStarted := func(name string) *sql.Tx {
			tx, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			var xid string
			require.NoError(t, tx.QueryRowContext(ctx, `SELECT pg_current_xact_id()::text`).Scan(&xid))
			_, err = db.ExecContext(ctx, `
				INSERT INTO database_migration_attempts (
					id, coder_version, initial_schema_version, target_schema_version,
					started_at, transaction_id
				)
				VALUES (gen_random_uuid(), $1, 1, 2, now(), $2::xid8)
			`, name, xid)
			require.NoError(t, err)
			return tx
		}
		stopped := insertStarted("stopped")
		require.NoError(t, stopped.Rollback())
		running := insertStarted("running")
		defer func() { _ = running.Rollback() }()

		require.NoError(t, migrations.Up(db, migrations.WithFS(attemptsFS(t, `CREATE TABLE a (id int);`))))

		status := map[string]sql.NullString{}
		for _, a := range attemptRows(t, db) {
			if a.CoderVersion == "stopped" || a.CoderVersion == "running" {
				require.False(t, a.Finished)
				status[a.CoderVersion] = a.XactStatus
			}
		}
		require.Equal(t, map[string]sql.NullString{
			"stopped": {String: "aborted", Valid: true},
			"running": {},
		}, status)
	})

	// The start of the record is saved while the migration runs.
	t.Run("StartSavedDuringMigration", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db := testSQLDB(t)
		require.NoError(t, migrations.Up(db, migrations.WithFS(attemptsFS(t, `CREATE TABLE a (id int);`))))

		blocker, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = blocker.ExecContext(ctx, `LOCK TABLE a`)
		require.NoError(t, err)

		done := make(chan error, 1)
		go func() {
			done <- migrations.Up(db, migrations.WithFS(attemptsFS(t, `CREATE TABLE a (id int);`, `INSERT INTO a VALUES (1);`)))
		}()

		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			var n int
			err := db.QueryRowContext(ctx, `
				SELECT count(*) FROM database_migration_attempts
				WHERE initial_schema_version = 2
					AND finished_at IS NULL
					AND transaction_id IS NOT NULL
			`).Scan(&n)
			return err == nil && n == 1
		}, testutil.IntervalFast)

		require.NoError(t, blocker.Rollback())
		require.NoError(t, testutil.RequireReceive(ctx, t, done))
		got := attemptRows(t, db)
		require.Len(t, got, 2)
		require.True(t, got[1].Finished)
		require.Equal(t, committed, got[1].XactStatus)
	})
}
