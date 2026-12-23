package migrations

import (
	_ "embed"
	"encoding/json"

	"golang.org/x/xerrors"
)

//go:embed changes.json
var changesJSON []byte

// Change is a change to a table that Postgres reported while a migration ran.
// coderd/database/gen/migrationchanges records them in changes.json.
type Change struct {
	// Kind is REWRITE, SCAN, INSERT, UPDATE, DELETE, TRUNCATE, DROP TABLE,
	// DROP COLUMN, RENAME TABLE, RENAME COLUMN, or the command tag of any
	// other schema change, such as ALTER TABLE.
	Kind  string `json:"kind"`
	Table string `json:"table"`
	// Column is set only for DROP COLUMN and RENAME COLUMN, the changes for
	// which Postgres reports the column.
	Column string `json:"column,omitempty"`
	// NewTable is set only for RENAME TABLE.
	NewTable string `json:"new_table,omitempty"`
}

// loadChanges returns changes.json by migration version.
// A migration that changes no table has no entry.
func loadChanges() (map[int][]Change, error) {
	var changes map[int][]Change
	if err := json.Unmarshal(changesJSON, &changes); err != nil {
		return nil, xerrors.Errorf("decode changes.json: %w", err)
	}
	return changes, nil
}
