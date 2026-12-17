package main

import (
	"database/sql"
	"fmt"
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
	connection, err := dbtestutil.Open(t, dbtestutil.WithDBFrom("template0"))
	require.NoError(t, err)
	db, err := sql.Open("postgres", connection)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	// Each step is one migration and the changes the triggers should record
	// for it.
	steps := []struct {
		sql  string
		want []migrations.Change
	}{
		// The index build scans the new table, which is skipped.
		{`CREATE TABLE a (id int PRIMARY KEY, v text);`, []migrations.Change{
			{Kind: "CREATE TABLE", Table: "a"},
			{Kind: "CREATE INDEX", Table: "a"},
		}},
		{`INSERT INTO a VALUES (1, 'x'); UPDATE a SET v = 'y'; DELETE FROM a; TRUNCATE a;`, []migrations.Change{
			{Kind: "INSERT", Table: "a"},
			{Kind: "UPDATE", Table: "a"},
			{Kind: "DELETE", Table: "a"},
			{Kind: "TRUNCATE", Table: "a"},
		}},
		// Checking NOT NULL reads the whole table.
		{`ALTER TABLE a ALTER COLUMN v SET NOT NULL;`, []migrations.Change{
			{Kind: "ALTER TABLE", Table: "a"},
			{Kind: "SCAN", Table: "a"},
		}},
		// A rewrite reads the whole table too, so no SCAN.
		{`ALTER TABLE a ALTER COLUMN id TYPE bigint;`, []migrations.Change{
			{Kind: "REWRITE", Table: "a"},
			{Kind: "ALTER TABLE", Table: "a"},
		}},
		{`ALTER TABLE a RENAME COLUMN v TO w;`, []migrations.Change{
			{Kind: "RENAME COLUMN", Table: "a", Column: "w"},
		}},
		{`ALTER TABLE a DROP COLUMN w;`, []migrations.Change{
			{Kind: "DROP COLUMN", Table: "a", Column: "w"},
			{Kind: "ALTER TABLE", Table: "a"},
		}},
		{`ALTER TABLE a RENAME TO b;`, []migrations.Change{
			{Kind: "RENAME TABLE", Table: "a", NewTable: "b"},
			{Kind: "ALTER TABLE", Table: "b"},
		}},
		{`ALTER TABLE b RENAME TO c;`, []migrations.Change{
			{Kind: "RENAME TABLE", Table: "b", NewTable: "c"},
			{Kind: "ALTER TABLE", Table: "c"},
		}},
		// Types and temporary tables are not tables of the database.
		{sql: `CREATE TYPE e AS ENUM ('one'); CREATE TEMP TABLE t AS SELECT 1 AS x;`},
		{`DROP TABLE c; CREATE TABLE d (id int);`, []migrations.Change{
			{Kind: "DROP TABLE", Table: "c"},
			{Kind: "CREATE TABLE", Table: "d"},
		}},
	}
	fsys := fstest.MapFS{}
	for i, s := range steps {
		fsys[fmt.Sprintf("%06d_step_%d.up.sql", i+1, i+1)] = &fstest.MapFile{Data: []byte(s.sql)}
	}

	ctx := testutil.Context(t, testutil.WaitLong)
	got, err := record(ctx, db, migrations.WithFS(fsys))
	require.NoError(t, err)
	for i, s := range steps {
		require.Equal(t, s.want, got[i+1], s.sql)
	}

	// Writes after the migrations ran belong to no migration.
	_, err = db.ExecContext(ctx, `INSERT INTO d VALUES (1)`)
	require.NoError(t, err)
	after, err := readChanges(ctx, db)
	require.NoError(t, err)
	require.Equal(t, got, after)
}
