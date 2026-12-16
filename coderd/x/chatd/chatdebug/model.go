package chatdebug

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	stringutil "github.com/coder/coder/v2/coderd/util/strings"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/codersdk"
)

type debugModel struct {
	inner fantasy.LanguageModel
	svc   *Service
	opts  RecorderOptions
}

var _ fantasy.LanguageModel = (*debugModel)(nil)

// ErrNilModelResult is returned when the underlying language model
// returns a nil response or stream. Callers can match with
// errors.Is to distinguish this from provider-level failures.
var ErrNilModelResult = xerrors.New("language model returned nil result")

// normalizedCallOptions holds the optional model parameters shared by
// both regular and structured-output calls.
type normalizedCallOptions struct {
	MaxOutputTokens  *int64   `json:"max_output_tokens,omitempty"`
	Temperature      *float64 `json:"temperature,omitempty"`
	TopP             *float64 `json:"top_p,omitempty"`
	TopK             *int64   `json:"top_k,omitempty"`
	PresencePenalty  *float64 `json:"presence_penalty,omitempty"`
	FrequencyPenalty *float64 `json:"frequency_penalty,omitempty"`
}

// normalizedCallPayload is the rich envelope persisted for Generate /
// Stream calls. It carries the full message structure and tool
// metadata so the debug panel can render conversation context.
type normalizedCallPayload struct {
	Messages            []normalizedMessage   `json:"messages"`
	Tools               []normalizedTool      `json:"tools,omitempty"`
	Options             normalizedCallOptions `json:"options"`
	ToolChoice          string                `json:"tool_choice,omitempty"`
	ProviderOptionCount int                   `json:"provider_option_count"`
}

// normalizedObjectCallPayload is the rich envelope for
// GenerateObject / StreamObject calls, including schema metadata.
type normalizedObjectCallPayload struct {
	Messages            []normalizedMessage   `json:"messages"`
	Options             normalizedCallOptions `json:"options"`
	SchemaName          string                `json:"schema_name,omitempty"`
	SchemaDescription   string                `json:"schema_description,omitempty"`
	StructuredOutput    bool                  `json:"structured_output"`
	ProviderOptionCount int                   `json:"provider_option_count"`
}

// normalizedResponsePayload is the rich envelope for persisted model
// responses. It includes the full content parts, finish reason, token
// usage breakdown, and any provider warnings.
type normalizedResponsePayload struct {
	Content      []normalizedContentPart `json:"content"`
	FinishReason string                  `json:"finish_reason"`
	Usage        normalizedUsage         `json:"usage"`
	Warnings     []normalizedWarning     `json:"warnings,omitempty"`
}

// normalizedObjectResponsePayload is the rich envelope for
// structured-output responses. Raw text is bounded to length only.
type normalizedObjectResponsePayload struct {
	RawTextLength    int                 `json:"raw_text_length"`
	FinishReason     string              `json:"finish_reason"`
	Usage            normalizedUsage     `json:"usage"`
	Warnings         []normalizedWarning `json:"warnings,omitempty"`
	StructuredOutput bool                `json:"structured_output"`
}

// --------------- helper types ---------------

// normalizedMessage represents a single message in the prompt with
// its role and constituent parts.
type normalizedMessage struct {
	Role  string                  `json:"role"`
	Parts []normalizedMessagePart `json:"parts"`
}

// MaxMessagePartTextLength is the rune limit for bounded text stored
// in request message parts. Longer text is truncated with an ellipsis.
const MaxMessagePartTextLength = 10_000

// maxStreamDebugTextBytes caps accumulated streamed text persisted in
// debug responses.
const maxStreamDebugTextBytes = 50_000

// normalizedMessagePart captures the type and bounded metadata for a
// single part within a prompt message. Text-like payloads are truncated
// to MaxMessagePartTextLength runes so request payloads stay bounded
// while still giving the debug panel readable content.
type normalizedMessagePart struct {
	Type       string `json:"type"`
	Text       string `json:"text,omitempty"`
	TextLength int    `json:"text_length,omitempty"`
	Filename   string `json:"filename,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	Result     string `json:"result,omitempty"`
}

// normalizedTool captures tool identity along with any JSON input
// schema needed by the debug panel.
type normalizedTool struct {
	Type           string          `json:"type"`
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	ID             string          `json:"id,omitempty"`
	HasInputSchema bool            `json:"has_input_schema,omitempty"`
	InputSchema    json.RawMessage `json:"input_schema,omitempty"`
}

// normalizedContentPart captures one piece of the model response.
// Text payloads are bounded to MaxMessagePartTextLength runes;
// TextLength stores the original rune count for truncation detection.
// Tool-call arguments are similarly bounded, and file data is never
// stored.
type normalizedContentPart struct {
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	TextLength  int    `json:"text_length,omitempty"`
	ToolCallID  string `json:"tool_call_id,omitempty"`
	ToolName    string `json:"tool_name,omitempty"`
	Arguments   string `json:"arguments,omitempty"`
	Result      string `json:"result,omitempty"`
	InputLength int    `json:"input_length,omitempty"`
	MediaType   string `json:"media_type,omitempty"`
	SourceType  string `json:"source_type,omitempty"`
	Title       string `json:"title,omitempty"`
	URL         string `json:"url,omitempty"`
}

// normalizedUsage mirrors fantasy.Usage with the full token
// breakdown so the debug panel can display cost/cache info.
type normalizedUsage struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
	ReasoningTokens     int64 `json:"reasoning_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
}

// normalizedWarning captures a single provider warning.
type normalizedWarning struct {
	Type    string `json:"type"`
	Setting string `json:"setting,omitempty"`
	Details string `json:"details,omitempty"`
	Message string `json:"message,omitempty"`
}

type normalizedErrorPayload struct {
	Message        string `json:"message"`
	Type           string `json:"type"`
	ContextError   string `json:"context_error,omitempty"`
	ProviderTitle  string `json:"provider_title,omitempty"`
	ProviderStatus int    `json:"provider_status,omitempty"`
	IsRetryable    bool   `json:"is_retryable,omitempty"`
}

type streamSummary struct {
	FinishReason   string `json:"finish_reason,omitempty"`
	TextDeltaCount int    `json:"text_delta_count"`
	ToolCallCount  int    `json:"tool_call_count"`
	SourceCount    int    `json:"source_count"`
	WarningCount   int    `json:"warning_count"`
	ErrorCount     int    `json:"error_count"`
	LastError      string `json:"last_error,omitempty"`
	PartCount      int    `json:"part_count"`
}

type objectStreamSummary struct {
	FinishReason     string `json:"finish_reason,omitempty"`
	ObjectPartCount  int    `json:"object_part_count"`
	TextDeltaCount   int    `json:"text_delta_count"`
	ErrorCount       int    `json:"error_count"`
	LastError        string `json:"last_error,omitempty"`
	WarningCount     int    `json:"warning_count"`
	PartCount        int    `json:"part_count"`
	StructuredOutput bool   `json:"structured_output"`
}

func (d *debugModel) Generate(
	ctx context.Context,
	call fantasy.Call,
) (*fantasy.Response, error) {
	if d.svc == nil {
		return d.inner.Generate(ctx, call)
	}
	if d.opts.ErrorsOnly {
		resp, err := d.inner.Generate(ctx, call)
		if failure := callFailure("Generate", resp, err); failure != nil {
			d.captureError(ctx, OperationGenerate, failure, nil)
		}
		return resp, err
	}
	if _, ok := RunFromContext(ctx); !ok {
		return d.inner.Generate(ctx, call)
	}

	handle, enrichedCtx := beginStep(ctx, d.svc, d.opts, OperationGenerate,
		normalizeCall(call))
	if handle == nil {
		return d.inner.Generate(ctx, call)
	}

	resp, err := d.inner.Generate(enrichedCtx, call)
	if err != nil {
		handle.finish(ctx, stepStatusForError(err), nil, nil, normalizeError(ctx, err), nil)
		return nil, err
	}
	if resp == nil {
		err = xerrors.Errorf("Generate: %w", ErrNilModelResult)
		handle.finish(ctx, StatusError, nil, nil, normalizeError(ctx, err), nil)
		return nil, err
	}

	handle.finish(ctx, StatusCompleted, normalizeResponse(resp), &resp.Usage, nil, nil)
	return resp, nil
}

func (d *debugModel) Stream(
	ctx context.Context,
	call fantasy.Call,
) (fantasy.StreamResponse, error) {
	if d.svc == nil {
		return d.inner.Stream(ctx, call)
	}
	if d.opts.ErrorsOnly {
		seq, err := d.inner.Stream(ctx, call)
		if failure := callFailure("Stream", seq, err); failure != nil {
			d.captureError(ctx, OperationStream, failure, nil)
			return seq, err
		}
		return captureStreamErrors(ctx, d, OperationStream, seq, func(part fantasy.StreamPart) error {
			return part.Error
		}, nil), nil
	}
	if _, ok := RunFromContext(ctx); !ok {
		return d.inner.Stream(ctx, call)
	}

	handle, enrichedCtx := beginStep(ctx, d.svc, d.opts, OperationStream,
		normalizeCall(call))
	if handle == nil {
		return d.inner.Stream(ctx, call)
	}

	seq, err := d.inner.Stream(enrichedCtx, call)
	if err != nil {
		handle.finish(ctx, stepStatusForError(err), nil, nil, normalizeError(ctx, err), nil)
		return nil, err
	}
	if seq == nil {
		err = xerrors.Errorf("Stream: %w", ErrNilModelResult)
		handle.finish(ctx, StatusError, nil, nil, normalizeError(ctx, err), nil)
		return nil, err
	}

	return wrapStreamSeq(ctx, handle, seq), nil
}

func (d *debugModel) GenerateObject(
	ctx context.Context,
	call fantasy.ObjectCall,
) (*fantasy.ObjectResponse, error) {
	if d.svc == nil {
		return d.inner.GenerateObject(ctx, call)
	}
	if d.opts.ErrorsOnly {
		resp, err := d.inner.GenerateObject(ctx, call)
		if failure := callFailure("GenerateObject", resp, err); failure != nil {
			d.captureError(ctx, OperationGenerate, failure, map[string]any{"structured_output": true})
		}
		return resp, err
	}
	if _, ok := RunFromContext(ctx); !ok {
		return d.inner.GenerateObject(ctx, call)
	}

	handle, enrichedCtx := beginStep(ctx, d.svc, d.opts, OperationGenerate,
		normalizeObjectCall(call))
	if handle == nil {
		return d.inner.GenerateObject(ctx, call)
	}

	resp, err := d.inner.GenerateObject(enrichedCtx, call)
	if err != nil {
		handle.finish(ctx, stepStatusForError(err), nil, nil, normalizeError(ctx, err),
			map[string]any{"structured_output": true})
		return nil, err
	}
	if resp == nil {
		err = xerrors.Errorf("GenerateObject: %w", ErrNilModelResult)
		handle.finish(ctx, StatusError, nil, nil, normalizeError(ctx, err),
			map[string]any{"structured_output": true})
		return nil, err
	}

	handle.finish(ctx, StatusCompleted, normalizeObjectResponse(resp), &resp.Usage,
		nil, map[string]any{"structured_output": true})
	return resp, nil
}

func (d *debugModel) StreamObject(
	ctx context.Context,
	call fantasy.ObjectCall,
) (fantasy.ObjectStreamResponse, error) {
	if d.svc == nil {
		return d.inner.StreamObject(ctx, call)
	}
	if d.opts.ErrorsOnly {
		metadata := map[string]any{"structured_output": true}
		seq, err := d.inner.StreamObject(ctx, call)
		if failure := callFailure("StreamObject", seq, err); failure != nil {
			d.captureError(ctx, OperationStream, failure, metadata)
			return seq, err
		}
		return captureStreamErrors(ctx, d, OperationStream, seq, func(part fantasy.ObjectStreamPart) error {
			return part.Error
		}, metadata), nil
	}
	if _, ok := RunFromContext(ctx); !ok {
		return d.inner.StreamObject(ctx, call)
	}

	handle, enrichedCtx := beginStep(ctx, d.svc, d.opts, OperationStream,
		normalizeObjectCall(call))
	if handle == nil {
		return d.inner.StreamObject(ctx, call)
	}

	seq, err := d.inner.StreamObject(enrichedCtx, call)
	if err != nil {
		handle.finish(ctx, stepStatusForError(err), nil, nil, normalizeError(ctx, err),
			map[string]any{"structured_output": true})
		return nil, err
	}
	if seq == nil {
		err = xerrors.Errorf("StreamObject: %w", ErrNilModelResult)
		handle.finish(ctx, StatusError, nil, nil, normalizeError(ctx, err),
			map[string]any{"structured_output": true})
		return nil, err
	}

	return wrapObjectStreamSeq(ctx, handle, seq), nil
}

// callFailure returns the error a model call failed with, treating a nil
// result as ErrNilModelResult. It returns nil for a successful call.
func callFailure(method string, result any, err error) error {
	if err == nil && isNilInterfaceValue(result) {
		return xerrors.Errorf("%s: %w", method, ErrNilModelResult)
	}
	return err
}

// captureStreamErrors passes seq through unchanged and records the first
// error part in error-only mode.
func captureStreamErrors[T any](
	ctx context.Context,
	d *debugModel,
	op Operation,
	seq iter.Seq[T],
	partError func(T) error,
	metadata any,
) iter.Seq[T] {
	if _, ok := errorRunEnsurerFromContext(ctx); !ok {
		return seq
	}
	return func(yield func(T) bool) {
		captured := false
		seq(func(part T) bool {
			if err := partError(part); err != nil && !captured {
				captured = true
				d.captureError(ctx, op, err, metadata)
			}
			return yield(part)
		})
	}
}

// captureError records err as a failed step when ctx is marked for
// error-only recording and err is an unexpected failure. Cancellations and
// errors with a specific classification, such as auth, rate limits, or
// timeouts, already explain themselves to the user and are skipped.
func (d *debugModel) captureError(ctx context.Context, op Operation, err error, metadata any) {
	if stepStatusForError(err) != StatusError ||
		chaterror.Classify(err).Kind != codersdk.ChatErrorKindGeneric {
		return
	}
	ensure, ok := errorRunEnsurerFromContext(ctx)
	if !ok {
		return
	}
	rc, ok := ensure(ctx)
	if !ok || rc == nil || rc.RunID == uuid.Nil {
		return
	}
	chatID := d.opts.ChatID
	if chatID == uuid.Nil {
		chatID = rc.ChatID
	}

	writeCtx, cancel := stepFinalizeContext(ctx)
	defer cancel()
	step, createErr := d.svc.CreateStep(writeCtx, CreateStepParams{
		RunID:               rc.RunID,
		ChatID:              chatID,
		Operation:           op,
		Status:              StatusError,
		HistoryTipMessageID: rc.HistoryTipMessageID,
	})
	if createErr != nil {
		d.svc.log.Warn(ctx, "failed to create chat debug error step",
			slog.Error(createErr),
			slog.F("chat_id", chatID),
			slog.F("run_id", rc.RunID),
			slog.F("operation", op),
		)
		return
	}
	if _, updateErr := d.svc.UpdateStep(writeCtx, UpdateStepParams{
		ID:         step.ID,
		ChatID:     chatID,
		Status:     StatusError,
		Error:      normalizeError(ctx, err),
		Metadata:   metadata,
		FinishedAt: d.svc.clock.Now(),
	}); updateErr != nil {
		d.svc.log.Warn(ctx, "failed to finalize chat debug error step",
			slog.Error(updateErr),
			slog.F("step_id", step.ID),
			slog.F("chat_id", chatID),
		)
	}
}

func (d *debugModel) Provider() string {
	return d.inner.Provider()
}

func (d *debugModel) Model() string {
	return d.inner.Model()
}

type streamStep struct {
	ctx    context.Context
	handle *stepHandle

	// A mutex rather than sync.Once lets cancellation defer to the iterator
	// when complete is set, preserving the response and usage payloads.
	mu        sync.Mutex
	finalized bool
	complete  atomic.Bool

	stop func() bool
}

func newStreamStep(ctx context.Context, handle *stepHandle) *streamStep {
	s := &streamStep{ctx: ctx, handle: handle}
	// Finalize a dropped or abandoned stream when ctx ends so the step
	// does not stay in progress.
	s.stop = context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.finalized || s.complete.Load() {
			return
		}
		s.finalizeLocked(StatusInterrupted, nil, nil, nil, nil)
	})
	return s
}

func (s *streamStep) finish(status Status, out *streamOutcome, payload func() (resp, metadata any)) {
	s.stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finalized {
		return
	}
	resp, metadata := payload()
	var usage any
	if out.finished {
		usage = &out.usage
	}
	s.finalizeLocked(status, resp, usage, out.err, metadata)
}

func (s *streamStep) finalizeLocked(status Status, resp, usage, errPayload, metadata any) {
	s.finalized = true
	s.handle.finish(s.ctx, status, resp, usage, errPayload, metadata)
}

type streamOutcome struct {
	status       Status
	finished     bool
	finishReason fantasy.FinishReason
	usage        fantasy.Usage
	err          any
	errorCount   int
	lastError    string
}

// Mark completion before yielding so cancellation while the consumer holds
// the finish part leaves finalization to the iterator.
func (o *streamOutcome) observeFinish(step *streamStep, reason fantasy.FinishReason, usage fantasy.Usage) {
	o.finished = true
	o.finishReason = reason
	o.usage = usage
	step.complete.Store(true)
}

func (o *streamOutcome) observeError(ctx context.Context, err error) {
	o.errorCount++
	if err != nil {
		o.lastError = err.Error()
		o.err = normalizeError(ctx, err)
	} else {
		o.lastError = "stream error part with nil error"
		o.err = map[string]string{"error": "stream error part with nil error"}
	}
	o.status = streamErrorStatus(o.status, err)
}

// Stopping at the finish part is not an interruption.
func (o *streamOutcome) stoppedStatus() Status {
	switch {
	case o.status == StatusError:
		return StatusError
	case o.finished:
		return StatusCompleted
	default:
		return StatusInterrupted
	}
}

// A clean iterator exit without a finish part can still mean truncated output.
func (o *streamOutcome) endedStatus() Status {
	if o.status == StatusCompleted && !o.finished {
		return StatusInterrupted
	}
	return o.status
}

func wrapStreamSeq(
	ctx context.Context,
	handle *stepHandle,
	seq iter.Seq[fantasy.StreamPart],
) fantasy.StreamResponse {
	step := newStreamStep(ctx, handle)
	return func(yield func(fantasy.StreamPart) bool) {
		var (
			summary          streamSummary
			out              = streamOutcome{status: StatusCompleted}
			content          []normalizedContentPart
			currentText      *strings.Builder
			currentTextIdx   int
			argBuilders      = make(map[string]*strings.Builder)
			warnings         []normalizedWarning
			streamDebugBytes int
		)

		finalize := func(status Status) {
			step.finish(status, &out, func() (any, any) {
				summary.FinishReason = string(out.finishReason)
				summary.ErrorCount = out.errorCount
				summary.LastError = out.lastError
				materializeStreamContent(content, currentText, currentTextIdx, argBuilders)
				resp := normalizedResponsePayload{
					Content:      content,
					FinishReason: string(out.finishReason),
					Usage:        normalizeUsage(out.usage),
					Warnings:     warnings,
				}
				return resp, map[string]any{"stream_summary": summary}
			})
		}

		seq(func(part fantasy.StreamPart) bool {
			summary.PartCount++
			summary.WarningCount += len(part.Warnings)
			if len(part.Warnings) > 0 {
				warnings = append(warnings, normalizeWarnings(part.Warnings)...)
			}

			switch part.Type {
			case fantasy.StreamPartTypeTextDelta:
				summary.TextDeltaCount++
			case fantasy.StreamPartTypeReasoningStart,
				fantasy.StreamPartTypeReasoningDelta:
			case fantasy.StreamPartTypeToolCall:
				summary.ToolCallCount++
			case fantasy.StreamPartTypeToolResult:
			case fantasy.StreamPartTypeSource:
				summary.SourceCount++
			case fantasy.StreamPartTypeFinish:
				out.observeFinish(step, part.FinishReason, part.Usage)
			}

			content, currentText, currentTextIdx = appendNormalizedStreamContent(
				content, currentText, currentTextIdx, argBuilders, part, &streamDebugBytes)

			if part.Type == fantasy.StreamPartTypeError || part.Error != nil {
				out.observeError(ctx, part.Error)
			}

			if !yield(part) {
				finalize(out.stoppedStatus())
				return false
			}
			return true
		})
		finalize(out.endedStatus())
	}
}

func wrapObjectStreamSeq(
	ctx context.Context,
	handle *stepHandle,
	seq iter.Seq[fantasy.ObjectStreamPart],
) fantasy.ObjectStreamResponse {
	step := newStreamStep(ctx, handle)
	return func(yield func(fantasy.ObjectStreamPart) bool) {
		var (
			summary       = objectStreamSummary{StructuredOutput: true}
			out           = streamOutcome{status: StatusCompleted}
			rawTextLength int
			warnings      []normalizedWarning
		)

		finalize := func(status Status) {
			step.finish(status, &out, func() (any, any) {
				summary.FinishReason = string(out.finishReason)
				summary.ErrorCount = out.errorCount
				summary.LastError = out.lastError
				resp := normalizedObjectResponsePayload{
					RawTextLength:    rawTextLength,
					FinishReason:     string(out.finishReason),
					Usage:            normalizeUsage(out.usage),
					Warnings:         warnings,
					StructuredOutput: true,
				}
				return resp, map[string]any{"structured_output": true, "stream_summary": summary}
			})
		}

		seq(func(part fantasy.ObjectStreamPart) bool {
			summary.PartCount++
			summary.WarningCount += len(part.Warnings)
			if len(part.Warnings) > 0 {
				warnings = append(warnings, normalizeWarnings(part.Warnings)...)
			}

			switch part.Type {
			case fantasy.ObjectStreamPartTypeObject:
				summary.ObjectPartCount++
			case fantasy.ObjectStreamPartTypeTextDelta:
				summary.TextDeltaCount++
				rawTextLength += utf8.RuneCountInString(part.Delta)
			case fantasy.ObjectStreamPartTypeFinish:
				out.observeFinish(step, part.FinishReason, part.Usage)
			}

			if part.Type == fantasy.ObjectStreamPartTypeError || part.Error != nil {
				out.observeError(ctx, part.Error)
			}

			if !yield(part) {
				finalize(out.stoppedStatus())
				return false
			}
			return true
		})
		finalize(out.endedStatus())
	}
}

// --------------- helper functions ---------------

// normalizeMessages converts a fantasy.Prompt into a slice of
// normalizedMessage values with bounded part metadata.
func normalizeMessages(prompt fantasy.Prompt) []normalizedMessage {
	msgs := make([]normalizedMessage, 0, len(prompt))
	for _, m := range prompt {
		msgs = append(msgs, normalizedMessage{
			Role:  string(m.Role),
			Parts: normalizeMessageParts(m.Content),
		})
	}
	return msgs
}

// boundText truncates s to MaxMessagePartTextLength runes, appending
// an ellipsis if truncation occurs.
func boundText(s string) string {
	return stringutil.Truncate(s, MaxMessagePartTextLength, stringutil.TruncateWithEllipsis)
}

// safeMarshalJSON marshals value to JSON. On failure it returns a
// diagnostic error object rather than panicking, which is appropriate
// for debug telemetry where a marshal failure should not crash the
// caller.
func safeMarshalJSON(label string, value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		fallback, fallbackErr := json.Marshal(map[string]string{
			"error": fmt.Sprintf("chatdebug: failed to marshal %s: %v", label, err),
		})
		if fallbackErr == nil {
			return append(json.RawMessage(nil), fallback...)
		}
		return json.RawMessage(`{"error":"chatdebug: failed to marshal value"}`)
	}
	return append(json.RawMessage(nil), data...)
}

// appendStreamContentText accumulates a delta into the current
// text/reasoning run.
func appendStreamContentText(
	content []normalizedContentPart,
	currentText *strings.Builder,
	currentTextIdx int,
	partType string,
	delta string,
	streamDebugBytes *int,
) ([]normalizedContentPart, *strings.Builder, int) {
	if delta == "" {
		return content, currentText, currentTextIdx
	}

	remaining := maxStreamDebugTextBytes
	if streamDebugBytes != nil {
		remaining -= *streamDebugBytes
	}
	if remaining <= 0 {
		return content, currentText, currentTextIdx
	}
	if len(delta) > remaining {
		cut := 0
		for _, r := range delta {
			size := utf8.RuneLen(r)
			if size < 0 {
				size = 1
			}
			if cut+size > remaining {
				break
			}
			cut += size
		}
		delta = delta[:cut]
	}
	if delta == "" {
		return content, currentText, currentTextIdx
	}

	if len(content) == 0 || content[len(content)-1].Type != partType {
		// A different-typed part is interrupting (or this is the
		// first part): flush the outgoing run into content now, since
		// currentText is about to be replaced and materializeStreamContent
		// only ever sees whichever run is still open at the end.
		if currentText != nil && currentTextIdx < len(content) {
			content[currentTextIdx].Text = currentText.String()
		}
		content = append(content, normalizedContentPart{Type: partType})
		currentText = &strings.Builder{}
		currentTextIdx = len(content) - 1
	}
	_, _ = currentText.WriteString(delta)
	if streamDebugBytes != nil {
		*streamDebugBytes += len(delta)
	}
	return content, currentText, currentTextIdx
}

// appendStreamToolInput accumulates incremental tool-input deltas
// per tool call ID so that parallel or sequential tool invocations
// remain distinguishable in interrupted stream debug payloads.
func appendStreamToolInput(
	content []normalizedContentPart,
	argBuilders map[string]*strings.Builder,
	part fantasy.StreamPart,
	streamDebugBytes *int,
) []normalizedContentPart {
	if part.Delta == "" {
		return content
	}

	remaining := maxStreamDebugTextBytes
	if streamDebugBytes != nil {
		remaining -= *streamDebugBytes
	}
	if remaining <= 0 {
		return content
	}
	delta := part.Delta
	if len(delta) > remaining {
		cut := 0
		for _, r := range delta {
			size := utf8.RuneLen(r)
			if size < 0 {
				size = 1
			}
			if cut+size > remaining {
				break
			}
			cut += size
		}
		delta = delta[:cut]
	}
	if delta == "" {
		return content
	}

	// argBuilders indexes by ToolCallID directly, so resuming an
	// interleaved call needs no scan through content.
	b := argBuilders[part.ID]
	if b == nil {
		b = &strings.Builder{}
		argBuilders[part.ID] = b
		content = append(content, normalizedContentPart{
			Type:       "tool_input",
			ToolCallID: part.ID,
			ToolName:   part.ToolCallName,
		})
	}
	_, _ = b.WriteString(delta)
	if streamDebugBytes != nil {
		*streamDebugBytes += len(delta)
	}
	return content
}

func canonicalContentType(partType string) string {
	switch partType {
	case string(fantasy.StreamPartTypeToolCall), string(fantasy.ContentTypeToolCall):
		return string(fantasy.ContentTypeToolCall)
	case string(fantasy.StreamPartTypeToolResult), string(fantasy.ContentTypeToolResult):
		return string(fantasy.ContentTypeToolResult)
	default:
		return partType
	}
}

// materializeStreamContent copies currentText (if any) and each
// argBuilders entry into the corresponding content part's
// Text/Arguments. It should be called once, after streaming completes
// and before content is read. It is safe to call more than once.
func materializeStreamContent(
	content []normalizedContentPart,
	currentText *strings.Builder,
	currentTextIdx int,
	argBuilders map[string]*strings.Builder,
) {
	if currentText != nil && currentTextIdx < len(content) {
		content[currentTextIdx].Text = currentText.String()
	}
	for i := range content {
		if content[i].Type != "tool_input" {
			continue
		}
		if b, ok := argBuilders[content[i].ToolCallID]; ok {
			content[i].Arguments = b.String()
		}
	}
}

func appendNormalizedStreamContent(
	content []normalizedContentPart,
	currentText *strings.Builder,
	currentTextIdx int,
	argBuilders map[string]*strings.Builder,
	part fantasy.StreamPart,
	streamDebugBytes *int,
) ([]normalizedContentPart, *strings.Builder, int) {
	switch part.Type {
	case fantasy.StreamPartTypeTextDelta:
		return appendStreamContentText(content, currentText, currentTextIdx, "text", part.Delta, streamDebugBytes)
	case fantasy.StreamPartTypeReasoningStart, fantasy.StreamPartTypeReasoningDelta:
		return appendStreamContentText(content, currentText, currentTextIdx, "reasoning", part.Delta, streamDebugBytes)
	case fantasy.StreamPartTypeToolInputStart,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputEnd:
		// Incremental tool input parts are emitted before the final
		// tool_call summary. Attribute each chunk to its tool call
		// so interrupted streams can reconstruct which partial input
		// belonged to which invocation.
		content = appendStreamToolInput(content, argBuilders, part, streamDebugBytes)
		return content, currentText, currentTextIdx
	case fantasy.StreamPartTypeToolCall:
		content = append(content, normalizedContentPart{
			Type:        canonicalContentType(string(part.Type)),
			ToolCallID:  part.ID,
			ToolName:    part.ToolCallName,
			Arguments:   boundText(part.ToolCallInput),
			InputLength: utf8.RuneCountInString(part.ToolCallInput),
		})
		return content, currentText, currentTextIdx
	case fantasy.StreamPartTypeToolResult:
		content = append(content, normalizedContentPart{
			Type:       canonicalContentType(string(part.Type)),
			ToolCallID: part.ID,
			ToolName:   part.ToolCallName,
			Result:     boundText(part.ToolCallInput),
		})
		return content, currentText, currentTextIdx
	case fantasy.StreamPartTypeSource:
		content = append(content, normalizedContentPart{
			Type:       string(part.Type),
			SourceType: string(part.SourceType),
			Title:      part.Title,
			URL:        part.URL,
			ToolCallID: part.SourceToolCallID,
		})
		return content, currentText, currentTextIdx
	default:
		return content, currentText, currentTextIdx
	}
}

func normalizeToolResultOutput(output fantasy.ToolResultOutputContent) string {
	switch v := output.(type) {
	case fantasy.ToolResultOutputContentText:
		return boundText(v.Text)
	case *fantasy.ToolResultOutputContentText:
		if v == nil {
			return ""
		}
		return boundText(v.Text)
	case fantasy.ToolResultOutputContentError:
		if v.Error == nil {
			return ""
		}
		return boundText(v.Error.Error())
	case *fantasy.ToolResultOutputContentError:
		if v == nil || v.Error == nil {
			return ""
		}
		return boundText(v.Error.Error())
	case fantasy.ToolResultOutputContentMedia:
		if v.Text != "" {
			return boundText(v.Text)
		}
		if v.MediaType == "" {
			return "[media output]"
		}
		return fmt.Sprintf("[media output: %s]", v.MediaType)
	case *fantasy.ToolResultOutputContentMedia:
		if v == nil {
			return ""
		}
		if v.Text != "" {
			return boundText(v.Text)
		}
		if v.MediaType == "" {
			return "[media output]"
		}
		return fmt.Sprintf("[media output: %s]", v.MediaType)
	default:
		if output == nil {
			return ""
		}
		return boundText(string(safeMarshalJSON("tool result output", output)))
	}
}

// isNilInterfaceValue reports whether v is nil or holds a nil pointer,
// map, slice, channel, or func.
func isNilInterfaceValue(v any) bool {
	if v == nil {
		return true
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

// normalizeMessageParts extracts type and bounded metadata from each
// MessagePart. Text-like payloads are bounded to
// MaxMessagePartTextLength runes so the debug panel can display
// readable content.
func normalizeMessageParts(parts []fantasy.MessagePart) []normalizedMessagePart {
	result := make([]normalizedMessagePart, 0, len(parts))
	for _, p := range parts {
		if isNilInterfaceValue(p) {
			continue
		}
		np := normalizedMessagePart{
			Type: canonicalContentType(string(p.GetType())),
		}
		switch v := p.(type) {
		case fantasy.TextPart:
			np.Text = boundText(v.Text)
			np.TextLength = utf8.RuneCountInString(v.Text)
		case *fantasy.TextPart:
			np.Text = boundText(v.Text)
			np.TextLength = utf8.RuneCountInString(v.Text)
		case fantasy.ReasoningPart:
			np.Text = boundText(v.Text)
			np.TextLength = utf8.RuneCountInString(v.Text)
		case *fantasy.ReasoningPart:
			np.Text = boundText(v.Text)
			np.TextLength = utf8.RuneCountInString(v.Text)
		case fantasy.FilePart:
			np.Filename = v.Filename
			np.MediaType = v.MediaType
		case *fantasy.FilePart:
			np.Filename = v.Filename
			np.MediaType = v.MediaType
		case fantasy.ToolCallPart:
			np.ToolCallID = v.ToolCallID
			np.ToolName = v.ToolName
			np.Arguments = boundText(v.Input)
		case *fantasy.ToolCallPart:
			np.ToolCallID = v.ToolCallID
			np.ToolName = v.ToolName
			np.Arguments = boundText(v.Input)
		case fantasy.ToolResultPart:
			np.ToolCallID = v.ToolCallID
			np.Result = normalizeToolResultOutput(v.Output)
		case *fantasy.ToolResultPart:
			np.ToolCallID = v.ToolCallID
			np.Result = normalizeToolResultOutput(v.Output)
		}
		result = append(result, np)
	}
	return result
}

// normalizeTools converts the tool list into lightweight descriptors.
// Function tool schemas are preserved so the debug panel can render
// parameter details without re-fetching provider metadata.
func normalizeTools(tools []fantasy.Tool) []normalizedTool {
	if len(tools) == 0 {
		return nil
	}
	result := make([]normalizedTool, 0, len(tools))
	for _, t := range tools {
		if isNilInterfaceValue(t) {
			continue
		}
		nt := normalizedTool{
			Type: string(t.GetType()),
			Name: t.GetName(),
		}
		switch v := t.(type) {
		case fantasy.FunctionTool:
			nt.Description = v.Description
			nt.HasInputSchema = len(v.InputSchema) > 0
			if nt.HasInputSchema {
				nt.InputSchema = safeMarshalJSON(
					fmt.Sprintf("tool %q input schema", v.Name),
					v.InputSchema,
				)
			}
		case *fantasy.FunctionTool:
			nt.Description = v.Description
			nt.HasInputSchema = len(v.InputSchema) > 0
			if nt.HasInputSchema {
				nt.InputSchema = safeMarshalJSON(
					fmt.Sprintf("tool %q input schema", v.Name),
					v.InputSchema,
				)
			}
		case fantasy.ProviderDefinedTool:
			nt.ID = v.ID
		case *fantasy.ProviderDefinedTool:
			nt.ID = v.ID
		case fantasy.ExecutableProviderTool:
			nt.ID = v.Definition().ID
		case *fantasy.ExecutableProviderTool:
			nt.ID = v.Definition().ID
		}
		result = append(result, nt)
	}
	return result
}

// normalizeContentParts converts the response content into a slice
// of normalizedContentPart values. Text payloads are bounded to
// MaxMessagePartTextLength runes per part; tool-call arguments are
// similarly bounded. File data is never stored.
//
// Unlike the stream path which caps total accumulated text at
// maxStreamDebugTextBytes, the Generate path bounds each part
// individually. This is intentional: stream deltas are many small
// fragments that accumulate unboundedly, while Generate responses
// contain a fixed number of discrete content parts, each
// independently bounded by MaxMessagePartTextLength.
func normalizeContentParts(content fantasy.ResponseContent) []normalizedContentPart {
	result := make([]normalizedContentPart, 0, len(content))
	for _, c := range content {
		if isNilInterfaceValue(c) {
			continue
		}
		np := normalizedContentPart{
			Type: canonicalContentType(string(c.GetType())),
		}
		switch v := c.(type) {
		case fantasy.TextContent:
			np.Text = boundText(v.Text)
			np.TextLength = utf8.RuneCountInString(v.Text)
		case *fantasy.TextContent:
			np.Text = boundText(v.Text)
			np.TextLength = utf8.RuneCountInString(v.Text)
		case fantasy.ReasoningContent:
			np.Text = boundText(v.Text)
			np.TextLength = utf8.RuneCountInString(v.Text)
		case *fantasy.ReasoningContent:
			np.Text = boundText(v.Text)
			np.TextLength = utf8.RuneCountInString(v.Text)
		case fantasy.ToolCallContent:
			np.ToolCallID = v.ToolCallID
			np.ToolName = v.ToolName
			np.Arguments = boundText(v.Input)
			np.InputLength = utf8.RuneCountInString(v.Input)
		case *fantasy.ToolCallContent:
			np.ToolCallID = v.ToolCallID
			np.ToolName = v.ToolName
			np.Arguments = boundText(v.Input)
			np.InputLength = utf8.RuneCountInString(v.Input)
		case fantasy.FileContent:
			np.MediaType = v.MediaType
		case *fantasy.FileContent:
			np.MediaType = v.MediaType
		case fantasy.SourceContent:
			np.SourceType = string(v.SourceType)
			np.Title = v.Title
			np.URL = v.URL
			np.ToolCallID = v.ToolCallID
		case *fantasy.SourceContent:
			np.SourceType = string(v.SourceType)
			np.Title = v.Title
			np.URL = v.URL
			np.ToolCallID = v.ToolCallID
		case fantasy.ToolResultContent:
			np.ToolCallID = v.ToolCallID
			np.ToolName = v.ToolName
			np.Result = normalizeToolResultOutput(v.Result)
		case *fantasy.ToolResultContent:
			if v != nil {
				np.ToolCallID = v.ToolCallID
				np.ToolName = v.ToolName
				np.Result = normalizeToolResultOutput(v.Result)
			}
		}
		result = append(result, np)
	}
	return result
}

// normalizeUsage maps the full fantasy.Usage token breakdown into
// the debug-friendly normalizedUsage struct.
func normalizeUsage(u fantasy.Usage) normalizedUsage {
	return normalizedUsage{
		InputTokens:         u.InputTokens,
		OutputTokens:        u.OutputTokens,
		TotalTokens:         u.TotalTokens,
		ReasoningTokens:     u.ReasoningTokens,
		CacheCreationTokens: u.CacheCreationTokens,
		CacheReadTokens:     u.CacheReadTokens,
	}
}

// normalizeWarnings converts provider call warnings into their
// normalized form. Returns nil for empty input to keep JSON clean.
func normalizeWarnings(warnings []fantasy.CallWarning) []normalizedWarning {
	if len(warnings) == 0 {
		return nil
	}
	result := make([]normalizedWarning, 0, len(warnings))
	for _, w := range warnings {
		result = append(result, normalizedWarning{
			Type:    string(w.Type),
			Setting: w.Setting,
			Details: w.Details,
			Message: w.Message,
		})
	}
	return result
}

// --------------- normalize functions ---------------

func normalizeCall(call fantasy.Call) normalizedCallPayload {
	payload := normalizedCallPayload{
		Messages: normalizeMessages(call.Prompt),
		Tools:    normalizeTools(call.Tools),
		Options: normalizedCallOptions{
			MaxOutputTokens:  call.MaxOutputTokens,
			Temperature:      call.Temperature,
			TopP:             call.TopP,
			TopK:             call.TopK,
			PresencePenalty:  call.PresencePenalty,
			FrequencyPenalty: call.FrequencyPenalty,
		},
		ProviderOptionCount: len(call.ProviderOptions),
	}
	if call.ToolChoice != nil {
		payload.ToolChoice = string(*call.ToolChoice)
	}
	return payload
}

func normalizeObjectCall(call fantasy.ObjectCall) normalizedObjectCallPayload {
	return normalizedObjectCallPayload{
		Messages: normalizeMessages(call.Prompt),
		Options: normalizedCallOptions{
			MaxOutputTokens:  call.MaxOutputTokens,
			Temperature:      call.Temperature,
			TopP:             call.TopP,
			TopK:             call.TopK,
			PresencePenalty:  call.PresencePenalty,
			FrequencyPenalty: call.FrequencyPenalty,
		},
		SchemaName:          call.SchemaName,
		SchemaDescription:   call.SchemaDescription,
		StructuredOutput:    true,
		ProviderOptionCount: len(call.ProviderOptions),
	}
}

func normalizeResponse(resp *fantasy.Response) normalizedResponsePayload {
	if resp == nil {
		return normalizedResponsePayload{}
	}

	return normalizedResponsePayload{
		Content:      normalizeContentParts(resp.Content),
		FinishReason: string(resp.FinishReason),
		Usage:        normalizeUsage(resp.Usage),
		Warnings:     normalizeWarnings(resp.Warnings),
	}
}

func normalizeObjectResponse(resp *fantasy.ObjectResponse) normalizedObjectResponsePayload {
	if resp == nil {
		return normalizedObjectResponsePayload{StructuredOutput: true}
	}

	return normalizedObjectResponsePayload{
		RawTextLength:    utf8.RuneCountInString(resp.RawText),
		FinishReason:     string(resp.FinishReason),
		Usage:            normalizeUsage(resp.Usage),
		Warnings:         normalizeWarnings(resp.Warnings),
		StructuredOutput: true,
	}
}

func streamErrorStatus(current Status, err error) Status {
	if current == StatusError {
		return current
	}
	if err == nil {
		return StatusError
	}
	return stepStatusForError(err)
}

func stepStatusForError(err error) Status {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return StatusInterrupted
	}
	return StatusError
}

func normalizeError(ctx context.Context, err error) normalizedErrorPayload {
	payload := normalizedErrorPayload{}
	if err == nil {
		return payload
	}

	payload.Message = err.Error()
	payload.Type = fmt.Sprintf("%T", err)
	if ctxErr := ctx.Err(); ctxErr != nil {
		payload.ContextError = ctxErr.Error()
	}

	var providerErr *fantasy.ProviderError
	if errors.As(err, &providerErr) {
		payload.ProviderTitle = providerErr.Title
		payload.ProviderStatus = providerErr.StatusCode
		payload.IsRetryable = providerErr.IsRetryable()
	}

	return payload
}
