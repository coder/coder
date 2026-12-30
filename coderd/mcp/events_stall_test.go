package mcp_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	mcpserver "github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type fakeLagSource struct {
	mu         sync.Mutex
	head       mcpserver.EventHead
	pendingAge time.Duration
}

func (f *fakeLagSource) Head(context.Context) (mcpserver.EventHead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.head, nil
}

func (f *fakeLagSource) PendingAge(context.Context, string) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pendingAge, nil
}

func (f *fakeLagSource) set(xmin int64, pendingAge time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head = mcpserver.EventHead{Cursor: mcpserver.EventCursor{Xid: xmin}, NextXid: 100}
	f.pendingAge = pendingAge
}

// messageSink records the messages of log entries at warn level or above.
type messageSink struct {
	mu       sync.Mutex
	messages []string
}

func (s *messageSink) LogEntry(_ context.Context, e slog.SinkEntry) {
	if e.Level < slog.LevelInfo {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, e.Level.String()+": "+e.Message)
}

func (*messageSink) Sync() {}

func (s *messageSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

// TestEventStallMonitor checks that the monitor reports a transaction that
// holds back delivery in its gauges, and logs one warning per stall.
func TestEventStallMonitor(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	clk := quartz.NewMock(t)
	reg := prometheus.NewRegistry()
	src := &fakeLagSource{}
	src.set(10, 0)
	sink := &messageSink{}
	trap := clk.Trap().NewTicker("mcp_events_stall")
	defer trap.Close()

	runCtx, cancel := context.WithCancel(ctx)
	done := mcpserver.NewEventStallMonitor(src, mcpserver.NewEventStallMetrics(reg), slog.Make(sink), clk).Run(runCtx)
	t.Cleanup(func() {
		cancel()
		<-done
	})
	trap.MustWait(ctx).MustRelease(ctx)

	// gauge returns the gauge value, or -1 before the first sample sets it.
	gauge := func(name string, labels ...string) float64 {
		t.Helper()
		metrics, err := reg.Gather()
		require.NoError(t, err)
		value := -1.0
		testutil.PromGaugeAssertion(t, metrics, func(in float64) bool {
			value = in
			return true
		}, name, labels...)
		return value
	}
	tick := func() {
		t.Helper()
		clk.Advance(15 * time.Second).MustWait(ctx)
	}
	awaitGauge := func(want float64, name string, labels ...string) {
		t.Helper()
		testutil.Eventually(ctx, t, func(context.Context) bool {
			return gauge(name, labels...) == want
		}, testutil.IntervalFast)
	}
	awaitMessages := func(want ...string) {
		t.Helper()
		testutil.Eventually(ctx, t, func(context.Context) bool {
			return sink.count() == len(want)
		}, testutil.IntervalFast)
		sink.mu.Lock()
		defer sink.mu.Unlock()
		for i, prefix := range want {
			require.Contains(t, sink.messages[i], prefix)
		}
	}

	t.Log("Step: the same xmin for a minute warns once")
	for range 4 {
		tick()
	}
	awaitGauge(60, "coderd_mcp_producer_events_head_stuck_seconds")
	awaitMessages("WARN: a long transaction holds back")
	tick()
	awaitGauge(75, "coderd_mcp_producer_events_head_stuck_seconds")
	require.Equal(t, 1, sink.count(), "one warning per stall")

	t.Log("Step: a new xmin ends the stall")
	src.set(11, 0)
	tick()
	awaitGauge(0, "coderd_mcp_producer_events_head_stuck_seconds")
	awaitMessages("WARN: a long transaction holds back", "INFO: delivery of MCP producer events resumed")

	t.Log("Step: an event that waits for two minutes warns again")
	src.set(12, 2*time.Minute)
	tick()
	awaitGauge(120, "coderd_mcp_producer_events_pending_age_seconds", mcpserver.EventWorkspaceBuildCompleted)
	awaitMessages("WARN: a long transaction holds back", "INFO: delivery of MCP producer events resumed", "WARN: a long transaction holds back")
}
