package workspacetraffic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/websocket"
)

const (
	// Set a timeout for graceful close of the connection.
	connCloseTimeout = 30 * time.Second
	// Set a timeout for the read to unblock after a force close. Closing the
	// connection unblocks a pending read, so this should never be hit unless
	// the underlying connection misbehaves.
	forceCloseReadTimeout = 5 * time.Second
	// Set a timeout for waiting for the connection to close.
	waitCloseTimeout = connCloseTimeout + forceCloseReadTimeout + 5*time.Second

	// In theory, we can send larger payloads to push bandwidth, but we need to
	// be careful not to send too much data at once or the server will close the
	// connection. We see this more readily as our JSON payloads approach 28KB.
	//
	// 	failed to write frame: WebSocket closed: received close frame: status = StatusMessageTooBig and reason = "read limited at 32769 bytes"
	//
	// Since we can't control fragmentation/buffer sizes, we keep it simple and
	// match the conservative payload size used by agent/reconnectingpty (1024).
	rptyJSONMaxDataSize = 1024
)

func connectRPTY(ctx context.Context, client *codersdk.Client, agentID, reconnect uuid.UUID, cmd string) (*countReadWriteCloser, error) {
	width, height := 80, 25
	conn, err := workspacesdk.New(client).AgentReconnectingPTY(ctx, workspacesdk.WorkspaceAgentReconnectingPTYOpts{
		AgentID:   agentID,
		Reconnect: reconnect,
		Width:     uint16(width),
		Height:    uint16(height),
		Command:   cmd,
	})
	if err != nil {
		return nil, xerrors.Errorf("connect pty: %w", err)
	}

	// Wrap the conn in a countReadWriteCloser so we can monitor bytes sent/rcvd.
	crw := countReadWriteCloser{rwc: newPTYConn(conn)}
	return &crw, nil
}

// errRPTYGracefulCloseTimeout indicates the server did not close the
// connection after Ctrl+C was sent and the connection was force closed
// instead. The connection is fully closed when this error is returned, so
// callers may treat it as a non-fatal warning.
var errRPTYGracefulCloseTimeout = xerrors.New("graceful close timed out, connection was force closed")

type rptyConn struct {
	conn io.ReadWriteCloser
	wenc *json.Encoder

	// Both timeouts default to the package constants and are overridden
	// only in tests.
	//
	// closeTimeout limits how long Close waits for the server to close the
	// connection after Ctrl+C is sent.
	closeTimeout time.Duration
	// forceCloseReadTimeout limits how long Close waits for the read to
	// unblock after the connection is force closed.
	forceCloseReadTimeout time.Duration

	readOnce sync.Once
	readErr  chan error

	closeStarted atomic.Bool
	mu           sync.Mutex // Serializes data and Ctrl+C writes.
}

// newPTYConn wraps conn for reconnecting PTY traffic. The caller must keep
// an active Read loop on the returned conn; Close waits for a read to
// observe the connection closing and will time out without one.
func newPTYConn(conn io.ReadWriteCloser) *rptyConn {
	rc := &rptyConn{
		conn:                  conn,
		wenc:                  json.NewEncoder(conn),
		closeTimeout:          connCloseTimeout,
		forceCloseReadTimeout: forceCloseReadTimeout,
		readErr:               make(chan error, 1),
	}
	return rc
}

func (c *rptyConn) Read(p []byte) (int, error) {
	n, err := c.conn.Read(p)
	if err != nil {
		c.readOnce.Do(func() {
			c.readErr <- err
			close(c.readErr)
		})
		return n, err
	}
	return n, nil
}

func (c *rptyConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closeStarted.Load() {
		return 0, io.EOF
	}

	return c.writeNoLock(p)
}

func (c *rptyConn) writeNoLock(p []byte) (n int, err error) {
	// If we try to send more than the max payload size, the server will close the connection.
	for len(p) > 0 {
		pp := p
		if len(pp) > rptyJSONMaxDataSize {
			pp = p[:rptyJSONMaxDataSize]
		}
		p = p[len(pp):]
		req := workspacesdk.ReconnectingPTYRequest{Data: string(pp)}
		if err := c.wenc.Encode(req); err != nil {
			return n, xerrors.Errorf("encode pty request: %w", err)
		}
		n += len(pp)
	}
	return n, nil
}

func (c *rptyConn) Close() (err error) {
	if !c.closeStarted.CompareAndSwap(false, true) {
		return nil
	}

	// The timer covers the Ctrl+C write too: a stalled connection blocks a
	// pending Write, which holds mu, and would block the Ctrl+C write.
	t := time.NewTimer(c.closeTimeout)
	defer t.Stop()

	// Send Ctrl+C to interrupt the command, giving the server a chance to
	// flush remaining output and close the connection gracefully. Holding
	// mu keeps later writes from interleaving with Ctrl+C.
	interrupted := make(chan error, 1)
	go func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, err := c.writeNoLock([]byte("\u0003"))
		interrupted <- err
	}()

	// Wait for the server to close the connection, which unblocks the read. If
	// the server doesn't close in time, force close the connection ourselves.
	for {
		select {
		case err = <-interrupted:
			if err == nil {
				interrupted = nil
				continue
			}
			// We couldn't interrupt the command, force close the connection
			// to unblock the read before returning.
			if cerr := c.forceClose(); cerr != nil {
				cerr = xerrors.Errorf("force close: %w", cerr)
				return errors.Join(xerrors.Errorf("write ctrl+c: %w", err), cerr)
			}
			return xerrors.Errorf("write ctrl+c: %w", err)
		case err = <-c.readErr:
			_ = c.conn.Close()
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case <-t.C:
			if err := c.forceClose(); err != nil {
				return xerrors.Errorf("force close: %w", err)
			}
			return errRPTYGracefulCloseTimeout
		}
	}
}

// forceClose closes the underlying connection and waits for the read to
// unblock. The read error is caused by the close, so it is expected and
// discarded. Returns an error if the read does not unblock within
// forceCloseReadTimeout, which also bounds a blocking close.
func (c *rptyConn) forceClose() error {
	// Start the timer before closing so a blocking close cannot extend the
	// total wait beyond forceCloseReadTimeout.
	t := time.NewTimer(c.forceCloseReadTimeout)
	defer t.Stop()
	_ = c.conn.Close()
	select {
	case <-c.readErr:
		return nil
	case <-t.C:
		return xerrors.New("timeout waiting for read to finish after close")
	}
}

//nolint:revive // Ignore requestPTY control flag.
func connectSSH(ctx context.Context, client *codersdk.Client, agentID uuid.UUID, cmd string, requestPTY bool, blockEndpoints bool) (rwc *countReadWriteCloser, err error) {
	var closers []func() error
	defer func() {
		if err != nil {
			// Reverse order, like defer.
			for i := len(closers) - 1; i >= 0; i-- {
				if err2 := closers[i](); err2 != nil {
					err = errors.Join(err, err2)
				}
			}
		}
	}()

	agentConn, err := workspacesdk.New(client).DialAgent(ctx, agentID, &workspacesdk.DialAgentOptions{
		BlockEndpoints: blockEndpoints,
	})
	if err != nil {
		return nil, xerrors.Errorf("dial workspace agent: %w", err)
	}
	closers = append(closers, agentConn.Close)

	sshClient, err := agentConn.SSHClient(ctx)
	if err != nil {
		return nil, xerrors.Errorf("get ssh client: %w", err)
	}
	closers = append(closers, sshClient.Close)

	sshSession, err := sshClient.NewSession()
	if err != nil {
		return nil, xerrors.Errorf("new ssh session: %w", err)
	}
	closers = append(closers, sshSession.Close)

	wrappedConn := &wrappedSSHConn{}

	// Do some plumbing to hook up the wrappedConn
	pr1, pw1 := io.Pipe()
	closers = append(closers, pr1.Close, pw1.Close)
	wrappedConn.stdout = pr1
	sshSession.Stdout = pw1

	pr2, pw2 := io.Pipe()
	closers = append(closers, pr2.Close, pw2.Close)
	sshSession.Stdin = pr2
	wrappedConn.stdin = pw2

	if requestPTY {
		err = sshSession.RequestPty("xterm", 25, 80, gossh.TerminalModes{})
		if err != nil {
			return nil, xerrors.Errorf("request pty: %w", err)
		}
	}
	err = sshSession.Start(cmd)
	if err != nil {
		return nil, xerrors.Errorf("shell: %w", err)
	}
	waitErr := make(chan error, 1)
	go func() {
		waitErr <- sshSession.Wait()
	}()

	closeFn := func() error {
		// Start by closing stdin so we stop writing to the ssh session.
		merr := pw2.Close()
		if err := sshSession.Signal(gossh.SIGHUP); err != nil {
			merr = errors.Join(merr, err)
		}
		select {
		case <-time.After(connCloseTimeout):
			merr = errors.Join(merr, xerrors.Errorf("timeout waiting for ssh session to close"))
		case err := <-waitErr:
			if err != nil {
				var exitErr *gossh.ExitError
				if xerrors.As(err, &exitErr) {
					// The exit status is 255 when the command is
					// interrupted by a signal. This is expected.
					if exitErr.ExitStatus() != 255 {
						// #nosec G115 - Safe conversion as SSH exit status is expected to be within int32 range (usually 0-255)
						merr = errors.Join(merr, xerrors.Errorf("ssh session exited with unexpected status: %d", int32(exitErr.ExitStatus())))
					}
				} else {
					merr = errors.Join(merr, err)
				}
			}
		}
		// Reverse order, like defer.
		for i := len(closers) - 1; i >= 0; i-- {
			if err := closers[i](); err != nil {
				if !errors.Is(err, io.EOF) {
					merr = errors.Join(merr, err)
				}
			}
		}
		return merr
	}
	wrappedConn.close = closeFn

	crw := &countReadWriteCloser{rwc: wrappedConn}

	return crw, nil
}

// wrappedSSHConn wraps an ssh.Session to implement io.ReadWriteCloser.
type wrappedSSHConn struct {
	stdout    io.Reader
	stdin     io.WriteCloser
	closeOnce sync.Once
	closeErr  error
	close     func() error
}

func (w *wrappedSSHConn) Close() error {
	w.closeOnce.Do(func() {
		w.closeErr = w.close()
	})
	return w.closeErr
}

func (w *wrappedSSHConn) Read(p []byte) (n int, err error) {
	return w.stdout.Read(p)
}

func (w *wrappedSSHConn) Write(p []byte) (n int, err error) {
	return w.stdin.Write(p)
}

// appClientConn dials the app at appURL. dashboardURL is the primary Coder
// access URL, which serves the sign-in redirects for unauthenticated app
// requests.
func appClientConn(ctx context.Context, client *codersdk.Client, appURL string, dashboardURL *url.URL) (*countReadWriteCloser, error) {
	// Stop at Coder's sign-in redirect for an unauthenticated request rather
	// than following it to the sign-in page, so the failure can be reported
	// as an auth failure. Other redirects keep the behavior of client.
	var redirectedToLogin bool
	httpClient := *client.HTTPClient
	next := httpClient.CheckRedirect
	httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if isLoginRedirect(req.URL, dashboardURL) {
			redirectedToLogin = true
			return http.ErrUseLastResponse
		}
		if next != nil {
			return next(req, via)
		}
		// Match the http.Client default for a nil CheckRedirect.
		if len(via) >= 10 {
			return xerrors.New("stopped after 10 redirects")
		}
		return nil
	}
	wsOptions := &websocket.DialOptions{
		HTTPClient: &httpClient,
	}
	client.SessionTokenProvider.SetDialOption(wsOptions)

	//nolint:bodyclose // The websocket conn manages the body.
	conn, res, err := websocket.Dial(ctx, appURL, wsOptions)
	if err != nil {
		if res != nil {
			err = &handshakeStatusError{
				statusCode:    res.StatusCode,
				loginRedirect: redirectedToLogin,
				err:           err,
			}
		}
		return nil, xerrors.Errorf("websocket dial: %w", err)
	}

	netConn := websocketNetConn(conn, websocket.MessageBinary)

	// Wrap the conn in a countReadWriteCloser so we can monitor bytes sent/rcvd.
	crw := &countReadWriteCloser{rwc: netConn}
	return crw, nil
}

// isLoginRedirect reports whether u is one of the sign-in redirects that
// coderd's app proxy sends for an unauthenticated request: the app auth
// endpoint, or the dashboard login page for path apps on the dashboard host.
func isLoginRedirect(u, dashboardURL *url.URL) bool {
	if u.Host != dashboardURL.Host {
		return false
	}
	return u.Path == "/api/v2/applications/auth-redirect" || u.Path == "/login"
}

// handshakeStatusError carries the HTTP status of a failed WebSocket
// handshake so connection failures can be classified by status.
type handshakeStatusError struct {
	statusCode int
	// loginRedirect is set when the handshake stopped at a Coder sign-in
	// redirect.
	loginRedirect bool
	err           error
}

func (e *handshakeStatusError) Error() string {
	if e.loginRedirect {
		return "redirected to Coder sign-in: " + e.err.Error()
	}
	return e.err.Error()
}

func (e *handshakeStatusError) Unwrap() error {
	return e.err
}

// wsNetConn wraps net.Conn created by websocket.NetConn(). Cancel func
// is called if a read or write error is encountered.
type wsNetConn struct {
	net.Conn

	writeMu sync.Mutex
	readMu  sync.Mutex

	cancel  context.CancelFunc
	closeMu sync.Mutex
	closed  bool
}

func (c *wsNetConn) Read(b []byte) (n int, err error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if c.isClosed() {
		return 0, io.EOF
	}
	n, err = c.Conn.Read(b)
	if err != nil {
		if c.isClosed() {
			return n, io.EOF
		}
		return n, err
	}
	return n, nil
}

func (c *wsNetConn) Write(b []byte) (n int, err error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed() {
		return 0, io.EOF
	}

	for len(b) > 0 {
		bb := b
		if len(bb) > rptyJSONMaxDataSize {
			bb = b[:rptyJSONMaxDataSize]
		}
		b = b[len(bb):]
		nn, err := c.Conn.Write(bb)
		n += nn
		if err != nil {
			if c.isClosed() {
				return n, io.EOF
			}
			return n, err
		}
	}
	return n, nil
}

func (c *wsNetConn) isClosed() bool {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	return c.closed
}

func (c *wsNetConn) Close() error {
	c.closeMu.Lock()
	closed := c.closed
	c.closed = true
	c.closeMu.Unlock()

	if closed {
		return nil
	}

	// Cancel before acquiring locks to speed up teardown.
	c.cancel()

	c.readMu.Lock()
	defer c.readMu.Unlock()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	_ = c.Conn.Close()
	return nil
}

func websocketNetConn(conn *websocket.Conn, msgType websocket.MessageType) net.Conn {
	// Since `websocket.NetConn` binds to a context for the lifetime of the
	// connection, we need to create a new context that can be canceled when
	// the connection is closed.
	ctx, cancel := context.WithCancel(context.Background())
	nc := websocket.NetConn(ctx, conn, msgType)
	return &wsNetConn{cancel: cancel, Conn: nc}
}
