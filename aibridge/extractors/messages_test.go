package extractors_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/extractors"
	"github.com/coder/coder/v2/aibridge/intercept/messages"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/testutil"
)

func TestMessagesExtractRequest(t *testing.T) {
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
			body:       `{"model":"claude-test","messages":[{"role":"user","content":"hi"}]}`,
			wantModel:  "claude-test",
			wantPrompt: new("hi"),
		},
		{
			name:           "AllFields",
			body:           `{"model":"claude-test","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"},{"type":"text","text":"hi"}]}]}`,
			wantModel:      "claude-test",
			wantToolCallID: new("toolu_1"),
			wantPrompt:     new("hi"),
		},
		{
			name:      "NoPrompt",
			body:      `{"model":"claude-test","messages":[]}`,
			wantModel: "claude-test",
		},
		{
			name:       "EmptyPrompt",
			body:       `{"model":"claude-test","messages":[{"role":"user","content":""}]}`,
			wantModel:  "claude-test",
			wantPrompt: new(""),
		},
		{
			name:      "PromptError",
			body:      `{"model":"claude-test","messages":{}}`,
			wantErr:   "read last user prompt",
			wantModel: "claude-test",
		},
		{
			name:    "InvalidBody",
			body:    `not JSON`,
			wantErr: "parse messages request",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := extractors.NewMessages(slog.Make())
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
			got, err := e.ExtractResponse(t.Context(), http.StatusOK, header, []byte(`{"id":"msg_1"}`))
			require.NoError(t, err)
			var wantPrompt *recorder.PromptUsageRecord
			if tc.wantPrompt != nil {
				wantPrompt = &recorder.PromptUsageRecord{MsgID: "msg_1", Prompt: *tc.wantPrompt}
			}
			require.Equal(t, wantPrompt, got.Prompt)
		})
	}
}

func TestMessagesExtractResponse(t *testing.T) {
	t.Parallel()
	const message = `{"id":"msg_1","model":"claude-test-1","content":[` +
		`{"type":"thinking","thinking":"pondering","signature":"sig"},` +
		`{"type":"redacted_thinking","data":"secret"},` +
		`{"type":"text","text":"reading"},` +
		`{"type":"tool_use","id":"toolu_1","name":"Read","input":{"path":"/a"}}],` +
		`"usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,` +
		`"cache_creation":{"ephemeral_1h_input_tokens":5,"ephemeral_5m_input_tokens":6},` +
		`"server_tool_use":{"web_search_requests":7},"service_tier":"priority"}}`
	extracted := extractors.ResponseResult{
		Prompt: &recorder.PromptUsageRecord{MsgID: "msg_1", Prompt: "hi"},
		Tokens: []recorder.TokenUsageRecord{{
			MsgID:                 "msg_1",
			ProviderModel:         "claude-test-1",
			Input:                 1,
			Output:                2,
			CacheReadInputTokens:  3,
			CacheWriteInputTokens: 4,
			ExtraTokenTypes: map[string]int64{
				"cache_ephemeral_1h_input": 5,
				"cache_ephemeral_5m_input": 6,
				"web_search_requests":      7,
			},
			Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
		}},
		Tools: []recorder.ToolUsageRecord{{
			MsgID:      "msg_1",
			ToolCallID: "toolu_1",
			Tool:       "Read",
			Args:       json.RawMessage(`{"path":"/a"}`),
		}},
		Thoughts: []recorder.ModelThoughtRecord{{
			Content:  "pondering",
			Metadata: recorder.Metadata{"source": recorder.ThoughtSourceThinking},
		}},
	}

	var response struct {
		Content []json.RawMessage `json:"content"`
	}
	require.NoError(t, json.Unmarshal([]byte(message), &response))

	const startWithoutUsage = "event: message_start\n" +
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-test-1"}}` + "\n\n"
	const messageStop = "event: message_stop\n" + `data: {"type":"message_stop"}` + "\n\n"
	const messageEnd = "event: message_delta\n" +
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":2}}` + "\n\n" + messageStop
	const overloadedEvent = "event: error\n" + `data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}` + "\n\n"
	const unknownErrorEvent = "event: error\n" + `data: {"type":"error","error":{"type":"future_error","message":"Unexpected"}}` + "\n\n"

	// stream carries the facts of message as SSE, with fragmented thinking and
	// tool input, and blocks that are not recorded.
	const stream = "event: message_start\n" +
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-test-1","content":[],` +
		`"usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,` +
		`"cache_creation":{"ephemeral_1h_input_tokens":5,"ephemeral_5m_input_tokens":6},` +
		`"server_tool_use":{"web_search_requests":7},"service_tier":"priority"}}}` + "\n\n" +
		"event: content_block_start\n" +
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"ponder"}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"ing"}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}` + "\n\n" +
		"event: content_block_stop\n" +
		`data: {"type":"content_block_stop","index":0}` + "\n\n" +
		"event: content_block_start\n" +
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"secret"}}` + "\n\n" +
		"event: content_block_start\n" +
		`data: {"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"reading"}}` + "\n\n" +
		"event: content_block_start\n" +
		`data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_1","name":"Read","input":{}}}` + "\n\n" +
		"event: ping\n" +
		`data: {"type":"ping"}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"\"/a\"}"}}` + "\n\n" + messageEnd

	// streamUntil returns stream cut before the first event of eventType,
	// followed by suffix.
	streamUntil := func(eventType, suffix string) []byte {
		before, _, found := strings.Cut(stream, "event: "+eventType+"\n")
		require.True(t, found)
		return []byte(before + suffix)
	}
	// beforeMessageDelta holds the facts extracted before message_delta.
	beforeMessageDelta := extracted
	beforeMessageDelta.Tokens = slices.Clone(extracted.Tokens)
	beforeMessageDelta.Tokens[0].Output = 1

	deltaUsageStreamed := extractors.ResponseResult{
		Prompt: extracted.Prompt,
		Tokens: []recorder.TokenUsageRecord{{
			MsgID:         "msg_1",
			ProviderModel: "claude-test-1",
			Input:         10,
			Output:        2,
			ExtraTokenTypes: map[string]int64{
				"cache_ephemeral_1h_input": 0,
				"cache_ephemeral_5m_input": 0,
				"web_search_requests":      1,
			},
			Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
		}},
	}

	withoutToolInput := extracted
	withoutToolInput.Tools = slices.Clone(extracted.Tools)
	withoutToolInput.Tools[0].Args = json.RawMessage(nil)

	// A tool call without an ID is recorded as received.
	withoutToolCallID := extracted
	withoutToolCallID.Tools = slices.Clone(extracted.Tools)
	withoutToolCallID.Tools[0].ToolCallID = ""

	withoutToolIdentity := withoutToolCallID
	withoutToolIdentity.Tools = slices.Clone(withoutToolCallID.Tools)
	withoutToolIdentity.Tools[0].Tool = ""

	partialUsage := extracted
	partialUsage.Tokens = slices.Clone(extracted.Tokens)
	partialUsage.Tokens[0].Output = 0

	for _, tc := range []struct {
		name string
		// streaming is the request's stream flag.
		streaming   bool
		status      int
		contentType string
		body        []byte // Nil uses the default Message response.
		// noResponse passes a nil body, as when no upstream response was
		// accepted.
		noResponse   bool
		setFields    map[string]any
		deleteFields []string
		want         extractors.ResponseResult
		// wantErrs are the expected extraction errors.
		wantErrs []string
		// notWantErr is an extraction error that must not be reported.
		notWantErr string
		wantLogErr string
		// wantErrorStatus and wantErrorMessage describe the decoded error
		// response. Empty wantErrorMessage means none.
		wantErrorStatus  int
		wantErrorMessage string
	}{
		{
			name:        "JSON",
			status:      http.StatusOK,
			contentType: "application/json",
			want:        extracted,
		},
		{
			name:        "NullUsage",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"usage": nil},
			want:        extractors.ResponseResult{Prompt: extracted.Prompt, Tools: extracted.Tools, Thoughts: extracted.Thoughts},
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
			name:        "MixedToolCallTypes",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields: map[string]any{
				"content": append([]json.RawMessage{
					json.RawMessage(`{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"q"}}`),
					json.RawMessage(`{"type":"mcp_tool_use","id":"mcptoolu_1","name":"list_issues","server_name":"github","input":{"repo":"r"}}`),
					json.RawMessage(`{"type":"future_block","id":"future_1"}`),
				}, response.Content...),
			},
			want: extractors.ResponseResult{
				Prompt:   extracted.Prompt,
				Tokens:   extracted.Tokens,
				Thoughts: extracted.Thoughts,
				Tools: []recorder.ToolUsageRecord{
					{
						MsgID:      "msg_1",
						ToolCallID: "srvtoolu_1",
						Tool:       "web_search",
						Args:       json.RawMessage(`{"query":"q"}`),
					},
					{
						MsgID:      "msg_1",
						ToolCallID: "mcptoolu_1",
						Tool:       "list_issues",
						Args:       json.RawMessage(`{"repo":"r"}`),
					},
					extracted.Tools[0],
				},
			},
		},
		{
			name:         "MissingToolInput",
			status:       http.StatusOK,
			contentType:  "application/json",
			deleteFields: []string{"content.3.input"},
			want:         withoutToolInput,
		},
		{
			name:        "NonObjectResponse",
			status:      http.StatusOK,
			contentType: "application/json",
			body:        []byte("[]"),
			wantErrs:    []string{"expected response object"},
		},
		{
			name:        "InvalidUsageTokenType",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"usage.output_tokens": true},
			want:        partialUsage,
			wantErrs:    []string{"unexpected output_tokens type"},
		},
		{
			name:        "InvalidUsageTokenValue",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"usage.output_tokens": 1.5},
			want:        partialUsage,
			wantErrs:    []string{"invalid integer in output_tokens"},
		},
		{
			name:         "ToolCallWithoutID",
			status:       http.StatusOK,
			contentType:  "application/json",
			deleteFields: []string{"content.3.id"},
			want:         withoutToolCallID,
			wantErrs:     []string{"content block at index 3: missing tool call id"},
		},
		{
			name:        "InvalidToolIDType",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"content.3.id": 42},
			want:        withoutToolCallID,
			wantErrs:    []string{"content block at index 3: unexpected id type"},
		},
		{
			name:        "InvalidContentBlock",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields: map[string]any{
				"content": append([]json.RawMessage{json.RawMessage("42")}, response.Content...),
			},
			want:     extracted,
			wantErrs: []string{"unexpected content block at index 0"},
		},
		{
			name:        "InvalidContentShape",
			status:      http.StatusOK,
			contentType: "application/json",
			setFields:   map[string]any{"content": map[string]any{"items": response.Content}},
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tokens: extracted.Tokens,
			},
			wantErrs: []string{"unexpected content type"},
		},
		{
			// The response content type takes precedence over the request.
			name:        "JSONToStreamingRequest",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "application/json; charset=utf-8",
			want:        extracted,
		},
		{
			name:       "MissingContentType",
			status:     http.StatusOK,
			want:       extracted,
			wantLogErr: "missing response content type",
		},
		{
			name:       "MissingContentTypeStreamingRequest",
			streaming:  true,
			status:     http.StatusOK,
			body:       []byte(stream),
			want:       extracted,
			wantLogErr: "missing response content type",
		},
		{
			name:        "MalformedContentType",
			status:      http.StatusOK,
			contentType: "application/json; charset",
			want:        extracted,
			wantLogErr:  "mime: invalid media parameter",
		},
		{
			name:        "UnsupportedContentTypeStreamingRequest",
			streaming:   true,
			status:      http.StatusOK,
			contentType: "text/plain",
			wantErrs:    []string{"message_start=0, message_stop=0"},
			wantLogErr:  `unsupported response content type "text/plain"`,
		},
		{
			// The response content type takes precedence over the request.
			name:        "EventStream",
			status:      http.StatusOK,
			contentType: "text/event-stream; charset=utf-8",
			body:        []byte(stream),
			want:        extracted,
		},
		{
			name:        "UnexpectedSecondMessage",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(stream + stream),
			want:        extracted,
			wantErrs:    []string{"unexpected events after message_stop"},
		},
		{
			name:        "SecondStartBeforeStop",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: streamUntil("message_stop", "event: message_start\n"+
				`data: {"type":"message_start","message":{"id":"msg_2","usage":{"output_tokens":99}}}`+"\n\n"+messageStop),
			want:     extracted,
			wantErrs: []string{"message_start=2, message_stop=1"},
		},
		{
			name:        "DuplicateMessageStop",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(stream + messageStop),
			want:        extracted,
			wantErrs:    []string{"unexpected events after message_stop: 1"},
		},
		{
			// message_stop ends the stream: later events, including errors,
			// malformed events and events with empty data, are counted once,
			// and pings are not.
			name:        "EventsAfterStopCounted",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(stream + "event: content_block_delta\n" +
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"late"}}` + "\n\n" +
				"event: ping\ndata: {}\n\n" + "event: message_delta\ndata:\n\n" + "event: message_delta\ndata: {\n\n" + overloadedEvent),
			want:       extracted,
			wantErrs:   []string{"unexpected events after message_stop: 4"},
			notWantErr: "invalid JSON",
		},
		{
			name:        "StreamedServerAndMCPTools",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: streamUntil("content_block_start", "event: content_block_start\n"+
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srv_1","name":"web_search","input":{}}}`+"\n\n"+
				"event: content_block_delta\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"q\"}"}}`+"\n\n"+
				"event: content_block_stop\n"+`data: {"type":"content_block_stop","index":0}`+"\n\n"+
				"event: content_block_start\n"+`data: {"type":"content_block_start","index":1,"content_block":{"type":"mcp_tool_use","id":"mcp_1","name":"list_issues","server_name":"github","input":{}}}`+"\n\n"+
				"event: content_block_delta\n"+`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":""}}`+"\n\n"+
				"event: content_block_stop\n"+`data: {"type":"content_block_stop","index":1}`+"\n\n"+messageEnd),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tokens: extracted.Tokens,
				Tools: []recorder.ToolUsageRecord{
					{MsgID: "msg_1", ToolCallID: "srv_1", Tool: "web_search", Args: json.RawMessage(`{"query":"q"}`)},
					{MsgID: "msg_1", ToolCallID: "mcp_1", Tool: "list_issues", Args: json.RawMessage(`{}`)},
				},
			},
		},
		{
			name:        "StopWithoutStart",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte("event: message_stop\n" + `data: {"type":"message_stop"}` + "\n\n"),
			wantErrs:    []string{"message_start=0, message_stop=1"},
		},
		{
			name:        "KeepaliveWithoutMessage",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(": keepalive\n\n"),
			wantErrs:    []string{"message_start=0, message_stop=0"},
		},
		{
			name:        "StreamDeltaUsage",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			// Reported zero extras in message_start are recorded and kept
			// when later deltas omit them; updated totals replace earlier
			// values.
			body: []byte("event: message_start\n" +
				`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-test-1","content":[],` +
				`"usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":3,"cache_creation_input_tokens":0,` +
				`"cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":0},` +
				`"server_tool_use":{"web_search_requests":0},"service_tier":"priority"}}}` + "\n\n" +
				"event: message_delta\n" + `data: {"type":"message_delta","delta":{},` +
				`"usage":{"input_tokens":10,"cache_read_input_tokens":0,"output_tokens":1,` +
				`"server_tool_use":{"web_search_requests":1}}}` + "\n\n" +
				"event: message_delta\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},` +
				`"usage":{"output_tokens":2}}` + "\n\n" +
				messageStop),
			want: deltaUsageStreamed,
		},
		{
			name:             "FirstStreamErrorPreservesPartialMessage",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             streamUntil("message_delta", overloadedEvent+unknownErrorEvent+messageEnd),
			want:             beforeMessageDelta,
			wantErrs:         []string{"unexpected events after error"},
			wantErrorStatus:  0,
			wantErrorMessage: "Overloaded",
		},
		{
			name:             "UnknownStreamErrorBeforeStart",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte(unknownErrorEvent),
			wantErrorMessage: "Unexpected",
		},
		{
			name:        "MissingTerminalEvent",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        streamUntil("message_stop", "event: message_delta\ndata: upstream unavailable\n\n"),
			want:        extracted,
			wantErrs:    []string{"decode message_delta event: invalid JSON", "message_start=1, message_stop=0"},
		},
		{
			name:        "MalformedEventsSkipped",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: streamUntil("message_delta", "event: message_start\ndata: {\n\n"+"event: message_stop\ndata: {\n\n"+
				"event: message_delta\ndata: {\n\n"+messageEnd),
			want: extracted,
			wantErrs: []string{
				"decode message_start event: invalid JSON",
				"decode message_stop event: invalid JSON",
				"decode message_delta event: invalid JSON",
			},
			notWantErr: "expected one message_start",
		},
		{
			name:        "UnknownEventsSkipped",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: streamUntil("message_delta", `data: {"type":"message_stop"}`+"\n\n"+
				"event: future_event\ndata: {}\n\n"+messageEnd),
			want:     extracted,
			wantErrs: []string{`unexpected messages event type "message"`, `unexpected messages event type "future_event"`},
		},
		{
			name:        "InvalidPingSkipped",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        streamUntil("message_delta", "event: ping\ndata: {\n\n"+messageEnd),
			want:        extracted,
		},
		{
			name:             "StreamErrorWithoutEnvelope",
			status:           http.StatusOK,
			contentType:      "text/event-stream",
			body:             []byte("event: error\n" + `data: {"error":"overloaded"}` + "\n\n"),
			wantErrorMessage: `{"error":"overloaded"}`,
		},
		{
			name:        "StreamedToolCallWithoutIdentity",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(strings.Replace(stream, `"id":"toolu_1","name":"Read"`, `"name":""`, 1)),
			want:        withoutToolIdentity,
			wantErrs:    []string{"content block at index 3: missing tool call id", "missing tool call name"},
		},
		{
			name:        "StreamWithoutUsage",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(startWithoutUsage + messageStop),
			want:        extractors.ResponseResult{Prompt: extracted.Prompt},
		},
		{
			name:        "StreamInvalidUsageType",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(startWithoutUsage + "event: message_delta\n" +
				`data: {"type":"message_delta","usage":"x"}` + "\n\n" + messageStop),
			want:     extractors.ResponseResult{Prompt: extracted.Prompt},
			wantErrs: []string{"unexpected usage type: String"},
		},
		{
			name:        "ZeroUsageInDeltaOnly",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: []byte(startWithoutUsage + "event: message_delta\n" +
				`data: {"type":"message_delta","usage":{"output_tokens":0}}` + "\n\n" + messageStop),
			want: extractors.ResponseResult{
				Prompt: extracted.Prompt,
				Tokens: []recorder.TokenUsageRecord{{MsgID: "msg_1", ProviderModel: "claude-test-1"}},
			},
		},
		{
			name:        "MalformedMessageStartKeepsUsage",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(strings.Replace(stream, `"message":{`, `"message":42,"unknown":{`, 1)),
			want: extractors.ResponseResult{
				Tokens:   []recorder.TokenUsageRecord{{Output: 2}},
				Tools:    []recorder.ToolUsageRecord{{ToolCallID: "toolu_1", Tool: "Read", Args: json.RawMessage(`{"path":"/a"}`)}},
				Thoughts: extracted.Thoughts,
			},
			wantErrs:   []string{"unexpected message_start message type: Number"},
			notWantErr: "without message_start",
		},
		{
			// A malformed block is not recorded, and its deltas are reported as
			// deltas of an unknown block.
			name:        "MalformedContentBlockStart",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(strings.Replace(stream, `"content_block":{"type":"tool_use"`, `"content_block":{"type":42`, 1)),
			want: extractors.ResponseResult{
				Prompt:   extracted.Prompt,
				Tokens:   extracted.Tokens,
				Thoughts: extracted.Thoughts,
			},
			wantErrs: []string{"unexpected type type: Number", "content_block_delta for unknown content block at index 3"},
		},
		{
			name:        "InvalidStreamedToolCallID",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body:        []byte(strings.Replace(stream, `"id":"toolu_1"`, `"id":42`, 1)),
			want:        withoutToolCallID,
			wantErrs:    []string{"content block at index 3: unexpected id type"},
		},
		{
			// A null index must not be read as block 0.
			name:        "NullBlockIndex",
			status:      http.StatusOK,
			contentType: "text/event-stream",
			body: streamUntil("content_block_start", "event: content_block_start\n"+
				`data: {"type":"content_block_start","index":null,"content_block":{"type":"text","text":""}}`+"\n\n"+messageEnd),
			want:     extractors.ResponseResult{Prompt: extracted.Prompt, Tokens: extracted.Tokens},
			wantErrs: []string{"decode content_block_start event: index must be a number, got Null"},
		},
		{
			name:        "InvalidJSON",
			status:      http.StatusOK,
			contentType: "application/json",
			body:        []byte("{"),
			wantErrs:    []string{"decode messages response"},
		},
		{
			name:       "NoResponse",
			noResponse: true,
		},
		{
			// Error responses carry an error envelope whatever the request
			// asked for.
			name:             "ErrorResponse",
			streaming:        true,
			status:           529,
			contentType:      "text/event-stream",
			body:             []byte(`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`),
			wantErrorStatus:  529,
			wantErrorMessage: "Overloaded",
		},
		{
			// Without an envelope, the response status classifies the error.
			name:        "ErrorWithoutEnvelope",
			status:      http.StatusBadGateway,
			contentType: "text/html",
			body:        []byte("<html>bad gateway</html>"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := testutil.NewFakeSink(t)
			e := extractors.NewMessages(sink.Logger())
			request := fmt.Sprintf(`{"model":"claude-test","stream":%t,"messages":[{"role":"user","content":"hi"}]}`, tc.streaming)
			require.NoError(t, e.ExtractRequest(t.Context(), []byte(request), &recorder.InterceptionRecord{}))

			header := http.Header{}
			if tc.contentType != "" {
				header.Set("Content-Type", tc.contentType)
			}
			body := tc.body
			if body == nil {
				body = []byte(message)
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
			if tc.notWantErr != "" && err != nil {
				require.NotContains(t, err.Error(), tc.notWantErr)
			}
			if tc.wantErrorMessage != "" {
				var responseErr *messages.ResponseError
				require.True(t, errors.As(got.ResponseError, &responseErr), "unexpected response error: %v", got.ResponseError)
				require.Equal(t, tc.wantErrorStatus, responseErr.StatusCode)
				require.Equal(t, tc.wantErrorMessage, responseErr.Error())
				got.ResponseError = nil
			}
			require.Equal(t, tc.want, got)
			entries := sink.Entries()
			if tc.wantLogErr != "" {
				require.Len(t, entries, 1)
				require.Equal(t, slog.LevelDebug, entries[0].Level)
				var loggedErr error
				for _, field := range entries[0].Fields {
					if field.Name == "error" {
						loggedErr, _ = field.Value.(error)
					}
				}
				require.ErrorContains(t, loggedErr, tc.wantLogErr)
			} else {
				require.Empty(t, entries)
			}
		})
	}
}
