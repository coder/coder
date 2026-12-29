package integrationtest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/packages/ssestream"
	"github.com/anthropics/anthropic-sdk-go/shared/constant"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream/eventstreamapi"
	v4signer "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"github.com/openai/openai-go/v3"
	oaissestream "github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/goleak"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge"
	"github.com/coder/coder/v2/aibridge/aibridgetest"
	aibclient "github.com/coder/coder/v2/aibridge/client"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/fixtures"
	aibheaders "github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/intercept/awssig"
	"github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/aibridge/mcp"
	"github.com/coder/coder/v2/aibridge/provider"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/sse"
	"github.com/coder/coder/v2/aibridge/utils"
	"github.com/coder/coder/v2/buildinfo"
	codertestutil "github.com/coder/coder/v2/testutil"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestAnthropicMessages(t *testing.T) {
	t.Parallel()

	t.Run("single builtin tool", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name                          string
			streaming                     bool
			proxy                         bool
			expectedInputTokens           int
			expectedOutputTokens          int
			expectedCacheReadInputTokens  int
			expectedCacheWriteInputTokens int
			expectedToolCallID            string
		}{
			{
				name:                          "streaming",
				streaming:                     true,
				expectedInputTokens:           2,
				expectedOutputTokens:          66,
				expectedCacheReadInputTokens:  13993,
				expectedCacheWriteInputTokens: 22,
				expectedToolCallID:            "toolu_01RX68weRSquLx6HUTj65iBo",
			},
			{
				name:                          "non-streaming",
				streaming:                     false,
				expectedInputTokens:           5,
				expectedOutputTokens:          84,
				expectedCacheReadInputTokens:  23490,
				expectedCacheWriteInputTokens: 0,
				expectedToolCallID:            "toolu_01AusGgY5aKFhzWrFBv9JfHq",
			},
			{
				name:                          "non-streaming/proxy",
				proxy:                         true,
				expectedInputTokens:           5,
				expectedOutputTokens:          84,
				expectedCacheReadInputTokens:  23490,
				expectedCacheWriteInputTokens: 0,
				expectedToolCallID:            "toolu_01AusGgY5aKFhzWrFBv9JfHq",
			},
			{
				name:                          "streaming/proxy",
				streaming:                     true,
				proxy:                         true,
				expectedInputTokens:           2,
				expectedOutputTokens:          61,
				expectedCacheReadInputTokens:  13993,
				expectedCacheWriteInputTokens: 22,
				expectedToolCallID:            "toolu_01RX68weRSquLx6HUTj65iBo",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, fixtures.AntSingleBuiltinTool)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(tc.proxy))

				// Make API call to aibridge for Anthropic /v1/messages
				reqBody, err := sjson.SetBytes(fix.Request(), "stream", tc.streaming)
				require.NoError(t, err)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)

				// Response-specific checks.
				if tc.streaming {
					sp := sse.NewParser()
					require.NoError(t, sp.Parse(resp.Body))

					// Ensure the message starts and completes, at a minimum.
					assert.Contains(t, sp.AllEvents(), "message_start")
					assert.Contains(t, sp.AllEvents(), "message_stop")
				} else {
					_, err = io.ReadAll(resp.Body)
					require.NoError(t, err)
				}
				bridgeServer.awaitRecordings(t)

				expectedTokenRecordings := 1
				if tc.streaming && !tc.proxy {
					// Interception mode writes message_start and message_delta separately.
					expectedTokenRecordings = 2
				}
				tokenUsages := bridgeServer.Recorder.RecordedTokenUsages()
				require.Len(t, tokenUsages, expectedTokenRecordings)

				assert.EqualValues(t, tc.expectedInputTokens, bridgeServer.Recorder.TotalInputTokens(), "input tokens miscalculated")
				assert.EqualValues(t, tc.expectedOutputTokens, bridgeServer.Recorder.TotalOutputTokens(), "output tokens miscalculated")
				assert.EqualValues(t, tc.expectedCacheReadInputTokens, bridgeServer.Recorder.TotalCacheReadInputTokens(), "cache read input tokens miscalculated")
				assert.EqualValues(t, tc.expectedCacheWriteInputTokens, bridgeServer.Recorder.TotalCacheWriteInputTokens(), "cache write input tokens miscalculated")

				toolUsages := bridgeServer.Recorder.RecordedToolUsages()
				require.Len(t, toolUsages, 1)
				assert.Equal(t, "Read", toolUsages[0].Tool)
				assert.Equal(t, tc.expectedToolCallID, toolUsages[0].ToolCallID)
				require.IsType(t, json.RawMessage{}, toolUsages[0].Args)
				var args map[string]any
				require.NoError(t, json.Unmarshal(toolUsages[0].Args.(json.RawMessage), &args))
				require.Contains(t, args, "file_path")
				assert.Equal(t, "/tmp/blah/foo", args["file_path"])

				promptUsages := bridgeServer.Recorder.RecordedPromptUsages()
				require.Len(t, promptUsages, 1)
				assert.Equal(t, "read the foo file", promptUsages[0].Prompt)

				// Verify PRM attribution is NOT present on non-Bedrock Anthropic requests.
				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)
				ua := received[0].Header.Get("User-Agent")
				assert.NotContains(t, ua, "sdk-ua-app-id",
					"PRM attribution should not be present on non-Bedrock requests")

				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
				if tc.proxy {
					requireInterceptionSucceeded(t, bridgeServer)
				}
			})
		}
	})

	// A tool_use block truncated by max_tokens carries invalid input JSON
	// which the SDK accumulator rejects; the stream must still be relayed.
	t.Run("streaming builtin tool truncated by max_tokens", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name           string
			fixture        []byte
			proxy          bool
			expectedEvents []string
		}{
			{
				name:           "with content_block_stop",
				fixture:        fixtures.AntMaxTokensTruncatedTool,
				expectedEvents: []string{"message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop"},
			},
			{
				name:           "without content_block_stop",
				fixture:        fixtures.AntMaxTokensTruncatedToolNoBlockStop,
				expectedEvents: []string{"message_start", "content_block_start", "content_block_delta", "message_delta", "message_stop"},
			},
			{
				name:           "with content_block_stop/proxy",
				fixture:        fixtures.AntMaxTokensTruncatedTool,
				proxy:          true,
				expectedEvents: []string{"message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop"},
			},
			{
				name:           "without content_block_stop/proxy",
				fixture:        fixtures.AntMaxTokensTruncatedToolNoBlockStop,
				proxy:          true,
				expectedEvents: []string{"message_start", "content_block_start", "content_block_delta", "message_delta", "message_stop"},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(tc.proxy))

				reqBody, err := sjson.SetBytes(fix.Request(), "stream", true)
				require.NoError(t, err)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)

				require.Equal(t, tc.expectedEvents, sseEventTypes(readSSEEvents(t, resp)))
				bridgeServer.awaitRecordings(t)

				toolUsages := bridgeServer.Recorder.RecordedToolUsages()
				require.Len(t, toolUsages, 1)
				assert.Equal(t, "Read", toolUsages[0].Tool)
				assert.Equal(t, "toolu_01TruncatedRead00000001", toolUsages[0].ToolCallID)
				assert.Equal(t, `{"file_path": "/tmp/bl`, toolUsages[0].Args)

				requireInterceptionSucceeded(t, bridgeServer)
			})
		}
	})

	// Injected MCP tools must never run on input the SDK accumulator rejected.
	t.Run("streaming injected tool with invalid input", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name           string
			fixture        []byte
			endBefore      string
			expectedEvents []string
			wantErr        bool
		}{
			{
				name:           "stop_reason max_tokens",
				fixture:        fixtures.AntMaxTokensTruncatedInjectedTool,
				expectedEvents: []string{"message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop"},
			},
			{
				name:           "stop_reason tool_use",
				fixture:        fixtures.AntInjectedToolInvalidInput,
				expectedEvents: []string{"message_start", "content_block_start", "content_block_delta", "content_block_stop", "error"},
				wantErr:        true,
			},
			{
				name:           "upstream closes before message_stop",
				fixture:        fixtures.AntInjectedToolInvalidInput,
				endBefore:      "event: message_delta",
				expectedEvents: []string{"message_start", "content_block_start", "content_block_delta", "content_block_stop", "error"},
				wantErr:        true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture)
				upstreamResp := testutil.NewFixtureResponse(fix)
				if tc.endBefore != "" {
					var found bool
					upstreamResp.Streaming, _, found = bytes.Cut(upstreamResp.Streaming, []byte(tc.endBefore))
					require.True(t, found)
				}
				upstream := testutil.NewMockUpstream(ctx, t, upstreamResp)
				mockMCP := setupMCPForTest(t, defaultTracer)
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withMCP(mockMCP))

				reqBody, err := sjson.SetBytes(fix.Request(), "stream", true)
				require.NoError(t, err)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)

				// The injected tool_use block is withheld from the client.
				events := readSSEEvents(t, resp)
				require.Equal(t, tc.expectedEvents, sseEventTypes(events))
				assert.Equal(t, "text", gjson.GetBytes(events[1].Data, "content_block.type").Str)

				assert.Empty(t, mockMCP.getCallsByTool(mockToolName))
				assert.Empty(t, bridgeServer.Recorder.RecordedToolUsages())
				assert.Len(t, upstream.ReceivedRequests(), 1)

				if !tc.wantErr {
					assert.Equal(t, "max_tokens", gjson.GetBytes(events[4].Data, "delta.stop_reason").Str)
					requireInterceptionSucceeded(t, bridgeServer)
					return
				}

				assert.Contains(t, gjson.GetBytes(events[4].Data, "error.message").Str, "accumulate event")
				intcs := bridgeServer.Recorder.RecordedInterceptions()
				require.Len(t, intcs, 1)
				ended := bridgeServer.Recorder.RecordedInterceptionEnd(intcs[0].ID)
				require.NotNil(t, ended, "interception should be ended")
				assert.Equal(t, recorder.ErrorTypeServerError, ended.ErrorType)
				assert.Contains(t, ended.ErrorMessage, "accumulate event")
			})
		}
	})

	// A message_delta without a stop reason is not terminal, so it must keep
	// the pending injected tool call.
	t.Run("streaming injected tool with interim message_delta", func(t *testing.T) {
		t.Parallel()

		interim := []byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":null,\"stop_sequence\":null},\"usage\":{\"output_tokens\":1}}\n\nevent: message_delta")
		fixture := bytes.Replace(fixtures.AntSingleInjectedTool, []byte("event: message_delta"), interim, 1)
		_, mockMCP, resp := setupInjectedToolTest(t, fixture, true, defaultTracer, pathAnthropicMessages, anthropicToolResultValidator(t))
		defer resp.Body.Close()

		require.Len(t, mockMCP.getCallsByTool(mockToolName), 1)
	})

	// When the upstream's first response is an injected tool call with no
	// text preamble and the next upstream call fails, the response must
	// remain a well-formed SSE stream. The upstream error is relayed as a
	// well-formed SSE event.
	t.Run("streaming injected tool call no preamble with upstream 500", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		fix := fixtures.Parse(t, fixtures.AntSingleInjectedToolNoPreamble)
		upstream := testutil.NewMockUpstream(ctx, t,
			testutil.NewFixtureResponse(fix),
			testutil.NewErrorResponse(http.StatusInternalServerError, ""),
		)

		mockMCP := setupMCPForTest(t, defaultTracer)
		bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withMCP(mockMCP))

		reqBody, err := sjson.SetBytes(fix.Request(), "stream", true)
		require.NoError(t, err)
		resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody)
		require.NoError(t, err)
		defer resp.Body.Close()

		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))

		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		bodyStr := string(body)

		// Once iteration 1 succeeded the response is committed as SSE,
		// so the iteration-2 error MUST be an SSE event and not a raw JSON body.
		require.Contains(t, bodyStr, "event: error",
			"iteration-2 error must be relayed as an SSE event")

		// Tool was invoked despite the iteration-2 failure.
		require.Len(t, mockMCP.getCallsByTool(mockToolName), 1,
			"expected MCP tool to be invoked exactly once")

		bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
	})
}

// readSSEEvents drains resp and returns its SSE events in order.
func readSSEEvents(t *testing.T, resp *http.Response) []ssestream.Event {
	t.Helper()

	var events []ssestream.Event
	decoder := ssestream.NewDecoder(resp)
	for decoder.Next() {
		events = append(events, decoder.Event())
	}
	require.NoError(t, decoder.Err())
	return events
}

func sseEventTypes(events []ssestream.Event) []string {
	types := make([]string, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	return types
}

func requireInterceptionSucceeded(t *testing.T, bridgeServer *bridgeTestServer) {
	t.Helper()

	intcs := bridgeServer.Recorder.RecordedInterceptions()
	require.Len(t, intcs, 1)
	ended := bridgeServer.Recorder.RecordedInterceptionEnd(intcs[0].ID)
	require.NotNil(t, ended, "interception should be ended")
	assert.Empty(t, ended.ErrorType)
	assert.Empty(t, ended.ErrorMessage)
}

func TestAnthropicMessagesModelThoughts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		streaming        bool
		proxy            bool
		fixture          []byte
		expectedThoughts []recorder.ModelThoughtRecord // nil means no model thoughts expected
	}{
		{
			name:             "single thinking block/streaming",
			streaming:        true,
			fixture:          fixtures.AntSingleBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants me to read", recorder.ThoughtSourceThinking)},
		},
		{
			name:             "single thinking block/blocking",
			streaming:        false,
			fixture:          fixtures.AntSingleBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants me to read", recorder.ThoughtSourceThinking)},
		},
		{
			name:      "multiple thinking blocks/streaming",
			streaming: true,
			fixture:   fixtures.AntMultiThinkingBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{
				newModelThought("The user wants me to read", recorder.ThoughtSourceThinking),
				newModelThought("I should use the Read tool", recorder.ThoughtSourceThinking),
			},
		},
		{
			name:      "multiple thinking blocks/blocking",
			streaming: false,
			fixture:   fixtures.AntMultiThinkingBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{
				newModelThought("The user wants me to read", recorder.ThoughtSourceThinking),
				newModelThought("I should use the Read tool", recorder.ThoughtSourceThinking),
			},
		},
		{
			name:             "parallel tool calls/streaming",
			streaming:        true,
			fixture:          fixtures.AntSingleBuiltinToolParallel,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants me to read two files", recorder.ThoughtSourceThinking)},
		},
		{
			name:             "parallel tool calls/blocking",
			streaming:        false,
			fixture:          fixtures.AntSingleBuiltinToolParallel,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants me to read two files", recorder.ThoughtSourceThinking)},
		},
		{
			name:             "thoughts without tool calls/streaming",
			streaming:        true,
			fixture:          fixtures.AntSimple,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("This is a classic philosophical question about medieval scholasticism", recorder.ThoughtSourceThinking)},
		},
		{
			name:             "thoughts without tool calls/blocking",
			streaming:        false,
			fixture:          fixtures.AntSimple,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("This is a classic philosophical question about medieval scholasticism", recorder.ThoughtSourceThinking)},
		},
		{
			name:             "no thoughts captured",
			streaming:        false,
			fixture:          fixtures.AntSingleInjectedTool,
			expectedThoughts: nil,
		},
		{
			name:             "single thinking block/blocking/proxy",
			proxy:            true,
			fixture:          fixtures.AntSingleBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants me to read", recorder.ThoughtSourceThinking)},
		},
		{
			name:    "multiple thinking blocks/blocking/proxy",
			proxy:   true,
			fixture: fixtures.AntMultiThinkingBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{
				newModelThought("The user wants me to read", recorder.ThoughtSourceThinking),
				newModelThought("I should use the Read tool", recorder.ThoughtSourceThinking),
			},
		},
		{
			name:             "parallel tool calls/blocking/proxy",
			proxy:            true,
			fixture:          fixtures.AntSingleBuiltinToolParallel,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants me to read two files", recorder.ThoughtSourceThinking)},
		},
		{
			name:             "thoughts without tool calls/blocking/proxy",
			proxy:            true,
			fixture:          fixtures.AntSimple,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("This is a classic philosophical question about medieval scholasticism", recorder.ThoughtSourceThinking)},
		},
		{
			name:             "no thoughts captured/proxy",
			proxy:            true,
			fixture:          fixtures.AntSingleInjectedTool,
			expectedThoughts: nil,
		},
		{
			name:             "single thinking block/streaming/proxy",
			streaming:        true,
			proxy:            true,
			fixture:          fixtures.AntSingleBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants me to read", recorder.ThoughtSourceThinking)},
		},
		{
			name:      "multiple thinking blocks/streaming/proxy",
			streaming: true,
			proxy:     true,
			fixture:   fixtures.AntMultiThinkingBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{
				newModelThought("The user wants me to read", recorder.ThoughtSourceThinking),
				newModelThought("I should use the Read tool", recorder.ThoughtSourceThinking),
			},
		},
		{
			name:             "parallel tool calls/streaming/proxy",
			streaming:        true,
			proxy:            true,
			fixture:          fixtures.AntSingleBuiltinToolParallel,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants me to read two files", recorder.ThoughtSourceThinking)},
		},
		{
			name:             "thoughts without tool calls/streaming/proxy",
			streaming:        true,
			proxy:            true,
			fixture:          fixtures.AntSimple,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("This is a classic philosophical question about medieval scholasticism", recorder.ThoughtSourceThinking)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(tc.proxy))

			reqBody, err := sjson.SetBytes(fix.Request(), "stream", tc.streaming)
			require.NoError(t, err)
			resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			if tc.streaming {
				sp := sse.NewParser()
				require.NoError(t, sp.Parse(resp.Body))
				assert.Contains(t, sp.AllEvents(), "message_start")
				assert.Contains(t, sp.AllEvents(), "message_stop")
			} else {
				_, err = io.ReadAll(resp.Body)
				require.NoError(t, err)
			}
			bridgeServer.awaitRecordings(t)

			bridgeServer.Recorder.VerifyModelThoughtsRecorded(t, tc.expectedThoughts)
			bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
		})
	}
}

func TestAWSBedrockIntegration(t *testing.T) {
	t.Parallel()

	t.Run("invalid config", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		// Invalid bedrock config - missing region & base url
		bedrockCfg := &config.AWSBedrock{
			Region:          "",
			AccessKey:       "test-key",
			AccessKeySecret: "test-secret",
			Model:           "test-model",
			SmallFastModel:  "test-haiku",
		}

		_, err := provider.NewAnthropic(ctx, anthropicCfg("http://unused", nil, apiKey), bedrockCfg, nil)
		require.ErrorContains(t, err, "region or base url required")
	})

	t.Run("/v1/messages", func(t *testing.T) {
		for _, streaming := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/streaming=%v", t.Name(), streaming), func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, fixtures.AntSingleBuiltinTool)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

				// We define region here to validate that with Region & BaseURL defined, the latter takes precedence.
				bedrockCfg := &config.AWSBedrock{
					Region:          "us-west-2",
					AccessKey:       "test-access-key",
					AccessKeySecret: "test-secret-key",
					Model:           "danthropic",      // This model should override the request's given one.
					SmallFastModel:  "danthropic-mini", // Unused but needed for validation.
					BaseURL:         upstream.URL,      // Use the mock server.
				}

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
					withCustomProvider(aibridgetest.NewAnthropicProvider(t, anthropicCfg(upstream.URL, upstream.Client(), apiKey), bedrockCfg)),
				)

				// Make API call to aibridge for Anthropic /v1/messages, which will be routed via AWS Bedrock.
				// We override the AWS Bedrock client to route requests through our mock server.
				reqBody, err := sjson.SetBytes(fix.Request(), "stream", streaming)
				require.NoError(t, err)
				// A client that signed the request itself leaves stale AWS headers.
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody,
					http.Header{"X-Amz-Security-Token": {"stale"}})
				require.NoError(t, err)
				defer resp.Body.Close()

				// For streaming responses, consume the body to allow the stream to complete.
				if streaming {
					// Read the streaming response.
					_, err = io.ReadAll(resp.Body)
					require.NoError(t, err)
				}

				// Verify that Bedrock-specific model name was used in the request to the mock server
				// and the interception data.
				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)

				// The Anthropic SDK's Bedrock middleware extracts "model" and "stream"
				// from the JSON body and encodes them in the URL path.
				// See: https://github.com/anthropics/anthropic-sdk-go/blob/4d669338f2041f3c60640b6dd317c4895dc71cd4/bedrock/bedrock.go#L247-L248
				pathParts := strings.Split(received[0].Path, "/")
				require.True(t, len(pathParts) >= 3 && pathParts[1] == "model", "unexpected path: %s", received[0].Path)
				require.Equal(t, bedrockCfg.Model, pathParts[2])
				require.False(t, gjson.GetBytes(received[0].Body, "model").Exists(), "model should be stripped from body")
				require.False(t, gjson.GetBytes(received[0].Body, "stream").Exists(), "stream should be stripped from body")

				// The gateway's static credentials carry no session token, so
				// the client's must not be signed and forwarded.
				require.Contains(t, received[0].Header.Get("Authorization"), "AWS4-HMAC-SHA256")
				require.Empty(t, received[0].Header.Get("X-Amz-Security-Token"))

				// Verify PRM attribution is appended to the User-Agent header.
				ua := received[0].Header.Get("User-Agent")
				require.Contains(t, ua, awssig.PRMUserAgent,
					"expected AWS PRM attribution in User-Agent header")

				interceptions := bridgeServer.Recorder.RecordedInterceptions()
				require.Len(t, interceptions, 1)
				require.Equal(t, interceptions[0].Model, bedrockCfg.Model)
				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
			})
		}
	})

	// The mantle protocol is a passthrough: the client's model is forwarded in the body
	// without remapping, only SigV4 signing (service "bedrock-mantle") is applied.
	t.Run("mantle/v1/messages", func(t *testing.T) {
		t.Parallel()

		// Messages uses the base path as configured and preserves its escaping.
		cases := []struct {
			name        string
			basePath    string
			upstreamURI string
		}{
			{name: "aws_base", basePath: "/anthropic", upstreamURI: "/anthropic/v1/messages"},
			{name: "custom_base", basePath: "/tenant%2Fone//", upstreamURI: "/tenant%2Fone/v1/messages"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, fixtures.AntSingleBuiltinTool)
				var gotURI string
				response := testutil.NewFixtureResponse(fix)
				response.OnRequest = func(r *http.Request, _ []byte) {
					gotURI = r.RequestURI
				}
				upstream := testutil.NewMockUpstream(ctx, t, response)

				// Mantle needs only region + credentials for signing (no Model fields:
				// the client supplies the model).
				bedrockCfg := &config.AWSBedrock{
					Region:          "us-west-2",
					AccessKey:       "test-access-key",
					AccessKeySecret: "test-secret-key",
					BaseURL:         upstream.URL + tc.basePath,
					Protocol:        config.BedrockProtocolMantle,
				}
				// The client's model must be forwarded unchanged.
				wantModel := gjson.GetBytes(fix.Request(), "model").String()
				require.NotEmpty(t, wantModel)

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
					withCustomProvider(aibridgetest.NewAnthropicProvider(t, anthropicCfg(upstream.URL, upstream.Client(), apiKey), bedrockCfg)),
				)

				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, fix.Request())
				require.NoError(t, err)
				defer resp.Body.Close()

				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)

				require.Equal(t, tc.upstreamURI, gotURI)
				require.Equal(t, wantModel, gjson.GetBytes(received[0].Body, "model").String(),
					"model should be forwarded unchanged")

				// SigV4-signed for the configured region and the bedrock-mantle service.
				authHeader := received[0].Header.Get("Authorization")
				require.True(t, strings.HasPrefix(authHeader, "AWS4-HMAC-SHA256"), "missing SigV4 auth: %q", authHeader)
				require.Contains(t, authHeader, "/us-west-2/bedrock-mantle/aws4_request",
					"signature must be scoped to the configured region and the bedrock-mantle service")

				require.Contains(t, received[0].Header.Get("User-Agent"),
					awssig.PRMUserAgent)

				interceptions := bridgeServer.Recorder.RecordedInterceptions()
				require.Len(t, interceptions, 1)
				require.Equal(t, wantModel, interceptions[0].Model)
				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
			})
		}
	})

	t.Run("mantle OpenAI routes", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name        string
			fixture     []byte
			model       string
			basePath    string
			requestPath string
			upstreamURI string
		}{
			{
				// The base path AWS documents for Mantle.
				name:        "responses",
				fixture:     fixtures.OaiResponsesBlockingSimple,
				model:       "openai.gpt-5.6-luna",
				basePath:    "/anthropic",
				requestPath: "/bedrock/v1/responses",
				upstreamURI: "/openai/v1/responses",
			},
			{
				name:        "gpt_oss_responses",
				fixture:     fixtures.OaiResponsesBlockingSimple,
				model:       "openai.gpt-oss-120b",
				basePath:    "/tenant%2Fone/anthropic/",
				requestPath: "/bedrock/v1/responses",
				upstreamURI: "/tenant%2Fone/v1/responses",
			},
			{
				name:        "chat completions",
				fixture:     fixtures.OaiChatSimple,
				model:       "mistral.ministral-3-3b-instruct",
				basePath:    "/tenant%2Fone/anthropic/",
				requestPath: "/bedrock/v1/chat/completions",
				upstreamURI: "/tenant%2Fone/v1/chat/completions",
			},
			{
				// A custom proxy path without a vendor suffix is kept whole.
				name:        "chat_completions_custom_base",
				fixture:     fixtures.OaiChatSimple,
				model:       "openai.gpt-5.6-luna",
				basePath:    "/tenant%2Fone/",
				requestPath: "/bedrock/v1/chat/completions",
				upstreamURI: "/tenant%2Fone/openai/v1/chat/completions",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture)
				var gotURI string
				response := testutil.NewFixtureResponse(fix)
				response.OnRequest = func(r *http.Request, _ []byte) {
					gotURI = r.RequestURI
				}
				upstream := testutil.NewMockUpstream(ctx, t, response)
				bedrockCfg := config.AWSBedrock{
					Region:          "us-west-2",
					AccessKey:       "test-access-key",
					AccessKeySecret: "test-secret-key",
					BaseURL:         upstream.URL + tc.basePath,
					Protocol:        config.BedrockProtocolMantle,
				}
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
					withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{
						Name:       config.ProviderBedrock,
						BaseURL:    upstream.URL + tc.basePath,
						HTTPClient: upstream.Client(),
					}, bedrockCfg)),
				)

				reqBody, err := sjson.SetBytes(fix.Request(), "model", tc.model)
				require.NoError(t, err)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.requestPath, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				_, err = io.Copy(io.Discard, resp.Body)
				require.NoError(t, err)

				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)
				require.Equal(t, tc.upstreamURI, gotURI, "upstream RequestURI should match expected")
				require.Equal(t, tc.model, gjson.GetBytes(received[0].Body, "model").String(),
					"model should be forwarded unchanged")

				authHeader := received[0].Header.Get("Authorization")
				require.True(t, strings.HasPrefix(authHeader, "AWS4-HMAC-SHA256"), "missing SigV4 auth: %q", authHeader)
				require.Contains(t, authHeader, "/us-west-2/bedrock-mantle/aws4_request",
					"signature must be scoped to the configured region and the bedrock-mantle service")
				require.Contains(t, received[0].Header.Get("User-Agent"), awssig.PRMUserAgent)

				interceptions := bridgeServer.Recorder.RecordedInterceptions()
				require.Len(t, interceptions, 1)
				require.Equal(t, tc.model, interceptions[0].Model)
				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
			})
		}
	})

	// BYOK: a user-supplied Bedrock API key must authenticate the upstream
	// request as a bearer token instead of being dropped in favor of the
	// deployment's SigV4 signing.
	t.Run("byok/invoke-model", func(t *testing.T) {
		for _, streaming := range []bool{true, false} {
			t.Run(fmt.Sprintf("streaming=%v", streaming), func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				const userKey = "user-bedrock-api-key"

				fix := fixtures.Parse(t, fixtures.AntSingleBuiltinTool)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
				cfg := bedrockCfg(upstream.URL)
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
					withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{HTTPClient: upstream.Client()}, *cfg)),
				)

				reqBody, err := sjson.SetBytes(fix.Request(), "stream", streaming)
				require.NoError(t, err)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, "/bedrock/v1/messages", reqBody,
					http.Header{"X-Api-Key": {userKey}})
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				if streaming {
					_, err = io.ReadAll(resp.Body)
					require.NoError(t, err)
				}

				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)

				// The user key authenticates as a bearer token; no SigV4.
				require.Equal(t, "Bearer "+userKey, received[0].Header.Get("Authorization"))
				require.NotContains(t, received[0].Header.Get("Authorization"), "AWS4-HMAC-SHA256")
				require.Empty(t, received[0].Header.Get("X-Amz-Date"))
				require.Empty(t, received[0].Header.Get("X-Api-Key"))

				// InvokeModel wire transform still applied.
				pathParts := strings.Split(received[0].Path, "/")
				require.True(t, len(pathParts) >= 3 && pathParts[1] == "model", "unexpected path: %s", received[0].Path)
				require.Equal(t, cfg.Model, pathParts[2])
				require.False(t, gjson.GetBytes(received[0].Body, "model").Exists(), "model should be stripped from body")
				require.False(t, gjson.GetBytes(received[0].Body, "stream").Exists(), "stream should be stripped from body")
				require.Contains(t, received[0].Header.Get("User-Agent"), awssig.PRMUserAgent)

				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
			})
		}
	})

	// BYOK without a base URL must reach the regional Bedrock endpoint. Falling
	// back to the Anthropic base URL would send the user's key to the wrong host.
	t.Run("byok/invoke-model/default endpoint", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		fix := fixtures.Parse(t, fixtures.AntSingleBuiltinTool)
		upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

		// Record the host the bridge targets, then serve it from the mock.
		var gotHost atomic.Value
		client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			gotHost.Store(req.URL.Host)
			req = req.Clone(req.Context())
			req.URL.Scheme, req.URL.Host = "http", upstream.Listener.Addr().String()
			return upstream.Client().Transport.RoundTrip(req)
		})}

		bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
			withCustomProvider(aibridgetest.NewAnthropicProvider(t, anthropicCfg(upstream.URL, client, apiKey), bedrockCfg(""))),
		)

		resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, fix.Request(),
			http.Header{"X-Api-Key": {"user-bedrock-api-key"}})
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		require.Equal(t, "bedrock-runtime.us-west-2.amazonaws.com", gotHost.Load())
	})

	// BYOK streaming must still decode Bedrock's binary event-stream frames.
	// The bearer path drops bedrock.WithConfig, but the SDK's event-stream
	// decoder is registered by the bedrock package's init and selected by the
	// response content-type, so decoding is preserved.
	t.Run("byok/invoke-model/eventstream", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		const userKey = "user-bedrock-api-key-eventstream"

		var gotAuth atomic.Value
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth.Store(r.Header.Get("Authorization"))
			_ = writeBedrockEventStream(w,
				`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"anthropic.claude","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":5,"output_tokens":1}}}`,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
				`{"type":"content_block_stop","index":0}`,
				`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}}`,
				`{"type":"message_stop"}`,
			)
		}))
		t.Cleanup(upstream.Close)

		bedrockCfg := &config.AWSBedrock{
			Region:          "us-west-2",
			AccessKey:       "test-access-key",
			AccessKeySecret: "test-secret-key",
			Model:           "danthropic",
			SmallFastModel:  "danthropic-mini",
			BaseURL:         upstream.URL,
		}

		bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
			withCustomProvider(aibridgetest.NewAnthropicProvider(t, anthropicCfg(upstream.URL, upstream.Client(), apiKey), bedrockCfg)),
		)

		reqBody, err := sjson.SetBytes(fixtures.Parse(t, fixtures.AntSingleBuiltinTool).Request(), "stream", true)
		require.NoError(t, err)
		resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody,
			http.Header{"X-Api-Key": {userKey}})
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		// The re-emitted client SSE proves the binary frames were decoded.
		sp := sse.NewParser()
		require.NoError(t, sp.Parse(resp.Body))
		assert.Contains(t, sp.AllEvents(), "message_start")
		assert.Contains(t, sp.AllEvents(), "message_stop")

		require.Equal(t, "Bearer "+userKey, gotAuth.Load())
	})

	t.Run("byok/mantle", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		const userKey = "user-bedrock-api-key-mantle"

		fix := fixtures.Parse(t, fixtures.AntSingleBuiltinTool)
		upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

		bedrockCfg := &config.AWSBedrock{
			Region:          "us-west-2",
			AccessKey:       "test-access-key",
			AccessKeySecret: "test-secret-key",
			BaseURL:         upstream.URL + "/anthropic",
			Protocol:        config.BedrockProtocolMantle,
		}
		wantModel := gjson.GetBytes(fix.Request(), "model").String()
		require.NotEmpty(t, wantModel)

		bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
			withCustomProvider(aibridgetest.NewAnthropicProvider(t, anthropicCfg(upstream.URL, upstream.Client(), apiKey), bedrockCfg)),
		)

		// A client without a user agent must still be attributed.
		resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, fix.Request(),
			http.Header{"X-Api-Key": {userKey}, "User-Agent": {""}})
		require.NoError(t, err)
		defer resp.Body.Close()

		received := upstream.ReceivedRequests()
		require.Len(t, received, 1)

		// Native passthrough, bearer auth, no SigV4.
		require.Equal(t, "/anthropic/v1/messages", received[0].Path)
		require.Equal(t, "Bearer "+userKey, received[0].Header.Get("Authorization"))
		require.NotContains(t, received[0].Header.Get("Authorization"), "AWS4-HMAC-SHA256")
		require.Empty(t, received[0].Header.Get("X-Amz-Date"))
		require.Empty(t, received[0].Header.Get("X-Api-Key"))
		require.Equal(t, wantModel, gjson.GetBytes(received[0].Body, "model").String(), "model should be forwarded unchanged")
		require.Equal(t, "coder-ai-gateway/"+buildinfo.Version()+" "+awssig.PRMUserAgent, received[0].Header.Get("User-Agent"))

		bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
	})

	// A user Bedrock API key must also authenticate the mantle OpenAI routes,
	// whichever auth header the client used to supply it.
	t.Run("byok/mantle/openai routes", func(t *testing.T) {
		t.Parallel()

		const userKey = "user-bedrock-api-key-openai"

		cases := []struct {
			name         string
			fixture      []byte
			model        string
			requestPath  string
			upstreamPath string
			clientAuth   http.Header
		}{
			{
				name:         "responses bearer",
				fixture:      fixtures.OaiResponsesBlockingSimple,
				model:        "openai.gpt-5.6-luna",
				requestPath:  "/bedrock/v1/responses",
				upstreamPath: "/openai/v1/responses",
				clientAuth:   http.Header{"Authorization": {"Bearer " + userKey}},
			},
			{
				name:         "responses x-api-key",
				fixture:      fixtures.OaiResponsesBlockingSimple,
				model:        "openai.gpt-5.6-luna",
				requestPath:  "/bedrock/v1/responses",
				upstreamPath: "/openai/v1/responses",
				clientAuth:   http.Header{"X-Api-Key": {userKey}},
			},
			{
				name:         "chat completions bearer",
				fixture:      fixtures.OaiChatSimple,
				model:        "mistral.ministral-3-3b-instruct",
				requestPath:  "/bedrock/v1/chat/completions",
				upstreamPath: "/v1/chat/completions",
				clientAuth:   http.Header{"Authorization": {"Bearer " + userKey}},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
				bedrockCfg := config.AWSBedrock{
					Region:          "us-west-2",
					AccessKey:       "test-access-key",
					AccessKeySecret: "test-secret-key",
					BaseURL:         upstream.URL,
					Protocol:        config.BedrockProtocolMantle,
				}
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
					withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{
						Name:       config.ProviderBedrock,
						BaseURL:    upstream.URL,
						HTTPClient: upstream.Client(),
					}, bedrockCfg)),
				)

				reqBody, err := sjson.SetBytes(fix.Request(), "model", tc.model)
				require.NoError(t, err)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.requestPath, reqBody, tc.clientAuth)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				_, err = io.Copy(io.Discard, resp.Body)
				require.NoError(t, err)

				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)
				require.Equal(t, tc.upstreamPath, received[0].Path)
				require.Equal(t, tc.model, gjson.GetBytes(received[0].Body, "model").String())

				// Bearer auth with the user's key, no SigV4.
				require.Equal(t, "Bearer "+userKey, received[0].Header.Get("Authorization"))
				require.Empty(t, received[0].Header.Get("X-Amz-Date"))
				require.Empty(t, received[0].Header.Get("X-Api-Key"))
				require.Contains(t, received[0].Header.Get("User-Agent"), awssig.PRMUserAgent)

				interceptions := bridgeServer.Recorder.RecordedInterceptions()
				require.Len(t, interceptions, 1)
				require.Equal(t, tc.model, interceptions[0].Model)
				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
			})
		}
	})

	t.Run("mantle passthrough", func(t *testing.T) {
		t.Parallel()

		const (
			userKey = "user-bedrock-api-key-passthrough"
			catalog = `{"object":"list","data":[{"id":"openai.gpt-5.6-luna"},{"id":"anthropic.claude-sonnet-5"}]}`
		)
		for _, tc := range []struct {
			name       string
			basePath   string
			route      string
			wantURI    string
			body       string
			response   string
			clientAuth http.Header
			wantBearer bool
		}{
			{
				name: "list models", basePath: "/anthropic",
				route: "/v1/models", wantURI: "/v1/models", response: catalog,
			},
			{
				name:     "get_model_through_proxy",
				basePath: "/tenant%2Fone/openai/v1/",
				route:    "/v1/models/org%2Fmodel",
				wantURI:  "/tenant%2Fone/v1/models/org%2Fmodel",
				response: `{"id":"org/model"}`,
			},
			{
				name: "vendor-named prefix", basePath: "/openai/anthropic",
				route: "/v1/models?limit=2", wantURI: "/openai/v1/models?limit=2", response: catalog,
			},
			{
				name: "x-api-key takes precedence", basePath: "/anthropic",
				route: "/v1/models", wantURI: "/v1/models", response: catalog,
				clientAuth: http.Header{"X-Api-Key": {userKey}, "Authorization": {"Bearer other"}}, wantBearer: true,
			},
			{
				name: "bearer", basePath: "/anthropic",
				route: "/v1/models", wantURI: "/v1/models", response: catalog,
				clientAuth: http.Header{"Authorization": {"Bearer " + userKey}}, wantBearer: true,
			},
			{
				name:  "non-bearer authorization",
				route: "/v1/models", wantURI: "/v1/models", response: catalog,
				clientAuth: http.Header{"Authorization": {"Basic dXNlcjpwYXNz"}},
			},
			{
				name:     "count_tokens_escaped_route",
				basePath: "/anthropic",
				route:    "/v1/messages/count%5Ftokens",
				wantURI:  "/anthropic/v1/messages/count_tokens",
				body:     `{"model":"anthropic.claude-sonnet-5","messages":[{"role":"user","content":"hi"}]}`,
				response: `{"input_tokens":1}`,
			},
			{
				name:     "count_tokens_custom_base",
				basePath: "/mantle-prod///",
				route:    "/v1/messages/count_tokens",
				wantURI:  "/mantle-prod/v1/messages/count_tokens",
				body:     `{"model":"anthropic.claude-sonnet-5","messages":[{"role":"user","content":"hi"}]}`,
				response: `{"input_tokens":1}`,
			},
			{
				// Token counting uses the base URL as configured, including a
				// host root.
				name:  "count tokens from root",
				route: "/v1/messages/count_tokens", wantURI: "/v1/messages/count_tokens",
				body:     `{"model":"anthropic.claude-sonnet-5","messages":[{"role":"user","content":"hi"}]}`,
				response: `{"input_tokens":1}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				method := http.MethodGet
				if tc.body != "" {
					method = http.MethodPost
				}
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != method || r.RequestURI != tc.wantURI {
						http.Error(w, "no Mantle route for "+r.Method+" "+r.RequestURI, http.StatusNotFound)
						return
					}
					body, err := io.ReadAll(r.Body)
					assert.NoError(t, err)
					assert.Equal(t, tc.body, string(body))
					assert.Contains(t, r.UserAgent(), awssig.PRMUserAgent)
					assert.Empty(t, r.Header.Get("X-Api-Key"))
					// An egress proxy can change forwarding headers after signing.
					r.Header.Add("X-Forwarded-For", "10.255.0.1")
					if tc.wantBearer {
						assert.Equal(t, "Bearer "+userKey, r.Header.Get("Authorization"))
						assert.Empty(t, r.Header.Get("X-Amz-Date"))
					} else if !validBedrockSignature(r, body, "bedrock-mantle") {
						http.Error(w, "invalid Mantle signature", http.StatusForbidden)
						return
					}
					_, _ = io.WriteString(w, tc.response)
				}))
				t.Cleanup(upstream.Close)

				cfg := bedrockCfg(upstream.URL + tc.basePath)
				cfg.Protocol = config.BedrockProtocolMantle
				bridge := newBridgeTestServer(ctx, t, upstream.URL,
					withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{}, *cfg)))
				resp, err := bridge.makeRequest(t, method, "/bedrock"+tc.route, []byte(tc.body), tc.clientAuth)
				require.NoError(t, err)
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, resp.StatusCode, "%s", body)
				require.JSONEq(t, tc.response, string(body))
			})
		}
	})

	// Mantle-specific routes are unavailable with InvokeModel.
	for _, proxy := range []bool{false, true} {
		t.Run(fmt.Sprintf("invoke_model_routes/proxy=%t", proxy), func(t *testing.T) {
			t.Parallel()

			upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected InvokeModel request: %s %s", r.Method, r.URL.Path)
			}))
			t.Cleanup(upstream.Close)
			cfg := bedrockCfg(upstream.URL)
			bridge := newBridgeTestServer(t.Context(), t, upstream.URL, withProxyMode(proxy),
				withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{}, *cfg)),
				withCustomProvider(aibridgetest.NewAnthropicProvider(t, config.Anthropic{BaseURL: upstream.URL}, cfg)))

			for _, tc := range []struct {
				method string
				path   string
			}{
				{http.MethodPost, "/bedrock/v1/chat/completions"},
				{http.MethodPost, "/bedrock/v1/responses"},
				{http.MethodGet, "/bedrock/v1/models"},
				{http.MethodHead, "/bedrock/v1/models/some-model"},
				{http.MethodPost, "/bedrock/v1/messages/count_tokens"},
			} {
				resp, err := bridge.makeRequest(t, tc.method, tc.path, nil, http.Header{"X-Api-Key": {"user-bedrock-key"}})
				require.NoError(t, err)
				_ = resp.Body.Close()
				assert.Equal(t, http.StatusNotFound, resp.StatusCode, "%s %s", tc.method, tc.path)
			}

			if !proxy {
				return
			}
			// InvokeModel Messages are only available in interception mode.
			fix := fixtures.Parse(t, fixtures.AntSimple)
			for _, path := range []string{"/bedrock/v1/messages", pathAnthropicMessages} {
				for _, auth := range []http.Header{nil, {"X-Api-Key": {"user-bedrock-key"}}} {
					resp, err := bridge.makeRequest(t, http.MethodPost, path, fix.Request(), auth)
					require.NoError(t, err)
					_ = resp.Body.Close()
					assert.Equal(t, http.StatusNotFound, resp.StatusCode, "%s byok=%t", path, auth != nil)
				}
			}
			bridge.awaitRecordings(t)
			require.Empty(t, bridge.Recorder.RecordedInterceptions())
		})
	}

	// Mantle serves the Messages API directly, so an Anthropic provider
	// configured with it keeps forwarding user keys in proxy mode. The proxy
	// cannot sign with the provider's AWS credentials.
	t.Run("anthropic_mantle_messages/proxy=true", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		const userKey = "user-bedrock-key"
		fix := fixtures.Parse(t, fixtures.AntSimple)
		upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
		cfg := bedrockCfg(upstream.URL)
		cfg.Protocol = config.BedrockProtocolMantle
		bridge := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(true),
			withCustomProvider(aibridgetest.NewAnthropicProvider(t, config.Anthropic{BaseURL: upstream.URL}, cfg)))

		resp, err := bridge.makeRequest(t, http.MethodPost, pathAnthropicMessages, fix.Request())
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusNotImplemented, resp.StatusCode)
		require.Empty(t, upstream.ReceivedRequests(), "unsigned request must not reach the upstream")

		resp, err = bridge.makeRequest(t, http.MethodPost, pathAnthropicMessages, fix.Request(), http.Header{"X-Api-Key": {userKey}})
		require.NoError(t, err)
		defer resp.Body.Close()
		_, err = io.Copy(io.Discard, resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)

		received := upstream.ReceivedRequests()
		require.Len(t, received, 1)
		assert.Equal(t, "/v1/messages", received[0].Path)
		assert.Equal(t, userKey, received[0].Header.Get("X-Api-Key"))
	})

	// A client's own SigV4 signature cannot be forwarded. The proxy must not
	// replace it with the provider's AWS identity.
	t.Run("mantle_client_signature_rejected/proxy=true", func(t *testing.T) {
		t.Parallel()

		upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected Mantle request: %s %s", r.Method, r.URL.Path)
		}))
		t.Cleanup(upstream.Close)
		cfg := bedrockCfg(upstream.URL + "/anthropic")
		cfg.Protocol = config.BedrockProtocolMantle
		bridge := newBridgeTestServer(t.Context(), t, upstream.URL, withProxyMode(true),
			withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{}, *cfg)))

		resp, err := bridge.makeRequest(t, http.MethodPost, "/bedrock/v1/messages", fixtures.Parse(t, fixtures.AntSimple).Request(), http.Header{
			"Authorization": {"AWS4-HMAC-SHA256 Credential=USERKEY/20260101/us-west-2/bedrock-mantle/aws4_request, SignedHeaders=host, Signature=abc"},
		})
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusNotImplemented, resp.StatusCode)
		require.Empty(t, bridge.Recorder.RecordedInterceptions())
	})

	// Mantle requests can carry the provider's AWS credentials, so only the
	// method each documented operation needs may reach the upstream.
	t.Run("mantle_methods", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name   string
			method string
			route  string
			header http.Header
			body   string
			served bool
			// status is the expected rejection. Defaults to 404.
			status int
		}{
			// Shows the rejections below are due to the method or route.
			{name: "list_models", method: http.MethodGet, route: "/v1/models", served: true},
			// A GET route also serves HEAD.
			{name: "head_model", method: http.MethodHead, route: "/v1/models/some-model", served: true},
			{name: "delete_model", method: http.MethodDelete, route: "/v1/models/some-model"},
			{name: "create_model", method: http.MethodPost, route: "/v1/models", body: `{}`},
			{name: "get_count_tokens", method: http.MethodGet, route: "/v1/messages/count_tokens"},
			{name: "delete_messages", method: http.MethodDelete, route: "/v1/messages", body: `{}`},
			{name: "messages_subpath", method: http.MethodPost, route: "/v1/messages/batches", body: `{}`},
			{name: "get_chat_completions", method: http.MethodGet, route: "/v1/chat/completions"},
			{name: "delete_responses", method: http.MethodDelete, route: "/v1/responses"},
			// A WebSocket handshake is a GET. Clients fall back to HTTP on 501.
			{
				name: "websocket_responses", method: http.MethodGet, route: "/v1/responses",
				header: http.Header{"Connection": {"Upgrade"}, "Upgrade": {"websocket"}},
				status: http.StatusNotImplemented,
			},
			{name: "cancel_response", method: http.MethodPost, route: "/v1/responses/resp_123/cancel", body: `{}`},
			{name: "event_logging", method: http.MethodPost, route: "/api/event_logging/batch", body: `{}`},
		} {
			for _, proxy := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/proxy=%t", tc.name, proxy), func(t *testing.T) {
					t.Parallel()

					ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
					t.Cleanup(cancel)

					var upstreamCalls atomic.Int32
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						upstreamCalls.Add(1)
						_, _ = io.WriteString(w, `{}`)
					}))
					t.Cleanup(upstream.Close)

					cfg := bedrockCfg(upstream.URL + "/anthropic")
					cfg.Protocol = config.BedrockProtocolMantle
					bridge := newBridgeTestServer(ctx, t, upstream.URL,
						withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{}, *cfg)),
						withProxyMode(proxy))
					resp, err := bridge.makeRequest(t, tc.method, "/bedrock"+tc.route, []byte(tc.body), tc.header)
					require.NoError(t, err)
					defer resp.Body.Close()

					if tc.served {
						require.Equal(t, http.StatusOK, resp.StatusCode)
						require.EqualValues(t, 1, upstreamCalls.Load())
						return
					}
					require.Equal(t, cmp.Or(tc.status, http.StatusNotFound), resp.StatusCode)
					require.Zero(t, upstreamCalls.Load(), "request must not reach the upstream")
				})
			}
		}
	})

	// Tests that Bedrock-incompatible fields are stripped and adaptive thinking
	// is handled correctly per model. Different Bedrock model names trigger
	// different behavior for beta flag filtering and field stripping.
	t.Run("unsupported fields removed", func(t *testing.T) {
		t.Parallel()

		// All fields in the fixture request that Bedrock may strip. Fields
		// listed in a test case's expectKeptFields survive; all others must
		// be absent from the forwarded body.
		strippableFields := []string{
			"metadata", "service_tier", "container", "inference_geo", // always stripped
			"output_config", "context_management", // stripped unless their beta flag survives
		}

		cases := []struct {
			name                string
			model               string
			smallFastModel      string
			expectThinkingType  string
			expectEffort        string
			expectBudgetTokens  int64    // 0 means budget_tokens should not be present
			sendThinkingEnabled bool     // send enabled thinking with budget_tokens instead of the fixture's adaptive thinking
			expectKeptFields    []string // fields from strippableFields expected to survive
			expectedBetaFlags   []string // values expected in the anthropic_beta array in the forwarded body
		}{
			// "beddel" matches no model prefix, so adaptive thinking is converted
			// to enabled with budget, and all model-gated beta flags are stripped.
			{
				name:               "beddel",
				model:              "beddel",
				smallFastModel:     "modrock",
				expectEffort:       "",
				expectThinkingType: "enabled",
				expectBudgetTokens: 16000, // 32000 * 0.5 (medium effort)
				expectedBetaFlags:  []string{"interleaved-thinking-2025-05-14"},
			},
			// Opus 4.5 supports the effort beta, so output_config is kept.
			{
				name:               "opus-4.5",
				model:              "anthropic.claude-opus-4-5-20250514-v1:0",
				smallFastModel:     "anthropic.claude-haiku-4-5-20241022-v1:0",
				expectEffort:       "medium",
				expectThinkingType: "enabled",
				expectBudgetTokens: 16000,
				expectKeptFields:   []string{"output_config"},
				expectedBetaFlags:  []string{"interleaved-thinking-2025-05-14", "effort-2025-11-24"},
			},
			// Sonnet 4.5 supports context-management beta, so context_management is kept.
			{
				name:               "sonnet-4.5",
				model:              "anthropic.claude-sonnet-4-5-20241022-v2:0",
				smallFastModel:     "anthropic.claude-haiku-4-5-20241022-v1:0",
				expectEffort:       "",
				expectThinkingType: "enabled",
				expectBudgetTokens: 16000,
				expectKeptFields:   []string{"context_management"},
				expectedBetaFlags:  []string{"interleaved-thinking-2025-05-14", "context-management-2025-06-27"},
			},
			// Opus 4.6 supports adaptive thinking natively, so it is kept as-is.
			// Neither effort nor context-management betas apply to this model.
			{
				name:               "opus-4.6",
				model:              "anthropic.claude-opus-4-6-20260619-v1:0",
				expectEffort:       "",
				smallFastModel:     "anthropic.claude-haiku-4-5-20241022-v1:0",
				expectThinkingType: "adaptive",
				expectedBetaFlags:  []string{"interleaved-thinking-2025-05-14"},
			},
			// Sonnet 5 requires adaptive thinking, so legacy enabled thinking is
			// converted and output_config.effort is preserved.
			{
				name:                "sonnet-5",
				model:               "us.anthropic.claude-sonnet-5",
				smallFastModel:      "anthropic.claude-haiku-4-5-20241022-v1:0",
				expectEffort:        "medium",
				expectThinkingType:  "adaptive",
				sendThinkingEnabled: true,
				expectKeptFields:    []string{"output_config"},
				expectedBetaFlags:   []string{"interleaved-thinking-2025-05-14"},
			},
		}

		for _, tc := range cases {
			for _, streaming := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/streaming=%v", tc.name, streaming), func(t *testing.T) {
					t.Parallel()

					ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
					t.Cleanup(cancel)

					fix := fixtures.Parse(t, fixtures.AntSimpleBedrock)
					upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

					bCfg := &config.AWSBedrock{
						Region:          "us-west-2",
						AccessKey:       "test-access-key",
						AccessKeySecret: "test-secret-key",
						Model:           tc.model,
						SmallFastModel:  tc.smallFastModel,
						BaseURL:         upstream.URL,
					}

					bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
						withCustomProvider(aibridgetest.NewAnthropicProvider(t, anthropicCfg(upstream.URL, upstream.Client(), apiKey), bCfg)),
					)

					reqBody, err := sjson.SetBytes(fix.Request(), "stream", streaming)
					require.NoError(t, err)
					if tc.sendThinkingEnabled {
						reqBody, err = sjson.SetBytes(reqBody, "thinking", map[string]any{
							"type":          "enabled",
							"budget_tokens": 16000,
						})
						require.NoError(t, err)
					}

					// Send with Anthropic-Beta header containing flags that should be filtered.
					resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody, http.Header{
						"Anthropic-Beta": {"interleaved-thinking-2025-05-14,effort-2025-11-24,context-management-2025-06-27,prompt-caching-scope-2026-01-05"},
					})
					require.NoError(t, err)
					defer resp.Body.Close()
					require.Equal(t, http.StatusOK, resp.StatusCode)
					_, err = io.ReadAll(resp.Body)
					require.NoError(t, err)

					received := upstream.ReceivedRequests()
					require.Len(t, received, 1)
					body := received[0].Body

					// Verify strippable fields: kept only if listed in expectKeptFields.
					for _, field := range strippableFields {
						assert.Equal(t, slices.Contains(tc.expectKeptFields, field), gjson.GetBytes(body, field).Exists(), "field %s", field)
					}

					// Verify thinking behavior.
					assert.Equal(t, tc.expectThinkingType, gjson.GetBytes(body, "thinking.type").String(), "thinking type mismatch")
					if tc.expectBudgetTokens > 0 {
						assert.Equal(t, tc.expectBudgetTokens, gjson.GetBytes(body, "thinking.budget_tokens").Int(), "budget_tokens mismatch")
					} else {
						assert.False(t, gjson.GetBytes(body, "thinking.budget_tokens").Exists(), "budget_tokens should not be present")
					}
					assert.Equal(t, tc.expectEffort, gjson.GetBytes(body, "output_config.effort").String(), "effort mismatch")

					// The Bedrock SDK middleware moves Anthropic-Beta from the header
					// into the body as "anthropic_beta".
					betaArr := gjson.GetBytes(body, "anthropic_beta").Array()
					var gotFlags []string
					for _, v := range betaArr {
						gotFlags = append(gotFlags, v.String())
					}
					assert.Equal(t, tc.expectedBetaFlags, gotFlags, "beta flags mismatch")

					bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
				})
			}
		}
	})

	// SigV4 signs all headers on the outbound Bedrock request. If any header
	// is modified in transit (e.g. an egress proxy appending to X-Forwarded-For),
	// the signature becomes invalid and AWS rejects the request with:
	//   403: "The request signature we calculated does not match the signature
	//   you provided."
	t.Run("SigV4 signed headers", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		fix := fixtures.Parse(t, fixtures.AntSingleBuiltinTool)

		proxyHeaders := http.Header{
			"X-Forwarded-For":   {"203.0.113.50, 10.0.0.1"},
			"X-Forwarded-Host":  {"app.example.com"},
			"X-Forwarded-Proto": {"https"},
		}

		var signatureValid atomic.Bool
		fixResp := testutil.NewFixtureResponse(fix)
		fixResp.OnRequest = func(r *http.Request, body []byte) {
			signatureValid.Store(validBedrockSignature(r, body, "bedrock"))
		}
		mockBedrock := testutil.NewMockUpstream(ctx, t, fixResp)
		mockBedrock.AllowOverflow = true

		// Simulated egress proxy: modifies X-Forwarded-For and
		// forwards to mockBedrock, preserving the original Host.
		mockEgressProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
				r.Header.Set("X-Forwarded-For", xff+", 10.255.0.1")
			}

			proxyReq, err := http.NewRequestWithContext(r.Context(), r.Method, mockBedrock.URL+r.URL.Path, r.Body)
			require.NoError(t, err)
			proxyReq.Header = r.Header.Clone()
			proxyReq.Host = r.Host // preserve signed Host

			resp, err := mockBedrock.Client().Do(proxyReq)
			require.NoError(t, err)
			defer resp.Body.Close()

			for k, vs := range resp.Header {
				for _, v := range vs {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
		}))
		t.Cleanup(mockEgressProxy.Close)

		bCfg := bedrockCfg(mockEgressProxy.URL)

		bridgeServer := newBridgeTestServer(ctx, t, mockEgressProxy.URL,
			withCustomProvider(aibridgetest.NewAnthropicProvider(t, anthropicCfg(mockEgressProxy.URL, mockEgressProxy.Client(), apiKey), bCfg)),
		)

		// Sends a bridge request through a mock egress proxy that
		// mutates X-Forwarded-For, then verifies the SigV4 signature
		// still matches at the mock Bedrock endpoint.
		t.Run("bridge SigV4 signature valid", func(t *testing.T) {
			reqBody, err := sjson.SetBytes(fix.Request(), "stream", false)
			require.NoError(t, err)
			resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody, proxyHeaders)
			require.NoError(t, err)
			defer resp.Body.Close()
			_, _ = io.ReadAll(resp.Body)

			assert.True(t, signatureValid.Load(),
				"SigV4 signature mismatch: a header modified in transit "+
					"was included in the signed-headers set")
		})

		// Unlike Mantle, InvokeModel leaves passthrough requests unsigned,
		// so ReverseProxy's own X-Forwarded-* headers arrive upstream.
		t.Run("passthrough proxy sets own forwarded headers", func(t *testing.T) {
			resp, err := bridgeServer.makeRequest(t, http.MethodGet, "/anthropic/v1/models", nil, proxyHeaders)
			require.NoError(t, err)
			defer resp.Body.Close()
			_, _ = io.ReadAll(resp.Body)

			received := mockBedrock.ReceivedRequests()
			require.NotEmpty(t, received)
			last := received[len(received)-1]

			assert.NotEmpty(t, last.Header.Get("X-Forwarded-For"),
				"passthrough should set X-Forwarded-For via SetXForwarded")
			assert.NotEmpty(t, last.Header.Get("X-Forwarded-Host"),
				"passthrough should set X-Forwarded-Host via SetXForwarded")
			assert.NotEmpty(t, last.Header.Get("X-Forwarded-Proto"),
				"passthrough should set X-Forwarded-Proto via SetXForwarded")
		})
	})
}

func TestOpenAIChatCompletions(t *testing.T) {
	t.Parallel()

	t.Run("single builtin tool", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name                                      string
			streaming                                 bool
			proxy                                     bool
			expectedInputTokens, expectedOutputTokens int
			expectedToolCallID                        string
			expectedToolArgs                          string
		}{
			{
				name:                 "streaming",
				streaming:            true,
				expectedInputTokens:  60,
				expectedOutputTokens: 15,
				expectedToolCallID:   "call_HjeqP7YeRkoNj0de9e3U4X4B",
				expectedToolArgs:     `{"path":"README.md"}`,
			},
			{
				name:                 "non-streaming",
				streaming:            false,
				expectedInputTokens:  60,
				expectedOutputTokens: 15,
				expectedToolCallID:   "call_KjzAbhiZC6nk81tQzL7pwlpc",
				expectedToolArgs:     `{"path":"README.md"}`,
			},
			{
				name:                 "streaming/proxy",
				streaming:            true,
				proxy:                true,
				expectedInputTokens:  60,
				expectedOutputTokens: 15,
				expectedToolCallID:   "call_HjeqP7YeRkoNj0de9e3U4X4B",
				expectedToolArgs:     `{"path":"README.md"}`,
			},
			{
				name:                 "non-streaming/proxy",
				proxy:                true,
				expectedInputTokens:  60,
				expectedOutputTokens: 15,
				expectedToolCallID:   "call_KjzAbhiZC6nk81tQzL7pwlpc",
				expectedToolArgs:     `{"path":"README.md"}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, fixtures.OaiChatSingleBuiltinTool)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(tc.proxy))

				// Make API call to aibridge for OpenAI /v1/chat/completions
				reqBody, err := sjson.SetBytes(fix.Request(), "stream", tc.streaming)
				require.NoError(t, err)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIChatCompletions, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)

				// Response-specific checks.
				if tc.streaming {
					sp := sse.NewParser()
					require.NoError(t, sp.Parse(resp.Body))

					// OpenAI sends all events under the same type.
					messageEvents := sp.MessageEvents()
					assert.NotEmpty(t, messageEvents)

					// OpenAI streaming ends with [DONE]
					lastEvent := messageEvents[len(messageEvents)-1]
					assert.Equal(t, "[DONE]", lastEvent.Data)
				} else {
					_, err = io.ReadAll(resp.Body)
					require.NoError(t, err)
				}
				bridgeServer.awaitRecordings(t)

				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)
				assert.Equal(t, tc.streaming, gjson.GetBytes(received[0].Body, "stream_options.include_usage").Bool())

				tokenUsages := bridgeServer.Recorder.RecordedTokenUsages()
				require.Len(t, tokenUsages, 1)
				assert.EqualValues(t, tc.expectedInputTokens, bridgeServer.Recorder.TotalInputTokens(), "input tokens miscalculated")
				assert.EqualValues(t, tc.expectedOutputTokens, bridgeServer.Recorder.TotalOutputTokens(), "output tokens miscalculated")

				toolUsages := bridgeServer.Recorder.RecordedToolUsages()
				require.Len(t, toolUsages, 1)
				assert.Equal(t, "read_file", toolUsages[0].Tool)
				assert.Equal(t, tc.expectedToolCallID, toolUsages[0].ToolCallID)
				input, err := json.Marshal(toolUsages[0].Args)
				require.NoError(t, err)
				assert.JSONEq(t, tc.expectedToolArgs, string(input))

				promptUsages := bridgeServer.Recorder.RecordedPromptUsages()
				require.Len(t, promptUsages, 1)
				assert.Equal(t, "how large is the README.md file in my current path", promptUsages[0].Prompt)

				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
				if tc.proxy {
					requireInterceptionSucceeded(t, bridgeServer)
				}
			})
		}
	})

	t.Run("streaming parallel tool calls without index", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		fix := fixtures.Parse(t, fixtures.OaiChatStreamingParallelToolCallsNoIndex)
		upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

		bridgeServer := newBridgeTestServer(ctx, t, upstream.URL)

		resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIChatCompletions, fix.Request())
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		upstreamSSE := sse.NewParser()
		require.NoError(t, upstreamSSE.Parse(bytes.NewReader(fix.Streaming())))
		relayedSSE := sse.NewParser()
		require.NoError(t, relayedSSE.Parse(resp.Body))
		bridgeServer.awaitRecordings(t)

		// aibridge rewrites only id and usage; every other field, including the
		// absent tool_calls[].index, reaches the client unchanged.
		withoutRewrittenFields := func(data string) string {
			data, err := sjson.Delete(data, "id")
			require.NoError(t, err)
			data, err = sjson.Delete(data, "usage")
			require.NoError(t, err)
			return data
		}
		upstreamEvents := upstreamSSE.MessageEvents()
		relayedEvents := relayedSSE.MessageEvents()
		require.Len(t, relayedEvents, len(upstreamEvents))
		for i := range upstreamEvents {
			assert.Equal(t, withoutRewrittenFields(upstreamEvents[i].Data), withoutRewrittenFields(relayedEvents[i].Data))
		}

		toolUsages := bridgeServer.Recorder.RecordedToolUsages()
		require.Len(t, toolUsages, 3)
		slices.SortFunc(toolUsages, func(a, b *recorder.ToolUsageRecord) int {
			return strings.Compare(a.ToolCallID, b.ToolCallID)
		})
		for i, city := range []string{"Paris", "Tokyo", "Lima"} {
			assert.Equal(t, fmt.Sprintf("call_%d", i+1), toolUsages[i].ToolCallID)
			assert.Equal(t, "get_weather", toolUsages[i].Tool)
			assert.Equal(t, map[string]any{"city": city}, toolUsages[i].Args)
			assert.Equal(t, "gemini-parallel-1", toolUsages[i].MsgID)
			assert.False(t, toolUsages[i].Injected)
		}

		bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
	})

	t.Run("streaming index-less batch with injected first call", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		// The first call names an injected tool. acc receives the unmodified
		// index-less chunks and merges the batch into index 0, so no injected
		// tool name matches; the batch is withheld, nothing is invoked, and no
		// client calls are recorded.
		fix := fixtures.Parse(t, fixtures.OaiChatStreamingParallelToolCallsNoIndex)
		clientCall := []byte(`"name":"get_weather"},"id":"call_1"`)
		injectedCall := []byte(`"name":"bmcp_coder_` + mockToolName + `"},"id":"call_1"`)
		require.Equal(t, 1, bytes.Count(fix.Streaming(), clientCall))
		streaming := bytes.Replace(fix.Streaming(), clientCall, injectedCall, 1)

		upstream := testutil.NewMockUpstream(ctx, t, testutil.UpstreamResponse{Streaming: streaming})
		mockMCP := setupMCPForTest(t, defaultTracer)
		bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withMCP(mockMCP))

		resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIChatCompletions, fix.Request())
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		sp := sse.NewParser()
		require.NoError(t, sp.Parse(resp.Body))
		bridgeServer.awaitRecordings(t)

		var relayed []string
		for _, event := range sp.MessageEvents() {
			relayed = append(relayed, event.Data)
		}
		assert.Equal(t, []string{"[DONE]"}, relayed)
		assert.Empty(t, mockMCP.getCallsByTool(mockToolName))
		assert.Len(t, upstream.ReceivedRequests(), 1)
		assert.Empty(t, bridgeServer.Recorder.RecordedToolUsages())

		bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
	})

	t.Run("streaming indexed batch with injected first call", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
		t.Cleanup(cancel)

		// Indexed batch whose first call is injected and second is a client
		// call: the injected call runs and is recorded, while the client call
		// is withheld from the client and not recorded.
		injectedName := "bmcp_coder_" + mockToolName
		toolCallTurn := strings.Join([]string{
			`data: {"id":"chatcmpl-mixed","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"` + injectedName + `","arguments":"{}"}}]}}]}`,
			`data: {"id":"chatcmpl-mixed","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]}}]}`,
			`data: {"id":"chatcmpl-mixed","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		answerTurn := strings.Join([]string{
			`data: {"id":"chatcmpl-answer","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"role":"assistant","content":"done"}}]}`,
			`data: {"id":"chatcmpl-answer","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"

		fix := fixtures.Parse(t, fixtures.OaiChatStreamingParallelToolCallsNoIndex)
		upstream := testutil.NewMockUpstream(ctx, t,
			testutil.UpstreamResponse{Streaming: []byte(toolCallTurn)},
			testutil.UpstreamResponse{Streaming: []byte(answerTurn)},
		)
		mockMCP := setupMCPForTest(t, defaultTracer)
		bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withMCP(mockMCP))

		resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIChatCompletions, fix.Request())
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		bridgeServer.awaitRecordings(t)

		assert.NotContains(t, string(body), "call_2")
		assert.Contains(t, string(body), `"content":"done"`)
		assert.Len(t, mockMCP.getCallsByTool(mockToolName), 1)

		toolUsages := bridgeServer.Recorder.RecordedToolUsages()
		require.Len(t, toolUsages, 1)
		assert.Equal(t, "call_1", toolUsages[0].ToolCallID)
		assert.Equal(t, mockToolName, toolUsages[0].Tool)
		assert.True(t, toolUsages[0].Injected)

		bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
	})

	t.Run("streaming cumulative usage with injected tool", func(t *testing.T) {
		t.Parallel()

		bridgeServer, mockMCP, resp := setupInjectedToolTest(
			t,
			fixtures.OaiChatStreamingCumulativeUsageInjectedTool,
			true,
			defaultTracer,
			pathOpenAIChatCompletions,
			nil,
		)
		defer resp.Body.Close()

		sp := sse.NewParser()
		require.NoError(t, sp.Parse(resp.Body))

		var finalUsage gjson.Result
		events := sp.MessageEvents()
		for i := len(events) - 1; i >= 0; i-- {
			if usage := gjson.Get(events[i].Data, "usage"); usage.Exists() {
				finalUsage = usage
				break
			}
		}

		require.True(t, finalUsage.Exists())
		require.EqualValues(t, 12000, finalUsage.Get("prompt_tokens").Int())
		require.EqualValues(t, 60, finalUsage.Get("completion_tokens").Int())
		require.EqualValues(t, 12060, finalUsage.Get("total_tokens").Int())
		require.EqualValues(t, 300, finalUsage.Get("prompt_tokens_details.cached_tokens").Int())
		require.EqualValues(t, 30, finalUsage.Get("prompt_tokens_details.cache_write_tokens").Int())
		require.EqualValues(t, 12, finalUsage.Get("prompt_tokens_details.audio_tokens").Int())
		require.EqualValues(t, 14, finalUsage.Get("completion_tokens_details.reasoning_tokens").Int())
		require.EqualValues(t, 16, finalUsage.Get("completion_tokens_details.audio_tokens").Int())
		require.EqualValues(t, 18, finalUsage.Get("completion_tokens_details.accepted_prediction_tokens").Int())
		require.EqualValues(t, 20, finalUsage.Get("completion_tokens_details.rejected_prediction_tokens").Int())

		tokenUsages := bridgeServer.Recorder.RecordedTokenUsages()
		for i := range tokenUsages {
			tokenUsages[i].InterceptionID = ""
			tokenUsages[i].CreatedAt = time.Time{}
		}

		// Each upstream stream reports cumulative snapshots on every chunk. The
		// recorded iteration usage must use only its latest snapshot, while the
		// client response above sums those two latest snapshots across iterations.
		expectedTokenUsages := []*recorder.TokenUsageRecord{
			{
				MsgID:                 "chatcmpl-cumulative-tool",
				ProviderModel:         "gpt-4.1",
				Input:                 5890,
				Output:                30,
				CacheReadInputTokens:  100,
				CacheWriteInputTokens: 10,
				ExtraTokenTypes: map[string]int64{
					"prompt_audio":                   3,
					"completion_reasoning":           4,
					"completion_audio":               5,
					"completion_accepted_prediction": 6,
					"completion_rejected_prediction": 7,
				},
			},
			{
				MsgID:                 "chatcmpl-cumulative-final",
				ProviderModel:         "gpt-4.1",
				Input:                 5780,
				Output:                30,
				CacheReadInputTokens:  200,
				CacheWriteInputTokens: 20,
				ExtraTokenTypes: map[string]int64{
					"prompt_audio":                   9,
					"completion_reasoning":           10,
					"completion_audio":               11,
					"completion_accepted_prediction": 12,
					"completion_rejected_prediction": 13,
				},
			},
		}
		require.ElementsMatch(t, expectedTokenUsages, tokenUsages)
		require.Len(t, mockMCP.getCallsByTool(mockToolName), 1)
		bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
	})

	t.Run("streaming injected tool call edge cases", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name         string
			fixture      []byte
			expectedArgs map[string]any
		}{
			{
				name:         "tool call no preamble",
				fixture:      fixtures.OaiChatStreamingInjectedToolNoPreamble,
				expectedArgs: map[string]any{"owner": "me"},
			},
			{
				name:         "tool call with non-zero index",
				fixture:      fixtures.OaiChatStreamingInjectedToolNonzeroIndex,
				expectedArgs: nil, // No arguments in this fixture
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				// Setup mock server for multi-turn interaction.
				// First request → tool call response, second → tool response.
				fix := fixtures.Parse(t, tc.fixture)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix), testutil.NewFixtureToolResponse(fix))

				// Setup MCP proxies with the tool from the fixture
				mockMCP := setupMCPForTest(t, defaultTracer)

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
					withMCP(mockMCP),
				)

				// Add the stream param to the request.
				reqBody, err := sjson.SetBytes(fix.Request(), "stream", true)
				require.NoError(t, err)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIChatCompletions, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)

				// Verify SSE headers are sent correctly
				require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
				require.Equal(t, "no-cache", resp.Header.Get("Cache-Control"))
				require.Equal(t, "keep-alive", resp.Header.Get("Connection"))

				// Consume the full response body to ensure the interception completes
				_, err = io.ReadAll(resp.Body)
				require.NoError(t, err)

				// Verify the MCP tool was actually invoked
				invocations := mockMCP.getCallsByTool(mockToolName)
				require.Len(t, invocations, 1, "expected MCP tool to be invoked")

				// Verify tool was invoked with the expected args (if specified)
				if tc.expectedArgs != nil {
					expected, err := json.Marshal(tc.expectedArgs)
					require.NoError(t, err)
					actual, err := json.Marshal(invocations[0])
					require.NoError(t, err)
					require.EqualValues(t, expected, actual)
				}

				// Verify tool usage was recorded
				toolUsages := bridgeServer.Recorder.RecordedToolUsages()
				require.Len(t, toolUsages, 1)
				assert.Equal(t, mockToolName, toolUsages[0].Tool)

				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
			})
		}
	})
}

func TestSimple(t *testing.T) {
	t.Parallel()

	getAnthropicResponseID := func(streaming bool, resp *http.Response) (string, error) {
		if streaming {
			decoder := ssestream.NewDecoder(resp)
			stream := ssestream.NewStream[anthropic.MessageStreamEventUnion](decoder, nil)
			var message anthropic.Message
			for stream.Next() {
				event := stream.Current()
				if err := message.Accumulate(event); err != nil {
					return "", xerrors.Errorf("accumulate event: %w", err)
				}
			}
			if stream.Err() != nil {
				return "", xerrors.Errorf("stream error: %w", stream.Err())
			}
			return message.ID, nil
		}

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", xerrors.Errorf("read body: %w", err)
		}

		var message anthropic.Message
		if err := json.Unmarshal(body, &message); err != nil {
			return "", xerrors.Errorf("unmarshal response: %w", err)
		}
		return message.ID, nil
	}

	getOpenAIResponseID := func(streaming bool, resp *http.Response) (string, error) {
		if streaming {
			// Parse the response stream.
			decoder := oaissestream.NewDecoder(resp)
			stream := oaissestream.NewStream[openai.ChatCompletionChunk](decoder, nil)
			var message openai.ChatCompletionAccumulator
			for stream.Next() {
				chunk := stream.Current()
				message.AddChunk(chunk)
			}
			if stream.Err() != nil {
				return "", xerrors.Errorf("stream error: %w", stream.Err())
			}
			return message.ID, nil
		}

		// Parse & unmarshal the response.
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", xerrors.Errorf("read body: %w", err)
		}

		var message openai.ChatCompletion
		if err := json.Unmarshal(body, &message); err != nil {
			return "", xerrors.Errorf("unmarshal response: %w", err)
		}
		return message.ID, nil
	}

	testCases := []struct {
		name              string
		fixture           []byte
		basePath          string
		expectedPath      string
		getResponseIDFunc func(streaming bool, resp *http.Response) (string, error)
		path              string
		expectedMsgID     string
		userAgent         string
		expectedClient    aibclient.Type
		proxy             bool
	}{
		{
			name:              config.ProviderAnthropic,
			fixture:           fixtures.AntSimple,
			basePath:          "",
			expectedPath:      "/v1/messages",
			getResponseIDFunc: getAnthropicResponseID,
			path:              pathAnthropicMessages,
			expectedMsgID:     "msg_01Pvyf26bY17RcjmWfJsXGBn",
			userAgent:         "claude-cli/2.0.67 (external, cli)",
			expectedClient:    aibclient.ClaudeCode,
		},
		{
			name:              config.ProviderAnthropic + "_haiku_prompt_capture",
			fixture:           fixtures.AntHaikuSimple,
			basePath:          "",
			expectedPath:      "/v1/messages",
			getResponseIDFunc: getAnthropicResponseID,
			path:              pathAnthropicMessages,
			expectedMsgID:     "msg_01Pvyf26bY17RcjmWfJsXGBn",
			userAgent:         "claude-cli/2.0.67 (external, cli)",
			expectedClient:    aibclient.ClaudeCode,
		},
		{
			name:              config.ProviderOpenAI,
			fixture:           fixtures.OaiChatSimple,
			basePath:          "",
			expectedPath:      "/chat/completions",
			getResponseIDFunc: getOpenAIResponseID,
			path:              pathOpenAIChatCompletions,
			expectedMsgID:     "chatcmpl-BwoiPTGRbKkY5rncfaM0s9KtWrq5N",
			userAgent:         "codex_cli_rs/0.87.0 (Mac OS 26.2.0; arm64)",
			expectedClient:    aibclient.Codex,
		},
		{
			name:              config.ProviderOpenAI + "_opencode",
			fixture:           fixtures.OaiChatSimple,
			basePath:          "",
			expectedPath:      "/chat/completions",
			getResponseIDFunc: getOpenAIResponseID,
			path:              pathOpenAIChatCompletions,
			expectedMsgID:     "chatcmpl-BwoiPTGRbKkY5rncfaM0s9KtWrq5N",
			userAgent:         "opencode/1.16.0 ai-sdk/provider-utils/4.0.23 runtime/bun/1.3.14",
			expectedClient:    aibclient.OpenCode,
		},
		{
			name:              config.ProviderAnthropic + "_baseURL_path",
			fixture:           fixtures.AntSimple,
			basePath:          "/api",
			expectedPath:      "/api/v1/messages",
			getResponseIDFunc: getAnthropicResponseID,
			path:              pathAnthropicMessages,
			expectedMsgID:     "msg_01Pvyf26bY17RcjmWfJsXGBn",
			userAgent:         "GitHubCopilotChat/0.37.2026011603",
			expectedClient:    aibclient.CopilotVSC,
		},
		{
			name:              config.ProviderOpenAI + "_baseURL_path",
			fixture:           fixtures.OaiChatSimple,
			basePath:          "/api",
			expectedPath:      "/api/chat/completions",
			getResponseIDFunc: getOpenAIResponseID,
			path:              pathOpenAIChatCompletions,
			expectedMsgID:     "chatcmpl-BwoiPTGRbKkY5rncfaM0s9KtWrq5N",
			userAgent:         "Zed/0.219.4+stable.119.abc123 (macos; aarch64)",
			expectedClient:    aibclient.Zed,
		},
		{
			name:              config.ProviderAnthropic + "/proxy",
			proxy:             true,
			fixture:           fixtures.AntSimple,
			expectedPath:      "/v1/messages",
			getResponseIDFunc: getAnthropicResponseID,
			path:              pathAnthropicMessages,
			expectedMsgID:     "msg_01Pvyf26bY17RcjmWfJsXGBn",
			userAgent:         "claude-cli/2.0.67 (external, cli)",
			expectedClient:    aibclient.ClaudeCode,
		},
		{
			name:              config.ProviderAnthropic + "_haiku_prompt_capture/proxy",
			proxy:             true,
			fixture:           fixtures.AntHaikuSimple,
			expectedPath:      "/v1/messages",
			getResponseIDFunc: getAnthropicResponseID,
			path:              pathAnthropicMessages,
			expectedMsgID:     "msg_01Pvyf26bY17RcjmWfJsXGBn",
			userAgent:         "claude-cli/2.0.67 (external, cli)",
			expectedClient:    aibclient.ClaudeCode,
		},
		{
			name:              config.ProviderAnthropic + "_baseURL_path/proxy",
			proxy:             true,
			fixture:           fixtures.AntSimple,
			basePath:          "/api",
			expectedPath:      "/api/v1/messages",
			getResponseIDFunc: getAnthropicResponseID,
			path:              pathAnthropicMessages,
			expectedMsgID:     "msg_01Pvyf26bY17RcjmWfJsXGBn",
			userAgent:         "GitHubCopilotChat/0.37.2026011603",
			expectedClient:    aibclient.CopilotVSC,
		},
		{
			name:              config.ProviderOpenAI + "/proxy",
			proxy:             true,
			fixture:           fixtures.OaiChatSimple,
			expectedPath:      "/chat/completions",
			getResponseIDFunc: getOpenAIResponseID,
			path:              pathOpenAIChatCompletions,
			expectedMsgID:     "chatcmpl-BwoiPTGRbKkY5rncfaM0s9KtWrq5N",
			userAgent:         "codex_cli_rs/0.87.0 (Mac OS 26.2.0; arm64)",
			expectedClient:    aibclient.Codex,
		},
		{
			name:              config.ProviderOpenAI + "_baseURL_path/proxy",
			proxy:             true,
			fixture:           fixtures.OaiChatSimple,
			basePath:          "/api",
			expectedPath:      "/api/chat/completions",
			getResponseIDFunc: getOpenAIResponseID,
			path:              pathOpenAIChatCompletions,
			expectedMsgID:     "chatcmpl-BwoiPTGRbKkY5rncfaM0s9KtWrq5N",
			userAgent:         "Zed/0.219.4+stable.119.abc123 (macos; aarch64)",
			expectedClient:    aibclient.Zed,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, streaming := range []bool{true, false} {
				t.Run(fmt.Sprintf("streaming=%v", streaming), func(t *testing.T) {
					t.Parallel()

					ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
					t.Cleanup(cancel)

					fix := fixtures.Parse(t, tc.fixture)
					upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

					bridgeServer := newBridgeTestServer(ctx, t, upstream.URL+tc.basePath, withProxyMode(tc.proxy))

					// When: calling the "API server" with the fixture's request body.
					reqBody, err := sjson.SetBytes(fix.Request(), "stream", streaming)
					require.NoError(t, err)
					resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, reqBody, http.Header{"User-Agent": {tc.userAgent}})
					require.NoError(t, err)
					defer resp.Body.Close()
					require.Equal(t, http.StatusOK, resp.StatusCode)

					// Then: I expect the upstream request to have the correct path.
					received := upstream.ReceivedRequests()
					require.Len(t, received, 1)
					require.Equal(t, tc.expectedPath, received[0].Path)

					// Then: I expect a non-empty response.
					bodyBytes, err := io.ReadAll(resp.Body)
					require.NoError(t, err)
					assert.NotEmpty(t, bodyBytes, "should have received response body")
					bridgeServer.awaitRecordings(t)

					// Reset the body after being read.
					resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))

					// Then: I expect the prompt to have been tracked.
					promptUsages := bridgeServer.Recorder.RecordedPromptUsages()
					require.NotEmpty(t, promptUsages, "no prompts tracked")
					assert.Contains(t, promptUsages[0].Prompt, "how many angels can dance on the head of a pin")

					id, err := tc.getResponseIDFunc(streaming, resp)
					require.NoError(t, err, "failed to retrieve response ID")
					if tc.proxy {
						// Proxy mode forwards the upstream response unchanged.
						require.Equal(t, tc.expectedMsgID, id)
					} else {
						// Validate that responses have their IDs overridden with a interception ID rather than the original ID from the upstream provider.
						// The reason for this is that Bridge may make multiple upstream requests (i.e. to invoke injected tools), and clients will not be expecting
						// multiple messages in response to a single request.
						require.Nilf(t, uuid.Validate(id), "%s is not a valid UUID", id)
					}

					tokenUsages := bridgeServer.Recorder.RecordedTokenUsages()
					require.GreaterOrEqual(t, len(tokenUsages), 1)
					require.Equal(t, tokenUsages[0].MsgID, tc.expectedMsgID)

					// Validate user agent and client have been recorded.
					interceptions := bridgeServer.Recorder.RecordedInterceptions()
					require.Len(t, interceptions, 1, "expected exactly one interception, got: %v", interceptions)
					if !tc.proxy {
						assert.Equal(t, id, interceptions[0].ID)
					}
					assert.Equal(t, tc.userAgent, interceptions[0].UserAgent)
					assert.Equal(t, string(tc.expectedClient), interceptions[0].Client)

					bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
				})
			}
		})
	}
}

func TestSessionIDTracking(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name              string
		proxyMode         bool
		fixture           []byte
		header            http.Header
		metadataSessionID string
		expectedClient    aibclient.Type
		expectSessionID   string
	}{
		// Session in header.
		{
			name:            "xum",
			fixture:         fixtures.AntSimple,
			expectedClient:  aibclient.Xum,
			expectSessionID: "xum-workspace-321",
			header: http.Header{
				"User-Agent":         []string{"xum/1.0.0"},
				"X-Mux-Workspace-Id": []string{"xum-workspace-321"},
			},
		},
		// Session in body.
		{
			name:            "claude_code",
			fixture:         fixtures.AntSimple,
			expectedClient:  aibclient.ClaudeCode,
			expectSessionID: "f47ac10b-58cc-4372-a567-0e02b2c3d479",
			header: http.Header{
				"User-Agent": []string{"claude-cli/2.0.67 (external, cli)"},
			},
			metadataSessionID: "user_abc123_account_456_session_f47ac10b-58cc-4372-a567-0e02b2c3d479",
		},
		// Session in body, proxy mode.
		{
			name:            "claude_code_proxy",
			proxyMode:       true,
			fixture:         fixtures.AntSimple,
			expectedClient:  aibclient.ClaudeCode,
			expectSessionID: "f47ac10b-58cc-4372-a567-0e02b2c3d479",
			header: http.Header{
				"User-Agent": []string{"claude-cli/2.0.67 (external, cli)"},
			},
			metadataSessionID: "user_abc123_account_456_session_f47ac10b-58cc-4372-a567-0e02b2c3d479",
		},
		// No session.
		{
			name:           "zed",
			fixture:        fixtures.AntSimple,
			expectedClient: aibclient.Zed,
			header: http.Header{
				"User-Agent": []string{"Zed/0.219.4+stable.119.abc123 (macos; aarch64)"},
			},
		},
		{
			name:            "opencode",
			fixture:         fixtures.AntSimple,
			expectedClient:  aibclient.OpenCode,
			expectSessionID: "ses_15a48edefffe7oY0YcIHRv29dD",
			header: http.Header{
				"User-Agent":         []string{"opencode/1.16.0 ai-sdk/provider-utils/4.0.23 runtime/bun/1.3.14"},
				"X-OpenCode-Session": []string{"ses_15a48edefffe7oY0YcIHRv29dD"},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProvider(config.ProviderAnthropic), withProxyMode(tc.proxyMode))

			reqBody := fix.Request()
			if tc.metadataSessionID != "" {
				var err error
				reqBody, err = sjson.SetBytes(reqBody, "metadata.user_id", tc.metadataSessionID)
				require.NoError(t, err)
			}

			resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody, tc.header)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			// Drain the body to let the stream complete.
			_, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			bridgeServer.awaitRecordings(t)

			interceptions := bridgeServer.Recorder.RecordedInterceptions()
			require.Len(t, interceptions, 1, "expected exactly one interception")
			assert.Equal(t, string(tc.expectedClient), interceptions[0].Client)

			if tc.expectSessionID == "" {
				assert.Nil(t, interceptions[0].ClientSessionID, "expected nil session ID for %s", tc.name)
			} else {
				require.NotNil(t, interceptions[0].ClientSessionID, "expected non-nil session ID for %s", tc.name)
				assert.Equal(t, tc.expectSessionID, *interceptions[0].ClientSessionID)
			}

			bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
		})
	}
}

func TestFallthrough(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name                 string
		fixture              []byte
		basePath             string
		requestPath          string
		expectedUpstreamPath string
		expectAuthHeader     string
	}{
		{
			name:                 "ant_empty_base_url_path",
			fixture:              fixtures.AntFallthrough,
			basePath:             "",
			requestPath:          "/anthropic/v1/models",
			expectedUpstreamPath: "/v1/models",
			expectAuthHeader:     "X-Api-Key",
		},
		{
			name:                 "oai_empty_base_url_path",
			fixture:              fixtures.OaiChatFallthrough,
			basePath:             "",
			requestPath:          "/openai/v1/models",
			expectedUpstreamPath: "/models",
			expectAuthHeader:     "Authorization",
		},
		{
			name:                 "ant_some_base_url_path",
			fixture:              fixtures.AntFallthrough,
			basePath:             "/api",
			requestPath:          "/anthropic/v1/models",
			expectedUpstreamPath: "/api/v1/models",
			expectAuthHeader:     "X-Api-Key",
		},
		{
			name:                 "oai_some_base_url_path",
			fixture:              fixtures.OaiChatFallthrough,
			basePath:             "/api",
			requestPath:          "/openai/v1/models",
			expectedUpstreamPath: "/api/models",
			expectAuthHeader:     "Authorization",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(t.Context(), t, testutil.NewFixtureResponse(fix))
			bridgeServer := newBridgeTestServer(t.Context(), t, upstream.URL+tc.basePath)

			resp, err := bridgeServer.makeRequest(t, http.MethodGet, tc.requestPath, nil)
			require.NoError(t, err)
			defer resp.Body.Close()

			require.Equal(t, http.StatusOK, resp.StatusCode)

			// Verify upstream received the request at the expected path
			// with the API key header.
			received := upstream.ReceivedRequests()
			require.Len(t, received, 1)
			require.Equal(t, tc.expectedUpstreamPath, received[0].Path)
			require.Contains(t, received[0].Header.Get(tc.expectAuthHeader), apiKey)

			gotBytes, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			// Compare JSON bodies for semantic equality.
			var got any
			var exp any
			require.NoError(t, json.Unmarshal(gotBytes, &got))
			require.NoError(t, json.Unmarshal(fix.NonStreaming(), &exp))
			require.EqualValues(t, exp, got)
		})
	}
}

func TestAnthropicInjectedTools(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		streaming         bool
		expectTokenUsages []*recorder.TokenUsageRecord
	}{
		{
			name:      "streaming",
			streaming: true,
			expectTokenUsages: []*recorder.TokenUsageRecord{
				{
					MsgID:         "msg_01JWGa2JHsKBHL28Cjr2dvPK",
					ProviderModel: "claude-sonnet-4-20250514",
					Input:         7545,
					Output:        1,
					Metadata:      recorder.Metadata{recorder.MetadataKeyServiceTier: "standard"},
				},
				{
					MsgID:         "msg_01JWGa2JHsKBHL28Cjr2dvPK",
					ProviderModel: "claude-sonnet-4-20250514",
					Output:        74,
					Metadata:      recorder.Metadata{recorder.MetadataKeyServiceTier: "standard"},
				},
				{
					MsgID:         "msg_01LZSVzMCLivzXrp6ZnTcmeG",
					ProviderModel: "claude-sonnet-4-20250514",
					Input:         7763,
					Output:        1,
					Metadata:      recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
				},
				{
					MsgID:         "msg_01LZSVzMCLivzXrp6ZnTcmeG",
					ProviderModel: "claude-sonnet-4-20250514",
					Output:        128,
					Metadata:      recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
				},
			},
		},
		{
			name: "blocking",
			expectTokenUsages: []*recorder.TokenUsageRecord{
				{
					MsgID:         "msg_01FwkWU26guw9EwkL8zeacPL",
					ProviderModel: "claude-sonnet-4-20250514",
					Input:         7545,
					Output:        75,
					Metadata:      recorder.Metadata{recorder.MetadataKeyServiceTier: "standard"},
				},
				{
					MsgID:         "msg_01Sr5BnPSwodTo8Df4XvUBg5",
					ProviderModel: "claude-sonnet-4-20250514",
					Input:         7763,
					Output:        129,
					Metadata:      recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Build the requirements & make the assertions which are common to all providers.
			bridgeServer, mockMCP, resp := setupInjectedToolTest(t, fixtures.AntSingleInjectedTool, tc.streaming, defaultTracer, pathAnthropicMessages, anthropicToolResultValidator(t))
			defer resp.Body.Close()

			// Ensure expected tool was invoked with expected input.
			toolUsages := bridgeServer.Recorder.RecordedToolUsages()
			require.Len(t, toolUsages, 1)
			require.Equal(t, mockToolName, toolUsages[0].Tool)
			expected, err := json.Marshal(map[string]any{"owner": "admin"})
			require.NoError(t, err)
			actual, err := json.Marshal(toolUsages[0].Args)
			require.NoError(t, err)
			require.EqualValues(t, expected, actual)
			invocations := mockMCP.getCallsByTool(mockToolName)
			require.Len(t, invocations, 1)
			actual, err = json.Marshal(invocations[0])
			require.NoError(t, err)
			require.EqualValues(t, expected, actual)

			var (
				content *anthropic.ContentBlockUnion
				message anthropic.Message
			)
			if tc.streaming {
				// Parse the response stream.
				decoder := ssestream.NewDecoder(resp)
				stream := ssestream.NewStream[anthropic.MessageStreamEventUnion](decoder, nil)
				for stream.Next() {
					event := stream.Current()
					require.NoError(t, message.Accumulate(event), "accumulate event")
				}

				require.NoError(t, stream.Err(), "stream error")
				require.Len(t, message.Content, 2)

				content = &message.Content[1]
			} else {
				// Parse & unmarshal the response.
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err, "read response body")

				require.NoError(t, json.Unmarshal(body, &message), "unmarshal response")
				require.GreaterOrEqual(t, len(message.Content), 1)

				content = &message.Content[0]
			}

			// Ensure tool returned expected value.
			require.NotNil(t, content)
			require.Contains(t, content.Text, "dd711d5c-83c6-4c08-a0af-b73055906e8c") // The ID of the workspace to be returned.

			// Check the token usage from the client's perspective.
			//
			// We overwrite the final message_delta which is relayed to the client to include the
			// accumulated tokens but currently the SDK only supports accumulating output tokens
			// for message_delta events.
			//
			// For non-streaming requests the token usage is also overwritten and should be faithfully
			// represented in the response.
			//
			// See https://github.com/anthropics/anthropic-sdk-go/blob/v1.12.0/message.go#L2619-L2622
			if !tc.streaming {
				assert.EqualValues(t, 15308, message.Usage.InputTokens)
			}
			assert.EqualValues(t, 204, message.Usage.OutputTokens)

			// Ensure tokens used during injected tool invocation are accounted for.
			assert.EqualValues(t, 15308, bridgeServer.Recorder.TotalInputTokens())
			assert.EqualValues(t, 204, bridgeServer.Recorder.TotalOutputTokens())

			tokenUsages := bridgeServer.Recorder.RecordedTokenUsages()
			for _, usage := range tokenUsages {
				usage.InterceptionID = ""
				usage.CreatedAt = time.Time{}
			}
			require.ElementsMatch(t, tc.expectTokenUsages, tokenUsages)

			// Ensure we received exactly one prompt.
			promptUsages := bridgeServer.Recorder.RecordedPromptUsages()
			require.Len(t, promptUsages, 1)
		})
	}
}

func TestOpenAIInjectedTools(t *testing.T) {
	t.Parallel()

	for _, streaming := range []bool{true, false} {
		t.Run(fmt.Sprintf("streaming=%v", streaming), func(t *testing.T) {
			t.Parallel()

			// Build the requirements & make the assertions which are common to all providers.
			bridgeServer, mockMCP, resp := setupInjectedToolTest(t, fixtures.OaiChatSingleInjectedTool, streaming, defaultTracer, pathOpenAIChatCompletions, openaiChatToolResultValidator(t))
			defer resp.Body.Close()

			// Ensure expected tool was invoked with expected input.
			toolUsages := bridgeServer.Recorder.RecordedToolUsages()
			require.Len(t, toolUsages, 1)
			require.Equal(t, mockToolName, toolUsages[0].Tool)
			expected, err := json.Marshal(map[string]any{"owner": "admin"})
			require.NoError(t, err)
			actual, err := json.Marshal(toolUsages[0].Args)
			require.NoError(t, err)
			require.EqualValues(t, expected, actual)
			invocations := mockMCP.getCallsByTool(mockToolName)
			require.Len(t, invocations, 1)
			actual, err = json.Marshal(invocations[0])
			require.NoError(t, err)
			require.EqualValues(t, expected, actual)

			var (
				content     *openai.ChatCompletionChoice
				message     openai.ChatCompletion
				clientUsage openai.CompletionUsage
			)
			if streaming {
				// Parse the response stream.
				decoder := oaissestream.NewDecoder(resp)
				stream := oaissestream.NewStream[openai.ChatCompletionChunk](decoder, nil)
				var acc openai.ChatCompletionAccumulator
				detectedToolCalls := make(map[string]struct{})
				for stream.Next() {
					chunk := stream.Current()
					acc.AddChunk(chunk)
					if chunk.JSON.Usage.Valid() {
						clientUsage = chunk.Usage
					}

					if len(chunk.Choices) == 0 {
						continue
					}

					for _, c := range chunk.Choices {
						if len(c.Delta.ToolCalls) == 0 {
							continue
						}

						for _, t := range c.Delta.ToolCalls {
							if t.Function.Name == "" {
								continue
							}

							detectedToolCalls[t.Function.Name] = struct{}{}
						}
					}
				}

				// Verify that no injected tool call events (or partials thereof) were sent to the client.
				require.Len(t, detectedToolCalls, 0)

				message = acc.ChatCompletion
				require.NoError(t, stream.Err(), "stream error")
			} else {
				// Parse & unmarshal the response.
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err, "read response body")
				require.NoError(t, json.Unmarshal(body, &message), "unmarshal response")
				clientUsage = message.Usage

				// Verify that no injected tools were sent to the client.
				require.GreaterOrEqual(t, len(message.Choices), 1)
				require.Len(t, message.Choices[0].Message.ToolCalls, 0)
			}

			require.GreaterOrEqual(t, len(message.Choices), 1)
			content = &message.Choices[0]

			// Ensure tool returned expected value.
			require.NotNil(t, content)
			require.Contains(t, content.Message.Content, "dd711d5c-83c6-4c08-a0af-b73055906e8c") // The ID of the workspace to be returned.

			// Check the cumulative token usage from the client's perspective.
			require.EqualValues(t, 9911, clientUsage.PromptTokens)
			require.EqualValues(t, 105, clientUsage.CompletionTokens)
			require.EqualValues(t, 10016, clientUsage.TotalTokens)
			require.EqualValues(t, 4964, clientUsage.PromptTokensDetails.CachedTokens)
			require.EqualValues(t, 30, clientUsage.PromptTokensDetails.CacheWriteTokens)
			require.EqualValues(t, 12, clientUsage.PromptTokensDetails.AudioTokens)
			require.EqualValues(t, 14, clientUsage.CompletionTokensDetails.ReasoningTokens)
			require.EqualValues(t, 16, clientUsage.CompletionTokensDetails.AudioTokens)
			require.EqualValues(t, 18, clientUsage.CompletionTokensDetails.AcceptedPredictionTokens)
			require.EqualValues(t, 20, clientUsage.CompletionTokensDetails.RejectedPredictionTokens)

			// Ensure both upstream iterations were recorded exactly.
			tokenUsages := bridgeServer.Recorder.RecordedTokenUsages()
			for _, usage := range tokenUsages {
				usage.InterceptionID = ""
				usage.CreatedAt = time.Time{}
			}
			firstMsgID := "chatcmpl-C1XAKDTVYnmWS7tgvg7vPje00PIiy"
			secondMsgID := "chatcmpl-C1XANLwdflVxAjKOjbMP3LJxSlXsS"
			if streaming {
				firstMsgID = "chatcmpl-C1WTooFaxeQgtyLB1kg53t41aB0NV"
				secondMsgID = "chatcmpl-C1WTqhYgK7bV01bW98Lww3zqaf8ZF"
			}
			require.ElementsMatch(t, []*recorder.TokenUsageRecord{
				{
					MsgID:                 firstMsgID,
					ProviderModel:         "gpt-4.1-2025-04-14",
					Input:                 4742,
					Output:                45,
					CacheReadInputTokens:  100,
					CacheWriteInputTokens: 20,
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
					ExtraTokenTypes: map[string]int64{
						"prompt_audio":                   3,
						"completion_accepted_prediction": 6,
						"completion_rejected_prediction": 7,
						"completion_audio":               5,
						"completion_reasoning":           4,
					},
				},
				{
					MsgID:                 secondMsgID,
					ProviderModel:         "gpt-4.1-2025-04-14",
					Input:                 175,
					Output:                60,
					CacheReadInputTokens:  4864,
					CacheWriteInputTokens: 10,
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
					ExtraTokenTypes: map[string]int64{
						"prompt_audio":                   9,
						"completion_accepted_prediction": 12,
						"completion_rejected_prediction": 13,
						"completion_audio":               11,
						"completion_reasoning":           10,
					},
				},
			}, tokenUsages)

			// Ensure we received exactly one prompt.
			promptUsages := bridgeServer.Recorder.RecordedPromptUsages()
			require.Len(t, promptUsages, 1)
		})
	}
}

// anthropicToolResultValidator returns a request validator that asserts the second
// upstream request contains the assistant's tool_use and user's tool_result messages
// appended by the inner agentic loop. If the raw payload is not kept in sync with
// the structured messages, the second request will be identical to the first.
func anthropicToolResultValidator(t *testing.T) func(*http.Request, []byte) {
	t.Helper()

	return func(_ *http.Request, raw []byte) {
		messages := gjson.GetBytes(raw, "messages").Array()

		// After the agentic loop the messages must contain at minimum:
		//   [0]   original user message
		//   [N-2] assistant message with tool_use content block
		//   [N-1] user message with tool_result content block
		require.GreaterOrEqual(t, len(messages), 3,
			"second upstream request must contain the original message, assistant tool_use, and user tool_result")

		assistantMsg := messages[len(messages)-2]
		require.Equal(t, "assistant", assistantMsg.Get("role").Str,
			"penultimate message must be from the assistant")
		var hasToolUse bool
		for _, block := range assistantMsg.Get("content").Array() {
			if block.Get("type").Str == "tool_use" {
				hasToolUse = true
				break
			}
		}
		require.True(t, hasToolUse, "assistant message must contain a tool_use content block")

		toolResultMsg := messages[len(messages)-1]
		require.Equal(t, "user", toolResultMsg.Get("role").Str,
			"last message must be a user message carrying the tool_result")
		var hasToolResult bool
		for _, block := range toolResultMsg.Get("content").Array() {
			if block.Get("type").Str == "tool_result" {
				hasToolResult = true
				break
			}
		}
		require.True(t, hasToolResult, "user message must contain a tool_result content block")
	}
}

// openaiChatToolResultValidator returns a request validator that asserts the second
// upstream request contains the assistant's tool_calls and a role=tool result message
// appended by the inner agentic loop.
func openaiChatToolResultValidator(t *testing.T) func(*http.Request, []byte) {
	t.Helper()

	return func(_ *http.Request, raw []byte) {
		messages := gjson.GetBytes(raw, "messages").Array()

		// After the agentic loop the messages must contain at minimum:
		//   [0]   original user message
		//   [N-2] assistant message with tool_calls array
		//   [N-1] message with role=tool
		require.GreaterOrEqual(t, len(messages), 3,
			"second upstream request must contain the original message, assistant tool_calls, and tool result")

		assistantMsg := messages[len(messages)-2]
		require.Equal(t, "assistant", assistantMsg.Get("role").Str,
			"penultimate message must be from the assistant")
		require.NotEmpty(t, len(assistantMsg.Get("tool_calls").Array()),
			"assistant message must contain a tool_calls array")

		toolResultMsg := messages[len(messages)-1]
		require.Equal(t, "tool", toolResultMsg.Get("role").Str,
			"last message must have role=tool")
		require.NotEmpty(t, toolResultMsg.Get("tool_call_id").Str,
			"tool result message must have a tool_call_id")
	}
}

func TestErrorHandling(t *testing.T) {
	t.Parallel()

	// Tests that errors which occur *before* a streaming response begins, or in non-streaming requests, are handled as expected.
	t.Run("non-stream error", func(t *testing.T) {
		t.Parallel()

		anthropicResponseHandler := func(t *testing.T, resp *http.Response) {
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, "error", gjson.GetBytes(body, "type").Str)
			require.Equal(t, "invalid_request_error", gjson.GetBytes(body, "error.type").Str)
			require.Contains(t, gjson.GetBytes(body, "error.message").Str, "prompt is too long")
		}

		openAIResponseHandler := func(t *testing.T, resp *http.Response) {
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, "context_length_exceeded", gjson.GetBytes(body, "error.code").Str)
			require.Equal(t, "invalid_request_error", gjson.GetBytes(body, "error.type").Str)
			require.Equal(t, "messages", gjson.GetBytes(body, "error.param").Str)
			require.Contains(t, gjson.GetBytes(body, "error.message").Str, "Input tokens exceed the configured limit")
		}

		googleResponseHandler := func(t *testing.T, resp *http.Response) {
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, "INVALID_ARGUMENT", gjson.GetBytes(body, "error.code").Str)
			require.Equal(t, "Please pass a valid API key", gjson.GetBytes(body, "error.message").Str)
		}

		cases := []struct {
			name                 string
			fixture              []byte
			path                 string
			responseHandlerFn    func(t *testing.T, resp *http.Response)
			proxy                bool
			expectedErrorType    recorder.ErrorType
			expectedErrorMessage string
			// expectedBlockingErrorDetail is SDK request detail that a
			// non-proxy, non-streaming error keeps next to the message.
			expectedBlockingErrorDetail string
		}{
			{
				name:              config.ProviderAnthropic,
				fixture:           fixtures.AntNonStreamError,
				path:              pathAnthropicMessages,
				responseHandlerFn: anthropicResponseHandler,
			},
			{
				name:              config.ProviderAnthropic + "/proxy",
				proxy:             true,
				fixture:           fixtures.AntNonStreamError,
				path:              pathAnthropicMessages,
				responseHandlerFn: anthropicResponseHandler,
				// The decoded error message, not the whole envelope.
				expectedErrorType:    recorder.ErrorTypeBadRequest,
				expectedErrorMessage: "prompt is too long: 205429 tokens > 200000 maximum",
			},
			{
				name:              config.ProviderOpenAI,
				fixture:           fixtures.OaiChatNonStreamError,
				path:              pathOpenAIChatCompletions,
				responseHandlerFn: openAIResponseHandler,
			},
			{
				name:              config.ProviderOpenAI + "/proxy",
				proxy:             true,
				fixture:           fixtures.OaiChatNonStreamError,
				path:              pathOpenAIChatCompletions,
				responseHandlerFn: openAIResponseHandler,
				// The decoded error message, not the whole envelope.
				expectedErrorType:    recorder.ErrorTypeBadRequest,
				expectedErrorMessage: "Input tokens exceed the configured limit of 272000 tokens. Your messages resulted in 3148588 tokens. Please reduce the length of the messages.",
			},
			{
				name:                        config.ProviderOpenAI + "/google",
				fixture:                     fixtures.OaiChatGoogleNonStreamError,
				path:                        pathOpenAIChatCompletions,
				responseHandlerFn:           googleResponseHandler,
				expectedErrorType:           recorder.ErrorTypeBadRequest,
				expectedErrorMessage:        "Please pass a valid API key",
				expectedBlockingErrorDetail: "400 Bad Request",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				for _, streaming := range []bool{true, false} {
					t.Run(fmt.Sprintf("streaming=%v", streaming), func(t *testing.T) {
						t.Parallel()

						ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
						t.Cleanup(cancel)

						// Setup mock server. Error fixtures contain raw HTTP
						// responses that may cause the bridge to retry.
						fix := fixtures.Parse(t, tc.fixture)
						upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

						bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(tc.proxy))

						// Add the stream param to the request.
						reqBody, err := sjson.SetBytes(fix.Request(), "stream", streaming)
						require.NoError(t, err)

						resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, reqBody)
						require.NoError(t, err)
						defer resp.Body.Close()

						tc.responseHandlerFn(t, resp)
						bridgeServer.awaitRecordings(t)
						bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
						if tc.expectedErrorType != "" {
							intcs := bridgeServer.Recorder.RecordedInterceptions()
							require.Len(t, intcs, 1)
							ended := bridgeServer.Recorder.RecordedInterceptionEnd(intcs[0].ID)
							require.Equal(t, tc.expectedErrorType, ended.ErrorType)
							if tc.proxy {
								require.Equal(t, tc.expectedErrorMessage, ended.ErrorMessage)
							} else {
								require.Contains(t, ended.ErrorMessage, tc.expectedErrorMessage)
								if !streaming {
									require.Contains(t, ended.ErrorMessage, tc.expectedBlockingErrorDetail)
								}
							}
						}
					})
				}
			})
		}
	})

	// Tests that errors which occur *during* a streaming response are handled as expected.
	t.Run("mid-stream error", func(t *testing.T) {
		assertAnthropicMidStreamError := func(t *testing.T, resp *http.Response) {
			// Server responds first with 200 OK then starts streaming.
			require.Equal(t, http.StatusOK, resp.StatusCode)

			sp := sse.NewParser()
			require.NoError(t, sp.Parse(resp.Body))
			require.Len(t, sp.EventsByType("error"), 1)
			require.Contains(t, sp.EventsByType("error")[0].Data, "Overloaded")
		}

		assertOpenAIMidStreamError := func(t *testing.T, resp *http.Response) {
			// Server responds first with 200 OK then starts streaming.
			require.Equal(t, http.StatusOK, resp.StatusCode)

			sp := sse.NewParser()
			require.NoError(t, sp.Parse(resp.Body))
			// OpenAI sends all events under the same type. The interceptor ends
			// the stream with [DONE] while proxy mode relays it as received.
			errEvents := slices.DeleteFunc(sp.MessageEvents(), func(event sse.Event) bool {
				return !gjson.Get(event.Data, "error").Exists()
			})
			require.Len(t, errEvents, 1)
			require.Contains(t, errEvents[0].Data, "The server had an error while processing your request. Sorry about that!")
		}

		cases := []struct {
			name              string
			fixture           []byte
			path              string
			responseHandlerFn func(t *testing.T, resp *http.Response)
			proxy             bool
			// expectedErrorType and expectedErrorMessage describe the recorded
			// end in proxy mode.
			expectedErrorType    recorder.ErrorType
			expectedErrorMessage string
		}{
			{
				name:              config.ProviderAnthropic,
				fixture:           fixtures.AntMidStreamError,
				path:              pathAnthropicMessages,
				responseHandlerFn: assertAnthropicMidStreamError,
			},
			{
				name:              config.ProviderAnthropic + "/proxy",
				proxy:             true,
				fixture:           fixtures.AntMidStreamError,
				path:              pathAnthropicMessages,
				responseHandlerFn: assertAnthropicMidStreamError,
				// The error event's api_error type, not the 200 response status,
				// classifies the end.
				expectedErrorType:    recorder.ErrorTypeServerError,
				expectedErrorMessage: "Overloaded",
			},
			{
				name:              config.ProviderOpenAI,
				fixture:           fixtures.OaiChatMidStreamError,
				path:              pathOpenAIChatCompletions,
				responseHandlerFn: assertOpenAIMidStreamError,
			},
			{
				name:              config.ProviderOpenAI + "/proxy",
				proxy:             true,
				fixture:           fixtures.OaiChatMidStreamError,
				path:              pathOpenAIChatCompletions,
				responseHandlerFn: assertOpenAIMidStreamError,
				// The error event's server_error type, not the 200 response
				// status, classifies the end.
				expectedErrorType:    recorder.ErrorTypeServerError,
				expectedErrorMessage: "The server had an error while processing your request. Sorry about that!",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				// Setup mock server.
				fix := fixtures.Parse(t, tc.fixture)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
				upstream.StatusCode = http.StatusInternalServerError

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(tc.proxy))

				resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, fix.Request())
				require.NoError(t, err)
				defer resp.Body.Close()

				tc.responseHandlerFn(t, resp)
				bridgeServer.awaitRecordings(t)
				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
				if tc.proxy {
					intcs := bridgeServer.Recorder.RecordedInterceptions()
					require.Len(t, intcs, 1)
					ended := bridgeServer.Recorder.RecordedInterceptionEnd(intcs[0].ID)
					require.Equal(t, tc.expectedErrorType, ended.ErrorType)
					require.Equal(t, tc.expectedErrorMessage, ended.ErrorMessage)
				}
			})
		}
	})
}

// TestStableRequestEncoding validates that a given intercepted request and a
// given set of injected tools should result identical payloads.
//
// Should the payload vary, it may subvert any caching mechanisms the provider may have.
func TestStableRequestEncoding(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		fixture []byte
		path    string
	}{
		{
			name:    config.ProviderAnthropic,
			fixture: fixtures.AntSimple,
			path:    pathAnthropicMessages,
		},
		{
			name:    config.ProviderOpenAI,
			fixture: fixtures.OaiChatSimple,
			path:    pathOpenAIChatCompletions,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			// Setup MCP tools.
			mockMCP := setupMCPForTest(t, defaultTracer)

			fix := fixtures.Parse(t, tc.fixture)

			// Create a mock upstream that serves the same blocking response for each request.
			count := 10
			responses := make([]testutil.UpstreamResponse, count)
			for i := range count {
				responses[i] = testutil.NewFixtureResponse(fix)
			}
			upstream := testutil.NewMockUpstream(ctx, t, responses...)

			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
				withMCP(mockMCP),
			)

			// Make multiple requests and verify they all have identical payloads.
			for range count {
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, fix.Request())
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
			}

			// All upstream request bodies should be identical.
			received := upstream.ReceivedRequests()
			require.Len(t, received, count)
			reference := string(received[0].Body)
			for _, r := range received[1:] {
				assert.JSONEq(t, reference, string(r.Body))
			}
		})
	}
}

// TestAnthropicToolChoiceParallelDisabled verifies that parallel tool use is
// correctly disabled based on the tool_choice parameter in the request.
// See https://github.com/coder/aibridge/issues/2
func TestAnthropicToolChoiceParallelDisabled(t *testing.T) {
	t.Parallel()

	var (
		toolChoiceAuto = string(constant.ValueOf[constant.Auto]())
		toolChoiceAny  = string(constant.ValueOf[constant.Any]())
		toolChoiceNone = string(constant.ValueOf[constant.None]())
		toolChoiceTool = string(constant.ValueOf[constant.Tool]())
	)

	cases := []struct {
		name                          string
		fixture                       []byte
		toolChoice                    any // nil, or map with "type" key.
		withInjectedTools             bool
		expectDisableParallel         *bool // nil = field should not be present, non-nil = expected value.
		expectToolChoiceTypeInRequest string
	}{
		// With injected tools - disable_parallel_tool_use should be set to true.
		{
			name:                          "with injected tools: no tool_choice defined defaults to auto",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    nil,
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "with injected tools: tool_choice auto",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAuto},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "with injected tools: tool_choice any",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAny},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAny,
		},
		{
			name:                          "with injected tools: tool_choice tool",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceTool, "name": "some_tool"},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceTool,
		},
		{
			name:                          "with injected tools: tool_choice none",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceNone},
			withInjectedTools:             true,
			expectDisableParallel:         nil,
			expectToolChoiceTypeInRequest: toolChoiceNone,
		},
		// With injected tools and builtin tools - disable_parallel_tool_use should be set to true.
		{
			name:                          "with injected and builtin tools: no tool_choice defined defaults to auto",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    nil,
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "with injected and builtin tools: tool_choice auto",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceAuto},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "with injected and builtin tools: tool_choice any",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceAny},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAny,
		},
		{
			name:                          "with injected and builtin tools: tool_choice tool",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceTool, "name": "some_tool"},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceTool,
		},
		{
			name:                          "with injected and builtin tools: tool_choice none",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceNone},
			withInjectedTools:             true,
			expectDisableParallel:         nil,
			expectToolChoiceTypeInRequest: toolChoiceNone,
		},
		{
			name:                          "with injected and builtin tools: request already disables parallel",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": true},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "with injected and builtin tools: request explicitly enables parallel",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": false},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		// Without injected or builtin tools - disable_parallel_tool_use should NOT be set.
		{
			name:                          "without injected tools or builtin tools: tool_choice auto",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAuto},
			withInjectedTools:             false,
			expectDisableParallel:         nil,
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "without injected tools or builtin tools: tool_choice any",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAny},
			withInjectedTools:             false,
			expectDisableParallel:         nil,
			expectToolChoiceTypeInRequest: toolChoiceAny,
		},
		// With builtin tools but without injected tools - disable_parallel_tool_use should NOT be set.
		{
			name:                          "with builtin tools only: tool_choice auto",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceAuto},
			withInjectedTools:             false,
			expectDisableParallel:         nil,
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "with builtin tools only: tool_choice any",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceAny},
			withInjectedTools:             false,
			expectDisableParallel:         nil,
			expectToolChoiceTypeInRequest: toolChoiceAny,
		},
		{
			name:                          "with builtin tools only: request explicitly disables parallel",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": true},
			withInjectedTools:             false,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "with builtin tools only: request explicitly enables parallel",
			fixture:                       fixtures.AntSingleBuiltinTool,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": false},
			withInjectedTools:             false,
			expectDisableParallel:         new(false),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		// Without injected or builtin tools - disable_parallel_tool_use should be preserved if set.
		{
			name:                          "no tools: request explicitly disables parallel",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": true},
			withInjectedTools:             false,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "no tools: request explicitly enables parallel",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": false},
			withInjectedTools:             false,
			expectDisableParallel:         new(false),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		// Request already has disable_parallel_tool_use set - with injected tools it should be set to true.
		{
			name:                          "with injected tools: request already disables parallel",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": true},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "with injected tools: request explicitly enables parallel",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": false},
			withInjectedTools:             true,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		// Request already has disable_parallel_tool_use set - without injected tools it should be preserved.
		{
			name:                          "without injected tools: request already disables parallel",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": true},
			withInjectedTools:             false,
			expectDisableParallel:         new(true),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
		{
			name:                          "without injected tools: request explicitly enables parallel",
			fixture:                       fixtures.AntSimple,
			toolChoice:                    map[string]any{"type": toolChoiceAuto, "disable_parallel_tool_use": false},
			withInjectedTools:             false,
			expectDisableParallel:         new(false),
			expectToolChoiceTypeInRequest: toolChoiceAuto,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			// Setup MCP tools conditionally.
			var mockMCP mcp.ServerProxier
			if tc.withInjectedTools {
				mockMCP = setupMCPForTest(t, defaultTracer)
			} else {
				mockMCP = newNoopMCPManager()
			}

			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
				withMCP(mockMCP),
			)

			// Prepare request body with tool_choice set.
			reqBody, err := sjson.SetBytes(fix.Request(), "tool_choice", tc.toolChoice)
			require.NoError(t, err)

			resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			// Verify tool_choice in the upstream request.
			received := upstream.ReceivedRequests()
			require.Len(t, received, 1)
			var receivedRequest map[string]any
			require.NoError(t, json.Unmarshal(received[0].Body, &receivedRequest))
			toolChoice, ok := receivedRequest["tool_choice"].(map[string]any)
			require.True(t, ok, "expected tool_choice in upstream request")

			// Verify the type matches expectation.
			assert.Equal(t, tc.expectToolChoiceTypeInRequest, toolChoice["type"])

			// Verify name is preserved for tool_choice=tool.
			if tc.expectToolChoiceTypeInRequest == toolChoiceTool {
				assert.Equal(t, "some_tool", toolChoice["name"])
			}

			// Verify disable_parallel_tool_use based on expectations.
			// See https://platform.claude.com/docs/en/agents-and-tools/tool-use/implement-tool-use#parallel-tool-use
			disableParallel, hasDisableParallel := toolChoice["disable_parallel_tool_use"].(bool)

			require.Equal(t, tc.expectDisableParallel != nil, hasDisableParallel,
				"disable_parallel_tool_use presence mismatch")
			if tc.expectDisableParallel != nil {
				assert.Equal(t, *tc.expectDisableParallel, disableParallel)
			}
		})
	}
}

// TestChatCompletionsParallelToolCallsDisabled verifies that parallel_tool_calls
// is set to false only when injectable MCP tools are present and the request
// includes tools. Proxy mode does not inject MCP tools, so it forwards the
// setting unchanged.
func TestChatCompletionsParallelToolCallsDisabled(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name              string
		fixture           []byte
		withInjectedTools bool
		proxy             bool
		initialSetting    *bool
		expectedSetting   *bool
	}{
		// With injected tools and builtin tools: parallel_tool_calls should be forced false.
		{
			name:              "with injected and builtin tools: parallel_tool_calls true",
			fixture:           fixtures.OaiChatSingleBuiltinTool,
			withInjectedTools: true,
			initialSetting:    new(true),
			expectedSetting:   new(false),
		},
		{
			name:              "with injected and builtin tools: parallel_tool_calls false",
			fixture:           fixtures.OaiChatSingleBuiltinTool,
			withInjectedTools: true,
			initialSetting:    new(false),
			expectedSetting:   new(false),
		},
		{
			name:              "with injected and builtin tools: parallel_tool_calls unset",
			fixture:           fixtures.OaiChatSingleBuiltinTool,
			withInjectedTools: true,
			initialSetting:    nil,
			expectedSetting:   new(false),
		},
		// With injected tools but without builtin tools: parallel_tool_calls should be forced false.
		{
			name:              "with injected tools only: parallel_tool_calls true",
			fixture:           fixtures.OaiChatSimple,
			withInjectedTools: true,
			initialSetting:    new(true),
			expectedSetting:   new(false),
		},
		{
			name:              "with injected tools only: parallel_tool_calls false",
			fixture:           fixtures.OaiChatSimple,
			withInjectedTools: true,
			initialSetting:    new(false),
			expectedSetting:   new(false),
		},
		{
			name:              "with injected tools only: parallel_tool_calls unset",
			fixture:           fixtures.OaiChatSimple,
			withInjectedTools: true,
			initialSetting:    nil,
			expectedSetting:   new(false),
		},
		// With builtin tools but without injected tools: parallel_tool_calls should be preserved.
		{
			name:              "with builtin tools only: parallel_tool_calls true",
			fixture:           fixtures.OaiChatSingleBuiltinTool,
			withInjectedTools: false,
			initialSetting:    new(true),
			expectedSetting:   new(true),
		},
		{
			name:              "with builtin tools only: parallel_tool_calls false",
			fixture:           fixtures.OaiChatSingleBuiltinTool,
			withInjectedTools: false,
			initialSetting:    new(false),
			expectedSetting:   new(false),
		},
		{
			name:              "with builtin tools only: parallel_tool_calls unset",
			fixture:           fixtures.OaiChatSingleBuiltinTool,
			withInjectedTools: false,
			initialSetting:    nil,
			expectedSetting:   nil,
		},
		// Without any tools: nothing is modified.
		{
			name:              "no tools: parallel_tool_calls true",
			fixture:           fixtures.OaiChatSimple,
			withInjectedTools: false,
			initialSetting:    new(true),
			expectedSetting:   new(true),
		},
		{
			name:              "no tools: parallel_tool_calls false",
			fixture:           fixtures.OaiChatSimple,
			withInjectedTools: false,
			initialSetting:    new(false),
			expectedSetting:   new(false),
		},
		{
			name:              "no tools: parallel_tool_calls unset",
			fixture:           fixtures.OaiChatSimple,
			withInjectedTools: false,
			initialSetting:    nil,
			expectedSetting:   nil,
		},
		// Proxy mode with MCP tools configured: parallel_tool_calls is preserved.
		{
			name:              "proxy with injected and builtin tools: parallel_tool_calls true",
			fixture:           fixtures.OaiChatSingleBuiltinTool,
			withInjectedTools: true,
			proxy:             true,
			initialSetting:    new(true),
			expectedSetting:   new(true),
		},
		{
			name:              "proxy with injected and builtin tools: parallel_tool_calls unset",
			fixture:           fixtures.OaiChatSingleBuiltinTool,
			withInjectedTools: true,
			proxy:             true,
			initialSetting:    nil,
			expectedSetting:   nil,
		},
	}

	for _, tc := range cases {
		for _, streaming := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/streaming=%v", tc.name, streaming), func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

				var opts []bridgeOption
				if tc.withInjectedTools {
					opts = append(opts, withMCP(setupMCPForTest(t, defaultTracer)))
				}
				opts = append(opts, withProxyMode(tc.proxy))
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, opts...)

				var (
					reqBody = fix.Request()
					err     error
				)
				if tc.initialSetting != nil {
					reqBody, err = sjson.SetBytes(reqBody, "parallel_tool_calls", *tc.initialSetting)
					require.NoError(t, err)
				}
				reqBody, err = sjson.SetBytes(reqBody, "stream", streaming)
				require.NoError(t, err)

				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIChatCompletions, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				_, err = io.ReadAll(resp.Body)
				require.NoError(t, err)
				bridgeServer.awaitRecordings(t)

				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)

				var upstreamReq map[string]any
				require.NoError(t, json.Unmarshal(received[0].Body, &upstreamReq))

				ptc, ok := upstreamReq["parallel_tool_calls"].(bool)
				require.Equal(t, tc.expectedSetting != nil, ok,
					"parallel_tool_calls presence mismatch")
				if tc.expectedSetting != nil {
					assert.Equal(t, *tc.expectedSetting, ptc)
				}
			})
		}
	}
}

func TestThinkingAdaptiveIsPreserved(t *testing.T) {
	t.Parallel()

	fix := fixtures.Parse(t, fixtures.AntSimple)

	for _, streaming := range []bool{true, false} {
		t.Run(fmt.Sprintf("streaming=%v", streaming), func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			// Create a mock server that captures the request body sent upstream.
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL)

			// Inject adaptive thinking into the fixture request.
			reqBody, err := sjson.SetBytes(fix.Request(), "thinking", map[string]string{"type": "adaptive"})
			require.NoError(t, err)
			reqBody, err = sjson.SetBytes(reqBody, "stream", streaming)
			require.NoError(t, err)

			resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, reqBody)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			_, err = io.ReadAll(resp.Body)
			require.NoError(t, err)

			// Verify the thinking field was preserved in the upstream request.
			received := upstream.ReceivedRequests()
			require.Len(t, received, 1)
			assert.Equal(t, "adaptive", gjson.GetBytes(received[0].Body, "thinking.type").Str)
		})
	}
}

func TestEnvironmentDoNotLeak(t *testing.T) {
	// NOTE: Cannot use t.Parallel() here because subtests use t.Setenv which requires sequential execution.

	// Test that environment variables containing API keys/tokens are not leaked to upstream requests.
	// See https://github.com/coder/aibridge/issues/60.
	testCases := []struct {
		name       string
		fixture    []byte
		path       string
		envVars    map[string]string
		headerName string
	}{
		{
			name:    config.ProviderAnthropic,
			fixture: fixtures.AntSimple,
			path:    pathAnthropicMessages,
			envVars: map[string]string{
				"ANTHROPIC_AUTH_TOKEN": "should-not-leak",
			},
			headerName: "Authorization", // We only send through the X-Api-Key, so this one should not be present.
		},
		{
			name:    config.ProviderOpenAI,
			fixture: fixtures.OaiChatSimple,
			path:    pathOpenAIChatCompletions,
			envVars: map[string]string{
				"OPENAI_ORG_ID": "should-not-leak",
			},
			headerName: "OpenAI-Organization",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// NOTE: Cannot use t.Parallel() here because t.Setenv requires sequential execution.

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

			// Set environment variables that the SDK would automatically read.
			// These should NOT leak into upstream requests.
			for key, val := range tc.envVars {
				t.Setenv(key, val)
			}

			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL)

			resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, fix.Request())
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			// Verify that environment values did not leak.
			received := upstream.ReceivedRequests()
			require.Len(t, received, 1)
			require.Empty(t, received[0].Header.Get(tc.headerName))
		})
	}
}

func TestBedrockMantleProxy(t *testing.T) {
	t.Parallel()

	const (
		// Already in the canonical order that SigV4 signing puts on the wire.
		query  = "?tag=a%2Fb&version=beta"
		angels = "how many angels can dance on the head of a pin\n"
		// A custom destination, which client header cleanup does not cover.
		actorIDHeader = "X-User-Id"
		actorUsername = "bob"
	)
	// Each case sends one request through proxy mode and checks the upstream
	// path, authentication, headers, and recorded usage. basePath is the path
	// of the provider's base URL, which may be the Mantle root or carry any
	// vendor suffix. wantPath shows that suffix replaced by the one the API
	// and model need. byokHeader selects a user key instead of SigV4.
	for _, tc := range []struct {
		name       string
		route      string
		basePath   string
		wantPath   string
		fixture    []byte
		model      string
		wantPrompt string
		streaming  bool
		byokHeader string
	}{
		{
			// A custom host serves Messages where the base URL points,
			// including at its root.
			name:       "messages_from_root",
			route:      "/v1/messages",
			wantPath:   "/v1/messages",
			fixture:    fixtures.AntSimple,
			model:      "anthropic.claude-sonnet-5",
			wantPrompt: angels,
		},
		{
			name:       "messages_custom_base",
			route:      "/v1/messages",
			basePath:   "/mantle-prod",
			wantPath:   "/mantle-prod/v1/messages",
			fixture:    fixtures.AntSimple,
			model:      "anthropic.claude-sonnet-5",
			wantPrompt: angels,
		},
		{
			// Documented base URL form, behind a proxy prefix with an escaped slash.
			name:       "messages_vendor_suffix",
			route:      "/v1/messages",
			streaming:  true,
			basePath:   "/tenant%2Fone/anthropic/",
			wantPath:   "/tenant%2Fone/anthropic/v1/messages",
			fixture:    fixtures.AntSimple,
			model:      "anthropic.claude-sonnet-5",
			wantPrompt: angels,
		},
		{
			// Only the last segment is a vendor suffix. /openai is a proxy prefix.
			name:       "messages_user_key",
			route:      "/v1/messages",
			byokHeader: "X-Api-Key",
			basePath:   "/openai/anthropic",
			wantPath:   "/openai/anthropic/v1/messages",
			fixture:    fixtures.AntSimple,
			model:      "anthropic.claude-sonnet-5",
			wantPrompt: angels,
		},
		{
			// Third-party models are served from the root /v1, not /openai/v1.
			name:       "third_party_chat_completions",
			route:      "/v1/chat/completions",
			streaming:  true,
			basePath:   "/tenant%2Fone/openai/v1/",
			wantPath:   "/tenant%2Fone/v1/chat/completions",
			fixture:    fixtures.OaiChatSimple,
			model:      "mistral.ministral-3-3b-instruct",
			wantPrompt: angels,
		},
		{
			name:       "gpt_oss_chat_completions",
			route:      "/v1/chat/completions",
			basePath:   "/openai/v1",
			wantPath:   "/v1/chat/completions",
			fixture:    fixtures.OaiChatSimple,
			model:      "openai.gpt-oss-20b",
			wantPrompt: angels,
		},
		{
			// The Messages suffix is replaced by the OpenAI one.
			name:       "openai_chat_completions",
			route:      "/v1/chat/completions",
			byokHeader: "Authorization",
			basePath:   "/anthropic",
			wantPath:   "/openai/v1/chat/completions",
			fixture:    fixtures.OaiChatSimple,
			model:      "openai.gpt-5.6-luna",
			wantPrompt: angels,
		},
		{
			// Same replacement, keeping the proxy prefix.
			name:       "openai_responses",
			route:      "/v%31/responses",
			basePath:   "/tenant%2Fone/anthropic/",
			wantPath:   "/tenant%2Fone/openai/v1/responses",
			fixture:    fixtures.OaiResponsesBlockingSimple,
			model:      "openai.gpt-5.6-luna",
			wantPrompt: "tell me a joke",
		},
		{
			// Root base URL.
			name:       "streaming_responses",
			route:      "/v1/responses",
			streaming:  true,
			byokHeader: "X-Api-Key",
			wantPath:   "/openai/v1/responses",
			fixture:    fixtures.OaiResponsesStreamingSimple,
			model:      "openai.gpt-5.6-luna",
			wantPrompt: "tell me a joke",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)
			fix := fixtures.Parse(t, tc.fixture)
			body, err := sjson.SetBytes(fix.Request(), "model", tc.model)
			require.NoError(t, err)
			body, err = sjson.SetBytes(body, "stream", tc.streaming)
			require.NoError(t, err)

			response := testutil.NewFixtureResponse(fix)
			response.OnRequest = func(r *http.Request, got []byte) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, tc.wantPath+query, r.RequestURI)
				if tc.streaming && tc.route == "/v1/chat/completions" {
					assert.True(t, gjson.GetBytes(got, "stream_options.include_usage").Bool())
					assert.Equal(t, tc.model, gjson.GetBytes(got, "model").String())
				} else {
					assert.Equal(t, body, got)
				}
				assert.Contains(t, r.UserAgent(), awssig.PRMUserAgent)
				assert.Empty(t, r.Header.Get("X-Amz-Security-Token"))
				assert.Empty(t, r.Header.Get("X-Amz-Content-Sha256"))
				assert.Empty(t, r.Header.Get("X-Api-Key"))
				// The actor is the authenticated one, not the one the client claims.
				assert.Equal(t, defaultActorID, r.Header.Get(actorIDHeader))
				assert.Equal(t, actorUsername, r.Header.Get(aibheaders.ActorMetadataHeader("Username")))
				if tc.byokHeader != "" {
					assert.Equal(t, "Bearer user-bedrock-key", r.Header.Get("Authorization"))
					assert.Empty(t, r.Header.Get("X-Amz-Date"))
				} else {
					assert.True(t, validBedrockSignature(r, got, awssig.ServiceBedrockMantle), "invalid Mantle signature")
					assert.Contains(t, r.Header.Get("Authorization"), strings.ToLower(actorIDHeader), "actor must be set before signing")
				}
			}
			upstream := testutil.NewMockUpstream(ctx, t, response)
			cfg := bedrockCfg(upstream.URL + tc.basePath)
			cfg.Protocol = config.BedrockProtocolMantle
			bridge := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(true), withActor(defaultActorUUID, actorUsername),
				withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{
					Name: "custom-aws",
					ActorHeaderNames: map[string]string{
						aibheaders.ActorAttributeID:       actorIDHeader,
						aibheaders.ActorAttributeUsername: aibheaders.ActorMetadataHeader("Username"),
					},
				}, *cfg)))
			headers := http.Header{
				actorIDHeader:          {"spoofed"},
				"X-Amz-Security-Token": {"stale"},
				"X-Amz-Content-Sha256": {"stale"},
				"X-Amz-Date":           {"stale"},
			}
			switch tc.byokHeader {
			case "Authorization":
				headers.Set("Authorization", "Bearer user-bedrock-key")
			case "X-Api-Key":
				headers.Set("X-Api-Key", "user-bedrock-key")
				headers.Set("Authorization", "Bearer other")
				headers.Set("User-Agent", "")
			}
			payload := body
			if tc.streaming {
				// The signature must cover the decoded body sent upstream.
				enc, err := zstd.NewWriter(nil)
				require.NoError(t, err)
				defer enc.Close()
				payload = enc.EncodeAll(body, nil)
				headers.Set("Content-Encoding", "zstd")
			}
			resp, err := bridge.makeRequest(t, http.MethodPost, "/custom-aws"+tc.route+query, payload, headers)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			_, err = io.Copy(io.Discard, resp.Body)
			require.NoError(t, err)
			bridge.awaitRecordings(t)

			requireInterceptionSucceeded(t, bridge)
			start := bridge.Recorder.RecordedInterceptions()[0]
			assert.Equal(t, tc.model, start.Model)
			if tc.byokHeader != "" {
				assert.Equal(t, credential.KindBYOK, start.CredentialKind)
				assert.Equal(t, utils.MaskSecret("user-bedrock-key"), start.CredentialHint)
			} else {
				assert.Equal(t, credential.KindCentralized, start.CredentialKind)
				assert.Equal(t, utils.MaskSecret(cfg.AccessKey), start.CredentialHint)
			}
			assert.Positive(t, bridge.Recorder.TotalInputTokens())
			assert.Positive(t, bridge.Recorder.TotalOutputTokens())
			prompts := bridge.Recorder.RecordedPromptUsages()
			require.Len(t, prompts, 1)
			assert.Equal(t, tc.wantPrompt, prompts[0].Prompt)
		})
	}
}

// TestBedrockMantleProxyConcurrentModels sends two models through one router
// at the same time. The model selects the upstream path, so a request must
// not see the model of another.
func TestBedrockMantleProxyConcurrentModels(t *testing.T) {
	t.Parallel()

	paths := map[string]string{
		"openai.gpt-5.6-luna":             "/openai/v1/chat/completions",
		"mistral.ministral-3-3b-instruct": "/v1/chat/completions",
	}
	fix := fixtures.Parse(t, fixtures.OaiChatSimple)
	response := testutil.NewFixtureResponse(fix)
	response.OnRequest = func(r *http.Request, body []byte) {
		model := gjson.GetBytes(body, "model").String()
		assert.Equal(t, paths[model], r.URL.Path, "upstream path for %s", model)
	}
	upstream := testutil.NewMockUpstream(t.Context(), t, response, response)
	cfg := bedrockCfg(upstream.URL)
	cfg.Protocol = config.BedrockProtocolMantle
	bridge := newBridgeTestServer(t.Context(), t, upstream.URL, withProxyMode(true),
		withCustomProvider(aibridgetest.NewBedrockProvider(t, config.Anthropic{}, *cfg)))
	for model := range paths {
		t.Run(model, func(t *testing.T) {
			t.Parallel()
			body, err := sjson.SetBytes(fix.Request(), "model", model)
			require.NoError(t, err)
			resp, err := bridge.makeRequest(t, http.MethodPost, "/bedrock/v1/chat/completions", body)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			_, err = io.Copy(io.Discard, resp.Body)
			require.NoError(t, err)
		})
	}
}

func TestCopilotProxy(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		providerName   string
		route          string
		fixture        []byte
		streaming      bool
		expectedPrompt string
	}{
		{providerName: "copilot", route: "/chat/completions", fixture: fixtures.OaiChatSimple, streaming: true, expectedPrompt: "how many angels can dance on the head of a pin\n"},
		{providerName: "copilot-business", route: "/responses", fixture: fixtures.OaiResponsesBlockingSimple, expectedPrompt: "tell me a joke"},
		{providerName: "copilot-enterprise", route: "/v1/messages", fixture: fixtures.AntSimple, expectedPrompt: "how many angels can dance on the head of a pin\n"},
	} {
		t.Run(tc.providerName+tc.route, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)
			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(true),
				withCustomProvider(provider.NewCopilot(config.Copilot{Name: tc.providerName, BaseURL: upstream.URL})),
			)

			body, err := sjson.SetBytes(fix.Request(), "stream", tc.streaming)
			require.NoError(t, err)
			resp, err := bridgeServer.makeRequest(t, http.MethodPost, "/"+tc.providerName+tc.route, body, http.Header{
				"Authorization": {"Bearer test-copilot-token"},
			})
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			_, err = io.Copy(io.Discard, resp.Body)
			require.NoError(t, err)
			bridgeServer.awaitRecordings(t)

			received := upstream.ReceivedRequests()
			require.Len(t, received, 1)
			assert.Equal(t, tc.route, received[0].Path)
			assert.Equal(t, "Bearer test-copilot-token", received[0].Header.Get("Authorization"))
			if tc.streaming && tc.route == "/chat/completions" {
				assert.True(t, gjson.GetBytes(received[0].Body, "stream_options.include_usage").Bool())
			}

			requireInterceptionSucceeded(t, bridgeServer)
			start := bridgeServer.Recorder.RecordedInterceptions()[0]
			assert.Equal(t, tc.providerName, start.ProviderName)
			assert.Equal(t, gjson.GetBytes(body, "model").String(), start.Model)
			assert.Positive(t, bridgeServer.Recorder.TotalInputTokens())
			assert.Positive(t, bridgeServer.Recorder.TotalOutputTokens())

			promptUsages := bridgeServer.Recorder.RecordedPromptUsages()
			require.Len(t, promptUsages, 1)
			assert.Equal(t, tc.expectedPrompt, promptUsages[0].Prompt)
		})
	}
}

func TestCompressedRequestBody(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		fixture []byte
		path    string
	}{
		{
			name:    "copilot_messages",
			fixture: fixtures.AntSimple,
			path:    "/copilot/v1/messages",
		},
		{
			name:    "copilot_responses",
			fixture: fixtures.OaiResponsesBlockingSimple,
			path:    pathCopilotResponses,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
				withCustomProvider(provider.NewCopilot(config.Copilot{BaseURL: upstream.URL, HTTPClient: upstream.Client()})),
			)

			enc, err := zstd.NewWriter(nil)
			require.NoError(t, err)
			defer enc.Close()
			compressed := enc.EncodeAll(fix.Request(), nil)

			resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, compressed, http.Header{
				"Content-Encoding": {"zstd"},
				"Authorization":    {"Bearer test-copilot-token"},
			})
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			received := upstream.ReceivedRequests()
			require.Len(t, received, 1)
			require.Empty(t, received[0].Header.Get("Content-Encoding"))
			require.True(t, json.Valid(received[0].Body))
			require.Len(t, bridgeServer.Recorder.RecordedInterceptions(), 1)
		})
	}
}

func TestCompressedRequestBodyRejected(t *testing.T) {
	t.Parallel()

	enc, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = enc.Close() })

	cases := []struct {
		name       string
		encoding   string
		body       []byte
		wantStatus int
	}{
		{
			name:       "unsupported_encoding",
			encoding:   "compress",
			body:       []byte("anything"),
			wantStatus: http.StatusUnsupportedMediaType,
		},
		{
			name:       "corrupt_zstd",
			encoding:   "zstd",
			body:       []byte("definitely not zstd"),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "decoded_too_large",
			encoding:   "zstd",
			body:       enc.EncodeAll(bytes.Repeat([]byte("A"), 33<<20), nil),
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Error("rejected requests must not reach upstream")
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(upstream.Close)
			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
				withCustomProvider(provider.NewCopilot(config.Copilot{BaseURL: upstream.URL, HTTPClient: upstream.Client()})),
			)

			resp, err := bridgeServer.makeRequest(t, http.MethodPost, "/copilot/v1/messages", tc.body, http.Header{
				"Content-Encoding": {tc.encoding},
				"Authorization":    {"Bearer test-copilot-token"},
			})
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, tc.wantStatus, resp.StatusCode)
		})
	}
}

func TestActorHeaders(t *testing.T) {
	t.Parallel()

	actorUsername := "bob"

	cases := []struct {
		name             string
		path             string
		createProviderFn func(upstream *testutil.MockUpstream, sendHeaders bool) aibridge.Provider
		fixture          []byte
		streaming        bool
	}{
		{
			name: "openai/v1/chat/completions",
			path: pathOpenAIChatCompletions,
			createProviderFn: func(upstream *testutil.MockUpstream, sendHeaders bool) aibridge.Provider {
				cfg := openAICfg(upstream.URL, upstream.Client(), apiKey)
				if sendHeaders {
					cfg.ActorHeaderNames = map[string]string{
						"id":       aibheaders.ActorIDHeader,
						"username": aibheaders.ActorMetadataHeader("Username"),
					}
				}
				return provider.NewOpenAI(cfg)
			},
			fixture:   fixtures.OaiChatSimple,
			streaming: true,
		},
		{
			name: "openai/v1/chat/completions",
			path: pathOpenAIChatCompletions,
			createProviderFn: func(upstream *testutil.MockUpstream, sendHeaders bool) aibridge.Provider {
				cfg := openAICfg(upstream.URL, upstream.Client(), apiKey)
				if sendHeaders {
					cfg.ActorHeaderNames = map[string]string{
						"id":       aibheaders.ActorIDHeader,
						"username": aibheaders.ActorMetadataHeader("Username"),
					}
				}
				return provider.NewOpenAI(cfg)
			},
			fixture:   fixtures.OaiChatSimple,
			streaming: false,
		},
		{
			name: "openai/v1/responses",
			path: pathOpenAIResponses,
			createProviderFn: func(upstream *testutil.MockUpstream, sendHeaders bool) aibridge.Provider {
				cfg := openAICfg(upstream.URL, upstream.Client(), apiKey)
				if sendHeaders {
					cfg.ActorHeaderNames = map[string]string{
						"id":       aibheaders.ActorIDHeader,
						"username": aibheaders.ActorMetadataHeader("Username"),
					}
				}
				return provider.NewOpenAI(cfg)
			},
			fixture:   fixtures.OaiResponsesStreamingSimple,
			streaming: true,
		},
		{
			name: "openai/v1/responses",
			path: pathOpenAIResponses,
			createProviderFn: func(upstream *testutil.MockUpstream, sendHeaders bool) aibridge.Provider {
				cfg := openAICfg(upstream.URL, upstream.Client(), apiKey)
				if sendHeaders {
					cfg.ActorHeaderNames = map[string]string{
						"id":       aibheaders.ActorIDHeader,
						"username": aibheaders.ActorMetadataHeader("Username"),
					}
				}
				return provider.NewOpenAI(cfg)
			},
			fixture:   fixtures.OaiResponsesBlockingSimple,
			streaming: false,
		},
		{
			name: "anthropic/v1/messages",
			path: pathAnthropicMessages,
			createProviderFn: func(upstream *testutil.MockUpstream, sendHeaders bool) aibridge.Provider {
				cfg := anthropicCfg(upstream.URL, upstream.Client(), apiKey)
				if sendHeaders {
					cfg.ActorHeaderNames = map[string]string{
						"id":       aibheaders.ActorIDHeader,
						"username": aibheaders.ActorMetadataHeader("Username"),
					}
				}
				return aibridgetest.NewAnthropicProvider(t, cfg, nil)
			},
			fixture:   fixtures.AntSimple,
			streaming: true,
		},
		{
			name: "anthropic/v1/messages",
			path: pathAnthropicMessages,
			createProviderFn: func(upstream *testutil.MockUpstream, sendHeaders bool) aibridge.Provider {
				cfg := anthropicCfg(upstream.URL, upstream.Client(), apiKey)
				if sendHeaders {
					cfg.ActorHeaderNames = map[string]string{
						"id":       aibheaders.ActorIDHeader,
						"username": aibheaders.ActorMetadataHeader("Username"),
					}
				}
				return aibridgetest.NewAnthropicProvider(t, cfg, nil)
			},
			fixture:   fixtures.AntSimple,
			streaming: false,
		},
	}

	for _, tc := range cases {
		for _, mode := range []struct {
			send  bool
			proxy bool
		}{
			{send: true},
			{send: true, proxy: true},
			{send: false},
			{send: false, proxy: true},
		} {
			send := mode.send
			t.Run(fmt.Sprintf("%s/streaming=%v/send-headers=%v/proxy=%v", tc.name, tc.streaming, send, mode.proxy), func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

				metadataKey := "Username"
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL,
					withCustomProvider(tc.createProviderFn(upstream, send)),
					withActor(defaultActorUUID, actorUsername),
					withProxyMode(mode.proxy),
				)

				// Add the stream param to the request.
				reqBody, err := sjson.SetBytes(fix.Request(), "stream", tc.streaming)
				require.NoError(t, err)

				resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				// Drain the body so streaming responses complete without
				// a "connection reset" error in the mock upstream.
				_, err = io.ReadAll(resp.Body)
				require.NoError(t, err)

				received := upstream.ReceivedRequests()
				require.NotEmpty(t, received)
				receivedHeaders := received[0].Header

				// Verify that the actor headers were only received if intended.
				found := make(map[string][]string)
				for k, v := range receivedHeaders {
					k = strings.ToLower(k)
					if aibheaders.IsActorHeader(k) {
						found[k] = v
					}
				}

				if send {
					require.Equal(t, found[strings.ToLower(aibheaders.ActorIDHeader)], []string{defaultActorID})
					require.Equal(t, found[strings.ToLower(aibheaders.ActorMetadataHeader(metadataKey))], []string{actorUsername})
				} else {
					require.Empty(t, found)
				}
			})
		}
	}
}

// validBedrockSignature re-signs the wire request, including the final path,
// query and body. Ignore headers added in transit that the caller didn't sign.
func validBedrockSignature(r *http.Request, body []byte, service string) bool {
	auth := r.Header.Get("Authorization")
	signedHeaders := strings.Split(extractSigV4Field(auth, "SignedHeaders="), ";")
	verify := r.Clone(r.Context())
	for h := range verify.Header {
		if !slices.Contains(signedHeaders, strings.ToLower(h)) {
			verify.Header.Del(h)
		}
	}
	verify.ContentLength = int64(len(body))
	signingTime, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		return false
	}
	hash := sha256.Sum256(body)
	cfg := bedrockCfg("")
	creds := aws.Credentials{AccessKeyID: cfg.AccessKey, SecretAccessKey: cfg.AccessKeySecret}
	err = v4signer.NewSigner().SignHTTP(r.Context(), creds, verify, hex.EncodeToString(hash[:]), service, cfg.Region, signingTime)
	return err == nil && auth == verify.Header.Get("Authorization")
}

// extractSigV4Field extracts a named field from an AWS SigV4
// Authorization header value.
func extractSigV4Field(authHeader, prefix string) string {
	idx := strings.Index(authHeader, prefix)
	if idx == -1 {
		return ""
	}
	val := authHeader[idx+len(prefix):]
	if end := strings.IndexByte(val, ','); end != -1 {
		val = val[:end]
	}
	return strings.TrimSpace(val)
}

// TestTokenUsageRecordedWithoutMCPProxier asserts that an interception records
// token usage when no MCP server proxier is configured. Upstream reports usage
// independently of tool injection, and coderd/aibridged tolerates a nil
// proxier when proxier construction fails, so usage must not depend on one.
func TestTokenUsageRecordedWithoutMCPProxier(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                                      string
		fixture                                   []byte
		path                                      string
		expectedInputTokens, expectedOutputTokens int64
	}{
		{
			name:                 "openai responses",
			fixture:              fixtures.OaiResponsesStreamingSimple,
			path:                 pathOpenAIResponses,
			expectedInputTokens:  11,
			expectedOutputTokens: 18,
		},
		{
			name:                 "anthropic messages",
			fixture:              fixtures.AntSimple,
			path:                 pathAnthropicMessages,
			expectedInputTokens:  18,
			expectedOutputTokens: 241,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, func(c *bridgeConfig) {
				c.noMCPProxy = true
			})

			inputBefore := bridgeServer.Recorder.TotalInputTokens()
			outputBefore := bridgeServer.Recorder.TotalOutputTokens()

			reqBody, err := sjson.SetBytes(fix.Request(), "stream", true)
			require.NoError(t, err)
			resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, reqBody)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			_, err = io.ReadAll(resp.Body)
			require.NoError(t, err)

			require.NotEmpty(t, bridgeServer.Recorder.RecordedTokenUsages(), "token usage must be recorded without an MCP proxier")
			assert.EqualValues(t, tc.expectedInputTokens, bridgeServer.Recorder.TotalInputTokens()-inputBefore, "input tokens miscalculated")
			assert.EqualValues(t, tc.expectedOutputTokens, bridgeServer.Recorder.TotalOutputTokens()-outputBefore, "output tokens miscalculated")
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// writeBedrockEventStream writes each JSON event as an AWS binary event-stream
// "chunk" frame, matching the wire format the Bedrock InvokeModel streaming
// endpoint returns.
func writeBedrockEventStream(w http.ResponseWriter, events ...string) error {
	w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
	w.WriteHeader(http.StatusOK)

	encoder := eventstream.NewEncoder()
	for _, event := range events {
		payload, err := json.Marshal(map[string]string{
			"bytes": base64.StdEncoding.EncodeToString([]byte(event)),
		})
		if err != nil {
			return err
		}
		if err := encoder.Encode(w, eventstream.Message{
			Headers: eventstream.Headers{
				{Name: eventstreamapi.MessageTypeHeader, Value: eventstream.StringValue(eventstreamapi.EventMessageType)},
				{Name: eventstreamapi.EventTypeHeader, Value: eventstream.StringValue("chunk")},
				{Name: eventstreamapi.ContentTypeHeader, Value: eventstream.StringValue("application/json")},
			},
			Payload: payload,
		}); err != nil {
			return err
		}
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}

// TestStreamingAccumulateFailureOmitsContent asserts that the lines the
// streaming interceptors log when an upstream event cannot be accumulated carry
// no model output. They are logged whatever the structured logging setting.
func TestStreamingAccumulateFailureOmitsContent(t *testing.T) {
	t.Parallel()

	const outputCanary = "canary-output-3a7f1c58"

	// Each failing event carries outputCanary and cannot be accumulated: a
	// delta with no content block before it, and a chunk whose ID differs
	// from the first chunk's.
	const (
		messagesFailingEvent = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"` + outputCanary + `"}}`
		chatFailingChunk     = `{"id":"chatcmpl-2","object":"chat.completion.chunk","created":1,"model":"gpt-4.1","choices":[{"index":0,"delta":{"content":"` + outputCanary + `"},"finish_reason":null}]}`
	)

	cases := []struct {
		name        string
		path        string
		fixture     []byte
		stream      string
		wantMessage string
		// wantFields is the complete field set of the failure line. Any
		// other field fails the test, since the line is written whatever
		// the structured logging setting. A nil value only asserts the key.
		wantFields map[string]any
	}{
		{
			name:    "Messages",
			path:    pathAnthropicMessages,
			fixture: fixtures.AntSimple,
			stream: `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-0","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}}

event: content_block_delta
data: ` + messagesFailingEvent + `

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`,
			wantMessage: "failed to accumulate streaming events",
			wantFields: map[string]any{
				"msg_id":          "msg_1",
				"event_type":      "content_block_delta",
				"event_bytes":     float64(len(messagesFailingEvent)),
				"model":           "claude-sonnet-4-0",
				"error":           nil,
				"interception_id": nil,
				"credential_kind": nil,
			},
		},
		{
			name:    "ChatCompletions",
			path:    pathOpenAIChatCompletions,
			fixture: fixtures.OaiChatSimple,
			stream: `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4.1","choices":[{"index":0,"delta":{"role":"assistant","content":"hello"},"finish_reason":null}]}

data: ` + chatFailingChunk + `

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`,
			wantMessage: "failed to accumulate chunk",
			wantFields: map[string]any{
				"chunk_id":        "chatcmpl-2",
				"chunk_bytes":     float64(len(chatFailingChunk)),
				"interception_id": nil,
				"credential_kind": nil,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			upstream := testutil.NewMockUpstream(ctx, t, testutil.UpstreamResponse{Streaming: []byte(tc.stream)})
			logs := codertestutil.NewWaitBuffer()
			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withLogSink(logs))

			reqBody, err := sjson.SetBytes(fixtures.Parse(t, tc.fixture).Request(), "stream", true)
			require.NoError(t, err)
			resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, reqBody)
			require.NoError(t, err)
			_, err = io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			bridgeServer.awaitRecordings(t)

			out := logs.String()
			require.NotContains(t, out, outputCanary, "model output reached the log output")

			var found bool
			for _, raw := range strings.Split(strings.TrimSpace(out), "\n") {
				var line struct {
					Message string         `json:"msg"`
					Fields  map[string]any `json:"fields"`
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &line))
				if line.Message != tc.wantMessage {
					continue
				}
				found = true
				require.ElementsMatch(t, slices.Collect(maps.Keys(tc.wantFields)), slices.Collect(maps.Keys(line.Fields)),
					"failure line fields changed: this line is written whatever the structured logging setting, so a new field must not carry model output")
				for key, want := range tc.wantFields {
					if want != nil {
						require.Equal(t, want, line.Fields[key], "field %q", key)
					}
				}
			}
			require.True(t, found, "no %q line logged", tc.wantMessage)
		})
	}
}
