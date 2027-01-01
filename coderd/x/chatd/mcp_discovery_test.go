package chatd_test

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type discoveryCall struct{ id, name, input string }

type discoveryRequest struct {
	tools    string
	system   string
	messages []string
}

type discoveryOptions struct {
	webSearch    bool
	stablePrefix bool
	// compact requests a manual compaction after the scripted turn, whose
	// summary call becomes the last recorded request.
	compact bool
	steps   []discoveryCall
}

type discoveryRun struct {
	requests []discoveryRequest
	parts    []codersdk.ChatMessagePart
	metrics  *prometheus.Registry
}

// runDiscoveryChat runs one chat with two deferred MCP tools, repo__echo and
// repo__other, against a model that makes the scripted tool calls.
func runDiscoveryChat(t *testing.T, opts discoveryOptions) discoveryRun {
	t.Helper()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	mcp := newTestMCPServer("repo")
	addTestMCPTextTool(mcp, "echo", "Echo the input", "echo: ")
	addTestMCPTextTool(mcp, "other", "Other action", "other: ")
	ts := httptest.NewServer(testMCPHTTPHandler(mcp))
	t.Cleanup(ts.Close)

	var mu sync.Mutex
	var requests []discoveryRequest
	// next records the request and returns its scripted tool call. The
	// Anthropic cache_control breakpoints move to the newest message on
	// every request, so they are not part of the compared prefix.
	next := func(body []byte) discoveryCall {
		mu.Lock()
		defer mu.Unlock()
		parsed := gjson.Parse(strings.ReplaceAll(string(body), `,"cache_control":{"type":"ephemeral"}`, ""))
		req := discoveryRequest{
			tools:  parsed.Get("tools").Raw,
			system: parsed.Get("system").Raw,
		}
		for _, message := range parsed.Get("messages").Array() {
			req.messages = append(req.messages, message.Raw)
		}
		requests = append(requests, req)
		if len(requests) > len(opts.steps) {
			return discoveryCall{}
		}
		return opts.steps[len(requests)-1]
	}
	url := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
		if !req.Stream {
			return chattest.AnthropicNonStreamingResponse("title")
		}
		s := next(req.RawBody)
		if s.id == "" {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
		}
		chunks := chattest.AnthropicToolCallChunks(s.name, s.input)
		chunks[1].ContentBlock.ID = s.id
		return chattest.AnthropicStreamingResponse(chunks...)
	})
	user, org, _ := seedChatDependenciesWithProvider(t, db, "anthropic", url)
	var callConfig codersdk.ChatModelCallConfig
	if opts.webSearch {
		callConfig.ProviderOptions = &codersdk.ChatModelProviderOptions{
			Anthropic: &codersdk.ChatModelAnthropicProviderOptions{WebSearchEnabled: new(true)},
		}
	}
	model := insertChatModelConfigWithCallConfig(t, db, user.ID, "anthropic", "claude-opus-4-6", callConfig)
	owner := uuid.NullUUID{UUID: user.ID, Valid: true}
	cfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: org.ID, Slug: "repo", Url: ts.URL, CreatedBy: owner, UpdatedBy: owner})
	metrics := prometheus.NewRegistry()
	server := newOpenAIResponsesTestServer(t, db, ps, func(c *chatd.Config) {
		c.PrometheusRegistry = metrics
		c.UserExperiments = func(_ context.Context, ownerID uuid.UUID) codersdk.Experiments {
			if opts.stablePrefix && ownerID == user.ID {
				return codersdk.Experiments{codersdk.ExperimentChatStableToolPrefix}
			}
			return nil
		}
		c.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url, chattest.WithPreservePath()))
	})
	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "mcp discovery",
		ModelConfigID:      model.ID,
		MCPServerIDs:       []uuid.UUID{cfg.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("echo a message")},
	})
	require.NoError(t, err)
	waitForChatProcessed(ctx, t, db, chat.ID, server)
	wantRequests := len(opts.steps) + 1
	if opts.compact {
		chat, err = db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		_, err = server.CompactChat(ctx, chat)
		require.NoError(t, err)
		waitForChatProcessed(ctx, t, db, chat.ID, server)
		wantRequests++
	}

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, requests, wantRequests)
	return discoveryRun{
		requests: requests,
		parts:    chatToolParts(ctx, t, db, chat.ID),
		metrics:  metrics,
	}
}

// requireStablePrefix asserts the prompt cache prefix invariant: tool
// definitions, system prompt, and every previously sent message stay
// byte-for-byte identical on every step.
func requireStablePrefix(t *testing.T, requests []discoveryRequest) {
	t.Helper()
	for i := 1; i < len(requests); i++ {
		prev, curr := requests[i-1], requests[i]
		require.Equal(t, prev.tools, curr.tools, "tool definitions changed at request %d", i)
		require.Equal(t, prev.system, curr.system, "system prompt changed at request %d", i)
		require.Greater(t, len(curr.messages), len(prev.messages), "request %d did not append messages", i)
		require.Equal(t, prev.messages, curr.messages[:len(prev.messages)],
			"prompt prefix mutated between request %d and request %d", i-1, i)
	}
}

// experimentMetric sums an experiment counter over the series of one stable
// tool prefix arm that have all of the other given label values.
func experimentMetric(t *testing.T, run discoveryRun, name, arm string, labels ...string) float64 {
	t.Helper()
	labels = append(labels, arm)
	families, err := run.metrics.Gather()
	require.NoError(t, err)
	total := 0.0
	for _, family := range families {
		if family.GetName() != "coderd_chatd_experiment_"+name {
			continue
		}
		for _, metric := range family.GetMetric() {
			var values []string
			for _, label := range metric.GetLabel() {
				values = append(values, label.GetValue())
			}
			if !slices.ContainsFunc(labels, func(want string) bool { return !slices.Contains(values, want) }) {
				total += metric.GetCounter().GetValue()
			}
		}
	}
	return total
}

func TestNativeDiscovery(t *testing.T) {
	t.Parallel()
	run := runDiscoveryChat(t, discoveryOptions{
		webSearch:    true,
		stablePrefix: true,
		// The summary call resends the history, so it must share the
		// prefix and define every tool the history references.
		compact: true,
		steps: []discoveryCall{
			{"call_search", "find_tools", `{"names":["repo__echo"]}`},
			{"call_echo", "repo__echo", `{"input":"hello"}`},
			{"call_empty", "find_tools", `{"queries":["zzzz"]}`},
			{"call_bad_args", "repo__echo", `{"input":7}`},
		},
	})
	requireStablePrefix(t, run.requests)

	tools := gjson.Parse(run.requests[0].tools)
	require.NotContains(t, tools.Raw, "Direct calls to cataloged tools also work")
	require.Contains(t, tools.Raw, "web_search")
	var deferred []string
	for _, tool := range tools.Array() {
		if tool.Get("defer_loading").Bool() {
			deferred = append(deferred, tool.Get("name").String())
		}
	}
	require.ElementsMatch(t, []string{"repo__echo", "repo__other"}, deferred)

	toolResult := func(id string) string {
		for _, message := range run.requests[len(run.requests)-1].messages {
			for _, block := range gjson.Get(message, "content").Array() {
				if block.Get("tool_use_id").String() == id {
					return block.Get("content").Raw
				}
			}
		}
		return ""
	}
	require.JSONEq(t, `[{"type":"tool_reference","tool_name":"repo__echo"}]`, toolResult("call_search"))
	require.Contains(t, toolResult("call_echo"), "echo: hello")
	// A result that is empty of references keeps its text.
	require.Contains(t, toolResult("call_empty"), "total_deferred")

	for _, part := range run.parts {
		if part.ToolCallID == "call_echo" {
			require.Equal(t, "repo__echo", part.ToolName)
			require.False(t, part.IsError)
		}
		if part.ToolCallID == "call_search" && part.Type == codersdk.ChatMessagePartTypeToolResult {
			require.Contains(t, string(part.Result), "activated", "history must keep the search result")
		}
	}
	// The metrics count assistant steps, not the compaction.
	require.EqualValues(t, len(run.requests)-1, experimentMetric(t, run, "steps_total", "native"))
	require.EqualValues(t, 1, experimentMetric(t, run, "tool_calls_total", "native", "mcp", "valid"))
	require.EqualValues(t, 1, experimentMetric(t, run, "tool_calls_total", "native", "mcp", "invalid"))
	require.Positive(t, experimentMetric(t, run, "tokens_total", "native", "input"))
}

// TestBaselineDiscovery covers the control arm: the same chat with the
// experiment off grows the advertised tools and records the baseline arm.
func TestBaselineDiscovery(t *testing.T) {
	t.Parallel()
	run := runDiscoveryChat(t, discoveryOptions{
		steps: []discoveryCall{
			{"call_search", "find_tools", `{"names":["repo__echo"]}`},
			{"call_echo", "repo__echo", `{"input":"hello"}`},
		},
	})
	require.NotContains(t, run.requests[0].tools, `"name":"repo__`)
	require.Contains(t, run.requests[1].tools, `"name":"repo__echo"`)
	require.NotContains(t, run.requests[1].tools, "defer_loading")
	require.NotContains(t, strings.Join(run.requests[2].messages, ""), "tool_reference")
	require.EqualValues(t, len(run.requests), experimentMetric(t, run, "steps_total", "baseline"))
	require.EqualValues(t, 1, experimentMetric(t, run, "tool_calls_total", "baseline", "mcp", "valid"))
}
