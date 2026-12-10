package migrations_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
)

func TestMigration000656ChatTurnStartedAtBackfill(t *testing.T) {
	t.Parallel()

	sqlDB := testSQLDB(t)
	stepTo(t, sqlDB, 655)
	ctx := testutil.Context(t, testutil.WaitLong)

	createdAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	firstUserMessage := createdAt.Add(time.Hour)
	newestUserMessage := createdAt.Add(2 * time.Hour)
	assistantMessage := createdAt.Add(3 * time.Hour)
	deletedUserMessage := createdAt.Add(4 * time.Hour)

	seed, _ := seedChatWithStatus(ctx, t, sqlDB, "waiting")
	newChat := func() uuid.UUID {
		t.Helper()
		chatID := uuid.New()
		_, err := sqlDB.ExecContext(ctx, `
			INSERT INTO chats (id, owner_id, organization_id, last_model_config_id, title, status, created_at, updated_at)
			SELECT $1, owner_id, organization_id, last_model_config_id, 'fixture-chat', 'waiting', $2, $3
			FROM chats WHERE id = $4`,
			chatID, createdAt, deletedUserMessage.Add(time.Hour), seed)
		require.NoError(t, err)
		return chatID
	}
	addMessage := func(chatID uuid.UUID, role string, at time.Time, deleted bool) {
		t.Helper()
		_, err := sqlDB.ExecContext(ctx, `
			INSERT INTO chat_messages (chat_id, role, content_version, created_at, deleted)
			VALUES ($1, $2, 1, $3, $4)`,
			chatID, role, at, deleted)
		require.NoError(t, err)
	}

	// The newest non-deleted user message wins over older user messages,
	// later assistant messages and later deleted user messages.
	withMessages := newChat()
	addMessage(withMessages, "user", firstUserMessage, false)
	addMessage(withMessages, "user", newestUserMessage, false)
	addMessage(withMessages, "assistant", assistantMessage, false)
	addMessage(withMessages, "user", deletedUserMessage, true)

	// A chat with no user message falls back to its creation time, not
	// to updated_at.
	withoutUserMessages := newChat()
	addMessage(withoutUserMessages, "assistant", assistantMessage, false)

	stepTo(t, sqlDB, 656)

	turnStartedAt := func(chatID uuid.UUID) time.Time {
		t.Helper()
		var at time.Time
		err := sqlDB.QueryRowContext(ctx,
			`SELECT turn_started_at FROM chats WHERE id = $1`, chatID).Scan(&at)
		require.NoError(t, err)
		return at
	}
	require.True(t, newestUserMessage.Equal(turnStartedAt(withMessages)),
		"got %s, want %s", turnStartedAt(withMessages), newestUserMessage)
	require.True(t, createdAt.Equal(turnStartedAt(withoutUserMessages)),
		"got %s, want %s", turnStartedAt(withoutUserMessages), createdAt)

	// New rows get a value without naming the column.
	inserted := newChat()
	require.False(t, turnStartedAt(inserted).IsZero())

	// The view exposes the column.
	var viewValue time.Time
	err := sqlDB.QueryRowContext(ctx,
		`SELECT turn_started_at FROM chats_expanded WHERE id = $1`, withMessages).Scan(&viewValue)
	require.NoError(t, err)
	require.True(t, newestUserMessage.Equal(viewValue))
}
