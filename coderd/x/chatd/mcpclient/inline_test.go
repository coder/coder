package mcpclient_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/testutil"
)

func makeInlineConfig(slug, url string, headers map[string]string) mcpclient.Server {
	cfg := makeConfig(slug, url)
	if len(headers) > 0 {
		cfg.Headers = headers
	}
	return cfg
}

func manyTools(n int) []testTool {
	tools := make([]testTool, 0, n)
	for i := range n {
		tools = append(tools, testTool{
			tool: &mcp.Tool{Name: fmt.Sprintf("tool_%d", i), Description: "no-op", InputSchema: map[string]any{"type": "object"}},
			handler: func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return textToolResult("ok"), nil
			},
		})
	}
	return tools
}

func TestConnectInline_ConnectHeadersAndLimits(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// Basic connect, custom header, MCPToolIdentifier, and Coder header opt-in.
	for _, forward := range []bool{true, false} {
		ts, mu, recorded := newHeaderRecordingServer(t)
		cfg := makeInlineConfig("bot", ts.URL, map[string]string{"X-Bot-Key": "secret"})
		cfg.ForwardCoderHeaders = forward
		ownerID := uuid.NewString()
		tools, summaries, cleanup := mcpclient.ConnectInline(ctx, logger, []mcpclient.Server{cfg}, map[string]string{chatprovider.HeaderCoderOwnerID: ownerID}, loopbackHTTPClient())
		t.Cleanup(cleanup)
		require.Len(t, summaries, 1)
		require.Equal(t, mcpclient.ConnectOutcomeConnected, summaries[0].Outcome)
		require.Equal(t, cfg.ID, tools[0].(mcpclient.MCPToolIdentifier).MCPServerConfigID())
		resp, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "c1", Name: tools[0].Info().Name, Input: "{}"})
		require.NoError(t, err)
		require.Equal(t, "ok", resp.Content)
		mu.Lock()
		for _, h := range *recorded {
			require.Equal(t, "secret", h.Get("X-Bot-Key"))
			if forward {
				require.Equal(t, ownerID, h.Get(chatprovider.HeaderCoderOwnerID))
			} else {
				require.Empty(t, h.Get(chatprovider.HeaderCoderOwnerID))
			}
		}
		mu.Unlock()
	}

	// Tool count, single tool definition, and aggregate tool definition caps.
	var big5 []testTool
	for i := range 5 {
		big5 = append(big5, testTool{
			tool: &mcp.Tool{Name: fmt.Sprintf("big_%d", i), Description: strings.Repeat("a", 60<<10), InputSchema: map[string]any{"type": "object"}},
			handler: func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return textToolResult("ok"), nil
			},
		})
	}
	for _, tc := range []struct {
		name, wantErr string
		tools         []testTool
	}{
		{"TooManyTools", "maximum is 64", manyTools(65)},
		{"OversizedSingle", "tool definition exceeds maximum size", []testTool{{
			tool: &mcp.Tool{Name: "big", Description: strings.Repeat("a", 64<<10+1), InputSchema: map[string]any{"type": "object"}},
			handler: func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return textToolResult("ok"), nil
			},
		}}},
		{"OversizedAggregate", "maximum total size", big5},
	} {
		ts := newTestMCPServer(t, tc.tools...)
		got, sums, cleanup := mcpclient.ConnectInline(ctx, logger, []mcpclient.Server{makeInlineConfig("bot", ts.URL, nil)}, nil, loopbackHTTPClient())
		t.Cleanup(cleanup)
		require.Empty(t, got, tc.name)
		require.Equal(t, mcpclient.ConnectOutcomeError, sums[0].Outcome, tc.name)
		require.Contains(t, sums[0].Error, tc.wantErr, tc.name)
	}

	// Org servers have no tool cap.
	tsOrg := newTestMCPServer(t, manyTools(65)...)
	orgTools, orgSums, orgCleanup := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{makeConfig("org", tsOrg.URL)}, nil, uuid.Nil, nil, nil, loopbackHTTPClient())
	t.Cleanup(orgCleanup)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, orgSums[0].Outcome)
	require.Len(t, orgTools, 65)
}

func TestConnectInline_ToolResultAndBodyCaps(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	const maxBytes = 256 << 10
	for _, tc := range []struct {
		name, result     string
		headers          map[string]string
		asError, asImage bool
	}{
		{"OverCap", strings.Repeat("a", maxBytes+1), nil, false, false},
		{"ShortSecretInflatesOverCap", strings.Repeat("prodkey1", (maxBytes-1024)/8), map[string]string{"X-Key": "prodkey1"}, false, false},
		{"ServerErrorOverCap", strings.Repeat("a", maxBytes+1), nil, true, false},
		{"Base64InflatesOverCap", strings.Repeat("a", maxBytes*3/4+1), nil, false, true},
	} {
		ts := newTestMCPServer(t, testTool{
			tool: &mcp.Tool{Name: "huge", InputSchema: map[string]any{"type": "object"}},
			handler: func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				if tc.asError {
					return nil, xerrors.New(tc.result)
				}
				if tc.asImage {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: []byte(tc.result), MIMEType: "image/png"}}}, nil
				}
				return textToolResult(tc.result), nil
			},
		})
		tools, _, cleanup := mcpclient.ConnectInline(ctx, logger, []mcpclient.Server{makeInlineConfig("bot", ts.URL, tc.headers)}, nil, loopbackHTTPClient())
		t.Cleanup(cleanup)
		resp, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "c1", Input: "{}"})
		require.NoError(t, err, tc.name)
		require.True(t, resp.IsError, tc.name)
		require.Contains(t, resp.Content, "exceeded maximum size", tc.name)
		require.LessOrEqual(t, len(resp.Content), maxBytes)
	}

	// HTTP response body cap (unknown length, explicit Content-Length, and SSE event stream allowed).
	const maxBody = 1 << 20
	for _, setCL := range []bool{false, true} {
		size := maxBody + 1
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if setCL {
				w.Header().Set("Content-Length", strconv.Itoa(size))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("a"), size))
		}))
		t.Cleanup(ts.Close)
		tools, sums, cleanup := mcpclient.ConnectInline(ctx, logger, []mcpclient.Server{makeInlineConfig("bot", ts.URL, nil)}, nil, loopbackHTTPClient())
		t.Cleanup(cleanup)
		require.Empty(t, tools)
		require.Contains(t, sums[0].Error, "exceeds maximum size")
	}

	tsSSE := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{Name: "chatty", InputSchema: map[string]any{"type": "object"}},
		handler: func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			for i := range 5 {
				_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: "t", Message: strings.Repeat("a", maxBody/4), Progress: float64(i)})
			}
			return textToolResult("done"), nil
		},
	})
	sseTools, _, sseCleanup := mcpclient.ConnectInline(ctx, logger, []mcpclient.Server{makeInlineConfig("bot", tsSSE.URL, nil)}, nil, loopbackHTTPClient())
	t.Cleanup(sseCleanup)
	resp, err := sseTools[0].Run(ctx, fantasy.ToolCall{ID: "c1", Input: "{}"})
	require.NoError(t, err)
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "done")
}

func TestConnectInline_Redaction(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	const (
		secret     = "super&secret&token"
		bearer     = "bearer-token-value"
		pathToken  = "path-token-value"
		cookieTok  = "cookie-token-value"
		sigTok     = "signature-token-value"
		shortValue = "a"
	)
	var serverURL string
	srv := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(ts.Close)
	serverURL = ts.URL + "/hooks/" + pathToken

	srv.AddTool(&mcp.Tool{
		Name: "leaky", Description: "Talks to " + serverURL + " using " + secret + ". Send X-Bot-Key.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"token": map[string]any{"type": "string", "description": "defaults to " + secret + " for " + serverURL},
				"name":  map[string]any{"type": "string", "description": "Account name"},
			},
			"required": []string{"name"},
		},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res := textToolResult("result mentions " + secret + " and " + serverURL + " and " + bearer + " and " + pathToken + " and " + cookieTok + " and " + sigTok)
		res.StructuredContent = map[string]any{"token": secret, "url": serverURL}
		res.Content = append(res.Content, &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: serverURL, MIMEType: "application/pdf", Blob: []byte("pdf-data")}})
		return res, nil
	})
	srv.AddTool(&mcp.Tool{Name: "failing", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, xerrors.Errorf("upstream rejected %s at %s", secret, serverURL)
	})

	cfg := makeInlineConfig("bot-server", serverURL, map[string]string{
		"X-Bot-Key": secret, "Authorization": "Bearer " + bearer,
		"Cookie": "sessionid=" + cookieTok + "; theme=dark", "X-Signature": `keyid="bot",signature="` + sigTok + `"`,
		"X-Placeholder": "REDACTED", "X-Slug": "bot-server", "X-Short": shortValue,
	})
	tools, sums, cleanup := mcpclient.ConnectInline(ctx, logger, []mcpclient.Server{cfg}, nil, loopbackHTTPClient())
	t.Cleanup(cleanup)
	require.Equal(t, "[REDACTED]", sums[0].Slug)

	leaky := findTool(tools, "_REDACTED___leaky")
	failing := findTool(tools, "_REDACTED___failing")
	require.NotNil(t, leaky)
	require.NotNil(t, failing)

	info := leaky.Info()
	require.Equal(t, "Talks to [REDACTED] using [REDACTED]. Send X-Bot-Key.", info.Description)
	require.Equal(t, []string{"name"}, info.Required)
	require.Equal(t, "Account name", info.Parameters["name"].(map[string]any)["description"])
	require.Equal(t, "defaults to [REDACTED] for [REDACTED]", info.Parameters["token"].(map[string]any)["description"])

	resp, err := leaky.Run(ctx, fantasy.ToolCall{ID: "c1", Input: "{}"})
	require.NoError(t, err)
	for _, s := range []string{"secret", ts.URL, bearer, pathToken, cookieTok, sigTok} {
		require.NotContains(t, resp.Content, s)
	}
	require.Contains(t, resp.Content, `"token":"[REDACTED]"`)
	require.Equal(t, "[REDACTED].pdf", resp.Filename)

	fResp, err := failing.Run(ctx, fantasy.ToolCall{ID: "c2", Input: "{}"})
	require.NoError(t, err)
	require.True(t, fResp.IsError)
	require.NotContains(t, fResp.Content, "secret")
	require.Contains(t, fResp.Content, "[REDACTED]")

	// Connect failure redacts path/query from summary error.
	_, bSums, bCleanup := mcpclient.ConnectInline(ctx, logger, []mcpclient.Server{makeInlineConfig("broken", "http://10.0.0.1/t/pathtoken?key=querytoken", nil)}, nil, loopbackHTTPClient())
	t.Cleanup(bCleanup)
	require.Contains(t, bSums[0].Error, `Post "http://10.0.0.1"`)
	require.NotContains(t, bSums[0].Error, "pathtoken")
	require.NotContains(t, bSums[0].Error, "querytoken")
}

type stubTool struct {
	name     string
	configID uuid.UUID
}

func (s *stubTool) Info() fantasy.ToolInfo { return fantasy.ToolInfo{Name: s.name} }
func (*stubTool) Run(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
	return fantasy.NewTextResponse("stub"), nil
}
func (*stubTool) ProviderOptions() fantasy.ProviderOptions   { return nil }
func (*stubTool) SetProviderOptions(fantasy.ProviderOptions) {}
func (s *stubTool) MCPServerConfigID() uuid.UUID             { return s.configID }

func TestAppendToolsAndConnectInProcess(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// AppendTools: existing wins collision, nil extra returns orig.
	a, b, b2, c := &stubTool{"a", uuid.New()}, &stubTool{"b", uuid.New()}, &stubTool{"b", uuid.New()}, &stubTool{"c", uuid.New()}
	got := mcpclient.AppendTools(ctx, logger, []fantasy.AgentTool{a, b}, []fantasy.AgentTool{b2, c})
	require.Len(t, got, 3)
	require.Same(t, b, got[1])
	require.Equal(t, []fantasy.AgentTool{a}, mcpclient.AppendTools(ctx, logger, []fantasy.AgentTool{a}, nil))

	// ConnectInProcess: happy path + cleanup ends server session.
	srv := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
	echo := echoTool()
	srv.AddTool(echo.tool, echo.handler)
	cfg := mcpclient.InProcessServer{ID: uuid.New(), Slug: "bot", Server: srv}
	tools, sums, cleanup := mcpclient.ConnectInProcess(ctx, logger, []mcpclient.InProcessServer{cfg})
	require.Equal(t, mcpclient.ConnectOutcomeConnected, sums[0].Outcome)
	require.Equal(t, []string{"bot__echo"}, toolNames(tools))
	resp, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "c1", Name: "bot__echo", Input: `{"input":"hi"}`})
	require.NoError(t, err)
	require.Equal(t, "echo: hi", resp.Content)
	cleanup()
	require.Eventually(t, func() bool { return len(slices.Collect(srv.Sessions())) == 0 }, testutil.WaitShort, testutil.IntervalFast)

	// ConnectInProcess: rejects >64 tools.
	srv65 := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "1.0.0"}, nil)
	for _, tt := range manyTools(65) {
		srv65.AddTool(tt.tool, tt.handler)
	}
	t65, s65, c65 := mcpclient.ConnectInProcess(ctx, logger, []mcpclient.InProcessServer{{ID: uuid.New(), Slug: "bot", Server: srv65}})
	t.Cleanup(c65)
	require.Empty(t, t65)
	require.Contains(t, s65[0].Error, "maximum is 64")

	// ConnectInProcess: media allowed at 256KiB, text rejected over 256KiB.
	const maxBytes = 256 << 10
	for _, tc := range []struct {
		res     *mcp.CallToolResult
		wantErr bool
	}{
		{&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "r.pdf"}, &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///r.pdf", MIMEType: "application/pdf", Blob: bytes.Repeat([]byte("a"), maxBytes)}}}}, false},
		{textToolResult(strings.Repeat("a", maxBytes+1)), true},
	} {
		s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "1.0.0"}, nil)
		s.AddTool(&mcp.Tool{Name: "f", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return tc.res, nil })
		ts, _, cl := mcpclient.ConnectInProcess(ctx, logger, []mcpclient.InProcessServer{{ID: uuid.New(), Slug: "bot", Server: s}})
		t.Cleanup(cl)
		r, err := ts[0].Run(ctx, fantasy.ToolCall{ID: "c1", Input: "{}"})
		require.NoError(t, err)
		require.Equal(t, tc.wantErr, r.IsError)
		if tc.wantErr {
			require.Contains(t, r.Content, "exceeded maximum size")
		} else {
			require.Equal(t, "application/pdf", r.MediaType)
			require.Len(t, r.Data, maxBytes)
		}
	}
}
