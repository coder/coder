package workspacetraffic

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/coder/coder/v2/codersdk"
)

const (
	connectionLabelMethod = "method"
	connectionLabelReason = "reason"

	// Connection methods. Each runner uses exactly one.
	connectionMethodApp         = "app"
	connectionMethodSSH         = "ssh"
	connectionMethodWebTerminal = "web_terminal"

	// Connection failure reasons. Keep this set fixed so the failure series
	// stay bounded regardless of how many runners share the metrics.
	connectionFailureCanceled  = "canceled"
	connectionFailureTimeout   = "timeout"
	connectionFailureAuth      = "auth"
	connectionFailureHTTP4xx   = "http_4xx"
	connectionFailureHTTP5xx   = "http_5xx"
	connectionFailureHTTPOther = "http_other"
	connectionFailureNetwork   = "network"
	connectionFailureOther     = "other"
)

var connectionFailureReasons = []string{
	connectionFailureCanceled,
	connectionFailureTimeout,
	connectionFailureAuth,
	connectionFailureHTTP4xx,
	connectionFailureHTTP5xx,
	connectionFailureHTTPOther,
	connectionFailureNetwork,
	connectionFailureOther,
}

// Handshakes through coderd, a workspace proxy, and the agent can take tens
// of seconds under load, beyond the default histogram buckets.
var connectionHandshakeLatencyBuckets = []float64{
	0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120,
}

// Metrics holds the Prometheus metrics emitted by the workspace traffic
// scaletest. The byte, error, and latency metrics use the label names passed
// to NewMetrics. The connection metrics are aggregate and only use the fixed
// method and reason labels, so their series count does not grow with the
// number of runners.
type Metrics struct {
	BytesReadTotal      prometheus.CounterVec
	BytesWrittenTotal   prometheus.CounterVec
	ReadErrorsTotal     prometheus.CounterVec
	WriteErrorsTotal    prometheus.CounterVec
	ReadLatencySeconds  prometheus.HistogramVec
	WriteLatencySeconds prometheus.HistogramVec
	LabelNames          []string

	ConnectionAttemptsTotal           *prometheus.CounterVec
	ConnectionsEstablishedTotal       *prometheus.CounterVec
	ConnectionsActive                 *prometheus.GaugeVec
	ConnectionFailuresTotal           *prometheus.CounterVec
	ConnectionHandshakeLatencySeconds *prometheus.HistogramVec
}

// NewMetrics registers the workspace traffic metrics with reg. Pass no label
// names to aggregate byte, error, and latency metrics across all runners;
// each ConnMetrics returned by ReadMetrics and WriteMetrics still tracks its
// own byte total for per-runner results and validation.
func NewMetrics(reg prometheus.Registerer, labelNames ...string) *Metrics {
	m := &Metrics{
		BytesReadTotal: *prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "bytes_read_total",
		}, labelNames),
		BytesWrittenTotal: *prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "bytes_written_total",
		}, labelNames),
		ReadErrorsTotal: *prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "read_errors_total",
		}, labelNames),
		WriteErrorsTotal: *prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "write_errors_total",
		}, labelNames),
		ReadLatencySeconds: *prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "read_latency_seconds",
		}, labelNames),
		WriteLatencySeconds: *prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "write_latency_seconds",
		}, labelNames),
		ConnectionAttemptsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "workspace_traffic_connection_attempts_total",
			Help:      "Total number of workspace traffic connection attempts.",
		}, []string{connectionLabelMethod}),
		ConnectionsEstablishedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "workspace_traffic_connections_established_total",
			Help:      "Total number of workspace traffic connections established.",
		}, []string{connectionLabelMethod}),
		ConnectionsActive: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "workspace_traffic_connections_active",
			Help:      "Current number of established workspace traffic connections that are not yet closed.",
		}, []string{connectionLabelMethod}),
		ConnectionFailuresTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "workspace_traffic_connection_failures_total",
			Help:      "Total number of failed workspace traffic connection attempts, by failure reason.",
		}, []string{connectionLabelMethod, connectionLabelReason}),
		ConnectionHandshakeLatencySeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "scaletest",
			Name:      "workspace_traffic_connection_handshake_latency_seconds",
			Help:      "Time in seconds to establish a workspace traffic connection.",
			Buckets:   connectionHandshakeLatencyBuckets,
		}, []string{connectionLabelMethod}),
	}

	reg.MustRegister(m.BytesReadTotal)
	reg.MustRegister(m.BytesWrittenTotal)
	reg.MustRegister(m.ReadErrorsTotal)
	reg.MustRegister(m.WriteErrorsTotal)
	reg.MustRegister(m.ReadLatencySeconds)
	reg.MustRegister(m.WriteLatencySeconds)
	reg.MustRegister(m.ConnectionAttemptsTotal)
	reg.MustRegister(m.ConnectionsEstablishedTotal)
	reg.MustRegister(m.ConnectionsActive)
	reg.MustRegister(m.ConnectionFailuresTotal)
	reg.MustRegister(m.ConnectionHandshakeLatencySeconds)
	return m
}

// initConnection creates the connection series for method with zero values,
// so a scrape can tell a method without failures from one that never ran.
func (m *Metrics) initConnection(method string) {
	if m == nil {
		return
	}
	m.ConnectionAttemptsTotal.WithLabelValues(method)
	m.ConnectionsEstablishedTotal.WithLabelValues(method)
	m.ConnectionsActive.WithLabelValues(method)
	m.ConnectionHandshakeLatencySeconds.WithLabelValues(method)
	for _, reason := range connectionFailureReasons {
		m.ConnectionFailuresTotal.WithLabelValues(method, reason)
	}
}

func (m *Metrics) connectionAttempted(method string) {
	if m == nil {
		return
	}
	m.ConnectionAttemptsTotal.WithLabelValues(method).Inc()
}

func (m *Metrics) connectionFailed(method string, err error) {
	if m == nil {
		return
	}
	m.ConnectionFailuresTotal.WithLabelValues(method, connectionFailureReason(err)).Inc()
}

func (m *Metrics) connectionEstablished(method string, handshakeSeconds float64) {
	if m == nil {
		return
	}
	m.ConnectionsEstablishedTotal.WithLabelValues(method).Inc()
	m.ConnectionHandshakeLatencySeconds.WithLabelValues(method).Observe(handshakeSeconds)
	m.ConnectionsActive.WithLabelValues(method).Inc()
}

func (m *Metrics) connectionClosed(method string) {
	if m == nil {
		return
	}
	m.ConnectionsActive.WithLabelValues(method).Dec()
}

// connectionFailureReason maps a connection error to one of the fixed
// connectionFailureReasons.
func connectionFailureReason(err error) string {
	if errors.Is(err, context.Canceled) {
		return connectionFailureCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return connectionFailureTimeout
	}
	if sdkErr, ok := errors.AsType[*codersdk.Error](err); ok {
		return httpStatusFailureReason(sdkErr.StatusCode())
	}
	if statusErr, ok := errors.AsType[*handshakeStatusError](err); ok {
		if statusErr.loginRedirect {
			return connectionFailureAuth
		}
		return httpStatusFailureReason(statusErr.statusCode)
	}
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return connectionFailureTimeout
	}
	if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr != nil {
		return connectionFailureNetwork
	}
	if dnsErr, ok := errors.AsType[*net.DNSError](err); ok && dnsErr != nil {
		return connectionFailureNetwork
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return connectionFailureNetwork
	}
	return connectionFailureOther
}

func httpStatusFailureReason(code int) string {
	switch {
	case code == http.StatusUnauthorized, code == http.StatusForbidden:
		return connectionFailureAuth
	case code >= 400 && code < 500:
		return connectionFailureHTTP4xx
	case code >= 500 && code < 600:
		return connectionFailureHTTP5xx
	default:
		return connectionFailureHTTPOther
	}
}

func (m *Metrics) ReadMetrics(lvs ...string) ConnMetrics {
	return &connMetrics{
		addError:       m.ReadErrorsTotal.WithLabelValues(lvs...).Add,
		observeLatency: m.ReadLatencySeconds.WithLabelValues(lvs...).Observe,
		addTotal:       m.BytesReadTotal.WithLabelValues(lvs...).Add,
	}
}

func (m *Metrics) WriteMetrics(lvs ...string) ConnMetrics {
	return &connMetrics{
		addError:       m.WriteErrorsTotal.WithLabelValues(lvs...).Add,
		observeLatency: m.WriteLatencySeconds.WithLabelValues(lvs...).Observe,
		addTotal:       m.BytesWrittenTotal.WithLabelValues(lvs...).Add,
	}
}

type ConnMetrics interface {
	AddError(float64)
	ObserveLatency(float64)
	AddTotal(float64)
	GetTotalBytes() int64
}

type connMetrics struct {
	addError       func(float64)
	observeLatency func(float64)
	addTotal       func(float64)
	total          atomic.Int64
}

func (c *connMetrics) AddError(f float64) {
	c.addError(f)
}

func (c *connMetrics) ObserveLatency(f float64) {
	c.observeLatency(f)
}

func (c *connMetrics) AddTotal(f float64) {
	c.total.Add(int64(f))
	c.addTotal(f)
}

func (c *connMetrics) GetTotalBytes() int64 {
	return c.total.Load()
}
