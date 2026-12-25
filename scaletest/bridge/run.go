package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.14.0"
	"go.opentelemetry.io/otel/semconv/v1.14.0/httpconv"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/harness"
	"github.com/coder/coder/v2/scaletest/loadtestutil"
	"github.com/coder/quartz"
)

type (
	tracingContextKey struct{}
	tracingContext    struct {
		provider   string
		model      string
		stream     bool
		requestNum int
		mode       RequestMode
	}
)

type tracingTransport struct {
	cfg        Config
	underlying http.RoundTripper
}

func newTracingTransport(cfg Config, underlying http.RoundTripper) *tracingTransport {
	if underlying == nil {
		underlying = http.DefaultTransport
	}
	return &tracingTransport{
		cfg:        cfg,
		underlying: otelhttp.NewTransport(underlying),
	}
}

func (t *tracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	aibridgeCtx, hasAIBridgeCtx := req.Context().Value(tracingContextKey{}).(tracingContext)

	resp, err := t.underlying.RoundTrip(req)

	if hasAIBridgeCtx {
		ctx := req.Context()
		if resp != nil && resp.Request != nil {
			ctx = resp.Request.Context()
		}
		span := trace.SpanFromContext(ctx)
		if span.IsRecording() {
			span.SetAttributes(
				attribute.String("ai_gateway.provider", aibridgeCtx.provider),
				attribute.String("ai_gateway.model", aibridgeCtx.model),
				attribute.Bool("ai_gateway.stream", aibridgeCtx.stream),
				attribute.Int("ai_gateway.request_num", aibridgeCtx.requestNum),
				attribute.String("ai_gateway.mode", string(aibridgeCtx.mode)),
			)
		}
	}

	return resp, err
}

type Runner struct {
	client           *codersdk.Client
	cfg              Config
	strategy         requestModeStrategy
	providerStrategy ProviderStrategy

	clock      quartz.Clock
	httpClient *http.Client

	requestCount  int64
	successCount  int64
	failureCount  int64
	totalDuration time.Duration
	totalTokens   int64
}

func NewRunner(client *codersdk.Client, cfg Config) *Runner {
	return &Runner{
		client:           client,
		cfg:              cfg,
		strategy:         cfg.NewStrategy(client),
		providerStrategy: NewProviderStrategy(cfg.Provider),
		clock:            quartz.NewReal(),
		httpClient: &http.Client{
			Transport: newTracingTransport(cfg, http.DefaultTransport),
		},
	}
}

func (r *Runner) WithClock(clock quartz.Clock) *Runner {
	r.clock = clock
	return r
}

var (
	_ harness.Runnable    = &Runner{}
	_ harness.Cleanable   = &Runner{}
	_ harness.Collectable = &Runner{}
)

func (r *Runner) Run(ctx context.Context, id string, logs io.Writer) error {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	logs = loadtestutil.NewSyncWriter(logs)
	logger := slog.Make(sloghuman.Sink(logs)).Leveled(slog.LevelDebug)

	requestURL, token, err := r.strategy.Setup(ctx, id, logs)
	if err != nil {
		return xerrors.Errorf("strategy setup: %w", err)
	}

	requestCount := r.cfg.RequestCount
	if requestCount <= 0 {
		requestCount = 1
	}

	model := r.providerStrategy.DefaultModel()

	logger.Info(ctx, "bridge runner is ready",
		slog.F("request_count", requestCount),
		slog.F("model", model),
		slog.F("stream", r.cfg.Stream),
	)

	for i := 0; i < requestCount; i++ {
		r.requestCount++
		if err := r.makeRequest(ctx, logger, requestURL, token, model, i); err != nil {
			logger.Warn(ctx, "bridge request failed",
				slog.F("request_num", i+1),
				slog.F("error_type", "request_failed"),
				slog.Error(err),
			)
			r.cfg.Metrics.AddError("request")
			r.cfg.Metrics.AddRequest("failure")
			r.failureCount++

			// Continue making requests even if one fails
			continue
		}
		r.successCount++
		r.cfg.Metrics.AddRequest("success")
	}

	logger.Info(ctx, "bridge runner completed",
		slog.F("total_requests", r.requestCount),
		slog.F("success", r.successCount),
		slog.F("failure", r.failureCount),
	)

	// Fail the run if any request failed
	if r.failureCount > 0 {
		return xerrors.Errorf("bridge runner failed: %d out of %d requests failed", r.failureCount, requestCount)
	}

	return nil
}

func (r *Runner) makeRequest(ctx context.Context, logger slog.Logger, url, token, model string, requestNum int) error {
	// Measure the whole attempt, including failures and reading the full
	// response body. This runs after the deferred body close below.
	start := r.clock.Now()
	defer func() {
		duration := r.clock.Since(start)
		r.totalDuration += duration
		r.cfg.Metrics.ObserveDuration(duration.Seconds())
	}()

	ctx = context.WithValue(ctx, tracingContextKey{}, tracingContext{
		provider:   r.cfg.Provider,
		model:      model,
		stream:     r.cfg.Stream,
		requestNum: requestNum + 1,
		mode:       r.cfg.Mode,
	})

	// Set timeout per request
	ctx, cancel := context.WithTimeout(ctx, r.cfg.HTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(r.cfg.RequestBody))
	if err != nil {
		return xerrors.Errorf("create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	logger.Debug(ctx, "making bridge request",
		slog.F("url", url),
		slog.F("request_num", requestNum+1),
		slog.F("model", model),
	)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		span := trace.SpanFromContext(req.Context())
		if span.IsRecording() {
			span.RecordError(err)
		}
		logger.Warn(ctx, "request failed during execution",
			slog.F("request_num", requestNum+1),
			slog.Error(err),
		)
		return xerrors.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	span := trace.SpanFromContext(req.Context())
	if span.IsRecording() {
		span.SetAttributes(semconv.HTTPStatusCodeKey.Int(resp.StatusCode))
		span.SetStatus(httpconv.ClientStatus(resp.StatusCode))
	}

	// Errors and logs never include response content: bodies from providers
	// or the gateway may echo secrets or attacker-controlled text.
	if resp.StatusCode != http.StatusOK {
		err := xerrors.Errorf("request failed with status %d", resp.StatusCode)
		span.RecordError(err)
		return err
	}

	if r.cfg.Stream {
		err := r.handleStreamingResponse(ctx, logger, resp)
		if err != nil {
			span.RecordError(err)
			return err
		}
		return nil
	}

	return r.handleNonStreamingResponse(ctx, logger, resp)
}

func (r *Runner) handleNonStreamingResponse(ctx context.Context, logger slog.Logger, resp *http.Response) error {
	switch r.cfg.Provider {
	case "messages":
		return r.handleMessagesResponse(ctx, logger, resp)
	case "responses":
		return r.handleResponsesResponse(ctx, logger, resp)
	case "completions":
		return r.handleCompletionsResponse(ctx, logger, resp)
	default:
		return xerrors.Errorf("unsupported provider: %s", r.cfg.Provider)
	}
}

// hasJSONValue reports whether an optional JSON field is present and not null.
func hasJSONValue(raw json.RawMessage) bool {
	return len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// maxResponseBodyBytes bounds non-streaming response bodies, matching the
// per-event limit for streams.
const maxResponseBodyBytes = maxStreamEventBytes

// decodeResponse decodes a single JSON value from a bounded body and rejects
// trailing data.
func decodeResponse(body io.Reader, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, io.NopCloser(body), maxResponseBodyBytes))
	if err := dec.Decode(v); err != nil {
		return decodeError(err)
	}
	if _, err := dec.Token(); !xerrors.Is(err, io.EOF) {
		if err != nil {
			return decodeError(err)
		}
		return xerrors.New("decode response: trailing data after JSON value")
	}
	return nil
}

// decodeError describes a JSON decode failure without echoing input bytes.
func decodeError(err error) error {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var sizeErr *http.MaxBytesError
	switch {
	case xerrors.As(err, &sizeErr):
		return xerrors.Errorf("decode response: body exceeds %d bytes", sizeErr.Limit)
	case xerrors.As(err, &syntaxErr):
		return xerrors.Errorf("decode response: invalid JSON at offset %d", syntaxErr.Offset)
	case xerrors.As(err, &typeErr):
		return xerrors.Errorf("decode response: unexpected JSON type for field %q", typeErr.Field)
	default:
		return xerrors.Errorf("decode response: %w", err)
	}
}

func (r *Runner) handleCompletionsResponse(ctx context.Context, logger slog.Logger, resp *http.Response) error {
	var response struct {
		Choices []struct {
			Message *struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
		Error json.RawMessage `json:"error"`
	}

	if err := decodeResponse(resp.Body, &response); err != nil {
		return err
	}
	if hasJSONValue(response.Error) {
		return xerrors.New("response contains an error")
	}
	if len(response.Choices) == 0 {
		return xerrors.New("invalid response: no choices")
	}
	for _, choice := range response.Choices {
		if choice.Message == nil {
			return xerrors.New("invalid response: choice has no message")
		}
	}

	logger.Debug(ctx, "received response",
		slog.F("content_length", len(response.Choices[0].Message.Content)),
	)

	if response.Usage.TotalTokens > 0 {
		r.totalTokens += int64(response.Usage.TotalTokens)
		r.cfg.Metrics.AddTokens("input", int64(response.Usage.PromptTokens))
		r.cfg.Metrics.AddTokens("output", int64(response.Usage.CompletionTokens))
	}

	return nil
}

func (r *Runner) handleResponsesResponse(ctx context.Context, logger slog.Logger, resp *http.Response) error {
	var response struct {
		Status string `json:"status"`
		Output []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
		Error json.RawMessage `json:"error"`
	}

	if err := decodeResponse(resp.Body, &response); err != nil {
		return err
	}
	if hasJSONValue(response.Error) {
		return xerrors.New("response contains an error")
	}
	// OpenAI always sets status; the mock omits it.
	if response.Status != "" && response.Status != "completed" {
		return xerrors.New("invalid response: status is not completed")
	}
	if len(response.Output) == 0 {
		return xerrors.New("invalid response: no output")
	}

	contentLength := 0
	for _, item := range response.Output {
		if item.Role != "assistant" {
			continue
		}
		for _, content := range item.Content {
			if content.Type == "output_text" {
				contentLength += len(content.Text)
			}
		}
	}
	logger.Debug(ctx, "received response", slog.F("content_length", contentLength))

	if response.Usage.TotalTokens > 0 {
		r.totalTokens += int64(response.Usage.TotalTokens)
		r.cfg.Metrics.AddTokens("input", int64(response.Usage.InputTokens))
		r.cfg.Metrics.AddTokens("output", int64(response.Usage.OutputTokens))
	}

	return nil
}

func (r *Runner) handleMessagesResponse(ctx context.Context, logger slog.Logger, resp *http.Response) error {
	var response struct {
		Type    string `json:"type"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}

	if err := decodeResponse(resp.Body, &response); err != nil {
		return err
	}
	// Anthropic error bodies have type "error".
	if response.Type != "message" {
		return xerrors.New("invalid response: not a message")
	}
	if len(response.Content) == 0 {
		return xerrors.New("invalid response: message has no content")
	}

	// Tool-use-only messages are valid and have no text blocks.
	contentLength := 0
	for _, block := range response.Content {
		contentLength += len(block.Text)
	}
	logger.Debug(ctx, "received response", slog.F("content_length", contentLength))

	totalTokens := response.Usage.InputTokens + response.Usage.OutputTokens
	if totalTokens > 0 {
		r.totalTokens += int64(totalTokens)
		r.cfg.Metrics.AddTokens("input", int64(response.Usage.InputTokens))
		r.cfg.Metrics.AddTokens("output", int64(response.Usage.OutputTokens))
	}

	return nil
}

// maxStreamEventBytes bounds the memory used to parse one server-sent event
// line or event. The largest supported event is the mock's
// response.completed event, which repeats the whole response payload.
const maxStreamEventBytes = 16 << 20

func (r *Runner) handleStreamingResponse(ctx context.Context, logger slog.Logger, resp *http.Response) error {
	reader := bufio.NewReaderSize(resp.Body, 64<<10)
	validator := streamValidator{provider: r.cfg.Provider}
	var line []byte
	totalRead := 0
	for {
		// Check for context cancellation before each read
		if ctx.Err() != nil {
			logger.Warn(ctx, "streaming response canceled",
				slog.F("bytes_read", totalRead),
				slog.Error(ctx.Err()),
			)
			return xerrors.Errorf("stream canceled: %w", ctx.Err())
		}

		fragment, err := reader.ReadSlice('\n')
		totalRead += len(fragment)
		if len(line)+len(fragment) > maxStreamEventBytes {
			return xerrors.Errorf("invalid stream: line exceeds %d bytes", maxStreamEventBytes)
		}
		line = append(line, fragment...)
		if xerrors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(line) > 0 {
			if lineErr := validator.processLine(line); lineErr != nil {
				return xerrors.Errorf("invalid stream: %w", lineErr)
			}
			line = line[:0]
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			// Check if error is due to context cancellation
			if xerrors.Is(err, context.Canceled) || xerrors.Is(err, context.DeadlineExceeded) {
				logger.Warn(ctx, "streaming response read canceled",
					slog.F("bytes_read", totalRead),
					slog.Error(err),
				)
				return xerrors.Errorf("stream read canceled: %w", err)
			}
			logger.Warn(ctx, "streaming response read error",
				slog.F("bytes_read", totalRead),
				slog.Error(err),
			)
			return xerrors.Errorf("read stream: %w", err)
		}
	}

	if err := validator.finish(); err != nil {
		return xerrors.Errorf("invalid stream: %w", err)
	}

	if usage := validator.usage; usage.TotalTokens > 0 {
		r.totalTokens += int64(usage.TotalTokens)
		r.cfg.Metrics.AddTokens("input", int64(usage.PromptTokens))
		r.cfg.Metrics.AddTokens("output", int64(usage.CompletionTokens))
	}

	logger.Debug(ctx, "received streaming response", slog.F("bytes_read", totalRead))
	return nil
}

// streamValidator parses a server-sent event stream and checks that it
// completed successfully for the provider: no error events, at least one
// content event, and the provider's terminal event before the body ended.
// Completions streams must also carry the usage the runner requests with
// stream_options.include_usage. Its errors never include event content.
type streamValidator struct {
	provider string

	event      string
	data       []byte
	hasData    bool
	sawContent bool
	completed  bool

	hasUsage bool
	// usage is the latest completions usage. Some providers send cumulative
	// snapshots on several chunks, so the last one is authoritative.
	usage completionsUsage
}

type completionsUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func (v *streamValidator) processLine(line []byte) error {
	line = bytes.TrimRight(line, "\r\n")
	if len(line) == 0 {
		return v.dispatch()
	}
	if line[0] == ':' {
		// Comment, used for keepalives.
		return nil
	}
	field, value, _ := bytes.Cut(line, []byte(":"))
	value = bytes.TrimPrefix(value, []byte(" "))
	switch string(field) {
	case "event":
		v.event = string(value)
	case "data":
		if v.hasData {
			v.data = append(v.data, '\n')
		}
		if len(v.data)+len(value) > maxStreamEventBytes {
			return xerrors.Errorf("event exceeds %d bytes", maxStreamEventBytes)
		}
		v.data = append(v.data, value...)
		v.hasData = true
	}
	return nil
}

func (v *streamValidator) finish() error {
	// The final event may not be followed by a blank line.
	if err := v.dispatch(); err != nil {
		return err
	}
	if !v.completed {
		return xerrors.Errorf("%s stream ended without a terminal event", v.provider)
	}
	return nil
}

func (v *streamValidator) dispatch() error {
	event, data, hasData := v.event, v.data, v.hasData
	v.event, v.data, v.hasData = "", v.data[:0], false

	if event == "error" {
		return xerrors.New("error event")
	}
	if !hasData || v.completed {
		return nil
	}
	if string(data) == "[DONE]" {
		if v.provider == "completions" {
			if err := v.complete(); err != nil {
				return err
			}
			if !v.hasUsage {
				return xerrors.New("completions stream ended without usage")
			}
			if v.usage.TotalTokens <= 0 {
				return xerrors.New("completions stream usage has no tokens")
			}
		}
		return nil
	}

	var payload struct {
		Type    string            `json:"type"`
		Object  string            `json:"object"`
		Error   json.RawMessage   `json:"error"`
		Choices []json.RawMessage `json:"choices"`
		Usage   json.RawMessage   `json:"usage"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return xerrors.New("event data is not valid JSON")
	}
	if payload.Type == "error" || hasJSONValue(payload.Error) {
		return xerrors.New("error event")
	}

	switch {
	case v.provider == "completions" && hasJSONValue(payload.Usage):
		var usage completionsUsage
		if err := json.Unmarshal(payload.Usage, &usage); err != nil {
			return xerrors.New("invalid completions usage")
		}
		if usage.PromptTokens < 0 || usage.CompletionTokens < 0 || usage.TotalTokens < 0 {
			return xerrors.New("invalid completions usage: negative token count")
		}
		v.usage, v.hasUsage = usage, true
		// The usage-only chunk has no choices and is not content.
		if len(payload.Choices) > 0 {
			v.sawContent = true
		}
	case v.provider == "messages" && payload.Type == "message_stop":
		return v.complete()
	case v.provider == "responses" && (payload.Type == "response.failed" || payload.Type == "response.incomplete"):
		return xerrors.Errorf("%s event", payload.Type)
	// The mock names the event in "object" rather than "type".
	case v.provider == "responses" && (payload.Type == "response.completed" || payload.Object == "response.completed"):
		return v.complete()
	case payload.Type != "ping":
		v.sawContent = true
	}
	return nil
}

func (v *streamValidator) complete() error {
	if !v.sawContent {
		return xerrors.Errorf("%s stream has no events before its terminal event", v.provider)
	}
	v.completed = true
	return nil
}

func (r *Runner) Cleanup(ctx context.Context, id string, logs io.Writer) error {
	return r.strategy.Cleanup(ctx, id, logs)
}

func (r *Runner) GetMetrics() map[string]any {
	avgDuration := time.Duration(0)
	if r.requestCount > 0 {
		avgDuration = r.totalDuration / time.Duration(r.requestCount)
	}

	return map[string]any{
		"request_count":  r.requestCount,
		"success_count":  r.successCount,
		"failure_count":  r.failureCount,
		"total_duration": r.totalDuration.String(),
		"avg_duration":   avgDuration.String(),
		"total_tokens":   r.totalTokens,
	}
}
