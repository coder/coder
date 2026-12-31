package coderd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agplcoderd "github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

// quotaFenceEnv is one owner in one organization with a quota allowance,
// in a database that can also be opened with other session settings.
type quotaFenceEnv struct {
	quotaLockEnv
	url   string
	sqlDB *sql.DB
}

func newQuotaFenceEnv(t *testing.T, allowance int) quotaFenceEnv {
	t.Helper()
	connURL, err := dbtestutil.Open(t)
	require.NoError(t, err)
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t, dbtestutil.WithURL(connURL))
	user := dbgen.User(t, db, database.User{})
	org := dbfake.Organization(t, db).EveryoneAllowance(allowance).Members(user).Do()
	return quotaFenceEnv{
		quotaLockEnv: quotaLockEnv{db: db, ownerID: user.ID, orgID: org.Org.ID},
		url:          connURL,
		sqlDB:        sqlDB,
	}
}

// storeWithSettings opens the environment's database with session settings
// given as libpq options, for example "-c lock_timeout=7s".
func (e quotaFenceEnv) storeWithSettings(t *testing.T, options string) database.Store {
	t.Helper()
	u, err := url.Parse(e.url)
	require.NoError(t, err)
	q := u.Query()
	q.Set("options", options)
	u.RawQuery = q.Encode()
	sqlDB, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return database.New(sqlDB)
}

// lockWaiters counts sessions of the test database that wait for a lock.
func (e quotaFenceEnv) lockWaiters(ctx context.Context, t *testing.T) int {
	var waiters int
	err := e.sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
	`).Scan(&waiters)
	assert.NoError(t, err)
	return waiters
}

// readCommitted returns a READ COMMITTED committer, as on a replica of this
// version. Each call stands in for a separate replica.
func (quotaFenceEnv) readCommitted(t *testing.T, db database.Store, hooks *quotaHooks) *committer {
	if hooks == nil {
		hooks = &quotaHooks{}
	}
	return &committer{
		Log:      testutil.Logger(t),
		Database: &quotaHookStore{Store: db, hooks: hooks},
		Clock:    quartz.NewReal(),
		Locks:    newQuotaLocks(),
	}
}

func (s *quotaHookStore) LockWorkspaceQuotaFence(ctx context.Context, arg database.LockWorkspaceQuotaFenceParams) error {
	err := s.Store.LockWorkspaceQuotaFence(ctx, arg)
	if err == nil && s.hooks.afterFence != nil {
		s.hooks.afterFence(s.execution, s.Store)
	}
	return err
}

// legacyWriter commits quota the way versions without the quota fence did:
// in a SERIALIZABLE transaction that the store retries, reading the
// consumption, the allowance and the previous build's cost in separate
// statements and then updating the build's cost.
type legacyWriter struct {
	db database.Store
	// beforeWrite runs between the reads and the write of each attempt.
	beforeWrite func(attempt int)
	// afterWrite runs after the write of each attempt that writes.
	afterWrite func(attempt int)
}

type legacyResult struct {
	admitted bool
	// writeErrs holds the error of each attempt whose write failed.
	writeErrs []error
	err       error
}

func (w legacyWriter) commit(ctx context.Context, req *proto.CommitQuotaRequest) legacyResult {
	var res legacyResult
	jobID, err := uuid.Parse(req.JobId)
	if err != nil {
		return legacyResult{err: err}
	}
	build, err := w.db.GetWorkspaceBuildByJobID(ctx, jobID)
	if err != nil {
		return legacyResult{err: err}
	}
	ws, err := w.db.GetWorkspaceByID(ctx, build.WorkspaceID)
	if err != nil {
		return legacyResult{err: err}
	}
	attempt := 0
	res.err = w.db.InTx(func(tx database.Store) error {
		attempt++
		res.admitted = false
		consumed, err := tx.GetQuotaConsumedForUser(ctx, database.GetQuotaConsumedForUserParams{
			OwnerID:        ws.OwnerID,
			OrganizationID: ws.OrganizationID,
		})
		if err != nil {
			return err
		}
		budget, err := tx.GetQuotaAllowanceForUser(ctx, database.GetQuotaAllowanceForUserParams{
			UserID:         ws.OwnerID,
			OrganizationID: ws.OrganizationID,
		})
		if err != nil {
			return err
		}
		netIncrease := true
		prev, err := tx.GetWorkspaceBuildByWorkspaceIDAndBuildNumber(ctx, database.GetWorkspaceBuildByWorkspaceIDAndBuildNumberParams{
			WorkspaceID: ws.ID,
			BuildNumber: build.BuildNumber - 1,
		})
		if err == nil {
			netIncrease = req.DailyCost >= prev.DailyCost
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if w.beforeWrite != nil {
			w.beforeWrite(attempt)
		}
		if consumed+int64(req.DailyCost) > budget && netIncrease {
			return nil
		}
		err = tx.UpdateWorkspaceBuildCostByID(ctx, database.UpdateWorkspaceBuildCostByIDParams{
			ID:        build.ID,
			DailyCost: req.DailyCost,
		})
		if err != nil {
			res.writeErrs = append(res.writeErrs, err)
			return err
		}
		if w.afterWrite != nil {
			w.afterWrite(attempt)
		}
		res.admitted = true
		return nil
		// Production stores tried a serializable transaction 3 times.
	}, &database.TxOptions{Isolation: sql.LevelSerializable, SerialMaxAttempts: 3})
	// The last attempt can write and then fail at COMMIT, which rolls the
	// charge back, so a failed transaction admitted nothing.
	if res.err != nil {
		res.admitted = false
	}
	return res
}

func (w legacyWriter) commitAsync(ctx context.Context, req *proto.CommitQuotaRequest) <-chan legacyResult {
	ch := make(chan legacyResult, 1)
	go func() { ch <- w.commit(ctx, req) }()
	return ch
}

// TestCommitQuotaFenceStaleLegacyWriter races a legacy commit that reads
// before a READ COMMITTED commit charges and writes after it commits. Its
// write must fail to serialize and its retry must see the charge.
func TestCommitQuotaFenceStaleLegacyWriter(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// fenceExists creates the owner's fence row before the race.
		fenceExists bool
		// buildAfterSnapshot creates the READ COMMITTED commit's build after
		// the legacy commit's snapshot, so the legacy commit cannot see it.
		buildAfterSnapshot bool
	}{
		{name: "FenceExists", fenceExists: true},
		{name: "FirstUse"},
		{name: "InvisibleBuild", buildAfterSnapshot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			// The budget admits one of the two builds.
			env := newQuotaFenceEnv(t, 10)
			if tc.fenceExists {
				err := env.db.InTx(func(tx database.Store) error {
					return tx.LockWorkspaceQuotaFence(ctx, database.LockWorkspaceQuotaFenceParams{
						OwnerID: env.ownerID, OrganizationID: env.orgID, RestoreLockTimeout: "0",
					})
				}, nil)
				require.NoError(t, err)
			}
			legacyBuild := env.build(t, 10)
			var rcBuild *proto.CommitQuotaRequest
			if !tc.buildAfterSnapshot {
				rcBuild = env.build(t, 10)
			}

			read, resume := make(chan struct{}), make(chan struct{})
			legacy := legacyWriter{db: env.db, beforeWrite: func(attempt int) {
				if attempt == 1 {
					read <- struct{}{}
					<-resume
				}
			}}
			legacyRes := legacy.commitAsync(ctx, legacyBuild)
			testutil.RequireReceive(ctx, t, read)

			if tc.buildAfterSnapshot {
				rcBuild = env.build(t, 10)
			}
			resp, err := env.readCommitted(t, env.db, nil).CommitQuota(ctx, rcBuild)
			require.NoError(t, err)
			require.True(t, resp.Ok)
			require.EqualValues(t, 10, resp.CreditsConsumed)

			close(resume)
			res := testutil.RequireReceive(ctx, t, legacyRes)
			require.NoError(t, res.err)
			require.False(t, res.admitted, "the retry must see the charge")
			require.Len(t, res.writeErrs, 1)
			require.True(t, database.IsSerializedError(res.writeErrs[0]), "first write: %v", res.writeErrs[0])
			require.EqualValues(t, 10, env.consumed(ctx, t))
		})
	}
}

// TestCommitQuotaFenceLegacyHolder covers a legacy commit that charged a
// build and has not committed yet. Its trigger holds the fence row, so a
// READ COMMITTED commit waits for it and then sees its charge.
func TestCommitQuotaFenceLegacyHolder(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	env := newQuotaFenceEnv(t, 10)
	legacyBuild, rcBuild := env.build(t, 10), env.build(t, 10)

	written, resume := make(chan struct{}), make(chan struct{})
	legacy := legacyWriter{db: env.db, afterWrite: func(attempt int) {
		if attempt == 1 {
			written <- struct{}{}
			<-resume
		}
	}}
	legacyRes := legacy.commitAsync(ctx, legacyBuild)
	testutil.RequireReceive(ctx, t, written)

	metrics, err := newQuotaCommitMetrics(prometheus.NewRegistry())
	require.NoError(t, err)
	rc := env.readCommitted(t, env.db, nil)
	rc.Metrics = metrics
	rcRes := commitQuotaAsync(ctx, rc, rcBuild)
	require.Eventually(t, func() bool {
		return env.lockWaiters(ctx, t) == 1
	}, testutil.WaitShort, testutil.IntervalFast)
	require.EqualValues(t, 1, promtestutil.ToFloat64(metrics.lockWaiters.WithLabelValues(quotaLockWaitDatabase)))

	close(resume)
	res := testutil.RequireReceive(ctx, t, legacyRes)
	require.NoError(t, res.err)
	require.True(t, res.admitted)

	r := testutil.RequireReceive(ctx, t, rcRes)
	require.NoError(t, r.err)
	require.False(t, r.resp.Ok)
	require.EqualValues(t, 10, r.resp.CreditsConsumed)
	require.EqualValues(t, 10, env.consumed(ctx, t))
	require.Zero(t, promtestutil.ToFloat64(metrics.lockWaiters.WithLabelValues(quotaLockWaitDatabase)))
}

// TestCommitQuotaFenceReplayDeadlock replays one job's quota commit on a
// legacy replica while a READ COMMITTED commit of the same job holds the
// fence row, which deadlocks. The legacy session's long deadlock_timeout
// makes the READ COMMITTED commit the victim, and it must retry.
func TestCommitQuotaFenceReplayDeadlock(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	env := newQuotaFenceEnv(t, 100)
	build := env.build(t, 10)

	fenced, resume := make(chan struct{}), make(chan struct{})
	hooks := &quotaHooks{afterFence: func(execution int, _ database.Store) {
		if execution == 1 {
			fenced <- struct{}{}
			<-resume
		}
	}}
	rcRes := commitQuotaAsync(ctx, env.readCommitted(t, env.db, hooks), build)
	testutil.RequireReceive(ctx, t, fenced)

	legacy := legacyWriter{db: env.storeWithSettings(t, "-c deadlock_timeout=10min")}
	legacyRes := legacy.commitAsync(ctx, build)
	require.Eventually(t, func() bool {
		return env.lockWaiters(ctx, t) == 1
	}, testutil.WaitShort, testutil.IntervalFast)

	close(resume)
	res := testutil.RequireReceive(ctx, t, legacyRes)
	require.NoError(t, res.err)
	require.True(t, res.admitted)

	r := testutil.RequireReceive(ctx, t, rcRes)
	require.NoError(t, r.err)
	require.True(t, r.resp.Ok)
	require.EqualValues(t, 2, hooks.executions.Load(), "the deadlocked attempt must be retried")
	require.EqualValues(t, 10, env.consumed(ctx, t))
}

// TestCommitQuotaWaiterSlots covers the cap on commits that wait for the
// quota locks in the database. A commit that finds no free slot must poll
// without holding a connection while it waits.
func TestCommitQuotaWaiterSlots(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	env := newQuotaFenceEnv(t, 1000)
	otherOwner := dbgen.User(t, env.db, database.User{})
	dbgen.OrganizationMember(t, env.db, database.OrganizationMember{UserID: otherOwner.ID, OrganizationID: env.orgID})
	otherBuild := func() *proto.CommitQuotaRequest {
		ws := dbfake.WorkspaceBuild(t, env.db, database.WorkspaceTable{OrganizationID: env.orgID, OwnerID: otherOwner.ID}).Do()
		return &proto.CommitQuotaRequest{JobId: ws.Build.JobID.String(), DailyCost: 10}
	}

	// pause holds a commit's quota locks after it charged, until resumed.
	pause := func() (*quotaHooks, chan struct{}, chan struct{}) {
		held, resume := make(chan struct{}), make(chan struct{})
		return &quotaHooks{afterConsumed: func(execution int, _ int64) {
			if execution == 1 {
				held <- struct{}{}
				<-resume
			}
		}}, held, resume
	}

	// Replica 1 has one waiter slot, which a commit for the first owner
	// holds while it holds that owner's quota locks.
	metrics, err := newQuotaCommitMetrics(prometheus.NewRegistry())
	require.NoError(t, err)
	slots := newQuotaCommitSlots(1)
	hooksA, heldA, resumeA := pause()
	holderA := env.readCommitted(t, env.db, hooksA)
	holderA.Slots, holderA.Metrics = slots, metrics
	resA := commitQuotaAsync(ctx, holderA, env.build(t, 10))
	testutil.RequireReceive(ctx, t, heldA)

	// Replica 2 holds the other owner's quota locks.
	hooksB, heldB, resumeB := pause()
	resB := commitQuotaAsync(ctx, env.readCommitted(t, env.db, hooksB), otherBuild())
	testutil.RequireReceive(ctx, t, heldB)

	// A commit for the other owner on replica 1 finds no free slot, so it
	// only tries the locks and polls.
	clock := quartz.NewMock(t)
	poll := clock.Trap().NewTimer("CommitQuota", "lock_wait")
	defer poll.Close()
	pollerHooks := &quotaHooks{}
	poller := env.readCommitted(t, env.db, pollerHooks)
	poller.Clock, poller.Slots, poller.Metrics = clock, slots, metrics
	resPoller := commitQuotaAsync(ctx, poller, otherBuild())
	call := poll.MustWait(ctx)
	require.Equal(t, []string{commitQuotaReadCommittedLockMissTxID}, hookLog(pollerHooks, &pollerHooks.ids))
	require.EqualValues(t, 1, promtestutil.ToFloat64(metrics.lockWaiters.WithLabelValues(quotaLockWaitPolling)))
	require.Zero(t, promtestutil.ToFloat64(metrics.lockWaiters.WithLabelValues(quotaLockWaitDatabase)))
	require.Zero(t, env.lockWaiters(ctx, t), "a polling commit must not wait in the database")

	// Once replica 2 commits, the poller takes the locks on its next poll
	// even though replica 1's slot is still taken.
	close(resumeB)
	b := testutil.RequireReceive(ctx, t, resB)
	require.NoError(t, b.err)
	call.MustRelease(ctx)
	clock.Advance(call.Duration).MustWait(ctx)
	p := testutil.RequireReceive(ctx, t, resPoller)
	require.NoError(t, p.err)
	require.True(t, p.resp.Ok)
	require.EqualValues(t, 20, p.resp.CreditsConsumed)
	require.Equal(t, []string{commitQuotaReadCommittedLockMissTxID, commitQuotaReadCommittedTxID}, hookLog(pollerHooks, &pollerHooks.ids))
	require.Zero(t, promtestutil.ToFloat64(metrics.lockWaiters.WithLabelValues(quotaLockWaitPolling)))

	close(resumeA)
	a := testutil.RequireReceive(ctx, t, resA)
	require.NoError(t, a.err)
	require.True(t, a.resp.Ok)
	release, ok := slots.tryAcquire()
	require.True(t, ok, "the slot must be released")
	release()
}

func TestQuotaCommitSlotCount(t *testing.T) {
	t.Parallel()
	for maxOpen, want := range map[int64]int{1: 1, 2: 1, 3: 1, 10: 5, 11: 5, 100: 50} {
		require.Equal(t, want, quotaCommitSlotCount(maxOpen), "max open %d", maxOpen)
	}
}

// TestCommitQuotaReadCommittedTimeouts covers the session settings of a
// READ COMMITTED commit and how failed waits for the quota locks are
// reported.
func TestCommitQuotaReadCommittedTimeouts(t *testing.T) {
	t.Parallel()

	// holdQuotaLock holds the owner's advisory lock in another transaction
	// until the test ends.
	holdQuotaLock := func(ctx context.Context, t *testing.T, env quotaFenceEnv) {
		held, release := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- env.db.InTx(func(tx database.Store) error {
				if err := tx.AcquireLock(ctx, quotaLockID(env.ownerID, env.orgID)); err != nil {
					return err
				}
				held <- struct{}{}
				<-release
				return nil
			}, nil)
		}()
		t.Cleanup(func() {
			close(release)
			<-done
		})
		testutil.RequireReceive(ctx, t, held)
	}

	// The settings in effect after the quota locks are held: lock_timeout
	// is back to the session's value and the idle timeout is bounded,
	// unless the session's own bound is stricter.
	for _, tc := range []struct {
		name        string
		options     string
		lockTimeout string
		idleTimeout string
	}{
		{name: "Defaults", lockTimeout: "0", idleTimeout: "15s"},
		{name: "OperatorValues", options: "-c lock_timeout=7s -c idle_in_transaction_session_timeout=5s", lockTimeout: "7s", idleTimeout: "5s"},
		{name: "LooserIdleTimeout", options: "-c idle_in_transaction_session_timeout=1min", lockTimeout: "0", idleTimeout: "15s"},
	} {
		t.Run("SettingsAfterLock/"+tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			env := newQuotaFenceEnv(t, 100)
			db := env.db
			if tc.options != "" {
				db = env.storeWithSettings(t, tc.options)
			}
			var got database.SetQuotaCommitTimeoutsRow
			hooks := &quotaHooks{afterFence: func(_ int, tx database.Store) {
				// A lock_timeout of 0 leaves it unchanged, so this reads the
				// settings without changing them.
				var err error
				got, err = tx.SetQuotaCommitTimeouts(ctx, database.SetQuotaCommitTimeoutsParams{
					IdleTimeoutMs: commitQuotaHolderIdleTimeout.Milliseconds(),
				})
				assert.NoError(t, err)
			}}
			resp, err := env.readCommitted(t, db, hooks).CommitQuota(ctx, env.build(t, 10))
			require.NoError(t, err)
			require.True(t, resp.Ok)
			require.Equal(t, tc.lockTimeout, got.PreviousLockTimeout)
			require.Equal(t, tc.idleTimeout, got.IdleInTransactionSessionTimeout)
		})
	}

	t.Run("LockTimeout", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaFenceEnv(t, 100)
		holdQuotaLock(ctx, t, env)

		// Leave the commit 100ms of its wait, so lock_timeout ends it.
		clock := quartz.NewMock(t)
		hooks := &quotaHooks{beforeExecution: func(int) {
			clock.Advance(commitQuotaLockWaitTimeout - 100*time.Millisecond)
		}}
		metrics, err := newQuotaCommitMetrics(prometheus.NewRegistry())
		require.NoError(t, err)
		c := env.readCommitted(t, env.db, hooks)
		c.Clock, c.Metrics = clock, metrics
		_, err = c.CommitQuota(ctx, env.build(t, 10))
		require.ErrorIs(t, err, errCommitQuotaLockTimeout)
		require.EqualValues(t, 1, promtestutil.ToFloat64(metrics.lockTimeouts))
		require.Zero(t, promtestutil.ToFloat64(metrics.lockWaiters.WithLabelValues(quotaLockWaitDatabase)))
	})

	t.Run("StatementTimeout", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaFenceEnv(t, 100)
		holdQuotaLock(ctx, t, env)

		metrics, err := newQuotaCommitMetrics(prometheus.NewRegistry())
		require.NoError(t, err)
		c := env.readCommitted(t, env.storeWithSettings(t, "-c statement_timeout=300ms"), nil)
		c.Metrics = metrics
		_, err = c.CommitQuota(ctx, env.build(t, 10))
		require.ErrorIs(t, err, errCommitQuotaLockTimeout)
		require.ErrorContains(t, err, "the database canceled the wait")
		require.NotErrorIs(t, err, context.Canceled)
		require.EqualValues(t, 1, promtestutil.ToFloat64(metrics.lockTimeouts))
	})

	t.Run("CallerCanceled", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaFenceEnv(t, 100)
		holdQuotaLock(ctx, t, env)

		metrics, err := newQuotaCommitMetrics(prometheus.NewRegistry())
		require.NoError(t, err)
		c := env.readCommitted(t, env.db, nil)
		c.Metrics = metrics
		commitCtx, cancel := context.WithCancel(ctx)
		resCh := commitQuotaAsync(commitCtx, c, env.build(t, 10))
		require.Eventually(t, func() bool {
			return env.lockWaiters(ctx, t) == 1
		}, testutil.WaitShort, testutil.IntervalFast)
		cancel()
		r := testutil.RequireReceive(ctx, t, resCh)
		require.ErrorIs(t, r.err, context.Canceled)
		require.NotErrorIs(t, r.err, errCommitQuotaLockTimeout)
		require.Zero(t, promtestutil.ToFloat64(metrics.lockTimeouts))
	})
}

// TestCommitQuotaFenceInvariant runs bursts of commits for one owner through
// READ COMMITTED replicas, a replica forced to SERIALIZABLE isolation and a
// legacy replica without the quota lock, against a binding budget. No mix of
// them may admit more than the budget.
func TestCommitQuotaFenceInvariant(t *testing.T) {
	t.Parallel()

	const (
		builds    = 40
		cost      = 10
		allowance = 100
	)
	for run := range 3 {
		t.Run(fmt.Sprintf("Run%d", run), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitSuperLong)
			env := newQuotaFenceEnv(t, allowance)

			type writer func(req *proto.CommitQuotaRequest) (admitted bool, err error)
			viaCommitter := func(c *committer) writer {
				return func(req *proto.CommitQuotaRequest) (bool, error) {
					resp, err := c.CommitQuota(ctx, req)
					if err != nil {
						return false, err
					}
					return resp.Ok, nil
				}
			}
			var writers []writer
			for range 3 {
				c := env.readCommitted(t, env.db, nil)
				c.Slots = newQuotaCommitSlots(1)
				writers = append(writers, viaCommitter(c))
			}
			serializable := env.readCommitted(t, env.db, nil)
			serializable.Serializable = true
			writers = append(writers, viaCommitter(serializable))
			legacy := legacyWriter{db: env.db}
			writers = append(writers, func(req *proto.CommitQuotaRequest) (bool, error) {
				res := legacy.commit(ctx, req)
				return res.admitted, res.err
			})

			reqs := make([]*proto.CommitQuotaRequest, builds)
			for i := range reqs {
				reqs[i] = env.build(t, cost)
			}
			var (
				admitted atomic.Int64
				wg       sync.WaitGroup
			)
			for i, req := range reqs {
				wg.Add(1)
				go func() {
					defer wg.Done()
					write := writers[i%len(writers)]
					ok, err := write(req)
					// Only the legacy writer may run out of serialization
					// retries, as it did before the quota lock.
					if err != nil && i%len(writers) != len(writers)-1 {
						assert.NoError(t, err)
					}
					if ok {
						admitted.Add(1)
					}
				}()
			}
			wg.Wait()

			consumed := env.consumed(ctx, t)
			require.LessOrEqual(t, consumed, int64(allowance))
			require.EqualValues(t, admitted.Load()*cost, consumed)
			require.EqualValues(t, allowance/cost, admitted.Load(), "the budget binds, so it must fill")
		})
	}
}

func TestNewQuotaCommitter(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	clock := quartz.NewMock(t)
	metrics, err := newQuotaCommitMetrics(prometheus.NewRegistry())
	require.NoError(t, err)
	for _, serializable := range []bool{false, true} {
		dv := &codersdk.DeploymentValues{}
		require.NoError(t, dv.WorkspaceQuotaSerializableCommits.Set(fmt.Sprint(serializable)))
		api := &API{
			Options: &Options{Options: &agplcoderd.Options{
				Logger:           testutil.Logger(t),
				Database:         db,
				Clock:            clock,
				DeploymentValues: dv,
			}},
			quotaLocks:   newQuotaLocks(),
			quotaSlots:   newQuotaCommitSlots(5),
			quotaMetrics: metrics,
		}
		first, second := api.newQuotaCommitter(), api.newQuotaCommitter()
		for _, c := range []*committer{first, second} {
			require.Same(t, api.quotaLocks, c.Locks)
			require.Same(t, api.quotaSlots, c.Slots)
			require.Same(t, metrics, c.Metrics)
			require.Equal(t, db, c.Database)
			require.Equal(t, quartz.Clock(clock), c.Clock)
			require.Equal(t, serializable, c.Serializable)
		}
	}
}
