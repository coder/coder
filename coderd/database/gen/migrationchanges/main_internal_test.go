package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/testutil"
)

func TestRecord(t *testing.T) {
	t.Parallel()

	// dbtestutil.Open clones an already migrated database by default, but the
	// migrations here must start from an empty one.
	connection, err := dbtestutil.Open(t, dbtestutil.WithDBFrom("template1"))
	require.NoError(t, err)
	db, err := sql.Open("postgres", connection)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	// One migration per statement list, so each change shows which migration
	// it belongs to.
	stmts := []string{
		`CREATE TABLE a (id int PRIMARY KEY, v text);`,
		`INSERT INTO a VALUES (1, 'x'); UPDATE a SET v = 'y'; DELETE FROM a; TRUNCATE a;`,
		`ALTER TABLE a ALTER COLUMN v SET NOT NULL;`,
		`ALTER TABLE a ALTER COLUMN id TYPE bigint;`,
		`ALTER TABLE a RENAME COLUMN v TO w;`,
		`ALTER TABLE a DROP COLUMN w;`,
		`ALTER TABLE a RENAME TO b;`,
		`ALTER TABLE b RENAME TO c;`,
		`CREATE TYPE e AS ENUM ('one'); CREATE TEMP TABLE t AS SELECT 1 AS x;`,
		`DROP TABLE c; CREATE TABLE d (id int);`,
	}
	fsys := fstest.MapFS{}
	for i, stmt := range stmts {
		fsys[fmt.Sprintf("%06d_step_%d.up.sql", i+1, i+1)] = &fstest.MapFile{Data: []byte(stmt)}
	}

	ctx := testutil.Context(t, testutil.WaitLong)
	got, err := record(ctx, db, migrations.WithFS(fsys))
	require.NoError(t, err)
	require.Equal(t, map[int][]migrations.Change{
		// The index build scans the new table, which is skipped.
		1: {
			{Kind: "CREATE TABLE", Table: "a"},
			{Kind: "CREATE INDEX", Table: "a"},
		},
		2: {
			{Kind: "INSERT", Table: "a"},
			{Kind: "UPDATE", Table: "a"},
			{Kind: "DELETE", Table: "a"},
			{Kind: "TRUNCATE", Table: "a"},
		},
		// Checking NOT NULL reads the whole table.
		3: {
			{Kind: "ALTER TABLE", Table: "a"},
			{Kind: "SCAN", Table: "a"},
		},
		// A rewrite reads the whole table too, so no SCAN.
		4: {
			{Kind: "REWRITE", Table: "a"},
			{Kind: "ALTER TABLE", Table: "a"},
		},
		5: {
			{Kind: "RENAME COLUMN", Table: "a", Column: "w"},
		},
		6: {
			{Kind: "DROP COLUMN", Table: "a", Column: "w"},
			{Kind: "ALTER TABLE", Table: "a"},
		},
		7: {
			{Kind: "RENAME TABLE", Table: "a", NewTable: "b"},
			{Kind: "ALTER TABLE", Table: "b"},
		},
		8: {
			{Kind: "RENAME TABLE", Table: "b", NewTable: "c"},
			{Kind: "ALTER TABLE", Table: "c"},
		},
		// Types and temporary tables are not tables of the database, so
		// migration 9 has no changes.
		10: {
			{Kind: "DROP TABLE", Table: "c"},
			{Kind: "CREATE TABLE", Table: "d"},
		},
	}, got)

	// Writes after the migrations ran belong to no migration.
	_, err = db.ExecContext(ctx, `INSERT INTO d VALUES (1)`)
	require.NoError(t, err)
	after, err := readChanges(ctx, db)
	require.NoError(t, err)
	require.Equal(t, got, after)
}

// TestChangesJSON checks two migrations in the committed changes.json:
// 101 renames a table, and 371 deletes, backfills, constrains and drops
// columns of a large table.
func TestChangesJSON(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../../migrations/changes.json")
	require.NoError(t, err)
	var changes map[string][]migrations.Change
	require.NoError(t, json.Unmarshal(data, &changes))

	require.Equal(t, []migrations.Change{
		{Kind: "RENAME TABLE", Table: "agent_stats", NewTable: "workspace_agent_stats"},
		{Kind: "ALTER TABLE", Table: "workspace_agent_stats"},
		{Kind: "ALTER TABLE", Table: "workspace_agent_stats"},
		{Kind: "ALTER TABLE", Table: "workspace_agent_stats"},
		{Kind: "ALTER TABLE", Table: "workspace_agent_stats"},
		{Kind: "ALTER TABLE", Table: "workspace_agent_stats"},
		{Kind: "ALTER TABLE", Table: "workspace_agent_stats"},
		{Kind: "ALTER TABLE", Table: "workspace_agent_stats"},
		{Kind: "UPDATE", Table: "workspace_agent_stats"},
		{Kind: "DROP COLUMN", Table: "workspace_agent_stats", Column: "payload"},
		{Kind: "ALTER TABLE", Table: "workspace_agent_stats"},
	}, changes["000101"])

	require.Equal(t, []migrations.Change{
		{Kind: "DELETE", Table: "api_keys"},
		{Kind: "ALTER TABLE", Table: "api_keys"},
		{Kind: "ALTER TABLE", Table: "api_keys"},
		{Kind: "UPDATE", Table: "api_keys"},
		{Kind: "ALTER TABLE", Table: "api_keys"},
		{Kind: "SCAN", Table: "api_keys"},
		{Kind: "ALTER TABLE", Table: "api_keys"},
		{Kind: "SCAN", Table: "api_keys"},
		{Kind: "DROP COLUMN", Table: "api_keys", Column: "scope"},
		{Kind: "ALTER TABLE", Table: "api_keys"},
	}, changes["000371"])
}
