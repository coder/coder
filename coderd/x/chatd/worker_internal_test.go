package chatd

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func waitAnyTaskCall(t *testing.T, a, b *recordingTaskStarter, kind taskKind, chatID uuid.UUID) taskCall {
	t.Helper()
	deadline := time.After(testutil.WaitLong)
	for {
		select {
		case c := <-a.callCh:
			if c.kind == kind && c.input.ChatID == chatID {
				return c
			}
		case c := <-b.callCh:
			if c.kind == kind && c.input.ChatID == chatID {
				return c
			}
		case <-deadline:
			t.Fatal("timed out waiting for either worker")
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

func TestWorker_ConfigValidation(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	srv := newUnstartedServer(t, f.pubsub, f.db)
	_, err := newChatWorker(srv, chatWorkerOptions{WorkerID: uuid.New(), Store: f.db, Pubsub: f.pubsub})
	require.ErrorContains(t, err, "task starter or message part buffer is required")
	_, err = newChatWorker(nil, testOptions(t, f, newRecordingTaskStarter()))
	require.ErrorContains(t, err, "server is required")
	opts := testOptions(t, f, newRecordingTaskStarter())
	opts.WorkerID = uuid.Nil
	_, err = newChatWorker(srv, opts)
	require.ErrorContains(t, err, "worker ID is required")

	opts = testOptions(t, f, newRecordingTaskStarter())
	wantID := opts.WorkerID
	w, err := newChatWorker(srv, opts)
	require.NoError(t, err)
	require.Equal(t, wantID, w.opts.WorkerID)
	require.NoError(t, w.Start(context.Background()))
	require.Equal(t, wantID, w.opts.WorkerID)
	require.NoError(t, w.Close())
}

func TestWorker_Acquisition(t *testing.T) {
	t.Parallel()

	t.Run("RunnableAndRequiresActionFromOwnershipHint", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		runChat := f.createRunningChat(t)
		raChat := f.createRequiresActionChat(t)
		starter := newRecordingTaskStarter()
		w := startWorker(t, testOptions(t, f, starter))
		byChat := map[uuid.UUID]taskCall{}
		for range 2 {
			c := starter.waitCall(t, "", uuid.Nil)
			byChat[c.input.ChatID] = c
		}
		c1 := byChat[runChat.ID]
		require.Equal(t, taskKindGeneration, c1.kind)
		require.Equal(t, w.opts.WorkerID, c1.input.WorkerID)
		require.Equal(t, database.ChatStatusRunning, c1.input.Status)
		latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), runChat.ID)
		require.NoError(t, err)
		require.Equal(t, c1.input.RunnerID, latest.RunnerID.UUID)
		_, err = f.db.GetChatHeartbeat(testutil.Context(t, testutil.WaitShort), database.GetChatHeartbeatParams{ChatID: runChat.ID, RunnerID: c1.input.RunnerID})
		require.NoError(t, err)
		c2 := byChat[raChat.ID]
		require.Equal(t, taskKindRequiresActionTimeout, c2.kind)
		require.Equal(t, database.ChatStatusRequiresAction, c2.input.Status)
		require.True(t, c2.input.RequiresActionDeadlineAt.Valid)
	})

	t.Run("SkipsFreshIdleArchivedAndReacquiresStale", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		fresh := f.createRunningChat(t)
		otherW, otherR := uuid.New(), uuid.New()
		acquireChat(t, f, fresh.ID, otherW, otherR)
		waiting := f.createRunningChat(t)
		finishTurn(t, f, waiting.ID)
		errChat := f.createRunningChat(t)
		forceExecutionStateAndPublish(t, f, errChat.ID, database.ChatStatusError, false)
		archived := f.createRunningChat(t)
		forceExecutionStateAndPublish(t, f, archived.ID, database.ChatStatusRunning, true)
		stale := f.createRunningChat(t)
		deadW, deadR := uuid.New(), uuid.New()
		acquireChat(t, f, stale.ID, deadW, deadR)
		makeHeartbeatStale(t, f, stale.ID, deadR)

		starter := newBlockingTaskStarter(false)
		w := startWorker(t, testOptions(t, f, starter))
		w.Wake()

		call := starter.waitCall(t, taskKindGeneration, stale.ID)
		require.Equal(t, w.opts.WorkerID, call.input.WorkerID)
		require.NotEqual(t, deadR, call.input.RunnerID)
		starter.assertNoCall(t)
		latestFresh, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), fresh.ID)
		require.NoError(t, err)
		require.Equal(t, otherW, latestFresh.WorkerID.UUID)
	})

	t.Run("TwoWorkersRaceSingleOwner", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		s1, s2 := newRecordingTaskStarter(), newRecordingTaskStarter()
		w1, w2 := startWorker(t, testOptions(t, f, s1)), startWorker(t, testOptions(t, f, s2))
		call := waitAnyTaskCall(t, s1, s2, taskKindGeneration, chat.ID)
		require.Contains(t, []uuid.UUID{w1.opts.WorkerID, w2.opts.WorkerID}, call.input.WorkerID)
		s1.assertNoCall(t)
		s2.assertNoCall(t)
		latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
		require.NoError(t, err)
		require.Equal(t, call.input.RunnerID, latest.RunnerID.UUID)
	})

	t.Run("BatchSizeLimitsSuccessfulAcquisitions", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		want := map[uuid.UUID]bool{f.createRunningChat(t).ID: true, f.createRunningChat(t).ID: true, f.createRunningChat(t).ID: true}
		starter := newRecordingTaskStarter()
		opts := testOptions(t, f, starter)
		opts.AcquisitionBatchSize = 1
		w := startWorker(t, opts)
		for range 3 {
			c := starter.waitCall(t, taskKindGeneration, uuid.Nil)
			delete(want, c.input.ChatID)
			starter.assertNoCall(t)
			w.Wake()
		}
		require.Empty(t, want)
	})
}

func TestWorker_HeartbeatsAndClose(t *testing.T) {
	t.Parallel()

	t.Run("RefreshesActiveAndDeletesStale", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		active := f.createRunningChat(t)
		idle := f.createRunningChat(t)
		finishTurn(t, f, idle.ID)
		staleRunner := uuid.New()
		ctx := testutil.Context(t, testutil.WaitLong)
		require.NoError(t, f.db.UpsertChatHeartbeat(ctx, database.UpsertChatHeartbeatParams{ChatID: idle.ID, RunnerID: staleRunner}))
		makeHeartbeatStale(t, f, idle.ID, staleRunner)

		clock := quartz.NewMock(t)
		hbTrap := clock.Trap().NewTicker("chatworker", "heartbeat")
		defer hbTrap.Close()
		cleanTrap := clock.Trap().NewTicker("chatworker", "heartbeat-cleanup")
		defer cleanTrap.Close()
		starter := newBlockingTaskStarter(false)
		opts := testOptions(t, f, starter)
		opts.Clock, opts.HeartbeatInterval, opts.HeartbeatCleanupInterval = clock, time.Minute, time.Minute
		startWorker(t, opts)
		hbTrap.MustWait(ctx).MustRelease(ctx)
		cleanTrap.MustWait(ctx).MustRelease(ctx)

		call := starter.waitCall(t, taskKindGeneration, active.ID)
		setHeartbeatAge(t, f, active.ID, call.input.RunnerID, 10*time.Second)
		aged, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: active.ID, RunnerID: call.input.RunnerID})
		require.NoError(t, err)

		clock.Advance(time.Minute).MustWait(ctx)
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			hb, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: active.ID, RunnerID: call.input.RunnerID})
			_, staleErr := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: idle.ID, RunnerID: staleRunner})
			return err == nil && hb.HeartbeatAt.After(aged.HeartbeatAt) && errors.Is(staleErr, sql.ErrNoRows)
		}, testutil.IntervalFast)
	})

	t.Run("CloseDeletesHeartbeatsPublishesHintsAndIsIdempotent", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		first, second := f.createRunningChat(t), f.createRunningChat(t)
		starter := newBlockingTaskStarter(false)
		ps := newRecordingPubsub(f.pubsub)
		opts := testOptions(t, f, starter)
		opts.Pubsub = ps
		w := startWorker(t, opts)
		calls := map[uuid.UUID]taskCall{}
		for range 2 {
			c := starter.waitCall(t, taskKindGeneration, uuid.Nil)
			calls[c.input.ChatID] = c
		}
		require.NoError(t, w.Close())
		require.NoError(t, w.Close())
		for _, c := range calls {
			requireTaskCanceled(t, c)
			_, err := f.db.GetChatHeartbeat(testutil.Context(t, testutil.WaitShort), database.GetChatHeartbeatParams{ChatID: c.input.ChatID, RunnerID: c.input.RunnerID})
			require.ErrorIs(t, err, sql.ErrNoRows)
		}
		seen := map[uuid.UUID]bool{}
		for _, m := range ps.ownershipMessages(t) {
			seen[m.ChatID] = true
			require.NotZero(t, m.SnapshotVersion)
		}
		require.True(t, seen[first.ID] && seen[second.ID])
	})

	for _, staleOwner := range []bool{false, true} {
		name := "TurnSpan/Unowned"
		wantAcq := 1
		if staleOwner {
			name, wantAcq = "TurnSpan/StaleOwner", 0
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			f := newWorkerTestFixture(t)
			chat := f.createRunningChat(t)
			if staleOwner {
				dr := uuid.New()
				acquireChat(t, f, chat.ID, uuid.New(), dr)
				makeHeartbeatStale(t, f, chat.ID, dr)
			}
			tracer, rec := newStageTestTracer(t)
			srv := newUnstartedServer(t, f.pubsub, f.db)
			srv.stages = tracer
			starter := newBlockingTaskStarter(false)
			w, err := newChatWorker(srv, testOptions(t, f, starter))
			require.NoError(t, err)
			require.NoError(t, w.Start(context.Background()))
			call := starter.waitCall(t, taskKindGeneration, chat.ID)
			call.input.TurnSpan.Ensure(ctx, call.input.TaskID, chat, chat.CreatedAt)
			require.NoError(t, w.Close())
			turns := turnSpansByStart(t, rec)
			require.Len(t, turns, 1)
			outcome, _ := spanAttribute(t, turns[0], chatloop.AttrTurnOutcome)
			require.Equal(t, chatloop.TurnOutcomeAbandoned, chatloop.TurnOutcome(outcome.AsString()))
			require.Len(t, stageSpansByStart(t, rec, chatloop.StageAcquisition), wantAcq)
		})
	}

	t.Run("ReleasesTurnOnTaskExit", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		tracer, rec := newStageTestTracer(t)
		srv := newUnstartedServer(t, f.pubsub, f.db)
		srv.stages = tracer
		starter := newBlockingTaskStarter(false)
		w, err := newChatWorker(srv, testOptions(t, f, starter))
		require.NoError(t, err)
		require.NoError(t, w.Start(context.Background()))
		t.Cleanup(func() { _ = w.Close() })
		call := starter.waitCall(t, taskKindGeneration, chat.ID)
		_, tok := call.input.TurnSpan.Ensure(ctx, call.input.TaskID, chat, chat.CreatedAt)
		require.NotZero(t, tok)
		call.input.TurnSpan.Complete(tok)
		call.input.TurnSpan.Settle(tok)
		require.Empty(t, turnSpansByStart(t, rec))
		starter.release(t, 0)
		testutil.Eventually(ctx, t, func(context.Context) bool { return len(turnSpansByStart(t, rec)) == 1 }, testutil.IntervalFast)
		outcome, _ := spanAttribute(t, turnSpansByStart(t, rec)[0], chatloop.AttrTurnOutcome)
		require.Equal(t, chatloop.TurnOutcomeCompleted, chatloop.TurnOutcome(outcome.AsString()))
	})
}

func TestRunner_Lifecycle(t *testing.T) {
	t.Parallel()

	t.Run("IgnoresDuplicatesAndCancelsOnHistoryStatusAndSteal", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		starter := newBlockingTaskStarter(false)
		startWorker(t, testOptions(t, f, starter))
		first := starter.waitCall(t, taskKindGeneration, chat.ID)
		latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
		require.NoError(t, err)
		publishChatUpdate(t, f, latest)
		publishChatUpdate(t, f, latest)
		starter.assertNoCall(t)

		u1 := commitAssistantStep(t, f, chat.ID, "first step")
		requireTaskCanceled(t, first)
		require.NotErrorIs(t, context.Cause(first.ctx), errTaskTimeout)
		second := starter.waitCall(t, taskKindGeneration, chat.ID)
		require.Equal(t, u1.HistoryVersion, second.input.HistoryVersion)
		require.Same(t, first.input.SessionStart, second.input.SessionStart)

		u2 := interruptChat(t, f, chat.ID)
		requireTaskCanceled(t, second)
		third := starter.waitCall(t, taskKindInterrupt, chat.ID)
		require.Equal(t, u2.HistoryVersion, third.input.HistoryVersion)

		stolen := acquireChat(t, f, chat.ID, uuid.New(), uuid.New())
		requireTaskCanceled(t, third)
		publishChatUpdate(t, f, stolen)
		starter.assertNoCall(t)
	})

	t.Run("ReplacementSerializationAndDifferentHistory", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		c1, c2 := f.createRunningChat(t), f.createRunningChat(t)
		starter := newBlockingTaskStarter(true)
		defer starter.releaseAll()
		startWorker(t, testOptions(t, f, starter))
		f1 := starter.waitCall(t, taskKindGeneration, c1.ID)
		f2 := starter.waitCall(t, taskKindGeneration, c2.ID)

		forceExecutionStateAndPublish(t, f, c1.ID, database.ChatStatusInterrupting, false)
		starter.waitCall(t, taskKindInterrupt, c1.ID)
		forceExecutionStateAndPublish(t, f, c1.ID, database.ChatStatusRunning, false)
		starter.assertNoCall(t)
		idx := 0
		if f2.input.ChatID == c1.ID {
			idx = 1
		}
		_ = f2
		starter.release(t, idx)
		rep := starter.waitCall(t, taskKindGeneration, c1.ID)
		require.Equal(t, f1.input.HistoryVersion, rep.input.HistoryVersion)

		u := commitAssistantStep(t, f, c2.ID, "diff history")
		s2 := starter.waitCall(t, taskKindGeneration, c2.ID)
		require.Equal(t, u.HistoryVersion, s2.input.HistoryVersion)
	})

	t.Run("TaskTimeoutRetries", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		timeoutTrap := clock.Trap().AfterFunc("chatworker", "task-timeout-generation")
		starter := newBlockingTaskStarter(false)
		opts := testOptions(t, f, starter)
		opts.Clock, opts.TaskRetryInitialBackoff, opts.TaskRetryMaxBackoff = clock, time.Minute, time.Minute
		startWorker(t, opts)
		ctx := testutil.Context(t, testutil.WaitLong)
		timeoutTrap.MustWait(ctx).MustRelease(ctx)
		timeoutTrap.Close()
		first := starter.waitCall(t, taskKindGeneration, chat.ID)
		retryTrap := clock.Trap().NewTimer("chatworker", "task-retry-generation")
		defer retryTrap.Close()
		clock.Advance(defaultTaskTimeout).MustWait(ctx)
		retryTrap.MustWait(ctx).MustRelease(ctx)
		require.ErrorIs(t, context.Cause(first.ctx), errTaskTimeout)
		clock.Advance(time.Minute).MustWait(ctx)
		second := starter.waitCall(t, taskKindGeneration, chat.ID)
		require.Equal(t, first.input.HistoryVersion, second.input.HistoryVersion)
	})

	t.Run("DBSyncRoutesToActiveRunner", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		starter := newBlockingTaskStarter(false)
		opts := testOptions(t, f, starter)
		opts.Clock, opts.RunnerSyncInterval = clock, time.Minute
		startWorker(t, opts)
		first := starter.waitCall(t, taskKindGeneration, chat.ID)
		forceExecutionState(t, f, chat.ID, database.ChatStatusInterrupting, false)
		clock.Advance(time.Minute).MustWait(testutil.Context(t, testutil.WaitLong))
		requireTaskCanceled(t, first)
		starter.waitCall(t, taskKindInterrupt, chat.ID)
	})
}

func TestGenerationHelpersAndRetry(t *testing.T) {
	t.Parallel()

	call := func(name string) fantasy.ToolCallContent {
		return fantasy.ToolCallContent{ToolCallID: "call_" + name, ToolName: name}
	}
	excl := map[string]bool{"advisor": true}
	require.False(t, exclusiveBatchRejected([]fantasy.ToolCallContent{call("advisor")}, excl))
	require.False(t, exclusiveBatchRejected([]fantasy.ToolCallContent{call("execute"), call("read_file")}, excl))
	require.False(t, exclusiveBatchRejected([]fantasy.ToolCallContent{call("advisor"), call("execute")}, nil))
	require.True(t, exclusiveBatchRejected([]fantasy.ToolCallContent{call("advisor"), call("execute")}, excl))

	comp := &generationCompaction{Options: chatloop.GenerateCompactionOptions{Model: &chattest.FakeModel{ProviderName: "anthropic", ModelName: "claude-sonnet-4-5"}, ContextLimit: 50_000}}
	p, m := compactionMetricIdentity(comp)
	require.Equal(t, "anthropic", p)
	require.Equal(t, "claude-sonnet-4-5", m)
	comp.Override = &resolvedModelOverride{ResolvedProvider: "openai", ResolvedModel: "gpt-4.1-mini"}
	p, m = compactionMetricIdentity(comp)
	require.Equal(t, "openai", p)
	require.Equal(t, "gpt-4.1-mini", m)
	require.Zero(t, generationCompactionContextLimit(nil))
	require.EqualValues(t, 50_000, generationCompactionContextLimit(comp))

	err := compactionStillOverLimitError(compactionTriggerSourceOrganization, true, 70, 100)
	require.ErrorIs(t, err, errCompactionStillOverLimit)
	require.Equal(t, "organization trigger at 70% of 100 tokens: compaction left the chat above the compaction limit", err.Error())
	require.Contains(t, chaterror.Classify(compactionStillOverLimitError(compactionTriggerSourceChat, false, 70, 100)).Message, "your compaction threshold")
	require.Contains(t, chaterror.Classify(compactionStillOverLimitError(compactionTriggerSourceOrganization, false, 70, 100)).Message, "organization override's context window")
	require.Contains(t, chaterror.Classify(compactionStillOverLimitError(compactionTriggerSourceChat, true, 70, 100)).Message, "or 80% of the organization override")

	for _, tc := range []struct {
		err      error
		recorded bool
	}{
		{normalizeTaskTransitionError(chatstate.ErrTransitionNotAllowed, "finish"), true},
		{normalizeTaskTransitionError(errTaskExpectedExit, "finish"), false},
		{normalizeTaskTransitionError(xerrors.New("transient"), "finish"), false},
	} {
		turn := newRunnerDebugTurn(testutil.Logger(t))
		recordGenerationFinishFailure(turn, tc.err)
		require.Equal(t, tc.recorded, turn.statusSet)
		if tc.recorded {
			require.Equal(t, chatdebug.StatusError, turn.status)
		}
	}

	// Thinking stages: PairsByIndex + StopsAtFirstUnpairedStart
	prep := turnEnvironment{StageModel: chatloop.StageModel{Provider: "anthropic", ProviderType: "bedrock", Model: "claude", Effort: "high"}}
	tracer, rec := newStageTestTracer(t)
	ts := &taskStarter{server: &Server{stages: tracer}}
	base := time.Now().Add(-time.Minute)
	ts.recordThinkingStages(t.Context(), prep, chatloop.PersistedStep{
		ReasoningStartedAt:   []time.Time{base, base.Add(10 * time.Second)},
		ReasoningCompletedAt: []time.Time{base.Add(2 * time.Second), base.Add(15 * time.Second)},
	})
	require.Len(t, rec.Ended(), 2)
	require.Contains(t, rec.Ended()[0].Attributes(), attribute.String(chatloop.AttrProviderType, "bedrock"))
	tracer2, rec2 := newStageTestTracer(t)
	(&taskStarter{server: &Server{stages: tracer2}}).recordThinkingStages(t.Context(), prep, chatloop.PersistedStep{
		ReasoningStartedAt:   []time.Time{base, base.Add(10 * time.Second), base.Add(20 * time.Second)},
		ReasoningCompletedAt: []time.Time{base.Add(2 * time.Second)},
	})
	require.Len(t, rec2.Ended(), 1)

	// TerminalGeneration + GenerationPhaseBackoff
	require.Nil(t, terminalGeneration(nil))
	cause := xerrors.New("boom")
	require.True(t, isTerminalGeneration(terminalGeneration(cause)))
	require.ErrorIs(t, terminalGeneration(cause), cause)
	require.False(t, isTerminalGeneration(cause))
	require.False(t, isTerminalGeneration(nil))
	require.Equal(t, generationPhaseBaseBackoff, generationPhaseBackoff(0))
	require.Equal(t, 2*generationPhaseBaseBackoff, generationPhaseBackoff(1))
	require.Equal(t, 4*generationPhaseBaseBackoff, generationPhaseBackoff(2))

	mkStarter := func(t *testing.T, clock quartz.Clock) *taskStarter {
		return &taskStarter{opts: chatWorkerOptions{Clock: clock, Logger: testutil.NewFakeSink(t).Logger(), TaskRetryInitialBackoff: time.Millisecond, TaskRetryMaxBackoff: time.Millisecond}}
	}
	t.Run("RetryGenerationPhase", func(t *testing.T) {
		t.Parallel()
		s := mkStarter(t, quartz.NewMock(t).WithLogger(quartz.NoOpLogger))
		v, err := retryGenerationPhase(context.Background(), s, "prepare", func() (int, error) { return 42, nil })
		require.NoError(t, err)
		require.Equal(t, 42, v)

		_, err = retryGenerationPhase(context.Background(), s, "prepare", func() (int, error) { return 0, terminalGeneration(cause) })
		require.True(t, isTerminalGeneration(err))

		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = retryGenerationPhase(cctx, s, "prepare", func() (int, error) { return 0, xerrors.New("transient") })
		require.ErrorIs(t, err, errTaskExpectedExit)

		// RetryThenSuccess
		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		trap := clock.Trap().NewTimer("chatworker", "generation-phase-retry")
		defer trap.Close()
		sink := testutil.NewFakeSink(t)
		s2 := mkStarter(t, clock)
		s2.opts.Logger = sink.Logger()
		ctx := testutil.Context(t, testutil.WaitLong)
		calls := 0
		done := make(chan error, 1)
		go func() {
			_, err := retryGenerationPhase(ctx, s2, "prepare", func() (string, error) {
				calls++
				if calls < 2 {
					return "", xerrors.New("transient")
				}
				return "ok", nil
			})
			done <- err
		}()
		trap.MustWait(ctx).MustRelease(ctx)
		clock.Advance(generationPhaseBackoff(0)).MustWait(ctx)
		require.NoError(t, <-done)
		require.Len(t, entriesWithMessage(sink, "chat generation phase retrying"), 1)

		// ExhaustsAndReturnsLastError
		calls = 0
		go func() {
			_, err := retryGenerationPhase(ctx, s2, "prepare", func() (int, error) {
				calls++
				return 0, xerrors.Errorf("attempt %d", calls)
			})
			done <- err
		}()
		trap.MustWait(ctx).MustRelease(ctx)
		clock.Advance(generationPhaseBackoff(0)).MustWait(ctx)
		trap.MustWait(ctx).MustRelease(ctx)
		clock.Advance(generationPhaseBackoff(1)).MustWait(ctx)
		require.EqualError(t, <-done, "attempt 3")

		// WaitCancellationExitsCleanly
		wctx, wcancel := context.WithCancel(ctx)
		go func() {
			_, err := retryGenerationPhase(wctx, s2, "prepare", func() (int, error) { return 0, xerrors.New("transient") })
			done <- err
		}()
		trap.MustWait(ctx).MustRelease(ctx)
		wcancel()
		require.ErrorIs(t, <-done, errTaskExpectedExit)
	})
}
