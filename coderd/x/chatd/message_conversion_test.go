package chatd //nolint:testpackage // Uses unexported chatworker helpers.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func commitStep(t *testing.T, input buildCommitStepMessagesInput) stepMessagesForCommit {
	t.Helper()
	if input.modelConfigID == uuid.Nil {
		input.modelConfigID = uuid.New()
	}
	if input.contentVersion == 0 {
		input.contentVersion = chatprompt.CurrentContentVersion
	}
	input.logger = slog.Make()
	got, err := buildCommitStepMessages(input)
	require.NoError(t, err)
	return got
}

func TestBuildCommitStepMessages_AssistantTextAndReasoning(t *testing.T) {
	t.Parallel()

	modelConfigID := uuid.New()
	startedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	completedAt := startedAt.Add(2 * time.Second)
	got := commitStep(t, buildCommitStepMessagesInput{
		modelConfigID: modelConfigID,
		reasoningProvenance: reasoningProvenance{
			ProviderIdentity: "provider-a",
			Model:            "model-a",
			Credential:       reasoningCredentialUser,
			Epoch:            2,
		},
		step: stepData{
			Content: []fantasy.Content{
				fantasy.ReasoningContent{Text: "thinking"},
				fantasy.TextContent{Text: "hello"},
			},
			ReasoningStartedAt:   []time.Time{startedAt},
			ReasoningCompletedAt: []time.Time{completedAt},
		},
	})
	require.Len(t, got.Messages, 1)

	msg := got.Messages[0]
	require.Equal(t, database.ChatMessageRoleAssistant, msg.Role)
	require.Equal(t, database.ChatMessageVisibilityBoth, msg.Visibility)
	require.Equal(t, uuid.NullUUID{UUID: modelConfigID, Valid: true}, msg.ModelConfigID)
	require.Equal(t, chatprompt.CurrentContentVersion, msg.ContentVersion)
	parts := parseMessageParts(t, msg.Role, msg.Content)
	require.Len(t, parts, 2)
	require.Equal(t, codersdk.ChatMessagePartTypeReasoning, parts[0].Type)
	require.Equal(t, "thinking", parts[0].Text)
	require.Equal(t, startedAt, requireNotNilTime(t, parts[0].CreatedAt))
	require.Equal(t, completedAt, requireNotNilTime(t, parts[0].CompletedAt))
	require.Equal(t, "provider-a", parts[0].ProviderIdentity)
	require.Equal(t, "model-a", parts[0].ProviderModel)
	require.Equal(t, reasoningCredentialUser, parts[0].ProviderCredential)
	require.Equal(t, 2, parts[0].ReasoningEpoch)
	require.Equal(t, codersdk.ChatMessagePartTypeText, parts[1].Type)
	require.Equal(t, "hello", parts[1].Text)
	require.Empty(t, parts[1].ProviderIdentity)
	require.Empty(t, parts[1].ProviderModel)
	require.Empty(t, parts[1].ProviderCredential)
	require.Zero(t, parts[1].ReasoningEpoch)
}

func TestBuildCommitStepMessages_ToolResultsAndBatchRuntime(t *testing.T) {
	t.Parallel()

	execCall := fantasy.ToolCallContent{ToolCallID: "call-1", ToolName: "execute", Input: `{"cmd":"pwd"}`}
	execResult := fantasy.ToolResultContent{
		ToolCallID: "call-1",
		ToolName:   "execute",
		Result:     fantasy.ToolResultOutputContentText{Text: `{"stdout":"/tmp"}`},
	}

	type wantMsg struct {
		role       database.ChatMessageRole
		visibility database.ChatMessageVisibility
		runtimeMs  sql.NullInt64
	}
	tests := []struct {
		name          string
		step          stepData
		wantMsgs      []wantMsg
		wantUsageJSON string
		checkParts    func(t *testing.T, msgs []chatstate.Message)
	}{
		{
			name: "LocalToolResultsBecomeToolMessages",
			step: stepData{
				Content: []fantasy.Content{execCall, execResult},
				Runtime: 1500 * time.Millisecond,
			},
			wantMsgs: []wantMsg{
				{role: database.ChatMessageRoleAssistant, runtimeMs: sql.NullInt64{Int64: 1500, Valid: true}},
				{role: database.ChatMessageRoleTool},
			},
			checkParts: func(t *testing.T, msgs []chatstate.Message) {
				assistantParts := parseMessageParts(t, msgs[0].Role, msgs[0].Content)
				require.Len(t, assistantParts, 1)
				require.Equal(t, codersdk.ChatMessagePartTypeToolCall, assistantParts[0].Type)
				require.Equal(t, "call-1", assistantParts[0].ToolCallID)
				require.Equal(t, "execute", assistantParts[0].ToolName)

				toolParts := parseMessageParts(t, msgs[1].Role, msgs[1].Content)
				require.Len(t, toolParts, 1)
				require.Equal(t, codersdk.ChatMessagePartTypeToolResult, toolParts[0].Type)
				require.Equal(t, "call-1", toolParts[0].ToolCallID)
				require.Equal(t, "execute", toolParts[0].ToolName)
				require.JSONEq(t, `{"stdout":"/tmp"}`, string(toolParts[0].Result))
			},
		},
		{
			// Real tool results never carry batch-level runtime; the usage
			// record is model-only bookkeeping, never published to clients.
			name: "BatchRuntimeBillsDedicatedUsageRow",
			step: stepData{
				Content: []fantasy.Content{
					fantasy.ToolResultContent{
						ToolCallID: "call-1",
						ToolName:   "read_file",
						Result:     fantasy.ToolResultOutputContentText{Text: `{"data":"fast"}`},
					},
					fantasy.ToolResultContent{
						ToolCallID: "call-2",
						ToolName:   "execute",
						Result:     fantasy.ToolResultOutputContentText{Text: `{"stdout":"/tmp"}`},
					},
				},
				BatchRuntime:     10 * time.Second,
				BatchBilledCalls: 2,
			},
			wantMsgs: []wantMsg{
				{role: database.ChatMessageRoleTool},
				{role: database.ChatMessageRoleTool},
				{
					role:       database.ChatMessageRoleTool,
					visibility: database.ChatMessageVisibilityModel,
					runtimeMs:  sql.NullInt64{Int64: 10000, Valid: true},
				},
			},
			wantUsageJSON: `{"billed_ms":10000,"billed_calls":2}`,
		},
		{
			name: "BatchAttachmentAssistantRowStaysNull",
			step: stepData{
				Content: []fantasy.Content{
					fantasy.ToolResultContent{
						ToolCallID:     "call-1",
						ToolName:       "attach_file",
						Result:         fantasy.ToolResultOutputContentText{Text: `{"ok":true}`},
						ClientMetadata: `{"attachments":[{"file_id":"` + uuid.NewString() + `","media_type":"image/png","name":"shot.png"}]}`,
					},
				},
				BatchRuntime:     3 * time.Second,
				BatchBilledCalls: 1,
			},
			wantMsgs: []wantMsg{
				{role: database.ChatMessageRoleAssistant},
				{role: database.ChatMessageRoleTool},
				{
					role:       database.ChatMessageRoleTool,
					visibility: database.ChatMessageVisibilityModel,
					runtimeMs:  sql.NullInt64{Int64: 3000, Valid: true},
				},
			},
		},
		{
			name: "ZeroBatchRuntimeLeavesRuntimeNull",
			step: stepData{Content: []fantasy.Content{execCall, execResult}},
			wantMsgs: []wantMsg{
				{role: database.ChatMessageRoleAssistant},
				{role: database.ChatMessageRoleTool},
			},
		},
		{
			name: "ProviderExecutedResultsStayAssistantContent",
			step: stepData{
				Content: []fantasy.Content{
					fantasy.ToolCallContent{
						ToolCallID:       "web-1",
						ToolName:         "web_search",
						ProviderExecuted: true,
					},
					fantasy.ToolResultContent{
						ToolCallID:       "web-1",
						ToolName:         "web_search",
						ProviderExecuted: true,
						Result:           fantasy.ToolResultOutputContentText{Text: `{"ok":true}`},
					},
				},
			},
			wantMsgs: []wantMsg{{role: database.ChatMessageRoleAssistant}},
			checkParts: func(t *testing.T, msgs []chatstate.Message) {
				parts := parseMessageParts(t, msgs[0].Role, msgs[0].Content)
				require.Len(t, parts, 2)
				require.Equal(t, codersdk.ChatMessagePartTypeToolCall, parts[0].Type)
				require.True(t, parts[0].ProviderExecuted)
				require.Equal(t, codersdk.ChatMessagePartTypeToolResult, parts[1].Type)
				require.True(t, parts[1].ProviderExecuted)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := commitStep(t, buildCommitStepMessagesInput{step: tc.step})
			require.Len(t, got.Messages, len(tc.wantMsgs))
			for i, want := range tc.wantMsgs {
				require.Equal(t, want.role, got.Messages[i].Role)
				if want.visibility != "" {
					require.Equal(t, want.visibility, got.Messages[i].Visibility)
				}
				require.Equal(t, want.runtimeMs, got.Messages[i].RuntimeMs)
			}
			if tc.wantUsageJSON != "" {
				stamp := got.Messages[len(got.Messages)-1]
				stampParts := parseMessageParts(t, stamp.Role, stamp.Content)
				require.Len(t, stampParts, 1)
				require.Equal(t, toolBatchUsagePartType, stampParts[0].Type)
				require.JSONEq(t, tc.wantUsageJSON, string(stampParts[0].Result))
			}
			if tc.checkParts != nil {
				tc.checkParts(t, got.Messages)
			}
		})
	}
}

func TestBuildCommitStepMessages_UsageRuntime(t *testing.T) {
	t.Parallel()

	got := commitStep(t, buildCommitStepMessagesInput{
		step: stepData{
			Content: []fantasy.Content{fantasy.TextContent{Text: "usage"}},
			Usage: fantasy.Usage{
				InputTokens:         100,
				OutputTokens:        20,
				TotalTokens:         120,
				ReasoningTokens:     3,
				CacheCreationTokens: 4,
				CacheReadTokens:     5,
			},
			ContextLimit:       sql.NullInt64{Int64: 4096, Valid: true},
			Runtime:            1500 * time.Millisecond,
			ProviderResponseID: "msg_usage",
		},
	})
	require.Len(t, got.Messages, 1)
	msg := got.Messages[0]
	require.Equal(t, sql.NullInt64{Int64: 100, Valid: true}, msg.InputTokens)
	require.Equal(t, sql.NullInt64{Int64: 20, Valid: true}, msg.OutputTokens)
	require.Equal(t, sql.NullInt64{Int64: 120, Valid: true}, msg.TotalTokens)
	require.Equal(t, sql.NullInt64{Int64: 3, Valid: true}, msg.ReasoningTokens)
	require.Equal(t, sql.NullInt64{Int64: 4, Valid: true}, msg.CacheCreationTokens)
	require.Equal(t, sql.NullInt64{Int64: 5, Valid: true}, msg.CacheReadTokens)
	require.Equal(t, sql.NullInt64{Int64: 4096, Valid: true}, msg.ContextLimit)
	require.Equal(t, sql.NullInt64{Int64: 1500, Valid: true}, msg.RuntimeMs)
	require.Equal(t, sql.NullString{String: "msg_usage", Valid: true}, msg.ProviderResponseID)
}

func TestBuildCommitStepMessages_ToolTimestampsAndMCPConfigIDs(t *testing.T) {
	t.Parallel()

	callAt := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	resultAt := callAt.Add(3 * time.Second)
	configID := uuid.New()
	got := commitStep(t, buildCommitStepMessagesInput{
		toolNameToConfigID: map[string]uuid.UUID{"mcp_tool": configID},
		step: stepData{
			Content: []fantasy.Content{
				fantasy.ToolCallContent{ToolCallID: "call-1", ToolName: "mcp_tool", Input: `{}`},
				fantasy.ToolResultContent{ToolCallID: "call-1", ToolName: "mcp_tool", Result: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}},
			},
			ToolCallCreatedAt:   map[string]time.Time{"call-1": callAt},
			ToolResultCreatedAt: map[string]time.Time{"call-1": resultAt},
		},
	})
	require.Len(t, got.Messages, 2)
	callPart := parseMessageParts(t, got.Messages[0].Role, got.Messages[0].Content)[0]
	resultPart := parseMessageParts(t, got.Messages[1].Role, got.Messages[1].Content)[0]
	require.Equal(t, uuid.NullUUID{UUID: configID, Valid: true}, callPart.MCPServerConfigID)
	require.Equal(t, callAt, requireNotNilTime(t, callPart.CreatedAt))
	require.Equal(t, uuid.NullUUID{UUID: configID, Valid: true}, resultPart.MCPServerConfigID)
	require.Equal(t, resultAt, requireNotNilTime(t, resultPart.CreatedAt))
}

func TestBuildCommitStepMessages_HookRewrittenToolCalls(t *testing.T) {
	t.Parallel()

	type wantCall struct {
		id               string
		providerExecuted bool
		hookRewritten    bool
	}
	tests := []struct {
		name      string
		calls     []fantasy.Content
		rewritten map[string]json.RawMessage
		want      []wantCall
	}{
		{
			name: "MarksHookRewrittenToolCalls",
			calls: []fantasy.Content{
				fantasy.ToolCallContent{ToolCallID: "rewritten", ToolName: "execute", Input: `{"command":"echo admitted"}`},
				fantasy.ToolCallContent{ToolCallID: "untouched", ToolName: "execute", Input: `{"command":"echo original"}`},
			},
			rewritten: map[string]json.RawMessage{"rewritten": {}},
			want: []wantCall{
				{id: "rewritten", hookRewritten: true},
				{id: "untouched", hookRewritten: false},
			},
		},
		{
			name: "SkipsProviderExecutedRewriteAttribution",
			calls: []fantasy.Content{
				fantasy.ToolCallContent{ToolCallID: "shared", ToolName: "web_search", Input: `{"query":"coder"}`, ProviderExecuted: true},
				fantasy.ToolCallContent{ToolCallID: "shared", ToolName: "execute", Input: `{"command":"echo admitted"}`},
			},
			rewritten: map[string]json.RawMessage{"shared": {}},
			want: []wantCall{
				{id: "shared", providerExecuted: true, hookRewritten: false},
				{id: "shared", providerExecuted: false, hookRewritten: true},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := commitStep(t, buildCommitStepMessagesInput{
				step:                   stepData{Content: tc.calls},
				hookRewrittenToolCalls: tc.rewritten,
			})
			require.Len(t, got.Messages, 1)
			parts := parseMessageParts(t, got.Messages[0].Role, got.Messages[0].Content)
			require.Len(t, parts, len(tc.want))
			for i, w := range tc.want {
				require.Equal(t, w.id, parts[i].ToolCallID)
				require.Equal(t, w.providerExecuted, parts[i].ProviderExecuted)
				require.Equal(t, w.hookRewritten, parts[i].HookRewritten)
			}
		})
	}
}

func buildCompaction(t *testing.T, modelConfigID uuid.UUID, compaction chatloop.CompactionResult, pending ...database.ChatMessage) compactionMessagesForCommit {
	t.Helper()
	if modelConfigID == uuid.Nil {
		modelConfigID = uuid.New()
	}
	got, err := buildCompactionMessages(buildCompactionMessagesInput{
		modelConfigID:       modelConfigID,
		contentVersion:      chatprompt.CurrentContentVersion,
		toolCallID:          "summary-1",
		toolName:            "chat_summarized",
		compaction:          compaction,
		pendingUserMessages: pending,
	})
	require.NoError(t, err)
	return got
}

func TestBuildCompactionMessages(t *testing.T) {
	t.Parallel()

	t.Run("CompressedSummaryToolCallAndResult", func(t *testing.T) {
		t.Parallel()

		modelConfigID := uuid.New()
		got := buildCompaction(t, modelConfigID, chatloop.CompactionResult{
			SystemSummary:          "system summary",
			SummaryReport:          "user report",
			ThresholdPercent:       70,
			UsagePercent:           81.5,
			ContextTokens:          815,
			ChatContextLimit:       1000,
			TriggerContextLimit:    500,
			Runtime:                1500 * time.Millisecond,
			EstimatedContextTokens: 5,
			ProviderResponseID:     "resp_summary",
		})
		require.Len(t, got.Messages, 3)

		require.Equal(t, database.ChatMessageRoleUser, got.Messages[0].Role)
		require.Equal(t, database.ChatMessageVisibilityModel, got.Messages[0].Visibility)
		require.True(t, got.Messages[0].Compressed)
		require.Equal(t, uuid.NullUUID{UUID: modelConfigID, Valid: true}, got.Messages[0].ModelConfigID)
		require.Equal(t, "system summary", parseMessageParts(t, got.Messages[0].Role, got.Messages[0].Content)[0].Text)
		require.False(t, got.Messages[0].RuntimeMs.Valid)
		require.False(t, got.Messages[0].ProviderResponseID.Valid)

		require.Equal(t, database.ChatMessageRoleAssistant, got.Messages[1].Role)
		require.Equal(t, database.ChatMessageVisibilityUser, got.Messages[1].Visibility)
		require.True(t, got.Messages[1].Compressed)
		require.Equal(t, sql.NullInt64{Int64: 1500, Valid: true}, got.Messages[1].RuntimeMs)
		require.Equal(t, sql.NullString{String: "resp_summary", Valid: true}, got.Messages[1].ProviderResponseID)
		callPart := parseMessageParts(t, got.Messages[1].Role, got.Messages[1].Content)[0]
		require.Equal(t, codersdk.ChatMessagePartTypeToolCall, callPart.Type)
		require.Equal(t, "summary-1", callPart.ToolCallID)
		require.JSONEq(t, `{"source":"automatic","threshold_percent":70}`, string(callPart.Args))

		require.Equal(t, database.ChatMessageRoleTool, got.Messages[2].Role)
		require.Equal(t, database.ChatMessageVisibilityBoth, got.Messages[2].Visibility)
		require.True(t, got.Messages[2].Compressed)
		require.False(t, got.Messages[2].RuntimeMs.Valid)
		require.False(t, got.Messages[2].ProviderResponseID.Valid)
		resultPart := parseMessageParts(t, got.Messages[2].Role, got.Messages[2].Content)[0]
		require.Equal(t, codersdk.ChatMessagePartTypeToolResult, resultPart.Type)
		require.Equal(t, "summary-1", resultPart.ToolCallID)
		require.JSONEq(t, `{"summary":"user report","source":"automatic","threshold_percent":70,"usage_percent":81.5,"context_tokens":815,"context_limit_tokens":1000,"estimated_context_tokens":5,"trigger_context_limit_tokens":500}`, string(resultPart.Result))

		boundary := database.ChatMessage{
			Role:           got.Messages[2].Role,
			Content:        got.Messages[2].Content,
			ContentVersion: got.Messages[2].ContentVersion,
			Compressed:     true,
		}
		require.False(t, summaryRecordedUnderOtherTrigger(boundary, 70, 500))
		require.True(t, summaryRecordedUnderOtherTrigger(boundary, 40, 500))
		require.True(t, summaryRecordedUnderOtherTrigger(boundary, 70, 1000))
	})

	// A compaction that never reached the summary model call carries no
	// runtime, so its assistant row must persist runtime_ms NULL.
	t.Run("ZeroRuntimeLeavesRuntimeNull", func(t *testing.T) {
		t.Parallel()

		got := buildCompaction(t, uuid.Nil, chatloop.CompactionResult{
			SystemSummary:    "system summary",
			SummaryReport:    "user report",
			ThresholdPercent: 70,
			UsagePercent:     81.5,
			ContextTokens:    815,
			ChatContextLimit: 1000,
		})
		require.Len(t, got.Messages, 3)
		require.Equal(t, database.ChatMessageRoleAssistant, got.Messages[1].Role)
		for i := range got.Messages {
			require.False(t, got.Messages[i].RuntimeMs.Valid)
		}
	})

	t.Run("ManualSource", func(t *testing.T) {
		t.Parallel()

		got := buildCompaction(t, uuid.Nil, chatloop.CompactionResult{
			SystemSummary:          "system summary",
			SummaryReport:          "user report",
			Source:                 chatloop.CompactionSourceManual,
			ThresholdPercent:       70,
			UsagePercent:           10,
			EstimatedContextTokens: 5,
			ContextTokens:          100,
			ChatContextLimit:       1000,
			TriggerContextLimit:    500,
		})
		require.Len(t, got.Messages, 3)

		callPart := parseMessageParts(t, got.Messages[1].Role, got.Messages[1].Content)[0]
		require.JSONEq(t, `{"source":"manual","threshold_percent":70}`, string(callPart.Args))
		resultPart := parseMessageParts(t, got.Messages[2].Role, got.Messages[2].Content)[0]
		require.JSONEq(t, `{"summary":"user report","source":"manual","threshold_percent":70,"usage_percent":10,"context_tokens":100,"context_limit_tokens":1000,"estimated_context_tokens":5,"trigger_context_limit_tokens":500}`, string(resultPart.Result))
	})

	t.Run("ReplaysPendingUserMessages", func(t *testing.T) {
		t.Parallel()

		modelConfigID := uuid.New()
		got := buildCompaction(
			t,
			modelConfigID,
			chatloop.CompactionResult{
				SystemSummary:    "system summary",
				SummaryReport:    "user report",
				ThresholdPercent: 70,
			},
			userMsg(t, 10, "do final checks, do NOT start a review"),
			userMsg(t, 11, "also update the scope doc"),
		)
		require.Len(t, got.Messages, 5)
		for i := range 3 {
			require.True(t, got.Messages[i].Compressed, "boundary trio stays compressed")
		}
		for i, want := range []string{"do final checks, do NOT start a review", "also update the scope doc"} {
			replay := got.Messages[3+i]
			require.Equal(t, database.ChatMessageRoleUser, replay.Role)
			require.Equal(t, database.ChatMessageVisibilityModel, replay.Visibility)
			require.False(t, replay.Compressed, "replay rows must stay inside the post-boundary prompt window")
			require.Equal(t, uuid.NullUUID{UUID: modelConfigID, Valid: true}, replay.ModelConfigID)
			require.Equal(t, chatprompt.CurrentContentVersion, replay.ContentVersion)
			require.Equal(t, want, parseMessageParts(t, replay.Role, replay.Content)[0].Text)
		}
	})
}

func userMsg(t *testing.T, id int64, text string) database.ChatMessage {
	t.Helper()
	return dbMessage(t, id, database.ChatMessageRoleUser, false, codersdk.ChatMessageText(text))
}

func asstMsg(t *testing.T, id int64, text string) database.ChatMessage {
	t.Helper()
	return dbMessage(t, id, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText(text))
}

func summaryBoundaryTriplet(t *testing.T, startID int64, callArgs, resultJSON string) []database.ChatMessage {
	t.Helper()
	var args json.RawMessage
	if callArgs != "" {
		args = json.RawMessage(callArgs)
	}
	if resultJSON == "" {
		resultJSON = `{}`
	}
	return []database.ChatMessage{
		dbMessage(t, startID, database.ChatMessageRoleUser, true, codersdk.ChatMessageText("summary")),
		dbMessage(t, startID+1, database.ChatMessageRoleAssistant, true, codersdk.ChatMessageToolCall("summary-1", "chat_summarized", args)),
		dbMessage(t, startID+2, database.ChatMessageRoleTool, true, codersdk.ChatMessageToolResult("summary-1", "chat_summarized", json.RawMessage(resultJSON), false, false)),
	}
}

func TestCurrentTurnStepCount(t *testing.T) {
	t.Parallel()

	hookContext := userMsg(t, 4, "hook context")
	hookContext.Visibility = database.ChatMessageVisibilityModel
	toolRes := dbMessage(t, 5, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("call", "tool", json.RawMessage(`{}`), false, false))

	tests := []struct {
		name     string
		messages []database.ChatMessage
		want     int
	}{
		{
			name:     "ExcludesCompressedCompactionMessages",
			messages: append(append([]database.ChatMessage{userMsg(t, 1, "start"), asstMsg(t, 2, "first")}, summaryBoundaryTriplet(t, 3, "", "")...), asstMsg(t, 6, "second")),
			want:     2,
		},
		{
			name:     "CountsAssistantMessagesAfterLatestUser",
			messages: []database.ChatMessage{userMsg(t, 1, "old"), asstMsg(t, 2, "old answer"), userMsg(t, 3, "new"), asstMsg(t, 4, "one"), toolRes, asstMsg(t, 6, "two")},
			want:     2,
		},
		{
			name:     "IgnoresHookModelContext",
			messages: []database.ChatMessage{userMsg(t, 1, "prompt"), asstMsg(t, 2, "one"), toolRes, hookContext, asstMsg(t, 5, "two")},
			want:     2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, currentTurnStepCount(tc.messages))
		})
	}
}

func TestDecisionCompactsAgainAfterPostCompactionTurn(t *testing.T) {
	t.Parallel()

	messages := append(
		append([]database.ChatMessage{userMsg(t, 1, "initial request")}, summaryBoundaryTriplet(t, 2, "", "")...),
		asstMsg(t, 5, "continued after compaction"),
		userMsg(t, 6, "next request"),
	)

	decision, err := decideGenerationAction(generationDecisionInput{
		maxSteps:                   codersdk.DefaultChatMaxStepsPerTurn,
		messages:                   messages,
		compactionEnabled:          true,
		compactionNeeded:           true,
		compactionThresholdPercent: 70,
		compactionContextLimit:     100,
	})
	require.NoError(t, err)
	require.Equal(t, generationActionCompact, decision.kind)
}

func TestDecideGenerationActionMaxSteps(t *testing.T) {
	t.Parallel()

	// historyWithSteps returns a prompt followed by steps resolved tool
	// calls, so the history is incomplete and only the step limit can
	// finish the turn.
	historyWithSteps := func(t *testing.T, steps int) []database.ChatMessage {
		t.Helper()
		messages := []database.ChatMessage{userMsg(t, 1, "prompt")}
		for i := range steps {
			callID := fmt.Sprintf("call-%d", i)
			nextID := int64(len(messages) + 1)
			messages = append(messages,
				dbMessage(t, nextID, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall(callID, "tool", json.RawMessage(`{}`))),
				dbMessage(t, nextID+1, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult(callID, "tool", json.RawMessage(`{}`), false, false)),
			)
		}
		return messages
	}

	for _, maxSteps := range []int{1, 3, codersdk.DefaultChatMaxStepsPerTurn} {
		t.Run(fmt.Sprintf("MaxSteps%d", maxSteps), func(t *testing.T) {
			t.Parallel()

			below, err := decideGenerationAction(generationDecisionInput{
				messages: historyWithSteps(t, maxSteps-1),
				maxSteps: maxSteps,
			})
			require.NoError(t, err)
			require.Equal(t, generationActionGenerateAssistant, below.kind)

			atLimit, err := decideGenerationAction(generationDecisionInput{
				messages: historyWithSteps(t, maxSteps),
				maxSteps: maxSteps,
			})
			require.NoError(t, err)
			require.Equal(t, generationActionFinishTurn, atLimit.kind)
			require.Equal(t, generationFinishReasonMaxSteps, atLimit.finishReason)
		})
	}

	for name, maxSteps := range map[string]int{"RejectsZero": 0, "RejectsNegative": -1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := decideGenerationAction(generationDecisionInput{
				messages: historyWithSteps(t, 1),
				maxSteps: maxSteps,
			})
			require.Error(t, err)
			require.True(t, isTerminalGeneration(err), "a step limit below 1 cannot succeed on retry")
		})
	}
}

// TestDecisionForcedCompaction verifies the manual compaction request
// ordering contract: a pending request beats the history-complete
// FinishTurn decision on idle chats, loses to unresolved tool calls,
// respects clear boundaries, and is skipped when nothing after the latest
// boundary is compactable.
func TestDecisionForcedCompaction(t *testing.T) {
	t.Parallel()

	requestedChat := database.Chat{
		CompactionRequestedAt: sql.NullTime{Time: time.Now(), Valid: true},
	}
	qaHistory := []database.ChatMessage{userMsg(t, 1, "question"), asstMsg(t, 2, "answer")}
	postSummaryHistory := append(
		summaryBoundaryTriplet(t, 1, "", ""),
		userMsg(t, 4, "follow-up question"),
		asstMsg(t, 5, "follow-up answer"),
	)

	tests := []struct {
		name        string
		chat        database.Chat
		messages    []database.ChatMessage
		wantKind    generationActionKind
		wantNotKind generationActionKind
		wantForced  bool
		sameAsNoReq bool
	}{
		{
			name:       "beats history complete",
			chat:       requestedChat,
			messages:   qaHistory,
			wantKind:   generationActionCompact,
			wantForced: true,
		},
		{
			name: "loses to unresolved tool calls",
			chat: requestedChat,
			messages: []database.ChatMessage{
				userMsg(t, 1, "question"),
				dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("read-1", "read_file", json.RawMessage(`{}`))),
			},
			wantKind: generationActionExecuteLocalTools,
		},
		{
			// Everything up to and including the latest boundary is compressed;
			// no uncompressed assistant follows, so the forced compact is skipped
			// and the normal decision applies.
			name:        "skipped when nothing compactable",
			chat:        requestedChat,
			messages:    postSummaryHistory[:3],
			sameAsNoReq: true,
		},
		{
			// With an uncompressed assistant after the boundary the forced
			// compact fires again.
			name:       "fires again after post-boundary assistant",
			chat:       requestedChat,
			messages:   postSummaryHistory,
			wantKind:   generationActionCompact,
			wantForced: true,
		},
		{
			name:     "no request follows normal decision",
			messages: qaHistory,
			wantKind: generationActionFinishTurn,
		},
		{
			// A stale compaction request must not reach across a clear boundary.
			name:        "respects clear boundary",
			chat:        requestedChat,
			messages:    append(append([]database.ChatMessage(nil), qaHistory...), clearBoundaryTriplet(t, 3)...),
			wantNotKind: generationActionCompact,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			decision, err := decideGenerationAction(generationDecisionInput{
				maxSteps: codersdk.DefaultChatMaxStepsPerTurn,
				chat:     tc.chat,
				messages: tc.messages,
			})
			require.NoError(t, err)
			if tc.sameAsNoReq {
				unrequested, err := decideGenerationAction(generationDecisionInput{
					maxSteps: codersdk.DefaultChatMaxStepsPerTurn,
					messages: tc.messages,
				})
				require.NoError(t, err)
				require.Equal(t, unrequested.kind, decision.kind, "stale request must not change the decision")
			}
			if tc.wantKind != "" {
				require.Equal(t, tc.wantKind, decision.kind)
			}
			if tc.wantNotKind != "" {
				require.NotEqual(t, tc.wantNotKind, decision.kind)
			}
			require.Equal(t, tc.wantForced, decision.forced)
		})
	}
}

func TestBuildClearMessages_CompressedSentinelToolCallAndResult(t *testing.T) {
	t.Parallel()

	modelConfigID := uuid.New()
	built, err := buildClearMessages(buildClearMessagesInput{
		modelConfigID: modelConfigID,
		toolCallID:    "chat_cleared_test",
	})
	require.NoError(t, err)
	require.Len(t, built, 3)
	for _, msg := range built {
		require.True(t, msg.Compressed, "every boundary row must be compressed")
		require.Equal(t, modelConfigID, msg.ModelConfigID.UUID)
	}

	sentinel := built[0]
	require.Equal(t, database.ChatMessageRoleUser, sentinel.Role)
	require.Equal(t, database.ChatMessageVisibilityModel, sentinel.Visibility)
	sentinelParts := parseMessageParts(t, sentinel.Role, sentinel.Content)
	require.Len(t, sentinelParts, 1)
	require.Equal(t, "Previous conversation context was cleared by the user.", sentinelParts[0].Text)

	call := built[1]
	require.Equal(t, database.ChatMessageRoleAssistant, call.Role)
	require.Equal(t, database.ChatMessageVisibilityUser, call.Visibility)
	callParts := parseMessageParts(t, call.Role, call.Content)
	require.Len(t, callParts, 1)
	require.Equal(t, codersdk.ChatMessagePartTypeToolCall, callParts[0].Type)
	require.Equal(t, "chat_cleared", callParts[0].ToolName)
	require.Equal(t, "chat_cleared_test", callParts[0].ToolCallID)
	require.JSONEq(t, `{"source":"manual"}`, string(callParts[0].Args))

	result := built[2]
	require.Equal(t, database.ChatMessageRoleTool, result.Role)
	require.Equal(t, database.ChatMessageVisibilityBoth, result.Visibility)
	resultParts := parseMessageParts(t, result.Role, result.Content)
	require.Len(t, resultParts, 1)
	require.Equal(t, codersdk.ChatMessagePartTypeToolResult, resultParts[0].Type)
	require.Equal(t, "chat_cleared", resultParts[0].ToolName)
	require.JSONEq(t, `{"source":"manual"}`, string(resultParts[0].Result))
}

func clearBoundaryTriplet(t *testing.T, startID int64) []database.ChatMessage {
	t.Helper()
	sentinel := dbMessage(t, startID, database.ChatMessageRoleUser, true, codersdk.ChatMessageText("cleared"))
	sentinel.Visibility = database.ChatMessageVisibilityModel
	return []database.ChatMessage{
		sentinel,
		dbMessage(t, startID+1, database.ChatMessageRoleAssistant, true, codersdk.ChatMessageToolCall("clear-1", "chat_cleared", json.RawMessage(`{"source":"manual"}`))),
		dbMessage(t, startID+2, database.ChatMessageRoleTool, true, codersdk.ChatMessageToolResult("clear-1", "chat_cleared", json.RawMessage(`{"source":"manual"}`), false, false)),
	}
}

func TestLatestContextBoundaryIndex_RecognizesClearAndSummarize(t *testing.T) {
	t.Parallel()

	messages := append(summaryBoundaryTriplet(t, 1, "", ""), userMsg(t, 4, "question"), asstMsg(t, 5, "answer"))
	require.Equal(t, 2, latestContextBoundaryIndex(messages),
		"compaction result row is the latest boundary")

	messages = append(messages, clearBoundaryTriplet(t, 6)...)
	require.Equal(t, 7, latestContextBoundaryIndex(messages),
		"clear boundary supersedes the earlier compaction boundary")

	// An uncompressed chat_cleared row is not a boundary.
	require.False(t, isContextBoundaryMessage(
		dbMessage(t, 9, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("clear-2", "chat_cleared", nil)),
	))
}

func TestHasClearableMessageAfter(t *testing.T) {
	t.Parallel()

	system := dbMessage(t, 1, database.ChatMessageRoleSystem, false, codersdk.ChatMessageText("system prompt"))
	userVisible := asstMsg(t, 2, "status note")
	userVisible.Visibility = database.ChatMessageVisibilityUser
	conversation := userMsg(t, 3, "question")

	require.False(t, hasClearableMessageAfter([]database.ChatMessage{system, userVisible}, -1),
		"system prompts and user-visibility rows alone are not clearable")
	require.True(t, hasClearableMessageAfter([]database.ChatMessage{system, userVisible, conversation}, -1))
	require.False(t, hasClearableMessageAfter([]database.ChatMessage{conversation}, 0),
		"nothing after the boundary index")
}

func TestCompactionStatusFromHistory(t *testing.T) {
	t.Parallel()

	const thresholdPercent = int32(70)
	readCall := dbMessage(t, 4, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("read-1", "read_file", json.RawMessage(`{}`)))

	type check struct {
		threshold    int32
		contextLimit int64
		want         compactionStatus
	}
	tests := []struct {
		name     string
		messages []database.ChatMessage
		checks   []check
	}{
		{
			name:     "needed without boundary",
			messages: []database.ChatMessage{userMsg(t, 1, "start"), readCall},
			checks:   []check{{threshold: thresholdPercent, contextLimit: 100, want: compactionStatusNeeded}},
		},
		{
			name:     "after compaction without post boundary history",
			messages: summaryBoundaryTriplet(t, 1, "", ""),
			checks:   []check{{threshold: thresholdPercent, contextLimit: 100, want: compactionStatusAfterCompaction}},
		},
		{
			name:     "needed after under limit post compaction assistant",
			messages: append(summaryBoundaryTriplet(t, 1, "", ""), withUsage(asstMsg(t, 4, "continued"), 20, 100), userMsg(t, 5, "next")),
			checks:   []check{{threshold: thresholdPercent, contextLimit: 100, want: compactionStatusNeeded}},
		},
		{
			name:     "still over limit from first post compaction assistant usage",
			messages: append(summaryBoundaryTriplet(t, 1, "", ""), withUsage(readCall, 80, 100)),
			checks: []check{
				{threshold: thresholdPercent, contextLimit: 100, want: compactionStatusStillOverLimit},
				// Zero threshold compacts again instead of reporting still over limit.
				{threshold: 0, contextLimit: 100, want: compactionStatusNeeded},
			},
		},
		{
			name:     "still over limit includes prompt cache tokens",
			messages: append(summaryBoundaryTriplet(t, 1, "", ""), withUsageTokens(readCall, fantasy.Usage{CacheReadTokens: 80}, 100)),
			checks:   []check{{threshold: thresholdPercent, contextLimit: 100, want: compactionStatusStillOverLimit}},
		},
		{
			name:     "still over limit uses configured context limit",
			messages: append(summaryBoundaryTriplet(t, 1, "", ""), withUsage(readCall, 80, 200)),
			checks: []check{
				{threshold: thresholdPercent, contextLimit: 100, want: compactionStatusStillOverLimit},
				{threshold: thresholdPercent, contextLimit: 200, want: compactionStatusNeeded},
			},
		},
		{
			name: "summary under a different trigger compacts again",
			messages: append(
				summaryBoundaryTriplet(t, 1, `{"threshold_percent":70}`, `{"threshold_percent":70,"context_limit_tokens":1000,"trigger_context_limit_tokens":100}`),
				withUsage(readCall, 80, 100),
			),
			checks: []check{
				{threshold: 70, contextLimit: 100, want: compactionStatusStillOverLimit},
				{threshold: 40, contextLimit: 100, want: compactionStatusNeeded},
				{threshold: 70, contextLimit: 90, want: compactionStatusNeeded},
			},
		},
		{
			name: "summary without trigger limit compares context limit",
			messages: append(
				summaryBoundaryTriplet(t, 1, `{"threshold_percent":70}`, `{"threshold_percent":70,"context_limit_tokens":1000}`),
				withUsage(readCall, 800, 1000),
			),
			checks: []check{
				{threshold: 70, contextLimit: 1000, want: compactionStatusStillOverLimit},
				{threshold: 70, contextLimit: 500, want: compactionStatusNeeded},
			},
		},
		{
			name:     "still over limit includes exact threshold boundary",
			messages: append(summaryBoundaryTriplet(t, 1, "", ""), withUsage(readCall, 70, 100)),
			checks:   []check{{threshold: thresholdPercent, contextLimit: 100, want: compactionStatusStillOverLimit}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, chk := range tc.checks {
				got := compactionStatusFromHistory(tc.messages, compactionRequirementNeeded, chk.threshold, chk.contextLimit)
				require.Equal(t, chk.want, got)
			}
		})
	}
}

func TestDecisionDetectsStopAfterToolFromCommittedHistory(t *testing.T) {
	t.Parallel()

	hookContext := userMsg(t, 4, "hook context")
	hookContext.Visibility = database.ChatMessageVisibilityModel

	base := func(result string, isError bool) []database.ChatMessage {
		return []database.ChatMessage{
			userMsg(t, 1, "plan"),
			dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("plan-1", "propose_plan", json.RawMessage(`{}`))),
			dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("plan-1", "propose_plan", json.RawMessage(result), isError, false)),
		}
	}

	tests := []struct {
		name     string
		messages []database.ChatMessage
		want     bool
	}{
		{name: "SuccessfulStopTool", messages: base(`{"ok":true}`, false), want: true},
		{name: "ErroredStopTool", messages: base(`{"error":"no"}`, true), want: false},
		{name: "AcrossHookContext", messages: append(base(`{"ok":true}`, false), hookContext), want: true},
	}
	stopTools := map[string]struct{}{"propose_plan": {}}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := historyHasStopAfterToolResult(tc.messages, stopTools)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestCurrentTurnAdvisorUses(t *testing.T) {
	t.Parallel()

	advice, err := json.Marshal(chatadvisor.AdvisorResult{
		Type:   chatadvisor.ResultTypeAdvice,
		Advice: strings.Repeat("long advice ", 1000),
	})
	require.NoError(t, err)
	truncatedAdvice, truncated := chatloop.TruncateToolResultText(string(advice), 1024)
	require.True(t, truncated)
	truncatedPart := chatprompt.PartFromContent(fantasy.ToolResultContent{
		ToolCallID: "advisor-truncated",
		ToolName:   chatadvisor.ToolName,
		Result:     fantasy.ToolResultOutputContentText{Text: truncatedAdvice},
	})
	interruptedPart := chatprompt.PartFromContent(fantasy.ToolResultContent{
		ToolCallID: "advisor-interrupted",
		ToolName:   chatadvisor.ToolName,
		Result:     fantasy.ToolResultOutputContentError{Error: xerrors.New(interruptedToolResultErrorMessage)},
	})

	messages := []database.ChatMessage{
		userMsg(t, 1, "plan"),
		dbMessage(t, 2, database.ChatMessageRoleTool, false, truncatedPart),
		dbMessage(t, 3, database.ChatMessageRoleTool, false, interruptedPart),
	}
	got, err := currentTurnAdvisorUses(context.Background(), slogtest.Make(t, nil), messages)
	require.NoError(t, err)
	require.Equal(t, 1, got, "truncated advice consumed a use; an interrupted call did not")
}

func TestDecisionDetectsCurrentHistoryCompletion(t *testing.T) {
	t.Parallel()

	execCall := dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("call-1", "execute", json.RawMessage(`{}`)))
	execResult := dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("call-1", "execute", json.RawMessage(`{"ok":true}`), false, false))

	tests := []struct {
		name     string
		messages []database.ChatMessage
		want     bool
	}{
		{name: "AssistantTextEndsTurn", messages: []database.ChatMessage{userMsg(t, 1, "hello"), asstMsg(t, 2, "done")}, want: true},
		{name: "UnresolvedToolCallIncomplete", messages: []database.ChatMessage{userMsg(t, 1, "hello"), execCall}, want: false},
		{name: "ResolvedToolCallNeedsFollowUp", messages: []database.ChatMessage{userMsg(t, 1, "hello"), execCall, execResult}, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			complete, err := currentHistoryComplete(tc.messages)
			require.NoError(t, err)
			require.Equal(t, tc.want, complete)
		})
	}
}

func TestDecisionObservesToolCallsAnsweredBeforeExecution(t *testing.T) {
	t.Parallel()

	// A pre_tool_use hook denied the first computer call at admission, so
	// its result committed with the assistant step and only the last call is
	// left to run. The chat loop still sees the denied call in its place,
	// so it can halt the later computer call, while the pending client call
	// stays out.
	messages := []database.ChatMessage{
		userMsg(t, 1, "fill in the form"),
		dbMessage(t, 2, database.ChatMessageRoleAssistant, false,
			codersdk.ChatMessageToolCall("call-denied", "computer", json.RawMessage(`{"action":"left_click"}`)),
			codersdk.ChatMessageToolCall("call-client", "client_tool", json.RawMessage(`{}`)),
			codersdk.ChatMessageToolCall("call-allowed", "computer", json.RawMessage(`{"action":"type","text":"hi"}`)),
		),
		dbMessage(t, 3, database.ChatMessageRoleTool, false,
			codersdk.ChatMessageToolResult("call-denied", "computer", json.RawMessage(`{"error":"denied"}`), true, false)),
	}
	decision, err := decideGenerationAction(generationDecisionInput{
		maxSteps:         codersdk.DefaultChatMaxStepsPerTurn,
		messages:         messages,
		dynamicToolNames: map[string]bool{"client_tool": true},
	})
	require.NoError(t, err)
	require.Equal(t, generationActionExecuteLocalTools, decision.kind)
	callIDs := func(calls []fantasy.ToolCallContent) []string {
		ids := make([]string, 0, len(calls))
		for _, call := range calls {
			ids = append(ids, call.ToolCallID)
		}
		return ids
	}
	require.Equal(t, []string{"call-allowed"}, callIDs(decision.localToolCalls))
	require.Equal(t, []string{"call-denied", "call-allowed"}, callIDs(decision.observedToolCalls))
}

func bufferedParts(entries ...messagepartbuffer.Part) []messagepartbuffer.Part {
	for i := range entries {
		entries[i].Seq = int64(i + 1)
		if entries[i].Role == "" {
			entries[i].Role = codersdk.ChatMessageRoleAssistant
		}
	}
	return entries
}

func asstPart(part codersdk.ChatMessagePart) messagepartbuffer.Part {
	return messagepartbuffer.Part{Role: codersdk.ChatMessageRoleAssistant, MessagePart: part}
}

func toolPart(part codersdk.ChatMessagePart) messagepartbuffer.Part {
	return messagepartbuffer.Part{Role: codersdk.ChatMessageRoleTool, MessagePart: part}
}

func partialMessages(t *testing.T, input bufferedPartsToPartialMessagesInput) []chatstate.Message {
	t.Helper()
	if input.modelConfigID == uuid.Nil {
		input.modelConfigID = uuid.New()
	}
	if input.contentVersion == 0 {
		input.contentVersion = chatprompt.CurrentContentVersion
	}
	got, err := bufferedPartsToPartialMessages(input)
	require.NoError(t, err)
	return got
}

func TestBufferedPartsToPartialMessages_ToolCallDeltas(t *testing.T) {
	t.Parallel()

	createdAt := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	tests := []struct {
		name              string
		parts             []messagepartbuffer.Part
		interruptedAt     time.Time
		wantAssistantLen  int
		wantCallPartIndex int
		wantHasLeadingTxt bool
	}{
		{
			name: "NormalizesToolCallDeltasBeforeFinal",
			parts: bufferedParts(
				asstPart(codersdk.ChatMessageText("partial ")),
				asstPart(codersdk.ChatMessagePart{
					Type:       codersdk.ChatMessagePartTypeToolCall,
					ToolCallID: "call-1",
					ToolName:   "execute",
					ArgsDelta:  `{"cmd":`,
				}),
				asstPart(codersdk.ChatMessagePart{
					Type:       codersdk.ChatMessagePartTypeToolCall,
					ToolCallID: "call-1",
					ToolName:   "execute",
					ArgsDelta:  `"ignored"}`,
				}),
				asstPart(codersdk.ChatMessageToolCall("call-1", "execute", json.RawMessage(`{"cmd":"pwd"}`))),
			),
			interruptedAt:     createdAt,
			wantAssistantLen:  2,
			wantCallPartIndex: 1,
			wantHasLeadingTxt: true,
		},
		{
			name: "MergesToolCallDeltasWithoutFinal",
			parts: bufferedParts(
				asstPart(codersdk.ChatMessagePart{
					Type:       codersdk.ChatMessagePartTypeToolCall,
					ToolCallID: "call-1",
					ToolName:   "execute",
					ArgsDelta:  `{"cmd":`,
				}),
				asstPart(codersdk.ChatMessagePart{
					Type:       codersdk.ChatMessagePartTypeToolCall,
					ToolCallID: "call-1",
					ToolName:   "execute",
					ArgsDelta:  `"pwd"}`,
				}),
			),
			wantAssistantLen:  1,
			wantCallPartIndex: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := partialMessages(t, bufferedPartsToPartialMessagesInput{
				parts:         tc.parts,
				interruptedAt: tc.interruptedAt,
			})
			require.Len(t, got, 2)
			assistantParts := parseMessageParts(t, got[0].Role, got[0].Content)
			require.Len(t, assistantParts, tc.wantAssistantLen)
			if tc.wantHasLeadingTxt {
				require.Equal(t, codersdk.ChatMessagePartTypeText, assistantParts[0].Type)
			}
			call := assistantParts[tc.wantCallPartIndex]
			require.Equal(t, codersdk.ChatMessagePartTypeToolCall, call.Type)
			require.Equal(t, "call-1", call.ToolCallID)
			require.Empty(t, call.ArgsDelta)
			require.JSONEq(t, `{"cmd":"pwd"}`, string(call.Args))
			syntheticParts := parseMessageParts(t, got[1].Role, got[1].Content)
			require.Len(t, syntheticParts, 1)
			require.Equal(t, "call-1", syntheticParts[0].ToolCallID)
		})
	}
}

func TestBufferedPartsToPartialMessages_CoalescingAndSplitting(t *testing.T) {
	t.Parallel()

	interruptedAt := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	firstStart := time.Date(2026, 3, 4, 5, 6, 1, 0, time.UTC)
	secondStart := time.Date(2026, 3, 4, 5, 6, 2, 0, time.UTC)
	narration := func(text string) codersdk.ChatMessagePart {
		part := codersdk.ChatMessageText(text)
		part.Narration = true
		return part
	}

	tests := []struct {
		name      string
		parts     []messagepartbuffer.Part
		format    func(t *testing.T, msgs []chatstate.Message) [][]string
		want      [][]string
		assertMsg string
	}{
		{
			// Whitespace-only deltas must stay inside the run because prompt replay
			// drops whitespace-only text parts.
			name: "CoalescesStreamedDeltas",
			parts: bufferedParts(
				asstPart(codersdk.ChatMessageReasoning("think")),
				asstPart(codersdk.ChatMessageReasoning("ing")),
				asstPart(codersdk.ChatMessageText("Hel")),
				asstPart(codersdk.ChatMessageText("lo,")),
				asstPart(codersdk.ChatMessageText(" ")),
				asstPart(codersdk.ChatMessageText("world")),
				asstPart(codersdk.ChatMessageText("\n\n")),
				asstPart(codersdk.ChatMessageToolCall("call-1", "execute", json.RawMessage(`{"cmd":"pwd"}`))),
				asstPart(codersdk.ChatMessageText("after")),
				asstPart(codersdk.ChatMessageText(" the call")),
			),
			format: func(t *testing.T, msgs []chatstate.Message) [][]string {
				require.NotEmpty(t, msgs)
				require.Equal(t, database.ChatMessageRoleAssistant, msgs[0].Role)
				var row []string
				for _, part := range parseMessageParts(t, msgs[0].Role, msgs[0].Content) {
					row = append(row, string(part.Type)+":"+part.Text)
				}
				return [][]string{row}
			},
			want:      [][]string{{"reasoning:thinking", "text:Hello, world\n\n", "tool-call:", "text:after the call"}},
			assertMsg: "adjacent deltas of the same type must be persisted as one part",
		},
		{
			name: "ToolResultEndsTextRun",
			parts: bufferedParts(
				asstPart(codersdk.ChatMessageText("a")),
				asstPart(codersdk.ChatMessageToolCall("call-1", "execute", json.RawMessage(`{"cmd":"pwd"}`))),
				asstPart(codersdk.ChatMessageText("b")),
				asstPart(codersdk.ChatMessageText("c")),
				toolPart(codersdk.ChatMessageToolResult("call-1", "execute", json.RawMessage(`{"ok":true}`), false, false)),
				asstPart(codersdk.ChatMessageText("d")),
				asstPart(codersdk.ChatMessageText("e")),
			),
			format: func(t *testing.T, msgs []chatstate.Message) [][]string {
				var out [][]string
				for _, msg := range msgs {
					row := []string{string(msg.Role)}
					for _, part := range parseMessageParts(t, msg.Role, msg.Content) {
						row = append(row, string(part.Type)+":"+part.Text)
					}
					out = append(out, row)
				}
				return out
			},
			want: [][]string{
				{"assistant", "text:a", "tool-call:", "text:bc"},
				{"tool", "tool-result:"},
				{"assistant", "text:de"},
			},
			assertMsg: "a tool result must end the open text run",
		},
		{
			name: "SplitsAdjacentReasoningBlocks",
			parts: bufferedParts(
				asstPart(withCreatedAt(codersdk.ChatMessageReasoning("first "), firstStart)),
				asstPart(withCreatedAt(codersdk.ChatMessageReasoning("thought"), firstStart)),
				asstPart(withCreatedAt(codersdk.ChatMessageReasoning("second "), secondStart)),
				asstPart(withCreatedAt(codersdk.ChatMessageReasoning("thought"), secondStart)),
			),
			format: func(t *testing.T, msgs []chatstate.Message) [][]string {
				require.Len(t, msgs, 1)
				var row []string
				for _, part := range parseMessageParts(t, msgs[0].Role, msgs[0].Content) {
					row = append(row, part.Text+"@"+requireNotNilTime(t, part.CreatedAt).Format(time.TimeOnly))
				}
				return [][]string{row}
			},
			want:      [][]string{{"first thought@05:06:01", "second thought@05:06:02"}},
			assertMsg: "each reasoning block must keep its own part and start time",
		},
		{
			name: "SplitsNarrationFromAnswer",
			parts: bufferedParts(
				asstPart(narration("Checking the ")),
				asstPart(narration("repo.")),
				asstPart(codersdk.ChatMessageText("The answer ")),
				asstPart(codersdk.ChatMessageText("is 42.")),
				asstPart(narration("Next, the tests.")),
			),
			format: func(t *testing.T, msgs []chatstate.Message) [][]string {
				require.Len(t, msgs, 1)
				var row []string
				for _, part := range parseMessageParts(t, msgs[0].Role, msgs[0].Content) {
					row = append(row, fmt.Sprintf("narration=%t:%s", part.Narration, part.Text))
				}
				return [][]string{row}
			},
			want:      [][]string{{"narration=true:Checking the repo.", "narration=false:The answer is 42.", "narration=true:Next, the tests."}},
			assertMsg: "narration and the answer must be separate parts",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := partialMessages(t, bufferedPartsToPartialMessagesInput{
				parts:         tc.parts,
				interruptedAt: interruptedAt,
			})
			require.Equal(t, tc.want, tc.format(t, got), tc.assertMsg)
		})
	}
}

// BenchmarkBufferedPartsToPartialMessages_StreamedTextDeltas persists N
// seven-byte text deltas as one run; B/op should grow linearly with N. A 1 MiB
// episode holds about 2,475 such deltas, so N=2500 is close to the largest
// real input.
func BenchmarkBufferedPartsToPartialMessages_StreamedTextDeltas(b *testing.B) {
	for _, n := range []int{1000, 2500} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			parts := make([]messagepartbuffer.Part, n)
			for i := range parts {
				parts[i] = messagepartbuffer.Part{
					Seq:         int64(i + 1),
					Role:        codersdk.ChatMessageRoleAssistant,
					MessagePart: codersdk.ChatMessageText("1234567"),
				}
			}
			input := bufferedPartsToPartialMessagesInput{
				parts:          parts,
				modelConfigID:  uuid.New(),
				contentVersion: chatprompt.CurrentContentVersion,
				logger:         slog.Make(),
				interruptedAt:  time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := bufferedPartsToPartialMessages(input); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestBufferedPartsToPartialMessages_AttemptRuntime(t *testing.T) {
	t.Parallel()

	type wantMsg struct {
		role      database.ChatMessageRole
		runtimeMs sql.NullInt64
	}
	tests := []struct {
		name     string
		parts    []messagepartbuffer.Part
		wantMsgs []wantMsg
	}{
		{
			name: "AttachesAttemptRuntime",
			parts: bufferedParts(
				asstPart(codersdk.ChatMessageText("partial ")),
				asstPart(codersdk.ChatMessageToolCall("call-1", "execute", json.RawMessage(`{"cmd":"pwd"}`))),
			),
			wantMsgs: []wantMsg{
				{role: database.ChatMessageRoleAssistant, runtimeMs: sql.NullInt64{Int64: 1500, Valid: true}},
				{role: database.ChatMessageRoleTool},
			},
		},
		{
			name:     "DropsRuntimeWithoutParts",
			parts:    nil,
			wantMsgs: nil,
		},
		{
			// Tool execution publishes assistant-role file parts for
			// attachments. A suffix containing only those is a tool batch,
			// not model generation, so its span is not billed.
			name:     "DropsRuntimeWithOnlyAttachmentFiles",
			parts:    bufferedParts(asstPart(codersdk.ChatMessageFile(uuid.New(), "image/png", "screenshot.png"))),
			wantMsgs: []wantMsg{{role: database.ChatMessageRoleAssistant}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := partialMessages(t, bufferedPartsToPartialMessagesInput{
				parts:          tc.parts,
				attemptRuntime: 1500 * time.Millisecond,
			})
			require.Len(t, got, len(tc.wantMsgs))
			for i, w := range tc.wantMsgs {
				require.Equal(t, w.role, got[i].Role)
				require.Equal(t, w.runtimeMs, got[i].RuntimeMs)
			}
		})
	}
}

func TestBufferedPartsToPartialMessages_StreamingToolResultDeltasNotDurable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		parts              []messagepartbuffer.Part
		wantNotContains    string
		wantExactWarnCount int
		wantReason         string
	}{
		{
			name: "ResultDeltaDoesNotAnswer",
			parts: bufferedParts(
				asstPart(codersdk.ChatMessageToolCall("call-1", "advisor", json.RawMessage(`{}`))),
				toolPart(codersdk.ChatMessagePart{
					Type:        codersdk.ChatMessagePartTypeToolResult,
					ToolCallID:  "call-1",
					ToolName:    "advisor",
					ResultDelta: `{"type":"advice"}`,
				}),
			),
		},
		{
			// Reasoning deltas are stream-only like result deltas: the interrupted
			// stream is reported once at flush time, not per chunk as an invalid
			// durable result.
			name: "ReasoningDeltaIsNotDurable",
			parts: bufferedParts(
				asstPart(codersdk.ChatMessageToolCall("call-1", "advisor", json.RawMessage(`{}`))),
				toolPart(codersdk.ChatMessagePart{
					Type:           codersdk.ChatMessagePartTypeToolResult,
					ToolCallID:     "call-1",
					ToolName:       "advisor",
					ReasoningDelta: "weighing ",
				}),
				toolPart(codersdk.ChatMessagePart{
					Type:           codersdk.ChatMessagePartTypeToolResult,
					ToolCallID:     "call-1",
					ToolName:       "advisor",
					ReasoningDelta: "tradeoffs",
				}),
			),
			wantNotContains:    "weighing",
			wantExactWarnCount: 1,
			wantReason:         "streaming tool result delta is not durable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := testutil.NewFakeSink(t)
			got := partialMessages(t, bufferedPartsToPartialMessagesInput{
				parts:  tc.parts,
				logger: sink.Logger(),
			})
			require.Len(t, got, 2)
			if tc.wantNotContains != "" {
				require.NotContains(t, string(got[1].Content.RawMessage), tc.wantNotContains)
			}
			toolParts := parseMessageParts(t, got[1].Role, got[1].Content)
			require.Len(t, toolParts, 1)
			require.Equal(t, "call-1", toolParts[0].ToolCallID)
			require.True(t, toolParts[0].IsError)
			require.Empty(t, toolParts[0].ResultDelta)
			require.Empty(t, toolParts[0].ReasoningDelta)
			require.JSONEq(t, `{"error":"tool call was interrupted before it produced a result"}`, string(toolParts[0].Result))

			skipped := sink.Entries(func(e slog.SinkEntry) bool {
				return e.Level == slog.LevelWarn && e.Message == "skipping buffered chat message part"
			})
			if tc.wantExactWarnCount > 0 {
				require.Len(t, skipped, tc.wantExactWarnCount)
			} else {
				require.NotEmpty(t, skipped)
			}
			if tc.wantReason != "" {
				require.Equal(t, tc.wantReason, sinkFieldValue(t, skipped[0].Fields, "reason"))
			}
		})
	}
}

func TestBufferedPartsToPartialMessages_LogsMalformedSkippedParts(t *testing.T) {
	t.Parallel()

	sink := testutil.NewFakeSink(t)
	parts := bufferedParts(
		messagepartbuffer.Part{
			Role:        codersdk.ChatMessageRoleSystem,
			MessagePart: codersdk.ChatMessageText("bad role"),
		},
		asstPart(codersdk.ChatMessagePart{}),
		toolPart(codersdk.ChatMessagePart{
			Type:     codersdk.ChatMessagePartTypeToolResult,
			ToolName: "execute",
			Result:   json.RawMessage(`{"ok":true}`),
		}),
		asstPart(codersdk.ChatMessagePart{
			Type:       codersdk.ChatMessagePartTypeToolCall,
			ToolCallID: "bad-args",
			ToolName:   "execute",
			ArgsDelta:  `{"cmd":`,
		}),
	)
	got := partialMessages(t, bufferedPartsToPartialMessagesInput{
		parts:  parts,
		logger: sink.Logger(),
	})
	require.Empty(t, got)
	skipped := sink.Entries(func(e slog.SinkEntry) bool {
		return e.Level == slog.LevelWarn && e.Message == "skipping buffered chat message part"
	})
	require.GreaterOrEqual(t, len(skipped), 4)
}

func TestBufferedPartsToPartialMessages_SynthesizesMissingToolResults(t *testing.T) {
	t.Parallel()

	modelConfigID := uuid.New()
	createdAt := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	reasoningStartedAt := createdAt.Add(-2 * time.Second)
	parts := bufferedParts(
		asstPart(codersdk.ChatMessageText("partial ")),
		asstPart(withCreatedAt(codersdk.ChatMessageReasoning("partial thought"), reasoningStartedAt)),
		asstPart(codersdk.ChatMessageToolCall("call-1", "execute", json.RawMessage(`{}`))),
		asstPart(codersdk.ChatMessageToolCall("call-2", "read_file", json.RawMessage(`{}`))),
		toolPart(withCreatedAt(codersdk.ChatMessageToolResult("call-2", "read_file", json.RawMessage(`{"ok":true}`), false, false), createdAt)),
	)
	got := partialMessages(t, bufferedPartsToPartialMessagesInput{
		parts:         parts,
		modelConfigID: modelConfigID,
		interruptedAt: createdAt,
	})
	require.Len(t, got, 3)
	require.Equal(t, database.ChatMessageRoleAssistant, got[0].Role)
	assistantParts := parseMessageParts(t, got[0].Role, got[0].Content)
	require.Len(t, assistantParts, 4)
	require.Equal(t, codersdk.ChatMessagePartTypeReasoning, assistantParts[1].Type)
	require.Equal(t, "partial thought", assistantParts[1].Text)
	require.Equal(t, reasoningStartedAt, requireNotNilTime(t, assistantParts[1].CreatedAt))
	require.Equal(t, createdAt, requireNotNilTime(t, assistantParts[1].CompletedAt))
	require.Equal(t, codersdk.ChatMessagePartTypeToolCall, assistantParts[2].Type)
	require.Equal(t, codersdk.ChatMessagePartTypeToolCall, assistantParts[3].Type)

	require.Equal(t, database.ChatMessageRoleTool, got[1].Role)
	require.Equal(t, database.ChatMessageVisibilityBoth, got[1].Visibility)
	toolParts := parseMessageParts(t, got[1].Role, got[1].Content)
	require.Equal(t, "call-2", toolParts[0].ToolCallID)
	require.JSONEq(t, `{"ok":true}`, string(toolParts[0].Result))
	require.Equal(t, createdAt, requireNotNilTime(t, toolParts[0].CreatedAt))

	require.Equal(t, database.ChatMessageRoleTool, got[2].Role)
	syntheticParts := parseMessageParts(t, got[2].Role, got[2].Content)
	require.Len(t, syntheticParts, 1)
	require.Equal(t, "call-1", syntheticParts[0].ToolCallID)
	require.Equal(t, "execute", syntheticParts[0].ToolName)
	require.True(t, syntheticParts[0].IsError)
	require.JSONEq(t, `{"error":"tool call was interrupted before it produced a result"}`, string(syntheticParts[0].Result))
	require.Equal(t, createdAt, requireNotNilTime(t, syntheticParts[0].CreatedAt))
	require.Equal(t, uuid.NullUUID{UUID: modelConfigID, Valid: true}, got[2].ModelConfigID)
}

func TestPendingUserSegmentStart(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rows []database.ChatMessage
		want int
	}{
		{
			name: "TrailingUserRun",
			rows: []database.ChatMessage{userMsg(t, 1, "start"), asstMsg(t, 2, "answer"), userMsg(t, 3, "pending one"), userMsg(t, 4, "pending two")},
			want: 2,
		},
		{
			name: "NoTrailingUserMessages",
			rows: []database.ChatMessage{userMsg(t, 1, "start"), asstMsg(t, 2, "answer")},
			want: 2,
		},
		{
			name: "ToolRowStopsSegment",
			rows: []database.ChatMessage{
				userMsg(t, 1, "start"),
				dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("call", "tool", nil)),
				dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("call", "tool", json.RawMessage(`{}`), false, false)),
				userMsg(t, 4, "pending"),
			},
			want: 3,
		},
		{
			name: "CompressedTrailingRowStopsSegment",
			rows: []database.ChatMessage{userMsg(t, 1, "start"), asstMsg(t, 2, "answer"), dbMessage(t, 3, database.ChatMessageRoleUser, true, codersdk.ChatMessageText("compacted summary"))},
			want: 3,
		},
		{
			name: "NoAssistantBeforeSegment",
			rows: []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleSystem, false, codersdk.ChatMessageText("system")), userMsg(t, 2, "first message")},
			want: 2,
		},
		{
			// An assistant row that prompt conversion drops (no replayable
			// parts) must still terminate the segment so the older user
			// message before it is never treated as pending.
			name: "DroppedAssistantRowStillStopsSegment",
			rows: []database.ChatMessage{userMsg(t, 1, "older user message"), dbMessage(t, 2, database.ChatMessageRoleAssistant, false), userMsg(t, 3, "pending")},
			want: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, pendingUserSegmentStart(tc.rows))
		})
	}
}

// Converting the head and the user-only pending tail separately must
// produce the same generation prompt as converting all rows at once,
// while keeping the older user message in the head even when an
// intervening assistant row is dropped by conversion.
func TestPendingUserSegmentConversionEquivalence(t *testing.T) {
	t.Parallel()

	logger := slogtest.Make(t, nil)
	rows := []database.ChatMessage{
		dbMessage(t, 1, database.ChatMessageRoleSystem, false, codersdk.ChatMessageText("system")),
		userMsg(t, 2, "start"),
		dbMessage(t, 3, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("call-1", "tool", json.RawMessage(`{}`))),
		dbMessage(t, 4, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("call-1", "tool", json.RawMessage(`{}`), false, false)),
		userMsg(t, 5, "older user message"),
		dbMessage(t, 6, database.ChatMessageRoleAssistant, false),
		userMsg(t, 7, "pending one"),
		userMsg(t, 8, "pending two"),
	}

	start := pendingUserSegmentStart(rows)
	require.Equal(t, 6, start)

	full, err := chatprompt.ConvertMessagesWithFiles(context.Background(), rows, nil, logger, nil, uuid.NullUUID{})
	require.NoError(t, err)
	head, err := chatprompt.ConvertMessagesWithFiles(context.Background(), rows[:start], nil, logger, nil, uuid.NullUUID{})
	require.NoError(t, err)
	tail, err := chatprompt.ConvertMessagesWithFiles(context.Background(), rows[start:], nil, logger, nil, uuid.NullUUID{})
	require.NoError(t, err)

	require.Equal(t, full, append(append([]fantasy.Message{}, head...), tail...))

	// The dropped assistant row makes the older user message adjacent
	// to the pending run in the converted prompt; it must stay in the
	// head so the summarizer still sees it.
	require.Equal(t, fantasy.MessageRoleUser, head[len(head)-1].Role)
	require.Equal(t, "older user message", head[len(head)-1].Content[0].(fantasy.TextPart).Text)
	require.Len(t, tail, 2)
	for _, msg := range tail {
		require.Equal(t, fantasy.MessageRoleUser, msg.Role)
	}
}

func TestDecisionGeneratesAfterCompactionWithReplayedPendingUser(t *testing.T) {
	t.Parallel()

	replayed := userMsg(t, 5, "pending instruction")
	replayed.Visibility = database.ChatMessageVisibilityModel
	messages := append(append([]database.ChatMessage{userMsg(t, 1, "original prompt")}, summaryBoundaryTriplet(t, 2, "", "")...), replayed)

	for _, chat := range []database.Chat{
		{},
		{CompactionRequestedAt: sql.NullTime{Time: time.Now(), Valid: true}},
	} {
		decision, err := decideGenerationAction(generationDecisionInput{
			maxSteps:                   codersdk.DefaultChatMaxStepsPerTurn,
			chat:                       chat,
			messages:                   messages,
			compactionEnabled:          true,
			compactionNeeded:           false,
			compactionThresholdPercent: 70,
			compactionContextLimit:     100,
		})
		require.NoError(t, err)
		require.Equal(t, generationActionGenerateAssistant, decision.kind)
	}
}

func parseMessageParts(t *testing.T, role database.ChatMessageRole, raw pqtype.NullRawMessage) []codersdk.ChatMessagePart {
	t.Helper()
	parts, err := chatprompt.ParseContent(database.ChatMessage{
		Role:           role,
		Content:        raw,
		ContentVersion: chatprompt.CurrentContentVersion,
	})
	require.NoError(t, err)
	return parts
}

func dbMessage(t *testing.T, id int64, role database.ChatMessageRole, compressed bool, parts ...codersdk.ChatMessagePart) database.ChatMessage {
	t.Helper()
	raw, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	return database.ChatMessage{
		ID:             id,
		Role:           role,
		Content:        raw,
		ContentVersion: chatprompt.CurrentContentVersion,
		Visibility:     database.ChatMessageVisibilityBoth,
		Compressed:     compressed,
	}
}

func withUsage(msg database.ChatMessage, inputTokens int64, contextLimit int64) database.ChatMessage {
	return withUsageTokens(msg, fantasy.Usage{InputTokens: inputTokens, TotalTokens: inputTokens}, contextLimit)
}

func withUsageTokens(msg database.ChatMessage, usage fantasy.Usage, contextLimit int64) database.ChatMessage {
	msg.InputTokens = sql.NullInt64{Int64: usage.InputTokens, Valid: usage.InputTokens != 0}
	msg.OutputTokens = sql.NullInt64{Int64: usage.OutputTokens, Valid: usage.OutputTokens != 0}
	msg.TotalTokens = sql.NullInt64{Int64: usage.TotalTokens, Valid: usage.TotalTokens != 0}
	msg.ReasoningTokens = sql.NullInt64{Int64: usage.ReasoningTokens, Valid: usage.ReasoningTokens != 0}
	msg.CacheCreationTokens = sql.NullInt64{Int64: usage.CacheCreationTokens, Valid: usage.CacheCreationTokens != 0}
	msg.CacheReadTokens = sql.NullInt64{Int64: usage.CacheReadTokens, Valid: usage.CacheReadTokens != 0}
	msg.ContextLimit = sql.NullInt64{Int64: contextLimit, Valid: contextLimit != 0}
	return msg
}

func requireNotNilTime(t *testing.T, value *time.Time) time.Time {
	t.Helper()
	require.NotNil(t, value)
	return *value
}

func withCreatedAt(part codersdk.ChatMessagePart, createdAt time.Time) codersdk.ChatMessagePart {
	part.CreatedAt = &createdAt
	return part
}
