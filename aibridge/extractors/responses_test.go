package extractors_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/extractors"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/recorder"
)

func TestResponsesExtractRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		body           string
		wantErr        string
		wantModel      string
		wantToolCallID *string
	}{
		{
			name:      "NoCorrelatingToolCallID",
			body:      `{"model":"gpt-test","input":"hi"}`,
			wantModel: "gpt-test",
		},
		{
			name:           "ToolResult",
			body:           `{"model":"gpt-test","stream":true,"input":[{"role":"user","content":"hi"},{"type":"function_call","call_id":"call_1","name":"read","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"ok"}]}`,
			wantModel:      "gpt-test",
			wantToolCallID: new("call_1"),
		},
		{
			name:      "PromptError",
			body:      `{"model":"gpt-test","input":{}}`,
			wantErr:   "read last user prompt",
			wantModel: "gpt-test",
		},
		{
			name:    "InvalidBody",
			body:    `not JSON`,
			wantErr: "parse responses request",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := extractors.NewResponses(slog.Make())
			start := &recorder.InterceptionRecord{}
			err := e.ExtractRequest(t.Context(), []byte(tc.body), start)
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

func TestResponsesExtractResponse(t *testing.T) {
	t.Parallel()
	// completion has a reasoning summary, a commentary message, function,
	// custom and built-in tool calls, and a final answer, which is not
	// recorded.
	const completion = `{"id":"resp_1","object":"response","model":"gpt-test-1","service_tier":"priority","status":"completed","error":null,"output":[` +
		`{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"Plan the read."}]},` +
		`{"id":"msg_1","type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Reading the file."}]},` +
		`{"id":"fc_1","type":"function_call","call_id":"call_1","name":"read_file","arguments":"{\"path\":\"/a\"}"},` +
		`{"id":"ctc_1","type":"custom_tool_call","call_id":"call_2","name":"apply_patch","input":"*** Begin Patch"},` +
		`{"id":"ws_1","type":"web_search_call","status":"completed"},` +
		`{"id":"msg_2","type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Done."}]}],` +
		`"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,` +
		`"input_tokens_details":{"cached_tokens":3,"cache_write_tokens":4},"output_tokens_details":{"reasoning_tokens":1}}}`
	extracted := extractors.ResponseResult{
		Prompt: &recorder.PromptUsageRecord{MsgID: "resp_1", Prompt: "hi"},
		Tokens: []recorder.TokenUsageRecord{{
			MsgID:                 "resp_1",
			ProviderModel:         "gpt-test-1",
			Input:                 3,
			Output:                2,
			CacheReadInputTokens:  3,
			CacheWriteInputTokens: 4,
			ExtraTokenTypes:       map[string]int64{"output_reasoning": 1, "total_tokens": 12},
			Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
		}},
		Tools: []recorder.ToolUsageRecord{
			{MsgID: "resp_1", ItemID: "fc_1", ToolCallID: "call_1", Tool: "read_file", Args: json.RawMessage(`{"path":"/a"}`)},
			{MsgID: "resp_1", ItemID: "ctc_1", ToolCallID: "call_2", Tool: "apply_patch", Args: "*** Begin Patch"},
			{MsgID: "resp_1", ItemID: "ws_1", Tool: "web_search_call"},
		},
		Thoughts: []recorder.ModelThoughtRecord{
			{Content: "Plan the read.", Metadata: recorder.Metadata{"source": recorder.ThoughtSourceReasoningSummary}},
			{Content: "Reading the file.", Metadata: recorder.Metadata{"source": recorder.ThoughtSourceCommentary}},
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
		body, err = sjson.SetBytes(body, "usage.output_tokens", true)
		require.NoError(t, err)
		body, err = sjson.SetRawBytes(body, "output", []byte(`[`+
			`{"id":"fc_1","type":"function_call","call_id":42,"name":"read_file","arguments":"{}"},`+
			`42,`+
			`{"id":"fc_3","type":42},`+
			`{"id":"fc_4","type":"function_call","call_id":"call_4","name":42,"arguments":42},`+
			`{"id":"rs_1","type":"reasoning","summary":"Plan the read."},`+
			`{"id":"ctc_1","type":"custom_tool_call","call_id":"call_2","name":"apply_patch","input":"*** Begin Patch"}]`))
		require.NoError(t, err)

		e := extractors.NewResponses(slog.Make())
		request := `{"model":"gpt-test","input":"hi"}`
		require.NoError(t, e.ExtractRequest(t.Context(), []byte(request), &recorder.InterceptionRecord{}))
		header := http.Header{"Content-Type": {"application/json"}}
		got, err := e.ExtractResponse(t.Context(), http.StatusOK, header, body)
		for _, wantErr := range []string{
			"unexpected service_tier type",
			"unexpected output_tokens type",
			"output item at index 0: unexpected call_id type",
			"output item at index 0: missing tool call id",
			"output item at index 1: expected object",
			"output item at index 2: unexpected type type",
			"output item at index 3: unexpected name type",
			"output item at index 3: unexpected arguments type",
			"output item at index 3: missing tool call name",
			"output item at index 4: unexpected summary type",
		} {
			require.ErrorContains(t, err, wantErr)
		}

		tokens := extracted.Tokens[0]
		tokens.Output = 0
		tokens.Metadata = nil
		require.Equal(t, extractors.ResponseResult{
			Prompt: extracted.Prompt,
			Tokens: []recorder.TokenUsageRecord{tokens},
			Tools: []recorder.ToolUsageRecord{
				{MsgID: "resp_1", ItemID: "fc_1", Tool: "read_file", Args: json.RawMessage(`{}`)},
				{MsgID: "resp_1", ItemID: "fc_4", ToolCallID: "call_4"},
				extracted.Tools[1],
			},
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
		// wantErrs are the expected extraction errors.
		wantErrs []string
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
			contentType: "application/json",
			want:        extracted,
		},
		{
			name:        "ToolSearch",
			status:      http.StatusOK,
			contentType: "application/json",
			body: []byte(`{"id":"resp_1","output":[` +
				`{"id":"ts_1","type":"tool_search_call","call_id":"call_1","arguments":{"query":"weather"}},` +
				`{"id":"tso_1","type":"tool_search_output","call_id":"call_1","tools":[]}]}`),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools: []recorder.ToolUsageRecord{
					{MsgID: "resp_1", ItemID: "ts_1", ToolCallID: "call_1", Tool: "tool_search_call"},
				},
			},
		},
		{
			name:         "WithoutUsage",
			status:       http.StatusOK,
			contentType:  "application/json",
			deleteFields: []string{"usage"},
			want:         extractors.ResponseResult{Prompt: extracted.Prompt, Tools: extracted.Tools, Thoughts: extracted.Thoughts},
		},
		{
			name:        "InvalidUsageType",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"usage": "x"},
			want:        extractors.ResponseResult{Prompt: extracted.Prompt, Tools: extracted.Tools, Thoughts: extracted.Thoughts},
			wantErrs:    []string{"unexpected usage type: String"},
		},
		{
			name:        "ZeroUsage",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"usage": map[string]int{"input_tokens": 0, "output_tokens": 0}},
			want: func() extractors.ResponseResult {
				want := extracted
				want.Tokens = []recorder.TokenUsageRecord{{
					MsgID:         "resp_1",
					ProviderModel: "gpt-test-1",
					Metadata:      extracted.Tokens[0].Metadata,
				}}
				return want
			}(),
		},
		{
			// Cache counts reported above the input count never yield
			// negative input.
			name:        "CacheExceedsInput",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"usage.input_tokens": 1},
			want: func() extractors.ResponseResult {
				want := extracted
				want.Tokens = []recorder.TokenUsageRecord{extracted.Tokens[0]}
				want.Tokens[0].Input = 0
				return want
			}(),
		},
		{
			// An error object marks a failed response, whose facts are kept.
			name:        "ErrorObject",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields: map[string]any{
				"status": "failed",
				"error":  map[string]any{"code": "server_error", "message": "The model failed"},
			},
			want:             extracted,
			wantErrorMessage: "The model failed",
		},
		{
			name:             "StringError",
			status:           http.StatusOK,
			contentType:      "application/json",
			setFields:        map[string]any{"error": "boom"},
			want:             extracted,
			wantErrs:         []string{"unexpected error type: String"},
			wantErrorMessage: "boom",
		},
		{
			// A failed status without an error object still marks an upstream failure.
			name:             "FailedStatusWithoutError",
			status:           http.StatusOK,
			contentType:      "application/json",
			body:             []byte(`{"id":"resp_1","object":"response","status":"failed","error":null,"output":[]}`),
			want:             extractors.ResponseResult{Prompt: extracted.Prompt},
			wantErrorMessage: `response status "failed"`,
		},
		{
			name:             "NullErrorMessage",
			status:           http.StatusOK,
			contentType:      "application/json",
			setFields:        map[string]any{"error": map[string]any{"code": "server_error", "message": nil}},
			want:             extracted,
			wantErrorMessage: `{"code":"server_error","message":null}`,
		},
		{
			name:             "InvalidErrorMessage",
			status:           http.StatusOK,
			contentType:      "application/json",
			setFields:        map[string]any{"error": map[string]any{"message": 42, "code": 7, "type": true}},
			want:             extracted,
			wantErrs:         []string{"unexpected message type: Number", "unexpected code type: Number", "unexpected type type: True"},
			wantErrorMessage: `{"code":7,"message":42,"type":true}`,
		},
		{
			// An error without a message, code or type is not evidence of an
			// upstream failure, so it is only reported.
			name:        "EmptyStringError",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"error": ""},
			want:        extracted,
			wantErrs:    []string{"unexpected error type: String"},
		},
		{
			name:        "EmptyObjectError",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"error": map[string]any{}},
			want:        extracted,
			wantErrs:    []string{"unexpected error object: no message, code or type"},
		},
		{
			name:        "BooleanError",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"error": false},
			want:        extracted,
			wantErrs:    []string{"unexpected error type: False"},
		},
		{
			name:         "MissingOutputItemType",
			status:       http.StatusOK,
			contentType:  "application/json",
			deleteFields: []string{"output.5.type"},
			want:         extracted,
			wantErrs:     []string{"output item at index 5: missing type"},
		},
		{
			name:        "InvalidPartTypes",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields: map[string]any{
				"output.0.summary.1.type": 42,
				"output.1.content.1.type": false,
			},
			want: extracted,
			wantErrs: []string{
				"output item at index 0: summary part at index 1: expected non-empty string type",
				"output item at index 1: content part at index 1: expected non-empty string type",
			},
		},
		{
			name:        "NonObjectResponse",
			status:      http.StatusOK,
			contentType: "application/json",
			body:        []byte("[]"),
			wantErrs:    []string{"expected response object"},
		},
		{
			name:        "InvalidJSON",
			status:      http.StatusOK,
			contentType: "application/json",
			body:        []byte("{"),
			wantErrs:    []string{"decode responses response: invalid JSON"},
		},
		{
			name:   "MissingContentType",
			status: http.StatusOK,
			want:   extracted,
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := extractors.NewResponses(slog.Make())
			request := fmt.Sprintf(`{"model":"gpt-test","stream":%t,"input":"hi"}`, tc.streaming)
			require.NoError(t, e.ExtractRequest(t.Context(), []byte(request), &recorder.InterceptionRecord{}))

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
			if len(tc.wantErrs) == 0 {
				require.NoError(t, err)
			}
			for _, want := range tc.wantErrs {
				require.ErrorContains(t, err, want)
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
