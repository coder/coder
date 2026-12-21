package xio

// HeadTailBuffer is an io.Writer that retains the first and last bytes of a
// stream. Unlike LimitWriter, it accepts every write and discards the middle
// of the stream when full. It grows on demand and is not safe for concurrent
// use. The zero value counts bytes without retaining them.
type HeadTailBuffer struct {
	maxHead, maxTail int
	head, tail       []byte
	oldest           int // Index of the oldest byte in a full tail.
	written          int64
}

// NewHeadTailBuffer retains up to head bytes followed by up to tail bytes.
// Negative limits are treated as zero. Limits count bytes, not runes.
func NewHeadTailBuffer(head, tail int) *HeadTailBuffer {
	return &HeadTailBuffer{maxHead: max(0, head), maxTail: max(0, tail)}
}

// Write accepts all of p, even when none of it can be retained.
func (b *HeadTailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	b.written += int64(n)
	b.head, p = fill(b.head, p, b.maxHead)
	if len(p) == 0 || b.maxTail == 0 {
		return n, nil
	}
	if len(p) >= b.maxTail {
		// A single large write replaces the entire tail. Skip the middle
		// instead of copying it through the ring.
		b.tail = b.tail[:0]
		b.oldest = 0
		p = p[len(p)-b.maxTail:]
	}
	b.tail, p = fill(b.tail, p, b.maxTail)
	for len(p) > 0 {
		k := copy(b.tail[b.oldest:], p)
		b.oldest = (b.oldest + k) % b.maxTail
		p = p[k:]
	}
	return n, nil
}

// fill appends up to limit bytes in total and returns the unconsumed input.
// Cap growth explicitly so append cannot overallocate past the byte budget.
func fill(dst, p []byte, limit int) (filled, rest []byte) {
	n := min(len(p), limit-len(dst))
	if need := len(dst) + n; need > cap(dst) {
		buf := make([]byte, len(dst), min(limit, max(need, 2*cap(dst), 256)))
		copy(buf, dst)
		dst = buf
	}
	return append(dst, p[:n]...), p[n:]
}

// Len returns the number of bytes retained.
func (b *HeadTailBuffer) Len() int { return len(b.head) + len(b.tail) }

// TotalWritten returns the number of bytes accepted since the last reset.
func (b *HeadTailBuffer) TotalWritten() int64 { return b.written }

// Snapshot returns the retained strings in stream order and the number of
// bytes omitted between them. Subsequent writes do not affect the result.
func (b *HeadTailBuffer) Snapshot() (head, tail string, omitted int64) {
	head = string(b.head)
	tail = string(b.tail[b.oldest:]) + string(b.tail[:b.oldest])
	return head, tail, b.written - int64(b.Len())
}

// Bytes returns a copy of the retained bytes without an omission marker.
func (b *HeadTailBuffer) Bytes() []byte {
	out := make([]byte, 0, b.Len())
	out = append(out, b.head...)
	out = append(out, b.tail[b.oldest:]...)
	return append(out, b.tail[:b.oldest]...)
}

// Reset discards the stream and releases its storage, preserving both limits.
func (b *HeadTailBuffer) Reset() {
	*b = HeadTailBuffer{maxHead: b.maxHead, maxTail: b.maxTail}
}
