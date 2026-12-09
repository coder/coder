package coderd

import (
	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/autobuild"
	"github.com/coder/coder/v2/enterprise/replicasync"
)

// quotaBuildInFlightLimit is how many of a user's quota-charged autostart
// builds in one organization may be in flight before they pass CommitQuota.
// Bursts of 10 or fewer concurrent same-user quota commits did not exhaust
// the SERIALIZABLE retry budget in local tests and needed at most 6 of the
// 11 attempts.
const quotaBuildInFlightLimit = 10

// autobuildReplicaCoordinator splits lifecycle executor work across primary
// replicas by workspace owner, so a user's autostart burst is enqueued by a
// single replica instead of by every replica on the same tick.
//
// Replicas can briefly disagree on membership while a replica joins or
// leaves, and replicas running an older version act on every owner. Overlap
// is harmless because the executor takes a per-workspace lock and treats a
// concurrently inserted build as a no-op. Gaps are filled on a later tick
// because lifecycle eligibility is re-evaluated on every tick.
type autobuildReplicaCoordinator struct {
	// replicas is nil when high availability is disabled, in which case this
	// replica acts on every owner.
	replicas *replicasync.Manager
	// quotaBuildInFlightLimit is zero when quotas are not enforced.
	quotaBuildInFlightLimit int
}

var _ autobuild.ReplicaCoordinator = autobuildReplicaCoordinator{}

func (c autobuildReplicaCoordinator) WorkspaceOwnerFilter() func(ownerID uuid.UUID) bool {
	ownsAll := func(uuid.UUID) bool { return true }
	if c.replicas == nil {
		return ownsAll
	}
	self := c.replicas.ID()
	partition := replicasync.NewPartition(c.replicas.AllPrimary())
	// Act on every owner until this replica appears in its own view of the
	// cluster, for example right after startup.
	if partition.Len() <= 1 || !partition.Contains(self) {
		return ownsAll
	}
	return func(ownerID uuid.UUID) bool {
		return partition.Owner(ownerID) == self
	}
}

func (c autobuildReplicaCoordinator) QuotaBuildInFlightLimit() int {
	return c.quotaBuildInFlightLimit
}
