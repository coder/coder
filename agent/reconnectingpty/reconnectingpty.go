package reconnectingpty

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/pty"
)

const (
	// attachTimeout is the initial timeout for attaching and will probably be far
	// shorter than the reconnect timeout in most cases; in tests it might be
	// longer.  It should be at least long enough for the first screen attach to be
	// able to start up the daemon and for the buffered pty to start.
	attachTimeout = 30 * time.Second

	// defaultTimeout is how long a reconnecting pty stays up without any
	// attached connections, and how long a finished session is retained.
	defaultTimeout = 5 * time.Minute

	// exitWaitTimeout bounds how long to wait for the process to report its
	// exit status once its output has ended.
	exitWaitTimeout = 5 * time.Second

	// xterm256Color is the terminal type exposed to commands running in the web
	// terminal.
	xterm256Color = "xterm-256color"
)

// ExitError is the close reason of a reconnecting pty whose process exited on
// its own, as opposed to being closed by a timeout or agent shutdown. A
// finished session never starts a new process; connections to it replay any
// retained output and then close.
type ExitError struct {
	// ExitCode is nil when the exit code is unknown, for example with the
	// screen backend.
	ExitCode *int
}

func (e *ExitError) Error() string {
	if e.ExitCode == nil {
		return "process exited"
	}
	return fmt.Sprintf("process exited with code %d", *e.ExitCode)
}

// isExitError reports whether err is or wraps an *ExitError.
func isExitError(err error) bool {
	var exitErr *ExitError
	return errors.As(err, &exitErr)
}

// waitForExit waits a bounded amount of time for process to exit and returns
// the resulting ExitError, or nil if it is still running.
func waitForExit(process pty.Process) *ExitError {
	done := make(chan error, 1)
	go func() {
		done <- process.Wait()
	}()
	timer := time.NewTimer(exitWaitTimeout)
	defer timer.Stop()
	select {
	case err := <-done:
		if err == nil {
			code := 0
			return &ExitError{ExitCode: &code}
		}
		var exitErr *exec.ExitError
		// A negative code means the process was killed by a signal.
		if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
			code := exitErr.ExitCode()
			return &ExitError{ExitCode: &code}
		}
		return &ExitError{}
	case <-timer.C:
		return nil
	}
}

// withTerminalEnv returns env with the terminal type and UTF-8 character locale expected by the web terminal.
func withTerminalEnv(env []string) []string {
	next := make([]string, 0, len(env)+2)
	next = append(next, env...)
	next = append(next, "TERM="+xterm256Color)
	// Some terminal applications use the process locale for glyph width and
	// replacement behavior. Set only LC_CTYPE so other locale categories keep
	// the user's settings. Preserve non-empty LC_ALL because it has higher
	// precedence than LC_CTYPE.
	if runtime.GOOS != "windows" && !effectiveLocaleIsUTF8(next) && !hasNonEmptyEnv(next, "LC_ALL") {
		next = append(next, "LC_CTYPE="+terminalUTF8Locale())
	}
	return next
}

// terminalUTF8Locale returns a widely available UTF-8 character locale for the host OS.
func terminalUTF8Locale() string {
	if runtime.GOOS == "darwin" {
		return "UTF-8"
	}
	return "C.UTF-8"
}

// effectiveLocaleIsUTF8 reports whether the locale precedence chain resolves to UTF-8.
func effectiveLocaleIsUTF8(env []string) bool {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		value, ok := envValue(env, name)
		if !ok || value == "" {
			continue
		}
		return localeIsUTF8(value)
	}
	return false
}

func localeIsUTF8(locale string) bool {
	lower := strings.ToLower(locale)
	return strings.Contains(lower, "utf-8") || strings.Contains(lower, "utf8")
}

func hasNonEmptyEnv(env []string, name string) bool {
	value, ok := envValue(env, name)
	return ok && value != ""
}

// envValue returns the effective value for name using the last assignment.
func envValue(env []string, name string) (string, bool) {
	prefix := name + "="
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], prefix); ok {
			return value, true
		}
	}
	return "", false
}

// Options allows configuring the reconnecting pty.
type Options struct {
	// Timeout describes how long to keep the pty alive without any connections.
	// Once elapsed the pty will be killed.
	Timeout time.Duration
	// Metrics tracks various error counters.
	Metrics *prometheus.CounterVec
	// BackendType specifies the ReconnectingPTY backend to use.
	BackendType string
}

// ReconnectingPTY is a pty that can be reconnected within a timeout and to
// simultaneous connections.  The reconnecting pty can be backed by screen if
// installed or a (buggy) buffer replay fallback.
type ReconnectingPTY interface {
	// Attach pipes the connection and pty, spawning it if necessary, replays
	// history, then blocks until EOF, an error, or the context's end.  The
	// connection is expected to send JSON-encoded messages and accept raw output
	// from the ptty.  If the context ends or the process dies the connection will
	// be detached.
	Attach(ctx context.Context, connID string, conn net.Conn, height, width uint16, logger slog.Logger) error
	// Wait waits for the reconnecting pty to finish shutting down and returns the
	// reason it closed, which is an *ExitError if the process exited on its own.
	// The underlying process might still be exiting.
	Wait() error
	// Close kills the reconnecting pty process.
	Close(err error)
	// ExitError returns why the process exited on its own, or nil if it is
	// still running or was closed for another reason.
	ExitError() *ExitError
}

// New sets up a new reconnecting pty that wraps the provided command.  Any
// errors with starting are returned on Attach().  The reconnecting pty will
// close itself (and all connections to it) if nothing is attached for the
// duration of the timeout, if the context ends, or the process exits.
func New(ctx context.Context, logger slog.Logger, execer agentexec.Execer, cmd *pty.Cmd, options *Options) ReconnectingPTY {
	if options.Timeout == 0 {
		options.Timeout = defaultTimeout
	}
	// Screen seems flaky on Darwin.  Locally the tests pass 100% of the time (100
	// runs) but in CI screen often incorrectly claims the session name does not
	// exist even though screen -list shows it.  For now, restrict screen to
	// Linux.
	autoBackendType := "buffered"
	if runtime.GOOS == "linux" {
		_, err := exec.LookPath("screen")
		if err == nil {
			autoBackendType = "screen"
		}
	}
	var backendType string
	switch options.BackendType {
	case "":
		backendType = autoBackendType
	default:
		backendType = options.BackendType
	}

	logger.Info(ctx, "start reconnecting pty", slog.F("backend_type", backendType))

	switch backendType {
	case "screen":
		return newScreen(ctx, logger, execer, cmd, options)
	default:
		return newBuffered(ctx, logger, execer, cmd, options)
	}
}

// heartbeat resets timer before timeout elapses and blocks until ctx ends.
func heartbeat(ctx context.Context, timer *time.Timer, timeout time.Duration) {
	// Reset now in case it is near the end.
	timer.Reset(timeout)

	// Reset when the context ends to ensure the pty stays up for the full
	// timeout.
	defer timer.Reset(timeout)

	heartbeat := time.NewTicker(timeout / 2)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			timer.Reset(timeout)
		}
	}
}

// State represents the current state of the reconnecting pty.  States are
// sequential and will only move forward.
type State int

const (
	// StateStarting is the default/start state.  Attaching will block until the
	// reconnecting pty becomes ready.
	StateStarting = iota
	// StateReady means the reconnecting pty is ready to be attached.
	StateReady
	// StateClosing means the reconnecting pty has begun closing.  The underlying
	// process may still be exiting.  Attaching will result in an error.
	StateClosing
	// StateDone means the reconnecting pty has completely shut down and the
	// process has exited.  Attaching will result in an error.
	StateDone
)

// ptyState is a helper for tracking the reconnecting PTY's state.
type ptyState struct {
	// cond broadcasts state changes and any accompanying errors.
	cond *sync.Cond
	// error describes the error that caused the state change, if there was one.
	// It is not safe to access outside of cond.L.
	error error
	// state holds the current reconnecting pty state.  It is not safe to access
	// this outside of cond.L.
	state State
}

func newState() *ptyState {
	return &ptyState{
		cond:  sync.NewCond(&sync.Mutex{}),
		state: StateStarting,
	}
}

// setState sets and broadcasts the provided state if it is greater than the
// current state and the error if one has not already been set.
func (s *ptyState) setState(state State, err error) {
	s.cond.L.Lock()
	defer s.cond.L.Unlock()
	// Cannot regress states.  For example, trying to close after the process is
	// done should leave us in the done state and not the closing state.
	if state <= s.state {
		return
	}
	s.error = err
	s.state = state
	s.cond.Broadcast()
}

// exitError returns the reason the process exited on its own, if it did.
func (s *ptyState) exitError() *ExitError {
	s.cond.L.Lock()
	defer s.cond.L.Unlock()
	exitErr, _ := errors.AsType[*ExitError](s.error)
	return exitErr
}

// waitForState blocks until the state or a greater one is reached.
func (s *ptyState) waitForState(state State) (State, error) {
	s.cond.L.Lock()
	defer s.cond.L.Unlock()
	for state > s.state {
		s.cond.Wait()
	}
	return s.state, s.error
}

// waitForStateOrContext blocks until the state or a greater one is reached or
// the provided context ends.
func (s *ptyState) waitForStateOrContext(ctx context.Context, state State) (State, error) {
	s.cond.L.Lock()
	defer s.cond.L.Unlock()

	stop := context.AfterFunc(ctx, func() {
		s.cond.L.Lock()
		s.cond.Broadcast()
		s.cond.L.Unlock()
	})
	defer stop()

	for ctx.Err() == nil && state > s.state {
		s.cond.Wait()
	}
	if ctx.Err() != nil {
		return s.state, ctx.Err()
	}
	return s.state, s.error
}

// readConnLoop reads messages from conn and writes to ptty as needed.  Blocks
// until EOF or an error writing to ptty or reading from conn.
func readConnLoop(ctx context.Context, conn net.Conn, ptty pty.PTYCmd, metrics *prometheus.CounterVec, logger slog.Logger) {
	decoder := json.NewDecoder(conn)
	started := time.Now()
	lastInput := started
	var messages int64
	for {
		var req workspacesdk.ReconnectingPTYRequest
		err := decoder.Decode(&req)
		if xerrors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			// gonet wraps the TCP timeout as a plain string in net.OpError,
			// so Timeout alone misses the agent's userspace TCP stack.
			kind := "read_error"
			if op, ok := errors.AsType[*net.OpError](err); ok && (op.Timeout() || op.Err.Error() == "operation timed out") {
				kind = "read_timeout"
			}
			if metrics != nil {
				metrics.WithLabelValues(kind).Inc()
			}
			now := time.Now()
			logger.Warn(ctx, "reconnecting pty failed with read error", slog.Error(err),
				slog.F("error_type", kind), slog.F("messages", messages),
				slog.F("attached_ms", now.Sub(started).Milliseconds()),
				slog.F("input_gap_ms", now.Sub(lastInput).Milliseconds()))
			return
		}
		messages++
		lastInput = time.Now()
		_, err = ptty.InputWriter().Write([]byte(req.Data))
		if err != nil {
			logger.Warn(ctx, "reconnecting pty failed with write error", slog.Error(err))
			metrics.WithLabelValues("input_writer").Add(1)
			return
		}
		// Check if a resize needs to happen!
		if req.Height == 0 || req.Width == 0 {
			continue
		}
		err = ptty.Resize(req.Height, req.Width)
		if err != nil {
			// We can continue after this, it's not fatal!
			logger.Warn(ctx, "reconnecting pty resize failed, but will continue", slog.Error(err))
			metrics.WithLabelValues("resize").Add(1)
		}
	}
}
