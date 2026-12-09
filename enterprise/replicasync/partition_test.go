package replicasync_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/enterprise/replicasync"
)

func TestPartition(t *testing.T) {
	t.Parallel()

	replicas := func(ids ...uuid.UUID) []database.Replica {
		out := make([]database.Replica, 0, len(ids))
		for _, id := range ids {
			out = append(out, database.Replica{ID: id})
		}
		return out
	}

	t.Run("Empty", func(t *testing.T) {
		t.Parallel()
		p := replicasync.NewPartition(nil)
		require.Zero(t, p.Len())
		require.Equal(t, uuid.Nil, p.Owner(uuid.New()))
		require.False(t, p.Contains(uuid.New()))
	})

	t.Run("SingleReplicaOwnsEverything", func(t *testing.T) {
		t.Parallel()
		id := uuid.New()
		p := replicasync.NewPartition(replicas(id))
		for range 100 {
			require.Equal(t, id, p.Owner(uuid.New()))
		}
	})

	t.Run("IndependentOfOrderAndDuplicates", func(t *testing.T) {
		t.Parallel()
		a, b, c := uuid.New(), uuid.New(), uuid.New()
		p1 := replicasync.NewPartition(replicas(a, b, c))
		p2 := replicasync.NewPartition(replicas(c, a, b, a, c))
		require.Equal(t, 3, p2.Len())
		for _, id := range []uuid.UUID{a, b, c} {
			require.True(t, p2.Contains(id))
		}
		for range 1000 {
			key := uuid.New()
			owner := p1.Owner(key)
			require.Equal(t, owner, p2.Owner(key))
			require.Equal(t, owner, p1.Owner(key), "owner must be deterministic")
			require.True(t, slices.Contains([]uuid.UUID{a, b, c}, owner))
		}
	})

	t.Run("Distribution", func(t *testing.T) {
		t.Parallel()
		ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
		p := replicasync.NewPartition(replicas(ids...))
		const keys = 3000
		counts := make(map[uuid.UUID]int)
		for range keys {
			counts[p.Owner(uuid.New())]++
		}
		require.Len(t, counts, len(ids))
		for _, id := range ids {
			// Each replica expects 1000 keys. The bound is far outside
			// random variation so the test does not flake.
			require.Greater(t, counts[id], keys/len(ids)/2, "replica %s got too few keys", id)
		}
	})
}
