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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	agplcoderd "github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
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
// receives the 1-indexed transaction attempt. The tests that use it run
// without replica rows, so commits run at serializable isolation.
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

func (s *quotaFaultStore) GetQuotaConsumedForUserForShare(ctx context.Context, arg database.GetQuotaConsumedForUserForShareParams) (int64, error) {
	if s.faults.consumedErr != nil {
		if err := s.faults.consumedErr(s.attempt); err != nil {
			return 0, err
		}
	}
	return s.Store.GetQuotaConsumedForUserForShare(ctx, arg)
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
	// attempt reads data from before the holder's commit. It must fail to
	// serialize, and the retry must see the holder's cost.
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
		// The FOR SHARE lock on A's updated build fails the first read, so
		// only the retry returns, and it counts A's cost.
		require.EqualValues(t, []int64{10}, hooksB.consumedReads())
		require.EqualValues(t, 0, hooksB.misses.Load())
		require.EqualValues(t, 2, hooksB.executions.Load())
	})

	// RetryThenLockMiss covers a commit that fails to serialize and then
	// finds the lock taken by another replica on its retry. The miss gets its
	// own transaction identifier, so commit_quota_lock_miss never carries
	// serialization retries and a failed commit_quota is a failed commit.
	t.Run("RetryThenLockMiss", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		clock := quartz.NewMock(t)
		backoff := clock.Trap().NewTimer("CommitQuota", "backoff")
		defer backoff.Close()
		lockWait := clock.Trap().NewTimer("CommitQuota", "lock_wait")
		defer lockWait.Close()

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		hooksB := &quotaHooks{consumedErr: func(execution int) error {
			if execution == 1 {
				return &pq.Error{Code: pq.ErrorCode("40001")}
			}
			return nil
		}}
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, identityJitter)
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB, identityJitter)
		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req

		// B fails to serialize and backs off, releasing the lock.
		resB := commitQuotaAsync(ctx, replicaB, reqB)
		retry := backoff.MustWait(ctx)
		// A takes the lock meanwhile.
		resA := commitQuotaAsync(ctx, replicaA, reqA)
		testutil.RequireReceive(ctx, t, pausedA)
		retry.MustRelease(ctx)
		clock.Advance(retry.Duration).MustWait(ctx)

		// B's retry misses the lock, ending the transaction.
		poll := lockWait.MustWait(ctx)
		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		poll.MustRelease(ctx)
		clock.Advance(poll.Duration).MustWait(ctx)

		b := testutil.RequireReceive(ctx, t, resB)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		require.EqualValues(t, 20, b.resp.CreditsConsumed)
		require.EqualValues(t, 3, hooksB.executions.Load())
		require.EqualValues(t, 1, hooksB.misses.Load())
		require.Equal(t, []string{commitQuotaRetryLockMissTxID, commitQuotaTxID}, hooksB.txIDs())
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
			skipLock:      true,
			skipShareLock: true,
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

// quotaLockEnv is one owner in one organization with a quota allowance. It
// has no replica rows, so its commits run at serializable isolation unless a
// test registers replicas.
type quotaLockEnv struct {
	db      database.Store
	sqlDB   *sql.DB
	ownerID uuid.UUID
	orgID   uuid.UUID
}

func newQuotaLockEnv(t *testing.T, allowance int) quotaLockEnv {
	t.Helper()
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbfake.Organization(t, db).EveryoneAllowance(allowance).Members(user).Do()
	return quotaLockEnv{db: db, sqlDB: sqlDB, ownerID: user.ID, orgID: org.Org.ID}
}

// consumed returns the owner's consumed credits.
func (e quotaLockEnv) consumed(t *testing.T) int64 {
	t.Helper()
	consumed, err := e.db.GetQuotaConsumedForUser(context.Background(), database.GetQuotaConsumedForUserParams{
		OwnerID:        e.ownerID,
		OrganizationID: e.orgID,
	})
	require.NoError(t, err)
	return consumed
}

// advisoryLockWaiters counts sessions waiting for an advisory lock in the
// test database.
func (e quotaLockEnv) advisoryLockWaiters(ctx context.Context, t *testing.T) int {
	var waiters int
	err := e.sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM pg_locks
		WHERE
			locktype = 'advisory' AND
			NOT granted AND
			database = (SELECT oid FROM pg_database WHERE datname = current_database())
	`).Scan(&waiters)
	assert.NoError(t, err)
	return waiters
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

// replica registers a running primary replica that implements the given
// quota commit protocol.
func (e quotaLockEnv) replica(t *testing.T, protocol int32) {
	t.Helper()
	insertQuotaReplica(t, e.db, protocol, nil)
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

	// skipLock makes TryAcquireLock and AcquireLock succeed without taking
	// the lock, like a committer from before quota commits took it.
	skipLock bool
	// skipShareLock makes serializable commits read consumed credits
	// without locking the latest builds FOR SHARE, like a committer from
	// before quotaCommitProtocol.
	skipShareLock bool
	// gateErr, if set, fails GetReplicaQuotaCommitProtocols.
	gateErr error
	// consumedErr, if it returns non-nil, fails the serializable consumed
	// credits query.
	consumedErr func(execution int) error
	// beforeTryLock runs inside the transaction before TryAcquireLock.
	beforeTryLock func(execution int, tx database.Store)
	// afterConsumed runs after either consumed credits query returns.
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

func (s *quotaHookStore) AcquireLock(ctx context.Context, id int64) error {
	if s.hooks.skipLock {
		return nil
	}
	return s.Store.AcquireLock(ctx, id)
}

func (s *quotaHookStore) GetReplicaQuotaCommitProtocols(ctx context.Context, stoppedAfter time.Time) (database.GetReplicaQuotaCommitProtocolsRow, error) {
	if s.hooks.gateErr != nil {
		return database.GetReplicaQuotaCommitProtocolsRow{}, s.hooks.gateErr
	}
	return s.Store.GetReplicaQuotaCommitProtocols(ctx, stoppedAfter)
}

func (s *quotaHookStore) GetQuotaConsumedForUser(ctx context.Context, arg database.GetQuotaConsumedForUserParams) (int64, error) {
	consumed, err := s.Store.GetQuotaConsumedForUser(ctx, arg)
	if err != nil {
		return 0, err
	}
	s.consumedRead(consumed)
	return consumed, nil
}

func (s *quotaHookStore) GetQuotaConsumedForUserForShare(ctx context.Context, arg database.GetQuotaConsumedForUserForShareParams) (int64, error) {
	if s.hooks.consumedErr != nil {
		if err := s.hooks.consumedErr(s.execution); err != nil {
			return 0, err
		}
	}
	var (
		consumed int64
		err      error
	)
	if s.hooks.skipShareLock {
		consumed, err = s.Store.GetQuotaConsumedForUser(ctx, database.GetQuotaConsumedForUserParams(arg))
	} else {
		consumed, err = s.Store.GetQuotaConsumedForUserForShare(ctx, arg)
	}
	if err != nil {
		return 0, err
	}
	s.consumedRead(consumed)
	return consumed, nil
}

func (s *quotaHookStore) consumedRead(consumed int64) {
	s.hooks.mu.Lock()
	s.hooks.consumed = append(s.hooks.consumed, consumed)
	s.hooks.mu.Unlock()
	if s.hooks.afterConsumed != nil {
		s.hooks.afterConsumed(s.execution, consumed)
	}
}

// TestCommitQuotaReadCommitted covers quota commits at READ COMMITTED, which
// run while every replica implements quotaCommitProtocol. The quota lock is
// then all that keeps two commits for one owner and organization from both
// reading the credits consumed before either of them.
func TestCommitQuotaReadCommitted(t *testing.T) {
	t.Parallel()

	// raceTwoCommits runs commits A and B from separate replicas, for an
	// allowance that admits one of them. A pauses holding the quota lock
	// after reading the consumed credits. B starts, and A resumes once B
	// waits for the lock in the database, or once B has finished, which it
	// can only do without waiting for the lock.
	raceTwoCommits := func(t *testing.T, skipLockB bool) (env quotaLockEnv, a, b quotaCommitResult, hooksA, hooksB *quotaHooks) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		env = newQuotaLockEnv(t, 10)
		env.replica(t, quotaCommitProtocol)
		clock := quartz.NewMock(t)

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA = &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		hooksB = &quotaHooks{skipLock: skipLockB}
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, nil)
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB, nil)

		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, replicaA, reqA)
		require.EqualValues(t, 0, testutil.RequireReceive(ctx, t, pausedA))

		resB := commitQuotaAsync(ctx, replicaB, reqB)
		var finishedB *quotaCommitResult
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			select {
			case res := <-resB:
				finishedB = &res
				return true
			default:
			}
			return env.advisoryLockWaiters(ctx, t) > 0
		}, testutil.IntervalFast)

		close(resumeA)
		a = testutil.RequireReceive(ctx, t, resA)
		if finishedB != nil {
			b = *finishedB
		} else {
			b = testutil.RequireReceive(ctx, t, resB)
		}
		return env, a, b, hooksA, hooksB
	}

	t.Run("LockSerializesCommits", func(t *testing.T) {
		t.Parallel()
		env, a, b, hooksA, hooksB := raceTwoCommits(t, false)

		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
		require.EqualValues(t, 10, a.resp.CreditsConsumed)
		// B waited for A, so it read A's cost and the allowance was used up.
		require.NoError(t, b.err)
		require.False(t, b.resp.Ok)
		require.EqualValues(t, 10, b.resp.CreditsConsumed)
		require.EqualValues(t, 10, env.consumed(t))

		// Each commit ran once at READ COMMITTED, without retries or polling.
		require.Equal(t, []string{commitQuotaReadCommittedTxID}, hooksA.txIDs())
		require.Equal(t, []string{commitQuotaReadCommittedTxID}, hooksB.txIDs())
		require.EqualValues(t, 1, hooksB.executions.Load())
		require.EqualValues(t, 0, hooksB.misses.Load())
	})

	// BypassedLockOverruns is the same race with B skipping the database
	// lock. It shows that READ COMMITTED commits depend on the lock for
	// correctness, and that LockSerializesCommits fails without it.
	t.Run("BypassedLockOverruns", func(t *testing.T) {
		t.Parallel()
		env, a, b, _, _ := raceTwoCommits(t, true)

		require.NoError(t, a.err)
		require.NoError(t, b.err)
		require.True(t, a.resp.Ok)
		require.True(t, b.resp.Ok)
		require.EqualValues(t, 20, env.consumed(t), "both commits read 0 and were admitted past the allowance of 10")
	})

	// GateClosedMidCommit covers a replica from before the quota commit
	// protocol that registers while a READ COMMITTED commit holds the lock.
	// The commit must roll back and run again at serializable isolation.
	t.Run("GateClosedMidCommit", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		env.replica(t, quotaCommitProtocol)

		var registered atomic.Bool
		hooks := &quotaHooks{afterConsumed: func(int, int64) {
			if registered.CompareAndSwap(false, true) {
				// From another connection, so it commits at once.
				insertQuotaReplica(t, env.db, 0, nil)
			}
		}}
		c := env.committer(t, quartz.NewMock(t), newQuotaLocks(), hooks, nil)

		resp, err := c.CommitQuota(ctx, env.build(t, 10).req)
		require.NoError(t, err)
		require.True(t, resp.Ok)
		require.EqualValues(t, 10, resp.CreditsConsumed)
		require.Equal(t, []string{commitQuotaReadCommittedTxID, commitQuotaTxID}, hooks.txIDs())
		// The READ COMMITTED attempt's write was rolled back.
		require.EqualValues(t, 10, env.consumed(t))
	})

	t.Run("MixedVersionsUseSerializable", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		env.replica(t, quotaCommitProtocol)
		env.replica(t, 0)
		hooks := &quotaHooks{}
		c := env.committer(t, quartz.NewMock(t), newQuotaLocks(), hooks, nil)

		resp, err := c.CommitQuota(ctx, env.build(t, 10).req)
		require.NoError(t, err)
		require.True(t, resp.Ok)
		require.Equal(t, []string{commitQuotaTxID}, hooks.txIDs())
	})

	t.Run("UnreadableReplicasUseSerializable", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		env.replica(t, quotaCommitProtocol)
		hooks := &quotaHooks{gateErr: xerrors.New("replicas unavailable")}
		c := env.committer(t, quartz.NewMock(t), newQuotaLocks(), hooks, nil)

		resp, err := c.CommitQuota(ctx, env.build(t, 10).req)
		require.NoError(t, err)
		require.True(t, resp.Ok)
		require.Equal(t, []string{commitQuotaTxID}, hooks.txIDs())
	})

	t.Run("WaitTimeout", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		env.replica(t, quotaCommitProtocol)
		clock := quartz.NewMock(t)
		timeouts := clock.Trap().AfterFunc("CommitQuota", "lock_wait_timeout")
		defer timeouts.Close()

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, nil)
		replicaB := env.committer(t, clock, newQuotaLocks(), &quotaHooks{}, nil)
		metrics, err := newQuotaCommitMetrics(prometheus.NewRegistry())
		require.NoError(t, err)
		replicaB.Metrics = metrics

		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, replicaA, reqA)
		timeouts.MustWait(ctx).MustRelease(ctx)
		testutil.RequireReceive(ctx, t, pausedA)

		// B notes its start before it arms its timeout. Leave it 200ms
		// of its wait, which it spends blocked on A's lock in the database.
		resB := commitQuotaAsync(ctx, replicaB, reqB)
		call := timeouts.MustWait(ctx)
		clock.Advance(commitQuotaLockWaitTimeout - 200*time.Millisecond).MustWait(ctx)
		call.MustRelease(ctx)

		b := testutil.RequireReceive(ctx, t, resB)
		require.ErrorIs(t, b.err, errCommitQuotaLockTimeout)
		require.EqualValues(t, 1, promtest.ToFloat64(metrics.lockTimeouts))

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
		require.EqualValues(t, 10, env.consumed(t))
	})

	t.Run("ContextCanceledWaitingInDatabase", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 100)
		env.replica(t, quotaCommitProtocol)
		clock := quartz.NewMock(t)

		pausedA, resumeA := make(chan int64), make(chan struct{})
		hooksA := &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			pausedA <- consumed
			<-resumeA
		}}
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, nil)
		replicaB := env.committer(t, clock, newQuotaLocks(), &quotaHooks{}, nil)

		reqA, reqB := env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, replicaA, reqA)
		testutil.RequireReceive(ctx, t, pausedA)

		ctxB, cancelB := context.WithCancel(ctx)
		resB := commitQuotaAsync(ctxB, replicaB, reqB)
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			return env.advisoryLockWaiters(ctx, t) > 0
		}, testutil.IntervalFast)
		cancelB()
		b := testutil.RequireReceive(ctx, t, resB)
		require.ErrorIs(t, b.err, context.Canceled)
		require.ErrorContains(t, b.err, "wait for workspace quota lock")

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
		require.EqualValues(t, 10, env.consumed(t))
	})
}

// TestCommitQuotaStaleSnapshotReadCommittedHolder covers a serializable
// commit whose snapshot predates the commit of a READ COMMITTED lock holder,
// as when two replicas briefly disagree about whether every replica
// implements quotaCommitProtocol. Serializable isolation does not detect the
// conflict, so the FOR SHARE row locks must.
func TestCommitQuotaStaleSnapshotReadCommittedHolder(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, skipShareLock bool) (quotaLockEnv, quotaCommitResult, *quotaHooks) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		// The allowance admits one of the two builds.
		env := newQuotaLockEnv(t, 10)
		env.replica(t, quotaCommitProtocol)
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
		hooksB := &quotaHooks{
			skipShareLock: skipShareLock,
			beforeTryLock: func(execution int, tx database.Store) {
				if execution != 1 {
					return
				}
				// Any read takes the transaction's snapshot.
				_, err := tx.GetWorkspaceByID(ctx, buildB.workspaceID)
				assert.NoError(t, err)
				snapshotB <- struct{}{}
				<-resumeB
			},
		}
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, nil)
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB, func(d time.Duration) time.Duration { return d })
		// B has not yet seen that every replica implements the protocol.
		replicaB.readCommittedGate = func(context.Context, database.Store) (bool, error) { return false, nil }

		resA := commitQuotaAsync(ctx, replicaA, buildA.req)
		testutil.RequireReceive(ctx, t, pausedA)
		resB := commitQuotaAsync(ctx, replicaB, buildB.req)
		testutil.RequireReceive(ctx, t, snapshotB)

		close(resumeA)
		a := testutil.RequireReceive(ctx, t, resA)
		require.NoError(t, a.err)
		require.True(t, a.resp.Ok)
		require.Equal(t, []string{commitQuotaReadCommittedTxID}, hooksA.txIDs())

		// The lock is free now, but B's snapshot predates A's commit.
		close(resumeB)
		if !skipShareLock {
			call := backoff.MustWait(ctx)
			call.MustRelease(ctx)
			clock.Advance(call.Duration).MustWait(ctx)
		}
		return env, testutil.RequireReceive(ctx, t, resB), hooksB
	}

	t.Run("ShareLockRetries", func(t *testing.T) {
		t.Parallel()
		env, b, hooksB := run(t, false)
		require.NoError(t, b.err)
		require.False(t, b.resp.Ok)
		require.EqualValues(t, 10, b.resp.CreditsConsumed)
		// The first execution failed to serialize; the retry read A's cost.
		require.EqualValues(t, 2, hooksB.executions.Load())
		require.Equal(t, []int64{10}, hooksB.consumedReads())
		require.Equal(t, []string{commitQuotaTxID}, hooksB.txIDs())
		require.EqualValues(t, 10, env.consumed(t))
	})

	// WithoutShareLockOverruns shows what the FOR SHARE locks prevent: the
	// same race with a plain read admits both builds.
	t.Run("WithoutShareLockOverruns", func(t *testing.T) {
		t.Parallel()
		env, b, _ := run(t, true)
		require.NoError(t, b.err)
		require.True(t, b.resp.Ok)
		require.EqualValues(t, 20, env.consumed(t))
	})
}

// TestCommitQuotaInvariant runs concurrent commits for one owner from
// several replicas against Postgres, for an allowance that admits only some
// of them, and checks that the allowance is never overrun, in each isolation
// mode and with replicas that disagree about it.
func TestCommitQuotaInvariant(t *testing.T) {
	t.Parallel()

	const (
		commits   = 36
		cost      = 2
		allowance = 50
	)
	type replicaKind int
	const (
		// current runs this version and follows the replica table.
		current replicaKind = iota
		// stale runs this version but has not yet seen that every replica
		// implements the protocol, so it commits at serializable.
		stale
		// legacy is a replica from before the quota lock.
		legacy
	)
	cases := []struct {
		name      string
		protocols []int32
		replicas  []replicaKind
		isolation string
	}{
		{name: "ReadCommitted", protocols: []int32{quotaCommitProtocol}, replicas: []replicaKind{current, current, current}, isolation: commitQuotaReadCommittedTxID},
		{name: "Serializable", protocols: []int32{quotaCommitProtocol, 0}, replicas: []replicaKind{current, current, current}, isolation: commitQuotaTxID},
		{name: "MixedIsolation", protocols: []int32{quotaCommitProtocol}, replicas: []replicaKind{current, current, stale}},
		{name: "LegacyReplica", protocols: []int32{quotaCommitProtocol, 0}, replicas: []replicaKind{current, current, legacy}, isolation: commitQuotaTxID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitSuperLong)
			env := newQuotaLockEnv(t, allowance)
			for _, protocol := range tc.protocols {
				env.replica(t, protocol)
			}

			hooks := make([]*quotaHooks, len(tc.replicas))
			committers := make([]*committer, len(tc.replicas))
			for i, kind := range tc.replicas {
				hooks[i] = &quotaHooks{skipLock: kind == legacy, skipShareLock: kind == legacy}
				committers[i] = env.committer(t, quartz.NewReal(), newQuotaLocks(), hooks[i], nil)
				if kind == stale {
					committers[i].readCommittedGate = func(context.Context, database.Store) (bool, error) { return false, nil }
				}
			}
			reqs := make([]*proto.CommitQuotaRequest, commits)
			for i := range reqs {
				reqs[i] = env.build(t, cost).req
			}
			results := make([]<-chan quotaCommitResult, commits)
			for i, req := range reqs {
				results[i] = commitQuotaAsync(ctx, committers[i%len(committers)], req)
			}

			var admitted, failed int
			for i, resCh := range results {
				res := testutil.RequireReceive(ctx, t, resCh)
				if res.err != nil {
					// Only replicas from before the lock may fail to serialize.
					require.Equal(t, legacy, tc.replicas[i%len(tc.replicas)], "commit %d: %v", i, res.err)
					require.True(t, database.IsSerializedError(res.err), "commit %d: %v", i, res.err)
					failed++
					continue
				}
				if res.resp.Ok {
					admitted++
				}
			}
			consumed := env.consumed(t)
			t.Logf("admitted=%d failed=%d consumed=%d", admitted, failed, consumed)
			require.LessOrEqual(t, consumed, int64(allowance))
			require.EqualValues(t, admitted*cost, consumed)
			if failed == 0 {
				require.Equal(t, allowance/cost, admitted)
			}
			if tc.isolation != "" {
				for i, h := range hooks {
					for _, id := range h.txIDs() {
						if id == commitQuotaLockMissTxID || id == commitQuotaRetryLockMissTxID {
							continue
						}
						require.Equal(t, tc.isolation, id, "replica %d", i)
					}
				}
			}
		})
	}
}

func TestQuotaCommitGate(t *testing.T) {
	t.Parallel()

	type replica struct {
		protocol   int32
		proxy      bool
		stale      bool
		stoppedAgo time.Duration
	}
	cases := []struct {
		name     string
		replicas []replica
		want     bool
	}{
		{name: "NoReplicas", want: false},
		{name: "AllNew", replicas: []replica{{protocol: 1}, {protocol: 1}}, want: true},
		{name: "NewerProtocol", replicas: []replica{{protocol: 1}, {protocol: 2}}, want: true},
		{name: "OldReplica", replicas: []replica{{protocol: 1}, {protocol: 0}}, want: false},
		{name: "OldReplicaNotHeartbeating", replicas: []replica{{protocol: 1}, {protocol: 0, stale: true}}, want: false},
		{name: "OldReplicaStoppedWithinGrace", replicas: []replica{{protocol: 1}, {protocol: 0, stoppedAgo: time.Minute}}, want: false},
		{name: "OldReplicaStoppedPastGrace", replicas: []replica{{protocol: 1}, {protocol: 0, stoppedAgo: 3 * time.Minute}}, want: true},
		{name: "RunningWorkspaceProxy", replicas: []replica{{protocol: 1}, {protocol: 0, proxy: true}}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitMedium)
			db, _ := dbtestutil.NewDB(t)
			for _, r := range tc.replicas {
				row := insertQuotaReplica(t, db, r.protocol, func(p *database.InsertReplicaParams) {
					p.Primary = !r.proxy
					if r.stale {
						p.UpdatedAt = dbtime.Now().Add(-time.Hour)
					}
				})
				if r.stoppedAgo > 0 {
					stopQuotaReplica(t, db, row, dbtime.Now().Add(-r.stoppedAgo))
				}
			}
			c := &committer{Log: testutil.Logger(t), Database: db, Clock: quartz.NewReal()}
			got, err := c.readCommittedAllowed(ctx, db)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	t.Run("QueryError", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		db, _ := dbtestutil.NewDB(t)
		insertQuotaReplica(t, db, 1, nil)
		store := &quotaHookStore{Store: db, hooks: &quotaHooks{gateErr: xerrors.New("boom")}}
		c := &committer{Log: testutil.Logger(t), Database: store, Clock: quartz.NewReal()}
		got, err := c.readCommittedAllowed(ctx, store)
		require.Error(t, err)
		require.False(t, got)
	})
}

// TestNewQuotaCommitter checks that every committer the API builds shares
// the API's quota locks and metrics and follows the replica table.
func TestNewQuotaCommitter(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	clock := quartz.NewMock(t)
	metrics, err := newQuotaCommitMetrics(prometheus.NewRegistry())
	require.NoError(t, err)
	api := &API{
		Options: &Options{Options: &agplcoderd.Options{
			Logger:   testutil.Logger(t),
			Database: db,
			Clock:    clock,
		}},
		quotaLocks:   newQuotaLocks(),
		quotaMetrics: metrics,
	}

	first, second := api.newQuotaCommitter(), api.newQuotaCommitter()
	for _, c := range []*committer{first, second} {
		require.Same(t, api.quotaLocks, c.Locks)
		require.Same(t, metrics, c.Metrics)
		require.Equal(t, db, c.Database)
		require.Equal(t, quartz.Clock(clock), c.Clock)
		require.Nil(t, c.readCommittedGate)
	}
}

// insertQuotaReplica inserts a running primary replica row that implements
// the given quota commit protocol. mutate, if set, adjusts the row first.
func insertQuotaReplica(t *testing.T, db database.Store, protocol int32, mutate func(*database.InsertReplicaParams)) database.Replica {
	t.Helper()
	now := dbtime.Now()
	params := database.InsertReplicaParams{
		ID:        uuid.New(),
		CreatedAt: now,
		StartedAt: now,
		UpdatedAt: now,
		Hostname:  "replica",
		Version:   "test",
		Primary:   true,
	}
	if mutate != nil {
		mutate(&params)
	}
	// Replicas from before the protocol record nothing.
	if protocol > 0 {
		err := db.UpsertReplicaQuotaCommitProtocol(context.Background(), database.UpsertReplicaQuotaCommitProtocolParams{
			ReplicaID: params.ID,
			Protocol:  protocol,
		})
		require.NoError(t, err)
	}
	replica, err := db.InsertReplica(context.Background(), params)
	require.NoError(t, err)
	return replica
}

// stopQuotaReplica marks a replica stopped, as replicasync does on shutdown.
func stopQuotaReplica(t *testing.T, db database.Store, replica database.Replica, stoppedAt time.Time) {
	t.Helper()
	_, err := db.UpdateReplica(context.Background(), database.UpdateReplicaParams{
		ID:           replica.ID,
		UpdatedAt:    stoppedAt,
		StartedAt:    replica.StartedAt,
		StoppedAt:    sql.NullTime{Time: stoppedAt, Valid: true},
		RelayAddress: replica.RelayAddress,
		RegionID:     replica.RegionID,
		Hostname:     replica.Hostname,
		Version:      replica.Version,
		Primary:      false,
	})
	require.NoError(t, err)
}

// TestCommitQuotaDowngrade covers a replica from before the quota commit
// protocol that registers while READ COMMITTED commits are in flight, one
// holding the quota lock and one waiting for it in the database. The old
// replica takes no lock, so only the recheck at the end of each READ
// COMMITTED transaction keeps it from overrunning the allowance.
func TestCommitQuotaDowngrade(t *testing.T) {
	t.Parallel()

	// run makes three commits of 10 for an allowance of 10. A reads 0 and
	// pauses holding the lock while B waits for the lock in the database.
	// Then an old replica registers and commits its build, which also reads
	// 0 and uses up the allowance, and A resumes. If recheck is false, A and B skip the
	// recheck, as a committer that trusted its first view of the replicas
	// would.
	run := func(t *testing.T, recheck bool) (env quotaLockEnv, a, b quotaCommitResult, hooksA, hooksB *quotaHooks) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		env = newQuotaLockEnv(t, 10)
		env.replica(t, quotaCommitProtocol)
		clock := quartz.NewReal()

		pausedA, resumeA := make(chan int64), make(chan struct{})
		var pausedOnce atomic.Bool
		hooksA = &quotaHooks{afterConsumed: func(_ int, consumed int64) {
			if pausedOnce.CompareAndSwap(false, true) {
				pausedA <- consumed
				<-resumeA
			}
		}}
		hooksB = &quotaHooks{}
		replicaA := env.committer(t, clock, newQuotaLocks(), hooksA, nil)
		replicaB := env.committer(t, clock, newQuotaLocks(), hooksB, nil)
		if !recheck {
			alwaysOpen := func(context.Context, database.Store) (bool, error) { return true, nil }
			replicaA.readCommittedGate = alwaysOpen
			replicaB.readCommittedGate = alwaysOpen
		}
		oldHooks := &quotaHooks{skipLock: true, skipShareLock: true}
		oldReplica := env.committer(t, clock, newQuotaLocks(), oldHooks, nil)

		reqA, reqB, reqOld := env.build(t, 10).req, env.build(t, 10).req, env.build(t, 10).req
		resA := commitQuotaAsync(ctx, replicaA, reqA)
		require.EqualValues(t, 0, testutil.RequireReceive(ctx, t, pausedA))
		resB := commitQuotaAsync(ctx, replicaB, reqB)
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			return env.advisoryLockWaiters(ctx, t) > 0
		}, testutil.IntervalFast)

		// The old replica registers and commits while A holds the lock.
		insertQuotaReplica(t, env.db, 0, nil)
		old, err := oldReplica.CommitQuota(ctx, reqOld)
		require.NoError(t, err)
		require.True(t, old.Ok)
		require.EqualValues(t, 10, old.CreditsConsumed)
		require.Equal(t, []string{commitQuotaTxID}, oldHooks.txIDs())

		close(resumeA)
		a = testutil.RequireReceive(ctx, t, resA)
		b = testutil.RequireReceive(ctx, t, resB)
		return env, a, b, hooksA, hooksB
	}

	t.Run("RecheckFallsBackToSerializable", func(t *testing.T) {
		t.Parallel()
		env, a, b, hooksA, hooksB := run(t, true)
		require.NoError(t, a.err)
		require.NoError(t, b.err)

		// Both saw the old replica's build and were rejected.
		require.False(t, a.resp.Ok)
		require.False(t, b.resp.Ok)
		require.EqualValues(t, 10, a.resp.CreditsConsumed)
		require.EqualValues(t, 10, b.resp.CreditsConsumed)
		require.EqualValues(t, 10, env.consumed(t))
		// Both started at READ COMMITTED, rolled back at the recheck, and
		// committed at serializable isolation.
		for _, hooks := range []*quotaHooks{hooksA, hooksB} {
			ids := hooks.txIDs()
			require.Equal(t, commitQuotaReadCommittedTxID, ids[0], "%v", ids)
			require.Equal(t, commitQuotaTxID, ids[len(ids)-1], "%v", ids)
		}
	})

	// WithoutRecheckOverruns shows that the recheck is load-bearing: A read
	// 0 before the old replica committed, and admits its build anyway.
	t.Run("WithoutRecheckOverruns", func(t *testing.T) {
		t.Parallel()
		env, a, b, _, _ := run(t, false)
		require.NoError(t, a.err)
		require.NoError(t, b.err)
		require.True(t, a.resp.Ok)
		require.Greater(t, env.consumed(t), int64(10))
	})
}

// TestCommitQuotaReadCommittedPredicateLocks checks that a READ COMMITTED
// commit takes no SIRead predicate locks, even for an owner with enough
// workspaces that a serializable commit's locks are promoted to relation
// locks. The load test's lock probe runs at serializable isolation and
// cannot show this.
func TestCommitQuotaReadCommittedPredicateLocks(t *testing.T) {
	t.Parallel()

	const workspaces = 60
	siReadLocks := func(ctx context.Context, t *testing.T, env quotaLockEnv) (relation, total int) {
		err := env.sqlDB.QueryRowContext(ctx, `
			SELECT
				count(*) FILTER (WHERE locktype = 'relation'),
				count(*)
			FROM pg_locks
			WHERE
				mode = 'SIReadLock' AND
				database = (SELECT oid FROM pg_database WHERE datname = current_database())
		`).Scan(&relation, &total)
		require.NoError(t, err)
		return relation, total
	}

	// locksWhilePaused pauses a commit after it reads the consumed credits
	// and counts the SIRead locks it holds at that point.
	locksWhilePaused := func(t *testing.T, protocols ...int32) (relation, total int, txIDs []string) {
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newQuotaLockEnv(t, 1000)
		for _, protocol := range protocols {
			env.replica(t, protocol)
		}
		var req *proto.CommitQuotaRequest
		for range workspaces {
			req = env.build(t, 1).req
		}
		paused, resume := make(chan struct{}), make(chan struct{})
		hooks := &quotaHooks{afterConsumed: func(int, int64) {
			paused <- struct{}{}
			<-resume
		}}
		c := env.committer(t, quartz.NewMock(t), newQuotaLocks(), hooks, nil)
		res := commitQuotaAsync(ctx, c, req)
		testutil.RequireReceive(ctx, t, paused)
		relation, total = siReadLocks(ctx, t, env)
		close(resume)
		r := testutil.RequireReceive(ctx, t, res)
		require.NoError(t, r.err)
		require.True(t, r.resp.Ok)
		return relation, total, hooks.txIDs()
	}

	t.Run("ReadCommitted", func(t *testing.T) {
		t.Parallel()
		relation, total, ids := locksWhilePaused(t, quotaCommitProtocol)
		require.Equal(t, []string{commitQuotaReadCommittedTxID}, ids)
		require.Zero(t, relation)
		require.Zero(t, total)
	})

	// Serializable guards against a vacuous pass: the same read at
	// serializable isolation does take predicate locks.
	t.Run("Serializable", func(t *testing.T) {
		t.Parallel()
		_, total, ids := locksWhilePaused(t, quotaCommitProtocol, 0)
		require.Equal(t, []string{commitQuotaTxID}, ids)
		require.Positive(t, total)
	})
}

func TestAdvertiseQuotaCommitProtocol(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitMedium)
	db, _ := dbtestutil.NewDB(t)
	replicaID := uuid.New()
	api := &API{
		AGPL:    &agplcoderd.API{ID: replicaID},
		Options: &Options{Options: &agplcoderd.Options{Logger: testutil.Logger(t), Database: db}},
	}
	c := &committer{Log: testutil.Logger(t), Database: db, Clock: quartz.NewReal()}

	// A record whose replica is gone is deleted when a replica records its
	// own protocol.
	goneID := uuid.New()
	require.NoError(t, db.UpsertReplicaQuotaCommitProtocol(ctx, database.UpsertReplicaQuotaCommitProtocolParams{
		ReplicaID: goneID,
		Protocol:  quotaCommitProtocol,
	}))

	// The replica records its protocol before it registers.
	require.NoError(t, api.advertiseQuotaCommitProtocol(ctx))
	insertQuotaReplica(t, db, 0, func(p *database.InsertReplicaParams) { p.ID = replicaID })
	allowed, err := c.readCommittedAllowed(ctx, db)
	require.NoError(t, err)
	require.True(t, allowed)

	_, err = db.GetRuntimeConfig(ctx, "replica_quota_commit_protocol:"+goneID.String())
	require.ErrorIs(t, err, sql.ErrNoRows)
	value, err := db.GetRuntimeConfig(ctx, "replica_quota_commit_protocol:"+replicaID.String())
	require.NoError(t, err)
	require.Equal(t, "1", value)

	// Recording again, as on every replica sync, keeps the record.
	require.NoError(t, api.advertiseQuotaCommitProtocol(ctx))
	allowed, err = c.readCommittedAllowed(ctx, db)
	require.NoError(t, err)
	require.True(t, allowed)
}
