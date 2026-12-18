package chatd

import (
	"context"
	"errors"
	"sync"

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
	chatID         uuid.UUID
	kind           taskKind
	historyVersion int64
	status         database.ChatStatus
}

// stepGrant delivers a cancellable step context and attempt metadata from the
// runner loop to the active generation goroutine. A nil ctx declines
// continuation and tells the goroutine to exit and close its turn setup.
type stepGrant struct {
	ctx     context.Context
	attempt int64
}

type stepAdvance struct {
	state    runnerStateUpdate
	wantNext bool
	reply    chan stepGrant
}

// stepResult records confirmed progress from one StartGeneration invocation.
// committed is nonzero only after a database transaction has durably committed.
// wantNext requests another step in the same generation goroutine when the
// runner's latest runnable state still matches committed (or the current
// history version when committed is zero). attempt carries the generation
// attempt recorded by a model retry, or zero.
type stepResult struct {
	committed database.Chat
	wantNext  bool
	attempt   int64
}

// generationTurn is private to one generation goroutine and persists across
// the steps of its turn. committed tracks the latest durably committed row for
// the in-flight step so a post-commit panic never loses confirmed progress.
type generationTurn struct {
	setup          *turnSetup
	checkedDeleted bool
	committed      database.Chat
	wantNext       bool
}

func (t *generationTurn) closeSetup(logger slog.Logger, chatID uuid.UUID) {
	if t == nil || t.setup == nil {
		return
	}
	old := t.setup
	t.setup = nil
	if err := executeTaskSafely(context.Background(), func(context.Context) error {
		old.Close()
		return nil
	}); err != nil {
		logger.Warn(context.Background(), "chatworker turn setup cleanup panicked",
			slog.F("chat_id", chatID),
			slogError(err),
		)
	}
}

type taskRecord struct {
	kind   taskKind
	cancel context.CancelFunc
	done   <-chan struct{}

	// Generation-only fields owned exclusively by runner.run.
	parent               context.Context
	stopStep             context.CancelFunc
	issuedHistoryVersion int64
	next                 chan stepAdvance
}

func (rec *taskRecord) issueStep(state runnerStateUpdate) stepGrant {
	if rec.stopStep != nil {
		rec.stopStep()
	}
	ctx, cancel := context.WithCancel(rec.parent)
	rec.issuedHistoryVersion = state.HistoryVersion
	rec.stopStep = cancel
	return stepGrant{
		ctx:     ctx,
		attempt: state.GenerationAttempt,
	}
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
	debugTurn     *runnerDebugTurn
	turnSpan      *runnerTurnSpan
	sessionStart  sessionStartTracker
	stopNudges    stopNudgeTracker
}

func newRunner(ctx context.Context, mgr *runnerManager, rec *runnerRecord, opts chatWorkerOptions) *runner {
	return &runner{
		ctx:       ctx,
		mgr:       mgr,
		rec:       rec,
		opts:      opts,
		tasks:     make(map[taskInstanceID]*taskRecord),
		debugTurn: newRunnerDebugTurn(opts.Logger),
		turnSpan:  newRunnerTurnSpan(mgr.server.stages, rec.takenOver),
	}
}

func (r *runner) run() {
	if !r.bootstrap() {
		return
	}
	for {
		activeGen := r.activeGeneration()
		var (
			nextCh <-chan stepAdvance
			doneCh <-chan struct{}
		)
		if activeGen != nil {
			nextCh = activeGen.next
			doneCh = activeGen.done
		}
		select {
		case state := <-r.rec.stateCh:
			r.processState(state)
		case req := <-nextCh:
			r.handleGenerationAdvance(activeGen, req)
		case <-doneCh:
			r.handleGenerationDone(activeGen)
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

func (r *runner) activeGeneration() *taskRecord {
	if !r.activeTaskSet {
		return nil
	}
	rec := r.tasks[r.activeTaskID]
	if rec == nil || rec.kind != taskKindGeneration {
		return nil
	}
	return rec
}

func (r *runner) owned(state runnerStateUpdate) bool {
	return uuidPtrEqual(state.WorkerID, r.rec.workerID) && uuidPtrEqual(state.RunnerID, r.rec.key.RunnerID)
}

func (r *runner) runnable(state runnerStateUpdate) bool {
	return r.ctx.Err() == nil && r.owned(state) && !state.Archived && state.Status == database.ChatStatusRunning
}

func (r *runner) processState(state runnerStateUpdate) {
	if state.SnapshotVersion < r.lastSnapshotVersion {
		return
	}
	if state.SnapshotVersion == r.lastSnapshotVersion {
		// Authoritative database sync can recover an idle runner whose active
		// generation exited unexpectedly without advancing SnapshotVersion.
		if state.authoritative && !r.activeTaskSet && r.runnable(state) {
			r.spawnForState(state)
		}
		return
	}

	r.removeFinishedTasks()

	if !r.owned(state) {
		r.cancelActiveTask()
		r.acceptState(state)
		r.mgr.requestCleanup(r.ctx, r.rec.key)
		return
	}

	prevHasState := r.hasAcceptedState
	prevState := r.latestState
	r.acceptState(state)

	changed := !prevHasState ||
		prevState.HistoryVersion != state.HistoryVersion ||
		prevState.Status != state.Status ||
		prevState.Archived != state.Archived

	if r.runnable(state) {
		if activeGen := r.activeGeneration(); activeGen != nil {
			// Cancel only the active step child context so the goroutine stops
			// work fenced to activeGen.issuedHistoryVersion. It will either
			// advance via nextCh if it already committed state.HistoryVersion,
			// or exit and trigger handleGenerationDone to spawn a cold
			// replacement.
			if activeGen.issuedHistoryVersion != state.HistoryVersion && activeGen.stopStep != nil {
				activeGen.stopStep()
			}
			return
		}
		if !changed && !state.authoritative {
			return
		}
		r.cancelActiveTask()
		r.spawnForState(state)
		return
	}

	if !changed {
		return
	}
	r.cancelActiveTask()
	r.spawnForState(state)
}

func (r *runner) handleGenerationAdvance(activeGen *taskRecord, req stepAdvance) {
	// Apply the committed row now; its pubsub hint may be late or dropped.
	if req.state.SnapshotVersion > r.lastSnapshotVersion {
		r.processState(req.state)
	}
	var grant stepGrant
	if req.wantNext &&
		r.activeGeneration() == activeGen &&
		r.runnable(r.latestState) &&
		r.latestState.HistoryVersion == req.state.HistoryVersion {
		grant = activeGen.issueStep(r.latestState)
	}
	req.reply <- grant
}

func (r *runner) handleGenerationDone(activeGen *taskRecord) {
	if activeGen.stopStep != nil {
		activeGen.stopStep()
	}
	activeGen.cancel()
	delete(r.tasks, r.activeTaskID)
	r.activeTaskSet = false
	if r.hasAcceptedState && r.runnable(r.latestState) && r.latestState.HistoryVersion != activeGen.issuedHistoryVersion {
		r.spawnForState(r.latestState)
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
	id := taskInstanceID(uuid.New())
	taskCtx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	rec := &taskRecord{
		kind:   kind,
		cancel: cancel,
		done:   done,
	}
	r.tasks[id] = rec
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
	}
	if kind == taskKindGeneration {
		rec.parent = taskCtx
		rec.next = make(chan stepAdvance)
		first := rec.issueStep(state)
		go r.runGeneration(taskCtx, first, rec.next, input, done)
		return
	}
	key := localWorkKey{
		chatID:         r.rec.key.ChatID,
		kind:           kind,
		historyVersion: state.HistoryVersion,
		status:         state.Status,
	}
	go r.runTask(taskCtx, kind, key, input, done)
}

func (r *runner) runGeneration(
	parent context.Context,
	grant stepGrant,
	nextCh chan<- stepAdvance,
	input chatWorkerTaskStartInput,
	done chan<- struct{},
) {
	defer close(done)
	// Runs before close(done), after every stage the task started ended.
	defer input.TurnSpan.Release(input.TaskID)
	defer func() {
		if recovered := recover(); recovered != nil {
			r.opts.Logger.Warn(parent, "chatworker generation task panicked",
				slog.F("chat_id", input.ChatID),
				slog.F("worker_id", input.WorkerID),
				slog.F("runner_id", input.RunnerID),
				slog.F("panic", recovered),
			)
		}
	}()

	var turn generationTurn
	// Close setup after releasing the local generation lock so a replacement
	// started while this goroutine is draining (for example after an interrupt,
	// abandon, or runner handoff) is not blocked by slow teardown.
	defer turn.closeSetup(r.opts.Logger, input.ChatID)

	lockKey := localWorkKey{chatID: input.ChatID, kind: taskKindGeneration}
	unlock, ok := r.mgr.localLocks.acquire(grant.ctx, lockKey)
	if !ok {
		return
	}
	defer unlock()

	input.generation = &turn
	if input.TurnID == uuid.Nil {
		input.TurnID = uuid.New()
	}
	taskInfo := retryWrapperTaskInfo{
		ChatID:   input.ChatID,
		WorkerID: input.WorkerID,
		RunnerID: input.RunnerID,
	}

	for grant.ctx.Err() == nil {
		input.GenerationAttempt = grant.attempt
		var out stepResult
		err := runTaskWithRetry(grant.ctx, r.opts.retryOptions(), taskKindGeneration, taskInfo, func(ctx context.Context) error {
			if ctx.Err() != nil {
				return errors.Join(errTaskExpectedExit, xerrors.Errorf("runGeneration context canceled: %w", ctx.Err()))
			}
			out = stepResult{}
			turn.committed = database.Chat{}
			turn.wantNext = false
			stepErr := executeTaskSafely(ctx, func(ctx context.Context) error {
				var startErr error
				out, startErr = r.opts.TaskStarter.StartGeneration(ctx, input)
				return startErr
			})
			if out.committed.ID == uuid.Nil && turn.committed.ID != uuid.Nil {
				out.committed = turn.committed
				out.wantNext = turn.wantNext
			}
			if stepErr != nil {
				turn.closeSetup(r.opts.Logger, input.ChatID)
				if out.committed.ID == uuid.Nil {
					out.wantNext = false
					return stepErr
				}
				// Progress already committed durably; never replay the old
				// history version on a post-commit side-effect error or panic.
				r.opts.Logger.Warn(parent, "chatworker post-commit generation step error",
					slog.F("chat_id", input.ChatID),
					slog.F("history_version", out.committed.HistoryVersion),
					slogError(stepErr),
				)
				return nil
			}
			return nil
		})
		if err != nil && grant.ctx.Err() == nil {
			r.opts.Logger.Warn(parent, "chatworker generation step failed",
				slog.F("chat_id", input.ChatID),
				slog.F("history_version", input.HistoryVersion),
				slogError(err),
			)
		}

		if parent.Err() != nil {
			return
		}
		if out.committed.ID != uuid.Nil {
			// Report every commit, continuing or not, so the runner never waits
			// on pubsub or RunnerSyncInterval.
			req := stepAdvance{
				state:    stateUpdateFromChat(out.committed),
				wantNext: out.wantNext,
				reply:    make(chan stepGrant, 1),
			}
			select {
			case nextCh <- req:
			case <-parent.Done():
				return
			}
			select {
			case grant = <-req.reply:
			case <-parent.Done():
				return
			}
			if !out.wantNext || grant.ctx == nil {
				return
			}
			input.HistoryVersion = out.committed.HistoryVersion
			continue
		}
		if !out.wantNext {
			return
		}
		// Deliberate same-history reload (for example model retry or a
		// no-message session_start hook): keep the current grant if live.
		if out.attempt > 0 {
			grant.attempt = out.attempt
		}
	}
}

func (r *runner) runTask(
	ctx context.Context,
	kind taskKind,
	key localWorkKey,
	input chatWorkerTaskStartInput,
	done chan<- struct{},
) {
	defer close(done)
	// Runs before close(done), after every stage the task started ended.
	defer input.TurnSpan.Release(input.TaskID)
	taskInfo := retryWrapperTaskInfo{
		ChatID:   input.ChatID,
		WorkerID: input.WorkerID,
		RunnerID: input.RunnerID,
	}
	err := runTaskWithRetry(ctx, r.opts.retryOptions(), kind, taskInfo, func(ctx context.Context) error {
		unlock, ok := r.mgr.localLocks.acquire(ctx, key)
		if !ok {
			return errors.Join(errTaskExpectedExit, xerrors.Errorf("runTask acquire local lock: %w", ctx.Err()))
		}
		defer unlock()
		if ctx.Err() != nil {
			return errors.Join(errTaskExpectedExit, xerrors.Errorf("runTask context canceled: %w", ctx.Err()))
		}

		switch kind {
		case taskKindInterrupt:
			return r.opts.TaskStarter.StartInterrupt(ctx, input)
		case taskKindRequiresActionTimeout:
			return r.opts.TaskStarter.StartRequiresActionTimeout(ctx, input)
		case taskKindAbandon:
			return r.opts.TaskStarter.StartAbandon(ctx, input)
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
		if record.stopStep != nil {
			record.stopStep()
		}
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

func (r *runner) removeFinishedTasks() {
	for id, record := range r.tasks {
		// Leave the active generation for handleGenerationDone so pending
		// running history replacements are never dropped during reaping.
		if r.activeTaskSet && r.activeTaskID == id && record.kind == taskKindGeneration {
			continue
		}
		select {
		case <-record.done:
			delete(r.tasks, id)
			if r.activeTaskSet && r.activeTaskID == id {
				r.activeTaskSet = false
			}
		default:
		}
	}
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
