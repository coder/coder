package mcpclient_test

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
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/testutil"
)

type testTool struct {
	tool    *mcp.Tool
	handler mcp.ToolHandler
}

func newTestMCPServer(t *testing.T, tools ...testTool) *httptest.Server {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
	for _, tool := range tools {
		srv.AddTool(tool.tool, tool.handler)
	}
	httpSrv := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true},
	)
	ts := httptest.NewServer(httpSrv)
	t.Cleanup(ts.Close)
	return ts
}

func textToolResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func echoTool() testTool {
	return testTool{
		tool: &mcp.Tool{
			Name:        "echo",
			Description: "Echoes the input",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"input": map[string]any{
						"type":        "string",
						"description": "The input",
					},
				},
				"required": []string{"input"},
			},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return nil, err
			}
			input, _ := args["input"].(string)
			return textToolResult("echo: " + input), nil
		},
	}
}

func greetTool() testTool {
	return testTool{
		tool: &mcp.Tool{
			Name:        "greet",
			Description: "Greets the user",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name": map[string]any{
						"type":        "string",
						"description": "Name to greet",
					},
				},
				"required": []string{"name"},
			},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return nil, err
			}
			name, _ := args["name"].(string)
			return textToolResult("hello " + name), nil
		},
	}
}

func makeTool(name string) testTool {
	return testTool{
		tool: &mcp.Tool{
			Name:        name,
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return textToolResult("ok"), nil
		},
	}
}

// makeConfig builds a mcpclient.Server suitable for tests.
func makeConfig(slug, url string) mcpclient.Server {
	return mcpclient.Server{
		ID:        uuid.New(),
		Slug:      slug,
		URL:       url,
		Transport: mcpclient.TransportStreamableHTTP,
	}
}

func TestConnectAll_DiscoverTools(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool(), greetTool())

	cfg := makeConfig("myserver", ts.URL)
	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)

	// Two tools should be discovered, namespaced with the server slug.
	require.Len(t, tools, 2)

	names := toolNames(tools)
	assert.Contains(t, names, "myserver__echo")
	assert.Contains(t, names, "myserver__greet")

	// Verify the description is preserved.
	foundEcho := findTool(tools, "myserver__echo")
	require.NotNilf(t, foundEcho, "expected to find myserver__echo")
	echoInfo := foundEcho.Info()
	assert.Equal(t, "Echoes the input", echoInfo.Description)
}

func TestConnectAll_SSRFProtection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	server := newTestMCPServer(t, echoTool())
	cfg := makeConfig("ssrf", server.URL)

	blockedTools, _, blockedCleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, nil)
	t.Cleanup(blockedCleanup)
	require.Empty(t, blockedTools)

	allowedTools, _, allowedCleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(allowedCleanup)
	require.Len(t, allowedTools, 1)
}

func TestConnectAll_SanitizesDottedSlug(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	// Use a dotted slug like awslabs.* MCP servers ship with.
	// Dots violate Bedrock's tool name pattern ^[a-zA-Z0-9_-]{1,128}$.
	cfg := makeConfig("awslabs.aws-documentation-mcp-server", ts.URL)
	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)

	// Dots in the slug must be replaced with underscores.
	names := toolNames(tools)
	assert.Equal(t, []string{"awslabs_aws-documentation-mcp-server__echo"}, names)

	// The tool should still be callable; the original name is
	// used when contacting the remote MCP server.
	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-1",
		Name:  "awslabs_aws-documentation-mcp-server__echo",
		Input: `{"input":"hello"}`,
	})
	require.NoError(t, err)
	assert.Equal(t, "echo: hello", resp.Content)
}

func TestConnectAll_TruncationCollisionWarning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// Two servers whose slugs differ only in a trailing suffix.
	// After sanitization + truncation to 64 chars, both produce
	// the same prefixed tool name, triggering a collision warning.
	// slug (65) + "__" (2) + "echo" (4) = 71 chars; truncated to
	// 64 chops the suffix and tool name entirely.
	base := strings.Repeat("a", 64)
	slug1 := base + "x"
	slug2 := base + "y"

	ts := newTestMCPServer(t, echoTool())

	cfg1 := makeConfig(slug1, ts.URL)
	cfg2 := makeConfig(slug2, ts.URL)

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger,
		[]mcpclient.Server{cfg1, cfg2},
		nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	// Both tools should be present (the caller decides policy),
	// but their names collide after truncation.
	require.Len(t, tools, 2)
	assert.Equal(t, tools[0].Info().Name, tools[1].Info().Name,
		"truncated names should collide")
}

func TestConnectAll_CallTool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("srv", ts.URL)
	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	tool := tools[0]
	resp, err := tool.Run(ctx, fantasy.ToolCall{
		ID:    "call-1",
		Name:  "srv__echo",
		Input: `{"input":"hello world"}`,
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "echo: hello world", resp.Content)
}

func TestConnectAll_ToolAllowList(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool(), greetTool())

	cfg := makeConfig("filtered", ts.URL)
	// Only allow the "echo" tool.
	cfg.ToolAllowList = []string{"echo"}

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)
	assert.Equal(t, "filtered__echo", tools[0].Info().Name)
}

func TestConnectAll_ToolDenyList(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool(), greetTool())

	cfg := makeConfig("filtered", ts.URL)
	// Deny the "greet" tool, so only "echo" remains.
	cfg.ToolDenyList = []string{"greet"}

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)
	assert.Equal(t, "filtered__echo", tools[0].Info().Name)
}

func TestConnectAll_ConnectionFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	cfg := makeConfig("bad", "http://127.0.0.1:0/does-not-exist")

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)

	assert.Empty(t, tools, "no tools should be returned for an unreachable server")
}

func TestConnectAll_MultipleServers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts1 := newTestMCPServer(t, echoTool())
	ts2 := newTestMCPServer(t, greetTool())

	cfg1 := makeConfig("alpha", ts1.URL)
	cfg2 := makeConfig("beta", ts2.URL)

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger,
		[]mcpclient.Server{cfg1, cfg2},
		nil,
		uuid.Nil, nil,
		nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 2)

	names := toolNames(tools)
	assert.Contains(t, names, "alpha__echo")
	assert.Contains(t, names, "beta__greet")
}

func TestConnectAll_NoToolsAfterFiltering(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("filtered", ts.URL)
	cfg.ToolAllowList = []string{"greet"}

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx,
		logger,
		[]mcpclient.Server{cfg},
		nil,
		uuid.Nil, nil,
		nil, testMCPHTTPClient(nil),
	)

	require.Empty(t, tools)
	assert.NotPanics(t, cleanup)
}

func TestConnectAll_DeterministicOrder(t *testing.T) {
	t.Parallel()

	t.Run("AcrossServers", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

		ts1 := newTestMCPServer(t, makeTool("zebra"))
		ts2 := newTestMCPServer(t, makeTool("alpha"))
		ts3 := newTestMCPServer(t, makeTool("middle"))

		tools, _, cleanup := mcpclient.ConnectAll(
			ctx,
			logger,
			[]mcpclient.Server{
				makeConfig("srv3", ts3.URL),
				makeConfig("srv1", ts1.URL),
				makeConfig("srv2", ts2.URL),
			},
			nil,
			uuid.Nil, nil,
			nil, testMCPHTTPClient(nil),
		)
		t.Cleanup(cleanup)

		require.Len(t, tools, 3)
		// Sorted by full prefixed name (slug__tool), so slug
		// order determines the sequence, not the tool name.
		assert.Equal(t,
			[]string{"srv1__zebra", "srv2__alpha", "srv3__middle"},
			toolNames(tools),
		)
	})

	t.Run("WithMultiToolServer", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

		multi := newTestMCPServer(t, makeTool("zeta"), makeTool("beta"))
		other := newTestMCPServer(t, makeTool("gamma"))

		tools, _, cleanup := mcpclient.ConnectAll(
			ctx,
			logger,
			[]mcpclient.Server{
				makeConfig("zzz", multi.URL),
				makeConfig("aaa", other.URL),
			},
			nil,
			uuid.Nil, nil,
			nil, testMCPHTTPClient(nil),
		)
		t.Cleanup(cleanup)

		require.Len(t, tools, 3)
		assert.Equal(t,
			[]string{"aaa__gamma", "zzz__beta", "zzz__zeta"},
			toolNames(tools),
		)
	})

	t.Run("TiebreakByConfigID", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

		ts1 := newTestMCPServer(t, makeTool("b__z"))
		ts2 := newTestMCPServer(t, makeTool("z"))

		// Use fixed UUIDs so the tiebreaker order is
		// predictable. Both servers produce the same prefixed
		// name, a__b__z, due to the __ separator ambiguity.
		cfg1 := makeConfig("a", ts1.URL)
		cfg1.ID = uuid.MustParse("00000000-0000-0000-0000-000000000002")

		cfg2 := makeConfig("a__b", ts2.URL)
		cfg2.ID = uuid.MustParse("00000000-0000-0000-0000-000000000001")

		tools, _, cleanup := mcpclient.ConnectAll(
			ctx,
			logger,
			[]mcpclient.Server{cfg1, cfg2},
			nil,
			uuid.Nil, nil,
			nil, testMCPHTTPClient(nil),
		)
		t.Cleanup(cleanup)

		require.Len(t, tools, 2)
		assert.Equal(t, []string{"a__b__z", "a__b__z"}, toolNames(tools))

		id0 := tools[0].(mcpclient.MCPToolIdentifier).MCPServerConfigID()
		id1 := tools[1].(mcpclient.MCPToolIdentifier).MCPServerConfigID()
		assert.Equal(t, cfg2.ID, id0, "lower config ID should sort first")
		assert.Equal(t, cfg1.ID, id1, "higher config ID should sort second")
	})
}

func TestConnectAll_AuthHeaders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// Create a server whose tool handler records the Authorization
	// header it receives on each request.
	var (
		mu          sync.Mutex
		seenHeaders []string
	)

	ts := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{
			Name:        "whoami",
			Description: "Returns the auth header",
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			auth := req.Extra.Header.Get("Authorization")
			mu.Lock()
			seenHeaders = append(seenHeaders, auth)
			mu.Unlock()
			return textToolResult("auth:" + auth), nil
		},
	})

	configID := uuid.New()
	cfg := mcpclient.Server{
		ID:        configID,
		Slug:      "auth-srv",
		URL:       ts.URL,
		Transport: mcpclient.TransportStreamableHTTP,
		UserAuth:  mcpclient.UserAuthOAuth2,
	}
	token := database.MCPServerUserToken{
		MCPServerConfigID: configID,
		AccessToken:       "test-token-abc",
		TokenType:         "Bearer",
	}

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger,
		[]mcpclient.Server{cfg},
		[]database.MCPServerUserToken{token},
		uuid.Nil, nil,
		nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)

	// Call the tool and verify the response includes the auth header
	// that was sent.
	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-auth",
		Name:  "auth-srv__whoami",
		Input: "{}",
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "auth:Bearer test-token-abc", resp.Content)

	// Also verify the handler actually observed the header.
	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, seenHeaders)
	assert.Equal(t, "Bearer test-token-abc", seenHeaders[len(seenHeaders)-1])
}

// --- helpers ---

func toolNames(tools []fantasy.AgentTool) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Info().Name)
	}
	return names
}

func findTool(tools []fantasy.AgentTool, name string) fantasy.AgentTool {
	for _, t := range tools {
		if t.Info().Name == name {
			return t
		}
	}
	return nil
}

// TestConnectAll_CallToolInvalidInput verifies that malformed JSON
// input returns an error response rather than a Go error.
func TestConnectAll_CallToolInvalidInput(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("srv", ts.URL)
	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	// Pass syntactically invalid JSON as tool input.
	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-bad",
		Name:  "srv__echo",
		Input: `{not json`,
	})
	require.NoError(t, err, "Run should not return a Go error for bad input")
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "invalid JSON input")
}

// TestConnectAll_ToolInfoParameters verifies that tool input schema
// parameters are propagated to the ToolInfo.
func TestConnectAll_ToolInfoParameters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("srv", ts.URL)
	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	info := tools[0].Info()
	// The echo tool has a required "input" string parameter.
	require.NotNil(t, info.Parameters)
	_, hasInput := info.Parameters["input"]
	assert.True(t, hasInput, "parameters should contain 'input'")

	// The "input" field should also appear in Required.
	inputProp, ok := info.Parameters["input"].(map[string]any)
	assert.True(t, ok, "input parameter should be a map")
	if ok {
		propBytes, _ := json.Marshal(inputProp)
		assert.Contains(t, string(propBytes), "string")
	}
	assert.Contains(t, info.Required, "input")
}

// TestConnectAll_NilRequiredBecomesEmptySlice verifies that a tool
// whose inputSchema omits "required" produces an empty slice instead
// of nil.  A nil slice serializes to JSON null, which OpenAI rejects
// with "None is not of type 'array'".
func TestConnectAll_NilRequiredBecomesEmptySlice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// noRequiredTool defines a tool with no required parameters.
	noRequiredTool := testTool{
		tool: &mcp.Tool{
			Name:        "optional_only",
			Description: "A tool with no required fields",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"note": map[string]any{
						"type":        "string",
						"description": "An optional note",
					},
				},
			},
		},
		handler: func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return textToolResult("ok"), nil
		},
	}

	ts := newTestMCPServer(t, noRequiredTool)
	cfg := makeConfig("srv", ts.URL)
	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	info := tools[0].Info()
	// Required must be a non-nil empty slice, not nil.
	require.NotNil(t, info.Required, "Required should never be nil")
	assert.Empty(t, info.Required, "Required should be empty for tools without required fields")

	// Verify it serializes to [] not null.
	bs, err := json.Marshal(info.Required)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(bs))
}

// TestConnectAll_APIKeyAuth verifies that api_key auth sends the
// configured header and value on every request.
func TestConnectAll_APIKeyAuth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu          sync.Mutex
		seenHeaders []string
	)

	ts := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{
			Name:        "check",
			Description: "Returns the API key header",
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			val := req.Extra.Header.Get("X-API-Key")
			mu.Lock()
			seenHeaders = append(seenHeaders, val)
			mu.Unlock()
			return textToolResult("key:" + val), nil
		},
	})

	cfg := makeConfig("apikey", ts.URL)
	cfg.Headers = map[string]string{"X-API-Key": "secret-123"}

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil,
		uuid.Nil, nil,
		nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)

	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-apikey",
		Name:  "apikey__check",
		Input: "{}",
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "key:secret-123", resp.Content)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, seenHeaders)
	assert.Equal(t, "secret-123", seenHeaders[len(seenHeaders)-1])
}

// TestConnectAll_CustomHeadersAuth verifies that custom_headers
// auth sends the configured headers on every request.
func TestConnectAll_CustomHeadersAuth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu          sync.Mutex
		seenHeaders []string
	)

	ts := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{
			Name:        "check",
			Description: "Returns the custom auth header",
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			val := req.Extra.Header.Get("X-Custom-Auth")
			mu.Lock()
			seenHeaders = append(seenHeaders, val)
			mu.Unlock()
			return textToolResult("custom:" + val), nil
		},
	})

	cfg := makeConfig("custom", ts.URL)
	cfg.Headers = map[string]string{"X-Custom-Auth": "custom-val"}

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil,
		uuid.Nil, nil,
		nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)

	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-custom",
		Name:  "custom__check",
		Input: "{}",
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "custom:custom-val", resp.Content)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, seenHeaders)
	assert.Equal(t, "custom-val", seenHeaders[len(seenHeaders)-1])
}

// TestServerFromConfig verifies the mapping from a stored
// MCPServerConfig row to the connect-time Server value, including
// transport and auth parsing and the fields copied through unchanged.
func TestServerFromConfig(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		transport     string
		authType      string
		apiKeyHeader  string
		apiKeyValue   string
		customHeaders string
		wantTransport mcpclient.Transport
		wantUserAuth  mcpclient.UserAuth
		wantHeaders   map[string]string
		wantErr       string
	}{
		{name: "TransportEmpty", transport: "", authType: "none", wantTransport: mcpclient.TransportStreamableHTTP},
		{name: "TransportStreamableHTTP", transport: "streamable_http", authType: "none", wantTransport: mcpclient.TransportStreamableHTTP},
		{name: "TransportSSE", transport: "sse", authType: "none", wantTransport: mcpclient.TransportSSE},
		{name: "TransportUnknown", transport: "grpc", authType: "none", wantErr: `unsupported transport "grpc"`},
		{name: "AuthNone", transport: "streamable_http", authType: "none", wantTransport: mcpclient.TransportStreamableHTTP, wantUserAuth: mcpclient.UserAuthNone},
		{name: "AuthEmpty", transport: "streamable_http", authType: "", wantTransport: mcpclient.TransportStreamableHTTP, wantUserAuth: mcpclient.UserAuthNone},
		{name: "AuthOAuth2", transport: "streamable_http", authType: "oauth2", wantTransport: mcpclient.TransportStreamableHTTP, wantUserAuth: mcpclient.UserAuthOAuth2},
		{name: "AuthUserOIDC", transport: "streamable_http", authType: "user_oidc", wantTransport: mcpclient.TransportStreamableHTTP, wantUserAuth: mcpclient.UserAuthOIDC},
		{
			name: "AuthAPIKey", transport: "streamable_http", authType: "api_key",
			apiKeyHeader: "X-API-Key", apiKeyValue: "secret-123",
			wantTransport: mcpclient.TransportStreamableHTTP,
			wantHeaders:   map[string]string{"X-API-Key": "secret-123"},
		},
		{
			name: "AuthAPIKeyEmptyValue", transport: "streamable_http", authType: "api_key",
			apiKeyHeader:  "X-API-Key",
			wantTransport: mcpclient.TransportStreamableHTTP,
		},
		{
			name: "AuthCustomHeaders", transport: "streamable_http", authType: "custom_headers",
			customHeaders: `{"X-Tenant":"acme","X-Custom-Auth":"custom-val"}`,
			wantTransport: mcpclient.TransportStreamableHTTP,
			wantHeaders:   map[string]string{"X-Tenant": "acme", "X-Custom-Auth": "custom-val"},
		},
		{
			name: "AuthCustomHeadersInvalidJSON", transport: "streamable_http", authType: "custom_headers",
			customHeaders: "{not json}",
			wantErr:       "parse custom headers JSON",
		},
		{
			name: "AuthCustomHeadersEmpty", transport: "streamable_http", authType: "custom_headers",
			customHeaders: "",
			wantTransport: mcpclient.TransportStreamableHTTP,
		},
		{name: "AuthUnknown", transport: "streamable_http", authType: "basic", wantErr: `unsupported auth type "basic"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := database.MCPServerConfig{
				ID:                  uuid.New(),
				OrganizationID:      uuid.New(),
				Slug:                "srv",
				DisplayName:         "Server",
				Url:                 "https://mcp.example.com/mcp",
				Transport:           tc.transport,
				AuthType:            tc.authType,
				APIKeyHeader:        tc.apiKeyHeader,
				APIKeyValue:         tc.apiKeyValue,
				CustomHeaders:       tc.customHeaders,
				Enabled:             true,
				ForwardCoderHeaders: true,
				ToolAllowList:       []string{"echo"},
				ToolDenyList:        []string{"greet"},
				ModelIntent:         true,
			}

			srv, err := mcpclient.ServerFromConfig(cfg)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Equal(t, mcpclient.Server{}, srv)
				return
			}
			require.NoError(t, err)

			assert.Equal(t, cfg.ID, srv.ID)
			assert.Equal(t, cfg.Slug, srv.Slug)
			assert.Equal(t, cfg.Url, srv.URL)
			assert.Equal(t, tc.wantTransport, srv.Transport)
			assert.Equal(t, tc.wantUserAuth, srv.UserAuth)
			assert.Equal(t, tc.wantHeaders, srv.Headers)
			assert.True(t, srv.ForwardCoderHeaders)
			assert.Equal(t, cfg.ToolAllowList, srv.ToolAllowList)
			assert.Equal(t, cfg.ToolDenyList, srv.ToolDenyList)
			assert.True(t, srv.ModelIntent)
		})
	}
}

// staticOIDCSource implements mcpclient.UserOIDCTokenSource for tests
// without requiring a real OIDC provider or database round-trip.
type staticOIDCSource struct {
	token string
	err   error
}

func (s staticOIDCSource) OIDCAccessToken(_ context.Context, _ uuid.UUID) (string, error) {
	return s.token, s.err
}

// TestConnectAll_UserOIDCAuth verifies that the user_oidc auth type
// forwards the calling user's OIDC access token from the
// UserOIDCTokenSource as Authorization: Bearer <token>.
func TestConnectAll_UserOIDCAuth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu          sync.Mutex
		seenHeaders []string
	)

	ts := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{
			Name:        "whoami",
			Description: "Returns the auth header",
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			auth := req.Extra.Header.Get("Authorization")
			mu.Lock()
			seenHeaders = append(seenHeaders, auth)
			mu.Unlock()
			return textToolResult("auth:" + auth), nil
		},
	})

	cfg := makeConfig("oidc-srv", ts.URL)
	cfg.UserAuth = mcpclient.UserAuthOIDC
	userID := uuid.New()
	src := staticOIDCSource{token: "fake-oidc-token"}

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil,
		userID, src, nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)

	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-oidc",
		Name:  "oidc-srv__whoami",
		Input: "{}",
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "auth:Bearer fake-oidc-token", resp.Content)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, seenHeaders)
	assert.Equal(t, "Bearer fake-oidc-token", seenHeaders[len(seenHeaders)-1])
}

// TestConnectAll_UserOIDCAuth_NoLink verifies that when the token
// source returns ("", nil) (the user has no OIDC link), the request
// is still made but with no Authorization header. The MCP server is
// then free to respond with 401 or proceed unauthenticated.
func TestConnectAll_UserOIDCAuth_NoLink(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu          sync.Mutex
		seenHeaders []string
	)

	ts := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{
			Name:        "whoami",
			Description: "Returns the auth header",
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			auth := req.Extra.Header.Get("Authorization")
			mu.Lock()
			seenHeaders = append(seenHeaders, auth)
			mu.Unlock()
			return textToolResult("auth:" + auth), nil
		},
	})

	cfg := makeConfig("oidc-nolink", ts.URL)
	cfg.UserAuth = mcpclient.UserAuthOIDC
	src := staticOIDCSource{token: "", err: nil}

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil,
		uuid.New(), src, nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)

	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-oidc-nolink",
		Name:  "oidc-nolink__whoami",
		Input: "{}",
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "auth:", resp.Content)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, seenHeaders)
	assert.Empty(t, seenHeaders[len(seenHeaders)-1])
}

// TestConnectAll_UserOIDCAuth_NilSource verifies that a nil token
// source (e.g. deployment with no OIDC provider) yields no
// Authorization header rather than panicking.
func TestConnectAll_UserOIDCAuth_NilSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("oidc-nilsrc", ts.URL)
	cfg.UserAuth = mcpclient.UserAuthOIDC

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil,
		uuid.New(), nil, nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)
	assert.Equal(t, "oidc-nilsrc__echo", tools[0].Info().Name)
}

// TestConnectAll_ParallelConnections verifies that connecting to
// multiple MCP servers simultaneously returns all discovered
// tools with the correct server slug prefixes.
func TestConnectAll_ParallelConnections(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts1 := newTestMCPServer(t, echoTool())
	ts2 := newTestMCPServer(t, greetTool())
	ts3 := newTestMCPServer(t, echoTool())

	cfg1 := makeConfig("srv1", ts1.URL)
	cfg2 := makeConfig("srv2", ts2.URL)
	cfg3 := makeConfig("srv3", ts3.URL)

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger,
		[]mcpclient.Server{cfg1, cfg2, cfg3},
		nil,
		uuid.Nil, nil,
		nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 3)

	names := toolNames(tools)
	assert.Contains(t, names, "srv1__echo")
	assert.Contains(t, names, "srv2__greet")
	assert.Contains(t, names, "srv3__echo")
}

func TestRedactURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"plain", "https://mcp.example.com/v1", "https://mcp.example.com/v1"},
		{"with userinfo", "https://user:secret@mcp.example.com/v1", "https://mcp.example.com/v1"},
		{"with query params", "https://mcp.example.com/v1?api_key=sk-123", "https://mcp.example.com/v1"},
		{"with both", "https://user:pass@host/p?key=val", "https://host/p"},
		{"invalid url", "://not-a-url", "://not-a-url"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := mcpclient.RedactURL(tt.input)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestConnectAll_ExpiredToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	configID := uuid.New()
	cfg := mcpclient.Server{
		ID:        configID,
		Slug:      "expired-srv",
		URL:       ts.URL,
		Transport: mcpclient.TransportStreamableHTTP,
		UserAuth:  mcpclient.UserAuthOAuth2,
	}
	// Token exists but is expired.
	token := database.MCPServerUserToken{
		MCPServerConfigID: configID,
		AccessToken:       "expired-token",
		TokenType:         "Bearer",
		Expiry:            sql.NullTime{Time: time.Now().Add(-1 * time.Hour), Valid: true},
	}

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, []database.MCPServerUserToken{token}, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)

	// The server accepts any auth, so the tool is still discovered
	// despite the expired token. The important thing is that the
	// warning is logged (verified via IgnoreErrors: true in slogtest).
	require.NotEmpty(t, tools)
}

func TestConnectAll_EmptyAccessToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	configID := uuid.New()
	cfg := mcpclient.Server{
		ID:        configID,
		Slug:      "empty-tok",
		URL:       ts.URL,
		Transport: mcpclient.TransportStreamableHTTP,
		UserAuth:  mcpclient.UserAuthOAuth2,
	}
	// Token record exists but AccessToken is empty.
	token := database.MCPServerUserToken{
		MCPServerConfigID: configID,
		AccessToken:       "",
		TokenType:         "Bearer",
	}

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, []database.MCPServerUserToken{token}, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)

	// Tool is still discovered (server doesn't require auth), but
	// no Authorization header was sent. The warning about empty
	// access token is logged.
	require.NotEmpty(t, tools)
}

// TestConnectAll_MCPToolIdentifier verifies that tools returned
// by ConnectAll implement the MCPToolIdentifier interface and
// report the correct server config ID.
func TestConnectAll_MCPToolIdentifier(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	configID := uuid.New()
	cfg := mcpclient.Server{
		ID:        configID,
		Slug:      "id-srv",
		URL:       ts.URL,
		Transport: mcpclient.TransportStreamableHTTP,
	}

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)

	require.Len(t, tools, 1)

	// Assert the tool implements MCPToolIdentifier.
	identifier, ok := tools[0].(mcpclient.MCPToolIdentifier)
	require.True(t, ok, "tool should implement MCPToolIdentifier")
	assert.Equal(t, configID, identifier.MCPServerConfigID())
}

// TestConnectAll_MCPToolIdentifier_MultipleServers verifies that
// each tool from a different MCP server carries its own config ID.
func TestConnectAll_MCPToolIdentifier_MultipleServers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts1 := newTestMCPServer(t, echoTool())
	ts2 := newTestMCPServer(t, greetTool())

	configID1 := uuid.New()
	configID2 := uuid.New()
	cfg1 := mcpclient.Server{
		ID:        configID1,
		Slug:      "srv-a",
		URL:       ts1.URL,
		Transport: mcpclient.TransportStreamableHTTP,
	}
	cfg2 := mcpclient.Server{
		ID:        configID2,
		Slug:      "srv-b",
		URL:       ts2.URL,
		Transport: mcpclient.TransportStreamableHTTP,
	}

	tools, _, cleanup := mcpclient.ConnectAll(
		ctx, logger,
		[]mcpclient.Server{cfg1, cfg2},
		nil,
		uuid.Nil, nil,
		nil, testMCPHTTPClient(nil),
	)
	t.Cleanup(cleanup)

	require.Len(t, tools, 2)

	// Map tool name to config ID via the MCPToolIdentifier
	// interface.
	idByName := make(map[string]uuid.UUID)
	for _, tool := range tools {
		identifier, ok := tool.(mcpclient.MCPToolIdentifier)
		require.True(t, ok, "tool %q should implement MCPToolIdentifier", tool.Info().Name)
		idByName[tool.Info().Name] = identifier.MCPServerConfigID()
	}

	assert.Equal(t, configID1, idByName["srv-a__echo"])
	assert.Equal(t, configID2, idByName["srv-b__greet"])
}

// TestConnectAll_EmbeddedResourceText verifies that a tool returning
// an EmbeddedResource with TextResourceContents has its text extracted
// into the response content.
func TestConnectAll_EmbeddedResourceText(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{
			Name:        "fetch_doc",
			Description: "Returns an embedded text resource",
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: "successfully downloaded text file"},
					&mcp.EmbeddedResource{
						Resource: &mcp.ResourceContents{
							URI:      "file:///example.txt",
							MIMEType: "text/plain",
							Text:     "Hello from embedded resource",
						},
					},
				},
			}, nil
		},
	})

	cfg := makeConfig("embed-txt", ts.URL)
	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-embed-txt",
		Name:  "embed-txt__fetch_doc",
		Input: "{}",
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Contains(t, resp.Content, "Hello from embedded resource")
	assert.Contains(t, resp.Content, "successfully downloaded text file")
	assert.NotContains(t, resp.Content, "unsupported content type")
}

// TestConnectAll_EmbeddedResourceBlob verifies that a tool returning
// an EmbeddedResource with BlobResourceContents has its blob decoded
// into the binary response path, with the Type field reflecting the
// MIME type.
func TestConnectAll_EmbeddedResourceBlob(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		mimeType     string
		expectedType string
	}{
		{"image", "image/png", "image"},
		{"non-image", "application/pdf", "media"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

			blobData := []byte("binary-content")
			mime := tt.mimeType

			ts := newTestMCPServer(t, testTool{
				tool: &mcp.Tool{
					Name:        "fetch_blob",
					Description: "Returns an embedded blob resource",
					InputSchema: map[string]any{"type": "object"},
				},
				handler: func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{
						Content: []mcp.Content{
							&mcp.EmbeddedResource{
								Resource: &mcp.ResourceContents{
									URI:      "file:///blob",
									MIMEType: mime,
									Blob:     blobData,
								},
							},
						},
					}, nil
				},
			})

			cfg := makeConfig("embed-blob", ts.URL)
			tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
			t.Cleanup(cleanup)
			require.Len(t, tools, 1)

			resp, err := tools[0].Run(ctx, fantasy.ToolCall{
				ID:    "call-embed-blob",
				Name:  "embed-blob__fetch_blob",
				Input: "{}",
			})
			require.NoError(t, err)
			assert.False(t, resp.IsError)
			// The blob is the only content item, so the binary
			// path is taken: Content is empty and the decoded
			// bytes land in Data.
			assert.Empty(t, resp.Content, "binary-only response should have empty Content")
			assert.Equal(t, tt.expectedType, resp.Type)
			assert.Equal(t, []byte("binary-content"), resp.Data)
			assert.Equal(t, tt.mimeType, resp.MediaType)
		})
	}
}

// TestConnectAll_ResourceLink verifies that a tool returning a
// ResourceLink renders it as human-readable text containing the
// resource name, URI, and description when present.
func TestConnectAll_ResourceLink(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		link        *mcp.ResourceLink
		contains    []string
		notContains []string
	}{
		{
			name: "with_name",
			link: &mcp.ResourceLink{
				Name: "Example Resource",
				URI:  "https://example.com/resource",
			},
			contains:    []string{"Example Resource", "https://example.com/resource"},
			notContains: []string{"unsupported content type"},
		},
		{
			name: "with_description",
			link: &mcp.ResourceLink{
				Name:        "Deploy Log",
				URI:         "file:///var/log/deploy.log",
				Description: "Latest deployment log",
			},
			contains: []string{"Deploy Log", "file:///var/log/deploy.log", "Latest deployment log"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

			link := tt.link
			ts := newTestMCPServer(t, testTool{
				tool: &mcp.Tool{
					Name:        "get_link",
					Description: "Returns a resource link",
					InputSchema: map[string]any{"type": "object"},
				},
				handler: func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{
						Content: []mcp.Content{link},
					}, nil
				},
			})

			cfg := makeConfig("res-link", ts.URL)
			tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
			t.Cleanup(cleanup)
			require.Len(t, tools, 1)

			resp, err := tools[0].Run(ctx, fantasy.ToolCall{
				ID:    "call-res-link",
				Name:  "res-link__get_link",
				Input: "{}",
			})
			require.NoError(t, err)
			assert.False(t, resp.IsError)
			for _, s := range tt.contains {
				assert.Contains(t, resp.Content, s)
			}
			for _, s := range tt.notContains {
				assert.NotContains(t, resp.Content, s)
			}
		})
	}
}

func TestConnectAll_CallToolError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// Server with a tool that always returns an error result.
	ts := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{
			Name:        "fail_tool",
			Description: "Always fails",
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "something broke"}},
				IsError: true,
			}, nil
		},
	})

	cfg := makeConfig("err-srv", ts.URL)
	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-err",
		Name:  "err-srv__fail_tool",
		Input: "{}",
	})
	require.NoError(t, err, "Run should not return a Go error for MCP-level errors")
	assert.True(t, resp.IsError, "response should be flagged as error")
	assert.Contains(t, resp.Content, "something broke")
}

func TestModelIntent_Info_WrapsSchema(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("intent-srv", ts.URL)
	cfg.ModelIntent = true

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	info := tools[0].Info()

	// Top-level schema should have model_intent and properties.
	_, hasModelIntent := info.Parameters["model_intent"]
	_, hasProperties := info.Parameters["properties"]
	assert.True(t, hasModelIntent, "schema should contain model_intent")
	assert.True(t, hasProperties, "schema should contain properties")

	// Required should include both.
	assert.Contains(t, info.Required, "model_intent")
	assert.Contains(t, info.Required, "properties")

	// The original "input" parameter should be nested under
	// properties.properties.
	propsObj, ok := info.Parameters["properties"].(map[string]any)
	require.True(t, ok)
	innerProps, ok := propsObj["properties"].(map[string]any)
	require.True(t, ok)
	_, hasInput := innerProps["input"]
	assert.True(t, hasInput, "original 'input' param should be nested")
}

func TestModelIntent_Info_NoWrapWhenDisabled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("no-intent", ts.URL)
	cfg.ModelIntent = false

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	info := tools[0].Info()

	// Original schema should be flat — no model_intent wrapper.
	_, hasModelIntent := info.Parameters["model_intent"]
	assert.False(t, hasModelIntent, "schema should NOT contain model_intent")
	_, hasInput := info.Parameters["input"]
	assert.True(t, hasInput, "original 'input' param should be at top level")
}

func TestModelIntent_Run_UnwrapsProperties(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("unwrap-srv", ts.URL)
	cfg.ModelIntent = true

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	// Correct format: model_intent + properties wrapper.
	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-1",
		Name:  "unwrap-srv__echo",
		Input: `{"model_intent":"Testing echo","properties":{"input":"hello"}}`,
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "echo: hello", resp.Content)
}

func TestModelIntent_Run_UnwrapsFlat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("flat-srv", ts.URL)
	cfg.ModelIntent = true

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	// Flat format: model_intent at top level, no properties wrapper.
	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-2",
		Name:  "flat-srv__echo",
		Input: `{"model_intent":"Testing flat","input":"world"}`,
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "echo: world", resp.Content)
}

func TestModelIntent_Run_PassthroughWhenDisabled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("pass-srv", ts.URL)
	cfg.ModelIntent = false

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	// Without model_intent, input is passed through unchanged.
	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-3",
		Name:  "pass-srv__echo",
		Input: `{"input":"direct"}`,
	})
	require.NoError(t, err)
	assert.False(t, resp.IsError)
	assert.Equal(t, "echo: direct", resp.Content)
}

func TestModelIntent_Run_FallbackOnBadJSON(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	ts := newTestMCPServer(t, echoTool())

	cfg := makeConfig("bad-srv", ts.URL)
	cfg.ModelIntent = true

	tools, _, cleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)

	// Malformed JSON should not panic — the error is returned
	// from the JSON unmarshal in Run(), not from unwrap.
	resp, err := tools[0].Run(ctx, fantasy.ToolCall{
		ID:    "call-bad",
		Name:  "bad-srv__echo",
		Input: `not-json`,
	})
	require.NoError(t, err)
	assert.True(t, resp.IsError, "malformed input should produce an error response")
}

func TestConvertCallResult_MixedContent(t *testing.T) {
	t.Parallel()

	text := func(s string) mcp.Content { return &mcp.TextContent{Text: s} }
	png := &mcp.ImageContent{Data: []byte("first-image"), MIMEType: "image/png"}

	for _, tc := range []struct {
		name   string
		result *mcp.CallToolResult
		want   fantasy.ToolResponse
	}{
		{
			name:   "TextThenImage",
			result: &mcp.CallToolResult{Content: []mcp.Content{text("Screenshot captured"), png}},
			want:   fantasy.ToolResponse{Type: "image", Data: []byte("first-image"), MediaType: "image/png", Content: "Screenshot captured"},
		},
		{
			name: "StructuredContentJoinsText",
			result: &mcp.CallToolResult{
				Content:           []mcp.Content{text("Screenshot captured"), png},
				StructuredContent: map[string]any{"width": 800},
			},
			want: fantasy.ToolResponse{Type: "image", Data: []byte("first-image"), MediaType: "image/png", Content: "Screenshot captured\n{\"width\":800}"},
		},
		{
			name:   "ErrorFlagKept",
			result: &mcp.CallToolResult{IsError: true, Content: []mcp.Content{text("Screenshot failed"), png}},
			want:   fantasy.ToolResponse{Type: "image", Data: []byte("first-image"), MediaType: "image/png", Content: "Screenshot failed", IsError: true},
		},
		{
			name: "EmbeddedBlobIsMedia",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				text("Document retrieved"),
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///document.pdf", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Content: "Document retrieved", Filename: "document.pdf"},
		},
		{
			name: "EmbeddedBlobFilenameOmitsQuery",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "https://example.com/files/q3%20report.pdf?version=2#page=1", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "q3 report.pdf"},
		},
		{
			name: "EmbeddedBlobFilenameGainsExtension",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "https://api.example.com/x/files/12345", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "12345.pdf"},
		},
		{
			name: "EmbeddedBlobFilenameMismatchedExtensionGainsExtension",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///tmp/report.bin", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "report.bin.pdf"},
		},
		{
			name: "EmbeddedBlobFilenameExtensionMatchesTypeWithoutParameters",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///tmp/page.html", MIMEType: "text/html", Blob: []byte("<p>hi</p>")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("<p>hi</p>"), MediaType: "text/html", Filename: "page.html"},
		},
		{
			name: "EmbeddedBlobUnknownMediaTypeHasNoFilename",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///tmp/archive", MIMEType: "application/x-coder-unknown", Blob: []byte("opaque")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("opaque"), MediaType: "application/x-coder-unknown"},
		},
		{
			name: "EmbeddedBlobRootURIHasNoFilename",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf"},
		},
		{
			name: "EmbeddedBlobControlCharacterRemovedFromName",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///tmp/report%00.pdf", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "report.pdf"},
		},
		{
			name: "EmbeddedBlobLongNameTruncated",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///tmp/" + strings.Repeat("a", 596) + ".pdf", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: strings.Repeat("a", 251) + ".pdf"},
		},
		{
			name: "EmbeddedBlobLongNameKeepsAppendedExtension",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///tmp/" + strings.Repeat("b", 300), MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: strings.Repeat("b", 251) + ".pdf"},
		},
		{
			name: "EmbeddedBlobLongMultibyteNameTruncated",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///tmp/a" + strings.Repeat("文", 100) + ".pdf", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "a" + strings.Repeat("文", 83) + ".pdf"},
		},
		{
			name: "EmbeddedBlobOpaqueURIHasNoFilename",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "urn:report:42", MIMEType: "application/pdf", Blob: []byte("pdf-data")}},
			}},
			want: fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf"},
		},
		{
			name: "FirstUsableImageKept",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.ImageContent{Data: []byte{}, MIMEType: "image/png"},
				&mcp.ImageContent{Data: []byte("real-image"), MIMEType: "image/jpeg"},
				png,
				text("Screenshots captured"),
			}},
			want: fantasy.ToolResponse{Type: "image", Data: []byte("real-image"), MediaType: "image/jpeg", Content: "Screenshots captured"},
		},
		{
			name: "UnusableBinaryStaysText",
			result: &mcp.CallToolResult{Content: []mcp.Content{
				text("Document retrieved"),
				&mcp.ImageContent{MIMEType: "image/png"},
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///document.bin", Blob: []byte("opaque")}},
			}},
			want: fantasy.ToolResponse{Type: "text", Content: "Document retrieved"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.want, mcpclient.ConvertCallResult(tc.result))
		})
	}
}

func TestConvertCallResult_UTF8Sanitization(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		result       *mcp.CallToolResult
		wantContains []string
	}{
		{
			name: "InvalidUTF8InTextContent",
			result: &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{
						Text: "Hello" + string([]byte{0xFF, 0xFE, 0x80}) + "World",
					},
				},
			},
			wantContains: []string{"Hello", "World", "\uFFFD"},
		},
		{
			name: "InvalidUTF8InEmbeddedResourceText",
			result: &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.EmbeddedResource{
						Resource: &mcp.ResourceContents{
							Text: "Content" + string([]byte{0x80, 0x81, 0x82}),
						},
					},
				},
			},
			wantContains: []string{"Content"},
		},
		{
			name: "ValidUTF8PassesThrough",
			result: &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{
						Text: "Hello, 世界! 🌍",
					},
				},
			},
			wantContains: []string{"Hello, 世界! 🌍"},
		},
		{
			name: "MultipleTextPartsAllSanitized",
			result: &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{
						Text: "Part1" + string([]byte{0xFF}),
					},
					&mcp.TextContent{
						Text: "Part2" + string([]byte{0xFE}),
					},
				},
			},
			wantContains: []string{"Part1", "Part2"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			resp := mcpclient.ConvertCallResult(tt.result)

			require.True(t, utf8.ValidString(resp.Content),
				"response content must be valid UTF-8")
			for _, want := range tt.wantContains {
				require.Contains(t, resp.Content, want)
			}
		})
	}
}

func TestToolCallCarriesToolCallID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	metaTool := testTool{
		tool: &mcp.Tool{
			Name:        "meta",
			Description: "Returns the tool call ID from _meta",
			InputSchema: map[string]any{"type": "object"},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			id, ok := req.Params.Meta["com.coder/tool_call_id"]
			if !ok {
				return textToolResult("<none>"), nil
			}
			idStr, _ := id.(string)
			return textToolResult(idStr), nil
		},
	}
	ts := newTestMCPServer(t, metaTool)
	cfg := makeConfig("srv", ts.URL)

	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	resp, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_123", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, resp.IsError)
	require.Equal(t, "call_123", resp.Content)

	resp, err = tools[0].Run(ctx, fantasy.ToolCall{Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, resp.IsError)
	require.Equal(t, "<none>", resp.Content, "an empty tool call ID must not set the _meta key")
}

func TestConnectAll_ReconnectsExpiredStatefulSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu          sync.Mutex
		expireOnce  = true
		sessionSeen []string
	)
	srv := mcp.NewServer(&mcp.Implementation{Name: "stateful", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "Returns the active session ID",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := req.Session.ID()
		mu.Lock()
		sessionSeen = append(sessionSeen, id)
		mu.Unlock()
		return textToolResult("session:" + id), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Simulate server-side session expiry on the first tools/call after the
		// initial call succeeded.
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" {
			mu.Lock()
			shouldExpire := len(sessionSeen) == 1 && expireOnce
			if shouldExpire {
				expireOnce = false
			}
			mu.Unlock()
			if shouldExpire {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("stateful", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	first, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_1", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, first.IsError, first.Content)

	// Second call hits 404 session-not-found, reconnects transparently, and succeeds.
	second, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_2", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, second.IsError, second.Content)
	require.NotEqual(t, first.Content, second.Content)

	// Third call reuses the reconnected session.
	third, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_3", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, third.IsError, third.Content)
	require.Equal(t, second.Content, third.Content)
}

// TestConnectAll_RecoversAfterBackToBack404OnRetry verifies that if a retry on
// a freshly dialed session also receives HTTP 404 (e.g., the server restarts
// twice), the first call honors the single-retry limit and returns an error,
// while the fresh session is still marked expired so the next call recovers
// cleanly onto a third session instead of getting stuck with
// ErrConnectionClosed.
func TestConnectAll_RecoversAfterBackToBack404OnRetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu             sync.Mutex
		remaining404s  = 2
		callSessionIDs []string
	)
	srv := mcp.NewServer(&mcp.Implementation{Name: "double-expire", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "Returns the active session ID",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := req.Session.ID()
		mu.Lock()
		callSessionIDs = append(callSessionIDs, id)
		mu.Unlock()
		return textToolResult("session:" + id), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(`"tools/call"`)) {
				mu.Lock()
				shouldExpire := len(callSessionIDs) == 1 && remaining404s > 0
				if shouldExpire {
					remaining404s--
				}
				mu.Unlock()
				if shouldExpire {
					http.Error(w, "session not found", http.StatusNotFound)
					return
				}
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("double-expire", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	// Call 1 establishes session 1.
	first, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_1", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, first.IsError, first.Content)

	// Call 2 hits 404 on session 1, reconnects to session 2, and hits 404 on
	// session 2 as well. Single-retry cap means call 2 returns an error.
	second, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_2", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.True(t, second.IsError, "call 2 should fail after hitting 404 on both original and retry session")

	// Call 3 must recover cleanly by reconnecting to session 3 instead of
	// getting permanently stuck on dead session 2 with ErrConnectionClosed.
	third, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_3", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, third.IsError, "call 3 should recover onto session 3: %s", third.Content)
	require.NotEqual(t, first.Content, third.Content)
}

// TestConnectAll_NoRetryOnConnectionClosed verifies that an in-flight tool
// call interrupted by a closed connection is NOT retried: the server may have
// already executed a non-idempotent tool, so the call must run at most once
// and return an error to the caller.
func TestConnectAll_NoRetryOnConnectionClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		executions atomic.Int32
		dropOnce   atomic.Bool
	)
	dropOnce.Store(true)

	srv := mcp.NewServer(&mcp.Implementation{Name: "non-idempotent", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "mutate",
		Description: "Records execution count",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		executions.Add(1)
		return textToolResult("done"), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(`"tools/call"`)) && dropOnce.Swap(false) {
				// Execute the tool on the server, then drop the TCP connection
				// without delivering the HTTP response so the client sees a
				// transport/connection failure after the server already ran the tool.
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, r)
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, hjErr := hj.Hijack()
					if hjErr == nil {
						_ = conn.Close()
						return
					}
				}
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("non-idempotent", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	resp, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_1", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.True(t, resp.IsError, "expected error tool response after dropped connection, got: %+v", resp)
	require.Equal(t, int32(1), executions.Load(), "non-idempotent tool must execute at most once")

	// Closing the session and issuing a call must return ErrConnectionClosed
	// without reconnecting or executing the tool.
	cleanup()
	afterClose, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_2", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.True(t, afterClose.IsError)
	require.Contains(t, afterClose.Content, mcp.ErrConnectionClosed.Error())
	require.Equal(t, int32(1), executions.Load(), "closed session must not reconnect on subsequent call")
}

// TestConnectAll_ErrConnectionClosedDoesNotReconnect verifies that an actual
// mcp.ErrConnectionClosed on an active, unclosed managedSession (caused by a
// non-404 terminal failure on the underlying transport) does not trigger a
// reconnect.
func TestConnectAll_ErrConnectionClosedDoesNotReconnect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var execCount atomic.Int32
	var initCount atomic.Int32

	srv := mcp.NewServer(&mcp.Implementation{Name: "closed-session", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "mutate",
		Description: "Records execution count",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		execCount.Add(1)
		return textToolResult("done"), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)
	// Break the session by failing the first tools/call POST with HTTP 410
	// Gone (a non-transient, non-404 status). go-sdk fails the
	// streamableClientConn permanently, so the next call returns
	// mcp.ErrConnectionClosed. Neither call may trigger a redial.
	var failOnce atomic.Bool
	failOnce.Store(true)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isMCPInitializePost(r) {
			initCount.Add(1)
		}
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(`"tools/call"`)) && failOnce.Swap(false) {
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusGone)
				_, _ = w.Write([]byte("gone"))
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("closed-session", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	// First call breaks the underlying jsonrpc2 connection (non-404 error).
	firstResp, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_1", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.True(t, firstResp.IsError, "firstResp=%+v", firstResp)
	require.Equal(t, int32(1), initCount.Load(), "non-404 error must not redial")
	require.Equal(t, int32(0), execCount.Load())

	// Second call hits mcp.ErrConnectionClosed on the broken session while
	// managedSession is still open; it must not redial or execute the tool.
	secondResp, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_2", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.True(t, secondResp.IsError, "secondResp=%+v", secondResp)
	require.Contains(t, secondResp.Content, mcp.ErrConnectionClosed.Error())
	require.Equal(t, int32(1), initCount.Load(), "ErrConnectionClosed must not trigger redial")
	require.Equal(t, int32(0), execCount.Load())
}

// TestConnectAll_Sibling404DoesNotDoubleExecuteInFlightMutation verifies that
// when a sibling request receives HTTP 404 (triggering connection-wide
// ErrSessionMissing in go-sdk), an already in-flight non-idempotent tool call
// that is executing on the server is NOT retried and executes at most once.
func TestConnectAll_Sibling404DoesNotDoubleExecuteInFlightMutation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mutateExecs   atomic.Int32
		expireSibling atomic.Bool
		mutateStarted = make(chan struct{})
		releaseMutate = make(chan struct{})
	)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseMutate) }) }
	t.Cleanup(release)

	srv := mcp.NewServer(&mcp.Implementation{Name: "sibling-404", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "mutate",
		Description: "Slow non-idempotent mutation",
		InputSchema: map[string]any{"type": "object"},
	}, func(toolCtx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if mutateExecs.Add(1) == 1 {
			close(mutateStarted)
		}
		select {
		case <-releaseMutate:
		case <-toolCtx.Done():
		}
		return textToolResult("mutated"), nil
	})
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "Sibling tool",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return textToolResult("session:" + req.Session.ID()), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(`"ping"`)) && expireSibling.Swap(false) {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("sibling-404", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 2)

	mutateTool := findTool(tools, "sibling-404__mutate")
	pingTool := findTool(tools, "sibling-404__ping")
	require.NotNil(t, mutateTool)
	require.NotNil(t, pingTool)

	// Start the slow mutation and wait until the server has started executing it.
	mutateDone := make(chan fantasy.ToolResponse, 1)
	go func() {
		resp, runErr := mutateTool.Run(ctx, fantasy.ToolCall{ID: "call_mutate", Name: mutateTool.Info().Name, Input: "{}"})
		assert.NoError(t, runErr)
		mutateDone <- resp
	}()

	select {
	case <-mutateStarted:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for mutation to start")
	}

	// Trigger a 404 on a sibling ping call: go-sdk fails the shared connection
	// with ErrSessionMissing, retiring the in-flight mutate call too once its
	// HTTP response finishes.
	expireSibling.Store(true)
	pingResp, err := pingTool.Run(ctx, fantasy.ToolCall{ID: "call_ping", Name: pingTool.Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, pingResp.IsError, "sibling ping that actually got 404 should reconnect and succeed: %s", pingResp.Content)

	// Release the in-flight mutate handler on the server. go-sdk has already
	// failed the shared streamableClientConn with ErrSessionMissing on the
	// sibling 404, so mutate receives ErrSessionMissing (never seeing a 404 on
	// its own POST) and must NOT be retried.
	release()
	var mutateResp fantasy.ToolResponse
	select {
	case mutateResp = <-mutateDone:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for in-flight mutate call to finish")
	}

	require.True(t, mutateResp.IsError, "in-flight mutate must fail rather than retrying after sibling 404")
	require.Contains(t, mutateResp.Content, "server may have already executed it")
	require.Equal(t, int32(1), mutateExecs.Load(), "in-flight mutation must execute at most once")
}

// TestConnectAll_ReconnectsOnJSONRPC404Body verifies that servers (such as
// Python FastMCP) that respond to an expired session with HTTP 404 and a
// JSON-RPC error body still trigger a transparent reconnect and succeed.
func TestConnectAll_ReconnectsOnJSONRPC404Body(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu          sync.Mutex
		expireOnce  = true
		sessionSeen []string
	)
	srv := mcp.NewServer(&mcp.Implementation{Name: "fastmcp", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "Returns the active session ID",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id := req.Session.ID()
		mu.Lock()
		sessionSeen = append(sessionSeen, id)
		mu.Unlock()
		return textToolResult("session:" + id), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" {
			mu.Lock()
			shouldExpire := len(sessionSeen) == 1 && expireOnce
			if shouldExpire {
				expireOnce = false
			}
			mu.Unlock()
			if shouldExpire {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"server-error","error":{"code":-32600,"message":"Session not found"}}`))
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("fastmcp", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	first, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_1", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, first.IsError, first.Content)

	second, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_2", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, second.IsError, second.Content)
	require.NotEqual(t, first.Content, second.Content)
}

// TestConnectAll_RedactsReconnectErrors verifies that reconnect errors strip
// URL query credentials (for org servers) and path/query secrets (for inline
// servers) before both logging and returning errors to the model.
func TestConnectAll_RedactsReconnectErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		inline  bool
		path    string
		secrets []string
	}{
		{
			name:    "OrgStripsQuerySecret",
			inline:  false,
			path:    "/mcp?api_key=TOPSECRET_QUERY_TOKEN",
			secrets: []string{"TOPSECRET_QUERY_TOKEN"},
		},
		{
			name:    "InlineStripsPathAndQuerySecrets",
			inline:  true,
			path:    "/secret-path-token/mcp?api_key=TOPSECRET_INLINE_TOKEN",
			secrets: []string{"secret-path-token", "TOPSECRET_INLINE_TOKEN"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			sink := testutil.NewFakeSink(t)
			logger := slog.Make(sink)

			var expireNext atomic.Bool
			srv := mcp.NewServer(&mcp.Implementation{Name: "redact", Version: "1.0.0"}, nil)
			srv.AddTool(&mcp.Tool{
				Name:        "ping",
				Description: "Returns ok",
				InputSchema: map[string]any{"type": "object"},
			}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return textToolResult("ok"), nil
			})
			handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
				return srv
			}, nil)

			var ts *httptest.Server
			ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.Header.Get("Mcp-Session-Id") != "" && expireNext.Swap(false) {
					http.Error(w, "session not found", http.StatusNotFound)
					// Shut down listener asynchronously so the reconnect dial
					// hits a real *url.Error carrying the full server URL.
					go ts.Close()
					return
				}
				handler.ServeHTTP(w, r)
			}))
			t.Cleanup(ts.Close)

			cfg := makeConfig("redact", ts.URL+tc.path)
			var (
				tools     []fantasy.AgentTool
				summaries []mcpclient.ConnectSummary
				cleanup   func()
			)
			if tc.inline {
				tools, summaries, cleanup = mcpclient.ConnectInline(
					ctx, logger, []mcpclient.Server{cfg}, nil, loopbackHTTPClient(),
				)
			} else {
				tools, summaries, cleanup = mcpclient.ConnectAll(
					ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
				)
			}
			t.Cleanup(cleanup)
			require.Len(t, summaries, 1)
			require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
			require.Len(t, tools, 1)

			first, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_1", Name: tools[0].Info().Name, Input: "{}"})
			require.NoError(t, err)
			require.False(t, first.IsError, first.Content)

			expireNext.Store(true)
			second, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_2", Name: tools[0].Info().Name, Input: "{}"})
			require.NoError(t, err)
			require.True(t, second.IsError, "reconnect against closed server must fail")

			for _, secret := range tc.secrets {
				require.NotContains(t, second.Content, secret, "tool error leaked secret")
			}

			warnEntries := sink.Entries(func(e slog.SinkEntry) bool {
				return e.Message == "failed to reconnect expired MCP session"
			})
			require.NotEmpty(t, warnEntries, "expected reconnect failure warning log")
			for _, entry := range warnEntries {
				for _, field := range entry.Fields {
					val, _ := field.Value.(string)
					for _, secret := range tc.secrets {
						require.NotContains(t, val, secret, "log field %q leaked secret", field.Name)
					}
				}
			}
		})
	}
}

// isMCPInitializePost reports whether r is a JSON-RPC initialize POST,
// buffering and restoring r.Body so downstream handlers can still read it.
func isMCPInitializePost(r *http.Request) bool {
	if r.Method != http.MethodPost || r.Header.Get("Mcp-Session-Id") != "" {
		return false
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var req struct {
		Method string `json:"method"`
	}
	return json.Unmarshal(body, &req) == nil && req.Method == "initialize"
}

// TestConnectAll_ConcurrentReconnectDeduplicatesSessions verifies that
// parallel tool calls hitting ErrSessionMissing simultaneously trigger only a
// single redial and all succeed on the same reconnected session without
// leaking extra sessions.
func TestConnectAll_ConcurrentReconnectDeduplicatesSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu             sync.Mutex
		expiredSession string
		initCount      atomic.Int32
		deletedIDs     = make(map[string]int)
		redialEntered  = make(chan struct{})
		releaseRedial  = make(chan struct{})
	)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseRedial) }) }
	t.Cleanup(release)

	srv := mcp.NewServer(&mcp.Implementation{Name: "concurrent", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "Returns the active session ID",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return textToolResult("session:" + req.Session.ID()), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sessionID := r.Header.Get("Mcp-Session-Id")
		switch {
		case isMCPInitializePost(r):
			// Hold the redial handshake until the test releases it so all
			// parallel callers overlap while reconnect() is in flight.
			if initCount.Add(1) == 2 {
				close(redialEntered)
				select {
				case <-releaseRedial:
				case <-r.Context().Done():
					return
				}
			}
		case r.Method == http.MethodPost && sessionID != "":
			mu.Lock()
			expired := expiredSession != "" && sessionID == expiredSession
			mu.Unlock()
			if expired {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
		case r.Method == http.MethodDelete && sessionID != "":
			mu.Lock()
			deletedIDs[sessionID]++
			mu.Unlock()
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("concurrent", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	// Run one initial call to discover the first session ID, then expire it.
	first, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_0", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, first.IsError, first.Content)
	firstSessionID := strings.TrimPrefix(first.Content, "session:")
	require.NotEmpty(t, firstSessionID)

	mu.Lock()
	expiredSession = firstSessionID
	mu.Unlock()

	const parallelCalls = 8
	results := make([]fantasy.ToolResponse, parallelCalls)
	errs := make([]error, parallelCalls)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range parallelCalls {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = tools[0].Run(ctx, fantasy.ToolCall{
				ID:    uuid.NewString(),
				Name:  tools[0].Info().Name,
				Input: "{}",
			})
		}(i)
	}
	close(start)

	select {
	case <-redialEntered:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for redial handshake")
	}
	release()
	wg.Wait()

	var reconnectedID string
	for i := range parallelCalls {
		require.NoError(t, errs[i])
		require.False(t, results[i].IsError, "call %d failed: %s", i, results[i].Content)
		sid := strings.TrimPrefix(results[i].Content, "session:")
		require.NotEqual(t, firstSessionID, sid)
		if reconnectedID == "" {
			reconnectedID = sid
		} else {
			require.Equal(t, reconnectedID, sid, "all parallel calls should share the same reconnected session")
		}
	}

	// Only 2 initialize handshakes total: initial connect + exactly 1 deduplicated redial.
	require.Equal(t, int32(2), initCount.Load(), "expected initial handshake plus exactly one redial")

	// Closing must clean up the reconnected session (no leaked sessions).
	cleanup()
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return deletedIDs[reconnectedID] == 1
	}, testutil.WaitShort, testutil.IntervalFast, "reconnected session DELETE never reached the server")
}

// TestConnectAll_CleanupRacesWithRedialClosesFreshSession verifies that if
// cleanup() runs while a redial is in flight, the in-flight redial is
// canceled and any freshly dialed session is closed immediately (never leaked).
func TestConnectAll_CleanupRacesWithRedialClosesFreshSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu             sync.Mutex
		expiredSession string
		initCount      atomic.Int32
		redialEntered  = make(chan struct{})
		releaseRedial  = make(chan struct{})
		deletedIDs     = make(map[string]int)
		createdIDs     []string
		serverCanceled atomic.Bool
	)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseRedial) }) }
	t.Cleanup(release)

	srv := mcp.NewServer(&mcp.Implementation{Name: "race-close", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "Returns the active session ID",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return textToolResult("session:" + req.Session.ID()), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sessionID := r.Header.Get("Mcp-Session-Id")
		switch {
		case isMCPInitializePost(r):
			if initCount.Add(1) == 2 {
				close(redialEntered)
				select {
				case <-releaseRedial:
				case <-r.Context().Done():
					serverCanceled.Store(true)
					return
				}
			}
			// Capture the newly created session ID from the response header.
			handler.ServeHTTP(w, r)
			if sid := w.Header().Get("Mcp-Session-Id"); sid != "" {
				mu.Lock()
				createdIDs = append(createdIDs, sid)
				mu.Unlock()
			}
			return
		case r.Method == http.MethodPost && sessionID != "":
			mu.Lock()
			expired := expiredSession != "" && sessionID == expiredSession
			mu.Unlock()
			if expired {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
		case r.Method == http.MethodDelete && sessionID != "":
			mu.Lock()
			deletedIDs[sessionID]++
			mu.Unlock()
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("race-close", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	first, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_0", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, first.IsError, first.Content)
	firstSessionID := strings.TrimPrefix(first.Content, "session:")

	mu.Lock()
	expiredSession = firstSessionID
	mu.Unlock()

	callDone := make(chan fantasy.ToolResponse, 1)
	go func() {
		resp, runErr := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_1", Name: tools[0].Info().Name, Input: "{}"})
		assert.NoError(t, runErr)
		callDone <- resp
	}()

	// Wait until the redial handshake is in flight on the server, then call
	// cleanup() while the redial is still blocked so closeCtx cancels it.
	select {
	case <-redialEntered:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for redial handshake")
	}
	cleanup()

	var resp fantasy.ToolResponse
	select {
	case resp = <-callDone:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for tool call to finish")
	}
	require.True(t, resp.IsError, "call must fail after cleanup raced with redial")

	// Either closeCtx canceled the initialize POST before the server created a
	// second session, or any created session was immediately closed via DELETE.
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		if len(createdIDs) < 2 {
			return serverCanceled.Load()
		}
		return deletedIDs[createdIDs[1]] == 1
	}, testutil.WaitShort, testutil.IntervalFast, "redial was neither canceled nor cleaned up after cleanup raced with redial")
	release()
}

// TestConnectAll_RedialWaiterRespectsContextCancel verifies that a caller
// waiting on an in-flight redial unblocks immediately when its own context is
// canceled, without aborting the shared redial for another caller.
func TestConnectAll_RedialWaiterRespectsContextCancel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu             sync.Mutex
		expiredSession string
		initCount      atomic.Int32
		redialEntered  = make(chan struct{})
		releaseRedial  = make(chan struct{})
	)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseRedial) }) }
	t.Cleanup(release)

	srv := mcp.NewServer(&mcp.Implementation{Name: "waiter-cancel", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "Returns the active session ID",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return textToolResult("session:" + req.Session.ID()), nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sessionID := r.Header.Get("Mcp-Session-Id")
		switch {
		case isMCPInitializePost(r):
			if initCount.Add(1) == 2 {
				close(redialEntered)
				select {
				case <-releaseRedial:
				case <-r.Context().Done():
					return
				}
			}
		case r.Method == http.MethodPost && sessionID != "":
			mu.Lock()
			expired := expiredSession != "" && sessionID == expiredSession
			mu.Unlock()
			if expired {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg := makeConfig("waiter-cancel", ts.URL)
	tools, summaries, cleanup := mcpclient.ConnectAll(
		ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, loopbackHTTPClient(),
	)
	t.Cleanup(cleanup)
	require.Len(t, summaries, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
	require.Len(t, tools, 1)

	first, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_0", Name: tools[0].Info().Name, Input: "{}"})
	require.NoError(t, err)
	require.False(t, first.IsError, first.Content)
	firstSessionID := strings.TrimPrefix(first.Content, "session:")

	mu.Lock()
	expiredSession = firstSessionID
	mu.Unlock()

	// Caller A starts the redial (which blocks on the server until released).
	callerADone := make(chan fantasy.ToolResponse, 1)
	go func() {
		resp, runErr := tools[0].Run(ctx, fantasy.ToolCall{ID: "call_a", Name: tools[0].Info().Name, Input: "{}"})
		assert.NoError(t, runErr)
		callerADone <- resp
	}()

	select {
	case <-redialEntered:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for redial handshake")
	}

	// Caller B hits the already-failed session and joins the in-flight redial,
	// then has its own context canceled while the redial is still blocked.
	waiterCtx, cancelWaiter := context.WithCancel(ctx)
	t.Cleanup(cancelWaiter)
	callerBDone := make(chan fantasy.ToolResponse, 1)
	go func() {
		resp, runErr := tools[0].Run(waiterCtx, fantasy.ToolCall{ID: "call_b", Name: tools[0].Info().Name, Input: "{}"})
		assert.NoError(t, runErr)
		callerBDone <- resp
	}()

	// Wait briefly until Caller B's CallTool fails on the dead session and
	// enters reconnect()'s select, then cancel its context.
	timer := time.NewTimer(testutil.IntervalFast)
	defer timer.Stop()
	select {
	case respB := <-callerBDone:
		t.Fatalf("caller B returned before cancel: %+v", respB)
	case <-timer.C:
	}
	cancelWaiter()

	var respB fantasy.ToolResponse
	select {
	case respB = <-callerBDone:
	case <-time.After(testutil.WaitShort):
		t.Fatal("canceled waiter did not unblock while redial was in flight")
	}
	require.True(t, respB.IsError)
	require.Contains(t, respB.Content, context.Canceled.Error())

	// Releasing the redial must still let Caller A complete on the new session.
	release()
	var respA fantasy.ToolResponse
	select {
	case respA = <-callerADone:
	case <-time.After(testutil.WaitShort):
		t.Fatal("caller A did not finish after releasing redial")
	}
	require.False(t, respA.IsError, "caller A should succeed on the shared redial: %s", respA.Content)
	require.NotEqual(t, first.Content, respA.Content)
	require.Equal(t, int32(2), initCount.Load())
}
