package agentmcp

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/testutil"
)

// TestManager_HTTP2NoGoroutineLeak verifies that HTTP/2 MCP client connections
// do not leave http2 clientConn readLoop goroutines behind after Close, Reload
// replacement/removal, or ConnectFailure.
//
//nolint:paralleltest // mutates http.DefaultTransport and checks goroutines with goleak.VerifyNone
func TestManager_HTTP2NoGoroutineLeak(t *testing.T) {
	origTransport := http.DefaultTransport
	orig, ok := origTransport.(*http.Transport)
	require.True(t, ok, "expected *http.Transport, got %T", origTransport)

	testTransport := orig.Clone()
	testTransport.TLSClientConfig = &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // local httptest server
	}
	testTransport.ForceAttemptHTTP2 = true
	http.DefaultTransport = testTransport
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	type http2MCPServer struct {
		*httptest.Server
		h2Reqs    atomic.Int64
		nonH2Reqs atomic.Int64
	}

	newHTTP2MCPServer := func(t *testing.T, failConnect bool) *http2MCPServer {
		t.Helper()
		server := mcp.NewServer(&mcp.Implementation{Name: "fake-h2", Version: "1.0.0"}, nil)
		server.AddTool(&mcp.Tool{
			Name:        "echo",
			InputSchema: map[string]any{"type": "object"},
		}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		})
		handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
		s := &http2MCPServer{}
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ProtoMajor == 2 {
				s.h2Reqs.Add(1)
			} else {
				s.nonH2Reqs.Add(1)
			}
			if failConnect {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			handler.ServeHTTP(w, r)
		}))
		srv.EnableHTTP2 = true
		srv.StartTLS()
		t.Cleanup(srv.Close)
		s.Server = srv
		return s
	}

	requireUsedHTTP2 := func(t *testing.T, s *http2MCPServer) {
		t.Helper()
		require.Positive(t, s.h2Reqs.Load(), "expected HTTP/2 requests")
		require.Zero(t, s.nonH2Reqs.Load(), "expected all requests to use HTTP/2")
	}

	verifyNoClientLeak := func(t *testing.T, baseline goleak.Option) {
		t.Helper()
		opts := append([]goleak.Option{baseline}, testutil.GoleakOptions...)
		goleak.VerifyNone(t, opts...)
	}

	t.Run("Close", func(t *testing.T) {
		srv := newHTTP2MCPServer(t, false)
		baseline := goleak.IgnoreCurrent()

		ctx := testutil.Context(t, testutil.WaitLong)
		configPath := writeMCPConfig(t, t.TempDir(), map[string]mcpServerEntry{
			"h2": {
				Type:    "http",
				URL:     srv.URL,
				Headers: map[string]string{"X-Test": "1"},
			},
		})
		m := NewManager(ctx, slogtest.Make(t, nil), agentexec.DefaultExecer, nil, nil, nil, nil)
		require.NoError(t, m.Reload(ctx, []string{configPath}))
		require.Equal(t, []catalogTool{{server: "h2", tool: "echo"}}, m.connectedTools())
		requireUsedHTTP2(t, srv)

		require.NoError(t, m.Close())

		// Verify before srv.Close runs so the client cannot rely on the server
		// closing its connections to tear down HTTP/2 clientConn goroutines.
		verifyNoClientLeak(t, baseline)
	})

	t.Run("ReloadRemoveAndReplace", func(t *testing.T) {
		srv1 := newHTTP2MCPServer(t, false)
		srv2 := newHTTP2MCPServer(t, false)

		ctx := testutil.Context(t, testutil.WaitLong)
		dir := t.TempDir()
		configPath := writeMCPConfig(t, dir, map[string]mcpServerEntry{})
		m := NewManager(ctx, slogtest.Make(t, nil), agentexec.DefaultExecer, nil, nil, nil, nil)
		t.Cleanup(func() { _ = m.Close() })

		// Arm the config watcher before capturing baseline so the leak check
		// below isolates HTTP/2 connections while the Manager stays open.
		require.NoError(t, m.Reload(ctx, []string{configPath}))
		baseline := goleak.IgnoreCurrent()

		writeMCPConfig(t, dir, map[string]mcpServerEntry{
			"h2": {Type: "http", URL: srv1.URL},
		})
		require.NoError(t, m.Reload(ctx, []string{configPath}))
		require.Equal(t, []catalogTool{{server: "h2", tool: "echo"}}, m.connectedTools())
		requireUsedHTTP2(t, srv1)

		// Include a header so the file size differs from srv1's config and
		// SnapshotChanged detects the change even within one mtime tick.
		writeMCPConfig(t, dir, map[string]mcpServerEntry{
			"h2": {
				Type:    "http",
				URL:     srv2.URL,
				Headers: map[string]string{"X-Server": "srv2"},
			},
		})
		require.NoError(t, m.Reload(ctx, []string{configPath}))
		require.Equal(t, []catalogTool{{server: "h2", tool: "echo"}}, m.connectedTools())
		requireUsedHTTP2(t, srv2)

		writeMCPConfig(t, dir, map[string]mcpServerEntry{})
		require.NoError(t, m.Reload(ctx, []string{configPath}))
		require.Empty(t, m.connectedTools())

		// Verify while Manager is still open so no HTTP/2 connections remain
		// after replacing and removing servers.
		verifyNoClientLeak(t, baseline)

		require.NoError(t, m.Close())
	})

	t.Run("ConnectFailure", func(t *testing.T) {
		srv := newHTTP2MCPServer(t, true)

		ctx := testutil.Context(t, testutil.WaitLong)
		dir := t.TempDir()
		configPath := writeMCPConfig(t, dir, map[string]mcpServerEntry{})
		m := NewManager(ctx, slogtest.Make(t, nil), agentexec.DefaultExecer, nil, nil, nil, nil)
		t.Cleanup(func() { _ = m.Close() })

		// Arm the config watcher before capturing baseline.
		require.NoError(t, m.Reload(ctx, []string{configPath}))
		baseline := goleak.IgnoreCurrent()

		writeMCPConfig(t, dir, map[string]mcpServerEntry{
			"h2": {Type: "http", URL: srv.URL},
		})
		require.NoError(t, m.Reload(ctx, []string{configPath}))
		require.Empty(t, m.connectedTools())
		requireUsedHTTP2(t, srv)

		// Verify before m.Close() so a failed connect does not leak HTTP/2
		// clientConn goroutines.
		verifyNoClientLeak(t, baseline)
	})
}
