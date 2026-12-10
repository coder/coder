package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/safedial"
)

// countingResourceStore counts the per-turn resource queries that
// turnResources should run only once across a multi-step turn.
type countingResourceStore struct {
	database.Store
	personalSkills *atomic.Int32
	orgSkills      *atomic.Int32
}

func (s *countingResourceStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&countingResourceStore{
			Store:          tx,
			personalSkills: s.personalSkills,
			orgSkills:      s.orgSkills,
		})
	}, opts)
}

func (s *countingResourceStore) ListUserSkillMetadataByUserID(ctx context.Context, userID uuid.UUID) ([]database.ListUserSkillMetadataByUserIDRow, error) {
	if s.personalSkills != nil {
		s.personalSkills.Add(1)
	}
	return s.Store.ListUserSkillMetadataByUserID(ctx, userID)
}

func (s *countingResourceStore) ListOrganizationSkillMetadataByOrganizationID(ctx context.Context, orgID uuid.UUID) ([]database.ListOrganizationSkillMetadataByOrganizationIDRow, error) {
	if s.orgSkills != nil {
		s.orgSkills.Add(1)
	}
	return s.Store.ListOrganizationSkillMetadataByOrganizationID(ctx, orgID)
}

// statefulMCPProbe wraps a stateful streamable HTTP MCP server and records
// initialize counts, DELETE session closes, tool call session IDs, and
// forwarded Coder headers. Calling resetHandler replaces the underlying
// StreamableHTTPHandler so existing session IDs return HTTP 404.
type statefulMCPProbe struct {
	url       string
	initCount atomic.Int32
	delCount  atomic.Int32
	failAll   atomic.Bool

	mu               sync.Mutex
	handler          http.Handler
	newHandler       func() http.Handler
	serverSessions   []*mcp.ServerSession
	callSessionIDs   []string
	workspaceHeaders []string
}

func newStatefulMCPProbe(t *testing.T, toolName string) *statefulMCPProbe {
	t.Helper()
	probe := &statefulMCPProbe{}

	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "stateful-probe", Version: "1.0.0"}, nil)
	mcpSrv.AddTool(&mcp.Tool{
		Name:        toolName,
		Description: "Stateful probe tool",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"input": map[string]any{"type": "string"}},
			"required":   []string{"input"},
		},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		probe.mu.Lock()
		probe.serverSessions = append(probe.serverSessions, req.Session)
		probe.mu.Unlock()
		var args map[string]any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		in, _ := args["input"].(string)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: toolName + ":" + in}}}, nil
	})

	probe.newHandler = func() http.Handler {
		return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, nil)
	}
	probe.handler = probe.newHandler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if probe.failAll.Load() {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodDelete:
			probe.delCount.Add(1)
		case http.MethodPost:
			body, err := io.ReadAll(r.Body)
			if err == nil {
				r.Body = io.NopCloser(strings.NewReader(string(body)))
				var rpc struct {
					Method string `json:"method"`
				}
				_ = json.Unmarshal(body, &rpc)
				switch rpc.Method {
				case "initialize":
					probe.initCount.Add(1)
				case "tools/call":
					probe.mu.Lock()
					probe.callSessionIDs = append(probe.callSessionIDs, r.Header.Get("Mcp-Session-Id"))
					probe.workspaceHeaders = append(probe.workspaceHeaders, r.Header.Get("X-Coder-Workspace-Id"))
					probe.mu.Unlock()
				}
			}
		}
		probe.mu.Lock()
		h := probe.handler
		probe.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		probe.closeServerSessions()
		ts.Close()
	})
	probe.url = ts.URL
	return probe
}

func (p *statefulMCPProbe) closeServerSessions() {
	p.mu.Lock()
	sessions := p.serverSessions
	p.serverSessions = nil
	p.mu.Unlock()
	for _, s := range sessions {
		_ = s.Close()
	}
}

func (p *statefulMCPProbe) resetHandler() {
	p.closeServerSessions()
	p.mu.Lock()
	p.handler = p.newHandler()
	p.mu.Unlock()
}

func (p *statefulMCPProbe) sessionIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.callSessionIDs))
	copy(out, p.callSessionIDs)
	return out
}

func (p *statefulMCPProbe) seenWorkspaceHeaders() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.workspaceHeaders))
	copy(out, p.workspaceHeaders)
	return out
}

type resourceTestSetup struct {
	db     database.Store
	server *Server
	user   database.User
	org    database.Organization
	model  database.ChatModelConfig
}

func newResourceTestSetup(
	t *testing.T,
	wrapDB func(database.Store) database.Store,
	onModel func(*chattest.OpenAIRequest) chattest.OpenAIResponse,
	agentConnFn AgentConnFunc,
) *resourceTestSetup {
	t.Helper()
	db, rawPS := dbtestutil.NewDB(t)
	ps := newRecordingPubsub(rawPS)

	openAIURL := chattest.NewOpenAI(t, onModel)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	prov := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai-compat", DisplayName: "openai-compat", BaseUrl: openAIURL})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, IsDefault: true, OrganizationID: org.ID})

	serverDB := db
	if wrapDB != nil {
		serverDB = wrapDB(db)
	}
	var factory aibridge.TransportFactory = chattest.NewMockAIBridgeTransport(t, openAIURL)
	var factoryPtr atomic.Pointer[aibridge.TransportFactory]
	factoryPtr.Store(&factory)

	server, err := New(ps.Pubsub, Config{
		Logger:                     slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		Database:                   serverDB,
		ReplicaID:                  uuid.New(),
		PendingChatAcquireInterval: 10 * time.Millisecond,
		InFlightChatStaleAfter:     testutil.WaitSuperLong,
		Experiments:                codersdk.ExperimentsKnown,
		AIBridgeTransportFactory:   &factoryPtr,
		AgentConn:                  agentConnFn,
		MCPHTTPClient: safedial.NewHTTPClient(nil, safedial.WithAllowedPrefixes(
			netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
		)),
	})
	require.NoError(t, err)
	server.Start()
	t.Cleanup(func() { require.NoError(t, server.Close()) })

	return &resourceTestSetup{db: db, server: server, user: user, org: org, model: model}
}

func waitChatWaiting(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) {
	t.Helper()
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		latest, err := db.GetChatByID(ctx, chatID)
		return err == nil && latest.Status == database.ChatStatusWaiting && !latest.WorkerID.Valid && !latest.RunnerID.Valid
	}, testutil.IntervalFast)
}

func TestTurnResources_FiveToolTurnReusesMCPWorkspaceAndContent(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	const toolSteps = 5

	probe := newStatefulMCPProbe(t, "echo")
	var streamCalls, agentDials, lsCalls, personalSkillReads, orgSkillReads atomic.Int32

	ctrl := gomock.NewController(t)
	mockConn := agentconnmock.NewMockAgentConn(ctrl)
	mockConn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
	mockConn.EXPECT().LS(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, _ any) (workspacesdk.LSResponse, error) {
			lsCalls.Add(1)
			return workspacesdk.LSResponse{AbsolutePathString: "/home/coder"}, nil
		},
	).AnyTimes()

	setup := newResourceTestSetup(t,
		func(db database.Store) database.Store {
			return &countingResourceStore{
				Store:          db,
				personalSkills: &personalSkillReads,
				orgSkills:      &orgSkillReads,
			}
		},
		func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if n := int(streamCalls.Add(1)); n <= toolSteps {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("probe__echo", fmt.Sprintf(`{"input":"step-%d"}`, n)))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		},
		func(_ context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			agentDials.Add(1)
			return mockConn, func() {}, nil
		},
	)

	tpl := dbgen.Template(t, setup.db, database.Template{OrganizationID: setup.org.ID, CreatedBy: setup.user.ID})
	tplVer := dbgen.TemplateVersion(t, setup.db, database.TemplateVersion{OrganizationID: setup.org.ID, TemplateID: uuid.NullUUID{UUID: tpl.ID, Valid: true}, CreatedBy: setup.user.ID})
	ws := dbgen.Workspace(t, setup.db, database.WorkspaceTable{OwnerID: setup.user.ID, OrganizationID: setup.org.ID, TemplateID: tpl.ID})
	job := dbgen.ProvisionerJob(t, setup.db, nil, database.ProvisionerJob{OrganizationID: setup.org.ID})
	_ = dbgen.WorkspaceBuild(t, setup.db, database.WorkspaceBuild{WorkspaceID: ws.ID, TemplateVersionID: tplVer.ID, JobID: job.ID})
	res := dbgen.WorkspaceResource(t, setup.db, database.WorkspaceResource{JobID: job.ID})
	now := time.Now().UTC()
	_ = dbgen.WorkspaceAgent(t, setup.db, database.WorkspaceAgent{
		ResourceID:        res.ID,
		FirstConnectedAt:  sql.NullTime{Time: now, Valid: true},
		LastConnectedAt:   sql.NullTime{Time: now, Valid: true},
		ExpandedDirectory: "/home/coder",
	})

	mcpCfg := dbgen.MCPServerConfig(t, setup.db, database.MCPServerConfig{
		OrganizationID: setup.org.ID, DisplayName: "Probe MCP", Slug: "probe", Url: probe.url,
		CreatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true},
	})
	// Attach an unrelated invalid MCP config alongside the valid server to
	// confirm invalid configs do not break session reuse for healthy servers.
	invalidCfg := dbgen.MCPServerConfig(t, setup.db, database.MCPServerConfig{
		OrganizationID: setup.org.ID, DisplayName: "Invalid MCP", Slug: "bad", Url: probe.url,
		AuthType: "custom_headers", CustomHeaders: "not-json",
		CreatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true},
	})

	chat, err := setup.server.CreateChat(ctx, CreateOptions{
		OrganizationID:     setup.org.ID,
		OwnerID:            setup.user.ID,
		Title:              "reuse-five-tools",
		ModelConfigID:      setup.model.ID,
		WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
		MCPServerIDs:       []uuid.UUID{mcpCfg.ID, invalidCfg.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("run 5 tools")},
	})
	require.NoError(t, err)

	waitChatWaiting(ctx, t, setup.db, chat.ID)
	require.NoError(t, setup.server.Close())

	require.Equal(t, int32(toolSteps+1), streamCalls.Load())
	require.Equal(t, int32(1), probe.initCount.Load(), "MCP initialize must run once per turn even alongside an invalid MCP config")
	require.Equal(t, int32(1), agentDials.Load(), "workspace agent dial must run once per turn")
	require.Equal(t, int32(1), lsCalls.Load(), "home LS for plan path must run once per turn")
	require.Equal(t, int32(1), personalSkillReads.Load(), "ListUserSkillMetadataByUserID must run once per turn")
	require.Equal(t, int32(1), orgSkillReads.Load(), "ListOrganizationSkillMetadataByOrganizationID must run once per turn")

	sessionIDs := probe.sessionIDs()
	require.Len(t, sessionIDs, toolSteps)
	require.NotEmpty(t, sessionIDs[0])
	for i := 1; i < len(sessionIDs); i++ {
		require.Equal(t, sessionIDs[0], sessionIDs[i], "all tool calls in the turn must share one MCP session ID")
	}
	testutil.Eventually(ctx, t, func(context.Context) bool {
		return probe.delCount.Load() == 1
	}, testutil.IntervalFast)
}

func TestTurnResources_MidTurnInvalidationAndPolicyEnforcement(t *testing.T) {
	t.Parallel()

	t.Run("DisableLastMCPDropsToolsAndClosesSession", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		probe := newStatefulMCPProbe(t, "echo")

		var (
			streamCalls atomic.Int32
			seenTools   [][]string
			handlerErr  error
			mu          sync.Mutex
			setup       *resourceTestSetup
			mcpCfg      database.MCPServerConfig
		)
		setup = newResourceTestSetup(t, nil, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			names := make([]string, 0, len(req.Tools))
			for _, tool := range req.Tools {
				names = append(names, tool.Function.Name)
			}
			mu.Lock()
			seenTools = append(seenTools, names)
			mu.Unlock()

			if streamCalls.Add(1) == 1 {
				// Disable the MCP server before step 2's tool execution / next model call.
				_, err := setup.db.UpdateMCPServerConfig(ctx, database.UpdateMCPServerConfigParams{
					ID:                       mcpCfg.ID,
					DisplayName:              mcpCfg.DisplayName,
					Slug:                     mcpCfg.Slug,
					Description:              mcpCfg.Description,
					Url:                      mcpCfg.Url,
					Transport:                mcpCfg.Transport,
					AuthType:                 mcpCfg.AuthType,
					OAuth2ClientRegistration: mcpCfg.OAuth2ClientRegistration,
					ToolAllowList:            mcpCfg.ToolAllowList,
					ToolDenyList:             mcpCfg.ToolDenyList,
					Enabled:                  false,
					Availability:             mcpCfg.Availability,
					AllowInPlanMode:          mcpCfg.AllowInPlanMode,
					UpdatedBy:                setup.user.ID,
				})
				if err != nil {
					mu.Lock()
					handlerErr = err
					mu.Unlock()
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("probe__echo", `{"input":"hi"}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("finished after disable")...)
		}, nil)

		mcpCfg = dbgen.MCPServerConfig(t, setup.db, database.MCPServerConfig{
			OrganizationID: setup.org.ID, DisplayName: "Probe MCP", Slug: "probe", Url: probe.url,
			CreatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true},
		})
		chat, err := setup.server.CreateChat(ctx, CreateOptions{
			OrganizationID:     setup.org.ID,
			OwnerID:            setup.user.ID,
			Title:              "disable-last-mcp",
			ModelConfigID:      setup.model.ID,
			MCPServerIDs:       []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("call echo")},
		})
		require.NoError(t, err)
		waitChatWaiting(ctx, t, setup.db, chat.ID)

		mu.Lock()
		require.NoError(t, handlerErr)
		require.Len(t, seenTools, 2)
		require.Contains(t, seenTools[0], "find_tools", "step 1 should expose deferred MCP tools via find_tools")
		require.NotContains(t, seenTools[1], "find_tools", "step 2 should drop find_tools after last MCP server is disabled")
		require.NotContains(t, seenTools[1], "probe__echo")
		mu.Unlock()
		require.Equal(t, int32(1), probe.initCount.Load())
		require.Empty(t, probe.sessionIDs(), "disabled MCP tool must not execute")
		testutil.Eventually(ctx, t, func(context.Context) bool {
			return probe.delCount.Load() == 1
		}, testutil.IntervalFast)
	})

	t.Run("InlineMCPReplaceAndRetryAfter503", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		probe1 := newStatefulMCPProbe(t, "alpha")
		probe2 := newStatefulMCPProbe(t, "beta")
		// Start with probe1 failing (503) so step 1 fails to connect; recover
		// before step 2 to verify retry, then replace with probe2 before step 3.
		probe1.failAll.Store(true)

		var (
			streamCalls atomic.Int32
			handlerErr  error
			mu          sync.Mutex
			setup       *resourceTestSetup
			chatID      = make(chan uuid.UUID, 1)
		)
		setup = newResourceTestSetup(t, nil, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch streamCalls.Add(1) {
			case 1:
				// Recover probe1 so the tool step retries and connects.
				probe1.failAll.Store(false)
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("inl__alpha", `{"input":"one"}`))
			case 2:
				// Replace inline MCP with probe2 before the next tool step.
				id := <-chatID
				if err := chatstate.ReplaceInlineMCPServers(ctx, setup.db, id, []codersdk.InlineMCPServerRequest{{
					Slug: "inl",
					URL:  probe2.url,
				}}); err != nil {
					mu.Lock()
					handlerErr = err
					mu.Unlock()
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("inl__beta", `{"input":"two"}`))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("inline done")...)
			}
		}, nil)

		chat, err := setup.server.CreateChat(ctx, CreateOptions{
			OrganizationID: setup.org.ID,
			OwnerID:        setup.user.ID,
			Title:          "inline-replace-retry",
			ModelConfigID:  setup.model.ID,
			InlineMCPServers: []codersdk.InlineMCPServerRequest{{
				Slug: "inl",
				URL:  probe1.url,
			}},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("inline test")},
		})
		require.NoError(t, err)
		chatID <- chat.ID
		waitChatWaiting(ctx, t, setup.db, chat.ID)

		mu.Lock()
		require.NoError(t, handlerErr)
		mu.Unlock()
		require.Equal(t, int32(1), probe1.initCount.Load(), "probe1 must retry and connect once after 503")
		require.Len(t, probe1.sessionIDs(), 1, "probe1 tool must run after recovery")
		require.Equal(t, int32(1), probe2.initCount.Load(), "replaced inline MCP probe2 must connect")
		require.Len(t, probe2.sessionIDs(), 1, "probe2 tool must run after replacement")
		testutil.Eventually(ctx, t, func(context.Context) bool {
			return probe1.delCount.Load() == 1 && probe2.delCount.Load() == 1
		}, testutil.IntervalFast)
	})

	t.Run("WorkspaceRebindReconnectsForwardedHeaderMCP", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		probe := newStatefulMCPProbe(t, "whoami")

		var (
			streamCalls atomic.Int32
			handlerErr  error
			mu          sync.Mutex
			setup       *resourceTestSetup
			ws1, ws2    database.WorkspaceTable
			chatID      = make(chan uuid.UUID, 1)
		)
		setup = newResourceTestSetup(t, nil, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch streamCalls.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("hdr__whoami", `{"input":"first"}`))
			case 2:
				// Rebind chat to ws2 so X-Coder-Workspace-Id changes in CoderHeaders.
				id := <-chatID
				if _, err := setup.db.UpdateChatWorkspaceBinding(ctx, database.UpdateChatWorkspaceBindingParams{
					ID:          id,
					WorkspaceID: uuid.NullUUID{UUID: ws2.ID, Valid: true},
				}); err != nil {
					mu.Lock()
					handlerErr = err
					mu.Unlock()
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("hdr__whoami", `{"input":"second"}`))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("rebound")...)
			}
		}, nil)

		tpl := dbgen.Template(t, setup.db, database.Template{OrganizationID: setup.org.ID, CreatedBy: setup.user.ID})
		ws1 = dbgen.Workspace(t, setup.db, database.WorkspaceTable{OwnerID: setup.user.ID, OrganizationID: setup.org.ID, TemplateID: tpl.ID})
		ws2 = dbgen.Workspace(t, setup.db, database.WorkspaceTable{OwnerID: setup.user.ID, OrganizationID: setup.org.ID, TemplateID: tpl.ID})
		mcpCfg := dbgen.MCPServerConfig(t, setup.db, database.MCPServerConfig{
			OrganizationID:      setup.org.ID,
			DisplayName:         "Header MCP",
			Slug:                "hdr",
			Url:                 probe.url,
			ForwardCoderHeaders: true,
			CreatedBy:           uuid.NullUUID{UUID: setup.user.ID, Valid: true},
			UpdatedBy:           uuid.NullUUID{UUID: setup.user.ID, Valid: true},
		})
		chat, err := setup.server.CreateChat(ctx, CreateOptions{
			OrganizationID:     setup.org.ID,
			OwnerID:            setup.user.ID,
			Title:              "workspace-rebind-mcp",
			ModelConfigID:      setup.model.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws1.ID, Valid: true},
			MCPServerIDs:       []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("check workspace header")},
		})
		require.NoError(t, err)
		chatID <- chat.ID
		waitChatWaiting(ctx, t, setup.db, chat.ID)

		mu.Lock()
		require.NoError(t, handlerErr)
		mu.Unlock()
		require.Equal(t, int32(2), probe.initCount.Load(), "workspace rebind must reconnect forwarded-header MCP")
		require.Equal(t, []string{ws1.ID.String(), ws2.ID.String()}, probe.seenWorkspaceHeaders())
		sids := probe.sessionIDs()
		require.Len(t, sids, 2)
		require.NotEqual(t, sids[0], sids[1])
	})

	t.Run("PlanModeToggleWhileStreamingEnforcedOnPendingTools", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		probe := newStatefulMCPProbe(t, "mutate")

		var (
			streamCalls atomic.Int32
			handlerErr  error
			mu          sync.Mutex
			setup       *resourceTestSetup
			chatID      = make(chan uuid.UUID, 1)
		)
		setup = newResourceTestSetup(t, nil, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if streamCalls.Add(1) == 1 {
				// Toggle plan mode on while the model is streaming a non-plan-approved MCP tool call.
				id := <-chatID
				if _, err := setup.db.UpdateChatPlanModeByID(ctx, database.UpdateChatPlanModeByIDParams{
					ID:       id,
					PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true},
				}); err != nil {
					mu.Lock()
					handlerErr = err
					mu.Unlock()
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("mut__mutate", `{"input":"blocked"}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("respected plan mode")...)
		}, nil)

		mcpCfg := dbgen.MCPServerConfig(t, setup.db, database.MCPServerConfig{
			OrganizationID:  setup.org.ID,
			DisplayName:     "Mutate MCP",
			Slug:            "mut",
			Url:             probe.url,
			AllowInPlanMode: false,
			CreatedBy:       uuid.NullUUID{UUID: setup.user.ID, Valid: true},
			UpdatedBy:       uuid.NullUUID{UUID: setup.user.ID, Valid: true},
		})
		chat, err := setup.server.CreateChat(ctx, CreateOptions{
			OrganizationID:     setup.org.ID,
			OwnerID:            setup.user.ID,
			Title:              "plan-mode-toggle",
			ModelConfigID:      setup.model.ID,
			MCPServerIDs:       []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("mutate now")},
		})
		require.NoError(t, err)
		chatID <- chat.ID
		waitChatWaiting(ctx, t, setup.db, chat.ID)

		mu.Lock()
		require.NoError(t, handlerErr)
		mu.Unlock()
		require.Empty(t, probe.sessionIDs(), "non-plan-approved MCP tool must not execute after plan mode toggle")
		msgs, err := setup.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		var sawToolResult bool
		for _, m := range msgs {
			if m.Role != database.ChatMessageRoleTool {
				continue
			}
			parts, parseErr := chatprompt.ParseContent(m)
			require.NoError(t, parseErr)
			for _, p := range parts {
				if p.Type == codersdk.ChatMessagePartTypeToolResult && p.ToolName == "mut__mutate" {
					sawToolResult = true
				}
			}
		}
		require.True(t, sawToolResult, "blocked tool call must still record a tool result")
	})

	t.Run("ProjectACLRevocationDropsMemoryAndSkillsImmediately", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		probe := newStatefulMCPProbe(t, "ping")

		var (
			streamCalls atomic.Int32
			seenTools   [][]string
			handlerErr  error
			mu          sync.Mutex
			setup       *resourceTestSetup
			projectID   atomic.Pointer[uuid.UUID]
		)
		setup = newResourceTestSetup(t, nil, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			names := make([]string, 0, len(req.Tools))
			for _, tool := range req.Tools {
				names = append(names, tool.Function.Name)
			}
			mu.Lock()
			seenTools = append(seenTools, names)
			mu.Unlock()

			if streamCalls.Add(1) == 1 {
				// Revoke the chat owner's ACL on the shared project before the
				// next step runs.
				pid := *projectID.Load()
				if err := setup.db.UpdateChatProjectACLByID(ctx, database.UpdateChatProjectACLByIDParams{
					ID:       pid,
					UserACL:  database.ChatACL{},
					GroupACL: database.ChatACL{},
				}); err != nil {
					mu.Lock()
					handlerErr = err
					mu.Unlock()
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("ping__ping", `{"input":"step1"}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done after revoke")...)
		}, nil)

		projectOwner := dbgen.User(t, setup.db, database.User{})
		dbgen.OrganizationMember(t, setup.db, database.OrganizationMember{UserID: projectOwner.ID, OrganizationID: setup.org.ID})
		project := dbgen.ChatProject(t, setup.db, database.ChatProject{
			OrganizationID: setup.org.ID,
			OwnerID:        projectOwner.ID,
			Name:           "shared-secret-project",
		})
		projectID.Store(&project.ID)
		require.NoError(t, setup.db.UpdateChatProjectACLByID(ctx, database.UpdateChatProjectACLByIDParams{
			ID:       project.ID,
			UserACL:  database.ChatACL{setup.user.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}},
			GroupACL: database.ChatACL{},
		}))
		_, err := setup.db.InsertProjectSkill(ctx, database.InsertProjectSkillParams{
			ID:             uuid.New(),
			ProjectID:      project.ID,
			Name:           "secret-runbook",
			Description:    "Shared project runbook",
			Content:        "---\nname: secret-runbook\ndescription: Shared project runbook\n---\n\nTop secret steps.\n",
			ModelInvocable: sql.NullBool{Bool: true, Valid: true},
		})
		require.NoError(t, err)

		mcpCfg := dbgen.MCPServerConfig(t, setup.db, database.MCPServerConfig{
			OrganizationID: setup.org.ID, DisplayName: "Ping MCP", Slug: "ping", Url: probe.url,
			CreatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true},
		})
		chat, err := setup.server.CreateChat(ctx, CreateOptions{
			OrganizationID:     setup.org.ID,
			OwnerID:            setup.user.ID,
			ProjectID:          uuid.NullUUID{UUID: project.ID, Valid: true},
			Title:              "project-acl-revoke",
			ModelConfigID:      setup.model.ID,
			MCPServerIDs:       []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("check project tools")},
		})
		require.NoError(t, err)
		waitChatWaiting(ctx, t, setup.db, chat.ID)

		mu.Lock()
		require.NoError(t, handlerErr)
		require.Len(t, seenTools, 2)
		require.Contains(t, seenTools[0], chattool.ReadMemoryToolName, "step 1 should include project memory tools before ACL revocation")
		require.Contains(t, seenTools[0], "read_skill", "step 1 should include read_skill for the project skill before ACL revocation")
		require.NotContains(t, seenTools[1], chattool.ReadMemoryToolName, "step 2 must drop project memory tools immediately after ACL revocation")
		require.NotContains(t, seenTools[1], "read_skill", "step 2 must drop project skills immediately after ACL revocation")
		mu.Unlock()
	})

	t.Run("ExpiredMCPSessionReconnectsOnNextStep", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		probe := newStatefulMCPProbe(t, "echo")

		var streamCalls atomic.Int32
		setup := newResourceTestSetup(t, nil, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch streamCalls.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("probe__echo", `{"input":"first"}`))
			case 2:
				// Expire all server-side sessions before step 2's tool call so
				// the cached session gets HTTP 404 (ErrSessionMissing).
				probe.resetHandler()
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("probe__echo", `{"input":"after-expiry"}`))
			case 3:
				// Step 3 must have invalidated the dead slot and established a
				// fresh session, so retrying the tool call succeeds.
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("probe__echo", `{"input":"recovered"}`))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("recovered cleanly")...)
			}
		}, nil)

		mcpCfg := dbgen.MCPServerConfig(t, setup.db, database.MCPServerConfig{
			OrganizationID: setup.org.ID, DisplayName: "Probe MCP", Slug: "probe", Url: probe.url,
			CreatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: setup.user.ID, Valid: true},
		})
		chat, err := setup.server.CreateChat(ctx, CreateOptions{
			OrganizationID:     setup.org.ID,
			OwnerID:            setup.user.ID,
			Title:              "expired-mcp-session",
			ModelConfigID:      setup.model.ID,
			MCPServerIDs:       []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("call echo across expiry")},
		})
		require.NoError(t, err)
		waitChatWaiting(ctx, t, setup.db, chat.ID)

		require.Equal(t, int32(2), probe.initCount.Load(), "MCP must initialize once at turn start and once after session expiry")
		sessionIDs := probe.sessionIDs()
		require.Len(t, sessionIDs, 3)
		require.Equal(t, sessionIDs[0], sessionIDs[1], "failing call must use original expired session without silent mid-call retry")
		require.NotEqual(t, sessionIDs[0], sessionIDs[2], "next step must reconnect with a fresh MCP session")

		msgs, err := setup.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		var sawRecovered bool
		for _, m := range msgs {
			if m.Role == database.ChatMessageRoleTool && strings.Contains(string(m.Content.RawMessage), "echo:recovered") {
				sawRecovered = true
			}
		}
		require.True(t, sawRecovered, "tool call on reconnected session must succeed")
	})
}
