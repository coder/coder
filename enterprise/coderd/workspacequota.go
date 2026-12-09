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
	"github.com/coder/coder/v2/coderd/database/dbauthz"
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
// 11.15s, which rides out a burst without stalling a build for long.
const (
	commitQuotaMaxRetries  = 10
	commitQuotaBackoffBase = 50 * time.Millisecond
	commitQuotaBackoffCap  = 2 * time.Second
)

// Quota commits for one owner and organization are serialized, so they no
// longer conflict with each other. Within a replica they queue on quotaLocks.
// Across replicas they take a transaction-scoped advisory lock. A READ
// COMMITTED commit waits for it in the database. A SERIALIZABLE commit tries
// it at the start of each attempt and, if another replica holds it, rolls
// back and polls again after a jittered wait. Polling waits do not count
// toward commitQuotaMaxRetries. commitQuotaLockWaitTimeout bounds the total
// time a commit may wait for the lock, because the context of a provisioner
// job has no deadline.
const (
	commitQuotaLockPollBase    = 25 * time.Millisecond
	commitQuotaLockPollCap     = time.Second
	commitQuotaLockWaitTimeout = 2 * time.Minute
)

// Transaction identifiers for the tx metrics. The metrics record one
// identifier for each transaction, including its serialization retries.
//   - commit_quota: a SERIALIZABLE transaction that held the quota lock on
//     its last execution. Its retries are serialization retries, and its
//     failure is a failed commit.
//   - commit_quota_lock_miss: a SERIALIZABLE transaction whose only
//     execution found the lock held by another replica. It has no retries,
//     and the commit polls for the lock again.
//   - commit_quota_retry_lock_miss: a SERIALIZABLE transaction that failed
//     to serialize and then found the lock held on a retry. Its retries are
//     serialization retries, and the commit polls for the lock again.
//   - commit_quota_read_committed: a READ COMMITTED transaction. It is never
//     retried, and its failure is a failed commit unless the commit falls
//     back to serializable isolation.
const (
	commitQuotaTxID              = "commit_quota"
	commitQuotaLockMissTxID      = "commit_quota_lock_miss"
	commitQuotaRetryLockMissTxID = "commit_quota_retry_lock_miss"
	commitQuotaReadCommittedTxID = "commit_quota_read_committed"
)

var (
	// errCommitQuotaLockBusy rolls back an attempt that could not take the
	// quota lock.
	errCommitQuotaLockBusy = xerrors.New("workspace quota lock is held by another commit")
	// errCommitQuotaLockTimeout is returned when a commit waited longer than
	// commitQuotaLockWaitTimeout for the quota lock.
	errCommitQuotaLockTimeout = xerrors.New("timed out waiting for the workspace quota lock")
	// errQuotaGateClosed rolls back a READ COMMITTED commit that found a
	// replica which might commit quota without taking the quota lock.
	errQuotaGateClosed = xerrors.New("found a replica that might commit workspace quota without the quota lock")
)

// quotaLockID returns the advisory lock ID that serializes quota commits for
// one owner and organization across replicas. Replicas on different versions
// must agree on it, so the key format must not change.
func quotaLockID(ownerID, organizationID uuid.UUID) int64 {
	return database.GenLockID("workspace_quota:" + ownerID.String() + ":" + organizationID.String())
}

type quotaLockKey struct {
	ownerID        uuid.UUID
	organizationID uuid.UUID
}

// quotaLocks is a set of mutexes keyed by owner and organization whose lock
// honors context cancellation. Waiters hold no database connection. Entries
// are reference counted and removed once no goroutine holds or waits for the
// key.
type quotaLocks struct {
	mu    sync.Mutex
	locks map[quotaLockKey]*quotaLockEntry

	// onWait, if set, is called when a lock call must wait because another
	// goroutine holds the key. Tests use it to observe queueing.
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

// lock waits until key is free or ctx is done. On success it returns a
// function that releases the key.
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

// quotaCommitProtocol is the workspace quota commit protocol this version
// implements. Each replica records it in site_configs under its replica ID
// before it registers (see advertiseQuotaCommitProtocol). Under protocol 1:
//   - every quota commit takes the advisory lock of its owner and
//     organization before it reads quota state, and
//   - a SERIALIZABLE commit locks the latest builds it reads FOR SHARE, so
//     it fails to serialize instead of reading a cost that a READ COMMITTED
//     commit replaced after its snapshot was taken.
//
// Quota commits run at READ COMMITTED only while every replica that might
// commit quota records protocol 1 or later. Replicas from before the protocol
// record nothing, which counts as 0: they do not take the lock (or, like the
// first version that does, do not lock rows FOR SHARE), and only
// serializable isolation keeps their commits from overrunning the quota.
const quotaCommitProtocol = 1

// quotaGateStoppedReplicaGrace is how long a replica that has marked itself
// stopped still counts as able to commit quota. A replica marks itself
// stopped before its process exits, and a commit that was in flight during
// shutdown can still finish.
const quotaGateStoppedReplicaGrace = 2 * time.Minute

// Isolation label values of the quota commit metrics.
const (
	quotaIsolationSerializable  = "serializable"
	quotaIsolationReadCommitted = "read_committed"
)

// quotaCommitMetrics reports how quota commits behave: Prometheus metrics,
// and a log line when the isolation level they use changes. A nil
// *quotaCommitMetrics reports nothing.
type quotaCommitMetrics struct {
	lockWait     *prometheus.HistogramVec
	lockTimeouts prometheus.Counter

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
				"on this replica and in the database, by the isolation level the commit ran at.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120},
		}, []string{"isolation"}),
		lockTimeouts: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "workspace_quota",
			Name:      "lock_wait_timeouts_total",
			Help:      "Workspace quota commits that failed because they waited too long for the quota lock.",
		}),
	}
	for _, c := range []prometheus.Collector{m.lockWait, m.lockTimeouts} {
		if err := reg.Register(c); err != nil {
			return nil, err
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

// usingIsolation logs when quota commits on this replica start using a
// different isolation level. reason explains a switch to serializable.
func (m *quotaCommitMetrics) usingIsolation(ctx context.Context, logger slog.Logger, isolation string, reason string) {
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
	logger.Info(ctx, "workspace quota commits use serializable isolation", slog.F("reason", reason))
}

// advertiseQuotaCommitProtocol records the quota commit protocol of this
// replica, after deleting the records of replicas whose rows are gone.
func (api *API) advertiseQuotaCommitProtocol(ctx context.Context) error {
	//nolint:gocritic // Recording replica capabilities is a system function.
	sysCtx := dbauthz.AsSystemRestricted(ctx)
	err := api.Database.DeleteOrphanedReplicaQuotaCommitProtocols(sysCtx)
	if err == nil {
		err = api.Database.UpsertReplicaQuotaCommitProtocol(sysCtx, database.UpsertReplicaQuotaCommitProtocolParams{
			ReplicaID: api.AGPL.ID,
			Protocol:  quotaCommitProtocol,
		})
	}
	if err != nil {
		return xerrors.Errorf("record workspace quota commit protocol: %w", err)
	}
	return nil
}

type committer struct {
	Log      slog.Logger
	Database database.Store
	Clock    quartz.Clock
	// Locks serializes quota commits on this replica. It is shared by every
	// committer of an API. If nil, commits are serialized only by the
	// database advisory lock.
	Locks *quotaLocks
	// Metrics records quota lock waits and timeouts. It is shared by every
	// committer of an API. If nil, nothing is recorded.
	Metrics *quotaCommitMetrics

	// jitter picks the backoff from [0, maxBackoff]. Defaults to a uniform
	// random duration.
	jitter func(maxBackoff time.Duration) time.Duration
	// readCommittedGate, if set, replaces readCommittedAllowed. Tests use it
	// to give one replica a different view of the other replicas.
	readCommittedGate func(ctx context.Context, db database.Store) (bool, error)
}

// newQuotaCommitter returns the committer for the API's quota commits. Every
// committer of an API shares its quota locks and metrics, so commits that
// are in flight when the API rebuilds its committer stay serialized.
func (api *API) newQuotaCommitter() *committer {
	return &committer{
		Log:      api.Logger.Named("quota_committer"),
		Database: api.Database,
		Clock:    api.Clock,
		Locks:    api.quotaLocks,
		Metrics:  api.quotaMetrics,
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

// waitForQuotaLock waits before polling the quota lock again after miss
// number misses (starting at 1). waitCtx is canceled with
// errCommitQuotaLockTimeout when the commit has waited too long.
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

// lockWaitError returns the error for a wait for the quota lock that ended
// because waitCtx is done.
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

// readCommittedAllowed reports whether quota commits may run at READ
// COMMITTED, which holds only while every replica that might commit quota
// implements quotaCommitProtocol. READ COMMITTED commits rely on the quota
// lock alone, and serializable isolation does not protect a commit from
// before the protocol against them. An empty replica set is unknown and
// reports false.
func (c *committer) readCommittedAllowed(ctx context.Context, db database.Store) (bool, error) {
	if c.readCommittedGate != nil {
		return c.readCommittedGate(ctx, db)
	}
	protocols, err := db.GetReplicaQuotaCommitProtocols(ctx, c.Clock.Now().Add(-quotaGateStoppedReplicaGrace))
	if err != nil {
		return false, xerrors.Errorf("get replica quota commit protocols: %w", err)
	}
	return protocols.Replicas > 0 && protocols.MinProtocol >= quotaCommitProtocol, nil
}

func isLockNotAvailable(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code.Name() == "lock_not_available"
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

	// Only waits for the quota lock use waitCtx. Once a commit holds the
	// lock, the timeout must not abort its queries.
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

	readCommitted, err := c.readCommittedAllowed(ctx, c.Database)
	if err != nil {
		q.logger.Warn(ctx, "cannot tell whether quota commits may use read committed isolation, using serializable", slog.Error(err))
	}
	if readCommitted {
		c.Metrics.usingIsolation(ctx, c.Log, quotaIsolationReadCommitted, "")
		resp, err := q.commitReadCommitted(ctx)
		if !errors.Is(err, errQuotaGateClosed) {
			return resp, err
		}
		q.logger.Info(ctx, "found a replica without the quota commit protocol, retrying the quota commit at serializable isolation", slog.Error(err))
		c.Metrics.usingIsolation(ctx, c.Log, quotaIsolationSerializable, err.Error())
	} else {
		reason := "a replica that might commit quota does not implement the quota commit protocol"
		if err != nil {
			reason = err.Error()
		}
		c.Metrics.usingIsolation(ctx, c.Log, quotaIsolationSerializable, reason)
	}
	return q.commitSerializable(ctx, waitCtx)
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
	start            time.Time
	lockWaitObserved bool
}

// lockAcquired records how long the commit waited for the quota lock, the
// first time it holds the lock.
func (q *quotaCommit) lockAcquired(isolation string) {
	if q.lockWaitObserved {
		return
	}
	q.lockWaitObserved = true
	q.Metrics.observeLockWait(isolation, q.Clock.Since(q.start))
}

// commitReadCommitted commits at READ COMMITTED isolation. It waits for the
// quota lock in the database, which queues waiters from every replica in
// order. Postgres makes a transaction's writes visible before it releases
// its advisory locks, and each READ COMMITTED statement takes a new
// snapshot, so every read after the lock sees the commits of all earlier
// holders. The reads and the cost update are therefore atomic relative to
// other quota commits, and there are no serialization failures to retry.
func (q *quotaCommit) commitReadCommitted(ctx context.Context) (*proto.CommitQuotaResponse, error) {
	var (
		consumed int64
		budget   int64
		permit   bool
	)
	err := q.Database.InTx(func(s database.Store) error {
		remaining := commitQuotaLockWaitTimeout - q.Clock.Since(q.start)
		if remaining <= 0 {
			return q.lockTimeoutError()
		}
		// Bound the wait by what is left of commitQuotaLockWaitTimeout. A
		// lock_timeout of zero disables the bound, so round up. The setting
		// lasts until the transaction ends, so it also bounds row lock
		// waits.
		err := s.SetTransactionLockTimeout(ctx, max(remaining.Milliseconds(), 1))
		if err != nil {
			return xerrors.Errorf("set quota lock timeout: %w", err)
		}
		err = s.AcquireLock(ctx, q.lockID)
		if err != nil {
			if isLockNotAvailable(err) {
				return q.lockTimeoutError()
			}
			if ctx.Err() != nil {
				return xerrors.Errorf("wait for workspace quota lock: %w", ctx.Err())
			}
			return xerrors.Errorf("wait for workspace quota lock: %w", err)
		}
		q.lockAcquired(quotaIsolationReadCommitted)

		consumed, err = s.GetQuotaConsumedForUser(ctx, database.GetQuotaConsumedForUserParams{
			OwnerID:        q.workspace.OwnerID,
			OrganizationID: q.workspace.OrganizationID,
		})
		if err != nil {
			return err
		}
		budget, err = s.GetQuotaAllowanceForUser(ctx, database.GetQuotaAllowanceForUserParams{
			UserID:         q.workspace.OwnerID,
			OrganizationID: q.workspace.OrganizationID,
		})
		if err != nil {
			return err
		}
		permit, consumed, err = q.charge(ctx, s, consumed, budget)
		if err != nil {
			return err
		}

		// A replica from before the quota commit protocol may have started
		// since the commit chose READ COMMITTED. It does not take the lock,
		// so check again as the last statement, after the reads and the
		// write. A replica registers before it serves any request, and a
		// replica that registers after this check starts committing quota
		// long after this transaction commits.
		allowed, err := q.readCommittedAllowed(ctx, s)
		if err != nil {
			return errors.Join(errQuotaGateClosed, err)
		}
		if !allowed {
			return errQuotaGateClosed
		}
		return nil
	}, &database.TxOptions{
		Isolation:    sql.LevelReadCommitted,
		TxIdentifier: commitQuotaReadCommittedTxID,
	})
	if err != nil {
		return nil, err
	}
	return quotaCommitResponse(permit, consumed, budget), nil
}

// commitSerializable commits at SERIALIZABLE isolation, which also protects
// against commits from replicas that do not take the quota lock. Each
// attempt tries the lock without blocking and, if another replica holds it,
// rolls back and polls again after a jittered wait.
func (q *quotaCommit) commitSerializable(ctx, waitCtx context.Context) (*proto.CommitQuotaResponse, error) {
	var (
		consumed int64
		budget   int64
		permit   bool
		err      error
	)
	for misses := 0; ; misses++ {
		if misses > 0 {
			q.logger.Debug(ctx, "workspace quota lock held by another commit, waiting", slog.F("misses", misses))
			if err := q.waitForQuotaLock(waitCtx, misses); err != nil {
				return nil, err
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
			consumed, budget, permit = 0, 0, false

			// Take the quota lock before reading anything. The lock must not
			// block: the transaction's snapshot is taken by its first
			// statement, so a commit that waited here would read data from
			// before the holder committed and then fail to serialize.
			// Instead, a commit that misses the lock rolls back, releasing
			// its connection, and tries again with a new snapshot. If the
			// holder commits after this statement takes its snapshot but
			// before the lock check, the commit still fails to serialize and
			// is retried: by serializable isolation if the holder was
			// serializable, and by the FOR SHARE row locks below if it was
			// READ COMMITTED.
			locked, err := s.TryAcquireLock(ctx, q.lockID)
			if err != nil {
				return err
			}
			if !locked {
				// The tx metrics read the identifier after InTx returns. A
				// miss on a retry gets its own identifier, so that
				// commit_quota_lock_miss never carries serialization retries
				// and a failed commit_quota is always a failed commit.
				txOpts.TxIdentifier = commitQuotaLockMissTxID
				if executions > 1 {
					txOpts.TxIdentifier = commitQuotaRetryLockMissTxID
				}
				return errCommitQuotaLockBusy
			}
			q.lockAcquired(quotaIsolationSerializable)

			consumed, err = s.GetQuotaConsumedForUserForShare(ctx, database.GetQuotaConsumedForUserForShareParams{
				OwnerID:        q.workspace.OwnerID,
				OrganizationID: q.workspace.OrganizationID,
			})
			if err != nil {
				return err
			}

			budget, err = s.GetQuotaAllowanceForUser(ctx, database.GetQuotaAllowanceForUserParams{
				UserID:         q.workspace.OwnerID,
				OrganizationID: q.workspace.OrganizationID,
			})
			if err != nil {
				return err
			}

			permit, consumed, err = q.charge(ctx, s, consumed, budget)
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
		return nil, err
	}
	return quotaCommitResponse(permit, consumed, budget), nil
}

// charge admits the build if its cost fits in the budget, given the
// consumed credits, and records the cost. The commit must hold the quota
// lock. It returns whether the build was admitted and the consumed credits
// to report.
func (q *quotaCommit) charge(ctx context.Context, s database.Store, consumed, budget int64) (bool, int64, error) {
	// If the new build will reduce overall quota consumption, then we
	// allow it even if the user is over quota.
	netIncrease := true
	prevBuild, err := s.GetWorkspaceBuildByWorkspaceIDAndBuildNumber(ctx, database.GetWorkspaceBuildByWorkspaceIDAndBuildNumberParams{
		WorkspaceID: q.workspace.ID,
		BuildNumber: q.build.BuildNumber - 1,
	})
	if err == nil {
		netIncrease = q.request.DailyCost >= prevBuild.DailyCost
		q.Log.Debug(
			ctx, "previous build cost",
			slog.F("prev_cost", prevBuild.DailyCost),
			slog.F("next_cost", q.request.DailyCost),
			slog.F("net_increase", netIncrease),
		)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, 0, err
	}

	newConsumed := int64(q.request.DailyCost) + consumed
	if newConsumed > budget && netIncrease {
		q.Log.Debug(
			ctx, "over quota, rejecting",
			slog.F("prev_consumed", consumed),
			slog.F("next_consumed", newConsumed),
			slog.F("budget", budget),
		)
		return false, consumed, nil
	}

	err = s.UpdateWorkspaceBuildCostByID(ctx, database.UpdateWorkspaceBuildCostByIDParams{
		ID:        q.build.ID,
		DailyCost: q.request.DailyCost,
	})
	if err != nil {
		return false, 0, err
	}
	return true, newConsumed, nil
}

func quotaCommitResponse(permit bool, consumed, budget int64) *proto.CommitQuotaResponse {
	return &proto.CommitQuotaResponse{
		Ok: permit,
		// #nosec G115 - Safe conversion as quota credits consumed value is expected to be within int32 range
		CreditsConsumed: int32(consumed),
		// #nosec G115 - Safe conversion as quota budget value is expected to be within int32 range
		Budget: int32(budget),
	}
}

// @Summary Get workspace quota by user deprecated
// @ID get-workspace-quota-by-user-deprecated
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param user path string true "User ID, name, or me"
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
// @ID get-workspace-quota-by-user
// @Security CoderSessionToken
// @Produce json
// @Tags Enterprise
// @Param user path string true "User ID, name, or me"
// @Param organization path string true "Organization ID" format(uuid)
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
