package reconnectingpty

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"golang.org/x/xerrors"
	"tailscale.com/net/packet"
	"tailscale.com/wgengine/capture"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/agent/agentssh"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.GoleakOptions...)
}

type failedReadConn struct {
	net.Conn
	err error
}

func (c failedReadConn) Read([]byte) (int, error) { return 0, c.err }

func TestReadConnLoopTimeout(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		err             error
		timeouts, other float64
	}{
		{"EOF", io.EOF, 0, 0},
		{"Deadline", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, 1, 0},
		{"Gonet", &net.OpError{Op: "read", Net: "tcp", Err: xerrors.New("operation timed out")}, 1, 0},
		{"Reset", &net.OpError{Op: "read", Err: xerrors.New("connection reset")}, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			metrics := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_pty_errors"}, []string{"error_type"})
			readConnLoop(t.Context(), failedReadConn{err: tc.err}, nil, metrics, slog.Make())
			require.Equal(t, tc.timeouts, promtest.ToFloat64(metrics.WithLabelValues("read_timeout")))
			require.Equal(t, tc.other, promtest.ToFloat64(metrics.WithLabelValues("read_error")))
		})
	}
}

func TestPTYTCPDiagnostics(t *testing.T) {
	t.Parallel()

	// An upgraded PTY uses port 4. Flowing input can carry duplicate ACKs
	// while the agent retransmits the same unacknowledged output.
	key := socketPair{netip.MustParseAddrPort("[fd00::1]:4"), netip.MustParseAddrPort("[fd00::2]:12345")}
	var d tcpDiagnostics
	var f tcpFlow
	d.flows.Store(key, &f)
	start := time.Now()
	observe := func(path capture.Path, seq, ack uint32, size uint16, at time.Duration) {
		p := make([]byte, 60+int(size))
		p[0], p[6], p[52], p[53] = 0x60, 6, 5<<4, 0x10
		binary.BigEndian.PutUint16(p[4:], 20+size)
		src, dst := key.local, key.remote
		if path == capture.FromPeer {
			src, dst = dst, src
		}
		copy(p[8:], src.Addr().AsSlice())
		copy(p[24:], dst.Addr().AsSlice())
		binary.BigEndian.PutUint16(p[40:], src.Port())
		binary.BigEndian.PutUint16(p[42:], dst.Port())
		binary.BigEndian.PutUint32(p[44:], seq)
		binary.BigEndian.PutUint32(p[48:], ack)
		d.observe(path, start.Add(at), p, packet.CaptureMeta{})
	}
	f.sample(start, "direct")
	f.endpoints(start, []string{"a", "b"})
	f.endpoints(start.Add(time.Second), []string{"b", "a"})
	f.endpoints(start.Add(2*time.Second), []string{"b"})
	observe(capture.SynthesizedToPeer, 0xfffffff0, 0, 32, 0)
	observe(capture.FromPeer, 10, 0xfffffff8, 10, time.Second)
	observe(capture.SynthesizedToPeer, 0xfffffff8, 0, 24, 2*time.Second)
	f.sample(start.Add(2500*time.Millisecond), "relay_or_mixed")
	observe(capture.FromPeer, 20, 0xfffffff8, 10, 3*time.Second)
	fields := map[string]any{}
	for _, field := range f.fields(start.Add(4 * time.Second)) {
		fields[field.Name] = field.Value
	}
	require.Equal(t, int64(24), fields["unacked_bytes"])
	require.Equal(t, 1, fields["tx_overlap_segments"])
	require.Equal(t, int64(3000), fields["ack_progress_ms_ago"])
	require.Equal(t, int64(1000), fields["ack_seen_ms_ago"])
	require.Equal(t, 1, fields["endpoint_removals"])
	require.Equal(t, int64(2000), fields["endpoint_removal_ms_ago"])
	require.Equal(t, "direct", fields["previous_route"])
	require.Equal(t, int64(1500), fields["route_change_ms_ago"])
}

func TestWithTerminalEnv(t *testing.T) {
	t.Parallel()

	defaultLocale := "C.UTF-8"
	if runtime.GOOS == "darwin" {
		defaultLocale = "UTF-8"
	}

	tests := []struct {
		name           string
		env            []string
		wantLCCTYPE    string
		wantLCCTYPESet bool
	}{
		{
			name:           "adds locale when missing",
			env:            []string{"PATH=/bin"},
			wantLCCTYPE:    defaultLocale,
			wantLCCTYPESet: true,
		},
		{
			name:           "adds locale when lang is not utf8",
			env:            []string{"LANG=C"},
			wantLCCTYPE:    defaultLocale,
			wantLCCTYPESet: true,
		},
		{
			name: "keeps utf8 lang",
			env:  []string{"LANG=C.UTF-8"},
		},
		{
			name: "keeps unhyphenated utf8 lang",
			env:  []string{"LANG=C.UTF8"},
		},
		{
			name:           "keeps utf8 ctype",
			env:            []string{"LC_CTYPE=C.UTF-8"},
			wantLCCTYPE:    "C.UTF-8",
			wantLCCTYPESet: true,
		},
		{
			name:           "overrides non utf8 ctype",
			env:            []string{"LANG=C.UTF-8", "LC_CTYPE=C"},
			wantLCCTYPE:    defaultLocale,
			wantLCCTYPESet: true,
		},
		{
			name: "keeps utf8 lc all",
			env:  []string{"LC_ALL=C.UTF-8"},
		},
		{
			name: "preserves non empty lc all",
			env:  []string{"LC_ALL=C"},
		},
		{
			name:           "ignores empty lc all",
			env:            []string{"LC_ALL="},
			wantLCCTYPE:    defaultLocale,
			wantLCCTYPESet: true,
		},
		{
			name: "continues after empty lc all",
			env:  []string{"LC_ALL=", "LANG=C.UTF-8"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := withTerminalEnv(tt.env)
			term, ok := envValue(got, "TERM")
			require.True(t, ok)
			require.Equal(t, xterm256Color, term)

			wantLCCTYPE := tt.wantLCCTYPE
			wantLCCTYPESet := tt.wantLCCTYPESet
			if runtime.GOOS == "windows" {
				wantLCCTYPE, wantLCCTYPESet = envValue(tt.env, "LC_CTYPE")
			}

			locale, ok := envValue(got, "LC_CTYPE")
			require.Equal(t, wantLCCTYPESet, ok)
			if wantLCCTYPESet {
				require.Equal(t, wantLCCTYPE, locale)
			}
		})
	}
}

func TestScreenReconnectingPTY_DeletedWorkDirAndShutdown(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skipf("`screen` is not supported on %s", runtime.GOOS)
	}
	if _, err := exec.LookPath("screen"); err != nil {
		t.Skip("`screen` not found")
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	logger := testutil.Logger(t)
	workDir := t.TempDir()

	sshServer, err := agentssh.NewServer(
		ctx,
		logger,
		prometheus.NewRegistry(),
		afero.NewOsFs(),
		agentexec.DefaultExecer,
		&agentssh.Config{
			WorkingDirectory: func() string { return workDir },
		},
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sshServer.Close() })

	srv := NewServer(
		logger,
		sshServer,
		nil,
		prometheus.NewCounter(prometheus.CounterOpts{Name: "test_rpty_conns"}),
		prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_rpty_errs"}, []string{"type"}),
		0,
	)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	serveCtx, serveCancel := context.WithCancel(ctx)
	hardCtx, hardCancel := context.WithCancel(ctx)
	defer hardCancel()

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(serveCtx, hardCtx, ln)
	}()
	t.Cleanup(func() {
		serveCancel()
		hardCancel()
		_ = ln.Close()
		select {
		case <-serveDone:
		case <-ctx.Done():
		}
	})

	dialPTY := func(id uuid.UUID, command string) net.Conn {
		t.Helper()
		conn, err := net.Dial("tcp", ln.Addr().String())
		require.NoError(t, err)
		initBytes, err := json.Marshal(workspacesdk.AgentReconnectingPTYInit{
			ID:          id,
			Height:      24,
			Width:       80,
			Command:     command,
			BackendType: "screen",
		})
		require.NoError(t, err)
		var lenBuf [2]byte
		binary.LittleEndian.PutUint16(lenBuf[:], uint16(len(initBytes))) //nolint:gosec // test payload < 64KiB
		_, err = conn.Write(append(lenBuf[:], initBytes...))
		require.NoError(t, err)
		return conn
	}

	id := uuid.New()
	conn1 := dialPTY(id, "echo READY; exec sleep 300")
	tr1 := testutil.NewTerminalReader(t, conn1)
	require.NoError(t, tr1.ReadUntil(ctx, func(line string) bool {
		return strings.Contains(line, "READY")
	}))

	// Delete the session's initial working directory while the screen session is
	// still alive.
	require.NoError(t, os.RemoveAll(workDir))
	require.NoError(t, conn1.Close())

	entry, ok := srv.sessions.Load(id)
	require.True(t, ok)
	rpty, ok := entry.(*screenReconnectingPTY)
	require.True(t, ok)
	require.Equal(t, workDir, rpty.command.Dir)
	require.True(t, rpty.sessionExists(ctx), "live screen session should remain detectable after workDir removal")

	conn2 := dialPTY(id, "echo READY; exec sleep 300")
	defer conn2.Close()
	tr2 := testutil.NewTerminalReader(t, conn2)
	require.NoError(t, tr2.ReadUntil(ctx, func(line string) bool {
		return strings.Contains(line, "READY")
	}))

	// Detach conn2 so shutdown has no attached connection waiting on the PTY.
	require.NoError(t, conn2.Close())
	require.Eventually(t, func() bool {
		return srv.ConnCount() == 0
	}, testutil.WaitShort, testutil.IntervalFast)

	serveCancel()
	_ = ln.Close()
	select {
	case <-serveDone:
	case <-ctx.Done():
		t.Fatal("Serve did not return after shutdown")
	}

	rpty.state.cond.L.Lock()
	finalState := rpty.state.state
	rpty.state.cond.L.Unlock()
	require.Equal(t, State(StateDone), finalState)
	require.Eventually(t, func() bool {
		return !rpty.sessionExists(ctx)
	}, testutil.WaitShort, testutil.IntervalFast, "screen session should terminate after quit")
}
