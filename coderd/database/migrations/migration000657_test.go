package migrations_test

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
)

func TestMigration000657ChatToolCalls(t *testing.T) {
	t.Parallel()

	sqlDB := testSQLDB(t)
	stepTo(t, sqlDB, 656)
	ctx := testutil.Context(t, testutil.WaitLong)

	chatID, _ := seedChatWithStatus(ctx, t, sqlDB, "running")

	up, err := os.ReadFile("000657_chat_tool_calls.up.sql")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, string(up))
	require.NoError(t, err)

	callID := uuid.New()
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, err = sqlDB.ExecContext(ctx, `
		INSERT INTO chat_tool_calls (
			id, chat_id, message_id, tool_name, status, recovery_class,
			dispatched_at, deadline_at, started_at, result
		) VALUES ($1, $2, 10, 'execute', 'dispatched', 'agent_deduped', $3, $4, $3, '{"v":1}'::jsonb)
	`, callID, chatID, now, now.Add(15*time.Minute))
	require.NoError(t, err)

	// Verify ON DELETE CASCADE from chats removes chat_tool_calls rows.
	_, err = sqlDB.ExecContext(ctx, `DELETE FROM chats WHERE id = $1`, chatID)
	require.NoError(t, err)

	var remaining int
	require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM chat_tool_calls WHERE id = $1`, callID).Scan(&remaining))
	require.Equal(t, 0, remaining)

	// Verify down migration cleanly removes table and enum.
	down, err := os.ReadFile("000657_chat_tool_calls.down.sql")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, string(down))
	require.NoError(t, err)

	var tableCount int
	require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name = 'chat_tool_calls'`).Scan(&tableCount))
	require.Equal(t, 0, tableCount)
}
