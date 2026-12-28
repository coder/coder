package mcp

import (
	"errors"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/prometheus/client_golang/prometheus"
)

// EventMetrics measures events/poll. A nil *EventMetrics records nothing.
type EventMetrics struct {
	pollDuration    *prometheus.HistogramVec
	deliveryLatency *prometheus.HistogramVec
}

// NewEventMetrics creates the events/poll metrics and registers them with
// reg.
func NewEventMetrics(reg prometheus.Registerer) *EventMetrics {
	m := &EventMetrics{
		pollDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "mcp_producer_events",
			Name:      "poll_duration_seconds",
			Help:      "Time to answer one events/poll request, by event type and result (ok, invalid_params or error).",
			Buckets:   prometheus.DefBuckets,
		}, []string{"event_type", "result"}),
		deliveryLatency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "mcp_producer_events",
			Name:      "created_to_delivered_seconds",
			// Postgres keeps no commit time by default, so the start
			// is the row's created_at: the start of the writing
			// transaction.
			Help: "Time from the start of the transaction that wrote an event to an events/poll response that returned it, by event type. " +
				"It includes how long the writing transaction ran, and a client that polls an old cursor again observes the event again.",
			// From 0.5 seconds to about 4.5 hours.
			Buckets: prometheus.ExponentialBuckets(0.5, 2, 16),
		}, []string{"event_type"}),
	}
	reg.MustRegister(m.pollDuration, m.deliveryLatency)
	return m
}

func (m *EventMetrics) observePoll(eventType string, d time.Duration, err error) {
	if m == nil {
		return
	}
	result := "ok"
	var rpcErr *jsonrpc.Error
	switch {
	case err == nil:
	case errors.As(err, &rpcErr) && rpcErr.Code == codeInvalidParams:
		// A client mistake, kept apart so that server errors can alert.
		result = "invalid_params"
	default:
		result = "error"
	}
	m.pollDuration.WithLabelValues(eventType, result).Observe(d.Seconds())
}

func (m *EventMetrics) observeDelivery(eventType string, latency time.Duration) {
	if m == nil {
		return
	}
	m.deliveryLatency.WithLabelValues(eventType).Observe(latency.Seconds())
}
