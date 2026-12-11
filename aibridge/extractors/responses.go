package extractors

import (
	"context"
	"net/http"

	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/intercept/responses"
	"github.com/coder/coder/v2/aibridge/recorder"
)

// responsesExtractor extracts recording facts from OpenAI Responses API
// traffic.
type responsesExtractor struct {
	logger slog.Logger

	// prompt is the last user prompt in the request, nil when absent. It is
	// recorded once response ID is known (PromptUsageRecord.MsgID).
	prompt *string
	// streaming reports whether the request asked for a streamed response.
	// Used as fallback, response metadata has priority.
	streaming bool
}

// NewResponses returns an [Extractor] for one OpenAI Responses API request.
func NewResponses(logger slog.Logger) Extractor {
	return &responsesExtractor{logger: logger}
}

func (e *responsesExtractor) ExtractRequest(ctx context.Context, reqBody []byte, start *recorder.InterceptionRecord) error {
	payload, err := responses.NewRequestPayload(reqBody)
	if err != nil {
		return xerrors.Errorf("parse responses request: %w", err)
	}
	start.Model = payload.Model()
	start.CorrelatingToolCallID = payload.CorrelatingToolCallID()
	e.streaming = payload.Stream()

	prompt, found, err := payload.LastUserPrompt(ctx, e.logger)
	if err != nil {
		return xerrors.Errorf("read last user prompt: %w", err)
	}
	if found {
		e.prompt = &prompt
	}
	return nil
}

// RewriteRequest returns reqBody unchanged: Responses API responses carry
// every recorded fact by default.
func (*responsesExtractor) RewriteRequest(reqBody []byte) ([]byte, error) {
	return reqBody, nil
}

// ExtractResponse returns an empty result, so the interception end is
// classified from the response status and raw body.
// TODO: extract blocking and streaming responses. https://linear.app/codercom/issue/AIGOV-618
func (*responsesExtractor) ExtractResponse(context.Context, int, http.Header, []byte) (ResponseResult, error) {
	return ResponseResult{}, nil
}
