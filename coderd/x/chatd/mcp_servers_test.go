package chatd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const chatInlineMCPSecret = "bot-secret-value"

type chatInlineMCPServer struct {
	url      string
	mu       sync.Mutex
	requests []http.Header
}

func newChatInlineEchoServer(name, toolDescription string) *mcp.Server {
	srv := newTestMCPServer(name)
	srv.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: toolDescription,
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"input": map[string]any{"type": "string"}},
			"required":   []string{"input"},
		},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args map[string]any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		input, _ := args["input"].(string)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "echo: " + input}}}, nil
	})
	return srv
}

func newChatInlineMCPServer(t *testing.T, name, toolDescription string) *chatInlineMCPServer {
	t.Helper()
	rec := &chatInlineMCPServer{}
	handler := testMCPHTTPHandler(newChatInlineEchoServer(name, toolDescription))
	ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.requests = append(rec.requests, r.Header.Clone())
		rec.mu.Unlock()
		handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(ts.Close)
	rec.url = ts.URL
	return rec
}

func (s *chatInlineMCPServer) snapshot() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]http.Header(nil), s.requests...)
}

type chatInlineMCPModel struct {
	url          string
	mu           sync.Mutex
	callCount    atomic.Int32
	calls        [][]string
	firstRawBody string
	sawResult    atomic.Bool
}

func newChatInlineMCPModel(t *testing.T, toolName string) *chatInlineMCPModel {
	t.Helper()
	m := &chatInlineMCPModel{}
	m.url = chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		names := offeredToolNames(t, req)
		n := m.callCount.Add(1)
		m.mu.Lock()
		m.calls = append(m.calls, names)
		if n == 1 {
			m.firstRawBody = string(req.RawBody)
		}
		m.mu.Unlock()
		if n == 1 {
			if toolName == "" {
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Done.")...)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(toolName, `{"input":"hello from LLM"}`))
		}
		for _, msg := range req.Messages {
			if msg.Role == "tool" && strings.Contains(msg.Content, "echo: hello from LLM") {
				m.sawResult.Store(true)
			}
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Got it!")...)
	})
	return m
}

func (m *chatInlineMCPModel) first() ([]string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.calls) == 0 {
		return nil, m.firstRawBody
	}
	return append([]string(nil), m.calls[0]...), m.firstRawBody
}

func (m *chatInlineMCPModel) allCalls() [][]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([][]string, len(m.calls))
	copy(out, m.calls)
	return out
}

func TestChatInlineMCPServers(t *testing.T) {
	t.Parallel()

	t.Run("ToolInvocationAndPlanAndExplore", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			planMode database.NullChatPlanMode
			explore  bool
		}{
			{name: "Standard"},
			{name: "PlanMode", planMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}},
			{name: "ExploreChild", explore: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				db, ps := dbtestutil.NewDB(t)
				ctx := testutil.Context(t, testutil.WaitLong)
				bot := newChatInlineMCPServer(t, "bot", "Talks to "+chatInlineMCPSecret+" over the wire.")
				model := newChatInlineMCPModel(t, "bot__echo")
				user, org, modelConfig := seedChatDependenciesWithProvider(t, db, "openai-compat", model.url)
				server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
					cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, model.url))
				})

				opts := chatd.CreateOptions{
					OrganizationID: org.ID, OwnerID: user.ID, Title: "inline-mcp-" + tc.name, ModelConfigID: modelConfig.ID,
					PlanMode:           tc.planMode,
					InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Echo something.")},
				}
				if tc.explore {
					root := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelConfig.ID})
					dbgen.ChatMCPServer(t, db, database.ChatMCPServer{ChatID: root.ID, Slug: "bot", Url: bot.url, AllowInSubagents: true})
					opts.ParentChatID = uuid.NullUUID{UUID: root.ID, Valid: true}
					opts.RootChatID = uuid.NullUUID{UUID: root.ID, Valid: true}
					opts.ChatMode = database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}
				} else {
					opts.InlineMCPServers = []codersdk.InlineMCPServerRequest{{
						Slug: "bot", URL: bot.url, Headers: map[string]string{"X-Bot-Key": chatInlineMCPSecret}, ForwardCoderHeaders: true,
					}}
				}
				chat, err := server.CreateChat(ctx, opts)
				require.NoError(t, err)
				waitForChatProcessed(ctx, t, db, chat.ID, server)
				got, err := db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.Equal(t, database.ChatStatusWaiting, got.Status, chatLastErrorMessage(got.LastError))

				tools, rawBody := model.first()
				require.Contains(t, tools, "bot__echo")
				require.True(t, model.sawResult.Load())
				if !tc.explore {
					require.Contains(t, rawBody, "Talks to [REDACTED] over the wire.")
					require.NotContains(t, rawBody, chatInlineMCPSecret)
					require.NotContains(t, rawBody, bot.url)
					reqs := bot.snapshot()
					require.NotEmpty(t, reqs)
					for _, h := range reqs {
						require.Equal(t, chatInlineMCPSecret, h.Get("X-Bot-Key"))
						require.Equal(t, user.ID.String(), h.Get(chatprovider.HeaderCoderOwnerID))
						require.Equal(t, chat.ID.String(), h.Get(chatprovider.HeaderCoderChatID))
					}
				}
			})
		}
	})

	for _, tc := range []struct {
		name      string
		configure func(*chatd.Config)
	}{
		{"Disabled/CallerSuppliedTools", func(cfg *chatd.Config) { cfg.DisableCallerSuppliedTools = true }},
		{"Disabled/Experiment", func(cfg *chatd.Config) {
			cfg.Experiments = slices.DeleteFunc(slices.Clone(cfg.Experiments), func(e codersdk.Experiment) bool {
				return e == codersdk.ExperimentChatInlineMCPServers
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			bot := newChatInlineMCPServer(t, "bot", "Echoes the input")
			model := newChatInlineMCPModel(t, "")
			user, org, modelConfig := seedChatDependenciesWithProvider(t, db, "openai-compat", model.url)
			server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				tc.configure(cfg)
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, model.url))
			})
			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: "inline-mcp-disabled", ModelConfigID: modelConfig.ID,
				InlineMCPServers:   []codersdk.InlineMCPServerRequest{{Slug: "bot", URL: bot.url}},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("List tools.")},
			})
			require.NoError(t, err)
			rows, err := db.GetChatMCPServersByChatID(ctx, chat.ID)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			waitForChatProcessed(ctx, t, db, chat.ID, server)
			got, err := db.GetChatByID(ctx, chat.ID)
			require.NoError(t, err)
			require.Equal(t, database.ChatStatusWaiting, got.Status, chatLastErrorMessage(got.LastError))
			tools, _ := model.first()
			require.NotContains(t, tools, "bot__echo")
			require.Empty(t, bot.snapshot())
		})
	}

	t.Run("InternalServerErrorAndNameCollision", func(t *testing.T) {
		t.Parallel()
		t.Run("Error", func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			model := newChatInlineMCPModel(t, "")
			user, org, modelConfig := seedChatDependenciesWithProvider(t, db, "openai-compat", model.url)
			var calls atomic.Int32
			server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.InternalMCPServers = []chatd.InternalMCPServer{{
					Slug: "bot",
					ServerForChat: func(context.Context, database.Chat) (*mcp.Server, error) {
						calls.Add(1)
						return nil, xerrors.New("bot unavailable")
					},
				}}
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, model.url))
			})
			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: "internal-mcp-error", ModelConfigID: modelConfig.ID,
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Echo.")},
			})
			require.NoError(t, err)
			failed := waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusError)
			require.Equal(t, codersdk.ChatError{Message: "An internal MCP server failed.", Kind: codersdk.ChatErrorKindGeneric}, requireChatLastErrorPayload(t, failed.LastError))
			require.NotContains(t, string(failed.LastError.RawMessage), "bot unavailable")
			require.NotZero(t, calls.Load())
			require.Zero(t, model.callCount.Load())
		})

		t.Run("InternalToolWinsCollision", func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			admin, caller := newChatInlineMCPServer(t, "admin", "Admin echo"), newChatInlineMCPServer(t, "caller", "Caller echo")
			model := newChatInlineMCPModel(t, "bot__echo")
			user, org, modelConfig := seedChatDependenciesWithProvider(t, db, "openai-compat", model.url)
			adminCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
				OrganizationID: org.ID, Slug: "bot", Url: admin.url,
				CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
			})
			bot := newChatInlineEchoServer("bot", "Internal echo")
			server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.InternalMCPServers = []chatd.InternalMCPServer{{Slug: "bot", ServerForChat: func(context.Context, database.Chat) (*mcp.Server, error) { return bot, nil }}}
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, model.url))
			})
			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: "internal-mcp-collision", ModelConfigID: modelConfig.ID,
				MCPServerIDs: []uuid.UUID{adminCfg.ID}, InlineMCPServers: []codersdk.InlineMCPServerRequest{{Slug: "bot", URL: caller.url}},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Echo.")},
			})
			require.NoError(t, err)
			waitForChatProcessed(ctx, t, db, chat.ID, server)
			tools, rawBody := model.first()
			require.Contains(t, tools, "bot__echo")
			require.Contains(t, rawBody, "Internal echo")
			require.NotContains(t, rawBody, "Admin echo")
			require.NotContains(t, rawBody, "Caller echo")
			require.True(t, model.sawResult.Load())
			require.NotEmpty(t, admin.snapshot())
			require.NotEmpty(t, caller.snapshot())
		})
	})

	t.Run("InternalServerByChatKind", func(t *testing.T) {
		t.Parallel()
		planMode := database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}
		for _, tc := range []struct {
			name     string
			planMode database.NullChatPlanMode
			chatMode database.NullChatMode
			child    bool
			wantTool bool
		}{
			{name: "Root", wantTool: true},
			{name: "PlanModeRoot", planMode: planMode, wantTool: true},
			{name: "PlanModeChild", planMode: planMode, child: true},
			{name: "ExploreRoot", chatMode: database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				db, ps := dbtestutil.NewDB(t)
				ctx := testutil.Context(t, testutil.WaitLong)
				toolName := ""
				if tc.wantTool {
					toolName = "bot__echo"
				}
				model := newChatInlineMCPModel(t, toolName)
				user, org, modelConfig := seedChatDependenciesWithProvider(t, db, "openai-compat", model.url)
				bot := newChatInlineEchoServer("bot", "Echoes the input")
				var mu sync.Mutex
				var gotChatIDs []uuid.UUID
				server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
					cfg.DisableCallerSuppliedTools = true
					cfg.Experiments = slices.DeleteFunc(slices.Clone(cfg.Experiments), func(e codersdk.Experiment) bool { return e == codersdk.ExperimentChatInlineMCPServers })
					cfg.InternalMCPServers = []chatd.InternalMCPServer{{
						Slug: "bot",
						ServerForChat: func(_ context.Context, chat database.Chat) (*mcp.Server, error) {
							mu.Lock()
							defer mu.Unlock()
							gotChatIDs = append(gotChatIDs, chat.ID)
							return bot, nil
						},
					}}
					cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, model.url))
				})
				opts := chatd.CreateOptions{
					OrganizationID: org.ID, OwnerID: user.ID, Title: "internal-mcp-" + tc.name, ModelConfigID: modelConfig.ID,
					PlanMode: tc.planMode, ChatMode: tc.chatMode,
					InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Use bot.")},
				}
				if tc.child {
					root := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelConfig.ID})
					opts.ParentChatID = uuid.NullUUID{UUID: root.ID, Valid: true}
					opts.RootChatID = uuid.NullUUID{UUID: root.ID, Valid: true}
				}
				chat, err := server.CreateChat(ctx, opts)
				require.NoError(t, err)
				waitForChatProcessed(ctx, t, db, chat.ID, server)
				tools, _ := model.first()
				mu.Lock()
				defer mu.Unlock()
				if !tc.wantTool {
					require.NotContains(t, tools, "bot__echo")
					require.Empty(t, gotChatIDs)
					return
				}
				require.Contains(t, tools, "bot__echo")
				require.True(t, model.sawResult.Load())
				require.NotEmpty(t, gotChatIDs)
				for _, id := range gotChatIDs {
					require.Equal(t, chat.ID, id)
				}
			})
		}
	})
}

func TestForceOnMCPServerEnforcement(t *testing.T) {
	t.Parallel()

	t.Run("CreateChatAndACL", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		forced := newChatInlineMCPServer(t, "forced-mcp", "Echoes")
		denied := newChatInlineMCPServer(t, "acl-denied-forced-mcp", "Echoes")
		model := newChatInlineMCPModel(t, "")
		user, org, modelCfg := seedChatDependenciesWithProvider(t, db, "openai-compat", model.url)

		forcedCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID, DisplayName: "Forced MCP", Slug: "forced-mcp", Url: forced.url, Availability: "force_on",
			CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID, DisplayName: "ACL Denied", Slug: "acl-denied-forced-mcp", Url: denied.url, Availability: "force_on",
			GroupACL:  database.ChatACL{uuid.NewString(): {Permissions: []policy.Action{policy.ActionRead}}},
			UserACL:   database.ChatACL{},
			CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
		})

		authzDB := dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), coderdtest.AccessControlStorePointer())
		server := newActiveTestServer(t, authzDB, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, model.url))
		})
		ownerSubject, _, err := httpmw.UserRBACSubject(dbauthz.AsSystemRestricted(ctx), db, user.ID, rbac.ScopeAll)
		require.NoError(t, err)

		chat, err := server.CreateChat(dbauthz.As(ctx, ownerSubject), chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "forced-mcp-create", ModelConfigID: modelCfg.ID,
			MCPServerIDs: []uuid.UUID{}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
		})
		require.NoError(t, err)
		dbChat, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.ElementsMatch(t, []uuid.UUID{forcedCfg.ID}, dbChat.MCPServerIDs)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		calls := model.allCalls()
		require.NotEmpty(t, calls)
		require.Contains(t, calls[0], "forced-mcp__echo")
		require.NotContains(t, calls[0], "acl-denied-forced-mcp__echo")
	})

	t.Run("SendMessageTamperedList", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		forced, optional := newChatInlineMCPServer(t, "forced-mcp", "Echoes"), newChatInlineMCPServer(t, "optional-mcp", "Echoes")
		model := newChatInlineMCPModel(t, "")
		user, org, modelCfg := seedChatDependenciesWithProvider(t, db, "openai-compat", model.url)
		forcedCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID, DisplayName: "Forced", Slug: "forced-mcp", Url: forced.url, Availability: "force_on",
			CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		optCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID, DisplayName: "Optional", Slug: "optional-mcp", Url: optional.url,
			CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, model.url))
		})
		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "forced-mcp-send", ModelConfigID: modelCfg.ID,
			MCPServerIDs: []uuid.UUID{optCfg.ID}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
		})
		require.NoError(t, err)
		dbChat, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.ElementsMatch(t, []uuid.UUID{optCfg.ID, forcedCfg.ID}, dbChat.MCPServerIDs)
		waitForChatProcessed(ctx, t, db, chat.ID, server)

		for _, tc := range []struct {
			text string
			ids  []uuid.UUID
			want []uuid.UUID
		}{
			{"clear", []uuid.UUID{}, []uuid.UUID{forcedCfg.ID}},
			{"select optional", []uuid.UUID{optCfg.ID}, []uuid.UUID{optCfg.ID, forcedCfg.ID}},
		} {
			ids := tc.ids
			_, err = server.SendMessage(ctx, chatd.SendMessageOptions{
				ChatID: chat.ID, CreatedBy: user.ID,
				Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(tc.text)}, MCPServerIDs: &ids,
			})
			require.NoError(t, err)
			dbChat, err = db.GetChatByID(ctx, chat.ID)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.want, dbChat.MCPServerIDs)
			waitForChatProcessed(ctx, t, db, chat.ID, server)
		}
	})

	t.Run("ExistingChatsPickUpLaterPolicyScopedToOrg", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		forced := newChatInlineMCPServer(t, "forced-mcp", "Echoes")
		model := newChatInlineMCPModel(t, "")
		user, org, modelCfg := seedChatDependenciesWithProvider(t, db, "openai-compat", model.url)
		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, model.url))
		})
		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "forced-mcp-existing", ModelConfigID: modelCfg.ID,
			MCPServerIDs: []uuid.UUID{}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
		})
		require.NoError(t, err)
		waitForChatProcessed(ctx, t, db, chat.ID, server)

		dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID, DisplayName: "Forced", Slug: "forced-mcp", Url: forced.url, Availability: "force_on",
			CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: dbgen.Organization(t, db, database.Organization{}).ID, DisplayName: "Foreign", Slug: "foreign-forced-mcp", Url: forced.url, Availability: "force_on",
			CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
		})

		_, err = server.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("again")},
		})
		require.NoError(t, err)
		waitForChatProcessed(ctx, t, db, chat.ID, server)

		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Empty(t, got.MCPServerIDs)
		calls := model.allCalls()
		require.GreaterOrEqual(t, len(calls), 2)
		require.NotContains(t, calls[0], "forced-mcp__echo")
		require.Contains(t, calls[len(calls)-1], "forced-mcp__echo")
		require.NotContains(t, calls[len(calls)-1], "foreign-forced-mcp__echo")
	})
}
