package chatd

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func requireChatOwnership(t *testing.T, f *workerTestFixture, chatID, workerID, runnerID uuid.UUID, checkHeartbeat bool) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	latest, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	require.True(t, latest.WorkerID.Valid)
	require.True(t, latest.RunnerID.Valid)
	require.Equal(t, workerID, latest.WorkerID.UUID)
	require.Equal(t, runnerID, latest.RunnerID.UUID)
	if checkHeartbeat {
		_, err = f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{
			ChatID:   chatID,
			RunnerID: runnerID,
		})
		require.NoError(t, err)
	}
}

func startTracedWorker(t *testing.T, f *workerTestFixture, starter chatWorkerTaskStarter) (*chatWorker, *tracetest.SpanRecorder) {
	t.Helper()
	tracer, recorder := newStageTestTracer(t)
	server := newUnstartedServer(t, f.pubsub, f.db)
	server.stages = tracer
	worker, err := newChatWorker(server, testOptions(t, f, starter))
	require.NoError(t, err)
	require.NoError(t, worker.Start(context.Background()))
	t.Cleanup(func() { _ = worker.Close() })
	return worker, recorder
}

func TestWorker_NewValidation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		build   func(t *testing.T, f *workerTestFixture) (*Server, chatWorkerOptions)
		wantErr string
	}{
		{
			name: "RequiresTaskStarterOrMessagePartBuffer",
			build: func(t *testing.T, f *workerTestFixture) (*Server, chatWorkerOptions) {
				return newUnstartedServer(t, f.pubsub, f.db), chatWorkerOptions{WorkerID: uuid.New(), Store: f.db, Pubsub: f.pubsub}
			},
			wantErr: "task starter or message part buffer is required",
		},
		{
			name: "RequiresServer",
			build: func(t *testing.T, f *workerTestFixture) (*Server, chatWorkerOptions) {
				return nil, testOptions(t, f, newRecordingTaskStarter())
			},
			wantErr: "server is required",
		},
		{
			name: "RequiresWorkerID",
			build: func(t *testing.T, f *workerTestFixture) (*Server, chatWorkerOptions) {
				opts := testOptions(t, f, newRecordingTaskStarter())
				opts.WorkerID = uuid.Nil
				return newUnstartedServer(t, f.pubsub, f.db), opts
			},
			wantErr: "worker ID is required",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)
			srv, opts := tc.build(t, f)
			_, err := newChatWorker(srv, opts)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestWorker_UsesConfiguredWorkerID(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	opts := testOptions(t, f, newRecordingTaskStarter())
	workerID := opts.WorkerID
	worker, err := newChatWorker(newUnstartedServer(t, f.pubsub, f.db), opts)
	require.NoError(t, err)
	require.Equal(t, workerID, worker.opts.WorkerID)
	require.NoError(t, worker.Start(context.Background()))
	require.Equal(t, workerID, worker.opts.WorkerID)
	require.NoError(t, worker.Close())
}

func TestWorker_AcquiresRunnableChatFromOwnershipHint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		staleOwner bool
	}{
		{name: "Unowned"},
		{name: "StaleOwned", staleOwner: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)
			chat := f.createRunningChat(t)
			var deadWorker, deadRunner uuid.UUID
			starter := newRecordingTaskStarter()
			if tc.staleOwner {
				deadWorker, deadRunner = uuid.New(), uuid.New()
				acquireChat(t, f, chat.ID, deadWorker, deadRunner)
				makeHeartbeatStale(t, f, chat.ID, deadRunner)
				starter = newBlockingTaskStarter(false)
			}
			worker := startWorker(t, testOptions(t, f, starter))

			call := starter.waitCall(t, taskKindGeneration, chat.ID)
			require.Equal(t, worker.opts.WorkerID, call.input.WorkerID)
			require.Equal(t, database.ChatStatusRunning, call.input.Status)
			require.NotEqual(t, uuid.Nil, call.input.RunnerID)
			if tc.staleOwner {
				require.NotEqual(t, deadWorker, call.input.WorkerID)
				require.NotEqual(t, deadRunner, call.input.RunnerID)
			}
			requireChatOwnership(t, f, chat.ID, worker.opts.WorkerID, call.input.RunnerID, true)
		})
	}
}

func TestWorker_AcquiresRequiresActionChatFromOwnershipHint(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRequiresActionChat(t)
	starter := newRecordingTaskStarter()
	startWorker(t, testOptions(t, f, starter))

	call := starter.waitCall(t, taskKindRequiresActionTimeout, chat.ID)
	require.Equal(t, database.ChatStatusRequiresAction, call.input.Status)
	require.True(t, call.input.RequiresActionDeadlineAt.Valid)
}

func TestWorker_SkipsNonAcquirableChats(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	owned := f.createRunningChat(t)
	otherWorker, otherRunner := uuid.New(), uuid.New()
	acquireChat(t, f, owned.ID, otherWorker, otherRunner)
	finishTurn(t, f, f.createRunningChat(t).ID)
	forceExecutionStateAndPublish(t, f, f.createRunningChat(t).ID, database.ChatStatusError, false)
	forceExecutionStateAndPublish(t, f, f.createRunningChat(t).ID, database.ChatStatusRunning, true)
	starter := newRecordingTaskStarter()
	startWorker(t, testOptions(t, f, starter)).Wake()

	starter.assertNoCall(t)
	requireChatOwnership(t, f, owned.ID, otherWorker, otherRunner, false)
}

func TestWorker_TwoWorkersRaceSingleOwner(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	firstStarter := newRecordingTaskStarter()
	secondStarter := newRecordingTaskStarter()
	first := startWorker(t, testOptions(t, f, firstStarter))
	second := startWorker(t, testOptions(t, f, secondStarter))

	call := waitAnyTaskCall(t, firstStarter, secondStarter, taskKindGeneration, chat.ID)
	require.Contains(t, []uuid.UUID{first.opts.WorkerID, second.opts.WorkerID}, call.input.WorkerID)
	firstStarter.assertNoCall(t)
	secondStarter.assertNoCall(t)
	requireChatOwnership(t, f, chat.ID, call.input.WorkerID, call.input.RunnerID, false)
}

func TestWorker_AcquisitionBatchSizeLimitsSuccessfulAcquisitions(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	want := map[uuid.UUID]bool{
		f.createRunningChat(t).ID: true,
		f.createRunningChat(t).ID: true,
		f.createRunningChat(t).ID: true,
	}
	starter := newRecordingTaskStarter()
	opts := testOptions(t, f, starter)
	opts.AcquisitionBatchSize = 1
	worker := startWorker(t, opts)

	for range 3 {
		call := starter.waitCall(t, taskKindGeneration, uuid.Nil)
		delete(want, call.input.ChatID)
		starter.assertNoCall(t)
		worker.Wake()
	}
	require.Empty(t, want)
}

func TestWorker_HeartbeatLoopRefreshesActiveRunnerHeartbeat(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	clock := quartz.NewMock(t)
	heartbeatTrap := clock.Trap().NewTicker("chatworker", "heartbeat")
	defer heartbeatTrap.Close()
	starter := newBlockingTaskStarter(false)
	opts := testOptions(t, f, starter)
	opts.Clock = clock
	opts.HeartbeatInterval = time.Minute
	startWorker(t, opts)
	heartbeatTrap.MustWait(ctx).MustRelease(ctx)
	call := starter.waitCall(t, taskKindGeneration, chat.ID)
	// Renewal only extends a lease that is still fresh.
	setHeartbeatAge(t, f, chat.ID, call.input.RunnerID, 10*time.Second)
	aged, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{
		ChatID:   chat.ID,
		RunnerID: call.input.RunnerID,
	})
	require.NoError(t, err)
	oldHeartbeat := aged.HeartbeatAt

	clock.Advance(time.Minute).MustWait(ctx)
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		heartbeat, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{
			ChatID:   chat.ID,
			RunnerID: call.input.RunnerID,
		})
		return err == nil && heartbeat.HeartbeatAt.After(oldHeartbeat)
	}, testutil.IntervalFast, "heartbeat should be refreshed")
}

func TestWorker_HeartbeatCleanupDeletesStaleRows(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	finishTurn(t, f, chat.ID)
	runnerID := uuid.New()
	require.NoError(t, f.db.UpsertChatHeartbeat(ctx, database.UpsertChatHeartbeatParams{
		ChatID:   chat.ID,
		RunnerID: runnerID,
	}))
	makeHeartbeatStale(t, f, chat.ID, runnerID)
	clock := quartz.NewMock(t)
	cleanupTrap := clock.Trap().NewTicker("chatworker", "heartbeat-cleanup")
	defer cleanupTrap.Close()
	opts := testOptions(t, f, newRecordingTaskStarter())
	opts.Clock = clock
	opts.HeartbeatCleanupInterval = time.Minute
	startWorker(t, opts)
	cleanupTrap.MustWait(ctx).MustRelease(ctx)

	clock.Advance(time.Minute).MustWait(ctx)
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		_, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{
			ChatID:   chat.ID,
			RunnerID: runnerID,
		})
		return errors.Is(err, sql.ErrNoRows)
	}, testutil.IntervalFast)
}

func TestWorker_CloseDeletesOwnedHeartbeatsAndPublishesOwnershipHints(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	f := newWorkerTestFixture(t)
	first := f.createRunningChat(t)
	second := f.createRunningChat(t)
	starter := newBlockingTaskStarter(false)
	pubsub := newRecordingPubsub(f.pubsub)
	opts := testOptions(t, f, starter)
	opts.Pubsub = pubsub
	worker := startWorker(t, opts)
	callsByChat := make(map[uuid.UUID]taskCall)
	for range 2 {
		call := starter.waitCall(t, taskKindGeneration, uuid.Nil)
		callsByChat[call.input.ChatID] = call
	}
	require.Contains(t, callsByChat, first.ID)
	require.Contains(t, callsByChat, second.ID)

	require.NoError(t, worker.Close())
	for _, call := range callsByChat {
		_, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{
			ChatID:   call.input.ChatID,
			RunnerID: call.input.RunnerID,
		})
		require.ErrorIs(t, err, sql.ErrNoRows)
	}

	seen := make(map[uuid.UUID]bool)
	for _, msg := range pubsub.ownershipMessages(t) {
		seen[msg.ChatID] = true
		require.NotZero(t, msg.SnapshotVersion)
	}
	require.True(t, seen[first.ID], "expected ownership hint for first runner")
	require.True(t, seen[second.ID], "expected ownership hint for second runner")
}

func TestWorker_CloseIsIdempotentAndDoesNotBlock(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(false)
	worker := startWorker(t, testOptions(t, f, starter))
	call := starter.waitCall(t, taskKindGeneration, chat.ID)

	closed := make(chan error, 1)
	go func() {
		if err := worker.Close(); err != nil {
			closed <- err
			return
		}
		closed <- worker.Close()
	}()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(testutil.WaitLong):
		t.Fatal("worker close did not return")
	}
	requireTaskCanceled(t, call)
}

func waitAnyTaskCall(
	t *testing.T,
	first *recordingTaskStarter,
	second *recordingTaskStarter,
	kind taskKind,
	chatID uuid.UUID,
) taskCall {
	t.Helper()
	deadline := time.After(testutil.WaitLong)
	for {
		select {
		case call := <-first.callCh:
			if call.kind == kind && call.input.ChatID == chatID {
				return call
			}
		case call := <-second.callCh:
			if call.kind == kind && call.input.ChatID == chatID {
				return call
			}
		case <-deadline:
			t.Fatal("timed out waiting for either worker to start task")
			return taskCall{}
		}
	}
}

func requireTaskCanceled(t *testing.T, call taskCall) {
	t.Helper()
	select {
	case <-call.ctx.Done():
		require.True(t, errors.Is(call.ctx.Err(), context.Canceled))
	case <-time.After(testutil.WaitLong):
		t.Fatal("task context was not canceled")
	}
}

func TestWorkerRunnerTurnSpan(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name             string
		staleOwner       bool
		wantAcquisitions int
	}{
		{name: "Unowned", wantAcquisitions: 1},
		{name: "StaleOwner", staleOwner: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			f := newWorkerTestFixture(t)
			chat := f.createRunningChat(t)
			if tt.staleOwner {
				deadRunner := uuid.New()
				acquireChat(t, f, chat.ID, uuid.New(), deadRunner)
				makeHeartbeatStale(t, f, chat.ID, deadRunner)
			}
			starter := newBlockingTaskStarter(false)
			worker, recorder := startTracedWorker(t, f, starter)

			call := starter.waitCall(t, taskKindGeneration, chat.ID)
			require.NotNil(t, call.input.TurnSpan)
			call.input.TurnSpan.Ensure(ctx, call.input.TaskID, chat, chat.CreatedAt)
			require.NoError(t, worker.Close())

			turns := turnSpansByStart(t, recorder)
			require.Len(t, turns, 1)
			requireTurnOutcome(t, turns[0], chatloop.TurnOutcomeAbandoned)
			require.Len(t, stageSpansByStart(t, recorder, chatloop.StageAcquisition), tt.wantAcquisitions)
		})
	}
}

func TestWorkerRunnerReleasesTurnOnTaskExit(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(false)
	_, recorder := startTracedWorker(t, f, starter)

	call := starter.waitCall(t, taskKindGeneration, chat.ID)
	_, token := call.input.TurnSpan.Ensure(ctx, call.input.TaskID, chat, chat.CreatedAt)
	require.NotZero(t, token)
	call.input.TurnSpan.Complete(token)
	call.input.TurnSpan.Settle(token)
	require.Empty(t, turnSpansByStart(t, recorder))

	starter.release(t, 0)
	testutil.Eventually(ctx, t, func(context.Context) bool {
		return len(turnSpansByStart(t, recorder)) == 1
	}, testutil.IntervalFast)
	requireTurnOutcome(t, turnSpansByStart(t, recorder)[0], chatloop.TurnOutcomeCompleted)
}
