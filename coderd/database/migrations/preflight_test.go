package migrations_test

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/dustin/go-humanize"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/testutil"
)

func TestPreflightRender(t *testing.T) {
	t.Parallel()

	change := func(m migrations.Migration, kind, table, column string, size, rows int64) migrations.TableChange {
		return migrations.TableChange{
			Migration: m,
			Change:    migrations.Change{Kind: kind, Table: table, Column: column},
			Size:      size,
			Rows:      rows,
		}
	}
	apiKeys := func(kind, column string) migrations.TableChange {
		m := migrations.Migration{Version: 371, Name: "api_key_scopes_array_allow_list"}
		return change(m, kind, "api_keys", column, 101*humanize.MiByte, 500000)
	}
	agentStats := func(kind, column string) migrations.TableChange {
		m := migrations.Migration{Version: 101, Name: "workspace_agent_stats_tableify"}
		return change(m, kind, "workspace_agent_stats", column, 46*humanize.MiByte, 200000)
	}
	rename := agentStats("RENAME TABLE", "")
	rename.Table, rename.NewTable = "agent_stats", "workspace_agent_stats"
	m547 := migrations.Migration{Version: 547, Name: "mcp_server_oauth2_revocation_url"}
	m548 := migrations.Migration{Version: 548, Name: "drop_chat_gateway_key_columns"}

	for _, tc := range []struct {
		name  string
		check migrations.PreflightCheck
	}{
		{name: "pending", check: migrations.PreflightCheck{
			FromVersion:   370,
			TargetVersion: 371,
			PendingCount:  1,
			Changes: []migrations.TableChange{
				apiKeys("ALTER TABLE", ""), apiKeys("ALTER TABLE", ""),
				apiKeys("UPDATE", ""), apiKeys("UPDATE", ""),
				apiKeys("ALTER TABLE", ""), apiKeys("SCAN", ""),
				apiKeys("ALTER TABLE", ""), apiKeys("SCAN", ""),
				apiKeys("DROP COLUMN", "scope"), apiKeys("ALTER TABLE", ""),
			},
		}},
		{name: "rename", check: migrations.PreflightCheck{
			FromVersion:   100,
			TargetVersion: 101,
			PendingCount:  1,
			Changes: []migrations.TableChange{
				rename,
				agentStats("ALTER TABLE", ""), agentStats("ALTER TABLE", ""),
				agentStats("ALTER TABLE", ""), agentStats("ALTER TABLE", ""),
				agentStats("ALTER TABLE", ""), agentStats("ALTER TABLE", ""),
				agentStats("ALTER TABLE", ""), agentStats("UPDATE", ""),
				agentStats("DROP COLUMN", "payload"), agentStats("ALTER TABLE", ""),
			},
		}},
		// An empty table shows 0 and a table without an estimate shows -.
		{name: "version_mismatch", check: migrations.PreflightCheck{
			Conditions:    migrations.Conditions{ConnectedVersions: []string{"v2.28.0", "v2.29.0"}},
			FromVersion:   546,
			TargetVersion: 548,
			PendingCount:  2,
			Changes: []migrations.TableChange{
				change(m547, "ALTER TABLE", "mcp_server_configs", "", 40*humanize.KiByte, -1),
				change(m548, "DROP COLUMN", "chat_messages", "api_key_id", 88*humanize.KiByte, 100),
				change(m548, "ALTER TABLE", "chat_messages", "", 88*humanize.KiByte, 100),
				change(m548, "DROP COLUMN", "chat_queued_messages", "api_key_id", 24*humanize.KiByte, 0),
				change(m548, "ALTER TABLE", "chat_queued_messages", "", 24*humanize.KiByte, 0),
			},
		}},
		// A migration that changes no table counts as pending but has no rows.
		{name: "empty_db", check: migrations.PreflightCheck{
			FromVersion:   -1,
			TargetVersion: 2,
			PendingCount:  2,
			Changes: []migrations.TableChange{
				change(migrations.Migration{Version: 1, Name: "initial"}, "CREATE TABLE", "users", "", -1, -1),
			},
		}},
		{name: "lock_held", check: migrations.PreflightCheck{
			Conditions: migrations.Conditions{MigrationLockHeld: true},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			require.NoError(t, tc.check.Render(&out))
			migrations.RequireGolden(t, "preflight/"+tc.name, out.String())
		})
	}
}

func TestPreflight(t *testing.T) {
	t.Parallel()

	t.Run("RenamedTable", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db := testSQLDB(t)
		stepTo(t, db, 100)

		sink := testutil.NewFakeSink(t)
		check, err := migrations.Preflight(ctx, sink.Logger(), db)
		require.NoError(t, err)
		// Every table that a pending migration changes and that exists at 100
		// is found under its name at 100.
		require.Empty(t, sink.Entries())
		require.Equal(t, 100, check.FromVersion)
		rename := check.Changes[0]
		require.Equal(t, migrations.Migration{Version: 101, Name: "workspace_agent_stats_tableify"}, rename.Migration)
		require.Equal(t, "agent_stats", rename.Table)
		require.Equal(t, "workspace_agent_stats", rename.NewTable)
		// Migration 101 renames agent_stats, so every change is looked up
		// under that name.
		var size int64
		require.NoError(t, db.QueryRowContext(ctx, `SELECT pg_total_relation_size('agent_stats')`).Scan(&size))
		for _, c := range check.Changes {
			if c.Version == 101 {
				require.Equal(t, size, c.Size, c.Kind)
			}
		}

		// A lock held by a running migration makes the lookup time out, and
		// the check continues.
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(ctx, `LOCK TABLE agent_stats IN ACCESS EXCLUSIVE MODE`)
		require.NoError(t, err)
		sink = testutil.NewFakeSink(t)
		check, err = migrations.Preflight(ctx, sink.Logger(), db)
		require.NoError(t, err)
		require.Equal(t, int64(-1), check.Changes[0].Size)
		warnings := sink.Entries()
		require.Len(t, warnings, 1)
		require.Equal(t, slog.LevelWarn, warnings[0].Level)
		require.Equal(t, "agent_stats", warnings[0].Fields[0].Value)
	})

	t.Run("EmptyDatabase", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db := testSQLDB(t)

		check, err := migrations.Preflight(ctx, testutil.Logger(t), db)
		require.NoError(t, err)
		require.Equal(t, -1, check.FromVersion)
		ups, err := filepath.Glob("*.up.sql")
		require.NoError(t, err)
		require.Equal(t, len(ups), check.PendingCount)
		// Glob sorts the files, so the last one is the latest migration.
		latest, err := strconv.Atoi(filepath.Base(ups[len(ups)-1])[:6])
		require.NoError(t, err)
		require.Equal(t, latest, check.TargetVersion)
		for _, c := range check.Changes {
			require.Equal(t, int64(-1), c.Size, "%d %s %s", c.Version, c.Kind, c.Table)
		}
		require.Empty(t, check.Conditions.ConnectedVersions)
		// Unlike a migration, the check doesn't create schema_migrations.
		var tables int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema()`).Scan(&tables))
		require.Zero(t, tables)
	})

	t.Run("UnknownVersion", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db := testSQLDB(t)
		stepTo(t, db, 1)
		_, err := db.ExecContext(ctx, `UPDATE schema_migrations SET version = 999999`)
		require.NoError(t, err)

		_, err = migrations.Preflight(ctx, testutil.Logger(t), db)
		require.ErrorContains(t, err, "999999")
	})

	t.Run("LockHeld", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db := testSQLDB(t)
		conn, err := db.Conn(ctx)
		require.NoError(t, err)
		defer conn.Close()
		_, err = conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrations.LockID)
		require.NoError(t, err)

		check, err := migrations.Preflight(ctx, testutil.Logger(t), db)
		require.NoError(t, err)
		require.Equal(t, migrations.PreflightCheck{
			Conditions: migrations.Conditions{MigrationLockHeld: true},
		}, check)
	})

	t.Run("ConnectedVersions", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		connectionURL, err := dbtestutil.Open(t)
		require.NoError(t, err)
		db, err := sql.Open("postgres", connectionURL)
		require.NoError(t, err)
		defer db.Close()
		_, err = db.ExecContext(ctx, `
			INSERT INTO replicas (id, created_at, started_at, stopped_at, updated_at, hostname, region_id, relay_address, database_latency, version, "primary")
			VALUES
				(gen_random_uuid(), now(), now(), NULL, now(), '', 0, '', 0, 'v2.29.0', true),
				(gen_random_uuid(), now(), now(), NULL, now(), '', 0, '', 0, 'v2.29.0', true),
				(gen_random_uuid(), now(), now(), NULL, now(), '', 0, '', 0, 'v2.30.0', true),
				-- Not running coder server replicas: stopped, stale and a
				-- workspace proxy.
				(gen_random_uuid(), now(), now(), now(), now(), '', 0, '', 0, 'v2.27.0', false),
				(gen_random_uuid(), now(), now(), NULL, now() - interval '1 minute', '', 0, '', 0, 'v2.26.0', true),
				(gen_random_uuid(), now(), now(), NULL, now(), '', 0, '', 0, 'v2.25.0', false)`)
		require.NoError(t, err)

		check, err := migrations.Preflight(ctx, testutil.Logger(t), db)
		require.NoError(t, err)
		require.Zero(t, check.PendingCount)
		require.Equal(t, check.FromVersion, check.TargetVersion)
		require.Equal(t, []string{"v2.29.0", "v2.30.0"}, check.Conditions.ConnectedVersions)
	})
}
