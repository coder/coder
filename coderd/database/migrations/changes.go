package migrations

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
