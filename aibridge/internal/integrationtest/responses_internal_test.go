package integrationtest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/openai/openai-go/v3/responses"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"

	aibclient "github.com/coder/coder/v2/aibridge/client"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/fixtures"
	"github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/aibridge/provider"
	"github.com/coder/coder/v2/aibridge/recorder"
)

type keyVal struct {
	key string
	val any
}

type responsesTestMode struct {
	suffix string
	proxy  bool
}

var responsesAllModes = []responsesTestMode{{}, {suffix: "_proxy", proxy: true}}

func TestResponsesOutputMatchesUpstream(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                 string
		fixture              []byte
		streaming            bool
		expectModel          string
		expectPromptRecorded string
		expectErrorContains  string
		expectToolRecorded   *recorder.ToolUsageRecord
		expectTokenUsage     *recorder.TokenUsageRecord
		// expectCorrelatingToolCallID is the call_id of the tool result that
		// links this interception to the one that issued the tool call.
		expectCorrelatingToolCallID *string
		userAgent                   string
		expectedClient              aibclient.Type
	}{
		{
			name:                 "blocking_simple",
			fixture:              fixtures.OaiResponsesBlockingSimple,
			expectModel:          "gpt-4o-mini",
			expectPromptRecorded: "tell me a joke",
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0388c79043df3e3400695f9f83cd6481959062cec6830d8d51",
				ProviderModel: "gpt-4o-mini-2024-07-18",
				Input:         11,
				Output:        18,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     29,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			userAgent:      "claude-cli/2.0.67 (external, cli)",
			expectedClient: aibclient.ClaudeCode,
		},
		{
			name:                 "blocking_builtin_tool",
			fixture:              fixtures.OaiResponsesBlockingSingleBuiltinTool,
			expectModel:          "gpt-4.1",
			expectPromptRecorded: "Is 3 + 5 a prime number? Use the add function to calculate the sum.",
			expectToolRecorded: &recorder.ToolUsageRecord{
				MsgID:      "resp_0da6045a8b68fa5200695fa23dcc2c81a19c849f627abf8a31",
				Tool:       "add",
				ToolCallID: "call_CJSaa2u51JG996575oVljuNq",
				ItemID:     "fc_0da6045a8b68fa5200695fa23e198081a19bf68887d47ae93d",
				Args:       map[string]any{"a": float64(3), "b": float64(5)},
				Injected:   false,
			},
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0da6045a8b68fa5200695fa23dcc2c81a19c849f627abf8a31",
				ProviderModel: "gpt-4.1-2025-04-14",
				Input:         58,
				Output:        18,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     76,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "blocking_cached_input_tokens",
			fixture:              fixtures.OaiResponsesBlockingCachedInputTokens,
			expectModel:          "gpt-4.1",
			expectPromptRecorded: "This was a large input...",
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:                 "resp_0cd5d6b8310055d600696a1776b42c81a199fbb02248a8bfa0",
				ProviderModel:         "gpt-4.1-2025-04-14",
				Input:                 114, // 12033 input - 11904 cached - 15 cache write
				Output:                44,
				CacheReadInputTokens:  11904,
				CacheWriteInputTokens: 15,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     12077,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "blocking_custom_tool",
			fixture:              fixtures.OaiResponsesBlockingCustomTool,
			expectModel:          "gpt-5",
			expectPromptRecorded: "Use the code_exec tool to print hello world to the console.",
			expectToolRecorded: &recorder.ToolUsageRecord{
				MsgID:      "resp_09c614364030cdf000696942589da081a0af07f5859acb7308",
				Tool:       "code_exec",
				ToolCallID: "call_haf8njtwrVZ1754Gm6fjAtuA",
				ItemID:     "ctc_09c614364030cdf0006969425bf33481a09cc0f9522af2d980",
				Args:       "print(\"hello world\")",
				Injected:   false,
			},
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_09c614364030cdf000696942589da081a0af07f5859acb7308",
				ProviderModel: "gpt-5-2025-08-07",
				Input:         64,
				Output:        148,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 128,
					"total_tokens":     212,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			// Follow-up turn carrying a custom_tool_call_output must be
			// correlated to the custom_tool_call recorded in the prior turn.
			name:                        "blocking_custom_tool_result",
			fixture:                     fixtures.OaiResponsesBlockingCustomToolResult,
			expectModel:                 "gpt-5",
			expectCorrelatingToolCallID: new("call_haf8njtwrVZ1754Gm6fjAtuA"),
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_09c614364030cdf00069694260a1b281a0b3c2d1e0f9a8b7c6",
				ProviderModel: "gpt-5-2025-08-07",
				Input:         112,
				Output:        14,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     126,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			// web_search_call is a hosted tool executed server-side by the
			// provider. It carries an item id but no call_id, so the recorded
			// ToolCallID must be empty and the ItemID must be the output item's
			// id.
			name:                 "blocking_web_search",
			fixture:              fixtures.OaiResponsesBlockingWebSearch,
			expectModel:          "gpt-5.4",
			expectPromptRecorded: "Search the web for the Example domain.",
			expectToolRecorded: &recorder.ToolUsageRecord{
				MsgID:      "resp_0b8f5f61bf0dee5f016a43ac7294d8819ca794d13e1744ac2b",
				Tool:       "web_search_call",
				ToolCallID: "",
				ItemID:     "ws_0b8f5f61bf0dee5f016a43ac7947bc819c945bff3bf2bcdbc9",
				Injected:   false,
			},
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0b8f5f61bf0dee5f016a43ac7294d8819ca794d13e1744ac2b",
				ProviderModel: "gpt-5.4",
				Input:         50,
				Output:        30,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     80,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "blocking_conversation",
			fixture:              fixtures.OaiResponsesBlockingConversation,
			expectModel:          "gpt-4o-mini",
			expectPromptRecorded: "explain why this is funny.",
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0c9f1f0524a858fa00695fa15fc5a081958f4304aafd3bdec2",
				ProviderModel: "gpt-4o-mini-2024-07-18",
				Input:         48,
				Output:        116,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     164,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "blocking_prev_response_id",
			fixture:              fixtures.OaiResponsesBlockingPrevResponseID,
			expectModel:          "gpt-4o-mini",
			expectPromptRecorded: "explain why this is funny.",
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0388c79043df3e3400695f9f86cfa08195af1f015c60117a83",
				ProviderModel: "gpt-4o-mini-2024-07-18",
				Input:         43,
				Output:        129,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     172,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "streaming_simple",
			fixture:              fixtures.OaiResponsesStreamingSimple,
			streaming:            true,
			expectModel:          "gpt-4o-mini",
			expectPromptRecorded: "tell me a joke",
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0f9c4b2f224d858000695fa062bf048197a680f357bbb09000",
				ProviderModel: "gpt-4o-mini-2024-07-18",
				Input:         11,
				Output:        18,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     29,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			userAgent:      "Zed/0.219.4+stable.119.abc123 (macos; aarch64)",
			expectedClient: aibclient.Zed,
		},
		{
			name:                 "streaming_codex",
			fixture:              fixtures.OaiResponsesStreamingCodex,
			streaming:            true,
			expectModel:          "gpt-5-codex",
			expectPromptRecorded: "hello",
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0e172b76542a9100016964f7e63d888191a2a28cb2ba0ab6d3",
				ProviderModel: "gpt-5-codex",
				Input:         4006,
				Output:        13,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     4019,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			userAgent:      "codex_cli_rs/0.87.0 (Mac OS 26.2.0; arm64)",
			expectedClient: aibclient.Codex,
		},
		{
			name:                 "streaming_builtin_tool",
			fixture:              fixtures.OaiResponsesStreamingBuiltinTool,
			streaming:            true,
			expectModel:          "gpt-4.1",
			expectPromptRecorded: "Is 3 + 5 a prime number? Use the add function to calculate the sum.",
			expectToolRecorded: &recorder.ToolUsageRecord{
				MsgID:      "resp_0c3fb28cfcf463a500695fa2f0239481a095ec6ce3dfe4d458",
				Tool:       "add",
				ToolCallID: "call_7VaiUXZYuuuwWwviCrckxq6t",
				ItemID:     "fc_0c3fb28cfcf463a500695fa2f0b0a881a0890103ba88b0628e",
				Args:       map[string]any{"a": float64(3), "b": float64(5)},
				Injected:   false,
			},
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0c3fb28cfcf463a500695fa2f0239481a095ec6ce3dfe4d458",
				ProviderModel: "gpt-4.1-2025-04-14",
				Input:         58,
				Output:        18,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     76,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "streaming_cached_tokens",
			fixture:              fixtures.OaiResponsesStreamingCachedInputTokens,
			streaming:            true,
			expectModel:          "gpt-5.2-codex",
			expectPromptRecorded: "Test cached input tokens.",
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:                 "resp_05080461b406f3f501696a1409d34c8195a40ff4b092145c35",
				ProviderModel:         "gpt-5.2-codex",
				Input:                 1135, // 16909 input - 15744 cached - 30 cache write
				Output:                54,
				CacheReadInputTokens:  15744,
				CacheWriteInputTokens: 30,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     16963,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "streaming_custom_tool",
			fixture:              fixtures.OaiResponsesStreamingCustomTool,
			streaming:            true,
			expectModel:          "gpt-5",
			expectPromptRecorded: "Use the code_exec tool to print hello world to the console.",
			expectToolRecorded: &recorder.ToolUsageRecord{
				MsgID:      "resp_0c26996bc41c2a0500696942e83634819fb71b2b8ff8a4a76c",
				Tool:       "code_exec",
				ToolCallID: "call_2gSnF58IEhXLwlbnqbm5XKMd",
				ItemID:     "ctc_0c26996bc41c2a0500696942ee6db8819fa6e841317eecbfb2",
				Args:       "print(\"hello world\")",
				Injected:   false,
			},
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0c26996bc41c2a0500696942e83634819fb71b2b8ff8a4a76c",
				ProviderModel: "gpt-5-2025-08-07",
				Input:         64,
				Output:        340,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 320,
					"total_tokens":     404,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			// Follow-up turn carrying a custom_tool_call_output must be
			// correlated to the custom_tool_call recorded in the prior turn.
			name:                        "streaming_custom_tool_result",
			fixture:                     fixtures.OaiResponsesStreamingCustomToolResult,
			streaming:                   true,
			expectModel:                 "gpt-5",
			expectCorrelatingToolCallID: new("call_2gSnF58IEhXLwlbnqbm5XKMd"),
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0c26996bc41c2a0500696942f1a2b3819fc4d5e6f7a8b9c0d1",
				ProviderModel: "gpt-5-2025-08-07",
				Input:         112,
				Output:        14,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     126,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			// web_search_call is a hosted tool executed server-side by the
			// provider. It carries an item id but no call_id, so the recorded
			// ToolCallID must be empty and the ItemID must be the output item's
			// id.
			name:                 "streaming_web_search",
			fixture:              fixtures.OaiResponsesStreamingWebSearch,
			streaming:            true,
			expectModel:          "gpt-5.4",
			expectPromptRecorded: "Search the web for the Example domain.",
			expectToolRecorded: &recorder.ToolUsageRecord{
				MsgID:      "resp_0b8f5f61bf0dee5f016a43ac7294d8819ca794d13e1744ac2b",
				Tool:       "web_search_call",
				ToolCallID: "",
				ItemID:     "ws_0b8f5f61bf0dee5f016a43ac7947bc819c945bff3bf2bcdbc9",
				Injected:   false,
			},
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0b8f5f61bf0dee5f016a43ac7294d8819ca794d13e1744ac2b",
				ProviderModel: "gpt-5.4",
				Input:         50,
				Output:        30,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     80,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "streaming_conversation",
			fixture:              fixtures.OaiResponsesStreamingConversation,
			expectErrorContains:  "Conversation with id 'conv_695fa1132770819795d013275c77e8380108ce40c6fb22bd' not found.",
			streaming:            true,
			expectModel:          "gpt-4o-mini",
			expectPromptRecorded: "explain why this is funny.",
			expectedClient:       aibclient.Unknown,
		},
		{
			name:                 "streaming_prev_response_id",
			fixture:              fixtures.OaiResponsesStreamingPrevResponseID,
			streaming:            true,
			expectModel:          "gpt-4o-mini",
			expectPromptRecorded: "explain why this is funny.",
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_0f9c4b2f224d858000695fa0649b8c8197b38914b15a7add0e",
				ProviderModel: "gpt-4o-mini-2024-07-18",
				Input:         43,
				Output:        182,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     225,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "stream_error",
			fixture:              fixtures.OaiResponsesStreamingStreamError,
			streaming:            true,
			expectModel:          "gpt-6.7",
			expectPromptRecorded: "hello_stream_error",
			expectErrorContains:  "Something went wrong",
			expectedClient:       aibclient.Unknown,
		},
		{
			name:                 "stream_failure",
			fixture:              fixtures.OaiResponsesStreamingStreamFailure,
			streaming:            true,
			expectModel:          "gpt-6.7",
			expectPromptRecorded: "hello_stream_failure",
			expectErrorContains:  "The model failed to generate a response.",
			expectedClient:       aibclient.Unknown,
		},

		// Original status code and body is kept even with wrong json format
		{
			name:           "blocking_wrong_format",
			fixture:        fixtures.OaiResponsesBlockingWrongResponseFormat,
			expectModel:    "gpt-6.7",
			expectedClient: aibclient.Unknown,
		},
		{
			name:                 "streaming_wrong_format",
			fixture:              fixtures.OaiResponsesStreamingWrongResponseFormat,
			streaming:            true,
			expectModel:          "gpt-6.7",
			expectPromptRecorded: "hello_wrong_format",
			expectedClient:       aibclient.Unknown,
			expectTokenUsage: &recorder.TokenUsageRecord{
				MsgID:         "resp_123",
				ProviderModel: "gpt-4o-mini-2024-07-18",
				Input:         11,
				Output:        18,
				ExtraTokenTypes: map[string]int64{
					"output_reasoning": 0,
					"total_tokens":     29,
				},
				Metadata: recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
			},
		},
	}

	for _, tc := range tests {
		for _, mode := range responsesAllModes {
			t.Run(tc.name+mode.suffix, func(t *testing.T) {
				t.Parallel()
				proxy := mode.proxy

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(proxy))

				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIResponses, fix.Request(), http.Header{"User-Agent": {tc.userAgent}})
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				got, err := io.ReadAll(resp.Body)

				require.NoError(t, err)
				if tc.streaming {
					require.Equal(t, string(fix.Streaming()), string(got))
				} else {
					require.Equal(t, string(fix.NonStreaming()), string(got))
				}
				bridgeServer.awaitRecordings(t)

				interceptions := bridgeServer.Recorder.RecordedInterceptions()
				require.Len(t, interceptions, 1)
				intc := interceptions[0]
				require.Equal(t, intc.InitiatorID, defaultActorID)
				require.Equal(t, intc.Provider, config.ProviderOpenAI)
				require.Equal(t, intc.Model, tc.expectModel)
				require.Equal(t, tc.userAgent, intc.UserAgent)
				require.Equal(t, string(tc.expectedClient), intc.Client)
				require.Equal(t, tc.expectCorrelatingToolCallID, intc.CorrelatingToolCallID)
				if proxy {
					end := bridgeServer.Recorder.RecordedInterceptionEnd(intc.ID)
					require.NotNil(t, end)
					if tc.expectErrorContains != "" {
						require.Contains(t, end.ErrorMessage, tc.expectErrorContains)
					} else {
						require.Empty(t, end.ErrorMessage)
					}
				}

				recordedPrompts := bridgeServer.Recorder.RecordedPromptUsages()
				if tc.expectPromptRecorded != "" {
					require.Len(t, recordedPrompts, 1)
					promptEq := func(pur *recorder.PromptUsageRecord) bool { return pur.Prompt == tc.expectPromptRecorded }
					require.Truef(t, slices.ContainsFunc(recordedPrompts, promptEq), "promnt not found, got: %v, want: %v", recordedPrompts, tc.expectPromptRecorded)
				} else {
					require.Empty(t, recordedPrompts)
				}

				recordedTools := bridgeServer.Recorder.RecordedToolUsages()
				if tc.expectToolRecorded != nil {
					require.Len(t, recordedTools, 1)
					recordedTools[0].InterceptionID = tc.expectToolRecorded.InterceptionID // ignore interception id (interception id is not constant and response doesn't contain it)
					recordedTools[0].CreatedAt = tc.expectToolRecorded.CreatedAt           // ignore time
					// Proxy mode preserves function arguments as raw JSON.
					if args, ok := recordedTools[0].Args.(json.RawMessage); ok {
						var decoded any
						require.NoError(t, json.Unmarshal(args, &decoded))
						recordedTools[0].Args = decoded
					}
					require.Equal(t, tc.expectToolRecorded, recordedTools[0])
				} else {
					require.Empty(t, recordedTools)
				}

				recordedTokens := bridgeServer.Recorder.RecordedTokenUsages()
				if tc.expectTokenUsage != nil {
					require.Len(t, recordedTokens, 1)
					recordedTokens[0].InterceptionID = tc.expectTokenUsage.InterceptionID // ignore interception id
					recordedTokens[0].CreatedAt = tc.expectTokenUsage.CreatedAt           // ignore time
					require.Equal(t, tc.expectTokenUsage, recordedTokens[0])
				} else {
					require.Empty(t, recordedTokens)
				}
			})
		}
	}
}

func TestResponsesReasoningModeForwarded(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		mode string
	}{
		{name: "default"},
		{name: "standard", mode: "standard"},
		{name: "pro", mode: "pro"},
	} {
		for i, streaming := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/streaming=%v", tc.name, streaming), func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)
				fix := fixtures.Parse(t, [2][]byte{fixtures.OaiResponsesBlockingSimple, fixtures.OaiResponsesStreamingSimple}[i])
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))
				bridge := newBridgeTestServer(ctx, t, upstream.URL, withMCP(setupMCPForTest(t, defaultTracer)))

				reasoning := map[string]any{"effort": "high", "summary": "detailed"}
				if tc.mode != "" {
					reasoning["mode"] = tc.mode
				}
				reqBody, err := json.Marshal(map[string]any{
					"model":               "gpt-5.5",
					"input":               "tell me a joke",
					"stream":              streaming,
					"reasoning":           reasoning,
					"service_tier":        "priority",
					"parallel_tool_calls": true,
				})
				require.NoError(t, err)

				resp, err := bridge.makeRequest(t, http.MethodPost, pathOpenAIResponses, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				_, err = io.Copy(io.Discard, resp.Body)
				require.NoError(t, err)

				received := upstream.ReceivedRequests()
				require.Len(t, received, 1)
				assert.Equal(t, http.MethodPost, received[0].Method)
				assert.Equal(t, "/responses", received[0].Path)
				var body map[string]any
				require.NoError(t, json.Unmarshal(received[0].Body, &body))
				assert.Equal(t, reasoning, body["reasoning"])
				assert.Equal(t, "gpt-5.5", body["model"])
				assert.Equal(t, "priority", body["service_tier"])
				assert.Equal(t, streaming, body["stream"])
				assert.Equal(t, false, body["parallel_tool_calls"])
				assert.NotEmpty(t, body["tools"])
			})
		}
	}
}

func TestResponsesBackgroundModeForbidden(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		streaming bool
	}{
		{
			name:      "blocking",
			streaming: false,
		},
		{
			name:      "streaming",
			streaming: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			// request with Background mode should be rejected before it reaches upstream
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected request to upstream: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(upstream.Close)

			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL)

			// Create a request with background mode enabled
			reqBytes := responsesRequestBytes(t, tc.streaming, keyVal{"background", true})
			resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIResponses, reqBytes)
			require.NoError(t, err)
			defer resp.Body.Close()

			require.Equal(t, "application/json", resp.Header.Get("Content-Type"))
			require.Equal(t, http.StatusNotImplemented, resp.StatusCode)

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			requireResponsesError(t, http.StatusNotImplemented, "background requests are currently not supported by AI Gateway", body)
		})
	}
}

// The default bridge test server carries an MCP proxy manager with no tools,
// like a deployment where no user has injectable MCP tools. Events must still
// reach the client while upstream is mid-stream instead of being buffered
// until the response completes.
func TestResponsesStreamingRelaysWithoutInjectedTools(t *testing.T) {
	t.Parallel()

	fix := fixtures.Parse(t, fixtures.OaiResponsesStreamingSimple)
	lf := bytes.ReplaceAll(fix.Streaming(), []byte("\r\n"), []byte("\n"))
	crlf := bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n"))

	// SSE allows LF and CRLF line endings, so the relay is exercised with
	// both forms of the fixture stream.
	for _, tc := range []struct {
		name   string
		stream []byte
	}{
		{name: "LF", stream: lf},
		{name: "CRLF", stream: crlf},
	} {
		for _, mode := range responsesAllModes {
			t.Run(tc.name+mode.suffix, func(t *testing.T) {
				t.Parallel()
				proxy := mode.proxy

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				events := splitSSEEvents(tc.stream)
				require.Greater(t, len(events), 2)
				head := bytes.Join(events[:2], nil)
				tail := bytes.Join(events[2:], nil)

				release := make(chan struct{})
				var releaseOnce sync.Once
				releaseUpstream := func() { releaseOnce.Do(func() { close(release) }) }

				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(head)
					w.(http.Flusher).Flush()
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					_, _ = w.Write(tail)
				}))
				t.Cleanup(upstream.Close)
				t.Cleanup(releaseUpstream)

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(proxy))

				// Bound the wait with ctx: a buffered bridge never sends headers while
				// upstream is held back.
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, bridgeServer.URL+pathOpenAIResponses, bytes.NewReader(fix.Request()))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				resp, err := bridgeServer.Client().Do(req)
				require.NoError(t, err, "bridge did not relay headers while upstream was mid-stream")
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))

				got := make([]byte, len(head))
				_, err = io.ReadFull(resp.Body, got)
				require.NoError(t, err)
				require.Equal(t, string(head), string(got))

				releaseUpstream()
				rest, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.Equal(t, string(tc.stream), string(got)+string(rest))
			})
		}
	}
}

// splitSSEEvents splits an SSE stream after each blank line, accepting LF and
// CRLF line endings. Each event keeps its original bytes, so joining the
// events reproduces the input exactly.
func splitSSEEvents(stream []byte) [][]byte {
	var events [][]byte
	start, offset := 0, 0
	for _, line := range bytes.SplitAfter(stream, []byte("\n")) {
		offset += len(line)
		if len(line) > 0 && len(bytes.TrimRight(line, "\r\n")) == 0 {
			events = append(events, stream[start:offset])
			start = offset
		}
	}
	if start < len(stream) {
		events = append(events, stream[start:])
	}
	return events
}

// Upstream accepts the stream but drops the connection before a complete
// event arrives, so nothing has been relayed when the body read fails. The
// client must get an explicit error instead of an empty 200.
func TestResponsesStreamingUpstreamReadFailure(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
	t.Cleanup(cancel)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(upstream.Close)

	bridgeServer := newBridgeTestServer(ctx, t, upstream.URL)

	resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIResponses, responsesRequestBytes(t, true))
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, http.StatusBadGateway, resp.StatusCode)
	require.Equal(t, "application/json", resp.Header.Get("Content-Type"))
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	requireResponsesError(t, http.StatusBadGateway, "failed to read response body", body)
}

func TestResponsesParallelToolsOverwritten(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name              string
		fixture           [2][]byte // [blocking, streaming] fixture pair.
		withInjectedTools bool
		initialSetting    *bool
		expectedSetting   *bool // nil = field should not be present, non-nil = expected value.
	}{
		// With injected tools and builtin tools: parallel_tool_calls should be forced false.
		{
			name:              "with injected and builtin tools: parallel_tool_calls true",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSingleBuiltinTool, fixtures.OaiResponsesStreamingBuiltinTool},
			withInjectedTools: true,
			initialSetting:    new(true),
			expectedSetting:   new(false),
		},
		{
			name:              "with injected and builtin tools: parallel_tool_calls false",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSingleBuiltinTool, fixtures.OaiResponsesStreamingBuiltinTool},
			withInjectedTools: true,
			initialSetting:    new(false),
			expectedSetting:   new(false),
		},
		{
			name:              "with injected and builtin tools: parallel_tool_calls unset",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSingleBuiltinTool, fixtures.OaiResponsesStreamingBuiltinTool},
			withInjectedTools: true,
			initialSetting:    nil,
			expectedSetting:   new(false),
		},
		// With injected tools but without builtin tools: parallel_tool_calls should be forced false.
		{
			name:              "with injected tools only: parallel_tool_calls true",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSimple, fixtures.OaiResponsesStreamingSimple},
			withInjectedTools: true,
			initialSetting:    new(true),
			expectedSetting:   new(false),
		},
		{
			name:              "with injected tools only: parallel_tool_calls false",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSimple, fixtures.OaiResponsesStreamingSimple},
			withInjectedTools: true,
			initialSetting:    new(false),
			expectedSetting:   new(false),
		},
		{
			name:              "with injected tools only: parallel_tool_calls unset",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSimple, fixtures.OaiResponsesStreamingSimple},
			withInjectedTools: true,
			initialSetting:    nil,
			expectedSetting:   new(false),
		},
		// With builtin tools but without injected tools: parallel_tool_calls should be preserved.
		{
			name:              "with builtin tools only: parallel_tool_calls true",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSingleBuiltinTool, fixtures.OaiResponsesStreamingBuiltinTool},
			withInjectedTools: false,
			initialSetting:    new(true),
			expectedSetting:   new(true),
		},
		{
			name:              "with builtin tools only: parallel_tool_calls false",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSingleBuiltinTool, fixtures.OaiResponsesStreamingBuiltinTool},
			withInjectedTools: false,
			initialSetting:    new(false),
			expectedSetting:   new(false),
		},
		{
			name:              "with builtin tools only: parallel_tool_calls unset",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSingleBuiltinTool, fixtures.OaiResponsesStreamingBuiltinTool},
			withInjectedTools: false,
			initialSetting:    nil,
			expectedSetting:   nil,
		},
		// Without any tools: nothing is modified.
		{
			name:              "no tools: parallel_tool_calls true",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSimple, fixtures.OaiResponsesStreamingSimple},
			withInjectedTools: false,
			initialSetting:    new(true),
			expectedSetting:   new(true),
		},
		{
			name:              "no tools: parallel_tool_calls false",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSimple, fixtures.OaiResponsesStreamingSimple},
			withInjectedTools: false,
			initialSetting:    new(false),
			expectedSetting:   new(false),
		},
		{
			name:              "no tools: parallel_tool_calls unset",
			fixture:           [2][]byte{fixtures.OaiResponsesBlockingSimple, fixtures.OaiResponsesStreamingSimple},
			withInjectedTools: false,
			initialSetting:    nil,
			expectedSetting:   nil,
		},
	}

	for _, tc := range cases {
		for i, streaming := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/streaming=%v", tc.name, streaming), func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture[i])
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

				var opts []bridgeOption
				if tc.withInjectedTools {
					opts = append(opts, withMCP(setupMCPForTest(t, defaultTracer)))
				}
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, opts...)

				var (
					reqBody = fix.Request()
					err     error
				)
				if tc.initialSetting != nil {
					reqBody, err = sjson.SetBytes(reqBody, "parallel_tool_calls", *tc.initialSetting)
					require.NoError(t, err)
				}

				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIResponses, reqBody)
				require.NoError(t, err)
				defer resp.Body.Close()
				_, err = io.ReadAll(resp.Body)
				require.NoError(t, err)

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

func TestClientAndConnectionError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		addr        string
		streaming   bool
		errContains string
	}{
		{
			name:        "blocking_connection_refused",
			addr:        startRejectingListener(t),
			streaming:   false,
			errContains: `connection reset by peer|forcibly closed`, // RST error message differs between Linux/macOS|Windows.
		},
		{
			name:        "streaming_connection_refused",
			addr:        startRejectingListener(t),
			streaming:   true,
			errContains: `connection reset by peer|forcibly closed`, // RST error message differs between Linux/macOS|Windows.
		},
		{
			name:        "blocking_bad_url",
			addr:        "not_url",
			streaming:   false,
			errContains: "unsupported protocol scheme",
		},
		{
			name:        "streaming_bad_url",
			addr:        "not_url",
			streaming:   true,
			errContains: "unsupported protocol scheme",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			// tc.addr may be an intentionally invalid URL; use withCustomProvider.
			cfg := openAICfg(tc.addr, testutil.NewHTTPClient(t), apiKey)
			bridgeServer := newBridgeTestServer(ctx, t, tc.addr, withCustomProvider(provider.NewOpenAI(cfg)))

			reqBytes := responsesRequestBytes(t, tc.streaming)
			resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIResponses, reqBytes)
			require.NoError(t, err)
			defer resp.Body.Close()

			require.Equal(t, "application/json", resp.Header.Get("Content-Type"))
			require.Equal(t, http.StatusInternalServerError, resp.StatusCode)

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			requireResponsesError(t, http.StatusInternalServerError, tc.errContains, body)
			require.Empty(t, bridgeServer.Recorder.RecordedPromptUsages())
		})
	}
}

func TestUpstreamError(t *testing.T) {
	t.Parallel()

	responsesError := `{"error":{"message":"Something went wrong","type":"invalid_request_error","param":null,"code":"invalid_request"}}`
	nonResponsesError := `plain text error`

	tests := []struct {
		name        string
		streaming   bool
		statusCode  int
		contentType string
		body        string
		wantType    recorder.ErrorType
		wantMessage string
	}{
		{
			name:        "blocking_failed_response",
			statusCode:  http.StatusOK,
			contentType: "application/json",
			body:        `{"id":"resp_1","object":"response","status":"failed","error":{"code":"server_error","message":"Model failed"},"output":[]}`,
			wantType:    recorder.ErrorTypeServerError,
			wantMessage: "Model failed",
		},
		{
			name:        "blocking_responses_error",
			streaming:   false,
			statusCode:  http.StatusBadRequest,
			contentType: "application/json",
			body:        responsesError,
			wantType:    recorder.ErrorTypeBadRequest,
			wantMessage: "Something went wrong",
		},
		{
			name:        "streaming_responses_error",
			streaming:   true,
			statusCode:  http.StatusBadRequest,
			contentType: "application/json",
			body:        responsesError,
			wantType:    recorder.ErrorTypeBadRequest,
			wantMessage: "Something went wrong",
		},
		{
			name:        "blocking_non_responses_error",
			streaming:   false,
			statusCode:  http.StatusBadGateway,
			contentType: "text/plain",
			body:        nonResponsesError,
			wantType:    recorder.ErrorTypeServerError,
			wantMessage: nonResponsesError,
		},
		{
			name:        "streaming_non_responses_error",
			streaming:   true,
			statusCode:  http.StatusBadGateway,
			contentType: "text/plain",
			body:        nonResponsesError,
			wantType:    recorder.ErrorTypeServerError,
			wantMessage: nonResponsesError,
		},
	}

	for _, tc := range tests {
		for _, mode := range responsesAllModes {
			t.Run(tc.name+mode.suffix, func(t *testing.T) {
				t.Parallel()
				proxy := mode.proxy

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", tc.contentType)
					w.WriteHeader(tc.statusCode)
					_, err := w.Write([]byte(tc.body))
					require.NoError(t, err)
				}))
				t.Cleanup(upstream.Close)

				cfg := openAICfg(upstream.URL, upstream.Client(), apiKey)
				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withCustomProvider(provider.NewOpenAI(cfg)), withProxyMode(proxy))

				reqBytes := responsesRequestBytes(t, tc.streaming)
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIResponses, reqBytes)
				require.NoError(t, err)
				defer resp.Body.Close()

				require.Equal(t, tc.statusCode, resp.StatusCode)
				require.Equal(t, tc.contentType, resp.Header.Get("Content-Type"))

				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.Equal(t, tc.body, string(body))

				// Interception mode records SDK errors, which have different
				// messages and do not cover failures inside HTTP 200 responses.
				if proxy {
					bridgeServer.awaitRecordings(t)
					starts := bridgeServer.Recorder.RecordedInterceptions()
					require.Len(t, starts, 1)
					end := bridgeServer.Recorder.RecordedInterceptionEnd(starts[0].ID)
					require.NotNil(t, end)
					require.Equal(t, tc.wantType, end.ErrorType)
					require.Equal(t, tc.wantMessage, end.ErrorMessage)
				}
			})
		}
	}
}

// TestResponsesInjectedTool tests that injected MCP tool calls trigger the inner agentic loop,
// invoke the tool via MCP, and send the result back to the model.
func TestResponsesInjectedTool(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		fixture           []byte
		streaming         bool
		mcpToolName       string
		expectToolArgs    map[string]any
		expectToolError   string // If non-empty, MCP tool returns this error.
		expectPrompt      string
		expectTokenUsages []*recorder.TokenUsageRecord
		expectClientUsage responses.ResponseUsage
	}{
		{
			name:        "blocking_success",
			fixture:     fixtures.OaiResponsesBlockingSingleInjectedTool,
			mcpToolName: "coder_template_version_parameters",
			expectToolArgs: map[string]any{
				"template_version_id": "aa4e30e4-a086-4df6-a364-1343f1458104",
			},
			expectPrompt: "list the template params for version aa4e30e4-a086-4df6-a364-1343f1458104",
			expectTokenUsages: []*recorder.TokenUsageRecord{
				{
					MsgID:                 "resp_012db006225b0ec700696b5de8a01481a28182ea6885448f93",
					ProviderModel:         "gpt-5.2-2025-12-11",
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
					Input:                 220, // 6371 input - 6144 cached - 7 cache write
					Output:                75,
					CacheReadInputTokens:  6144,
					CacheWriteInputTokens: 7,
					ExtraTokenTypes: map[string]int64{
						"output_reasoning": 25,
						"total_tokens":     6446,
					},
				},
				{
					MsgID:                 "resp_012db006225b0ec700696b5dec1d4c81a2a6a416e31af39b90",
					ProviderModel:         "gpt-5.2-2025-12-11",
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
					Input:                 601, // 6756 input - 6144 cached - 11 cache write
					Output:                231,
					CacheReadInputTokens:  6144,
					CacheWriteInputTokens: 11,
					ExtraTokenTypes: map[string]int64{
						"output_reasoning": 43,
						"total_tokens":     6987,
					},
				},
			},
			expectClientUsage: responses.ResponseUsage{
				InputTokens:  13127,
				OutputTokens: 306,
				TotalTokens:  13433,
				InputTokensDetails: responses.ResponseUsageInputTokensDetails{
					CachedTokens:     12288,
					CacheWriteTokens: 18,
				},
				OutputTokensDetails: responses.ResponseUsageOutputTokensDetails{
					ReasoningTokens: 68,
				},
			},
		},
		{
			name:        "blocking_tool_error",
			fixture:     fixtures.OaiResponsesBlockingSingleInjectedToolError,
			mcpToolName: "coder_delete_template",
			expectToolArgs: map[string]any{
				"template_id": "03cb4fdd-8109-4a22-8e22-bb4975171395",
			},
			expectPrompt:    "delete the template with ID 03cb4fdd-8109-4a22-8e22-bb4975171395, don't ask for confirmation",
			expectToolError: "500 Internal error deleting template: unauthorized: rbac: forbidden",
			expectTokenUsages: []*recorder.TokenUsageRecord{
				{
					MsgID:                 "resp_06e2afba24b6b2ad00696b774d1df0819eaf1ec802bc8a2ca9",
					ProviderModel:         "gpt-5.2-2025-12-11",
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
					Input:                 228, // 6377 input - 6144 cached - 5 cache write
					Output:                119,
					CacheReadInputTokens:  6144,
					CacheWriteInputTokens: 5,
					ExtraTokenTypes: map[string]int64{
						"output_reasoning": 70,
						"total_tokens":     6496,
					},
				},
				{
					MsgID:                 "resp_06e2afba24b6b2ad00696b775044e8819ea14840698ef966e2",
					ProviderModel:         "gpt-5.2-2025-12-11",
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
					Input:                 386, // 6539 input - 6144 cached - 9 cache write
					Output:                144,
					CacheReadInputTokens:  6144,
					CacheWriteInputTokens: 9,
					ExtraTokenTypes: map[string]int64{
						"output_reasoning": 28,
						"total_tokens":     6683,
					},
				},
			},
			expectClientUsage: responses.ResponseUsage{
				InputTokens:  12916,
				OutputTokens: 263,
				TotalTokens:  13179,
				InputTokensDetails: responses.ResponseUsageInputTokensDetails{
					CachedTokens:     12288,
					CacheWriteTokens: 14,
				},
				OutputTokensDetails: responses.ResponseUsageOutputTokensDetails{
					ReasoningTokens: 98,
				},
			},
		},
		{
			name:           "streaming_success",
			fixture:        fixtures.OaiResponsesStreamingSingleInjectedTool,
			streaming:      true,
			mcpToolName:    "coder_list_templates",
			expectToolArgs: map[string]any{},
			expectPrompt:   "List my coder templates.",
			expectTokenUsages: []*recorder.TokenUsageRecord{
				{
					MsgID:                 "resp_016595fe42aa62ca0069724419c52081a0b7eb479c6bc8109f",
					ProviderModel:         "gpt-4.1-mini-2025-04-14",
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
					Input:                 6162, // 6269 input - 100 cached - 7 cache write
					Output:                18,
					CacheReadInputTokens:  100,
					CacheWriteInputTokens: 7,
					ExtraTokenTypes: map[string]int64{
						"output_reasoning": 3,
						"total_tokens":     6287,
					},
				},
				{
					MsgID:                 "resp_0bc5f54fce6df69a006972442175908194bb81d31f576e6ca6",
					ProviderModel:         "gpt-4.1-mini-2025-04-14",
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"},
					Input:                 308, // 6463 input - 6144 cached - 11 cache write
					Output:                182,
					CacheReadInputTokens:  6144,
					CacheWriteInputTokens: 11,
					ExtraTokenTypes: map[string]int64{
						"output_reasoning": 5,
						"total_tokens":     6645,
					},
				},
			},
		},
		{
			name:        "streaming_tool_error",
			fixture:     fixtures.OaiResponsesStreamingSingleInjectedToolError,
			streaming:   true,
			mcpToolName: "coder_create_workspace_build",
			expectToolArgs: map[string]any{
				"transition":   "start",
				"workspace_id": "non_existing_id",
			},
			expectPrompt:    "Create a new workspace build for an workspace with id: 'non_existing_id'",
			expectToolError: "workspace_id must be a valid UUID: invalid UUID length: 15",
			expectTokenUsages: []*recorder.TokenUsageRecord{
				{
					MsgID:                 "resp_0dfed48e1052ad7f0069725ca129f88193b97d6deff1760524",
					ProviderModel:         "gpt-4.1-2025-04-14",
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
					Input:                 6175, // 6280 input - 100 cached - 5 cache write
					Output:                30,
					CacheReadInputTokens:  100,
					CacheWriteInputTokens: 5,
					ExtraTokenTypes: map[string]int64{
						"output_reasoning": 3,
						"total_tokens":     6310,
					},
				},
				{
					MsgID:                 "resp_0dfed48e1052ad7f0069725ca39880819390fcc5b2eb8cf8c6",
					ProviderModel:         "gpt-4.1-2025-04-14",
					Metadata:              recorder.Metadata{recorder.MetadataKeyServiceTier: "default"},
					Input:                 6237, // 6346 input - 100 cached - 9 cache write
					Output:                56,
					CacheReadInputTokens:  100,
					CacheWriteInputTokens: 9,
					ExtraTokenTypes: map[string]int64{
						"output_reasoning": 5,
						"total_tokens":     6402,
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
			t.Cleanup(cancel)

			// Setup mock server for multi-turn interaction.
			// First request → tool call response, second → tool response.
			fix := fixtures.Parse(t, tc.fixture)
			upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix), testutil.NewFixtureToolResponse(fix))

			// Setup MCP server proxies (with mock tools).
			mockMCP := setupMCPForTest(t, defaultTracer)
			if tc.expectToolError != "" {
				mockMCP.setToolError(tc.mcpToolName, tc.expectToolError)
			}

			bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withMCP(mockMCP))

			resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIResponses, fix.Request())
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			// Wait for both requests to be made (inner agentic loop).
			require.Eventually(t, func() bool {
				return upstream.Calls.Load() == 2
			}, testutil.WaitMedium, testutil.IntervalFast)

			// Verify the injected tool was invoked via MCP.
			invocations := mockMCP.getCallsByTool(tc.mcpToolName)
			require.Len(t, invocations, 1, "expected MCP tool to be invoked once")

			// Verify the injected tool usage was recorded.
			toolUsages := bridgeServer.Recorder.RecordedToolUsages()
			require.Len(t, toolUsages, 1)
			require.Equal(t, tc.mcpToolName, toolUsages[0].Tool)
			require.Equal(t, tc.expectToolArgs, toolUsages[0].Args)
			require.True(t, toolUsages[0].Injected, "injected tool should be marked as injected")
			if tc.expectToolError != "" {
				require.Contains(t, toolUsages[0].InvocationError.Error(), tc.expectToolError)
			}

			// Verify prompt was recorded.
			prompts := bridgeServer.Recorder.RecordedPromptUsages()
			require.Len(t, prompts, 1)
			require.Equal(t, tc.expectPrompt, prompts[0].Prompt)

			// Verify both upstream iterations were recorded exactly. Match by
			// content because AsyncRecorder does not guarantee record ordering.
			tokenUsages := bridgeServer.Recorder.RecordedTokenUsages()
			for i := range tokenUsages {
				tokenUsages[i].InterceptionID = ""
				tokenUsages[i].CreatedAt = time.Time{}
			}
			require.ElementsMatch(t, tc.expectTokenUsages, tokenUsages)

			// Streaming forwards the final upstream response unchanged. Blocking
			// rewrites its usage with the sum from both agentic-loop iterations.
			if tc.streaming {
				require.Equal(t, string(fix.StreamingToolCall()), string(body))
			} else {
				expectedBody, err := sjson.SetBytes(fix.NonStreamingToolCall(), "usage", tc.expectClientUsage)
				require.NoError(t, err)
				require.JSONEq(t, string(expectedBody), string(body))
			}
		})
	}
}

func TestResponsesModelThoughts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		fixture          []byte
		expectedThoughts []recorder.ModelThoughtRecord // nil means no tool usages expected at all
	}{
		{
			name:             "single reasoning/blocking",
			fixture:          fixtures.OaiResponsesBlockingSingleBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants to add 3 and 5", recorder.ThoughtSourceReasoningSummary)},
		},
		{
			name:             "single reasoning/streaming",
			fixture:          fixtures.OaiResponsesStreamingBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants to add 3 and 5", recorder.ThoughtSourceReasoningSummary)},
		},
		{
			name:    "multiple reasoning items/blocking",
			fixture: fixtures.OaiResponsesBlockingMultiReasoningBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{
				newModelThought("The user wants to add 3 and 5", recorder.ThoughtSourceReasoningSummary),
				newModelThought("After adding, I will check if the result is prime", recorder.ThoughtSourceReasoningSummary),
			},
		},
		{
			name:    "multiple reasoning items/streaming",
			fixture: fixtures.OaiResponsesStreamingMultiReasoningBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{
				newModelThought("The user wants to add 3 and 5", recorder.ThoughtSourceReasoningSummary),
				newModelThought("After adding, I will check if the result is prime", recorder.ThoughtSourceReasoningSummary),
			},
		},
		{
			name:             "commentary/blocking",
			fixture:          fixtures.OaiResponsesBlockingCommentaryBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("Checking whether 3 + 5 is prime by calling the add function first.", recorder.ThoughtSourceCommentary)},
		},
		{
			name:             "commentary/streaming",
			fixture:          fixtures.OaiResponsesStreamingCommentaryBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("Checking whether 3 + 5 is prime by calling the add function first.", recorder.ThoughtSourceCommentary)},
		},
		{
			name:    "summary and commentary/blocking",
			fixture: fixtures.OaiResponsesBlockingSummaryAndCommentaryBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{
				newModelThought("I need to add 3 and 5 to check primality.", recorder.ThoughtSourceReasoningSummary),
				newModelThought("Let me calculate the sum first using the add function.", recorder.ThoughtSourceCommentary),
			},
		},
		{
			name:    "summary and commentary/streaming",
			fixture: fixtures.OaiResponsesStreamingSummaryAndCommentaryBuiltinTool,
			expectedThoughts: []recorder.ModelThoughtRecord{
				newModelThought("I need to add 3 and 5 to check primality.", recorder.ThoughtSourceReasoningSummary),
				newModelThought("Let me calculate the sum first using the add function.", recorder.ThoughtSourceCommentary),
			},
		},
		{
			name:             "parallel tool calls/blocking",
			fixture:          fixtures.OaiResponsesBlockingSingleBuiltinToolParallel,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants two additions", recorder.ThoughtSourceReasoningSummary)},
		},
		{
			name:             "parallel tool calls/streaming",
			fixture:          fixtures.OaiResponsesStreamingSingleBuiltinToolParallel,
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("The user wants two additions", recorder.ThoughtSourceReasoningSummary)},
		},
		{
			name:             "thoughts without tool calls",
			fixture:          fixtures.OaiResponsesStreamingCodex, // This fixture contains reasoning, but it's not associated with tool calls.
			expectedThoughts: []recorder.ModelThoughtRecord{newModelThought("Preparing simple response", recorder.ThoughtSourceReasoningSummary)},
		},
	}

	for _, tc := range cases {
		for _, mode := range responsesAllModes {
			t.Run(tc.name+mode.suffix, func(t *testing.T) {
				t.Parallel()
				proxy := mode.proxy

				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
				t.Cleanup(cancel)

				fix := fixtures.Parse(t, tc.fixture)
				upstream := testutil.NewMockUpstream(ctx, t, testutil.NewFixtureResponse(fix))

				bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, withProxyMode(proxy))

				resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathOpenAIResponses, fix.Request())
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)

				_, err = io.ReadAll(resp.Body)
				require.NoError(t, err)

				bridgeServer.awaitRecordings(t)
				bridgeServer.Recorder.VerifyModelThoughtsRecorded(t, tc.expectedThoughts)
				bridgeServer.Recorder.VerifyAllInterceptionsEnded(t)
			})
		}
	}
}

func requireResponsesError(t *testing.T, code int, messagePattern string, body []byte) {
	var respErr responses.Error
	err := json.Unmarshal(body, &respErr)
	require.NoError(t, err)

	require.Equal(t, strconv.Itoa(code), respErr.Code)
	require.Regexp(t, messagePattern, respErr.Message)
}

func responsesRequestBytes(t *testing.T, streaming bool, additionalFields ...keyVal) []byte {
	reqBody := map[string]any{
		"input":  "tell me a joke",
		"model":  "gpt-4o-mini",
		"stream": streaming,
	}

	for _, kv := range additionalFields {
		reqBody[kv.key] = kv.val
	}

	reqBytes, err := json.Marshal(reqBody)
	require.NoError(t, err)
	return reqBytes
}

func startRejectingListener(t *testing.T) (addr string) {
	t.Helper()
	var wg sync.WaitGroup

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})

	go func() {
		for {
			wg.Add(1)
			defer wg.Done()

			c, err := ln.Accept()
			if err != nil {
				// When ln.Close() is called, Accept returns an error -> exit.
				return
			}

			// Drain the request before the RST so the client observes a
			// read-side reset rather than a racy body-write failure.
			if req, err := http.ReadRequest(bufio.NewReader(c)); err == nil {
				_, _ = io.Copy(io.Discard, req.Body)
				_ = req.Body.Close()
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetLinger(0)
			}
			_ = c.Close()
		}
	}()

	return "http://" + ln.Addr().String()
}
