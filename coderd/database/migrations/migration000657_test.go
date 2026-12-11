package migrations_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/testutil"
)

func TestMigration000657ChatTurnStartedAtBackfill(t *testing.T) {
	t.Parallel()

	sqlDB := testSQLDB(t)
	stepTo(t, sqlDB, 656)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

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

	// Force a second batch of historical chats.
	_, err := sqlDB.ExecContext(ctx, `INSERT INTO chats (id, owner_id, organization_id, last_model_config_id, title, status, created_at, updated_at)
 SELECT gen_random_uuid(), owner_id, organization_id, last_model_config_id, 'batch', 'waiting', $1, $1
 FROM chats CROSS JOIN generate_series(1, 501) WHERE id = $2`, createdAt, seed)
	require.NoError(t, err)

	// Hold the message table so the online backfill cannot finish. The schema
	// transaction must still commit and leave the chat view and rows usable.
	blocker, err := sqlDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer blocker.Rollback()
	_, err = blocker.ExecContext(ctx, "LOCK TABLE chat_messages IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	opts := migrations.WithFS(migrationsThrough(t, 657))
	done := make(chan error, 1)
	go func() { done <- migrations.Up(sqlDB, opts) }()
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		var blocked bool
		err := sqlDB.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT FROM pg_locks WHERE relation = 'chat_messages'::regclass AND NOT granted
		)`).Scan(&blocked)
		return err == nil && blocked
	}, testutil.IntervalFast)
	// A second replica reaches its lock step while the first holds the
	// backfill. The concurrent index build waits for every older snapshot, so
	// it deadlocks with a waiter that blocks on a lock.
	waiter := make(chan error, 1)
	go func() { waiter <- migrations.Up(sqlDB, opts) }()
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		var waiting bool
		err := sqlDB.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT FROM pg_stat_activity WHERE datname = current_database() AND query LIKE $1
		)`, "%advisory_lock($1)%").Scan(&waiting)
		return err == nil && waiting
	}, testutil.IntervalFast)
	var title string
	require.NoError(t, sqlDB.QueryRowContext(ctx, "SELECT title FROM chats_expanded WHERE id = $1", seed).Scan(&title))
	liveTurn := createdAt.Add(24 * time.Hour)
	_, err = sqlDB.ExecContext(ctx, "UPDATE chats SET turn_started_at = $1 WHERE id = $2", liveTurn, seed)
	require.NoError(t, err)
	require.NoError(t, blocker.Commit())
	require.NoError(t, testutil.TryReceive(ctx, t, done))
	require.NoError(t, testutil.TryReceive(ctx, t, waiter))
	var valid bool
	err = sqlDB.QueryRowContext(ctx, "SELECT indisvalid FROM pg_index WHERE indexrelid = 'idx_chats_owner_root_turn_order'::regclass").Scan(&valid)
	require.NoError(t, err)
	require.True(t, valid)
	var backfilled int
	err = sqlDB.QueryRowContext(ctx, "SELECT count(*) FROM chats WHERE title = 'batch' AND turn_started_at = $1", createdAt).Scan(&backfilled)
	require.NoError(t, err)
	require.Equal(t, 501, backfilled)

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
	require.True(t, liveTurn.Equal(turnStartedAt(seed)))
	err = sqlDB.QueryRowContext(ctx,
		`SELECT turn_started_at FROM chats_expanded WHERE id = $1`, withMessages).Scan(&viewValue)
	require.NoError(t, err)
	require.True(t, newestUserMessage.Equal(viewValue))

	// Model a crash during the concurrent build: the schema version is already
	// current, but the pending marker and an invalid index survive. Up must
	// finish the job even when the transactional migrator reports no change.
	_, err = sqlDB.ExecContext(ctx, "DROP INDEX idx_chats_owner_root_turn_order; CREATE TABLE migration_000657_pending ()")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, "CREATE UNIQUE INDEX CONCURRENTLY idx_chats_owner_root_turn_order ON chats (owner_id)")
	require.Error(t, err)
	require.NoError(t, migrations.Up(sqlDB, opts))
	err = sqlDB.QueryRowContext(ctx, "SELECT indisvalid AND NOT indisunique AND to_regclass('migration_000657_pending') IS NULL FROM pg_index WHERE indexrelid = 'idx_chats_owner_root_turn_order'::regclass").Scan(&valid)
	require.NoError(t, err)
	require.True(t, valid)
}
