package coderd

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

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

// TestCommitQuotaLock covers how quota commits for one owner and organization
// are serialized: on one replica by the in-process quotaLocks, and across
// replicas by the advisory lock each attempt tries first. Committers with
// separate quotaLocks stand in for separate replicas.
func TestCommitQuotaLock(t *testing.T) {
	t.Parallel()

	identityJitter := func(d time.Duration) time.Duration { return d }

	t.Run("CrossReplica", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		lockWait := clock.Trap().NewTimer("CommitQuota", "lock_wait")
		defer lockWait.Close()

		// A holds the quota lock while it is paused after reading consumed.
		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		hooksB := &quotaHooks{}
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, identityJitter)
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB, identityJitter)

		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, replicaA, reqA)
		require.EqualValues(t, 0, testutil.RequireReceive(ctx, t, pausedA))

		// B misses the lock, rolls back and waits to poll again.
		resB := commitQuotaAsync(ctx, replicaB, reqB)
		call := lockWait.MustWait(ctx)
		require.Equal(t, commitQuotaLockPollBase, call.Duration)
		require.EqualValues(t, 1, hooksB.misses.Load())

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
		require.EqualValues(t, 10, a.resp.CreditsConsumed)

		call.MustRelease(ctx)
		clock.Advance(call.Duration).MustWait(ctx)
		b := testutil.RequireReceive(ctx, t, resB)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		// B's read happened after A committed, so it counts A's cost.
		require.EqualValues(t, 20, b.resp.CreditsConsumed)

		// Neither commit hit a serialization failure.
		require.EqualValues(t, 1, hooksA.executions.Load())
		require.EqualValues(t, 2, hooksB.executions.Load())
		require.Equal(t, []string{commitQuotaTxID}, hooksA.txIDs())
		require.Equal(t, []string{commitQuotaLockMissTxID, commitQuotaTxID}, hooksB.txIDs())
	})

	t.Run("SameReplica", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)

		locks := newQuotaLocks()
		waiting := make(chan quotaLockKey, 1)
		locks.onWait = func(key quotaLockKey) { waiting <- key }

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		hooksB := &quotaHooks{}
		// Two committers sharing one quotaLocks, as after the API rebuilds
		// its committer.
		committerA := env.committer(t, clock, locks, hooksA, identityJitter)
		committerB := env.committer(t, clock, locks, hooksB, identityJitter)

		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, committerA, reqA)
		testutil.RequireReceive(ctx, t, pausedA)

		resB := commitQuotaAsync(ctx, committerB, reqB)
		key := testutil.RequireReceive(ctx, t, waiting)
		require.Equal(t, quotaLockKey{ownerID: env.ownerID, organizationID: env.orgID}, key)
		// B waits in process and has not started a transaction.
		require.EqualValues(t, 0, hooksB.executions.Load())

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
		b := testutil.RequireReceive(ctx, t, resB)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		require.EqualValues(t, 20, b.resp.CreditsConsumed)

		require.EqualValues(t, 1, hooksB.executions.Load())
		require.EqualValues(t, 0, hooksB.misses.Load())
		require.Zero(t, locks.len())
	})

	t.Run("ContextCanceledWaitingInProcess", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)

		locks := newQuotaLocks()
		waiting := make(chan quotaLockKey, 1)
		locks.onWait = func(key quotaLockKey) { waiting <- key }

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		hooksB := &quotaHooks{}
		committerA := env.committer(t, clock, locks, hooksA, identityJitter)
		committerB := env.committer(t, clock, locks, hooksB, identityJitter)

		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, committerA, reqA)
		testutil.RequireReceive(ctx, t, pausedA)

		ctxB, cancelB := context.WithCancel(ctx)
		resB := commitQuotaAsync(ctxB, committerB, reqB)
		testutil.RequireReceive(ctx, t, waiting)
		cancelB()
		b := testutil.RequireReceive(ctx, t, resB)
		require.ErrorIs(t, b.err, context.Canceled)
		require.ErrorContains(t, b.err, "wait for workspace quota lock")
		require.EqualValues(t, 0, hooksB.executions.Load())
		// A still holds its key.
		require.Equal(t, 1, locks.len())

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
		require.Zero(t, locks.len())
	})

	t.Run("ContextCanceledPolling", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		lockWait := clock.Trap().NewTimer("CommitQuota", "lock_wait")
		defer lockWait.Close()

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		hooksB := &quotaHooks{}
		locksB := newQuotaLocks()
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, identityJitter)
		replicaB := env.committer(t, clock, locksB, hooksB, identityJitter)

		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, replicaA, reqA)
		testutil.RequireReceive(ctx, t, pausedA)

		ctxB, cancelB := context.WithCancel(ctx)
		resB := commitQuotaAsync(ctxB, replicaB, reqB)
		call := lockWait.MustWait(ctx)
		cancelB()
		call.MustRelease(ctx)
		b := testutil.RequireReceive(ctx, t, resB)
		require.ErrorIs(t, b.err, context.Canceled)
		require.ErrorContains(t, b.err, "wait for workspace quota lock")
		require.EqualValues(t, 1, hooksB.executions.Load())
		require.Zero(t, locksB.len())

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
	})

	t.Run("WaitTimeout", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		timeouts := clock.Trap().AfterFunc("CommitQuota", "lock_wait_timeout")
		defer timeouts.Close()

		locks := newQuotaLocks()
		waiting := make(chan quotaLockKey, 1)
		locks.onWait = func(key quotaLockKey) { waiting <- key }

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		committerA := env.committer(t, clock, locks, hooksA, identityJitter)
		committerB := env.committer(t, clock, locks, &quotaHooks{}, identityJitter)

		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, committerA, reqA)
		timeouts.MustWait(ctx).MustRelease(ctx)
		testutil.RequireReceive(ctx, t, pausedA)

		resB := commitQuotaAsync(ctx, committerB, reqB)
		timeouts.MustWait(ctx).MustRelease(ctx)
		testutil.RequireReceive(ctx, t, waiting)

		// Both timeouts fire. B gives up; A already holds the lock, so its
		// timeout must not abort its transaction.
		clock.Advance(commitQuotaLockWaitTimeout).MustWait(ctx)
		b := testutil.RequireReceive(ctx, t, resB)
		require.ErrorIs(t, b.err, errCommitQuotaLockTimeout)

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
		require.EqualValues(t, 10, a.resp.CreditsConsumed)
		require.Zero(t, locks.len())
	})

	// StaleSnapshot covers a holder that commits after an attempt's snapshot
	// is taken but before its lock check. The lock is then free, but the
	// attempt reads data from before the holder's commit. Serializable
	// isolation must abort it, and the retry must see the holder's cost.
	t.Run("StaleSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		backoff := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer backoff.Close()

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		buildA, buildB := env.build(t, 10), env.build(t, 10)
		snapshotB, resumeB := make(chan struct{}), make(chan struct{})
		hooksB := &quotaHooks{beforeTryLock: func(execution int, tx database.Store) {
			if execution != 1 {
				return
			}
			// Any read takes the transaction's snapshot.
			_, err := tx.GetWorkspaceByID(ctx, buildB.workspaceID)
			assert.NoError(t, err)
			snapshotB <- struct{}{}
			<-resumeB
		}}
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, identityJitter)
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB, identityJitter)

		resA := commitQuotaAsync(ctx, replicaA, buildA.req)
		testutil.RequireReceive(ctx, t, pausedA)
		resB := commitQuotaAsync(ctx, replicaB, buildB.req)
		testutil.RequireReceive(ctx, t, snapshotB)

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)

		// The lock is free now, but B's snapshot predates A's commit.
		close(resumeB)
		call := backoff.MustWait(ctx)
		call.MustRelease(ctx)
		clock.Advance(call.Duration).MustWait(ctx)

		b := testutil.RequireReceive(ctx, t, resB)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		require.EqualValues(t, 20, b.resp.CreditsConsumed)
		require.EqualValues(t, []int64{0, 10}, hooksB.consumedReads())
		require.EqualValues(t, 0, hooksB.misses.Load())
		require.EqualValues(t, 2, hooksB.executions.Load())
	})

	// MixedVersions races a committer that does not take the advisory lock,
	// as on a replica running an older version, against a new one. Only
	// serializable isolation separates them, and it must still prevent
	// admitting more than the budget.
	t.Run("MixedVersions", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		// The budget admits one of the two builds.
		env := newQuotaLockEnv(t, 10)
		clock := quartz.NewMock(t)
		backoff := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer backoff.Close()

		pausedOld, resumeOld := make(chan int64), make(chan struct{})
		hooksOld := &quotaHooks{
			skipLock: true,
			afterConsumed: func(execution int, consumed int64) {
				if execution != 1 {
					return
				}
				pausedOld <- consumed
				<-resumeOld
			},
		}
		hooksNew := &quotaHooks{}
		oldReplica := env.committer(t, clock, newQuotaLocks(), hooksOld, identityJitter)
		newReplica := env.committer(t, clock, newQuotaLocks(), hooksNew, identityJitter)

		// Both builds exist before either commits, as in a burst.
		oldReq, newReq := env.build(t, 10).req, env.build(t, 10).req

		resOld := commitQuotaAsync(ctx, oldReplica, oldReq)
		require.EqualValues(t, 0, testutil.RequireReceive(ctx, t, pausedOld))

		// The old commit does not hold the advisory lock, so the new one
		// proceeds and is admitted.
		n := testutil.RequireReceive(ctx, t, commitQuotaAsync(ctx, newReplica, newReq))
		require.NoError(t, n.err)
		require.True(t, n.resp.Ok)

		// The old commit read before the new one committed. It must fail to
		// serialize and, on retry, see that the budget is used up.
		close(resumeOld)
		call := backoff.MustWait(ctx)
		call.MustRelease(ctx)
		clock.Advance(call.Duration).MustWait(ctx)
		o := testutil.RequireReceive(ctx, t, resOld)
		require.NoError(t, o.err)
		require.False(t, o.resp.Ok)

		consumed, err := env.db.GetQuotaConsumedForUser(ctx, database.GetQuotaConsumedForUserParams{
			OwnerID:        env.ownerID,
			OrganizationID: env.orgID,
		})
		require.NoError(t, err)
		require.EqualValues(t, 10, consumed)
	})

	// Burst runs many concurrent commits for one owner through several
	// replicas, as an autostart burst does. None may exhaust its
	// serialization retries.
	t.Run("Burst", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)

		const (
			replicas = 3
			commits  = 30
			cost     = 2
		)
		env := newQuotaLockEnv(t, commits*cost)
		hooks := &quotaHooks{}
		committers := make([]*committer, replicas)
		for i := range committers {
			committers[i] = env.committer(t, quartz.NewReal(), newQuotaLocks(), hooks, nil)
		}
		reqs := make([]*proto.CommitQuotaRequest, commits)
		for i := range reqs {
			reqs[i] = env.build(t, cost).req
		}

		results := make([]<-chan quotaCommitResult, commits)
		for i, req := range reqs {
			results[i] = commitQuotaAsync(ctx, committers[i%replicas], req)
		}
		for _, resCh := range results {
			res := testutil.RequireReceive(ctx, t, resCh)
			require.NoError(t, res.err)
			require.True(t, res.resp.Ok)
		}

		consumed, err := env.db.GetQuotaConsumedForUser(ctx, database.GetQuotaConsumedForUserParams{
			OwnerID:        env.ownerID,
			OrganizationID: env.orgID,
		})
		require.NoError(t, err)
		require.EqualValues(t, commits*cost, consumed)

		// Every execution either committed, missed the lock, or failed to
		// serialize and was retried.
		serialRetries := hooks.executions.Load() - hooks.misses.Load() - commits
		t.Logf("commits=%d executions=%d lock_misses=%d serialization_retries=%d",
			commits, hooks.executions.Load(), hooks.misses.Load(), serialRetries)
		require.GreaterOrEqual(t, serialRetries, int64(0))
	})
}

func TestQuotaLockID(t *testing.T) {
	t.Parallel()

	// Replicas on different versions must take the same lock for the same
	// owner and organization. Do not change this value.
	ownerID := uuid.MustParse("3b9f2c1e-7d4a-4c8e-9b6f-2a1d5e8c7f30")
	orgID := uuid.MustParse("8e4d6a2b-1c3f-4a5e-b7d9-0f2e4c6a8b1d")
	require.Equal(t, int64(-2121122461658102880), quotaLockID(ownerID, orgID))
	require.NotEqual(t, quotaLockID(ownerID, orgID), quotaLockID(orgID, ownerID))
}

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
	// Other keys are independent.
	unlockB, err := locks.lock(ctx, keyB)
	require.NoError(t, err)
	require.Equal(t, 2, locks.len())
	unlockB()
	require.Equal(t, 1, locks.len())

	// A second locker of keyA waits until it is unlocked.
	locked := make(chan func())
	go func() {
		unlock, err := locks.lock(ctx, keyA)
		assert.NoError(t, err)
		locked <- unlock
	}()
	require.Equal(t, keyA, testutil.RequireReceive(ctx, t, waiting))
	unlockA()
	// Unlocking twice is harmless.
	unlockA()
	unlock := testutil.RequireReceive(ctx, t, locked)
	require.Equal(t, 1, locks.len())

	// A canceled waiter gives up and drops its reference.
	cancelCtx, cancel := context.WithCancel(ctx)
	errCh := make(chan error)
	go func() {
		_, err := locks.lock(cancelCtx, keyA)
		errCh <- err
	}()
	testutil.RequireReceive(ctx, t, waiting)
	cancel()
	require.ErrorIs(t, testutil.RequireReceive(ctx, t, errCh), context.Canceled)
	require.Equal(t, 1, locks.len())

	unlock()
	require.Zero(t, locks.len())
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

type quotaLockBuild struct {
	workspaceID uuid.UUID
	req         *proto.CommitQuotaRequest
}

// build creates a workspace with one build and returns the request that
// commits quota for it.
func (e quotaLockEnv) build(t *testing.T, cost int32) quotaLockBuild {
	t.Helper()
	ws := dbfake.WorkspaceBuild(t, e.db, database.WorkspaceTable{
		OrganizationID: e.orgID,
		OwnerID:        e.ownerID,
	}).Do()
	return quotaLockBuild{
		workspaceID: ws.Workspace.ID,
		req:         &proto.CommitQuotaRequest{JobId: ws.Build.JobID.String(), DailyCost: cost},
	}
}

func (e quotaLockEnv) committer(t *testing.T, clock quartz.Clock, locks *quotaLocks, hooks *quotaHooks, jitter func(time.Duration) time.Duration) *committer {
	return &committer{
		Log:      testutil.Logger(t),
		Database: &quotaHookStore{Store: e.db, hooks: hooks},
		Clock:    clock,
		Locks:    locks,
		jitter:   jitter,
	}
}

// quotaHooks observes and pauses the transactions of a committer. Callbacks
// receive the 1-indexed execution of the transaction body.
type quotaHooks struct {
	executions atomic.Int64
	misses     atomic.Int64

	// skipLock makes TryAcquireLock succeed without taking the lock, like a
	// committer from before quota commits took it.
	skipLock bool
	// beforeTryLock runs inside the transaction before TryAcquireLock.
	beforeTryLock func(execution int, tx database.Store)
	// afterConsumed runs after GetQuotaConsumedForUser returns.
	afterConsumed func(execution int, consumed int64)

	mu       sync.Mutex
	ids      []string
	consumed []int64
}

func (h *quotaHooks) txIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.ids)
}

func (h *quotaHooks) consumedReads() []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.consumed)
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
	s.hooks.mu.Lock()
	s.hooks.ids = append(s.hooks.ids, opts.TxIdentifier)
	s.hooks.mu.Unlock()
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
	if err == nil && !locked {
		s.hooks.misses.Add(1)
	}
	return locked, err
}

func (s *quotaHookStore) GetQuotaConsumedForUser(ctx context.Context, arg database.GetQuotaConsumedForUserParams) (int64, error) {
	consumed, err := s.Store.GetQuotaConsumedForUser(ctx, arg)
	if err != nil {
		return 0, err
	}
	s.hooks.mu.Lock()
	s.hooks.consumed = append(s.hooks.consumed, consumed)
	s.hooks.mu.Unlock()
	if s.hooks.afterConsumed != nil {
		s.hooks.afterConsumed(s.execution, consumed)
	}
	return consumed, nil
}
