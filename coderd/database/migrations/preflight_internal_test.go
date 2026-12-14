package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTableHistory(t *testing.T) {
	t.Parallel()

	h := newTableHistory(map[int][]Change{
		1: {{Kind: "CREATE TABLE", Table: "a"}, {Kind: "CREATE TABLE", Table: "t"}},
		2: {{Kind: "RENAME TABLE", Table: "a", NewTable: "b"}, {Kind: "ALTER TABLE", Table: "b"}},
		3: {{Kind: "RENAME TABLE", Table: "b", NewTable: "c"}, {Kind: "ALTER TABLE", Table: "c"}},
		4: {{Kind: "DROP TABLE", Table: "t"}},
		5: {{Kind: "CREATE TABLE", Table: "t"}, {Kind: "ALTER TABLE", Table: "t"}},
		6: {{Kind: "ALTER TABLE", Table: "unknown"}},
	})
	for _, tc := range []struct {
		name                       string
		version, change, dbVersion int
		want                       string
	}{
		{name: "RenamedTwiceBeforeFirstRename", version: 3, change: 1, dbVersion: 1, want: "a"},
		{name: "RenamedTwiceBetweenRenames", version: 3, change: 1, dbVersion: 2, want: "b"},
		// Resolving by name would find the table that migration 4 drops.
		{name: "Recreated", version: 5, change: 1, dbVersion: 3, want: ""},
		{name: "Unknown", version: 6, change: 0, dbVersion: 5, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, h.preUpgradeName(tc.version, tc.change, tc.dbVersion))
		})
	}
}
