package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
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
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestBuildCommitStepMessages(t *testing.T) {
	t.Parallel()

	t.Run("AssistantTextAndReasoning", func(t *testing.T) {
		t.Parallel()
		modelID := uuid.New()
		started := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		completed := started.Add(2 * time.Second)
		got, err := buildCommitStepMessages(buildCommitStepMessagesInput{
			modelConfigID: modelID, contentVersion: chatprompt.CurrentContentVersion, logger: slog.Make(),
			reasoningProvenance: reasoningProvenance{ProviderIdentity: "provider-a", Model: "model-a", Credential: reasoningCredentialUser, Epoch: 2},
			step: stepData{
				Content:              []fantasy.Content{fantasy.ReasoningContent{Text: "thinking"}, fantasy.TextContent{Text: "hello"}},
				ReasoningStartedAt:   []time.Time{started},
				ReasoningCompletedAt: []time.Time{completed},
			},
		})
		require.NoError(t, err)
		require.Len(t, got.Messages, 1)
		msg := got.Messages[0]
		require.Equal(t, database.ChatMessageRoleAssistant, msg.Role)
		require.Equal(t, database.ChatMessageVisibilityBoth, msg.Visibility)
		require.Equal(t, uuid.NullUUID{UUID: modelID, Valid: true}, msg.ModelConfigID)
		parts := parseMessageParts(t, msg.Role, msg.Content)
		require.Len(t, parts, 2)
		require.Equal(t, codersdk.ChatMessagePartTypeReasoning, parts[0].Type)
		require.Equal(t, "thinking", parts[0].Text)
		require.Equal(t, started, requireNotNilTime(t, parts[0].CreatedAt))
		require.Equal(t, completed, requireNotNilTime(t, parts[0].CompletedAt))
		require.Equal(t, "provider-a", parts[0].ProviderIdentity)
		require.Equal(t, "model-a", parts[0].ProviderModel)
		require.Equal(t, reasoningCredentialUser, parts[0].ProviderCredential)
		require.Equal(t, 2, parts[0].ReasoningEpoch)
		require.Equal(t, codersdk.ChatMessagePartTypeText, parts[1].Type)
		require.Equal(t, "hello", parts[1].Text)
		require.Empty(t, parts[1].ProviderIdentity)
		require.Zero(t, parts[1].ReasoningEpoch)
	})

	t.Run("LocalToolResultsAndRuntime", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			runtime     time.Duration
			wantRuntime sql.NullInt64
		}{
			{name: "WithRuntime", runtime: 1500 * time.Millisecond, wantRuntime: sql.NullInt64{Int64: 1500, Valid: true}},
			{name: "ZeroRuntimeLeavesNull", runtime: 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got, err := buildCommitStepMessages(buildCommitStepMessagesInput{
					modelConfigID: uuid.New(), contentVersion: chatprompt.CurrentContentVersion, logger: slog.Make(),
					step: stepData{
						Content: []fantasy.Content{
							fantasy.ToolCallContent{ToolCallID: "call-1", ToolName: "execute", Input: `{"cmd":"pwd"}`},
							fantasy.ToolResultContent{ToolCallID: "call-1", ToolName: "execute", Result: fantasy.ToolResultOutputContentText{Text: `{"stdout":"/tmp"}`}},
						},
						Runtime: tc.runtime,
					},
				})
				require.NoError(t, err)
				require.Len(t, got.Messages, 2)
				require.Equal(t, tc.wantRuntime, got.Messages[0].RuntimeMs)
				require.False(t, got.Messages[1].RuntimeMs.Valid)
				ap := parseMessageParts(t, got.Messages[0].Role, got.Messages[0].Content)
				require.Equal(t, "call-1", ap[0].ToolCallID)
				tp := parseMessageParts(t, got.Messages[1].Role, got.Messages[1].Content)
				require.JSONEq(t, `{"stdout":"/tmp"}`, string(tp[0].Result))
			})
		}
	})

	t.Run("BatchRuntimeAndAttachmentUsageRow", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name         string
			content      []fantasy.Content
			batchRuntime time.Duration
			billedCalls  int
			wantRoles    []database.ChatMessageRole
		}{
			{
				name: "DedicatedUsageRow",
				content: []fantasy.Content{
					fantasy.ToolResultContent{ToolCallID: "c1", ToolName: "read_file", Result: fantasy.ToolResultOutputContentText{Text: `{"data":"fast"}`}},
					fantasy.ToolResultContent{ToolCallID: "c2", ToolName: "execute", Result: fantasy.ToolResultOutputContentText{Text: `{"stdout":"/tmp"}`}},
				},
				batchRuntime: 10 * time.Second, billedCalls: 2,
				wantRoles: []database.ChatMessageRole{database.ChatMessageRoleTool, database.ChatMessageRoleTool, database.ChatMessageRoleTool},
			},
			{
				name: "AttachmentAssistantRowStaysNull",
				content: []fantasy.Content{
					fantasy.ToolResultContent{
						ToolCallID: "c1", ToolName: "attach_file", Result: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`},
						ClientMetadata: `{"attachments":[{"file_id":"` + uuid.NewString() + `","media_type":"image/png","name":"shot.png"}]}`,
					},
				},
				batchRuntime: 3 * time.Second, billedCalls: 1,
				wantRoles: []database.ChatMessageRole{database.ChatMessageRoleAssistant, database.ChatMessageRoleTool, database.ChatMessageRoleTool},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got, err := buildCommitStepMessages(buildCommitStepMessagesInput{
					modelConfigID: uuid.New(), contentVersion: chatprompt.CurrentContentVersion, logger: slog.Make(),
					step: stepData{Content: tc.content, BatchRuntime: tc.batchRuntime, BatchBilledCalls: tc.billedCalls},
				})
				require.NoError(t, err)
				require.Len(t, got.Messages, len(tc.wantRoles))
				for i, role := range tc.wantRoles {
					require.Equal(t, role, got.Messages[i].Role)
					if i < len(tc.wantRoles)-1 {
						require.False(t, got.Messages[i].RuntimeMs.Valid)
					}
				}
				stamp := got.Messages[len(got.Messages)-1]
				require.Equal(t, database.ChatMessageVisibilityModel, stamp.Visibility)
				require.Equal(t, sql.NullInt64{Int64: tc.batchRuntime.Milliseconds(), Valid: true}, stamp.RuntimeMs)
				sp := parseMessageParts(t, stamp.Role, stamp.Content)
				require.Equal(t, toolBatchUsagePartType, sp[0].Type)
				require.JSONEq(t, fmt.Sprintf(`{"billed_ms":%d,"billed_calls":%d}`, tc.batchRuntime.Milliseconds(), tc.billedCalls), string(sp[0].Result))
			})
		}
	})

	t.Run("ProviderExecutedAndUsageAndMCP", func(t *testing.T) {
		t.Parallel()
		got, err := buildCommitStepMessages(buildCommitStepMessagesInput{
			modelConfigID: uuid.New(), contentVersion: chatprompt.CurrentContentVersion, logger: slog.Make(),
			step: stepData{
				Content: []fantasy.Content{
					fantasy.ToolCallContent{ToolCallID: "web-1", ToolName: "web_search", ProviderExecuted: true},
					fantasy.ToolResultContent{ToolCallID: "web-1", ToolName: "web_search", ProviderExecuted: true, Result: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}},
				},
				Usage:              fantasy.Usage{InputTokens: 100, OutputTokens: 20, TotalTokens: 120, ReasoningTokens: 3, CacheCreationTokens: 4, CacheReadTokens: 5},
				ContextLimit:       sql.NullInt64{Int64: 4096, Valid: true},
				Runtime:            1500 * time.Millisecond,
				ProviderResponseID: "msg_usage",
			},
		})
		require.NoError(t, err)
		require.Len(t, got.Messages, 1)
		m := got.Messages[0]
		require.Equal(t, sql.NullInt64{Int64: 100, Valid: true}, m.InputTokens)
		require.Equal(t, sql.NullInt64{Int64: 20, Valid: true}, m.OutputTokens)
		require.Equal(t, sql.NullInt64{Int64: 120, Valid: true}, m.TotalTokens)
		require.Equal(t, sql.NullInt64{Int64: 3, Valid: true}, m.ReasoningTokens)
		require.Equal(t, sql.NullInt64{Int64: 4, Valid: true}, m.CacheCreationTokens)
		require.Equal(t, sql.NullInt64{Int64: 5, Valid: true}, m.CacheReadTokens)
		require.Equal(t, sql.NullInt64{Int64: 4096, Valid: true}, m.ContextLimit)
		require.Equal(t, sql.NullInt64{Int64: 1500, Valid: true}, m.RuntimeMs)
		require.Equal(t, sql.NullString{String: "msg_usage", Valid: true}, m.ProviderResponseID)
		parts := parseMessageParts(t, m.Role, m.Content)
		require.True(t, parts[0].ProviderExecuted && parts[1].ProviderExecuted)

		callAt := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
		resultAt := callAt.Add(3 * time.Second)
		cfgID := uuid.New()
		got, err = buildCommitStepMessages(buildCommitStepMessagesInput{
			modelConfigID: uuid.New(), contentVersion: chatprompt.CurrentContentVersion, logger: slog.Make(),
			toolNameToConfigID: map[string]uuid.UUID{"mcp_tool": cfgID},
			step: stepData{
				Content: []fantasy.Content{
					fantasy.ToolCallContent{ToolCallID: "c1", ToolName: "mcp_tool", Input: `{}`},
					fantasy.ToolResultContent{ToolCallID: "c1", ToolName: "mcp_tool", Result: fantasy.ToolResultOutputContentText{Text: `{"ok":true}`}},
				},
				ToolCallCreatedAt:   map[string]time.Time{"c1": callAt},
				ToolResultCreatedAt: map[string]time.Time{"c1": resultAt},
			},
		})
		require.NoError(t, err)
		cp := parseMessageParts(t, got.Messages[0].Role, got.Messages[0].Content)[0]
		rp := parseMessageParts(t, got.Messages[1].Role, got.Messages[1].Content)[0]
		require.Equal(t, uuid.NullUUID{UUID: cfgID, Valid: true}, cp.MCPServerConfigID)
		require.Equal(t, callAt, requireNotNilTime(t, cp.CreatedAt))
		require.Equal(t, uuid.NullUUID{UUID: cfgID, Valid: true}, rp.MCPServerConfigID)
		require.Equal(t, resultAt, requireNotNilTime(t, rp.CreatedAt))
	})

	t.Run("HookRewrittenAttribution", func(t *testing.T) {
		t.Parallel()
		got, err := buildCommitStepMessages(buildCommitStepMessagesInput{
			modelConfigID: uuid.New(), contentVersion: chatprompt.CurrentContentVersion, logger: slog.Make(),
			step: stepData{Content: []fantasy.Content{
				fantasy.ToolCallContent{ToolCallID: "shared", ToolName: "web_search", Input: `{"query":"coder"}`, ProviderExecuted: true},
				fantasy.ToolCallContent{ToolCallID: "shared", ToolName: "execute", Input: `{"command":"echo admitted"}`},
				fantasy.ToolCallContent{ToolCallID: "untouched", ToolName: "execute", Input: `{"command":"echo original"}`},
			}},
			hookRewrittenToolCalls: map[string]json.RawMessage{"shared": {}},
		})
		require.NoError(t, err)
		parts := parseMessageParts(t, got.Messages[0].Role, got.Messages[0].Content)
		require.Len(t, parts, 3)
		require.True(t, parts[0].ProviderExecuted && !parts[0].HookRewritten)
		require.True(t, !parts[1].ProviderExecuted && parts[1].HookRewritten)
		require.False(t, parts[2].HookRewritten)
	})
}

func TestBuildCompactionAndClearMessages(t *testing.T) {
	t.Parallel()

	t.Run("CompactionSourcesRuntimeAndPendingReplay", func(t *testing.T) {
		t.Parallel()
		modelID := uuid.New()
		got, err := buildCompactionMessages(buildCompactionMessagesInput{
			modelConfigID: modelID, contentVersion: chatprompt.CurrentContentVersion, toolCallID: "summary-1", toolName: "chat_summarized",
			compaction: chatloop.CompactionResult{
				SystemSummary: "system summary", SummaryReport: "user report", ThresholdPercent: 70, UsagePercent: 81.5,
				ContextTokens: 815, ChatContextLimit: 1000, TriggerContextLimit: 500, Runtime: 1500 * time.Millisecond,
				EstimatedContextTokens: 5, ProviderResponseID: "resp_summary",
			},
			pendingUserMessages: []database.ChatMessage{
				dbMessage(t, 10, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("pending one")),
				dbMessage(t, 11, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("pending two")),
			},
		})
		require.NoError(t, err)
		require.Len(t, got.Messages, 5)
		require.Equal(t, database.ChatMessageVisibilityModel, got.Messages[0].Visibility)
		require.True(t, got.Messages[0].Compressed && !got.Messages[0].RuntimeMs.Valid)
		require.Equal(t, sql.NullInt64{Int64: 1500, Valid: true}, got.Messages[1].RuntimeMs)
		require.Equal(t, sql.NullString{String: "resp_summary", Valid: true}, got.Messages[1].ProviderResponseID)
		require.JSONEq(t, `{"source":"automatic","threshold_percent":70}`, string(parseMessageParts(t, got.Messages[1].Role, got.Messages[1].Content)[0].Args))
		require.JSONEq(t, `{"summary":"user report","source":"automatic","threshold_percent":70,"usage_percent":81.5,"context_tokens":815,"context_limit_tokens":1000,"estimated_context_tokens":5,"trigger_context_limit_tokens":500}`, string(parseMessageParts(t, got.Messages[2].Role, got.Messages[2].Content)[0].Result))

		boundary := database.ChatMessage{Role: got.Messages[2].Role, Content: got.Messages[2].Content, ContentVersion: got.Messages[2].ContentVersion, Compressed: true}
		require.False(t, summaryRecordedUnderOtherTrigger(boundary, 70, 500))
		require.True(t, summaryRecordedUnderOtherTrigger(boundary, 40, 500))
		require.True(t, summaryRecordedUnderOtherTrigger(boundary, 70, 1000))

		for i, want := range []string{"pending one", "pending two"} {
			r := got.Messages[3+i]
			require.Equal(t, database.ChatMessageRoleUser, r.Role)
			require.Equal(t, database.ChatMessageVisibilityModel, r.Visibility)
			require.False(t, r.Compressed)
			require.Equal(t, want, parseMessageParts(t, r.Role, r.Content)[0].Text)
		}

		manual, err := buildCompactionMessages(buildCompactionMessagesInput{
			modelConfigID: modelID, contentVersion: chatprompt.CurrentContentVersion, toolCallID: "s2", toolName: "chat_summarized",
			compaction: chatloop.CompactionResult{
				SystemSummary: "s", SummaryReport: "r", Source: chatloop.CompactionSourceManual,
				ThresholdPercent: 70, UsagePercent: 10, EstimatedContextTokens: 5, ContextTokens: 100, ChatContextLimit: 1000, TriggerContextLimit: 500,
			},
		})
		require.NoError(t, err)
		for _, m := range manual.Messages {
			require.False(t, m.RuntimeMs.Valid)
		}
		require.JSONEq(t, `{"source":"manual","threshold_percent":70}`, string(parseMessageParts(t, manual.Messages[1].Role, manual.Messages[1].Content)[0].Args))
	})

	t.Run("ClearMessagesAndBoundaries", func(t *testing.T) {
		t.Parallel()
		modelID := uuid.New()
		built, err := buildClearMessages(buildClearMessagesInput{modelConfigID: modelID, toolCallID: "chat_cleared_test"})
		require.NoError(t, err)
		require.Len(t, built, 3)
		for _, msg := range built {
			require.True(t, msg.Compressed)
			require.Equal(t, modelID, msg.ModelConfigID.UUID)
		}
		require.Equal(t, "Previous conversation context was cleared by the user.", parseMessageParts(t, built[0].Role, built[0].Content)[0].Text)
		require.Equal(t, "chat_cleared", parseMessageParts(t, built[1].Role, built[1].Content)[0].ToolName)
		require.JSONEq(t, `{"source":"manual"}`, string(parseMessageParts(t, built[2].Role, built[2].Content)[0].Result))

		msgs := append(summaryTriplet(t, 1, nil, json.RawMessage(`{}`)),
			dbMessage(t, 4, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("q")),
			dbMessage(t, 5, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("a")),
		)
		require.Equal(t, 2, latestContextBoundaryIndex(msgs))
		msgs = append(msgs, clearBoundaryTriplet(t, 6)...)
		require.Equal(t, 7, latestContextBoundaryIndex(msgs))
		require.False(t, isContextBoundaryMessage(dbMessage(t, 9, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("c2", "chat_cleared", nil))))

		sys := dbMessage(t, 1, database.ChatMessageRoleSystem, false, codersdk.ChatMessageText("sys"))
		userVis := dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("note"))
		userVis.Visibility = database.ChatMessageVisibilityUser
		conv := dbMessage(t, 3, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("q"))
		require.False(t, hasClearableMessageAfter([]database.ChatMessage{sys, userVis}, -1))
		require.True(t, hasClearableMessageAfter([]database.ChatMessage{sys, userVis, conv}, -1))
		require.False(t, hasClearableMessageAfter([]database.ChatMessage{conv}, 0))
	})
}

func TestCompactionAndTurnDecisions(t *testing.T) {
	t.Parallel()

	t.Run("CurrentTurnStepCount", func(t *testing.T) {
		t.Parallel()
		hookCtx := dbMessage(t, 4, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hook"))
		hookCtx.Visibility = database.ChatMessageVisibilityModel
		for _, tc := range []struct {
			name string
			msgs []database.ChatMessage
		}{
			{"ExcludesCompressed", append([]database.ChatMessage{
				dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("start")),
				dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("first")),
			}, append(summaryTriplet(t, 3, nil, json.RawMessage(`{}`)),
				dbMessage(t, 6, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("second")),
			)...)},
			{"AfterLatestUser", []database.ChatMessage{
				dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("old")),
				dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("old")),
				dbMessage(t, 3, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("new")),
				dbMessage(t, 4, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("1")),
				dbMessage(t, 5, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("c", "t", json.RawMessage(`{}`), false, false)),
				dbMessage(t, 6, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("2")),
			}},
			{"IgnoresHookModelContext", []database.ChatMessage{
				dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("prompt")),
				dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("1")),
				dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("c", "t", json.RawMessage(`{}`), false, false)),
				hookCtx,
				dbMessage(t, 5, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("2")),
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				require.Equal(t, 2, currentTurnStepCount(tc.msgs))
			})
		}
	})

	t.Run("MaxSteps", func(t *testing.T) {
		t.Parallel()
		historyWithSteps := func(steps int) []database.ChatMessage {
			msgs := []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("prompt"))}
			for i := range steps {
				id := fmt.Sprintf("call-%d", i)
				n := int64(len(msgs) + 1)
				msgs = append(msgs,
					dbMessage(t, n, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall(id, "tool", json.RawMessage(`{}`))),
					dbMessage(t, n+1, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult(id, "tool", json.RawMessage(`{}`), false, false)),
				)
			}
			return msgs
		}
		for _, maxSteps := range []int{1, 3, codersdk.DefaultChatMaxStepsPerTurn} {
			below, err := decideGenerationAction(generationDecisionInput{messages: historyWithSteps(maxSteps - 1), maxSteps: maxSteps})
			require.NoError(t, err)
			require.Equal(t, generationActionGenerateAssistant, below.kind)
			atLimit, err := decideGenerationAction(generationDecisionInput{messages: historyWithSteps(maxSteps), maxSteps: maxSteps})
			require.NoError(t, err)
			require.Equal(t, generationActionFinishTurn, atLimit.kind)
			require.Equal(t, generationFinishReasonMaxSteps, atLimit.finishReason)
		}
		for _, bad := range []int{0, -1} {
			_, err := decideGenerationAction(generationDecisionInput{messages: historyWithSteps(1), maxSteps: bad})
			require.Error(t, err)
			require.True(t, isTerminalGeneration(err))
		}
	})

	t.Run("ForcedCompactionAndPostCompaction", func(t *testing.T) {
		t.Parallel()
		reqChat := database.Chat{CompactionRequestedAt: sql.NullTime{Time: time.Now(), Valid: true}}
		qa := []database.ChatMessage{
			dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("q")),
			dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("a")),
		}
		d, err := decideGenerationAction(generationDecisionInput{maxSteps: codersdk.DefaultChatMaxStepsPerTurn, chat: reqChat, messages: qa})
		require.NoError(t, err)
		require.Equal(t, generationActionCompact, d.kind)
		require.True(t, d.forced)

		d, err = decideGenerationAction(generationDecisionInput{maxSteps: codersdk.DefaultChatMaxStepsPerTurn, messages: qa})
		require.NoError(t, err)
		require.Equal(t, generationActionFinishTurn, d.kind)

		d, err = decideGenerationAction(generationDecisionInput{
			maxSteps: codersdk.DefaultChatMaxStepsPerTurn, chat: reqChat,
			messages: []database.ChatMessage{qa[0], dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("r1", "read_file", json.RawMessage(`{}`)))},
		})
		require.NoError(t, err)
		require.Equal(t, generationActionExecuteLocalTools, d.kind)
		require.False(t, d.forced)

		tri := summaryTriplet(t, 1, nil, json.RawMessage(`{}`))
		reqOnly, err := decideGenerationAction(generationDecisionInput{maxSteps: codersdk.DefaultChatMaxStepsPerTurn, chat: reqChat, messages: tri})
		require.NoError(t, err)
		unreq, err := decideGenerationAction(generationDecisionInput{maxSteps: codersdk.DefaultChatMaxStepsPerTurn, messages: tri})
		require.NoError(t, err)
		require.Equal(t, unreq.kind, reqOnly.kind)
		require.False(t, reqOnly.forced)

		withFollow := append(append([]database.ChatMessage{}, tri...),
			dbMessage(t, 4, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("f")),
			dbMessage(t, 5, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("fa")),
		)
		d, err = decideGenerationAction(generationDecisionInput{maxSteps: codersdk.DefaultChatMaxStepsPerTurn, chat: reqChat, messages: withFollow})
		require.NoError(t, err)
		require.Equal(t, generationActionCompact, d.kind)
		require.True(t, d.forced)

		d, err = decideGenerationAction(generationDecisionInput{maxSteps: codersdk.DefaultChatMaxStepsPerTurn, chat: reqChat, messages: append(append([]database.ChatMessage{}, qa...), clearBoundaryTriplet(t, 3)...)})
		require.NoError(t, err)
		require.NotEqual(t, generationActionCompact, d.kind)

		// Compacts again after post-compaction turn.
		postComp := append([]database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("init"))},
			append(summaryTriplet(t, 2, nil, json.RawMessage(`{}`)),
				dbMessage(t, 5, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("cont")),
				dbMessage(t, 6, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("next")),
			)...)
		d, err = decideGenerationAction(generationDecisionInput{maxSteps: codersdk.DefaultChatMaxStepsPerTurn, messages: postComp, compactionEnabled: true, compactionNeeded: true, compactionThresholdPercent: 70, compactionContextLimit: 100})
		require.NoError(t, err)
		require.Equal(t, generationActionCompact, d.kind)

		// Generates after compaction with replayed pending user.
		replayed := dbMessage(t, 5, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("pending"))
		replayed.Visibility = database.ChatMessageVisibilityModel
		withReplay := append([]database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("orig"))}, append(summaryTriplet(t, 2, nil, json.RawMessage(`{}`)), replayed)...)
		for _, ch := range []database.Chat{{}, reqChat} {
			d, err = decideGenerationAction(generationDecisionInput{maxSteps: codersdk.DefaultChatMaxStepsPerTurn, chat: ch, messages: withReplay, compactionEnabled: true, compactionThresholdPercent: 70, compactionContextLimit: 100})
			require.NoError(t, err)
			require.Equal(t, generationActionGenerateAssistant, d.kind)
		}
	})

	t.Run("CompactionStatusFromHistory", func(t *testing.T) {
		t.Parallel()
		readTool := func(id int64) database.ChatMessage {
			return dbMessage(t, id, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("r1", "read_file", json.RawMessage(`{}`)))
		}
		for _, tc := range []struct {
			name      string
			msgs      []database.ChatMessage
			threshold int32
			limit     int64
			want      compactionStatus
		}{
			{"NeededWithoutBoundary", []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("s")), readTool(2)}, 70, 100, compactionStatusNeeded},
			{"AfterCompaction", summaryTriplet(t, 1, nil, json.RawMessage(`{}`)), 70, 100, compactionStatusAfterCompaction},
			{"NeededAfterUnderLimit", append(summaryTriplet(t, 1, nil, json.RawMessage(`{}`)), withUsage(dbMessage(t, 4, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("c")), 20, 100), dbMessage(t, 5, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("n"))), 70, 100, compactionStatusNeeded},
			{"StillOverLimit", append(summaryTriplet(t, 1, nil, json.RawMessage(`{}`)), withUsage(readTool(4), 80, 100)), 70, 100, compactionStatusStillOverLimit},
			{"ZeroThresholdCompactsAgain", append(summaryTriplet(t, 1, nil, json.RawMessage(`{}`)), withUsage(readTool(4), 80, 100)), 0, 100, compactionStatusNeeded},
			{"IncludesPromptCacheTokens", append(summaryTriplet(t, 1, nil, json.RawMessage(`{}`)), withUsageTokens(readTool(4), fantasy.Usage{CacheReadTokens: 80}, 100)), 70, 100, compactionStatusStillOverLimit},
			{"ConfiguredLimitOver", append(summaryTriplet(t, 1, nil, json.RawMessage(`{}`)), withUsage(readTool(4), 80, 200)), 70, 100, compactionStatusStillOverLimit},
			{"ConfiguredLimitUnder", append(summaryTriplet(t, 1, nil, json.RawMessage(`{}`)), withUsage(readTool(4), 80, 200)), 70, 200, compactionStatusNeeded},
			{"ExactThresholdBoundary", append(summaryTriplet(t, 1, nil, json.RawMessage(`{}`)), withUsage(readTool(4), 70, 100)), 70, 100, compactionStatusStillOverLimit},
			{"SameTrigger", append(summaryTriplet(t, 1, json.RawMessage(`{"threshold_percent":70}`), json.RawMessage(`{"threshold_percent":70,"context_limit_tokens":1000,"trigger_context_limit_tokens":100}`)), withUsage(readTool(4), 80, 100)), 70, 100, compactionStatusStillOverLimit},
			{"DifferentThreshold", append(summaryTriplet(t, 1, json.RawMessage(`{"threshold_percent":70}`), json.RawMessage(`{"threshold_percent":70,"context_limit_tokens":1000,"trigger_context_limit_tokens":100}`)), withUsage(readTool(4), 80, 100)), 40, 100, compactionStatusNeeded},
			{"DifferentTriggerLimit", append(summaryTriplet(t, 1, json.RawMessage(`{"threshold_percent":70}`), json.RawMessage(`{"threshold_percent":70,"context_limit_tokens":1000,"trigger_context_limit_tokens":100}`)), withUsage(readTool(4), 80, 100)), 70, 90, compactionStatusNeeded},
			{"NoTriggerLimitMatchesContextLimit", append(summaryTriplet(t, 1, json.RawMessage(`{"threshold_percent":70}`), json.RawMessage(`{"threshold_percent":70,"context_limit_tokens":1000}`)), withUsage(readTool(4), 800, 1000)), 70, 1000, compactionStatusStillOverLimit},
			{"NoTriggerLimitDiffersContextLimit", append(summaryTriplet(t, 1, json.RawMessage(`{"threshold_percent":70}`), json.RawMessage(`{"threshold_percent":70,"context_limit_tokens":1000}`)), withUsage(readTool(4), 800, 1000)), 70, 500, compactionStatusNeeded},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				require.Equal(t, tc.want, compactionStatusFromHistory(tc.msgs, compactionRequirementNeeded, tc.threshold, tc.limit))
			})
		}
	})

	t.Run("StopAfterToolAdvisorCompletionAndAnsweredCalls", func(t *testing.T) {
		t.Parallel()
		hookCtx := dbMessage(t, 4, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hook"))
		hookCtx.Visibility = database.ChatMessageVisibilityModel
		stopSet := map[string]struct{}{"propose_plan": {}}
		msgs := []database.ChatMessage{
			dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("plan")),
			dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("p1", "propose_plan", json.RawMessage(`{}`))),
			dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("p1", "propose_plan", json.RawMessage(`{"ok":true}`), false, false)),
		}
		got, err := historyHasStopAfterToolResult(msgs, stopSet)
		require.NoError(t, err)
		require.True(t, got)
		got, err = historyHasStopAfterToolResult(append(append([]database.ChatMessage{}, msgs...), hookCtx), stopSet)
		require.NoError(t, err)
		require.True(t, got)
		msgs[2] = dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("p1", "propose_plan", json.RawMessage(`{"error":"no"}`), true, false))
		got, err = historyHasStopAfterToolResult(msgs, stopSet)
		require.NoError(t, err)
		require.False(t, got)

		// Advisor uses: truncated advice counts, interrupted does not.
		advice, err := json.Marshal(chatadvisor.AdvisorResult{Type: chatadvisor.ResultTypeAdvice, Advice: strings.Repeat("long advice ", 1000)})
		require.NoError(t, err)
		truncAdvice, truncated := chatloop.TruncateToolResultText(string(advice), 1024)
		require.True(t, truncated)
		uses, err := currentTurnAdvisorUses(context.Background(), slogtest.Make(t, nil), []database.ChatMessage{
			dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("plan")),
			dbMessage(t, 2, database.ChatMessageRoleTool, false, chatprompt.PartFromContent(fantasy.ToolResultContent{ToolCallID: "a1", ToolName: chatadvisor.ToolName, Result: fantasy.ToolResultOutputContentText{Text: truncAdvice}})),
			dbMessage(t, 3, database.ChatMessageRoleTool, false, chatprompt.PartFromContent(fantasy.ToolResultContent{ToolCallID: "a2", ToolName: chatadvisor.ToolName, Result: fantasy.ToolResultOutputContentError{Error: xerrors.New(interruptedToolResultErrorMessage)}})),
		})
		require.NoError(t, err)
		require.Equal(t, 1, uses)

		// Current history completion.
		for _, tc := range []struct {
			msgs []database.ChatMessage
			want bool
		}{
			{[]database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hi")), dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("done"))}, true},
			{[]database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hi")), dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("c1", "execute", json.RawMessage(`{}`)))}, false},
			{[]database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hi")), dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("c1", "execute", json.RawMessage(`{}`))), dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("c1", "execute", json.RawMessage(`{"ok":true}`), false, false))}, false},
		} {
			c, err := currentHistoryComplete(tc.msgs)
			require.NoError(t, err)
			require.Equal(t, tc.want, c)
		}

		// Pre-answered tool calls remain observed while dynamic stays excluded.
		d, err := decideGenerationAction(generationDecisionInput{
			maxSteps: codersdk.DefaultChatMaxStepsPerTurn,
			messages: []database.ChatMessage{
				dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("fill")),
				dbMessage(t, 2, database.ChatMessageRoleAssistant, false,
					codersdk.ChatMessageToolCall("call-denied", "computer", json.RawMessage(`{"action":"left_click"}`)),
					codersdk.ChatMessageToolCall("call-client", "client_tool", json.RawMessage(`{}`)),
					codersdk.ChatMessageToolCall("call-allowed", "computer", json.RawMessage(`{"action":"type","text":"hi"}`)),
				),
				dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("call-denied", "computer", json.RawMessage(`{"error":"denied"}`), true, false)),
			},
			dynamicToolNames: map[string]bool{"client_tool": true},
		})
		require.NoError(t, err)
		require.Equal(t, generationActionExecuteLocalTools, d.kind)
		ids := func(calls []fantasy.ToolCallContent) []string {
			out := make([]string, len(calls))
			for i, c := range calls {
				out[i] = c.ToolCallID
			}
			return out
		}
		require.Equal(t, []string{"call-allowed"}, ids(d.localToolCalls))
		require.Equal(t, []string{"call-denied", "call-allowed"}, ids(d.observedToolCalls))
	})

	t.Run("PendingUserSegment", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			rows []database.ChatMessage
			want int
		}{
			{"TrailingUserRun", []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("s")), dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("a")), dbMessage(t, 3, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("p1")), dbMessage(t, 4, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("p2"))}, 2},
			{"NoTrailing", []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("s")), dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("a"))}, 2},
			{"ToolRowStops", []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("s")), dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("c", "t", nil)), dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("c", "t", json.RawMessage(`{}`), false, false)), dbMessage(t, 4, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("p"))}, 3},
			{"CompressedStops", []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("s")), dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("a")), dbMessage(t, 3, database.ChatMessageRoleUser, true, codersdk.ChatMessageText("sum"))}, 3},
			{"NoAssistantBefore", []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleSystem, false, codersdk.ChatMessageText("sys")), dbMessage(t, 2, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("first"))}, 2},
			{"DroppedAssistantStops", []database.ChatMessage{dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("old")), dbMessage(t, 2, database.ChatMessageRoleAssistant, false), dbMessage(t, 3, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("p"))}, 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				require.Equal(t, tc.want, pendingUserSegmentStart(tc.rows))
			})
		}

		// Conversion equivalence across head + pending user tail.
		logger := slogtest.Make(t, nil)
		rows := []database.ChatMessage{
			dbMessage(t, 1, database.ChatMessageRoleSystem, false, codersdk.ChatMessageText("system")),
			dbMessage(t, 2, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("start")),
			dbMessage(t, 3, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageToolCall("c1", "tool", json.RawMessage(`{}`))),
			dbMessage(t, 4, database.ChatMessageRoleTool, false, codersdk.ChatMessageToolResult("c1", "tool", json.RawMessage(`{}`), false, false)),
			dbMessage(t, 5, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("older user message")),
			dbMessage(t, 6, database.ChatMessageRoleAssistant, false),
			dbMessage(t, 7, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("pending one")),
			dbMessage(t, 8, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("pending two")),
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
		require.Equal(t, "older user message", head[len(head)-1].Content[0].(fantasy.TextPart).Text)
		require.Len(t, tail, 2)
	})
}

func TestBufferedPartsToPartialMessages(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	run := func(t *testing.T, parts []messagepartbuffer.Part, runtime time.Duration, logger slog.Logger) []chatstate.Message {
		t.Helper()
		got, err := bufferedPartsToPartialMessages(bufferedPartsToPartialMessagesInput{
			parts: parts, modelConfigID: uuid.New(), contentVersion: chatprompt.CurrentContentVersion,
			logger: logger, interruptedAt: now, attemptRuntime: runtime,
		})
		require.NoError(t, err)
		return got
	}

	t.Run("ToolCallDeltasWithAndWithoutFinal", func(t *testing.T) {
		t.Parallel()
		// Deltas followed by final tool call.
		got := run(t, []messagepartbuffer.Part{
			{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("partial ")},
			{Seq: 2, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "c1", ToolName: "execute", ArgsDelta: `{"cmd":`}},
			{Seq: 3, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "c1", ToolName: "execute", ArgsDelta: `"ignored"}`}},
			{Seq: 4, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageToolCall("c1", "execute", json.RawMessage(`{"cmd":"pwd"}`))},
		}, 1500*time.Millisecond, slog.Make())
		require.Len(t, got, 2)
		require.Equal(t, sql.NullInt64{Int64: 1500, Valid: true}, got[0].RuntimeMs)
		require.False(t, got[1].RuntimeMs.Valid)
		ap := parseMessageParts(t, got[0].Role, got[0].Content)
		require.JSONEq(t, `{"cmd":"pwd"}`, string(ap[1].Args))
		require.Empty(t, ap[1].ArgsDelta)
		require.Equal(t, "c1", parseMessageParts(t, got[1].Role, got[1].Content)[0].ToolCallID)

		// Deltas without final tool call.
		got = run(t, []messagepartbuffer.Part{
			{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "c1", ToolName: "execute", ArgsDelta: `{"cmd":`}},
			{Seq: 2, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "c1", ToolName: "execute", ArgsDelta: `"pwd"}`}},
		}, 0, slog.Make())
		require.Len(t, got, 2)
		require.JSONEq(t, `{"cmd":"pwd"}`, string(parseMessageParts(t, got[0].Role, got[0].Content)[0].Args))

		// Drops runtime without assistant generation content.
		require.Empty(t, run(t, nil, 1500*time.Millisecond, slog.Make()))
		fileOnly := run(t, []messagepartbuffer.Part{{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageFile(uuid.New(), "image/png", "shot.png")}}, 1500*time.Millisecond, slog.Make())
		require.Len(t, fileOnly, 1)
		require.False(t, fileOnly[0].RuntimeMs.Valid)
	})

	t.Run("CoalescingAndSplitting", func(t *testing.T) {
		t.Parallel()
		// Coalesce streamed text/reasoning deltas.
		got := run(t, []messagepartbuffer.Part{
			{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageReasoning("think")},
			{Seq: 2, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageReasoning("ing")},
			{Seq: 3, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("Hel")},
			{Seq: 4, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("lo,")},
			{Seq: 5, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText(" ")},
			{Seq: 6, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("world")},
			{Seq: 7, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("\n\n")},
			{Seq: 8, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageToolCall("c1", "execute", json.RawMessage(`{"cmd":"pwd"}`))},
			{Seq: 9, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("after")},
			{Seq: 10, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText(" the call")},
		}, 0, slog.Make())
		var summary []string
		for _, p := range parseMessageParts(t, got[0].Role, got[0].Content) {
			summary = append(summary, string(p.Type)+":"+p.Text)
		}
		require.Equal(t, []string{"reasoning:thinking", "text:Hello, world\n\n", "tool-call:", "text:after the call"}, summary)

		// Tool result ends text run.
		got = run(t, []messagepartbuffer.Part{
			{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("a")},
			{Seq: 2, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageToolCall("c1", "execute", json.RawMessage(`{"cmd":"pwd"}`))},
			{Seq: 3, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("b")},
			{Seq: 4, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("c")},
			{Seq: 5, Role: codersdk.ChatMessageRoleTool, MessagePart: codersdk.ChatMessageToolResult("c1", "execute", json.RawMessage(`{"ok":true}`), false, false)},
			{Seq: 6, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("d")},
			{Seq: 7, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("e")},
		}, 0, slog.Make())
		var roles [][]string
		for _, m := range got {
			row := []string{string(m.Role)}
			for _, p := range parseMessageParts(t, m.Role, m.Content) {
				row = append(row, string(p.Type)+":"+p.Text)
			}
			roles = append(roles, row)
		}
		require.Equal(t, [][]string{{"assistant", "text:a", "tool-call:", "text:bc"}, {"tool", "tool-result:"}, {"assistant", "text:de"}}, roles)

		// Adjacent reasoning blocks with different CreatedAt stay separate.
		t1, t2 := time.Date(2026, 3, 4, 5, 6, 1, 0, time.UTC), time.Date(2026, 3, 4, 5, 6, 2, 0, time.UTC)
		got = run(t, []messagepartbuffer.Part{
			{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: withCreatedAt(codersdk.ChatMessageReasoning("first "), t1)},
			{Seq: 2, Role: codersdk.ChatMessageRoleAssistant, MessagePart: withCreatedAt(codersdk.ChatMessageReasoning("thought"), t1)},
			{Seq: 3, Role: codersdk.ChatMessageRoleAssistant, MessagePart: withCreatedAt(codersdk.ChatMessageReasoning("second "), t2)},
			{Seq: 4, Role: codersdk.ChatMessageRoleAssistant, MessagePart: withCreatedAt(codersdk.ChatMessageReasoning("thought"), t2)},
		}, 0, slog.Make())
		var rSum []string
		for _, p := range parseMessageParts(t, got[0].Role, got[0].Content) {
			rSum = append(rSum, p.Text+"@"+requireNotNilTime(t, p.CreatedAt).Format(time.TimeOnly))
		}
		require.Equal(t, []string{"first thought@05:06:01", "second thought@05:06:02"}, rSum)

		// Narration stays separate from answer text.
		nar := func(s string) codersdk.ChatMessagePart {
			p := codersdk.ChatMessageText(s)
			p.Narration = true
			return p
		}
		got = run(t, []messagepartbuffer.Part{
			{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: nar("Checking ")},
			{Seq: 2, Role: codersdk.ChatMessageRoleAssistant, MessagePart: nar("repo.")},
			{Seq: 3, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("Answer ")},
			{Seq: 4, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("42.")},
			{Seq: 5, Role: codersdk.ChatMessageRoleAssistant, MessagePart: nar("Next.")},
		}, 0, slog.Make())
		var nSum []string
		for _, p := range parseMessageParts(t, got[0].Role, got[0].Content) {
			nSum = append(nSum, fmt.Sprintf("narration=%t:%s", p.Narration, p.Text))
		}
		require.Equal(t, []string{"narration=true:Checking repo.", "narration=false:Answer 42.", "narration=true:Next."}, nSum)
	})

	t.Run("SkippedDeltasMalformedAndSynthesizedResults", func(t *testing.T) {
		t.Parallel()
		// ResultDelta & ReasoningDelta are not durable.
		for _, tc := range []struct {
			name        string
			parts       []messagepartbuffer.Part
			wantReason  string
			wantSkipLen int
			notContains string
		}{
			{
				name: "ResultDelta",
				parts: []messagepartbuffer.Part{
					{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageToolCall("c1", "advisor", json.RawMessage(`{}`))},
					{Seq: 2, Role: codersdk.ChatMessageRoleTool, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: "c1", ToolName: "advisor", ResultDelta: `{"type":"advice"}`}},
				},
				wantSkipLen: 1,
			},
			{
				name: "ReasoningDelta",
				parts: []messagepartbuffer.Part{
					{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageToolCall("c1", "advisor", json.RawMessage(`{}`))},
					{Seq: 2, Role: codersdk.ChatMessageRoleTool, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: "c1", ToolName: "advisor", ReasoningDelta: "weighing "}},
					{Seq: 3, Role: codersdk.ChatMessageRoleTool, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: "c1", ToolName: "advisor", ReasoningDelta: "tradeoffs"}},
				},
				wantReason: "streaming tool result delta is not durable", wantSkipLen: 1, notContains: "weighing",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				sink := &partialConversionLogSink{}
				logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(sink)
				got := run(t, tc.parts, 0, logger)
				require.Len(t, got, 2)
				if tc.notContains != "" {
					require.NotContains(t, string(got[1].Content.RawMessage), tc.notContains)
				}
				tp := parseMessageParts(t, got[1].Role, got[1].Content)[0]
				require.True(t, tp.IsError)
				require.JSONEq(t, `{"error":"tool call was interrupted before it produced a result"}`, string(tp.Result))
				skipped := sink.entriesAtLevelWithMessage(slog.LevelWarn, "skipping buffered chat message part")
				require.Len(t, skipped, tc.wantSkipLen)
				if tc.wantReason != "" {
					var reason string
					for _, f := range skipped[0].Fields {
						if f.Name == "reason" {
							reason, _ = f.Value.(string)
						}
					}
					require.Equal(t, tc.wantReason, reason)
				}
			})
		}

		// Malformed parts logged and skipped.
		sink := &partialConversionLogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(sink)
		require.Empty(t, run(t, []messagepartbuffer.Part{
			{Seq: 1, Role: codersdk.ChatMessageRoleSystem, MessagePart: codersdk.ChatMessageText("bad")},
			{Seq: 2, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessagePart{}},
			{Seq: 3, Role: codersdk.ChatMessageRoleTool, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolResult, ToolName: "execute", Result: json.RawMessage(`{"ok":true}`)}},
			{Seq: 4, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "bad-args", ToolName: "execute", ArgsDelta: `{"cmd":`}},
		}, 0, logger))
		require.GreaterOrEqual(t, len(sink.entriesAtLevelWithMessage(slog.LevelWarn, "skipping buffered chat message part")), 4)

		// Synthesizes missing tool results and stamps reasoning CompletedAt.
		rStart := now.Add(-2 * time.Second)
		got := run(t, []messagepartbuffer.Part{
			{Seq: 1, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("partial ")},
			{Seq: 2, Role: codersdk.ChatMessageRoleAssistant, MessagePart: withCreatedAt(codersdk.ChatMessageReasoning("thought"), rStart)},
			{Seq: 3, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageToolCall("c1", "execute", json.RawMessage(`{}`))},
			{Seq: 4, Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageToolCall("c2", "read_file", json.RawMessage(`{}`))},
			{Seq: 5, Role: codersdk.ChatMessageRoleTool, MessagePart: withCreatedAt(codersdk.ChatMessageToolResult("c2", "read_file", json.RawMessage(`{"ok":true}`), false, false), now)},
		}, 0, slog.Make())
		require.Len(t, got, 3)
		ap := parseMessageParts(t, got[0].Role, got[0].Content)
		require.Equal(t, rStart, requireNotNilTime(t, ap[1].CreatedAt))
		require.Equal(t, now, requireNotNilTime(t, ap[1].CompletedAt))
		require.Equal(t, "c2", parseMessageParts(t, got[1].Role, got[1].Content)[0].ToolCallID)
		sp := parseMessageParts(t, got[2].Role, got[2].Content)[0]
		require.Equal(t, "c1", sp.ToolCallID)
		require.True(t, sp.IsError)
		require.Equal(t, now, requireNotNilTime(t, sp.CreatedAt))
	})
}

func BenchmarkBufferedPartsToPartialMessages_StreamedTextDeltas(b *testing.B) {
	for _, n := range []int{1000, 2500} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			parts := make([]messagepartbuffer.Part, n)
			for i := range parts {
				parts[i] = messagepartbuffer.Part{Seq: int64(i + 1), Role: codersdk.ChatMessageRoleAssistant, MessagePart: codersdk.ChatMessageText("1234567")}
			}
			input := bufferedPartsToPartialMessagesInput{
				parts: parts, modelConfigID: uuid.New(), contentVersion: chatprompt.CurrentContentVersion,
				logger: slog.Make(), interruptedAt: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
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

func TestBuildAssistantParts(t *testing.T) {
	t.Parallel()

	t.Run("Attachments", func(t *testing.T) {
		t.Parallel()
		f1 := uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
		f2 := uuid.MustParse("bbbbbbbb-cccc-dddd-eeee-ffffffffffff")
		r1 := chattool.WithAttachments(fantasy.NewTextResponse(`{"ok":true}`), chattool.AttachmentMetadata{FileID: f1, MediaType: "image/png", Name: "shot.png"})
		r2 := chattool.WithAttachments(fantasy.NewTextResponse(`{"ok":true,"kind":"plan"}`), chattool.AttachmentMetadata{FileID: f2, MediaType: "text/markdown", Name: "PLAN.md"})
		for _, tc := range []struct {
			name     string
			results  []fantasy.ToolResultContent
			wantID   uuid.UUID
			wantType string
			wantName string
		}{
			{"ComputerTool", []fantasy.ToolResultContent{{ToolCallID: "c1", ToolName: "computer", ClientMetadata: r1.Metadata}}, f1, "image/png", "shot.png"},
			{"ProposePlan", []fantasy.ToolResultContent{{ToolCallID: "cp", ToolName: "propose_plan", ClientMetadata: r2.Metadata}}, f2, "text/markdown", "PLAN.md"},
			{"SkipsOnlyBrokenResult", []fantasy.ToolResultContent{
				{ToolCallID: "cg", ToolName: "computer", ClientMetadata: r1.Metadata},
				{ToolCallID: "cb", ToolName: "attach_file", ClientMetadata: `{"attachments":[{"file_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}]}`},
			}, f1, "image/png", "shot.png"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				parts := buildAssistantParts(testutil.Logger(t), []fantasy.Content{fantasy.TextContent{Text: "hi"}}, tc.results, stepData{}, nil, nil)
				require.Len(t, parts, 2)
				require.Equal(t, codersdk.ChatMessagePartTypeFile, parts[1].Type)
				require.Equal(t, tc.wantID, parts[1].FileID.UUID)
				require.Equal(t, tc.wantType, parts[1].MediaType)
				require.Equal(t, tc.wantName, parts[1].Name)
			})
		}
	})

	t.Run("ReasoningTimestamps", func(t *testing.T) {
		t.Parallel()
		s1 := time.Date(2026, time.April, 10, 12, 0, 0, 0, time.UTC)
		c1 := s1.Add(500 * time.Millisecond)
		s2 := c1.Add(time.Second)
		c2 := s2.Add(750 * time.Millisecond)

		// Interleaved reasoning and text blocks.
		parts := buildAssistantParts(testutil.Logger(t), []fantasy.Content{
			fantasy.ReasoningContent{Text: "first"}, fantasy.TextContent{Text: "mid"}, fantasy.ReasoningContent{Text: "second"},
		}, nil, stepData{ReasoningStartedAt: []time.Time{s1, s2}, ReasoningCompletedAt: []time.Time{c1, c2}}, nil, nil)
		require.Len(t, parts, 3)
		require.True(t, parts[0].CreatedAt.Equal(s1) && parts[0].CompletedAt.Equal(c1))
		require.Nil(t, parts[1].CreatedAt)
		require.True(t, parts[2].CreatedAt.Equal(s2) && parts[2].CompletedAt.Equal(c2))

		// Partial and missing timestamps.
		partial := buildAssistantParts(testutil.Logger(t), []fantasy.Content{fantasy.ReasoningContent{Text: "inc"}}, nil, stepData{ReasoningStartedAt: []time.Time{s1}, ReasoningCompletedAt: []time.Time{{}}}, nil, nil)
		require.True(t, partial[0].CreatedAt.Equal(s1))
		require.Nil(t, partial[0].CompletedAt)

		missing := buildAssistantParts(testutil.Logger(t), []fantasy.Content{fantasy.ReasoningContent{Text: "none"}}, nil, stepData{}, nil, nil)
		require.Nil(t, missing[0].CreatedAt)
		require.Nil(t, missing[0].CompletedAt)
	})
}

func TestACPResultProjections(t *testing.T) {
	t.Parallel()

	model := json.RawMessage(`{"response":"answer"}`)
	user := json.RawMessage(`{"messages":[{"role":"assistant","content":[{"type":"reasoning","text":"private reasoning"}]}]}`)
	args := json.RawMessage(`{"harness_id":"test","session_id":"x","working_directory":"/work"}`)

	t.Run("Commit", func(t *testing.T) {
		t.Parallel()
		resp := chattool.WithUserResult(fantasy.NewTextResponse(string(model)), user)
		commit, err := buildCommitStepMessages(buildCommitStepMessagesInput{
			logger: slog.Make(), contentVersion: chatprompt.CurrentContentVersion,
			step: stepData{Content: []fantasy.Content{
				fantasy.ToolCallContent{ToolCallID: "wait", ToolName: "acp_wait_agent", Input: string(args)},
				fantasy.ToolResultContent{ToolCallID: "wait", ToolName: "acp_wait_agent", Result: fantasy.ToolResultOutputContentText{Text: string(model)}, ClientMetadata: resp.Metadata},
			}},
		})
		require.NoError(t, err)
		require.Len(t, commit.Messages, 3)
		require.Equal(t, database.ChatMessageVisibilityUser, commit.Messages[1].Visibility)
		require.Equal(t, database.ChatMessageVisibilityModel, commit.Messages[2].Visibility)
		require.Contains(t, string(commit.Messages[1].Content.RawMessage), "private reasoning")
		require.NotContains(t, string(commit.Messages[2].Content.RawMessage), "private reasoning")
		require.JSONEq(t, string(model), string(parseMessageParts(t, commit.Messages[2].Role, commit.Messages[2].Content)[0].Result))

		rows := make([]database.ChatMessage, len(commit.Messages))
		for i, m := range commit.Messages {
			rows[i] = database.ChatMessage{Role: m.Role, Content: m.Content, Visibility: m.Visibility, ContentVersion: m.ContentVersion}
		}
		prompt, err := chatprompt.ConvertMessagesWithFiles(context.Background(), rows, nil, slog.Make(), nil, uuid.NullUUID{})
		require.NoError(t, err)
		enc, err := json.Marshal(prompt)
		require.NoError(t, err)
		require.NotContains(t, string(enc), "private reasoning")
		require.Contains(t, string(enc), "answer")
	})

	t.Run("Interrupt", func(t *testing.T) {
		t.Parallel()
		tool := fantasy.NewAgentTool("acp_wait_agent", "test tool", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return chattool.WithUserResult(fantasy.NewTextResponse(string(model)), user), nil
		})
		clock := quartz.NewMock(t)
		buf := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock})
		t.Cleanup(buf.Close)
		key := messagepartbuffer.Key{ChatID: uuid.New(), HistoryVersion: 1, GenerationAttempt: 1}
		require.NoError(t, buf.CreateEpisode(key))
		require.NoError(t, buf.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageToolCall("wait", "acp_wait_agent", args)))
		_, err := chatloop.ExecuteLocalTools(t.Context(), chatloop.ExecuteLocalToolsOptions{
			Clock: clock, Tools: []fantasy.AgentTool{tool}, ActiveTools: []string{"acp_wait_agent"},
			ToolCalls: []fantasy.ToolCallContent{{ToolCallID: "wait", ToolName: "acp_wait_agent", Input: string(args)}},
			PublishMessagePart: func(r codersdk.ChatMessageRole, p codersdk.ChatMessagePart) {
				require.NoError(t, buf.AddPart(key, r, p))
			},
			Logger: testutil.Logger(t),
		})
		require.NoError(t, err)
		require.NoError(t, buf.CloseEpisode(key))
		parts, err := buf.GetParts(key)
		require.NoError(t, err)
		require.Len(t, parts, 2)
		require.JSONEq(t, string(user), string(parts[1].MessagePart.Result))

		partial, err := bufferedPartsToPartialMessages(bufferedPartsToPartialMessagesInput{
			parts: parts, contentVersion: chatprompt.CurrentContentVersion, logger: testutil.Logger(t), interruptedAt: clock.Now(),
		})
		require.NoError(t, err)
		require.Len(t, partial, 3)
		require.Equal(t, database.ChatMessageVisibilityUser, partial[1].Visibility)
		up := parseMessageParts(t, partial[1].Role, partial[1].Content)[0]
		require.JSONEq(t, string(user), string(up.Result))
		require.False(t, up.IsError)
		require.Equal(t, database.ChatMessageVisibilityModel, partial[2].Visibility)
		mp := parseMessageParts(t, partial[2].Role, partial[2].Content)[0]
		require.True(t, mp.IsError)
		require.JSONEq(t, `{"error":"tool call was interrupted"}`, string(mp.Result))
		require.Equal(t, up.CreatedAt, mp.CreatedAt)

		rows := make([]database.ChatMessage, len(partial))
		for i, m := range partial {
			rows[i] = database.ChatMessage{Role: m.Role, Content: m.Content, Visibility: m.Visibility, ContentVersion: m.ContentVersion}
		}
		prompt, err := chatprompt.ConvertMessagesWithFiles(t.Context(), rows, nil, testutil.Logger(t), nil, uuid.NullUUID{})
		require.NoError(t, err)
		enc, err := json.Marshal(prompt)
		require.NoError(t, err)
		require.NotContains(t, string(enc), "private reasoning")
		require.Contains(t, string(enc), "tool call was interrupted")
	})
}

func summaryTriplet(t *testing.T, startID int64, callArgs, resultJSON json.RawMessage) []database.ChatMessage {
	t.Helper()
	return []database.ChatMessage{
		dbMessage(t, startID, database.ChatMessageRoleUser, true, codersdk.ChatMessageText("summary")),
		dbMessage(t, startID+1, database.ChatMessageRoleAssistant, true, codersdk.ChatMessageToolCall("summary-1", "chat_summarized", callArgs)),
		dbMessage(t, startID+2, database.ChatMessageRoleTool, true, codersdk.ChatMessageToolResult("summary-1", "chat_summarized", resultJSON, false, false)),
	}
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

func parseMessageParts(t *testing.T, role database.ChatMessageRole, raw pqtype.NullRawMessage) []codersdk.ChatMessagePart {
	t.Helper()
	parts, err := chatprompt.ParseContent(database.ChatMessage{Role: role, Content: raw, ContentVersion: chatprompt.CurrentContentVersion})
	require.NoError(t, err)
	return parts
}

func dbMessage(t *testing.T, id int64, role database.ChatMessageRole, compressed bool, parts ...codersdk.ChatMessagePart) database.ChatMessage {
	t.Helper()
	raw, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	return database.ChatMessage{
		ID: id, Role: role, Content: raw, ContentVersion: chatprompt.CurrentContentVersion,
		Visibility: database.ChatMessageVisibilityBoth, Compressed: compressed,
	}
}

func withUsage(msg database.ChatMessage, inputTokens, contextLimit int64) database.ChatMessage {
	return withUsageTokens(msg, fantasy.Usage{InputTokens: inputTokens, TotalTokens: inputTokens}, contextLimit)
}

func withUsageTokens(msg database.ChatMessage, u fantasy.Usage, contextLimit int64) database.ChatMessage {
	msg.InputTokens = sql.NullInt64{Int64: u.InputTokens, Valid: u.InputTokens != 0}
	msg.OutputTokens = sql.NullInt64{Int64: u.OutputTokens, Valid: u.OutputTokens != 0}
	msg.TotalTokens = sql.NullInt64{Int64: u.TotalTokens, Valid: u.TotalTokens != 0}
	msg.ReasoningTokens = sql.NullInt64{Int64: u.ReasoningTokens, Valid: u.ReasoningTokens != 0}
	msg.CacheCreationTokens = sql.NullInt64{Int64: u.CacheCreationTokens, Valid: u.CacheCreationTokens != 0}
	msg.CacheReadTokens = sql.NullInt64{Int64: u.CacheReadTokens, Valid: u.CacheReadTokens != 0}
	msg.ContextLimit = sql.NullInt64{Int64: contextLimit, Valid: contextLimit != 0}
	return msg
}

func requireNotNilTime(t *testing.T, v *time.Time) time.Time {
	t.Helper()
	require.NotNil(t, v)
	return *v
}
func withCreatedAt(p codersdk.ChatMessagePart, at time.Time) codersdk.ChatMessagePart {
	p.CreatedAt = &at
	return p
}

type partialConversionLogSink struct {
	mu      sync.Mutex
	entries []slog.SinkEntry
}

func (s *partialConversionLogSink) LogEntry(_ context.Context, e slog.SinkEntry) {
	s.mu.Lock()
	s.entries = append(s.entries, e)
	s.mu.Unlock()
}
func (*partialConversionLogSink) Sync() {}
func (s *partialConversionLogSink) entriesAtLevelWithMessage(level slog.Level, message string) []slog.SinkEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []slog.SinkEntry
	for _, e := range s.entries {
		if e.Level == level && e.Message == message {
			out = append(out, e)
		}
	}
	return out
}
