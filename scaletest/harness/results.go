package harness

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/exp/maps"

	"github.com/coder/coder/v2/coderd/httpapi"
)

// Results is the full compiled results for a set of test runs.
type Results struct {
	TotalRuns int              `json:"total_runs"`
	TotalPass int              `json:"total_pass"`
	TotalFail int              `json:"total_fail"`
	Elapsed   httpapi.Duration `json:"elapsed"`
	ElapsedMS int64            `json:"elapsed_ms"`

	Runs map[string]RunResult `json:"runs"`
}

// RunResult is the result of a single test run.
type RunResult struct {
	FullID   string `json:"full_id"`
	TestName string `json:"test_name"`
	ID       string `json:"id"`
	Logs     string `json:"logs"`
	// LogsDroppedBytes is the number of bytes removed from the middle of Logs
	// because the run exceeded its log limit.
	LogsDroppedBytes int64            `json:"logs_dropped_bytes,omitempty"`
	Error            error            `json:"error"`
	StartedAt        time.Time        `json:"started_at"`
	Duration         httpapi.Duration `json:"duration"`
	DurationMS       int64            `json:"duration_ms"`
	Metrics          map[string]any   `json:"metrics,omitempty"`
}

// MarshalJSON implements json.Marhshaler for RunResult.
func (r RunResult) MarshalJSON() ([]byte, error) {
	type alias RunResult
	return json.Marshal(&struct {
		alias
		Error string `json:"error"`
	}{
		alias: alias(r),
		Error: fmt.Sprintf("%+v", r.Error),
	})
}

// Results returns the results of the test run. Panics if the test run is not
// done yet.
func (r *TestRun) Result() RunResult {
	select {
	case <-r.done:
	default:
		panic("cannot get results of a test run that is not done yet")
	}

	logs, dropped := r.logs.snapshot()
	return RunResult{
		FullID:           r.FullID(),
		TestName:         r.testName,
		ID:               r.id,
		Logs:             logs,
		LogsDroppedBytes: dropped,
		Error:            r.err,
		StartedAt:        r.started,
		Duration:         httpapi.Duration(r.duration),
		DurationMS:       r.duration.Milliseconds(),
		Metrics:          r.metrics,
	}
}

// Results collates the results of all the test runs and returns them.
func (h *TestHarness) Results() Results {
	if !h.started {
		panic("harness has not started")
	}
	select {
	case <-h.done:
	default:
		panic("harness has not finished")
	}

	results := Results{
		TotalRuns: len(h.runs),
		Runs:      make(map[string]RunResult, len(h.runs)),
		Elapsed:   httpapi.Duration(h.elapsed),
		ElapsedMS: h.elapsed.Milliseconds(),
	}
	for _, run := range h.runs {
		runRes := run.Result()
		results.Runs[runRes.FullID] = runRes

		if runRes.Error == nil {
			results.TotalPass++
		} else {
			results.TotalFail++
		}
	}

	return results
}

const (
	// maxPrintedFailureGroups bounds the number of failure groups printed by
	// PrintText.
	maxPrintedFailureGroups = 10
	// maxPrintedGroupRunIDs bounds the number of run IDs listed per group.
	maxPrintedGroupRunIDs = 5
	// maxTrackedFailureGroups bounds the number of distinct failure groups
	// PrintText tracks, so memory does not grow with the number of unique
	// errors. Failures that would start a new group beyond this limit are only
	// counted.
	maxTrackedFailureGroups = 1000
	// printedErrorPrefix and printedErrorTail bound the representative error
	// printed for each group.
	printedErrorPrefix = 2 << 10
	printedErrorTail   = 2 << 10
	// maxFailureGroupKeyBytes bounds the error text used for grouping.
	maxFailureGroupKeyBytes = 1 << 10
	printedTimeFormat       = "2006-01-02T15:04:05.000Z07:00"
)

var (
	uuidPattern   = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	digitsPattern = regexp.MustCompile(`[0-9]+`)
)

// failureGroup summarizes failed runs with similar errors. Its size is
// bounded regardless of how many runs it counts.
type failureGroup struct {
	key   string
	count int
	// earliest holds up to maxPrintedGroupRunIDs runs that finished first,
	// in finish order. earliest[0] is the representative example.
	earliest []RunResult
	last     RunResult
}

// add records a failed run. Runs must be added in a deterministic order so
// that ties in finish time resolve consistently.
func (g *failureGroup) add(run RunResult) {
	g.count++
	if g.count == 1 || !finishedAt(run).Before(finishedAt(g.last)) {
		g.last = run
	}

	i, _ := slices.BinarySearchFunc(g.earliest, run, func(e, target RunResult) int {
		// Insert after runs with equal finish times to keep add order.
		if finishedAt(e).After(finishedAt(target)) {
			return 1
		}
		return -1
	})
	if i >= maxPrintedGroupRunIDs {
		return
	}
	if len(g.earliest) == maxPrintedGroupRunIDs {
		g.earliest = g.earliest[:len(g.earliest)-1]
	}
	g.earliest = slices.Insert(g.earliest, i, run)
}

// failureGroupKey groups failed runs by test name and error message, with
// UUIDs and numbers masked so that errors differing only by identifiers share
// a group.
func failureGroupKey(run RunResult) string {
	// Normalize before truncating so different lengths of IDs don't split a group.
	msg := uuidPattern.ReplaceAllString(run.Error.Error(), "<uuid>")
	msg = digitsPattern.ReplaceAllStringFunc(msg, func(n string) string {
		// A different HTTP status can indicate a different failure.
		if len(n) == 3 && n >= "100" && n <= "599" {
			return n
		}
		return "<n>"
	})
	if len(msg) > maxFailureGroupKeyBytes {
		msg = msg[:maxFailureGroupKeyBytes]
	}
	return run.TestName + "\x00" + msg
}

func finishedAt(run RunResult) time.Time {
	return run.StartedAt.Add(time.Duration(run.Duration))
}

// PrintText prints the results as human-readable text to the given writer.
//
// Failed runs are grouped by test name and similar error message, largest
// group first. At most maxPrintedFailureGroups groups are printed, each with
// its run count, first and last failure, example run IDs, and the error and
// logs of its first failure. JSON output contains every run's result and full
// error.
func (r *Results) PrintText(w io.Writer) {
	var (
		totalDuration time.Duration
		earliest      time.Time
		groupsByKey   = map[string]*failureGroup{}
		// untracked counts failures whose group was not tracked because
		// maxTrackedFailureGroups was reached.
		untracked int
	)
	keys := maps.Keys(r.Runs)
	slices.Sort(keys)
	for _, key := range keys {
		run := r.Runs[key]
		totalDuration += time.Duration(run.Duration)
		if !run.StartedAt.IsZero() && (earliest.IsZero() || run.StartedAt.Before(earliest)) {
			earliest = run.StartedAt
		}
		if run.Error == nil {
			continue
		}

		groupKey := failureGroupKey(run)
		group, ok := groupsByKey[groupKey]
		if !ok {
			if len(groupsByKey) >= maxTrackedFailureGroups {
				untracked++
				continue
			}
			group = &failureGroup{key: groupKey}
			groupsByKey[groupKey] = group
		}
		group.add(run)
	}

	groups := maps.Values(groupsByKey)
	slices.SortFunc(groups, func(a, b *failureGroup) int {
		if c := cmp.Compare(b.count, a.count); c != 0 {
			return c
		}
		if c := finishedAt(a.earliest[0]).Compare(finishedAt(b.earliest[0])); c != 0 {
			return c
		}
		return strings.Compare(a.key, b.key)
	})

	for _, group := range groups[:min(len(groups), maxPrintedFailureGroups)] {
		printFailureGroup(w, group, earliest)
	}
	if hiddenGroups := len(groups) - min(len(groups), maxPrintedFailureGroups); hiddenGroups > 0 || untracked > 0 {
		hiddenRuns := untracked
		for _, hidden := range groups[len(groups)-hiddenGroups:] {
			hiddenRuns += hidden.count
		}
		if untracked > 0 {
			_, _ = fmt.Fprintf(w, "\n== %d more failed runs in %d+ other groups not shown, see JSON output for all results\n",
				hiddenRuns, hiddenGroups+1)
		} else {
			_, _ = fmt.Fprintf(w, "\n== %d more failed runs in %d other groups not shown, see JSON output for all results\n",
				hiddenRuns, hiddenGroups)
		}
	}

	_, _ = fmt.Fprintln(w, "\n\nTest results:")
	if r.TotalRuns == 0 {
		_, _ = fmt.Fprintln(w, "\tNo tests run")
		return
	}
	_, _ = fmt.Fprintf(w, "\tPass:  %d\n", r.TotalPass)
	_, _ = fmt.Fprintf(w, "\tFail:  %d\n", r.TotalFail)
	_, _ = fmt.Fprintf(w, "\tTotal: %d\n", r.TotalRuns)
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintf(w, "\tTotal duration: %s\n", time.Duration(r.Elapsed))
	_, _ = fmt.Fprintf(w, "\tAvg. duration:  %s\n", totalDuration/time.Duration(r.TotalRuns))
}

func printFailureGroup(w io.Writer, group *failureGroup, earliest time.Time) {
	first, last := group.earliest[0], group.last
	if group.count == 1 {
		_, _ = fmt.Fprintf(w, "\n== FAIL: %s\n\n", first.FullID)
		_, _ = fmt.Fprintf(w, "\tFailed: %s\n", formatFailureTime(first, earliest))
	} else {
		_, _ = fmt.Fprintf(w, "\n== FAIL: %s: %d runs with similar errors\n\n", first.TestName, group.count)
		_, _ = fmt.Fprintf(w, "\tFirst: %s %s\n", first.FullID, formatFailureTime(first, earliest))
		_, _ = fmt.Fprintf(w, "\tLast:  %s %s\n", last.FullID, formatFailureTime(last, earliest))

		ids := make([]string, 0, len(group.earliest)+1)
		for _, run := range group.earliest {
			ids = append(ids, run.FullID)
		}
		if hidden := group.count - len(ids); hidden > 0 {
			ids = append(ids, fmt.Sprintf("and %d more", hidden))
		}
		_, _ = fmt.Fprintf(w, "\tRuns:  %s\n", strings.Join(ids, ", "))
	}

	_, _ = fmt.Fprintf(w, "\n\tError (%s):\n", first.FullID)
	writeIndented(w, truncateMiddle(first.Error.Error(), printedErrorPrefix, printedErrorTail))
	if first.Logs != "" {
		_, _ = fmt.Fprintf(w, "\n\tLog (%s):\n", first.FullID)
		// A bounded run already includes its own truncation marker. Only
		// truncate logs from callers that constructed a RunResult directly.
		logs := first.Logs
		if first.LogsDroppedBytes == 0 {
			logs = truncateMiddle(logs, logPrefixLimit, logTailLimit)
		}
		writeIndented(w, logs)
	}
}

// formatFailureTime describes when the run finished, relative to the earliest
// run start. It returns an empty string when the run has no start time.
func formatFailureTime(run RunResult, earliest time.Time) string {
	if run.StartedAt.IsZero() {
		return ""
	}
	at := finishedAt(run)
	return fmt.Sprintf("at %s (+%s)", at.UTC().Format(printedTimeFormat), at.Sub(earliest).Round(time.Millisecond))
}

// writeIndented writes each line of s indented by two tabs.
func writeIndented(w io.Writer, s string) {
	for line := range strings.Lines(s) {
		_, _ = fmt.Fprintf(w, "\t\t%s", line)
		if !strings.HasSuffix(line, "\n") {
			_, _ = fmt.Fprintln(w)
		}
	}
}
