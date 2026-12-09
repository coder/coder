package extractors

import (
	"context"
	"encoding/json"
	"net/http"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/intercept/chatcompletions"
	"github.com/coder/coder/v2/aibridge/recorder"
)

// chatCompletionsExtractor extracts recording facts from OpenAI Chat
// Completions API traffic.
type chatCompletionsExtractor struct {
	// prompt is the last user prompt in the request, nil when absent. It is
	// recorded once response message ID is known (PromptUsageRecord.MsgID).
	prompt *string
	// streaming reports whether the request asked for a streamed response.
	// Used as fallback, response metadata has priority.
	streaming bool
}

// NewChatCompletions returns an [Extractor] for one OpenAI Chat Completions
// API request.
func NewChatCompletions() Extractor {
	return &chatCompletionsExtractor{}
}

func (e *chatCompletionsExtractor) ExtractRequest(reqBody []byte, start *recorder.InterceptionRecord) error {
	var req chatcompletions.ChatCompletionNewParamsWrapper
	if err := json.Unmarshal(reqBody, &req); err != nil {
		return xerrors.Errorf("parse chat completions request: %w", err)
	}
	start.Model = req.Model
	start.CorrelatingToolCallID = req.CorrelatingToolCallID()
	e.streaming = req.Stream

	prompt, err := req.LastUserPrompt()
	if err != nil {
		return xerrors.Errorf("read last user prompt: %w", err)
	}
	e.prompt = prompt
	return nil
}

// ExtractResponse returns an empty result, so the interception end is
// classified from the response status and raw body.
// TODO: extract blocking and streaming responses.
func (*chatCompletionsExtractor) ExtractResponse(context.Context, int, http.Header, []byte) (ResponseResult, error) {
	return ResponseResult{}, nil
}
