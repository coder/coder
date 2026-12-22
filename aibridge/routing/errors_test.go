package routing_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/aibridge/routing"
)

func TestWriteBudgetExceededError(t *testing.T) {
	t.Parallel()

	type errorObject struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	type errorBody struct {
		Type  string      `json:"type"`
		Error errorObject `json:"error"`
	}

	anthropic := errorBody{
		Type:  "error",
		Error: errorObject{Type: "billing_error", Message: "budget gone", Code: routing.ErrorCodeBudgetExceeded},
	}
	openAI := errorBody{
		Error: errorObject{Type: "insufficient_quota", Message: "budget gone", Code: routing.ErrorCodeBudgetExceeded},
	}

	cases := []struct {
		name       string
		path       string
		wantStatus int
		wantBody   errorBody
	}{
		{name: "AnthropicMessages", path: "/anthropic/v1/messages", wantStatus: http.StatusPaymentRequired, wantBody: anthropic},
		{name: "CopilotMessages", path: "/copilot/v1/messages", wantStatus: http.StatusPaymentRequired, wantBody: anthropic},
		{name: "OpenAIChatCompletions", path: "/openai/v1/chat/completions", wantStatus: http.StatusTooManyRequests, wantBody: openAI},
		{name: "OpenAIResponses", path: "/openai/v1/responses", wantStatus: http.StatusTooManyRequests, wantBody: openAI},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			routing.WriteBudgetExceededError(rec, req, "budget gone")

			require.Equal(t, tc.wantStatus, rec.Code)
			require.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))
			require.Equal(t, "false", rec.Header().Get("X-Should-Retry"))
			var got errorBody
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(t, tc.wantBody, got)
		})
	}
}
