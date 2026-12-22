package extractors_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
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
		// wantPrompt is the prompt recorded with the response message ID.
		wantPrompt *string
	}{
		{
			name:       "NoCorrelatingToolCallID",
			body:       `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}]}`,
			wantModel:  "gpt-test",
			wantPrompt: new("hi"),
		},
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
			err := e.ExtractRequest(t.Context(), []byte(tc.body), start)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantModel, start.Model)
			require.Equal(t, tc.wantToolCallID, start.CorrelatingToolCallID)

			header := http.Header{"Content-Type": {"application/json"}}
			got, err := e.ExtractResponse(t.Context(), http.StatusOK, header, []byte(`{"id":"chatcmpl_1"}`))
			require.NoError(t, err)
			var wantPrompt *recorder.PromptUsageRecord
			if tc.wantPrompt != nil {
				wantPrompt = &recorder.PromptUsageRecord{MsgID: "chatcmpl_1", Prompt: *tc.wantPrompt}
			}
			require.Equal(t, wantPrompt, got.Prompt)
		})
	}
}

func TestChatCompletionsRewriteRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		body    string
		want    string
		wantErr string
	}{
		{
			name: "Streaming",
			body: `{"model":"gpt-test","stream":true}`,
			want: `{"model":"gpt-test","stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			// The client's choice is overridden, its other options are kept.
			name: "UsageDisabled",
			body: `{"stream":true,"stream_options":{"include_usage":false,"include_obfuscation":false}}`,
			want: `{"stream":true,"stream_options":{"include_usage":true,"include_obfuscation":false}}`,
		},
		{
			name: "NullStreamOptions",
			body: `{"stream":true,"stream_options":null}`,
			want: `{"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name: "UsageEnabled",
			body: `{"stream":true,"stream_options":{"include_usage":true}}`,
			want: `{"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name: "Blocking",
			body: `{"stream":false}`,
			want: `{"stream":false}`,
		},
		{
			name: "InvalidJSON",
			body: `{"stream":true,`,
			want: `{"stream":true,`,
		},
		{
			// An invalid stream_options is left for upstream to reject.
			name:    "InvalidStreamOptions",
			body:    `{"stream":true,"stream_options":"usage"}`,
			want:    `{"stream":true,"stream_options":"usage"}`,
			wantErr: "unexpected stream_options type",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := extractors.NewChatCompletions().RewriteRequest([]byte(tc.body))
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, string(got))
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

	const done = "data: [DONE]\n\n"
	const roleChunk = `data: {"id":"chatcmpl_1","model":"gpt-test-1","service_tier":"priority",` +
		`"choices":[{"index":0,"delta":{"role":"assistant","content":null}}]}` + "\n\n"
	const functionCallChunk = `data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
		`{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"/a\"}"}}]}}]}` + "\n\n"
	const usageChunk = `data: {"id":"chatcmpl_1","model":"gpt-test-1","choices":[],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,` +
		`"prompt_tokens_details":{"cached_tokens":3,"cache_write_tokens":4,"audio_tokens":5},` +
		`"completion_tokens_details":{"reasoning_tokens":6,"audio_tokens":7,"accepted_prediction_tokens":8,"rejected_prediction_tokens":9}}}` + "\n\n"
	const serverErrorEvent = `data: {"error":{"message":"The server had an error","type":"server_error","param":null,"code":null}}` + "\n\n"
	// stream carries the facts of completion as SSE, with fragmented tool
	// calls, a delta of another choice and an outdated usage snapshot.
	const stream = roleChunk +
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
		`{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":""}}]}}]}` + "\n\n" +
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
		`{"index":0,"function":{"arguments":"{\"path\":"}}]}}]}` + "\n\n" +
		`data: {"id":"chatcmpl_1","choices":[{"index":1,"delta":{"tool_calls":[` +
		`{"index":0,"id":"call_3","type":"function","function":{"name":"read_file","arguments":"{}"}}]}}]}` + "\n\n" +
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
		`{"index":0,"function":{"arguments":"\"/a\"}"}},` +
		`{"index":1,"id":"call_2","type":"custom","custom":{"name":"apply_patch","input":"*** Begin"}}]}}]}` + "\n\n" +
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
		`{"index":1,"custom":{"input":" Patch"}}]}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}` + "\n\n" +
		usageChunk + done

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
		require.NoError(t, e.ExtractRequest(t.Context(), []byte(request), &recorder.InterceptionRecord{}))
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
			Tools: []recorder.ToolUsageRecord{
				{MsgID: "chatcmpl_1", Tool: "read_file", Args: json.RawMessage(`{}`)},
				extracted.Tools[1],
				{MsgID: "chatcmpl_1", ToolCallID: "call_6"},
			},
		}, got)
	})

	// Invalid chunks lose only their own facts, as with invalid fields.
	t.Run("InvalidStreamChunks", func(t *testing.T) {
		t.Parallel()
		body := roleChunk +
			`data: {"id":42,"service_tier":"flex"}` + "\n\n" +
			`data: {"id":"chatcmpl_2","choices":[{"index":0,"delta":{"tool_calls":[` +
			`{"index":0,"id":"call_9","type":"function","function":{"name":"rm","arguments":"{}"}}]}}]}` + "\n\n" +
			`data: {"id":"chatcmpl_1","choices":{}}` + "\n\n" +
			`data: {"id":"chatcmpl_1","choices":[42]}` + "\n\n" +
			`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":{}}}]}` + "\n\n" +
			`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[42]}}]}` + "\n\n" +
			`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
			`{"index":2,"id":"call_4","type":"future_tool"}]}}]}` + "\n\n" +
			// A later fragment without a type does not make the call a
			// function call.
			`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
			`{"index":3,"id":"call_5","type":42,"function":{"name":"read_file"}},` +
			`{"index":4,"id":42,"type":"function","function":{"name":"read_file"}},` +
			`{"index":5,"id":"call_6","type":"function","function":{"name":42,"arguments":42}}]}}]}` + "\n\n" +
			`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
			`{"index":3,"function":{"arguments":"{}"}}]}}]}` + "\n\n" +
			functionCallChunk + usageChunk +
			`data: {"usage":{"prompt_tokens":"bad","completion_tokens":11,"completion_tokens_details":{"reasoning_tokens":"bad"}}}` + "\n\n" +
			// An invalid usage does not replace the valid one before it.
			`data: {"id":"chatcmpl_1","choices":[],"usage":"unknown"}` + "\n\n" +
			done

		e := extractors.NewChatCompletions()
		request := `{"model":"gpt-test","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		require.NoError(t, e.ExtractRequest(t.Context(), []byte(request), &recorder.InterceptionRecord{}))
		header := http.Header{"Content-Type": {"text/event-stream"}}
		got, err := e.ExtractResponse(t.Context(), http.StatusOK, header, []byte(body))
		for _, wantErr := range []string{
			"unexpected id type",
			`unexpected chunk of completion "chatcmpl_2" in stream of "chatcmpl_1"`,
			"unexpected choices type",
			"unexpected usage type",
			"unexpected prompt_tokens type",
			"unexpected completion_tokens_details.reasoning_tokens type",
			"unexpected choice: expected object",
			"unexpected delta.tool_calls type",
			"unexpected tool call delta: expected object",
			`unsupported tool call type "future_tool" at index 2`,
			"tool call at index 3: unexpected type type",
			"tool call at index 4: unexpected id type",
			"tool call at index 5: unexpected function.name type",
			"tool call at index 5: unexpected function.arguments type",
		} {
			require.ErrorContains(t, err, wantErr)
		}
		tokens := extracted.Tokens[0]
		tokens.Output = 11
		tokens.Metadata = recorder.Metadata{recorder.MetadataKeyServiceTier: "flex"}
		require.Equal(t, extractors.ResponseResult{
			Prompt: extracted.Prompt,
			Tokens: []recorder.TokenUsageRecord{tokens},
			Tools: []recorder.ToolUsageRecord{
				{MsgID: "chatcmpl_1", Tool: "read_file"},
				{MsgID: "chatcmpl_1", ToolCallID: "call_6"},
				extracted.Tools[0],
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
			contentType: "application/json; charset=utf-8",
			want:        extracted,
		},
		{
			name:         "WithoutUsage",
			status:       http.StatusOK,
			contentType:  "application/json",
			deleteFields: []string{"usage"},
			want:         extractors.ResponseResult{Prompt: extracted.Prompt, Tools: extracted.Tools},
		},
		{
			name:        "InvalidUsageType",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"usage": "x"},
			want:        extractors.ResponseResult{Prompt: extracted.Prompt, Tools: extracted.Tools},
			wantErrs:    []string{"unexpected usage type: String"},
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
			// A tool call without an ID is recorded as received.
			name:         "ToolCallWithoutID",
			status:       http.StatusOK,
			contentType:  "application/json",
			deleteFields: []string{"choices.0.message.tool_calls.0.id"},
			wantErrs:     []string{"missing tool call id"},
			want: func() extractors.ResponseResult {
				want := extracted
				want.Tools = []recorder.ToolUsageRecord{extracted.Tools[0], extracted.Tools[1]}
				want.Tools[0].ToolCallID = ""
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
			wantErrs: []string{"unexpected choices type"},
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
			wantErrs:    []string{"decode chat completions response"},
		},
		{
			name:   "MissingContentType",
			status: http.StatusOK,
			want:   extracted,
		},
		{
			name:        "EventStream",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(stream),
			want:        extracted,
		},
		{
			name:      "MissingContentTypeStreamingRequest",
			streaming: true,
			status:    http.StatusOK,
			body:      []byte(stream),
			want:      extracted,
		},
		{
			name:        "EventsAfterDoneAreNotRecordedButProduceError",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(stream + functionCallChunk + serverErrorEvent),
			want:        extracted,
			wantErrs:    []string{"unexpected events after [DONE]"},
		},
		{
			name:        "StreamWithoutDone",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(strings.TrimSuffix(stream, done) + "data: upstream unavailable\n\n"),
			want:        extracted,
			wantErrs:    []string{"chunk is not a JSON object", "chat completions stream ended without [DONE]"},
		},
		{
			// A stream without usage still records its prompt and tool calls,
			// but produces no token usage record.
			name:        "StreamWithoutUsage",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(roleChunk + functionCallChunk + done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  extracted.Tools[:1],
			},
		},
		{
			// A single tool call with index -1 mimics AWS Bedrock.
			name:        "NegativeToolCallIndex",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(roleChunk +
				`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"index":-1,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}` + "\n\n" +
				`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"index":0,"function":{"arguments":"\"/a\"}"}}]}}]}` + "\n\n" +
				done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  extracted.Tools[:1],
			},
		},
		{
			// A call without an ID is recorded as received.
			name:        "ToolCallWithoutID",
			wantErrs:    []string{"missing tool call id"},
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(roleChunk +
				`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[` +
				`{"index":0,"type":"function","function":{"name":"read_file","arguments":"{\"path\":\"/a\"}"}}]}}]}` + "\n\n" +
				done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  []recorder.ToolUsageRecord{{MsgID: "chatcmpl_1", Tool: "read_file", Args: json.RawMessage(`{"path":"/a"}`)}},
			},
		},
		{
			// An error event ends the stream: facts streamed before it are
			// kept and later events are not recorded.
			name:        "StreamError",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(roleChunk + functionCallChunk + serverErrorEvent + usageChunk + done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  extracted.Tools[:1],
			},
			wantErrorMessage: "The server had an error",
			wantErrs:         []string{"unexpected events after error"},
		},
		{
			name:             "StreamErrorWithStringValue",
			streaming:        true,
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(`data: {"error":"overloaded"}` + "\n\n"),
			wantErrorMessage: "overloaded",
		},
		{
			// Mimics a Gemini error returned as an array of error envelopes.
			name:             "GeminiErrorArray",
			streaming:        true,
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(`data: [{"error":{"code":400,"message":"Please pass a valid API key","status":"INVALID_ARGUMENT"}}]` + "\n\n"),
			wantErrorMessage: `[{"error":{"code":400,"message":"Please pass a valid API key","status":"INVALID_ARGUMENT"}}]`,
		},
		{
			name:        "InvalidJSONChunkSkipped",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(roleChunk + "data: not JSON\n\n" + functionCallChunk + done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  extracted.Tools[:1],
			},
			wantErrs: []string{"chunk is not a JSON object"},
		},
		{
			name:        "NullChunk",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(roleChunk + "data: null\n\n" + functionCallChunk + done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  extracted.Tools[:1],
			},
		},
		{
			name:        "ToolCallWithoutName",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(strings.Replace(functionCallChunk, `"name":"read_file",`, "", 1) + done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  []recorder.ToolUsageRecord{{MsgID: "chatcmpl_1", ToolCallID: "call_1", Args: json.RawMessage(`{"path":"/a"}`)}},
			},
			wantErrs: []string{"missing tool call name"},
		},
		{
			name:             "ExplicitPlainTextError",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte("event: error\ndata: upstream unavailable\n\n"),
			wantErrorMessage: "upstream unavailable",
		},
		{
			name:        "UnknownEventBeforeUsage",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(roleChunk + "event: future\n" + functionCallChunk + usageChunk + done),
			want:        extractors.ResponseResult{Prompt: extracted.Prompt, Tokens: extracted.Tokens},
			wantErrs:    []string{"unexpected chat completions event type"},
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
