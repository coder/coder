package chatd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
)

// Reference the full visible history independently of the paginated loader.
func generationHistoryFromMessages(ctx context.Context, logger slog.Logger, chat database.Chat, messages []database.ChatMessage) generationHistory {
	h := generationHistory{
		steps:         currentTurnStepCount(messages),
		triggerAt:     turnTriggerTime(chat, messages),
		sessionSource: chathooks.SessionStartSource(messages),
		compaction:    compactionFromMessages(messages),
	}
	if i := lastUserPromptIndex(messages); i >= 0 {
		h.promptID = messages[i].ID
		h.previousPromptID = stopNudgeKey(messages[:i])
	}
	h.calls, h.answered, h.assistantID, h.toolErr = lastStepToolCalls(messages)
	last := lastMessageIndex(messages, func(database.ChatMessage) bool { return true })
	h.complete = last >= 0 && messages[last].Role == database.ChatMessageRoleAssistant && len(h.calls) == 0
	h.stopAfter, h.stopErr = historyHasStopAfterToolResult(messages, stopAfterBehaviorTools(chat.PlanMode, chat.Mode, chat.ParentChatID))
	if usesAdvisor(chat) {
		h.advisorUses, h.advisorErr = currentTurnAdvisorUses(ctx, logger, messages)
	}
	return h
}

func compactionFromMessages(messages []database.ChatMessage) compactionHistory {
	index := latestContextBoundaryIndex(messages)
	var h compactionHistory
	if index >= 0 {
		boundary := messages[index]
		h.boundary = &boundary
		h.hasNewer = hasUncompressedMessageAfter(messages, index)
	}
	if first, ok := firstUncompressedAssistantAfter(messages, index); ok {
		usage := usageFromMessage(first)
		h.firstAssistant = &usage
	}
	return h
}

// Reject unbounded transcript reads inside the worker's snapshot, not just
// on the parent store. A short transcript would otherwise hide the regression.
type boundedHistoryStore struct{ database.Store }

func (s boundedHistoryStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error { return fn(boundedHistoryStore{tx}) }, opts)
}

func (s boundedHistoryStore) GetChatMessagesByChatID(ctx context.Context, arg database.GetChatMessagesByChatIDParams) ([]database.ChatMessage, error) {
	if arg.AfterID == 0 {
		return nil, xerrors.New("generation requested the full transcript")
	}
	return s.Store.GetChatMessagesByChatID(ctx, arg)
}

func TestGenerationHistoryAcrossToolPages(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	insert := func(role database.ChatMessageRole, parts ...codersdk.ChatMessagePart) {
		m := dbMessage(t, 0, role, false, parts...)
		m.ChatID = chat.ID
		dbgen.ChatMessage(t, f.db, m)
	}
	call := func(id, name string) codersdk.ChatMessagePart {
		return codersdk.ChatMessageToolCall(id, name, json.RawMessage(`{"path":"src"}`))
	}
	insert(database.ChatMessageRoleAssistant, call("read", "read_file"), call("advice", "advisor"), call("next", "execute"))
	insert(database.ChatMessageRoleTool, codersdk.ChatMessageToolResult("read", "read_file", json.RawMessage(`{"error":"denied"}`), true, false))
	// Tool billing rows don't answer calls. Force the next real result onto another page.
	for range 70 {
		insert(database.ChatMessageRoleTool, codersdk.ChatMessageText("billing"))
	}
	insert(database.ChatMessageRoleTool, codersdk.ChatMessageToolResult("advice", "advisor", json.RawMessage(`{"type":"advice"}`), false, false))
	chat = acquireChat(t, f, chat.ID, uuid.New(), uuid.New())
	input := chatWorkerTaskStartInput{ChatID: chat.ID, WorkerID: chat.WorkerID.UUID, RunnerID: chat.RunnerID.UUID, HistoryVersion: chat.HistoryVersion}
	machine := chatstate.NewChatMachine(boundedHistoryStore{f.db}, f.pubsub, chat.ID)
	_, got, err := loadGenerationState(t.Context(), machine, input, slog.Make())
	require.NoError(t, err)
	require.NoError(t, got.advisorErr)
	require.Equal(t, 1, got.advisorUses)
	decision, err := decideGenerationAction(generationDecisionInput{chat: chat, history: got, maxSteps: 1})
	require.NoError(t, err)
	require.Equal(t, generationActionExecuteLocalTools, decision.kind)
	require.Len(t, decision.localToolCalls, 1)
	require.Equal(t, "next", decision.localToolCalls[0].ToolCallID)
	require.JSONEq(t, `{"path":"src"}`, decision.localToolCalls[0].Input)
}

func TestGenerationProjectionPreservesPrompt(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	ctx := t.Context()
	initial, err := f.db.GetChatGenerationState(ctx, chat.ID)
	require.NoError(t, err)
	require.Zero(t, initial.LatestAssistantID)
	require.NotZero(t, initial.LatestUserID)

	call := codersdk.ChatMessageToolCall("fetch", "web_fetch", json.RawMessage(`{}`))
	call.ProviderExecuted = true
	body := json.RawMessage(`{"data":"` + strings.Repeat("payload", 1024) + `"}`)
	result := codersdk.ChatMessageToolResult("fetch", "web_fetch", body, false, false)
	result.ProviderExecuted = true
	m := dbMessage(t, 0, database.ChatMessageRoleAssistant, false, call, result)
	m.ChatID = chat.ID
	dbgen.ChatMessage(t, f.db, m)
	state, err := f.db.GetChatGenerationState(ctx, chat.ID)
	require.NoError(t, err)
	require.NotContains(t, string(state.LatestAssistantContent), "payload")
	history, err := readGenerationHistory(ctx, f.db, slog.Make(), chat)
	require.NoError(t, err)
	require.NoError(t, history.toolErr)
	require.True(t, history.complete)
	require.Empty(t, history.calls)
	prompt, err := f.db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.JSONEq(t, string(m.Content.RawMessage), string(prompt[len(prompt)-1].Content.RawMessage))
}

func TestGenerationHistoryAcrossCompaction(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	ctx := t.Context()
	insert := func(m database.ChatMessage) {
		m.ChatID = chat.ID
		dbgen.ChatMessage(t, f.db, m)
	}
	insert(dbMessage(t, 0, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("plan")))
	insert(dbMessage(t, 0, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("p", "propose_plan", json.RawMessage(`{}`))))
	insert(dbMessage(t, 0, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("p", "propose_plan", json.RawMessage(`{}`), false, false)))
	summary := dbMessage(t, 0, database.ChatMessageRoleUser, true, codersdk.ChatMessageText("summary"))
	summary.Visibility = database.ChatMessageVisibilityModel
	insert(summary)
	insert(dbMessage(t, 0, database.ChatMessageRoleTool, true, codersdk.ChatMessageToolResult("summary", "chat_summarized", json.RawMessage(`{"threshold_percent":70,"trigger_context_limit_tokens":100}`), false, false)))
	// The first response, not the latest one, determines whether the
	// previous compaction left the prompt over the limit.
	insert(withUsage(dbMessage(t, 0, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("first")), 80, 100))
	insert(withUsage(dbMessage(t, 0, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("next")), 10, 100))
	replay := dbMessage(t, 0, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("plan"))
	replay.Visibility = database.ChatMessageVisibilityModel
	insert(replay)
	chat = acquireChat(t, f, chat.ID, uuid.New(), uuid.New())
	input := chatWorkerTaskStartInput{ChatID: chat.ID, WorkerID: chat.WorkerID.UUID, RunnerID: chat.RunnerID.UUID, HistoryVersion: chat.HistoryVersion}
	machine := chatstate.NewChatMachine(f.db, f.pubsub, chat.ID)
	rows, err := f.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	chat.PlanMode = database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}
	want := generationHistoryFromMessages(ctx, slog.Make(), chat, rows)
	got, err := readGenerationHistory(ctx, f.db, slog.Make(), chat)
	require.NoError(t, err)
	got.compaction, err = loadCompactionHistory(ctx, machine, input, got)
	require.NoError(t, err)
	require.Equal(t, want.promptID, got.promptID)
	nudgeID, err := f.db.GetChatGenerationPromptID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, want.promptID, nudgeID)
	require.Equal(t, want.previousPromptID, got.previousPromptID)
	require.Equal(t, want.steps, got.steps)
	require.Equal(t, want.triggerAt, got.triggerAt)
	require.Equal(t, want.sessionSource, got.sessionSource)
	require.True(t, got.stopAfter)
	require.Equal(t, want.compaction.status(compactionRequirementNeeded, 70, 100), got.compaction.status(compactionRequirementNeeded, 70, 100))
	require.Equal(t, compactionStatusNeeded, got.compaction.status(compactionRequirementNeeded, 40, 100))
	insert(dbMessage(t, 0, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("edited")))
	_, err = loadCompactionHistory(ctx, machine, input, got)
	require.ErrorIs(t, err, errTaskExpectedExit)
}

func BenchmarkGenerationHistory(b *testing.B) {
	db, _ := dbtestutil.NewDB(b)
	user := dbgen.User(b, db, database.User{})
	org, err := db.GetDefaultOrganization(b.Context())
	require.NoError(b, err)
	model := dbgen.ChatModelConfig(b, db, database.ChatModelConfig{OrganizationID: org.ID})
	for _, size := range []int{0, 1000} {
		b.Run(fmt.Sprintf("OldRows=%d", size), func(b *testing.B) {
			chat := dbgen.Chat(b, db, database.Chat{OwnerID: user.ID, OrganizationID: org.ID, LastModelConfigID: model.ID})
			payload, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(strings.Repeat("x", 20480))})
			require.NoError(b, err)
			for range size {
				dbgen.ChatMessage(b, db, database.ChatMessage{ChatID: chat.ID, Role: database.ChatMessageRoleAssistant, Content: payload})
			}
			dbgen.ChatMessage(b, db, database.ChatMessage{ChatID: chat.ID, Role: database.ChatMessageRoleUser})
			dbgen.ChatMessage(b, db, database.ChatMessage{ChatID: chat.ID, Role: database.ChatMessageRoleAssistant, Content: payload})
			machine := chatstate.NewChatMachine(db, nil, chat.ID)
			b.ReportAllocs()
			for b.Loop() {
				err := machine.ReadSnapshot(func(store database.Store) error {
					_, err := readGenerationHistory(b.Context(), store, slog.Make(), chat)
					return err
				})
				require.NoError(b, err)
			}
		})
	}
}
