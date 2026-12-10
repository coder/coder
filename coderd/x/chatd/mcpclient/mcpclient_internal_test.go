package mcpclient

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/safedial"
)

func TestSummaryErrorAndAuthHeaders(t *testing.T) {
	t.Parallel()

	require.Equal(t, "connect refused", summaryError(connectionKindOrg, secretRedactor{}, xerrors.New("connect refused")))
	huge := summaryError(connectionKindOrg, secretRedactor{}, xerrors.New(strings.Repeat("x", 1<<20)))
	require.Len(t, huge, maxSummaryErrorLen+len("... (truncated)"))
	require.True(t, strings.HasSuffix(huge, "... (truncated)"))

	runeBoundary := summaryError(connectionKindOrg, secretRedactor{}, xerrors.New(strings.Repeat("a", maxSummaryErrorLen-1)+strings.Repeat("é", 20)))
	require.True(t, utf8.ValidString(runeBoundary))
	require.Len(t, runeBoundary, maxSummaryErrorLen-1+len("... (truncated)"))

	logger := slogtest.Make(t, nil)
	cfg := Server{ID: uuid.New(), Slug: "revoked", UserAuth: UserAuthOAuth2}
	failed := buildAuthHeaders(context.Background(), logger, cfg, map[uuid.UUID]database.MCPServerUserToken{
		cfg.ID: {MCPServerConfigID: cfg.ID, AccessToken: "leftover", OauthRefreshFailureReason: "invalid_grant"},
	}, uuid.New(), nil, nil)
	require.NotContains(t, failed, "Authorization")

	healthy := buildAuthHeaders(context.Background(), logger, cfg, map[uuid.UUID]database.MCPServerUserToken{
		cfg.ID: {MCPServerConfigID: cfg.ID, AccessToken: "valid", TokenType: "Bearer"},
	}, uuid.New(), nil, nil)
	require.Equal(t, "Bearer valid", healthy["Authorization"])
}

func TestConnectBudgetAndLateSessionCleanup(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// Black-holed TCP listener.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
	})

	srv := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{Name: "echo", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		})
	healthy := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(healthy.Close)

	timeout := time.Second
	start := time.Now()
	tools, summaries, cleanup := connectWithOptions(ctx, logger, []Server{
		{ID: uuid.New(), Slug: "blackhole", URL: "http://" + ln.Addr().String(), Transport: TransportStreamableHTTP},
		{ID: uuid.New(), Slug: "healthy", URL: healthy.URL, Transport: TransportStreamableHTTP},
	}, nil, uuid.Nil, nil, nil, connectOptions{
		httpClient: NewHTTPClient(nil, safedial.WithAllowedPrefixes(netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"))),
		timeout:    timeout,
		kind:       connectionKindOrg,
	})
	t.Cleanup(cleanup)
	require.Less(t, time.Since(start), 4*timeout)
	require.Len(t, tools, 1)
	require.Equal(t, "healthy__echo", tools[0].Info().Name)
	require.Equal(t, ConnectOutcomeTimeout, summaries[0].Outcome)
	require.Equal(t, ConnectOutcomeConnected, summaries[1].Outcome)

	// Late session after budget expiry is closed.
	cTr, sTr := mcp.NewInMemoryTransports()
	sSess, err := mcp.NewServer(&mcp.Implementation{Name: "late"}, nil).Connect(ctx, sTr, nil)
	require.NoError(t, err)
	expired, cancel := context.WithCancel(ctx)
	cancel()
	release := make(chan struct{})
	res := awaitConnect(expired, func() connectResult {
		select {
		case <-release:
		case <-ctx.Done():
		}
		sess, err := mcp.NewClient(&mcp.Implementation{Name: "coder"}, nil).Connect(ctx, cTr, nil)
		return connectResult{session: sess, err: err}
	})
	require.ErrorIs(t, res.err, context.Canceled)
	close(release)
	closed := make(chan error, 1)
	go func() { closed <- sSess.Wait() }()
	testutil.TryReceive(ctx, t, closed)
}

func TestHTTPClientGuardsSigningAndBodyCap(t *testing.T) {
	t.Parallel()

	// Cross-origin redirect blocked, client without transport guarded, inline client guarded.
	var hits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); w.WriteHeader(http.StatusOK) }))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redir.Close()

	base := safedial.NewHTTPClient(redir.Client(), safedial.WithAllowedPrefixes(netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")))
	for _, tc := range []struct {
		client *http.Client
		url    string
	}{
		{httpClientWithHeaders(base, map[string]string{"Authorization": "Bearer secret"}, ""), redir.URL},
		{httpClientWithHeaders(&http.Client{}, nil, ""), target.URL},
		{inlineHTTPClient(nil), target.URL},
		{inlineHTTPClient(NewHTTPClient(nil)), target.URL},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
		require.NoError(t, err)
		resp, err := tc.client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err)
	}
	require.Zero(t, hits.Load())

	// Transport timeouts and isolation.
	c1, c2 := NewHTTPClient(nil), NewHTTPClient(nil)
	tr := c1.Transport.(*http.Transport)
	require.NotNil(t, tr.DialContext)
	require.Equal(t, responseHeaderTimeout, tr.ResponseHeaderTimeout)
	require.GreaterOrEqual(t, responseHeaderTimeout, toolCallTimeout)
	require.NotSame(t, c1.Transport, c2.Transport)

	// Signature vectors.
	const secret = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		ts, method, url, body, canonical, sig string
		hdrs                                  http.Header
	}{
		{"1700000000", http.MethodPost, "https://mcp.example.com/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, "v1\n1700000000\nPOST\n/api/mcp\n7423b5e8269f7d1be6b13214cb7ac414e4afa95ce9d4bf0590fa0e69f6978976\nowner=owner-1\nchat=chat-1\nsubchat=subchat-1\nworkspace=workspace-1", "v1=50d37d544c31b98f7b3e5bdd25bb9742bb5c6f18a52c459c0228df20699bb8a1", http.Header{headerCoderOwnerID: {"owner-1"}, headerCoderChatID: {"chat-1"}, headerCoderSubchatID: {"subchat-1"}, headerCoderWorkspaceID: {"workspace-1"}}},
		{"1700000001", http.MethodGet, "https://mcp.example.com/api/mcp", "", "v1\n1700000001\nGET\n/api/mcp\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\nowner=owner-2\nchat=chat-2\nsubchat=subchat-2\nworkspace=workspace-2", "v1=8dd946883ceb5c1f1aec023b37b38a978e0b386ecbdff337dc30daa426037ff3", http.Header{headerCoderOwnerID: {"owner-2"}, headerCoderChatID: {"chat-2"}, headerCoderSubchatID: {"subchat-2"}, headerCoderWorkspaceID: {"workspace-2"}}},
		{"1700000002", http.MethodPost, "https://mcp.example.com/api/mcp", `{}`, "v1\n1700000002\nPOST\n/api/mcp\n44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a\nowner=owner-3\nchat=chat-3\nsubchat=\nworkspace=", "v1=5c2267a0875601f14ef5b6f6f9ce0cabdf5718af80b7ab950a16f71553332c58", http.Header{headerCoderOwnerID: {"owner-3"}, headerCoderChatID: {"chat-3"}}},
		{"1700000003", http.MethodGet, "https://mcp.example.com/api/mcp?x=1&y=two", "", "v1\n1700000003\nGET\n/api/mcp?x=1&y=two\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\nowner=owner-4\nchat=chat-4\nsubchat=\nworkspace=workspace-4", "v1=8a59223017cfaebd56bc1606ee74104f141a381323605c70144b975edbe42a65", http.Header{headerCoderOwnerID: {"owner-4"}, headerCoderChatID: {"chat-4"}, headerCoderWorkspaceID: {"workspace-4"}}},
	} {
		var r io.Reader
		if tc.body != "" {
			r = strings.NewReader(tc.body)
		}
		req, err := http.NewRequestWithContext(t.Context(), tc.method, tc.url, r)
		require.NoError(t, err)
		req.Header = tc.hdrs.Clone()
		can := mcpSignatureCanonical(req, tc.ts, []byte(tc.body))
		require.Equal(t, tc.canonical, can)
		require.Equal(t, tc.sig, signMCPRequest(secret, can))
	}

	// bufferRequestBody: GetBody==nil restoration + repeated clone refresh.
	reqNoGB, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://mcp.example.com", nil)
	require.NoError(t, err)
	reqNoGB.Body = io.NopCloser(strings.NewReader("request body"))
	reqNoGB.GetBody = nil
	cl := reqNoGB.Clone(reqNoGB.Context())
	b, err := bufferRequestBody(reqNoGB, cl)
	require.NoError(t, err)
	require.Equal(t, []byte("request body"), b)
	cb, err := io.ReadAll(cl.Body)
	require.NoError(t, err)
	require.Equal(t, []byte("request body"), cb)
	rb, err := reqNoGB.GetBody()
	require.NoError(t, err)
	defer rb.Close()
	rbs, err := io.ReadAll(rb)
	require.NoError(t, err)
	require.Equal(t, []byte("request body"), rbs)

	reqWithGB, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://mcp.example.com", strings.NewReader("request body"))
	require.NoError(t, err)
	for range 2 {
		c := reqWithGB.Clone(reqWithGB.Context())
		got, err := bufferRequestBody(reqWithGB, c)
		require.NoError(t, err)
		require.Equal(t, []byte("request body"), got)
		cb, err := io.ReadAll(c.Body)
		require.NoError(t, err)
		require.Equal(t, []byte("request body"), cb)
	}

	// maxResponseBodyRoundTripper.
	rtReq := func() *http.Request {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.invalid/", nil)
		require.NoError(t, err)
		return r
	}
	static := func(body string, cl int64) http.RoundTripper {
		return roundTripperFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), ContentLength: cl}, nil
		})
	}
	resp, err := (&maxResponseBodyRoundTripper{base: static(strings.Repeat("a", 16), -1), maxBytes: 16}).RoundTrip(rtReq())
	require.NoError(t, err)
	got, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	require.Len(t, got, 16)

	resp, err = (&maxResponseBodyRoundTripper{base: static(strings.Repeat("a", 17), -1), maxBytes: 16}).RoundTrip(rtReq())
	require.NoError(t, err)
	got, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.ErrorIs(t, err, errInlineResponseTooLarge)
	require.LessOrEqual(t, len(got), 16)

	resp, err = (&maxResponseBodyRoundTripper{base: static(strings.Repeat("a", 17), 17), maxBytes: 16}).RoundTrip(rtReq()) //nolint:bodyclose // resp is nil on error
	require.ErrorIs(t, err, errInlineResponseTooLarge)
	require.Nil(t, resp)
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }
