package shareexpiry

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Metrics counts the events of workspace access requests and the ends of
// the shares they gave. The HTTP handlers and the cleaner share one value,
// so each event is counted once, wherever it happens.
type Metrics struct {
	requests    *prometheus.CounterVec
	sharesEnded *prometheus.CounterVec
}

// NewMetrics creates the counters and registers them when reg is not nil.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "workspace_access",
			Name:      "request_events_total",
			Help:      "Total number of workspace access request events, by event.",
		}, []string{"event"}),
		sharesEnded: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "workspace_access",
			Name:      "shares_ended_total",
			Help:      "Total number of workspace shares that ended, by cause. The causes revoked and replaced count only access that came from a request.",
		}, []string{"cause"}),
	}
	if reg != nil {
		m.MustRegister(reg)
	}
	return m
}

// MustRegister registers the counters with one more registry.
func (m *Metrics) MustRegister(reg prometheus.Registerer) {
	reg.MustRegister(m.requests, m.sharesEnded)
}

// Count counts one event. It takes the fields of the event's audit entry,
// so a metric cannot name an event the audit log does not hold.
func (m *Metrics) Count(fields AuditFields) {
	if m == nil {
		return
	}
	if fields.Event == EventShareEnded {
		m.sharesEnded.WithLabelValues(fields.Cause).Inc()
		return
	}
	m.requests.WithLabelValues(fields.Event).Inc()
}
