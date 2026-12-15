package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTableNames(t *testing.T) {
	t.Parallel()

	names := tableNames{}
	for _, step := range []struct {
		change Change
		want   string
	}{
		{Change{Kind: "RENAME TABLE", Table: "a", NewTable: "b"}, "a"},
		{Change{Kind: "RENAME TABLE", Table: "b", NewTable: "c"}, "a"},
		{Change{Kind: "ALTER TABLE", Table: "c"}, "a"},
		{Change{Kind: "DROP TABLE", Table: "t"}, "t"},
		// The recreated table doesn't exist before the upgrade.
		{Change{Kind: "CREATE TABLE", Table: "t"}, ""},
		{Change{Kind: "ALTER TABLE", Table: "t"}, ""},
	} {
		require.Equal(t, step.want, names.preUpgradeName(step.change))
	}
}
