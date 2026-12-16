package chatd

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
)

type runnerDebugTurn struct {
	logger slog.Logger

	mu sync.Mutex

	runContext  chatdebug.RunContext
	seedSummary map[string]any
	service     *chatdebug.Service

	// pendingChat and pendingDebug hold the run inputs from the latest
	// error-only Ensure, so the first recorded error can create the run.
	pendingChat  database.Chat
	pendingDebug *generationDebug

	created   bool
	disabled  bool
	finalized bool

	status    chatdebug.Status
	statusSet bool
}

func newRunnerDebugTurn(logger slog.Logger) *runnerDebugTurn {
	return &runnerDebugTurn{
		logger: logger,
	}
}

func (d *runnerDebugTurn) Ensure(
	ctx context.Context,
	chat database.Chat,
	debug *generationDebug,
) context.Context {
	if d == nil {
		return ctx
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ensureLocked(ctx, chat, debug)
}

func (d *runnerDebugTurn) ensureLocked(
	ctx context.Context,
	chat database.Chat,
	debug *generationDebug,
) context.Context {
	// Check finalized/disabled before created: once the turn is
	// finalized, new contexts must not be attributed to the
	// finalized run, even if it was created earlier.
	if d.disabled || d.finalized {
		return ctx
	}
	// Error-only contexts never carry the run, so callers that branch on
	// RunFromContext, such as compaction, do not record full child runs.
	errorsOnly := debug != nil && !debug.FullRecording
	if d.created {
		if errorsOnly {
			return chatdebug.WithErrorRunEnsurer(ctx, d.ensureErrorRun)
		}
		return d.contextLocked(ctx)
	}
	if debug == nil || debug.Service == nil ||
		chat.ID == uuid.Nil || debug.TriggerMessageID == 0 {
		d.disabled = true
		return ctx
	}
	if errorsOnly {
		// Defer the run until a model call fails, so error-only turns
		// that succeed leave no debug rows.
		d.pendingChat = chat
		d.pendingDebug = debug
		return chatdebug.WithErrorRunEnsurer(ctx, d.ensureErrorRun)
	}
	if !d.beginRunLocked(ctx, chat, debug) {
		return ctx
	}
	return d.contextLocked(ctx)
}

// ensureErrorRun creates the run for an error-only turn on its first
// recorded error and returns it.
func (d *runnerDebugTurn) ensureErrorRun(ctx context.Context) (*chatdebug.RunContext, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.disabled || d.finalized {
		return nil, false
	}
	if !d.created && (d.pendingDebug == nil || !d.beginRunLocked(ctx, d.pendingChat, d.pendingDebug)) {
		return nil, false
	}
	runContext := d.runContext
	return &runContext, true
}

// beginRunLocked creates the turn's debug run. It disables the turn when
// creation fails.
func (d *runnerDebugTurn) beginRunLocked(
	ctx context.Context,
	chat database.Chat,
	debug *generationDebug,
) bool {
	seedSummary := chatdebug.SeedSummary(
		chatdebug.TruncateLabel(debug.TriggerLabel, chatdebug.MaxLabelLength),
	)
	// Carry per-server MCP connect outcomes (and their dropped
	// count) stashed by RecordMCPConnectSummaries before the run
	// existed, so slow or failing servers appear in the run instead
	// of as a silent gap before the first step. Seeded keys survive
	// FinalizeRun's summary aggregation.
	for key, stashed := range d.seedSummary {
		if seedSummary == nil {
			seedSummary = make(map[string]any, len(d.seedSummary))
		}
		seedSummary[key] = stashed
	}
	rootChatID := uuid.Nil
	if chat.RootChatID.Valid {
		rootChatID = chat.RootChatID.UUID
	}
	parentChatID := uuid.Nil
	if chat.ParentChatID.Valid {
		parentChatID = chat.ParentChatID.UUID
	}

	runContext, ok := debug.Service.BeginRun(ctx, chatdebug.CreateRunParams{
		ChatID:              chat.ID,
		RootChatID:          rootChatID,
		ParentChatID:        parentChatID,
		ModelConfigID:       debug.ModelConfig.ID,
		TriggerMessageID:    debug.TriggerMessageID,
		HistoryTipMessageID: debug.HistoryTipMessageID,
		Kind:                chatdebug.KindChatTurn,
		Status:              chatdebug.StatusInProgress,
		Provider:            debug.Provider,
		Model:               debug.Model,
		Summary:             seedSummary,
	})
	if !ok {
		d.disabled = true
		return false
	}

	d.service = debug.Service
	d.runContext = runContext
	d.seedSummary = seedSummary
	d.created = true
	d.pendingDebug = nil
	return true
}

func (d *runnerDebugTurn) Context(ctx context.Context) context.Context {
	if d == nil {
		return ctx
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.contextLocked(ctx)
}

// RecordMCPConnectSummaries merges one preparation's per-server MCP
// connect outcomes into the mcp_connect summary key, creating the
// debug run if it does not exist yet. Preparation invokes it as soon
// as its MCP connect phase completes, so every attempt is recorded:
// preparations that fail after connecting, decision errors, and
// actions that never reach Ensure (local tool execution,
// requires-action, turn finishing). Creating the run here matters
// when the first preparation connects and then fails: no model or
// compaction action ever runs Ensure, and Finalize discards the
// stash of a never-created run.
func (d *runnerDebugTurn) RecordMCPConnectSummaries(
	ctx context.Context,
	chat database.Chat,
	debug *generationDebug,
	summaries []mcpclient.ConnectSummary,
) {
	if d == nil || len(summaries) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.disabled || d.finalized {
		return
	}
	// Merge before ensuring so the outcomes ride the seed summary
	// when this call is the one that creates the run.
	d.mergeMCPConnectSummariesLocked(summaries)
	d.ensureLocked(ctx, chat, debug)
}

// maxMCPConnectSummaryEntries bounds the retained per-preparation MCP
// connect outcomes. A turn may run up to 1,200 generation steps, each
// reconnecting to every selected server, so unbounded retention could
// grow one run summary to megabytes of database and API payload. The
// newest entries win because the tail of the history is what shows a
// server that degraded mid-turn; the mcp_connect_dropped count keeps
// the truncation visible.
const maxMCPConnectSummaryEntries = 100

// mergeMCPConnectSummariesLocked appends a preparation's per-server
// MCP connect outcomes to the mcp_connect summary key. chatd
// reconnects to every configured MCP server on each generation step
// while the run is created only once, so without this merge only
// one preparation's outcomes would survive to the finalized run and
// a server that degrades mid-turn would still be reported as
// connected.
func (d *runnerDebugTurn) mergeMCPConnectSummariesLocked(summaries []mcpclient.ConnectSummary) {
	if len(summaries) == 0 {
		return
	}
	if d.seedSummary == nil {
		d.seedSummary = make(map[string]any, 1)
	}
	existing, _ := d.seedSummary["mcp_connect"].([]mcpclient.ConnectSummary)
	existing = append(existing, summaries...)
	if over := len(existing) - maxMCPConnectSummaryEntries; over > 0 {
		existing = existing[over:]
		dropped, _ := d.seedSummary["mcp_connect_dropped"].(int)
		d.seedSummary["mcp_connect_dropped"] = dropped + over
	}
	d.seedSummary["mcp_connect"] = existing
}

func (d *runnerDebugTurn) contextLocked(ctx context.Context) context.Context {
	if !d.created || d.runContext.RunID == uuid.Nil {
		return ctx
	}
	runContext := d.runContext
	ctx = chatdebug.ContextWithRun(ctx, &runContext)
	// Error-only model calls record into the existing run.
	return chatdebug.WithErrorRunEnsurer(ctx, d.ensureErrorRun)
}

func (d *runnerDebugTurn) RecordOutcome(status chatdebug.Status) {
	if d == nil || debugTurnOutcomePriority(status) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.finalized {
		return
	}
	if !d.statusSet || debugTurnOutcomePriority(status) > debugTurnOutcomePriority(d.status) {
		d.status = status
		d.statusSet = true
	}
}

func (d *runnerDebugTurn) Finalize(ctx context.Context) {
	if d == nil {
		return
	}

	d.mu.Lock()
	if d.finalized {
		d.mu.Unlock()
		return
	}
	d.finalized = true
	if !d.created || d.service == nil || d.runContext.RunID == uuid.Nil {
		d.mu.Unlock()
		return
	}
	service := d.service
	runContext := d.runContext
	seedSummary := d.seedSummary
	status := chatdebug.StatusInterrupted
	if d.statusSet {
		status = d.status
	}
	logger := d.logger
	d.mu.Unlock()

	if finalizeErr := service.FinalizeRun(ctx, chatdebug.FinalizeRunParams{
		RunID:       runContext.RunID,
		ChatID:      runContext.ChatID,
		Status:      status,
		SeedSummary: seedSummary,
	}); finalizeErr != nil {
		logger.Warn(ctx, "failed to finalize chat debug run",
			slog.F("chat_id", runContext.ChatID),
			slog.F("run_id", runContext.RunID),
			slog.Error(finalizeErr),
		)
	}
}

func debugTurnOutcomePriority(status chatdebug.Status) int {
	switch status {
	case chatdebug.StatusCompleted:
		return 1
	case chatdebug.StatusInterrupted:
		return 2
	case chatdebug.StatusError:
		return 3
	default:
		return 0
	}
}
