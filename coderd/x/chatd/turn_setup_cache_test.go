package chatd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
)

func jsonRPCRequestMethod(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return ""
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var req struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(body, &req)
	return req.Method
}

func TestActiveServer_TurnSetupReuseAndInvalidation(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	// Stateful MCP server that counts initialize handshakes and lets the test
	// inject a session-expired POST 404 to trigger mid-turn invalidation.
	var mcpInits atomic.Int32
	var forceSession404 atomic.Bool
	mcpSrv := newTestMCPServer("reuse-mcp")
	addTestMCPTextTool(mcpSrv, "echo", "Echoes the input", "echo: ")
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpSrv
	}, &mcp.StreamableHTTPOptions{Stateless: false})
	mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && jsonRPCRequestMethod(r) == "initialize" {
			mcpInits.Add(1)
		}
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" && forceSession404.CompareAndSwap(true, false) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"session expired"}}`))
			return
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(mcpTS.Close)

	// Turn 1: two tool rounds (MCP echo + workspace read_file), then final text.
	// Turn 2 (new user message): first MCP call hits a 404 session expiry,
	// marking the setup stale so the next step rebuilds and the second call succeeds.
	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		switch streamStep.Add(1) {
		case 1:
			return chattest.OpenAIStreamingResponse(
				chattest.OpenAIToolCallChunk("reuse-mcp__echo", `{"input":"step1"}`),
			)
		case 2:
			return chattest.OpenAIStreamingResponse(
				chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/a.txt"}`),
			)
		case 3:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("turn 1 done")...)
		case 4:
			forceSession404.Store(true)
			return chattest.OpenAIStreamingResponse(
				chattest.OpenAIToolCallChunk("reuse-mcp__echo", `{"input":"stale"}`),
			)
		case 5:
			return chattest.OpenAIStreamingResponse(
				chattest.OpenAIToolCallChunk("reuse-mcp__echo", `{"input":"recovered"}`),
			)
		default:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("turn 2 done")...)
		}
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	mcpConfig := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: org.ID,
		DisplayName:    "Reuse MCP",
		Slug:           "reuse-mcp",
		Url:            mcpTS.URL,
		CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
	})
	ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)

	ctrl := gomock.NewController(t)
	mockConn := agentconnmock.NewMockAgentConn(ctrl)
	setupToolExecutionAgentConn(t, mockConn)
	mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/a.txt", int64(1), int64(0), gomock.Any()).
		Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 4, TotalLines: 1, LinesRead: 1, Content: "1\thi"}, nil).
		Times(1)

	var agentDials atomic.Int32
	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			assert.Equal(t, dbAgent.ID, agentID)
			agentDials.Add(1)
			return mockConn, func() {}, nil
		}
	})

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		WorkspaceID:    uuid.NullUUID{UUID: ws.ID, Valid: true},
		AgentID:        uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
		Title:          "turn-setup-reuse-test",
		ModelConfigID:  model.ID,
		MCPServerIDs:   []uuid.UUID{mcpConfig.ID},
		InitialUserContent: []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("run turn 1"),
		},
	})
	require.NoError(t, err)

	// Turn 1 runs 6 generation steps (assistant, MCP tool, assistant, read_file,
	// assistant, finish_turn) and must initialize MCP and dial the agent once.
	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(1), mcpInits.Load(), "turn 1 must reuse one MCP session across all tool rounds")
	require.Equal(t, int32(1), agentDials.Load(), "turn 1 must reuse one workspace agent dial across plan path and read_file")

	// Turn 2 starts a fresh setup (new user message) -> init #2.
	// Its first MCP call gets a session-bearing POST 404 -> marks stale -> rebuilds
	// before the next step -> init #3, and the subsequent echo call succeeds.
	_, err = server.SendMessage(ctx, chatd.SendMessageOptions{
		ChatID:    chat.ID,
		CreatedBy: user.ID,
		Content:   []codersdk.ChatMessagePart{codersdk.ChatMessageText("run turn 2")},
	})
	require.NoError(t, err)

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(3), mcpInits.Load(), "new turn and mid-turn 404 invalidation must each trigger one fresh MCP connect")

	msgs, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	var recoveredFound bool
	for _, msg := range msgs {
		if msg.Role != database.ChatMessageRoleTool {
			continue
		}
		parts, parseErr := chatprompt.ParseContent(msg)
		require.NoError(t, parseErr)
		for _, part := range parts {
			if part.Type == codersdk.ChatMessagePartTypeToolResult &&
				part.ToolName == "reuse-mcp__echo" &&
				strings.Contains(string(part.Result), "echo: recovered") {
				recoveredFound = true
			}
		}
	}
	require.True(t, recoveredFound, "rebuilt MCP session must succeed on the next tool call")
}

func TestActiveServer_TurnSetupRebuildsOnConfigChange(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var mcpInits atomic.Int32
	mcpSrv := newTestMCPServer("cfg-mcp")
	addTestMCPTextTool(mcpSrv, "echo", "Echoes the input", "echo: ")
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpSrv
	}, &mcp.StreamableHTTPOptions{Stateless: false})
	mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && jsonRPCRequestMethod(r) == "initialize" {
			mcpInits.Add(1)
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(mcpTS.Close)

	// Step 1 emits an MCP tool call and parks turnSetup before committing.
	// Step 2 (tool execution) reuses that parked setup; during the tool call we
	// update the chat's MCP server selection in DB, so Step 3 (next assistant
	// call) pops the parked setup, detects the configKey mismatch, and rebuilds.
	toolMutate := make(chan func(), 1)
	var mutated atomic.Bool
	mutatingMCP := newTestMCPServer("mutate-mcp")
	mutatingMCP.AddTool(&mcp.Tool{
		Name:        "mutate",
		Description: "Mutates chat config mid-turn",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		select {
		case fn := <-toolMutate:
			fn()
			mutated.Store(true)
		default:
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "mutated"}}}, nil
	})
	mutatingHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mutatingMCP
	}, &mcp.StreamableHTTPOptions{Stateless: false})
	mutatingTS := httptest.NewServer(mutatingHandler)
	t.Cleanup(mutatingTS.Close)

	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		switch streamStep.Add(1) {
		case 1:
			return chattest.OpenAIStreamingResponse(
				chattest.OpenAIToolCallChunk("mutate-mcp__mutate", `{}`),
			)
		default:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("rebuilt reply")...)
		}
	})

	user, org, model1 := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	mcpConfig := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: org.ID,
		DisplayName:    "Cfg MCP",
		Slug:           "cfg-mcp",
		Url:            mcpTS.URL,
		CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
	})
	mutatingConfig := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: org.ID,
		DisplayName:    "Mutate MCP",
		Slug:           "mutate-mcp",
		Url:            mutatingTS.URL,
		CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
	})

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})

	var chatID atomic.Value
	chatIDReady := make(chan struct{})
	toolMutate <- func() {
		<-chatIDReady
		id := chatID.Load().(uuid.UUID)
		_, updateErr := db.UpdateChatMCPServerIDs(ctx, database.UpdateChatMCPServerIDsParams{
			ID:           id,
			MCPServerIDs: []uuid.UUID{mcpConfig.ID},
		})
		require.NoError(t, updateErr)
	}

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		Title:          "turn-setup-config-change-test",
		ModelConfigID:  model1.ID,
		MCPServerIDs:   []uuid.UUID{mcpConfig.ID, mutatingConfig.ID},
		InitialUserContent: []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("mutate mid-turn"),
		},
	})
	require.NoError(t, err)
	chatID.Store(chat.ID)
	close(chatIDReady)

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.True(t, mutated.Load(), "mutate tool must have executed")
	// Init #1 for assistant step 1 (reused on tool step 2), then init #2 on
	// assistant step 3 because the parked setup's configKey mismatched the
	// updated MCPServerIDs.
	require.Equal(t, int32(2), mcpInits.Load(), "changing chat MCP config mid-turn must invalidate the parked setup and rebuild")
}

func TestActiveServer_TurnSetupRebuildsOnSteer(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var mcpInits atomic.Int32
	mcpSrv := newTestMCPServer("steer-mcp")
	addTestMCPTextTool(mcpSrv, "echo", "Echoes the input", "echo: ")
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpSrv
	}, &mcp.StreamableHTTPOptions{Stateless: false})
	mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && jsonRPCRequestMethod(r) == "initialize" {
			mcpInits.Add(1)
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(mcpTS.Close)

	// Pause the first assistant stream until the test delivers a steer message,
	// then finish. The steer changes turnPromptKey so the post-steer step must
	// rebuild the setup instead of reusing the pre-steer one.
	firstStreamStarted := make(chan struct{})
	releaseFirstStream := make(chan struct{})
	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		switch streamStep.Add(1) {
		case 1:
			close(firstStreamStarted)
			<-releaseFirstStream
			return chattest.OpenAIStreamingResponse(
				chattest.OpenAIToolCallChunk("steer-mcp__echo", `{"input":"before steer"}`),
			)
		default:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("steered reply")...)
		}
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	mcpConfig := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: org.ID,
		DisplayName:    "Steer MCP",
		Slug:           "steer-mcp",
		Url:            mcpTS.URL,
		CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
	})

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		Title:          "turn-setup-steer-test",
		ModelConfigID:  model.ID,
		MCPServerIDs:   []uuid.UUID{mcpConfig.ID},
		InitialUserContent: []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("initial prompt"),
		},
	})
	require.NoError(t, err)

	testutil.TryReceive(ctx, t, firstStreamStarted)
	sent, err := server.SendMessage(ctx, chatd.SendMessageOptions{
		ChatID:       chat.ID,
		CreatedBy:    user.ID,
		Content:      []codersdk.ChatMessagePart{codersdk.ChatMessageText("change course")},
		BusyBehavior: chatd.SendMessageBusyBehaviorSteer,
	})
	require.NoError(t, err)
	require.True(t, sent.Queued)
	close(releaseFirstStream)

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	// Init #1 before steer, init #2 after steer is delivered before the second assistant call.
	require.Equal(t, int32(2), mcpInits.Load(), "delivering a steer must invalidate the cached setup and rebuild")
}

func TestActiveServer_TurnSetupReusesAfterLazyAgentBindAndContextPin(t *testing.T) {
	t.Parallel()

	for _, withSnapshot := range []bool{false, true} {
		name := "NoSnapshot"
		if withSnapshot {
			name = "WithSnapshot"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			db, ps := dbtestutil.NewDB(t)

			var mcpInits atomic.Int32
			mcpSrv := newTestMCPServer("lazy-mcp")
			addTestMCPTextTool(mcpSrv, "echo", "Echoes the input", "echo: ")
			mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
				return mcpSrv
			}, &mcp.StreamableHTTPOptions{Stateless: false})
			mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && jsonRPCRequestMethod(r) == "initialize" {
					mcpInits.Add(1)
				}
				mcpHandler.ServeHTTP(w, r)
			}))
			t.Cleanup(mcpTS.Close)

			var streamStep atomic.Int32
			openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				switch streamStep.Add(1) {
				case 1:
					return chattest.OpenAIStreamingResponse(
						chattest.OpenAIToolCallChunk("lazy-mcp__echo", `{"input":"one"}`),
					)
				case 2:
					return chattest.OpenAIStreamingResponse(
						chattest.OpenAIToolCallChunk("lazy-mcp__echo", `{"input":"two"}`),
					)
				default:
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				}
			})

			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
			mcpConfig := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
				OrganizationID: org.ID,
				DisplayName:    "Lazy MCP",
				Slug:           "lazy-mcp",
				Url:            mcpTS.URL,
				CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
				UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			})
			ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
			if withSnapshot {
				_, err := db.UpsertWorkspaceAgentContextSnapshot(ctx, database.UpsertWorkspaceAgentContextSnapshotParams{
					WorkspaceAgentID: dbAgent.ID,
					AggregateHash:    []byte("snap-hash-1"),
				})
				require.NoError(t, err)
			}

			ctrl := gomock.NewController(t)
			mockConn := agentconnmock.NewMockAgentConn(ctrl)
			setupToolExecutionAgentConn(t, mockConn)

			server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
				cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					assert.Equal(t, dbAgent.ID, agentID)
					return mockConn, func() {}, nil
				}
			})

			// Create the chat with WorkspaceID but NO AgentID so step 1 lazily binds
			// the agent (and pins the context snapshot when present) inside buildTurnSetup.
			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID,
				OwnerID:        user.ID,
				WorkspaceID:    uuid.NullUUID{UUID: ws.ID, Valid: true},
				Title:          "lazy-bind-reuse-test",
				ModelConfigID:  model.ID,
				MCPServerIDs:   []uuid.UUID{mcpConfig.ID},
				InitialUserContent: []codersdk.ChatMessagePart{
					codersdk.ChatMessageText("run two tools"),
				},
			})
			require.NoError(t, err)

			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
			require.Equal(t, int32(1), mcpInits.Load(), "setup built during lazy agent bind and first-turn pin must be reused across all steps")
		})
	}
}
