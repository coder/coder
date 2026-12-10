package migrations_test

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
)

func TestMigration000655MarksExistingSettingsKeyless(t *testing.T) {
	t.Parallel()

	sqlDB := testSQLDB(t)
	stepTo(t, sqlDB, 654)
	ctx := testutil.Context(t, testutil.WaitLong)

	insert := func(name string, settings any) {
		_, err := sqlDB.ExecContext(ctx, `INSERT INTO ai_providers (id, type, name, base_url, settings) VALUES ($1, 'anthropic', $2, 'https://example.com', $3)`,
			uuid.New(), name, settings)
		require.NoError(t, err)
	}
	insert("settings", "ciphertext")
	insert("no-settings", nil)

	up, err := os.ReadFile("000655_ai_provider_summaries.up.sql")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, string(up))
	require.NoError(t, err)

	keyless := func(name string) bool {
		var got bool
		require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT keyless_auth FROM ai_provider_summaries WHERE name = $1`, name).Scan(&got))
		return got
	}
	require.True(t, keyless("settings"))
	require.False(t, keyless("no-settings"))
}
