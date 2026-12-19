package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/dustin/go-humanize"

	"github.com/coder/quartz"
)

const (
	// progressInterval is how often a progress line is written.
	progressInterval = 10 * time.Second
	// progressFailureBurst is the maximum number of failure lines written per
	// progressFailureWindow. Further failures in the window are counted and
	// reported in the next progress line.
	progressFailureBurst  = 5
	progressFailureWindow = 10 * time.Second
	// progressErrorLimit is the maximum number of bytes of an error message
	// included in a failure line.
	progressErrorLimit = 200
)

// progressReporter writes compact, rate-limited progress and failure lines
// to a writer while a harness runs. All writes are serialized.
type progressReporter struct {
	w     io.Writer
	clock quartz.Clock
	total int
	logs  *logCounters
	start time.Time

	started atomic.Int64
	passed  atomic.Int64
	failed  atomic.Int64

	cancel context.CancelFunc
	ticker quartz.Waiter

	mu          sync.Mutex
	closed      bool
	windowStart time.Time
	windowCount int
	suppressed  int64
}

// startProgressReporter writes a start line and begins writing periodic
// progress lines until stop is called or ctx is canceled.
func startProgressReporter(ctx context.Context, w io.Writer, clock quartz.Clock, total int, logs *logCounters) *progressReporter {
	p := &progressReporter{
		w:     w,
		clock: clock,
		total: total,
		logs:  logs,
		start: clock.Now(),
	}
	_, _ = fmt.Fprintf(w, "harness: starting %d runs\n", total)

	ctx, p.cancel = context.WithCancel(ctx)
	p.ticker = clock.TickerFunc(ctx, progressInterval, func() error {
		p.mu.Lock()
		defer p.mu.Unlock()
		if !p.closed {
			p.writeStatusLocked("progress")
		}
		return nil
	}, "harness", "progress")
	return p
}

func (p *progressReporter) runStarted() {
	p.started.Add(1)
}

// runFinished records the outcome of a run and writes a failure line unless
// the failure rate limit has been reached.
func (p *progressReporter) runFinished(fullID string, duration time.Duration, err error) {
	if err == nil {
		p.passed.Add(1)
		return
	}
	p.failed.Add(1)

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	now := p.clock.Now()
	if now.Sub(p.windowStart) >= progressFailureWindow {
		p.windowStart = now
		p.windowCount = 0
	}
	if p.windowCount >= progressFailureBurst {
		p.suppressed++
		return
	}
	p.windowCount++
	_, _ = fmt.Fprintf(p.w, "harness: FAIL %s after %s: %s\n", fullID, duration.Round(time.Millisecond), compactError(err))
}

// stop stops periodic reporting and writes a final status line. No writes
// happen after stop returns.
func (p *progressReporter) stop() {
	p.cancel()
	err := p.ticker.Wait()

	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		_, _ = fmt.Fprintf(p.w, "harness: progress ticker stopped: %s\n", compactError(err))
	}
	p.writeStatusLocked("finished")
	p.closed = true
}

func (p *progressReporter) writeStatusLocked(label string) {
	// Load the finished counts before the started count so that running is
	// never negative.
	passed, failed := p.passed.Load(), p.failed.Load()
	running := p.started.Load() - passed - failed

	var sb strings.Builder
	_, _ = fmt.Fprintf(&sb, "harness: %s: %d/%d done (%d pass, %d fail), %d running, elapsed %s",
		label, passed+failed, p.total, passed, failed, running, p.clock.Since(p.start).Round(time.Second))
	_, _ = fmt.Fprintf(&sb, ", logs %s retained, %s dropped",
		formatBytes(p.logs.retained.Load()), formatBytes(p.logs.discarded.Load()))
	if p.suppressed > 0 {
		_, _ = fmt.Fprintf(&sb, ", %d failure lines suppressed", p.suppressed)
		p.suppressed = 0
	}
	_, _ = fmt.Fprintln(p.w, sb.String())
}

// compactError returns the first line of the error message, truncated to
// progressErrorLimit bytes.
func compactError(err error) string {
	msg := err.Error()
	line, _, multiline := strings.Cut(msg, "\n")
	truncated := multiline
	if len(line) > progressErrorLimit {
		k := progressErrorLimit
		for k > 0 && !utf8.RuneStart(line[k]) {
			k--
		}
		line = line[:k]
		truncated = true
	}
	if truncated {
		line += " ..."
	}
	return line
}

func formatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	// #nosec G115 - n is non-negative.
	return humanize.IBytes(uint64(n))
}
