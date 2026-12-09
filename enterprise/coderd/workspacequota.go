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
// 11.15s, which rides out a burst without stalling a build for long.
const (
	commitQuotaMaxRetries  = 10
	commitQuotaBackoffBase = 50 * time.Millisecond
	commitQuotaBackoffCap  = 2 * time.Second
)

// Quota commits for one owner and organization are serialized, so they no
// longer conflict with each other. Within a replica they queue on quotaLocks.
// Across replicas, each attempt first tries a transaction-scoped advisory
// lock and, if another replica holds it, rolls back and polls again after a
// jittered wait. Polling waits do not count toward commitQuotaMaxRetries.
// commitQuotaLockWaitTimeout bounds the total time a commit may wait for the
// lock, because the context of a provisioner job has no deadline.
const (
	commitQuotaLockPollBase    = 25 * time.Millisecond
	commitQuotaLockPollCap     = time.Second
	commitQuotaLockWaitTimeout = 2 * time.Minute
)

// A commit that holds the quota lock and then stalls, for example because
// its process is frozen or partitioned from the database, keeps its
// transaction open and blocks every other commit for the owner until TCP
// keepalive notices, which can take hours. commitQuotaHolderIdleTimeout
// bounds how long the holder's transaction may sit idle before the database
// ends its session and releases the lock. It is set only after the lock is
// taken: under SERIALIZABLE the first statement fixes the snapshot, so any
// statement before the lock would widen the window in which the attempt
// reads data from before the previous holder committed.
const commitQuotaHolderIdleTimeout = 15 * time.Second

// Transaction identifiers for the tx metrics. The metrics record one
// identifier for each InTx call, including its serialization retries, so the
// identifiers keep lock contention apart from serialization failures.
//   - commit_quota: the transaction held the quota lock on its last
//     execution. Its retries are serialization retries, and its failure is a
//     failed commit.
//   - commit_quota_lock_miss: the only execution of the transaction found
//     the lock held by another replica. It never has retries, and the commit
//     polls for the lock again.
//   - commit_quota_retry_lock_miss: the transaction failed to serialize and
//     then found the lock held on a retry. Its retries are serialization
//     retries, and the commit polls for the lock again.
const (
	commitQuotaTxID              = "commit_quota"
	commitQuotaLockMissTxID      = "commit_quota_lock_miss"
	commitQuotaRetryLockMissTxID = "commit_quota_retry_lock_miss"
)

var (
	// errCommitQuotaLockBusy rolls back an attempt that could not take the
	// quota lock.
	errCommitQuotaLockBusy = xerrors.New("workspace quota lock is held by another commit")
	// errCommitQuotaLockTimeout is returned when a commit waited longer than
	// commitQuotaLockWaitTimeout for the quota lock.
	errCommitQuotaLockTimeout = xerrors.New("timed out waiting for the workspace quota lock")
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

// quotaCommitMetrics records how long quota commits wait for the quota lock.
// A nil *quotaCommitMetrics records nothing.
type quotaCommitMetrics struct {
	lockWait     prometheus.Histogram
	lockTimeouts prometheus.Counter
}

func newQuotaCommitMetrics(reg prometheus.Registerer) (*quotaCommitMetrics, error) {
	m := &quotaCommitMetrics{
		lockWait: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "coderd",
			Subsystem: "workspace_quota",
			Name:      "lock_wait_seconds",
			Help: "Time a workspace quota commit waited for the quota lock of its owner and organization, " +
				"on this replica and in the database.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120},
		}),
		lockTimeouts: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "coderd",
			Subsystem: "workspace_quota",
			Name:      "lock_wait_timeouts_total",
			Help:      "Workspace quota commits that failed because they waited too long for the quota lock.",
		}),
	}
	for _, c := range []prometheus.Collector{m.lockWait, m.lockTimeouts} {
		if err := reg.Register(c); err != nil {
			return nil, xerrors.Errorf("register workspace quota metric: %w", err)
		}
	}
	return m, nil
}

func (m *quotaCommitMetrics) observeLockWait(wait time.Duration) {
	if m == nil {
		return
	}
	m.lockWait.Observe(wait.Seconds())
}

func (m *quotaCommitMetrics) lockTimedOut() {
	if m == nil {
		return
	}
	m.lockTimeouts.Inc()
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
// because waitCtx is done. A wait that timed out is counted; a wait the
// caller canceled is not.
func (c *committer) lockWaitError(waitCtx context.Context) error {
	if errors.Is(context.Cause(waitCtx), errCommitQuotaLockTimeout) {
		c.Metrics.lockTimedOut()
		return xerrors.Errorf("wait for workspace quota lock after %s: %w", commitQuotaLockWaitTimeout, errCommitQuotaLockTimeout)
	}
	return xerrors.Errorf("wait for workspace quota lock: %w", waitCtx.Err())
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

	logger := c.Log.With(
		slog.F("job_id", jobID),
		slog.F("owner_id", workspace.OwnerID),
		slog.F("organization_id", workspace.OrganizationID),
	)

	// The lock wait covers the in-process lock and the database polling. It
	// is observed the first time the commit holds the database lock.
	waitStart := c.Clock.Now()
	lockWaitObserved := false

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

	var (
		consumed int64
		budget   int64
		permit   bool
		lockID   = quotaLockID(workspace.OwnerID, workspace.OrganizationID)
	)
	for misses := 0; ; misses++ {
		if misses > 0 {
			logger.Debug(ctx, "workspace quota lock held by another commit, waiting", slog.F("misses", misses))
			if err := c.waitForQuotaLock(waitCtx, misses); err != nil {
				return nil, err
			}
		}

		executions := 0
		txOpts := &database.TxOptions{
			Isolation:         sql.LevelSerializable,
			TxIdentifier:      commitQuotaTxID,
			SerialMaxAttempts: commitQuotaMaxRetries + 1,
			BeforeSerialRetry: func(attempt int) error {
				logger.Debug(ctx, "quota commit hit serialization failure, retrying", slog.F("attempt", attempt))
				return c.commitQuotaBackoff(ctx, attempt)
			},
		}
		err = c.Database.InTx(func(s database.Store) error {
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
			// before the lock check, serializable isolation still detects
			// the conflict and the attempt is retried.
			locked, err := s.TryAcquireLock(ctx, lockID)
			if err != nil {
				return err
			}
			if !locked {
				// The tx metrics read the identifier after InTx returns. A
				// miss on a retry gets its own identifier, so that
				// commit_quota_lock_miss never carries serialization retries.
				txOpts.TxIdentifier = commitQuotaLockMissTxID
				if executions > 1 {
					txOpts.TxIdentifier = commitQuotaRetryLockMissTxID
				}
				return errCommitQuotaLockBusy
			}
			if !lockWaitObserved {
				lockWaitObserved = true
				c.Metrics.observeLockWait(c.Clock.Since(waitStart))
			}

			// See commitQuotaHolderIdleTimeout. This must stay after the
			// lock, never before it.
			err = s.SetTransactionIdleTimeout(ctx, commitQuotaHolderIdleTimeout.Milliseconds())
			if err != nil {
				return xerrors.Errorf("set quota holder idle timeout: %w", err)
			}

			consumed, err = s.GetQuotaConsumedForUser(ctx, database.GetQuotaConsumedForUserParams{
				OwnerID:        workspace.OwnerID,
				OrganizationID: workspace.OrganizationID,
			})
			if err != nil {
				return err
			}

			budget, err = s.GetQuotaAllowanceForUser(ctx, database.GetQuotaAllowanceForUserParams{
				UserID:         workspace.OwnerID,
				OrganizationID: workspace.OrganizationID,
			})
			if err != nil {
				return err
			}

			// If the new build will reduce overall quota consumption, then we
			// allow it even if the user is over quota.
			netIncrease := true
			prevBuild, err := s.GetWorkspaceBuildByWorkspaceIDAndBuildNumber(ctx, database.GetWorkspaceBuildByWorkspaceIDAndBuildNumberParams{
				WorkspaceID: workspace.ID,
				BuildNumber: nextBuild.BuildNumber - 1,
			})
			if err == nil {
				netIncrease = request.DailyCost >= prevBuild.DailyCost
				c.Log.Debug(
					ctx, "previous build cost",
					slog.F("prev_cost", prevBuild.DailyCost),
					slog.F("next_cost", request.DailyCost),
					slog.F("net_increase", netIncrease),
				)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}

			newConsumed := int64(request.DailyCost) + consumed
			if newConsumed > budget && netIncrease {
				c.Log.Debug(
					ctx, "over quota, rejecting",
					slog.F("prev_consumed", consumed),
					slog.F("next_consumed", newConsumed),
					slog.F("budget", budget),
				)
				return nil
			}

			err = s.UpdateWorkspaceBuildCostByID(ctx, database.UpdateWorkspaceBuildCostByIDParams{
				ID:        nextBuild.ID,
				DailyCost: request.DailyCost,
			})
			if err != nil {
				return err
			}
			permit = true
			consumed = newConsumed
			return nil
		}, txOpts)
		if !errors.Is(err, errCommitQuotaLockBusy) {
			break
		}
	}
	if err != nil {
		if database.IsSerializedError(err) {
			logger.Warn(ctx, "quota commit retries exhausted", slog.Error(err))
		}
		return nil, err
	}

	return &proto.CommitQuotaResponse{
		Ok: permit,
		// #nosec G115 - Safe conversion as quota credits consumed value is expected to be within int32 range
		CreditsConsumed: int32(consumed),
		// #nosec G115 - Safe conversion as quota budget value is expected to be within int32 range
		Budget: int32(budget),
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
