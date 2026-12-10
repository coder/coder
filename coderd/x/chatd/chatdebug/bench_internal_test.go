package chatdebug

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
)

func benchService(b *testing.B) *Service {
	b.Helper()
	ps := pubsub.NewInMemory()
	b.Cleanup(func() { _ = ps.Close() })
	return NewService(&memDebugStore{enabled: true, discard: true}, slog.Make(), ps)
}

func benchCall(nMessages, nTools int) fantasy.Call {
	prompt := make(fantasy.Prompt, 0, nMessages)
	for i := range nMessages {
		if i%2 == 0 {
			prompt = append(prompt, fantasy.NewUserMessage(fmt.Sprintf("Investigate issue #%d.", i)))
		} else {
			prompt = append(prompt, fantasy.Message{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{fantasy.TextPart{Text: strings.Repeat("analysis details ", 40)}}})
		}
	}
	tools := make([]fantasy.Tool, 0, nTools)
	for i := range nTools {
		tools = append(tools, fantasy.FunctionTool{
			Name: fmt.Sprintf("tool_%d", i), Description: "Runs a workspace command",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}}, "required": []string{"command"}},
		})
	}
	return fantasy.Call{Prompt: prompt, Tools: tools}
}

func BenchmarkWrapModel_Generate(b *testing.B) {
	svc, chatID, ownerID, call := benchService(b), uuid.New(), uuid.New(), benchCall(6, 4)
	resp := &fantasy.Response{
		Content:      fantasy.ResponseContent{fantasy.TextContent{Text: strings.Repeat("response text ", 100)}, fantasy.ToolCallContent{ToolCallID: "t1", ToolName: "tool_0", Input: `{"command":"ls"}`}},
		FinishReason: fantasy.FinishReasonStop,
		Usage:        fantasy.Usage{InputTokens: 512, OutputTokens: 128, TotalTokens: 640},
	}
	model := WrapModel(&chattest.FakeModel{GenerateFn: func(context.Context, fantasy.Call) (*fantasy.Response, error) { return resp, nil }}, svc, RecorderOptions{ChatID: chatID, OwnerID: ownerID})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := model.Generate(ContextWithRun(context.Background(), &RunContext{RunID: uuid.New(), ChatID: chatID}), call); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWrapModel_Stream(b *testing.B) {
	svc, chatID, ownerID, call := benchService(b), uuid.New(), uuid.New(), benchCall(6, 4)
	parts := make([]fantasy.StreamPart, 0, 202)
	for i := range 200 {
		parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: fmt.Sprintf("token-%d ", i)})
	}
	parts = append(parts,
		fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: "tool-1", ToolCallName: "tool_0"},
		fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 512, OutputTokens: 200, TotalTokens: 712}},
	)
	model := WrapModel(&chattest.FakeModel{StreamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) { return slices.Values(parts), nil }}, svc, RecorderOptions{ChatID: chatID, OwnerID: ownerID})
	b.ReportAllocs()
	for b.Loop() {
		seq, err := model.Stream(ContextWithRun(context.Background(), &RunContext{RunID: uuid.New(), ChatID: chatID}), call)
		if err != nil {
			b.Fatal(err)
		}
		for range seq { //nolint:revive // draining stream is the benchmark.
		}
	}
}

type chunkedReader struct {
	data      []byte
	chunkSize int
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := min(c.chunkSize, len(c.data), len(p))
	copy(p, c.data[:n])
	c.data = c.data[n:]
	return n, nil
}

func newBenchRequest(b *testing.B) *http.Request {
	b.Helper()
	req, err := http.NewRequestWithContext(withAttemptSink(context.Background(), &attemptSink{}), http.MethodPost, "https://api.example.com/v1/chat/completions", bytes.NewReader([]byte(`{"model":"bench-model","messages":[{"role":"user","content":"hi"}]}`)))
	if err != nil {
		b.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer sk-should-be-redacted")
	req.Header.Set("Content-Type", "application/json")
	return req
}

func BenchmarkRecordingTransport_RoundTrip_JSON(b *testing.B) {
	choices := make([]map[string]any, 20)
	for i := range choices {
		choices[i] = map[string]any{"index": i, "text": strings.Repeat("word ", 50)}
	}
	body, err := json.Marshal(map[string]any{"id": "resp-bench", "object": "chat.completion", "model": "bench-model", "choices": choices})
	if err != nil {
		b.Fatal(err)
	}
	tr := &RecordingTransport{Base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: -1, Request: req}, nil
	})}
	b.ReportAllocs()
	for b.Loop() {
		resp, err := tr.RoundTrip(newBenchRequest(b))
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

func BenchmarkRecordingTransport_RoundTrip_SSE(b *testing.B) {
	var buf bytes.Buffer
	for i := range 200 {
		_, _ = fmt.Fprintf(&buf, "data: {\"delta\":\"token-%d \",\"index\":%d}\n\n", i, i)
	}
	buf.WriteString("data: [DONE]\n\n")
	body := buf.Bytes()
	tr := &RecordingTransport{Base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(&chunkedReader{data: body, chunkSize: 256}), ContentLength: -1, Request: req}, nil
	})}
	b.ReportAllocs()
	for b.Loop() {
		resp, err := tr.RoundTrip(newBenchRequest(b))
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}
