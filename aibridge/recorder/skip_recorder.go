package recorder

import "context"

var _ Recorder = &SkipRecorder{}

// SkipRecorder wraps another [Recorder] and drops every record whose context
// satisfies a predicate, so that individual requests can be kept out of the
// database while every other request is recorded as usual.
//
// Like [FilterRecorder], a dropped record is reported as recorded
// successfully, and it belongs below the [LogRecorder] so that a dropped
// record is still logged.
type SkipRecorder struct {
	skip    func(context.Context) bool
	wrapped Recorder
}

// NewSkipRecorder creates a [SkipRecorder] that drops records whose context
// satisfies skip. wrapped may be nil, in which case every record is dropped.
func NewSkipRecorder(skip func(context.Context) bool, wrapped Recorder) *SkipRecorder {
	return &SkipRecorder{skip: skip, wrapped: wrapped}
}

// WithoutRecordsWhen returns a [Middleware] which wraps a [Recorder] in a
// [SkipRecorder], for composition by [ChainMiddleware].
func WithoutRecordsWhen(skip func(context.Context) bool) Middleware {
	return func(next Recorder) Recorder {
		return NewSkipRecorder(skip, next)
	}
}

func (r *SkipRecorder) dropped(ctx context.Context) bool {
	return r.wrapped == nil || r.skip(ctx)
}

func (r *SkipRecorder) RecordInterception(ctx context.Context, req *InterceptionRecord) error {
	if r.dropped(ctx) {
		return nil
	}
	return r.wrapped.RecordInterception(ctx, req)
}

func (r *SkipRecorder) RecordInterceptionEnded(ctx context.Context, req *InterceptionRecordEnded) error {
	if r.dropped(ctx) {
		return nil
	}
	return r.wrapped.RecordInterceptionEnded(ctx, req)
}

func (r *SkipRecorder) RecordTokenUsage(ctx context.Context, req *TokenUsageRecord) error {
	if r.dropped(ctx) {
		return nil
	}
	return r.wrapped.RecordTokenUsage(ctx, req)
}

func (r *SkipRecorder) RecordPromptUsage(ctx context.Context, req *PromptUsageRecord) error {
	if r.dropped(ctx) {
		return nil
	}
	return r.wrapped.RecordPromptUsage(ctx, req)
}

func (r *SkipRecorder) RecordToolUsage(ctx context.Context, req *ToolUsageRecord) error {
	if r.dropped(ctx) {
		return nil
	}
	return r.wrapped.RecordToolUsage(ctx, req)
}

func (r *SkipRecorder) RecordModelThought(ctx context.Context, req *ModelThoughtRecord) error {
	if r.dropped(ctx) {
		return nil
	}
	return r.wrapped.RecordModelThought(ctx, req)
}
