package chatloop

import (
	"context"
	"iter"
	"slices"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/quartz"
)

func streamFromParts(parts ...fantasy.StreamPart) fantasy.StreamResponse {
	return iter.Seq[fantasy.StreamPart](func(yield func(fantasy.StreamPart) bool) {
		for _, part := range parts {
			if !yield(part) {
				return
			}
		}
	})
}

func textStreamParts(id, delta string, finish fantasy.FinishReason) []fantasy.StreamPart {
	return []fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeTextStart, ID: id},
		{Type: fantasy.StreamPartTypeTextDelta, ID: id, Delta: delta},
		{Type: fantasy.StreamPartTypeTextEnd, ID: id},
		{Type: fantasy.StreamPartTypeFinish, FinishReason: finish},
	}
}

func summaryTextStream() fantasy.StreamResponse {
	return streamFromParts(
		fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "text"},
		fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "text", Delta: "summary"},
		fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "text"},
		fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, ID: "msg_summary", FinishReason: fantasy.FinishReasonStop},
	)
}

func textMessage(role fantasy.MessageRole, text string) fantasy.Message {
	return fantasy.Message{
		Role:    role,
		Content: []fantasy.MessagePart{fantasy.TextPart{Text: text}},
	}
}

func fakeStreamModel(provider, model string, fn func(context.Context, fantasy.Call) (fantasy.StreamResponse, error)) *chattest.FakeModel {
	return &chattest.FakeModel{ProviderName: provider, ModelName: model, StreamFn: fn}
}

func staticStreamModel(provider, model string, parts ...fantasy.StreamPart) *chattest.FakeModel {
	return fakeStreamModel(provider, model, func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
		return streamFromParts(parts...), nil
	})
}

func simpleTool(name string, fn func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error)) fantasy.AgentTool {
	return fantasy.NewAgentTool(name, "test tool", func(ctx context.Context, _ struct{}, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fn(ctx, call)
	})
}

func requireToolResultError(t *testing.T, result fantasy.ToolResultContent, expected string) {
	t.Helper()
	output, ok := result.Result.(fantasy.ToolResultOutputContentError)
	require.Truef(t, ok, "expected error tool result, got %T", result.Result)
	require.EqualError(t, output.Error, expected)
}

type stageMetricsFixture struct {
	tracer   *StageTracer
	spans    *tracetest.SpanRecorder
	registry *prometheus.Registry
	metrics  *Metrics
	clock    *quartz.Mock
}

func newStageMetricsFixture(t *testing.T) stageMetricsFixture {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
	registry := prometheus.NewRegistry()
	metrics := NewMetricsWithOptions(registry, MetricsOptions{StageMetrics: true})
	clock := quartz.NewMock(t)
	return stageMetricsFixture{
		tracer:   NewStageTracer(provider, metrics, WithClock(clock)),
		spans:    recorder,
		registry: registry,
		metrics:  metrics,
		clock:    clock,
	}
}

func (f stageMetricsFixture) guardedStream(
	ctx context.Context,
	stageModel StageModel,
	open func(context.Context) (fantasy.StreamResponse, error),
) (guardedAttempt, error) {
	return guardedStream(ctx, "anthropic", "claude", f.clock, time.Minute, open, f.metrics, f.tracer, stageModel)
}

func (f stageMetricsFixture) requireUnobservedTTFT(t *testing.T, wantErr string) {
	t.Helper()
	span := endedSpan(t, f.spans, StageTimeToFirstToken)
	require.Equal(t, codes.Error, span.Status().Code)
	require.Equal(t, wantErr, recordedErrorMessage(t, span))
	_, ok := stageSampleCount(t, f.registry, StageTimeToFirstToken)
	require.False(t, ok)
	count, _ := histogramTotals(t, f.registry, "coderd_chatd_ttft_seconds")
	require.Zero(t, count)
}

func (f stageMetricsFixture) requireObservedTTFT(t *testing.T, want time.Duration) {
	t.Helper()
	require.Equal(t, codes.Unset, endedSpan(t, f.spans, StageTimeToFirstToken).Status().Code)
	stage, ok := stageSeries(t, f.registry, "coderd_chatd_stage_duration_seconds", StageTimeToFirstToken)
	require.True(t, ok)
	require.Equal(t, uint64(1), stage.GetHistogram().GetSampleCount())
	require.InDelta(t, want.Seconds(), stage.GetHistogram().GetSampleSum(), 1e-9)
	count, sum := histogramTotals(t, f.registry, "coderd_chatd_ttft_seconds")
	require.Equal(t, uint64(1), count)
	require.Equal(t, stage.GetHistogram().GetSampleSum(), sum)
}

func familyMetrics(t *testing.T, registry *prometheus.Registry, name string) []*dto.Metric {
	t.Helper()
	families, err := registry.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == name {
			return family.GetMetric()
		}
	}
	return nil
}

func metricLabel(metric *dto.Metric, name string) string {
	for _, label := range metric.GetLabel() {
		if label.GetName() == name {
			return label.GetValue()
		}
	}
	return ""
}

func stageSeries(t *testing.T, registry *prometheus.Registry, family string, stage Stage) (*dto.Metric, bool) {
	t.Helper()
	for _, metric := range familyMetrics(t, registry, family) {
		if metricLabel(metric, "stage") == string(stage) {
			return metric, true
		}
	}
	return nil, false
}

func stageSampleCount(t *testing.T, registry *prometheus.Registry, stage Stage) (uint64, bool) {
	t.Helper()
	metric, ok := stageSeries(t, registry, "coderd_chatd_stage_duration_seconds", stage)
	return metric.GetHistogram().GetSampleCount(), ok
}

func histogramTotals(t *testing.T, registry *prometheus.Registry, name string) (uint64, float64) {
	t.Helper()
	var count uint64
	var sum float64
	for _, metric := range familyMetrics(t, registry, name) {
		count += metric.GetHistogram().GetSampleCount()
		sum += metric.GetHistogram().GetSampleSum()
	}
	return count, sum
}

func spanStage(span sdktrace.ReadOnlySpan) Stage { return Stage(chattest.SpanStage(span)) }

func endedSpan(t *testing.T, spans *tracetest.SpanRecorder, stage Stage) sdktrace.ReadOnlySpan {
	t.Helper()
	var found sdktrace.ReadOnlySpan
	for _, span := range spans.Ended() {
		if spanStage(span) != stage {
			continue
		}
		require.Nil(t, found, "more than one %s span", stage)
		found = span
	}
	require.NotNil(t, found, "no %s span", stage)
	return found
}

func requireEndedBefore(t *testing.T, spans *tracetest.SpanRecorder, first, second Stage) {
	t.Helper()
	var names []string
	for _, span := range spans.Ended() {
		if stage := spanStage(span); stage == first || stage == second {
			names = append(names, string(stage))
		}
	}
	require.Equal(t, []string{string(first), string(second)}, names)
}

func recordedErrorMessage(t *testing.T, span sdktrace.ReadOnlySpan) string {
	t.Helper()
	for _, event := range span.Events() {
		if event.Name != semconv.ExceptionEventName {
			continue
		}
		for _, attr := range event.Attributes {
			if attr.Key == semconv.ExceptionMessageKey {
				return attr.Value.AsString()
			}
		}
	}
	t.Fatalf("span %s recorded no error", span.Name())
	return ""
}

func requireNoAttribute(t *testing.T, span sdktrace.ReadOnlySpan, key string) {
	t.Helper()
	for _, attr := range span.Attributes() {
		require.NotEqual(t, key, string(attr.Key), "span %s has %s", span.Name(), key)
	}
}

func spanAttribute(t *testing.T, span sdktrace.ReadOnlySpan, key string) string {
	t.Helper()
	for _, attr := range span.Attributes() {
		if string(attr.Key) == key {
			return attr.Value.AsString()
		}
	}
	t.Fatalf("span %s has no %s attribute", span.Name(), key)
	return ""
}

type recordingSampler struct {
	mu     sync.Mutex
	params []sdktrace.SamplingParameters
}

func (s *recordingSampler) ShouldSample(p sdktrace.SamplingParameters) sdktrace.SamplingResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.Attributes = slices.Clone(p.Attributes)
	s.params = append(s.params, p)
	return sdktrace.SamplingResult{Decision: sdktrace.RecordAndSample}
}

func (*recordingSampler) Description() string { return "recording" }

func (s *recordingSampler) find(name string) (sdktrace.SamplingParameters, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.params {
		if p.Name == name {
			return p, true
		}
	}
	return sdktrace.SamplingParameters{}, false
}

func drainStream(stream fantasy.StreamResponse) int {
	n := 0
	for range stream {
		n++
	}
	return n
}
