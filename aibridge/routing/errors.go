package routing

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpapi"
)

// WriteRequestBodyDecodeError writes the HTTP response for a failure from
// [DecodeRequestBody] or [DecodePayload].
func WriteRequestBodyDecodeError(ctx context.Context, w http.ResponseWriter, logger slog.Logger, err error) {
	// TODO: Return these errors in the provider's JSON format.
	// https://linear.app/codercom/issue/AIGOV-810
	maxBytesErr, _ := errors.AsType[*http.MaxBytesError](err)
	switch {
	case maxBytesErr != nil:
		WriteRequestBodyTooLarge(ctx, w)
	case errors.Is(err, ErrUnsupportedContentEncoding):
		http.Error(w, "unsupported content encoding", http.StatusUnsupportedMediaType)
	default:
		logger.Warn(ctx, "failed to decode request body", slog.Error(err))
		http.Error(w, "invalid compressed request body", http.StatusBadRequest)
	}
}

// ErrorCodeBudgetExceeded is the code written in the response body when the
// user's AI budget is exceeded.
const ErrorCodeBudgetExceeded = "budget_exceeded"

type providerErrorObject struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Code    string `json:"code"`
}

// anthropicErrorBody is the Anthropic error envelope. Anthropic error
// objects do not define a code field; clients ignore it, and Coder reads it.
type anthropicErrorBody struct {
	Type  string              `json:"type"`
	Error providerErrorObject `json:"error"`
}

// openAIErrorBody is the OpenAI error envelope.
type openAIErrorBody struct {
	Error providerErrorObject `json:"error"`
}

// WriteBudgetExceededError writes a budget exceeded error in the format of the
// provider API that r targets, so AI clients report it as a spending limit
// instead of an authentication failure or a retryable error. Requests to the
// Anthropic Messages API, whatever the provider, get the Anthropic billing
// error: 402 with type billing_error. Every other request gets the OpenAI
// quota error: 429 with type insufficient_quota. Both carry the code
// [ErrorCodeBudgetExceeded] and tell SDKs not to retry.
func WriteBudgetExceededError(w http.ResponseWriter, r *http.Request, message string) {
	status := http.StatusTooManyRequests
	var body any = openAIErrorBody{Error: providerErrorObject{
		Type:    "insufficient_quota",
		Message: message,
		Code:    ErrorCodeBudgetExceeded,
	}}
	if strings.Contains(r.URL.Path, "/v1/messages") {
		status = http.StatusPaymentRequired
		body = anthropicErrorBody{Type: "error", Error: providerErrorObject{
			Type:    "billing_error",
			Message: message,
			Code:    ErrorCodeBudgetExceeded,
		}}
	}

	// The Anthropic and OpenAI SDKs retry 429 responses unless this header
	// says not to. Retrying cannot succeed until the budget changes.
	w.Header().Set("X-Should-Retry", "false")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	httpapi.Write(r.Context(), w, status, body)
}
