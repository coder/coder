package chatd

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type fakeAdmission struct {
	mu         sync.Mutex
	refused    map[uuid.UUID]bool
	refuseFn   func(database.Chat) bool
	admitCalls int
	admitted   []uuid.UUID
	limits     AgentCapacityLimits
	uncapped   bool
}

func newFakeAdmission() *fakeAdmission {
	return &fakeAdmission{refused: map[uuid.UUID]bool{}, limits: AgentCapacityLimits{Root: 1, Subagent: 1}}
}
func (f *fakeAdmission) Limits() (AgentCapacityLimits, bool) { return f.limits, !f.uncapped }
func (f *fakeAdmission) refuse(id uuid.UUID)                 { f.mu.Lock(); f.refused[id] = true; f.mu.Unlock() }
func (f *fakeAdmission) allow(id uuid.UUID)                  { f.mu.Lock(); delete(f.refused, id); f.mu.Unlock() }
func (f *fakeAdmission) admitCallCount() int                 { f.mu.Lock(); defer f.mu.Unlock(); return f.admitCalls }
func (f *fakeAdmission) admittedOrder() []uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uuid.UUID(nil), f.admitted...)
}
func (f *fakeAdmission) Admit(_ context.Context, _ database.Store, chat database.Chat) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.admitCalls++
	if f.refused[chat.ID] || (f.refuseFn != nil && f.refuseFn(chat)) {
		return false, nil
	}
	f.admitted = append(f.admitted, chat.ID)
	return true, nil
}

func newRootRefusingAdmission() *fakeAdmission {
	a := newFakeAdmission()
	a.refuseFn = func(c database.Chat) bool { return c.Status == database.ChatStatusRunning && !c.ParentChatID.Valid }
	return a
}

type refusalCountingLimiter struct {
	*agentCapacityLimiter
	mu      sync.Mutex
	refused map[uuid.UUID]int
}

func newRefusalCountingLimiter(rootCap int64) *refusalCountingLimiter {
	inner := newAgentCapacityLimiter(nil, 30)
	inner.rootCapacity = rootCap
	return &refusalCountingLimiter{agentCapacityLimiter: inner, refused: map[uuid.UUID]int{}}
}

func (l *refusalCountingLimiter) Admit(ctx context.Context, store database.Store, chat database.Chat) (bool, error) {
	admitted, err := l.agentCapacityLimiter.Admit(ctx, store, chat)
	if err == nil && !admitted {
		l.mu.Lock()
		l.refused[chat.ID]++
		l.mu.Unlock()
	}
	return admitted, err
}

func (l *refusalCountingLimiter) refusals(id uuid.UUID) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.refused[id]
}

type partitionableLimiter struct {
	*refusalCountingLimiter
	mu          sync.RWMutex
	partitioned bool
}

func (l *partitionableLimiter) Admit(ctx context.Context, store database.Store, chat database.Chat) (bool, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.partitioned {
		return false, xerrors.New("replica is partitioned")
	}
	return l.refusalCountingLimiter.Admit(ctx, store, chat)
}

func (l *partitionableLimiter) setPartitioned(p bool) { l.mu.Lock(); l.partitioned = p; l.mu.Unlock() }

type admitObservingLimiter struct {
	*agentCapacityLimiter
	started, finished atomic.Int64
}

func (l *admitObservingLimiter) Admit(ctx context.Context, store database.Store, chat database.Chat) (bool, error) {
	l.started.Add(1)
	defer l.finished.Add(1)
	return l.agentCapacityLimiter.Admit(ctx, store, chat)
}

type staticAgentCapacityUnlock bool

func (u staticAgentCapacityUnlock) Unlocked() bool { return bool(u) }

func setHeartbeatAge(t *testing.T, f *workerTestFixture, chatID, runnerID uuid.UUID, age time.Duration) {
	t.Helper()
	_, err := f.sqlDB.ExecContext(testutil.Context(t, testutil.WaitShort),
		`UPDATE chat_heartbeats SET heartbeat_at = NOW() - ($3 * INTERVAL '1 millisecond') WHERE chat_id = $1 AND runner_id = $2`,
		chatID, runnerID, age.Milliseconds())
	require.NoError(t, err)
}

func runningFreshLeases(ctx context.Context, t *testing.T, db database.Store, chatIDs ...uuid.UUID) int {
	t.Helper()
	n := 0
	for _, id := range chatIDs {
		c, err := db.GetChatByID(ctx, id)
		require.NoError(t, err)
		if c.Status != database.ChatStatusRunning || !c.WorkerID.Valid || !c.RunnerID.Valid {
			continue
		}
		stale, err := db.IsChatHeartbeatStale(ctx, database.IsChatHeartbeatStaleParams{ChatID: id, RunnerID: c.RunnerID.UUID, StaleSeconds: 30})
		require.NoError(t, err)
		if !stale {
			n++
		}
	}
	return n
}

func releaseCapacitySlot(t *testing.T, f *workerTestFixture, chatID uuid.UUID) {
	t.Helper()
	_, err := chatstate.NewChatMachine(f.db, f.pubsub, chatID).Update(testutil.Context(t, testutil.WaitShort), func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.FinishTurn(chatstate.FinishTurnInput{}); err != nil {
			return err
		}
		_, err := tx.Abandon(chatstate.AbandonInput{})
		return err
	})
	require.NoError(t, err)
}

func TestAdmission_LimiterPoolCapsAndConcurrency(t *testing.T) {
	t.Parallel()

	t.Run("PoolsTakeoverStaleAndUnlock", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		a := newAgentCapacityLimiter(nil, 30)
		a.rootCapacity, a.subagentCapacity = 2, 2

		limits, capped := newAgentCapacityLimiter(nil, 30).Limits()
		require.True(t, capped)
		require.EqualValues(t, defaultMaxConcurrentRootAgents, limits.Root)
		require.EqualValues(t, defaultMaxConcurrentSubagents, limits.Subagent)

		unlocked := newAgentCapacityLimiter(staticAgentCapacityUnlock(true), 30)
		_, capped = unlocked.Limits()
		require.False(t, capped)
		ok, err := unlocked.Admit(ctx, nil, database.Chat{Status: database.ChatStatusRunning})
		require.NoError(t, err)
		require.True(t, ok)

		// Occupy 2 roots.
		r1, r2 := f.createRunningChat(t), f.createRunningChat(t)
		acquireChat(t, f, r1.ID, uuid.New(), uuid.New())
		acquireChat(t, f, r2.ID, uuid.New(), uuid.New())

		// Third root, interrupting, and requires_action all refused; subagent and already-counted takeover admitted.
		for _, c := range []database.Chat{
			f.createRunningChat(t),
			{Status: database.ChatStatusInterrupting},
			{Status: database.ChatStatusRequiresAction},
		} {
			ok, err = a.Admit(ctx, f.db, c)
			require.NoError(t, err)
			require.False(t, ok)
		}
		r1Reloaded, err := f.db.GetChatByID(ctx, r1.ID)
		require.NoError(t, err)
		ok, err = a.Admit(ctx, f.db, r1Reloaded)
		require.NoError(t, err)
		require.True(t, ok)

		// Occupy 2 subagents: third subagent refused, root still respects root cap.
		s1, s2 := f.createRunningSubagentChat(t, r1.ID), f.createRunningSubagentChat(t, r1.ID)
		acquireChat(t, f, s1.ID, uuid.New(), uuid.New())
		acquireChat(t, f, s2.ID, uuid.New(), uuid.New())
		ok, err = a.Admit(ctx, f.db, f.createRunningSubagentChat(t, r1.ID))
		require.NoError(t, err)
		require.False(t, ok)
		releaseCapacitySlot(t, f, r2.ID)
		ok, err = a.Admit(ctx, f.db, f.createRunningChat(t))
		require.NoError(t, err)
		require.True(t, ok)

		// Zero staleness window treats every heartbeat as stale -> frees slots.
		aZero := newAgentCapacityLimiter(nil, 0)
		aZero.rootCapacity, aZero.subagentCapacity = 2, 2
		acquireChat(t, f, r2.ID, uuid.New(), uuid.New())
		ok, err = aZero.Admit(ctx, f.db, f.createRunningChat(t))
		require.NoError(t, err)
		require.True(t, ok)
	})

	t.Run("ConcurrentAdmitNeverOverAdmits", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		a := newAgentCapacityLimiter(nil, 30)
		a.rootCapacity = 2

		chats := make([]database.Chat, 8)
		for i := range chats {
			chats[i] = f.createRunningChat(t)
		}
		errRefused := xerrors.New("refused")
		var admitted, unexpected atomic.Int64
		var wg sync.WaitGroup
		for _, c := range chats {
			wg.Go(func() {
				_, err := chatstate.NewChatMachine(f.db, f.pubsub, c.ID).Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
					ok, err := a.Admit(ctx, store, c)
					if err != nil {
						return err
					}
					if !ok {
						return errRefused
					}
					_, err = tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()})
					return err
				})
				switch {
				case err == nil:
					admitted.Add(1)
				case errors.Is(err, errRefused):
				default:
					unexpected.Add(1)
				}
			})
		}
		wg.Wait()
		require.Zero(t, unexpected.Load())
		require.EqualValues(t, 2, admitted.Load())
	})
}

func TestWorker_AdmissionCandidateOrderingAndPools(t *testing.T) {
	t.Parallel()

	t.Run("InterruptingSortsBeforeRunningAndInterleavesPools", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		r1, r2 := f.createRunningChat(t), f.createRunningChat(t)
		intr := f.createRunningChat(t)
		dead := uuid.New()
		acquireChat(t, f, intr.ID, uuid.New(), dead)
		interruptChat(t, f, intr.ID)
		makeHeartbeatStale(t, f, intr.ID, dead)
		ra := f.createRequiresActionChat(t)
		_, err := f.sqlDB.ExecContext(ctx, `UPDATE chats SET updated_at = NOW() - INTERVAL '1 hour' WHERE id IN ($1, $2)`, r1.ID, r2.ID)
		require.NoError(t, err)

		rows, err := f.db.GetChatWorkerAcquisitionCandidates(ctx, database.GetChatWorkerAcquisitionCandidatesParams{StaleSeconds: 30, LimitCount: 2})
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{intr.ID, ra.ID}, []uuid.UUID{rows[0].ID, rows[1].ID})

		// Interleaving pools + message bump.
		f2 := newWorkerTestFixture(t)
		ro, rn := f2.createRunningChat(t), f2.createRunningChat(t)
		so, sn := f2.createRunningSubagentChat(t, ro.ID), f2.createRunningSubagentChat(t, ro.ID)
		_, err = f2.sqlDB.ExecContext(ctx, `UPDATE chats SET updated_at = CASE id WHEN $1 THEN NOW()-INTERVAL '4h' WHEN $2 THEN NOW()-INTERVAL '3h' WHEN $3 THEN NOW()-INTERVAL '2h' WHEN $4 THEN NOW()-INTERVAL '1h' END WHERE id IN ($1,$2,$3,$4)`, ro.ID, so.ID, rn.ID, sn.ID)
		require.NoError(t, err)
		rows, err = f2.db.GetChatWorkerAcquisitionCandidates(ctx, database.GetChatWorkerAcquisitionCandidatesParams{StaleSeconds: 30, LimitCount: 4})
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{ro.ID, so.ID, rn.ID, sn.ID}, []uuid.UUID{rows[0].ID, rows[1].ID, rows[2].ID, rows[3].ID})

		// Status ranks within pool without hiding other pool.
		f3 := newWorkerTestFixture(t)
		var firstRA database.Chat
		for i := range 4 {
			c := f3.createRequiresActionChat(t)
			if i == 0 {
				firstRA = c
			}
		}
		sub := f3.createRunningSubagentChat(t, firstRA.ID)
		rows, err = f3.db.GetChatWorkerAcquisitionCandidates(ctx, database.GetChatWorkerAcquisitionCandidatesParams{StaleSeconds: 30, LimitCount: 4})
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusRequiresAction, rows[0].Status)
		require.Equal(t, sub.ID, rows[1].ID)

		// Queuing a message bumps updated_at to back of queue.
		f4 := newWorkerTestFixture(t)
		older, newer := f4.createRunningChat(t), f4.createRunningChat(t)
		_, err = f4.sqlDB.ExecContext(ctx, `UPDATE chats SET updated_at = CASE id WHEN $1 THEN NOW()-INTERVAL '1h' WHEN $2 THEN NOW()-INTERVAL '30m' END WHERE id IN ($1,$2)`, older.ID, newer.ID)
		require.NoError(t, err)
		_, err = chatstate.NewChatMachine(f4.db, f4.pubsub, older.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.SendMessage(chatstate.SendMessageInput{Message: userTextMessage(t, "move", f4.user.ID, f4.model.ID), BusyBehavior: chatstate.BusyBehaviorQueue, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat})
			return err
		})
		require.NoError(t, err)
		rows, err = f4.db.GetChatWorkerAcquisitionCandidates(ctx, database.GetChatWorkerAcquisitionCandidatesParams{StaleSeconds: 30, LimitCount: 10})
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{newer.ID, older.ID}, []uuid.UUID{rows[0].ID, rows[1].ID})
	})

	t.Run("RefusalNoWakeFullPoolSkipsAndDoesNotStarve", func(t *testing.T) {
		t.Parallel()
		// Refusal does not acquire or publish ownership hint; full pool skips after first refusal.
		f := newWorkerTestFixture(t)
		rec := newRecordingPubsub(f.pubsub)
		starter := newRecordingTaskStarter()
		adm := newRootRefusingAdmission()
		opts := testOptions(t, f, starter)
		opts.Pubsub, opts.AgentCapacityLimiter, opts.AcquisitionBatchSize = rec, adm, 2
		for range 5 {
			f.createRunningChat(t)
		}
		startWorker(t, opts)
		require.Eventually(t, func() bool { return adm.admitCallCount() == 1 }, testutil.WaitLong, testutil.IntervalFast)
		starter.assertNoCall(t)
		require.Equal(t, 1, adm.admitCallCount())
		require.Empty(t, rec.ownershipMessages(t))

		// Full root pool does not starve subagents even at batch size 1 or >2*batch.
		for _, batch := range []struct {
			name      string
			batchSize int32
			roots     int
		}{{"DefaultBatch", 10, 25}, {"BatchSizeOne", 1, 2}} {
			f2 := newWorkerTestFixture(t)
			st2 := newRecordingTaskStarter()
			o2 := testOptions(t, f2, st2)
			o2.AgentCapacityLimiter, o2.AcquisitionBatchSize = newRootRefusingAdmission(), batch.batchSize
			var firstRoot database.Chat
			for i := range batch.roots {
				r := f2.createRunningChat(t)
				if i == 0 {
					firstRoot = r
				}
			}
			sub := f2.createRunningSubagentChat(t, firstRoot.ID)
			startWorker(t, o2)
			require.Equal(t, sub.ID, st2.waitCall(t, taskKindGeneration, sub.ID).input.ChatID)
		}
	})

	t.Run("AdmitsInUpdatedAtOrderAndInterruptQueuedNeedsNoWorker", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		starter := newRecordingTaskStarter()
		adm := newFakeAdmission()
		opts := testOptions(t, f, starter)
		opts.AgentCapacityLimiter = adm
		older, newer := f.createRunningChat(t), f.createRunningChat(t)
		_, err := f.sqlDB.ExecContext(testutil.Context(t, testutil.WaitLong), "UPDATE chats SET updated_at = NOW() - INTERVAL '1 hour' WHERE id = $1", older.ID)
		require.NoError(t, err)
		adm.refuse(older.ID)
		adm.refuse(newer.ID)
		w := startWorker(t, opts)
		require.Eventually(t, func() bool { return adm.admitCallCount() == 1 }, testutil.WaitLong, testutil.IntervalFast)
		adm.allow(older.ID)
		adm.allow(newer.ID)
		w.Wake()
		starter.waitCall(t, taskKindGeneration, uuid.Nil)
		starter.waitCall(t, taskKindGeneration, uuid.Nil)
		require.Equal(t, []uuid.UUID{older.ID, newer.ID}, adm.admittedOrder())

		// Interrupting capacity-queued chat finishes inline; promoted turn still waits for admission.
		f2 := newWorkerTestFixture(t)
		st2 := newRecordingTaskStarter()
		adm2 := newFakeAdmission()
		adm2.refuseFn = func(c database.Chat) bool { return c.Status == database.ChatStatusRunning }
		o2 := testOptions(t, f2, st2)
		o2.AgentCapacityLimiter = adm2
		c := f2.createRunningChat(t)
		w2 := startWorker(t, o2)
		require.Eventually(t, func() bool { return adm2.admitCallCount() > 0 }, testutil.WaitLong, testutil.IntervalFast)
		intr := interruptChat(t, f2, c.ID)
		require.Equal(t, database.ChatStatusRunning, intr.Status)
		require.False(t, intr.WorkerID.Valid)
		calls := adm2.admitCallCount()
		w2.Wake()
		require.Eventually(t, func() bool { return adm2.admitCallCount() > calls }, testutil.WaitLong, testutil.IntervalFast)
		st2.assertNoCall(t)
	})

	t.Run("QueuedStatusCountsAndMetrics", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		queued := func(chatID uuid.UUID, rCap, sCap int64) bool {
			got, err := f.db.GetChatQueuedForCapacity(ctx, database.GetChatQueuedForCapacityParams{ChatID: chatID, StaleSeconds: 30, RootCapacity: rCap, SubagentCapacity: sCap})
			require.NoError(t, err)
			return got
		}

		// Pool not full -> false; pool full -> waiting/incomplete true, owned/requires_action/other-pool false.
		waiting := f.createRunningChat(t)
		require.False(t, queued(waiting.ID, 1, 1))
		occ := f.createRunningChat(t)
		acquireChat(t, f, occ.ID, uuid.New(), uuid.New())
		require.True(t, queued(waiting.ID, 1, 1))
		require.False(t, queued(occ.ID, 1, 1))

		incomplete := f.createRunningChat(t)
		acquireChat(t, f, incomplete.ID, uuid.New(), uuid.New())
		_, err := f.sqlDB.ExecContext(ctx, `UPDATE chats SET worker_id = NULL WHERE id = $1`, incomplete.ID)
		require.NoError(t, err)
		require.True(t, queued(incomplete.ID, 1, 1))
		ra := f.createRequiresActionChat(t)
		require.False(t, queued(ra.ID, 1, 1))
		sub := f.createRunningSubagentChat(t, occ.ID)
		require.False(t, queued(sub.ID, 1, 1))

		// Active & queued counts by pool + excludeChatID.
		active, err := f.db.CountChatCapacityActiveByPool(ctx, database.CountChatCapacityActiveByPoolParams{StaleSeconds: 30})
		require.NoError(t, err)
		require.EqualValues(t, 1, active.ActiveRootCount)
		require.EqualValues(t, 0, active.ActiveSubagentCount)
		qCounts, err := f.db.CountChatCapacityQueuedByPool(ctx, 30)
		require.NoError(t, err)
		require.EqualValues(t, 3, qCounts.QueuedRootCount)
		require.EqualValues(t, 1, qCounts.QueuedSubagentCount)
		activeExcl, err := f.db.CountChatCapacityActiveByPool(ctx, database.CountChatCapacityActiveByPoolParams{ExcludeChatID: occ.ID, StaleSeconds: 30})
		require.NoError(t, err)
		require.EqualValues(t, 0, activeExcl.ActiveRootCount)

		// Metrics refresh + Server.ChatQueuedForCapacity (default AGPL cap, uncapped, capped).
		metrics := newCapacityMetrics(prometheus.NewRegistry())
		opts := testOptions(t, f, newRecordingTaskStarter())
		opts.CapacityMetrics, opts.AgentCapacityLimiter = metrics, newFakeAdmission()
		w, err := newChatWorker(newUnstartedServer(t, f.pubsub, f.db), opts)
		require.NoError(t, err)
		w.refreshCapacityMetrics(ctx)
		require.Equal(t, 1.0, promtestutil.ToFloat64(metrics.active.WithLabelValues("root")))
		require.Equal(t, 3.0, promtestutil.ToFloat64(metrics.queued.WithLabelValues("root")))

		for range 4 {
			c := f.createRunningChat(t)
			acquireChat(t, f, c.ID, uuid.New(), uuid.New())
		}
		srv := newUnstartedServer(t, f.pubsub, f.db)
		q, err := srv.ChatQueuedForCapacity(ctx, waiting)
		require.NoError(t, err)
		require.True(t, q)
		uncapped := newFakeAdmission()
		uncapped.uncapped = true
		srv.agentCapacityLimiter = uncapped
		q, err = srv.ChatQueuedForCapacity(ctx, waiting)
		require.NoError(t, err)
		require.False(t, q)
		srv.agentCapacityLimiter = newFakeAdmission()
		q, err = srv.ChatQueuedForCapacity(ctx, occ)
		require.NoError(t, err)
		require.False(t, q)
	})
}

func TestAdmission_CapacityAndLeaseRegressions(t *testing.T) {
	t.Parallel()

	t.Run("StopAndInterruptAndRequiresActionTakeoverStayWithinCapacity", func(t *testing.T) {
		t.Parallel()
		// 1. Stop waiting chat needs no capacity.
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		lim := newRefusalCountingLimiter(1)
		st := newRecordingTaskStarter()
		opts := testOptions(t, f, st)
		opts.AgentCapacityLimiter = lim
		occ := f.createRunningChat(t)
		acquireChat(t, f, occ.ID, uuid.New(), uuid.New())
		waitStop := f.createRunningChat(t)
		w := startWorker(t, opts)
		require.Eventually(t, func() bool { return lim.refusals(waitStop.ID) > 0 }, testutil.WaitLong, testutil.IntervalFast)
		_, err := chatstate.NewChatMachine(f.db, f.pubsub, waitStop.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.Interrupt(chatstate.InterruptInput{})
			return err
		})
		require.NoError(t, err)
		stopped, err := f.db.GetChatByID(ctx, waitStop.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, stopped.Status)
		require.False(t, stopped.WorkerID.Valid)
		w.Wake()
		st.assertNoCall(t)

		// 2. Interrupt with message on waiting chat stays within capacity until slot frees.
		waitMsg := f.createRunningChat(t)
		w.Wake()
		require.Eventually(t, func() bool { return lim.refusals(waitMsg.ID) > 0 }, testutil.WaitLong, testutil.IntervalFast)
		intr := interruptChat(t, f, waitMsg.ID)
		require.Equal(t, database.ChatStatusRunning, intr.Status)
		refBefore := lim.refusals(waitMsg.ID)
		w.Wake()
		require.Eventually(t, func() bool { return lim.refusals(waitMsg.ID) > refBefore }, testutil.WaitLong, testutil.IntervalFast)
		require.Equal(t, 1, runningFreshLeases(ctx, t, f.db, occ.ID, waitMsg.ID))
		releaseCapacitySlot(t, f, occ.ID)
		w.Wake()
		st.waitCall(t, taskKindGeneration, waitMsg.ID)
		require.Equal(t, 1, runningFreshLeases(ctx, t, f.db, occ.ID, waitMsg.ID))

		// 3. Stale requires_action takeover stays within capacity until slot frees.
		f2 := newWorkerTestFixture(t)
		lim2 := newRefusalCountingLimiter(1)
		st2 := newRecordingTaskStarter()
		o2 := testOptions(t, f2, st2)
		o2.AgentCapacityLimiter = lim2
		pending := f2.createRequiresActionChat(t)
		dead := uuid.New()
		acquireChat(t, f2, pending.ID, uuid.New(), dead)
		makeHeartbeatStale(t, f2, pending.ID, dead)
		occ2 := f2.createRunningChat(t)
		acquireChat(t, f2, occ2.ID, uuid.New(), uuid.New())
		w2 := startWorker(t, o2)
		require.Eventually(t, func() bool { return lim2.refusals(pending.ID) > 0 }, testutil.WaitLong, testutil.IntervalFast)
		releaseCapacitySlot(t, f2, occ2.ID)
		w2.Wake()
		call := st2.waitCall(t, taskKindRequiresActionTimeout, pending.ID)
		_, err = chatstate.NewChatMachine(f2.db, f2.pubsub, pending.ID).Update(ctx, func(tx *chatstate.Tx, s database.Store, _ *chatstate.ChatSnapshot) error {
			c, err := s.GetChatByID(ctx, pending.ID)
			if err != nil {
				return err
			}
			require.True(t, ownedByTask(c, call.input))
			_, err = tx.Interrupt(chatstate.InterruptInput{})
			return err
		})
		require.NoError(t, err)
		st2.waitCall(t, taskKindGeneration, pending.ID)
		require.Equal(t, 1, runningFreshLeases(ctx, t, f2.db, occ2.ID, pending.ID))
	})

	t.Run("HeartbeatDoesNotReviveStaleLeaseAndRenewFilters", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		lim1 := &partitionableLimiter{refusalCountingLimiter: newRefusalCountingLimiter(1)}
		st1 := newBlockingTaskStarter(false)
		o1 := testOptions(t, f, st1)
		o1.AgentCapacityLimiter = lim1
		chatA := f.createRunningChat(t)
		r1 := startWorker(t, o1)
		genA := st1.waitCall(t, taskKindGeneration, chatA.ID)
		chatB := f.createRunningChat(t)
		r1.Wake()
		require.Eventually(t, func() bool { return lim1.refusals(chatB.ID) > 0 }, testutil.WaitLong, testutil.IntervalFast)
		_, err := chatstate.NewChatMachine(f.db, f.pubsub, chatA.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.SendMessage(chatstate.SendMessageInput{Message: userTextMessage(t, "next", f.user.ID, f.model.ID), BusyBehavior: chatstate.BusyBehaviorQueue, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat})
			return err
		})
		require.NoError(t, err)

		lim1.setPartitioned(true)
		ownedA, err := f.db.GetChatByID(ctx, chatA.ID)
		require.NoError(t, err)
		makeHeartbeatStale(t, f, chatA.ID, ownedA.RunnerID.UUID)

		lim2 := newRefusalCountingLimiter(1)
		st2 := newRecordingTaskStarter()
		o2 := testOptions(t, f, st2)
		o2.AgentCapacityLimiter = lim2
		startWorker(t, o2)
		st2.waitCall(t, taskKindGeneration, chatB.ID)
		require.Eventually(t, func() bool { return lim2.refusals(chatA.ID) > 0 }, testutil.WaitLong, testutil.IntervalFast)

		lim1.setPartitioned(false)
		r1.mu.Lock()
		mgr1 := r1.manager
		r1.mu.Unlock()
		require.NoError(t, mgr1.heartbeatOnce(ctx))
		require.Equal(t, 1, runningFreshLeases(ctx, t, f.db, chatA.ID, chatB.ID))
		requireTaskCanceled(t, genA)
		require.Eventually(t, func() bool {
			mgr1.mu.Lock()
			defer mgr1.mu.Unlock()
			_, ok := mgr1.runners[runnerKey{ChatID: chatA.ID, RunnerID: ownedA.RunnerID.UUID}]
			return !ok
		}, testutil.WaitLong, testutil.IntervalFast)

		// RenewChatHeartbeats only renews fresh owned leases (skips stale, replaced, deleted).
		f2 := newWorkerTestFixture(t)
		fresh, stale, repl, del := f2.createRunningChat(t), f2.createRunningChat(t), f2.createRunningChat(t), f2.createRunningChat(t)
		fr, sr, pr, dr := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		acquireChat(t, f2, fresh.ID, uuid.New(), fr)
		setHeartbeatAge(t, f2, fresh.ID, fr, 10*time.Second)
		acquireChat(t, f2, stale.ID, uuid.New(), sr)
		makeHeartbeatStale(t, f2, stale.ID, sr)
		acquireChat(t, f2, repl.ID, uuid.New(), pr)
		acquireChat(t, f2, repl.ID, uuid.New(), uuid.New())
		acquireChat(t, f2, del.ID, uuid.New(), dr)
		_, err = f2.sqlDB.ExecContext(ctx, `DELETE FROM chat_heartbeats WHERE chat_id = $1`, del.ID)
		require.NoError(t, err)
		renewed, err := f2.db.RenewChatHeartbeats(ctx, database.RenewChatHeartbeatsParams{
			ChatIds: []uuid.UUID{fresh.ID, stale.ID, repl.ID, del.ID}, RunnerIds: []uuid.UUID{fr, sr, pr, dr}, StaleSeconds: 30,
		})
		require.NoError(t, err)
		require.Equal(t, []database.RenewChatHeartbeatsRow{{ChatID: fresh.ID, RunnerID: fr}}, renewed)
		_, err = f2.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: del.ID, RunnerID: dr})
		require.ErrorIs(t, err, sql.ErrNoRows)
	})

	for _, tc := range []struct {
		name           string
		renewalTimeout time.Duration
		lockTimeout    time.Duration
		wantErr        string
	}{
		{"FailedHeartbeatTick/LockTimeout", testutil.WaitShort, 100 * time.Millisecond, "due to lock timeout"},
		{"FailedHeartbeatTick/RenewalTimeout", 200 * time.Millisecond, time.Minute, "acquire capacity admission lock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			st := newBlockingTaskStarter(false)
			opts := testOptions(t, f, st)
			opts.HeartbeatRenewalTimeout, opts.HeartbeatLockTimeout = tc.renewalTimeout, tc.lockTimeout
			chat := f.createRunningChat(t)
			w := startWorker(t, opts)
			gen := st.waitCall(t, taskKindGeneration, chat.ID)
			key := runnerKey{ChatID: chat.ID, RunnerID: gen.input.RunnerID}
			setHeartbeatAge(t, f, key.ChatID, key.RunnerID, 10*time.Second)
			before, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: key.ChatID, RunnerID: key.RunnerID})
			require.NoError(t, err)

			// Hold admission lock in background tx.
			locked, done, errCh := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			go func() {
				errCh <- f.db.InTx(func(tx database.Store) error {
					if err := tx.AcquireLock(context.Background(), database.LockIDChatCapacityAdmission); err != nil {
						return err
					}
					close(locked)
					<-done
					return nil
				}, nil)
			}()
			var once sync.Once
			release := func() { once.Do(func() { close(done); require.NoError(t, <-errCh) }) }
			t.Cleanup(release)
			select {
			case <-locked:
			case err := <-errCh:
				t.Fatalf("lock: %v", err)
			case <-time.After(testutil.WaitShort):
				t.Fatal("lock timeout")
			}

			w.mu.Lock()
			mgr := w.manager
			w.mu.Unlock()
			require.ErrorContains(t, mgr.heartbeatOnce(ctx), tc.wantErr)
			require.NoError(t, gen.ctx.Err())
			release()
			require.NoError(t, mgr.heartbeatOnce(ctx))
			after, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: key.ChatID, RunnerID: key.RunnerID})
			require.NoError(t, err)
			require.True(t, after.HeartbeatAt.After(before.HeartbeatAt))
		})
	}

	t.Run("TakeoverRechecksLeaseUnderAdmissionLock", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		chat := f.createRunningChat(t)
		liveRunner := uuid.New()
		acquireChat(t, f, chat.ID, uuid.New(), liveRunner)
		setHeartbeatAge(t, f, chat.ID, liveRunner, 45*time.Second)

		renewed, commit, renewErr := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		go func() {
			renewErr <- f.db.InTx(func(tx database.Store) error {
				if err := tx.AcquireLock(ctx, database.LockIDChatCapacityAdmission); err != nil {
					return err
				}
				rows, err := tx.RenewChatHeartbeats(ctx, database.RenewChatHeartbeatsParams{ChatIds: []uuid.UUID{chat.ID}, RunnerIds: []uuid.UUID{liveRunner}, StaleSeconds: 60})
				if err != nil || len(rows) != 1 {
					return xerrors.Errorf("renew failed: rows=%d err=%w", len(rows), err)
				}
				close(renewed)
				<-commit
				return nil
			}, nil)
		}()
		select {
		case <-renewed:
		case err := <-renewErr:
			t.Fatalf("renew: %v", err)
		case <-ctx.Done():
			t.Fatal("timed out")
		}

		lim := &admitObservingLimiter{agentCapacityLimiter: newAgentCapacityLimiter(nil, 30)}
		st := newRecordingTaskStarter()
		opts := testOptions(t, f, st)
		opts.AgentCapacityLimiter = lim
		startWorker(t, opts)
		require.Eventually(t, func() bool { return lim.started.Load() > 0 }, testutil.WaitLong, testutil.IntervalFast)
		close(commit)
		require.NoError(t, <-renewErr)
		require.Eventually(t, func() bool { return lim.finished.Load() > 0 }, testutil.WaitLong, testutil.IntervalFast)
		require.Never(t, func() bool {
			got, err := f.db.GetChatByID(ctx, chat.ID)
			return err != nil || got.RunnerID.UUID != liveRunner
		}, time.Second, testutil.IntervalFast)
		st.assertNoCall(t)
	})
}
