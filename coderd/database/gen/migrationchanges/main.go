// Command migrationchanges records the table changes of each migration in
// coderd/database/migrations/changes.json. It runs the migrations on an empty
// Postgres with the triggers in changes.sql, so the changes come from what
// Postgres reports, not from parsing the migration SQL.
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database/gen/internal/scratchdb"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/scripts/atomicwrite"
)

//go:embed changes.sql
var triggersSQL string

func main() {
	ctx := context.Background()
	connection, stop, err := scratchdb.Open()
	if err != nil {
		panic(xerrors.Errorf("open postgres: %w", err))
	}
	defer stop()

	connection, err = createDatabase(ctx, connection)
	if err != nil {
		panic(err)
	}
	db, err := sql.Open("postgres", connection)
	if err != nil {
		panic(xerrors.Errorf("open database: %w", err))
	}
	defer db.Close()

	changes, err := record(ctx, db)
	if err != nil {
		panic(err)
	}
	data, err := encode(changes)
	if err != nil {
		panic(err)
	}

	_, mainPath, _, ok := runtime.Caller(0)
	if !ok {
		panic("couldn't get caller path")
	}
	err = atomicwrite.File(filepath.Join(mainPath, "..", "..", "..", "migrations", "changes.json"), data)
	if err != nil {
		panic(xerrors.Errorf("write changes.json: %w", err))
	}
}

// databaseName is the database that the migrations run in.
const databaseName = "migrationchanges"

// createDatabase creates an empty database on the server at connection and
// returns its connection URL. The migrations must run from the first one, and
// the database scratchdb returns may have them applied already.
func createDatabase(ctx context.Context, connection string) (string, error) {
	db, err := sql.Open("postgres", connection)
	if err != nil {
		return "", xerrors.Errorf("open postgres: %w", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "CREATE DATABASE "+databaseName+" TEMPLATE template0"); err != nil {
		return "", xerrors.Errorf("create database: %w", err)
	}
	u, err := url.Parse(connection)
	if err != nil {
		return "", xerrors.Errorf("parse connection url: %w", err)
	}
	u.Path = "/" + databaseName
	return u.String(), nil
}

// record creates the triggers, runs the migrations and returns the changes the
// triggers recorded, by migration version.
func record(ctx context.Context, db *sql.DB, opts ...migrations.Option) (map[int][]migrations.Change, error) {
	if _, err := db.ExecContext(ctx, triggersSQL); err != nil {
		return nil, xerrors.Errorf("create triggers: %w", err)
	}
	if err := migrations.Up(db, opts...); err != nil {
		return nil, xerrors.Errorf("run migrations: %w", err)
	}
	return readChanges(ctx, db)
}

// changesQuery reads the recorded changes in the order Postgres reported them.
// It skips scans of tables that the same migration creates: such a table does
// not exist before the upgrade.
const changesQuery = `
SELECT version, kind, table_name, coalesce(column_name, ''), coalesce(new_table, '')
FROM migrationchanges.changes c
WHERE NOT (c.kind = 'SCAN' AND EXISTS (
	SELECT 1 FROM migrationchanges.changes created
	WHERE created.version = c.version
		AND created.table_id = c.table_id
		AND created.kind IN ('CREATE TABLE', 'CREATE TABLE AS', 'SELECT INTO')
))
ORDER BY change_id`

// readChanges returns the changes the triggers recorded, by migration version.
func readChanges(ctx context.Context, db *sql.DB) (map[int][]migrations.Change, error) {
	rows, err := db.QueryContext(ctx, changesQuery)
	if err != nil {
		return nil, xerrors.Errorf("read changes: %w", err)
	}
	defer rows.Close()
	changes := map[int][]migrations.Change{}
	for rows.Next() {
		var (
			version int
			c       migrations.Change
		)
		if err := rows.Scan(&version, &c.Kind, &c.Table, &c.Column, &c.NewTable); err != nil {
			return nil, xerrors.Errorf("scan change: %w", err)
		}
		changes[version] = append(changes[version], c)
	}
	if err := rows.Err(); err != nil {
		return nil, xerrors.Errorf("read changes: %w", err)
	}
	return changes, nil
}

// encode writes one change per line under the zero-padded version, as in the
// migration file names, so a new migration adds only a few lines.
func encode(changes map[int][]migrations.Change) ([]byte, error) {
	entries := make([]string, 0, len(changes))
	for _, v := range slices.Sorted(maps.Keys(changes)) {
		lines := make([]string, 0, len(changes[v]))
		for _, c := range changes[v] {
			line, err := json.Marshal(c)
			if err != nil {
				return nil, xerrors.Errorf("marshal change: %w", err)
			}
			lines = append(lines, "    "+string(line))
		}
		entries = append(entries, fmt.Sprintf("  \"%06d\": [\n%s\n  ]", v, strings.Join(lines, ",\n")))
	}
	return []byte("{\n" + strings.Join(entries, ",\n") + "\n}\n"), nil
}
