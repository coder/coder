package chatd

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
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
	cancel          context.CancelFunc
	done            <-chan struct{}
	claimed         *atomic.Int64 // non-nil only for taskKindGeneration
	spawnedHistory  int64
	spawnedStatus   database.ChatStatus
	spawnedArchived bool
}

type taskDoneEvent struct {
	id            taskInstanceID
	lastCommitted *runnerStateUpdate
	needsRespawn  bool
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
		taskDoneCh: make(chan taskDoneEvent, defaultStateChannelSize),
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

	if !uuidPtrEqual(state.WorkerID, r.rec.workerID) || !uuidPtrEqual(state.RunnerID, r.rec.key.RunnerID) {
		r.acceptState(state)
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

// activeGenerationClaims reports whether the active generation task's
// speculative ClaimedHistory watermark covers state while the chat stays
// unarchived and running, so the runner keeps it alive across its own step
// commits. Because ClaimedHistory is written inside the locked Update callback
// before commit, DB fences and post-exit reconciliation remain authoritative
// if a tx rolls back or another writer races at the same SnapshotVersion.
func (r *runner) activeGenerationClaims(state runnerStateUpdate) bool {
	if !r.activeTaskSet || state.Archived || state.Status != database.ChatStatusRunning {
		return false
	}
	active := r.tasks[r.activeTaskID]
	return active != nil && active.claimed != nil && state.HistoryVersion <= active.claimed.Load()
}

func (r *runner) handleTaskDone(done taskDoneEvent) {
	record := r.tasks[done.id]
	delete(r.tasks, done.id)
	if !r.activeTaskSet || r.activeTaskID != done.id {
		return
	}
	r.activeTaskSet = false

	if done.lastCommitted != nil && done.lastCommitted.SnapshotVersion > r.lastSnapshotVersion {
		r.acceptState(*done.lastCommitted)
	}
	if !r.hasAcceptedState {
		return
	}
	state := r.latestState
	if !uuidPtrEqual(state.WorkerID, r.rec.workerID) || !uuidPtrEqual(state.RunnerID, r.rec.key.RunnerID) {
		r.mgr.requestCleanup(r.ctx, r.rec.key)
		return
	}
	// Spawn the next task whenever the active state moved away from what
	// the exited task was spawned for (or the task exited after advancing
	// past its spawn-time HistoryVersion) so the chat is never stranded.
	if done.needsRespawn ||
		record == nil ||
		state.HistoryVersion != record.spawnedHistory ||
		state.Status != record.spawnedStatus ||
		state.Archived != record.spawnedArchived {
		r.spawnForState(state)
	}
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
	var claimed *atomic.Int64
	if kind == taskKindGeneration {
		claimed = &atomic.Int64{}
		claimed.Store(state.HistoryVersion)
	}
	r.tasks[id] = &taskRecord{
		cancel:          cancel,
		done:            done,
		claimed:         claimed,
		spawnedHistory:  state.HistoryVersion,
		spawnedStatus:   state.Status,
		spawnedArchived: state.Archived,
	}
	r.activeTaskID = id
	r.activeTaskSet = true

	input := chatWorkerTaskStartInput{
		TaskID:                   uuid.UUID(id),
		ChatID:                   r.rec.key.ChatID,
		WorkerID:                 r.rec.workerID,
		RunnerID:                 r.rec.key.RunnerID,
		HistoryVersion:           state.HistoryVersion,
		GenerationAttempt:        state.GenerationAttempt,
		Status:                   state.Status,
		RequiresActionDeadlineAt: state.RequiresActionDeadlineAt,
		DebugTurn:                r.debugTurn,
		TurnSpan:                 r.turnSpan,
		SessionStart:             &r.sessionStart,
		StopNudges:               &r.stopNudges,
		ClaimedHistory:           claimed,
	}
	go r.runTask(taskCtx, id, kind, key, input, done)
}

func (r *runner) runTask(
	ctx context.Context,
	id taskInstanceID,
	kind taskKind,
	key localWorkKey,
	input chatWorkerTaskStartInput,
	done chan<- struct{},
) {
	var (
		lastCommitted *runnerStateUpdate
		needsRespawn  bool
	)
	input.RecordCommitted = func(chat database.Chat) {
		update := stateUpdateFromChat(chat)
		if lastCommitted == nil || update.SnapshotVersion > lastCommitted.SnapshotVersion {
			lastCommitted = &update
		}
	}
	defer func() {
		// Release the turn span before signaling task completion so every
		// stage this task started has ended.
		input.TurnSpan.Release(input.TaskID)
		close(done)
		ev := taskDoneEvent{
			id:            id,
			lastCommitted: lastCommitted,
			needsRespawn:  needsRespawn,
		}
		select {
		case r.taskDoneCh <- ev:
		case <-r.ctx.Done():
		}
	}()
	taskInfo := retryWrapperTaskInfo{
		ChatID:   input.ChatID,
		WorkerID: input.WorkerID,
		RunnerID: input.RunnerID,
	}
	err := runTaskWithRetry(ctx, r.opts.retryOptions(), kind, taskInfo, func(attemptCtx context.Context) error {
		unlock, ok := r.localLocks.acquire(attemptCtx, key)
		if !ok {
			return errors.Join(errTaskExpectedExit, xerrors.Errorf("runTask acquire local lock: %w", attemptCtx.Err()))
		}
		defer unlock()
		if attemptCtx.Err() != nil {
			return errors.Join(errTaskExpectedExit, xerrors.Errorf("runTask context canceled: %w", attemptCtx.Err()))
		}

		switch kind {
		case taskKindGeneration:
			genErr := r.opts.TaskStarter.StartGeneration(attemptCtx, input)
			if genErr != nil && input.ClaimedHistory != nil && input.ClaimedHistory.Load() > input.HistoryVersion {
				// The task already advanced past its spawn-time HistoryVersion,
				// so retrying with the stale input.HistoryVersion would fail
				// the fence check. Log unexpected failures, reconcile once on
				// the task goroutine (never on the runner event loop), and
				// return bare errTaskExpectedExit so runTaskWithRetry exits
				// cleanly instead of retrying.
				if !errors.Is(genErr, errTaskExpectedExit) && ctx.Err() == nil {
					r.opts.Logger.Warn(ctx, "chatworker generation exited after advancing history",
						slog.F("chat_id", input.ChatID),
						slog.F("worker_id", input.WorkerID),
						slog.F("runner_id", input.RunnerID),
						slogError(genErr),
					)
				}
				if ctx.Err() == nil {
					if fresh, readErr := r.opts.Store.GetChatByID(ctx, input.ChatID); readErr == nil {
						input.recordCommittedChat(fresh)
					} else if ctx.Err() == nil {
						r.opts.Logger.Warn(ctx, "chatworker generation post-exit reconcile failed",
							slog.F("chat_id", input.ChatID),
							slog.F("worker_id", input.WorkerID),
							slog.F("runner_id", input.RunnerID),
							slogError(readErr),
						)
					}
				}
				needsRespawn = true
				return errTaskExpectedExit
			}
			return genErr
		case taskKindInterrupt:
			return r.opts.TaskStarter.StartInterrupt(attemptCtx, input)
		case taskKindRequiresActionTimeout:
			return r.opts.TaskStarter.StartRequiresActionTimeout(attemptCtx, input)
		case taskKindAbandon:
			return r.opts.TaskStarter.StartAbandon(attemptCtx, input)
		default:
			return errors.Join(errTaskExpectedExit, xerrors.Errorf("unknown task kind %q", kind))
		}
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
