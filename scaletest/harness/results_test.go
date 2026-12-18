package harness_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/scaletest/harness"
	"github.com/coder/coder/v2/scaletest/workspacetraffic"
)

type testError struct {
	hidden error
}

func (e testError) Error() string {
	return e.hidden.Error()
}

func Test_Results(t *testing.T) {
	t.Parallel()

	now := time.Date(2023, 10, 5, 12, 3, 56, 395813665, time.UTC)
	results := harness.Results{
		TotalRuns: 10,
		TotalPass: 7,
		TotalFail: 3,
		Runs: map[string]harness.RunResult{
			"test-0/0": {
				FullID:           "test-0/0",
				TestName:         "test-0",
				ID:               "0",
				Logs:             "test-0/0 log line 1\n[... 42 bytes truncated ...]\ntest-0/0 log line 2",
				LogsDroppedBytes: 42,
				Error:            xerrors.New("test-0/0 error"),
				StartedAt:        now,
				Duration:         httpapi.Duration(time.Second),
				DurationMS:       1000,
				Metrics: map[string]any{
					workspacetraffic.BytesReadMetric:    1024,
					workspacetraffic.BytesWrittenMetric: 2048,
				},
			},
			"test-0/1": {
				FullID:     "test-0/1",
				TestName:   "test-0",
				ID:         "1",
				Logs:       "test-0/1 log line 1\ntest-0/1 log line 2",
				Error:      nil,
				StartedAt:  now.Add(333 * time.Millisecond),
				Duration:   httpapi.Duration(time.Second),
				DurationMS: 1000,
				Metrics: map[string]any{
					workspacetraffic.BytesReadMetric:    512,
					workspacetraffic.BytesWrittenMetric: 1024,
				},
			},
			"test-0/2": {
				FullID:     "test-0/2",
				TestName:   "test-0",
				ID:         "2",
				Logs:       "test-0/2 log line 1\ntest-0/2 log line 2",
				Error:      testError{hidden: xerrors.New("test-0/2 error")},
				StartedAt:  now.Add(666 * time.Millisecond),
				Duration:   httpapi.Duration(time.Second),
				DurationMS: 1000,
				Metrics: map[string]any{
					workspacetraffic.BytesReadMetric:    2048,
					workspacetraffic.BytesWrittenMetric: 4096,
				},
			},
			"test-1/0": {
				FullID:     "test-1/0",
				TestName:   "test-1",
				ID:         "0",
				Error:      testError{hidden: xerrors.New("connection refused")},
				StartedAt:  now.Add(100 * time.Millisecond),
				Duration:   httpapi.Duration(time.Second),
				DurationMS: 1000,
			},
		},
		Elapsed:   httpapi.Duration(time.Second),
		ElapsedMS: 1000,
	}

	// Failures that differ only by numbers share a group, which prints its
	// first failure as the example. Larger groups are printed first.
	wantText := `
== FAIL: test-0: 2 runs with similar errors

	First: test-0/0 at 2023-10-05T12:03:57.395Z (+1s)
	Last:  test-0/2 at 2023-10-05T12:03:58.061Z (+1.666s)
	Runs:  test-0/0, test-0/2

	Error (test-0/0):
		test-0/0 error

	Log (test-0/0):
		test-0/0 log line 1
		[... 42 bytes truncated ...]
		test-0/0 log line 2

== FAIL: test-1/0

	Failed: at 2023-10-05T12:03:57.495Z (+1.1s)

	Error (test-1/0):
		connection refused


Test results:
	Pass:  7
	Fail:  3
	Total: 10

	Total duration: 1s
	Avg. duration:  400ms
`
	wantJSON := `{
	"total_runs": 10,
	"total_pass": 7,
	"total_fail": 3,
	"elapsed": "1s",
	"elapsed_ms": 1000,
	"runs": {
		"test-0/0": {
			"full_id": "test-0/0",
			"test_name": "test-0",
			"id": "0",
			"logs": "test-0/0 log line 1\n[... 42 bytes truncated ...]\ntest-0/0 log line 2",
			"logs_dropped_bytes": 42,
			"started_at": "2023-10-05T12:03:56.395813665Z",
			"duration": "1s",
			"duration_ms": 1000,
			"metrics": {
				"bytes_read": 1024,
				"bytes_written": 2048
			},
			"error": "test-0/0 error:\n    github.com/coder/coder/v2/scaletest/harness_test.Test_Results\n        [working_directory]/results_test.go:47"
		},
		"test-0/1": {
			"full_id": "test-0/1",
			"test_name": "test-0",
			"id": "1",
			"logs": "test-0/1 log line 1\ntest-0/1 log line 2",
			"started_at": "2023-10-05T12:03:56.728813665Z",
			"duration": "1s",
			"duration_ms": 1000,
			"metrics": {
				"bytes_read": 512,
				"bytes_written": 1024
			},
			"error": "\u003cnil\u003e"
		},
		"test-0/2": {
			"full_id": "test-0/2",
			"test_name": "test-0",
			"id": "2",
			"logs": "test-0/2 log line 1\ntest-0/2 log line 2",
			"started_at": "2023-10-05T12:03:57.061813665Z",
			"duration": "1s",
			"duration_ms": 1000,
			"metrics": {
				"bytes_read": 2048,
				"bytes_written": 4096
			},
			"error": "test-0/2 error"
		},
		"test-1/0": {
			"full_id": "test-1/0",
			"test_name": "test-1",
			"id": "0",
			"logs": "",
			"started_at": "2023-10-05T12:03:56.495813665Z",
			"duration": "1s",
			"duration_ms": 1000,
			"error": "connection refused"
		}
	}
}
`
	wd, err := os.Getwd()
	require.NoError(t, err)
	wd = filepath.ToSlash(wd) // Hello there Windows, my friend...
	wantJSON = strings.Replace(wantJSON, "[working_directory]", wd, 1)

	out := bytes.NewBuffer(nil)
	results.PrintText(out)

	assert.Empty(t, cmp.Diff(wantText, out.String()), "text result does not match (-want +got)")

	out.Reset()
	enc := json.NewEncoder(out)
	enc.SetIndent("", "\t")
	err = enc.Encode(results)
	require.NoError(t, err)

	assert.Empty(t, cmp.Diff(wantJSON, out.String()), "JSON result does not match (-want +got)")
}

func TestFailureExamples(t *testing.T) {
	t.Parallel()

	results := harness.Results{TotalRuns: 2, TotalFail: 2, Runs: map[string]harness.RunResult{
		"app/a": {
			FullID: "app/a", TestName: "app", Error: xerrors.New("HTTP 403"),
			Logs:             strings.Repeat("a", 4096) + "\n[... 9000 bytes truncated ...]\n" + strings.Repeat("b", 28<<10),
			LogsDroppedBytes: 9000,
		},
		"app/b": {FullID: "app/b", TestName: "app", Error: xerrors.New("HTTP 503")},
	}}
	var out bytes.Buffer
	results.PrintText(&out)
	assert.True(t, strings.Contains(out.String(), "9000 bytes truncated"), "preserve the original truncation count")
	assert.True(t, strings.Contains(out.String(), "HTTP 503"), "do not group server errors with authorization errors")
}

func TestResultsGroupNetworkFailures(t *testing.T) {
	t.Parallel()

	runs := make(map[string]harness.RunResult)
	for i, msg := range []string{
		"dial tcp 10.0.101.17:443 timed out after 312ms",
		"dial tcp 10.0.142.21:444 timed out after 450ms",
		"expected handshake response status code 101 but got 403",
		"expected handshake response status code 101 but got 502",
	} {
		id := fmt.Sprintf("app/%d", i)
		runs[id] = harness.RunResult{FullID: id, TestName: "app", Error: xerrors.New(msg)}
	}
	results := harness.Results{Runs: runs, TotalRuns: len(runs), TotalFail: len(runs)}
	var out bytes.Buffer
	results.PrintText(&out)
	assert.Equal(t, 3, strings.Count(out.String(), "== FAIL:"))
	assert.Contains(t, out.String(), "Runs:  app/0, app/1")
	assert.Contains(t, out.String(), "but got 403")
	assert.Contains(t, out.String(), "but got 502")
}

func Test_ResultsPrintTextBounded(t *testing.T) {
	t.Parallel()

	now := time.Date(2023, 10, 5, 12, 0, 0, 0, time.UTC)
	runs := map[string]harness.RunResult{}
	// 30 failures with oversized errors that differ only by identifiers form
	// one group. The first carries oversized logs.
	for i := range 30 {
		id := fmt.Sprintf("big/%02d", i)
		run := harness.RunResult{
			FullID:    id,
			TestName:  "big",
			Error:     xerrors.Errorf("workspace %s build %d timed out%s", uuid.New(), i, strings.Repeat(" detail", 2000)),
			StartedAt: now.Add(time.Duration(i) * time.Second),
		}
		if i == 0 {
			run.Logs = strings.Repeat("log line\n", 100_000)
		}
		runs[id] = run
	}
	// Sort the largest group after more than a thousand unrelated failures.
	for i := range 1005 {
		id := fmt.Sprintf("a-unique/%04d", i)
		runs[id] = harness.RunResult{
			FullID:    id,
			TestName:  "unique",
			Error:     xerrors.New("error " + lettersFor(i)),
			StartedAt: now,
		}
	}
	results := harness.Results{TotalRuns: len(runs), TotalFail: len(runs), Runs: runs}

	var out bytes.Buffer
	results.PrintText(&out)
	text := out.String()

	assert.Less(t, out.Len(), 64<<10, "text output must stay bounded")
	assert.Equal(t, 10, strings.Count(text, "\n== FAIL: "))
	assert.Contains(t, text, "== FAIL: big: 30 runs with similar errors\n")
	assert.Contains(t, text, "\tRuns:  big/00, big/01, big/02, big/03, big/04, and 25 more\n")
	assert.Contains(t, text, "\tLast:  big/29 at 2023-10-05T12:00:29.000Z (+29s)\n")
	assert.Contains(t, text, "bytes truncated ...]")
	// Nine of the singletons fit alongside the largest group.
	assert.Contains(t, text, "\n== 996 more failed runs in 996 other groups not shown, see JSON output for all results\n")
}

// lettersFor encodes i without digits so that each error forms its own group.
func lettersFor(i int) string {
	var sb strings.Builder
	for {
		_ = sb.WriteByte(byte('a' + i%26))
		i /= 26
		if i == 0 {
			return sb.String()
		}
	}
}
