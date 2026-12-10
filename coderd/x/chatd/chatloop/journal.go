package chatloop

import (
	"context"
	"encoding/json"
	"time"

	"charm.land/fantasy"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
)

// ErrToolBudgetExceeded is the context cause attached when a tool call's
// durable budget expires.
var ErrToolBudgetExceeded = xerrors.New("tool call budget exceeded")

// ErrJournalFenceLost marks errors indicating this runner lost ownership of
// the chat or history version and must cancel remaining in-flight siblings.
var ErrJournalFenceLost = xerrors.New("tool call journal fence lost")

// JournalBeginAction selects how a tool batch proceeds for a single tool call.
type JournalBeginAction uint8

const (
	// JournalActionSkip executes the tool normally without journaling.
	JournalActionSkip JournalBeginAction = iota
	// JournalActionRun executes the tool with the returned context and
	// deadline, then reports completion via Finish.
	JournalActionRun
	// JournalActionReplay uses the persisted result without running the tool
	// or re-truncating.
	JournalActionReplay
)

// JournalBeginInput is passed to ToolCallJournal.Begin before a tool runs.
type JournalBeginInput struct {
	Call      fantasy.ToolCallContent
	Tool      fantasy.AgentTool // nil when tool is missing or inactive
	Active    bool              // false when tool is inactive or missing
	StartedAt time.Time
}

// JournalBeginResult is returned by ToolCallJournal.Begin.
type JournalBeginResult struct {
	Action JournalBeginAction
	// CallContext, when non-nil for JournalActionRun, replaces the context
	// passed to tool.Run.
	CallContext context.Context
	// LocalDeadline, when non-zero for JournalActionRun, cancels the call
	// context with ErrToolBudgetExceeded when reached.
	LocalDeadline time.Time
	// StartedAt is the call's durable start timestamp (runner clock).
	StartedAt time.Time
	// CompletedAt is the call's durable completion timestamp on replay.
	CompletedAt time.Time
	// Record holds the persisted outcome when Action == JournalActionReplay.
	Record chatprompt.ToolCallRecord
	// DecodeError is set when Action == JournalActionReplay and the persisted
	// record could not be decoded (e.g., unknown future version).
	DecodeError error
	// Unbilled marks a replayed result that never executed on this attempt
	// (e.g., expired on resume with completed_at = NULL) so it bills 0ms.
	Unbilled bool
}

// JournalFinishInput is passed to ToolCallJournal.Finish after a tool call
// returns from tool.Run.
type JournalFinishInput struct {
	Call          fantasy.ToolCallContent
	Response      fantasy.ToolResponse
	RunErr        error
	TaskCtxErr    error
	BudgetExpired bool
	CompletedAt   time.Time
	// Normalize normalizes Response (truncation, media validation, provider
	// metadata) on demand only when Finish decides to persist the response.
	Normalize func(fantasy.ToolResponse) (fantasy.ToolResponse, json.RawMessage)
}

// JournalFinishResult is returned by ToolCallJournal.Finish.
type JournalFinishResult struct {
	// SkipResult is true when Finish left the row dispatched (e.g. a direct Go
	// error while contexts are alive) so chatloop handles RunErr directly.
	SkipResult  bool
	Record      chatprompt.ToolCallRecord
	DecodeError error
	StartedAt   time.Time
	CompletedAt time.Time
	// Unbilled marks a result that never executed (completed_at = NULL) so it
	// bills 0ms.
	Unbilled bool
}

// ToolCallJournal is the persistence seam for durable local tool-call
// execution. Errors wrapping ErrJournalFenceLost abort in-flight siblings;
// other non-nil errors fail the batch without canceling in-flight siblings so
// they can still journal their receipts.
type ToolCallJournal interface {
	Begin(ctx context.Context, input JournalBeginInput) (JournalBeginResult, error)
	Finish(ctx context.Context, input JournalFinishInput) (JournalFinishResult, error)
}
