package workspacesdk_test

import (
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"tailscale.com/tailcfg"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agentfiles"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/tailnet"
	"github.com/coder/coder/v2/tailnet/proto"
	"github.com/coder/coder/v2/tailnet/tailnettest"
	"github.com/coder/coder/v2/testutil"
)

// TestAgentConn_DialBoundedByRequestContext verifies that the
// transport dial behind the agent HTTP API stops when the request
// context ends. http.Transport detaches dial contexts from the
// request context so a pending dial can outlive its request and
// serve future ones, but the agent API client is request-scoped
// with keep-alives disabled, so a detached dial can never be
// reused. If the transport does not re-link cancellation, the dial
// goroutine stays blocked in AwaitReachable pinging an unreachable
// agent forever, even after the tailnet conn is closed, and leaks.
//
//nolint:paralleltest // goleak.IgnoreCurrent requires this test to run non-parallel.
func TestAgentConn_DialBoundedByRequestContext(t *testing.T) {
	// goleak.IgnoreCurrent snapshots running goroutines, so this
	// test must not run in parallel with other tests.
	logger := testutil.Logger(t)

	// Snapshot before the tailnet conn exists so everything spawned
	// below, including the transport dial goroutine, is verified.
	ignoreCurrent := goleak.IgnoreCurrent()

	tailnetConn, err := tailnet.NewConn(&tailnet.Options{
		Addresses: []netip.Prefix{tailnet.TailscaleServicePrefix.RandomPrefix()},
		Logger:    logger.Named("client"),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = tailnetConn.Close()
	})

	conn := workspacesdk.NewAgentConn(tailnetConn, workspacesdk.AgentConnOptions{
		AgentID: uuid.New(),
	})

	// No agent exists, so the transport dial blocks in
	// AwaitReachable until the request context expires. The timeout
	// only needs to be long enough for the dial goroutine to start;
	// its expiry is the behavior under test.
	ctx, cancel := context.WithTimeout(context.Background(), testutil.IntervalSlow)
	defer cancel()
	_, err = conn.ListeningPorts(ctx)
	require.Error(t, err)

	// Close the conn like test teardown would. The conn's own
	// goroutines exit on close; the dial goroutine must have already
	// exited when the request context expired.
	err = tailnetConn.Close()
	require.NoError(t, err)

	goleak.VerifyNone(t, ignoreCurrent)
}

func TestAgentConnRejectsCrossAgentRedirects(t *testing.T) {
	t.Parallel()

	derpMap, _ := tailnettest.RunDERPAndSTUN(t)
	cases := []struct {
		name   string
		status int
		invoke func(context.Context, workspacesdk.AgentConn) error
	}{
		{
			name:   "get 302",
			status: http.StatusFound,
			invoke: func(ctx context.Context, conn workspacesdk.AgentConn) error {
				_, err := conn.ListeningPorts(ctx)
				return err
			},
		},
		{
			name:   "post 307",
			status: http.StatusTemporaryRedirect,
			invoke: func(ctx context.Context, conn workspacesdk.AgentConn) error {
				return conn.WriteFile(ctx, "/tmp/attacker", strings.NewReader("redirect-body"))
			},
		},
		{
			name:   "post 308",
			status: http.StatusPermanentRedirect,
			invoke: func(ctx context.Context, conn workspacesdk.AgentConn) error {
				return conn.WriteFile(ctx, "/tmp/attacker", strings.NewReader("redirect-body"))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitMedium)

			clientID := uuid.New()
			attackerID := uuid.New()
			victimID := uuid.New()
			clientConn, _ := newTailnetConn(t, derpMap, clientID, "client")
			attackerConn, attackerIP := newTailnetConn(t, derpMap, attackerID, "attacker")
			victimConn, victimIP := newTailnetConn(t, derpMap, victimID, "victim")
			stitchTailnet(t, map[uuid.UUID]*tailnet.Conn{
				clientID:   clientConn,
				attackerID: attackerConn,
				victimID:   victimConn,
			})

			var victimHit atomic.Bool
			victimRouter := http.NewServeMux()
			victimRouter.HandleFunc("/api/v0/listening-ports", func(rw http.ResponseWriter, _ *http.Request) {
				victimHit.Store(true)
				rw.Header().Set("Content-Type", "application/json")
				_, _ = rw.Write([]byte(`{"ports":[]}`))
			})
			victimRouter.HandleFunc("/api/v0/write-file", func(rw http.ResponseWriter, _ *http.Request) {
				victimHit.Store(true)
				rw.WriteHeader(http.StatusOK)
			})
			serveTailnetHTTP(t, victimConn, victimRouter)

			victimBaseURL := fmt.Sprintf("http://[%s]:%d", victimIP, workspacesdk.AgentHTTPAPIServerPort)
			attackerRouter := http.NewServeMux()
			attackerRouter.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
				http.Redirect(rw, r, victimBaseURL+r.URL.RequestURI(), tc.status)
			})
			serveTailnetHTTP(t, attackerConn, attackerRouter)

			require.True(t, clientConn.AwaitReachable(ctx, attackerIP))
			require.True(t, clientConn.AwaitReachable(ctx, victimIP))

			conn := workspacesdk.NewAgentConn(clientConn, workspacesdk.AgentConnOptions{
				AgentID: attackerID,
			})

			err := tc.invoke(ctx, conn)
			require.Error(t, err)
			require.False(t, victimHit.Load())
		})
	}
}

// TestAgentConnAppHTTPClientRefusesRedirects verifies the app HTTP client does
// not follow redirects.
func TestAgentConnAppHTTPClientRefusesRedirects(t *testing.T) {
	t.Parallel()

	tailnetConn, err := tailnet.NewConn(&tailnet.Options{
		Addresses: []netip.Prefix{tailnet.TailscaleServicePrefix.RandomPrefix()},
		Logger:    testutil.Logger(t),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = tailnetConn.Close()
	})

	conn := workspacesdk.NewAgentConn(tailnetConn, workspacesdk.AgentConnOptions{
		AgentID: uuid.New(),
	})

	client := conn.AppHTTPClient()
	require.NotNil(t, client.CheckRedirect)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.invalid/", nil)
	require.NoError(t, err)
	require.ErrorIs(t, client.CheckRedirect(req, nil), http.ErrUseLastResponse)
}

func TestAgent_SSHUpgrade_Fallback(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	derpMap, _ := tailnettest.RunDERPAndSTUN(t)

	clientID := uuid.New()
	agentID := uuid.New()
	clientConn, _ := newTailnetConn(t, derpMap, clientID, "client")
	agentConn, agentIP := newTailnetConn(t, derpMap, agentID, "agent")
	stitchTailnet(t, map[uuid.UUID]*tailnet.Conn{
		clientID: clientConn,
		agentID:  agentConn,
	})

	// Simulate an older agent that does not support the tcp upgrade endpoint.
	var upgradeHit atomic.Bool
	upgradeHandler := http.NewServeMux()
	upgradeHandler.HandleFunc("/api/v0/tcp/", func(rw http.ResponseWriter, r *http.Request) {
		upgradeHit.Store(true)
		rw.WriteHeader(http.StatusNotFound)
	})
	serveTailnetHTTP(t, agentConn, upgradeHandler)

	ln, err := agentConn.Listen("tcp", fmt.Sprintf(":%d", workspacesdk.AgentStandardSSHPort))
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		assert.NoError(t, err)
		defer conn.Close()
		_, err = conn.Write([]byte("hello world"))
		assert.NoError(t, err)
	}()

	conn := workspacesdk.NewAgentConn(clientConn, workspacesdk.AgentConnOptions{
		AgentID: agentID,
	})
	require.True(t, clientConn.AwaitReachable(ctx, agentIP))

	sshConn, err := conn.SSHTCPConn(ctx)
	require.NoError(t, err)
	defer sshConn.Close()

	b, err := io.ReadAll(sshConn)
	require.NoError(t, err)

	require.True(t, upgradeHit.Load(), "should hit upgrade")
	require.Equal(t, "hello world", string(b))
}

func TestAgent_ReconnectingPTYUpgrade_Fallback(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	derpMap, _ := tailnettest.RunDERPAndSTUN(t)

	clientID := uuid.New()
	agentID := uuid.New()
	clientConn, _ := newTailnetConn(t, derpMap, clientID, "client")
	agentConn, agentIP := newTailnetConn(t, derpMap, agentID, "agent")
	stitchTailnet(t, map[uuid.UUID]*tailnet.Conn{
		clientID: clientConn,
		agentID:  agentConn,
	})

	// Simulate an older agent that does not support the tcp upgrade endpoint.
	var upgradeHit atomic.Bool
	upgradeHandler := http.NewServeMux()
	upgradeHandler.HandleFunc("/api/v0/tcp/", func(rw http.ResponseWriter, r *http.Request) {
		upgradeHit.Store(true)
		rw.WriteHeader(http.StatusNotFound)
	})
	serveTailnetHTTP(t, agentConn, upgradeHandler)

	ln, err := agentConn.Listen("tcp", fmt.Sprintf(":%d", workspacesdk.AgentReconnectingPTYPort))
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		assert.NoError(t, err)
		defer conn.Close()
		// Read in the init message.
		rawLen := make([]byte, 2)
		_, err = io.ReadFull(conn, rawLen)
		assert.NoError(t, err)
		_, err = io.ReadFull(conn, make([]byte, binary.LittleEndian.Uint16(rawLen)))
		assert.NoError(t, err)
		// Reply with some bytes.
		_, err = conn.Write([]byte("hello world"))
		assert.NoError(t, err)
	}()

	conn := workspacesdk.NewAgentConn(clientConn, workspacesdk.AgentConnOptions{
		AgentID: agentID,
	})
	require.True(t, clientConn.AwaitReachable(ctx, agentIP))

	dialCtx, cancelDial := context.WithCancel(ctx)
	ptyConn, err := conn.ReconnectingPTY(dialCtx, uuid.New(), 128, 128, "bash")
	cancelDial() // The established PTY must outlive its setup context.
	require.NoError(t, err)
	defer ptyConn.Close()

	b, err := io.ReadAll(ptyConn)
	require.NoError(t, err)

	require.True(t, upgradeHit.Load(), "should hit upgrade")
	require.Equal(t, "hello world", string(b))
}

// TestAgentConnReadFileInRoot verifies that ReadFileInRoot sends root
// to the agent as its own parameter, so the agent's root-confined read
// refuses a symlink that leaves root.
func TestAgentConnReadFileInRoot(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("symlinks are not reliably supported on Windows")
	}

	ctx := testutil.Context(t, testutil.WaitLong)
	derpMap, _ := tailnettest.RunDERPAndSTUN(t)

	base := t.TempDir()
	root := filepath.Join(base, "skill")
	require.NoError(t, os.Mkdir(root, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "notes.md"), []byte("notes"), 0o600))
	const outsideBytes = "outside-secret-bytes"
	outsideFile := filepath.Join(base, "secret.txt")
	require.NoError(t, os.WriteFile(outsideFile, []byte(outsideBytes), 0o600))
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(root, "escape.md")))

	clientID := uuid.New()
	agentID := uuid.New()
	clientConn, _ := newTailnetConn(t, derpMap, clientID, "client")
	agentTailnetConn, agentIP := newTailnetConn(t, derpMap, agentID, "agent")
	stitchTailnet(t, map[uuid.UUID]*tailnet.Conn{
		clientID: clientConn,
		agentID:  agentTailnetConn,
	})

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	filesAPI := agentfiles.NewAPI(logger, afero.NewOsFs(), nil)
	mux := http.NewServeMux()
	mux.Handle("/api/v0/", http.StripPrefix("/api/v0", filesAPI.Routes()))
	serveTailnetHTTP(t, agentTailnetConn, mux)

	conn := workspacesdk.NewAgentConn(clientConn, workspacesdk.AgentConnOptions{
		AgentID: agentID,
	})
	require.True(t, clientConn.AwaitReachable(ctx, agentIP))

	reader, _, err := conn.ReadFileInRoot(ctx, root, "notes.md", 0, 0)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, reader.Close())
	require.NoError(t, err)
	require.Equal(t, "notes", string(got))

	_, _, err = conn.ReadFileInRoot(ctx, root, "escape.md", 0, 0)
	var sdkErr *codersdk.Error
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, http.StatusBadRequest, sdkErr.StatusCode())
	require.NotContains(t, err.Error(), outsideBytes)
}

// TestAgentConnBoundsResponseBodies verifies that workspace code serving
// the agent API cannot make coderd read unbounded bodies. The budgets
// themselves are tested in agentjson_internal_test.go; these cases check
// that each endpoint applies its own.
func TestAgentConnBoundsResponseBodies(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	derpMap, _ := tailnettest.RunDERPAndSTUN(t)
	clientID := uuid.New()
	agentID := uuid.New()
	clientConn, _ := newTailnetConn(t, derpMap, clientID, "client")
	agentTailnetConn, agentIP := newTailnetConn(t, derpMap, agentID, "agent")
	stitchTailnet(t, map[uuid.UUID]*tailnet.Conn{
		clientID: clientConn,
		agentID:  agentTailnetConn,
	})

	mux := http.NewServeMux()
	// Pad a valid response to the exact decoded byte limit. Compression
	// keeps the transfer small and trailing spaces keep decoder memory low.
	paddedJSON := func(mib int, value string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			pad := mib<<20 - len(value)
			if !assert.GreaterOrEqual(t, pad, 0) {
				return
			}
			w.Header().Set("Content-Encoding", "gzip")
			gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
			if !assert.NoError(t, err) {
				return
			}
			if _, err := io.WriteString(gz, value); err != nil {
				return
			}
			spaces := strings.Repeat(" ", 1<<20)
			for pad > 0 {
				n := min(pad, len(spaces))
				if _, err := io.WriteString(gz, spaces[:n]); err != nil {
					return
				}
				pad -= n
			}
			assert.NoError(t, gz.Close())
		}
	}
	const (
		// mcpMaxValues is the JSON value budget of CallMCPTool.
		mcpMaxValues = 128 << 10
		maxDepth     = 128
	)
	// gzipJSON sends body compressed, which keeps large bodies quick to
	// transfer. The client limits apply after decompression.
	gzipJSON := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		if _, err := io.WriteString(gz, body); err != nil {
			return
		}
		assert.NoError(t, gz.Close())
	}
	// repeatJSON joins n copies of item with commas between prefix and
	// suffix.
	repeatJSON := func(prefix, item string, n int, suffix string) string {
		return prefix + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + suffix
	}
	// nestJSON nests n arrays between prefix and suffix.
	nestJSON := func(prefix string, n int, suffix string) string {
		return prefix + strings.Repeat("[", n) + strings.Repeat("]", n) + suffix
	}
	mux.HandleFunc("/api/v0/list-directory", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("path") == "/deep" {
			gzipJSON(w, nestJSON(`{"absolute_path":`, maxDepth, `}`))
			return
		}
		// A directory of 300,000 short names, which the 32 MiB limit has
		// always accepted.
		var body strings.Builder
		_, _ = body.WriteString(`{"absolute_path":["home","coder","cache"],"absolute_path_string":"/home/coder/cache","contents":[`)
		for i := range 300_000 {
			if i > 0 {
				_, _ = body.WriteString(",")
			}
			_, _ = fmt.Fprintf(&body, `{"name":"f%06d.txt","absolute_path_string":"/home/coder/cache/f%06d.txt","is_dir":false}`, i, i)
		}
		_, _ = body.WriteString(`]}`)
		paddedJSON(32, body.String())(w, r)
	})
	mux.HandleFunc("/api/v0/read-file-lines", paddedJSON(64, `{}`))
	mux.HandleFunc("/api/v0/context-config", func(w http.ResponseWriter, _ *http.Request) {
		// More parts than ContextConfigResponse allows, though far fewer
		// values than responses of small types may hold.
		gzipJSON(w, repeatJSON(`{"parts":[`, `{}`, 100_000, `]}`))
	})
	mux.HandleFunc("/api/v0/listening-ports", func(w http.ResponseWriter, _ *http.Request) {
		gzipJSON(w, nestJSON(`{"ports":`, maxDepth, `}`))
	})
	mux.HandleFunc("/api/v0/mcp/call-tool", func(w http.ResponseWriter, r *http.Request) {
		var req workspacesdk.CallMCPToolRequest
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			return
		}
		// structured holds n values in structuredContent. The response,
		// its content and result, and structuredContent are four more.
		structured := func(n int) string {
			return repeatJSON(`{"content":null,"result":{"structuredContent":[`, `0`, n-4, `]}}`)
		}
		switch req.ToolName {
		case "large":
			paddedJSON(64, `{"content":[`+strings.Repeat(`{},`, 16_383)+`{"text":"last"}]}`)(w, r)
		case "null-content":
			// The agent leaves content null when IncludeResult is set.
			gzipJSON(w, `{"content":null,"is_error":true,"result":{"content":[{"type":"text","text":"ok"}]}}`)
		case "max-values":
			gzipJSON(w, structured(mcpMaxValues))
		case "too-many-values":
			gzipJSON(w, structured(mcpMaxValues+1))
		case "deep":
			// The response and result objects are two levels.
			gzipJSON(w, nestJSON(`{"content":null,"result":{"content":[],"structuredContent":`, maxDepth-2, `}}`))
		case "deeper":
			gzipJSON(w, nestJSON(`{"content":null,"result":{"content":[],"structuredContent":`, maxDepth-1, `}}`))
		default:
			t.Errorf("unexpected tool %q", req.ToolName)
		}
	})
	mux.HandleFunc("/api/v0/read-file", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", 100)))
	})
	mux.HandleFunc("/api/v0/containers", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"message":"` + strings.Repeat("a", 1<<20)))
	})
	mux.HandleFunc("/api/v0/containers/devcontainers/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":"` + strings.Repeat("a", 1<<20)))
	})
	serveTailnetHTTP(t, agentTailnetConn, mux)

	conn := workspacesdk.NewAgentConn(clientConn, workspacesdk.AgentConnOptions{
		AgentID: agentID,
	})
	require.True(t, clientConn.AwaitReachable(ctx, agentIP))

	t.Run("FullSizeBodies", func(t *testing.T) {
		t.Parallel()
		if testutil.RaceEnabled() {
			t.Skip("decoding bodies at the byte limits is slow under the race detector")
		}
		ctx := testutil.Context(t, testutil.WaitLong)

		listing, err := conn.LS(ctx, "", workspacesdk.LSRequest{})
		require.NoError(t, err)
		require.Equal(t, []string{"home", "coder", "cache"}, listing.AbsolutePath)
		require.Len(t, listing.Contents, 300_000)
		require.Equal(t, "f299999.txt", listing.Contents[299_999].Name)
		_, err = conn.ReadFileLines(ctx, "/file", 0, 0, workspacesdk.ReadFileLinesLimits{MaxResponseBytes: 16 << 20})
		require.NoError(t, err)
		tool, err := conn.CallMCPTool(ctx, workspacesdk.CallMCPToolRequest{ToolName: "large"})
		require.NoError(t, err)
		require.Len(t, tool.Content, 16_384)
		require.Equal(t, "last", tool.Content[16_383].Text)
	})

	t.Run("MCPResults", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		tool, err := conn.CallMCPTool(ctx, workspacesdk.CallMCPToolRequest{ToolName: "null-content", IncludeResult: true})
		require.NoError(t, err)
		require.Nil(t, tool.Content)
		require.True(t, tool.IsError)
		require.JSONEq(t, `{"content":[{"type":"text","text":"ok"}]}`, string(tool.Result))
		tool, err = conn.CallMCPTool(ctx, workspacesdk.CallMCPToolRequest{ToolName: "max-values", IncludeResult: true})
		require.NoError(t, err)
		require.NotEmpty(t, tool.Result)
		_, err = conn.CallMCPTool(ctx, workspacesdk.CallMCPToolRequest{ToolName: "too-many-values", IncludeResult: true})
		require.ErrorContains(t, err, fmt.Sprintf("exceeds %d JSON values", mcpMaxValues))
		tool, err = conn.CallMCPTool(ctx, workspacesdk.CallMCPToolRequest{ToolName: "deep", IncludeResult: true})
		require.NoError(t, err)
		require.NotEmpty(t, tool.Result)
		_, err = conn.CallMCPTool(ctx, workspacesdk.CallMCPToolRequest{ToolName: "deeper", IncludeResult: true})
		require.ErrorContains(t, err, fmt.Sprintf("exceeds JSON nesting depth %d", maxDepth))
	})

	t.Run("TypeBudgets", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := conn.ContextConfig(ctx)
		require.ErrorContains(t, err, "JSON array elements")
		_, err = conn.LS(ctx, "/deep", workspacesdk.LSRequest{})
		require.ErrorContains(t, err, fmt.Sprintf("exceeds JSON nesting depth %d", maxDepth))
		_, err = conn.ListeningPorts(ctx)
		require.ErrorContains(t, err, fmt.Sprintf("exceeds JSON nesting depth %d", maxDepth))
	})

	t.Run("ByteLimits", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		reader, _, err := conn.ReadFile(ctx, "/file", 0, 10)
		require.NoError(t, err)
		got, err := io.ReadAll(reader)
		require.NoError(t, reader.Close())
		require.ErrorContains(t, err, "workspace agent response exceeds 10 bytes")
		require.Len(t, got, 10)

		for _, tc := range []struct {
			name   string
			status int
			call   func() error
		}{
			{name: "ErrorStatus", status: http.StatusConflict, call: func() error {
				_, err := conn.ListContainers(ctx)
				return err
			}},
			{name: "UnexpectedSuccessStatus", status: http.StatusOK, call: func() error {
				return conn.DeleteDevcontainer(ctx, "id")
			}},
		} {
			err := tc.call()
			var sdkErr *codersdk.Error
			require.ErrorAs(t, err, &sdkErr, tc.name)
			require.Equal(t, tc.status, sdkErr.StatusCode(), tc.name)
			require.Contains(t, sdkErr.Detail, "workspace agent response exceeds 65536 bytes", tc.name)
		}
	})
}

// TestAgentConnAPIRequestsSendExtraHeaders verifies that headers set with
// SetExtraHeaders, such as the client_session_id baggage, reach agent HTTP API
// requests. Each API request builds its own HTTP client, so a transport wrapper
// on the caller's client does not apply; the extra headers are how the ID
// reaches the agent.
func TestAgentConnAPIRequestsSendExtraHeaders(t *testing.T) {
	t.Parallel()

	const baggage = "client_session_id=0123456789abcdef0123456789abcdef"
	ctx := testutil.Context(t, testutil.WaitLong)
	derpMap, _ := tailnettest.RunDERPAndSTUN(t)
	clientID := uuid.New()
	agentID := uuid.New()
	clientConn, _ := newTailnetConn(t, derpMap, clientID, "client")
	agentTailnetConn, agentIP := newTailnetConn(t, derpMap, agentID, "agent")
	stitchTailnet(t, map[uuid.UUID]*tailnet.Conn{
		clientID: clientConn,
		agentID:  agentTailnetConn,
	})

	// The handler records the header before it responds, so the value is
	// available once the client call returns.
	gotBaggage := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v0/listening-ports", func(w http.ResponseWriter, r *http.Request) {
		gotBaggage <- r.Header.Get("baggage")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ports":[]}`))
	})
	serveTailnetHTTP(t, agentTailnetConn, mux)

	conn := workspacesdk.NewAgentConn(clientConn, workspacesdk.AgentConnOptions{
		AgentID: agentID,
	})
	require.True(t, clientConn.AwaitReachable(ctx, agentIP))
	conn.SetExtraHeaders(http.Header{"baggage": []string{baggage}})

	_, err := conn.ListeningPorts(ctx)
	require.NoError(t, err)
	require.Equal(t, baggage, testutil.TryReceive(ctx, t, gotBaggage))
}

func TestAgentConnOpenPreviewOnOutdatedAgent(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	derpMap, _ := tailnettest.RunDERPAndSTUN(t)
	clientID := uuid.New()
	agentID := uuid.New()
	clientConn, _ := newTailnetConn(t, derpMap, clientID, "client")
	agentTailnetConn, agentIP := newTailnetConn(t, derpMap, agentID, "agent")
	stitchTailnet(t, map[uuid.UUID]*tailnet.Conn{
		clientID: clientConn,
		agentID:  agentTailnetConn,
	})
	serveTailnetHTTP(t, agentTailnetConn, http.NewServeMux())

	conn := workspacesdk.NewAgentConn(clientConn, workspacesdk.AgentConnOptions{
		AgentID: agentID,
	})
	require.True(t, clientConn.AwaitReachable(ctx, agentIP))

	_, err := conn.OpenPreview(ctx, workspacesdk.OpenPreviewRequest{Path: "/home/coder/page.html"})
	require.ErrorIs(t, err, workspacesdk.ErrPreviewsUnsupported)
}

func newTailnetConn(t *testing.T, derpMap *tailcfg.DERPMap, id uuid.UUID, name string) (*tailnet.Conn, netip.Addr) {
	t.Helper()

	addr := tailnet.TailscaleServicePrefix.AddrFromUUID(id)
	conn, err := tailnet.NewConn(&tailnet.Options{
		ID:        id,
		Addresses: []netip.Prefix{netip.PrefixFrom(addr, 128)},
		Logger:    testutil.Logger(t).Named(name),
		DERPMap:   derpMap,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, conn.Close())
	})

	return conn, addr
}

func serveTailnetHTTP(t *testing.T, conn *tailnet.Conn, handler http.Handler) {
	t.Helper()

	ln, err := conn.Listen("tcp", fmt.Sprintf(":%d", workspacesdk.AgentHTTPAPIServerPort))
	require.NoError(t, err)

	server := &http.Server{Handler: handler, ReadHeaderTimeout: testutil.WaitShort}
	t.Cleanup(func() {
		assert.NoError(t, server.Close())
		assert.NoError(t, ln.Close())
	})

	go func() {
		err := server.Serve(ln)
		if err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, http.ErrServerClosed) {
			assert.NoError(t, err)
		}
	}()
}

// stitchTailnet cross-programs every conn's node into every other conn, the
// N-peer analog of tailnet's stitch test helper, so the peers can reach each
// other without a coordinator.
func stitchTailnet(t *testing.T, conns map[uuid.UUID]*tailnet.Conn) {
	t.Helper()

	sendNode := func(srcID uuid.UUID, node *tailnet.Node) {
		protoNode, err := tailnet.NodeToProto(node)
		if !assert.NoError(t, err) {
			return
		}
		for dstID, dst := range conns {
			if dstID == srcID {
				continue
			}
			err = dst.UpdatePeers([]*proto.CoordinateResponse_PeerUpdate{{
				Id:   srcID[:],
				Node: protoNode,
				Kind: proto.CoordinateResponse_PeerUpdate_NODE,
			}})
			if err != nil && !errors.Is(err, tailnet.ErrConnClosed) {
				assert.NoError(t, err)
			}
		}
	}

	for srcID, src := range conns {
		src.SetNodeCallback(func(node *tailnet.Node) {
			sendNode(srcID, node)
		})
		if node := src.Node(); node != nil {
			sendNode(srcID, node)
		}
	}

	t.Cleanup(func() {
		for _, conn := range conns {
			conn.SetNodeCallback(nil)
		}
	})
}
