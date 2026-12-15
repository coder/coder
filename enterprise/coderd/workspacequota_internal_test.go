package coderd

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	agplcoderd "github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestCommitQuotaRetry(t *testing.T) {
	t.Parallel()

	serialErr := &pq.Error{Code: pq.ErrorCode("40001")}
	identityJitter := func(d time.Duration) time.Duration { return d }

	type result struct {
		resp *proto.CommitQuotaResponse
		err  error
	}

	setup := func(t *testing.T, faults *quotaFaults) (*committer, *quartz.Mock, *proto.CommitQuotaRequest) {
		t.Helper()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		user := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		ws := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
		}).Do()
		clock := quartz.NewMock(t)
		c := &committer{
			Log:      testutil.Logger(t),
			Database: &quotaFaultStore{Store: db, faults: faults},
			Clock:    clock,
			jitter:   identityJitter,
		}
		return c, clock, &proto.CommitQuotaRequest{JobId: ws.Build.JobID.String(), DailyCost: 10}
	}

	commit := func(ctx context.Context, c *committer, req *proto.CommitQuotaRequest) <-chan result {
		ch := make(chan result, 1)
		go func() {
			resp, err := c.CommitQuota(ctx, req)
			ch <- result{resp: resp, err: err}
		}()
		return ch
	}

	t.Run("RetriesWithBackoff", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// More failures than the default of 3 attempts tolerates.
		const failures = 5
		faults := &quotaFaults{
			allowance: func(int) int64 { return 100 },
			consumedErr: func(attempt int) error {
				if attempt <= failures {
					return serialErr
				}
				return nil
			},
		}
		c, clock, req := setup(t, faults)
		trap := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer trap.Close()

		resCh := commit(ctx, c, req)
		want := []time.Duration{50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond}
		for _, d := range want {
			call := trap.MustWait(ctx)
			require.Equal(t, d, call.Duration)
			call.MustRelease(ctx)
			clock.Advance(d).MustWait(ctx)
		}

		res := testutil.RequireReceive(ctx, t, resCh)
		require.NoError(t, res.err)
		require.True(t, res.resp.Ok)
		require.EqualValues(t, 10, res.resp.CreditsConsumed)
		require.EqualValues(t, 100, res.resp.Budget)
		require.EqualValues(t, failures+1, faults.attempts.Load())
	})

	t.Run("ExhaustsRetries", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		faults := &quotaFaults{
			allowance:   func(int) int64 { return 100 },
			consumedErr: func(int) error { return serialErr },
		}
		c, clock, req := setup(t, faults)
		trap := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer trap.Close()

		want := []time.Duration{
			50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond,
			1600 * time.Millisecond, 2 * time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second,
		}
		require.Len(t, want, commitQuotaMaxRetries)

		resCh := commit(ctx, c, req)
		for i := range want {
			call := trap.MustWait(ctx)
			require.Equal(t, want[i], call.Duration)
			call.MustRelease(ctx)
			clock.Advance(call.Duration).MustWait(ctx)
		}

		res := testutil.RequireReceive(ctx, t, resCh)
		require.True(t, database.IsSerializedError(res.err))
		require.EqualValues(t, commitQuotaMaxRetries+1, faults.attempts.Load())
	})

	t.Run("NonSerializationErrorNotRetried", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		boom := xerrors.New("boom")
		faults := &quotaFaults{
			allowance:   func(int) int64 { return 100 },
			consumedErr: func(int) error { return boom },
		}
		c, _, req := setup(t, faults)

		_, err := c.CommitQuota(ctx, req)
		require.ErrorIs(t, err, boom)
		require.EqualValues(t, 1, faults.attempts.Load())
	})

	t.Run("ContextCanceledDuringBackoff", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		faults := &quotaFaults{
			allowance:   func(int) int64 { return 100 },
			consumedErr: func(int) error { return serialErr },
		}
		c, clock, req := setup(t, faults)
		trap := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer trap.Close()

		commitCtx, cancel := context.WithCancel(ctx)
		resCh := commit(commitCtx, c, req)
		call := trap.MustWait(ctx)
		cancel()
		call.MustRelease(ctx)

		res := testutil.RequireReceive(ctx, t, resCh)
		require.ErrorIs(t, res.err, context.Canceled)
		require.EqualValues(t, 1, faults.attempts.Load())
	})

	t.Run("RolledBackAttemptDoesNotLeak", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// The first attempt permits the build and then fails as if at
		// commit. The retry sees no budget and must reject.
		faults := &quotaFaults{
			allowance: func(attempt int) int64 {
				if attempt == 1 {
					return 100
				}
				return 0
			},
			afterBodyErr: func(attempt int) error {
				if attempt == 1 {
					return serialErr
				}
				return nil
			},
		}
		c, clock, req := setup(t, faults)
		trap := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer trap.Close()

		resCh := commit(ctx, c, req)
		call := trap.MustWait(ctx)
		call.MustRelease(ctx)
		clock.Advance(call.Duration).MustWait(ctx)

		res := testutil.RequireReceive(ctx, t, resCh)
		require.NoError(t, res.err)
		require.False(t, res.resp.Ok)
		require.EqualValues(t, 0, res.resp.CreditsConsumed)
		require.EqualValues(t, 0, res.resp.Budget)
		require.EqualValues(t, 2, faults.attempts.Load())
	})
}

// quotaFaults injects failures into CommitQuota transactions. Each callback
// receives the 1-indexed transaction attempt.
type quotaFaults struct {
	attempts atomic.Int64
	// consumedErr, if it returns non-nil, fails GetQuotaConsumedForUser.
	consumedErr func(attempt int) error
	// allowance replaces GetQuotaAllowanceForUser.
	allowance func(attempt int) int64
	// afterBodyErr, if it returns non-nil, fails the transaction after the
	// body succeeds, simulating a failure at commit.
	afterBodyErr func(attempt int) error
}

type quotaFaultStore struct {
	database.Store
	faults  *quotaFaults
	attempt int
}

func (s *quotaFaultStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		attempt := int(s.faults.attempts.Add(1))
		if err := fn(&quotaFaultStore{Store: tx, faults: s.faults, attempt: attempt}); err != nil {
			return err
		}
		if s.faults.afterBodyErr != nil {
			return s.faults.afterBodyErr(attempt)
		}
		return nil
	}, opts)
}

func (s *quotaFaultStore) GetQuotaConsumedForUser(ctx context.Context, arg database.GetQuotaConsumedForUserParams) (int64, error) {
	if s.faults.consumedErr != nil {
		if err := s.faults.consumedErr(s.attempt); err != nil {
			return 0, err
		}
	}
	return s.Store.GetQuotaConsumedForUser(ctx, arg)
}

func (s *quotaFaultStore) GetQuotaAllowanceForUser(ctx context.Context, arg database.GetQuotaAllowanceForUserParams) (int64, error) {
	if s.faults.allowance != nil {
		return s.faults.allowance(s.attempt), nil
	}
	return s.Store.GetQuotaAllowanceForUser(ctx, arg)
}

// TestCommitQuotaLock covers quota commit serialization per owner and
// organization. Committers with separate quotaLocks stand in for replicas.
func TestCommitQuotaLock(t *testing.T) {
	t.Parallel()

	t.Run("CrossReplica", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		lockWait := clock.Trap().NewTimer("CommitQuota", "lock_wait")
		defer lockWait.Close()

		hooksB := &quotaHooks{}
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB)
		reqA, reqB := env.build(t, 10), env.build(t, 10)
		finishA := env.holdLock(ctx, t, clock, newQuotaLocks(), reqA)

		// B misses the lock, rolls back and waits to poll again.
		resB := commitQuotaAsync(ctx, replicaB, reqB)
		call := lockWait.MustWait(ctx)
		require.Equal(t, commitQuotaLockPollBase, call.Duration)
		require.EqualValues(t, 1, hooksB.misses.Load())

		require.EqualValues(t, 10, finishA().resp.CreditsConsumed)
		call.MustRelease(ctx)
		clock.Advance(call.Duration).MustWait(ctx)
		b := testutil.RequireReceive(ctx, t, resB)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		// B read after A committed.
		require.EqualValues(t, 20, b.resp.CreditsConsumed)

		require.EqualValues(t, 2, hooksB.executions.Load())
		require.Equal(t, []string{commitQuotaLockMissTxID, commitQuotaTxID}, hookLog(hooksB, &hooksB.ids))
		// The idle timeout is set only once the lock is held, before any read.
		require.Equal(t, []string{
			quotaStmtLockMiss,
			quotaStmtLock, quotaStmtIdleTimeout, quotaStmtConsumed,
		}, hookLog(hooksB, &hooksB.stmts))

		// B waited one poll interval for the lock.
		count, sum := lockWaitSamples(t, replicaB.Metrics)
		require.EqualValues(t, 1, count)
		require.Equal(t, commitQuotaLockPollBase.Seconds(), sum)
		require.Zero(t, promtest.ToFloat64(replicaB.Metrics.lockTimeouts))
	})

	t.Run("SameReplica", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		locks := newQuotaLocks()
		waiting := make(chan quotaLockKey, 1)
		locks.onWait = func(key quotaLockKey) { waiting <- key }

		// Committers sharing one quotaLocks, as after the API rebuilds its
		// committer.
		hooksB := &quotaHooks{}
		committerB := env.committer(t, clock, locks, hooksB)
		reqA, reqB := env.build(t, 10), env.build(t, 10)
		finishA := env.holdLock(ctx, t, clock, locks, reqA)

		resB := commitQuotaAsync(ctx, committerB, reqB)
		key := testutil.RequireReceive(ctx, t, waiting)
		require.Equal(t, quotaLockKey{ownerID: env.ownerID, organizationID: env.orgID}, key)
		// B waits in process without starting a transaction.
		require.EqualValues(t, 0, hooksB.executions.Load())

		finishA()
		b := testutil.RequireReceive(ctx, t, resB)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		require.EqualValues(t, 20, b.resp.CreditsConsumed)
		require.EqualValues(t, 1, hooksB.executions.Load())
		require.EqualValues(t, 0, hooksB.misses.Load())
		require.Zero(t, locks.len())
	})

	// A lock wait that is canceled or times out fails closed, on either path.
	for _, tc := range []struct {
		name        string
		sameReplica bool
		timeout     bool
	}{
		{name: "ContextCanceledWaitingInProcess", sameReplica: true},
		{name: "ContextCanceledPolling"},
		{name: "WaitTimeout", sameReplica: true, timeout: true},
		{name: "WaitTimeoutPolling", timeout: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			env := newQuotaLockEnv(t, 100)
			clock := quartz.NewMock(t)
			lockWait := clock.Trap().NewTimer("CommitQuota", "lock_wait")
			defer lockWait.Close()

			locksA, locksB := newQuotaLocks(), newQuotaLocks()
			if tc.sameReplica {
				locksB = locksA
			}
			waiting := make(chan quotaLockKey, 1)
			locksB.onWait = func(key quotaLockKey) { waiting <- key }
			hooksB := &quotaHooks{}
			committerB := env.committer(t, clock, locksB, hooksB)
			reqA, reqB := env.build(t, 10), env.build(t, 10)
			finishA := env.holdLock(ctx, t, clock, locksA, reqA)

			ctxB, cancelB := context.WithCancel(ctx)
			defer cancelB()
			resB := commitQuotaAsync(ctxB, committerB, reqB)
			var call *quartz.Call
			if tc.sameReplica {
				testutil.RequireReceive(ctx, t, waiting)
			} else {
				call = lockWait.MustWait(ctx)
			}
			if tc.timeout {
				// A's timeout fires too, but A holds the lock and must commit.
				clock.Advance(commitQuotaLockWaitTimeout).MustWait(ctx)
			} else {
				cancelB()
			}
			if call != nil {
				call.MustRelease(ctx)
			}

			b := testutil.RequireReceive(ctx, t, resB)
			require.Nil(t, b.resp)
			wantTimeouts := 0
			if tc.timeout {
				require.ErrorIs(t, b.err, errCommitQuotaLockTimeout)
				wantTimeouts = 1
			} else {
				require.ErrorIs(t, b.err, context.Canceled)
				require.ErrorContains(t, b.err, "wait for workspace quota lock")
			}
			require.EqualValues(t, wantTimeouts, promtest.ToFloat64(committerB.Metrics.lockTimeouts))
			count, _ := lockWaitSamples(t, committerB.Metrics)
			require.Zero(t, count)
			if tc.sameReplica {
				require.EqualValues(t, 0, hooksB.executions.Load())
				// B dropped its reference; A still holds its key.
				require.Equal(t, 1, locksB.len())
			} else {
				require.EqualValues(t, 1, hooksB.executions.Load())
			}

			require.EqualValues(t, 10, finishA().resp.CreditsConsumed)
			require.Zero(t, locksB.len())
			require.EqualValues(t, 10, env.consumed(ctx, t))
		})
	}

	// RetryThenLockMiss: a serialization retry that misses the lock gets its
	// own tx identifier, so commit_quota_lock_miss never carries retries.
	t.Run("RetryThenLockMiss", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		backoff := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer backoff.Close()
		lockWait := clock.Trap().NewTimer("CommitQuota", "lock_wait")
		defer lockWait.Close()

		hooksB := &quotaHooks{consumedErr: func(execution int) error {
			if execution == 1 {
				return &pq.Error{Code: pq.ErrorCode("40001")}
			}
			return nil
		}}
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB)
		reqA, reqB := env.build(t, 10), env.build(t, 10)

		// B fails to serialize and backs off, releasing the lock, which A takes.
		resB := commitQuotaAsync(ctx, replicaB, reqB)
		retry := backoff.MustWait(ctx)
		finishA := env.holdLock(ctx, t, clock, newQuotaLocks(), reqA)
		retry.MustRelease(ctx)
		clock.Advance(retry.Duration).MustWait(ctx)

		// B's retry misses the lock, ending the transaction.
		poll := lockWait.MustWait(ctx)
		finishA()
		poll.MustRelease(ctx)
		clock.Advance(poll.Duration).MustWait(ctx)

		b := testutil.RequireReceive(ctx, t, resB)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		require.EqualValues(t, 20, b.resp.CreditsConsumed)
		require.EqualValues(t, 3, hooksB.executions.Load())
		require.EqualValues(t, 1, hooksB.misses.Load())
		require.Equal(t, []string{commitQuotaRetryLockMissTxID, commitQuotaTxID}, hookLog(hooksB, &hooksB.ids))

		// The wait is observed once, when B first held the lock without waiting.
		count, sum := lockWaitSamples(t, replicaB.Metrics)
		require.EqualValues(t, 1, count)
		require.Zero(t, sum)
	})

	// StaleSnapshot: a holder commits after B's snapshot but before B's lock
	// check. Serializable isolation must abort B, and its retry must see A.
	t.Run("StaleSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		backoff := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer backoff.Close()

		snapshotB, resumeB := make(chan struct{}), make(chan struct{})
		hooksB := &quotaHooks{beforeTryLock: func(execution int, tx database.Store) {
			if execution != 1 {
				return
			}
			// Any read takes the transaction's snapshot.
			_, err := tx.GetUserByID(ctx, env.ownerID)
			assert.NoError(t, err)
			snapshotB <- struct{}{}
			<-resumeB
		}}
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB)
		reqA, reqB := env.build(t, 10), env.build(t, 10)

		finishA := env.holdLock(ctx, t, clock, newQuotaLocks(), reqA)
		resB := commitQuotaAsync(ctx, replicaB, reqB)
		testutil.RequireReceive(ctx, t, snapshotB)
		finishA()

		// The lock is free now, but B's snapshot predates A's commit.
		close(resumeB)
		call := backoff.MustWait(ctx)
		call.MustRelease(ctx)
		clock.Advance(call.Duration).MustWait(ctx)

		b := testutil.RequireReceive(ctx, t, resB)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		require.EqualValues(t, 20, b.resp.CreditsConsumed)
		require.EqualValues(t, []int64{0, 10}, hookLog(hooksB, &hooksB.consumed))
		require.EqualValues(t, 0, hooksB.misses.Load())
		require.EqualValues(t, 2, hooksB.executions.Load())
	})

	// MixedVersions: a committer that skips the advisory lock, like an older
	// replica, races a new one. Serializable isolation must still enforce the
	// budget.
	t.Run("MixedVersions", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		// The budget admits one of the two builds.
		env := newQuotaLockEnv(t, 10)
		clock := quartz.NewMock(t)
		backoff := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer backoff.Close()

		pausedOld, resumeOld := make(chan int64), make(chan struct{})
		oldReplica := env.committer(t, clock, newQuotaLocks(), &quotaHooks{
			skipLock: true,
			afterConsumed: func(execution int, consumed int64) {
				if execution != 1 {
					return
				}
				pausedOld <- consumed
				<-resumeOld
			},
		})
		newReplica := env.committer(t, clock, newQuotaLocks(), &quotaHooks{})
		oldReq, newReq := env.build(t, 10), env.build(t, 10)

		resOld := commitQuotaAsync(ctx, oldReplica, oldReq)
		require.EqualValues(t, 0, testutil.RequireReceive(ctx, t, pausedOld))

		// The old commit holds no advisory lock, so the new one is admitted.
		n := testutil.RequireReceive(ctx, t, commitQuotaAsync(ctx, newReplica, newReq))
		require.NoError(t, n.err)
		require.True(t, n.resp.Ok)

		// The old commit's read is stale: it must fail to serialize and, on
		// retry, see the budget used up.
		close(resumeOld)
		call := backoff.MustWait(ctx)
		call.MustRelease(ctx)
		clock.Advance(call.Duration).MustWait(ctx)
		o := testutil.RequireReceive(ctx, t, resOld)
		require.NoError(t, o.err)
		require.False(t, o.resp.Ok)
		require.EqualValues(t, 10, env.consumed(ctx, t))
	})
}

func TestQuotaLockID(t *testing.T) {
	t.Parallel()

	// Replicas on different versions must agree on this value. Do not change it.
	ownerID := uuid.MustParse("3b9f2c1e-7d4a-4c8e-9b6f-2a1d5e8c7f30")
	orgID := uuid.MustParse("8e4d6a2b-1c3f-4a5e-b7d9-0f2e4c6a8b1d")
	require.Equal(t, int64(-2121122461658102880), quotaLockID(ownerID, orgID))
	require.NotEqual(t, quotaLockID(ownerID, orgID), quotaLockID(orgID, ownerID))
}

// TestQuotaLocks covers what TestCommitQuotaLock does not: independent keys
// and a repeated unlock.
func TestQuotaLocks(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	locks := newQuotaLocks()
	waiting := make(chan quotaLockKey, 1)
	locks.onWait = func(key quotaLockKey) { waiting <- key }
	keyA := quotaLockKey{ownerID: uuid.New(), organizationID: uuid.New()}
	keyB := quotaLockKey{ownerID: uuid.New(), organizationID: keyA.organizationID}

	unlockA, err := locks.lock(ctx, keyA)
	require.NoError(t, err)
	unlockB, err := locks.lock(ctx, keyB)
	require.NoError(t, err)
	require.Equal(t, 2, locks.len())
	unlockB()

	// A second unlock must not release the next holder's key.
	locked := make(chan func())
	go func() {
		unlock, err := locks.lock(ctx, keyA)
		assert.NoError(t, err)
		locked <- unlock
	}()
	testutil.RequireReceive(ctx, t, waiting)
	unlockA()
	unlockA()
	unlock := testutil.RequireReceive(ctx, t, locked)
	require.Equal(t, 1, locks.len())
	unlock()
	require.Zero(t, locks.len())
}

// TestNewQuotaCommitter checks that every committer the API builds shares its
// quota locks and metrics.
func TestNewQuotaCommitter(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	clock := quartz.NewMock(t)
	metrics := newTestQuotaMetrics(t)
	api := &API{
		Options: &Options{Options: &agplcoderd.Options{
			Logger:   testutil.Logger(t),
			Database: db,
			Clock:    clock,
		}},
		quotaLocks:   newQuotaLocks(),
		quotaMetrics: metrics,
	}

	for _, c := range []*committer{api.newQuotaCommitter(), api.newQuotaCommitter()} {
		require.Same(t, api.quotaLocks, c.Locks)
		require.Same(t, metrics, c.Metrics)
		require.Equal(t, db, c.Database)
		require.Equal(t, quartz.Clock(clock), c.Clock)
	}
}

func TestQuotaLockIdleTimeout(t *testing.T) {
	t.Parallel()

	t.Run("OnlyTightens", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		_, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		// One connection, so the store's queries run in the test's transaction.
		sqlDB.SetMaxOpenConns(1)
		store := database.New(sqlDB)

		const requested = int64(15000)
		idleTimeoutMs := func() int64 {
			t.Helper()
			var ms int64
			err := sqlDB.QueryRowContext(ctx,
				"SELECT setting::bigint FROM pg_settings WHERE name = 'idle_in_transaction_session_timeout'").Scan(&ms)
			require.NoError(t, err)
			return ms
		}
		baseline := idleTimeoutMs()

		for _, tc := range []struct {
			current string
			want    int64
		}{
			{current: "0", want: requested},
			{current: "5s", want: 5000},
			{current: "1min", want: requested},
		} {
			_, err := sqlDB.ExecContext(ctx, "BEGIN")
			require.NoError(t, err)
			_, err = sqlDB.ExecContext(ctx, "SET LOCAL idle_in_transaction_session_timeout = '"+tc.current+"'")
			require.NoError(t, err)
			require.NoError(t, store.SetTransactionIdleTimeout(ctx, requested))
			assert.Equal(t, tc.want, idleTimeoutMs(), "current setting %s", tc.current)
			_, err = sqlDB.ExecContext(ctx, "COMMIT")
			require.NoError(t, err)
			require.Equal(t, baseline, idleTimeoutMs(), "setting must revert after the transaction")
		}
	})

	// FrozenHolderReleasesLock: the database must end a stalled holder's
	// session so another commit can take the lock.
	t.Run("FrozenHolderReleasesLock", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)
		lockID := quotaLockID(uuid.New(), uuid.New())

		held, checked, resume := make(chan struct{}), make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(resume) })
		defer release()
		holderErr := make(chan error, 1)
		go func() {
			holderErr <- db.InTx(func(tx database.Store) error {
				locked, err := tx.TryAcquireLock(ctx, lockID)
				if err != nil {
					return err
				}
				if !locked {
					return xerrors.New("holder did not get the lock")
				}
				// Start the idle timer only after the test has seen the
				// lock held, so a slow runner cannot end the session first.
				held <- struct{}{}
				select {
				case <-checked:
				case <-resume:
					return nil
				}
				if err := tx.SetTransactionIdleTimeout(ctx, 500); err != nil {
					return err
				}
				held <- struct{}{}
				<-resume // Stall with the transaction open and idle.
				return nil
			}, &database.TxOptions{Isolation: sql.LevelSerializable})
		}()
		testutil.RequireReceive(ctx, t, held)

		tryLock := func(ctx context.Context) bool {
			var locked bool
			err := db.InTx(func(tx database.Store) error {
				var err error
				locked, err = tx.TryAcquireLock(ctx, lockID)
				return err
			}, nil)
			return assert.NoError(t, err) && locked
		}
		require.False(t, tryLock(ctx), "holder must hold the lock")
		close(checked)
		// The holder has lowered its timeout and is idling.
		testutil.RequireReceive(ctx, t, held)
		testutil.Eventually(ctx, t, tryLock, testutil.IntervalMedium)

		// The holder's session was ended, so its commit fails.
		release()
		require.Error(t, testutil.RequireReceive(ctx, t, holderErr))
	})
}

type quotaCommitResult struct {
	resp *proto.CommitQuotaResponse
	err  error
}

func commitQuotaAsync(ctx context.Context, c *committer, req *proto.CommitQuotaRequest) <-chan quotaCommitResult {
	ch := make(chan quotaCommitResult, 1)
	go func() {
		resp, err := c.CommitQuota(ctx, req)
		ch <- quotaCommitResult{resp: resp, err: err}
	}()
	return ch
}

// quotaLockEnv is one owner in one organization with a quota allowance.
type quotaLockEnv struct {
	db      database.Store
	ownerID uuid.UUID
	orgID   uuid.UUID
}

func newQuotaLockEnv(t *testing.T, allowance int) quotaLockEnv {
	t.Helper()
	db, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbfake.Organization(t, db).EveryoneAllowance(allowance).Members(user).Do()
	return quotaLockEnv{db: db, ownerID: user.ID, orgID: org.Org.ID}
}

func (e quotaLockEnv) consumed(ctx context.Context, t *testing.T) int64 {
	t.Helper()
	consumed, err := e.db.GetQuotaConsumedForUser(ctx, database.GetQuotaConsumedForUserParams{
		OwnerID:        e.ownerID,
		OrganizationID: e.orgID,
	})
	require.NoError(t, err)
	return consumed
}

// build creates a workspace build and returns the request that commits it.
func (e quotaLockEnv) build(t *testing.T, cost int32) *proto.CommitQuotaRequest {
	t.Helper()
	ws := dbfake.WorkspaceBuild(t, e.db, database.WorkspaceTable{
		OrganizationID: e.orgID,
		OwnerID:        e.ownerID,
	}).Do()
	return &proto.CommitQuotaRequest{JobId: ws.Build.JobID.String(), DailyCost: cost}
}

// committer returns a committer with its own metrics and identity jitter.
func (e quotaLockEnv) committer(t *testing.T, clock quartz.Clock, locks *quotaLocks, hooks *quotaHooks) *committer {
	return &committer{
		Log:      testutil.Logger(t),
		Database: &quotaHookStore{Store: e.db, hooks: hooks},
		Clock:    clock,
		Locks:    locks,
		Metrics:  newTestQuotaMetrics(t),
		jitter:   func(d time.Duration) time.Duration { return d },
	}
}

// holdLock starts committing req and returns once the commit holds the quota
// lock, paused after reading consumed. finish resumes it and requires that it
// succeeded in one execution.
func (e quotaLockEnv) holdLock(ctx context.Context, t *testing.T, clock quartz.Clock, locks *quotaLocks, req *proto.CommitQuotaRequest) (finish func() quotaCommitResult) {
	t.Helper()
	paused, resume := make(chan struct{}), make(chan struct{})
	hooks := &quotaHooks{afterConsumed: func(int, int64) {
		paused <- struct{}{}
		<-resume
	}}
	c := e.committer(t, clock, locks, hooks)
	res := commitQuotaAsync(ctx, c, req)
	testutil.RequireReceive(ctx, t, paused)
	return func() quotaCommitResult {
		t.Helper()
		close(resume)
		r := testutil.RequireReceive(ctx, t, res)
		require.NoError(t, r.err)
		require.True(t, r.resp.Ok)
		// The holder never hits a serialization failure.
		require.EqualValues(t, 1, hooks.executions.Load())
		require.Equal(t, []string{commitQuotaTxID}, hookLog(hooks, &hooks.ids))
		return r
	}
}

func newTestQuotaMetrics(t *testing.T) *quotaCommitMetrics {
	t.Helper()
	m, err := newQuotaCommitMetrics(prometheus.NewRegistry())
	require.NoError(t, err)
	return m
}

// lockWaitSamples returns the count and sum of the lock wait observations.
func lockWaitSamples(t *testing.T, m *quotaCommitMetrics) (uint64, float64) {
	t.Helper()
	var metric dto.Metric
	require.NoError(t, m.lockWait.Write(&metric))
	return metric.GetHistogram().GetSampleCount(), metric.GetHistogram().GetSampleSum()
}

// quotaHooks observes and pauses a committer's transactions. Callbacks
// receive the 1-indexed execution of the transaction body.
type quotaHooks struct {
	executions atomic.Int64
	misses     atomic.Int64

	// skipLock makes TryAcquireLock succeed without locking, like an older
	// committer.
	skipLock      bool
	beforeTryLock func(execution int, tx database.Store)
	afterConsumed func(execution int, consumed int64)
	// consumedErr, if it returns non-nil, fails GetQuotaConsumedForUser.
	consumedErr func(execution int) error

	mu       sync.Mutex
	ids      []string
	consumed []int64
	stmts    []string
}

// Statements recorded by quotaHooks, in the order a committer issues them.
const (
	quotaStmtLock        = "lock"
	quotaStmtLockMiss    = "lock_miss"
	quotaStmtIdleTimeout = "idle_timeout"
	quotaStmtConsumed    = "consumed"
)

func hookAppend[T any](h *quotaHooks, log *[]T, v T) {
	h.mu.Lock()
	defer h.mu.Unlock()
	*log = append(*log, v)
}

func hookLog[T any](h *quotaHooks, log *[]T) []T {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(*log)
}

type quotaHookStore struct {
	database.Store
	hooks     *quotaHooks
	execution int
}

func (s *quotaHookStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	err := s.Store.InTx(func(tx database.Store) error {
		execution := int(s.hooks.executions.Add(1))
		return fn(&quotaHookStore{Store: tx, hooks: s.hooks, execution: execution})
	}, opts)
	hookAppend(s.hooks, &s.hooks.ids, opts.TxIdentifier)
	return err
}

func (s *quotaHookStore) TryAcquireLock(ctx context.Context, id int64) (bool, error) {
	if s.hooks.beforeTryLock != nil {
		s.hooks.beforeTryLock(s.execution, s.Store)
	}
	if s.hooks.skipLock {
		return true, nil
	}
	locked, err := s.Store.TryAcquireLock(ctx, id)
	if err == nil {
		if locked {
			hookAppend(s.hooks, &s.hooks.stmts, quotaStmtLock)
		} else {
			s.hooks.misses.Add(1)
			hookAppend(s.hooks, &s.hooks.stmts, quotaStmtLockMiss)
		}
	}
	return locked, err
}

func (s *quotaHookStore) SetTransactionIdleTimeout(ctx context.Context, idleTimeoutMs int64) error {
	hookAppend(s.hooks, &s.hooks.stmts, quotaStmtIdleTimeout)
	return s.Store.SetTransactionIdleTimeout(ctx, idleTimeoutMs)
}

func (s *quotaHookStore) GetQuotaConsumedForUser(ctx context.Context, arg database.GetQuotaConsumedForUserParams) (int64, error) {
	hookAppend(s.hooks, &s.hooks.stmts, quotaStmtConsumed)
	if s.hooks.consumedErr != nil {
		if err := s.hooks.consumedErr(s.execution); err != nil {
			return 0, err
		}
	}
	consumed, err := s.Store.GetQuotaConsumedForUser(ctx, arg)
	if err != nil {
		return 0, err
	}
	hookAppend(s.hooks, &s.hooks.consumed, consumed)
	if s.hooks.afterConsumed != nil {
		s.hooks.afterConsumed(s.execution, consumed)
	}
	return consumed, nil
}
