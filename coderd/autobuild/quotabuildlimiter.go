package autobuild

import (
	"context"
	"sync"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
)

// errAutostartDeferred rolls back the lifecycle transaction for a workspace
// whose owner already has the maximum number of quota-charged builds in
// flight. Nothing about the workspace changes, so it stays eligible and is
// retried on a later tick.
var errAutostartDeferred = xerrors.New("autostart deferred: owner has too many quota-charged builds in flight")

type quotaBuildKey struct {
	ownerID        uuid.UUID
	organizationID uuid.UUID
}

type quotaBuildEntry struct {
	mu     sync.Mutex
	loaded bool
	// unlimited is set when the owner has no quota allowance in the
	// organization, so their builds never carry a quota charge.
	unlimited bool
	// inFlight counts builds that have not passed CommitQuota yet, including
	// builds reserved earlier in this tick.
	inFlight int64
}

// quotaBuildLimiter caps, for one executor tick, how many of a user's
// quota-charged builds in an organization may be in flight before they pass
// CommitQuota. CommitQuota runs in a SERIALIZABLE transaction that conflicts
// with every other commit for the same user and organization, so a large
// burst of commits exhausts its retries.
type quotaBuildLimiter struct {
	limit   int64
	mu      sync.Mutex
	entries map[quotaBuildKey]*quotaBuildEntry
}

func newQuotaBuildLimiter(limit int) *quotaBuildLimiter {
	return &quotaBuildLimiter{
		limit:   int64(limit),
		entries: make(map[quotaBuildKey]*quotaBuildEntry),
	}
}

// reserve takes a slot for one build of the owner in the organization. When
// ok is false the build must not be enqueued on this tick. The caller must
// call release if the build is not committed. The first reservation for an
// owner and organization in a tick reads the current state with tx, so it
// does not need a second database connection.
func (l *quotaBuildLimiter) reserve(ctx context.Context, tx database.Store, ownerID, organizationID uuid.UUID) (release func(), inFlight int64, ok bool, err error) {
	noop := func() {}
	if l.limit <= 0 {
		return noop, 0, true, nil
	}

	key := quotaBuildKey{ownerID: ownerID, organizationID: organizationID}
	l.mu.Lock()
	entry, found := l.entries[key]
	if !found {
		entry = &quotaBuildEntry{}
		l.entries[key] = entry
	}
	l.mu.Unlock()

	// Workers for the same owner wait here while the first one loads the
	// state, so the in-flight count is read once per tick.
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if !entry.loaded {
		allowance, err := tx.GetQuotaAllowanceForUser(ctx, database.GetQuotaAllowanceForUserParams{
			UserID:         ownerID,
			OrganizationID: organizationID,
		})
		if err != nil {
			return nil, 0, false, xerrors.Errorf("get quota allowance: %w", err)
		}
		if allowance <= 0 {
			entry.unlimited = true
		} else {
			count, err := tx.CountInFlightQuotaBuildsForUser(ctx, database.CountInFlightQuotaBuildsForUserParams{
				OwnerID:        ownerID,
				OrganizationID: organizationID,
			})
			if err != nil {
				return nil, 0, false, xerrors.Errorf("count in-flight quota builds: %w", err)
			}
			entry.inFlight = count
		}
		entry.loaded = true
	}
	if entry.unlimited {
		return noop, 0, true, nil
	}
	if entry.inFlight >= l.limit {
		return nil, entry.inFlight, false, nil
	}
	entry.inFlight++
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Lock()
			entry.inFlight--
			entry.mu.Unlock()
		})
	}, entry.inFlight, true, nil
}
