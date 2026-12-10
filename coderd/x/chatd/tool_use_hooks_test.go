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
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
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

type toolHookHarness struct {
	ctx      context.Context
	db       database.Store
	ps       dbpubsub.Pubsub
	user     database.User
	org      database.Organization
	model    database.ChatModelConfig
	ws       database.WorkspaceTable
	agent    database.WorkspaceAgent
	mockConn *agentconnmock.MockAgentConn
	server   *chatd.Server
}

type toolHookOpts struct {
	openAI       func(*chattest.OpenAIRequest) chattest.OpenAIResponse
	anthropic    func(*chattest.AnthropicRequest) chattest.AnthropicResponse
	consumer     *hookConsumer
	withWS       bool
	configureWS  func(*agentconnmock.MockAgentConn)
	dynamicTools []byte
	noStart      bool
	webSearch    bool
}

func newToolHookHarness(t *testing.T, opts toolHookOpts) *toolHookHarness {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	h := &toolHookHarness{ctx: ctx, db: db, ps: ps}

	var cfgMods []func(*chatd.Config)
	if opts.anthropic != nil {
		url := chattest.NewAnthropic(t, opts.anthropic)
		h.user, h.org, h.model = seedAnthropicChatDependencies(t, db, url)
		if opts.webSearch {
			h.model = enableAnthropicWebSearchForTest(t, db, h.model)
		}
		cfgMods = append(cfgMods, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url, chattest.WithPreservePath()))
		})
	} else {
		url := chattest.NewOpenAI(t, opts.openAI)
		h.user, h.org, h.model = seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		cfgMods = append(cfgMods, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
		})
	}
	if opts.consumer != nil {
		cfgMods = append(cfgMods, func(cfg *chatd.Config) { cfg.HookDispatcher = newHookDispatcher(t, db, opts.consumer) })
	}
	if opts.withWS {
		h.ws, h.agent = seedWorkspaceWithAgent(t, db, h.user.ID)
		h.mockConn = agentconnmock.NewMockAgentConn(gomock.NewController(t))
		setupToolExecutionAgentConn(t, h.mockConn)
		if opts.configureWS != nil {
			opts.configureWS(h.mockConn)
		}
		cfgMods = append(cfgMods, func(cfg *chatd.Config) {
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, h.agent.ID, agentID)
				return h.mockConn, func() {}, nil
			}
		})
	}
	if opts.noStart {
		h.server = newTestServer(t, db, ps, uuid.New(), cfgMods...)
	} else {
		h.server = newActiveTestServer(t, db, ps, cfgMods...)
	}
	return h
}

func (h *toolHookHarness) createChat(t *testing.T, prompt string, dynamicTools []byte) database.Chat {
	t.Helper()
	opts := chatd.CreateOptions{
		OrganizationID:     h.org.ID,
		OwnerID:            h.user.ID,
		Title:              "tool-hook-test",
		ModelConfigID:      h.model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText(prompt)},
		DynamicTools:       dynamicTools,
	}
	if h.ws.ID != uuid.Nil {
		opts.WorkspaceID = uuid.NullUUID{UUID: h.ws.ID, Valid: true}
		opts.AgentID = uuid.NullUUID{UUID: h.agent.ID, Valid: true}
	}
	chat, err := h.server.CreateChat(h.ctx, opts)
	require.NoError(t, err)
	return chat
}

func openAIToolCallsChunk(calls ...struct{ id, name, args string }) chattest.OpenAIResponse {
	chunk := chattest.OpenAIToolCallChunk(calls[0].name, calls[0].args)
	chunk.Choices[0].ToolCalls[0].ID = calls[0].id
	for i := 1; i < len(calls); i++ {
		tc := chattest.OpenAIToolCallChunk(calls[i].name, calls[i].args).Choices[0].ToolCalls[0]
		tc.ID = calls[i].id
		tc.Index = i
		chunk.Choices[0].ToolCalls = append(chunk.Choices[0].ToolCalls, tc)
	}
	return chattest.OpenAIStreamingResponse(chunk)
}

func preToolUseConsumer(t *testing.T, response func(agenthooks.PreToolUseData) string) *hookConsumer {
	t.Helper()
	return newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
		var req agenthooks.Request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		if req.Type != agenthooks.EventPreToolUse {
			_, err := w.Write([]byte(`{}`))
			require.NoError(t, err)
			return
		}
		_, err := w.Write([]byte(response(decodeHookData[agenthooks.PreToolUseData](t, req))))
		require.NoError(t, err)
	})
}

func requireNoClientVisibleText(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID, text string) {
	t.Helper()
	for _, msg := range chatMessages(ctx, t, db, chatID) {
		parsed, err := chatprompt.ParseContent(msg)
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
	msgs, err := db.GetChatMessagesForPromptByChatID(ctx, chatID)
	require.NoError(t, err)
	found := 0
	for _, msg := range msgs {
		if msg.Visibility != database.ChatMessageVisibilityModel {
			continue
		}
		parsed, err := chatprompt.ParseContent(msg)
		require.NoError(t, err)
		for _, part := range parsed {
			if strings.Contains(part.Text, text) {
				found++
			}
		}
	}
	require.Equal(t, count, found)
}

func TestPreToolUseHookAllowAndOverride(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, origPath, response, wantPath string
		assertNoOrig                       bool
	}{
		{name: "passthrough", origPath: "/tmp/before.txt", response: `{}`, wantPath: "/tmp/before.txt"},
		{name: "override", origPath: "/tmp/before.txt", response: `{"permission":{"decision":"allow","input_override":{"path":"/tmp/after.txt"}},"user_message":"tool approved"}`, wantPath: "/tmp/after.txt"},
		{name: "overrideNeverPersistsOriginal", origPath: "/tmp/secret.txt", response: `{"permission":{"decision":"allow","input_override":{"path":"/tmp/public.txt"}}}`, wantPath: "/tmp/public.txt", assertNoOrig: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var modelCalls, hookCalls atomic.Int32
			h := newToolHookHarness(t, toolHookOpts{
				withWS: true,
				openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					if !req.Stream {
						return chattest.OpenAINonStreamingResponse("title")
					}
					if modelCalls.Add(1) == 1 {
						return openAIToolCallsChunk(struct{ id, name, args string }{"call_non_uuid", "read_file", `{"path":"` + tt.origPath + `"}`})
					}
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				},
				consumer: preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
					hookCalls.Add(1)
					require.Equal(t, "call_non_uuid", data.ToolUseID)
					require.Equal(t, "read_file", data.ToolName)
					require.JSONEq(t, `{"path":"`+tt.origPath+`"}`, string(data.ToolInput))
					return tt.response
				}),
				configureWS: func(c *agentconnmock.MockAgentConn) {
					c.EXPECT().ReadFileLines(gomock.Any(), tt.wantPath, int64(1), int64(0), gomock.Any()).
						Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 4, TotalLines: 1, LinesRead: 1, Content: "data"}, nil).Times(1)
				},
			})
			chat := h.createChat(t, "read the file", nil)
			waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)

			require.Equal(t, int32(1), hookCalls.Load())
			call := requireToolCallPart(t, chatToolParts(h.ctx, t, h.db, chat.ID), "read_file")
			require.JSONEq(t, `{"path":"`+tt.wantPath+`"}`, string(call.Args))
			if tt.assertNoOrig {
				promptMsgs, err := h.db.GetChatMessagesForPromptByChatID(h.ctx, chat.ID)
				require.NoError(t, err)
				for _, m := range append(chatMessages(h.ctx, t, h.db, chat.ID), promptMsgs...) {
					require.NotContains(t, string(m.Content.RawMessage), tt.origPath)
				}
			}
		})
	}
}

func TestPreToolUseHookMalformedAndInvalidInputs(t *testing.T) {
	t.Parallel()

	t.Run("MalformedStaysRecoverable", func(t *testing.T) {
		t.Parallel()
		var modelCalls, hookCalls atomic.Int32
		h := newToolHookHarness(t, toolHookOpts{
			withWS: true,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if modelCalls.Add(1) == 1 {
					return openAIToolCallsChunk(struct{ id, name, args string }{"call_malformed", "read_file", `{"path":`})
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("recovered")...)
			},
			consumer: preToolUseConsumer(t, func(agenthooks.PreToolUseData) string { hookCalls.Add(1); return `{}` }),
		})
		chat := h.createChat(t, "read the file", nil)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		require.Zero(t, hookCalls.Load())
		require.True(t, requireToolResultPart(t, chatToolParts(h.ctx, t, h.db, chat.ID), "read_file").IsError)
		updated, err := h.db.GetChatByID(h.ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, updated.LastError.Valid)
	})

	t.Run("MalformedReplayDescribesReceivedInput", func(t *testing.T) {
		t.Parallel()
		const input = `{"path":"a"}{"path":"b"}`
		var modelCalls atomic.Int32
		var replay atomic.Pointer[chattest.OpenAIRequest]
		h := newToolHookHarness(t, toolHookOpts{
			withWS: true,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if modelCalls.Add(1) == 1 {
					return openAIToolCallsChunk(struct{ id, name, args string }{"call_concatenated", "read_file", input})
				}
				replay.CompareAndSwap(nil, req)
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("recovered")...)
			},
		})
		chat := h.createChat(t, "read both files", nil)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)

		req := replay.Load()
		require.NotNil(t, req)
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
		var replayedArgs, toolResult []string
		for i, m := range body.Messages {
			for _, c := range m.ToolCalls {
				if c.ID == "call_concatenated" {
					replayedArgs = append(replayedArgs, c.Function.Arguments)
				}
			}
			if m.Role == "tool" && m.ToolCallID == "call_concatenated" {
				toolResult = append(toolResult, req.Messages[i].Content)
			}
		}
		require.Equal(t, []string{`{}`}, replayedArgs)
		require.Len(t, toolResult, 1)
		require.Regexp(t, `\b`+strconv.Itoa(len(input))+`\b`, toolResult[0])
		require.Regexp(t, `\b2\b`, toolResult[0])
		require.Contains(t, toolResult[0], "byte offset 13")
		require.Contains(t, toolResult[0], "placeholder")
		require.Contains(t, toolResult[0], "after top-level value")
	})

	t.Run("DuplicateToolUseIDWithMalformedSiblingFailsClosed", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name, input  string
			hooksEnabled bool
		}{
			{name: "malformedWithHooks", input: `{"path":`, hooksEnabled: true},
			{name: "schemaMismatchWithoutHooks", input: `{}`},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				var hookCalls atomic.Int32
				var consumer *hookConsumer
				if tt.hooksEnabled {
					consumer = preToolUseConsumer(t, func(agenthooks.PreToolUseData) string { hookCalls.Add(1); return `{}` })
				}
				h := newToolHookHarness(t, toolHookOpts{
					withWS:   true,
					consumer: consumer,
					openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
						if !req.Stream {
							return chattest.OpenAINonStreamingResponse("title")
						}
						return openAIToolCallsChunk(
							struct{ id, name, args string }{"call_duplicate", "read_file", tt.input},
							struct{ id, name, args string }{"call_duplicate", "read_file", `{"path":"/tmp/allowed.txt"}`},
						)
					},
				})
				chat := h.createChat(t, "read the files", nil)
				failed := waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusError)
				require.Zero(t, hookCalls.Load())
				require.Contains(t, chatLastErrorMessage(failed.LastError), "duplicate tool use ID")
			})
		}
	})

	t.Run("RejectsInvalidToolInput", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name, input, wantErr string
			hooksEnabled         bool
		}{
			{name: "caseMismatch", input: `{"path":"/tmp/allowed.txt","PATH":"/tmp/secret.txt"}`, wantErr: "only by case", hooksEnabled: true},
			{name: "duplicateKeyNoHooks", input: `{"path":"/tmp/allowed.txt","path":"/tmp/secret.txt"}`, wantErr: "repeats the key"},
			{name: "schemaMismatch", input: `{}`, wantErr: "missing properties", hooksEnabled: true},
			{name: "schemaMismatchNoHooks", input: `{}`, wantErr: "missing properties"},
			{name: "nullOffset", input: `{"path":"/tmp/allowed.txt","offset":null}`, wantErr: `want "integer"`, hooksEnabled: true},
			{name: "nullOffsetNoHooks", input: `{"path":"/tmp/allowed.txt","offset":null}`, wantErr: `want "integer"`},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				var modelCalls, hookCalls, toolCalls atomic.Int32
				var sawErr atomic.Bool
				var consumer *hookConsumer
				if tt.hooksEnabled {
					consumer = preToolUseConsumer(t, func(agenthooks.PreToolUseData) string { hookCalls.Add(1); return `{}` })
				}
				h := newToolHookHarness(t, toolHookOpts{
					withWS:   true,
					consumer: consumer,
					openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
						if !req.Stream {
							return chattest.OpenAINonStreamingResponse("title")
						}
						if modelCalls.Add(1) == 1 {
							return openAIToolCallsChunk(struct{ id, name, args string }{"call_invalid", "read_file", tt.input})
						}
						for _, m := range req.Messages {
							if m.Role == "tool" && strings.Contains(m.Content, "input is invalid") {
								sawErr.Store(true)
							}
						}
						return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
					},
					configureWS: func(c *agentconnmock.MockAgentConn) {
						c.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
							Do(func(context.Context, string, int64, int64, workspacesdk.ReadFileLinesLimits) { toolCalls.Add(1) }).
							Return(workspacesdk.ReadFileLinesResponse{Success: true, Content: "data"}, nil).AnyTimes()
					},
				})
				chat := h.createChat(t, "read the file", nil)
				waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)

				require.Zero(t, toolCalls.Load())
				require.Zero(t, hookCalls.Load())
				res := requireToolResultPart(t, chatToolParts(h.ctx, t, h.db, chat.ID), "read_file")
				require.True(t, res.IsError)
				var failure struct {
					Error string `json:"error"`
				}
				require.NoError(t, json.Unmarshal(res.Result, &failure))
				require.Contains(t, failure.Error, "input is invalid")
				require.Contains(t, failure.Error, tt.wantErr)
				require.Equal(t, int32(2), modelCalls.Load())
				require.True(t, sawErr.Load())
				u, err := h.db.GetChatByID(h.ctx, chat.ID)
				require.NoError(t, err)
				require.False(t, u.LastError.Valid)
			})
		}
	})

	t.Run("RejectsInvalidInputOverride", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct{ input, wantErr string }{
			{`{"path":"/tmp/after.txt","PATH":"/tmp/secret.txt"}`, `input key "PATH" differs from schema property "path" only by case`},
			{`{}`, `missing properties: ["path"]`},
		} {
			t.Run(tt.input, func(t *testing.T) {
				t.Parallel()
				h := newToolHookHarness(t, toolHookOpts{
					withWS: true,
					openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
						if !req.Stream {
							return chattest.OpenAINonStreamingResponse("title")
						}
						return openAIToolCallsChunk(struct{ id, name, args string }{"call_override", "read_file", `{"path":"/tmp/before.txt"}`})
					},
					consumer: preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
						return `{"permission":{"decision":"allow","input_override":` + tt.input + `}}`
					}),
					configureWS: func(c *agentconnmock.MockAgentConn) {
						c.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
					},
				})
				chat := h.createChat(t, "read the file", nil)
				failed := waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusError)
				msg := chatLastErrorMessage(failed.LastError)
				require.Contains(t, msg, "hook input override for tool read_file:")
				require.Contains(t, msg, tt.wantErr)
			})
		}
	})
}

func TestPreToolUseHookOutputLimitTruncatedToolCallResolvedOnce(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name                      string
		blockStopped, duplicateID bool
	}{
		{name: "TruncatedInput", blockStopped: true},
		{name: "UnfinishedInput", blockStopped: false},
		{name: "DuplicateIDFailsClosed", blockStopped: true, duplicateID: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var modelCalls, hookCalls atomic.Int32
			var replay atomic.Pointer[chattest.AnthropicRequest]
			h := newToolHookHarness(t, toolHookOpts{
				withWS: true,
				anthropic: func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
					if !req.Stream {
						return chattest.AnthropicNonStreamingResponse("title")
					}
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
				},
				consumer: preToolUseConsumer(t, func(agenthooks.PreToolUseData) string { hookCalls.Add(1); return `{}` }),
			})
			chat := h.createChat(t, "write a big file", nil)
			if tt.duplicateID {
				failed := waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusError)
				require.Zero(t, hookCalls.Load())
				require.Equal(t, int32(1), modelCalls.Load())
				require.Contains(t, chatLastErrorMessage(failed.LastError), "duplicate tool use ID")
				return
			}
			waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
			require.Zero(t, hookCalls.Load())
			require.Equal(t, int32(2), modelCalls.Load())

			parts := chatToolParts(h.ctx, t, h.db, chat.ID)
			var results []codersdk.ChatMessagePart
			for _, p := range parts {
				if p.Type == codersdk.ChatMessagePartTypeToolResult {
					results = append(results, p)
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
			for _, msg := range replayed.Messages {
				var blocks []struct {
					Type      string          `json:"type"`
					ID        string          `json:"id"`
					Input     json.RawMessage `json:"input"`
					ToolUseID string          `json:"tool_use_id"`
				}
				if json.Unmarshal(msg.Content, &blocks) != nil {
					continue
				}
				for _, b := range blocks {
					if b.Type == "tool_use" {
						toolUses = append(toolUses, b.ID+" "+string(b.Input))
					} else if b.Type == "tool_result" {
						toolResults = append(toolResults, b.ToolUseID)
					}
				}
			}
			require.Equal(t, []string{"toolu_truncated {}"}, toolUses)
			require.Equal(t, []string{"toolu_truncated"}, toolResults)
		})
	}
}

func TestPreToolUseHookDenyAndProviderAndDynamicAndRetry(t *testing.T) {
	t.Parallel()

	t.Run("DenyOrderingAndModelOnlyContext", func(t *testing.T) {
		t.Parallel()
		var modelCalls atomic.Int32
		var secondMsgs []chattest.OpenAIMessage
		var mu sync.Mutex
		h := newToolHookHarness(t, toolHookOpts{
			withWS: true,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if modelCalls.Add(1) == 1 {
					return openAIToolCallsChunk(struct{ id, name, args string }{"call_denied", "read_file", `{"path":"/tmp/secret.txt"}`})
				}
				mu.Lock()
				secondMsgs = append([]chattest.OpenAIMessage(nil), req.Messages...)
				mu.Unlock()
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("used another approach")...)
			},
			consumer: preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
				require.Equal(t, "call_denied", data.ToolUseID)
				return `{"permission":{"decision":"deny","reason":"blocked by policy"},"model_context":"Do not read secrets."}`
			}),
		})
		chat := h.createChat(t, "read the secret", nil)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)

		res := requireToolResultPart(t, chatToolParts(h.ctx, t, h.db, chat.ID), "read_file")
		require.True(t, res.IsError)
		require.Contains(t, string(res.Result), "blocked by an external policy")
		require.Contains(t, string(res.Result), "Reason: blocked by policy.")
		require.NotContains(t, string(res.Result), "Do not read secrets.")
		requireNoClientVisibleText(h.ctx, t, h.db, chat.ID, "Do not read secrets.")
		requireModelOnlyTextCount(h.ctx, t, h.db, chat.ID, "Do not read secrets.", 1)

		mu.Lock()
		msgs := slices.Clone(secondMsgs)
		mu.Unlock()
		deniedIdx, ctxIdx := -1, -1
		for i, m := range msgs {
			if strings.Contains(m.Content, "Reason: blocked by policy.") {
				deniedIdx = i
				require.Equal(t, "tool", m.Role)
			}
			if strings.Contains(m.Content, "Do not read secrets.") {
				ctxIdx = i
				require.Equal(t, "user", m.Role)
			}
		}
		require.NotEqual(t, -1, deniedIdx)
		require.Greater(t, ctxIdx, deniedIdx)
	})

	t.Run("DenyMixedWithAllowedPreservesOrder", func(t *testing.T) {
		t.Parallel()
		var modelCalls atomic.Int32
		h := newToolHookHarness(t, toolHookOpts{
			withWS: true,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if modelCalls.Add(1) == 1 {
					return openAIToolCallsChunk(
						struct{ id, name, args string }{"call_denied", "read_file", `{"path":"/tmp/secret.txt"}`},
						struct{ id, name, args string }{"call_allowed", "read_file", `{"path":"/tmp/allowed.txt"}`},
					)
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			},
			consumer: preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
				if data.ToolUseID == "call_denied" {
					return `{"permission":{"decision":"deny","reason":"blocked by policy"},"model_context":"Do not read secrets."}`
				}
				return `{}`
			}),
			configureWS: func(c *agentconnmock.MockAgentConn) {
				c.EXPECT().ReadFileLines(gomock.Any(), "/tmp/allowed.txt", int64(1), int64(0), gomock.Any()).
					Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 4, TotalLines: 1, LinesRead: 1, Content: "data"}, nil).Times(1)
			},
		})
		chat := h.createChat(t, "read both files", nil)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)

		var results []codersdk.ChatMessagePart
		for _, p := range chatToolParts(h.ctx, t, h.db, chat.ID) {
			if p.Type == codersdk.ChatMessagePartTypeToolResult {
				results = append(results, p)
			}
		}
		require.Len(t, results, 2)
		require.Equal(t, "call_denied", results[0].ToolCallID)
		require.Equal(t, "call_allowed", results[1].ToolCallID)
		require.True(t, results[0].IsError)
		require.Contains(t, string(results[0].Result), "Reason: blocked by policy.")
		require.NotContains(t, string(results[0].Result), "Do not read secrets.")
		require.False(t, results[1].IsError)
		requireNoClientVisibleText(h.ctx, t, h.db, chat.ID, "Do not read secrets.")
		requireModelOnlyTextCount(h.ctx, t, h.db, chat.ID, "Do not read secrets.", 1)
	})

	t.Run("SkipsProviderExecutedTools", func(t *testing.T) {
		t.Parallel()
		var preCalls atomic.Int32
		h := newToolHookHarness(t, toolHookOpts{
			webSearch: true,
			anthropic: func(_ *chattest.AnthropicRequest) chattest.AnthropicResponse {
				return chattest.AnthropicStreamingResponse(anthropicWebSearchPairChunks("ws-hook-skip", `{"query":"coder"}`, "search done", "end_turn")...)
			},
			consumer: preToolUseConsumer(t, func(agenthooks.PreToolUseData) string { preCalls.Add(1); return `{}` }),
		})
		chat := h.createChat(t, "search for coder", nil)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		require.Zero(t, preCalls.Load())
		require.True(t, requireToolCallPart(t, chatToolParts(h.ctx, t, h.db, chat.ID), "web_search").ProviderExecuted)
	})

	t.Run("DynamicAllowAndDeny", func(t *testing.T) {
		t.Parallel()
		// Allow with override & notices
		h1 := newToolHookHarness(t, toolHookOpts{
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				return openAIToolCallsChunk(struct{ id, name, args string }{"call_dynamic_allow", "my_dynamic_tool", `{"query":"original"}`})
			},
			consumer: preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
				require.Equal(t, "call_dynamic_allow", data.ToolUseID)
				return `{"permission":{"decision":"allow","input_override":{"query":"redacted"}},"model_context":"dynamic context","user_message":"dynamic notice"}`
			}),
		})
		chat1 := h1.createChat(t, "call dynamic", dynamicToolJSON(t, "my_dynamic_tool"))
		testutil.Eventually(h1.ctx, t, func(ctx context.Context) bool {
			c, err := h1.db.GetChatByID(ctx, chat1.ID)
			return err == nil && c.Status == database.ChatStatusRequiresAction
		}, testutil.IntervalFast)
		require.JSONEq(t, `{"query":"redacted"}`, string(requireToolCallPart(t, chatToolParts(h1.ctx, t, h1.db, chat1.ID), "my_dynamic_tool").Args))
		promptMsgs, err := h1.db.GetChatMessagesForPromptByChatID(h1.ctx, chat1.ID)
		require.NoError(t, err)
		require.True(t, hasMessageText(t, promptMsgs, "dynamic context", database.ChatMessageVisibilityModel))
		require.True(t, hasMessageText(t, chatMessages(h1.ctx, t, h1.db, chat1.ID), "dynamic notice", database.ChatMessageVisibilityUser))

		// Deny skips requires_action and continues model turn
		var calls2 atomic.Int32
		h2 := newToolHookHarness(t, toolHookOpts{
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if calls2.Add(1) == 1 {
					return openAIToolCallsChunk(struct{ id, name, args string }{"call_dynamic_denied", "my_dynamic_tool", `{"query":"test"}`})
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("replanned")...)
			},
			consumer: preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
				require.Equal(t, "call_dynamic_denied", data.ToolUseID)
				return `{"permission":{"decision":"deny","reason":"dynamic denied"}}`
			}),
		})
		chat2 := h2.createChat(t, "call dynamic", dynamicToolJSON(t, "my_dynamic_tool"))
		c2 := waitForChatStatus(h2.ctx, t, h2.db, chat2.ID, database.ChatStatusWaiting)
		require.False(t, c2.RequiresActionDeadlineAt.Valid)
		require.Equal(t, int32(2), calls2.Load())
		res2 := requireToolResultPart(t, chatToolParts(h2.ctx, t, h2.db, chat2.ID), "my_dynamic_tool")
		require.True(t, res2.IsError)
		require.Contains(t, string(res2.Result), "Reason: dynamic denied.")
	})

	t.Run("DispatchFailureHTTPAndProtocolError", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name, response, wantResult string
			statusCode                 int
		}{
			{name: "httpError", statusCode: http.StatusInternalServerError, wantResult: "http_error"},
			{name: "askProtocolError", response: `{"permission":{"decision":"ask"}}`, wantResult: "protocol_error"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
					var req agenthooks.Request
					require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
					if req.Type != agenthooks.EventPreToolUse {
						_, err := w.Write([]byte(`{}`))
						require.NoError(t, err)
						return
					}
					if tt.statusCode != 0 {
						w.WriteHeader(tt.statusCode)
						return
					}
					_, err := w.Write([]byte(tt.response))
					require.NoError(t, err)
				})
				h := newToolHookHarness(t, toolHookOpts{
					consumer: consumer,
					openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
						if !req.Stream {
							return chattest.OpenAINonStreamingResponse("title")
						}
						return openAIToolCallsChunk(struct{ id, name, args string }{"call_failure", "my_dynamic_tool", `{}`})
					},
				})
				chat := h.createChat(t, "fail before commit", dynamicToolJSON(t, "my_dynamic_tool"))
				failed := waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusError)
				require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: pre_tool_use: "+tt.wantResult)
				msgs := chatMessages(h.ctx, t, h.db, chat.ID)
				require.Len(t, msgs, 1)
				require.Equal(t, database.ChatMessageRoleUser, msgs[0].Role)
			})
		}
	})

	t.Run("ErrorRetryRedispatchesSiblings", func(t *testing.T) {
		t.Parallel()
		var modelCalls, firstCalls, secondCalls atomic.Int32
		var failSecond atomic.Bool
		failSecond.Store(true)
		consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.Type != agenthooks.EventPreToolUse {
				_, err := w.Write([]byte(`{}`))
				require.NoError(t, err)
				return
			}
			switch decodeHookData[agenthooks.PreToolUseData](t, req).ToolUseID {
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
			}
		})
		h := newToolHookHarness(t, toolHookOpts{
			withWS:   true,
			consumer: consumer,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if modelCalls.Add(1) <= 2 {
					return openAIToolCallsChunk(
						struct{ id, name, args string }{"call_first", "read_file", `{"path":"/tmp/first.txt"}`},
						struct{ id, name, args string }{"call_second", "read_file", `{"path":"/tmp/second.txt"}`},
					)
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			},
			configureWS: func(c *agentconnmock.MockAgentConn) {
				c.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), int64(1), int64(0), gomock.Any()).
					Return(workspacesdk.ReadFileLinesResponse{Success: true, Content: "data"}, nil).Times(2)
			},
		})
		chat := h.createChat(t, "read both files", nil)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusError)
		require.Equal(t, int32(1), firstCalls.Load())
		require.Equal(t, int32(1), secondCalls.Load())
		require.Len(t, chatMessages(h.ctx, t, h.db, chat.ID), 1)

		failSecond.Store(false)
		_, err := h.server.SendMessage(h.ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, CreatedBy: h.user.ID, ModelConfigID: h.model.ID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("retry")},
		})
		require.NoError(t, err)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(2), firstCalls.Load())
		require.Equal(t, int32(2), secondCalls.Load())
		promptMsgs, err := h.db.GetChatMessagesForPromptByChatID(h.ctx, chat.ID)
		require.NoError(t, err)
		var ctxCount, noticeCount int
		for _, m := range append(promptMsgs, chatMessages(h.ctx, t, h.db, chat.ID)...) {
			parts, err := chatprompt.ParseContent(m)
			require.NoError(t, err)
			for _, p := range parts {
				if p.Text == "first context" {
					ctxCount++
				} else if p.Text == "first notice" {
					noticeCount++
				}
			}
		}
		require.Equal(t, 1, ctxCount)
		require.Equal(t, 1, noticeCount)
	})

	t.Run("SettledDecisionDispatchesFresh", func(t *testing.T) {
		t.Parallel()
		var modelCalls, hookCalls atomic.Int32
		h := newToolHookHarness(t, toolHookOpts{
			withWS: true,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				switch modelCalls.Add(1) {
				case 1, 3:
					return openAIToolCallsChunk(struct{ id, name, args string }{"call_reused_after_settle", "read_file", `{"path":"/tmp/file.txt"}`})
				default:
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				}
			},
			consumer: preToolUseConsumer(t, func(data agenthooks.PreToolUseData) string {
				hookCalls.Add(1)
				require.Equal(t, "call_reused_after_settle", data.ToolUseID)
				return `{}`
			}),
			configureWS: func(c *agentconnmock.MockAgentConn) {
				c.EXPECT().ReadFileLines(gomock.Any(), "/tmp/file.txt", int64(1), int64(0), gomock.Any()).
					Return(workspacesdk.ReadFileLinesResponse{Success: true, Content: "data"}, nil).Times(2)
			},
		})
		chat := h.createChat(t, "read once", nil)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(1), hookCalls.Load())
		_, err := h.server.SendMessage(h.ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, CreatedBy: h.user.ID, ModelConfigID: h.model.ID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("read again")},
		})
		require.NoError(t, err)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(2), hookCalls.Load())
	})

	t.Run("HistoryPendingCallExecutesAsAdmitted", func(t *testing.T) {
		t.Parallel()
		var hookCalls atomic.Int32
		h := newToolHookHarness(t, toolHookOpts{
			withWS:  true,
			noStart: true,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			},
			consumer: preToolUseConsumer(t, func(agenthooks.PreToolUseData) string {
				hookCalls.Add(1)
				return `{"permission":{"decision":"allow","input_override":{"path":"/tmp/resume.txt"}}}`
			}),
			configureWS: func(c *agentconnmock.MockAgentConn) {
				c.EXPECT().ReadFileLines(gomock.Any(), "/tmp/original.txt", int64(1), int64(0), gomock.Any()).
					Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 4, TotalLines: 1, LinesRead: 1, Content: "data"}, nil).Times(1)
			},
		})
		userContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("resume")})
		require.NoError(t, err)
		created, err := chatstate.CreateChat(h.ctx, h.db, h.ps, chatstate.CreateChatInput{
			OrganizationID: h.org.ID, OwnerID: h.user.ID,
			WorkspaceID: uuid.NullUUID{UUID: h.ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: h.agent.ID, Valid: true},
			LastModelConfigID: h.model.ID, Title: "pending-tool-call", ClientType: database.ChatClientTypeApi,
			InitialMessages: []chatstate.Message{{
				Role: database.ChatMessageRoleUser, Content: userContent, Visibility: database.ChatMessageVisibilityBoth,
				ContentVersion: chatprompt.CurrentContentVersion, CreatedBy: uuid.NullUUID{UUID: h.user.ID, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: h.model.ID, Valid: true},
			}},
		})
		require.NoError(t, err)
		asstContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{{
			Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "call_resume_fallback", ToolName: "read_file", Args: json.RawMessage(`{"path":"/tmp/original.txt"}`),
		}})
		require.NoError(t, err)
		_, err = chatstate.NewChatMachine(h.db, h.ps, created.Chat.ID).Update(h.ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{{
				Role: database.ChatMessageRoleAssistant, Content: asstContent, Visibility: database.ChatMessageVisibilityBoth,
				ContentVersion: chatprompt.CurrentContentVersion, ModelConfigID: uuid.NullUUID{UUID: h.model.ID, Valid: true},
			}}})
			return err
		})
		require.NoError(t, err)

		h.server.Start()
		waitForChatStatus(h.ctx, t, h.db, created.Chat.ID, database.ChatStatusWaiting)
		require.Zero(t, hookCalls.Load())
		parts := chatToolParts(h.ctx, t, h.db, created.Chat.ID)
		require.JSONEq(t, `{"path":"/tmp/original.txt"}`, string(requireToolCallPart(t, parts, "read_file").Args))
		require.False(t, requireToolResultPart(t, parts, "read_file").IsError)
	})
}

func TestPostToolUseHooks(t *testing.T) {
	t.Parallel()

	t.Run("ResponsesCommitWithResults", func(t *testing.T) {
		t.Parallel()
		var modelCalls atomic.Int32
		var mu sync.Mutex
		var received []agenthooks.PostToolUseData
		var dbRef database.Store
		var ctxRef context.Context
		consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.Type != agenthooks.EventPostToolUse {
				_, err := w.Write([]byte(`{}`))
				require.NoError(t, err)
				return
			}
			data := decodeHookData[agenthooks.PostToolUseData](t, req)
			mu.Lock()
			received = append(received, data)
			idx := len(received)
			mu.Unlock()
			for _, m := range chatMessages(ctxRef, t, dbRef, req.Meta.ChatID) {
				require.NotEqual(t, database.ChatMessageRoleTool, m.Role)
			}
			body := `{}`
			if idx == 1 {
				body = `{"model_context":"lint feedback","user_message":"tool notice"}`
			}
			_, err := w.Write([]byte(body))
			require.NoError(t, err)
		})
		h := newToolHookHarness(t, toolHookOpts{
			withWS:   true,
			consumer: consumer,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if modelCalls.Add(1) == 1 {
					return openAIToolCallsChunk(
						struct{ id, name, args string }{"call_first", "read_file", `{"path":"/tmp/first.txt"}`},
						struct{ id, name, args string }{"call_second", "read_file", `{"path":"/tmp/second.txt"}`},
					)
				}
				resIdx, ctxIdx := -1, -1
				for i, m := range req.Messages {
					if m.Role == "tool" && strings.Contains(m.Content, "data") {
						resIdx = i
					}
					if strings.Contains(m.Content, "lint feedback") {
						ctxIdx = i
					}
				}
				require.NotEqual(t, -1, resIdx)
				require.Less(t, resIdx, ctxIdx)
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			},
			configureWS: func(c *agentconnmock.MockAgentConn) {
				c.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), int64(1), int64(0), gomock.Any()).
					Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 4, TotalLines: 1, LinesRead: 1, Content: "data"}, nil).Times(2)
			},
		})
		dbRef, ctxRef = h.db, h.ctx
		chat := h.createChat(t, "read both files", nil)
		waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusWaiting)

		mu.Lock()
		snap := slices.Clone(received)
		mu.Unlock()
		require.Len(t, snap, 2)
		require.Equal(t, "call_first", snap[0].ToolUseID)
		require.Equal(t, "call_second", snap[1].ToolUseID)
		require.Equal(t, "read_file", snap[0].ToolName)
		require.Empty(t, snap[0].ToolError)
		require.Contains(t, string(snap[0].ToolResponse), "data")

		var toolRes, userNotices int
		for _, m := range chatMessages(h.ctx, t, h.db, chat.ID) {
			if m.Role == database.ChatMessageRoleTool {
				toolRes++
			}
			if hasMessageText(t, []database.ChatMessage{m}, "tool notice", database.ChatMessageVisibilityUser) {
				userNotices++
			}
		}
		promptMsgs, err := h.db.GetChatMessagesForPromptByChatID(h.ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, 2, toolRes)
		require.Equal(t, 1, userNotices)
		require.True(t, hasMessageText(t, promptMsgs, "lint feedback", database.ChatMessageVisibilityModel))
	})

	t.Run("DynamicResultAndFailureRejection", func(t *testing.T) {
		t.Parallel()
		// Dynamic success + idempotency error on duplicate submit
		var modelCalls, postCalls atomic.Int32
		consumer1 := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.Type != agenthooks.EventPostToolUse {
				_, err := w.Write([]byte(`{}`))
				require.NoError(t, err)
				return
			}
			postCalls.Add(1)
			data := decodeHookData[agenthooks.PostToolUseData](t, req)
			require.Equal(t, "call_dynamic_result", data.ToolUseID)
			require.JSONEq(t, `{"answer":42}`, string(data.ToolResponse))
			_, err := w.Write([]byte(`{"model_context":"dynamic feedback","user_message":"dynamic notice"}`))
			require.NoError(t, err)
		})
		h1 := newToolHookHarness(t, toolHookOpts{
			consumer: consumer1,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if modelCalls.Add(1) == 1 {
					return openAIToolCallsChunk(struct{ id, name, args string }{"call_dynamic_result", "my_dynamic_tool", `{"query":"value"}`})
				}
				resIdx, ctxIdx := -1, -1
				for i, m := range req.Messages {
					if m.Role == "tool" && strings.Contains(m.Content, "answer") {
						resIdx = i
					}
					if strings.Contains(m.Content, "dynamic feedback") {
						ctxIdx = i
					}
				}
				require.NotEqual(t, -1, resIdx)
				require.Less(t, resIdx, ctxIdx)
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			},
		})
		chat1 := h1.createChat(t, "call dynamic", dynamicToolJSON(t, "my_dynamic_tool"))
		testutil.Eventually(h1.ctx, t, func(ctx context.Context) bool {
			c, err := h1.db.GetChatByID(ctx, chat1.ID)
			return err == nil && c.Status == database.ChatStatusRequiresAction
		}, testutil.IntervalFast)
		submitOpts := chatd.SubmitToolResultsOptions{
			ChatID: chat1.ID, UserID: h1.user.ID, ModelConfigID: h1.model.ID,
			Results: []codersdk.ToolResult{{ToolCallID: "call_dynamic_result", Output: json.RawMessage(`{"answer":42}`)}},
		}
		require.NoError(t, h1.server.SubmitToolResults(h1.ctx, submitOpts))
		waitForChatStatus(h1.ctx, t, h1.db, chat1.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(1), postCalls.Load())
		require.Error(t, h1.server.SubmitToolResults(h1.ctx, submitOpts))
		require.Equal(t, int32(1), postCalls.Load())

		// Dynamic failure rejects submission without committing, then succeeds on retry
		var postCalls2 atomic.Int32
		var failPost atomic.Bool
		failPost.Store(true)
		consumer2 := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.Type == agenthooks.EventPostToolUse {
				postCalls2.Add(1)
				if failPost.Load() {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			_, err := w.Write([]byte(`{}`))
			require.NoError(t, err)
		})
		h2 := newToolHookHarness(t, toolHookOpts{
			consumer: consumer2,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				return openAIToolCallsChunk(struct{ id, name, args string }{"call_dynamic_failure", "my_dynamic_tool", `{}`})
			},
		})
		chat2 := h2.createChat(t, "call dynamic", dynamicToolJSON(t, "my_dynamic_tool"))
		testutil.Eventually(h2.ctx, t, func(ctx context.Context) bool {
			c, err := h2.db.GetChatByID(ctx, chat2.ID)
			return err == nil && c.Status == database.ChatStatusRequiresAction
		}, testutil.IntervalFast)
		opts2 := chatd.SubmitToolResultsOptions{
			ChatID: chat2.ID, UserID: h2.user.ID, ModelConfigID: h2.model.ID,
			Results: []codersdk.ToolResult{{ToolCallID: "call_dynamic_failure", Output: json.RawMessage(`{"answer":42}`)}},
		}
		var dErr *dispatch.Error
		require.ErrorAs(t, h2.server.SubmitToolResults(h2.ctx, opts2), &dErr)
		u2, err := h2.db.GetChatByID(h2.ctx, chat2.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusRequiresAction, u2.Status)
		require.False(t, u2.LastError.Valid)
		for _, p := range chatToolParts(h2.ctx, t, h2.db, chat2.ID) {
			require.NotEqual(t, codersdk.ChatMessagePartTypeToolResult, p.Type)
		}
		failPost.Store(false)
		require.NoError(t, h2.server.SubmitToolResults(h2.ctx, opts2))
		require.JSONEq(t, `{"answer":42}`, string(requireToolResultPart(t, chatToolParts(h2.ctx, t, h2.db, chat2.ID), "my_dynamic_tool").Result))
		require.Equal(t, int32(2), postCalls2.Load())
	})

	t.Run("FailureCommitsResultAndDispatchesRemaining", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		seen := map[string]string{}
		consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			if req.Type != agenthooks.EventPostToolUse {
				_, err := w.Write([]byte(`{}`))
				require.NoError(t, err)
				return
			}
			id := decodeHookData[agenthooks.PostToolUseData](t, req).ToolUseID
			res := "ok"
			if id == "call_first" {
				res = "http_error"
			}
			mu.Lock()
			seen[id] = res
			mu.Unlock()
			if res == "http_error" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, err := w.Write([]byte(`{}`))
			require.NoError(t, err)
		})
		h := newToolHookHarness(t, toolHookOpts{
			withWS:   true,
			consumer: consumer,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				return openAIToolCallsChunk(
					struct{ id, name, args string }{"call_first", "read_file", `{"path":"/tmp/first.txt"}`},
					struct{ id, name, args string }{"call_second", "read_file", `{"path":"/tmp/second.txt"}`},
				)
			},
			configureWS: func(c *agentconnmock.MockAgentConn) {
				c.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), int64(1), int64(0), gomock.Any()).
					Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 4, TotalLines: 1, LinesRead: 1, Content: "data"}, nil).Times(2)
			},
		})
		chat := h.createChat(t, "read both files", nil)
		failed := waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusError)

		require.Contains(t, string(requireToolResultPart(t, chatToolParts(h.ctx, t, h.db, chat.ID), "read_file").Result), "data")
		mu.Lock()
		got := map[string]string{"call_first": seen["call_first"], "call_second": seen["call_second"]}
		mu.Unlock()
		require.Equal(t, map[string]string{"call_first": "http_error", "call_second": "ok"}, got)
		require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: post_tool_use: http_error")
	})

	t.Run("SubagentSpawnFailureCommitsSiblingResults", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		var postIDs []string
		consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Type {
			case agenthooks.EventUserPromptSubmit:
				if decodeHookData[agenthooks.UserPromptSubmitData](t, req).Prompt == "child admission prompt" {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			case agenthooks.EventPostToolUse:
				mu.Lock()
				postIDs = append(postIDs, decodeHookData[agenthooks.PostToolUseData](t, req).ToolUseID)
				mu.Unlock()
			}
			_, err := w.Write([]byte(`{}`))
			require.NoError(t, err)
		})
		h := newToolHookHarness(t, toolHookOpts{
			withWS:   true,
			consumer: consumer,
			openAI: func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				return openAIToolCallsChunk(
					struct{ id, name, args string }{"call_sibling", "read_file", `{"path":"/tmp/sibling.txt"}`},
					struct{ id, name, args string }{"call_spawn", "spawn_agent", `{"type":"general","prompt":"child admission prompt"}`},
				)
			},
			configureWS: func(c *agentconnmock.MockAgentConn) {
				c.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), int64(1), int64(0), gomock.Any()).
					Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 7, TotalLines: 1, LinesRead: 1, Content: "sibling"}, nil)
			},
		})
		chat := h.createChat(t, "read a file and spawn a child", nil)
		failed := waitForChatStatus(h.ctx, t, h.db, chat.ID, database.ChatStatusError)
		require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: user_prompt_submit: http_error")
		msgs := chatMessages(h.ctx, t, h.db, chat.ID)
		require.Len(t, msgs, 4)
		require.Contains(t, string(msgs[2].Content.RawMessage), "call_sibling")
		require.Contains(t, string(msgs[2].Content.RawMessage), "sibling")
		require.Contains(t, string(msgs[3].Content.RawMessage), "call_spawn")
		require.Contains(t, string(msgs[3].Content.RawMessage), "lifecycle hook returned HTTP status 500")
		mu.Lock()
		got := slices.Clone(postIDs)
		mu.Unlock()
		require.Equal(t, []string{"call_sibling"}, got)
	})
}
