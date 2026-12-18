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
	// printedErrorPrefix and printedErrorTail bound the representative error
	// printed for each group.
	printedErrorPrefix = 2 << 10
	printedErrorTail   = 2 << 10
	// maxFailureGroupKeyBytes bounds the error text used for grouping.
	maxFailureGroupKeyBytes = 1 << 10
	printedTimeFormat       = "2006-01-02T15:04:05.000Z07:00"
)

var (
	uuidPattern = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	// Match status phrases before ordinary numbers, including the WebSocket
	// dialer's "status code 101 but got 502". IPs, ports and durations do
	// not become status codes just because they contain three digits.
	numberPattern = regexp.MustCompile(`(?i)\b(?:HTTP(?:/\d+(?:\.\d+)?)?|status(?: code)?|code)[ :=]+[1-5]\d{2}\b(?: but got [1-5]\d{2}\b)?|\d+`)
)

// failureGroupKey groups failed runs by test name and error message, with
// UUIDs and numbers masked so that errors differing only by identifiers share
// a group.
func failureGroupKey(run RunResult) string {
	// Normalize before truncating so different lengths of IDs don't split a group.
	msg := uuidPattern.ReplaceAllString(run.Error.Error(), "<uuid>")
	msg = numberPattern.ReplaceAllStringFunc(msg, func(match string) string {
		if match[0] >= '0' && match[0] <= '9' {
			return "<n>"
		}
		return match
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
		// Keep only references to existing runs. Limit the number of groups
		// after counting so a common failure cannot be hidden by earlier ones.
		groups = make(map[string][]string)
	)
	for id, run := range r.Runs {
		totalDuration += time.Duration(run.Duration)
		if !run.StartedAt.IsZero() && (earliest.IsZero() || run.StartedAt.Before(earliest)) {
			earliest = run.StartedAt
		}
		if run.Error == nil {
			continue
		}

		key := failureGroupKey(run)
		groups[key] = append(groups[key], id)
	}

	for _, ids := range groups {
		slices.SortFunc(ids, func(a, b string) int {
			return cmp.Or(finishedAt(r.Runs[a]).Compare(finishedAt(r.Runs[b])), strings.Compare(a, b))
		})
	}
	keys := maps.Keys(groups)
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(
			cmp.Compare(len(groups[b]), len(groups[a])),
			finishedAt(r.Runs[groups[a][0]]).Compare(finishedAt(r.Runs[groups[b][0]])),
			strings.Compare(a, b),
		)
	})

	shown := min(len(keys), maxPrintedFailureGroups)
	for _, key := range keys[:shown] {
		r.printFailureGroup(w, groups[key], earliest)
	}
	if len(keys) > shown {
		hiddenRuns := 0
		for _, key := range keys[shown:] {
			hiddenRuns += len(groups[key])
		}
		_, _ = fmt.Fprintf(w, "\n== %d more failed runs in %d other groups not shown, see JSON output for all results\n",
			hiddenRuns, len(keys)-shown)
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

func (r *Results) printFailureGroup(w io.Writer, group []string, earliest time.Time) {
	first, last := r.Runs[group[0]], r.Runs[group[len(group)-1]]
	if len(group) == 1 {
		_, _ = fmt.Fprintf(w, "\n== FAIL: %s\n\n", first.FullID)
		_, _ = fmt.Fprintf(w, "\tFailed: %s\n", formatFailureTime(first, earliest))
	} else {
		_, _ = fmt.Fprintf(w, "\n== FAIL: %s: %d runs with similar errors\n\n", first.TestName, len(group))
		_, _ = fmt.Fprintf(w, "\tFirst: %s %s\n", first.FullID, formatFailureTime(first, earliest))
		_, _ = fmt.Fprintf(w, "\tLast:  %s %s\n", last.FullID, formatFailureTime(last, earliest))

		ids := make([]string, 0, maxPrintedGroupRunIDs+1)
		for _, id := range group[:min(len(group), maxPrintedGroupRunIDs)] {
			ids = append(ids, r.Runs[id].FullID)
		}
		if hidden := len(group) - len(ids); hidden > 0 {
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
