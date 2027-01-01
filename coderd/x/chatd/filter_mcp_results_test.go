package chatd_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestFilterMCPResults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		on   codersdk.Experiments
		// offered is whether find_tools describes the arguments to the model.
		offered bool
	}{
		{name: "On", on: codersdk.Experiments{codersdk.ExperimentChatFilterMCPResults}, offered: true},
		{name: "Off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)

			mcpServer := newTestMCPServer("repo")
			mcpServer.AddTool(&mcp.Tool{
				Name:        "list",
				InputSchema: map[string]any{"type": "object"},
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				rows := strings.TrimSuffix(strings.Repeat(`{"state":"row-state","body":"row-body"},`, 12), ",")
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "[" + rows + "]"}}}, nil
			})
			ts := httptest.NewServer(testMCPHTTPHandler(mcpServer))
			t.Cleanup(ts.Close)

			var requests atomic.Int32
			var offered atomic.Bool
			var lastRequest atomic.Value
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				lastRequest.Store(string(req.RawBody))
				switch requests.Add(1) {
				case 1:
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("find_tools", `{"names":["repo__list"]}`))
				case 2:
					offered.Store(strings.Contains(string(req.RawBody), "select_fields") && strings.Contains(string(req.RawBody), "count_by"))
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("repo__list", `{"select_fields":["state"]}`))
				default:
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				}
			})

			user, org, model := seedChatDependenciesWithProvider(t, db, "openai", url)
			owner := uuid.NullUUID{UUID: user.ID, Valid: true}
			cfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: org.ID, Slug: "repo", Url: ts.URL, CreatedBy: owner, UpdatedBy: owner})
			server := newOpenAIResponsesTestServer(t, db, ps, func(c *chatd.Config) {
				c.UserExperiments = func(context.Context, uuid.UUID) codersdk.Experiments { return tc.on }
				c.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			})
			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID:     org.ID,
				OwnerID:            user.ID,
				Title:              "filter",
				ModelConfigID:      model.ID,
				MCPServerIDs:       []uuid.UUID{cfg.ID},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("list the states")},
			})
			require.NoError(t, err)
			waitForChatProcessed(ctx, t, db, chat.ID, server)

			require.EqualValues(t, 3, requests.Load())
			require.Equal(t, tc.offered, offered.Load())
			require.Contains(t, lastRequest.Load().(string), "row-state")
			require.Equal(t, !tc.offered, strings.Contains(lastRequest.Load().(string), "row-body"))
		})
	}
}
