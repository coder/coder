package provider

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/shared"
	"github.com/openai/openai-go/v3"
	"github.com/stretchr/testify/assert"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/messages"
	"github.com/coder/coder/v2/aibridge/recorder"
)

func ptr(t recorder.ErrorType) *recorder.ErrorType { return &t }

func TestAnthropicCategorizeError(t *testing.T) {
	t.Parallel()

	p := &Anthropic{}
	envelope := func(status int, typ string) *messages.ResponseError {
		return &messages.ResponseError{
			StatusCode:    status,
			ErrorResponse: &shared.ErrorResponse{Error: shared.ErrorObjectUnion{Type: typ}},
		}
	}
	cases := []struct {
		name string
		err  error
		want *recorder.ErrorType
	}{
		{"overloaded", &messages.ResponseError{StatusCode: statusOverloaded}, ptr(recorder.ErrorTypeOverloaded)},
		{"unauthorized", &messages.ResponseError{StatusCode: 401}, ptr(recorder.ErrorTypeUnauthorized)},
		{"bad request", &messages.ResponseError{StatusCode: 400}, ptr(recorder.ErrorTypeBadRequest)},
		{"not found is bad request", &messages.ResponseError{StatusCode: 404}, ptr(recorder.ErrorTypeBadRequest)},
		{"payload too large is bad request", &messages.ResponseError{StatusCode: 413}, ptr(recorder.ErrorTypeBadRequest)},
		{"timeout", &messages.ResponseError{StatusCode: 408}, ptr(recorder.ErrorTypeTimeout)},
		{"server error", &messages.ResponseError{StatusCode: 503}, ptr(recorder.ErrorTypeServerError)},
		{"status takes precedence", envelope(429, "overloaded_error"), ptr(recorder.ErrorTypeRateLimited)},
		{"invalid request event", envelope(0, "invalid_request_error"), ptr(recorder.ErrorTypeBadRequest)},
		{"not found event", envelope(0, "not_found_error"), ptr(recorder.ErrorTypeBadRequest)},
		{"request too large event", envelope(0, "request_too_large"), ptr(recorder.ErrorTypeBadRequest)},
		{"authentication event", envelope(0, "authentication_error"), ptr(recorder.ErrorTypeUnauthorized)},
		{"permission event", envelope(0, "permission_error"), ptr(recorder.ErrorTypeUnauthorized)},
		{"rate limit event", envelope(0, "rate_limit_error"), ptr(recorder.ErrorTypeRateLimited)},
		{"timeout event", envelope(0, "timeout_error"), ptr(recorder.ErrorTypeTimeout)},
		{"API error event", envelope(0, "api_error"), ptr(recorder.ErrorTypeServerError)},
		{"overloaded event", envelope(0, "overloaded_error"), ptr(recorder.ErrorTypeOverloaded)},
		{"unrecognized event error type", envelope(0, "future_error"), ptr(recorder.ErrorTypeUnknown)},
		{"not this provider", xerrors.New("mystery"), nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, p.CategorizeError(tc.err))
		})
	}
}

func TestCopilotCategorizeError(t *testing.T) {
	t.Parallel()

	// Copilot serves both OpenAI-compatible routes and an Anthropic-style
	// /v1/messages route, so it tries the OpenAI shapes first and falls back to
	// the Anthropic shapes.
	p := &Copilot{}
	cases := []struct {
		name string
		err  error
		want *recorder.ErrorType
	}{
		// OpenAI envelope is categorized via the OpenAI path.
		{"openai envelope unauthorized", &intercept.ResponseError{StatusCode: 401}, ptr(recorder.ErrorTypeUnauthorized)},
		// A 529 in the OpenAI envelope is a generic 5xx (the OpenAI path has no
		// "overloaded" notion), which proves the OpenAI path wins first.
		{"openai envelope 529 is server error", &intercept.ResponseError{StatusCode: statusOverloaded}, ptr(recorder.ErrorTypeServerError)},
		// Anthropic envelope falls through to the Anthropic path, where 529 is
		// "overloaded".
		{"anthropic envelope overloaded", &messages.ResponseError{StatusCode: statusOverloaded}, ptr(recorder.ErrorTypeOverloaded)},
		{"anthropic envelope bad request", &messages.ResponseError{StatusCode: 400}, ptr(recorder.ErrorTypeBadRequest)},
		{"neither provider", xerrors.New("mystery"), nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, p.CategorizeError(tc.err))
		})
	}
}

func TestOpenAICategorizeError(t *testing.T) {
	t.Parallel()

	p := &OpenAI{}
	t.Run("SDK status without reading the body", func(t *testing.T) {
		t.Parallel()
		const payload = "upstream unavailable"
		body := strings.NewReader(payload)
		err := &openai.Error{
			StatusCode: http.StatusServiceUnavailable,
			Response:   &http.Response{Body: io.NopCloser(body)},
		}
		assert.Equal(t, ptr(recorder.ErrorTypeOverloaded), p.CategorizeError(err))
		assert.Equal(t, len(payload), body.Len())
	})

	envelope := func(status int, typ string) *intercept.ResponseError {
		return intercept.NewResponseError("", typ, "", status, 0)
	}
	cases := []struct {
		name string
		err  error
		want *recorder.ErrorType
	}{
		{"rate limited", &intercept.ResponseError{StatusCode: 429}, ptr(recorder.ErrorTypeRateLimited)},
		{"unauthorized", &intercept.ResponseError{StatusCode: 403}, ptr(recorder.ErrorTypeUnauthorized)},
		{"not found is bad request", &intercept.ResponseError{StatusCode: 404}, ptr(recorder.ErrorTypeBadRequest)},
		{"unprocessable entity is bad request", &intercept.ResponseError{StatusCode: 422}, ptr(recorder.ErrorTypeBadRequest)},
		{"timeout", &intercept.ResponseError{StatusCode: 408}, ptr(recorder.ErrorTypeTimeout)},
		{"server error", &intercept.ResponseError{StatusCode: 500}, ptr(recorder.ErrorTypeServerError)},
		// OpenAI returns 503 when its engine is overloaded.
		{"503 is overloaded", &intercept.ResponseError{StatusCode: 503}, ptr(recorder.ErrorTypeOverloaded)},
		// Anthropic's 529 is just another 5xx for OpenAI, not "overloaded".
		{"529 is a generic server error", &intercept.ResponseError{StatusCode: statusOverloaded}, ptr(recorder.ErrorTypeServerError)},
		{"status takes precedence", envelope(429, "server_error"), ptr(recorder.ErrorTypeRateLimited)},
		{"invalid request event", envelope(0, "invalid_request_error"), ptr(recorder.ErrorTypeBadRequest)},
		{"rate limit event", envelope(0, intercept.OpenAIErrTypeRateLimit), ptr(recorder.ErrorTypeRateLimited)},
		{"API error event", envelope(0, intercept.OpenAIErrTypeAPI), ptr(recorder.ErrorTypeServerError)},
		{"server error event", envelope(0, "server_error"), ptr(recorder.ErrorTypeServerError)},
		{"response server error", intercept.NewResponseError("", "", "server_error", 0, 0), ptr(recorder.ErrorTypeServerError)},
		{"response rate limit", intercept.NewResponseError("", "", "rate_limit_exceeded", 0, 0), ptr(recorder.ErrorTypeRateLimited)},
		{"response invalid prompt", intercept.NewResponseError("", "", "invalid_prompt", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response data residency mismatch", intercept.NewResponseError("", "", "data_residency_mismatch", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response bio policy", intercept.NewResponseError("", "", "bio_policy", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response misalignment policy", intercept.NewResponseError("", "", "misalignment_policy_violation", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response invalid audio", intercept.NewResponseError("", "", "invalid_audio_format", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response inference hook denied", intercept.NewResponseError("", "", "inference_hook_denied", 0, 0), ptr(recorder.ErrorTypeUnauthorized)},
		{"response invalid access program", intercept.NewResponseError("", "", "invalid_access_program", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response unsupported access program", intercept.NewResponseError("", "", "unsupported_access_program", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response access program not enabled", intercept.NewResponseError("", "", "access_program_not_enabled", 0, 0), ptr(recorder.ErrorTypeUnauthorized)},
		{"response strong session required", intercept.NewResponseError("", "", "daybreak_red_strong_session_required", 0, 0), ptr(recorder.ErrorTypeUnauthorized)},
		{"response session budget reached", intercept.NewResponseError("", "", "budget_reached", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response vector store timeout", intercept.NewResponseError("", "", "vector_store_timeout", 0, 0), ptr(recorder.ErrorTypeTimeout)},
		{"response invalid image", intercept.NewResponseError("", "", "image_too_large", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response context length exceeded", intercept.NewResponseError("", "", "context_length_exceeded", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"response insufficient quota", intercept.NewResponseError("", "", "insufficient_quota", 0, 0), ptr(recorder.ErrorTypeRateLimited)},
		{"response usage not included", intercept.NewResponseError("", "", "usage_not_included", 0, 0), ptr(recorder.ErrorTypeRateLimited)},
		{"response project spend limit", intercept.NewResponseError("", "", "project_spend_limit_exceeded", 0, 0), ptr(recorder.ErrorTypeRateLimited)},
		{"response flex unavailable", intercept.NewResponseError("", "", "flex_unavailable", 0, 0), ptr(recorder.ErrorTypeRateLimited)},
		{"response policy capacity unavailable", intercept.NewResponseError("", "", "policy_capacity_unavailable", 0, 0), ptr(recorder.ErrorTypeOverloaded)},
		{"response slow down", intercept.NewResponseError("", "", "slow_down", 0, 0), ptr(recorder.ErrorTypeRateLimited)},
		{"response server overloaded", intercept.NewResponseError("", "", "server_is_overloaded", 0, 0), ptr(recorder.ErrorTypeOverloaded)},
		{"unknown response code", intercept.NewResponseError("", "", "future_code", 0, 0), ptr(recorder.ErrorTypeUnknown)},
		{"status overrides code", intercept.NewResponseError("", "", "server_error", 429, 0), ptr(recorder.ErrorTypeRateLimited)},
		{"type overrides code", intercept.NewResponseError("", "invalid_request_error", "server_error", 0, 0), ptr(recorder.ErrorTypeBadRequest)},
		{"unknown type falls back to code", intercept.NewResponseError("", "future_error", "server_error", 0, 0), ptr(recorder.ErrorTypeServerError)},
		{"unrecognized event error type", envelope(0, "future_error"), ptr(recorder.ErrorTypeUnknown)},
		{"not this provider", xerrors.New("mystery"), nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, p.CategorizeError(tc.err))
		})
	}
}
