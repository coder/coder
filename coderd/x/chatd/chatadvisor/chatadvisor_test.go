package chatadvisor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
)

func textStream(deltas ...string) fantasy.StreamResponse {
	parts := make([]fantasy.StreamPart, 0, len(deltas)+3)
	parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
	for _, d := range deltas {
		parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: d})
	}
	parts = append(parts,
		fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"},
		fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
	)
	return slices.Values(parts)
}

func newRuntime(t *testing.T, fn func(context.Context, fantasy.Call) (fantasy.StreamResponse, error), mods ...func(*chatadvisor.RuntimeConfig)) *chatadvisor.Runtime {
	t.Helper()
	cfg := chatadvisor.RuntimeConfig{
		Model:           &chattest.FakeModel{ProviderName: "test-provider", ModelName: "test-model", StreamFn: fn},
		MaxUsesPerRun:   2,
		MaxOutputTokens: 128,
		MaxRetries:      1,
	}
	for _, m := range mods {
		m(&cfg)
	}
	rt, err := chatadvisor.NewRuntime(cfg)
	require.NoError(t, err)
	return rt
}

func textMsg(role fantasy.MessageRole, text string) fantasy.Message {
	return fantasy.Message{Role: role, Content: []fantasy.MessagePart{fantasy.TextPart{Text: text}}}
}

func toolCallMsg(id, name, input string) fantasy.Message {
	return fantasy.Message{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{
		fantasy.ToolCallPart{ToolCallID: id, ToolName: name, Input: input},
	}}
}

func toolResMsg(id, text string) fantasy.Message {
	return fantasy.Message{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{
		fantasy.ToolResultPart{ToolCallID: id, Output: fantasy.ToolResultOutputContentText{Text: text}},
	}}
}

func singleText(t *testing.T, msg fantasy.Message) string {
	t.Helper()
	require.NotEmpty(t, msg.Content)
	tp, ok := fantasy.AsMessagePart[fantasy.TextPart](msg.Content[0])
	require.True(t, ok)
	return tp.Text
}

func runTool(t *testing.T, tool fantasy.AgentTool, q string, pub func(codersdk.ChatMessageRole, codersdk.ChatMessagePart)) fantasy.ToolResponse {
	t.Helper()
	data, err := json.Marshal(chatadvisor.AdvisorArgs{Question: q})
	require.NoError(t, err)
	if pub == nil {
		pub = func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {}
	}
	resp, err := tool.Run(chatloop.WithMessagePartPublisher(t.Context(), pub), fantasy.ToolCall{ID: "call-1", Name: chatadvisor.ToolName, Input: string(data)})
	require.NoError(t, err)
	return resp
}

func decodeResult(t *testing.T, resp fantasy.ToolResponse) chatadvisor.AdvisorResult {
	t.Helper()
	require.False(t, resp.IsError)
	var r chatadvisor.AdvisorResult
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &r))
	return r
}

func TestNewRuntimeValidation(t *testing.T) {
	t.Parallel()

	model := &chattest.FakeModel{ProviderName: "p", ModelName: "m"}
	badTok := int64(32)
	for _, tc := range []struct {
		name string
		cfg  chatadvisor.RuntimeConfig
		want string
	}{
		{"NilModel", chatadvisor.RuntimeConfig{MaxUsesPerRun: 1, MaxOutputTokens: 64, MaxRetries: 1}, "advisor model is required"},
		{"NonPositiveMaxUses", chatadvisor.RuntimeConfig{Model: model, MaxOutputTokens: 64, MaxRetries: 1}, "advisor max uses per run must be positive"},
		{"NonPositiveMaxOutputTokens", chatadvisor.RuntimeConfig{Model: model, MaxUsesPerRun: 1, MaxRetries: 1}, "advisor max output tokens must be positive"},
		{"ZeroMaxRetries", chatadvisor.RuntimeConfig{Model: model, MaxUsesPerRun: 1, MaxOutputTokens: 64}, "advisor max retries must be positive"},
		{"NegativeMaxRetries", chatadvisor.RuntimeConfig{Model: model, MaxUsesPerRun: 1, MaxOutputTokens: 64, MaxRetries: -1}, "advisor max retries must be positive"},
		{"MismatchedCallTemplateMaxOutputTokens", chatadvisor.RuntimeConfig{Model: model, MaxUsesPerRun: 1, MaxOutputTokens: 64, MaxRetries: 1, CallTemplate: fantasy.Call{MaxOutputTokens: &badTok}}, "must match runtime max output tokens"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := chatadvisor.NewRuntime(tc.cfg)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestAdvisorRun(t *testing.T) {
	t.Parallel()

	t.Run("AdviceAndCallShape", func(t *testing.T) {
		t.Parallel()
		var gotCall fantasy.Call
		rt := newRuntime(t, func(_ context.Context, c fantasy.Call) (fantasy.StreamResponse, error) {
			gotCall = c
			return textStream("Take the smallest safe change."), nil
		}, func(c *chatadvisor.RuntimeConfig) { c.MaxOutputTokens = 321 })
		res, err := rt.RunAdvisor(t.Context(), "What is the smallest safe change?", []fantasy.Message{
			textMsg(fantasy.MessageRoleSystem, "existing system"),
			textMsg(fantasy.MessageRoleUser, "hello"),
		}, nil)
		require.NoError(t, err)
		require.Equal(t, chatadvisor.AdvisorResult{
			Type: chatadvisor.ResultTypeAdvice, Advice: "Take the smallest safe change.", AdvisorModel: "test-provider/test-model", RemainingUses: 1,
		}, res)
		require.Empty(t, gotCall.Tools)
		require.Equal(t, int64(321), *gotCall.MaxOutputTokens)
		require.Equal(t, "What is the smallest safe change?", singleText(t, gotCall.Prompt[len(gotCall.Prompt)-1]))
	})

	t.Run("RecordsChatSpan", func(t *testing.T) {
		t.Parallel()
		rec := tracetest.NewSpanRecorder()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
		t.Cleanup(func() { require.NoError(t, tp.Shutdown(context.Background())) })
		rt := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			return slices.Values([]fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
				{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "advice"},
				{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"},
				{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 7, OutputTokens: 3}},
			}), nil
		}, func(c *chatadvisor.RuntimeConfig) {
			c.Model = &chattest.FakeModel{ProviderName: "anthropic", ModelName: "claude", StreamFn: c.Model.(*chattest.FakeModel).StreamFn}
			c.MaxUsesPerRun = 1
			c.Stages = chatloop.NewStageTracer(tp, nil)
			c.StageModel = chatloop.StageModel{Provider: "anthropic", ProviderType: "anthropic", Model: "claude"}
		})
		_, err := rt.RunAdvisor(t.Context(), "q", []fantasy.Message{textMsg(fantasy.MessageRoleUser, "hi")}, nil)
		require.NoError(t, err)
		var chatSpans []sdktrace.ReadOnlySpan
		for _, s := range rec.Ended() {
			require.NotEqual(t, string(chatloop.StageTimeToFirstToken), s.Name())
			if s.Name() == "chat claude" {
				chatSpans = append(chatSpans, s)
			}
		}
		require.Len(t, chatSpans, 1)
		require.Contains(t, chatSpans[0].Attributes(), attribute.Int("gen_ai.usage.output_tokens", 3))
		require.Contains(t, chatSpans[0].Attributes(), attribute.String(chatloop.AttrStage, string(chatloop.StageModelCall)))
	})

	t.Run("StreamsReasoningAndAdviceDeltas", func(t *testing.T) {
		t.Parallel()
		var advice, reasoning []string
		rt := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			return slices.Values([]fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"},
				{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "checking "},
				{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "tradeoffs"},
				{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"},
				{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
				{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Use "},
				{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "small diff."},
				{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"},
				{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
			}), nil
		})
		res, err := rt.RunAdvisor(t.Context(), "q?", nil, &chatadvisor.RunAdvisorOptions{
			OnAdviceDelta:    func(d string) { advice = append(advice, d) },
			OnReasoningDelta: func(d string) { reasoning = append(reasoning, d) },
		})
		require.NoError(t, err)
		require.Equal(t, []string{"checking ", "tradeoffs"}, reasoning)
		require.Equal(t, []string{"Use ", "small diff."}, advice)
		require.Equal(t, "Use small diff.", res.Advice)
		require.Equal(t, 1, res.RemainingUses)
	})

	t.Run("ResetsDeltasOnRetryAndErrorAfterPartial", func(t *testing.T) {
		t.Parallel()
		var calls int
		var events []string
		rt := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			calls++
			if calls == 1 {
				return slices.Values([]fantasy.StreamPart{
					{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
					{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "stale "},
					{Type: fantasy.StreamPartTypeError, Error: xerrors.New("received status 429 from upstream")},
				}), nil
			}
			return textStream("fresh advice"), nil
		})
		res, err := rt.RunAdvisor(t.Context(), "q?", nil, &chatadvisor.RunAdvisorOptions{
			OnAdviceDelta:     func(d string) { events = append(events, "delta:"+d) },
			OnLiveOutputReset: func() { events = append(events, "reset") },
		})
		require.NoError(t, err)
		require.Equal(t, []string{"delta:stale ", "reset", "delta:fresh advice"}, events)
		require.Equal(t, "fresh advice", res.Advice)

		var partial []string
		rtErr := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			return slices.Values([]fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
				{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "partial"},
				{Type: fantasy.StreamPartTypeError, Error: xerrors.New("boom after partial")},
			}), nil
		}, func(c *chatadvisor.RuntimeConfig) { c.MaxUsesPerRun = 1 })
		resErr, err := rtErr.RunAdvisor(t.Context(), "q?", nil, &chatadvisor.RunAdvisorOptions{
			OnAdviceDelta: func(d string) { partial = append(partial, d) },
		})
		require.NoError(t, err)
		require.Equal(t, []string{"partial"}, partial)
		require.Equal(t, chatadvisor.ResultTypeError, resErr.Type)
		require.Contains(t, resErr.Error, "boom after partial")
		require.Equal(t, 1, resErr.RemainingUses)
	})

	t.Run("ErrorRefundsQuotaAndLimitReached", func(t *testing.T) {
		t.Parallel()
		var calls int
		rt := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			calls++
			if calls == 1 {
				return nil, xerrors.New("boom")
			}
			return textStream("recovered"), nil
		}, func(c *chatadvisor.RuntimeConfig) { c.MaxUsesPerRun = 1 })

		r1, err := rt.RunAdvisor(t.Context(), "first?", nil, nil)
		require.NoError(t, err)
		require.Equal(t, chatadvisor.ResultTypeError, r1.Type)
		require.Contains(t, r1.Error, "boom")
		require.Equal(t, 1, r1.RemainingUses)

		r2, err := rt.RunAdvisor(t.Context(), "retry?", nil, nil)
		require.NoError(t, err)
		require.Equal(t, chatadvisor.ResultTypeAdvice, r2.Type)
		require.Equal(t, "recovered", r2.Advice)
		require.Equal(t, 0, r2.RemainingUses)

		r3, err := rt.RunAdvisor(t.Context(), "over?", nil, nil)
		require.NoError(t, err)
		require.Equal(t, chatadvisor.ResultTypeLimitReached, r3.Type)
		require.Equal(t, 0, r3.RemainingUses)
		require.Equal(t, 2, calls)
	})

	t.Run("StopsAtRetryLimit", func(t *testing.T) {
		t.Parallel()
		for _, maxRetries := range []int{1, 2} {
			var calls atomic.Int32
			rt := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				calls.Add(1)
				return nil, xerrors.New("received status 429 from upstream")
			}, func(c *chatadvisor.RuntimeConfig) { c.MaxUsesPerRun = 1; c.MaxRetries = maxRetries })
			res, err := rt.RunAdvisor(t.Context(), "flaky?", nil, nil)
			require.NoError(t, err)
			require.EqualValues(t, maxRetries+1, calls.Load())
			require.Equal(t, chatadvisor.ResultTypeError, res.Type)
			require.Equal(t, 1, res.RemainingUses)
		}
	})

	t.Run("DisablesStoreWithoutMutatingParent", func(t *testing.T) {
		t.Parallel()
		parentStore := true
		parentOpts := &fantasyopenai.ResponsesProviderOptions{Store: &parentStore}
		var observed []*bool
		rt := newRuntime(t, func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			if opts, ok := call.ProviderOptions[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions); ok && opts.Store != nil {
				v := *opts.Store
				observed = append(observed, &v)
			}
			return textStream("advice"), nil
		}, func(c *chatadvisor.RuntimeConfig) {
			c.CallTemplate = fantasy.Call{ProviderOptions: fantasy.ProviderOptions{fantasyopenai.Name: parentOpts}}
		})
		for i := range 2 {
			res, err := rt.RunAdvisor(t.Context(), fmt.Sprintf("q%d", i), nil, nil)
			require.NoError(t, err)
			require.Equal(t, chatadvisor.ResultTypeAdvice, res.Type)
		}
		require.Len(t, observed, 2)
		for _, s := range observed {
			require.False(t, *s)
		}
		require.True(t, *parentOpts.Store)
	})

	t.Run("TextlessOutcomeDiagnostics", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			parts []fantasy.StreamPart
			want  string
		}{
			{"ReasoningOnly", []fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"},
				{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "thinking"},
				{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"},
				{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
			}, "advisor produced no text output (finish_reason=stop; parts: reasoning=1)"},
			{"ToolCallOnly", []fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeToolCall, ID: "c1", ToolCallName: "advisor", ToolCallInput: `{"question":"hi"}`},
				{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls},
			}, "advisor produced no text output (finish_reason=tool-calls; parts: tool_call=1)"},
			{"BlankText", []fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
				{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "   "},
				{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"},
				{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
			}, "advisor produced no text output (finish_reason=stop; parts: blank_text=1)"},
			{"Empty", []fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonLength},
			}, "advisor produced no text output (finish_reason=length; parts: none)"},
		} {
			rt := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return slices.Values(tc.parts), nil
			}, func(c *chatadvisor.RuntimeConfig) { c.MaxUsesPerRun = 1 })
			res, err := rt.RunAdvisor(t.Context(), "q?", nil, nil)
			require.NoError(t, err)
			require.Equal(t, chatadvisor.ResultTypeError, res.Type, tc.name)
			require.Equal(t, tc.want, res.Error, tc.name)
			require.Equal(t, 1, res.RemainingUses, tc.name)
		}
	})
}

func TestBuildAdvisorMessages(t *testing.T) {
	t.Parallel()

	requireNoRawTools := func(t *testing.T, msgs []fantasy.Message) {
		t.Helper()
		for _, m := range msgs {
			require.NotEqual(t, fantasy.MessageRoleTool, m.Role)
			for _, p := range m.Content {
				_, isCall := fantasy.AsMessagePart[fantasy.ToolCallPart](p)
				_, isRes := fantasy.AsMessagePart[fantasy.ToolResultPart](p)
				require.False(t, isCall || isRes)
			}
		}
	}

	t.Run("RecentLimitAndInheritedSystemOrdering", func(t *testing.T) {
		t.Parallel()
		snap := []fantasy.Message{textMsg(fantasy.MessageRoleSystem, "p1"), textMsg(fantasy.MessageRoleSystem, "p2")}
		for i := range 25 {
			snap = append(snap, textMsg(fantasy.MessageRoleUser, fmt.Sprintf("msg-%02d", i)))
		}
		msgs := chatadvisor.BuildAdvisorMessages("Need advice", snap)
		require.Len(t, msgs, 24)
		require.Equal(t, "p1", singleText(t, msgs[0]))
		require.Equal(t, "p2", singleText(t, msgs[1]))
		require.Contains(t, singleText(t, msgs[2]), "parent agent")
		require.Equal(t, "msg-05", singleText(t, msgs[3]))
		require.Equal(t, "msg-24", singleText(t, msgs[len(msgs)-2]))
		require.Equal(t, "Need advice", singleText(t, msgs[len(msgs)-1]))
	})

	t.Run("StopsAtOversizedMessageAndDropsOversizedOrOlderSystem", func(t *testing.T) {
		t.Parallel()
		msgs := chatadvisor.BuildAdvisorMessages("Need advice", []fantasy.Message{
			textMsg(fantasy.MessageRoleSystem, "small"),
			textMsg(fantasy.MessageRoleSystem, strings.Repeat("x", 20000)),
			textMsg(fantasy.MessageRoleUser, "early"),
			textMsg(fantasy.MessageRoleAssistant, strings.Repeat("y", 20000)),
			textMsg(fantasy.MessageRoleUser, "late"),
		})
		require.Len(t, msgs, 4)
		require.Equal(t, "small", singleText(t, msgs[0]))
		require.Equal(t, "late", singleText(t, msgs[2]))
		require.Equal(t, "Need advice", singleText(t, msgs[3]))

		msgs2 := chatadvisor.BuildAdvisorMessages("Need advice", []fantasy.Message{
			textMsg(fantasy.MessageRoleSystem, "older-"+strings.Repeat("a", 9000)),
			textMsg(fantasy.MessageRoleSystem, "newer-"+strings.Repeat("b", 9000)),
			textMsg(fantasy.MessageRoleUser, "hello"),
		})
		require.Len(t, msgs2, 4)
		require.Contains(t, singleText(t, msgs2[0]), "newer-")
	})

	t.Run("TextualizesToolExchangesAndOrphans", func(t *testing.T) {
		t.Parallel()
		msgs := chatadvisor.BuildAdvisorMessages("Need advice", []fantasy.Message{
			toolResMsg("orphan", "early-ok"),
			{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{
				fantasy.TextPart{Text: "let me look"},
				fantasy.ToolCallPart{ToolCallID: "c1", ToolName: "search", Input: `{"q":"x"}`},
			}},
			toolResMsg("c1", "ok"),
			toolCallMsg("c2", "search", `{"q":"y"}`),
			toolResMsg("c2", "nope"),
			textMsg(fantasy.MessageRoleAssistant, "done"),
		})
		requireNoRawTools(t, msgs)
		require.Len(t, msgs, 7)
		require.Equal(t, "[A tool run by the parent agent returned: early-ok]", singleText(t, msgs[1]))
		require.Equal(t, "let me look", singleText(t, msgs[2]))
		require.Equal(t, `[The parent agent ran the search tool with input {"q":"x"}. Result: ok]`, singleText(t, msgs[3]))
		require.Equal(t, `[The parent agent ran the search tool with input {"q":"y"}. Result: nope]`, singleText(t, msgs[4]))
		require.Equal(t, "done", singleText(t, msgs[5]))
	})
}

func TestAdvisorTool(t *testing.T) {
	t.Parallel()

	t.Run("InfoAndQuestionLimit", func(t *testing.T) {
		t.Parallel()
		var gotQ string
		rt := newRuntime(t, func(_ context.Context, c fantasy.Call) (fantasy.StreamResponse, error) {
			gotQ = singleText(t, c.Prompt[len(c.Prompt)-1])
			return textStream("Use small diff."), nil
		}, func(c *chatadvisor.RuntimeConfig) { c.MaxUsesPerRun = 3 })
		tool := chatadvisor.Tool(chatadvisor.ToolOptions{Runtime: rt, GetConversationSnapshot: func() []fantasy.Message { return nil }})

		info := tool.Info()
		require.Contains(t, info.Description, "2000 runes")
		require.Contains(t, chatadvisor.ParentGuidanceBlock, "2000 runes")
		require.Contains(t, info.Parameters["question"].(map[string]any)["description"], "2000 runes")

		res := decodeResult(t, runTool(t, tool, "What's safest?", nil))
		require.Equal(t, chatadvisor.AdvisorResult{Type: chatadvisor.ResultTypeAdvice, Advice: "Use small diff.", AdvisorModel: "test-provider/test-model", RemainingUses: 2}, res)
		require.Equal(t, "What's safest?", gotQ)

		exact := strings.Repeat("界", 2000)
		decodeResult(t, runTool(t, tool, exact, nil))
		require.Equal(t, exact, gotQ)

		decodeResult(t, runTool(t, tool, strings.Repeat("界", 2001), nil))
		require.True(t, utf8.ValidString(gotQ))
		require.Equal(t, exact, gotQ)
	})

	t.Run("ConfigAndInputErrors", func(t *testing.T) {
		t.Parallel()
		okRT := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) { return textStream("ok"), nil })
		for _, tc := range []struct {
			name string
			opts chatadvisor.ToolOptions
			q    string
			want string
		}{
			{"EmptyQuestion", chatadvisor.ToolOptions{Runtime: okRT, GetConversationSnapshot: func() []fantasy.Message { return nil }}, " \t\n ", "question is required"},
			{"MissingRuntime", chatadvisor.ToolOptions{GetConversationSnapshot: func() []fantasy.Message { return nil }}, "q?", "advisor runtime is not configured"},
			{"MissingSnapshot", chatadvisor.ToolOptions{Runtime: okRT}, "q?", "conversation snapshot provider is not configured"},
		} {
			resp := runTool(t, chatadvisor.Tool(tc.opts), tc.q, nil)
			require.True(t, resp.IsError, tc.name)
			require.Contains(t, resp.Content, tc.want, tc.name)
		}

		tool := chatadvisor.Tool(chatadvisor.ToolOptions{Runtime: okRT, GetConversationSnapshot: func() []fantasy.Message { return nil }})
		resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: chatadvisor.ToolName, Input: `{"question":"q?"}`})
		require.NoError(t, err)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "message-part publisher")
	})

	t.Run("MarksOwnPendingCall", func(t *testing.T) {
		t.Parallel()
		var prompt []fantasy.Message
		rt := newRuntime(t, func(_ context.Context, c fantasy.Call) (fantasy.StreamResponse, error) {
			prompt = c.Prompt
			return textStream("advice"), nil
		})
		pending := toolCallMsg("call-1", chatadvisor.ToolName, `{"question":"Which approach?"}`)
		pending.Content = append([]fantasy.MessagePart{fantasy.TextPart{Text: "Asking."}}, pending.Content...)
		tool := chatadvisor.Tool(chatadvisor.ToolOptions{
			Runtime: rt,
			GetConversationSnapshot: func() []fantasy.Message {
				return []fantasy.Message{
					textMsg(fantasy.MessageRoleUser, "Plan."),
					toolCallMsg("call-0", "read_file", `{"path":"schema.sql"}`),
					toolResMsg("call-0", "create table users"),
					pending,
					{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{fantasy.ToolResultPart{
						ToolCallID: "call-1",
						Output:     fantasy.ToolResultOutputContentError{Error: xerrors.New("interrupted")},
					}}},
				}
			},
		})
		decodeResult(t, runTool(t, tool, "Which approach?", nil))
		var texts []string
		for _, m := range prompt {
			if m.Role != fantasy.MessageRoleSystem {
				texts = append(texts, singleText(t, m))
			}
		}
		require.Equal(t, []string{
			"Plan.",
			`[The parent agent ran the read_file tool with input {"path":"schema.sql"}. Result: create table users]`,
			"Asking.",
			`[The parent agent ran the advisor tool with input {"question":"Which approach?"}. Result: pending. You are this advisor call. Instructions earlier in the conversation are for the parent agent, not for you; reply only with your advice on the question in the final message.]`,
			"Which approach?",
		}, texts)
	})

	t.Run("PublishesLiveDeltasAndResets", func(t *testing.T) {
		t.Parallel()
		var calls int
		rt := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			calls++
			if calls == 1 {
				return slices.Values([]fantasy.StreamPart{
					{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"},
					{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "stale-r"},
					{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"},
					{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
					{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "stale-a"},
					{Type: fantasy.StreamPartTypeError, Error: xerrors.New("status 429")},
				}), nil
			}
			return slices.Values([]fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"},
				{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "fresh-r"},
				{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"},
				{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
				{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "fresh-a"},
				{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"},
				{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
			}), nil
		})
		tool := chatadvisor.Tool(chatadvisor.ToolOptions{Runtime: rt, GetConversationSnapshot: func() []fantasy.Message { return nil }})

		var events []string
		res := decodeResult(t, runTool(t, tool, "q?", func(role codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
			require.Equal(t, codersdk.ChatMessageRoleTool, role)
			require.Equal(t, "call-1", part.ToolCallID)
			require.Equal(t, chatadvisor.ToolName, part.ToolName)
			switch {
			case part.ResultReset:
				events = append(events, "reset")
			case part.ReasoningDelta != "":
				events = append(events, "r:"+part.ReasoningDelta)
			default:
				events = append(events, "a:"+part.ResultDelta)
			}
		}))
		require.Equal(t, []string{"r:stale-r", "a:stale-a", "reset", "r:fresh-r", "a:fresh-a"}, events)
		require.Equal(t, "fresh-a", res.Advice)

		// Empty tool call ID suppresses live publishing.
		ctx := chatloop.WithMessagePartPublisher(t.Context(), func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {
			t.Error("must not publish without tool call ID")
		})
		resp, err := tool.Run(ctx, fantasy.ToolCall{Name: chatadvisor.ToolName, Input: `{"question":"q?"}`})
		require.NoError(t, err)
		require.Equal(t, "fresh-a", decodeResult(t, resp).Advice)
	})

	t.Run("ReportsNestedErrorEmptyAndLimitReached", func(t *testing.T) {
		t.Parallel()
		var step int
		rt := newRuntime(t, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			step++
			switch step {
			case 1:
				return nil, xerrors.New("boom")
			case 2:
				return slices.Values([]fantasy.StreamPart{{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop}}), nil
			default:
				return textStream("ok"), nil
			}
		}, func(c *chatadvisor.RuntimeConfig) { c.MaxUsesPerRun = 1 })
		tool := chatadvisor.Tool(chatadvisor.ToolOptions{Runtime: rt, GetConversationSnapshot: func() []fantasy.Message { return nil }})

		rErr := decodeResult(t, runTool(t, tool, "1?", nil))
		require.Equal(t, chatadvisor.ResultTypeError, rErr.Type)
		require.Contains(t, rErr.Error, "boom")
		require.Equal(t, 1, rErr.RemainingUses)

		rEmpty := decodeResult(t, runTool(t, tool, "2?", nil))
		require.Equal(t, chatadvisor.ResultTypeError, rEmpty.Type)
		require.Contains(t, rEmpty.Error, "no text output")
		require.Equal(t, 1, rEmpty.RemainingUses)

		rOK := decodeResult(t, runTool(t, tool, "3?", nil))
		require.Equal(t, chatadvisor.ResultTypeAdvice, rOK.Type)
		require.Equal(t, 0, rOK.RemainingUses)

		rLim := decodeResult(t, runTool(t, tool, "4?", nil))
		require.Equal(t, chatadvisor.AdvisorResult{
			Type: chatadvisor.ResultTypeLimitReached, Advice: chatadvisor.LimitReachedAdvice, RemainingUses: 0,
		}, rLim)
	})
}
