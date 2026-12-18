package chatd //nolint:testpackage // Uses unexported chatworker helpers.

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestRunner_IgnoresDuplicateStateNotifications(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(false)
	startWorker(t, testOptions(t, f, starter))
	starter.waitCall(t, taskKindGeneration, chat.ID)
	latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
	require.NoError(t, err)

	publishChatUpdate(t, f, latest)
	publishChatUpdate(t, f, latest)
	starter.assertNoCall(t)
}

func TestRunner_CancelsActiveTaskWhenHistoryChanges(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(false)
	startWorker(t, testOptions(t, f, starter))
	first := starter.waitCall(t, taskKindGeneration, chat.ID)

	updated := commitAssistantStep(t, f, chat.ID, "first step")
	require.Greater(t, updated.HistoryVersion, first.input.HistoryVersion)
	requireTaskCanceled(t, first)
	require.NotErrorIs(t, context.Cause(first.ctx), errTaskTimeout)
	second := starter.waitCall(t, taskKindGeneration, chat.ID)
	require.Equal(t, updated.HistoryVersion, second.input.HistoryVersion)
	require.Same(t, first.input.SessionStart, second.input.SessionStart)
}

func TestRunner_CancelsActiveTaskWhenStatusChanges(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(false)
	startWorker(t, testOptions(t, f, starter))
	first := starter.waitCall(t, taskKindGeneration, chat.ID)

	updated := interruptChat(t, f, chat.ID)
	require.Equal(t, database.ChatStatusInterrupting, updated.Status)
	requireTaskCanceled(t, first)
	second := starter.waitCall(t, taskKindInterrupt, chat.ID)
	require.Equal(t, updated.HistoryVersion, second.input.HistoryVersion)
}

func TestRunner_SerializesReplacementTasksForSameHistoryAndStatus(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(true)
	defer starter.releaseAll()
	startWorker(t, testOptions(t, f, starter))
	first := starter.waitCall(t, taskKindGeneration, chat.ID)

	forceExecutionStateAndPublish(t, f, chat.ID, database.ChatStatusInterrupting, false)
	starter.waitCall(t, taskKindInterrupt, chat.ID)
	forceExecutionStateAndPublish(t, f, chat.ID, database.ChatStatusRunning, false)
	starter.assertNoCall(t)

	starter.release(t, 0)
	replacement := starter.waitCall(t, taskKindGeneration, chat.ID)
	require.Equal(t, first.input.HistoryVersion, replacement.input.HistoryVersion)
}

func TestRunner_SerializesGenerationAcrossHistoryWhileInterruptRunsImmediately(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(true)
	defer starter.releaseAll()
	startWorker(t, testOptions(t, f, starter))
	first := starter.waitCall(t, taskKindGeneration, chat.ID)

	// External history change cancels the active step immediately, but does not
	// overlap a second generation body until the first generation drains.
	updated := commitAssistantStep(t, f, chat.ID, "different history")
	requireTaskCanceled(t, first)
	starter.assertNoCall(t)

	// Non-generation tasks (interrupt) are never blocked behind a draining generation.
	forceExecutionStateAndPublish(t, f, chat.ID, database.ChatStatusInterrupting, false)
	starter.waitCall(t, taskKindInterrupt, chat.ID)

	forceExecutionStateAndPublish(t, f, chat.ID, database.ChatStatusRunning, false)
	starter.assertNoCall(t)

	starter.release(t, 0)
	second := starter.waitCall(t, taskKindGeneration, chat.ID)
	require.Equal(t, updated.HistoryVersion, second.input.HistoryVersion)
}

func TestRunner_GenerationAdvancesInSameGoroutineAndReusesLocalSetup(t *testing.T) {
	t.Parallel()

	t.Run("ContinuesAcrossOwnCommitAndPreemptsOnExternalEdit", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)

		var step atomic.Int32
		var setupClosed atomic.Int32
		var firstSetup *turnSetup
		var sawSameSetup atomic.Bool
		gateEdit := make(chan struct{})
		releaseCommit := make(chan struct{})
		unblockCommit := sync.OnceFunc(func() { close(releaseCommit) })
		defer unblockCommit()

		starter := newRecordingTaskStarter()
		starter.onGeneration = func(ctx context.Context, input chatWorkerTaskStartInput) (stepResult, error) {
			switch step.Add(1) {
			case 1:
				firstSetup = &turnSetup{cleanup: func() { setupClosed.Add(1) }}
				input.generation.setup = firstSetup
				committed := commitAssistantStep(t, f, chat.ID, "step 1")
				// Hold until the pubsub notification cancels step 1's child ctx,
				// proving that a confirmed continuing commit still advances in-place.
				select {
				case <-ctx.Done():
				case <-time.After(testutil.WaitShort):
					t.Error("expected step 1 child ctx to cancel on commit notification")
				}
				return stepResult{committed: committed, wantNext: true}, nil
			case 2:
				sawSameSetup.Store(input.generation.setup == firstSetup)
				// Commit S2, then wait for step 2's child ctx to cancel from S2's
				// own notification before signaling gateEdit, so the external edit
				// E > S2 is guaranteed to arrive after S2.
				committed := commitAssistantStep(t, f, chat.ID, "step 2")
				select {
				case <-ctx.Done():
				case <-time.After(testutil.WaitShort):
					t.Error("expected step 2 child ctx to cancel on S2 commit notification")
				}
				close(gateEdit)
				<-releaseCommit
				return stepResult{committed: committed, wantNext: true}, nil
			default:
				return stepResult{}, nil
			}
		}

		startWorker(t, testOptions(t, f, starter))
		call1 := starter.waitCall(t, taskKindGeneration, chat.ID)
		call2 := starter.waitCall(t, taskKindGeneration, chat.ID)
		testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, gateEdit)
		require.Equal(t, call1.input.TaskID, call2.input.TaskID, "step 2 must continue inside the same generation task")
		require.Equal(t, call1.input.TurnID, call2.input.TurnID)
		require.Greater(t, call2.input.HistoryVersion, call1.input.HistoryVersion)
		require.True(t, sawSameSetup.Load(), "step 2 must reuse the goroutine-local turnSetup")
		require.Zero(t, setupClosed.Load(), "turnSetup must stay open across continuing steps")

		external := commitAssistantStep(t, f, chat.ID, "external edit")
		unblockCommit()

		// Collect the cold replacement for external.HistoryVersion. If S2
		// briefly ran before E's pubsub hint arrived, it is canceled and
		// replaced immediately by E in a new task.
		var coldCall taskCall
		for {
			c := starter.waitCall(t, taskKindGeneration, chat.ID)
			if c.input.HistoryVersion == external.HistoryVersion {
				coldCall = c
				break
			}
		}
		require.NotEqual(t, call1.input.TaskID, coldCall.input.TaskID, "external edit must spawn a cold task")
		require.Equal(t, external.HistoryVersion, coldCall.input.HistoryVersion)
		require.Equal(t, int32(1), setupClosed.Load(), "superseded turn must close its local setup exactly once")
	})

	t.Run("NonContinuingCommitAdvancesRunnerWithoutPubsubHint", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)

		// Commit a non-continuing running transition (such as FinishTurn
		// promoting a queued prompt or DeliverSteerMessages) directly in DB
		// without publishing on pubsub, verifying nextCh delivers the row to
		// the runner so a cold replacement spawns immediately without waiting
		// for RunnerSyncInterval.
		var step atomic.Int32
		var promotedHistory atomic.Int64
		starter := newRecordingTaskStarter()
		starter.onGeneration = func(_ context.Context, _ chatWorkerTaskStartInput) (stepResult, error) {
			if step.Add(1) == 1 {
				// Advance history via ChatMachine with a discarding publisher
				// (simulating a dropped/failed pubsub notification).
				ctx := testutil.Context(t, testutil.WaitShort)
				discardPub := chatstate.NewPublishBuffer(f.pubsub)
				defer discardPub.Discard()
				machine := chatstate.NewChatMachine(f.db, discardPub, chat.ID)
				updated, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
					_, err := tx.CommitStep(chatstate.CommitStepInput{
						Snapshot: snapshot,
						Messages: []chatstate.Message{userTextMessage(t, "promoted", f.user.ID, f.model.ID)},
					})
					return err
				})
				if !assert.NoError(t, err) {
					return stepResult{}, err
				}
				promotedHistory.Store(updated.HistoryVersion)
				return stepResult{committed: updated}, nil
			}
			return stepResult{}, nil
		}

		opts := testOptions(t, f, starter)
		opts.RunnerSyncInterval = time.Hour
		startWorker(t, opts)

		call1 := starter.waitCall(t, taskKindGeneration, chat.ID)
		call2 := starter.waitCall(t, taskKindGeneration, chat.ID)
		require.NotEqual(t, call1.input.TaskID, call2.input.TaskID, "non-continuing handoff commit must spawn a fresh generation task")
		require.Equal(t, promotedHistory.Load(), call2.input.HistoryVersion)
	})

	t.Run("PostCommitPanicDoesNotReplayOldHistoryOrWedge", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)

		var step atomic.Int32
		var setupClosed atomic.Int32
		var committedHistory atomic.Int64
		starter := newRecordingTaskStarter()
		starter.onGeneration = func(_ context.Context, input chatWorkerTaskStartInput) (stepResult, error) {
			if step.Add(1) == 1 {
				input.generation.setup = &turnSetup{cleanup: func() { setupClosed.Add(1) }}
				// Discard pubsub notifications so advancement relies solely on
				// runner.runGeneration reading the noted committed row after
				// recovering from the post-commit panic.
				ctx := testutil.Context(t, testutil.WaitShort)
				discardPub := chatstate.NewPublishBuffer(f.pubsub)
				defer discardPub.Discard()
				machine := chatstate.NewChatMachine(f.db, discardPub, chat.ID)
				committed, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
					_, err := tx.CommitStep(chatstate.CommitStepInput{
						Snapshot: snapshot,
						Messages: []chatstate.Message{assistantTextMessage(t, "committed before panic", f.model.ID)},
					})
					return err
				})
				if !assert.NoError(t, err) {
					return stepResult{}, err
				}
				committedHistory.Store(committed.HistoryVersion)
				noteCommittedStep(input, stepResult{committed: committed, wantNext: true})
				panic("post-commit boom")
			}
			return stepResult{}, nil
		}

		opts := testOptions(t, f, starter)
		opts.RunnerSyncInterval = time.Hour
		startWorker(t, opts)
		call1 := starter.waitCall(t, taskKindGeneration, chat.ID)
		call2 := starter.waitCall(t, taskKindGeneration, chat.ID)
		require.Equal(t, call1.input.TaskID, call2.input.TaskID)
		require.Equal(t, committedHistory.Load(), call2.input.HistoryVersion, "must advance to committed history instead of replaying old history")
		require.Equal(t, int32(1), setupClosed.Load(), "panicking step must close setup before advancing")
	})

	t.Run("IdleAuthoritativeSyncRecoversUnexpectedExit", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)

		var step atomic.Int32
		starter := newRecordingTaskStarter()
		starter.onGeneration = func(_ context.Context, _ chatWorkerTaskStartInput) (stepResult, error) {
			if step.Add(1) == 1 {
				// Simulate a non-retryable expected exit that leaves the chat running.
				return stepResult{}, xerrors.Errorf("synthetic expected exit: %w", errTaskExpectedExit)
			}
			return stepResult{}, nil
		}

		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		syncTrap := clock.Trap().NewTicker("chatworker", "runner-sync")
		defer syncTrap.Close()
		opts := testOptions(t, f, starter)
		opts.Clock = clock
		opts.RunnerSyncInterval = time.Minute
		startWorker(t, opts)

		ctx := testutil.Context(t, testutil.WaitLong)
		syncTrap.MustWait(ctx).MustRelease(ctx)
		first := starter.waitCall(t, taskKindGeneration, chat.ID)
		starter.assertNoCall(t)

		// Advance the mock sync ticker until the runner has handled doneCh and
		// recovers on an authoritative sync tick.
		var recovered taskCall
		require.Eventually(t, func() bool {
			clock.Advance(time.Minute).MustWait(ctx)
			select {
			case call := <-starter.callCh:
				if call.kind == taskKindGeneration && call.input.ChatID == chat.ID {
					recovered = call
					return true
				}
			case <-time.After(testutil.IntervalFast):
			}
			return false
		}, testutil.WaitLong, testutil.IntervalFast)
		require.Equal(t, first.input.HistoryVersion, recovered.input.HistoryVersion)
		require.NotEqual(t, first.input.TaskID, recovered.input.TaskID)
	})
}

func TestRunner_TaskTimeoutRetries(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	timeoutTrap := clock.Trap().AfterFunc("chatworker", "task-timeout-generation")
	starter := newBlockingTaskStarter(false)
	opts := testOptions(t, f, starter)
	opts.Clock = clock
	opts.TaskRetryInitialBackoff = time.Minute
	opts.TaskRetryMaxBackoff = time.Minute
	startWorker(t, opts)

	timeoutTrap.MustWait(testutil.Context(t, testutil.WaitLong)).MustRelease(testutil.Context(t, testutil.WaitLong))
	timeoutTrap.Close()
	first := starter.waitCall(t, taskKindGeneration, chat.ID)
	retryTrap := clock.Trap().NewTimer("chatworker", "task-retry-generation")
	defer retryTrap.Close()

	ctx := testutil.Context(t, testutil.WaitLong)
	clock.Advance(defaultTaskTimeout).MustWait(ctx)
	retryTrap.MustWait(ctx).MustRelease(ctx)
	require.ErrorIs(t, context.Cause(first.ctx), errTaskTimeout)
	clock.Advance(time.Minute).MustWait(ctx)
	second := starter.waitCall(t, taskKindGeneration, chat.ID)
	require.Equal(t, first.input.HistoryVersion, second.input.HistoryVersion)
}

func TestWorker_RoutesDatabaseSyncStateToActiveRunner(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	starter := newBlockingTaskStarter(false)
	opts := testOptions(t, f, starter)
	opts.Clock = clock
	opts.RunnerSyncInterval = time.Minute
	startWorker(t, opts)
	first := starter.waitCall(t, taskKindGeneration, chat.ID)

	forceExecutionState(t, f, chat.ID, database.ChatStatusInterrupting, false)
	clock.Advance(time.Minute).MustWait(testutil.Context(t, testutil.WaitLong))
	requireTaskCanceled(t, first)
	starter.waitCall(t, taskKindInterrupt, chat.ID)
}

func TestWorker_CleanupStopsRoutingAndCancelsTasks(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(false)
	startWorker(t, testOptions(t, f, starter))
	first := starter.waitCall(t, taskKindGeneration, chat.ID)

	latest := acquireChat(t, f, chat.ID, uuid.New(), uuid.New())
	requireTaskCanceled(t, first)
	publishChatUpdate(t, f, latest)
	starter.assertNoCall(t)
}
