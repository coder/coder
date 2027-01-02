package scenario

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
)

const recordModel = "model"

// emptyScriptReply is what the model says when a chat asks for a step the
// test did not script.
const emptyScriptReply = "The scenario scripted no model step for this request."

// ModelRequest is one streaming request the chat sent to the model provider.
type ModelRequest struct {
	Messages []chattest.OpenAIMessage
	Tools    []string
	Body     []byte
}

// LastMessage returns the text of the newest message in the request.
func (r ModelRequest) LastMessage() string {
	if len(r.Messages) == 0 {
		return ""
	}
	return r.Messages[len(r.Messages)-1].Content
}

// ModelStep is one scripted answer from the model.
type ModelStep struct {
	label   string
	respond func() chattest.OpenAIResponse
}

// CallTool makes the model ask for one tool call. The chat runs the tool and
// sends the result in its next request.
func CallTool(name, argsJSON string) ModelStep {
	return ModelStep{
		label: "call tool " + name + " " + argsJSON,
		respond: func() chattest.OpenAIResponse {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(name, argsJSON))
		},
	}
}

// Reply makes the model answer with text, which ends the turn.
func Reply(text string) ModelStep {
	return ModelStep{
		label: "reply " + text,
		respond: func() chattest.OpenAIResponse {
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks(text)...)
		},
	}
}

// ProviderFails makes the provider answer the request with an HTTP error
// in place of a model answer.
func ProviderFails(status int, message string) ModelStep {
	return ModelStep{
		label: fmt.Sprintf("provider error %d %s", status, message),
		respond: func() chattest.OpenAIResponse {
			return chattest.OpenAIResponse{Error: &chattest.ErrorResponse{
				StatusCode: status,
				Type:       "invalid_request_error",
				Message:    message,
			}}
		},
	}
}

// Model is a scripted model provider. Each streaming request from a chat
// takes the next step from the script, and every request is kept so a test
// can check what was sent to the provider.
type Model struct {
	t   testing.TB
	rec *Recorder
	// URL is the base URL of the fake OpenAI-compatible provider.
	URL string

	mu       sync.Mutex
	steps    []ModelStep
	requests []ModelRequest
}

func startModel(t testing.TB, rec *Recorder) *Model {
	t.Helper()
	m := &Model{t: t, rec: rec}
	m.URL = chattest.NewOpenAI(t, m.handle)
	return m
}

// Next queues steps for the next streaming requests, in order.
func (m *Model) Next(steps ...ModelStep) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.steps = append(m.steps, steps...)
}

// Reset forgets the recorded requests and any steps left in the script, so
// scenarios that run one after another on one server start clean.
func (m *Model) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.steps = nil
	m.requests = nil
}

// Requests returns every streaming request received so far.
func (m *Model) Requests() []ModelRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ModelRequest(nil), m.requests...)
}

func (m *Model) handle(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
	// Chats ask for a title with a request that does not stream. It is not
	// part of the turn, so it takes no step from the script.
	if !req.Stream {
		return chattest.OpenAINonStreamingResponse("Scenario chat")
	}

	recorded := ModelRequest{
		Messages: req.Messages,
		Body:     req.RawBody,
	}
	for _, tool := range req.Tools {
		name := tool.Function.Name
		if name == "" {
			name = tool.Name
		}
		recorded.Tools = append(recorded.Tools, name)
	}

	m.mu.Lock()
	m.requests = append(m.requests, recorded)
	var step *ModelStep
	if len(m.steps) > 0 {
		step = &m.steps[0]
		m.steps = m.steps[1:]
	}
	m.mu.Unlock()

	m.rec.Record(recordModel, "request: %d messages, %d tools, last message %q",
		len(recorded.Messages), len(recorded.Tools), shorten(recorded.LastMessage()))

	if step == nil {
		// A provider error here would be retried many times and keep the
		// chat running. A text reply ends the turn so the test fails fast.
		m.rec.Record(recordModel, "no step scripted for this request")
		m.t.Errorf("scenario model: request with no scripted step, last message %q", shorten(recorded.LastMessage()))
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks(emptyScriptReply)...)
	}
	m.rec.Record(recordModel, "answer: %s", shorten(step.label))
	return step.respond()
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const limit = 120
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "..."
}
