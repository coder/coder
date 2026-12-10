package chatd //nolint:testpackage // Uses unexported chatworker helpers.

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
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

func TestRunner_AllowsReplacementForDifferentHistoryOrStatus(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(true)
	defer starter.releaseAll()
	startWorker(t, testOptions(t, f, starter))
	first := starter.waitCall(t, taskKindGeneration, chat.ID)

	updated := commitAssistantStep(t, f, chat.ID, "different history")
	second := starter.waitCall(t, taskKindGeneration, chat.ID)
	require.Greater(t, second.input.HistoryVersion, first.input.HistoryVersion)
	require.Equal(t, updated.HistoryVersion, second.input.HistoryVersion)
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

func TestRunner_SingleRetirementDoesNotStrandRunningChat(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	starter := newBlockingTaskStarter(false)
	startWorker(t, testOptions(t, f, starter))
	first := starter.waitCall(t, taskKindGeneration, chat.ID)

	// Commit a step claiming its HistoryVersion BEFORE the transaction commits
	// (matching StartGeneration's callback ordering), so the pubsub update
	// arrives while the task is still live and activeGenerationClaims accepts
	// it without canceling the task.
	ctx := testutil.Context(t, testutil.WaitShort)
	machine := chatstate.NewChatMachine(f.db, f.pubsub, chat.ID)
	updated, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := tx.CommitStep(chatstate.CommitStepInput{
			Snapshot: snapshot,
			Messages: []chatstate.Message{assistantTextMessage(t, "claimed step", f.model.ID)},
		}); err != nil {
			return err
		}
		first.input.claimHistoryVersion(snapshot.Chat.SnapshotVersion)
		return nil
	})
	require.NoError(t, err)
	starter.assertNoCall(t)
	require.NoError(t, first.ctx.Err())

	// When the task exits after processState already accepted the claimed
	// version, handleTaskDone must still spawn a fresh task at the newer
	// history version instead of stranding the running chat.
	starter.release(t, 0)
	second := starter.waitCall(t, taskKindGeneration, chat.ID)
	require.Equal(t, updated.HistoryVersion, second.input.HistoryVersion)
	require.NotEqual(t, first.input.TaskID, second.input.TaskID)
}

type scriptedGenerationStarter struct {
	*recordingTaskStarter
	onGeneration func(ctx context.Context, input chatWorkerTaskStartInput) error
}

func (s *scriptedGenerationStarter) StartGeneration(ctx context.Context, input chatWorkerTaskStartInput) error {
	if s.onGeneration != nil {
		return s.onGeneration(ctx, input)
	}
	return s.recordingTaskStarter.StartGeneration(ctx, input)
}

func TestRunner_TaskDoneRespawnsFromLastCommittedAndFailedClaim(t *testing.T) {
	t.Parallel()

	t.Run("LastCommittedWithoutPubsub", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		base := newBlockingTaskStarter(false)
		var calls atomic.Int32
		starter := &scriptedGenerationStarter{
			recordingTaskStarter: base,
			onGeneration: func(ctx context.Context, input chatWorkerTaskStartInput) error {
				if calls.Add(1) == 1 {
					// Report a newer committed running row directly via
					// RecordCommitted and exit cleanly before any pubsub hint.
					next := chat
					next.WorkerID = uuid.NullUUID{UUID: input.WorkerID, Valid: true}
					next.RunnerID = uuid.NullUUID{UUID: input.RunnerID, Valid: true}
					next.SnapshotVersion = input.HistoryVersion + 5
					next.HistoryVersion = input.HistoryVersion + 5
					next.Status = database.ChatStatusRunning
					input.RecordCommitted(next)
					return nil
				}
				return base.StartGeneration(ctx, input)
			},
		}
		startWorker(t, testOptions(t, f, starter))
		second := base.waitCall(t, taskKindGeneration, chat.ID)
		require.Equal(t, chat.HistoryVersion+5, second.input.HistoryVersion)
	})

	t.Run("NeedsRespawnAfterClaimedErrorWithoutCommit", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		base := newBlockingTaskStarter(false)
		var calls atomic.Int32
		var firstSpawnHistory atomic.Int64
		starter := &scriptedGenerationStarter{
			recordingTaskStarter: base,
			onGeneration: func(ctx context.Context, input chatWorkerTaskStartInput) error {
				if calls.Add(1) == 1 {
					firstSpawnHistory.Store(input.HistoryVersion)
					// Speculatively claim spawn+1, then fail without committing
					// so the DB row stays at spawn; needsRespawn must respawn
					// cleanly instead of stranding the chat.
					input.claimHistoryVersion(input.HistoryVersion + 1)
					return xerrors.New("simulated post-claim commit rollback")
				}
				return base.StartGeneration(ctx, input)
			},
		}
		startWorker(t, testOptions(t, f, starter))
		second := base.waitCall(t, taskKindGeneration, chat.ID)
		require.Equal(t, firstSpawnHistory.Load(), second.input.HistoryVersion)
	})
}
