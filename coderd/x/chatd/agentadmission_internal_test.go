package chatd

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type fakeAdmission struct {
	mu       sync.Mutex
	refused  map[uuid.UUID]bool
	refuseFn func(database.Chat) bool

	admitCalls int
	admitted   []uuid.UUID
	limits     AgentCapacityLimits
	uncapped   bool
}

func newFakeAdmission() *fakeAdmission {
	return &fakeAdmission{
		refused: make(map[uuid.UUID]bool),
		limits:  AgentCapacityLimits{Root: 1, Subagent: 1},
	}
}

func (f *fakeAdmission) Limits() (AgentCapacityLimits, bool) {
	return f.limits, !f.uncapped
}

func (f *fakeAdmission) refuse(chatID uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused[chatID] = true
}

func (f *fakeAdmission) allow(chatID uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.refused, chatID)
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

func (f *fakeAdmission) admittedOrder() []uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uuid.UUID(nil), f.admitted...)
}

func (f *fakeAdmission) admitCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.admitCalls
}

func (f *fakeAdmission) waitAdmitCalls(t *testing.T, cond func(int) bool, msg ...any) {
	t.Helper()
	require.Eventually(t, func() bool {
		return cond(f.admitCallCount())
	}, testutil.WaitLong, testutil.IntervalFast, msg...)
}

func acquisitionCandidates(ctx context.Context, t *testing.T, db database.Store, limit int32) []database.GetChatWorkerAcquisitionCandidatesRow {
	t.Helper()
	rows, err := db.GetChatWorkerAcquisitionCandidates(ctx, database.GetChatWorkerAcquisitionCandidatesParams{
		StaleSeconds: 30,
		LimitCount:   limit,
	})
	require.NoError(t, err)
	return rows
}

func createOccupiedRoot(t *testing.T, f *workerTestFixture) database.Chat {
	t.Helper()
	chat := f.createRunningChat(t)
	acquireChat(t, f, chat.ID, uuid.New(), uuid.New())
	return chat
}

func startAdmissionWorker(
	t *testing.T,
	f *workerTestFixture,
	admission *fakeAdmission,
	configure ...func(*chatWorkerOptions),
) (*chatWorker, *recordingTaskStarter) {
	t.Helper()
	starter := newRecordingTaskStarter()
	opts := testOptions(t, f, starter)
	opts.AgentCapacityLimiter = admission
	for _, fn := range configure {
		fn(&opts)
	}
	return startWorker(t, opts), starter
}

func TestWorker_AdmissionRefusalDoesNotAcquireChat(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	recording := newRecordingPubsub(f.pubsub)
	admission := newFakeAdmission()

	chat := f.createRunningChat(t)
	admission.refuse(chat.ID)
	_, starter := startAdmissionWorker(t, f, admission, func(opts *chatWorkerOptions) {
		opts.Pubsub = recording
	})

	admission.waitAdmitCalls(t, func(n int) bool { return n > 0 })
	starter.assertNoCall(t)

	// The recorder wraps only worker pubsub, so an ownership hint here would
	// prove a refusal can wake workers into an immediate retry loop.
	require.Empty(t, recording.ownershipMessages(t))
}

func TestWorker_InterruptingSortsBeforeRunning(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	running := []database.Chat{f.createRunningChat(t), f.createRunningChat(t)}
	// A chat whose runner died mid-interruption: interrupting an unowned
	// chat would finish inline instead.
	interrupting := f.createRunningChat(t)
	deadRunner := uuid.New()
	acquireChat(t, f, interrupting.ID, uuid.New(), deadRunner)
	interruptChat(t, f, interrupting.ID)
	makeHeartbeatStale(t, f, interrupting.ID, deadRunner)
	requiresAction := f.createRequiresActionChat(t)
	_, err := f.sqlDB.ExecContext(ctx, `
		UPDATE chats
		SET updated_at = NOW() - INTERVAL '1 hour'
		WHERE id IN ($1, $2)
	`, running[0].ID, running[1].ID)
	require.NoError(t, err)

	rows := acquisitionCandidates(ctx, t, f.db, 2)
	require.Len(t, rows, 2)
	require.Equal(t, interrupting.ID, rows[0].ID)
	require.Equal(t, requiresAction.ID, rows[1].ID)
}

func TestWorker_AcquisitionCandidatesInterleavePools(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	rootOlder := f.createRunningChat(t)
	rootNewer := f.createRunningChat(t)
	subOlder := f.createRunningSubagentChat(t, rootOlder.ID)
	subNewer := f.createRunningSubagentChat(t, rootOlder.ID)
	_, err := f.sqlDB.ExecContext(ctx, `
		UPDATE chats
		SET updated_at = CASE id
			WHEN $1 THEN NOW() - INTERVAL '4 hours'
			WHEN $2 THEN NOW() - INTERVAL '3 hours'
			WHEN $3 THEN NOW() - INTERVAL '2 hours'
			WHEN $4 THEN NOW() - INTERVAL '1 hour'
		END
		WHERE id IN ($1, $2, $3, $4)
	`, rootOlder.ID, subOlder.ID, rootNewer.ID, subNewer.ID)
	require.NoError(t, err)

	rows := acquisitionCandidates(ctx, t, f.db, 4)
	require.Len(t, rows, 4)
	require.Equal(t, []uuid.UUID{rootOlder.ID, subOlder.ID, rootNewer.ID, subNewer.ID}, []uuid.UUID{
		rows[0].ID,
		rows[1].ID,
		rows[2].ID,
		rows[3].ID,
	})
}

// A saturated pool refuses its own high-priority rows, so those rows must not
// fill the candidate limit and hide the other pool's lower-status chats.
func TestWorker_AcquisitionCandidatesRankStatusWithinPool(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	const limit = 4
	rootRequiresAction := make([]database.Chat, 0, limit)
	for range limit {
		rootRequiresAction = append(rootRequiresAction, f.createRequiresActionChat(t))
	}
	sub := f.createRunningSubagentChat(t, rootRequiresAction[0].ID)
	require.Equal(t, database.ChatStatusRunning, sub.Status)

	rows := acquisitionCandidates(ctx, t, f.db, limit)
	require.Len(t, rows, limit)
	require.Equal(t, database.ChatStatusRequiresAction, rows[0].Status)
	require.False(t, rows[0].ParentChatID.Valid)
	require.Equal(t, sub.ID, rows[1].ID)
}

func TestWorker_MessageBumpSendsChatToQueueBack(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	older := f.createRunningChat(t)
	newer := f.createRunningChat(t)
	_, err := f.sqlDB.ExecContext(ctx, `
		UPDATE chats
		SET updated_at = CASE id
			WHEN $1 THEN NOW() - INTERVAL '1 hour'
			WHEN $2 THEN NOW() - INTERVAL '30 minutes'
		END
		WHERE id IN ($1, $2)
	`, older.ID, newer.ID)
	require.NoError(t, err)

	machine := chatstate.NewChatMachine(f.db, f.pubsub, older.ID)
	_, err = machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.SendMessage(chatstate.SendMessageInput{
			Message:      userTextMessage(t, "move me", f.user.ID, f.model.ID),
			BusyBehavior: chatstate.BusyBehaviorQueue,
			MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
		})
		return err
	})
	require.NoError(t, err)

	rows := acquisitionCandidates(ctx, t, f.db, 10)
	require.GreaterOrEqual(t, len(rows), 2)
	require.Equal(t, newer.ID, rows[0].ID)
	require.Equal(t, older.ID, rows[1].ID)
}

func newRootRefusingAdmission() *fakeAdmission {
	admission := newFakeAdmission()
	admission.refuseFn = func(chat database.Chat) bool {
		return chat.Status == database.ChatStatusRunning && !chat.ParentChatID.Valid
	}
	return admission
}

func TestWorker_FullPoolDoesNotStarveOtherPool(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		batchSize int32
		rootCount int
	}{
		{name: "DefaultBatch", batchSize: 10, rootCount: 25},
		{name: "BatchSizeOneCannotHideAPool", batchSize: 1, rootCount: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)

			var firstRoot database.Chat
			for i := range tc.rootCount {
				root := f.createRunningChat(t)
				if i == 0 {
					firstRoot = root
				}
			}
			sub := f.createRunningSubagentChat(t, firstRoot.ID)

			_, starter := startAdmissionWorker(t, f, newRootRefusingAdmission(), func(opts *chatWorkerOptions) {
				opts.AcquisitionBatchSize = tc.batchSize
			})

			call := starter.waitCall(t, taskKindGeneration, sub.ID)
			require.Equal(t, sub.ID, call.input.ChatID)
		})
	}
}

func TestWorker_FullPoolSkipsRefusalsAfterFirst(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	admission := newRootRefusingAdmission()

	for range 5 {
		f.createRunningChat(t)
	}
	_, starter := startAdmissionWorker(t, f, admission, func(opts *chatWorkerOptions) {
		opts.AcquisitionBatchSize = 2
	})

	admission.waitAdmitCalls(t, func(n int) bool { return n == 1 })
	starter.assertNoCall(t)
	require.Equal(t, 1, admission.admitCallCount(),
		"a full pool must be skipped after one refusal, not re-refused per chat")
}

func TestWorker_AdmissionAdmitsInUpdatedAtOrder(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	admission := newFakeAdmission()

	older := f.createRunningChat(t)
	newer := f.createRunningChat(t)
	// Back-to-back inserts can collide at timestamp resolution, which would
	// leave FIFO order to the random UUID tiebreak.
	ctx := testutil.Context(t, testutil.WaitLong)
	_, err := f.sqlDB.ExecContext(ctx,
		"UPDATE chats SET updated_at = NOW() - INTERVAL '1 hour' WHERE id = $1", older.ID)
	require.NoError(t, err)
	admission.refuse(older.ID)
	admission.refuse(newer.ID)
	worker, starter := startAdmissionWorker(t, f, admission)

	admission.waitAdmitCalls(t, func(n int) bool { return n == 1 })

	admission.allow(older.ID)
	admission.allow(newer.ID)
	worker.Wake()

	// Runner goroutines race task starts, so wait for both without
	// ordering and assert the worker's serial admission order instead.
	starter.waitCall(t, taskKindGeneration, uuid.Nil)
	starter.waitCall(t, taskKindGeneration, uuid.Nil)
	require.Equal(t, []uuid.UUID{older.ID, newer.ID}, admission.admittedOrder(),
		"the longer-waiting chat must admit first")
}

// Interrupting a chat that waits for capacity needs no worker: the
// interruption finishes inline and the promoted turn waits for admission
// like any other running chat.
func TestWorker_InterruptOfCapacityQueuedChatNeedsNoWorker(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	admission := newFakeAdmission()
	admission.refuseFn = func(chat database.Chat) bool {
		return chat.Status == database.ChatStatusRunning
	}

	chat := f.createRunningChat(t)
	worker, starter := startAdmissionWorker(t, f, admission)

	admission.waitAdmitCalls(t, func(n int) bool { return n > 0 })

	interrupted := interruptChat(t, f, chat.ID)
	require.Equal(t, database.ChatStatusRunning, interrupted.Status)
	require.False(t, interrupted.WorkerID.Valid)
	calls := admission.admitCallCount()
	worker.Wake()
	admission.waitAdmitCalls(t, func(n int) bool { return n > calls }, "the promoted turn must go through admission")
	starter.assertNoCall(t)
}

func TestWorker_CapacityMetricsUseFreshOwnership(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	metrics := newCapacityMetrics(prometheus.NewRegistry())
	opts := testOptions(t, f, newRecordingTaskStarter())
	opts.CapacityMetrics = metrics
	opts.AgentCapacityLimiter = newFakeAdmission()
	ctx := testutil.Context(t, testutil.WaitLong)

	occupied := createOccupiedRoot(t, f)
	f.createRunningChat(t)

	worker, err := newChatWorker(newUnstartedServer(t, f.pubsub, f.db), opts)
	require.NoError(t, err)
	assertMetrics := func() {
		worker.refreshCapacityMetrics(ctx)
		require.Equal(t, float64(1), promtestutil.ToFloat64(metrics.active.WithLabelValues("root")))
		require.Equal(t, float64(1), promtestutil.ToFloat64(metrics.queued.WithLabelValues("root")))
	}
	assertMetrics()

	forceExecutionState(t, f, occupied.ID, database.ChatStatusWaiting, true)
	assertMetrics()
}

func TestGetChatQueuedForCapacity(t *testing.T) {
	t.Parallel()

	assertQueued := func(t *testing.T, f *workerTestFixture, chatID uuid.UUID, want bool, msg ...any) {
		t.Helper()
		got, err := f.db.GetChatQueuedForCapacity(testutil.Context(t, testutil.WaitLong), database.GetChatQueuedForCapacityParams{
			ChatID:           chatID,
			StaleSeconds:     30,
			RootCapacity:     1,
			SubagentCapacity: 1,
		})
		require.NoError(t, err)
		require.Equal(t, want, got, msg...)
	}

	t.Run("PoolNotFull", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		assertQueued(t, f, f.createRunningChat(t).ID, false)
	})

	t.Run("PoolFull", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		createOccupiedRoot(t, f)
		assertQueued(t, f, f.createRunningChat(t).ID, true)
	})

	t.Run("IncompleteOwnershipIsQueued", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		createOccupiedRoot(t, f)
		chat := createOccupiedRoot(t, f)
		_, err := f.sqlDB.ExecContext(testutil.Context(t, testutil.WaitLong), `UPDATE chats SET worker_id = NULL WHERE id = $1`, chat.ID)
		require.NoError(t, err)
		assertQueued(t, f, chat.ID, true)
	})

	t.Run("OwnedChatIsNotQueued", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		assertQueued(t, f, createOccupiedRoot(t, f).ID, false)
	})

	t.Run("NonRunningChatIsNotQueued", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		createOccupiedRoot(t, f)
		assertQueued(t, f, f.createRequiresActionChat(t).ID, false)
	})

	t.Run("PoolsAreIndependent", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		occupied := createOccupiedRoot(t, f)
		assertQueued(t, f, f.createRunningSubagentChat(t, occupied.ID).ID, false,
			"a full root pool must not mark subagents queued")
	})
}

func TestServer_ChatQueuedForCapacity(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	occupied := createOccupiedRoot(t, f)
	for range 4 {
		createOccupiedRoot(t, f)
	}
	waiting := f.createRunningChat(t)

	server := newUnstartedServer(t, f.pubsub, f.db)
	assertQueued := func(chat database.Chat, want bool, msg ...any) {
		t.Helper()
		got, err := server.ChatQueuedForCapacity(ctx, chat)
		require.NoError(t, err)
		require.Equal(t, want, got, msg...)
	}

	assertQueued(waiting, true, "AGPL deployments must enforce the default root capacity")

	uncapped := newFakeAdmission()
	uncapped.uncapped = true
	server.agentCapacityLimiter = uncapped
	assertQueued(waiting, false, "uncapped deployments must never report queued")

	server.agentCapacityLimiter = newFakeAdmission()
	assertQueued(waiting, true)
	assertQueued(occupied, false, "owned chats are active, not queued")
}

func TestChatCapacityCountsByPool(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	owned := createOccupiedRoot(t, f)
	f.createRunningChat(t)
	f.createRunningSubagentChat(t, owned.ID)
	incomplete := createOccupiedRoot(t, f)
	_, err := f.sqlDB.ExecContext(ctx, `UPDATE chats SET worker_id = NULL WHERE id = $1`, incomplete.ID)
	require.NoError(t, err)
	// Unowned requires_action chats also need admission, so they wait for
	// a slot too.
	orphaned := f.createRunningChat(t)
	forceExecutionState(t, f, orphaned.ID, database.ChatStatusRequiresAction, false)

	active, err := f.db.CountChatCapacityActiveByPool(ctx, database.CountChatCapacityActiveByPoolParams{StaleSeconds: 30})
	require.NoError(t, err)
	require.EqualValues(t, 1, active.ActiveRootCount)
	require.EqualValues(t, 0, active.ActiveSubagentCount)

	queued, err := f.db.CountChatCapacityQueuedByPool(ctx, 30)
	require.NoError(t, err)
	require.EqualValues(t, 3, queued.QueuedRootCount)
	require.EqualValues(t, 1, queued.QueuedSubagentCount)

	active, err = f.db.CountChatCapacityActiveByPool(ctx, database.CountChatCapacityActiveByPoolParams{
		ExcludeChatID: owned.ID,
		StaleSeconds:  30,
	})
	require.NoError(t, err)
	require.EqualValues(t, 0, active.ActiveRootCount, "the excluded chat must not count as active")
}
