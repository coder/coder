package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database/dbtestutil"
)

// TestFailoverDurabilityMigration guards the schema contract that makes
// metadata recovery possible: definitions live in a logged table, while the
// write-heavy values remain unlogged.
func TestFailoverDurabilityMigration(t *testing.T) {
	t.Parallel()

	_, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := context.Background()

	var logSourcesPersistence, metadataPersistence string
	err := sqlDB.QueryRowContext(ctx, `
		SELECT (SELECT relpersistence FROM pg_class WHERE relname = 'workspace_agent_logs'),
		       (SELECT relpersistence FROM pg_class WHERE relname = 'workspace_agent_metadata')
	`).Scan(&logSourcesPersistence, &metadataPersistence)
	require.NoError(t, err)
	require.Equal(t, "p", logSourcesPersistence, "startup logs must be logged so they survive a failover")
	require.Equal(t, "u", metadataPersistence, "write-heavy metadata values stay unlogged")

	var columnType, comment string
	err = sqlDB.QueryRowContext(ctx, `
		SELECT data_type, col_description('workspace_agents'::regclass, ordinal_position)
		FROM information_schema.columns
		WHERE table_name = 'workspace_agents' AND column_name = 'metadata_definitions'
	`).Scan(&columnType, &comment)
	require.NoError(t, err)
	require.Equal(t, "jsonb", columnType)
	require.NotEmpty(t, comment)
}
