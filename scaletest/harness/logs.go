package harness

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	// logPrefixLimit is the number of bytes kept from the start of a run's
	// logs.
	logPrefixLimit = 4 << 10
	// logTailLimit is the number of bytes kept from the end of a run's logs.
	logTailLimit = 28 << 10
	// logMinAlloc is the smallest allocation made for a log buffer so that
	// many small writes do not cause many small reallocations.
	logMinAlloc = 256
)

// logCounters aggregates retained and discarded log bytes across all runs in a
// harness. Fields are atomic so that they can be polled cheaply while runs
// are writing logs.
type logCounters struct {
	retained  atomic.Int64
	discarded atomic.Int64
}

// boundedLog is an io.Writer that is safe for concurrent use. It keeps the
// first logPrefixLimit bytes and the last logTailLimit bytes written to it and
// counts the bytes dropped in between. Memory is allocated as data arrives,
// so runs that log little use little memory.
type boundedLog struct {
	mu     sync.Mutex
	prefix []byte
	// tail holds the most recent bytes after the prefix is full. Once it
	// reaches logTailLimit bytes it is used as a ring buffer whose oldest
	// byte is at tailPos.
	tail     []byte
	tailPos  int
	dropped  int64
	counters *logCounters
}

func newBoundedLog(counters *logCounters) *boundedLog {
	return &boundedLog{counters: counters}
}

// Write implements io.Writer. It never fails.
func (b *boundedLog) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	var retained, dropped int
	if free := logPrefixLimit - len(b.prefix); free > 0 {
		k := min(len(p), free)
		b.prefix = appendBounded(b.prefix, p[:k], logPrefixLimit)
		retained += k
		p = p[k:]
	}

	switch {
	case len(p) == 0:
	case len(p) >= logTailLimit:
		// The write replaces the entire tail.
		dropped += len(b.tail) + len(p) - logTailLimit
		retained += logTailLimit - len(b.tail)
		if cap(b.tail) < logTailLimit {
			b.tail = make([]byte, logTailLimit)
		}
		b.tail = b.tail[:logTailLimit]
		copy(b.tail, p[len(p)-logTailLimit:])
		b.tailPos = 0
		p = nil
	default:
		if free := logTailLimit - len(b.tail); free > 0 {
			k := min(len(p), free)
			b.tail = appendBounded(b.tail, p[:k], logTailLimit)
			retained += k
			p = p[k:]
		}
		// The tail is full, overwrite the oldest bytes.
		for len(p) > 0 {
			k := copy(b.tail[b.tailPos:], p)
			b.tailPos = (b.tailPos + k) % logTailLimit
			dropped += k
			p = p[k:]
		}
	}

	b.dropped += int64(dropped)
	if b.counters != nil {
		if retained > 0 {
			b.counters.retained.Add(int64(retained))
		}
		if dropped > 0 {
			b.counters.discarded.Add(int64(dropped))
		}
	}
	return n, nil
}

// String returns the retained logs. When bytes were dropped, a marker with
// the dropped byte count separates the prefix from the tail.
func (b *boundedLog) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	var sb strings.Builder
	sb.Grow(len(b.prefix) + len(b.tail) + 64)
	_, _ = sb.Write(b.prefix)
	if b.dropped > 0 {
		writeTruncationMarker(&sb, b.prefix, b.dropped)
	}
	_, _ = sb.Write(b.tail[b.tailPos:])
	_, _ = sb.Write(b.tail[:b.tailPos])
	return sb.String()
}

// droppedBytes returns the number of bytes discarded from the middle of the
// logs.
func (b *boundedLog) droppedBytes() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

// appendBounded appends data to buf, growing the capacity geometrically but
// never beyond limit.
func appendBounded(buf, data []byte, limit int) []byte {
	need := len(buf) + len(data)
	if need > cap(buf) {
		newCap := min(max(2*cap(buf), need, logMinAlloc), limit)
		grown := make([]byte, len(buf), newCap)
		copy(grown, buf)
		buf = grown
	}
	return append(buf, data...)
}

// writeTruncationMarker writes a line noting that n bytes were omitted after
// before, starting a new line first if before does not end with one.
func writeTruncationMarker[T string | []byte](sb *strings.Builder, before T, n int64) {
	if len(before) > 0 && before[len(before)-1] != '\n' {
		_ = sb.WriteByte('\n')
	}
	_, _ = fmt.Fprintf(sb, "[... %d bytes truncated ...]\n", n)
}

// truncateMiddle returns s unchanged if it fits in prefix+tail bytes.
// Otherwise it keeps the first prefix and last tail bytes separated by a
// truncation marker.
func truncateMiddle(s string, prefix, tail int) string {
	if len(s) <= prefix+tail {
		return s
	}
	var sb strings.Builder
	head := s[:prefix]
	_, _ = sb.WriteString(head)
	writeTruncationMarker(&sb, head, int64(len(s)-prefix-tail))
	_, _ = sb.WriteString(s[len(s)-tail:])
	return sb.String()
}
