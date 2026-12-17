package proto_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/tailnet/proto"
)

func TestNodeEqualDERPLatency(t *testing.T) {
	t.Parallel()

	// Each snapshot reconstructs the maps. Unchanged peers must not
	// produce updates just because their map entries serialize differently.
	for id := range int64(64) {
		old := &proto.Node{Id: id, DerpLatency: map[string]float64{"1-v4": 0.1, "2-v4": 0.2, "3-v4": 0.3}}
		next := &proto.Node{Id: id, DerpLatency: map[string]float64{"3-v4": 0.3, "2-v4": 0.2, "1-v4": 0.1}}
		equal, err := old.Equal(next)
		require.NoError(t, err)
		require.True(t, equal, "unchanged peer %d", id)

		next.DerpLatency["2-v4"] = 0.4
		equal, err = old.Equal(next)
		require.NoError(t, err)
		require.False(t, equal, "changed peer %d", id)
	}
}
