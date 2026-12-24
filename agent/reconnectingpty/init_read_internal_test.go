package reconnectingpty

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/agent/agentssh"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
)

// chunkedConn returns at most chunk bytes per Read, simulating a stream
// whose message arrives split across several reads.
type chunkedConn struct {
	net.Conn
	chunk int
}

func (c *chunkedConn) Read(p []byte) (int, error) {
	if len(p) > c.chunk {
		p = p[:c.chunk]
	}
	return c.Conn.Read(p)
}

// TestHandleConnReadsFragmentedInit verifies that the init message is read in
// full even when the connection delivers it in small fragments.
func TestHandleConnReadsFragmentedInit(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	logger := testutil.Logger(t)

	sshServer, err := agentssh.NewServer(
		ctx,
		logger,
		prometheus.NewRegistry(),
		afero.NewOsFs(),
		agentexec.DefaultExecer,
		nil,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sshServer.Close() })

	srv := NewServer(
		logger,
		sshServer,
		nil,
		prometheus.NewCounter(prometheus.CounterOpts{Name: "test_rpty_fragmented_conns"}),
		prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_rpty_fragmented_errs"}, []string{"type"}),
		0,
	)

	client, server := net.Pipe()
	defer client.Close()

	initBytes, err := json.Marshal(workspacesdk.AgentReconnectingPTYInit{
		ID:      uuid.New(),
		Height:  24,
		Width:   80,
		Command: "echo pty-ok; sleep 1 # " + strings.Repeat("x", 6000),
	})
	require.NoError(t, err)
	var lenBuf [2]byte
	binary.LittleEndian.PutUint16(lenBuf[:], uint16(len(initBytes))) //nolint:gosec // test payload < 64KiB

	go func() {
		_, _ = client.Write(append(lenBuf[:], initBytes...))
	}()

	done := make(chan struct{})
	var wg sync.WaitGroup
	go func() {
		defer close(done)
		_ = srv.handleConn(ctx, logger, &chunkedConn{Conn: server, chunk: 1024}, &wg)
		wg.Wait()
	}()

	var out bytes.Buffer
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_, _ = io.Copy(&out, client)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("handleConn did not return")
	}
	_ = client.Close()
	<-readDone
	require.Contains(t, out.String(), "pty-ok", "command from a fragmented init message was not run")
}
