package chatd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestSessionStartHooks(t *testing.T) {
	t.Parallel()

	t.Run("TrackerRetriesIncompleteDispatch", func(t *testing.T) {
		t.Parallel()
		tracker := &sessionStartTracker{}
		claimed, complete, err := tracker.claim(t.Context())
		require.NoError(t, err)
		require.True(t, claimed)

		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		_, _, err = tracker.claim(canceled)
		require.ErrorIs(t, err, context.Canceled)
		complete(false)

		claimed, complete, err = tracker.claim(t.Context())
		require.NoError(t, err)
		require.True(t, claimed)
		complete(true)
		claimed, _, err = tracker.claim(t.Context())
		require.NoError(t, err)
		require.False(t, claimed)
	})

	t.Run("DispatchFailureFinishesGeneration", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		workerID, runnerID := uuid.New(), uuid.New()
		chat := acquireChat(t, f, f.createRunningChat(t).ID, workerID, runnerID)
		consumer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
		t.Cleanup(consumer.Close)
		starter := newTestTaskStarter(t, f, newTaskSideEffectRecorder())
		starter.server.hooks = chathooks.NewTrigger(dispatch.New(
			slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), consumer.Client(), consumer.URL, false,
			"test-hook-secret-32-bytes-minimum!!", time.Second, "test-deployment", "test-version", prometheus.NewRegistry(),
		))
		ctx := testutil.Context(t, testutil.WaitLong)
		debugTurn := newRunnerDebugTurn(starter.opts.Logger)
		defer debugTurn.Finalize(ctx)
		require.NoError(t, starter.StartGeneration(ctx, chatWorkerTaskStartInput{
			ChatID: chat.ID, WorkerID: workerID, RunnerID: runnerID,
			HistoryVersion: chat.HistoryVersion, GenerationAttempt: chat.GenerationAttempt,
			Status: database.ChatStatusRunning, DebugTurn: debugTurn, SessionStart: &sessionStartTracker{},
		}))
		updated, err := f.db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusError, updated.Status)
		var chatErr codersdk.ChatError
		require.NoError(t, json.Unmarshal(updated.LastError.RawMessage, &chatErr))
		require.Equal(t, codersdk.ChatErrorKindHookDispatchFailed, chatErr.Kind)
		require.Contains(t, chatErr.Message, "hook dispatch failed: session_start: http_error (dispatch ")
		require.False(t, chatErr.Retryable)
	})

	t.Run("ApplyResponseAndNoOp", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		msgText := func(m database.ChatMessage) string {
			parts, err := chatprompt.ParseContent(m)
			require.NoError(t, err)
			require.Len(t, parts, 1)
			return parts[0].Text
		}

		// No-op when result is nil.
		noopChat := f.createRunningChat(t)
		f.pubsub.clear()
		res, err := applySessionStartResponse(ctx, chatstate.NewChatMachine(f.db, f.pubsub, noopChat.ID), chatWorkerTaskStartInput{}, noopChat, nil)
		require.NoError(t, err)
		require.Equal(t, noopChat.SnapshotVersion, res.Chat.SnapshotVersion)
		require.Empty(t, f.pubsub.published())

		// Applies both model_context and user_message.
		workerID, runnerID := uuid.New(), uuid.New()
		chat := acquireChat(t, f, f.createRunningChat(t).ID, workerID, runnerID)
		_, err = applySessionStartResponse(ctx, chatstate.NewChatMachine(f.db, f.pubsub, chat.ID), chatWorkerTaskStartInput{
			ChatID: chat.ID, WorkerID: workerID, RunnerID: runnerID, HistoryVersion: chat.HistoryVersion, Status: database.ChatStatusRunning,
		}, chat, &chathooks.Result{ModelContext: "model context", UserMessage: "user notice"})
		require.NoError(t, err)

		promptRows, err := f.db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, "model context", msgText(promptRows[len(promptRows)-1]))
		require.Equal(t, database.ChatMessageVisibilityModel, promptRows[len(promptRows)-1].Visibility)
		allRows, err := f.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		last := allRows[len(allRows)-1]
		require.Equal(t, database.ChatMessageRoleSystem, last.Role)
		require.Equal(t, database.ChatMessageVisibilityUser, last.Visibility)
		require.Equal(t, "user notice", msgText(last))
	})
}
