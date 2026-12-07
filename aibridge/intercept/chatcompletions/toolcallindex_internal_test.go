package chatcompletions

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestToolCallIndexerSlot(t *testing.T) {
	t.Parallel()

	indexed := func(index int64, id, name, args string) ToolCallDelta {
		return ToolCallDelta{Index: index, HasIndex: true, ID: id, Name: name, Arguments: args}
	}
	indexless := func(id, name, args string) ToolCallDelta {
		return ToolCallDelta{ID: id, Name: name, Arguments: args}
	}

	tests := []struct {
		name   string
		deltas []ToolCallDelta
		want   []int64
	}{
		{
			name: "index-less whole calls",
			deltas: []ToolCallDelta{
				indexless("call_1", "get_weather", `{"city":"Paris"}`),
				indexless("call_2", "get_weather", `{"city":"Tokyo"}`),
				indexless("call_3", "get_weather", `{"city":"Lima"}`),
			},
			want: []int64{0, 1, 2},
		},
		{
			name: "two index-less calls in one delta",
			deltas: []ToolCallDelta{
				indexless("call_1", "read_file", `{"path":"a"}`),
				indexless("call_2", "read_file", `{"path":"b"}`),
			},
			want: []int64{0, 1},
		},
		{
			name: "index-less whole calls with empty ids",
			deltas: []ToolCallDelta{
				indexless("", "get_weather", `{"city":"Paris"}`),
				indexless("", "get_weather", `{"city":"Tokyo"}`),
			},
			want: []int64{0, 1},
		},
		{
			name: "index-less fragments after an opener",
			deltas: []ToolCallDelta{
				indexless("call_1", "read_file", `{"pa`),
				indexless("", "", `th":"a"}`),
			},
			want: []int64{0, 0},
		},
		{
			name: "index-less fragments repeating the id",
			deltas: []ToolCallDelta{
				indexless("call_1", "read_file", `{"pa`),
				indexless("call_1", "", `th":"a"}`),
			},
			want: []int64{0, 0},
		},
		{
			name: "index-less fragments after an indexed opener",
			deltas: []ToolCallDelta{
				indexed(0, "call_1", "read_file", `{"pa`),
				indexless("", "", `th":"a"}`),
			},
			want: []int64{0, 0},
		},
		{
			name: "nameless fragment after a second opener continues it",
			deltas: []ToolCallDelta{
				indexless("call_1", "read_file", ""),
				indexless("call_2", "read_file", ""),
				indexless("", "", `{"path":"b"}`),
			},
			want: []int64{0, 1, 1},
		},
		{
			name: "named empty-id call after revisiting an indexed call",
			deltas: []ToolCallDelta{
				indexed(0, "call_a", "f0", `{"a":`),
				indexed(1, "call_b", "f1", `{"b":1}`),
				indexed(0, "", "", `1}`),
				indexless("", "f2", `{"c":2}`),
			},
			want: []int64{0, 1, 0, 2},
		},
		{
			name: "same-id fragment after revisiting an indexed call",
			deltas: []ToolCallDelta{
				indexed(0, "call_a", "f0", `{"a":`),
				indexed(1, "call_b", "f1", `{"b":1}`),
				indexed(0, "", "", `1`),
				indexless("call_a", "", `}`),
			},
			want: []int64{0, 1, 0, 0},
		},
		{
			name: "index-less call after a negative index",
			deltas: []ToolCallDelta{
				indexed(-1, "call_1", "f1", `{"x":1}`),
				indexless("", "f2", `{"y":2}`),
			},
			want: []int64{0, 1},
		},
		{
			name: "empty indexed delta does not move the latest call",
			deltas: []ToolCallDelta{
				indexed(0, "call_a", "a", `{"x":`),
				indexed(1, "call_b", "b", `{"y":`),
				indexed(0, "", "", ""),
				indexless("", "", `2}`),
			},
			want: []int64{0, 1, 0, 1},
		},
		{
			name: "nameless delta with an unknown id continues the latest call",
			deltas: []ToolCallDelta{
				indexless("call_1", "read_file", `{"path":`),
				indexless("frag1", "", `"a"}`),
			},
			want: []int64{0, 0},
		},
		{
			name: "nameless delta after a complete call continues it",
			deltas: []ToolCallDelta{
				indexless("call_1", "read_file", `{"path":"a"}`),
				indexless("", "", " "),
			},
			want: []int64{0, 0},
		},
		{
			name: "named delta with the same id continues a nameless opener",
			deltas: []ToolCallDelta{
				indexless("call_1", "", `{"path":`),
				indexless("call_1", "read_file", `"a"}`),
			},
			want: []int64{0, 0},
		},
		{
			name: "named empty-id delta after a nameless opener starts a new call",
			deltas: []ToolCallDelta{
				indexless("call_1", "", `{"path":`),
				indexless("", "read_file", `"a"}`),
			},
			want: []int64{0, 1},
		},
		{
			name: "nameless deltas route to their call by id",
			deltas: []ToolCallDelta{
				indexless("call_a", "read_file", ""),
				indexless("call_b", "read_file", ""),
				indexless("call_a", "", `{"path":"a"}`),
				indexless("call_b", "", `{"path":"b"}`),
			},
			want: []int64{0, 1, 0, 1},
		},
		{
			name: "named id-less calls with empty arguments stay separate",
			deltas: []ToolCallDelta{
				indexless("", "list_workspaces", ""),
				indexless("", "list_templates", ""),
			},
			want: []int64{0, 1},
		},
		{
			// PROSE: pins the documented limit: ID-less fragments that repeat
			// the function name on every chunk split into separate calls.
			name: "id-less fragments repeating the name split",
			deltas: []ToolCallDelta{
				indexless("", "read_file", `{"path":`),
				indexless("", "read_file", `"a"}`),
			},
			want: []int64{0, 1},
		},
		{
			name: "id-only delta for a lower slot does not move the latest call",
			deltas: []ToolCallDelta{
				indexed(1, "call_a", "list_files", `{"path":`),
				indexed(0, "call_b", "", ""),
				indexless("", "", `"a"}`),
			},
			want: []int64{1, 0, 1},
		},
		{
			name: "id-only delta for a higher slot does not move the latest call",
			deltas: []ToolCallDelta{
				indexed(0, "call_a", "list_files", `{"path":`),
				indexed(1, "call_b", "", ""),
				indexless("", "", `"a"}`),
			},
			want: []int64{0, 1, 0},
		},
		{
			name: "nameless delta after an id-only first delta gets a new slot",
			deltas: []ToolCallDelta{
				indexless("call_1", "", ""),
				indexless("", "", `{"path":"a"}`),
			},
			want: []int64{0, 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var x ToolCallIndexer
			got := make([]int64, 0, len(tt.deltas))
			for _, d := range tt.deltas {
				got = append(got, x.Slot(d))
			}
			assert.Equal(t, tt.want, got)
		})
	}
}
