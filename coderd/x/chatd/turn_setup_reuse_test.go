package chatd_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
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

type countingMCPFixture struct {
	config          database.MCPServerConfig
	inits           *atomic.Int32
	forceSession404 *atomic.Bool
}

func newCountingMCPServer(
	t *testing.T,
	db database.Store,
	orgID, userID uuid.UUID,
	slug string,
) countingMCPFixture {
	t.Helper()
	var inits atomic.Int32
	var force404 atomic.Bool
	srv := newTestMCPServer(slug)
	addTestMCPTextTool(srv, "echo", "Echoes the input", "echo: ")
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, &mcp.StreamableHTTPOptions{Stateless: false})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && jsonRPCRequestMethod(r) == "initialize" {
			inits.Add(1)
		}
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" && force404.CompareAndSwap(true, false) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"session expired"}}`))
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: orgID,
		DisplayName:    slug,
		Slug:           slug,
		Url:            ts.URL,
		CreatedBy:      uuid.NullUUID{UUID: userID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: userID, Valid: true},
	})
	return countingMCPFixture{config: cfg, inits: &inits, forceSession404: &force404}
}

func TestActiveServer_TurnSetupReuseAndInvalidation(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var mcpFix countingMCPFixture
	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		switch streamStep.Add(1) {
		case 1:
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("reuse-mcp__echo", `{"input":"step1"}`))
		case 2:
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/a.txt"}`))
		case 3:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("turn 1 done")...)
		case 4:
			mcpFix.forceSession404.Store(true)
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("reuse-mcp__echo", `{"input":"stale"}`))
		case 5:
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("reuse-mcp__echo", `{"input":"recovered"}`))
		default:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("turn 2 done")...)
		}
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	mcpFix = newCountingMCPServer(t, db, org.ID, user.ID, "reuse-mcp")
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
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
		AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
		Title:              "turn-setup-reuse-test",
		ModelConfigID:      model.ID,
		MCPServerIDs:       []uuid.UUID{mcpFix.config.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("run turn 1")},
	})
	require.NoError(t, err)

	// Turn 1 runs 6 steps (assistant, MCP tool, assistant, read_file, assistant,
	// finish) and must initialize MCP and dial the workspace agent once.
	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(1), mcpFix.inits.Load(), "turn 1 must reuse one MCP session across tool rounds")
	require.Equal(t, int32(1), agentDials.Load(), "turn 1 must reuse one workspace agent dial")

	// Turn 2 builds fresh (init #2); injected 404 marks stale -> rebuilds (init #3) -> recovers.
	_, err = server.SendMessage(ctx, chatd.SendMessageOptions{
		ChatID:    chat.ID,
		CreatedBy: user.ID,
		Content:   []codersdk.ChatMessagePart{codersdk.ChatMessageText("run turn 2")},
	})
	require.NoError(t, err)

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(3), mcpFix.inits.Load(), "new turn and mid-turn 404 invalidation must each trigger one fresh MCP connect")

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
	mutatingTS := httptest.NewServer(mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return mutatingMCP },
		&mcp.StreamableHTTPOptions{Stateless: false},
	))
	t.Cleanup(mutatingTS.Close)

	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if streamStep.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("mutate-mcp__mutate", `{}`))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("rebuilt reply")...)
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	mcpFix := newCountingMCPServer(t, db, org.ID, user.ID, "cfg-mcp")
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

	var chatID uuid.UUID
	chatIDReady := make(chan struct{})
	signalChatIDReady := sync.OnceFunc(func() { close(chatIDReady) })
	defer signalChatIDReady()
	toolMutate <- func() {
		<-chatIDReady
		_, updateErr := db.UpdateChatMCPServerIDs(ctx, database.UpdateChatMCPServerIDsParams{
			ID:           chatID,
			MCPServerIDs: []uuid.UUID{mcpFix.config.ID},
		})
		assert.NoError(t, updateErr)
	}

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "turn-setup-config-change-test",
		ModelConfigID:      model.ID,
		MCPServerIDs:       []uuid.UUID{mcpFix.config.ID, mutatingConfig.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("mutate mid-turn")},
	})
	require.NoError(t, err)
	chatID = chat.ID
	signalChatIDReady()

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.True(t, mutated.Load())
	require.Equal(t, int32(2), mcpFix.inits.Load(), "mid-turn chat MCP config change must rebuild setup")
}

func TestActiveServer_TurnSetupRebuildsOnSteer(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	firstStreamStarted := make(chan struct{})
	releaseFirstStream := make(chan struct{})
	unblockFirstStream := sync.OnceFunc(func() { close(releaseFirstStream) })
	defer unblockFirstStream()
	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if streamStep.Add(1) == 1 {
			close(firstStreamStarted)
			<-releaseFirstStream
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("steer-mcp__echo", `{"input":"before steer"}`))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("steered reply")...)
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	mcpFix := newCountingMCPServer(t, db, org.ID, user.ID, "steer-mcp")

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "turn-setup-steer-test",
		ModelConfigID:      model.ID,
		MCPServerIDs:       []uuid.UUID{mcpFix.config.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("initial prompt")},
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
	unblockFirstStream()

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(2), mcpFix.inits.Load(), "delivering a steer must start a fresh turn setup")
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

			var streamStep atomic.Int32
			openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				switch streamStep.Add(1) {
				case 1:
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("lazy-mcp__echo", `{"input":"one"}`))
				case 2:
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("lazy-mcp__echo", `{"input":"two"}`))
				default:
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				}
			})

			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
			mcpFix := newCountingMCPServer(t, db, org.ID, user.ID, "lazy-mcp")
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

			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID:     org.ID,
				OwnerID:            user.ID,
				WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
				Title:              "lazy-bind-reuse-test",
				ModelConfigID:      model.ID,
				MCPServerIDs:       []uuid.UUID{mcpFix.config.ID},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("run two tools")},
			})
			require.NoError(t, err)

			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
			require.Equal(t, int32(1), mcpFix.inits.Load(), "setup built during lazy agent bind and first-turn pin must be reused across all steps")
		})
	}
}

func TestActiveServer_TurnSetupRebuildsAroundAdvisorBatch(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		switch streamStep.Add(1) {
		case 1:
			// Step 1: parent calls advisor tool.
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("advisor", `{"question":"check plan"}`))
		case 2:
			// Step 2: nested advisor completion.
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("advisor guidance")...)
		default:
			// Step 3: parent replies after advisor tool result.
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("final answer")...)
		}
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	seedAdvisorConfig(ctx, t, db, codersdk.AdvisorConfig{
		Enabled:         true,
		MaxUsesPerRun:   3,
		MaxOutputTokens: 4096,
	})
	mcpFix := newCountingMCPServer(t, db, org.ID, user.ID, "advisor-mcp")

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "turn-setup-advisor-test",
		ModelConfigID:      model.ID,
		MCPServerIDs:       []uuid.UUID{mcpFix.config.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("ask advisor")},
	})
	require.NoError(t, err)

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	// Init 1: initial assistant step. Init 2: advisor tool batch (must not reuse).
	// Init 3: post-advisor assistant step (advisor batch must not keep setup).
	require.Equal(t, int32(3), mcpFix.inits.Load(), "advisor tool step must rebuild before and after execution")
}

func TestActiveServer_TurnSetupRebuildsOnWorkspaceReadyWithoutIDChange(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if streamStep.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("start_workspace", `{}`))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("workspace ready")...)
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	mcpFix := newCountingMCPServer(t, db, org.ID, user.ID, "ws-mcp")

	// Seed a workspace whose latest build is running and has no agent row yet
	// (matching the real state during a workspace start build). During step 1,
	// ensureWorkspaceAgent finds no usable agent so configBaseline freezes
	// WorkspaceID=ws, BuildID=build, AgentID=nil. When start_workspace runs,
	// publishBuildBinding writes the same (ws, build, AgentID=nil), leaving all
	// config columns unchanged, and calls onChatUpdated (setting markSetupStale).
	// Because WorkspaceID, BuildID, and AgentID stay identical across the tool
	// step, only markSetupStale triggers the setup rebuild.
	tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	tpl := dbgen.Template(t, db, database.Template{
		CreatedBy:       user.ID,
		OrganizationID:  org.ID,
		ActiveVersionID: tv.ID,
	})
	ws := dbgen.Workspace(t, db, database.WorkspaceTable{
		TemplateID:     tpl.ID,
		OwnerID:        user.ID,
		OrganizationID: org.ID,
	})
	pj := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		InitiatorID:    user.ID,
		OrganizationID: org.ID,
		StartedAt:      sql.NullTime{Time: time.Now(), Valid: true},
		CompletedAt:    sql.NullTime{},
	})
	build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		TemplateVersionID: tv.ID,
		WorkspaceID:       ws.ID,
		JobID:             pj.ID,
		Transition:        database.WorkspaceTransitionStart,
	})
	res := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		Transition: database.WorkspaceTransitionStart,
		JobID:      pj.ID,
	})

	ctrl := gomock.NewController(t)
	mockConn := agentconnmock.NewMockAgentConn(ctrl)
	setupToolExecutionAgentConn(t, mockConn)

	completeBuildOnce := sync.OnceFunc(func() {
		err := db.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          pj.ID,
			UpdatedAt:   time.Now(),
			CompletedAt: sql.NullTime{Time: time.Now(), Valid: true},
		})
		assert.NoError(t, err)
	})

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		cfg.BuildWorkspace = func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
			t.Fatal("start_workspace must wait on the in-progress build instead of starting a new one")
			return codersdk.WorkspaceBuild{}, nil
		}
		cfg.AgentConn = func(_ context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			return mockConn, func() {}, nil
		}
	})

	// Subscribe to the owner's watch channel before creating the chat so we
	// detect the exact status_change event emitted by start_workspace's
	// publishBuildBinding(onChatUpdated) once it has observed JobStatus=running
	// and entered waitForBuild.
	unsubWatch, err := ps.Subscribe(coderdpubsub.ChatWatchEventChannel(user.ID), func(_ context.Context, payload []byte) {
		var evt codersdk.ChatWatchEvent
		if json.Unmarshal(payload, &evt) == nil && evt.Kind == codersdk.ChatWatchEventKindStatusChange {
			completeBuildOnce()
		}
	})
	require.NoError(t, err)
	defer unsubWatch()

	// Pre-bind chat to ws and build with AgentID=nil (matching publishBuildBinding).
	// No config column changes across the start_workspace step; only
	// markSetupStale in onChatUpdated invalidates reuse.
	_ = res
	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
		BuildID:            uuid.NullUUID{UUID: build.ID, Valid: true},
		Title:              "turn-setup-start-workspace-test",
		ModelConfigID:      model.ID,
		MCPServerIDs:       []uuid.UUID{mcpFix.config.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("wait for workspace")},
	})
	require.NoError(t, err)

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	after, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, chat.WorkspaceID, after.WorkspaceID, "WorkspaceID must remain unchanged")
	require.Equal(t, chat.BuildID, after.BuildID, "BuildID must remain unchanged")
	require.Equal(t, chat.AgentID, after.AgentID, "AgentID must remain unchanged")
	require.Equal(t, int32(2), mcpFix.inits.Load(), "onChatUpdated after start_workspace ready must mark setup stale and rebuild")
}

func TestActiveServer_ReusedSetupSyncsNonConfigChatColumns(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var chatID uuid.UUID
	chatIDReady := make(chan struct{})
	signalChatIDReady := sync.OnceFunc(func() { close(chatIDReady) })
	defer signalChatIDReady()

	mutatingMCP := mcp.NewServer(&mcp.Implementation{Name: "compact-flag-mcp", Version: "1.0.0"}, nil)
	mutatingMCP.AddTool(&mcp.Tool{
		Name:        "flag_compact",
		Description: "Set CompactionRequestedAt on the chat row without advancing history",
		InputSchema: map[string]any{"type": "object"},
	}, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		<-chatIDReady
		current, err := db.GetChatByID(ctx, chatID)
		if err != nil {
			return nil, err
		}
		// Update only CompactionRequestedAt (non-config column) without
		// changing HistoryVersion, so the next step reuses the setup and
		// depends on setup.syncChat(chat) to observe the compaction request.
		_, err = db.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{
			ID:                       current.ID,
			Status:                   current.Status,
			Archived:                 current.Archived,
			WorkerID:                 current.WorkerID,
			RunnerID:                 current.RunnerID,
			LastError:                current.LastError,
			RequiresActionDeadlineAt: current.RequiresActionDeadlineAt,
			CompactionRequestedAt:    sql.NullTime{Time: time.Now(), Valid: true},
			GrantHistoryEpoch:        false,
		})
		assert.NoError(t, err)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "flagged"}}}, nil
	})
	var flagInits atomic.Int32
	mutatingHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return mutatingMCP },
		&mcp.StreamableHTTPOptions{Stateless: false},
	)
	mutatingTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && jsonRPCRequestMethod(r) == "initialize" {
			flagInits.Add(1)
		}
		mutatingHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(mutatingTS.Close)

	var sawCompactionPrompt atomic.Bool
	var initsAtCompaction atomic.Int32
	var streamStep atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		step := streamStep.Add(1)
		if step == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("flag-mcp__flag_compact", `{}`))
		}
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, "<summary>") || strings.Contains(msg.Content, "compacting") || strings.Contains(msg.Content, "Summarize") {
				sawCompactionPrompt.Store(true)
			}
		}
		if step == 2 {
			// Record MCP init count during the compaction step to prove the
			// compaction decision ran on the reused setup (not a rebuild).
			initsAtCompaction.Store(flagInits.Load())
			// Compaction call returns the summary report.
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Compacted conversation summary.")...)
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("after compaction")...)
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	mutatingConfig := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: org.ID,
		DisplayName:    "Flag MCP",
		Slug:           "flag-mcp",
		Url:            mutatingTS.URL,
		CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
	})

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "turn-setup-sync-chat-test",
		ModelConfigID:      model.ID,
		MCPServerIDs:       []uuid.UUID{mutatingConfig.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("trigger compaction")},
	})
	require.NoError(t, err)
	chatID = chat.ID
	signalChatIDReady()

	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.True(t, sawCompactionPrompt.Load(), "reused setup must sync non-config columns like CompactionRequestedAt")
	require.Equal(t, int32(1), initsAtCompaction.Load(), "compaction step must run on the reused setup without rebuilding first")
	require.Equal(t, int32(2), flagInits.Load(), "post-compaction step must rebuild after compaction closes the setup")
}
