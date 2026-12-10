package chatdebug

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/testutil"
)

type testError struct{ message string }

func (e *testError) Error() string { return e.message }

// memDebugStore is a lightweight in-memory database.Store for unit tests & benchmarks.
type memDebugStore struct {
	database.Store
	enabled bool
	discard bool
	mu      sync.Mutex
	inserts []database.InsertChatDebugStepParams
	updates []database.UpdateChatDebugStepParams
}

func (s *memDebugStore) GetChatDebugLoggingAllowUsers(context.Context) (bool, error) {
	return s.enabled, nil
}
func (s *memDebugStore) GetUserChatDebugLoggingEnabled(context.Context, uuid.UUID) (bool, error) {
	return s.enabled, nil
}
func (s *memDebugStore) InTx(fn func(database.Store) error, _ *database.TxOptions) error {
	return fn(s)
}
func (*memDebugStore) AcquireLock(context.Context, int64) error { return nil }
func (s *memDebugStore) InsertChatDebugStep(_ context.Context, p database.InsertChatDebugStepParams) (database.ChatDebugStep, error) {
	id := uuid.New()
	if !s.discard {
		s.mu.Lock()
		s.inserts = append(s.inserts, p)
		s.mu.Unlock()
	}
	return database.ChatDebugStep{ID: id, RunID: p.RunID, ChatID: p.ChatID, StepNumber: p.StepNumber, Operation: p.Operation, Status: p.Status}, nil
}
func (s *memDebugStore) UpdateChatDebugStep(_ context.Context, p database.UpdateChatDebugStepParams) (database.ChatDebugStep, error) {
	if !s.discard {
		s.mu.Lock()
		s.updates = append(s.updates, p)
		s.mu.Unlock()
	}
	return database.ChatDebugStep{ID: p.ID, ChatID: p.ChatID, Status: p.Status.String}, nil
}

func TestAttemptSinkAndStepLifecycle(t *testing.T) {
	t.Parallel()

	// Thread-safe attemptSink + context round-trip.
	sink := &attemptSink{}
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() { sink.record(Attempt{Number: i + 1, ResponseStatus: 200 + i}) })
	}
	wg.Wait()
	require.Len(t, sink.snapshot(), 64)
	require.Nil(t, attemptSinkFromContext(context.Background()))
	require.Same(t, sink, attemptSinkFromContext(withAttemptSink(context.Background(), sink)))

	// WrapModel guards & delegation.
	require.Panics(t, func() { WrapModel(nil, &Service{}, RecorderOptions{}) })
	inner := &chattest.FakeModel{ProviderName: "p", ModelName: "m"}
	require.Same(t, inner, WrapModel(inner, nil, RecorderOptions{}))
	wrapped := WrapModel(inner, &Service{}, RecorderOptions{})
	require.IsType(t, &debugModel{}, wrapped)
	require.Equal(t, "p", wrapped.Provider())
	require.Equal(t, "m", wrapped.Model())

	// stepFinalizeContext strips cancellation; nil handle finish is safe.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	fCtx, fCancel := stepFinalizeContext(canceled)
	defer fCancel()
	require.NoError(t, fCtx.Err())
	_, hasDL := fCtx.Deadline()
	require.True(t, hasDL)
	var nilH *stepHandle
	nilH.finish(context.Background(), StatusCompleted, nil, nil, nil, nil)

	// beginStep guards: nil service, nil RunID, fallback to run ChatID, ReuseStep holder preservation & reuse.
	h, enriched := beginStep(context.Background(), nil, RecorderOptions{}, OperationGenerate, nil)
	require.Nil(t, h)
	require.Nil(t, attemptSinkFromContext(enriched))

	noRunCtx := ContextWithRun(context.Background(), &RunContext{ChatID: uuid.New()})
	h, enriched = beginStep(noRunCtx, &Service{}, RecorderOptions{ChatID: uuid.New()}, OperationGenerate, nil)
	require.Nil(t, h)
	require.Equal(t, noRunCtx, enriched)

	rCtx := ReuseStep(context.Background())
	holder1, ok := reuseHolderFromContext(rCtx)
	require.True(t, ok)
	holder2, ok := reuseHolderFromContext(ReuseStep(rCtx))
	require.True(t, ok)
	require.Same(t, holder1, holder2)

	store := &memDebugStore{enabled: true}
	svc := NewService(store, testutil.Logger(t), nil)
	runID, chatID, ownerID := uuid.New(), uuid.New(), uuid.New()
	ctx := ContextWithRun(context.Background(), &RunContext{RunID: runID, ChatID: chatID})

	// Fallback to RunContext.ChatID when RecorderOptions.ChatID is zero.
	h1, e1 := beginStep(ctx, svc, RecorderOptions{OwnerID: ownerID}, OperationGenerate, nil)
	require.Equal(t, chatID, h1.stepCtx.ChatID)
	require.Same(t, h1.sink, attemptSinkFromContext(e1))
	h2, _ := beginStep(ctx, svc, RecorderOptions{ChatID: chatID, OwnerID: ownerID}, OperationStream, nil)
	require.NotSame(t, h1, h2)

	// Under ReuseStep, second beginStep reuses handle & sink.
	reCtx := ReuseStep(ctx)
	rh1, re1 := beginStep(reCtx, svc, RecorderOptions{ChatID: chatID, OwnerID: ownerID}, OperationStream, nil)
	rh2, re2 := beginStep(reCtx, svc, RecorderOptions{ChatID: chatID, OwnerID: ownerID}, OperationStream, nil)
	require.Same(t, rh1, rh2)
	require.Same(t, attemptSinkFromContext(re1), attemptSinkFromContext(re2))
	require.Len(t, store.inserts, 3)
}

func TestDebugModel(t *testing.T) {
	t.Parallel()

	newEnv := func(enabled bool) (*memDebugStore, *Service, uuid.UUID, uuid.UUID, uuid.UUID, context.Context) {
		st := &memDebugStore{enabled: enabled}
		runID, chatID, ownerID := uuid.New(), uuid.New(), uuid.New()
		return st, NewService(st, testutil.Logger(t), nil), runID, chatID, ownerID, ContextWithRun(context.Background(), &RunContext{RunID: runID, ChatID: chatID})
	}

	t.Run("DisabledAndErrorStatuses", func(t *testing.T) {
		t.Parallel()
		_, svc, _, chatID, ownerID, _ := newEnv(false)
		want := &fantasy.Response{FinishReason: fantasy.FinishReasonStop}
		m := &debugModel{inner: &chattest.FakeModel{GenerateFn: func(ctx context.Context, _ fantasy.Call) (*fantasy.Response, error) {
			require.Nil(t, attemptSinkFromContext(ctx))
			return want, nil
		}}, svc: svc, opts: RecorderOptions{ChatID: chatID, OwnerID: ownerID}}
		got, err := m.Generate(context.Background(), fantasy.Call{})
		require.NoError(t, err)
		require.Same(t, want, got)

		require.Equal(t, StatusInterrupted, stepStatusForError(context.Canceled))
		require.Equal(t, StatusInterrupted, stepStatusForError(context.DeadlineExceeded))
		require.Equal(t, StatusError, stepStatusForError(xerrors.New("boom")))
		require.Equal(t, StatusInterrupted, streamErrorStatus(StatusCompleted, context.Canceled))
		require.Equal(t, StatusInterrupted, streamErrorStatus(StatusCompleted, context.DeadlineExceeded))
		require.Equal(t, StatusError, streamErrorStatus(StatusCompleted, nil))
		require.Equal(t, StatusError, streamErrorStatus(StatusError, context.Canceled))
	})

	t.Run("GenerateSuccessErrorRetryAndHTTPAttempt", func(t *testing.T) {
		t.Parallel()
		st, svc, _, chatID, ownerID, ctx := newEnv(true)

		// Live HTTP attempt through RecordingTransport + Generate success.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"secret","safe":"ok"}`))
		}))
		defer srv.Close()

		wantResp := &fantasy.Response{
			Content: fantasy.ResponseContent{
				fantasy.TextContent{Text: "hello"},
				fantasy.ToolCallContent{ToolCallID: "tool-1", ToolName: "tool", Input: `{}`},
				fantasy.SourceContent{ID: "s1", Title: "docs", URL: "https://example.com"},
			},
			FinishReason: fantasy.FinishReasonStop,
			Usage:        fantasy.Usage{InputTokens: 10, OutputTokens: 4, TotalTokens: 14},
			Warnings:     []fantasy.CallWarning{{Message: "warning"}},
		}
		m := &debugModel{
			inner: &chattest.FakeModel{GenerateFn: func(ctx context.Context, _ fantasy.Call) (*fantasy.Response, error) {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(`{"api_key":"k"}`))
				require.NoError(t, err)
				resp, err := (&http.Client{Transport: &RecordingTransport{Base: srv.Client().Transport}}).Do(req)
				require.NoError(t, err)
				_, _ = io.ReadAll(resp.Body)
				require.NoError(t, resp.Body.Close())
				return wantResp, nil
			}},
			svc: svc, opts: RecorderOptions{ChatID: chatID, OwnerID: ownerID},
		}
		got, err := m.Generate(ctx, fantasy.Call{Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")}, MaxOutputTokens: new(int64(128)), Temperature: new(0.25)})
		require.NoError(t, err)
		require.Same(t, wantResp, got)
		require.Len(t, st.updates, 1)
		u := st.updates[0]
		require.Equal(t, string(StatusCompleted), u.Status.String)
		require.False(t, u.Error.Valid)
		var attempts []Attempt
		require.NoError(t, json.Unmarshal(u.Attempts.RawMessage, &attempts))
		require.Len(t, attempts, 1)
		require.Equal(t, http.StatusCreated, attempts[0].ResponseStatus)

		// Retry on reused step: error -> success explicitly writes JSONB null to clear stale error.
		wantErr := &testError{message: "transient"}
		calls := 0
		rm := &debugModel{
			inner: &chattest.FakeModel{GenerateFn: func(context.Context, fantasy.Call) (*fantasy.Response, error) {
				calls++
				if calls == 1 {
					return nil, wantErr
				}
				return &fantasy.Response{FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 5, OutputTokens: 2}}, nil
			}},
			svc: svc, opts: RecorderOptions{ChatID: chatID, OwnerID: ownerID},
		}
		rCtx := ReuseStep(ctx)
		_, err = rm.Generate(rCtx, fantasy.Call{})
		require.ErrorIs(t, err, wantErr)
		_, err = rm.Generate(rCtx, fantasy.Call{})
		require.NoError(t, err)
		require.Len(t, st.updates, 3)
		var ep normalizedErrorPayload
		require.NoError(t, json.Unmarshal(st.updates[1].Error.RawMessage, &ep))
		require.Equal(t, "*chatdebug.testError", ep.Type)
		require.True(t, st.updates[2].Error.Valid)
		require.JSONEq(t, "null", string(st.updates[2].Error.RawMessage))
	})

	t.Run("GenerateObjectAndStreams", func(t *testing.T) {
		t.Parallel()
		st, svc, _, chatID, ownerID, ctx := newEnv(true)
		opts := RecorderOptions{ChatID: chatID, OwnerID: ownerID}

		// GenerateObject: success, error, nil response.
		objResp := &fantasy.ObjectResponse{RawText: `{"title":"test"}`, FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 5, OutputTokens: 3, TotalTokens: 8}}
		om := &debugModel{inner: &chattest.FakeModel{GenerateObjectFn: func(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) { return objResp, nil }}, svc: svc, opts: opts}
		got, err := om.GenerateObject(ctx, fantasy.ObjectCall{Prompt: fantasy.Prompt{fantasy.NewUserMessage("sum")}, SchemaName: "Summary"})
		require.NoError(t, err)
		require.Same(t, objResp, got)
		var nor normalizedObjectResponsePayload
		require.NoError(t, json.Unmarshal(st.updates[0].NormalizedResponse.RawMessage, &nor))
		require.True(t, nor.StructuredOutput)
		require.Equal(t, 16, nor.RawTextLength)

		_, err = (&debugModel{inner: &chattest.FakeModel{GenerateObjectFn: func(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
			return nil, &testError{"obj"}
		}}, svc: svc, opts: opts}).GenerateObject(ctx, fantasy.ObjectCall{})
		require.ErrorContains(t, err, "obj")
		_, err = (&debugModel{inner: &chattest.FakeModel{GenerateObjectFn: func(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) { return nil, nil }}, svc: svc, opts: opts}).GenerateObject(ctx, fantasy.ObjectCall{})
		require.ErrorIs(t, err, ErrNilModelResult)

		// Stream & StreamObject: happy path + nil sequence rejection.
		sParts := []fantasy.StreamPart{
			{Type: fantasy.StreamPartTypeTextDelta, Delta: "hel"},
			{Type: fantasy.StreamPartTypeToolCall, ID: "tc1", ToolCallName: "tool"},
			{Type: fantasy.StreamPartTypeSource, ID: "s1", URL: "https://example.com", Title: "docs"},
			{Type: fantasy.StreamPartTypeWarnings, Warnings: []fantasy.CallWarning{{Message: "w1"}}},
			{Type: fantasy.StreamPartTypeError, Error: xerrors.New("chunk failed")},
			{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 8, OutputTokens: 3, TotalTokens: 11}},
		}
		seq, err := (&debugModel{inner: &chattest.FakeModel{StreamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) { return slices.Values(sParts), nil }}, svc: svc, opts: opts}).Stream(ctx, fantasy.Call{})
		require.NoError(t, err)
		require.Equal(t, sParts, slices.Collect(seq))

		oParts := []fantasy.ObjectStreamPart{
			{Type: fantasy.ObjectStreamPartTypeTextDelta, Delta: "ob"},
			{Type: fantasy.ObjectStreamPartTypeTextDelta, Delta: "ject"},
			{Type: fantasy.ObjectStreamPartTypeObject, Object: map[string]any{"v": 1}},
			{Type: fantasy.ObjectStreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 5, OutputTokens: 2, TotalTokens: 7}},
		}
		oSeq, err := (&debugModel{inner: &chattest.FakeModel{StreamObjectFn: func(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
			return slices.Values(oParts), nil
		}}, svc: svc, opts: opts}).StreamObject(ctx, fantasy.ObjectCall{})
		require.NoError(t, err)
		require.Equal(t, oParts, slices.Collect(oSeq))

		nilSeq, err := (&debugModel{inner: &chattest.FakeModel{StreamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) { return nil, nil }}, svc: svc, opts: opts}).Stream(ctx, fantasy.Call{})
		require.Nil(t, nilSeq)
		require.ErrorIs(t, err, ErrNilModelResult)
		nilOSeq, err := (&debugModel{inner: &chattest.FakeModel{StreamObjectFn: func(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) { return nil, nil }}, svc: svc, opts: opts}).StreamObject(ctx, fantasy.ObjectCall{})
		require.Nil(t, nilOSeq)
		require.ErrorIs(t, err, ErrNilModelResult)
	})
}

type streamWrapperParts[P any] struct {
	delta, finish, errorPart P
	withError                func(P, error) P
}

type streamRecord struct {
	Status       Status
	FinishReason string
	Usage        *normalizedUsage
	ErrorCount   int
	LastError    string
	HadError     bool
	Summarized   bool
}

func TestStreamWrapperStatus(t *testing.T) {
	t.Parallel()
	usage := fantasy.Usage{InputTokens: 3, OutputTokens: 1, TotalTokens: 4, ReasoningTokens: 2, CacheCreationTokens: 5, CacheReadTokens: 6}

	t.Run("Stream", func(t *testing.T) {
		t.Parallel()
		runStreamWrapperStatusCases(t, wrapStreamSeq, streamWrapperParts[fantasy.StreamPart]{
			delta:     fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, Delta: "hello"},
			finish:    fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: usage},
			errorPart: fantasy.StreamPart{Type: fantasy.StreamPartTypeError},
			withError: func(p fantasy.StreamPart, err error) fantasy.StreamPart { p.Error = err; return p },
		})
	})
	t.Run("StreamObject", func(t *testing.T) {
		t.Parallel()
		runStreamWrapperStatusCases(t, wrapObjectStreamSeq, streamWrapperParts[fantasy.ObjectStreamPart]{
			delta:     fantasy.ObjectStreamPart{Type: fantasy.ObjectStreamPartTypeTextDelta, Delta: "obj"},
			finish:    fantasy.ObjectStreamPart{Type: fantasy.ObjectStreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: usage},
			errorPart: fantasy.ObjectStreamPart{Type: fantasy.ObjectStreamPartTypeError},
			withError: func(p fantasy.ObjectStreamPart, err error) fantasy.ObjectStreamPart { p.Error = err; return p },
		})
	})
}

func runStreamWrapperStatusCases[P any](t *testing.T, wrap func(context.Context, *stepHandle, iter.Seq[P]) iter.Seq[P], parts streamWrapperParts[P]) {
	t.Helper()
	failed := parts.withError(parts.errorPart, xerrors.New("chunk failed"))
	u := &normalizedUsage{InputTokens: 3, OutputTokens: 1, TotalTokens: 4, ReasoningTokens: 2, CacheCreationTokens: 5, CacheReadTokens: 6}
	finished := streamRecord{Status: StatusCompleted, FinishReason: "stop", Usage: u, Summarized: true}
	failedThenFinished := streamRecord{Status: StatusError, FinishReason: "stop", Usage: u, ErrorCount: 1, LastError: "chunk failed", HadError: true, Summarized: true}
	interrupted := streamRecord{Status: StatusInterrupted, Summarized: true}
	abandoned := streamRecord{Status: StatusInterrupted}

	newStep := func() (*stepHandle, *memDebugStore) {
		st := &memDebugStore{}
		return &stepHandle{stepCtx: &StepContext{StepID: uuid.New(), RunID: uuid.New(), ChatID: uuid.New()}, sink: &attemptSink{}, svc: NewService(st, testutil.Logger(t), nil)}, st
	}
	readRec := func(h *stepHandle, st *memDebugStore) streamRecord {
		st.mu.Lock()
		defer st.mu.Unlock()
		require.Len(t, st.updates, 1)
		h.mu.Lock()
		defer h.mu.Unlock()
		var resp struct {
			FinishReason string          `json:"finish_reason"`
			Usage        normalizedUsage `json:"usage"`
		}
		var meta struct {
			Summary struct {
				FinishReason string `json:"finish_reason"`
				ErrorCount   int    `json:"error_count"`
				LastError    string `json:"last_error"`
			} `json:"stream_summary"`
		}
		for dst, src := range map[any]any{&resp: h.response, &meta: h.metadata} {
			raw, err := json.Marshal(src)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(raw, dst))
		}
		require.Equal(t, resp.FinishReason, meta.Summary.FinishReason)
		var gotU *normalizedUsage
		if st.updates[0].Usage.Valid {
			gotU = &normalizedUsage{}
			require.NoError(t, json.Unmarshal(st.updates[0].Usage.RawMessage, gotU))
			require.Equal(t, *gotU, resp.Usage)
		}
		return streamRecord{Status: h.status, FinishReason: resp.FinishReason, Usage: gotU, ErrorCount: meta.Summary.ErrorCount, LastError: meta.Summary.LastError, HadError: h.hadError, Summarized: h.metadata != nil}
	}

	for _, tc := range []struct {
		name                string
		parts               []P
		stopAfter, cancelAt int
		dropped             bool
		want                streamRecord
	}{
		{"Finished", []P{parts.delta, parts.finish}, 0, 0, false, finished},
		{"StoppedAfterFinish", []P{parts.finish, parts.delta}, 1, 0, false, finished},
		{"StoppedBeforeFinish", []P{parts.delta, parts.finish}, 1, 0, false, interrupted},
		{"EndedWithoutFinish", []P{parts.delta}, 0, 0, false, interrupted},
		{"ErrorPart", []P{failed, parts.finish}, 0, 0, false, failedThenFinished},
		{"ErrorOnOtherPart", []P{parts.withError(parts.delta, xerrors.New("chunk failed")), parts.finish}, 0, 0, false, failedThenFinished},
		{"ErrorPartNil", []P{parts.errorPart}, 0, 0, false, streamRecord{Status: StatusError, ErrorCount: 1, LastError: "stream error part with nil error", HadError: true, Summarized: true}},
		{"StoppedAfterErrorPart", []P{failed, parts.finish}, 1, 0, false, streamRecord{Status: StatusError, ErrorCount: 1, LastError: "chunk failed", HadError: true, Summarized: true}},
		{"CanceledErrorPart", []P{parts.withError(parts.errorPart, context.Canceled)}, 0, 0, false, streamRecord{Status: StatusInterrupted, ErrorCount: 1, LastError: "context canceled", HadError: true, Summarized: true}},
		{"CanceledWhileYieldingFinish", []P{parts.delta, parts.finish}, 0, 2, false, finished},
		{"CanceledBeforeFinish", []P{parts.delta, parts.finish}, 0, 1, false, abandoned},
		{"DroppedThenCanceled", []P{parts.delta, parts.finish}, 0, 0, true, abandoned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h, st := newStep()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				seq := wrap(ctx, h, slices.Values(tc.parts))
				if !tc.dropped {
					held := 0
					for range seq {
						held++
						if held == tc.cancelAt {
							cancel()
							synctest.Wait()
						}
						if held == tc.stopAfter {
							break
						}
					}
				}
				cancel()
				synctest.Wait()
				require.Equal(t, tc.want, readRec(h, st))
			})
		})
	}

	t.Run("StoppedRightAfterCancel", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			h, st := newStep()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			seq := wrap(ctx, h, slices.Values([]P{parts.delta, parts.finish}))
			cancel()
			for range seq {
				break
			}
			synctest.Wait()
			require.Equal(t, StatusInterrupted, readRec(h, st).Status)
		})
	})
}

func TestNormalization(t *testing.T) {
	t.Parallel()

	// normalizeCall preserves tool schemas & tool payloads; ExecutableProviderTool preserves ID.
	p := normalizeCall(fantasy.Call{
		Prompt: fantasy.Prompt{
			{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{fantasy.ToolCallPart{ToolCallID: "c1", ToolName: "search", Input: `{"q":"x"}`}}},
			{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{fantasy.ToolResultPart{ToolCallID: "c1", Output: fantasy.ToolResultOutputContentText{Text: `{"m":1}`}}}},
		},
		Tools: []fantasy.Tool{
			fantasy.FunctionTool{Name: "search", Description: "Search", InputSchema: map[string]any{"type": "object"}},
			fantasy.NewExecutableProviderTool(fantasy.ProviderDefinedTool{ID: "anthropic.computer_use", Name: "computer"}, func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.ToolResponse{}, nil
			}),
		},
	})
	require.True(t, p.Tools[0].HasInputSchema)
	require.Equal(t, "anthropic.computer_use", p.Tools[1].ID)
	require.Equal(t, `{"q":"x"}`, p.Messages[0].Parts[0].Arguments)
	require.Equal(t, `{"m":1}`, p.Messages[1].Parts[0].Result)

	// Typed nil interface values skipped.
	var nilPart *fantasy.TextPart
	var nilTool *fantasy.FunctionTool
	var nilContent *fantasy.TextContent
	require.Len(t, normalizeMessageParts([]fantasy.MessagePart{nilPart, fantasy.TextPart{Text: "hi"}}), 1)
	require.Len(t, normalizeTools([]fantasy.Tool{nilTool, fantasy.FunctionTool{Name: "s"}}), 1)
	require.Len(t, normalizeContentParts(fantasy.ResponseContent{nilContent, fantasy.TextContent{Text: "hi"}}), 1)

	// normalizeResponse canonical tool types + arguments.
	nr := normalizeResponse(&fantasy.Response{Content: fantasy.ResponseContent{
		fantasy.ToolCallContent{ToolCallID: "c1", ToolName: "calc", Input: `{"op":"add"}`},
		fantasy.ToolResultContent{ToolCallID: "c1", ToolName: "calc", Result: fantasy.ToolResultOutputContentText{Text: `{"sum":4}`}},
	}})
	require.Equal(t, "tool-call", nr.Content[0].Type)
	require.Equal(t, "tool-result", nr.Content[1].Type)
	require.Equal(t, utf8.RuneCountInString(`{"op":"add"}`), nr.Content[0].InputLength)

	// boundText respects rune limit.
	b := boundText(strings.Repeat("a", MaxMessagePartTextLength+5))
	require.Equal(t, MaxMessagePartTextLength, len([]rune(b)))
	require.Equal(t, '…', []rune(b)[MaxMessagePartTextLength-1])

	// appendNormalizedStreamContent: order, interleaved tool_input, global text cap.
	runStream := func(parts []fantasy.StreamPart) ([]normalizedContentPart, int) {
		var content []normalizedContentPart
		var cur *strings.Builder
		var curIdx, total int
		args := map[string]*strings.Builder{}
		for _, pt := range parts {
			content, cur, curIdx = appendNormalizedStreamContent(content, cur, curIdx, args, pt, &total)
		}
		materializeStreamContent(content, cur, curIdx, args)
		return content, total
	}
	c1, _ := runStream([]fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "bef"},
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "ore "},
		{Type: fantasy.StreamPartTypeToolCall, ID: "c1", ToolCallName: "s", ToolCallInput: `{"q":"d"}`},
		{Type: fantasy.StreamPartTypeToolResult, ID: "c1", ToolCallName: "s", ToolCallInput: `{"m":1}`},
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "aft"},
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "er"},
	})
	require.Equal(t, []normalizedContentPart{
		{Type: "text", Text: "before "},
		{Type: "tool-call", ToolCallID: "c1", ToolName: "s", Arguments: `{"q":"d"}`, InputLength: 9},
		{Type: "tool-result", ToolCallID: "c1", ToolName: "s", Result: `{"m":1}`},
		{Type: "text", Text: "after"},
	}, c1)

	c2, _ := runStream([]fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeToolInputStart, ID: "a", ToolCallName: "s", Delta: `{"q`},
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "thinking"},
		{Type: fantasy.StreamPartTypeToolInputStart, ID: "b", ToolCallName: "c", Delta: `{"op`},
		{Type: fantasy.StreamPartTypeToolInputDelta, ID: "a", ToolCallName: "s", Delta: `":"x"}`},
		{Type: fantasy.StreamPartTypeToolInputEnd, ID: "b", ToolCallName: "c", Delta: `":"add"}`},
	})
	require.Equal(t, []normalizedContentPart{
		{Type: "tool_input", ToolCallID: "a", ToolName: "s", Arguments: `{"q":"x"}`},
		{Type: "text", Text: "thinking"},
		{Type: "tool_input", ToolCallID: "b", ToolName: "c", Arguments: `{"op":"add"}`},
	}, c2)

	c3, bytes := runStream([]fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeTextDelta, Delta: strings.Repeat("a", maxStreamDebugTextBytes)},
		{Type: fantasy.StreamPartTypeToolCall, ID: "c1", ToolCallName: "s", ToolCallInput: `{}`},
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "tail"},
	})
	require.Len(t, c3, 2)
	require.Equal(t, maxStreamDebugTextBytes, bytes)

	// wrapStreamSeq source count excludes tool results.
	h := &stepHandle{stepCtx: &StepContext{StepID: uuid.New(), RunID: uuid.New(), ChatID: uuid.New()}, sink: &attemptSink{}}
	for range wrapStreamSeq(context.Background(), h, slices.Values([]fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeToolResult, ID: "t1", ToolCallName: "s"},
		{Type: fantasy.StreamPartTypeSource, ID: "s1", URL: "https://example.com", Title: "docs"},
		{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
	})) {
	}
	require.Equal(t, 1, h.metadata.(map[string]any)["stream_summary"].(streamSummary).SourceCount)

	// All normalizeToolResultOutput branches.
	for _, tc := range []struct {
		in   fantasy.ToolResultOutputContent
		want string
	}{
		{fantasy.ToolResultOutputContentText{Text: "hi"}, "hi"},
		{&fantasy.ToolResultOutputContentText{Text: "hi"}, "hi"},
		{(*fantasy.ToolResultOutputContentText)(nil), ""},
		{fantasy.ToolResultOutputContentError{Error: xerrors.New("fail")}, "fail"},
		{fantasy.ToolResultOutputContentError{}, ""},
		{&fantasy.ToolResultOutputContentError{Error: xerrors.New("pfail")}, "pfail"},
		{(*fantasy.ToolResultOutputContentError)(nil), ""},
		{&fantasy.ToolResultOutputContentError{}, ""},
		{fantasy.ToolResultOutputContentMedia{Text: "cap", MediaType: "image/png"}, "cap"},
		{fantasy.ToolResultOutputContentMedia{MediaType: "image/png"}, "[media output: image/png]"},
		{fantasy.ToolResultOutputContentMedia{}, "[media output]"},
		{(*fantasy.ToolResultOutputContentMedia)(nil), ""},
		{&fantasy.ToolResultOutputContentMedia{Text: "pcap", MediaType: "image/jpeg"}, "pcap"},
		{nil, ""},
	} {
		require.Equal(t, tc.want, normalizeToolResultOutput(tc.in))
	}
}

func TestNormalizationFieldCoverage(t *testing.T) {
	t.Parallel()

	// Every exported field on each normalized fantasy struct must be listed.
	specs := []struct {
		typ    reflect.Type
		fields []string
	}{
		{reflect.TypeFor[fantasy.Usage](), []string{"InputTokens", "OutputTokens", "TotalTokens", "ReasoningTokens", "CacheCreationTokens", "CacheReadTokens"}},
		{reflect.TypeFor[fantasy.Call](), []string{"Prompt", "MaxOutputTokens", "Temperature", "TopP", "TopK", "PresencePenalty", "FrequencyPenalty", "Tools", "ToolChoice", "UserAgent", "Headers", "ProviderOptions"}},
		{reflect.TypeFor[fantasy.ObjectCall](), []string{"Prompt", "Schema", "SchemaName", "SchemaDescription", "MaxOutputTokens", "Temperature", "TopP", "TopK", "PresencePenalty", "FrequencyPenalty", "UserAgent", "Headers", "ProviderOptions", "RepairText"}},
		{reflect.TypeFor[fantasy.Response](), []string{"Content", "FinishReason", "Usage", "Warnings", "ProviderMetadata"}},
		{reflect.TypeFor[fantasy.ObjectResponse](), []string{"Object", "RawText", "Usage", "FinishReason", "Warnings", "ProviderMetadata"}},
		{reflect.TypeFor[fantasy.CallWarning](), []string{"Type", "Setting", "Tool", "Details", "Message", "RawFinishReason"}},
		{reflect.TypeFor[fantasy.StreamPart](), []string{"ReceivedAt", "Type", "ID", "ToolCallName", "ToolCallInput", "Delta", "ProviderExecuted", "Usage", "FinishReason", "Error", "Warnings", "SourceType", "URL", "Title", "SourceToolCallID", "ProviderMetadata"}},
		{reflect.TypeFor[fantasy.ObjectStreamPart](), []string{"Type", "Object", "Delta", "Error", "Usage", "FinishReason", "Warnings", "ProviderMetadata"}},
		{reflect.TypeFor[fantasy.TextPart](), []string{"Text", "ProviderOptions"}},
		{reflect.TypeFor[fantasy.ReasoningPart](), []string{"Text", "ProviderOptions"}},
		{reflect.TypeFor[fantasy.FilePart](), []string{"Filename", "Data", "MediaType", "ProviderOptions"}},
		{reflect.TypeFor[fantasy.ToolCallPart](), []string{"ToolCallID", "ToolName", "Input", "ProviderExecuted", "ProviderOptions"}},
		{reflect.TypeFor[fantasy.ToolResultPart](), []string{"ToolCallID", "Output", "ProviderExecuted", "ProviderOptions", "ClientMetadata"}},
		{reflect.TypeFor[fantasy.TextContent](), []string{"Text", "ProviderMetadata"}},
		{reflect.TypeFor[fantasy.ReasoningContent](), []string{"Text", "ProviderMetadata"}},
		{reflect.TypeFor[fantasy.FileContent](), []string{"MediaType", "Data", "ProviderMetadata"}},
		{reflect.TypeFor[fantasy.SourceContent](), []string{"SourceType", "ID", "URL", "Title", "MediaType", "Filename", "ToolCallID", "ProviderMetadata"}},
		{reflect.TypeFor[fantasy.ToolCallContent](), []string{"ToolCallID", "ToolName", "Input", "ProviderExecuted", "ProviderMetadata", "Invalid", "ValidationError"}},
		{reflect.TypeFor[fantasy.ToolResultContent](), []string{"ToolCallID", "ToolName", "Result", "ClientMetadata", "ProviderExecuted", "ProviderMetadata", "StopTurn"}},
		{reflect.TypeFor[fantasy.FunctionTool](), []string{"Name", "Description", "InputSchema", "ProviderOptions"}},
		{reflect.TypeFor[fantasy.ProviderDefinedTool](), []string{"ID", "Name", "Args"}},
	}
	for _, s := range specs {
		var exported []string
		for i := range s.typ.NumField() {
			if f := s.typ.Field(i); f.IsExported() {
				exported = append(exported, f.Name)
			}
		}
		require.ElementsMatch(t, s.fields, exported, s.typ.Name())
	}
}

func TestSummarizeRunSteps(t *testing.T) {
	t.Parallel()

	raw := func(s string) pqtype.NullRawMessage {
		return pqtype.NullRawMessage{RawMessage: json.RawMessage(s), Valid: true}
	}
	withUsage := func(s string) database.ChatDebugStep {
		return database.ChatDebugStep{Status: string(StatusCompleted), Usage: raw(s)}
	}
	withAttempts := func(s string) database.ChatDebugStep {
		return database.ChatDebugStep{Status: string(StatusCompleted), Attempts: json.RawMessage(s)}
	}
	svc := &Service{log: testutil.Logger(t)}
	ctx := testutil.Context(t, testutil.WaitShort)

	for _, tc := range []struct {
		name  string
		base  map[string]any
		steps []database.ChatDebugStep
		want  map[string]any
	}{
		{"NoSteps", map[string]any{"first_message": "hi"}, nil, map[string]any{"first_message": "hi", "step_count": 0, "total_input_tokens": int64(0), "total_output_tokens": int64(0)}},
		{"OmitsZeroOptional", nil, []database.ChatDebugStep{withUsage(`{"input_tokens":10,"output_tokens":5}`)}, map[string]any{"step_count": 1, "total_input_tokens": int64(10), "total_output_tokens": int64(5)}},
		{"ClearsStale", map[string]any{"first_message": "hi", "step_count": 9, "total_input_tokens": 999, "total_output_tokens": 888, "total_reasoning_tokens": 777, "total_cache_creation_tokens": 100, "total_cache_read_tokens": 200, "has_error": true, "endpoint_label": "POST /stale"}, []database.ChatDebugStep{withUsage(`{"input_tokens":20,"output_tokens":10}`)}, map[string]any{"first_message": "hi", "step_count": 1, "total_input_tokens": int64(20), "total_output_tokens": int64(10)}},
		{"SumsUsage", nil, []database.ChatDebugStep{withUsage(`{"input_tokens":10,"output_tokens":5,"reasoning_tokens":20,"cache_creation_tokens":2,"cache_read_tokens":3}`), withUsage(`{"input_tokens":15,"output_tokens":7,"reasoning_tokens":30,"cache_creation_tokens":1,"cache_read_tokens":4}`)}, map[string]any{"step_count": 2, "total_input_tokens": int64(25), "total_output_tokens": int64(12), "total_reasoning_tokens": int64(50), "total_cache_creation_tokens": int64(3), "total_cache_read_tokens": int64(7)}},
		{"MalformedUsage", nil, []database.ChatDebugStep{withUsage(`{"input_tokens":10,"output_tokens":5}`), {Status: string(StatusCompleted)}, {Status: string(StatusCompleted), Usage: pqtype.NullRawMessage{Valid: true}}, withUsage(`{"input_tokens":"bad"}`)}, map[string]any{"step_count": 4, "total_input_tokens": int64(10), "total_output_tokens": int64(5)}},
		{"ErrorStatus", nil, []database.ChatDebugStep{{Status: string(StatusError)}}, map[string]any{"step_count": 1, "total_input_tokens": int64(0), "total_output_tokens": int64(0), "has_error": true}},
		{"ErrorPayload", nil, []database.ChatDebugStep{{Status: string(StatusCompleted), Error: raw(`{"message":"boom"}`)}}, map[string]any{"step_count": 1, "total_input_tokens": int64(0), "total_output_tokens": int64(0), "has_error": true}},
		{"IgnoredErrors", nil, []database.ChatDebugStep{{Status: string(StatusInterrupted), Error: raw(`{"message":"canceled"}`)}, {Status: string(StatusCompleted), Error: raw(`null`)}, {Status: string(StatusCompleted), Error: pqtype.NullRawMessage{Valid: true}}}, map[string]any{"step_count": 3, "total_input_tokens": int64(0), "total_output_tokens": int64(0)}},
		{"EndpointFirstCompleted", nil, []database.ChatDebugStep{{Status: string(StatusCompleted)}, withAttempts(`{bad`), withAttempts(`[{"status":"failed","method":"POST","path":"/f"},{"status":"completed","method":"POST"},{"status":"completed","method":"POST","path":"/v1/messages"},{"status":"completed","method":"GET","path":"/later"}]`)}, map[string]any{"step_count": 3, "total_input_tokens": int64(0), "total_output_tokens": int64(0), "endpoint_label": "POST /v1/messages"}},
		{"EndpointPathOnly", nil, []database.ChatDebugStep{withAttempts(`[{"status":"completed","path":"/v1/messages"}]`)}, map[string]any{"step_count": 1, "total_input_tokens": int64(0), "total_output_tokens": int64(0), "endpoint_label": "/v1/messages"}},
	} {
		orig := maps.Clone(tc.base)
		require.Equal(t, tc.want, svc.summarizeRunSteps(ctx, uuid.New(), tc.steps, tc.base), tc.name)
		require.Equal(t, orig, tc.base, tc.name)
	}
}
