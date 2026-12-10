package chattool_test

import (
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
)

func TestToolCallIDAndIDs(t *testing.T) {
	t.Parallel()
	chatID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	require.Equal(t, uuid.MustParse("ca92e3e7-ee42-5889-b1df-75869f9117ee"), chattool.ToolCallID(chatID, 42, "call_1"))

	for _, tc := range []struct {
		name              string
		providerIDs, want []string
	}{
		{"Unique", []string{"a", "b"}, []string{"a", "b"}},
		{"Empty", []string{"", "b"}, []string{"b"}},
		{"Repeated", []string{"a", "a", "b"}, []string{"b"}},
	} {
		calls := make([]fantasy.ToolCallContent, len(tc.providerIDs))
		for i, id := range tc.providerIDs {
			calls[i] = fantasy.ToolCallContent{ToolCallID: id}
		}
		want := make(map[string]uuid.UUID, len(tc.want))
		for _, id := range tc.want {
			want[id] = chattool.ToolCallID(chatID, 7, id)
		}
		require.Equal(t, want, chattool.ToolCallIDs(chatID, 7, calls), tc.name)
	}
}
