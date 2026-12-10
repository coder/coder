package chatd

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
)

func TestUpdateLastTurnSummaryRejectsStaleWrites(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	chat := env.createChat("summary-chat")
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	env.server.updateLastTurnSummary(env.ctx, chat, chat.HistoryVersion, "fresh summary", logger)
	require.Equal(t, sql.NullString{String: "fresh summary", Valid: true}, env.getChat(chat.ID).LastTurnSummary)

	machine := chatstate.NewChatMachine(env.db, env.ps, chat.ID)
	_, err := machine.Update(env.ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.CommitStep(chatstate.CommitStepInput{
			Messages: []chatstate.Message{assistantTextMessage(t, "assistant response", env.model.ID)},
		})
		return err
	})
	require.NoError(t, err)

	env.server.updateLastTurnSummary(context.WithoutCancel(env.ctx), chat, chat.HistoryVersion, "stale summary", logger)
	require.Equal(t, sql.NullString{String: "fresh summary", Valid: true}, env.getChat(chat.ID).LastTurnSummary)
}

// A successful child chat outcome persists the subagent's final report
// as the chat summary but still skips the turn status label and web
// push, which remain parent-only.
func TestSuccessfulChildChatOutcomeStoresReportSummaryWithoutPush(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	parent := env.createChat("summary-parent-chat")
	parentRef := uuid.NullUUID{UUID: parent.ID, Valid: true}
	child := env.createChat("summary-child-chat", func(o *CreateOptions) {
		o.ParentChatID = parentRef
		o.RootChatID = parentRef
		o.InitialUserContent = nil
	})

	const report = "Completed the delegated task."
	insertAssistantMessage(t, env.db, child.ID, env.model.ID, report)
	// Message inserts bump history_version via trigger; the finalize
	// hook receives the post-turn chat, so mirror that here or the
	// fenced summary write would be skipped as stale.
	child = env.getChat(child.ID)

	dispatcher := &recordingWebpushDispatcher{}
	env.server.webpushDispatcher = dispatcher
	require.NoError(t, env.server.afterGenerationOutcome(env.ctx, generationOutcome{
		Chat: child,
		Kind: runnerActionKindFinishTurn,
	}))
	env.server.drainInflight()

	fetched := env.getChat(child.ID)
	require.False(t, fetched.LastTurnSummary.Valid)
	require.Equal(t, sql.NullString{String: report, Valid: true}, fetched.Summary)
	require.Equal(t, int32(0), dispatcher.dispatchCount.Load())
}

type recordingWebpushDispatcher struct {
	dispatchCount atomic.Int32
}

func (d *recordingWebpushDispatcher) Dispatch(
	_ context.Context,
	_ uuid.UUID,
	_ codersdk.WebpushMessage,
) error {
	d.dispatchCount.Add(1)
	return nil
}

func (*recordingWebpushDispatcher) Test(_ context.Context, _ codersdk.WebpushSubscription) error {
	return nil
}

func (*recordingWebpushDispatcher) PublicKey() string {
	return "test-vapid-public-key"
}
