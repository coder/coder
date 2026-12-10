package chatloop_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type stageFixture struct {
	tracer   *chatloop.StageTracer
	clock    *quartz.Mock
	spans    *tracetest.SpanRecorder
	registry *prometheus.Registry
}

func newStageFixture(t *testing.T) stageFixture {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
	registry := prometheus.NewRegistry()
	clock := quartz.NewMock(t)
	return stageFixture{
		tracer:   chatloop.NewStageTracer(provider, newStageMetrics(registry), chatloop.WithClock(clock)),
		clock:    clock,
		spans:    recorder,
		registry: registry,
	}
}

func newStageMetrics(registry *prometheus.Registry) *chatloop.Metrics {
	return chatloop.NewMetricsWithOptions(registry, chatloop.MetricsOptions{StageMetrics: true})
}

func turnRootContext(t *testing.T) context.Context {
	t.Helper()
	return chatloop.ContextWithChatKind(chatloop.ContextWithScope(t.Context(), chatloop.ScopeTurn), chatloop.ChatKindRoot)
}

type (
	stageKey struct {
		stage    chatloop.Stage
		scope    chatloop.Scope
		chatKind chatloop.ChatKind
	}
	modelStageKey struct {
		stage        chatloop.Stage
		providerType string
		chatKind     chatloop.ChatKind
		model        string
	}
)

func gatherFamily(t *testing.T, registry *prometheus.Registry, name string) []*dto.Metric {
	t.Helper()
	families, err := registry.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() == name {
			return f.GetMetric()
		}
	}
	return nil
}

func labelValue(metric *dto.Metric, name string) string {
	for _, l := range metric.GetLabel() {
		if l.GetName() == name {
			return l.GetValue()
		}
	}
	return ""
}

func (f stageFixture) stageObservations(t *testing.T) map[stageKey]uint64 {
	t.Helper()
	counts := map[stageKey]uint64{}
	for _, m := range gatherFamily(t, f.registry, "coderd_chatd_stage_duration_seconds") {
		counts[stageKey{
			stage:    chatloop.Stage(labelValue(m, "stage")),
			scope:    chatloop.Scope(labelValue(m, "scope")),
			chatKind: chatloop.ChatKind(labelValue(m, "chat_kind")),
		}] = m.GetHistogram().GetSampleCount()
	}
	return counts
}

func (f stageFixture) modelStageObservations(t *testing.T) map[modelStageKey]uint64 {
	t.Helper()
	counts := map[modelStageKey]uint64{}
	for _, m := range gatherFamily(t, f.registry, "coderd_chatd_model_stage_duration_seconds") {
		counts[modelStageKey{
			stage:        chatloop.Stage(labelValue(m, "stage")),
			providerType: labelValue(m, "provider_type"),
			chatKind:     chatloop.ChatKind(labelValue(m, "chat_kind")),
			model:        labelValue(m, "model"),
		}] = m.GetHistogram().GetSampleCount()
	}
	return counts
}

func (f stageFixture) stageSum(t *testing.T, stage chatloop.Stage) float64 {
	t.Helper()
	for _, m := range gatherFamily(t, f.registry, "coderd_chatd_stage_duration_seconds") {
		if labelValue(m, "stage") == string(stage) {
			return m.GetHistogram().GetSampleSum()
		}
	}
	t.Fatalf("stage %q not recorded", stage)
	return 0
}

func (f stageFixture) spanDuration(t *testing.T, stage chatloop.Stage) time.Duration {
	t.Helper()
	var found []sdktrace.ReadOnlySpan
	for _, s := range f.spans.Ended() {
		if chatloop.Stage(chattest.SpanStage(s)) == stage {
			found = append(found, s)
		}
	}
	require.Len(t, found, 1)
	return found[0].EndTime().Sub(found[0].StartTime())
}

func (f stageFixture) anomalyCount(t *testing.T, reason chatloop.StageAnomaly) float64 {
	t.Helper()
	for _, m := range gatherFamily(t, f.registry, "coderd_chatd_stage_anomalies_total") {
		if labelValue(m, "reason") == string(reason) {
			return m.GetCounter().GetValue()
		}
	}
	return 0
}

func requireCounter(t *testing.T, reg *prometheus.Registry, name string, wantValue float64, wantLabels map[string]string) {
	t.Helper()
	metrics := gatherFamily(t, reg, name)
	require.Len(t, metrics, 1, "expected 1 series for %s", name)
	assert.Equal(t, wantValue, metrics[0].GetCounter().GetValue())
	for k, v := range wantLabels {
		assert.Equal(t, v, labelValue(metrics[0], k), "label %s", k)
	}
}

func TestStageTracerLifecycleAndScope(t *testing.T) {
	t.Parallel()

	t.Run("StartSetAttributesErrorAndNesting", func(t *testing.T) {
		t.Parallel()
		f := newStageFixture(t)
		_, commit := f.tracer.Start(t.Context(), chatloop.StageCommit, attribute.String(chatloop.AttrProvider, "anthropic"))
		commit.SetAttributes(attribute.String(chatloop.AttrToolName, "before"))
		f.clock.Advance(5 * time.Second)
		commit.End(nil)
		f.clock.Advance(time.Second)
		commit.End(nil)

		_, stream := f.tracer.Start(t.Context(), chatloop.StageStream)
		stream.End(xerrors.New("stream failed"))
		_, ttft := f.tracer.Start(t.Context(), chatloop.StageTimeToFirstToken)
		ttft.EndWithoutObservation(xerrors.New("no first token"))
		ttft.End(nil)

		parentCtx, parent := f.tracer.Start(t.Context(), chatloop.StageGenerationStep)
		_, child := f.tracer.Start(parentCtx, chatloop.StagePrepare)
		child.End(nil)
		parent.End(nil)

		ended := f.spans.Ended()
		require.Len(t, ended, 5)
		require.Equal(t, codes.Unset, ended[0].Status().Code)
		require.Contains(t, ended[0].Attributes(), attribute.String(chatloop.AttrToolName, "before"))
		require.Equal(t, 5*time.Second, f.spanDuration(t, chatloop.StageCommit))
		require.InDelta(t, 5.0, f.stageSum(t, chatloop.StageCommit), 0.001)
		require.Equal(t, codes.Error, ended[1].Status().Code)
		require.Equal(t, codes.Error, ended[2].Status().Code)
		require.Equal(t, ended[4].SpanContext().SpanID(), ended[3].Parent().SpanID())
		require.Equal(t, map[stageKey]uint64{
			{stage: chatloop.StageCommit, scope: chatloop.ScopeBackground}: 1,
			{stage: chatloop.StageStream, scope: chatloop.ScopeBackground}: 1,
		}, f.stageObservations(t))
	})

	t.Run("StartRootAtAndDetachedScope", func(t *testing.T) {
		t.Parallel()
		f := newStageFixture(t)
		outerCtx, outer := f.tracer.Start(t.Context(), chatloop.StageGenerationStep)
		start := f.clock.Now().Add(-45 * time.Second)
		turnCtx, turn := f.tracer.StartRootAt(outerCtx, chatloop.StageChatTurn, start)
		f.tracer.Record(turnCtx, chatloop.StageAcquisition, chatloop.StageModel{}, start, start.Add(time.Second), nil)
		detached := chatloop.ContextWithScope(trace.ContextWithSpanContext(turnCtx, trace.SpanContext{}), chatloop.ScopeBackground)
		_, attempt := f.tracer.Start(detached, chatloop.StageProviderAttempt)
		attempt.End(nil)
		turn.End(nil)
		outer.End(nil)

		var turnSpan, acqSpan, attemptSpan sdktrace.ReadOnlySpan
		for _, s := range f.spans.Ended() {
			switch chatloop.Stage(chattest.SpanStage(s)) {
			case chatloop.StageChatTurn:
				turnSpan = s
			case chatloop.StageAcquisition:
				acqSpan = s
			case chatloop.StageProviderAttempt:
				attemptSpan = s
			}
		}
		require.NotNil(t, turnSpan)
		require.Equal(t, "invoke_agent coder", turnSpan.Name())
		require.False(t, turnSpan.Parent().IsValid())
		require.Equal(t, turnSpan.SpanContext().SpanID(), acqSpan.Parent().SpanID())
		require.False(t, attemptSpan.Parent().IsValid())
		require.Equal(t, 45*time.Second, f.spanDuration(t, chatloop.StageChatTurn))
		require.Zero(t, f.anomalyCount(t, chatloop.StageAnomalyFutureStart))
		require.Equal(t, map[stageKey]uint64{
			{stage: chatloop.StageChatTurn, scope: chatloop.ScopeTurn}:              1,
			{stage: chatloop.StageAcquisition, scope: chatloop.ScopeTurn}:           1,
			{stage: chatloop.StageProviderAttempt, scope: chatloop.ScopeBackground}: 1,
		}, f.stageObservations(t))
	})

	t.Run("FutureStart", func(t *testing.T) {
		t.Parallel()
		f := newStageFixture(t)
		_, turn := f.tracer.StartRootAt(t.Context(), chatloop.StageChatTurn, f.clock.Now().Add(time.Minute))
		_, step := f.tracer.StartRootAt(t.Context(), chatloop.StageGenerationStep, f.clock.Now().Add(time.Minute))
		f.clock.Advance(2 * time.Second)
		turn.End(nil)
		step.End(nil)
		require.InDelta(t, 2.0, f.stageSum(t, chatloop.StageChatTurn), 0.001)
		require.Equal(t, 2*time.Second, f.spanDuration(t, chatloop.StageGenerationStep))
		require.Equal(t, 1.0, f.anomalyCount(t, chatloop.StageAnomalyFutureStart))
	})

	t.Run("ChatKindAndModelLabels", func(t *testing.T) {
		t.Parallel()
		model := chatloop.StageModel{Provider: "anthropic", ProviderType: "bedrock", Model: "claude-sonnet-4-5", Effort: "high"}
		f := newStageFixture(t)
		ctx := chatloop.ContextWithChatKind(t.Context(), chatloop.ChatKindSubagent)
		turnCtx, turn := f.tracer.StartRootAt(ctx, chatloop.StageChatTurn, time.Time{})
		stepCtx, step := f.tracer.Start(turnCtx, chatloop.StageGenerationStep)
		step.SetModel(model)
		_, stream := f.tracer.Start(stepCtx, chatloop.StageStream)
		stream.SetModel(model)
		stream.End(nil)
		step.End(nil)
		turn.End(nil)
		start := f.clock.Now().Add(-time.Second)
		f.tracer.Record(chatloop.ContextWithScope(t.Context(), chatloop.ScopeTurn), chatloop.StageStream, chatloop.StageModel{ProviderType: model.ProviderType}, start, f.clock.Now(), nil)
		f.tracer.Record(t.Context(), chatloop.StageProviderAttempt, model, start, f.clock.Now(), nil)
		f.tracer.Record(chatloop.ContextWithScope(t.Context(), chatloop.ScopeTurn), chatloop.StageQueueWait, chatloop.StageModel{}, start, f.clock.Now(), nil)

		require.Equal(t, map[modelStageKey]uint64{
			{stage: chatloop.StageStream, providerType: "bedrock", chatKind: chatloop.ChatKindSubagent, model: model.Model}: 1,
		}, f.modelStageObservations(t))
		require.Equal(t, map[stageKey]uint64{
			{stage: chatloop.StageChatTurn, scope: chatloop.ScopeTurn, chatKind: chatloop.ChatKindSubagent}: 1,
			{stage: chatloop.StageStream, scope: chatloop.ScopeTurn, chatKind: chatloop.ChatKindSubagent}:   1,
			{stage: chatloop.StageStream, scope: chatloop.ScopeTurn}:                                        1,
			{stage: chatloop.StageProviderAttempt, scope: chatloop.ScopeBackground}:                         1,
			{stage: chatloop.StageQueueWait, scope: chatloop.ScopeTurn}:                                     1,
		}, f.stageObservations(t))
	})

	t.Run("RecordExplicitErrorsAndDrops", func(t *testing.T) {
		t.Parallel()
		f := newStageFixture(t)
		now := f.clock.Now()
		start := now.Add(-90 * time.Second)
		f.tracer.Record(turnRootContext(t), chatloop.StageQueueWait, chatloop.StageModel{}, start, start.Add(30*time.Second), nil)
		f.tracer.Record(t.Context(), chatloop.StageToolCall, chatloop.StageModel{}, now.Add(-time.Second), now, xerrors.New("tool failed"))
		f.tracer.Record(t.Context(), chatloop.StageCommit, chatloop.StageModel{}, now, now, nil)
		f.tracer.Record(t.Context(), chatloop.StageAcquisition, chatloop.StageModel{}, time.Time{}, now, nil)
		f.tracer.Record(t.Context(), chatloop.StageAcquisition, chatloop.StageModel{}, now, time.Time{}, nil)
		f.tracer.Record(t.Context(), chatloop.StageAcquisition, chatloop.StageModel{}, now, now.Add(-time.Second), nil)
		f.tracer.Record(t.Context(), chatloop.StageCompaction, chatloop.StageModel{}, time.Time{}, now, nil)
		f.tracer.Record(t.Context(), chatloop.StageThinking, chatloop.StageModel{}, now, now.Add(-time.Second), nil)

		require.Len(t, f.spans.Ended(), 3)
		require.InDelta(t, 30, f.stageSum(t, chatloop.StageQueueWait), 0.001)
		require.Equal(t, codes.Error, f.spans.Ended()[1].Status().Code)
		require.Zero(t, f.stageSum(t, chatloop.StageCommit))
		require.Equal(t, 2.0, f.anomalyCount(t, chatloop.StageAnomalyMissingTimestamp))
		require.Equal(t, 1.0, f.anomalyCount(t, chatloop.StageAnomalyInvertedWindow))
	})

	t.Run("BucketsMembershipEnabledNoProviderAndNil", func(t *testing.T) {
		t.Parallel()
		reg := prometheus.NewRegistry()
		tracer := chatloop.NewStageTracer(nil, newStageMetrics(reg))
		start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		model := chatloop.StageModel{ProviderType: "p", Model: "m"}
		ctx := turnRootContext(t)
		allStages := []struct {
			stage         chatloop.Stage
			observed, mod bool
		}{
			{chatloop.StageChatTurn, true, false},
			{chatloop.StageQueueWait, true, false},
			{chatloop.StageAcquisition, true, false},
			{chatloop.StageGenerationStep, false, false},
			{chatloop.StagePrepare, false, false},
			{chatloop.StageMCPConnect, true, false},
			{chatloop.StageProviderAttempt, true, true},
			{chatloop.StageStream, true, true},
			{chatloop.StageTimeToFirstToken, true, false},
			{chatloop.StageThinking, false, false},
			{chatloop.StageToolCall, true, false},
			{chatloop.StageCommit, true, false},
			{chatloop.StageCompaction, false, false},
			{chatloop.StageRetryBackoff, true, false},
		}
		wantStages := map[stageKey]uint64{}
		wantModels := map[modelStageKey]uint64{}
		for _, s := range allStages {
			d := time.Second
			if s.stage == chatloop.StageStream {
				d = 45 * time.Minute
			}
			tracer.Record(ctx, s.stage, model, start, start.Add(d), nil)
			if s.observed {
				wantStages[stageKey{s.stage, chatloop.ScopeTurn, chatloop.ChatKindRoot}] = 1
			}
			if s.mod {
				wantModels[modelStageKey{s.stage, "p", chatloop.ChatKindRoot, "m"}] = 1
			}
		}
		f := stageFixture{registry: reg}
		require.Equal(t, wantStages, f.stageObservations(t))
		require.Equal(t, wantModels, f.modelStageObservations(t))
		var edges []float64
		for _, b := range gatherFamily(t, reg, "coderd_chatd_stage_duration_seconds")[0].GetHistogram().GetBucket() {
			edges = append(edges, b.GetUpperBound())
		}
		for _, edge := range []float64{1, 5, 10, 30, 60, 300, 3600} {
			require.Contains(t, edges, edge)
		}

		for _, enabled := range []bool{false, true} {
			r := prometheus.NewRegistry()
			clock := quartz.NewMock(t)
			tr := chatloop.NewStageTracer(nil, chatloop.NewMetricsWithOptions(r, chatloop.MetricsOptions{StageMetrics: enabled}), chatloop.WithClock(clock))
			now := clock.Now()
			tr.Record(ctx, chatloop.StageStream, model, now, now.Add(time.Second), nil)
			_, commit := tr.Start(ctx, chatloop.StageCommit)
			_, step := tr.Start(ctx, chatloop.StageGenerationStep)
			clock.Set(now.Add(-time.Second))
			commit.End(nil)
			step.End(nil)
			tr.Record(ctx, chatloop.StageCommit, chatloop.StageModel{}, now, now.Add(-time.Second), nil)
			ff := stageFixture{registry: r}
			require.Equal(t, enabled, len(ff.stageObservations(t)) > 0, fmt.Sprintf("enabled=%t", enabled))
			if enabled {
				require.Equal(t, 1.0, ff.anomalyCount(t, chatloop.StageAnomalyNegativeElapsed))
				require.Equal(t, 1.0, ff.anomalyCount(t, chatloop.StageAnomalyInvertedWindow))
			}
		}

		// No-provider turn scope and nil tracer safety.
		turnCtx, turn := tracer.StartRootAt(t.Context(), chatloop.StageChatTurn, time.Time{})
		require.False(t, turn.SpanContext().IsValid())
		turn.End(nil)
		_ = turnCtx

		var nilTracer *chatloop.StageTracer
		now := nilTracer.Now()
		_, nilSpan := nilTracer.Start(t.Context(), chatloop.StageToolCall)
		require.Nil(t, nilSpan)
		nilSpan.SetModel(model)
		require.False(t, nilSpan.SpanContext().IsValid())
		nilSpan.End(nil)
		nilTracer.Record(t.Context(), chatloop.StageThinking, model, now.Add(-time.Second), now, nil)
		nilTracer.RecordAnomaly(chatloop.StageAnomalyInvertedWindow)
	})
}

func TestRuntimeAndBilling(t *testing.T) {
	t.Parallel()

	t.Run("GenerateAssistantAndCompactionRuntime", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t)
		textModel := &chattest.FakeModel{
			ProviderName: "test-provider",
			ModelName:    "test-model",
			StreamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t", Delta: "summary"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t"})
					clock.Advance(1500 * time.Millisecond)
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
				}, nil
			},
		}
		var startedAt []time.Time
		outcome, err := chatloop.GenerateAssistant(context.Background(), chatloop.GenerateAssistantOptions{
			Model:              textModel,
			Clock:              clock,
			OnModelStreamStart: func() { startedAt = append(startedAt, clock.Now()) },
		})
		require.NoError(t, err)
		require.Equal(t, 1500*time.Millisecond, outcome.Step.Runtime)
		require.Equal(t, outcome.Step.Runtime, clock.Since(startedAt[0]))

		errModel := &chattest.FakeModel{
			ProviderName: "test-provider",
			ModelName:    "test-model",
			StreamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"})
					clock.Advance(1500 * time.Millisecond)
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: xerrors.New("stream blew up")})
				}, nil
			},
		}
		errOut, err := chatloop.GenerateAssistant(context.Background(), chatloop.GenerateAssistantOptions{Model: errModel, Clock: clock})
		require.Error(t, err)
		require.Zero(t, errOut.Step.Runtime)
		require.Empty(t, errOut.Step.Content)

		startedAt = nil
		comp, err := chatloop.GenerateCompaction(context.Background(), chatloop.GenerateCompactionOptions{
			Model:              textModel,
			Messages:           []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}}},
			ThresholdPercent:   70,
			ContextLimit:       100,
			StepUsage:          fantasy.Usage{InputTokens: 90},
			Clock:              clock,
			OnModelStreamStart: func() { startedAt = append(startedAt, clock.Now()) },
		})
		require.NoError(t, err)
		require.Equal(t, "summary", comp.SummaryReport)
		require.Equal(t, 1500*time.Millisecond, comp.Runtime)
		require.Equal(t, comp.Runtime, clock.Since(startedAt[0]))
	})

	t.Run("BatchRuntime", func(t *testing.T) {
		t.Parallel()
		type (
			toolSpec struct {
				name     string
				response fantasy.ToolResponse
				serial   bool
			}
			step struct {
				advance  time.Duration
				finish   string
				releases int
			}
		)
		okResp := fantasy.NewTextResponse("done")
		errResp := fantasy.NewTextErrorResponse("blew up")
		cases := []struct {
			name            string
			tools           []toolSpec
			unbilled        map[string]bool
			calls           []fantasy.ToolCallContent
			steps           []step
			wantRuntime     time.Duration
			wantBilledCalls int
		}{
			{
				name:        "MaxNotSum",
				tools:       []toolSpec{{"fast", okResp, false}, {"slow", errResp, false}},
				calls:       []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "fast", Input: "{}"}, {ToolCallID: "2", ToolName: "slow", Input: "{}"}},
				steps:       []step{{10 * time.Second, "fast", 1}, {50 * time.Second, "slow", 1}},
				wantRuntime: 60 * time.Second, wantBilledCalls: 2,
			},
			{
				name:        "SimultaneousBillOnce",
				tools:       []toolSpec{{"read", okResp, false}},
				calls:       []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "read", Input: "{}"}, {ToolCallID: "2", ToolName: "read", Input: "{}"}, {ToolCallID: "3", ToolName: "read", Input: "{}"}},
				steps:       []step{{10 * time.Second, "read", 3}},
				wantRuntime: 10 * time.Second, wantBilledCalls: 3,
			},
			{
				name:        "UnbilledNeverExtends",
				tools:       []toolSpec{{"exec", okResp, false}, {"wait", okResp, false}},
				unbilled:    map[string]bool{"wait": true},
				calls:       []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "exec", Input: "{}"}, {ToolCallID: "2", ToolName: "wait", Input: "{}"}},
				steps:       []step{{10 * time.Second, "exec", 1}, {50 * time.Second, "wait", 1}},
				wantRuntime: 10 * time.Second, wantBilledCalls: 1,
			},
			{
				name:     "UnbilledOnlyBillsZero",
				tools:    []toolSpec{{"wait", okResp, false}},
				unbilled: map[string]bool{"wait": true},
				calls:    []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "wait", Input: "{}"}},
				steps:    []step{{60 * time.Second, "wait", 1}},
			},
			{
				name:        "DuplicateAndEmptyCallIDs",
				tools:       []toolSpec{{"slow", okResp, false}, {"fast", okResp, false}},
				calls:       []fantasy.ToolCallContent{{ToolCallID: "dup", ToolName: "slow", Input: "{}"}, {ToolCallID: "dup", ToolName: "fast", Input: "{}"}, {ToolCallID: "", ToolName: "fast", Input: "{}"}},
				steps:       []step{{10 * time.Second, "fast", 2}, {50 * time.Second, "slow", 1}},
				wantRuntime: 60 * time.Second, wantBilledCalls: 3,
			},
			{
				name:        "SerialAfterBilledAndUnbilled",
				tools:       []toolSpec{{"exec", okResp, false}, {"wait", okResp, false}, {"serial", okResp, true}},
				unbilled:    map[string]bool{"wait": true},
				calls:       []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "exec", Input: "{}"}, {ToolCallID: "2", ToolName: "wait", Input: "{}"}, {ToolCallID: "3", ToolName: "serial", Input: "{}"}},
				steps:       []step{{3 * time.Second, "exec", 1}, {7 * time.Second, "wait", 2}, {2 * time.Second, "serial", 1}},
				wantRuntime: 5 * time.Second, wantBilledCalls: 2,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitShort)
				clock := quartz.NewMock(t)
				trap := clock.Trap().Now()
				defer trap.Close()
				releases := map[string]chan struct{}{}
				var tools []fantasy.AgentTool
				var active []string
				for _, tl := range tc.tools {
					rel := make(chan struct{})
					releases[tl.name] = rel
					at := blockingTool(tl.name, rel, tl.response)
					if tl.serial {
						at = serialTool{at}
					}
					tools = append(tools, at)
					active = append(active, tl.name)
				}
				resCh := executeToolBatch(t, clock, chatloop.ExecuteLocalToolsOptions{
					Tools: tools, ActiveTools: active, UnbilledToolNames: tc.unbilled, ToolCalls: tc.calls,
				})
				trap.MustWait(ctx).MustRelease(ctx)
				for _, st := range tc.steps {
					clock.Advance(st.advance)
					close(releases[st.finish])
					for range st.releases {
						trap.MustWait(ctx).MustRelease(ctx)
					}
				}
				out := testutil.RequireReceive(ctx, t, resCh)
				require.Equal(t, tc.wantRuntime, out.BatchRuntime)
				require.Equal(t, tc.wantBilledCalls, out.BatchBilledCalls)
			})
		}
	})

	t.Run("BillingRecorderLifecycleAndLive", func(t *testing.T) {
		t.Parallel()
		rec := &recordingToolBillingRecorder{}
		startedFirst := false
		tool := fantasy.NewAgentTool("fast", "fast", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			startedFirst = rec.starts > 0
			return fantasy.NewTextResponse("done"), nil
		})
		out, err := chatloop.ExecuteLocalTools(context.Background(), chatloop.ExecuteLocalToolsOptions{
			Clock: quartz.NewMock(t), Tools: []fantasy.AgentTool{tool}, ActiveTools: []string{"fast"}, BillingRecorder: rec,
			ToolCalls: []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "fast", Input: "{}"}},
		})
		require.NoError(t, err)
		require.Len(t, out.Content, 1)
		require.True(t, startedFirst)
		require.Equal(t, 1, rec.starts)
		require.Equal(t, 1, rec.completions)

		// Canceled context and exclusive policy violation record nothing.
		cCtx, cancel := context.WithCancel(context.Background())
		cancel()
		rec2 := &recordingToolBillingRecorder{}
		_, err = chatloop.ExecuteLocalTools(cCtx, chatloop.ExecuteLocalToolsOptions{
			Clock: quartz.NewMock(t), BillingRecorder: rec2, ToolCalls: []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "fast", Input: "{}"}},
		})
		require.ErrorIs(t, err, context.Canceled)
		out, err = chatloop.ExecuteLocalTools(context.Background(), chatloop.ExecuteLocalToolsOptions{
			Clock: quartz.NewMock(t), ExclusiveToolNames: map[string]bool{"excl": true}, BillingRecorder: rec2,
			ToolCalls: []fantasy.ToolCallContent{{ToolCallID: "1", ToolName: "excl", Input: "{}"}, {ToolCallID: "2", ToolName: "fast", Input: "{}"}},
		})
		require.NoError(t, err)
		require.Len(t, out.Content, 2)
		require.Zero(t, rec2.starts)
		require.Zero(t, rec2.completions)

		// Live completion timestamps.
		ctx := testutil.Context(t, testutil.WaitShort)
		clock := quartz.NewMock(t)
		trap := clock.Trap().Now()
		defer trap.Close()
		liveRec := &recordingToolBillingRecorder{completeCh: make(chan recordedToolCompletion, 2)}
		fastGo, slowGo := make(chan struct{}), make(chan struct{})
		resCh := executeToolBatch(t, clock, chatloop.ExecuteLocalToolsOptions{
			Tools:           []fantasy.AgentTool{blockingTool("fast", fastGo, fantasy.NewTextResponse("ok")), blockingTool("slow", slowGo, fantasy.NewTextResponse("ok"))},
			ActiveTools:     []string{"fast", "slow"},
			BillingRecorder: liveRec,
			ToolCalls:       []fantasy.ToolCallContent{{ToolCallID: "call-fast", ToolName: "fast", Input: "{}"}, {ToolCallID: "call-slow", ToolName: "slow", Input: "{}"}},
		})
		trap.MustWait(ctx).MustRelease(ctx)
		clock.Advance(10 * time.Second)
		close(fastGo)
		trap.MustWait(ctx).MustRelease(ctx)
		fast := testutil.RequireReceive(ctx, t, liveRec.completeCh)
		clock.Advance(50 * time.Second)
		close(slowGo)
		trap.MustWait(ctx).MustRelease(ctx)
		slow := testutil.RequireReceive(ctx, t, liveRec.completeCh)
		require.Equal(t, 50*time.Second, slow.completedAt.Sub(fast.completedAt))
		res := testutil.RequireReceive(ctx, t, resCh)
		require.Equal(t, map[string]time.Time{"call-fast": fast.completedAt, "call-slow": slow.completedAt}, res.ToolResultCreatedAt)
	})

	t.Run("BilledIntervalsDuration", func(t *testing.T) {
		t.Parallel()
		base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		at := base.Add
		for _, tc := range []struct {
			name      string
			intervals []chatloop.BilledInterval
			want      time.Duration
		}{
			{"empty", nil, 0},
			{"overlapping", []chatloop.BilledInterval{{at(0), at(10 * time.Second)}, {at(0), at(4 * time.Second)}}, 10 * time.Second},
			{"gap", []chatloop.BilledInterval{{at(0), at(3 * time.Second)}, {at(10 * time.Second), at(12 * time.Second)}}, 5 * time.Second},
			{"unsortedContained", []chatloop.BilledInterval{{at(2 * time.Second), at(4 * time.Second)}, {at(0), at(10 * time.Second)}}, 10 * time.Second},
			{"touching", []chatloop.BilledInterval{{at(0), at(3 * time.Second)}, {at(3 * time.Second), at(5 * time.Second)}}, 5 * time.Second},
			{"inverted", []chatloop.BilledInterval{{at(5 * time.Second), at(0)}, {at(0), at(2 * time.Second)}}, 2 * time.Second},
		} {
			require.Equal(t, tc.want, chatloop.BilledIntervalsDuration(tc.intervals), tc.name)
		}
	})
}

func executeToolBatch(t *testing.T, clock *quartz.Mock, opts chatloop.ExecuteLocalToolsOptions) <-chan chatloop.PersistedStep {
	t.Helper()
	opts.Clock = clock
	ch := make(chan chatloop.PersistedStep, 1)
	go func() {
		out, err := chatloop.ExecuteLocalTools(context.Background(), opts)
		assert.NoError(t, err)
		ch <- out
	}()
	return ch
}

func blockingTool(name string, rel <-chan struct{}, resp fantasy.ToolResponse) fantasy.AgentTool {
	return fantasy.NewAgentTool(name, "blocking", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		<-rel
		return resp, nil
	})
}

type serialTool struct{ fantasy.AgentTool }

func (serialTool) SerialToolCalls() bool { return true }

type recordedToolCompletion struct {
	dispatchIndex int
	completedAt   time.Time
}

type recordingToolBillingRecorder struct {
	starts, completions int
	completeCh          chan recordedToolCompletion
}

func (r *recordingToolBillingRecorder) RecordStart(int, time.Time) { r.starts++ }
func (r *recordingToolBillingRecorder) RecordComplete(i int, at time.Time) {
	r.completions++
	if r.completeCh != nil {
		r.completeCh <- recordedToolCompletion{i, at}
	}
}

func TestMetrics(t *testing.T) {
	t.Parallel()

	t.Run("RegistrationAndNop", func(t *testing.T) {
		t.Parallel()
		reg := prometheus.NewRegistry()
		m := chatloop.NewMetrics(reg)
		m.Chats.WithLabelValues(chatloop.StateStreaming)
		m.CompactionTotal.WithLabelValues("anthropic", "m", chatloop.CompactionResultSuccess)
		m.ToolResultSizeBytes.WithLabelValues("anthropic", "m", "test")
		m.ToolErrorsTotal.WithLabelValues("anthropic", "m", "test")
		m.MessageCount.WithLabelValues("anthropic", "m")
		m.PromptSizeBytes.WithLabelValues("anthropic", "m")
		m.ResponseSizeBytes.WithLabelValues("anthropic", "m")
		m.TTFTSeconds.WithLabelValues("anthropic", "m")
		m.StepsTotal.WithLabelValues("anthropic", "m")
		m.StreamRetriesTotal.WithLabelValues("anthropic", "m", string(codersdk.ChatErrorKindTimeout))
		families, err := reg.Gather()
		require.NoError(t, err)
		found := map[string]dto.MetricType{}
		for _, f := range families {
			found[f.GetName()] = f.GetType()
		}
		for name, wantType := range map[string]dto.MetricType{
			"coderd_chatd_chats":                  dto.MetricType_GAUGE,
			"coderd_chatd_message_count":          dto.MetricType_HISTOGRAM,
			"coderd_chatd_prompt_size_bytes":      dto.MetricType_HISTOGRAM,
			"coderd_chatd_response_size_bytes":    dto.MetricType_HISTOGRAM,
			"coderd_chatd_tool_result_size_bytes": dto.MetricType_HISTOGRAM,
			"coderd_chatd_ttft_seconds":           dto.MetricType_HISTOGRAM,
			"coderd_chatd_compaction_total":       dto.MetricType_COUNTER,
			"coderd_chatd_steps_total":            dto.MetricType_COUNTER,
			"coderd_chatd_stream_retries_total":   dto.MetricType_COUNTER,
			"coderd_chatd_tool_errors_total":      dto.MetricType_COUNTER,
		} {
			assert.Equal(t, wantType, found[name], name)
		}

		nop := chatloop.NopMetrics()
		nop.Chats.WithLabelValues("streaming").Inc()
		nop.StepsTotal.WithLabelValues("anthropic", "m").Inc()
		var nilM *chatloop.Metrics
		nilM.RecordStreamRetry("a", "m", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindTimeout})
		nilM.RecordToolError("a", "m", "t")
		nilM.RecordCompaction("a", "m", true, nil)
	})

	t.Run("PromptAndToolResultSizes", func(t *testing.T) {
		t.Parallel()
		size := chatloop.EstimatePromptSize([]fantasy.Message{
			{Role: fantasy.MessageRoleSystem, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "You are a helpful assistant."}}},
			{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "Hello world"}, fantasy.ReasoningPart{Text: "thinking..."}, fantasy.FilePart{Data: []byte("filedata")}}},
			{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "Hi there!"}, fantasy.ToolCallPart{Input: `{"file":"main.go"}`}}},
			{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{fantasy.ToolResultPart{Output: fantasy.ToolResultOutputContentText{Text: "result"}}}},
		})
		assert.Equal(t, 91, size)
		for _, tc := range []struct {
			res  fantasy.ToolResultContent
			want int
		}{
			{fantasy.ToolResultContent{Result: fantasy.ToolResultOutputContentText{Text: "hello"}}, 5},
			{fantasy.ToolResultContent{Result: fantasy.ToolResultOutputContentError{Error: assert.AnError}}, len(assert.AnError.Error())},
			{fantasy.ToolResultContent{Result: fantasy.ToolResultOutputContentMedia{Data: "base64data"}}, 10},
			{fantasy.ToolResultContent{}, 0},
			{fantasy.ToolResultContent{Result: fantasy.ToolResultOutputContentError{}}, 0},
		} {
			assert.Equal(t, tc.want, chatloop.ToolResultSize(tc.res))
		}
	})

	t.Run("RecordCompactionRetryAndToolError", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			compacted bool
			err       error
			wantLabel string
		}{
			{true, nil, chatloop.CompactionResultSuccess},
			{false, assert.AnError, chatloop.CompactionResultError},
			{false, context.DeadlineExceeded, chatloop.CompactionResultTimeout},
			{false, nil, ""},
			{false, context.Canceled, ""},
		} {
			reg := prometheus.NewRegistry()
			chatloop.NewMetrics(reg).RecordCompaction("p", "m", tc.compacted, tc.err)
			if tc.wantLabel == "" {
				assert.Empty(t, gatherFamily(t, reg, "coderd_chatd_compaction_total"))
			} else {
				requireCounter(t, reg, "coderd_chatd_compaction_total", 1, map[string]string{"provider": "p", "model": "m", "result": tc.wantLabel})
			}
		}

		for _, kind := range []codersdk.ChatErrorKind{
			codersdk.ChatErrorKindOverloaded, codersdk.ChatErrorKindRateLimit, codersdk.ChatErrorKindTimeout,
			codersdk.ChatErrorKindStreamSilenceTimeout, codersdk.ChatErrorKindAuth, codersdk.ChatErrorKindConfig,
			codersdk.ChatErrorKindMissingKey, codersdk.ChatErrorKindGeneric,
		} {
			reg := prometheus.NewRegistry()
			chatloop.NewMetrics(reg).RecordStreamRetry("p", "m", chaterror.ClassifiedError{Kind: kind})
			requireCounter(t, reg, "coderd_chatd_stream_retries_total", 1, map[string]string{"kind": string(kind)})
		}

		reg := prometheus.NewRegistry()
		chatloop.NewMetrics(reg).RecordToolError("p", "m", "read_file")
		requireCounter(t, reg, "coderd_chatd_tool_errors_total", 1, map[string]string{"tool_name": "read_file"})
	})

	t.Run("StreamRetryAndResponseSizeMetrics", func(t *testing.T) {
		t.Parallel()
		reg := prometheus.NewRegistry()
		_, err := chatloop.GenerateAssistant(context.Background(), chatloop.GenerateAssistantOptions{
			Model: &chattest.FakeModel{
				ProviderName: "test-provider", ModelName: "test-model",
				StreamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
					return nil, chaterror.WithClassification(xerrors.New("429"), chaterror.ClassifiedError{
						Kind: codersdk.ChatErrorKindRateLimit, Provider: "test-provider", Retryable: true,
					})
				},
			},
			ErrorProvider: "bedrock",
			Metrics:       chatloop.NewMetrics(reg),
		})
		require.Error(t, err)
		require.Equal(t, "bedrock", chaterror.Classify(err).Provider)
		requireCounter(t, reg, "coderd_chatd_stream_retries_total", 1, map[string]string{"provider": "test-provider", "kind": string(codersdk.ChatErrorKindRateLimit)})

		reg2 := prometheus.NewRegistry()
		_, err = chatloop.GenerateAssistant(context.Background(), chatloop.GenerateAssistantOptions{
			Model: &chattest.FakeModel{
				ProviderName: "test-provider", ModelName: "test-model",
				StreamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) { return nil, context.Canceled },
			},
			Metrics: chatloop.NewMetrics(reg2),
		})
		require.Error(t, err)
		requireCounter(t, reg2, "coderd_chatd_stream_retries_total", 1, map[string]string{"kind": string(codersdk.ChatErrorKindTimeout)})

		for _, tc := range []struct {
			name      string
			parts     []fantasy.StreamPart
			wantBytes int
		}{
			{"Success", []fantasy.StreamPart{{Type: fantasy.StreamPartTypeTextStart, ID: "1"}, {Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: "hello"}, {Type: fantasy.StreamPartTypeTextEnd, ID: "1"}, {Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop}}, 5},
			{"StreamError", []fantasy.StreamPart{{Type: fantasy.StreamPartTypeTextStart, ID: "1"}, {Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: "hello"}, {Type: fantasy.StreamPartTypeError, Error: xerrors.New("reset")}}, 5},
			{"ReasoningStart", []fantasy.StreamPart{{Type: fantasy.StreamPartTypeReasoningStart, ID: "r", Delta: "plan"}}, 4},
			{"ReasoningDelta", []fantasy.StreamPart{{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r", Delta: "planning"}}, 8},
			{"ToolCallSummaryNotCounted", []fantasy.StreamPart{{Type: fantasy.StreamPartTypeToolCall, ID: "c", ToolCallName: "calc", ToolCallInput: `{"op":"add"}`}}, 0},
			{"StreamedToolCallCountedOnce", []fantasy.StreamPart{
				{Type: fantasy.StreamPartTypeToolInputStart, ID: "c", ToolCallName: "calc", Delta: `{"op`},
				{Type: fantasy.StreamPartTypeToolInputDelta, ID: "c", Delta: `":"ad`},
				{Type: fantasy.StreamPartTypeToolInputEnd, ID: "c", Delta: `d"}`},
				{Type: fantasy.StreamPartTypeToolCall, ID: "c", ToolCallName: "calc", ToolCallInput: `{"op":"add"}`},
				{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls},
			}, len(`{"op":"add"}`)},
		} {
			r := prometheus.NewRegistry()
			_, _ = chatloop.GenerateAssistant(context.Background(), chatloop.GenerateAssistantOptions{
				Model: &chattest.FakeModel{
					ProviderName: "p", ModelName: "m",
					StreamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
						return func(yield func(fantasy.StreamPart) bool) {
							for _, p := range tc.parts {
								if !yield(p) {
									return
								}
							}
						}, nil
					},
				},
				Metrics: chatloop.NewMetrics(r),
			})
			ms := gatherFamily(t, r, "coderd_chatd_response_size_bytes")
			require.Len(t, ms, 1, tc.name)
			require.Equal(t, float64(tc.wantBytes), ms[0].GetHistogram().GetSampleSum(), tc.name)
		}
	})
}
