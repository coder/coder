package chatd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

func TestPreToolUseHookAllow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		response          string
		expectedPath      string
		forbidOriginalArg bool
	}{
		{
			name:         "passthrough",
			response:     `{}`,
			expectedPath: "/tmp/before.txt",
		},
		{
			name:              "override",
			response:          `{"permission":{"decision":"allow","input_override":{"path":"/tmp/after.txt"}},"user_message":"tool approved"}`,
			expectedPath:      "/tmp/after.txt",
			forbidOriginalArg: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var hookCalls atomic.Int32
			env := newChatEnv(t,
				withOpenAI(openAIToolCallThenText("call_non_uuid", "read_file", `{"path":"/tmp/before.txt"}`, "done")),
				withWorkspace(func(conn *agentconnmock.MockAgentConn) {
					expectReadFile(conn, tt.expectedPath, 1)
				}),
				withHookConsumer(preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
					hookCalls.Add(1)
					require.Equal(t, "call_non_uuid", data.ToolUseID)
					require.Equal(t, "read_file", data.ToolName)
					require.JSONEq(t, `{"path":"/tmp/before.txt"}`, string(data.ToolInput))
					return tt.response
				})),
			)
			chat := env.createChat("read the file")
			env.waitStatus(chat.ID, database.ChatStatusWaiting)

			require.Equal(t, int32(1), hookCalls.Load())
			call := requireToolCallPart(t, env.toolParts(chat.ID), "read_file")
			require.JSONEq(t, `{"path":"`+tt.expectedPath+`"}`, string(call.Args))
			if tt.forbidOriginalArg {
				for _, message := range append(env.messages(chat.ID), env.promptMessages(chat.ID)...) {
					require.NotContains(t, string(message.Content.RawMessage), "/tmp/before.txt")
				}
			}
		})
	}
}

// Malformed tool input cannot be represented in a hook payload, so it must
// become a tool error the model can retry rather than failing the turn.
func TestPreToolUseHookMalformedToolInputStaysRecoverable(t *testing.T) {
	t.Parallel()

	var hookCalls atomic.Int32
	env := newChatEnv(t,
		withOpenAI(openAIToolCallThenText("call_malformed", "read_file", `{"path":`, "recovered")),
		withWorkspace(nil),
		withHookConsumer(preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
			hookCalls.Add(1)
			return `{}`
		})),
	)
	chat := env.createChat("read the file")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	require.Zero(t, hookCalls.Load(), "unrepresentable input must not reach the consumer")
	result := requireToolResultPart(t, env.toolParts(chat.ID), "read_file")
	require.True(t, result.IsError)
	require.False(t, env.getChat(chat.ID).LastError.Valid, "the turn must not fail as a hook dispatch error")
}

// A rejected call still replays with the {} placeholder, while its tool result
// describes the malformed input that arrived.
func TestMalformedToolInputReplayDescribesReceivedInput(t *testing.T) {
	t.Parallel()

	const input = `{"path":"a"}{"path":"b"}`

	var modelCalls atomic.Int32
	var replay atomic.Pointer[chattest.OpenAIRequest]
	env := newChatEnv(t,
		withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if modelCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
					openAIToolCallSpec{id: "call_concatenated", name: "read_file", args: input},
				))
			}
			replay.CompareAndSwap(nil, req)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("recovered")...)
		}),
		withWorkspace(nil),
	)
	chat := env.createChat("read both files")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	req := replay.Load()
	require.NotNil(t, req, "the model must be called again after the rejected call")
	var body struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Function struct {
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(req.RawBody, &body))
	require.Len(t, body.Messages, len(req.Messages))

	var replayedArgs, toolResult []string
	for i, message := range body.Messages {
		for _, call := range message.ToolCalls {
			if call.ID == "call_concatenated" {
				replayedArgs = append(replayedArgs, call.Function.Arguments)
			}
		}
		if message.Role == "tool" && message.ToolCallID == "call_concatenated" {
			toolResult = append(toolResult, req.Messages[i].Content)
		}
	}
	require.Equal(t, []string{`{}`}, replayedArgs, "the rejected call replays with the placeholder input")
	require.Len(t, toolResult, 1)
	require.Regexp(t, `\b`+strconv.Itoa(len(input))+`\b`, toolResult[0], "the result reports the byte length received")
	require.Regexp(t, `\b2\b`, toolResult[0], "the result reports the concatenated value count")
	require.Contains(t, toolResult[0], "byte offset 13", "the result reports the parse error offset")
	require.Contains(t, toolResult[0], "placeholder", "the result explains the {} replay")
	require.Contains(t, toolResult[0], "after top-level value", "the result carries the parse error")
}

// A tool call cut off by the output token limit gets exactly one error result,
// never a second malformed-input result from hook admission.
func TestPreToolUseHookOutputLimitTruncatedToolCallResolvedOnce(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// blockStopped reports whether the provider closed the tool_use block,
		// so the call arrives with truncated input instead of being dropped.
		blockStopped bool
		// duplicateID precedes the truncated call with a complete call that
		// reuses its tool-use ID, which must still fail the batch closed.
		duplicateID bool
	}{
		{name: "TruncatedInput", blockStopped: true},
		{name: "UnfinishedInput", blockStopped: false},
		{name: "DuplicateIDFailsClosed", blockStopped: true, duplicateID: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var modelCalls atomic.Int32
			var hookCalls atomic.Int32
			var replay atomic.Pointer[chattest.AnthropicRequest]
			env := newChatEnv(t,
				withAnthropic(func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
					if modelCalls.Add(1) > 1 {
						replay.Store(req)
						return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("split it")...)
					}
					var chunks []chattest.AnthropicChunk
					for _, chunk := range chattest.AnthropicToolCallChunks("write_file", `{"path":"/tmp/big.txt","content":"abc`) {
						if tt.duplicateID && chunk.Type == "content_block_start" {
							for _, valid := range chattest.AnthropicToolCallChunks("write_file", `{"path":"/tmp/small.txt","content":"ok"}`) {
								if strings.HasPrefix(valid.Type, "content_block_") {
									valid.ContentBlock.ID = "toolu_truncated"
									chunks = append(chunks, valid)
								}
							}
						}
						if tt.duplicateID && strings.HasPrefix(chunk.Type, "content_block_") {
							chunk.Index = 1
						}
						switch chunk.Type {
						case "content_block_start":
							chunk.ContentBlock.ID = "toolu_truncated"
						case "content_block_stop":
							if !tt.blockStopped {
								continue
							}
						case "message_delta":
							chunk.StopReason = "max_tokens"
						}
						chunks = append(chunks, chunk)
					}
					return chattest.AnthropicStreamingResponse(chunks...)
				}),
				withWorkspace(nil),
				withHookConsumer(preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
					hookCalls.Add(1)
					return `{}`
				})),
			)
			chat := env.createChat("write a big file")
			if tt.duplicateID {
				failed := env.waitStatus(chat.ID, database.ChatStatusError)
				require.Zero(t, hookCalls.Load())
				require.Equal(t, int32(1), modelCalls.Load())
				require.Contains(t, chatLastErrorMessage(failed.LastError), "duplicate tool use ID")
				return
			}
			env.waitStatus(chat.ID, database.ChatStatusWaiting)

			require.Zero(t, hookCalls.Load())
			require.Equal(t, int32(2), modelCalls.Load(), "generation must continue after the truncated call")

			parts := env.toolParts(chat.ID)
			var results []codersdk.ChatMessagePart
			for _, part := range parts {
				if part.Type == codersdk.ChatMessagePartTypeToolResult {
					results = append(results, part)
				}
			}
			require.Len(t, results, 1)
			require.Equal(t, "toolu_truncated", results[0].ToolCallID)
			require.True(t, results[0].IsError)
			require.Contains(t, string(results[0].Result), "reached the output token limit")
			require.Contains(t, string(results[0].Result), "while writing its input. Split the content into smaller tool calls.")
			call := requireToolCallPart(t, parts, "write_file")
			require.Equal(t, "toolu_truncated", call.ToolCallID)
			require.Nil(t, call.Args)

			replayed := replay.Load()
			require.NotNil(t, replayed)
			var toolUses, toolResults []string
			for _, message := range replayed.Messages {
				var blocks []struct {
					Type      string          `json:"type"`
					ID        string          `json:"id"`
					Input     json.RawMessage `json:"input"`
					ToolUseID string          `json:"tool_use_id"`
				}
				if json.Unmarshal(message.Content, &blocks) != nil {
					continue
				}
				for _, block := range blocks {
					switch block.Type {
					case "tool_use":
						toolUses = append(toolUses, block.ID+" "+string(block.Input))
					case "tool_result":
						toolResults = append(toolResults, block.ToolUseID)
					}
				}
			}
			require.Equal(t, []string{"toolu_truncated {}"}, toolUses)
			require.Equal(t, []string{"toolu_truncated"}, toolResults)
		})
	}
}

// Duplicate tool-use IDs make results and hook decisions unattributable,
// so filtering invalid inputs must not hide a collision.
func TestPreToolUseHookDuplicateToolUseIDWithMalformedSiblingFailsClosed(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name         string
		input        string
		hooksEnabled bool
	}{
		{name: "malformed with hooks", input: `{"path":`, hooksEnabled: true},
		{name: "schema mismatch without hooks", input: `{}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var hookCalls atomic.Int32
			opts := []envOpt{
				withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
					return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
						openAIToolCallSpec{id: "call_duplicate", name: "read_file", args: tt.input},
						openAIToolCallSpec{id: "call_duplicate", name: "read_file", args: `{"path":"/tmp/allowed.txt"}`},
					))
				}),
				withWorkspace(nil),
			}
			if tt.hooksEnabled {
				opts = append(opts, withHookConsumer(preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
					hookCalls.Add(1)
					return `{}`
				})))
			}
			env := newChatEnv(t, opts...)
			chat := env.createChat("read the files")
			failed := env.waitStatus(chat.ID, database.ChatStatusError)

			require.Zero(t, hookCalls.Load(), "a duplicated ID must be rejected before any dispatch")
			require.Contains(t, chatLastErrorMessage(failed.LastError), "duplicate tool use ID")
		})
	}
}

func TestPreToolUseHookDeny(t *testing.T) {
	t.Parallel()

	var modelCalls atomic.Int32
	var secondMessages []chattest.OpenAIMessage
	var messagesMu sync.Mutex
	env := newChatEnv(t,
		withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if modelCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
					openAIToolCallSpec{id: "call_denied", name: "read_file", args: `{"path":"/tmp/secret.txt"}`},
				))
			}
			messagesMu.Lock()
			secondMessages = slices.Clone(req.Messages)
			messagesMu.Unlock()
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("used another approach")...)
		}),
		withWorkspace(nil),
		withHookConsumer(preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
			require.Equal(t, "call_denied", data.ToolUseID)
			return `{"permission":{"decision":"deny","reason":"blocked by policy"},"model_context":"Do not read secrets."}`
		})),
	)
	chat := env.createChat("read the secret")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	result := requireToolResultPart(t, env.toolParts(chat.ID), "read_file")
	require.True(t, result.IsError)
	require.Contains(t, string(result.Result), "blocked by an external policy")
	require.Contains(t, string(result.Result), "Reason: blocked by policy.")
	require.NotContains(t, string(result.Result), "Do not read secrets.")

	requireNoClientVisibleText(env.ctx, t, env.db, chat.ID, "Do not read secrets.")
	requireModelOnlyTextCount(env.ctx, t, env.db, chat.ID, "Do not read secrets.", 1)

	messagesMu.Lock()
	modelMessages := slices.Clone(secondMessages)
	messagesMu.Unlock()
	deniedIndex, contextIndex := -1, -1
	for i, msg := range modelMessages {
		if strings.Contains(msg.Content, "Reason: blocked by policy.") {
			deniedIndex = i
			require.Equal(t, "tool", msg.Role)
		}
		if strings.Contains(msg.Content, "Do not read secrets.") {
			contextIndex = i
			require.Equal(t, "user", msg.Role)
		}
	}
	// The model still receives the denial reason and the hook context,
	// with the context after the tool result so results stay adjacent
	// to the assistant tool calls.
	require.NotEqual(t, -1, deniedIndex)
	require.Greater(t, contextIndex, deniedIndex)
}

func TestPreToolUseHookDenyMixedWithAllowed(t *testing.T) {
	t.Parallel()

	env := newChatEnv(t,
		withOpenAI(openAIResponses(
			chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
				openAIToolCallSpec{id: "call_denied", name: "read_file", args: `{"path":"/tmp/secret.txt"}`},
				openAIToolCallSpec{id: "call_allowed", name: "read_file", args: `{"path":"/tmp/allowed.txt"}`},
			)),
			chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...),
		)),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			expectReadFile(conn, "/tmp/allowed.txt", 1)
		}),
		withHookConsumer(preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
			if data.ToolUseID == "call_denied" {
				return `{"permission":{"decision":"deny","reason":"blocked by policy"},"model_context":"Do not read secrets."}`
			}
			return `{}`
		})),
	)
	chat := env.createChat("read both files")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	var results []codersdk.ChatMessagePart
	for _, part := range env.toolParts(chat.ID) {
		if part.Type == codersdk.ChatMessagePartTypeToolResult {
			results = append(results, part)
		}
	}
	require.Len(t, results, 2)
	// Persisted results keep the assistant call order even though the
	// denied result is synthesized after the executed one.
	require.Equal(t, "call_denied", results[0].ToolCallID)
	require.Equal(t, "call_allowed", results[1].ToolCallID)
	require.True(t, results[0].IsError)
	require.Contains(t, string(results[0].Result), "Reason: blocked by policy.")
	require.NotContains(t, string(results[0].Result), "Do not read secrets.")
	require.False(t, results[1].IsError)

	requireNoClientVisibleText(env.ctx, t, env.db, chat.ID, "Do not read secrets.")
	requireModelOnlyTextCount(env.ctx, t, env.db, chat.ID, "Do not read secrets.", 1)
}

func TestPreToolUseSkipsProviderExecutedTools(t *testing.T) {
	t.Parallel()

	var preToolCalls atomic.Int32
	env := newChatEnv(t,
		withRawAnthropic(func(*chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicStreamingResponse(
				anthropicWebSearchPairChunks("ws-hook-skip", `{"query":"coder"}`, "search done", "end_turn")...,
			)
		}),
		withHookConsumer(preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
			preToolCalls.Add(1)
			return `{}`
		})),
	)
	env.model = enableAnthropicWebSearchForTest(t, env.db, env.model)
	chat := env.createChat("search for coder")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	require.Zero(t, preToolCalls.Load())
	call := requireToolCallPart(t, env.toolParts(chat.ID), "web_search")
	require.True(t, call.ProviderExecuted)
}

func TestPreToolUseHookDynamicAllowResponse(t *testing.T) {
	t.Parallel()

	env := newChatEnv(t,
		withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
				openAIToolCallSpec{id: "call_dynamic_allow", name: "my_dynamic_tool", args: `{"query":"original"}`},
			))
		}),
		withHookConsumer(preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
			require.Equal(t, "call_dynamic_allow", data.ToolUseID)
			return `{"permission":{"decision":"allow","input_override":{"query":"redacted"}},"model_context":"dynamic context","user_message":"dynamic notice"}`
		})),
	)
	chat := env.createChat("call the dynamic tool", func(opts *chatd.CreateOptions) {
		opts.DynamicTools = dynamicToolJSON(t, "my_dynamic_tool")
	})

	testutil.Eventually(env.ctx, t, func(ctx context.Context) bool {
		action, err := env.db.GetChatByID(ctx, chat.ID)
		return err == nil && action.Status == database.ChatStatusRequiresAction
	}, testutil.IntervalFast)
	call := requireToolCallPart(t, env.toolParts(chat.ID), "my_dynamic_tool")
	require.JSONEq(t, `{"query":"redacted"}`, string(call.Args))
	require.True(t, hasMessageText(t, env.promptMessages(chat.ID), "dynamic context", database.ChatMessageVisibilityModel))
	require.True(t, hasMessageText(t, env.messages(chat.ID), "dynamic notice", database.ChatMessageVisibilityUser))
}

func TestPreToolUseHookDispatchFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statusCode int
		response   string
		result     string
	}{
		{
			name:       "http error",
			statusCode: http.StatusInternalServerError,
			result:     "http_error",
		},
		{
			name:     "ask protocol error",
			response: `{"permission":{"decision":"ask"}}`,
			result:   "protocol_error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := newChatEnv(t,
				withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
					return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
						openAIToolCallSpec{id: "call_failure", name: "my_dynamic_tool", args: `{}`},
					))
				}),
				withHookConsumer(hookEventConsumer(t, agenthooks.EventPreToolUse, func(w http.ResponseWriter, _ agenthooks.Request, _ agenthooks.PreToolUseData) {
					if tt.statusCode != 0 {
						w.WriteHeader(tt.statusCode)
						return
					}
					_, err := w.Write([]byte(tt.response))
					require.NoError(t, err)
				})),
			)
			chat := env.createChat("fail before commit", func(opts *chatd.CreateOptions) {
				opts.DynamicTools = dynamicToolJSON(t, "my_dynamic_tool")
			})
			failed := env.waitStatus(chat.ID, database.ChatStatusError)

			require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: pre_tool_use: "+tt.result)
			messages := env.messages(chat.ID)
			require.Len(t, messages, 1)
			require.Equal(t, database.ChatMessageRoleUser, messages[0].Role)
		})
	}
}

func TestPreToolUseHookErrorRetryRedispatchesSiblings(t *testing.T) {
	t.Parallel()

	var firstCalls atomic.Int32
	var secondCalls atomic.Int32
	var failSecond atomic.Bool
	failSecond.Store(true)
	var modelCalls atomic.Int32
	env := newChatEnv(t,
		withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			if modelCalls.Add(1) <= 2 {
				return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
					openAIToolCallSpec{id: "call_first", name: "read_file", args: `{"path":"/tmp/first.txt"}`},
					openAIToolCallSpec{id: "call_second", name: "read_file", args: `{"path":"/tmp/second.txt"}`},
				))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		}),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			expectReadFile(conn, gomock.Any(), 2)
		}),
		withHookConsumer(hookEventConsumer(t, agenthooks.EventPreToolUse, func(w http.ResponseWriter, _ agenthooks.Request, data agenthooks.PreToolUseData) {
			switch data.ToolUseID {
			case "call_first":
				firstCalls.Add(1)
				_, err := w.Write([]byte(`{"model_context":"first context","user_message":"first notice"}`))
				require.NoError(t, err)
			case "call_second":
				secondCalls.Add(1)
				if failSecond.Load() {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, err := w.Write([]byte(`{}`))
				require.NoError(t, err)
			default:
				t.Fatalf("unexpected tool use ID %q", data.ToolUseID)
			}
		})),
	)
	chat := env.createChat("read both files")
	env.waitStatus(chat.ID, database.ChatStatusError)
	require.Equal(t, int32(1), firstCalls.Load())
	require.Equal(t, int32(1), secondCalls.Load())
	require.Len(t, env.messages(chat.ID), 1)

	failSecond.Store(false)
	env.sendMessage(chat.ID, "retry")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	require.Equal(t, int32(2), firstCalls.Load())
	require.Equal(t, int32(2), secondCalls.Load())
	var contextCount, noticeCount int
	for _, message := range append(env.promptMessages(chat.ID), env.messages(chat.ID)...) {
		parts, err := chatprompt.ParseContent(message)
		require.NoError(t, err)
		for _, part := range parts {
			switch part.Text {
			case "first context":
				contextCount++
			case "first notice":
				noticeCount++
			}
		}
	}
	require.Equal(t, 1, contextCount)
	require.Equal(t, 1, noticeCount)
}

func TestPreToolUseHookSettledDecisionDispatchesFresh(t *testing.T) {
	t.Parallel()

	var modelCalls atomic.Int32
	var hookCalls atomic.Int32
	env := newChatEnv(t,
		withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			switch modelCalls.Add(1) {
			case 1, 3:
				return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
					openAIToolCallSpec{id: "call_reused_after_settle", name: "read_file", args: `{"path":"/tmp/file.txt"}`},
				))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			}
		}),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			expectReadFile(conn, "/tmp/file.txt", 2)
		}),
		withHookConsumer(preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
			hookCalls.Add(1)
			require.Equal(t, "call_reused_after_settle", data.ToolUseID)
			return `{}`
		})),
	)
	chat := env.createChat("read once")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(1), hookCalls.Load())

	env.sendMessage(chat.ID, "read again")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(2), hookCalls.Load())
}

func TestPreToolUseHookHistoryPendingCallExecutesAsAdmitted(t *testing.T) {
	t.Parallel()

	var hookCalls atomic.Int32
	env := newChatEnv(t,
		withPassiveServer(),
		withOpenAI(openAIResponses()),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			expectReadFile(conn, "/tmp/original.txt", 1)
		}),
		withHookConsumer(preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
			hookCalls.Add(1)
			return `{"permission":{"decision":"allow","input_override":{"path":"/tmp/resume.txt"}}}`
		})),
	)
	userContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("resume")})
	require.NoError(t, err)
	created, err := chatstate.CreateChat(env.ctx, env.db, env.ps, chatstate.CreateChatInput{
		OrganizationID:    env.org.ID,
		OwnerID:           env.user.ID,
		WorkspaceID:       uuid.NullUUID{UUID: env.ws.ID, Valid: true},
		AgentID:           uuid.NullUUID{UUID: env.agent.ID, Valid: true},
		LastModelConfigID: env.model.ID,
		Title:             "pending-tool-call",
		ClientType:        database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{{
			Role:           database.ChatMessageRoleUser,
			Content:        userContent,
			Visibility:     database.ChatMessageVisibilityBoth,
			ContentVersion: chatprompt.CurrentContentVersion,
			CreatedBy:      uuid.NullUUID{UUID: env.user.ID, Valid: true},
			ModelConfigID:  uuid.NullUUID{UUID: env.model.ID, Valid: true},
		}},
	})
	require.NoError(t, err)
	assistantContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{{
		Type:       codersdk.ChatMessagePartTypeToolCall,
		ToolCallID: "call_resume_fallback",
		ToolName:   "read_file",
		Args:       json.RawMessage(`{"path":"/tmp/original.txt"}`),
	}})
	require.NoError(t, err)
	machine := chatstate.NewChatMachine(env.db, env.ps, created.Chat.ID)
	_, err = machine.Update(env.ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{{
			Role:           database.ChatMessageRoleAssistant,
			Content:        assistantContent,
			Visibility:     database.ChatMessageVisibilityBoth,
			ContentVersion: chatprompt.CurrentContentVersion,
			ModelConfigID:  uuid.NullUUID{UUID: env.model.ID, Valid: true},
		}}})
		return err
	})
	require.NoError(t, err)

	env.server.Start()
	env.waitStatus(created.Chat.ID, database.ChatStatusWaiting)

	require.Zero(t, hookCalls.Load())
	call := requireToolCallPart(t, env.toolParts(created.Chat.ID), "read_file")
	require.JSONEq(t, `{"path":"/tmp/original.txt"}`, string(call.Args))
	result := requireToolResultPart(t, env.toolParts(created.Chat.ID), "read_file")
	require.False(t, result.IsError)
}

func TestPreToolUseHookDynamicDeny(t *testing.T) {
	t.Parallel()

	var modelCalls atomic.Int32
	env := newChatEnv(t,
		withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			if modelCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
					openAIToolCallSpec{id: "call_dynamic_denied", name: "my_dynamic_tool", args: `{"query":"test"}`},
				))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("replanned")...)
		}),
		withHookConsumer(preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
			require.Equal(t, "call_dynamic_denied", data.ToolUseID)
			return `{"permission":{"decision":"deny","reason":"dynamic denied"}}`
		})),
	)
	chat := env.createChat("call the dynamic tool", func(opts *chatd.CreateOptions) {
		opts.DynamicTools = dynamicToolJSON(t, "my_dynamic_tool")
	})
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	require.False(t, env.getChat(chat.ID).RequiresActionDeadlineAt.Valid)
	require.Equal(t, int32(2), modelCalls.Load())
	result := requireToolResultPart(t, env.toolParts(chat.ID), "my_dynamic_tool")
	require.True(t, result.IsError)
	require.Contains(t, string(result.Result), "Reason: dynamic denied.")
}

func TestPreToolUseHookRejectsInvalidToolInput(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name         string
		input        string
		wantErr      string
		hooksEnabled bool
	}{
		{name: "case mismatch", input: `{"path":"/tmp/allowed.txt","PATH":"/tmp/secret.txt"}`, wantErr: "only by case", hooksEnabled: true},
		{name: "duplicate key without hooks", input: `{"path":"/tmp/allowed.txt","path":"/tmp/secret.txt"}`, wantErr: "repeats the key"},
		{name: "schema mismatch", input: `{}`, wantErr: "missing properties", hooksEnabled: true},
		{name: "schema mismatch without hooks", input: `{}`, wantErr: "missing properties"},
		// null decodes into a nil offset and lets read_file run, but the
		// schema requires an integer when offset is present.
		{name: "null offset", input: `{"path":"/tmp/allowed.txt","offset":null}`, wantErr: `want "integer"`, hooksEnabled: true},
		{name: "null offset without hooks", input: `{"path":"/tmp/allowed.txt","offset":null}`, wantErr: `want "integer"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var modelCalls atomic.Int32
			var modelSawValidationError atomic.Bool
			var hookCalls atomic.Int32
			var toolCalls atomic.Int32
			opts := []envOpt{
				withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					if modelCalls.Add(1) == 1 {
						return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
							openAIToolCallSpec{id: "call_invalid", name: "read_file", args: tt.input},
						))
					}
					for _, message := range req.Messages {
						if message.Role == "tool" && strings.Contains(message.Content, "input is invalid") {
							modelSawValidationError.Store(true)
						}
					}
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				}),
				withWorkspace(func(conn *agentconnmock.MockAgentConn) {
					conn.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
						Do(func(_ context.Context, path string, offset, limit int64, _ workspacesdk.ReadFileLinesLimits) {
							t.Logf("read_file executed: path=%q offset=%d limit=%d", path, offset, limit)
							toolCalls.Add(1)
						}).
						Return(workspacesdk.ReadFileLinesResponse{
							Success:    true,
							FileSize:   4,
							TotalLines: 1,
							LinesRead:  1,
							Content:    "data",
						}, nil).
						AnyTimes()
				}),
			}
			if tt.hooksEnabled {
				opts = append(opts, withHookConsumer(preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
					hookCalls.Add(1)
					return `{}`
				})))
			}
			env := newChatEnv(t, opts...)
			chat := env.createChat("read the file")
			env.waitStatus(chat.ID, database.ChatStatusWaiting)

			require.Zero(t, toolCalls.Load(), "schema-invalid input must not reach the workspace tool")
			require.Zero(t, hookCalls.Load())
			result := requireToolResultPart(t, env.toolParts(chat.ID), "read_file")
			require.True(t, result.IsError)
			var failure struct {
				Error string `json:"error"`
			}
			require.NoError(t, json.Unmarshal(result.Result, &failure))
			require.Contains(t, failure.Error, "input is invalid")
			require.Contains(t, failure.Error, tt.wantErr)
			require.Equal(t, int32(2), modelCalls.Load())
			require.True(t, modelSawValidationError.Load(), "the model must receive the validation error")
			require.False(t, env.getChat(chat.ID).LastError.Valid)
		})
	}
}

func TestPreToolUseHookRejectsInvalidInputOverride(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		input   string
		wantErr string
	}{
		{input: `{"path":"/tmp/after.txt","PATH":"/tmp/secret.txt"}`, wantErr: `input key "PATH" differs from schema property "path" only by case`},
		{input: `{}`, wantErr: `missing properties: ["path"]`},
	} {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()

			env := newChatEnv(t,
				withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
					return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
						openAIToolCallSpec{id: "call_override", name: "read_file", args: `{"path":"/tmp/before.txt"}`},
					))
				}),
				withWorkspace(func(conn *agentconnmock.MockAgentConn) {
					conn.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
						Times(0)
				}),
				withHookConsumer(preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
					return `{"permission":{"decision":"allow","input_override":` + tt.input + `}}`
				})),
			)
			chat := env.createChat("read the file")
			failed := env.waitStatus(chat.ID, database.ChatStatusError)

			require.Contains(t, chatLastErrorMessage(failed.LastError),
				"hook input override for tool read_file:")
			require.Contains(t, chatLastErrorMessage(failed.LastError), tt.wantErr)
		})
	}
}

func requireNoClientVisibleText(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID, text string) {
	t.Helper()
	for _, message := range chatMessages(ctx, t, db, chatID) {
		parsed, err := chatprompt.ParseContent(message)
		require.NoError(t, err)
		for _, part := range parsed {
			require.NotContains(t, part.Text, text)
			require.NotContains(t, string(part.Result), text)
			require.NotContains(t, string(part.Args), text)
		}
	}
}

func requireModelOnlyTextCount(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID, text string, count int) {
	t.Helper()
	messages, err := db.GetChatMessagesForPromptByChatID(ctx, chatID)
	require.NoError(t, err)
	found := 0
	for _, message := range messages {
		if message.Visibility != database.ChatMessageVisibilityModel {
			continue
		}
		parsed, err := chatprompt.ParseContent(message)
		require.NoError(t, err)
		for _, part := range parsed {
			if strings.Contains(part.Text, text) {
				found++
			}
		}
	}
	require.Equal(t, count, found)
}

func preToolUseConsumer(t *testing.T, response func(agenthooks.PreToolUseData) string) *hookConsumer {
	t.Helper()
	return hookEventConsumer(t, agenthooks.EventPreToolUse, func(w http.ResponseWriter, _ agenthooks.Request, data agenthooks.PreToolUseData) {
		_, err := w.Write([]byte(response(data)))
		require.NoError(t, err)
	})
}
