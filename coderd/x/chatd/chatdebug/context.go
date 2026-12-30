package chatdebug

import (
	"context"
	"sync"
)

type (
	runContextKey      struct{}
	errorRunEnsurerKey struct{}
	reuseStepKey       struct{}
	reuseHolder        struct {
		mu     sync.Mutex
		handle *stepHandle
	}
)

// ContextWithRun stores rc in ctx.
func ContextWithRun(ctx context.Context, rc *RunContext) context.Context {
	if rc == nil {
		panic("chatdebug: nil RunContext")
	}
	return context.WithValue(ctx, runContextKey{}, rc)
}

// RunFromContext returns the debug run context stored in ctx.
func RunFromContext(ctx context.Context) (*RunContext, bool) {
	rc, ok := ctx.Value(runContextKey{}).(*RunContext)
	if !ok {
		return nil, false
	}
	return rc, true
}

// ErrorRunEnsurer returns the run that error-only recording attaches failed
// steps to, creating it on first use. It reports false when no run is
// available.
type ErrorRunEnsurer func(ctx context.Context) (*RunContext, bool)

// WithErrorRunEnsurer marks ctx for error-only recording. Wrapped model calls
// that lack full recording record unexpected failures into the run that
// ensure returns.
func WithErrorRunEnsurer(ctx context.Context, ensure ErrorRunEnsurer) context.Context {
	if ensure == nil {
		panic("chatdebug: nil ErrorRunEnsurer")
	}
	return context.WithValue(ctx, errorRunEnsurerKey{}, ensure)
}

func errorRunEnsurerFromContext(ctx context.Context) (ErrorRunEnsurer, bool) {
	ensure, ok := ctx.Value(errorRunEnsurerKey{}).(ErrorRunEnsurer)
	return ensure, ok
}

// ReuseStep marks ctx so wrapped model calls under it share one debug step.
func ReuseStep(ctx context.Context) context.Context {
	if holder, ok := reuseHolderFromContext(ctx); ok {
		return context.WithValue(ctx, reuseStepKey{}, holder)
	}
	return context.WithValue(ctx, reuseStepKey{}, &reuseHolder{})
}

func reuseHolderFromContext(ctx context.Context) (*reuseHolder, bool) {
	holder, ok := ctx.Value(reuseStepKey{}).(*reuseHolder)
	if !ok {
		return nil, false
	}
	return holder, true
}
