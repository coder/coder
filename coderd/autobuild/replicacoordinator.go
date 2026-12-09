package autobuild

import (
	"github.com/google/uuid"
)

// ReplicaCoordinator lets the lifecycle executor share work with other coderd
// replicas. Every replica runs the executor on its own ticker, so without
// coordination each replica considers every eligible workspace on every tick.
type ReplicaCoordinator interface {
	// WorkspaceOwnerFilter returns a predicate, valid for a single executor
	// tick, that reports whether this replica runs lifecycle actions for
	// workspaces owned by ownerID.
	WorkspaceOwnerFilter() func(ownerID uuid.UUID) bool
	// QuotaBuildInFlightLimit returns how many of a user's quota-charged
	// builds in one organization may be in flight before they pass
	// CommitQuota when this replica enqueues an autostart. Zero means no
	// limit.
	QuotaBuildInFlightLimit() int
}

// AGPLReplicaCoordinator runs every lifecycle action on every replica. The
// per-workspace lock in the executor prevents duplicate builds.
type AGPLReplicaCoordinator struct{}

var _ ReplicaCoordinator = AGPLReplicaCoordinator{}

// WorkspaceOwnerFilter returns a predicate that accepts every owner.
func (AGPLReplicaCoordinator) WorkspaceOwnerFilter() func(ownerID uuid.UUID) bool {
	return func(uuid.UUID) bool { return true }
}

// QuotaBuildInFlightLimit returns zero because quotas are an enterprise
// feature.
func (AGPLReplicaCoordinator) QuotaBuildInFlightLimit() int {
	return 0
}
