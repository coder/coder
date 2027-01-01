package chatloop

import (
	"strings"

	"charm.land/fantasy"

	"github.com/coder/coder/v2/codersdk"
)

const (
	// ExperimentArmBaseline is the arm of a turn that an experiment could have
	// changed but did not, because it is off for the chat owner.
	ExperimentArmBaseline = "baseline"
	// ExperimentArmOn is the variant of an experiment that has only one.
	ExperimentArmOn = "on"
)

// ExperimentArms holds the arm of each user-scoped experiment in a turn: the
// baseline, or the variant that the experiment applied. An experiment that
// could not have changed the turn has no arm.
type ExperimentArms map[codersdk.Experiment]string

// withExperimentLabels appends one label per user-scoped experiment, named
// after it with underscores. All experiments share the series, so the arms of
// one can be compared alone or within a combination of the others. The metrics
// docs generator cannot see these labels, so scripts/metricsdocgen/metrics
// lists the fixed ones.
func withExperimentLabels(labels ...string) []string {
	for _, experiment := range codersdk.ExperimentsUserScoped {
		labels = append(labels, strings.ReplaceAll(string(experiment), "-", "_"))
	}
	return labels
}

// labelValues appends the arm of each experiment, in the order of
// withExperimentLabels. Prometheus treats an empty label as absent.
func (a ExperimentArms) labelValues(values ...string) []string {
	for _, experiment := range codersdk.ExperimentsUserScoped {
		values = append(values, a[experiment])
	}
	return values
}

// ExperimentToolCall classifies a tool call for the experiment metrics.
type ExperimentToolCall struct {
	// Source is builtin, dynamic, or mcp.
	Source string
	// Valid reports whether the input satisfies the tool's schema.
	Valid bool
}

// RecordExperimentStep records the usage and the tool calls of one assistant
// step. No-op when m is nil.
func (m *Metrics) RecordExperimentStep(provider, model string, arms ExperimentArms, usage fantasy.Usage, calls []ExperimentToolCall) {
	if m == nil {
		return
	}
	m.experimentStepsTotal.WithLabelValues(arms.labelValues(provider, model)...).Inc()
	for tokenType, count := range map[string]int64{
		"input":          usage.InputTokens,
		"output":         usage.OutputTokens,
		"cache_read":     usage.CacheReadTokens,
		"cache_creation": usage.CacheCreationTokens,
	} {
		// Counters panic on negative values, and providers report the counts.
		m.experimentTokensTotal.WithLabelValues(arms.labelValues(provider, model, tokenType)...).Add(float64(max(count, 0)))
	}
	for _, call := range calls {
		result := "invalid"
		if call.Valid {
			result = "valid"
		}
		m.experimentToolCallsTotal.WithLabelValues(arms.labelValues(provider, model, call.Source, result)...).Inc()
	}
}
