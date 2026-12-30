package chatd_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestDedupeMCPResults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		on         codersdk.Experiments
		arm        string
		wantCopies int
	}{
		{name: "On", on: codersdk.Experiments{codersdk.ExperimentChatDedupeMCPResults}, arm: "on", wantCopies: 1},
		{name: "Off", arm: "baseline", wantCopies: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)

			mcpServer := newTestMCPServer("repo")
			mcpServer.AddTool(&mcp.Tool{
				Name:        "status",
				InputSchema: map[string]any{"type": "object"},
			}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{
					Content:           []mcp.Content{&mcp.TextContent{Text: `{ "status": "echoed" }`}},
					StructuredContent: map[string]any{"status": "echoed"},
				}, nil
			})
			ts := httptest.NewServer(testMCPHTTPHandler(mcpServer))
			t.Cleanup(ts.Close)

			var requests atomic.Int32
			var lastRequest atomic.Value
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				lastRequest.Store(string(req.RawBody))
				switch requests.Add(1) {
				case 1:
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("find_tools", `{"names":["repo__status"]}`))
				case 2:
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("repo__status", `{}`))
				default:
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				}
			})

			user, org, model := seedChatDependenciesWithProvider(t, db, "openai", url)
			owner := uuid.NullUUID{UUID: user.ID, Valid: true}
			cfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: org.ID, Slug: "repo", Url: ts.URL, CreatedBy: owner, UpdatedBy: owner})
			metrics := prometheus.NewRegistry()
			server := newOpenAIResponsesTestServer(t, db, ps, func(c *chatd.Config) {
				c.PrometheusRegistry = metrics
				c.UserExperiments = func(context.Context, uuid.UUID) codersdk.Experiments { return tc.on }
				c.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			})
			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID:     org.ID,
				OwnerID:            user.ID,
				Title:              "dedupe",
				ModelConfigID:      model.ID,
				MCPServerIDs:       []uuid.UUID{cfg.ID},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("get the status")},
			})
			require.NoError(t, err)
			waitForChatProcessed(ctx, t, db, chat.ID, server)

			require.EqualValues(t, 3, requests.Load())
			require.Equal(t, tc.wantCopies, strings.Count(lastRequest.Load().(string), "echoed"))
			families, err := metrics.Gather()
			require.NoError(t, err)
			steps := map[string]float64{}
			for _, family := range families {
				if family.GetName() != "coderd_chatd_experiment_steps_total" {
					continue
				}
				for _, metric := range family.GetMetric() {
					for _, label := range metric.GetLabel() {
						if label.GetName() == "chat_dedupe_mcp_results" {
							steps[label.GetValue()] += metric.GetCounter().GetValue()
						}
					}
				}
			}
			require.Equal(t, map[string]float64{tc.arm: 3}, steps)
		})
	}
}
