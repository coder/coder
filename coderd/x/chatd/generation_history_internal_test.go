package chatd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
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
		triggerAt:     turnTriggerTime(chat, triggerMessageTime(messages, dynamicToolNamesFromChat(chat))),
		sessionSource: chathooks.SessionStartSource(messages),
		compaction:    compactionFromMessages(messages),
	}
	if i := lastUserPromptIndex(messages); i >= 0 {
		h.promptID = messages[i].ID
		if prior := lastUserPromptIndex(messages[:i]); prior >= 0 {
			h.previousPromptID = messages[prior].ID
		}
	}
	h.calls, h.answered, h.assistantID, h.toolErr = lastStepToolCalls(messages)
	last := lastMessageIndex(messages, func(database.ChatMessage) bool { return true })
	if last >= 0 {
		h.latestID = messages[last].ID
		h.complete = messages[last].Role == database.ChatMessageRoleAssistant && len(h.calls) == 0
	}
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
		h.hasNewer = lastMessageIndex(messages, func(database.ChatMessage) bool { return true }) > index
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
	insert(database.ChatMessageRoleAssistant, call("read", "read_file"), call("advice", "advisor"), call("next", "execute"), call("dynamic", "approve"))
	insert(database.ChatMessageRoleTool, codersdk.ChatMessageToolResult("read", "read_file", json.RawMessage(`{"error":"denied"}`), true, false))
	// Tool billing rows don't answer calls. Force the next real result onto another page.
	for range 70 {
		insert(database.ChatMessageRoleTool, codersdk.ChatMessageText("billing"))
	}
	insert(database.ChatMessageRoleTool, codersdk.ChatMessageToolResult("advice", "advisor", json.RawMessage(`{"type":"advice"}`), false, false))
	insert(database.ChatMessageRoleTool, codersdk.ChatMessageToolResult("dynamic", "approve", json.RawMessage(`{}`), false, false))
	chat = acquireChat(t, f, chat.ID, uuid.New(), uuid.New())
	input := chatWorkerTaskStartInput{ChatID: chat.ID, WorkerID: chat.WorkerID.UUID, RunnerID: chat.RunnerID.UUID, HistoryVersion: chat.HistoryVersion}
	machine := chatstate.NewChatMachine(boundedHistoryStore{f.db}, f.pubsub, chat.ID)
	_, got, err := loadGenerationState(t.Context(), machine, input, slog.Make())
	require.NoError(t, err)
	require.NoError(t, got.advisorErr)
	require.Equal(t, 1, got.advisorUses)
	// A pending batch must not require a second snapshot to decide.
	prepared := turnEnvironment{Chat: chat, MaxSteps: 10, Compaction: &generationCompaction{Required: true}}
	compaction, err := loadCompactionHistory(t.Context(), machine, input, got, &prepared)
	require.NoError(t, err)
	require.Empty(t, compaction)
	decision, err := decideGenerationAction(generationDecisionInput{chat: chat, history: got, maxSteps: 1})
	require.NoError(t, err)
	require.Equal(t, generationActionExecuteLocalTools, decision.kind)
	require.Len(t, decision.localToolCalls, 1)
	require.Equal(t, "next", decision.localToolCalls[0].ToolCallID)
	require.JSONEq(t, `{"path":"src"}`, decision.localToolCalls[0].Input)

	chat.DynamicTools = pqtype.NullRawMessage{Valid: true, RawMessage: json.RawMessage(`[{"name":"approve"}]`)}
	rows, err := f.db.GetChatMessagesByChatID(t.Context(), database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	history, err := readGenerationHistory(t.Context(), f.db, slog.Make(), chat)
	require.NoError(t, err)
	want := generationHistoryFromMessages(t.Context(), slog.Make(), chat, rows)
	require.Equal(t, rows[len(rows)-1].CreatedAt, history.triggerAt)
	// Compaction is loaded separately, and only when no tools remain.
	want.compaction = compactionHistory{}
	require.Equal(t, want, history)
}

func TestGenerationHistoryResultErrors(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	ctx := t.Context()
	chat := f.createRunningChat(t)
	insert := func(m database.ChatMessage) database.ChatMessage {
		m.ChatID = chat.ID
		return dbgen.ChatMessage(t, f.db, m)
	}
	insert(dbMessage(t, 0, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("advice", "advisor", json.RawMessage(`{}`))))
	insert(dbMessage(t, 0, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("advice", "advisor", json.RawMessage(`{"type":"advice"}`), false, false)))
	// Billing messages can have no content. They must not reset advisor usage.
	empty := insert(database.ChatMessage{Role: database.ChatMessageRoleTool})
	_, err := f.sqlDB.ExecContext(ctx, `UPDATE chat_messages SET content = NULL WHERE id = $1`, empty.ID)
	require.NoError(t, err)
	got, err := readGenerationHistory(ctx, f.db, slog.Make(), chat)
	require.NoError(t, err)
	require.NoError(t, got.advisorErr)
	require.Equal(t, 1, got.advisorUses)

	for range 63 {
		insert(database.ChatMessage{Role: database.ChatMessageRoleTool})
	}
	bad := dbMessage(t, 0, database.ChatMessageRoleTool, false, codersdk.ChatMessageText("unsupported"))
	bad.ContentVersion = 2
	insert(bad)
	insert(database.ChatMessage{Role: database.ChatMessageRoleTool, Content: pqtype.NullRawMessage{Valid: true, RawMessage: json.RawMessage(`[{"type":"tool-result","tool_name":false}]`)}})
	rows, err := f.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	got, err = readGenerationHistory(ctx, f.db, slog.Make(), chat)
	require.NoError(t, err)
	want := generationHistoryFromMessages(ctx, slog.Make(), chat, rows)
	require.ErrorContains(t, want.advisorErr, "unsupported content version 2")
	require.EqualError(t, got.advisorErr, want.advisorErr.Error())
	require.Equal(t, want.advisorUses, got.advisorUses)
	require.ErrorContains(t, got.toolErr, "unsupported content version 2")
	_, err = decideGenerationAction(generationDecisionInput{history: got, maxSteps: 1})
	require.ErrorIs(t, err, got.toolErr)

	// A new assistant takes precedence over errors in earlier tool batches.
	insert(dbMessage(t, 0, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("next", "read_file", json.RawMessage(`{}`))))
	chat.PlanMode = database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}
	got, err = readGenerationHistory(ctx, f.db, slog.Make(), chat)
	require.NoError(t, err)
	require.NoError(t, got.toolErr)
	require.ErrorContains(t, got.stopErr, "unsupported content version 2")
	decision, err := decideGenerationAction(generationDecisionInput{history: got, maxSteps: 1})
	require.NoError(t, err)
	require.Equal(t, generationActionExecuteLocalTools, decision.kind)
	// A malformed result after a new prompt must itself surface, not just
	// hide behind the first error in the previous turn.
	insert(dbMessage(t, 0, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("next turn")))
	insert(database.ChatMessage{Role: database.ChatMessageRoleTool, Content: pqtype.NullRawMessage{Valid: true, RawMessage: json.RawMessage(`[{"type":"tool-result","tool_name":false}]`)}})
	got, err = readGenerationHistory(ctx, f.db, slog.Make(), chat)
	require.NoError(t, err)
	require.ErrorContains(t, got.stopErr, "tool_name")
	require.ErrorContains(t, got.toolErr, "tool_name")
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
	// Compressed rows need not be valid markers. Look past an entire page.
	for range 5 {
		insert(dbMessage(t, 0, database.ChatMessageRoleTool, true, codersdk.ChatMessageText("not a summary")))
	}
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
	// Finishing the turn takes precedence over automatic compaction, but
	// a manual request must still check for a compactable response.
	prepared := turnEnvironment{Chat: chat, MaxSteps: 10, Compaction: &generationCompaction{Required: true}}
	got.compaction, err = loadCompactionHistory(ctx, machine, input, got, &prepared)
	require.NoError(t, err)
	require.Empty(t, got.compaction)
	prepared.Chat.CompactionRequestedAt.Valid = true
	got.compaction, err = loadCompactionHistory(ctx, machine, input, got, &prepared)
	require.NoError(t, err)
	nudgeID, err := f.db.GetChatGenerationPromptID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, want.promptID, nudgeID)
	// The marker query projects only the fields used for compaction.
	boundary := want.compaction.boundary
	require.NotNil(t, boundary)
	want.compaction.boundary = &database.ChatMessage{
		ID: boundary.ID, Role: boundary.Role, Content: boundary.Content,
		ContentVersion: boundary.ContentVersion, Compressed: true,
	}
	require.Equal(t, want, got)
	require.True(t, got.stopAfter)
	require.Equal(t, compactionStatusStillOverLimit, got.compaction.status(compactionRequirementNeeded, 70, 100))
	require.Equal(t, compactionStatusNeeded, got.compaction.status(compactionRequirementNeeded, 40, 100))
	insert(dbMessage(t, 0, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("edited")))
	_, err = loadCompactionHistory(ctx, machine, input, got, &prepared)
	require.ErrorIs(t, err, errTaskExpectedExit)
}

type generationBenchmarkStore struct {
	database.Store
	pages int
}

func (s *generationBenchmarkStore) GetChatGenerationToolResults(ctx context.Context, params database.GetChatGenerationToolResultsParams) ([]database.GetChatGenerationToolResultsRow, error) {
	s.pages++
	return s.Store.GetChatGenerationToolResults(ctx, params)
}

func BenchmarkGenerationHistory(b *testing.B) {
	db, _ := dbtestutil.NewDB(b)
	user := dbgen.User(b, db, database.User{})
	org, err := db.GetDefaultOrganization(b.Context())
	require.NoError(b, err)
	model := dbgen.ChatModelConfig(b, db, database.ChatModelConfig{OrganizationID: org.ID})
	for _, tc := range []struct{ old, tools, advisorKiB int }{{}, {old: 1000}, {tools: 1200}, {tools: 1200, advisorKiB: 512}} {
		b.Run(fmt.Sprintf("OldRows=%d/TurnTools=%d/AdvisorKiB=%d", tc.old, tc.tools, tc.advisorKiB), func(b *testing.B) {
			chat := dbgen.Chat(b, db, database.Chat{OwnerID: user.ID, OrganizationID: org.ID, LastModelConfigID: model.ID})
			payload, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(strings.Repeat("x", 20480))})
			require.NoError(b, err)
			for range tc.old {
				dbgen.ChatMessage(b, db, database.ChatMessage{ChatID: chat.ID, Role: database.ChatMessageRoleAssistant, Content: payload})
			}
			dbgen.ChatMessage(b, db, database.ChatMessage{ChatID: chat.ID, Role: database.ChatMessageRoleUser})
			dbgen.ChatMessage(b, db, database.ChatMessage{ChatID: chat.ID, Role: database.ChatMessageRoleAssistant, Content: payload})
			result, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageToolResult("read", "read_file", json.RawMessage(`"`+strings.Repeat("x", 20480)+`"`), false, false)})
			require.NoError(b, err)
			for i := range tc.tools {
				content := result
				if tc.advisorKiB > 0 && i == tc.tools/4 {
					// A large retained result interrupts a run of small projections.
					body := json.RawMessage(`{"type":"advice","advice":"` + strings.Repeat("x", tc.advisorKiB*1024) + `"}`)
					content, err = chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageToolResult("advice", "advisor", body, false, false)})
					require.NoError(b, err)
				}
				dbgen.ChatMessage(b, db, database.ChatMessage{ChatID: chat.ID, Role: database.ChatMessageRoleTool, Content: content})
				dbgen.ChatMessage(b, db, database.ChatMessage{ChatID: chat.ID, Role: database.ChatMessageRoleAssistant})
			}
			machine := chatstate.NewChatMachine(db, nil, chat.ID)
			var pages int
			b.ReportAllocs()
			for b.Loop() {
				err := machine.ReadSnapshot(func(store database.Store) error {
					counter := &generationBenchmarkStore{Store: store}
					_, err := readGenerationHistory(b.Context(), counter, slog.Make(), chat)
					pages += counter.pages
					return err
				})
				require.NoError(b, err)
			}
			b.ReportMetric(float64(pages)/float64(b.N), "tool-queries/op")
		})
	}
}
