package coderd

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/quartz"
)

// Bursts of builds for one owner and organization (for example, mass
// autostarts) make concurrent quota commits conflict under SERIALIZABLE
// isolation. These builds are not interactive, so we trade latency for
// success. commitQuotaMaxRetries counts retries after the first attempt; 10
// retries with full jitter over min(cap, base*2^n) bound the total backoff to
// 11.15s, which rides out a burst without stalling a build for long. READ
// COMMITTED commits use the same budget to retry deadlocks.
const (
	commitQuotaMaxRetries  = 10
	commitQuotaBackoffBase = 50 * time.Millisecond
	commitQuotaBackoffCap  = 2 * time.Second
)

// Quota commits for one owner and organization are serialized: in process by
// quotaLocks, and across replicas by an advisory lock plus, at READ COMMITTED,
// the owner's row in workspace_quota_fences. A commit with a waiter slot waits
// for them in the database; any other commit tries them and polls after a
// jittered wait. Polls do not count toward commitQuotaMaxRetries.
// commitQuotaLockWaitTimeout exists because provisioner job contexts have no
// deadline.
const (
	commitQuotaLockPollBase    = 25 * time.Millisecond
	commitQuotaLockPollCap     = time.Second
	commitQuotaLockWaitTimeout = 2 * time.Minute
)

// commitQuotaHolderIdleTimeout makes the database end the session of a lock
// holder that stalls (frozen or partitioned) instead of blocking the owner's
// commits until TCP keepalive notices, which can take hours. A SERIALIZABLE
// commit sets it only after the lock is taken, because the first statement
// fixes its snapshot. A READ COMMITTED commit sets it with its lock timeout.
const commitQuotaHolderIdleTimeout = 15 * time.Second

// commitQuotaPollFenceLockTimeout bounds a polling commit's wait for the fence
// row. It holds the advisory lock by then, so only an older replica's commit or
// a committing prebuild claim can hold the row, and only briefly.
const commitQuotaPollFenceLockTimeout = 50 * time.Millisecond

// Transaction identifiers for the tx metrics, which record one identifier per
// InTx call including its serialization retries:
//   - commit_quota: the last execution held the lock.
//   - commit_quota_lock_miss: the first execution missed the lock (no retries).
//   - commit_quota_retry_lock_miss: a serialization retry missed the lock.
//   - commit_quota_read_committed: a READ COMMITTED commit took the locks or
//     failed. The store never retries it.
//   - commit_quota_read_committed_lock_miss: a polling READ COMMITTED commit
//     missed the locks.
const (
	commitQuotaTxID                      = "commit_quota"
	commitQuotaLockMissTxID              = "commit_quota_lock_miss"
	commitQuotaRetryLockMissTxID         = "commit_quota_retry_lock_miss"
	commitQuotaReadCommittedTxID         = "commit_quota_read_committed"
	commitQuotaReadCommittedLockMissTxID = "commit_quota_read_committed_lock_miss"
)

// Postgres error codes that quota commits handle.
const (
	pgCodeLockNotAvailable pq.ErrorCode = "55P03"
	pgCodeQueryCanceled    pq.ErrorCode = "57014"
	pgCodeDeadlockDetected pq.ErrorCode = "40P01"
)

var (
	// errCommitQuotaLockBusy rolls back an attempt that missed the quota lock.
	errCommitQuotaLockBusy    = xerrors.New("workspace quota lock is held by another commit")
	errCommitQuotaLockTimeout = xerrors.New("timed out waiting for the workspace quota lock")
)

func pgErrorCode(err error) pq.ErrorCode {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return pqErr.Code
	}
	return ""
}

// quotaLockID returns the advisory lock ID for one owner and organization.
// Replicas on every version must agree on it: never change the key format.
func quotaLockID(ownerID, organizationID uuid.UUID) int64 {
	return database.GenLockID("workspace_quota:" + ownerID.String() + ":" + organizationID.String())
}

type quotaLockKey struct {
	ownerID        uuid.UUID
	organizationID uuid.UUID
}

// quotaLocks is a set of context-aware mutexes keyed by owner and
// organization. Waiters hold no database connection. Entries are reference
// counted and removed when unused.
type quotaLocks struct {
	mu    sync.Mutex
	locks map[quotaLockKey]*quotaLockEntry

	// onWait, if set, is called before lock blocks. Tests use it.
	onWait func(key quotaLockKey)
}

type quotaLockEntry struct {
	// token holds a value while the key is locked.
	token chan struct{}
	refs  int
}

func newQuotaLocks() *quotaLocks {
	return &quotaLocks{locks: make(map[quotaLockKey]*quotaLockEntry)}
}

// lock waits until key is free or ctx is done and returns its release func.
func (l *quotaLocks) lock(ctx context.Context, key quotaLockKey) (unlock func(), err error) {
	l.mu.Lock()
	entry, ok := l.locks[key]
	if !ok {
		entry = &quotaLockEntry{token: make(chan struct{}, 1)}
		l.locks[key] = entry
	}
	entry.refs++
	l.mu.Unlock()

	acquired := func() func() {
		var once sync.Once
		return func() {
			once.Do(func() {
				<-entry.token
				l.release(key, entry)
			})
		}
	}

	select {
	case entry.token <- struct{}{}:
		return acquired(), nil
	default:
	}
	if l.onWait != nil {
		l.onWait(key)
	}
	select {
	case entry.token <- struct{}{}:
		return acquired(), nil
	case <-ctx.Done():
		l.release(key, entry)
		return nil, ctx.Err()
	}
}

func (l *quotaLocks) release(key quotaLockKey, entry *quotaLockEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry.refs--
	if entry.refs == 0 {
		delete(l.locks, key)
	}
}

// len returns the number of keys that are held or waited on.
func (l *quotaLocks) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.locks)
}

// quotaCommitSlots limits the quota commits on this replica that wait for the
// quota locks in the database, each holding a pool connection, so a burst for
// many owners cannot take the whole pool. A commit without a slot polls for
// the locks instead and holds no connection between polls.
type quotaCommitSlots struct {
	slots chan struct{}
}

// quotaCommitSlotCount returns half the pool, and at least one.
func quotaCommitSlotCount(maxOpenConns int64) int {
	return int(max(1, maxOpenConns/2))
}

func newQuotaCommitSlots(n int) *quotaCommitSlots {
	return &quotaCommitSlots{slots: make(chan struct{}, max(1, n))}
}

// tryAcquire takes a slot if one is free and returns a function that
// releases it. A nil *quotaCommitSlots has unlimited slots.
func (s *quotaCommitSlots) tryAcquire() (release func(), ok bool) {
	if s == nil {
		return func() {}, true
	}
	select {
	case s.slots <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-s.slots }) }, true
	default:
		return nil, false
	}
}

// Isolation label values of the quota commit metrics.
const (
	quotaIsolationSerializable  = "serializable"
	quotaIsolationReadCommitted = "read_committed"
)

// Values of the wait label of the quota lock waiter gauge.
const (
	quotaLockWaitDatabase = "database"
	quotaLockWaitPolling  = "polling"
)

// quotaCommitMetrics reports quota commit metrics, and logs when the isolation
// level changes. A nil *quotaCommitMetrics reports nothing.
type quotaCommitMetrics struct {
	lockWait     *prometheus.HistogramVec
	lockTimeouts prometheus.Counter
	lockWaiters  *prometheus.GaugeVec

	isolationMu sync.Mutex
	isolation   string
}

func newQuotaCommitMetrics(reg prometheus.Registerer) (*quotaCommitMetrics, error) {
	m := &quotaCommitMetrics{
		lockWait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "workspace_quota",
			Name:      "lock_wait_seconds",
			Help: "Time a workspace quota commit waited for the quota lock of its owner and organization, " +
				"on this replica and in the database, by the isolation level the commit ran at. " +
				"Each commit is observed once, when it first holds the lock.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120},
		}, []string{"isolation"}),
		lockTimeouts: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "workspace_quota",
			Name:      "lock_wait_timeouts_total",
			Help:      "Workspace quota commits that failed because they waited too long for the quota lock.",
		}),
		lockWaiters: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "coderd",
			Subsystem: "workspace_quota",
			Name:      "lock_waiters",
			Help: "Workspace quota commits on this replica that are waiting for the quota lock of their owner and organization, " +
				"by where they wait: in the database, holding a database connection, or polling for the lock without one.",
		}, []string{"wait"}),
	}
	for _, c := range []prometheus.Collector{m.lockWait, m.lockTimeouts, m.lockWaiters} {
		if err := reg.Register(c); err != nil {
			return nil, xerrors.Errorf("register workspace quota metric: %w", err)
		}
	}
	return m, nil
}

func (m *quotaCommitMetrics) observeLockWait(isolation string, wait time.Duration) {
	if m == nil {
		return
	}
	m.lockWait.WithLabelValues(isolation).Observe(wait.Seconds())
}

func (m *quotaCommitMetrics) lockTimedOut() {
	if m == nil {
		return
	}
	m.lockTimeouts.Inc()
}

// waiting counts a commit as waiting for the quota lock in the given place
// until the returned function is called.
func (m *quotaCommitMetrics) waiting(where string) (done func()) {
	if m == nil {
		return func() {}
	}
	gauge := m.lockWaiters.WithLabelValues(where)
	gauge.Inc()
	var once sync.Once
	return func() { once.Do(gauge.Dec) }
}

// usingIsolation logs when quota commits on this replica start using a
// different isolation level.
func (m *quotaCommitMetrics) usingIsolation(ctx context.Context, logger slog.Logger, isolation string) {
	if m == nil {
		return
	}
	m.isolationMu.Lock()
	changed := m.isolation != isolation
	m.isolation = isolation
	m.isolationMu.Unlock()
	if !changed {
		return
	}
	if isolation == quotaIsolationReadCommitted {
		logger.Info(ctx, "workspace quota commits use read committed isolation")
		return
	}
	logger.Info(ctx, "workspace quota commits use serializable isolation",
		slog.F("reason", "forced by the workspace-quota-serializable-commits option"))
}

type committer struct {
	Log      slog.Logger
	Database database.Store
	Clock    quartz.Clock
	// Locks, Slots and Metrics are shared by every committer of an API. A nil
	// Locks leaves only the database locks, a nil Slots lets every commit wait
	// in the database, and a nil Metrics records nothing.
	Locks   *quotaLocks
	Slots   *quotaCommitSlots
	Metrics *quotaCommitMetrics
	// Serializable makes quota commits run at SERIALIZABLE isolation, as
	// versions before the quota fence did.
	Serializable bool

	// jitter picks the backoff from [0, maxBackoff]. Defaults to a uniform
	// random duration.
	jitter func(maxBackoff time.Duration) time.Duration
}

// newQuotaCommitter returns a committer sharing the API's quota locks, waiter
// slots and metrics, so in-flight commits stay serialized when the committer
// is rebuilt.
func (api *API) newQuotaCommitter() *committer {
	return &committer{
		Log:          api.Logger.Named("quota_committer"),
		Database:     api.Database,
		Clock:        api.Clock,
		Locks:        api.quotaLocks,
		Slots:        api.quotaSlots,
		Metrics:      api.quotaMetrics,
		Serializable: api.DeploymentValues.WorkspaceQuotaSerializableCommits.Value(),
	}
}

func fullJitter(maxBackoff time.Duration) time.Duration {
	// #nosec G404 - backoff jitter does not need a cryptographic source.
	return time.Duration(rand.Int64N(int64(maxBackoff) + 1))
}

func (c *committer) jitterFor(maxBackoff time.Duration) time.Duration {
	if c.jitter == nil {
		return fullJitter(maxBackoff)
	}
	return c.jitter(maxBackoff)
}

// commitQuotaBackoff waits before retry number attempt (starting at 1), or
// returns the context error if ctx is done first.
func (c *committer) commitQuotaBackoff(ctx context.Context, attempt int) error {
	maxBackoff := min(commitQuotaBackoffCap, commitQuotaBackoffBase<<(attempt-1))
	timer := c.Clock.NewTimer(c.jitterFor(maxBackoff), "CommitQuota", "backoff")
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return xerrors.Errorf("wait to retry quota commit: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// waitForQuotaLock waits before poll number misses (starting at 1), or
// returns lockWaitError once waitCtx is done.
func (c *committer) waitForQuotaLock(waitCtx context.Context, misses int) error {
	// Cap the shift; the wait reaches commitQuotaLockPollCap long before.
	maxWait := min(commitQuotaLockPollCap, commitQuotaLockPollBase<<min(misses-1, 16))
	timer := c.Clock.NewTimer(c.jitterFor(maxWait), "CommitQuota", "lock_wait")
	defer timer.Stop()
	select {
	case <-waitCtx.Done():
		return c.lockWaitError(waitCtx)
	case <-timer.C:
		return nil
	}
}

// lockWaitError returns the error for an ended lock wait. Timeouts are
// counted; caller cancellations are not.
func (c *committer) lockWaitError(waitCtx context.Context) error {
	if errors.Is(context.Cause(waitCtx), errCommitQuotaLockTimeout) {
		return c.lockTimeoutError()
	}
	return xerrors.Errorf("wait for workspace quota lock: %w", waitCtx.Err())
}

// lockTimeoutError counts a commit that waited too long for the quota lock
// and returns its error.
func (c *committer) lockTimeoutError() error {
	c.Metrics.lockTimedOut()
	return xerrors.Errorf("wait for workspace quota lock after %s: %w", commitQuotaLockWaitTimeout, errCommitQuotaLockTimeout)
}

func (c *committer) CommitQuota(
	ctx context.Context, request *proto.CommitQuotaRequest,
) (*proto.CommitQuotaResponse, error) {
	jobID, err := uuid.Parse(request.JobId)
	if err != nil {
		return nil, err
	}

	nextBuild, err := c.Database.GetWorkspaceBuildByJobID(ctx, jobID)
	if err != nil {
		return nil, err
	}

	workspace, err := c.Database.GetWorkspaceByID(ctx, nextBuild.WorkspaceID)
	if err != nil {
		return nil, err
	}

	q := &quotaCommit{
		committer: c,
		logger: c.Log.With(
			slog.F("job_id", jobID),
			slog.F("owner_id", workspace.OwnerID),
			slog.F("organization_id", workspace.OrganizationID),
		),
		request:   request,
		workspace: workspace,
		build:     nextBuild,
		lockID:    quotaLockID(workspace.OwnerID, workspace.OrganizationID),
		start:     c.Clock.Now(),
	}

	// Only lock waits use waitCtx, so the timeout never aborts a holder.
	waitCtx, cancelWait := context.WithCancelCause(ctx)
	defer cancelWait(nil)
	waitTimeout := c.Clock.AfterFunc(commitQuotaLockWaitTimeout, func() {
		cancelWait(errCommitQuotaLockTimeout)
	}, "CommitQuota", "lock_wait_timeout")
	defer waitTimeout.Stop()

	if c.Locks != nil {
		unlock, err := c.Locks.lock(waitCtx, quotaLockKey{
			ownerID:        workspace.OwnerID,
			organizationID: workspace.OrganizationID,
		})
		if err != nil {
			return nil, c.lockWaitError(waitCtx)
		}
		defer unlock()
	}

	isolation := quotaIsolationReadCommitted
	commit := q.commitReadCommitted
	if c.Serializable {
		isolation = quotaIsolationSerializable
		commit = q.commitSerializable
	}
	c.Metrics.usingIsolation(ctx, c.Log, isolation)
	res, err := commit(ctx, waitCtx)
	// Record the lock wait once per commit, until it first held the lock.
	if !q.lockedAt.IsZero() {
		c.Metrics.observeLockWait(isolation, q.lockedAt.Sub(q.start))
	}
	if err != nil {
		return nil, err
	}
	return &proto.CommitQuotaResponse{
		Ok: res.permit,
		// #nosec G115 - Safe conversion as quota credits consumed value is expected to be within int32 range
		CreditsConsumed: int32(res.consumed),
		// #nosec G115 - Safe conversion as quota budget value is expected to be within int32 range
		Budget: int32(res.budget),
	}, nil
}

// quotaCommit is the state of one CommitQuota call.
type quotaCommit struct {
	*committer
	logger    slog.Logger
	request   *proto.CommitQuotaRequest
	workspace database.Workspace
	build     database.WorkspaceBuild
	lockID    int64
	// start is when the commit began waiting for the quota lock.
	start time.Time
	// lockedAt is when the commit first acquired the quota locks.
	lockedAt time.Time
}

// locked records when the commit first holds the quota locks. A commit that
// retries holds them again; its wait is measured to the first time.
func (q *quotaCommit) locked() {
	if q.lockedAt.IsZero() {
		q.lockedAt = q.Clock.Now()
	}
}

// quotaCharge is the outcome of a quota commit.
type quotaCharge struct {
	permit   bool
	consumed int64
	budget   int64
}

// commitReadCommitted commits at READ COMMITTED isolation. It takes the
// owner's advisory lock, then locks the owner's row in workspace_quota_fences.
// The charge statement that follows takes a new snapshot, so it sees every
// earlier holder's charge.
//
// Older replicas commit at SERIALIZABLE without the advisory lock. Triggers
// bump the fence row when a build's cost or a workspace's owner changes, so
// their charges write the row and fail to serialize if this commit updated it
// after their snapshot. A commit without a waiter slot polls instead.
func (q *quotaCommit) commitReadCommitted(ctx, waitCtx context.Context) (quotaCharge, error) {
	var (
		misses      int
		deadlocks   int
		stopPolling func()
	)
	defer func() {
		if stopPolling != nil {
			stopPolling()
		}
	}()
	for {
		release, haveSlot := q.Slots.tryAcquire()
		if haveSlot && stopPolling != nil {
			stopPolling()
			stopPolling = nil
		}
		wait := quotaLockWaitPolling
		if haveSlot {
			wait = quotaLockWaitDatabase
		}
		res, err := q.attemptReadCommitted(ctx, wait)
		if haveSlot {
			release()
		}
		switch {
		case err == nil:
			return res, nil
		case errors.Is(err, errCommitQuotaLockBusy):
			misses++
			if stopPolling == nil {
				stopPolling = q.Metrics.waiting(quotaLockWaitPolling)
			}
			q.logger.Debug(ctx, "workspace quota lock held by another commit, waiting", slog.F("misses", misses))
			if err := q.waitForQuotaLock(waitCtx, misses); err != nil {
				return quotaCharge{}, err
			}
		case pgErrorCode(err) == pgCodeDeadlockDetected && deadlocks < commitQuotaMaxRetries:
			// An older replica replaying the same job's commit locks the
			// build row before the fence row, the opposite order.
			deadlocks++
			q.logger.Debug(ctx, "quota commit deadlocked, retrying", slog.F("attempt", deadlocks), slog.Error(err))
			if err := q.commitQuotaBackoff(ctx, deadlocks); err != nil {
				return quotaCharge{}, err
			}
		default:
			if pgErrorCode(err) == pgCodeDeadlockDetected {
				q.logger.Warn(ctx, "quota commit deadlock retries exhausted", slog.Error(err))
			}
			return quotaCharge{}, err
		}
	}
}

// attemptReadCommitted runs one READ COMMITTED transaction of a quota commit.
// With quotaLockWaitDatabase, it waits for the quota locks in the database.
// With quotaLockWaitPolling, it only tries them and returns
// errCommitQuotaLockBusy if another commit holds them.
func (q *quotaCommit) attemptReadCommitted(ctx context.Context, wait string) (quotaCharge, error) {
	var res quotaCharge
	blocking := wait == quotaLockWaitDatabase
	stopWaiting := func() {}
	if blocking {
		stopWaiting = q.Metrics.waiting(quotaLockWaitDatabase)
	}
	defer stopWaiting()

	txOpts := &database.TxOptions{
		Isolation:    sql.LevelReadCommitted,
		TxIdentifier: commitQuotaReadCommittedTxID,
	}
	err := q.Database.InTx(func(s database.Store) error {
		res = quotaCharge{}
		remaining := commitQuotaLockWaitTimeout - q.Clock.Since(q.start)
		if remaining <= 0 {
			return q.lockTimeoutError()
		}
		lockTimeout := remaining
		if !blocking {
			lockTimeout = min(remaining, commitQuotaPollFenceLockTimeout)
		}
		// Bound the lock waits by what is left of commitQuotaLockWaitTimeout.
		// A lock_timeout of zero disables the bound, so round up.
		timeouts, err := s.SetQuotaCommitTimeouts(ctx, database.SetQuotaCommitTimeoutsParams{
			LockTimeoutMs: max(lockTimeout.Milliseconds(), 1),
			IdleTimeoutMs: commitQuotaHolderIdleTimeout.Milliseconds(),
		})
		if err != nil {
			return xerrors.Errorf("set quota commit timeouts: %w", err)
		}

		if blocking {
			err = s.AcquireLock(ctx, q.lockID)
			if err != nil {
				return q.acquireError(ctx, err)
			}
		} else {
			locked, err := s.TryAcquireLock(ctx, q.lockID)
			if err != nil {
				return q.acquireError(ctx, err)
			}
			if !locked {
				// The tx metrics read the identifier after InTx returns.
				txOpts.TxIdentifier = commitQuotaReadCommittedLockMissTxID
				return errCommitQuotaLockBusy
			}
		}

		// The fence statement restores the lock_timeout from before the
		// commit once it holds the row, so the charge below is not bounded
		// by the quota lock wait.
		err = s.LockWorkspaceQuotaFence(ctx, database.LockWorkspaceQuotaFenceParams{
			OwnerID:            q.workspace.OwnerID,
			OrganizationID:     q.workspace.OrganizationID,
			RestoreLockTimeout: timeouts.PreviousLockTimeout,
		})
		if err != nil {
			if !blocking && pgErrorCode(err) == pgCodeLockNotAvailable {
				txOpts.TxIdentifier = commitQuotaReadCommittedLockMissTxID
				return errCommitQuotaLockBusy
			}
			return q.acquireError(ctx, err)
		}
		q.locked()
		stopWaiting()

		res, err = q.charge(ctx, s)
		return err
	}, txOpts)
	if err != nil {
		return quotaCharge{}, err
	}
	return res, nil
}

// acquireError returns the error for a failed attempt to take the quota
// locks.
func (q *quotaCommit) acquireError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		// lib/pq cancels the statement with 57014 when ctx is done.
		return xerrors.Errorf("wait for workspace quota lock: %w", ctx.Err())
	case pgErrorCode(err) == pgCodeLockNotAvailable:
		return q.lockTimeoutError()
	case pgErrorCode(err) == pgCodeQueryCanceled:
		// The caller is still waiting, so the database canceled the wait,
		// for example on statement_timeout.
		q.Metrics.lockTimedOut()
		return xerrors.Errorf("wait for workspace quota lock: the database canceled the wait (%s): %w", err.Error(), errCommitQuotaLockTimeout)
	default:
		return xerrors.Errorf("wait for workspace quota lock: %w", err)
	}
}

// commitSerializable commits at SERIALIZABLE isolation, as versions before
// the quota fence did, polling the advisory lock with a try-lock. Its charge
// bumps the fence row, so it fails to serialize and retries if a READ
// COMMITTED commit charged the owner after its snapshot.
func (q *quotaCommit) commitSerializable(ctx, waitCtx context.Context) (quotaCharge, error) {
	var (
		res quotaCharge
		err error
	)
	for misses := 0; ; misses++ {
		if misses > 0 {
			q.logger.Debug(ctx, "workspace quota lock held by another commit, waiting", slog.F("misses", misses))
			if err := q.waitForQuotaLock(waitCtx, misses); err != nil {
				return quotaCharge{}, err
			}
		}

		executions := 0
		txOpts := &database.TxOptions{
			Isolation:         sql.LevelSerializable,
			TxIdentifier:      commitQuotaTxID,
			SerialMaxAttempts: commitQuotaMaxRetries + 1,
			BeforeSerialRetry: func(attempt int) error {
				q.logger.Debug(ctx, "quota commit hit serialization failure, retrying", slog.F("attempt", attempt))
				return q.commitQuotaBackoff(ctx, attempt)
			},
		}
		err = q.Database.InTx(func(s database.Store) error {
			executions++
			// Reset results so a rolled back attempt cannot leak into the response.
			res = quotaCharge{}

			// The try-lock must be the first statement, which fixes the
			// SERIALIZABLE snapshot; a blocking lock would read data from
			// before the holder committed. A miss rolls back, freeing the
			// connection, and polls with a new snapshot. A holder committing
			// between the snapshot and the check causes a serialization retry,
			// through the fence row if the holder was READ COMMITTED.
			locked, err := s.TryAcquireLock(ctx, q.lockID)
			if err != nil {
				return err
			}
			if !locked {
				// The tx metrics read this after InTx returns. A retry's miss
				// gets its own ID so commit_quota_lock_miss has no retries.
				txOpts.TxIdentifier = commitQuotaLockMissTxID
				if executions > 1 {
					txOpts.TxIdentifier = commitQuotaRetryLockMissTxID
				}
				return errCommitQuotaLockBusy
			}
			q.locked()

			// Must follow the lock; see commitQuotaHolderIdleTimeout.
			err = s.SetTransactionIdleTimeout(ctx, commitQuotaHolderIdleTimeout.Milliseconds())
			if err != nil {
				return xerrors.Errorf("set quota holder idle timeout: %w", err)
			}

			res, err = q.charge(ctx, s)
			return err
		}, txOpts)
		if !errors.Is(err, errCommitQuotaLockBusy) {
			break
		}
	}
	if err != nil {
		if database.IsSerializedError(err) {
			q.logger.Warn(ctx, "quota commit retries exhausted", slog.Error(err))
		}
		return quotaCharge{}, err
	}
	return res, nil
}

// charge admits the build if its cost fits in its owner's quota, and records
// the cost, in one statement. The commit must hold the quota locks.
func (q *quotaCommit) charge(ctx context.Context, s database.Store) (quotaCharge, error) {
	row, err := s.ChargeWorkspaceBuildQuota(ctx, database.ChargeWorkspaceBuildQuotaParams{
		OwnerID:        q.workspace.OwnerID,
		OrganizationID: q.workspace.OrganizationID,
		WorkspaceID:    q.workspace.ID,
		BuildNumber:    q.build.BuildNumber,
		DailyCost:      q.request.DailyCost,
		BuildID:        q.build.ID,
	})
	if err != nil {
		if pgErrorCode(err) == pgCodeQueryCanceled && ctx.Err() == nil {
			return quotaCharge{}, xerrors.Errorf("the database canceled the workspace quota commit: %w", err)
		}
		return quotaCharge{}, xerrors.Errorf("charge workspace quota: %w", err)
	}
	if !row.Admitted {
		q.logger.Debug(ctx, "over quota, rejecting",
			slog.F("consumed", row.Consumed),
			slog.F("cost", q.request.DailyCost),
			slog.F("budget", row.Allowance),
		)
		return quotaCharge{consumed: row.Consumed, budget: row.Allowance}, nil
	}
	return quotaCharge{
		permit:   true,
		consumed: row.Consumed + int64(q.request.DailyCost),
		budget:   row.Allowance,
	}, nil
}

// @Summary Get workspace quota by user deprecated
// @Description Returns a user's workspace quota in the default organization.
// @Description Deprecated. Use `GET /api/v2/organizations/{organization}/members/{user}/workspace-quota` instead.
// @ID get-workspace-quota-by-user-deprecated
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.WorkspaceQuota
// @Router /api/v2/workspace-quota/{user} [get]
// @Deprecated this endpoint will be removed, use /organizations/{organization}/members/{user}/workspace-quota instead
func (api *API) workspaceQuotaByUser(rw http.ResponseWriter, r *http.Request) {
	defaultOrg, err := api.Database.GetDefaultOrganization(r.Context())
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	// defer to the new endpoint using default org as the organization
	chi.RouteContext(r.Context()).URLParams.Add("organization", defaultOrg.ID.String())
	mw := httpmw.ExtractOrganizationParam(api.Database)
	mw(http.HandlerFunc(api.workspaceQuota)).ServeHTTP(rw, r)
}

// @Summary Get workspace quota by user
// @Description Returns a user's workspace quota in an organization, which is the credits their workspaces consume and their budget.
// @Description The budget is the sum of the quota allowances of the groups the user belongs to in the organization, and is `-1` when the license doesn't include groups.
// @Description Requires permission to read the user, which you have for yourself.
// @ID get-workspace-quota-by-user
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param organization path string true "Organization ID, name, or `default` for the default organization."
// @Success 200 {object} codersdk.WorkspaceQuota
// @Router /api/v2/organizations/{organization}/members/{user}/workspace-quota [get]
func (api *API) workspaceQuota(rw http.ResponseWriter, r *http.Request) {
	var (
		organization = httpmw.OrganizationParam(r)
		user         = httpmw.UserParam(r)
	)

	licensed := api.Entitlements.Enabled(codersdk.FeatureTemplateRBAC)

	// There are no groups and thus no allowance if RBAC isn't licensed.
	var quotaAllowance int64 = -1
	if licensed {
		var err error
		quotaAllowance, err = api.Database.GetQuotaAllowanceForUser(r.Context(), database.GetQuotaAllowanceForUserParams{
			UserID:         user.ID,
			OrganizationID: organization.ID,
		})
		if err != nil {
			httpapi.Write(r.Context(), rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Failed to get allowance",
				Detail:  err.Error(),
			})
			return
		}
	}

	quotaConsumed, err := api.Database.GetQuotaConsumedForUser(r.Context(), database.GetQuotaConsumedForUserParams{
		OwnerID:        user.ID,
		OrganizationID: organization.ID,
	})
	if err != nil {
		httpapi.Write(r.Context(), rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to get consumed",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(r.Context(), rw, http.StatusOK, codersdk.WorkspaceQuota{
		CreditsConsumed: int(quotaConsumed),
		Budget:          int(quotaAllowance),
	})
}
