package chatcompletions

// ToolCallDelta holds the fields of one streamed tool_calls entry that
// ToolCallIndexer reads. HasIndex reports whether the entry carried a non-null
// index (a raw-JSON caller must not treat "index": null as present); Index is
// ignored when HasIndex is false.
type ToolCallDelta struct {
	Index     int64
	HasIndex  bool
	ID        string
	Name      string
	Arguments string
}

// ToolCallIndexer assigns non-negative slots to streamed tool call deltas,
// including deltas that omit tool_calls[].index. It supplies only the slot
// index; callers merge ID, name, and arguments. The zero value is ready for
// use; keep one per stream and feed deltas in stream order. Limit: ID-less
// fragments that repeat the function name split into separate calls.
type ToolCallIndexer struct {
	next int64

	// latest is the slot of the most recent delta that carried a name or
	// arguments (ID-only and empty deltas never move it). slots maps each
	// non-empty call ID to the first slot it appeared in.
	latest    int64
	hasLatest bool
	slots     map[string]int64
}

// Slot returns the accumulator slot for d and records d.
func (x *ToolCallIndexer) Slot(d ToolCallDelta) int64 {
	slot := x.slotFor(d)
	x.record(slot, d)
	return slot
}

func (x *ToolCallIndexer) slotFor(d ToolCallDelta) int64 {
	if d.HasIndex {
		// Match ChatCompletionAccumulator's clamp of negative indices.
		return max(d.Index, 0)
	}
	if slot, ok := x.slots[d.ID]; ok && d.ID != "" {
		return slot
	}
	if d.Name == "" && x.hasLatest {
		return x.latest
	}
	return x.next
}

func (x *ToolCallIndexer) record(slot int64, d ToolCallDelta) {
	if d.ID != "" {
		if x.slots == nil {
			x.slots = make(map[string]int64)
		}
		if _, ok := x.slots[d.ID]; !ok {
			x.slots[d.ID] = slot
		}
	}
	if d.Name != "" || d.Arguments != "" {
		x.latest = slot
		x.hasLatest = true
	}
	x.next = max(x.next, slot+1)
}
