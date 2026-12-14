package chattool

import (
	"context"
	"time"
)

type toolCallBudgetContextKey struct{}

// ToolCallBudget carries per-call durable timing metadata for a tool
// invocation.
type ToolCallBudget struct {
	// DispatchedAt is the call's original dispatch time mapped onto the
	// runner's local clock.
	DispatchedAt time.Time
	// RemainingWait is (deadline_at - headroom - db_now), floored at 0. Zero
	// means the declared wait has elapsed and the caller should perform a
	// single non-blocking check.
	RemainingWait time.Duration
	// HasWaitBudget is true only for tools whose budget equals their declared
	// wait duration plus headroom (process_output, wait_agent, acp_wait_agent).
	HasWaitBudget bool
}

// ClampWait returns timeout clamped to [0, b.RemainingWait] when b carries a
// wait budget, or timeout unchanged otherwise.
func (b ToolCallBudget) ClampWait(timeout time.Duration) time.Duration {
	if !b.HasWaitBudget {
		return timeout
	}
	return max(0, min(timeout, b.RemainingWait))
}

// WithToolCallBudget attaches durable tool-call budget metadata to ctx.
func WithToolCallBudget(ctx context.Context, budget ToolCallBudget) context.Context {
	return context.WithValue(ctx, toolCallBudgetContextKey{}, budget)
}

// ToolCallBudgetFromContext returns the durable tool-call budget metadata
// attached to ctx, if any.
func ToolCallBudgetFromContext(ctx context.Context) (ToolCallBudget, bool) {
	if ctx == nil {
		return ToolCallBudget{}, false
	}
	budget, ok := ctx.Value(toolCallBudgetContextKey{}).(ToolCallBudget)
	return budget, ok
}
