package harness_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/scaletest/harness"
)

const (
	logPrefixBytes = 4 << 10
	logTailBytes   = 28 << 10
)

func Test_TestRunLogs(t *testing.T) {
	t.Parallel()

	// Content without newlines so the truncation marker starts a new line.
	content := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte('a' + i%26)
		}
		return b
	}

	cases := []struct {
		name   string
		writes []int
	}{
		{name: "UnderLimit", writes: []int{100, 4000, 20000}},
		{name: "SmallWrites", writes: repeatSizes([]int{1, 7, 333, 997, 4095}, 100_000)},
		{name: "SingleLargeWrite", writes: []int{100_000}},
		{name: "LargeWriteAfterWrap", writes: []int{3000, 50_000, 10, 40_000, 7}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var total int
			for _, n := range tc.writes {
				total += n
			}
			full := content(total)

			h := harness.NewTestHarness(harness.LinearExecutionStrategy{}, harness.LinearExecutionStrategy{})
			run := h.AddRun("test", "1", testFns{
				RunFn: func(_ context.Context, _ string, logs io.Writer) error {
					rest := full
					for _, n := range tc.writes {
						written, err := logs.Write(rest[:n])
						if err != nil || written != n {
							return xerrors.Errorf("write returned %d: %w", written, err)
						}
						rest = rest[n:]
					}
					return nil
				},
			})
			require.NoError(t, h.Run(context.Background()))

			res := run.Result()
			require.NoError(t, res.Error)
			retained, discarded := h.LogBytes()
			if total <= logPrefixBytes+logTailBytes {
				assert.Equal(t, string(full), res.Logs)
				assert.Zero(t, res.LogsDroppedBytes)
				assert.EqualValues(t, total, retained)
				assert.Zero(t, discarded)
				return
			}

			dropped := total - logPrefixBytes - logTailBytes
			want := string(full[:logPrefixBytes]) +
				fmt.Sprintf("\n[... %d bytes truncated ...]\n", dropped) +
				string(full[total-logTailBytes:])
			assert.Equal(t, want, res.Logs)
			assert.EqualValues(t, dropped, res.LogsDroppedBytes)
			assert.EqualValues(t, logPrefixBytes+logTailBytes, retained)
			assert.EqualValues(t, dropped, discarded)
		})
	}
}

// Test_TestHarnessLogBytesConcurrent writes logs from many goroutines while
// LogBytes is polled from before Run until after it returns. Run with -race.
func Test_TestHarnessLogBytesConcurrent(t *testing.T) {
	t.Parallel()

	const (
		runs           = 10
		writersPerRun  = 4
		writesPerAgent = 50
		chunk          = 1 << 10
		perRun         = writersPerRun * writesPerAgent * chunk
	)
	payload := bytes.Repeat([]byte("x"), chunk)

	h := harness.NewTestHarness(harness.ConcurrentExecutionStrategy{}, harness.LinearExecutionStrategy{})
	for i := range runs {
		h.AddRun("test", fmt.Sprint(i), testFns{
			RunFn: func(_ context.Context, _ string, logs io.Writer) error {
				var wg sync.WaitGroup
				for range writersPerRun {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for range writesPerAgent {
							_, _ = logs.Write(payload)
						}
					}()
				}
				wg.Wait()
				return nil
			},
		})
	}

	retained, discarded := h.LogBytes()
	require.Zero(t, retained)
	require.Zero(t, discarded)

	stopPolling := make(chan struct{})
	pollDone := make(chan struct{})
	go func() {
		defer close(pollDone)
		var lastTotal int64
		for {
			select {
			case <-stopPolling:
				return
			default:
			}
			r, d := h.LogBytes()
			assert.LessOrEqual(t, r, int64(runs*(logPrefixBytes+logTailBytes)))
			assert.GreaterOrEqual(t, r+d, lastTotal, "log byte total must not decrease")
			lastTotal = r + d
		}
	}()

	require.NoError(t, h.Run(context.Background()))
	close(stopPolling)
	<-pollDone

	retained, discarded = h.LogBytes()
	assert.EqualValues(t, runs*(logPrefixBytes+logTailBytes), retained)
	assert.EqualValues(t, runs*(perRun-logPrefixBytes-logTailBytes), discarded)
	for _, res := range h.Results().Runs {
		assert.EqualValues(t, perRun-logPrefixBytes-logTailBytes, res.LogsDroppedBytes)
		assert.Equal(t, perRun, strings.Count(res.Logs, "x")+int(res.LogsDroppedBytes))
	}
}

// repeatSizes cycles through sizes until their sum reaches total, trimming
// the last size to fit.
func repeatSizes(sizes []int, total int) []int {
	var out []int
	for i := 0; total > 0; i++ {
		n := min(sizes[i%len(sizes)], total)
		out = append(out, n)
		total -= n
	}
	return out
}
