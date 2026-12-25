package chatstate

import (
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics records one observation per [ChatMachine.Update] so operators
// can see how many transactions each transition shape costs and where the
// time goes: waiting for a pooled connection, waiting for the chat row
// lock, running the callback while holding the row, and committing.
// A nil *Metrics is a no-op.
type Metrics struct {
	duration *prometheus.HistogramVec
	phase    *prometheus.HistogramVec
}

// NewMetrics creates and registers the transition metrics.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace:                       "coderd",
			Subsystem:                       "chatd",
			Name:                            "transition_duration_seconds",
			Help:                            "Wall time of one ChatMachine.Update from before BeginTx to after commit or rollback. The transition label lists the transitions the callback ran, joined by '+'.",
			NativeHistogramBucketFactor:     1.1,
			NativeHistogramMaxBucketNumber:  100,
			NativeHistogramMinResetDuration: time.Hour,
		}, []string{"transition", "outcome"}),
		phase: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace:                       "coderd",
			Subsystem:                       "chatd",
			Name:                            "transition_phase_seconds",
			Help:                            "Wall time of each phase of one ChatMachine.Update: pre_lock (BeginTx, including waiting for a pooled connection), lock_wait (the row lock statement), callback (statements run while holding the row), commit (COMMIT or ROLLBACK).",
			NativeHistogramBucketFactor:     1.1,
			NativeHistogramMaxBucketNumber:  100,
			NativeHistogramMinResetDuration: time.Hour,
		}, []string{"transition", "outcome", "phase"}),
	}
	reg.MustRegister(m.duration, m.phase)
	return m
}

// transitionPhases are the boundaries Update records for one transaction.
// lockStart is zero when BeginTx failed and callbackEnd is zero when the
// lock failed; phases after a zero boundary are not observed.
type transitionPhases struct {
	start       time.Time
	lockStart   time.Time
	lockEnd     time.Time
	callbackEnd time.Time
	end         time.Time
}

func (m *Metrics) observe(transitions []Transition, err error, phases transitionPhases) {
	if m == nil {
		return
	}
	label := "none"
	if len(transitions) > 0 {
		names := make([]string, len(transitions))
		for i, t := range transitions {
			names[i] = string(t)
		}
		label = strings.Join(names, "+")
	}
	outcome := "committed"
	if err != nil {
		outcome = "rolled_back"
	}
	m.duration.WithLabelValues(label, outcome).Observe(phases.end.Sub(phases.start).Seconds())
	if phases.lockStart.IsZero() {
		return
	}
	m.phase.WithLabelValues(label, outcome, "pre_lock").Observe(phases.lockStart.Sub(phases.start).Seconds())
	m.phase.WithLabelValues(label, outcome, "lock_wait").Observe(phases.lockEnd.Sub(phases.lockStart).Seconds())
	if phases.callbackEnd.IsZero() {
		return
	}
	m.phase.WithLabelValues(label, outcome, "callback").Observe(phases.callbackEnd.Sub(phases.lockEnd).Seconds())
	m.phase.WithLabelValues(label, outcome, "commit").Observe(phases.end.Sub(phases.callbackEnd).Seconds())
}
