package chatd

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
)

type taskKind string

const (
	taskKindGeneration            taskKind = "generation"
	taskKindInterrupt             taskKind = "interrupt"
	taskKindRequiresActionTimeout taskKind = "requires_action_timeout"
	taskKindAbandon               taskKind = "abandon"
)

type taskInstanceID uuid.UUID

type localWorkKey struct {
	historyVersion int64
	status         database.ChatStatus
}

type taskRecord struct {
	kind           taskKind
	claimedHistory *atomic.Int64
	cancel         context.CancelFunc
	done           <-chan struct{}
}

type taskDoneEvent struct {
	id            taskInstanceID
	kind          taskKind
	needsRefresh  bool
	hasCommitted  bool
	lastCommitted runnerStateUpdate
	spawnState    runnerStateUpdate
	maxClaimed    int64
}

type runner struct {
	ctx  context.Context
	mgr  *runnerManager
	rec  *runnerRecord
	opts chatWorkerOptions

	lastSnapshotVersion int64
	hasAcceptedState    bool
	latestState         runnerStateUpdate

	activeTaskID  taskInstanceID
	activeTaskSet bool
	tasks         map[taskInstanceID]*taskRecord
	taskDoneCh    chan taskDoneEvent
	reconcileFail int
	localLocks    *localLockSet
	debugTurn     *runnerDebugTurn
	turnSpan      *runnerTurnSpan
	sessionStart  sessionStartTracker
	stopNudges    stopNudgeTracker
}

func newRunner(ctx context.Context, mgr *runnerManager, rec *runnerRecord, opts chatWorkerOptions) *runner {
	return &runner{
		ctx:        ctx,
		mgr:        mgr,
		rec:        rec,
		opts:       opts,
		tasks:      make(map[taskInstanceID]*taskRecord),
		taskDoneCh: make(chan taskDoneEvent, 16),
		localLocks: newLocalLockSet(),
		debugTurn:  newRunnerDebugTurn(opts.Logger),
		turnSpan:   newRunnerTurnSpan(mgr.server.stages, rec.takenOver),
	}
}

func (r *runner) run() {
	if !r.bootstrap() {
		return
	}
	for {
		select {
		case state := <-r.rec.stateCh:
			r.processState(state)
		case done := <-r.taskDoneCh:
			r.handleTaskDone(done)
		case <-r.ctx.Done():
			r.cancelActiveTask()
			r.waitForTasks()
			r.closeDebugTurn()
			r.turnSpan.End(nil)
			return
		}
	}
}

func (r *runner) bootstrap() bool {
	channel := coderdpubsub.ChatStateUpdateChannel(r.rec.key.ChatID)
	unsubscribe, err := r.opts.Pubsub.SubscribeWithErr(channel, coderdpubsub.HandleChatStateUpdate(
		func(ctx context.Context, payload coderdpubsub.ChatStateUpdateMessage, err error) {
			if err != nil {
				r.opts.Logger.Warn(ctx, "chatworker state update decode failed", slogError(err))
				return
			}
			r.mgr.RouteStateHint(ctx, stateUpdateFromPubsub(r.rec.key.ChatID, payload))
		},
	))
	if err != nil {
		r.mgr.requestCleanup(r.ctx, r.rec.key)
		return false
	}
	if !r.rec.setUnsubscribe(unsubscribe) {
		return false
	}
	chat, err := r.opts.Store.GetChatByID(r.ctx, r.rec.key.ChatID)
	if err != nil {
		r.opts.Logger.Warn(r.ctx, "chatworker runner bootstrap failed", slogError(err))
		r.mgr.requestCleanup(r.ctx, r.rec.key)
		return false
	}
	// Apply the database snapshot directly instead of routing it through
	// the manager. Routing fans out through stateCh, where a stale hint
	// (for example the pre-acquisition chat:update relayed by another
	// runner's subscription) could be processed first while
	// lastSnapshotVersion is still zero. A stale unowned hint would make
	// the runner clean itself up without abandoning the chat, leaving the
	// chat owned by a dead runner until its heartbeat goes stale.
	// Processing the snapshot here seeds lastSnapshotVersion before the
	// run loop drains stateCh, so the dedup in processState drops every
	// hint at or below this version regardless of delivery path.
	r.processState(stateUpdateFromChat(chat))
	return true
}

func stateUpdateFromPubsub(chatID uuid.UUID, payload coderdpubsub.ChatStateUpdateMessage) runnerStateUpdate {
	return runnerStateUpdate{
		ChatID:            chatID,
		WorkerID:          payload.WorkerID,
		RunnerID:          payload.RunnerID,
		SnapshotVersion:   payload.SnapshotVersion,
		HistoryVersion:    payload.HistoryVersion,
		QueueVersion:      payload.QueueVersion,
		GenerationAttempt: payload.GenerationAttempt,
		Status:            database.ChatStatus(payload.Status),
		Archived:          payload.Archived,
	}
}

func (r *runner) processState(state runnerStateUpdate) {
	if state.SnapshotVersion <= r.lastSnapshotVersion {
		return
	}

	if !r.ownedByMe(state) {
		r.acceptState(state)
		r.cancelActiveTask()
		r.mgr.requestCleanup(r.ctx, r.rec.key)
		return
	}

	if r.activeGenerationClaims(state) {
		r.acceptState(state)
		return
	}

	changed := !r.hasAcceptedState ||
		r.latestState.HistoryVersion != state.HistoryVersion ||
		r.latestState.Status != state.Status ||
		r.latestState.Archived != state.Archived
	if !changed {
		r.acceptState(state)
		return
	}
	r.cancelActiveTask()
	r.spawnForState(state)
	r.acceptState(state)
}

func (r *runner) ownedByMe(state runnerStateUpdate) bool {
	return uuidPtrEqual(state.WorkerID, r.rec.workerID) && uuidPtrEqual(state.RunnerID, r.rec.key.RunnerID)
}

func (r *runner) activeGenerationClaims(state runnerStateUpdate) bool {
	if !r.activeTaskSet || state.Archived || state.Status != database.ChatStatusRunning {
		return false
	}
	active := r.tasks[r.activeTaskID]
	if active == nil || active.kind != taskKindGeneration || active.claimedHistory == nil {
		return false
	}
	return state.HistoryVersion <= active.claimedHistory.Load()
}

// handleTaskDone is the sole task-retirement path on the runner event loop.
func (r *runner) handleTaskDone(done taskDoneEvent) {
	delete(r.tasks, done.id)
	if !r.activeTaskSet || r.activeTaskID != done.id {
		return
	}
	r.activeTaskSet = false

	if done.kind != taskKindGeneration {
		return
	}
	r.reconcileAfterGenerationDone(done)
}

func (r *runner) reconcileAfterGenerationDone(done taskDoneEvent) {
	if done.hasCommitted && done.lastCommitted.SnapshotVersion > r.lastSnapshotVersion {
		r.acceptState(done.lastCommitted)
	}
	if !r.hasAcceptedState {
		return
	}
	if !r.ownedByMe(r.latestState) {
		r.mgr.requestCleanup(r.ctx, r.rec.key)
		return
	}
	if done.needsRefresh {
		for {
			if r.reconcileFail > 0 && !r.waitReconcileBackoff() {
				return
			}
			chat, err := r.opts.Store.GetChatByID(r.ctx, r.rec.key.ChatID)
			if err != nil {
				r.reconcileFail++
				if r.ctx.Err() == nil {
					r.opts.Logger.Warn(r.ctx, "chatworker reconcile after generation exit failed", slogError(err))
				}
				continue
			}
			r.reconcileFail = 0
			fresh := stateUpdateFromChat(chat)
			if fresh.SnapshotVersion > r.lastSnapshotVersion {
				r.acceptState(fresh)
			}
			if !r.ownedByMe(r.latestState) {
				r.mgr.requestCleanup(r.ctx, r.rec.key)
				return
			}
			if r.shouldRespawnAfterRefresh(done, r.latestState) {
				r.spawnForState(r.latestState)
			}
			return
		}
	}
	r.reconcileFail = 0
	if r.shouldRespawnAfterCleanExit(done, r.latestState) {
		r.spawnForState(r.latestState)
	}
}

func (r *runner) waitReconcileBackoff() bool {
	delay := r.opts.TaskRetryInitialBackoff
	if delay <= 0 {
		delay = defaultTaskRetryInitialBackoff
	}
	maxDelay := r.opts.TaskRetryMaxBackoff
	if maxDelay <= 0 {
		maxDelay = defaultTaskRetryMaxBackoff
	}
	for step := 1; step < r.reconcileFail && delay < maxDelay; step++ {
		delay *= 2
		if delay > maxDelay {
			delay = maxDelay
		}
	}
	timer := r.opts.Clock.NewTimer(delay, "chatworker", "runner-reconcile-backoff")
	defer timer.Stop()
	for {
		select {
		case state := <-r.rec.stateCh:
			r.processState(state)
			if r.activeTaskSet || !r.ownedByMe(r.latestState) {
				// A fresh pubsub/sync event already spawned a task or handed off
				// ownership, so no further DB refresh is needed.
				return false
			}
		case <-timer.C:
			return true
		case <-r.ctx.Done():
			return false
		}
	}
}

func (r *runner) shouldRespawnAfterRefresh(done taskDoneEvent, state runnerStateUpdate) bool {
	if !r.ownedByMe(state) || r.activeTaskSet {
		return false
	}
	if state.Archived || state.Status != database.ChatStatusRunning {
		return true
	}
	// Respawn when DB truth diverged from what the exited task started with
	// or the task had already claimed a higher version (e.g. rollback + reuse).
	// Avoid tight respawn loops if a synthetic expected exit left state unchanged.
	return state.SnapshotVersion != done.spawnState.SnapshotVersion ||
		state.HistoryVersion != done.spawnState.HistoryVersion ||
		state.GenerationAttempt != done.spawnState.GenerationAttempt ||
		done.maxClaimed > done.spawnState.HistoryVersion
}

func (r *runner) shouldRespawnAfterCleanExit(done taskDoneEvent, state runnerStateUpdate) bool {
	if !r.ownedByMe(state) || r.activeTaskSet {
		return false
	}
	if state.Archived || state.Status != database.ChatStatusRunning {
		return true
	}
	// Still running after clean exit: respawn when the task committed a
	// terminal promotion (FinishTurn promoted a queued message) or a newer
	// running state arrived concurrently.
	return state.HistoryVersion > done.spawnState.HistoryVersion ||
		(done.hasCommitted && state.SnapshotVersion > done.spawnState.SnapshotVersion)
}

func (r *runner) acceptState(state runnerStateUpdate) {
	r.hasAcceptedState = true
	r.latestState = state
	r.lastSnapshotVersion = state.SnapshotVersion
}

func (r *runner) spawnForState(state runnerStateUpdate) {
	if state.Archived {
		r.spawnTask(taskKindAbandon, state)
		return
	}
	switch state.Status {
	case database.ChatStatusRunning:
		r.spawnTask(taskKindGeneration, state)
	case database.ChatStatusInterrupting:
		r.spawnTask(taskKindInterrupt, state)
	case database.ChatStatusRequiresAction:
		r.spawnTask(taskKindRequiresActionTimeout, state)
	case database.ChatStatusWaiting, database.ChatStatusError, database.ChatStatusPaused:
		r.spawnTask(taskKindAbandon, state)
	default:
		r.spawnTask(taskKindAbandon, state)
	}
}

func (r *runner) spawnTask(kind taskKind, state runnerStateUpdate) {
	key := localWorkKey{historyVersion: state.HistoryVersion, status: state.Status}
	id := taskInstanceID(uuid.New())
	taskCtx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	var claimedHistory *atomic.Int64
	if kind == taskKindGeneration {
		claimedHistory = &atomic.Int64{}
		claimedHistory.Store(state.HistoryVersion)
	}
	r.tasks[id] = &taskRecord{
		kind:           kind,
		claimedHistory: claimedHistory,
		cancel:         cancel,
		done:           done,
	}
	r.activeTaskID = id
	r.activeTaskSet = true

	var (
		committedMu   sync.Mutex
		hasCommitted  bool
		lastCommitted runnerStateUpdate
	)
	input := chatWorkerTaskStartInput{
		TaskID:                   uuid.UUID(id),
		ChatID:                   r.rec.key.ChatID,
		WorkerID:                 r.rec.workerID,
		RunnerID:                 r.rec.key.RunnerID,
		HistoryVersion:           state.HistoryVersion,
		GenerationAttempt:        state.GenerationAttempt,
		Status:                   state.Status,
		RequiresActionDeadlineAt: state.RequiresActionDeadlineAt,
		ClaimedHistory:           claimedHistory,
		OnCommitted: func(u runnerStateUpdate) {
			committedMu.Lock()
			if !hasCommitted || u.SnapshotVersion > lastCommitted.SnapshotVersion {
				lastCommitted = u
				hasCommitted = true
			}
			committedMu.Unlock()
		},
		DebugTurn:    r.debugTurn,
		TurnSpan:     r.turnSpan,
		SessionStart: &r.sessionStart,
		StopNudges:   &r.stopNudges,
	}
	go r.runTask(taskCtx, id, kind, key, state, input, done, func() (runnerStateUpdate, bool) {
		committedMu.Lock()
		defer committedMu.Unlock()
		return lastCommitted, hasCommitted
	})
}

func (r *runner) runTask(
	ctx context.Context,
	id taskInstanceID,
	kind taskKind,
	key localWorkKey,
	spawnState runnerStateUpdate,
	input chatWorkerTaskStartInput,
	done chan<- struct{},
	getCommitted func() (runnerStateUpdate, bool),
) {
	var needsRefresh atomic.Bool
	defer func() {
		committed, ok := getCommitted()
		var maxClaimed int64
		if input.ClaimedHistory != nil {
			maxClaimed = input.ClaimedHistory.Load()
		}
		close(done)
		select {
		case r.taskDoneCh <- taskDoneEvent{
			id:            id,
			kind:          kind,
			needsRefresh:  needsRefresh.Load(),
			hasCommitted:  ok,
			lastCommitted: committed,
			spawnState:    spawnState,
			maxClaimed:    maxClaimed,
		}:
		case <-r.ctx.Done():
		}
	}()
	// Runs before close(done), after every stage the task started ended.
	defer input.TurnSpan.Release(input.TaskID)
	taskInfo := retryWrapperTaskInfo{
		ChatID:   input.ChatID,
		WorkerID: input.WorkerID,
		RunnerID: input.RunnerID,
	}
	err := runTaskWithRetry(ctx, r.opts.retryOptions(), kind, taskInfo, func(ctx context.Context) error {
		unlock, ok := r.localLocks.acquire(ctx, key)
		if !ok {
			return errors.Join(errTaskExpectedExit, xerrors.Errorf("runTask acquire local lock: %w", ctx.Err()))
		}
		defer unlock()
		if ctx.Err() != nil {
			return errors.Join(errTaskExpectedExit, xerrors.Errorf("runTask context canceled: %w", ctx.Err()))
		}

		var err error
		switch kind {
		case taskKindGeneration:
			err = r.opts.TaskStarter.StartGeneration(ctx, input)
		case taskKindInterrupt:
			err = r.opts.TaskStarter.StartInterrupt(ctx, input)
		case taskKindRequiresActionTimeout:
			err = r.opts.TaskStarter.StartRequiresActionTimeout(ctx, input)
		case taskKindAbandon:
			err = r.opts.TaskStarter.StartAbandon(ctx, input)
		default:
			return errors.Join(errTaskExpectedExit, xerrors.Errorf("unknown task kind %q", kind))
		}
		if kind == taskKindGeneration && err != nil && ctx.Err() == nil {
			// If the generation task already advanced past its spawn-time
			// HistoryVersion, retrying with the stale spawn-time input would
			// only hit fence mismatch. Return a non-retryable expected exit so
			// runTaskWithRetry exits immediately and handleTaskDone reconciles
			// once from DB truth with bounded backoff.
			if input.ClaimedHistory != nil && input.ClaimedHistory.Load() > input.HistoryVersion {
				needsRefresh.Store(true)
				return errTaskExpectedExit
			}
			if errors.Is(err, errTaskExpectedExit) && !errors.Is(err, errTaskRetryable) {
				needsRefresh.Store(true)
			}
		}
		return err
	})
	if err != nil && ctx.Err() == nil {
		r.opts.Logger.Warn(ctx, "chatworker task failed", slogError(err))
	}
}

func (r *runner) cancelActiveTask() {
	if !r.activeTaskSet {
		return
	}
	id := r.activeTaskID
	r.activeTaskSet = false
	if record := r.tasks[id]; record != nil {
		record.cancel()
	}
}

func (r *runner) waitForTasks() {
	for _, record := range r.tasks {
		<-record.done
	}
}

func (r *runner) closeDebugTurn() {
	if r.debugTurn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), debugFinalizeTimeout)
	defer cancel()
	r.debugTurn.Finalize(ctx)
}

func uuidPtrEqual(got *uuid.UUID, want uuid.UUID) bool {
	return got != nil && *got == want
}

type localLockSet struct {
	mu     sync.Mutex
	locked map[localWorkKey]chan struct{}
}

func newLocalLockSet() *localLockSet {
	return &localLockSet{locked: make(map[localWorkKey]chan struct{})}
}

func (l *localLockSet) acquire(ctx context.Context, key localWorkKey) (func(), bool) {
	for {
		l.mu.Lock()
		wait, ok := l.locked[key]
		if !ok {
			released := make(chan struct{})
			l.locked[key] = released
			l.mu.Unlock()
			return func() {
				l.mu.Lock()
				if l.locked[key] == released {
					delete(l.locked, key)
					close(released)
				}
				l.mu.Unlock()
			}, true
		}
		l.mu.Unlock()

		select {
		case <-wait:
		case <-ctx.Done():
			return nil, false
		}
	}
}
