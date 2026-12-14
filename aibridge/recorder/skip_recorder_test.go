package recorder_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/recorder"
)

const (
	interceptionRecord      = "interception"
	interceptionEndedRecord = "interception_ended"
	tokenUsageRecord        = "token_usage"
	promptUsageRecord       = "prompt_usage"
	toolUsageRecord         = "tool_usage"
	modelThoughtRecord      = "model_thought"
)

var allRecordTypes = []string{
	interceptionRecord,
	interceptionEndedRecord,
	tokenUsageRecord,
	promptUsageRecord,
	toolUsageRecord,
	modelThoughtRecord,
}

// receivingRecorder terminates a chain under test, noting each record type
// that reached it and failing every call with err.
type receivingRecorder struct {
	received []string
	err      error
}

func (r *receivingRecorder) receive(recordType string) error {
	r.received = append(r.received, recordType)
	return r.err
}

func (r *receivingRecorder) RecordInterception(context.Context, *recorder.InterceptionRecord) error {
	return r.receive(interceptionRecord)
}

func (r *receivingRecorder) RecordInterceptionEnded(context.Context, *recorder.InterceptionRecordEnded) error {
	return r.receive(interceptionEndedRecord)
}

func (r *receivingRecorder) RecordTokenUsage(context.Context, *recorder.TokenUsageRecord) error {
	return r.receive(tokenUsageRecord)
}

func (r *receivingRecorder) RecordPromptUsage(context.Context, *recorder.PromptUsageRecord) error {
	return r.receive(promptUsageRecord)
}

func (r *receivingRecorder) RecordToolUsage(context.Context, *recorder.ToolUsageRecord) error {
	return r.receive(toolUsageRecord)
}

func (r *receivingRecorder) RecordModelThought(context.Context, *recorder.ModelThoughtRecord) error {
	return r.receive(modelThoughtRecord)
}

// recordEveryType sends one record of each type to rec and returns the error
// each call reported, keyed by record type.
func recordEveryType(ctx context.Context, rec recorder.Recorder) map[string]error {
	return map[string]error{
		interceptionRecord:      rec.RecordInterception(ctx, &recorder.InterceptionRecord{}),
		interceptionEndedRecord: rec.RecordInterceptionEnded(ctx, &recorder.InterceptionRecordEnded{}),
		tokenUsageRecord:        rec.RecordTokenUsage(ctx, &recorder.TokenUsageRecord{}),
		promptUsageRecord:       rec.RecordPromptUsage(ctx, &recorder.PromptUsageRecord{}),
		toolUsageRecord:         rec.RecordToolUsage(ctx, &recorder.ToolUsageRecord{}),
		modelThoughtRecord:      rec.RecordModelThought(ctx, &recorder.ModelThoughtRecord{}),
	}
}

type skipRecordsKey struct{}

func TestWithoutRecordsWhen(t *testing.T) {
	t.Parallel()

	errWrapped := xerrors.New("wrapped recorder failed")
	wrapped := &receivingRecorder{err: errWrapped}
	rec := recorder.WithoutRecordsWhen(func(ctx context.Context) bool {
		skip, _ := ctx.Value(skipRecordsKey{}).(bool)
		return skip
	})(wrapped)

	skippedCtx := context.WithValue(t.Context(), skipRecordsKey{}, true)
	for recordType, err := range recordEveryType(skippedCtx, rec) {
		require.NoError(t, err, "skipped %s record must report success", recordType)
	}
	require.Empty(t, wrapped.received, "no record from a skipped context may reach the wrapped recorder")

	for recordType, err := range recordEveryType(t.Context(), rec) {
		require.ErrorIs(t, err, errWrapped, "kept %s record must report the wrapped recorder's error", recordType)
	}
	require.ElementsMatch(t, allRecordTypes, wrapped.received, "every record from another context must reach the wrapped recorder")
}
