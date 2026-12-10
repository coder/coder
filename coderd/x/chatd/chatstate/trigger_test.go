package chatstate_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/testutil"
)

func TestMessageTriggers(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)
	require.Equal(t, int64(1), created.Chat.SnapshotVersion)
	require.Equal(t, int64(1), created.Chat.HistoryVersion)

	// Insert assigns revision from snapshot, advances history_version, resets generation_attempt, leaves queue_version untouched.
	_, err := f.DB.IncrementChatGenerationAttempt(ctx, created.Chat.ID)
	require.NoError(t, err)
	bumped, err := f.DB.LockChatAndBumpSnapshotVersion(ctx, created.Chat.ID)
	require.NoError(t, err)
	_, err = f.SQLDB.ExecContext(ctx, `
		INSERT INTO chat_messages (chat_id, role, content, content_version, visibility)
		VALUES ($1, 'assistant', $2::jsonb, $3, 'both')`,
		created.Chat.ID, string(userMessageContent(t, "after-bump")), int(chatprompt.CurrentContentVersion))
	require.NoError(t, err)
	after := f.readChat(ctx, t, created.Chat.ID)
	require.Equal(t, bumped.SnapshotVersion, after.HistoryVersion)
	require.Zero(t, after.GenerationAttempt)
	require.Zero(t, after.QueueVersion)
	msgs, err := f.DB.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: created.Chat.ID})
	require.NoError(t, err)
	require.Equal(t, bumped.SnapshotVersion, msgs[len(msgs)-1].Revision)

	// Content UPDATE advances revision & history_version; no-op UPDATE and search_tsv backfill do not.
	target := msgs[0]
	bumped, err = f.DB.LockChatAndBumpSnapshotVersion(ctx, created.Chat.ID)
	require.NoError(t, err)
	_, err = f.SQLDB.ExecContext(ctx, `UPDATE chat_messages SET content = $1::jsonb WHERE id = $2`, string(userMessageContent(t, "edited")), target.ID)
	require.NoError(t, err)
	require.Equal(t, bumped.SnapshotVersion, requireChatMessageByID(ctx, t, f, target.ID).Revision)
	require.Equal(t, bumped.SnapshotVersion, f.readChat(ctx, t, created.Chat.ID).HistoryVersion)

	_, err = f.DB.IncrementChatGenerationAttempt(ctx, created.Chat.ID)
	require.NoError(t, err)
	withRetry, err := f.DB.UpdateChatRetryState(ctx, database.UpdateChatRetryStateParams{
		ID: created.Chat.ID, RetryState: []byte(`{"attempt":1,"delay_ms":250,"error":"retry","retrying_at":"2026-05-29T00:00:00Z"}`),
	})
	require.NoError(t, err)
	revBefore := requireChatMessageByID(ctx, t, f, target.ID).Revision
	bumped, err = f.DB.LockChatAndBumpSnapshotVersion(ctx, created.Chat.ID)
	require.NoError(t, err)
	_, err = f.SQLDB.ExecContext(ctx, `UPDATE chat_messages SET content = content WHERE id = $1`, target.ID)
	require.NoError(t, err)
	_, err = f.SQLDB.ExecContext(ctx, `
		UPDATE chat_messages SET search_tsv = COALESCE(to_tsvector('english', chat_message_search_text(content)), ''::tsvector), search_tsv_config = 'english'
		WHERE id = $1`, target.ID)
	require.NoError(t, err)
	require.Equal(t, revBefore, requireChatMessageByID(ctx, t, f, target.ID).Revision)
	after = f.readChat(ctx, t, created.Chat.ID)
	require.Equal(t, bumped.HistoryVersion, after.HistoryVersion)
	require.Equal(t, int64(1), after.GenerationAttempt)
	require.Equal(t, withRetry.RetryStateVersion, after.RetryStateVersion)

	// Runtime cannot set/change revision or change chat_id.
	_, err = f.SQLDB.ExecContext(ctx, `INSERT INTO chat_messages (chat_id, role, content, content_version, visibility, revision) VALUES ($1, 'user', $2::jsonb, $3, 'both', 999)`,
		created.Chat.ID, string(userMessageContent(t, "bad")), int(chatprompt.CurrentContentVersion))
	require.ErrorContains(t, err, "revision must be assigned by trigger")
	_, err = f.SQLDB.ExecContext(ctx, `UPDATE chat_messages SET revision = revision + 100 WHERE id = $1`, target.ID)
	require.ErrorContains(t, err, "revision must be assigned by trigger")
	second := createTestChat(t, f)
	_, err = f.SQLDB.ExecContext(ctx, `UPDATE chat_messages SET chat_id = $1 WHERE id = $2`, second.Chat.ID, target.ID)
	require.ErrorContains(t, err, "chat_id is immutable")
}

func TestQueueAndRetryTriggers(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)

	// created_by is NOT NULL on chat_queued_messages.
	_, err := f.SQLDB.ExecContext(ctx, `INSERT INTO chat_queued_messages (chat_id, content, model_config_id, created_by) VALUES ($1, $2::jsonb, NULL, NULL)`,
		created.Chat.ID, string(userMessageContent(t, "no-creator")))
	require.ErrorContains(t, err, "created_by")

	// Queue INSERT, content UPDATE, editing_since toggle, position UPDATE, and DELETE each advance queue_version.
	bump := func() int64 {
		b, err := f.DB.LockChatAndBumpSnapshotVersion(ctx, created.Chat.ID)
		require.NoError(t, err)
		return b.SnapshotVersion
	}
	sv := bump()
	q1, err := f.DB.InsertChatQueuedMessageWithCreator(ctx, database.InsertChatQueuedMessageWithCreatorParams{
		ChatID: created.Chat.ID, Content: userMessageContent(t, "first"), CreatedBy: f.User.ID, BusyBehavior: database.ChatBusyBehaviorQueue,
	})
	require.NoError(t, err)
	require.Equal(t, sv, f.readChat(ctx, t, created.Chat.ID).QueueVersion)

	sv = bump()
	_, err = f.SQLDB.ExecContext(ctx, `UPDATE chat_queued_messages SET content = $1::jsonb WHERE id = $2`, string(userMessageContent(t, "updated")), q1.ID)
	require.NoError(t, err)
	require.Equal(t, sv, f.readChat(ctx, t, created.Chat.ID).QueueVersion)

	sv = bump()
	ed1, err := f.DB.UpdateChatQueuedMessageEditing(ctx, database.UpdateChatQueuedMessageEditingParams{ChatID: created.Chat.ID, ID: q1.ID, Editing: true})
	require.NoError(t, err)
	require.True(t, ed1.EditingSince.Valid)
	require.Equal(t, sv, f.readChat(ctx, t, created.Chat.ID).QueueVersion)
	ed2, err := f.DB.UpdateChatQueuedMessageEditing(ctx, database.UpdateChatQueuedMessageEditingParams{ChatID: created.Chat.ID, ID: q1.ID, Editing: true})
	require.NoError(t, err)
	require.Equal(t, ed1.EditingSince, ed2.EditingSince)
	sv = bump()
	ended, err := f.DB.UpdateChatQueuedMessageEditing(ctx, database.UpdateChatQueuedMessageEditingParams{ChatID: created.Chat.ID, ID: q1.ID, Editing: false})
	require.NoError(t, err)
	require.False(t, ended.EditingSince.Valid)
	require.Equal(t, sv, f.readChat(ctx, t, created.Chat.ID).QueueVersion)

	q2, err := f.DB.InsertChatQueuedMessageWithCreator(ctx, database.InsertChatQueuedMessageWithCreatorParams{
		ChatID: created.Chat.ID, Content: userMessageContent(t, "second"), CreatedBy: f.User.ID, BusyBehavior: database.ChatBusyBehaviorQueue,
	})
	require.NoError(t, err)
	sv = bump()
	_, err = f.SQLDB.ExecContext(ctx, `UPDATE chat_queued_messages SET position = $1 WHERE id = $2`, q1.Position-1, q2.ID)
	require.NoError(t, err)
	require.Equal(t, sv, f.readChat(ctx, t, created.Chat.ID).QueueVersion)

	sv = bump()
	rows, err := f.DB.DeleteChatQueuedMessageReturningCount(ctx, database.DeleteChatQueuedMessageReturningCountParams{ID: q2.ID, ChatID: created.Chat.ID})
	require.NoError(t, err)
	require.Equal(t, int64(1), rows)
	require.Equal(t, sv, f.readChat(ctx, t, created.Chat.ID).QueueVersion)

	// Retry state triggers: default null/0, update sets version, same payload no-ops, attempt & history clear retry_state, runtime cannot set retry_state_version.
	c2 := createTestChat(t, f)
	require.False(t, c2.Chat.RetryState.Valid)
	require.Zero(t, c2.Chat.RetryStateVersion)

	// Attempt with null retry_state leaves retry_state_version unchanged.
	_, err = f.DB.LockChatAndBumpSnapshotVersion(ctx, c2.Chat.ID)
	require.NoError(t, err)
	_, err = f.DB.IncrementChatGenerationAttempt(ctx, c2.Chat.ID)
	require.NoError(t, err)
	require.Zero(t, f.readChat(ctx, t, c2.Chat.ID).RetryStateVersion)

	payload := []byte(`{"attempt":1,"delay_ms":250,"error":"retry","retrying_at":"2026-05-29T00:00:00Z"}`)
	b, err := f.DB.LockChatAndBumpSnapshotVersion(ctx, c2.Chat.ID)
	require.NoError(t, err)
	first, err := f.DB.UpdateChatRetryState(ctx, database.UpdateChatRetryStateParams{ID: c2.Chat.ID, RetryState: payload})
	require.NoError(t, err)
	require.Equal(t, b.SnapshotVersion, first.RetryStateVersion)

	_, err = f.DB.LockChatAndBumpSnapshotVersion(ctx, c2.Chat.ID)
	require.NoError(t, err)
	second, err := f.DB.UpdateChatRetryState(ctx, database.UpdateChatRetryStateParams{ID: c2.Chat.ID, RetryState: payload})
	require.NoError(t, err)
	require.Equal(t, first.RetryStateVersion, second.RetryStateVersion)

	// Generation attempt clears retry_state and bumps retry_state_version.
	b, err = f.DB.LockChatAndBumpSnapshotVersion(ctx, c2.Chat.ID)
	require.NoError(t, err)
	_, err = f.DB.IncrementChatGenerationAttempt(ctx, c2.Chat.ID)
	require.NoError(t, err)
	after := f.readChat(ctx, t, c2.Chat.ID)
	require.False(t, after.RetryState.Valid)
	require.Equal(t, b.SnapshotVersion, after.RetryStateVersion)

	// History insert resets generation_attempt and clears retry_state.
	_, err = f.DB.UpdateChatRetryState(ctx, database.UpdateChatRetryStateParams{ID: c2.Chat.ID, RetryState: payload})
	require.NoError(t, err)
	b, err = f.DB.LockChatAndBumpSnapshotVersion(ctx, c2.Chat.ID)
	require.NoError(t, err)
	_, err = f.SQLDB.ExecContext(ctx, `INSERT INTO chat_messages (chat_id, role, content, content_version, visibility) VALUES ($1, 'assistant', $2::jsonb, $3, 'both')`,
		c2.Chat.ID, string(userMessageContent(t, "hist")), int(chatprompt.CurrentContentVersion))
	require.NoError(t, err)
	after = f.readChat(ctx, t, c2.Chat.ID)
	require.Zero(t, after.GenerationAttempt)
	require.False(t, after.RetryState.Valid)
	require.Equal(t, b.SnapshotVersion, after.RetryStateVersion)

	_, err = f.SQLDB.ExecContext(ctx, `UPDATE chats SET retry_state_version = retry_state_version + 1 WHERE id = $1`, c2.Chat.ID)
	require.ErrorContains(t, err, "retry_state_version must be assigned by trigger")
}
