package mcp

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"cdr.dev/slog/v3"
	"github.com/coder/quartz"
)

const (
	// eventStallSampleInterval is how often the stall monitor samples the
	// outbox.
	eventStallSampleInterval = 15 * time.Second
	// eventStallWarnAfter is how long delivery can be held back before the
	// stall monitor logs a warning.
	eventStallWarnAfter = time.Minute
)

// EventLagSource reports how far readers of the outbox are held back.
type EventLagSource interface {
	// Head returns the current EventHead.
	Head(ctx context.Context) (EventHead, error)
	// PendingAge returns the age of the oldest committed event of the type
	// that readers cannot see yet, or 0 when none waits.
	PendingAge(ctx context.Context, eventType string) (time.Duration, error)
}

// EventStallMetrics are the gauges of the stall monitor.
type EventStallMetrics struct {
	pendingAge *prometheus.GaugeVec
	headStuck  prometheus.Gauge
}

// NewEventStallMetrics creates the stall monitor gauges and registers them
// with reg.
func NewEventStallMetrics(reg prometheus.Registerer) *EventStallMetrics {
	m := &EventStallMetrics{
		pendingAge: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "coderd",
			Subsystem: "mcp_producer_events",
			Name:      "pending_age_seconds",
			Help:      "Age of the oldest committed event that events/poll cannot return yet because an older transaction is still open, by event type. 0 when no event waits.",
		}, []string{"event_type"}),
		headStuck: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "coderd",
			Subsystem: "mcp_producer_events",
			Name:      "head_stuck_seconds",
			Help:      "Time for which the oldest open transaction of the Postgres cluster has not changed. Events written after it wait until it ends.",
		}),
	}
	reg.MustRegister(m.pendingAge, m.headStuck)
	return m
}

// EventStallMonitor samples the outbox and reports when one long
// transaction holds back delivery for every reader. Events become readable
// only once every older transaction of the cluster ends, so the latency
// histogram, which only samples delivered events, cannot show such a stall.
type EventStallMonitor struct {
	src     EventLagSource
	metrics *EventStallMetrics
	logger  slog.Logger
	clock   quartz.Clock

	lastXmin   int64
	stuckSince time.Time
	warned     bool
}

// NewEventStallMonitor returns a monitor that reads src and sets metrics.
func NewEventStallMonitor(src EventLagSource, metrics *EventStallMetrics, logger slog.Logger, clock quartz.Clock) *EventStallMonitor {
	return &EventStallMonitor{src: src, metrics: metrics, logger: logger, clock: clock}
}

// Run samples the outbox until ctx is done. The returned channel closes
// when Run returns.
func (m *EventStallMonitor) Run(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.sample(ctx)
		ticker := m.clock.NewTicker(eventStallSampleInterval, "mcp_events_stall")
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.sample(ctx)
			}
		}
	}()
	return done
}

func (m *EventStallMonitor) sample(ctx context.Context) {
	now := m.clock.Now()
	head, err := m.src.Head(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.logger.Warn(ctx, "sample MCP producer events head", slog.Error(err))
		}
		return
	}
	switch {
	case head.Cursor.Xid >= head.NextXid:
		// No transaction that wrote anything is open. 0 is never a
		// transaction ID, so the next open transaction starts a new
		// interval.
		m.lastXmin, m.stuckSince = 0, now
	case head.Cursor.Xid != m.lastXmin:
		m.lastXmin, m.stuckSince = head.Cursor.Xid, now
	}
	stuck := now.Sub(m.stuckSince)
	m.metrics.headStuck.Set(stuck.Seconds())

	var oldest time.Duration
	for _, et := range EventCatalog {
		age, err := m.src.PendingAge(ctx, et.Name)
		if err != nil {
			if ctx.Err() == nil {
				m.logger.Warn(ctx, "sample MCP producer events pending age", slog.F("event_type", et.Name), slog.Error(err))
			}
			return
		}
		m.metrics.pendingAge.WithLabelValues(et.Name).Set(age.Seconds())
		oldest = max(oldest, age)
	}

	stalled := stuck >= eventStallWarnAfter || oldest >= eventStallWarnAfter
	switch {
	case stalled && !m.warned:
		m.warned = true
		m.logger.Warn(ctx, "a long transaction holds back MCP producer events; find it in pg_stat_activity by backend_xid or backend_xmin",
			slog.F("xmin", head.Cursor.Xid),
			slog.F("head_stuck", stuck),
			slog.F("oldest_pending_event_age", oldest))
	case !stalled && m.warned:
		m.warned = false
		m.logger.Info(ctx, "delivery of MCP producer events resumed", slog.F("xmin", head.Cursor.Xid))
	}
}
