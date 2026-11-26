package recorder_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogjson"
	aibcontext "github.com/coder/coder/v2/aibridge/context"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/testutil"
)

// failingRecorder terminates a chain under test, rejecting every record.
type failingRecorder struct{}

var errRecordFailed = xerrors.New("record failed")

func (failingRecorder) RecordInterception(context.Context, *recorder.InterceptionRecord) error {
	return errRecordFailed
}

func (failingRecorder) RecordInterceptionEnded(context.Context, *recorder.InterceptionRecordEnded) error {
	return errRecordFailed
}

func (failingRecorder) RecordTokenUsage(context.Context, *recorder.TokenUsageRecord) error {
	return errRecordFailed
}

func (failingRecorder) RecordPromptUsage(context.Context, *recorder.PromptUsageRecord) error {
	return errRecordFailed
}

func (failingRecorder) RecordToolUsage(context.Context, *recorder.ToolUsageRecord) error {
	return errRecordFailed
}

func (failingRecorder) RecordModelThought(context.Context, *recorder.ModelThoughtRecord) error {
	return errRecordFailed
}

// TestLogRecorderOmitsContent asserts that prompt, tool argument and model
// thought content never reaches the result logs. Those lines are emitted
// regardless of structured logging (the success line at debug level, the
// failure lines always), so any content in them reaches every log pipeline.
func TestLogRecorderOmitsContent(t *testing.T) {
	t.Parallel()

	const (
		promptCanary  = "canary-prompt-7f3e2a91"
		argsCanary    = "canary-args-4b81c0d6"
		thoughtCanary = "canary-thought-9d27e5f3"
	)

	cases := []struct {
		name    string
		wrapped recorder.Recorder
		wantErr bool
		// wantMessages are the log messages that must still be emitted, since
		// deployments alert on them.
		wantMessages []string
	}{
		{
			name:    "Success",
			wrapped: &acceptingRecorder{},
			wantMessages: []string{
				"recorded prompt usage",
				"recorded tool usage",
				"recorded model thought",
			},
		},
		{
			name:    "Failure",
			wrapped: failingRecorder{},
			wantErr: true,
			wantMessages: []string{
				"failed to record prompt usage",
				"failed to record tool usage",
				"failed to record model thought",
				"failed to record usage",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			logger := slog.Make(slogjson.Sink(&buf)).Leveled(slog.LevelDebug)
			// Structured logging off: the default, and the configuration
			// deployments use to keep content out of their logs.
			rec := recorder.NewLogRecorder(logger, false, tc.wrapped)

			ctx := context.Background()
			interceptionID := uuid.NewString()
			now := time.Now().UTC()

			errs := []error{
				rec.RecordPromptUsage(ctx, &recorder.PromptUsageRecord{
					InterceptionID: interceptionID,
					MsgID:          "msg-1",
					Prompt:         promptCanary,
					CreatedAt:      now,
				}),
				rec.RecordToolUsage(ctx, &recorder.ToolUsageRecord{
					InterceptionID: interceptionID,
					MsgID:          "msg-1",
					Tool:           "bash",
					ToolCallID:     "call-1",
					Args:           map[string]any{"command": argsCanary},
					CreatedAt:      now,
				}),
				rec.RecordModelThought(ctx, &recorder.ModelThoughtRecord{
					InterceptionID: interceptionID,
					Content:        thoughtCanary,
					CreatedAt:      now,
				}),
			}
			for _, err := range errs {
				if tc.wantErr {
					require.ErrorIs(t, err, errRecordFailed)
				} else {
					require.NoError(t, err)
				}
			}

			out := buf.String()
			for _, canary := range []string{promptCanary, argsCanary, thoughtCanary} {
				require.NotContains(t, out, canary, "record content reached the log output")
			}
			for _, msg := range tc.wantMessages {
				require.Contains(t, out, msg)
			}
			// Sizes replace content, so a log reader can still tell an empty
			// prompt or call from a populated one.
			for _, field := range []string{"prompt_bytes", "args_bytes", "content_bytes"} {
				require.Contains(t, out, field)
			}
			// The failure line keeps the identifiers it carried in the payload.
			require.Contains(t, out, interceptionID)
		})
	}
}

// Record lines carry interception_id once. When the context already logs it,
// the context value wins over the record's.
func TestLogRecorderLogsInterceptionIDOnce(t *testing.T) {
	t.Parallel()
	const (
		recordID  = "record-interception"
		contextID = "context-interception"
	)
	for _, record := range []struct {
		name   string
		record func(context.Context, *recorder.LogRecorder) error
		// resultMessage is the message of the logResult line.
		resultMessage string
		// resultLogsID is set when the logResult log line has the
		// `interception_id` field. Start and end logResult lines
		// log it as `id`.
		resultLogsID bool
	}{
		{
			name: "InterceptionStart",
			record: func(ctx context.Context, rec *recorder.LogRecorder) error {
				return rec.RecordInterception(ctx, &recorder.InterceptionRecord{ID: recordID})
			},
			resultMessage: "recorded interception",
		},
		{
			name: "InterceptionEnd",
			record: func(ctx context.Context, rec *recorder.LogRecorder) error {
				return rec.RecordInterceptionEnded(ctx, &recorder.InterceptionRecordEnded{ID: recordID})
			},
			resultMessage: "recorded interception ended",
		},
		{
			name: "PromptUsage",
			record: func(ctx context.Context, rec *recorder.LogRecorder) error {
				return rec.RecordPromptUsage(ctx, &recorder.PromptUsageRecord{InterceptionID: recordID})
			},
			resultMessage: "recorded prompt usage",
			resultLogsID:  true,
		},
		{
			name: "TokenUsage",
			record: func(ctx context.Context, rec *recorder.LogRecorder) error {
				return rec.RecordTokenUsage(ctx, &recorder.TokenUsageRecord{InterceptionID: recordID})
			},
			resultMessage: "recorded token usage",
			resultLogsID:  true,
		},
		{
			name: "ToolUsage",
			record: func(ctx context.Context, rec *recorder.LogRecorder) error {
				return rec.RecordToolUsage(ctx, &recorder.ToolUsageRecord{InterceptionID: recordID})
			},
			resultMessage: "recorded tool usage",
			resultLogsID:  true,
		},
		{
			name: "ModelThought",
			record: func(ctx context.Context, rec *recorder.LogRecorder) error {
				return rec.RecordModelThought(ctx, &recorder.ModelThoughtRecord{InterceptionID: recordID})
			},
			resultMessage: "recorded model thought",
			resultLogsID:  true,
		},
	} {
		for _, tc := range []struct {
			name      string
			inContext bool
			wantID    string
		}{
			{name: "NoContextID", wantID: recordID},
			{name: "ContextIDWins", inContext: true, wantID: contextID},
		} {
			t.Run(record.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				sink := testutil.NewFakeSink(t)
				rec := recorder.NewLogRecorder(sink.Logger(), true, nil)
				// RecordInterception logs the actor's API key ID.
				ctx := aibcontext.AsActor(t.Context(), aibcontext.Actor{APIKeyID: "api-key"})
				if tc.inContext {
					ctx = aibcontext.WithInterceptionID(ctx, contextID)
				}
				require.NoError(t, record.record(ctx, rec))

				var sawRecordID bool
				var sawResultID bool
				for _, entry := range sink.Entries() {
					var ids []any
					for _, field := range entry.Fields {
						if field.Name == "interception_id" {
							ids = append(ids, field.Value)
						}
					}
					if len(ids) == 0 {
						continue
					}
					require.Equal(t, []any{tc.wantID}, ids, "wrong interception id %q", entry.Message)
					switch entry.Message {
					case recorder.InterceptionLogMarker:
						require.False(t, sawRecordID, "record line logged more than once")
						sawRecordID = true
					case record.resultMessage:
						require.False(t, sawResultID, "logResult line logged more than once")
						sawResultID = true
					default:
						t.Fatalf("unexpected line %q logs interception_id", entry.Message)
					}
				}
				require.True(t, sawRecordID, "record line must log interception_id")
				require.Equal(t, tc.inContext || record.resultLogsID, sawResultID, "logResult line logs interception_id")
			})
		}
	}
}
