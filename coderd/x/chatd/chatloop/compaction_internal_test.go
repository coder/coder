package chatloop

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func contextWindowError() error {
	return &fantasy.ProviderError{
		Title:      "bad request",
		Message:    "Your input exceeds the context window of this model. Please adjust your input and try again.",
		StatusCode: http.StatusBadRequest,
	}
}

func toolResultHistory(results ...string) []fantasy.Message {
	messages := []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")}
	for i, result := range results {
		callID := fmt.Sprintf("call-%d", i)
		messages = append(messages,
			fantasy.Message{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{fantasy.ToolCallPart{ToolCallID: callID, ToolName: "read_file", Input: "{}"}}},
			fantasy.Message{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{fantasy.ToolResultPart{ToolCallID: callID, Output: fantasy.ToolResultOutputContentText{Text: result}}}},
		)
	}
	return messages
}

func toolResultTexts(prompt []fantasy.Message) []string {
	var texts []string
	for _, msg := range prompt {
		for _, part := range msg.Content {
			if tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
				if out, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](tr.Output); ok {
					texts = append(texts, out.Text)
				}
			}
		}
	}
	return texts
}

func rejectedToolResultMaxBytes(t *testing.T, sink *testutil.FakeSink) []int {
	t.Helper()
	var caps []int
	for _, entry := range sink.Entries(func(e slog.SinkEntry) bool { return e.Message == "compaction summary request rejected for its size" }) {
		require.Equal(t, slog.LevelWarn, entry.Level)
		for _, field := range entry.Fields {
			if field.Name == "summary_tool_result_max_bytes" {
				caps = append(caps, field.Value.(int))
			}
		}
	}
	return caps
}

func TestStartCompactionDebugRunAndPanic(t *testing.T) {
	t.Parallel()

	parentRun := chatdebug.RunContext{
		RunID: uuid.New(), RootChatID: uuid.New(), ParentChatID: uuid.New(), ModelConfigID: uuid.New(),
		TriggerMessageID: 41, HistoryTipMessageID: 42, Provider: "fake-provider", Model: "fake-model",
	}
	newParentCtx := func(chatID uuid.UUID) context.Context {
		r := parentRun
		r.ChatID = chatID
		return chatdebug.ContextWithRun(context.Background(), &r)
	}
	expectInsert := func(t *testing.T, db *dbmock.MockStore, want chatdebug.RunContext, run database.ChatDebugRun, err error) {
		db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, p database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
				p.StartedAt, p.UpdatedAt = sql.NullTime{}, sql.NullTime{}
				require.Equal(t, database.InsertChatDebugRunParams{
					ChatID: want.ChatID, RootChatID: uuid.NullUUID{UUID: want.RootChatID, Valid: true},
					ParentChatID: uuid.NullUUID{UUID: want.ParentChatID, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: want.ModelConfigID, Valid: true},
					TriggerMessageID: sql.NullInt64{Int64: want.TriggerMessageID, Valid: true}, HistoryTipMessageID: sql.NullInt64{Int64: want.HistoryTipMessageID, Valid: true},
					Kind: string(chatdebug.KindCompaction), Status: string(chatdebug.StatusInProgress),
					Provider: sql.NullString{String: want.Provider, Valid: true}, Model: sql.NullString{String: want.Model, Valid: true},
				}, p)
				return run, err
			})
	}

	t.Run("CreateRunFailure", func(t *testing.T) {
		t.Parallel()
		db := dbmock.NewMockStore(gomock.NewController(t))
		svc := chatdebug.NewService(db, testutil.Logger(t), nil)
		chatID := uuid.New()
		want := parentRun
		want.ChatID = chatID
		expectInsert(t, db, want, database.ChatDebugRun{}, xerrors.New("insert failed"))
		ctx := newParentCtx(chatID)
		gotCtx, finish := startCompactionDebugRun(ctx, GenerateCompactionOptions{DebugSvc: svc, ChatID: chatID})
		require.Same(t, ctx, gotCtx)
		finish(nil)
	})

	t.Run("FinalizeAggregatesSummary", func(t *testing.T) {
		t.Parallel()
		db := dbmock.NewMockStore(gomock.NewController(t))
		svc := chatdebug.NewService(db, testutil.Logger(t), nil)
		chatID, runID := uuid.New(), uuid.New()
		usageJSON, err := json.Marshal(fantasy.Usage{InputTokens: 7, OutputTokens: 3})
		require.NoError(t, err)
		attemptsJSON, err := json.Marshal([]chatdebug.Attempt{{Status: "completed", Method: "POST", Path: "/v1/messages"}})
		require.NoError(t, err)
		want := chatdebug.RunContext{
			RunID: runID, ChatID: chatID, RootChatID: parentRun.RootChatID, ParentChatID: parentRun.ParentChatID,
			ModelConfigID: uuid.New(), TriggerMessageID: parentRun.TriggerMessageID, HistoryTipMessageID: 43,
			Provider: "summary-provider", Model: "summary-model",
		}
		expectInsert(t, db, want, database.ChatDebugRun{ID: runID, ChatID: chatID}, nil)
		db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return([]database.ChatDebugStep{{
			ID: uuid.New(), RunID: runID, ChatID: chatID, Status: string(chatdebug.StatusCompleted),
			Usage: pqtype.NullRawMessage{RawMessage: usageJSON, Valid: true}, Attempts: attemptsJSON,
		}}, nil)
		db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
			require.Equal(t, string(chatdebug.StatusCompleted), p.Status.String)
			require.JSONEq(t, `{"endpoint_label":"POST /v1/messages","step_count":1,"total_input_tokens":7,"total_output_tokens":3}`, string(p.Summary.RawMessage))
			return database.ChatDebugRun{ID: runID, ChatID: chatID}, nil
		})
		compCtx, finish := startCompactionDebugRun(newParentCtx(chatID), GenerateCompactionOptions{
			DebugSvc: svc, ChatID: chatID, HistoryTipMessageID: want.HistoryTipMessageID,
			ResolvedProvider: want.Provider, ResolvedModel: want.Model, ModelConfigID: want.ModelConfigID,
		})
		got, ok := chatdebug.RunFromContext(compCtx)
		require.True(t, ok)
		require.Equal(t, want, *got)
		finish(nil)
	})

	t.Run("FinalizeInterruptedAndPanicAsError", func(t *testing.T) {
		t.Parallel()
		db := dbmock.NewMockStore(gomock.NewController(t))
		svc := chatdebug.NewService(db, testutil.Logger(t), nil)
		chatID, runID := uuid.New(), uuid.New()
		want := parentRun
		want.ChatID = chatID
		expectInsert(t, db, want, database.ChatDebugRun{ID: runID, ChatID: chatID}, nil)
		db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return(nil, xerrors.New("agg failed"))
		db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
			require.Equal(t, string(chatdebug.StatusInterrupted), p.Status.String)
			return database.ChatDebugRun{}, xerrors.New("finalize failed")
		})
		_, finish := startCompactionDebugRun(newParentCtx(chatID), GenerateCompactionOptions{DebugSvc: svc, ChatID: chatID})
		finish(context.Canceled)

		// Panic inside model call finalizes debug run with StatusError.
		db2 := dbmock.NewMockStore(gomock.NewController(t))
		svc2 := chatdebug.NewService(db2, testutil.Logger(t), nil)
		chatID2, runID2 := uuid.New(), uuid.New()
		status := make(chan string, 1)
		db2.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).Return(database.ChatDebugRun{ID: runID2, ChatID: chatID2}, nil)
		db2.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID2).Return(nil, nil)
		db2.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
			status <- p.Status.String
			return database.ChatDebugRun{ID: runID2, ChatID: chatID2}, nil
		})
		panicModel := fakeStreamModel("fake", "m", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			panic("compaction model crash")
		})
		require.PanicsWithValue(t, "compaction model crash", func() {
			_, _, _ = generateCompactionSummary(newParentCtx(chatID2), panicModel,
				[]fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")},
				GenerateCompactionOptions{DebugSvc: svc2, ChatID: chatID2, SummaryPrompt: "summarize"})
		})
		require.Equal(t, string(chatdebug.StatusError), testutil.RequireReceive(testutil.Context(t, testutil.WaitShort), t, status))
	})
}

func TestGenerateCompactionSummaryOptionsAndCaching(t *testing.T) {
	t.Parallel()

	t.Run("PreservesCallOptions", func(t *testing.T) {
		t.Parallel()
		temp, topP, topK, pres, freq := 0.2, 0.8, int64(40), 0.1, 0.3
		effort := fantasyopenai.ReasoningEffortMedium
		provOpts := fantasy.ProviderOptions{fantasyopenai.Name: &fantasyopenai.ResponsesProviderOptions{ReasoningEffort: &effort}}
		toolDefs := []fantasy.Tool{
			fantasy.FunctionTool{Name: "read_file", Description: "Read a file.", InputSchema: map[string]any{"type": "object"}},
			fantasy.ProviderDefinedTool{ID: "web_search", Name: "web_search"},
		}
		msgs := []fantasy.Message{textMessage(fantasy.MessageRoleSystem, "sys"), textMessage(fantasy.MessageRoleUser, "hello")}
		orig := slices.Clone(msgs)
		var got fantasy.Call
		model := fakeStreamModel("fake", "m", func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			got = call
			return summaryTextStream(), nil
		})
		tc := fantasy.ToolChoiceNone
		summary, _, err := generateCompactionSummary(context.Background(), model, msgs, GenerateCompactionOptions{
			SummaryPrompt:   "summarize",
			SummaryCall:     fantasy.Call{Temperature: &temp, TopP: &topP, TopK: &topK, PresencePenalty: &pres, FrequencyPenalty: &freq, ProviderOptions: provOpts, ToolChoice: &tc},
			ToolDefinitions: toolDefs,
		})
		require.NoError(t, err)
		require.Equal(t, "summary", summary)
		require.Equal(t, &temp, got.Temperature)
		require.Equal(t, &topP, got.TopP)
		require.Equal(t, &topK, got.TopK)
		require.Equal(t, &pres, got.PresencePenalty)
		require.Equal(t, &freq, got.FrequencyPenalty)
		require.Equal(t, provOpts, got.ProviderOptions)
		require.Equal(t, toolDefs, got.Tools)
		require.Equal(t, fantasy.ToolChoiceNone, *got.ToolChoice)
		require.Nil(t, got.MaxOutputTokens)
		require.Len(t, got.Prompt, 3)
		require.Equal(t, orig, msgs)
	})

	t.Run("AppliesAnthropicPromptCaching", func(t *testing.T) {
		t.Parallel()
		msgs := []fantasy.Message{
			textMessage(fantasy.MessageRoleSystem, "system"),
			textMessage(fantasy.MessageRoleUser, "hello"),
			textMessage(fantasy.MessageRoleAssistant, "hi"),
		}
		orig := slices.Clone(msgs)
		var got fantasy.Call
		model := fakeStreamModel(fantasyanthropic.Name, "claude", func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			got = call
			return summaryTextStream(), nil
		})
		_, _, err := generateCompactionSummary(context.Background(), model, msgs, GenerateCompactionOptions{SummaryPrompt: "summarize"})
		require.NoError(t, err)
		cc := fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ProviderCacheControlOptions{CacheControl: fantasyanthropic.CacheControl{Type: "ephemeral"}}}
		require.Equal(t, cc, got.Prompt[0].ProviderOptions)
		require.Nil(t, got.Prompt[1].ProviderOptions)
		require.Equal(t, cc, got.Prompt[2].ProviderOptions)
		require.Equal(t, cc, got.Prompt[3].ProviderOptions)
		require.Equal(t, orig, msgs)
	})
}

func TestGenerateCompactionSummaryOverflowRetries(t *testing.T) {
	t.Parallel()

	toolDefs := []fantasy.Tool{fantasy.FunctionTool{Name: "read_file", InputSchema: map[string]any{"type": "object"}}}

	t.Run("RetriesWithoutTools", func(t *testing.T) {
		t.Parallel()
		tc := fantasy.ToolChoiceNone
		var calls []fantasy.Call
		model := fakeStreamModel("fake", "m", func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			calls = append(calls, call)
			if len(call.Tools) > 0 {
				return nil, contextWindowError()
			}
			return summaryTextStream(), nil
		})
		summary, respID, err := generateCompactionSummary(context.Background(), model, []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")}, GenerateCompactionOptions{
			SummaryPrompt: "summarize", SummaryCall: fantasy.Call{ToolChoice: &tc}, ToolDefinitions: toolDefs,
		})
		require.NoError(t, err)
		require.Equal(t, "summary", summary)
		require.Equal(t, "msg_summary", respID)
		require.Len(t, calls, 2)
		require.Equal(t, toolDefs, calls[0].Tools)
		require.Nil(t, calls[1].Tools)
	})

	t.Run("DoesNotRetryOtherFailures", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			tools []fantasy.Tool
			err   error
		}{
			{"unrelated bad request", toolDefs, &fantasy.ProviderError{Message: "Unsupported parameter", StatusCode: http.StatusBadRequest}},
			{"server error", toolDefs, &fantasy.ProviderError{Message: "context window unavailable", StatusCode: http.StatusServiceUnavailable}},
			{"non-provider error", toolDefs, xerrors.New("context window")},
			{"no tools to drop", nil, contextWindowError()},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				calls := 0
				model := fakeStreamModel("fake", "m", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) { calls++; return nil, tc.err })
				_, _, err := generateCompactionSummary(context.Background(), model, []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hi")}, GenerateCompactionOptions{
					SummaryPrompt: "summarize", ToolDefinitions: tc.tools,
				})
				require.ErrorIs(t, err, tc.err)
				require.Equal(t, 1, calls)
			})
		}
	})

	t.Run("CutsToolResultsAndReportsTooLarge", func(t *testing.T) {
		t.Parallel()
		huge, med := strings.Repeat("a", 100_000), strings.Repeat("b", 10_000)
		for _, tc := range []struct {
			name          string
			results       []string
			acceptedBytes int
			wantRejected  []int
		}{
			{"fits after first cut", []string{huge, med, "small"}, 32 << 10, []int{0, 0}},
			{"fits after second cut", []string{huge, med, "small"}, 4 << 10, []int{0, 0, 32 << 10}},
			{"skips no-op size", []string{med, "small"}, 4 << 10, []int{0, 0}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				msgs := toolResultHistory(tc.results...)
				var calls []fantasy.Call
				model := fakeStreamModel("fake", "m", func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
					calls = append(calls, call)
					for _, txt := range toolResultTexts(call.Prompt) {
						if len(txt) > tc.acceptedBytes {
							return nil, contextWindowError()
						}
					}
					return summaryTextStream(), nil
				})
				sink := testutil.NewFakeSink(t)
				summary, _, err := generateCompactionSummary(context.Background(), model, msgs, GenerateCompactionOptions{
					SummaryPrompt: "summarize", ToolDefinitions: toolDefs, Logger: sink.Logger(),
				})
				require.NoError(t, err)
				require.Equal(t, "summary", summary)
				require.Equal(t, tc.wantRejected, rejectedToolResultMaxBytes(t, sink))
				require.Len(t, calls, len(tc.wantRejected)+1)
				require.Equal(t, toolResultHistory(tc.results...), msgs)
			})
		}

		// Exhausted retries returns non-retryable config error.
		rejection := contextWindowError()
		calls := 0
		model := fakeStreamModel("fake", "m", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) { calls++; return nil, rejection })
		sink := testutil.NewFakeSink(t)
		_, _, err := generateCompactionSummary(context.Background(), model, toolResultHistory(huge), GenerateCompactionOptions{
			SummaryPrompt: "summarize", ResolvedProvider: "openai", ToolDefinitions: toolDefs, Logger: sink.Logger(),
		})
		require.ErrorIs(t, err, rejection)
		require.Equal(t, 4, calls)
		require.Equal(t, []int{0, 0, 32 << 10, 4 << 10}, rejectedToolResultMaxBytes(t, sink))
		c := chaterror.Classify(err)
		require.Equal(t, codersdk.ChatErrorKindConfig, c.Kind)
		require.Equal(t, compactionContextTooLargeMessage, c.Message)
		require.False(t, c.Retryable)
		require.Equal(t, "openai", c.Provider)
	})

	t.Run("CutToolResultsPreservesErrorsAndMedia", func(t *testing.T) {
		t.Parallel()
		large := strings.Repeat("a", 10_000)
		msgs := []fantasy.Message{
			textMessage(fantasy.MessageRoleUser, large),
			{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{
				fantasy.ToolCallPart{ToolCallID: "search", ToolName: "web_search", Input: "{}", ProviderExecuted: true},
				fantasy.ToolResultPart{ToolCallID: "search", ProviderExecuted: true, Output: fantasy.ToolResultOutputContentText{Text: large}},
			}},
			{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{
				fantasy.ToolResultPart{ToolCallID: "read", Output: fantasy.ToolResultOutputContentError{Error: xerrors.New(large)}},
				fantasy.ToolResultPart{ToolCallID: "shot", Output: fantasy.ToolResultOutputContentMedia{Data: large, MediaType: "image/png"}},
			}},
		}
		cut, removed := cutToolResults(msgs, 4<<10)
		require.Equal(t, msgs[:2], cut[:2])
		require.Equal(t, msgs[2].Content[1], cut[2].Content[1])
		tr := cut[2].Content[0].(fantasy.ToolResultPart)
		errOut := tr.Output.(fantasy.ToolResultOutputContentError)
		require.Contains(t, errOut.Error.Error(), "Coder truncated")
		require.Equal(t, len(large)-len(errOut.Error.Error()), removed)
		require.Equal(t, large, msgs[2].Content[0].(fantasy.ToolResultPart).Output.(fantasy.ToolResultOutputContentError).Error.Error())
	})

	t.Run("InStreamOverflow", func(t *testing.T) {
		t.Parallel()
		const overflow = "Your input exceeds the context window of this model. Please adjust your input and try again."
		for _, tc := range []struct{ name, event string }{
			{"error envelope", `{"error":{"code":"context_length_exceeded","message":"` + overflow + `","type":"invalid_request_error"}}`},
			{"error event", `{"type":"error","code":"context_length_exceeded","message":"` + overflow + `","param":null,"sequence_number":0}`},
			{"response failed", `{"type":"response.failed","sequence_number":0,"response":{"id":"resp_1","object":"response","status":"failed","error":{"code":"context_length_exceeded","message":"` + overflow + `"}}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var mu sync.Mutex
				var toolCounts []int
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						Tools []json.RawMessage `json:"tools"`
					}
					if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
						http.Error(w, "bad", http.StatusBadRequest)
						return
					}
					mu.Lock()
					toolCounts = append(toolCounts, len(body.Tools))
					mu.Unlock()
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "data: %s\n\n", tc.event)
				}))
				t.Cleanup(srv.Close)
				client, err := fantasyopenai.New(fantasyopenai.WithAPIKey("k"), fantasyopenai.WithBaseURL(srv.URL), fantasyopenai.WithUseResponsesAPI())
				require.NoError(t, err)
				model, err := client.LanguageModel(t.Context(), "gpt-4.1")
				require.NoError(t, err)
				_, _, err = generateCompactionSummary(t.Context(), model, []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hi")}, GenerateCompactionOptions{
					SummaryPrompt: "summarize", ResolvedProvider: "openai", ToolDefinitions: toolDefs,
				})
				require.Error(t, err)
				require.Equal(t, codersdk.ChatErrorKindConfig, chaterror.Classify(err).Kind)
				mu.Lock()
				require.Equal(t, []int{1, 0}, toolCounts)
				mu.Unlock()
			})
		}
	})
}

func TestIsContextTooLargeError(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"parsed by fantasy", &fantasy.ProviderError{StatusCode: 400, ContextTooLargeErr: true}, true},
		{"openai wording", &fantasy.ProviderError{StatusCode: 400, Message: "Your input exceeds the context window of this model."}, true},
		{"anthropic wording", &fantasy.ProviderError{StatusCode: 400, Message: "prompt is too long: 213462 tokens > 200000 maximum"}, true},
		{"mixed case", &fantasy.ProviderError{StatusCode: 400, Message: "Your Input Exceeds The Context Window Of This Model."}, true},
		{"openai body code", &fantasy.ProviderError{StatusCode: 400, Message: "Request too large.", ResponseBody: []byte(`{"error":{"code":"context_length_exceeded"}}`)}, true},
		{"wrapped", xerrors.Errorf("wrap: %w", &fantasy.ProviderError{StatusCode: 400, Message: "maximum context length is 16385 tokens."}), true},
		{"413", &fantasy.ProviderError{StatusCode: http.StatusRequestEntityTooLarge, Message: "Request Entity Too Large"}, true},
		{"anthropic max_tokens", &fantasy.ProviderError{StatusCode: 400, Message: "input length and `max_tokens` exceed context limit"}, true},
		{"in-stream wording", &fantasy.ProviderError{Title: "stream error", Message: "Your input exceeds the context window of this model."}, true},
		{"in-stream code", &fantasy.ProviderError{Title: "stream error", Message: "Invalid.", ResponseBody: []byte(`{"error":{"code":"context_length_exceeded"}}`)}, true},
		{"transient in-stream", &fantasy.ProviderError{Title: "stream error", Message: "context window unavailable", TransientError: true}, false},
		{"unrelated in-stream", &fantasy.ProviderError{Title: "stream error", Message: "server error", ResponseBody: []byte(`{"error":{"code":"server_error"}}`)}, false},
		{"responses error with code", &fantasy.Error{Title: "response error", Message: "exceeds the context window (code: context_length_exceeded)"}, true},
		{"responses error no code", &fantasy.Error{Title: "response error", Message: "Your input exceeds the context window of this model."}, true},
		{"unrelated responses", &fantasy.Error{Title: "response failed", Message: "server error (code: server_error)"}, false},
		{"responses other code", &fantasy.Error{Title: "response failed", Message: "context window exceeded (code: rate_limit_exceeded)"}, false},
		{"unrelated 400", &fantasy.ProviderError{StatusCode: 400, Message: "Invalid schema"}, false},
		{"429 wording", &fantasy.ProviderError{StatusCode: 429, Message: "context window tokens per minute exceeded"}, false},
		{"non-provider", xerrors.New("prompt is too long"), false},
		{"nil", nil, false},
	} {
		require.Equal(t, tc.want, isContextTooLargeError(tc.err), tc.name)
	}
}

func TestGenerateCompactionSummaryStreamAndContext(t *testing.T) {
	t.Parallel()

	t.Run("UsesCallerContextAndJoinsBlocks", func(t *testing.T) {
		t.Parallel()
		type ctxKey string
		testCtx := context.WithValue(context.Background(), ctxKey("k"), "v")
		var ctxSeen context.Context
		model := fakeStreamModel("fake", "m", func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			ctxSeen = ctx
			return streamFromParts(
				fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: " first "},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "2"},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "2", Delta: " second "},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "2"},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
			), nil
		})
		summary, _, err := generateCompactionSummary(testCtx, model, []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hi")}, GenerateCompactionOptions{SummaryPrompt: "summarize"})
		require.NoError(t, err)
		require.Equal(t, "first second", summary)
		_, hasDeadline := ctxSeen.Deadline()
		require.False(t, hasDeadline)
		require.Equal(t, "v", ctxSeen.Value(ctxKey("k")))
	})

	t.Run("StreamErrorsAndTransportReset", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			fn        func(context.Context, fantasy.Call) (fantasy.StreamResponse, error)
			wantErr   string
			wantReset bool
		}{
			{
				name: "output cap truncation",
				fn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
					return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "r"}, fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r", Delta: "t"}, fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r"}, fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonLength}), nil
				},
				wantErr: "compaction summary was truncated at the output token cap",
			},
			{
				name: "no finish part",
				fn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
					return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"}, fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t", Delta: "partial"}), nil
				},
				wantErr: "compaction summary stream ended without a finish part",
			},
			{
				name:      "canceled open",
				fn:        func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) { return nil, context.Canceled },
				wantReset: true,
			},
			{
				name: "canceled error part",
				fn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
					return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: context.Canceled}), nil
				},
				wantReset: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				summary, _, err := generateCompactionSummary(context.Background(), fakeStreamModel("fake", "m", tc.fn), nil, GenerateCompactionOptions{ResolvedProvider: "fake"})
				require.Empty(t, summary)
				if tc.wantReset {
					require.ErrorIs(t, err, chaterror.ErrProviderTransportReset)
					c := chaterror.Classify(err)
					require.True(t, c.Retryable)
					require.Equal(t, "fake", c.Provider)
				} else {
					require.EqualError(t, err, tc.wantErr)
				}
			})
		}
	})

	t.Run("SilenceTimeout", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		clock := quartz.NewMock(t)
		trap := clock.Trap().AfterFunc(streamSilenceGuardTimerTag)
		defer trap.Close()
		model := fakeStreamModel("openai", "m", func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			return func(func(fantasy.StreamPart) bool) { <-ctx.Done() }, nil
		})
		done := make(chan error, 1)
		go func() {
			_, _, err := generateCompactionSummary(context.Background(), model, nil, GenerateCompactionOptions{
				ResolvedProvider: "openai", Clock: clock, StreamSilenceTimeout: 5 * time.Millisecond,
			})
			done <- err
		}()
		trap.MustWait(ctx).MustRelease(ctx)
		_, waiter := clock.AdvanceNext()
		waiter.MustWait(ctx)
		c := chaterror.Classify(<-done)
		require.Equal(t, codersdk.ChatErrorKindStreamSilenceTimeout, c.Kind)
		require.Equal(t, "openai", c.Provider)
		require.True(t, c.Retryable)
	})
}

func TestGenerateCompaction(t *testing.T) {
	t.Parallel()

	msgs := []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")}

	t.Run("ForceBypassesGatesAndDefaultAutomatic", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			opts GenerateCompactionOptions
		}{
			{"below threshold", GenerateCompactionOptions{ThresholdPercent: 70, ContextLimit: 1000, StepUsage: fantasy.Usage{InputTokens: 10}}},
			{"zero usage", GenerateCompactionOptions{ThresholdPercent: 70, ContextLimit: 1000}},
			{"threshold disabled", GenerateCompactionOptions{ThresholdPercent: 100, ContextLimit: 1000, StepUsage: fantasy.Usage{InputTokens: 10}}},
		} {
			calls := 0
			model := fakeStreamModel("fake", "m", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				calls++
				return summaryTextStream(), nil
			})
			opts := tc.opts
			opts.Model, opts.Messages, opts.Clock = model, msgs, quartz.NewMock(t)
			res, err := GenerateCompaction(context.Background(), opts)
			require.NoError(t, err)
			require.Empty(t, res.SummaryReport)
			require.Zero(t, calls, tc.name)

			opts.Force, opts.Source = true, CompactionSourceManual
			res, err = GenerateCompaction(context.Background(), opts)
			require.NoError(t, err)
			require.Equal(t, "summary", res.SummaryReport)
			require.Equal(t, CompactionSourceManual, res.Source)
			require.Equal(t, 1, calls, tc.name)
		}

		res, err := GenerateCompaction(context.Background(), GenerateCompactionOptions{
			Model:    staticStreamModel("fake", "m", textStreamParts("t", "auto summary", fantasy.FinishReasonStop)...),
			Messages: msgs, ThresholdPercent: 70, ContextLimit: 100, StepUsage: fantasy.Usage{InputTokens: 90}, Clock: quartz.NewMock(t),
		})
		require.NoError(t, err)
		require.Equal(t, "auto summary", res.SummaryReport)
		require.Equal(t, CompactionSourceAutomatic, res.Source)
	})

	t.Run("ClampsSummaryCapToRemainingWindow", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name                                                       string
			contextLimit, input, output, summaryLimit, capVal, wantCap int64
			toolResultBytes                                            int
		}{
			{"clamps", 100, 75, 10, 0, 64_000, 13, 0},
			{"reserves tool results", 100, 72, 0, 0, 64_000, 16, 30},
			{"smaller summary window", 200_000, 150_000, 0, 160_000, 64_000, 9998, 0},
			{"larger summary window", 100, 75, 10, 1_000, 64_000, 913, 0},
			{"fits", 200_000, 140_000, 500, 0, 50_000, 50_000, 0},
			{"at limit unchanged", 100, 100, 0, 0, 64_000, 64_000, 0},
			{"no room unchanged", 100, 80, 25, 0, 64_000, 64_000, 0},
		} {
			var gotCap *int64
			model := fakeStreamModel("fake", "m", func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
				gotCap = call.MaxOutputTokens
				return summaryTextStream(), nil
			})
			m := slices.Clone(msgs)
			if tc.toolResultBytes > 0 {
				m = append(m, fantasy.Message{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{
					fantasy.ToolResultPart{ToolCallID: "c1", Output: fantasy.ToolResultOutputContentText{Text: strings.Repeat("x", tc.toolResultBytes)}},
				}})
			}
			capTokens := tc.capVal
			_, err := GenerateCompaction(context.Background(), GenerateCompactionOptions{
				Model: model, Messages: m, Clock: quartz.NewMock(t), ThresholdPercent: 70,
				ContextLimit: tc.contextLimit, SummaryContextLimit: tc.summaryLimit, SummaryPrompt: "prompt",
				StepUsage: fantasy.Usage{InputTokens: tc.input, OutputTokens: tc.output}, SummaryCall: fantasy.Call{MaxOutputTokens: &capTokens},
			})
			require.NoError(t, err, tc.name)
			require.Equal(t, tc.wantCap, *gotCap, tc.name)
		}
	})

	t.Run("SummaryEstimateTriggerAndClockRequired", func(t *testing.T) {
		t.Parallel()
		for _, prefix := range []string{"P", "Pr", "Pre"} {
			var parts []codersdk.ChatMessagePart
			res, err := GenerateCompaction(t.Context(), GenerateCompactionOptions{
				Model:    staticStreamModel("fake", "m", textStreamParts("t", "界x", fantasy.FinishReasonStop)...),
				Messages: msgs, SystemSummaryPrefix: prefix, Force: true, ContextLimit: 1000,
				StepUsage: fantasy.Usage{InputTokens: 800}, ToolCallID: "summary", ToolName: "chat_summarized",
				PublishMessagePart: func(_ codersdk.ChatMessageRole, p codersdk.ChatMessagePart) { parts = append(parts, p) },
				Clock:              quartz.NewMock(t),
			})
			require.NoError(t, err)
			require.Equal(t, prefix+"\n\n界x", res.SystemSummary)
			require.Equal(t, int64(3), res.EstimatedContextTokens)
			var meta map[string]any
			require.NoError(t, json.Unmarshal(parts[1].Result, &meta))
			require.Equal(t, float64(3), meta["estimated_context_tokens"])
			require.Equal(t, float64(1000), meta["trigger_context_limit_tokens"])
		}

		var parts []codersdk.ChatMessagePart
		res, err := GenerateCompaction(t.Context(), GenerateCompactionOptions{
			Model:    staticStreamModel("fake", "m", textStreamParts("t", "summary", fantasy.FinishReasonStop)...),
			Messages: msgs, Force: true, ThresholdPercent: 101, ContextLimitFallback: 1000, ChatContextLimit: 2000,
			StepUsage: fantasy.Usage{InputTokens: 800}, ToolCallID: "summary", ToolName: "chat_summarized",
			PublishMessagePart: func(_ codersdk.ChatMessageRole, p codersdk.ChatMessagePart) { parts = append(parts, p) },
			Clock:              quartz.NewMock(t),
		})
		require.NoError(t, err)
		require.Equal(t, int32(101), res.ThresholdPercent)
		require.Zero(t, res.TriggerContextLimit)
		require.Equal(t, int64(2000), res.ChatContextLimit)
		require.InDelta(t, 80, res.UsagePercent, 0.001)
		var streamed CompactionToolResult
		require.NoError(t, json.Unmarshal(parts[1].Result, &streamed))
		require.Equal(t, int32(101), streamed.ThresholdPercent)

		_, err = GenerateCompaction(context.Background(), GenerateCompactionOptions{Model: &chattest.FakeModel{ProviderName: "fake"}})
		require.ErrorContains(t, err, "clock is required")
	})
}
