package chatcompletions

// PROSE: doc for ToolCallDelta: the fields of one tool_calls entry that the
// index rule reads; Index is ignored when HasIndex is false.
type ToolCallDelta struct {
	Index     int64
	HasIndex  bool
	ID        string
	Name      string
	Arguments string
}

// PROSE: rewrite for the exported type and its reuse by the proxy-mode
// extractor; name Google's OpenAI-compatible endpoint as the known sender of
// index-less tool call deltas. Text moved from the former toolCallIndexer:
// ToolCallIndexer assigns synthetic indices to tool call deltas that omit
// tool_calls[].index, such as Google's OpenAI-compatible stream. Without an
// index, ChatCompletionAccumulator defaults to 0 and merges parallel calls into
// one.
//
// Indexed deltas keep their index and update slot tracking. For an index-less
// delta: a non-empty ID already seen in this stream (indexed or index-less)
// routes to the first slot it appeared in; a delta with no function name
// continues the latest slot (or gets next when none exists); a named delta gets
// next. In real streams a call's opener carries its name and ID and later
// deltas carry neither, so a name opens a call, an ID identifies one, and a
// nameless delta continues one. The indexer supplies only the missing index;
// ChatCompletionAccumulator merges ID, name, and arguments. Limit: ID-less
// fragments that repeat the function name on every chunk split into separate
// calls.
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
	// PROSE: indexed deltas use ChatCompletionAccumulator's slot, which clamps
	// negative indices to 0.
	if d.HasIndex {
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
