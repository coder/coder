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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

type discoveryCall struct{ id, name, input string }

type discoveryRequest struct {
	tools    string
	system   string
	messages []string
}

type discoveryOptions struct {
	provider     string
	model        string
	webSearch    bool
	stablePrefix bool
	// compact requests a manual compaction after the scripted turn, whose
	// summary call becomes the last recorded request.
	compact bool
	// replaceServerAt is the ID of a scripted call. While the model makes it,
	// the MCP server is deleted and another one takes over its slug.
	replaceServerAt string
	steps           []discoveryCall
	hooks           func(agenthooks.PreToolUseData) string
}

type discoveryRun struct {
	requests   []discoveryRequest
	parts      []codersdk.ChatMessagePart
	promptRows []database.ChatMessage
	config     database.MCPServerConfig
	metrics    *prometheus.Registry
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

	chatIDs := make(chan uuid.UUID, 1)
	var replaceServer func()
	var mu sync.Mutex
	var requests []discoveryRequest
	// next records the request and returns its scripted tool call. The
	// Anthropic cache_control breakpoints move to the newest message on
	// every request, so they are not part of the compared prefix.
	next := func(body []byte, messageField string) discoveryCall {
		mu.Lock()
		defer mu.Unlock()
		parsed := gjson.Parse(strings.ReplaceAll(string(body), `,"cache_control":{"type":"ephemeral"}`, ""))
		req := discoveryRequest{
			tools:  parsed.Get("tools").Raw,
			system: parsed.Get("system").Raw + parsed.Get("instructions").Raw,
		}
		for _, message := range parsed.Get(messageField).Array() {
			req.messages = append(req.messages, message.Raw)
		}
		requests = append(requests, req)
		if len(requests) > len(opts.steps) {
			return discoveryCall{}
		}
		step := opts.steps[len(requests)-1]
		if step.id == opts.replaceServerAt {
			replaceServer()
		}
		return step
	}
	var url string
	if opts.provider == "anthropic" {
		url = chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			s := next(req.RawBody, "messages")
			if s.id == "" {
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
			}
			chunks := chattest.AnthropicToolCallChunks(s.name, s.input)
			chunks[1].ContentBlock.ID = s.id
			return chattest.AnthropicStreamingResponse(chunks...)
		})
	} else {
		url = chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			s := next(req.RawBody, "input")
			if s.id == "" {
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			}
			chunk := chattest.OpenAIToolCallChunk(s.name, s.input)
			chunk.Choices[0].ToolCalls[0].ID = s.id
			return chattest.OpenAIStreamingResponse(chunk)
		})
	}
	user, org, _ := seedChatDependenciesWithProvider(t, db, opts.provider, url)
	var callConfig codersdk.ChatModelCallConfig
	if opts.webSearch {
		callConfig.ProviderOptions = &codersdk.ChatModelProviderOptions{
			Anthropic: &codersdk.ChatModelAnthropicProviderOptions{WebSearchEnabled: new(true)},
		}
	}
	model := insertChatModelConfigWithCallConfig(t, db, user.ID, opts.provider, opts.model, callConfig)
	owner := uuid.NullUUID{UUID: user.ID, Valid: true}
	cfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: org.ID, Slug: "repo", Url: ts.URL, CreatedBy: owner, UpdatedBy: owner})
	replaceServer = func() {
		assert.NoError(t, db.DeleteMCPServerConfigByID(ctx, cfg.ID))
		replacement := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: org.ID, Slug: "repo", Url: ts.URL, CreatedBy: owner, UpdatedBy: owner})
		_, err := db.UpdateChatMCPServerIDs(ctx, database.UpdateChatMCPServerIDsParams{ID: <-chatIDs, MCPServerIDs: []uuid.UUID{replacement.ID}})
		assert.NoError(t, err)
	}
	metrics := prometheus.NewRegistry()
	server := newOpenAIResponsesTestServer(t, db, ps, func(c *chatd.Config) {
		c.PrometheusRegistry = metrics
		c.UserExperiments = func(_ context.Context, ownerID uuid.UUID) codersdk.Experiments {
			if opts.stablePrefix && ownerID == user.ID {
				return codersdk.Experiments{codersdk.ExperimentChatStableToolPrefix}
			}
			return nil
		}
		var transportOpts []chattest.MockAIBridgeTransportOption
		if opts.provider == "anthropic" {
			transportOpts = append(transportOpts, chattest.WithPreservePath())
		}
		c.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url, transportOpts...))
		if opts.hooks != nil {
			c.HookDispatcher = newHookDispatcher(t, db, preToolUseConsumer(t, opts.hooks))
		}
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
	chatIDs <- chat.ID
	waitForChatProcessed(ctx, t, db, chat.ID, server)
	promptRows, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
	require.NoError(t, err)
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
		requests:   requests,
		parts:      chatToolParts(ctx, t, db, chat.ID),
		promptRows: promptRows,
		config:     cfg,
		metrics:    metrics,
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

func TestPortableDiscovery(t *testing.T) {
	t.Parallel()
	steps := []discoveryCall{
		{"call_search", "find_tools", `{"names":["repo__echo"]}`},
		{"call_unknown", "call_discovered", `{"name":"repo__missing","arguments":"{\"input\":\"bad\"}"}`},
		{"call_bad_args", "call_discovered", `{"name":"repo__echo","arguments":"[]"}`},
		{"call_deny", "call_discovered", `{"name":"repo__echo","arguments":"{\"input\":\"deny\"}"}`},
		{"call_echo", "call_discovered", `{"name":"repo__echo","arguments":"{\"input\":\"before\"}"}`},
		{"call_search_2", "find_tools", `{"names":["repo__other"]}`},
		{"call_direct", "call_discovered", `{"name":"repo__other","arguments":"{\"input\":\"direct\"}"}`},
	}
	var mu sync.Mutex
	var admitted []string
	var echoInput string
	run := runDiscoveryChat(t, discoveryOptions{
		provider:     "openai",
		model:        "gpt-4o",
		compact:      true,
		stablePrefix: true,
		steps:        steps,
		hooks: func(data agenthooks.PreToolUseData) string {
			mu.Lock()
			defer mu.Unlock()
			admitted = append(admitted, data.ToolUseID+":"+data.ToolName)
			switch data.ToolUseID {
			case "call_deny":
				return `{"permission":{"decision":"deny","reason":"blocked by policy"}}`
			case "call_echo":
				echoInput = string(data.ToolInput)
				return `{"permission":{"decision":"allow","input_override":{"input":"after"}}}`
			default:
				return `{}`
			}
		},
	})
	mu.Lock()
	defer mu.Unlock()
	requests, parts, cfg := run.requests, run.parts, run.config

	require.Contains(t, requests[0].tools, `"name":"call_discovered"`)
	require.NotContains(t, requests[0].tools, `"name":"repo__`)
	require.JSONEq(t, `{"input":"before"}`, echoInput)
	requireStablePrefix(t, requests)

	// The metrics count assistant steps, not the compaction.
	require.EqualValues(t, len(requests)-1, experimentMetric(t, run, "steps_total", "portable"))
	require.EqualValues(t, 3, experimentMetric(t, run, "tool_calls_total", "portable", "mcp", "valid"))
	require.EqualValues(t, 2, experimentMetric(t, run, "tool_calls_total", "portable", "mcp", "invalid"))

	// Model prompt receives frozen schemas in find_tools results and re-enveloped calls.
	lastMessages := strings.Join(requests[len(requests)-1].messages, "")
	require.Contains(t, lastMessages, "The input string")
	require.Contains(t, lastMessages, "echo: after")
	require.NotContains(t, lastMessages, `"name":"repo__`, "the model must see only the wrapper's calls")
	require.Contains(t, lastMessages, "other: direct")

	// Invalid wrappers are rejected before pre_tool_use hooks; valid calls run hooks under canonical names.
	require.Equal(t, []string{
		"call_search:find_tools",
		"call_deny:repo__echo",
		"call_echo:repo__echo",
		"call_search_2:find_tools",
		"call_direct:repo__other",
	}, admitted)

	// Model-visible prompt rows for find_tools carry schemas, while user-visible rows omit them.
	modelSearchCount := 0
	for _, row := range run.promptRows {
		if row.Role != database.ChatMessageRoleTool {
			continue
		}
		parsed, parseErr := chatprompt.ParseContent(row)
		require.NoError(t, parseErr)
		for _, part := range parsed {
			if part.ToolCallID == "call_search" || part.ToolCallID == "call_search_2" {
				modelSearchCount++
				require.Equal(t, database.ChatMessageVisibilityModel, row.Visibility)
				require.Contains(t, string(part.Result), `"schemas"`)
			}
		}
	}
	require.Equal(t, 2, modelSearchCount)

	require.Len(t, parts, 2*len(steps)+2, "each call with its result, then the compaction")
	for i, s := range steps {
		callPart, result := parts[2*i], parts[2*i+1]
		require.Equal(t, s.id, callPart.ToolCallID)
		require.Equal(t, s.id, result.ToolCallID)
		require.Equal(t, callPart.ToolName, result.ToolName)
		switch s.id {
		case "call_search", "call_search_2":
			require.False(t, result.IsError)
			require.NotContains(t, string(result.Result), `"schemas"`)
		case "call_echo":
			require.Equal(t, "repo__echo", callPart.ToolName)
			require.Equal(t, cfg.ID, callPart.MCPServerConfigID.UUID)
			require.JSONEq(t, `{"input":"after"}`, string(callPart.Args))
			require.False(t, result.IsError)
			require.Contains(t, string(result.Result), "echo: after")
		case "call_direct":
			require.Equal(t, "repo__other", callPart.ToolName)
			require.Equal(t, cfg.ID, callPart.MCPServerConfigID.UUID)
			require.JSONEq(t, `{"input":"direct"}`, string(callPart.Args))
			require.False(t, result.IsError)
			require.Contains(t, string(result.Result), "other: direct")
		default:
			require.True(t, result.IsError, "%s was not rejected", s.id)
		}
	}
}

// A call that the model made for one MCP server must not run on another.
func TestPortableDiscoveryRejectsReplacedServer(t *testing.T) {
	t.Parallel()
	run := runDiscoveryChat(t, discoveryOptions{
		provider:        "openai",
		model:           "gpt-4o",
		stablePrefix:    true,
		replaceServerAt: "call_echo",
		steps: []discoveryCall{
			{"call_search", "find_tools", `{"names":["repo__echo"]}`},
			{"call_echo", "call_discovered", `{"name":"repo__echo","arguments":"{\"input\":\"hello\"}"}`},
		},
	})
	result := run.parts[len(run.parts)-1]
	require.Equal(t, "call_echo", result.ToolCallID)
	require.True(t, result.IsError)
	require.Contains(t, string(result.Result), "MCP server binding changed")
}

func TestNativeDiscovery(t *testing.T) {
	t.Parallel()
	run := runDiscoveryChat(t, discoveryOptions{
		provider: "anthropic",
		model:    "claude-opus-4-6",
		// Provider tools rule out the portable mode, but not this one.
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
	require.NotContains(t, tools.Raw, "call_discovered")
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
		provider: "anthropic",
		model:    "claude-opus-4-6",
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

func TestOpenAINativeDiscovery(t *testing.T) {
	t.Parallel()
	steps := []discoveryCall{
		{"call_search", "find_tools", `{"names":["repo__echo"]}`},
		{"call_echo", "repo__echo", `{"input":"hello"}`},
		{"call_search2", "find_tools", `{"names":["repo__other"]}`},
		{"call_other", "repo__other", `{"input":"world"}`},
	}
	run := runDiscoveryChat(t, discoveryOptions{
		provider:     "openai",
		model:        "gpt-5.4",
		stablePrefix: true,
		compact:      true,
		steps:        steps,
	})
	// Every main step and the compaction summary share the exact same top-level
	// tools and prefix so the compaction call can hit the chat's prompt cache.
	requireStablePrefix(t, run.requests)

	// Top-level tools never declare repo__echo, repo__other, or call_discovered.
	var topNames []string
	for _, tool := range gjson.Parse(run.requests[0].tools).Array() {
		topNames = append(topNames, tool.Get("name").String())
	}
	require.NotContains(t, topNames, "repo__echo")
	require.NotContains(t, topNames, "repo__other")
	require.NotContains(t, topNames, "call_discovered")

	// Request 1 (after first find_tools) declares repo__echo inline via additional_tools.
	additional := func(req discoveryRequest) [][]string {
		var batches [][]string
		for _, raw := range req.messages {
			if gjson.Get(raw, "type").String() != "additional_tools" {
				continue
			}
			var names []string
			for _, tool := range gjson.Get(raw, "tools").Array() {
				names = append(names, tool.Get("name").String())
			}
			batches = append(batches, names)
		}
		return batches
	}
	require.Empty(t, additional(run.requests[0]))
	require.Equal(t, [][]string{{"repo__echo"}}, additional(run.requests[1]))
	require.Equal(t, [][]string{{"repo__echo"}, {"repo__other"}}, additional(run.requests[3]))

	// Compaction summary keeps the same inline declarations to share the cache.
	require.Equal(t, [][]string{{"repo__echo"}, {"repo__other"}}, additional(run.requests[len(run.requests)-1]))

	// Both MCP tools executed under their canonical names.
	var results []string
	for _, part := range run.parts {
		if part.Type == codersdk.ChatMessagePartTypeToolResult && strings.HasPrefix(part.ToolName, "repo__") {
			results = append(results, part.ToolName+":"+gjson.GetBytes(part.Result, "output").String())
		}
	}
	require.Equal(t, []string{"repo__echo:echo: hello", "repo__other:other: world"}, results)
	require.Equal(t, float64(len(steps)+1), experimentMetric(t, run, "steps_total", "openai_native"))
}
