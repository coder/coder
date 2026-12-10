package chatloop

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"
	"github.com/prometheus/client_golang/prometheus"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestProcessStepStream(t *testing.T) {
	t.Parallel()

	t.Run("PreservesReasoningMetadataAcrossNilDelta", func(t *testing.T) {
		t.Parallel()
		stream := streamFromParts(
			fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "0"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "0", Delta: "thinking"},
			fantasy.StreamPart{
				Type: fantasy.StreamPartTypeReasoningDelta,
				ID:   "0",
				ProviderMetadata: fantasy.ProviderMetadata{
					fantasyanthropic.Name: &fantasyanthropic.ReasoningOptionMetadata{Signature: "sig"},
				},
			},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "0", ProviderMetadata: fantasy.ProviderMetadata{}},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "0"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "0", ProviderMetadata: fantasy.ProviderMetadata{}},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
		)
		result, err := processStepStream(stream, quartz.NewMock(t), func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {})
		require.NoError(t, err)
		require.Len(t, result.content, 1)
		reasoning, ok := fantasy.AsContentType[fantasy.ReasoningContent](result.content[0])
		require.True(t, ok)
		require.Equal(t, "thinking", reasoning.Text)
		meta := fantasyanthropic.GetReasoningMetadata(fantasy.ProviderOptions(reasoning.ProviderMetadata))
		require.NotNil(t, meta)
		require.Equal(t, "sig", meta.Signature)
	})

	t.Run("PersistsRedactedThinkingOnEnd", func(t *testing.T) {
		t.Parallel()
		meta := fantasy.ProviderMetadata{
			fantasyanthropic.Name: &fantasyanthropic.ReasoningOptionMetadata{RedactedData: "redacted-payload"},
		}
		stream := streamFromParts(
			fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "0", ProviderMetadata: meta},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "0", ProviderMetadata: meta},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: "done"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
		)
		result, err := processStepStream(stream, quartz.NewMock(t), func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {})
		require.NoError(t, err)
		require.Len(t, result.content, 2)
		reasoning, ok := fantasy.AsContentType[fantasy.ReasoningContent](result.content[0])
		require.True(t, ok)
		require.Empty(t, reasoning.Text)
		got := fantasyanthropic.GetReasoningMetadata(fantasy.ProviderOptions(reasoning.ProviderMetadata))
		require.NotNil(t, got)
		require.Equal(t, "redacted-payload", got.RedactedData)
	})

	t.Run("LabelsNarration", func(t *testing.T) {
		t.Parallel()
		phase := func(itemID, p string) fantasy.ProviderMetadata {
			return fantasy.ProviderMetadata{
				fantasyopenai.Name: &fantasyopenai.ResponsesTextMetadata{ItemID: itemID, Phase: p},
			}
		}
		stream := streamFromParts(
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "msg_1", ProviderMetadata: phase("msg_1", "commentary")},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "msg_1", Delta: "Reading"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "msg_1", Delta: " the file."},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "msg_1", ProviderMetadata: fantasy.ProviderMetadata{}},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "msg_2", ProviderMetadata: phase("msg_2", "final_answer")},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "msg_2", Delta: "It is flaky."},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "msg_2", ProviderMetadata: phase("msg_2", "final_answer")},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
		)
		var published []codersdk.ChatMessagePart
		result, err := processStepStream(stream, quartz.NewMock(t), func(_ codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
			published = append(published, part)
		})
		require.NoError(t, err)
		p1, p2 := codersdk.ChatMessageText("Reading"), codersdk.ChatMessageText(" the file.")
		p1.Narration, p2.Narration = true, true
		require.Equal(t, []codersdk.ChatMessagePart{p1, p2, codersdk.ChatMessageText("It is flaky.")}, published)
		require.Equal(t, []fantasy.Content{
			fantasy.TextContent{Text: "Reading the file.", ProviderMetadata: phase("msg_1", "commentary")},
			fantasy.TextContent{Text: "It is flaky.", ProviderMetadata: phase("msg_2", "final_answer")},
		}, result.content)
	})

	t.Run("SetsReasoningDeltaCreatedAtToBlockStart", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t)
		start := clock.Now()
		stream := fantasy.StreamResponse(func(yield func(fantasy.StreamPart) bool) {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "0"})
			clock.Advance(time.Second)
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "0", Delta: "first "})
			clock.Advance(time.Second)
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "0", Delta: "thought"})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "0"})
			clock.Advance(time.Second)
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "1"})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "1", Delta: "second"})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "1"})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
		})
		var sinceStart []time.Duration
		_, err := processStepStream(stream, clock, func(_ codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
			if part.Type == codersdk.ChatMessagePartTypeReasoning {
				require.NotNil(t, part.CreatedAt)
				sinceStart = append(sinceStart, part.CreatedAt.Sub(start))
			}
		})
		require.NoError(t, err)
		require.Equal(t, []time.Duration{0, 0, 3 * time.Second}, sinceStart)
	})

	t.Run("ProviderWebSearch", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			metadata  fantasy.ProviderMetadata
			wantError string
		}{
			{
				name: "AnthropicResults",
				metadata: fantasy.ProviderMetadata{
					fantasyanthropic.Name: &fantasyanthropic.WebSearchResultMetadata{
						Results: []fantasyanthropic.WebSearchResultItem{{URL: "https://go.dev/doc/go1.27", Title: "Go 1.27"}},
					},
				},
			},
			{
				name: "AnthropicErrorCode",
				metadata: fantasy.ProviderMetadata{
					fantasyanthropic.Name: &fantasyanthropic.WebSearchResultMetadata{ErrorCode: "max_uses_exceeded"},
				},
				wantError: "web search failed: max_uses_exceeded",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				stream := streamFromParts(
					fantasy.StreamPart{Type: fantasy.StreamPartTypeSource, ID: "https://go.dev/doc/go1.27", SourceType: fantasy.SourceTypeURL, URL: "https://go.dev/doc/go1.27", Title: "Go 1.27", SourceToolCallID: "srvtoolu_1"},
					fantasy.StreamPart{Type: fantasy.StreamPartTypeToolResult, ID: "srvtoolu_1", ToolCallName: "web_search", ProviderExecuted: true, ProviderMetadata: tc.metadata},
					fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
				)
				var published []codersdk.ChatMessagePart
				result, err := processStepStream(stream, quartz.NewMock(t), func(_ codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
					published = append(published, part)
				})
				require.NoError(t, err)
				require.Len(t, result.content, 2)
				src, ok := fantasy.AsContentType[fantasy.SourceContent](result.content[0])
				require.True(t, ok)
				require.Equal(t, "srvtoolu_1", src.ToolCallID)
				tr, ok := fantasy.AsContentType[fantasy.ToolResultContent](result.content[1])
				require.True(t, ok)
				if tc.wantError == "" {
					require.Nil(t, tr.Result)
				} else {
					requireToolResultError(t, tr, tc.wantError)
				}
				require.Len(t, published, 2)
				require.Equal(t, codersdk.ChatMessagePartTypeSource, published[0].Type)
				require.Equal(t, codersdk.ChatMessagePartTypeToolResult, published[1].Type)
				require.Equal(t, tc.wantError != "", published[1].IsError)
			})
		}
	})
}

func TestGenerateAssistant_SilentNoOutputFinish(t *testing.T) {
	t.Parallel()

	generate := func(parts []fantasy.StreamPart) (AssistantOutcome, *Metrics, error) {
		metrics := NewMetrics(prometheus.NewRegistry())
		outcome, err := GenerateAssistant(context.Background(), GenerateAssistantOptions{
			Model:    staticStreamModel("google", "test-model", parts...),
			Metrics:  metrics,
			Messages: []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")},
		})
		return outcome, metrics, err
	}
	unterminated := func(finish fantasy.FinishReason) []fantasy.StreamPart {
		return []fantasy.StreamPart{
			{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"},
			{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "planning"},
			{Type: fantasy.StreamPartTypeFinish, FinishReason: finish},
		}
	}

	cases := []struct {
		name        string
		parts       []fantasy.StreamPart
		wantErr     error
		wantDetail  string
		wantRetries float64
		wantNonEmp  bool
		wantCalls   int
	}{
		{name: "UnknownFinishWithoutOutputErrors", parts: unterminated(fantasy.FinishReasonUnknown), wantErr: ErrNoModelOutput, wantDetail: "finish reason: unknown", wantRetries: 1},
		{name: "ReasoningOnlyWithUnknownFinishErrors", parts: []fantasy.StreamPart{{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"}, {Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "plan"}, {Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"}, {Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonUnknown}}, wantErr: ErrNoModelOutput, wantRetries: 1},
		{name: "ToolCallsFinishWithoutCallsErrors", parts: []fantasy.StreamPart{{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls}}, wantErr: ErrNoModelOutput, wantDetail: "finish reason: tool-calls", wantRetries: 1},
		{name: "EmptyTextWithUnknownFinishErrors", parts: []fantasy.StreamPart{{Type: fantasy.StreamPartTypeTextStart, ID: "t1"}, {Type: fantasy.StreamPartTypeTextEnd, ID: "t1"}, {Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonUnknown}}, wantErr: ErrNoModelOutput, wantRetries: 1},
		{name: "WhitespaceTextWithUnknownFinishErrors", parts: []fantasy.StreamPart{{Type: fantasy.StreamPartTypeTextStart, ID: "t1"}, {Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "  \n"}, {Type: fantasy.StreamPartTypeTextEnd, ID: "t1"}, {Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonUnknown}}, wantErr: ErrNoModelOutput, wantRetries: 1},
		{name: "StopFinishWithoutOutputCompletes", parts: unterminated(fantasy.FinishReasonStop)},
		{name: "LengthFinishWithoutOutputCompletes", parts: unterminated(fantasy.FinishReasonLength)},
		{name: "UnknownFinishWithTextCompletes", parts: textStreamParts("t1", "answer", fantasy.FinishReasonUnknown), wantNonEmp: true},
		{name: "ToolCallsFinishWithToolCallCompletes", parts: []fantasy.StreamPart{{Type: fantasy.StreamPartTypeToolCall, ID: "call-1", ToolCallName: "do_thing", ToolCallInput: "{}"}, {Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls}}, wantNonEmp: true, wantCalls: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			outcome, metrics, err := generate(tc.parts)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Empty(t, outcome.Step.Content)
				c := chaterror.Classify(err)
				require.True(t, c.Retryable)
				require.Equal(t, codersdk.ChatErrorKindGeneric, c.Kind)
				require.Equal(t, "google", c.Provider)
				if tc.wantDetail != "" {
					require.Equal(t, tc.wantDetail, c.Detail)
				}
			} else {
				require.NoError(t, err)
				if tc.wantNonEmp {
					require.NotEmpty(t, outcome.Step.Content)
				} else {
					require.Empty(t, outcome.Step.Content)
				}
				require.Len(t, outcome.ToolCalls, tc.wantCalls)
			}
			retries := promtestutil.ToFloat64(metrics.StreamRetriesTotal.WithLabelValues("google", "test-model", string(codersdk.ChatErrorKindGeneric)))
			require.Equal(t, tc.wantRetries, retries)
		})
	}

	t.Run("LengthFinishResolvesTruncatedToolCalls", func(t *testing.T) {
		t.Parallel()
		reasoning := []fantasy.StreamPart{
			{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"},
			{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "planning"},
			{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"},
		}
		cases := []struct {
			name            string
			maxOutputTokens *int64
			toolParts       []fantasy.StreamPart
			wantError       string
		}{
			{
				name:            "TruncatedToolCall",
				maxOutputTokens: ptr.Ref(int64(8192)),
				toolParts: []fantasy.StreamPart{
					{Type: fantasy.StreamPartTypeToolInputStart, ID: "call-1", ToolCallName: "write_file"},
					{Type: fantasy.StreamPartTypeToolInputDelta, ID: "call-1", Delta: `{"path":"a.txt","content":"abc`},
					{Type: fantasy.StreamPartTypeToolInputEnd, ID: "call-1"},
					{Type: fantasy.StreamPartTypeToolCall, ID: "call-1", ToolCallName: "write_file", ToolCallInput: `{"path":"a.txt","content":"abc`},
				},
				wantError: "This tool call was not executed because the response reached the output token limit (8192 tokens) while writing its input. Split the content into smaller tool calls.",
			},
			{
				name: "DanglingToolInput",
				toolParts: []fantasy.StreamPart{
					{Type: fantasy.StreamPartTypeToolInputStart, ID: "call-1", ToolCallName: "write_file"},
					{Type: fantasy.StreamPartTypeToolInputDelta, ID: "call-1", Delta: `{"path":"a.txt","content":"abc`},
				},
				wantError: "This tool call was not executed because the response reached the output token limit while writing its input. Split the content into smaller tool calls.",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				parts := append(slices.Clone(reasoning), tc.toolParts...)
				parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonLength})
				outcome, err := GenerateAssistant(context.Background(), GenerateAssistantOptions{
					Model:        staticStreamModel("anthropic", "test-model", parts...),
					Messages:     []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")},
					CallTemplate: fantasy.Call{MaxOutputTokens: tc.maxOutputTokens},
				})
				require.NoError(t, err)
				require.Len(t, outcome.Step.Content, 3)
				rc, ok := fantasy.AsContentType[fantasy.ReasoningContent](outcome.Step.Content[0])
				require.True(t, ok)
				require.Equal(t, "planning", rc.Text)
				tcPart, ok := fantasy.AsContentType[fantasy.ToolCallContent](outcome.Step.Content[1])
				require.True(t, ok)
				require.Equal(t, "call-1", tcPart.ToolCallID)
				trPart, ok := fantasy.AsContentType[fantasy.ToolResultContent](outcome.Step.Content[2])
				require.True(t, ok)
				requireToolResultError(t, trPart, tc.wantError)
			})
		}
	})
}

func TestContentFilter(t *testing.T) {
	t.Parallel()

	refusalMeta := func(category, explanation string) fantasy.ProviderMetadata {
		return fantasy.ProviderMetadata{
			fantasyanthropic.Name: &fantasyanthropic.RefusalMetadata{Category: category, Explanation: explanation},
		}
	}

	t.Run("ErrorFormatting", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, provider, wantMsg, wantDetail string
			meta                                fantasy.ProviderMetadata
		}{
			{name: "CategoryVerbatim", provider: "anthropic", meta: refusalMeta("harmful_content", "Blocked."), wantMsg: "Anthropic blocked this response under its content policy (harmful_content).", wantDetail: "Blocked."},
			{name: "NoMetadata", provider: "anthropic", wantMsg: "Anthropic blocked this response under its content policy."},
			{name: "WhitespaceCategory", provider: "anthropic", meta: refusalMeta("   ", ""), wantMsg: "Anthropic blocked this response under its content policy."},
			{name: "UnknownProvider", provider: "", meta: refusalMeta("cyber", ""), wantMsg: "The AI provider blocked this response under its content policy (cyber)."},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				err := contentFilterError(tc.provider, tc.meta)
				require.ErrorIs(t, err, ErrContentFiltered)
				c := chaterror.Classify(err)
				require.Equal(t, codersdk.ChatErrorKindContentFilter, c.Kind)
				require.Equal(t, tc.provider, c.Provider)
				require.False(t, c.Retryable)
				require.Equal(t, tc.wantMsg, c.Message)
				require.Equal(t, tc.wantDetail, c.Detail)
				payload := chaterror.TerminalErrorPayload(c)
				require.NotNil(t, payload)
				require.Equal(t, codersdk.ChatErrorKindContentFilter, payload.Kind)
			})
		}
	})

	t.Run("GenerateAssistant", func(t *testing.T) {
		t.Parallel()
		finishRefusal := fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonContentFilter, ProviderMetadata: refusalMeta("harmful_content", "Blocked.")}
		for _, tc := range []struct {
			name    string
			parts   []fantasy.StreamPart
			wantErr bool
		}{
			{name: "EmptyContentErrors", parts: []fantasy.StreamPart{finishRefusal}, wantErr: true},
			{name: "ReasoningOnlyErrors", parts: []fantasy.StreamPart{{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"}, {Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "plan"}, {Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"}, finishRefusal}, wantErr: true},
			{name: "PartialContentPersisted", parts: textStreamParts("t1", "partial", fantasy.FinishReasonContentFilter)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				outcome, err := GenerateAssistant(context.Background(), GenerateAssistantOptions{
					Model:    staticStreamModel("anthropic", "test-model", tc.parts...),
					Messages: []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")},
				})
				if tc.wantErr {
					require.ErrorIs(t, err, ErrContentFiltered)
					require.Empty(t, outcome.Step.Content)
					c := chaterror.Classify(err)
					require.Equal(t, codersdk.ChatErrorKindContentFilter, c.Kind)
					require.False(t, c.Retryable)
					require.Equal(t, "Blocked.", c.Detail)
				} else {
					require.NoError(t, err)
					require.False(t, errors.Is(err, ErrContentFiltered))
					require.NotEmpty(t, outcome.Step.Content)
				}
			})
		}
	})
}

func TestStreamSilenceGuard(t *testing.T) {
	t.Parallel()

	t.Run("DisarmAndFireRace", func(t *testing.T) {
		t.Parallel()
		for range 128 {
			var cancels atomic.Int32
			guard := newStreamSilenceGuard(quartz.NewReal(), time.Hour, func(err error) {
				if errors.Is(err, errStreamSilenceTimeout) {
					cancels.Add(1)
				}
			})
			start := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); <-start; guard.onTimeout() }()
			go func() { defer wg.Done(); <-start; guard.Disarm() }()
			close(start)
			wg.Wait()
			guard.onTimeout()
			guard.Disarm()
			require.LessOrEqual(t, cancels.Load(), int32(1))
		}
	})

	t.Run("DisarmPreservesPermanentError", func(t *testing.T) {
		t.Parallel()
		attemptCtx, cancelAttempt := context.WithCancelCause(context.Background())
		defer cancelAttempt(nil)
		guard := newStreamSilenceGuard(quartz.NewReal(), time.Hour, cancelAttempt)
		guard.Disarm()
		guard.onTimeout()
		c := chaterror.Classify(classifyStreamSilenceTimeout(attemptCtx, "openai", xerrors.New("invalid model")))
		require.Equal(t, codersdk.ChatErrorKindConfig, c.Kind)
		require.False(t, c.Retryable)
		require.Nil(t, context.Cause(attemptCtx))
	})
}

func TestGenerateAssistant_ErrorsAndMetadata(t *testing.T) {
	t.Parallel()

	t.Run("ProviderContextAndOverride", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, provider, errProvider, errMsg, wantProvider, wantMsg string
			wantKind                                                   codersdk.ChatErrorKind
			wantRetry                                                  bool
		}{
			{name: "DefaultProvider", provider: "openai", errMsg: "upstream returned status 400", wantProvider: "openai", wantMsg: "OpenAI returned an unexpected error."},
			{name: "ErrorProviderOverride", provider: "anthropic", errProvider: "bedrock", errMsg: "upstream returned status 400", wantProvider: "bedrock", wantMsg: "AWS Bedrock returned an unexpected error."},
			{name: "HTTP2Anthropic", provider: "anthropic", errMsg: "http2: client connection force closed via ClientConn.Close", wantProvider: "anthropic", wantKind: codersdk.ChatErrorKindTimeout, wantRetry: true},
			{name: "HTTP2OpenAI", provider: "openai", errMsg: "http2: client connection force closed via ClientConn.Close", wantProvider: "openai", wantKind: codersdk.ChatErrorKindTimeout, wantRetry: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				model := fakeStreamModel(tc.provider, "test-model", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
					return nil, xerrors.New(tc.errMsg)
				})
				_, err := GenerateAssistant(context.Background(), GenerateAssistantOptions{
					Model:         model,
					ErrorProvider: tc.errProvider,
					Messages:      []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")},
				})
				require.Error(t, err)
				c := chaterror.Classify(err)
				require.Equal(t, tc.wantProvider, c.Provider)
				if tc.wantMsg != "" {
					require.Equal(t, tc.wantMsg, c.Message)
				}
				if tc.wantKind != "" {
					require.Equal(t, tc.wantKind, c.Kind)
					require.Equal(t, tc.wantRetry, c.Retryable)
				}
			})
		}
	})

	t.Run("ProviderResponseID", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			finish fantasy.StreamPart
			want   string
		}{
			{name: "anthropic", finish: fantasy.StreamPart{ID: "msg_anthropic"}, want: "msg_anthropic"},
			{name: "openai", finish: fantasy.StreamPart{ProviderMetadata: fantasy.ProviderMetadata{fantasyopenai.Name: &fantasyopenai.ResponsesProviderMetadata{ResponseID: "resp_openai"}}}, want: "resp_openai"},
			{name: "none"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				finish := tc.finish
				finish.Type, finish.FinishReason = fantasy.StreamPartTypeFinish, fantasy.FinishReasonStop
				parts := append(textStreamParts("text", "hi", "")[:3], finish)
				outcome, err := GenerateAssistant(context.Background(), GenerateAssistantOptions{
					Model:    staticStreamModel("fake", "fake-model", parts...),
					Messages: []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")},
				})
				require.NoError(t, err)
				require.Equal(t, tc.want, outcome.Step.ProviderResponseID)
			})
		}
	})

	t.Run("PanicInPublishReleasesAttempt", func(t *testing.T) {
		t.Parallel()
		attemptReleased := make(chan struct{})
		model := fakeStreamModel("openai", "test-model", func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			go func() { <-ctx.Done(); close(attemptReleased) }()
			return streamFromParts(
				fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "boom"},
			), nil
		})
		require.PanicsWithValue(t, "publish panic", func() {
			_, _ = GenerateAssistant(context.Background(), GenerateAssistantOptions{
				Model: model,
				PublishMessagePart: func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {
					panic("publish panic")
				},
			})
		})
		select {
		case <-attemptReleased:
		case <-time.After(time.Second):
			t.Fatal("attempt context was not released after panic")
		}
	})
}

func TestGenerateAssistant_StreamSilenceTimeout(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		streamFn  func(continueCh chan struct{}) func(context.Context, fantasy.Call) (fantasy.StreamResponse, error)
		advance   bool
		wantErr   bool
		wantKind  codersdk.ChatErrorKind
		wantRetry bool
	}{
		{
			name:    "timeout while opening stream",
			advance: true,
			wantErr: true,
			streamFn: func(chan struct{}) func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				}
			},
		},
		{
			name:      "timeout before first part",
			advance:   true,
			wantErr:   true,
			wantKind:  codersdk.ChatErrorKindStreamSilenceTimeout,
			wantRetry: true,
			streamFn: func(chan struct{}) func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
					return func(yield func(fantasy.StreamPart) bool) {
						<-ctx.Done()
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: ctx.Err()})
					}, nil
				}
			},
		},
		{
			name: "first part disarms timeout",
			streamFn: func(continueCh chan struct{}) func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
					return func(yield func(fantasy.StreamPart) bool) {
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"}) {
							return
						}
						select {
						case <-continueCh:
						case <-ctx.Done():
							yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: ctx.Err()})
							return
						}
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "done"})
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
					}, nil
				}
			},
		},
		{
			name:     "silent stream close after timeout",
			advance:  true,
			wantErr:  true,
			wantKind: codersdk.ChatErrorKindStreamSilenceTimeout,
			streamFn: func(chan struct{}) func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
					return func(func(fantasy.StreamPart) bool) { <-ctx.Done() }, nil
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			clock := quartz.NewMock(t)
			trap := clock.Trap().AfterFunc(streamSilenceGuardTimerTag)
			defer trap.Close()
			var calls atomic.Int32
			continueCh := make(chan struct{})
			fn := tc.streamFn(continueCh)
			model := fakeStreamModel("openai", "test-model", func(c context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
				calls.Add(1)
				return fn(c, call)
			})
			done := make(chan error, 1)
			go func() {
				_, err := GenerateAssistant(context.Background(), GenerateAssistantOptions{
					Model:                model,
					Clock:                clock,
					StreamSilenceTimeout: 5 * time.Millisecond,
				})
				done <- err
			}()
			trap.MustWait(ctx).MustRelease(ctx)
			if tc.advance {
				_, waiter := clock.AdvanceNext()
				waiter.MustWait(ctx)
			} else {
				close(continueCh)
			}
			err := <-done
			require.Equal(t, int32(1), calls.Load())
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			if tc.wantKind != "" {
				c := chaterror.Classify(err)
				require.Equal(t, tc.wantKind, c.Kind)
				require.Equal(t, "openai", c.Provider)
				if tc.wantRetry {
					require.True(t, c.Retryable)
				}
			}
		})
	}
}

func TestPromptCaching(t *testing.T) {
	t.Parallel()

	t.Run("StrategySelection", func(t *testing.T) {
		t.Parallel()
		classify := func(strategy promptCachingStrategy) string {
			if strategy == nil {
				return "none"
			}
			prompt := []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hello")}
			strategy(prompt)
			if prompt[0].ProviderOptions[fantasyanthropic.Name] != nil {
				return "anthropic"
			}
			if prompt[0].Content[0].Options()[fantasyopenaicompat.Name] != nil {
				return "openai-compat"
			}
			return "none"
		}
		for _, tc := range []struct{ provider, model, want string }{
			{"anthropic", "claude-sonnet-4-5", "anthropic"},
			{"openrouter", "anthropic/claude-haiku-4.5", "anthropic"},
			{"vercel", "anthropic/claude-haiku-4.5", "anthropic"},
			{"openrouter", "openai/gpt-5-mini", "none"},
			{"openai-compat", "anthropic/claude-haiku-4.5", "openai-compat"},
			{"openai-compat", "claude-opus-4-6", "openai-compat"},
			{"openai-compat", "openai/gpt-5-mini", "none"},
			{"openai", "anthropic/claude-haiku-4.5", "none"},
			{"google", "gemini-2.5-flash", "none"},
		} {
			model := &chattest.FakeModel{ProviderName: tc.provider, ModelName: tc.model}
			require.Equal(t, tc.want, classify(promptCachingStrategyFor(model, tc.model)), "%s/%s", tc.provider, tc.model)
		}
		require.Nil(t, promptCachingStrategyFor(nil, "claude-opus-4-6"))
	})

	markerIndexes := func(msg fantasy.Message) []int {
		var marked []int
		for j, part := range msg.Content {
			if part.Options()[fantasyopenaicompat.Name] != nil {
				marked = append(marked, j)
			}
		}
		return marked
	}

	t.Run("OpenAICompatMarkersAndImmutability", func(t *testing.T) {
		t.Parallel()
		toolCall := fantasy.ToolCallPart{ToolCallID: "call-1", ToolName: "read_file", Input: "{}"}
		toolResult := fantasy.Message{
			Role:    fantasy.MessageRoleTool,
			Content: []fantasy.MessagePart{fantasy.ToolResultPart{ToolCallID: "call-1", Output: fantasy.ToolResultOutputContentText{Text: "file body"}}},
		}
		prompt := []fantasy.Message{
			textMessage(fantasy.MessageRoleSystem, "sys-1"),
			{Role: fantasy.MessageRoleSystem, Content: []fantasy.MessagePart{
				fantasy.TextPart{Text: "sys-2a"},
				fantasy.TextPart{Text: "sys-2b"},
				fantasy.TextPart{Text: "   "},
			}},
			textMessage(fantasy.MessageRoleUser, "first question"),
			textMessage(fantasy.MessageRoleAssistant, "first answer"),
			textMessage(fantasy.MessageRoleUser, "second question"),
			{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{toolCall}},
			toolResult,
		}
		addOpenAICompatPromptCaching(prompt)
		require.Empty(t, markerIndexes(prompt[0]))
		require.Equal(t, []int{1}, markerIndexes(prompt[1]))
		require.Empty(t, markerIndexes(prompt[2]))
		require.Equal(t, []int{0}, markerIndexes(prompt[3]))
		require.Equal(t, []int{0}, markerIndexes(prompt[4]))
		require.Empty(t, markerIndexes(prompt[5]))
		require.Empty(t, markerIndexes(prompt[6]))
		for _, msg := range prompt {
			require.Nil(t, msg.ProviderOptions[fantasyopenaicompat.Name])
		}
		marker, ok := prompt[4].Content[0].Options()[fantasyopenaicompat.Name].(*fantasyopenaicompat.ContentExtraFields)
		require.True(t, ok)
		require.Equal(t, map[string]any{"cache_control": map[string]string{"type": "ephemeral"}}, marker.Fields)

		// Markers follow the tail as conversation grows, without mutating canonical messages.
		canonical := []fantasy.Message{
			textMessage(fantasy.MessageRoleSystem, "sys"),
			{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{
				Text:            "q1",
				ProviderOptions: fantasy.ProviderOptions{fantasyopenaicompat.Name: &fantasyopenaicompat.ContentExtraFields{Fields: map[string]any{"stale": true}}},
			}}},
			textMessage(fantasy.MessageRoleAssistant, "a1"),
		}
		first := slices.Clone(canonical)
		addOpenAICompatPromptCaching(first)
		require.Equal(t, []int{0}, markerIndexes(first[1]))
		require.Equal(t, []int{0}, markerIndexes(first[2]))
		require.Empty(t, markerIndexes(canonical[0]))
		stale := canonical[1].Content[0].Options()[fantasyopenaicompat.Name].(*fantasyopenaicompat.ContentExtraFields)
		require.Equal(t, map[string]any{"stale": true}, stale.Fields)

		canonical = append(canonical, textMessage(fantasy.MessageRoleUser, "q2"), textMessage(fantasy.MessageRoleAssistant, "a2"))
		second := slices.Clone(canonical)
		addOpenAICompatPromptCaching(second)
		require.Equal(t, []int{0}, markerIndexes(second[0]))
		require.Equal(t, []int{0}, markerIndexes(second[3]))
		require.Equal(t, []int{0}, markerIndexes(second[4]))
	})
}

type testProviderData struct{ data map[string]any }

func (*testProviderData) Options()                       {}
func (d *testProviderData) MarshalJSON() ([]byte, error) { return json.Marshal(d.data) }
func (d *testProviderData) UnmarshalJSON(b []byte) error { return json.Unmarshal(b, &d.data) }

func TestContextLimitExtraction(t *testing.T) {
	t.Parallel()

	t.Run("IsContextLimitKey", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			key  string
			want bool
		}{
			{"context_limit", true},
			{"context_window", true},
			{"context_length", true},
			{"max_context", true},
			{"max_context_tokens", true},
			{"max_input_tokens", true},
			{"max_input_token", true},
			{"input_token_limit", true},
			{"Context-Window", true},
			{"MAX_CONTEXT_TOKENS", true},
			{"contextLimit", true},
			{"modelContextLimit", true},
			{"model_context_limit", true},
			{"context_window_size", true},
			{"context_length_max", true},
			{"context2limit", true},
			{"max_context_", true},
			{"max_context_version", false},
			{"context_tokens_used", false},
			{"context_length_used", false},
			{"context_window_used", false},
			{"context_id", false},
			{"", false},
			{"model_name", false},
			{"rate_limit", false},
			{"max_tokens", false},
			{"context", false},
		} {
			require.Equal(t, tc.want, isContextLimitKey(tc.key), "key=%q", tc.key)
		}
		require.Equal(t, "123", normalizeMetadataKey("123"))
		require.Empty(t, metadataKeyWords(""))
	})

	t.Run("ExtractContextLimit", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			metadata  fantasy.ProviderMetadata
			wantValid bool
			want      int64
		}{
			{
				name:      "FlatAndNestedAndArrayTakesMax",
				metadata:  fantasy.ProviderMetadata{"a": &testProviderData{data: map[string]any{"context_limit": float64(50000), "models": []any{map[string]any{"context_window": " 128000 "}}}}, "b": &testProviderData{data: map[string]any{"info": map[string]any{"max_context_tokens": float64(200000)}}}},
				wantValid: true,
				want:      200000,
			},
			{
				name:      "InvalidAndNonPositiveValuesIgnored",
				metadata:  fantasy.ProviderMetadata{"p": &testProviderData{data: map[string]any{"context_limit": float64(128000.5), "context_window": float64(0), "context_length": float64(-1), "max_context": "not-a-num", "max_context_tokens": "", "max_input_tokens": "0", "max_input_token": "-5", "input_token_limit": true, "model_context_limit": nil, "context_window_size": []int{1}, "context_tokens_used": float64(64000)}}},
				wantValid: false,
			},
			{name: "NilMetadata", metadata: nil},
			{name: "EmptyMetadata", metadata: fantasy.ProviderMetadata{}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got := extractContextLimit(tc.metadata)
				assert.Equal(t, tc.wantValid, got.Valid)
				assert.Equal(t, tc.want, got.Int64)
			})
		}
		_, ok := findContextLimitValue(nil)
		require.False(t, ok)
		_, ok = findContextLimitValue("scalar")
		require.False(t, ok)
	})
}
