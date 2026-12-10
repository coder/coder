package chatloop

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/testutil"
)

func TestStageSetsAndGenAIMappings(t *testing.T) {
	t.Parallel()

	knownStages := map[Stage]struct{}{
		StageChatTurn: {}, StageQueueWait: {}, StageAcquisition: {}, StageGenerationStep: {},
		StagePrepare: {}, StageMCPConnect: {}, StageProviderAttempt: {}, StageStream: {},
		StageTimeToFirstToken: {}, StageThinking: {}, StageToolCall: {}, StageCommit: {},
		StageCompaction: {}, StageRetryBackoff: {},
	}
	for stage := range observedStages {
		require.Contains(t, knownStages, stage)
	}
	for stage := range modelStages {
		require.Contains(t, observedStages, stage)
	}
	registry := prometheus.NewRegistry()
	m := NewMetricsWithOptions(registry, MetricsOptions{StageMetrics: true})
	m.recordStageDuration(StageStream, ScopeTurn, ChatKindRoot, StageModel{ProviderType: "p", Model: "m"}, time.Second)
	families, err := registry.Gather()
	require.NoError(t, err)
	helpOf := func(name string) string {
		for _, f := range families {
			if f.GetName() == name {
				return f.GetHelp()
			}
		}
		t.Fatalf("missing family %s", name)
		return ""
	}
	match := regexp.MustCompile(`Observed: ([a-z_, ]+); other stages are span-only`).FindStringSubmatch(helpOf("coderd_chatd_stage_duration_seconds"))
	require.Len(t, match, 2)
	listed := map[Stage]struct{}{}
	for name := range strings.SplitSeq(match[1], ", ") {
		listed[Stage(name)] = struct{}{}
	}
	require.Equal(t, observedStages, listed)
	modelHelp := helpOf("coderd_chatd_model_stage_duration_seconds")
	for stage := range knownStages {
		_, want := modelStages[stage]
		require.Equal(t, want, regexp.MustCompile(`\b`+regexp.QuoteMeta(string(stage))+`\b`).MatchString(modelHelp), stage)
	}

	wantProviders := map[database.AIProviderType]string{
		database.AIProviderTypeOpenai: "openai", database.AIProviderTypeAnthropic: "anthropic",
		database.AIProviderTypeAzure: "azure.ai.openai", database.AIProviderTypeBedrock: "aws.bedrock",
		database.AIProviderTypeGoogle: "gcp.gemini", database.AIProviderTypeOpenaiCompat: "openai-compat",
		database.AIProviderTypeOpenrouter: "openrouter", database.AIProviderTypeVercel: "vercel",
		database.AIProviderTypeCopilot: "copilot",
	}
	require.ElementsMatch(t, database.AllAIProviderTypeValues(), slices.Collect(maps.Keys(wantProviders)))
	for pt, name := range wantProviders {
		require.Equal(t, name, genAIProviderName(StageModel{ProviderType: string(pt)}))
	}

	require.Equal(t, "canceled", errorType(context.Canceled))
	reset := errors.Join(chaterror.ErrProviderTransportReset, context.Canceled)
	require.Equal(t, string(chaterror.Classify(reset).Kind), errorType(reset))
	require.NotEqual(t, "canceled", errorType(reset))
}

func TestGuardedStreamTTFTStage(t *testing.T) {
	t.Parallel()

	t.Run("ObservedAndNilTracer", func(t *testing.T) {
		t.Parallel()
		f := newStageMetricsFixture(t)
		attempt, err := f.guardedStream(ContextWithScope(t.Context(), ScopeTurn),
			StageModel{Provider: "anthropic", ProviderType: "bedrock", Model: "claude", Effort: "high"},
			func(context.Context) (fantasy.StreamResponse, error) {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeWarnings})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeKeepalive})
					f.clock.Advance(250 * time.Millisecond)
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, Delta: "hi"})
					f.clock.Advance(time.Second)
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, Delta: " there"})
				}, nil
			})
		require.NoError(t, err)
		require.Equal(t, 4, drainStream(attempt.stream))
		attempt.release()
		f.requireObservedTTFT(t, 250*time.Millisecond)
		_, ok := stageSeries(t, f.registry, "coderd_chatd_model_stage_duration_seconds", StageTimeToFirstToken)
		require.False(t, ok)

		// Nil tracer still records ttft_seconds.
		f2 := newStageMetricsFixture(t)
		a2, err := guardedStream(t.Context(), "anthropic", "claude", f2.clock, time.Minute,
			func(context.Context) (fantasy.StreamResponse, error) {
				return func(yield func(fantasy.StreamPart) bool) {
					f2.clock.Advance(250 * time.Millisecond)
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"})
					f2.clock.Advance(time.Second)
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: xerrors.New("500")})
				}, nil
			}, f2.metrics, nil, StageModel{})
		require.NoError(t, err)
		drainStream(a2.stream)
		a2.release()
		count, sum := histogramTotals(t, f2.registry, "coderd_chatd_ttft_seconds")
		require.Equal(t, uint64(1), count)
		require.InDelta(t, 0.25, sum, 1e-9)
	})

	t.Run("UnobservedFailures", func(t *testing.T) {
		t.Parallel()
		openErr := xerrors.New("refused")
		streamErr := xerrors.New("429")
		for _, tc := range []struct {
			name    string
			openFn  func(context.Context, stageMetricsFixture) (fantasy.StreamResponse, error)
			wantErr string
			finish  bool
		}{
			{"OpenFailure", func(context.Context, stageMetricsFixture) (fantasy.StreamResponse, error) { return nil, openErr }, openErr.Error(), false},
			{"WarningsThenError", func(context.Context, stageMetricsFixture) (fantasy.StreamResponse, error) {
				return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeWarnings}, fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: streamErr}), nil
			}, streamErr.Error(), false},
			{"FinishWithoutContent", func(context.Context, stageMetricsFixture) (fantasy.StreamResponse, error) {
				return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop}), nil
			}, errNoFirstToken.Error(), false},
			{"SilenceTimeout", func(attemptCtx context.Context, f stageMetricsFixture) (fantasy.StreamResponse, error) {
				ctx := testutil.Context(t, testutil.WaitShort)
				return func(yield func(fantasy.StreamPart) bool) {
					f.clock.Advance(time.Minute).MustWait(ctx)
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: attemptCtx.Err()})
				}, nil
			}, errStreamSilenceTimeout.Error(), true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newStageMetricsFixture(t)
				attempt, err := f.guardedStream(t.Context(), StageModel{Model: "claude"}, func(ctx context.Context) (fantasy.StreamResponse, error) {
					return tc.openFn(ctx, f)
				})
				if err == nil {
					drainStream(attempt.stream)
					if tc.finish {
						require.ErrorIs(t, attempt.finish(nil), errStreamSilenceTimeout)
					}
					attempt.release()
				}
				f.requireUnobservedTTFT(t, tc.wantErr)
			})
		}
	})
}

func TestGenerateAssistantStreamStage(t *testing.T) {
	t.Parallel()

	stageModel := StageModel{Provider: "anthropic", ProviderType: "bedrock", Model: "claude", Effort: "high"}
	gen := func(t *testing.T, f stageMetricsFixture, fn func(context.Context, fantasy.Call) (fantasy.StreamResponse, error)) error {
		t.Helper()
		_, err := GenerateAssistant(t.Context(), GenerateAssistantOptions{
			Model: fakeStreamModel("anthropic", "claude", fn), Clock: f.clock, Metrics: f.metrics, Stages: f.tracer, StageModel: stageModel,
		})
		return err
	}
	genParts := func(t *testing.T, f stageMetricsFixture, parts ...fantasy.StreamPart) error {
		return gen(t, f, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			return streamFromParts(parts...), nil
		})
	}

	t.Run("SuccessSamplerAndCleanClose", func(t *testing.T) {
		t.Parallel()
		sampler := &recordingSampler{}
		f := newStageMetricsFixture(t)
		provider := sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler), sdktrace.WithSpanProcessor(f.spans))
		t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
		f.tracer = NewStageTracer(provider, f.metrics, WithClock(f.clock))

		err := genParts(t, f,
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, Delta: "hi"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, ID: "msg_1", FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 3, CacheCreationTokens: 2}},
		)
		require.NoError(t, err)
		stream := endedSpan(t, f.spans, StageStream)
		require.Equal(t, "chat claude", stream.Name())
		require.Equal(t, trace.SpanKindClient, stream.SpanKind())
		require.Subset(t, stream.Attributes(), []attribute.KeyValue{
			attribute.String("gen_ai.operation.name", "chat"),
			attribute.String("gen_ai.provider.name", "aws.bedrock"),
			attribute.String("gen_ai.request.model", "claude"),
			attribute.Bool("gen_ai.request.stream", true),
			attribute.String("gen_ai.response.id", "msg_1"),
			attribute.StringSlice("gen_ai.response.finish_reasons", []string{"stop"}),
			attribute.Int("gen_ai.usage.input_tokens", 15),
			attribute.Int("gen_ai.usage.output_tokens", 5),
			attribute.Int("gen_ai.usage.cache_read.input_tokens", 3),
			attribute.Int("gen_ai.usage.cache_creation.input_tokens", 2),
		})
		requireEndedBefore(t, f.spans, StageTimeToFirstToken, StageStream)
		params, ok := sampler.find("chat claude")
		require.True(t, ok)
		require.Equal(t, trace.SpanKindClient, params.Kind)

		// Clean close without finish records no finish_reasons.
		f2 := newStageMetricsFixture(t)
		require.NoError(t, genParts(t, f2, textStreamParts("t", "done", "")[:3]...))
		requireNoAttribute(t, endedSpan(t, f2.spans, StageStream), "gen_ai.response.finish_reasons")
	})

	t.Run("ErrorAndEmptyOutcomes", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			fn        func(context.Context, fantasy.Call) (fantasy.StreamResponse, error)
			wantErrIs error
			wantCode  codes.Code
			checkTTFT bool
		}{
			{"OpenFailure", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return nil, xerrors.New("refused")
			}, nil, codes.Error, true},
			{"EmptyStop", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop}), nil
			}, nil, codes.Unset, true},
			{"StreamError", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, Delta: "hi"}, fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: xerrors.New("dropped")}), nil
			}, nil, codes.Error, false},
			{"ContentFilter", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonContentFilter}), nil
			}, ErrContentFiltered, codes.Error, true},
			{"NoOutput", func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return streamFromParts(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonUnknown}), nil
			}, ErrNoModelOutput, codes.Error, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newStageMetricsFixture(t)
				err := gen(t, f, tc.fn)
				if tc.wantErrIs != nil {
					require.ErrorIs(t, err, tc.wantErrIs)
				}
				stream := endedSpan(t, f.spans, StageStream)
				require.Equal(t, tc.wantCode, stream.Status().Code)
				if tc.wantCode == codes.Error {
					require.Equal(t, err.Error(), recordedErrorMessage(t, stream))
				}
				if tc.checkTTFT {
					requireEndedBefore(t, f.spans, StageTimeToFirstToken, StageStream)
				}
				count, ok := stageSampleCount(t, f.registry, StageStream)
				require.True(t, ok)
				require.Equal(t, uint64(1), count)
			})
		}
	})
}

func TestExecuteLocalToolsToolCallStage(t *testing.T) {
	t.Parallel()

	stageModel := StageModel{Provider: "openai", ProviderType: "openai", Model: "gpt-test", Effort: "high"}
	execTool := func(t *testing.T, f stageMetricsFixture, tool fantasy.AgentTool, builtins map[string]bool) PersistedStep {
		ctx, step := f.tracer.Start(ContextWithScope(t.Context(), ScopeTurn), StageGenerationStep)
		defer step.End(nil)
		res, err := ExecuteLocalTools(ctx, ExecuteLocalToolsOptions{
			Tools: []fantasy.AgentTool{tool}, ActiveTools: []string{tool.Info().Name},
			ToolCalls:        []fantasy.ToolCallContent{{ToolCallID: "call-1", ToolName: tool.Info().Name, Input: "{}"}},
			BuiltinToolNames: builtins, ModelProvider: "openai", ModelName: "gpt-test",
			Stages: f.tracer, StageModel: stageModel, Clock: f.clock,
		})
		require.NoError(t, err)
		return res
	}

	t.Run("SuccessAndSampler", func(t *testing.T) {
		t.Parallel()
		sampler := &recordingSampler{}
		f := newStageMetricsFixture(t)
		provider := sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler), sdktrace.WithSpanProcessor(f.spans))
		t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
		f.tracer = NewStageTracer(provider, f.metrics, WithClock(f.clock))

		var toolSpanID string
		tool := simpleTool("read_file", func(ctx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			toolSpanID = trace.SpanContextFromContext(ctx).SpanID().String()
			return fantasy.NewTextResponse("ok"), nil
		})
		execTool(t, f, tool, map[string]bool{"read_file": true})

		tc := endedSpan(t, f.spans, StageToolCall)
		require.Equal(t, endedSpan(t, f.spans, StageGenerationStep).SpanContext().SpanID(), tc.Parent().SpanID())
		require.Equal(t, tc.SpanContext().SpanID().String(), toolSpanID)
		require.Equal(t, "execute_tool read_file", tc.Name())
		params, ok := sampler.find("execute_tool read_file")
		require.True(t, ok)
		require.Subset(t, params.Attributes, []attribute.KeyValue{attribute.String("gen_ai.tool.type", "function")})
	})

	t.Run("ErrorResultRunFailurePanicAndRejected", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			fn      func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error)
			wantTyp string
			wantMsg string
		}{
			{"ErrorResult", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.NewTextErrorResponse("file not found"), nil
			}, "tool_error", ""},
			{"RunFailure", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.ToolResponse{}, xerrors.New("agent unreachable")
			}, "", "agent unreachable"},
			{"Panic", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) { panic("boom") }, "", "boom"},
		} {
			f := newStageMetricsFixture(t)
			execTool(t, f, simpleTool("read_file", tc.fn), nil)
			span := endedSpan(t, f.spans, StageToolCall)
			require.Equal(t, codes.Error, span.Status().Code, tc.name)
			if tc.wantTyp != "" {
				require.Equal(t, tc.wantTyp, spanAttribute(t, span, "error.type"))
			}
			if tc.wantMsg != "" {
				require.Contains(t, recordedErrorMessage(t, span), tc.wantMsg)
			}
		}

		// Inactive/missing tools record no stage span.
		f := newStageMetricsFixture(t)
		res, err := ExecuteLocalTools(ContextWithScope(t.Context(), ScopeTurn), ExecuteLocalToolsOptions{
			Tools: []fantasy.AgentTool{simpleTool("read_file", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.NewTextResponse("ok"), nil
			})},
			ActiveTools: []string{"missing"},
			ToolCalls:   []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "read_file", Input: "{}"}, {ToolCallID: "2", ToolName: "missing", Input: "{}"}},
			Stages:      f.tracer, StageModel: stageModel, Clock: f.clock,
		})
		require.NoError(t, err)
		require.Len(t, res.Content, 2)
		_, ok := stageSampleCount(t, f.registry, StageToolCall)
		require.False(t, ok)
	})
}

func TestModelCallStage(t *testing.T) {
	t.Parallel()

	stageModel := StageModel{Provider: "anthropic", ProviderType: "anthropic", Model: "claude"}
	usage := fantasy.Usage{InputTokens: 10, OutputTokens: 5}

	t.Run("GenerateObjectSuccessAndUnparsed", func(t *testing.T) {
		t.Parallel()
		f := newStageMetricsFixture(t)
		chatID := uuid.New()
		model := f.tracer.TraceModelCalls(&chattest.FakeModel{
			ProviderName: "anthropic", ModelName: "claude",
			GenerateObjectFn: func(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				return &fantasy.ObjectResponse{
					FinishReason: fantasy.FinishReasonStop, Usage: usage,
					ProviderMetadata: fantasy.ProviderMetadata{fantasyopenai.Name: &fantasyopenai.ResponsesProviderMetadata{ResponseID: "resp_1"}},
				}, nil
			},
		}, TracedModelOptions{StageModel: stageModel, Identity: ChatIdentity{ChatID: chatID}, JSONObjects: true})
		_, err := model.GenerateObject(t.Context(), fantasy.ObjectCall{})
		require.NoError(t, err)
		span := endedSpan(t, f.spans, StageModelCall)
		require.Equal(t, "chat claude", span.Name())
		require.Subset(t, span.Attributes(), []attribute.KeyValue{
			attribute.String("gen_ai.conversation.id", chatID.String()),
			attribute.String("gen_ai.response.id", "resp_1"),
			attribute.String("gen_ai.output.type", "json"),
			attribute.Bool("gen_ai.request.stream", false),
		})
		requireNoAttribute(t, span, "gen_ai.usage.cache_creation.input_tokens")
		_, obs := stageSampleCount(t, f.registry, StageModelCall)
		require.False(t, obs)

		f2 := newStageMetricsFixture(t)
		errModel := f2.tracer.TraceModelCalls(&chattest.FakeModel{
			ProviderName: "anthropic", ModelName: "claude",
			GenerateObjectFn: func(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				return nil, &fantasy.NoObjectGeneratedError{Usage: usage, FinishReason: fantasy.FinishReasonLength}
			},
		}, TracedModelOptions{StageModel: stageModel})
		_, err = errModel.GenerateObject(t.Context(), fantasy.ObjectCall{})
		require.Error(t, err)
		span2 := endedSpan(t, f2.spans, StageModelCall)
		require.Equal(t, codes.Error, span2.Status().Code)
		require.Contains(t, span2.Attributes(), attribute.StringSlice("gen_ai.response.finish_reasons", []string{"length"}))
		requireNoAttribute(t, span2, "gen_ai.output.type")
	})

	t.Run("CompactionSummarySuccessAndEmpty", func(t *testing.T) {
		t.Parallel()
		f := newStageMetricsFixture(t)
		ctx, comp := f.tracer.Start(t.Context(), StageCompaction)
		_, _, err := generateCompactionSummary(ctx, staticStreamModel("anthropic", "claude",
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t", Delta: "summary"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t"},
			fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, ID: "msg_summary", FinishReason: fantasy.FinishReasonStop, Usage: usage},
		), []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hi")}, GenerateCompactionOptions{
			SummaryPrompt: "summarize", Clock: f.clock, Stages: f.tracer, StageModel: stageModel,
		})
		comp.End(err)
		require.NoError(t, err)
		span := endedSpan(t, f.spans, StageModelCall)
		require.Equal(t, endedSpan(t, f.spans, StageCompaction).SpanContext().SpanID(), span.Parent().SpanID())
		require.Contains(t, span.Attributes(), attribute.String("gen_ai.response.id", "msg_summary"))

		f2 := newStageMetricsFixture(t)
		summary, _, err := generateCompactionSummary(t.Context(), staticStreamModel("anthropic", "claude",
			fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: usage},
		), []fantasy.Message{textMessage(fantasy.MessageRoleUser, "hi")}, GenerateCompactionOptions{
			SummaryPrompt: "summarize", Clock: f2.clock, Stages: f2.tracer, StageModel: stageModel,
		})
		require.NoError(t, err)
		require.Empty(t, summary)
		require.Equal(t, codes.Error, endedSpan(t, f2.spans, StageModelCall).Status().Code)
	})
}
