package extractors_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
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

// responsesSSE formats stream event data as SSE, with the event type of the
// data when it has one, as the Responses API sends it.
func responsesSSE(events ...string) string {
	var b strings.Builder
	for _, data := range events {
		if eventType := gjson.Get(data, "type").Str; eventType != "" {
			_, _ = b.WriteString("event: " + eventType + "\n")
		}
		_, _ = b.WriteString("data: " + data + "\n\n")
	}
	return b.String()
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
	// withoutOutput is completion without its output, so a stream ending with
	// it records the streamed items.
	withoutOutput, err := sjson.Delete(completion, "output")
	require.NoError(t, err)

	const (
		created         = `{"type":"response.created","response":{"id":"resp_1","model":"gpt-test-1","service_tier":"auto","status":"in_progress","output":[]}}`
		reasoningAdded  = `{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[]}}`
		summaryDelta    = `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"Plan the "}`
		summaryDone     = `{"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":0,"text":"Plan the read."}`
		reasoningDone   = `{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"Plan the read."}]}}`
		commentaryAdded = `{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_1","type":"message","role":"assistant","phase":"commentary","content":[]}}`
		commentaryDelta = `{"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"content_index":0,"delta":"Reading the file."}`
		commentaryDone  = `{"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Reading the file."}]}}`
		functionAdded   = `{"type":"response.output_item.added","output_index":2,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"read_file","arguments":""}}`
		argsDelta1      = `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":2,"delta":"{\"path\":"}`
		argsDelta2      = `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":2,"delta":"\"/a\"}"}`
		argsDone        = `{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":2,"arguments":"{\"path\":\"/a\"}"}`
		functionDone    = `{"type":"response.output_item.done","output_index":2,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"read_file","arguments":"{\"path\":\"/a\"}"}}`
		customAdded     = `{"type":"response.output_item.added","output_index":3,"item":{"id":"ctc_1","type":"custom_tool_call","call_id":"call_2","name":"apply_patch","input":""}}`
		inputDelta      = `{"type":"response.custom_tool_call_input.delta","item_id":"ctc_1","output_index":3,"delta":"*** Begin Patch"}`
		customDone      = `{"type":"response.output_item.done","output_index":3,"item":{"id":"ctc_1","type":"custom_tool_call","call_id":"call_2","name":"apply_patch","input":"*** Begin Patch"}}`
		searchAdded     = `{"type":"response.output_item.added","output_index":4,"item":{"id":"ws_1","type":"web_search_call","status":"in_progress"}}`
		searchProgress  = `{"type":"response.web_search_call.in_progress","item_id":"ws_1","output_index":4}`
		searchDone      = `{"type":"response.output_item.done","output_index":4,"item":{"id":"ws_1","type":"web_search_call","status":"completed"}}`
		answerAdded     = `{"type":"response.output_item.added","output_index":5,"item":{"id":"msg_2","type":"message","role":"assistant","phase":"final_answer","content":[]}}`
		answerDelta     = `{"type":"response.output_text.delta","item_id":"msg_2","output_index":5,"content_index":0,"delta":"Done."}`
		answerDone      = `{"type":"response.output_item.done","output_index":5,"item":{"id":"msg_2","type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Done."}]}}`
		errorEvent      = `{"type":"error","code":"server_error","message":"The server had an error","param":null}`
		done            = "data: [DONE]\n\n"
	)
	completed := `{"type":"response.completed","response":` + completion + `}`
	// streamed carries every item of completion. Items are read from their
	// added and done events, not from the deltas.
	streamed := []string{
		created,
		reasoningAdded, summaryDelta, summaryDone, reasoningDone,
		commentaryAdded, commentaryDelta, commentaryDone,
		functionAdded, argsDelta1, argsDelta2, argsDone, functionDone,
		customAdded, inputDelta, customDone,
		searchAdded, searchProgress, searchDone,
		answerAdded, answerDelta, answerDone,
	}
	stream := responsesSSE(append(streamed, completed)...)
	// addedTool is the function call as output_item.added carries it, before
	// its arguments.
	addedTool := recorder.ToolUsageRecord{MsgID: "resp_1", ItemID: "fc_1", ToolCallID: "call_1", Tool: "read_file"}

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

	// Invalid events lose only their own facts, as with invalid fields.
	t.Run("InvalidStreamEvents", func(t *testing.T) {
		t.Parallel()
		body := responsesSSE(
			created,
			`{"type":"response.in_progress","response":{"id":"resp_2","service_tier":"flex"}}`,
			`{"type":"response.in_progress","response":"resp_1"}`,
			`{"type":"future.event"}`,
			`{"type":42}`,
			`{"type":"response.output_item.added","output_index":-1,"item":{"id":"fc_8","type":"function_call"}}`,
			`{"type":"response.output_item.added","output_index":"2","item":{"id":"fc_8","type":"function_call"}}`,
			functionAdded,
			// An item without a type does not replace the one already added.
			`{"type":"response.output_item.done","output_index":2,"item":{"id":"fc_1"}}`,
			// A final event with an invalid ID or of another response does
			// not end the stream.
			`{"type":"response.completed","response":{"id":42,"service_tier":"flex","output":[]}}`,
			`{"type":"response.completed","response":{"id":"resp_2","output":[]}}`,
			`{"type":"response.completed","response":`+withoutOutput+`}`,
		)

		e := extractors.NewResponses(slog.Make())
		request := `{"model":"gpt-test","stream":true,"input":"hi"}`
		require.NoError(t, e.ExtractRequest(t.Context(), []byte(request), &recorder.InterceptionRecord{}))
		header := http.Header{"Content-Type": {"text/event-stream"}}
		got, err := e.ExtractResponse(t.Context(), http.StatusOK, header, []byte(body))
		for _, wantErr := range []string{
			`unexpected event of response "resp_2" in stream of "resp_1"`,
			"unexpected response.in_progress response type: String",
			`unexpected responses event type "future.event"`,
			"unexpected type type",
			"missing or negative output_index",
			"unexpected output_index type: String",
			"output item at index 2: missing type",
			"unexpected id type: Number",
		} {
			require.ErrorContains(t, err, wantErr)
		}
		require.NotContains(t, err.Error(), "ended without a final event")
		require.Equal(t, extractors.ResponseResult{
			Prompt: extracted.Prompt,
			Tokens: extracted.Tokens,
			Tools:  []recorder.ToolUsageRecord{addedTool},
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
			// Streamed items are recorded once: the final event's output
			// replaces them.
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
			// A final event without output records the streamed items.
			name:        "FinalEventWithoutOutput",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(append(streamed, `{"type":"response.completed","response":`+withoutOutput+`}`)...)),
			want:        extracted,
		},
		{
			// A completed response can leave streamed items out of its output.
			// They are still recorded.
			name:        "FinalEventWithEmptyOutput",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(append(streamed, `{"type":"response.completed","response":{"id":"resp_1","output":[]}}`)...)),
			want:        extractors.ResponseResult{Prompt: extracted.Prompt, Tools: extracted.Tools, Thoughts: extracted.Thoughts},
		},
		{
			// A completed response that omits earlier streamed items matches
			// remaining ones by ID instead of array position, and appends
			// items not seen in the stream.
			name:        "FinalEventWithPartialOutput",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(responsesSSE(
				created,
				reasoningAdded, reasoningDone,
				functionAdded, functionDone,
				customAdded,
				`{"type":"response.completed","response":{"id":"resp_1","output":[`+
					`{"id":"ctc_1","type":"custom_tool_call","call_id":"call_2","name":"apply_patch","input":"*** Begin Patch"},`+
					`{"id":"ws_1","type":"web_search_call","status":"completed"}]}}`,
			)),
			want: extractors.ResponseResult{
				Prompt:   extracted.Prompt,
				Tools:    extracted.Tools,
				Thoughts: extracted.Thoughts[:1],
			},
		},
		{
			// Function and custom tool calls without an item ID still match
			// their streamed snapshot by call_id.
			name:        "FinalEventMatchesToolCallByCallID",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(responsesSSE(
				created,
				`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","call_id":"call_1","name":"read_file","arguments":""}}`,
				`{"type":"response.completed","response":{"id":"resp_1","output":[`+
					`{"type":"function_call","call_id":"call_1","name":"read_file","arguments":"{\"path\":\"/a\"}"}]}}`,
			)),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  []recorder.ToolUsageRecord{{MsgID: "resp_1", ToolCallID: "call_1", Tool: "read_file", Args: json.RawMessage(`{"path":"/a"}`)}},
			},
		},
		{
			// An incomplete response, such as one that reached
			// max_output_tokens, is a final event but not an error.
			name:        "Incomplete",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(created, `{"type":"response.incomplete","response":`+completion+`}`)),
			want:        extracted,
		},
		{
			// A stream cut inside an item keeps the items done before it, and
			// the cut item as it was added.
			name:        "TruncatedInsideItem",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(created, reasoningAdded, summaryDelta, reasoningDone, functionAdded, argsDelta1)),
			want: extractors.ResponseResult{
				Prompt:   extracted.Prompt,
				Tools:    []recorder.ToolUsageRecord{addedTool},
				Thoughts: extracted.Thoughts[:1],
			},
			wantErrs: []string{"responses stream ended without a final event"},
		},
		{
			// OpenAI-compatible providers can end the stream with [DONE].
			name:        "DoneWithoutFinalEvent",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(created, functionAdded, functionDone) + done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  extracted.Tools[:1],
			},
		},
		{
			// Keepalives are ignored even after the terminal event.
			name:        "Keepalives",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(responsesSSE(
				created, `{"type":"keepalive","sequence_number":1}`,
				completed, `{"type":"keepalive","sequence_number":3}`,
			)),
			want: extracted,
		},
		{
			// A [DONE] that closes the stream after its final event is not a
			// trailing event.
			name:        "DoneAndPingAfterFinalEvent",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(stream + "event: ping\ndata: {}\n\n" + done),
			want:        extracted,
		},
		{
			// Events after the final event, even errors, are not recorded. A
			// [DONE] is not counted.
			name:        "EventsAfterFinalEvent",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(stream + done + responsesSSE(functionAdded, errorEvent) + done),
			want:        extracted,
			wantErrs:    []string{"unexpected events after response.completed: 2"},
		},
		{
			name:        "MalformedEventSkipped",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(append(streamed, "not JSON", completed)...)),
			want:        extracted,
			wantErrs:    []string{"event is not a JSON object"},
		},
		{
			// An error event ends the stream: items streamed before it are
			// kept and later events are not recorded.
			name:        "ErrorEventMidToolCall",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(created, functionAdded, argsDelta1, errorEvent, completed) + done),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tools:  []recorder.ToolUsageRecord{addedTool},
			},
			wantErrorMessage: "The server had an error",
			wantErrs:         []string{"unexpected events after error: 1"},
		},
		{
			// An OpenAI error envelope, which OpenAI-compatible providers send.
			name:             "ErrorEnvelope",
			streaming:        true,
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(responsesSSE(created, `{"error":{"message":"overloaded","type":"server_error"}}`)),
			want:             extractors.ResponseResult{Prompt: extracted.Prompt},
			wantErrorMessage: "overloaded",
		},
		{
			name:             "GeminiErrorArray",
			streaming:        true,
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(`data: [{"error":{"code":400,"message":"Please pass a valid API key","status":"INVALID_ARGUMENT"}}]` + "\n\n"),
			wantErrorMessage: `[{"error":{"code":400,"message":"Please pass a valid API key","status":"INVALID_ARGUMENT"}}]`,
		},
		{
			name:             "PlainTextErrorEvent",
			streaming:        true,
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte("event: error\ndata: upstream unavailable\n\n"),
			wantErrorMessage: "upstream unavailable",
		},
		{
			// A later snapshot replaces the item, so the fields it gets wrong
			// are reported and lost.
			name:        "MalformedDoneItem",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(responsesSSE(created, functionAdded,
				`{"type":"response.output_item.done","output_index":2,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":5,"arguments":7}}`) + done),
			want: extractors.ResponseResult{Prompt: extracted.Prompt, Tools: []recorder.ToolUsageRecord{
				{MsgID: "resp_1", ItemID: "fc_1", ToolCallID: "call_1"},
			}},
			wantErrs: []string{"unexpected name type", "unexpected arguments type", "output item at index 2: missing tool call name"},
		},
		{
			name:        "MalformedFinalItem",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(responsesSSE(created, reasoningAdded, reasoningDone,
				`{"type":"response.completed","response":{"id":"resp_1","output":[5]}}`)),
			want:     extractors.ResponseResult{Prompt: extracted.Prompt, Thoughts: extracted.Thoughts[:1]},
			wantErrs: []string{"output item at index 0: expected object"},
		},
		{
			name:             "MalformedFailedEvent",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(responsesSSE(created, `{"type":"response.failed","response":"boom"}`, completed)),
			want:             extractors.ResponseResult{Prompt: extracted.Prompt},
			wantErrorMessage: `{"type":"response.failed","response":"boom"}`,
			wantErrs:         []string{"unexpected response.failed response type", "unexpected events after response.failed: 1"},
		},
		{
			name:             "MalformedErrorFields",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(responsesSSE(`{"type":"error","message":5,"code":{},"param":false}`)),
			wantErrorMessage: `{"type":"error","message":5,"code":{},"param":false}`,
			wantErrs:         []string{"unexpected message type", "unexpected code type", "unexpected param type"},
		},
		{
			name:             "NestedErrorEvent",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(responsesSSE(`{"type":"error","error":{"code":"server_error","message":"nested"}}`)),
			wantErrorMessage: "nested",
		},
		{
			// A failed response can omit calls already delivered by the stream.
			name:        "Failed",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(responsesSSE(created, functionAdded, functionDone,
				`{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","message":"The model failed"},"output":[]}}`)),
			want:             extractors.ResponseResult{Prompt: extracted.Prompt, Tools: extracted.Tools[:1]},
			wantErrorMessage: "The model failed",
		},
		{
			// An incomplete response can omit items already delivered by the stream.
			name:        "IncompletePreservesStreamedItems",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(responsesSSE(created, functionAdded, functionDone,
				`{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","output":[]}}`)),
			want: extractors.ResponseResult{Prompt: extracted.Prompt, Tools: extracted.Tools[:1]},
		},
		{
			// A response.failed for another response ID is reported and does
			// not end the stream.
			name:        "ForeignFailedSkipped",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(created, `{"type":"response.failed","response":{"id":"resp_2","status":"failed","error":null}}`, completed)),
			want:        extracted,
			wantErrs:    []string{`unexpected event of response "resp_2" in stream of "resp_1"`},
		},
		{
			// An error field that is not evidence of a failure is reported
			// and does not end the stream.
			name:        "UnrecognizedErrorFieldInEvent",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(responsesSSE(created, `{"type":"response.in_progress","response":{"id":"resp_1"},"error":{}}`, completed)),
			want:        extracted,
			wantErrs:    []string{"unexpected error object: no message, code or type"},
		},
		{
			// An error event is a failure whatever it carries. Its raw data
			// is the message when the nested error is not recognized.
			name:             "ErrorEventWithEmptyNestedError",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(responsesSSE(`{"type":"error","error":""}`)),
			wantErrorMessage: `{"type":"error","error":""}`,
			wantErrs:         []string{"unexpected error type: String"},
		},
		{
			// Per-counter usage keeps the last valid value across response events.
			name:        "UsagePreservesLastGoodCounter",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			// An invalid usage does not replace the valid one before it.
			body: []byte(responsesSSE(
				`{"type":"response.in_progress","response":{"id":"resp_1","model":"gpt-test-1","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":3,"cache_write_tokens":4},"output_tokens_details":{"reasoning_tokens":1}}}}`,
				`{"type":"response.in_progress","response":{"id":"resp_1","model":"gpt-test-1","usage":"x"}}`,
				`{"type":"response.completed","response":{"id":"resp_1","model":"gpt-test-1","usage":{"input_tokens":"bad","output_tokens":5,"output_tokens_details":{"reasoning_tokens":"bad"}}}}`,
			)),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tokens: []recorder.TokenUsageRecord{{
					MsgID:                 "resp_1",
					ProviderModel:         "gpt-test-1",
					Input:                 3,
					Output:                5,
					CacheReadInputTokens:  3,
					CacheWriteInputTokens: 4,
					ExtraTokenTypes:       map[string]int64{"output_reasoning": 1, "total_tokens": 12},
				}},
			},
			wantErrs: []string{"unexpected usage type: String", "unexpected input_tokens type: String", "unexpected output_tokens_details.reasoning_tokens type: String"},
		},
		{
			name:             "MalformedNestedErrorType",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(responsesSSE(`{"type":"error","error":{"type":42,"message":"nested"}}`)),
			wantErrorMessage: "nested",
			wantErrs:         []string{"unexpected type type: Number"},
		},
		{
			// A failed response is an upstream error even without an error.
			name:             "FailedWithoutError",
			streaming:        true,
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(responsesSSE(`{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":null}}`)),
			want:             extractors.ResponseResult{Prompt: extracted.Prompt},
			wantErrorMessage: `response status "failed"`,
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
