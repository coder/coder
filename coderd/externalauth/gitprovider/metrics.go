package gitprovider

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Metrics records response cache activity for git providers. Create
// one Metrics per registry with NewMetrics and share it across
// providers via WithMetrics; constructing a second Metrics on the
// same registry panics on duplicate registration.
type Metrics struct {
	cacheLookups     *prometheus.CounterVec
	cacheNotModified *prometheus.CounterVec
}

// NewMetrics creates the git provider metrics and registers them with
// reg. A nil reg creates unregistered metrics.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	factory := promauto.With(reg)
	return &Metrics{
		cacheLookups: factory.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "gitprovider",
			Name:      "response_cache_lookups_total",
			Help:      "The total number of git provider response cache lookups. 'result' is 'hit' when a cached ETag was sent as a conditional request, or 'miss' otherwise.",
		}, []string{"provider_id", "result"}),
		cacheNotModified: factory.NewCounterVec(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "gitprovider",
			Name:      "response_cache_not_modified_total",
			Help:      "The total number of conditional git provider requests answered with 304 Not Modified and served from the response cache.",
		}, []string{"provider_id"}),
	}
}

// Values of the result label on response_cache_lookups_total.
const (
	cacheLookupHit  = "hit"
	cacheLookupMiss = "miss"
)

func (m *Metrics) recordLookup(providerID, result string) {
	if m == nil {
		return
	}
	m.cacheLookups.WithLabelValues(providerID, result).Inc()
}

func (m *Metrics) recordNotModified(providerID string) {
	if m == nil {
		return
	}
	m.cacheNotModified.WithLabelValues(providerID).Inc()
}
