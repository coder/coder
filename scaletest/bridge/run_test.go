package bridge_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	"github.com/coder/coder/v2/aibridge/fixtures"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/bridge"
	"github.com/coder/coder/v2/scaletest/createusers"
	"github.com/coder/coder/v2/scaletest/llmmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func newConfig(t *testing.T, mode bridge.RequestMode, provider string, stream bool) bridge.Config {
	t.Helper()
	cfg := bridge.Config{
		Mode:         mode,
		Provider:     provider,
		RequestCount: 1,
		Stream:       stream,
		NumMessages:  1,
		HTTPTimeout:  testutil.WaitShort,
		Metrics:      bridge.NewMetrics(prometheus.NewRegistry()),
	}
	require.NoError(t, cfg.PrepareRequestBody())
	return cfg
}

// cutBefore returns s up to the last occurrence of marker, simulating a stream
// that the server closed before sending its terminal event.
func cutBefore(t *testing.T, s, marker string) string {
	t.Helper()
	i := strings.LastIndex(s, marker)
	require.Positive(t, i, "marker %q not found", marker)
	return s[:i]
}

func TestRunnerValidatesResponses(t *testing.T) {
	t.Parallel()

	// canary stands in for credentials or attacker-controlled text that a
	// provider or gateway may echo in a response.
	const canary = "redaction-canary-6f1d0c"
	const maxEventBytes = 16 << 20

	streaming := func(fixture []byte) string { return string(fixtures.Parse(t, fixture).Streaming()) }
	nonStreaming := func(fixture []byte) string { return string(fixtures.Parse(t, fixture).NonStreaming()) }
	sse := func(events ...string) string { return strings.Join(events, "\n\n") + "\n\n" }

	cases := []struct {
		name     string
		provider string
		stream   bool
		status   int
		body     string
		wantErr  string
	}{
		// Recorded provider responses must be accepted.
		{name: "CompletionsStream", provider: "completions", stream: true, body: streaming(fixtures.OaiChatSimple)},
		{name: "Completions", provider: "completions", body: nonStreaming(fixtures.OaiChatSimple)},
		{name: "MessagesStream", provider: "messages", stream: true, body: streaming(fixtures.AntSimple)},
		{name: "Messages", provider: "messages", body: nonStreaming(fixtures.AntSimple)},
		{name: "ResponsesStream", provider: "responses", stream: true, body: streaming(fixtures.OaiResponsesStreamingSimple)},
		{name: "Responses", provider: "responses", body: nonStreaming(fixtures.OaiResponsesBlockingSimple)},
		{name: "CompletionsToolStream", provider: "completions", stream: true, body: streaming(fixtures.OaiChatSingleBuiltinTool)},
		{name: "CompletionsTool", provider: "completions", body: nonStreaming(fixtures.OaiChatSingleBuiltinTool)},
		{name: "MessagesToolStream", provider: "messages", stream: true, body: streaming(fixtures.AntSingleBuiltinTool)},
		{name: "MessagesTool", provider: "messages", body: nonStreaming(fixtures.AntSingleBuiltinTool)},
		{name: "ResponsesToolStream", provider: "responses", stream: true, body: streaming(fixtures.OaiResponsesStreamingBuiltinTool)},
		{name: "ResponsesTool", provider: "responses", body: nonStreaming(fixtures.OaiResponsesBlockingSingleBuiltinTool)},
		{name: "MessagesToolUseOnly", provider: "messages", body: `{"type":"message","content":[{"type":"tool_use","id":"toolu_1","name":"read","input":{}}],"stop_reason":"tool_use"}`},
		{name: "MessagesToolUseOnlyStream", provider: "messages", stream: true, body: sse(
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"content\":[]}}",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"read\",\"input\":{}}}",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{}\"}}",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"}}",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}",
		)},
		{name: "ResponseIDNotLogged", provider: "completions", body: `{"id":"` + canary + `","choices":[{"message":{"content":"hi"}}]}`},

		// Errors, including those relayed in a 200 stream.
		{name: "Non200", provider: "completions", status: http.StatusUnauthorized, body: `{"error":{"message":"bad key ` + canary + `"}}`, wantErr: "status 401"},
		{name: "CompletionsStreamError", provider: "completions", stream: true, body: streaming(fixtures.OaiChatMidStreamError), wantErr: "error event"},
		{name: "MessagesStreamError", provider: "messages", stream: true, body: streaming(fixtures.AntMidStreamError), wantErr: "error event"},
		{name: "ResponsesStreamError", provider: "responses", stream: true, body: streaming(fixtures.OaiResponsesStreamingStreamError), wantErr: "error event"},
		{name: "ResponsesStreamFailed", provider: "responses", stream: true, body: streaming(fixtures.OaiResponsesStreamingStreamFailure), wantErr: "response.failed event"},
		{name: "StreamErrorEventRedacted", provider: "messages", stream: true, body: sse("event: error\ndata: {\"message\":\"" + canary + "\"}"), wantErr: "error event"},

		// Streams that end early, carry no content, or exceed the parse limit.
		{name: "CompletionsStreamTruncated", provider: "completions", stream: true, body: cutBefore(t, streaming(fixtures.OaiChatSimple), "data: [DONE]"), wantErr: "without a terminal event"},
		{name: "MessagesStreamTruncated", provider: "messages", stream: true, body: cutBefore(t, streaming(fixtures.AntSimple), "event: message_stop"), wantErr: "without a terminal event"},
		{name: "ResponsesStreamTruncated", provider: "responses", stream: true, body: cutBefore(t, streaming(fixtures.OaiResponsesStreamingSimple), "event: response.completed"), wantErr: "without a terminal event"},
		{name: "StreamEmpty", provider: "completions", stream: true, body: "", wantErr: "without a terminal event"},
		{name: "StreamJSONBody", provider: "messages", stream: true, body: nonStreaming(fixtures.AntSimple), wantErr: "without a terminal event"},
		{name: "StreamInvalidData", provider: "responses", stream: true, body: "data: {\"type\":\"" + canary + "\n\n", wantErr: "not valid JSON"},
		{name: "CompletionsTerminalOnly", provider: "completions", stream: true, body: sse("data: [DONE]"), wantErr: "no events before"},
		{name: "CompletionsUsageOnly", provider: "completions", stream: true, body: sse(`data: {"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`, "data: [DONE]"), wantErr: "no events before"},
		// The runner requests stream_options.include_usage on completions streams.
		{name: "CompletionsStreamNoUsage", provider: "completions", stream: true, body: sse(`data: {"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}],"usage":null}`, "data: [DONE]"), wantErr: "without usage"},
		{name: "CompletionsStreamZeroUsage", provider: "completions", stream: true, body: sse(`data: {"choices":[{"index":0,"delta":{"content":"hi"}}]}`, `data: {"choices":[],"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`, "data: [DONE]"), wantErr: "usage has no tokens"},
		{name: "CompletionsStreamInvalidUsage", provider: "completions", stream: true, body: sse(`data: {"choices":[{"index":0,"delta":{"content":"hi"}}]}`, `data: {"choices":[],"usage":"`+canary+`"}`, "data: [DONE]"), wantErr: "invalid completions usage"},
		{name: "MessagesTerminalOnly", provider: "messages", stream: true, body: sse("event: ping\ndata: {\"type\":\"ping\"}", "event: message_stop\ndata: {\"type\":\"message_stop\"}"), wantErr: "no events before"},
		{name: "ResponsesTerminalOnly", provider: "responses", stream: true, body: sse("data: {\"type\":\"response.completed\",\"response\":{}}"), wantErr: "no events before"},
		{name: "StreamLineTooLong", provider: "completions", stream: true, body: "data: " + strings.Repeat("x", maxEventBytes), wantErr: "line exceeds"},
		{name: "StreamEventTooLarge", provider: "completions", stream: true, body: strings.Repeat("data: "+strings.Repeat("x", 1<<20)+"\n", 17), wantErr: "event exceeds"},

		// Non-streaming 200 bodies that are not a successful response.
		{name: "CompletionsEmptyObject", provider: "completions", body: "{}", wantErr: "no choices"},
		{name: "CompletionsError", provider: "completions", body: `{"error":{"message":"` + canary + `","type":"server_error"}}`, wantErr: "contains an error"},
		{name: "MessagesEmptyObject", provider: "messages", body: "{}", wantErr: "not a message"},
		{name: "MessagesError", provider: "messages", body: `{"type":"error","error":{"type":"overloaded_error","message":"` + canary + `"}}`, wantErr: "not a message"},
		{name: "MessagesUnknownType", provider: "messages", body: `{"type":"` + canary + `"}`, wantErr: "not a message"},
		{name: "ResponsesEmptyObject", provider: "responses", body: "{}", wantErr: "no output"},
		{name: "ResponsesFailed", provider: "responses", body: `{"object":"response","status":"failed","error":{"message":"` + canary + `"},"output":[]}`, wantErr: "contains an error"},
		{name: "ResponsesNotCompleted", provider: "responses", body: `{"object":"response","status":"` + canary + `","output":[{"type":"message"}]}`, wantErr: "status is not completed"},
		{name: "NonStreamTruncated", provider: "completions", body: `{"choices":[`, wantErr: "decode response"},
		{name: "NonStreamInvalidJSON", provider: "completions", body: `{"choices":` + canary + `}`, wantErr: "invalid JSON at offset"},
		{name: "NonStreamNull", provider: "completions", body: "null", wantErr: "no choices"},
		{name: "CompletionsNoMessage", provider: "completions", body: `{"choices":[{"message":{"content":"hi"}},{"index":1}]}`, wantErr: "choice has no message"},
		{name: "MessagesNoContent", provider: "messages", body: `{"type":"message","content":[]}`, wantErr: "message has no content"},
		{name: "NonStreamTrailingValue", provider: "completions", body: `{"choices":[{"message":{}}]} {}`, wantErr: "trailing data"},
		{name: "NonStreamTrailingGarbage", provider: "responses", body: `{"output":[{}]}` + canary, wantErr: "invalid JSON at offset"},
		{name: "NonStreamTooLarge", provider: "messages", body: `{"type":"message","content":[{"text":"` + strings.Repeat("x", maxEventBytes) + `"}]}`, wantErr: "body exceeds"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			cfg := newConfig(t, bridge.RequestModeDirect, tc.provider, tc.stream)
			cfg.UpstreamURL = srv.URL
			require.NoError(t, cfg.Validate())

			var logs syncBuffer
			err := bridge.NewRunner(nil, cfg).Run(testutil.Context(t, testutil.WaitShort), "1", &logs)
			require.NotContains(t, logs.String(), canary)
			if tc.wantErr == "" {
				require.NoError(t, err, "logs:\n%s", logs.String())
				return
			}
			require.ErrorContains(t, err, "1 out of 1 requests failed")
			// Run reports only an aggregate error and logs the cause.
			require.Contains(t, logs.String(), tc.wantErr)
		})
	}
}

// Every attempt counts toward request_count and duration, including failures,
// and duration covers reading the whole response body.
func TestRunnerMeasuresEveryAttempt(t *testing.T) {
	t.Parallel()

	clock := quartz.NewMock(t)
	var attempt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := attempt.Add(1)
		if n == 1 {
			clock.Advance(time.Second)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		// Send headers first so the remaining time is spent in the body.
		_, _ = w.Write([]byte(`{"choices":[`))
		w.(http.Flusher).Flush()
		clock.Advance(3 * time.Second)
		_, _ = w.Write([]byte(`{"message":{"content":"hi"}}]}`))
	}))
	t.Cleanup(srv.Close)

	cfg := newConfig(t, bridge.RequestModeDirect, "completions", false)
	cfg.UpstreamURL = srv.URL
	cfg.RequestCount = 2
	runner := bridge.NewRunner(nil, cfg).WithClock(clock)
	err := runner.Run(testutil.Context(t, testutil.WaitShort), "1", &syncBuffer{})
	require.ErrorContains(t, err, "1 out of 2 requests failed")

	metrics := runner.GetMetrics()
	require.Equal(t, int64(2), metrics["request_count"])
	require.Equal(t, int64(1), metrics["success_count"])
	require.Equal(t, int64(1), metrics["failure_count"])
	require.Equal(t, "4s", metrics["total_duration"])
	require.Equal(t, "2s", metrics["avg_duration"])
}

func TestRunnerAcceptsLLMMock(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	paths := map[string]string{
		"completions": "/v1/chat/completions",
		"messages":    "/v1/messages",
		"responses":   "/v1/responses",
	}
	// 1 MiB events span many reads of the runner's stream buffer.
	for _, payloadSize := range []int{0, 1 << 20} {
		var mock llmmock.Server
		require.NoError(t, mock.Start(ctx, llmmock.Config{
			Address:             "127.0.0.1:0",
			Logger:              testutil.Logger(t),
			ResponsePayloadSize: payloadSize,
		}))
		t.Cleanup(func() { _ = mock.Stop() })

		for provider, path := range paths {
			for _, stream := range []bool{false, true} {
				cfg := newConfig(t, bridge.RequestModeDirect, provider, stream)
				cfg.UpstreamURL = mock.APIAddress() + path
				cfg.RequestCount = 2
				var logs bytes.Buffer
				runner := bridge.NewRunner(nil, cfg)
				err := runner.Run(ctx, "1", &logs)
				require.NoError(t, err, "provider=%s stream=%t payload=%d logs:\n%s", provider, stream, payloadSize, logs.String())
				if provider == "completions" {
					// The mock reports 15 tokens per completion, in streams
					// only when the request asks for usage.
					require.Equal(t, int64(30), runner.GetMetrics()["total_tokens"], "stream=%t", stream)
				}
			}
		}
	}
}

// fakeCoderAPI serves the user endpoints that ai-gateway mode calls and an AI
// Gateway chat completions endpoint that requires the created user's token.
func fakeCoderAPI(t *testing.T) *httptest.Server {
	t.Helper()
	var (
		mu     sync.Mutex
		tokens = map[string]bool{}
	)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v2/users", func(w http.ResponseWriter, r *http.Request) {
		var req codersdk.CreateUserRequestWithOrgs
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(codersdk.User{ReducedUser: codersdk.ReducedUser{
			MinimalUser: codersdk.MinimalUser{ID: uuid.New(), Username: req.Username},
			Email:       req.Email,
		}})
	})
	mux.HandleFunc("POST /api/v2/users/login", func(w http.ResponseWriter, _ *http.Request) {
		token := uuid.NewString()
		mu.Lock()
		tokens[token] = true
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(codersdk.LoginWithPasswordResponse{SessionToken: token})
	})
	mux.HandleFunc("DELETE /api/v2/users/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /api/v2/ai-gateway/openai/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ok := tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		mu.Unlock()
		if !ok {
			http.Error(w, "unknown token", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(fixtures.Parse(t, fixtures.OaiChatSimple).NonStreaming())
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestRunnerDoesNotMutateSharedClient(t *testing.T) {
	t.Parallel()

	srv := fakeCoderAPI(t)
	serverURL, err := url.Parse(srv.URL)
	require.NoError(t, err)

	var adminLogs syncBuffer
	client := codersdk.New(serverURL,
		codersdk.WithSessionToken("admin-token"),
		codersdk.WithLogger(slog.Make(sloghuman.Sink(&adminLogs))),
	)

	cfg := newConfig(t, bridge.RequestModeAIGateway, "completions", false)
	cfg.User = createusers.Config{OrganizationID: uuid.New()}
	require.NoError(t, cfg.Validate())

	ctx := testutil.Context(t, testutil.WaitShort)
	const runs = 3
	runLogs := make([]syncBuffer, runs)
	var wg sync.WaitGroup
	errs := make([]error, runs)
	for i := range runs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runner := bridge.NewRunner(client, cfg)
			errs[i] = runner.Run(ctx, uuid.NewString()[:8], &runLogs[i])
			if errs[i] == nil {
				errs[i] = runner.Cleanup(ctx, "", &runLogs[i])
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "run %d logs:\n%s", i, runLogs[i].String())
	}

	// Each run must log through its own client; the shared client keeps the
	// caller's logger.
	client.Logger().Info(ctx, "shared client marker")
	require.Contains(t, adminLogs.String(), "shared client marker")
	for i := range runLogs {
		require.NotContains(t, runLogs[i].String(), "shared client marker")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
