package mcpclient_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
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
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/safedial"
)

var testLoopbackPrefixes = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
}

func testMCPHTTPClient(base *http.Client) *http.Client {
	return safedial.NewHTTPClient(base, safedial.WithAllowedPrefixes(testLoopbackPrefixes...))
}

func loopbackHTTPClient() *http.Client {
	return mcpclient.NewHTTPClient(nil, safedial.WithAllowedPrefixes(testLoopbackPrefixes...))
}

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
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(ts.Close)
	return ts
}

func newHeaderRecordingServer(t *testing.T) (*httptest.Server, *sync.Mutex, *[]http.Header) {
	t.Helper()
	var mu sync.Mutex
	var headers []http.Header
	ts := newTestMCPServer(t, testTool{
		tool: &mcp.Tool{Name: "ping", Description: "records headers", InputSchema: map[string]any{"type": "object"}},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			mu.Lock()
			headers = append(headers, req.Extra.Header.Clone())
			mu.Unlock()
			return textToolResult("ok"), nil
		},
	})
	return ts, &mu, &headers
}

func textToolResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func echoTool() testTool {
	return testTool{
		tool: &mcp.Tool{
			Name: "echo", Description: "Echoes the input",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"input": map[string]any{"type": "string", "description": "The input"}}, "required": []string{"input"}},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return nil, err
			}
			in, _ := args["input"].(string)
			return textToolResult("echo: " + in), nil
		},
	}
}

func greetTool() testTool {
	return testTool{
		tool: &mcp.Tool{
			Name: "greet", Description: "Greets the user",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}, "required": []string{"name"}},
		},
		handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return nil, err
			}
			n, _ := args["name"].(string)
			return textToolResult("hello " + n), nil
		},
	}
}

func makeTool(name string) testTool {
	return testTool{
		tool: &mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}},
		handler: func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return textToolResult("ok"), nil
		},
	}
}

func makeConfig(slug, url string) mcpclient.Server {
	return mcpclient.Server{ID: uuid.New(), Slug: slug, URL: url, Transport: mcpclient.TransportStreamableHTTP}
}

func connectAll(t *testing.T, cfgs []mcpclient.Server, tokens []database.MCPServerUserToken, userID uuid.UUID, oidc mcpclient.UserOIDCTokenSource, coderHeaders map[string]string) ([]fantasy.AgentTool, []mcpclient.ConnectSummary) {
	t.Helper()
	tools, sums, cleanup := mcpclient.ConnectAll(context.Background(), slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), cfgs, tokens, userID, oidc, coderHeaders, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	return tools, sums
}

func toolNames(tools []fantasy.AgentTool) []string {
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Info().Name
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

type staticOIDCSource struct {
	token string
	err   error
}

func (s staticOIDCSource) OIDCAccessToken(context.Context, uuid.UUID) (string, error) {
	return s.token, s.err
}

func TestConnectAll_DiscoveryAndFiltering(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// Basic discovery, description, config ID, and SSRF protection.
	ts := newTestMCPServer(t, echoTool(), greetTool())
	cfg := makeConfig("myserver", ts.URL)
	blocked, _, bc := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil, nil)
	t.Cleanup(bc)
	require.Empty(t, blocked)

	tools, _ := connectAll(t, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, nil)
	require.Equal(t, []string{"myserver__echo", "myserver__greet"}, toolNames(tools))
	assert.Equal(t, "Echoes the input", findTool(tools, "myserver__echo").Info().Description)
	assert.Equal(t, cfg.ID, tools[0].(mcpclient.MCPToolIdentifier).MCPServerConfigID())

	// Dotted slug sanitization & remote call still uses original tool name.
	dotTools, _ := connectAll(t, []mcpclient.Server{makeConfig("awslabs.aws-doc", ts.URL)}, nil, uuid.Nil, nil, nil)
	dotEcho := findTool(dotTools, "awslabs_aws-doc__echo")
	require.NotNil(t, dotEcho)
	resp, err := dotEcho.Run(ctx, fantasy.ToolCall{ID: "c1", Name: dotEcho.Info().Name, Input: `{"input":"hello"}`})
	require.NoError(t, err)
	assert.Equal(t, "echo: hello", resp.Content)

	// Truncation collision (>64 chars).
	base := strings.Repeat("a", 64)
	ts1 := newTestMCPServer(t, echoTool())
	colTools, _ := connectAll(t, []mcpclient.Server{makeConfig(base+"x", ts1.URL), makeConfig(base+"y", ts1.URL)}, nil, uuid.Nil, nil, nil)
	require.Len(t, colTools, 2)
	assert.Equal(t, colTools[0].Info().Name, colTools[1].Info().Name)

	// Allow list, deny list, empty after filtering, unreachable server.
	allowCfg := makeConfig("f", ts.URL)
	allowCfg.ToolAllowList = []string{"echo"}
	at, _ := connectAll(t, []mcpclient.Server{allowCfg}, nil, uuid.Nil, nil, nil)
	require.Equal(t, []string{"f__echo"}, toolNames(at))

	denyCfg := makeConfig("f", ts.URL)
	denyCfg.ToolDenyList = []string{"greet"}
	dt, _ := connectAll(t, []mcpclient.Server{denyCfg}, nil, uuid.Nil, nil, nil)
	require.Equal(t, []string{"f__echo"}, toolNames(dt))

	noneCfg := makeConfig("f", ts1.URL)
	noneCfg.ToolAllowList = []string{"greet"}
	nt, _ := connectAll(t, []mcpclient.Server{noneCfg}, nil, uuid.Nil, nil, nil)
	require.Empty(t, nt)

	bad, _ := connectAll(t, []mcpclient.Server{makeConfig("bad", "http://127.0.0.1:0/missing")}, nil, uuid.Nil, nil, nil)
	require.Empty(t, bad)

	// Deterministic ordering: across servers, multi-tool, and UUID tiebreak.
	tA, tB, tC := newTestMCPServer(t, makeTool("zebra")), newTestMCPServer(t, makeTool("zeta"), makeTool("beta")), newTestMCPServer(t, makeTool("gamma"))
	ordered, _ := connectAll(t, []mcpclient.Server{makeConfig("zzz", tB.URL), makeConfig("aaa", tC.URL), makeConfig("mmm", tA.URL)}, nil, uuid.Nil, nil, nil)
	require.Equal(t, []string{"aaa__gamma", "mmm__zebra", "zzz__beta", "zzz__zeta"}, toolNames(ordered))

	tb1, tb2 := newTestMCPServer(t, makeTool("b__z")), newTestMCPServer(t, makeTool("z"))
	c1, c2 := makeConfig("a", tb1.URL), makeConfig("a__b", tb2.URL)
	c1.ID = uuid.MustParse("00000000-0000-0000-0000-000000000002")
	c2.ID = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	tie, _ := connectAll(t, []mcpclient.Server{c1, c2}, nil, uuid.Nil, nil, nil)
	require.Equal(t, c2.ID, tie[0].(mcpclient.MCPToolIdentifier).MCPServerConfigID())
	require.Equal(t, c1.ID, tie[1].(mcpclient.MCPToolIdentifier).MCPServerConfigID())
}

func TestConnectAll_AuthAndHeaders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	ownerID, chatID, subID, wsID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	subHeaders := chatprovider.CoderHeaders(database.Chat{ID: subID, OwnerID: ownerID, ParentChatID: uuid.NullUUID{UUID: chatID, Valid: true}, WorkspaceID: uuid.NullUUID{UUID: wsID, Valid: true}})
	rootHeaders := chatprovider.CoderHeaders(database.Chat{ID: chatID, OwnerID: ownerID})

	for _, tc := range []struct {
		name         string
		setup        func(cfg *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string)
		wantHdrs     map[string]string
		wantEmptyHdr []string
	}{
		{"OAuth2", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.UserAuth = mcpclient.UserAuthOAuth2
			return []database.MCPServerUserToken{{MCPServerConfigID: c.ID, AccessToken: "tok-1", TokenType: "Bearer"}}, nil, nil
		}, map[string]string{"Authorization": "Bearer tok-1"}, nil},
		{"OAuth2Expired", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.UserAuth = mcpclient.UserAuthOAuth2
			return []database.MCPServerUserToken{{MCPServerConfigID: c.ID, AccessToken: "exp", TokenType: "Bearer", Expiry: sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true}}}, nil, nil
		}, map[string]string{"Authorization": "Bearer exp"}, nil},
		{"OAuth2EmptyToken", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.UserAuth = mcpclient.UserAuthOAuth2
			return []database.MCPServerUserToken{{MCPServerConfigID: c.ID, AccessToken: "", TokenType: "Bearer"}}, nil, nil
		}, nil, []string{"Authorization"}},
		{"APIKey", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.Headers = map[string]string{"X-API-Key": "secret-123"}
			return nil, nil, nil
		}, map[string]string{"X-API-Key": "secret-123"}, nil},
		{"OIDCValid", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.UserAuth = mcpclient.UserAuthOIDC
			return nil, staticOIDCSource{token: "oidc-tok"}, nil
		}, map[string]string{"Authorization": "Bearer oidc-tok"}, nil},
		{"OIDCNoLink", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.UserAuth = mcpclient.UserAuthOIDC
			return nil, staticOIDCSource{}, nil
		}, nil, []string{"Authorization"}},
		{"OIDCNilSource", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.UserAuth = mcpclient.UserAuthOIDC
			return nil, nil, nil
		}, nil, []string{"Authorization"}},
		{"CoderHeadersDefaultOff", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			return nil, nil, subHeaders
		}, nil, []string{chatprovider.HeaderCoderOwnerID, chatprovider.HeaderCoderChatID, chatprovider.HeaderCoderSubchatID, chatprovider.HeaderCoderWorkspaceID}},
		{"CoderHeadersSubchat", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.ForwardCoderHeaders = true
			return nil, nil, subHeaders
		}, map[string]string{chatprovider.HeaderCoderOwnerID: ownerID.String(), chatprovider.HeaderCoderChatID: chatID.String(), chatprovider.HeaderCoderSubchatID: subID.String(), chatprovider.HeaderCoderWorkspaceID: wsID.String()}, nil},
		{"CoderHeadersRoot", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.ForwardCoderHeaders = true
			return nil, nil, rootHeaders
		}, map[string]string{chatprovider.HeaderCoderOwnerID: ownerID.String(), chatprovider.HeaderCoderChatID: chatID.String()}, []string{chatprovider.HeaderCoderSubchatID, chatprovider.HeaderCoderWorkspaceID}},
		{"CoderHeadersOAuthWinsConflict", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.UserAuth = mcpclient.UserAuthOAuth2
			c.ForwardCoderHeaders = true
			return []database.MCPServerUserToken{{MCPServerConfigID: c.ID, AccessToken: "real", TokenType: "Bearer"}}, nil, map[string]string{"Authorization": "Bearer fake", chatprovider.HeaderCoderOwnerID: ownerID.String()}
		}, map[string]string{"Authorization": "Bearer real", chatprovider.HeaderCoderOwnerID: ownerID.String()}, nil},
		{"CoderHeadersCustomCaseConflict", func(c *mcpclient.Server) ([]database.MCPServerUserToken, mcpclient.UserOIDCTokenSource, map[string]string) {
			c.Headers = map[string]string{"X-Tenant": "acme", "x-coder-owner-id": "admin"}
			c.ForwardCoderHeaders = true
			return nil, nil, rootHeaders
		}, map[string]string{"X-Tenant": "acme", chatprovider.HeaderCoderOwnerID: "admin", chatprovider.HeaderCoderChatID: chatID.String()}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts, mu, rec := newHeaderRecordingServer(t)
			cfg := makeConfig("srv", ts.URL)
			tokens, oidc, coderHdrs := tc.setup(&cfg)
			tools, _ := connectAll(t, []mcpclient.Server{cfg}, tokens, uuid.New(), oidc, coderHdrs)
			require.Len(t, tools, 1)
			_, err := tools[0].Run(ctx, fantasy.ToolCall{ID: "c1", Name: tools[0].Info().Name, Input: "{}"})
			require.NoError(t, err)
			mu.Lock()
			last := (*rec)[len(*rec)-1]
			mu.Unlock()
			for k, v := range tc.wantHdrs {
				assert.Equal(t, v, last.Get(k), k)
			}
			for _, k := range tc.wantEmptyHdr {
				assert.Empty(t, last.Get(k), k)
			}
		})
	}
}

func TestConnectAll_RequestSigning(t *testing.T) {
	t.Parallel()
	const secret = "0123456789abcdef0123456789abcdef"

	verify := func(r *http.Request, body []byte, wantSecret string) error {
		ts, sig := r.Header.Get(mcpclient.HeaderCoderSignatureTimestamp), r.Header.Get(mcpclient.HeaderCoderSignature)
		if wantSecret == "" {
			if ts != "" || sig != "" {
				return xerrors.New("unexpected signature")
			}
			return nil
		}
		if ts == "" || sig == "" {
			return xerrors.New("missing signature")
		}
		sec, err := strconv.ParseInt(ts, 10, 64)
		if err != nil || time.Since(time.Unix(sec, 0)).Abs() > 5*time.Minute {
			return xerrors.New("bad timestamp")
		}
		h := sha256.Sum256(body)
		can := strings.Join([]string{
			"v1", ts, strings.ToUpper(r.Method), r.URL.RequestURI(), hex.EncodeToString(h[:]),
			"owner=" + r.Header.Get(chatprovider.HeaderCoderOwnerID), "chat=" + r.Header.Get(chatprovider.HeaderCoderChatID),
			"subchat=" + r.Header.Get(chatprovider.HeaderCoderSubchatID), "workspace=" + r.Header.Get(chatprovider.HeaderCoderWorkspaceID),
		}, "\n")
		mac := hmac.New(sha256.New, []byte(wantSecret))
		_, _ = mac.Write([]byte(can))
		if !hmac.Equal([]byte("v1="+hex.EncodeToString(mac.Sum(nil))), []byte(sig)) {
			return xerrors.New("invalid signature")
		}
		return nil
	}

	for _, tc := range []struct {
		name, secret, want string
		fwd                bool
	}{
		{"enabled", secret, secret, true},
		{"forwarding disabled", secret, "", false},
		{"secret empty", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := mcp.NewServer(&mcp.Implementation{Name: "signed", Version: "1.0.0"}, nil)
			p := makeTool("ping")
			srv.AddTool(p.tool, p.handler)
			mh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
			type rec struct {
				key string
				err error
			}
			ch := make(chan rec, 16)
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				if err == nil {
					err = verify(r, b, tc.want)
				}
				key := r.Method
				if r.Method == http.MethodPost {
					var rpc struct{ Method string }
					_ = json.Unmarshal(b, &rpc)
					key = rpc.Method
				}
				ch <- rec{key, err}
				if err != nil {
					http.Error(w, err.Error(), http.StatusUnauthorized)
					return
				}
				r.Body = io.NopCloser(strings.NewReader(string(b)))
				mh.ServeHTTP(w, r)
			}))
			t.Cleanup(ts.Close)

			cfg := makeConfig("signed", ts.URL+"/api/mcp?x=1")
			cfg.ForwardCoderHeaders = tc.fwd
			cfg.SigningSecret = tc.secret
			tools, _ := connectAll(t, []mcpclient.Server{cfg}, nil, uuid.Nil, nil, chatprovider.CoderHeaders(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}))
			require.Len(t, tools, 1)
			_, err := tools[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "signed__ping", Input: "{}"})
			require.NoError(t, err)

			seen := map[string]bool{"server/discover": false, "initialize": false, "notifications/initialized": false, "GET": false, "tools/list": false, "tools/call": false}
			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			for {
				done := true
				for _, v := range seen {
					done = done && v
				}
				if done {
					break
				}
				select {
				case r := <-ch:
					require.NoError(t, r.err)
					_, ok := seen[r.key]
					require.True(t, ok, r.key)
					seen[r.key] = true
				case <-deadline.C:
					require.FailNow(t, "timeout", "%v", seen)
				}
			}
		})
	}
}

func TestConnectAll_ToolSchemaRunAndModelIntent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	ts := newTestMCPServer(t, echoTool(),
		testTool{
			tool: &mcp.Tool{Name: "opt", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "string"}}}},
			handler: func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return textToolResult("ok"), nil
			},
		},
		testTool{
			tool: &mcp.Tool{Name: "fail", InputSchema: map[string]any{"type": "object"}},
			handler: func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "broke"}}, IsError: true}, nil
			},
		},
		testTool{
			tool: &mcp.Tool{Name: "meta", InputSchema: map[string]any{"type": "object"}},
			handler: func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				if id, ok := req.Params.Meta["com.coder/tool_call_id"].(string); ok {
					return textToolResult(id), nil
				}
				return textToolResult("<none>"), nil
			},
		},
	)
	tools, _ := connectAll(t, []mcpclient.Server{makeConfig("srv", ts.URL)}, nil, uuid.Nil, nil, nil)

	// Echo info + valid/invalid JSON run.
	echo := findTool(tools, "srv__echo")
	require.Contains(t, echo.Info().Parameters, "input")
	require.Contains(t, echo.Info().Required, "input")
	resp, err := echo.Run(ctx, fantasy.ToolCall{ID: "c1", Name: "srv__echo", Input: `{"input":"world"}`})
	require.NoError(t, err)
	assert.Equal(t, "echo: world", resp.Content)
	bad, err := echo.Run(ctx, fantasy.ToolCall{ID: "c2", Name: "srv__echo", Input: `{not json`})
	require.NoError(t, err)
	assert.True(t, bad.IsError)
	assert.Contains(t, bad.Content, "invalid JSON input")

	// Nil required becomes empty [] slice.
	opt := findTool(tools, "srv__opt")
	require.NotNil(t, opt.Info().Required)
	bs, err := json.Marshal(opt.Info().Required)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(bs))

	// MCP-level error.
	fResp, err := findTool(tools, "srv__fail").Run(ctx, fantasy.ToolCall{ID: "c3", Input: "{}"})
	require.NoError(t, err)
	assert.True(t, fResp.IsError)
	assert.Contains(t, fResp.Content, "broke")

	// _meta com.coder/tool_call_id set & omitted.
	meta := findTool(tools, "srv__meta")
	m1, err := meta.Run(ctx, fantasy.ToolCall{ID: "call_123", Input: "{}"})
	require.NoError(t, err)
	assert.Equal(t, "call_123", m1.Content)
	m2, err := meta.Run(ctx, fantasy.ToolCall{Input: "{}"})
	require.NoError(t, err)
	assert.Equal(t, "<none>", m2.Content)

	// ModelIntent schema wrap/unwrap/flat/bad-JSON.
	tsEcho := newTestMCPServer(t, echoTool())
	miCfg := makeConfig("mi", tsEcho.URL)
	miCfg.ModelIntent = true
	miTools, _ := connectAll(t, []mcpclient.Server{miCfg}, nil, uuid.Nil, nil, nil)
	mi := miTools[0]
	assert.Contains(t, mi.Info().Parameters, "model_intent")
	assert.Contains(t, mi.Info().Required, "model_intent")
	assert.Contains(t, mi.Info().Parameters["properties"].(map[string]any)["properties"], "input")
	for _, tc := range []struct {
		in, want string
		isErr    bool
	}{
		{`{"model_intent":"test","properties":{"input":"hello"}}`, "echo: hello", false},
		{`{"model_intent":"test","input":"world"}`, "echo: world", false},
		{`not-json`, "", true},
	} {
		r, err := mi.Run(ctx, fantasy.ToolCall{ID: "c", Input: tc.in})
		require.NoError(t, err)
		assert.Equal(t, tc.isErr, r.IsError)
		if !tc.isErr {
			assert.Equal(t, tc.want, r.Content)
		}
	}
}

func TestConnectAll_SlowAndWedgedCleanup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// Slow server within budget connects.
	slowSrv := mcp.NewServer(&mcp.Implementation{Name: "slow", Version: "1.0.0"}, nil)
	e := echoTool()
	slowSrv.AddTool(e.tool, e.handler)
	sh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return slowSrv }, &mcp.StreamableHTTPOptions{Stateless: true})
	slowTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond); sh.ServeHTTP(w, r) }))
	t.Cleanup(slowTS.Close)
	st, _, sc := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{makeConfig("slow", slowTS.URL)}, nil, uuid.Nil, nil, nil, loopbackHTTPClient())
	t.Cleanup(sc)
	require.Equal(t, []string{"slow__echo"}, toolNames(st))

	// Wedged DELETE on both normal cleanup and no-tools discarded session.
	newWedged := func(withTool bool) (*httptest.Server, *atomic.Bool, func()) {
		srv := mcp.NewServer(&mcp.Implementation{Name: "w", Version: "1.0.0"}, nil)
		if withTool {
			srv.AddTool(e.tool, e.handler)
		}
		h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
		var del atomic.Bool
		rel := make(chan struct{})
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				del.Store(true)
				select {
				case <-rel:
				case <-r.Context().Done():
				}
			}
			h.ServeHTTP(w, r)
		}))
		t.Cleanup(ts.Close)
		var once sync.Once
		release := func() { once.Do(func() { close(rel) }) }
		t.Cleanup(release)
		return ts, &del, release
	}

	tsW, delW, relW := newWedged(true)
	wt, _, wc := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{makeConfig("wedge", tsW.URL)}, nil, uuid.Nil, nil, nil, loopbackHTTPClient())
	require.Equal(t, []string{"wedge__echo"}, toolNames(wt))
	t0 := time.Now()
	wc()
	require.Less(t, time.Since(t0), time.Second)
	require.Eventually(t, delW.Load, 10*time.Second, 10*time.Millisecond)
	relW()

	tsN, delN, relN := newWedged(false)
	t1 := time.Now()
	nt, sums, nc := mcpclient.ConnectAll(ctx, logger, []mcpclient.Server{makeConfig("notools", tsN.URL)}, nil, uuid.Nil, nil, nil, loopbackHTTPClient())
	t.Cleanup(nc)
	require.Empty(t, nt)
	require.Equal(t, mcpclient.ConnectOutcomeNoTools, sums[0].Outcome)
	require.Less(t, time.Since(t1), 5*time.Second)
	require.Eventually(t, delN.Load, 10*time.Second, 10*time.Millisecond)
	relN()
}

func TestServerFromConfigAndRedactURL(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		transport, auth, akHdr, akVal, custom, wantErr string
		wantTr                                         mcpclient.Transport
		wantUA                                         mcpclient.UserAuth
		wantHdrs                                       map[string]string
	}{
		{"", "none", "", "", "", "", mcpclient.TransportStreamableHTTP, mcpclient.UserAuthNone, nil},
		{"streamable_http", "", "", "", "", "", mcpclient.TransportStreamableHTTP, mcpclient.UserAuthNone, nil},
		{"sse", "none", "", "", "", "", mcpclient.TransportSSE, mcpclient.UserAuthNone, nil},
		{"grpc", "none", "", "", "", `unsupported transport "grpc"`, "", 0, nil},
		{"streamable_http", "oauth2", "", "", "", "", mcpclient.TransportStreamableHTTP, mcpclient.UserAuthOAuth2, nil},
		{"streamable_http", "user_oidc", "", "", "", "", mcpclient.TransportStreamableHTTP, mcpclient.UserAuthOIDC, nil},
		{"streamable_http", "api_key", "X-API-Key", "s", "", "", mcpclient.TransportStreamableHTTP, mcpclient.UserAuthNone, map[string]string{"X-API-Key": "s"}},
		{"streamable_http", "api_key", "X-API-Key", "", "", "", mcpclient.TransportStreamableHTTP, mcpclient.UserAuthNone, nil},
		{"streamable_http", "custom_headers", "", "", `{"X-Tenant":"acme"}`, "", mcpclient.TransportStreamableHTTP, mcpclient.UserAuthNone, map[string]string{"X-Tenant": "acme"}},
		{"streamable_http", "custom_headers", "", "", "{bad}", "parse custom headers JSON", "", 0, nil},
		{"streamable_http", "custom_headers", "", "", "", "", mcpclient.TransportStreamableHTTP, mcpclient.UserAuthNone, nil},
		{"streamable_http", "basic", "", "", "", `unsupported auth type "basic"`, "", 0, nil},
	} {
		cfg := database.MCPServerConfig{
			ID: uuid.New(), Slug: "srv", Url: "https://mcp.example.com/mcp", Transport: tc.transport,
			AuthType: tc.auth, APIKeyHeader: tc.akHdr, APIKeyValue: tc.akVal, CustomHeaders: tc.custom,
			ForwardCoderHeaders: true, ToolAllowList: []string{"echo"}, ToolDenyList: []string{"greet"}, ModelIntent: true,
		}
		srv, err := mcpclient.ServerFromConfig(cfg)
		if tc.wantErr != "" {
			require.ErrorContains(t, err, tc.wantErr)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, tc.wantTr, srv.Transport)
		assert.Equal(t, tc.wantUA, srv.UserAuth)
		assert.Equal(t, tc.wantHdrs, srv.Headers)
		assert.True(t, srv.ForwardCoderHeaders && srv.ModelIntent)
	}

	for in, want := range map[string]string{
		"https://mcp.example.com/v1":             "https://mcp.example.com/v1",
		"https://user:secret@mcp.example.com/v1": "https://mcp.example.com/v1",
		"https://mcp.example.com/v1?api_key=sk":  "https://mcp.example.com/v1",
		"https://u:p@host/p?k=v":                 "https://host/p",
		"://not-a-url":                           "://not-a-url",
	} {
		assert.Equal(t, want, mcpclient.RedactURL(in))
	}
}

func TestConvertCallResult(t *testing.T) {
	t.Parallel()

	txt := func(s string) mcp.Content { return &mcp.TextContent{Text: s} }
	png := &mcp.ImageContent{Data: []byte("first-image"), MIMEType: "image/png"}
	blob := func(uri, mime string) mcp.Content {
		return &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: uri, MIMEType: mime, Blob: []byte("pdf-data")}}
	}

	for _, tc := range []struct {
		name string
		res  *mcp.CallToolResult
		want fantasy.ToolResponse
	}{
		{"TextThenImage", &mcp.CallToolResult{Content: []mcp.Content{txt("Shot"), png}}, fantasy.ToolResponse{Type: "image", Data: []byte("first-image"), MediaType: "image/png", Content: "Shot"}},
		{"StructuredJoinsText", &mcp.CallToolResult{Content: []mcp.Content{txt("Shot"), png}, StructuredContent: map[string]any{"width": 800}}, fantasy.ToolResponse{Type: "image", Data: []byte("first-image"), MediaType: "image/png", Content: "Shot\n{\"width\":800}"}},
		{"ErrorFlagKept", &mcp.CallToolResult{IsError: true, Content: []mcp.Content{txt("Fail"), png}}, fantasy.ToolResponse{Type: "image", Data: []byte("first-image"), MediaType: "image/png", Content: "Fail", IsError: true}},
		{"EmbeddedText", &mcp.CallToolResult{Content: []mcp.Content{txt("ok"), &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///a.txt", MIMEType: "text/plain", Text: "hello"}}}}, fantasy.ToolResponse{Type: "text", Content: "ok\nhello"}},
		{"EmbeddedImageBlob", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///blob", "image/png")}}, fantasy.ToolResponse{Type: "image", Data: []byte("pdf-data"), MediaType: "image/png", Filename: "blob.png"}},
		{"EmbeddedPDFBlob", &mcp.CallToolResult{Content: []mcp.Content{txt("Doc"), blob("file:///document.pdf", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Content: "Doc", Filename: "document.pdf"}},
		{"FilenameOmitsQuery", &mcp.CallToolResult{Content: []mcp.Content{blob("https://e.com/q3%20report.pdf?v=2#p=1", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "q3 report.pdf"}},
		{"FilenameGainsExt", &mcp.CallToolResult{Content: []mcp.Content{blob("https://e.com/files/12345", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "12345.pdf"}},
		{"FilenameMismatchedExt", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///tmp/report.bin", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "report.bin.pdf"}},
		{"FilenameMatchesHTML", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///tmp/page.html", "text/html")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "text/html", Filename: "page.html"}},
		{"UnknownMediaNoName", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///tmp/archive", "application/x-coder-unknown")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/x-coder-unknown"}},
		{"RootURINoName", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf"}},
		{"ControlCharStripped", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///tmp/report%00.pdf", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "report.pdf"}},
		{"LongNameTruncated", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///tmp/"+strings.Repeat("a", 596)+".pdf", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: strings.Repeat("a", 251) + ".pdf"}},
		{"LongNameKeepsAppendedExt", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///tmp/"+strings.Repeat("b", 300), "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: strings.Repeat("b", 251) + ".pdf"}},
		{"LongMultibyteTruncated", &mcp.CallToolResult{Content: []mcp.Content{blob("file:///tmp/a"+strings.Repeat("文", 100)+".pdf", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf", Filename: "a" + strings.Repeat("文", 83) + ".pdf"}},
		{"OpaqueURINoName", &mcp.CallToolResult{Content: []mcp.Content{blob("urn:report:42", "application/pdf")}}, fantasy.ToolResponse{Type: "media", Data: []byte("pdf-data"), MediaType: "application/pdf"}},
		{"FirstUsableImageKept", &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: []byte{}, MIMEType: "image/png"}, &mcp.ImageContent{Data: []byte("real"), MIMEType: "image/jpeg"}, png, txt("ok")}}, fantasy.ToolResponse{Type: "image", Data: []byte("real"), MediaType: "image/jpeg", Content: "ok"}},
		{"UnusableBinaryStaysText", &mcp.CallToolResult{Content: []mcp.Content{txt("Doc"), &mcp.ImageContent{MIMEType: "image/png"}, &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///a.bin", Blob: []byte("x")}}}}, fantasy.ToolResponse{Type: "text", Content: "Doc"}},
	} {
		require.Equal(t, tc.want, mcpclient.ConvertCallResult(tc.res), tc.name)
	}

	// ResourceLink with and without description.
	rl1 := mcpclient.ConvertCallResult(&mcp.CallToolResult{Content: []mcp.Content{&mcp.ResourceLink{Name: "Example", URI: "https://example.com"}}})
	assert.Contains(t, rl1.Content, "Example")
	assert.Contains(t, rl1.Content, "https://example.com")
	rl2 := mcpclient.ConvertCallResult(&mcp.CallToolResult{Content: []mcp.Content{&mcp.ResourceLink{Name: "Log", URI: "file:///a.log", Description: "Latest"}}})
	assert.Contains(t, rl2.Content, "Latest")

	// UTF-8 sanitization.
	for _, tc := range []struct {
		res  *mcp.CallToolResult
		want []string
	}{
		{&mcp.CallToolResult{Content: []mcp.Content{txt("Hello" + string([]byte{0xFF, 0xFE}) + "World")}}, []string{"Hello", "World", "\uFFFD"}},
		{&mcp.CallToolResult{Content: []mcp.Content{&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{Text: "Content" + string([]byte{0x80, 0x81})}}}}, []string{"Content"}},
		{&mcp.CallToolResult{Content: []mcp.Content{txt("Hello, 世界! 🌍")}}, []string{"Hello, 世界! 🌍"}},
		{&mcp.CallToolResult{Content: []mcp.Content{txt("P1" + string([]byte{0xFF})), txt("P2" + string([]byte{0xFE}))}}, []string{"P1", "P2"}},
	} {
		r := mcpclient.ConvertCallResult(tc.res)
		require.True(t, utf8.ValidString(r.Content))
		for _, w := range tc.want {
			require.Contains(t, r.Content, w)
		}
	}
}
