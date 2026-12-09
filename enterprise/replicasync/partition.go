package replicasync

import (
	"bytes"
	"hash/fnv"
	"math/bits"
	"slices"

	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/database"
)

// Partition splits a keyspace evenly across a set of replicas. Replicas are
// sorted by ID so every replica that sees the same set computes the same
// assignment, and each replica owns one contiguous slice of the hashed
// keyspace.
type Partition struct {
	ids []uuid.UUID
}

// NewPartition returns a partition over the given replicas. Duplicate
// replica IDs are ignored.
func NewPartition(replicas []database.Replica) Partition {
	ids := make([]uuid.UUID, 0, len(replicas))
	for _, replica := range replicas {
		ids = append(ids, replica.ID)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int {
		return bytes.Compare(a[:], b[:])
	})
	return Partition{ids: slices.Compact(ids)}
}

// Len returns the number of replicas in the partition.
func (p Partition) Len() int {
	return len(p.ids)
}

// Contains reports whether the replica is part of the partition.
func (p Partition) Contains(replicaID uuid.UUID) bool {
	_, found := slices.BinarySearchFunc(p.ids, replicaID, func(a, b uuid.UUID) int {
		return bytes.Compare(a[:], b[:])
	})
	return found
}

// Owner returns the ID of the replica responsible for key, or uuid.Nil when
// the partition is empty.
func (p Partition) Owner(key uuid.UUID) uuid.UUID {
	if len(p.ids) == 0 {
		return uuid.Nil
	}
	h := fnv.New64a()
	_, _ = h.Write(key[:])
	// Scale the 64-bit hash to [0, len) so each replica gets a contiguous,
	// equally sized slice of the keyspace.
	index, _ := bits.Mul64(h.Sum64(), uint64(len(p.ids)))
	return p.ids[index]
}
