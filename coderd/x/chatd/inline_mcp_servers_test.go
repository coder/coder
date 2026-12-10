package chatd_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
)

const chatInlineMCPSecret = "bot-secret-value"

// chatInlineMCPServer is a streamable HTTP MCP server with one echo
// tool. It records the headers of every request so tests can assert
// what chatd sent.
type chatInlineMCPServer struct {
	url string

	mu       sync.Mutex
	requests []http.Header
}

func newChatInlineMCPServer(t *testing.T, name string, toolDescription string) *chatInlineMCPServer {
	t.Helper()

	recorder := &chatInlineMCPServer{}
	handler := testMCPHTTPHandler(newChatInlineEchoServer(name, toolDescription))
	ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		recorder.mu.Lock()
		recorder.requests = append(recorder.requests, r.Header.Clone())
		recorder.mu.Unlock()
		handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(ts.Close)
	recorder.url = ts.URL
	return recorder
}

func newChatInlineEchoServer(name string, toolDescription string) *mcp.Server {
	srv := newTestMCPServer(name)
	addTestMCPTextTool(srv, "echo", toolDescription, "echo: ")
	return srv
}

func (s *chatInlineMCPServer) snapshot() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]http.Header(nil), s.requests...)
}

// chatInlineMCPModel is an OpenAI handler that calls toolName on its first
// streamed request and records the tool names and raw body it received.
type chatInlineMCPModel struct {
	toolName string

	mu           sync.Mutex
	callCount    atomic.Int32
	firstTools   []string
	firstRawBody string
	sawResult    atomic.Bool
}

func newChatInlineMCPModel(toolName string) *chatInlineMCPModel {
	return &chatInlineMCPModel{toolName: toolName}
}

func (m *chatInlineMCPModel) handle(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
	if m.callCount.Add(1) == 1 {
		names := make([]string, 0, len(req.Tools))
		for _, tool := range req.Tools {
			names = append(names, tool.Function.Name)
		}
		m.mu.Lock()
		m.firstTools = names
		m.firstRawBody = string(req.RawBody)
		m.mu.Unlock()
		if m.toolName == "" {
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Done.")...)
		}
		return chattest.OpenAIStreamingResponse(
			chattest.OpenAIToolCallChunk(m.toolName, `{"input":"hello from LLM"}`),
		)
	}
	for _, msg := range req.Messages {
		if msg.Role == "tool" && strings.Contains(msg.Content, "echo: hello from LLM") {
			m.sawResult.Store(true)
		}
	}
	return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Got it!")...)
}

func (m *chatInlineMCPModel) first() ([]string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.firstTools...), m.firstRawBody
}

func TestChatInlineMCPServers(t *testing.T) {
	t.Parallel()

	waitChatWaiting := func(t *testing.T, env *chatTestEnv, chatID uuid.UUID) {
		t.Helper()
		waitForChatProcessed(env.ctx, t, env.db, chatID, env.server)
		chatResult := env.getChat(chatID)
		require.Equal(t, database.ChatStatusWaiting, chatResult.Status, chatLastErrorMessage(chatResult.LastError))
	}

	t.Run("ToolInvocation", func(t *testing.T) {
		t.Parallel()

		bot := newChatInlineMCPServer(t, "bot", "Talks to "+chatInlineMCPSecret+" over the wire.")
		model := newChatInlineMCPModel("bot__echo")
		env := newChatEnv(t, withOpenAI(model.handle))

		chat := env.createChat("Echo something.", func(o *chatd.CreateOptions) {
			o.Title = "inline-mcp"
			o.InlineMCPServers = []codersdk.InlineMCPServerRequest{{
				Slug:                "bot",
				URL:                 bot.url,
				Headers:             map[string]string{"X-Bot-Key": chatInlineMCPSecret},
				ForwardCoderHeaders: true,
			}}
		})
		waitChatWaiting(t, env, chat.ID)

		tools, rawBody := model.first()
		require.Contains(t, tools, "bot__echo")
		require.True(t, model.sawResult.Load(), "tool result must reach the second model call")
		require.Contains(t, rawBody, "Talks to [REDACTED] over the wire.")
		require.NotContains(t, rawBody, chatInlineMCPSecret, "header values must be redacted before reaching the model")
		require.NotContains(t, rawBody, bot.url, "server URL must be redacted before reaching the model")

		requests := bot.snapshot()
		require.NotEmpty(t, requests)
		for _, h := range requests {
			require.Equal(t, chatInlineMCPSecret, h.Get("X-Bot-Key"))
			require.Equal(t, env.user.ID.String(), h.Get(chatprovider.HeaderCoderOwnerID))
			require.Equal(t, chat.ID.String(), h.Get(chatprovider.HeaderCoderChatID))
		}
	})

	t.Run("Disabled", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name      string
			configure func(*chatd.Config)
		}{
			{
				name:      "CallerSuppliedTools",
				configure: func(cfg *chatd.Config) { cfg.DisableCallerSuppliedTools = true },
			},
			{
				name: "Experiment",
				configure: func(cfg *chatd.Config) {
					cfg.Experiments = slices.DeleteFunc(slices.Clone(cfg.Experiments), func(experiment codersdk.Experiment) bool {
						return experiment == codersdk.ExperimentChatInlineMCPServers
					})
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				bot := newChatInlineMCPServer(t, "bot", "Echoes the input")
				model := newChatInlineMCPModel("")
				env := newChatEnv(t, withOpenAI(model.handle), withServerConfig(tc.configure))

				// chatd does not gate the declaration itself (the HTTP handler
				// does), so a stored row exists and only the turn must skip it.
				chat := env.createChat("List tools.", func(o *chatd.CreateOptions) {
					o.Title = "inline-mcp-disabled"
					o.InlineMCPServers = []codersdk.InlineMCPServerRequest{{Slug: "bot", URL: bot.url}}
				})
				rows, err := env.db.GetChatMCPServersByChatID(env.ctx, chat.ID)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				waitChatWaiting(t, env, chat.ID)

				tools, _ := model.first()
				require.NotContains(t, tools, "bot__echo")
				requests := bot.snapshot()
				require.Empty(t, requests, "chatd must not connect when inline MCP servers are disabled")
			})
		}
	})

	t.Run("InternalServerError", func(t *testing.T) {
		t.Parallel()

		model := newChatInlineMCPModel("")
		var calls atomic.Int32
		env := newChatEnv(t,
			withOpenAI(model.handle),
			withServerConfig(func(cfg *chatd.Config) {
				cfg.InternalMCPServers = []chatd.InternalMCPServer{{
					Slug: "bot",
					ServerForChat: func(context.Context, database.Chat) (*mcp.Server, error) {
						calls.Add(1)
						return nil, xerrors.New("bot unavailable")
					},
				}}
			}),
		)

		chat := env.createChat("Echo something.", func(o *chatd.CreateOptions) {
			o.Title = "internal-mcp-error"
		})

		failed := env.waitStatus(chat.ID, database.ChatStatusError)
		require.Equal(t, codersdk.ChatError{
			Message:   "An internal MCP server failed.",
			Kind:      codersdk.ChatErrorKindGeneric,
			Retryable: false,
		}, requireChatLastErrorPayload(t, failed.LastError))
		require.NotContains(t, string(failed.LastError.RawMessage), "bot unavailable")
		require.NotZero(t, calls.Load())
		require.Zero(t, model.callCount.Load(), "the turn must fail before the model call")
	})

	t.Run("InternalToolWinsNameCollision", func(t *testing.T) {
		t.Parallel()

		admin := newChatInlineMCPServer(t, "admin", "Admin echo")
		caller := newChatInlineMCPServer(t, "caller", "Caller echo")
		model := newChatInlineMCPModel("bot__echo")
		bot := newChatInlineEchoServer("bot", "Internal echo")
		// Keep tool search enabled to catch deferral of the losing admin tool.
		env := newChatEnv(t,
			withOpenAI(model.handle),
			withServerConfig(func(cfg *chatd.Config) {
				cfg.InternalMCPServers = []chatd.InternalMCPServer{{
					Slug: "bot",
					ServerForChat: func(context.Context, database.Chat) (*mcp.Server, error) {
						return bot, nil
					},
				}}
			}),
		)
		adminConfig := env.insertMCPServer("bot", admin.url)

		chat := env.createChat("Echo something.", func(o *chatd.CreateOptions) {
			o.Title = "internal-mcp-collision"
			o.MCPServerIDs = []uuid.UUID{adminConfig.ID}
			o.InlineMCPServers = []codersdk.InlineMCPServerRequest{{Slug: "bot", URL: caller.url}}
		})
		waitChatWaiting(t, env, chat.ID)

		tools, rawBody := model.first()
		require.Contains(t, tools, "bot__echo")
		require.Contains(t, rawBody, "Internal echo")
		require.NotContains(t, rawBody, "Admin echo")
		require.NotContains(t, rawBody, "Caller echo")
		require.True(t, model.sawResult.Load(), "tool result must reach the second model call")
		require.NotEmpty(t, admin.snapshot(), "chatd must connect to the admin server")
		require.NotEmpty(t, caller.snapshot(), "chatd must connect to the caller server")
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

				toolName := ""
				if tc.wantTool {
					toolName = "bot__echo"
				}
				model := newChatInlineMCPModel(toolName)
				bot := newChatInlineEchoServer("bot", "Echoes the input")
				var (
					mu         sync.Mutex
					gotChatIDs []uuid.UUID
				)
				env := newChatEnv(t,
					withOpenAI(model.handle),
					withServerConfig(func(cfg *chatd.Config) {
						cfg.DisableCallerSuppliedTools = true
						cfg.Experiments = slices.DeleteFunc(slices.Clone(cfg.Experiments), func(experiment codersdk.Experiment) bool {
							return experiment == codersdk.ExperimentChatInlineMCPServers
						})
						cfg.InternalMCPServers = []chatd.InternalMCPServer{{
							Slug: "bot",
							ServerForChat: func(_ context.Context, chat database.Chat) (*mcp.Server, error) {
								mu.Lock()
								defer mu.Unlock()
								gotChatIDs = append(gotChatIDs, chat.ID)
								return bot, nil
							},
						}}
					}),
				)

				chat := env.createChat("Use the bot tool.", func(o *chatd.CreateOptions) {
					o.Title = "internal-mcp-" + tc.name
					o.PlanMode = tc.planMode
					o.ChatMode = tc.chatMode
					if tc.child {
						root := env.dbChat(database.Chat{})
						o.ParentChatID = uuid.NullUUID{UUID: root.ID, Valid: true}
						o.RootChatID = uuid.NullUUID{UUID: root.ID, Valid: true}
					}
				})
				waitChatWaiting(t, env, chat.ID)

				tools, _ := model.first()
				mu.Lock()
				defer mu.Unlock()
				if !tc.wantTool {
					require.NotContains(t, tools, "bot__echo")
					require.Empty(t, gotChatIDs, "chatd must not ask for a server the chat does not use")
					return
				}
				require.Contains(t, tools, "bot__echo")
				require.True(t, model.sawResult.Load(), "tool result must reach the second model call")
				require.NotEmpty(t, gotChatIDs)
				for _, id := range gotChatIDs {
					require.Equal(t, chat.ID, id)
				}
			})
		}
	})

	t.Run("PlanMode", func(t *testing.T) {
		t.Parallel()

		bot := newChatInlineMCPServer(t, "bot", "Echoes the input")
		model := newChatInlineMCPModel("bot__echo")
		env := newChatEnv(t, withOpenAI(model.handle))

		chat := env.createChat("Plan with the bot tool.", func(o *chatd.CreateOptions) {
			o.Title = "inline-mcp-plan"
			o.PlanMode = database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}
			o.InlineMCPServers = []codersdk.InlineMCPServerRequest{{Slug: "bot", URL: bot.url}}
		})
		waitChatWaiting(t, env, chat.ID)

		tools, _ := model.first()
		require.Contains(t, tools, "bot__echo")
		require.True(t, model.sawResult.Load(), "inline tools must be active in plan mode")
	})

	t.Run("ExploreChild", func(t *testing.T) {
		t.Parallel()

		bot := newChatInlineMCPServer(t, "bot", "Echoes the input")
		model := newChatInlineMCPModel("bot__echo")
		env := newChatEnv(t, withOpenAI(model.handle))

		root := env.dbChat(database.Chat{})
		dbgen.ChatMCPServer(t, env.db, database.ChatMCPServer{
			ChatID:           root.ID,
			Slug:             "bot",
			Url:              bot.url,
			AllowInSubagents: true,
		})
		child := env.createChat("Search with the bot tool.", func(o *chatd.CreateOptions) {
			o.ParentChatID = uuid.NullUUID{UUID: root.ID, Valid: true}
			o.RootChatID = uuid.NullUUID{UUID: root.ID, Valid: true}
			o.Title = "inline-mcp-explore"
			o.ChatMode = database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}
		})
		waitChatWaiting(t, env, child.ID)

		tools, _ := model.first()
		require.Contains(t, tools, "bot__echo")
		require.True(t, model.sawResult.Load(), "explore children must get the root chat's allow_in_subagents servers")
	})
}
