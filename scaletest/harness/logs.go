package harness

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/coder/coder/v2/coderd/util/xio"
)

const (
	logPrefixLimit = 4 << 10
	logTailLimit   = 28 << 10
)

// logCounters aggregates retained and discarded log bytes across all runs in a
// harness. Fields are atomic so that they can be polled cheaply while runs
// are writing logs.
type logCounters struct {
	retained  atomic.Int64
	discarded atomic.Int64
}

// boundedLog serializes a run's writes and updates the harness totals.
type boundedLog struct {
	mu       sync.Mutex
	buf      *xio.HeadTailBuffer
	counters *logCounters
}

func newBoundedLog(counters *logCounters) *boundedLog {
	return &boundedLog{buf: xio.NewHeadTailBuffer(logPrefixLimit, logTailLimit), counters: counters}
}

func (b *boundedLog) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	before := b.buf.Len()
	n, err := b.buf.Write(p)
	if b.counters != nil {
		retained := b.buf.Len() - before
		if retained > 0 {
			b.counters.retained.Add(int64(retained))
		}
		if n > retained {
			b.counters.discarded.Add(int64(n - retained))
		}
	}
	return n, err
}

func (b *boundedLog) snapshot() (string, int64) {
	b.mu.Lock()
	head, tail, dropped := b.buf.Snapshot()
	b.mu.Unlock()
	return formatTruncated(head, tail, dropped), dropped
}

func formatTruncated(head, tail string, dropped int64) string {
	if dropped == 0 {
		return head + tail
	}
	var sb strings.Builder
	sb.Grow(len(head) + len(tail) + 64)
	_, _ = sb.WriteString(head)
	if head != "" && !strings.HasSuffix(head, "\n") {
		_ = sb.WriteByte('\n')
	}
	_, _ = fmt.Fprintf(&sb, "[... %d bytes truncated ...]\n", dropped)
	_, _ = sb.WriteString(tail)
	return sb.String()
}

// truncateMiddle returns s unchanged if it fits in prefix+tail bytes.
// Otherwise it keeps the first prefix and last tail bytes separated by a
// truncation marker.
func truncateMiddle(s string, prefix, tail int) string {
	if len(s) <= prefix+tail {
		return s
	}
	return formatTruncated(s[:prefix], s[len(s)-tail:], int64(len(s)-prefix-tail))
}
