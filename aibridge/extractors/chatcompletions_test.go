package extractors_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"

	"github.com/coder/coder/v2/aibridge/extractors"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/recorder"
)

func TestChatCompletionsExtractRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		body           string
		wantErr        string
		wantModel      string
		wantToolCallID *string
	}{
		{
			name:           "ToolResult",
			body:           `{"model":"gpt-test","stream":true,"messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"}]}`,
			wantModel:      "gpt-test",
			wantToolCallID: new("call_1"),
		},
		{
			name:      "NoMessages",
			body:      `{"model":"gpt-test","messages":[]}`,
			wantErr:   "read last user prompt",
			wantModel: "gpt-test",
		},
		{
			name:    "InvalidBody",
			body:    `not JSON`,
			wantErr: "parse chat completions request",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := extractors.NewChatCompletions()
			start := &recorder.InterceptionRecord{}
			err := e.ExtractRequest([]byte(tc.body), start)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantModel, start.Model)
			require.Equal(t, tc.wantToolCallID, start.CorrelatingToolCallID)
		})
	}
}

func TestChatCompletionsExtractResponse(t *testing.T) {
	t.Parallel()
	// completion has a function and a custom tool call in the first choice,
	// and a second choice whose tool call is not recorded.
	const completion = `{"id":"chatcmpl_1","model":"gpt-test-1","service_tier":"priority","choices":[` +
		`{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[` +
		`{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"/a\"}"}},` +
		`{"id":"call_2","type":"custom","custom":{"name":"apply_patch","input":"*** Begin Patch"}}]}},` +
		`{"index":1,"message":{"role":"assistant","tool_calls":[` +
		`{"id":"call_3","type":"function","function":{"name":"read_file","arguments":"{}"}}]}}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,` +
		`"prompt_tokens_details":{"cached_tokens":3,"cache_write_tokens":4,"audio_tokens":5},` +
		`"completion_tokens_details":{"reasoning_tokens":6,"audio_tokens":7,"accepted_prediction_tokens":8,"rejected_prediction_tokens":9}}}`
	extracted := extractors.ResponseResult{
		Prompt: &recorder.PromptUsageRecord{MsgID: "chatcmpl_1", Prompt: "hi"},
		Tokens: []recorder.TokenUsageRecord{{
			MsgID:                 "chatcmpl_1",
			ProviderModel:         "gpt-test-1",
			Input:                 3,
			Output:                2,
			CacheReadInputTokens:  3,
			CacheWriteInputTokens: 4,
			ExtraTokenTypes: map[string]int64{
				"prompt_audio":                   5,
				"completion_reasoning":           6,
				"completion_audio":               7,
				"completion_accepted_prediction": 8,
				"completion_rejected_prediction": 9,
			},
			Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
		}},
		Tools: []recorder.ToolUsageRecord{
			{MsgID: "chatcmpl_1", ToolCallID: "call_1", Tool: "read_file", Args: json.RawMessage(`{"path":"/a"}`)},
			{MsgID: "chatcmpl_1", ToolCallID: "call_2", Tool: "apply_patch", Args: "*** Begin Patch"},
		},
	}

	// Invalid fields lose only their own facts: extraction reports every
	// failure and keeps the facts of valid fields.
	t.Run("InvalidFields", func(t *testing.T) {
		t.Parallel()
		body := []byte(completion)
		var err error
		body, err = sjson.SetBytes(body, "service_tier", 1)
		require.NoError(t, err)
		body, err = sjson.SetBytes(body, "usage.completion_tokens", true)
		require.NoError(t, err)
		body, err = sjson.SetRawBytes(body, "choices.0.message.tool_calls", []byte(`[`+
			`{"id":42,"type":"function","function":{"name":"read_file","arguments":"{}"}},`+
			`{"id":"call_2","type":"custom","custom":{"name":"apply_patch","input":"*** Begin Patch"}},`+
			`42,`+
			`{"id":"call_4","type":"future_tool"},`+
			`{"id":"call_5","type":42,"function":{"name":"read_file","arguments":"{}"}},`+
			`{"id":"call_6","type":"function","function":{"name":42,"arguments":42}}]`))
		require.NoError(t, err)

		e := extractors.NewChatCompletions()
		request := `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}]}`
		require.NoError(t, e.ExtractRequest([]byte(request), &recorder.InterceptionRecord{}))
		header := http.Header{"Content-Type": {"application/json"}}
		got, err := e.ExtractResponse(t.Context(), http.StatusOK, header, body)
		for _, wantErr := range []string{
			"unexpected service_tier type",
			"unexpected completion_tokens type",
			"tool call at index 0: unexpected id type",
			"unexpected tool call at index 2: expected object",
			`unsupported tool call type "future_tool" at index 3`,
			"tool call at index 4: unexpected type type",
			"tool call at index 5: unexpected function.name type",
			"tool call at index 5: unexpected function.arguments type",
		} {
			require.ErrorContains(t, err, wantErr)
		}

		tokens := extracted.Tokens[0]
		tokens.Output = 0
		tokens.Metadata = nil
		require.Equal(t, extractors.ResponseResult{
			Prompt: extracted.Prompt,
			Tokens: []recorder.TokenUsageRecord{tokens},
			Tools:  extracted.Tools[1:],
		}, got)
	})

	for _, tc := range []struct {
		name string
		// streaming is the request's stream flag.
		streaming   bool
		status      int
		contentType string
		body        []byte // Nil uses the default completion response.
		// noResponse passes a nil body, as when no upstream response was
		// accepted.
		noResponse   bool
		setFields    map[string]any
		deleteFields []string
		want         extractors.ResponseResult
		wantErr      string
		// wantErrorStatus and wantErrorMessage describe the decoded error
		// response. Empty wantErrorMessage means none.
		wantErrorStatus  int
		wantErrorMessage string
	}{
		{
			// The response content type takes precedence over the request.
			name:        "JSON",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "application/json; charset=utf-8",
			want:        extracted,
		},
		{
			name:         "OmittedUsageDetails",
			status:       http.StatusOK,
			contentType:  "application/json",
			deleteFields: []string{"usage.prompt_tokens_details", "usage.completion_tokens_details", "service_tier"},
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tokens: []recorder.TokenUsageRecord{{MsgID: "chatcmpl_1", ProviderModel: "gpt-test-1", Input: 10, Output: 2}},
				Tools:  extracted.Tools,
			},
		},
		{
			// Cache counts reported above the prompt count never yield
			// negative input.
			name:        "CacheExceedsPrompt",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"usage.prompt_tokens": 1},
			want: func() extractors.ResponseResult {
				want := extracted
				want.Tokens = []recorder.TokenUsageRecord{extracted.Tokens[0]}
				want.Tokens[0].Input = 0
				return want
			}(),
		},
		{
			// Truncated arguments are recorded as received.
			name:        "InvalidToolArguments",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"choices.0.message.tool_calls.0.function.arguments": `{"path":`},
			want: func() extractors.ResponseResult {
				want := extracted
				want.Tools = []recorder.ToolUsageRecord{extracted.Tools[0], extracted.Tools[1]}
				want.Tools[0].Args = `{"path":`
				return want
			}(),
		},
		{
			// Custom tool input is free-form text, never parsed as JSON.
			name:        "CustomToolInputLooksLikeJSON",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"choices.0.message.tool_calls.1.custom.input": "null"},
			want: func() extractors.ResponseResult {
				want := extracted
				want.Tools = []recorder.ToolUsageRecord{extracted.Tools[0], extracted.Tools[1]}
				want.Tools[1].Args = "null"
				return want
			}(),
		},
		{
			name:        "CustomToolWhitespaceInput",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"choices.0.message.tool_calls.1.custom.input": " \n"},
			want: func() extractors.ResponseResult {
				want := extracted
				want.Tools = []recorder.ToolUsageRecord{extracted.Tools[0], extracted.Tools[1]}
				want.Tools[1].Args = " \n"
				return want
			}(),
		},
		{
			name:        "InvalidChoicesShape",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"choices": map[string]any{}},
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tokens: extracted.Tokens,
			},
			wantErr: "unexpected choices type",
		},
		{
			name:        "NonObjectResponse",
			status:      http.StatusOK,
			contentType: "application/json",
			body:        []byte("[]"),
			wantErr:     "expected response object",
		},
		{
			name:        "InvalidJSON",
			status:      http.StatusOK,
			contentType: "application/json",
			body:        []byte("{"),
			wantErr:     "decode chat completions response",
		},
		{
			name:   "MissingContentType",
			status: http.StatusOK,
			want:   extracted,
		},
		{
			// Streamed responses are not extracted yet.
			name:        "EventStream",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte("data: [DONE]\n\n"),
		},
		{
			name:      "MissingContentTypeStreamingRequest",
			streaming: true,
			status:    http.StatusOK,
			body:      []byte("data: [DONE]\n\n"),
		},
		{
			name:       "NoResponse",
			noResponse: true,
		},
		{
			name:             "ErrorResponse",
			streaming:        true,
			status:           http.StatusTooManyRequests,
			contentType:      "application/json",
			body:             []byte(`{"error":{"message":"Rate limit reached","type":"requests","param":null,"code":"rate_limit_exceeded"}}`),
			wantErrorStatus:  http.StatusTooManyRequests,
			wantErrorMessage: "Rate limit reached",
		},
		{
			// A body that is not an OpenAI error object yields no response error.
			// The handler falls back to ErrorTypeFromStatus.
			name:        "HTMLBodyError",
			status:      http.StatusBadGateway,
			contentType: "text/html",
			body:        []byte("<html>bad gateway</html>"),
		},
		{
			name:        "UnknownJSONError",
			status:      http.StatusBadGateway,
			contentType: "application/json",
			body:        []byte(`{"detail":"bad gateway"}`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := extractors.NewChatCompletions()
			request := fmt.Sprintf(`{"model":"gpt-test","stream":%t,"messages":[{"role":"user","content":"hi"}]}`, tc.streaming)
			require.NoError(t, e.ExtractRequest([]byte(request), &recorder.InterceptionRecord{}))

			header := http.Header{}
			if tc.contentType != "" {
				header.Set("Content-Type", tc.contentType)
			}
			body := tc.body
			if body == nil {
				body = []byte(completion)
			}
			for path, value := range tc.setFields {
				var err error
				body, err = sjson.SetBytes(body, path, value)
				require.NoError(t, err)
			}
			for _, path := range tc.deleteFields {
				var err error
				body, err = sjson.DeleteBytes(body, path)
				require.NoError(t, err)
			}
			if tc.noResponse {
				body = nil
			}
			got, err := e.ExtractResponse(t.Context(), tc.status, header, body)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			if tc.wantErrorMessage != "" {
				var responseErr *intercept.ResponseError
				require.True(t, errors.As(got.ResponseError, &responseErr), "unexpected response error: %v", got.ResponseError)
				require.Equal(t, tc.wantErrorStatus, responseErr.StatusCode)
				require.Equal(t, tc.wantErrorMessage, responseErr.Error())
				got.ResponseError = nil
			}
			require.Equal(t, tc.want, got)
		})
	}
}
