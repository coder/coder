// Package agentssh_test provides tests for basic functionality of the agentssh
// package, more test coverage can be found in the `agent` and `cli` package(s).
package agentssh_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"golang.org/x/crypto/ssh"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/agent/agentssh"
	"github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/coder/v2/testutil/expecter"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.GoleakOptions...)
}

type testConnectionReporter struct {
	mu          sync.Mutex
	connects    []proto.ConnectEvent
	disconnects []proto.DisconnectEvent
}

func (r *testConnectionReporter) Connect(connectEvent proto.ConnectEvent) proto.DisconnectionReporter {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connects = append(r.connects, connectEvent)
	return &testDisconnectionReporter{
		callback: func(disconnectEvent proto.DisconnectEvent) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.disconnects = append(r.disconnects, disconnectEvent)
		},
	}
}

type testDisconnectionReporter struct {
	callback func(proto.DisconnectEvent)
}

func (r *testDisconnectionReporter) Disconnect(disconnectEvent proto.DisconnectEvent) {
	r.callback(disconnectEvent)
}

func TestNewServer_ServeClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		clientSessionID string
	}{
		{
			name: "NoClientSessionID",
		},
		{
			name:            "WithClientSessionID",
			clientSessionID: "0123456789abcdef0123456789abcdef",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var (
				ctx    = context.Background()
				logger = testutil.Logger(t)
			)

			reporter := &testConnectionReporter{}

			s, err := agentssh.NewServer(ctx, logger,
				prometheus.NewRegistry(),
				afero.NewMemMapFs(),
				agentexec.DefaultExecer,
				&agentssh.Config{
					ConnectionReporter: reporter,
				},
			)
			require.NoError(t, err)
			defer s.Close()
			err = s.UpdateHostSigner(42)
			assert.NoError(t, err)

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)

			if tc.clientSessionID != "" {
				ln = &wrappedListener{
					ln,
					tc.clientSessionID,
				}
			}

			done := make(chan struct{})
			go func() {
				defer close(done)
				err := s.Serve(ln)
				assert.Error(t, err) // Server is closed.
			}()

			c := sshClient(t, ln.Addr().String())

			var b bytes.Buffer
			sess, err := c.NewSession()
			require.NoError(t, err)
			sess.Stdout = &b
			err = sess.Start("echo hello")
			require.NoError(t, err)

			err = sess.Wait()
			require.NoError(t, err)
			require.Eventually(t, func() bool { return len(s.SessionCounts()) == 0 }, testutil.WaitShort, testutil.IntervalFast)

			require.Equal(t, "hello", strings.TrimSpace(b.String()))

			err = s.Close()
			require.NoError(t, err)
			<-done

			// The server will not close until the disconnect has been reported, so
			// these reports should be populated and safe to access now.
			require.Len(t, reporter.connects, 1)
			require.Len(t, reporter.disconnects, 1)
			// We only need to check the connect report's client session ID;
			// disconnect inherit the connect report's ID via the closure, so they
			// will always be the same.
			require.Equal(t, tc.clientSessionID, reporter.connects[0].ClientSessionID, "connect client session id")
		})
	}
}

// wrappedListener wraps a net.Listener to augment all connections with the
// provided client session ID.
type wrappedListener struct {
	net.Listener
	clientSessionID string
}

type wrappedConn struct {
	net.Conn
	clientSessionID string
}

func (w wrappedConn) ClientSessionID() string { return w.clientSessionID }

func (ln *wrappedListener) Accept() (net.Conn, error) {
	conn, err := ln.Listener.Accept()
	return wrappedConn{
		Conn:            conn,
		clientSessionID: ln.clientSessionID,
	}, err
}

func TestNewServer_ExecuteShebang(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("bash doesn't exist on Windows")
	}

	ctx := context.Background()
	logger := testutil.Logger(t)
	s, err := agentssh.NewServer(ctx, logger, prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = s.Close()
	})

	t.Run("Basic", func(t *testing.T) {
		t.Parallel()
		cmd, err := s.CreateCommand(ctx, `#!/bin/bash
		echo test`, nil, nil)
		require.NoError(t, err)
		output, err := cmd.AsExec().CombinedOutput()
		require.NoError(t, err)
		require.Equal(t, "test\n", string(output))
	})
	t.Run("Args", func(t *testing.T) {
		t.Parallel()
		cmd, err := s.CreateCommand(ctx, `#!/usr/bin/env bash
		echo test`, nil, nil)
		require.NoError(t, err)
		output, err := cmd.AsExec().CombinedOutput()
		require.NoError(t, err)
		require.Equal(t, "test\n", string(output))
	})
	t.Run("CustomEnvInfoer", func(t *testing.T) {
		t.Parallel()
		ei := &fakeEnvInfoer{
			CurrentUserFn: func() (u *user.User, err error) {
				return nil, assert.AnError
			},
		}
		_, err := s.CreateCommand(ctx, `whatever`, nil, ei)
		require.ErrorIs(t, err, assert.AnError)
	})
	t.Run("ServerConfigEnvInfoerDefault", func(t *testing.T) {
		t.Parallel()
		ei := &fakeEnvInfoer{
			CurrentUserFn: func() (u *user.User, err error) {
				return nil, assert.AnError
			},
		}
		srv, err := agentssh.NewServer(ctx, logger, prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, &agentssh.Config{
			EnvInfo: ei,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		_, _, _, err = srv.CommandEnv(nil, nil)
		require.ErrorIs(t, err, assert.AnError)

		_, err = srv.CreateCommand(ctx, `whatever`, nil, nil)
		require.ErrorIs(t, err, assert.AnError)
	})
}

type fakeEnvInfoer struct {
	CurrentUserFn func() (*user.User, error)
	EnvironFn     func() []string
	UserHomeDirFn func() (string, error)
	UserShellFn   func(string) (string, error)
}

func (f *fakeEnvInfoer) User() (u *user.User, err error) {
	return f.CurrentUserFn()
}

func (f *fakeEnvInfoer) Environ() []string {
	return f.EnvironFn()
}

func (f *fakeEnvInfoer) HomeDir() (string, error) {
	return f.UserHomeDirFn()
}

func (f *fakeEnvInfoer) Shell(u string) (string, error) {
	return f.UserShellFn(u)
}

func (*fakeEnvInfoer) ModifyCommand(cmd string, args ...string) (string, []string) {
	return cmd, args
}

func TestNewServer_CloseActiveConnections(t *testing.T) {
	t.Parallel()

	prepare := func(ctx context.Context, t *testing.T) (*agentssh.Server, func()) {
		t.Helper()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug)
		s, err := agentssh.NewServer(ctx, logger, prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, nil)
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = s.Close()
		})
		err = s.UpdateHostSigner(42)
		assert.NoError(t, err)

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		waitConns := make([]chan struct{}, 4)

		var wg sync.WaitGroup
		wg.Add(1 + len(waitConns))

		go func() {
			defer wg.Done()
			err := s.Serve(ln)
			assert.Error(t, err) // Server is closed.
		}()

		for i := 0; i < len(waitConns); i++ {
			waitConns[i] = make(chan struct{})
			go func(ch chan struct{}) {
				defer wg.Done()
				c := sshClient(t, ln.Addr().String())
				sess, err := c.NewSession()
				assert.NoError(t, err)
				stdout := expecter.NewAttachedToSSHSession(t, sess)
				stdout.Rename(fmt.Sprintf("sess%d", i))

				// Every other session will request a PTY.
				if i%2 == 0 {
					err = sess.RequestPty("xterm", 80, 80, nil)
					assert.NoError(t, err)
				}
				// The 60 seconds here is intended to be longer than the
				// test. The shutdown should propagate.
				if runtime.GOOS == "windows" {
					// Best effort to at least partially test this in Windows.
					err = sess.Start("echo start\"ed\" && sleep 60")
				} else {
					err = sess.Start("/bin/bash -c 'trap \"sleep 60\" SIGTERM; echo start\"ed\"; sleep 60'")
				}
				assert.NoError(t, err)

				// Allow the session to settle (i.e. reach echo).
				stdout.ExpectMatch(ctx, "started")
				// Sleep a bit to ensure the sleep has started.
				time.Sleep(testutil.IntervalMedium)

				close(ch)

				err = sess.Wait()
				assert.Error(t, err)
			}(waitConns[i])
		}

		for _, ch := range waitConns {
			select {
			case <-ctx.Done():
				t.Fatal("timeout")
			case <-ch:
			}
		}

		return s, wg.Wait
	}

	t.Run("Close", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		s, wait := prepare(ctx, t)
		err := s.Close()
		require.NoError(t, err)
		wait()
	})

	t.Run("Shutdown", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		s, wait := prepare(ctx, t)
		err := s.Shutdown(ctx)
		require.NoError(t, err)
		wait()
	})

	t.Run("Shutdown Early", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		s, wait := prepare(ctx, t)
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		err := s.Shutdown(ctx)
		require.ErrorIs(t, err, context.Canceled)
		wait()
	})
}

func TestNewServer_Signal(t *testing.T) {
	t.Parallel()

	t.Run("Stdout", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		logger := testutil.Logger(t)
		s, err := agentssh.NewServer(ctx, logger, prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, nil)
		require.NoError(t, err)
		defer s.Close()
		err = s.UpdateHostSigner(42)
		assert.NoError(t, err)

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		done := make(chan struct{})
		go func() {
			defer close(done)
			err := s.Serve(ln)
			assert.Error(t, err) // Server is closed.
		}()
		defer func() {
			err := s.Close()
			require.NoError(t, err)
			<-done
		}()

		c := sshClient(t, ln.Addr().String())

		sess, err := c.NewSession()
		require.NoError(t, err)
		r, err := sess.StdoutPipe()
		require.NoError(t, err)

		// Perform multiple sleeps since the interrupt signal doesn't propagate to
		// the process group, this lets us exit early.
		sleeps := strings.Repeat("sleep 1 && ", int(testutil.WaitMedium.Seconds()))
		err = sess.Start(fmt.Sprintf("echo hello && %s echo bye", sleeps))
		require.NoError(t, err)

		sc := bufio.NewScanner(r)
		for sc.Scan() {
			t.Log(sc.Text())
			if strings.Contains(sc.Text(), "hello") {
				break
			}
		}
		require.NoError(t, sc.Err())

		err = sess.Signal(ssh.SIGKILL)
		require.NoError(t, err)

		// Assumption, signal propagates and the command exists, closing stdout.
		for sc.Scan() {
			t.Log(sc.Text())
			require.NotContains(t, sc.Text(), "bye")
		}
		require.NoError(t, sc.Err())

		err = sess.Wait()
		exitErr := &ssh.ExitError{}
		require.ErrorAs(t, err, &exitErr)
		wantCode := 255
		if runtime.GOOS == "windows" {
			wantCode = 1
		}
		require.Equal(t, wantCode, exitErr.ExitStatus())
	})
	t.Run("PTY", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		logger := testutil.Logger(t)
		s, err := agentssh.NewServer(ctx, logger, prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, nil)
		require.NoError(t, err)
		defer s.Close()
		err = s.UpdateHostSigner(42)
		assert.NoError(t, err)

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		done := make(chan struct{})
		go func() {
			defer close(done)
			err := s.Serve(ln)
			assert.Error(t, err) // Server is closed.
		}()
		defer func() {
			err := s.Close()
			require.NoError(t, err)
			<-done
		}()

		c := sshClient(t, ln.Addr().String())

		sess, err := c.NewSession()
		require.NoError(t, err)
		r, err := sess.StdoutPipe()
		require.NoError(t, err)

		err = sess.RequestPty("xterm", 80, 80, nil)
		require.NoError(t, err)

		// Perform multiple sleeps since the interrupt signal doesn't propagate to
		// the process group, this lets us exit early.
		sleeps := strings.Repeat("sleep 1 && ", int(testutil.WaitMedium.Seconds()))
		err = sess.Start(fmt.Sprintf("echo hello && %s echo bye", sleeps))
		require.NoError(t, err)

		sc := bufio.NewScanner(r)
		for sc.Scan() {
			t.Log(sc.Text())
			if strings.Contains(sc.Text(), "hello") {
				break
			}
		}
		require.NoError(t, sc.Err())

		err = sess.Signal(ssh.SIGKILL)
		require.NoError(t, err)

		// Assumption, signal propagates and the command exists, closing stdout.
		for sc.Scan() {
			t.Log(sc.Text())
			require.NotContains(t, sc.Text(), "bye")
		}
		require.NoError(t, sc.Err())

		err = sess.Wait()
		exitErr := &ssh.ExitError{}
		require.ErrorAs(t, err, &exitErr)
		wantCode := 255
		if runtime.GOOS == "windows" {
			wantCode = 1
		}
		require.Equal(t, wantCode, exitErr.ExitStatus())
	})
}

func TestSSHServer_ClosesStdin(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("bash doesn't exist on Windows")
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	logger := testutil.Logger(t)
	s, err := agentssh.NewServer(ctx, logger.Named("ssh-server"), prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, nil)
	require.NoError(t, err)
	logger = logger.Named("test")
	defer s.Close()
	err = s.UpdateHostSigner(42)
	assert.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	done := make(chan struct{})
	go func() {
		defer close(done)
		err := s.Serve(ln)
		assert.Error(t, err) // Server is closed.
	}()
	defer func() {
		err := s.Close()
		require.NoError(t, err)
		<-done
	}()

	c := sshClient(t, ln.Addr().String())

	sess, err := c.NewSession()
	require.NoError(t, err)
	stdout, err := sess.StdoutPipe()
	require.NoError(t, err)
	stdin, err := sess.StdinPipe()
	require.NoError(t, err)
	defer stdin.Close()

	dir := t.TempDir()
	err = os.MkdirAll(dir, 0o755)
	require.NoError(t, err)
	filePath := filepath.Join(dir, "result.txt")

	// the shell command `read` will block until data is written to stdin, or closed. It will return
	// exit code 1 if it hits EOF, which is what we want to test.
	cmdErrCh := make(chan error, 1)
	go func() {
		cmdErrCh <- sess.Start(fmt.Sprintf(`echo started; echo "read exit code: $(read && echo 0 || echo 1)" > %s`, filePath))
	}()

	cmdErr := testutil.RequireReceive(ctx, t, cmdErrCh)
	require.NoError(t, cmdErr)

	readCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 8)
		_, err := stdout.Read(buf)
		assert.Equal(t, "started\n", string(buf))
		readCh <- err
	}()
	err = testutil.RequireReceive(ctx, t, readCh)
	require.NoError(t, err)

	err = sess.Close()
	require.NoError(t, err)

	var content []byte
	expected := []byte("read exit code: 1\n")
	testutil.Eventually(ctx, t, func(_ context.Context) bool {
		content, err = os.ReadFile(filePath)
		if err != nil {
			logger.Debug(ctx, "failed to read file; will retry", slog.Error(err))
			return false
		}
		if len(content) != len(expected) {
			logger.Debug(ctx, "file is partially written", slog.F("content", content))
			return false
		}
		return true
	}, testutil.IntervalFast)
	require.NoError(t, err)
	require.Equal(t, string(expected), string(content))
}

func TestSSHShutdownReason(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		forwardOnly bool
		remoteClose bool
		stdinEOF    bool
	}{
		{name: "ServerShutdownAfterStdinEOF", stdinEOF: true},
		{name: "ForwardOnly", forwardOnly: true},
		{name: "ClientDisconnectBeforeShutdown", remoteClose: true},
		{name: "ClientDisconnectWhileProcessRuns", remoteClose: true, stdinEOF: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" && !tc.forwardOnly {
				t.Skip("test command requires a POSIX shell")
			}
			ctx := testutil.Context(t, testutil.WaitLong)
			sink := testutil.NewFakeSink(t)
			reporter := &testConnectionReporter{}
			config := &agentssh.Config{ConnectionReporter: reporter}
			wantReason := codersdk.DisconnectReasonServerShutdown
			wantInitiator := codersdk.DisconnectInitiatorAgent

			s, err := agentssh.NewServer(ctx, sink.Logger(), prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, config)
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			require.NoError(t, s.UpdateHostSigner(42))
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			clientSessionID := uuid.New().String()
			serveDone := make(chan error, 1)
			go func() { serveDone <- s.Serve(&wrappedListener{Listener: ln, clientSessionID: clientSessionID}) }()
			client := sshClient(t, ln.Addr().String())
			if tc.forwardOnly {
				destination, err := net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				defer destination.Close()
				forward, err := client.Dial("tcp", destination.Addr().String())
				require.NoError(t, err)
				defer forward.Close()
			} else {
				session, err := client.NewSession()
				require.NoError(t, err)
				stdin, err := session.StdinPipe()
				require.NoError(t, err)
				defer stdin.Close()
				stdout := expecter.NewAttachedToSSHSession(t, session)
				command := "echo ready; cat"
				if tc.stdinEOF {
					// Keep the command in one process so shutdown cannot race a fork.
					command = "echo ready; exec sleep 120"
				}
				require.NoError(t, session.Start(command))
				stdout.ExpectMatch(ctx, "ready")
				if tc.stdinEOF {
					require.NoError(t, stdin.Close())
				}
			}
			connectionLogs := func() []slog.SinkEntry {
				return sink.Entries(func(e slog.SinkEntry) bool { return e.Message == "ssh connection complete" })
			}
			if tc.remoteClose {
				require.NoError(t, client.Close())
				// The shutdown must not override a connection and session that
				// finished closing first.
				require.Eventually(t, func() bool {
					sessionLogs := sink.Entries(func(e slog.SinkEntry) bool { return e.Message == "ssh session closed" })
					return len(connectionLogs()) == 1 && len(sessionLogs) == 1
				}, testutil.WaitLong, testutil.IntervalFast)
				require.Empty(t, s.SessionCounts())
			}
			require.NoError(t, s.Close())
			require.Error(t, testutil.RequireReceive(ctx, t, serveDone))
			require.Eventually(t, func() bool { return len(connectionLogs()) == 1 }, testutil.WaitLong, testutil.IntervalFast)
			require.Empty(t, s.SessionCounts())
			entries := connectionLogs()
			if !tc.forwardOnly {
				sessionLogs := sink.Entries(func(e slog.SinkEntry) bool { return e.Message == "ssh session closed" })
				require.Len(t, sessionLogs, 1)
				entries = append(entries, sessionLogs...)
				require.Len(t, reporter.disconnects, 1)
				if tc.remoteClose {
					require.Equal(t, string(codersdk.DisconnectReasonClientClosed), reporter.disconnects[0].Reason)
				} else {
					require.Equal(t, string(wantReason), reporter.disconnects[0].Reason)
				}
			}
			for _, entry := range entries {
				fields := make(map[string]any)
				for _, field := range entry.Fields {
					fields[field.Name] = field.Value
				}
				require.Equal(t, clientSessionID, fields["client_session_id"])
				if tc.remoteClose {
					require.NotEqual(t, wantReason, fields["disconnect_reason"])
					require.NotContains(t, fields, "build_id")
					continue
				}
				require.Equal(t, wantReason, fields["disconnect_reason"])
				require.Equal(t, wantInitiator, fields["disconnect_initiator"])
				require.Equal(t, true, fields["disconnect_expected"])
			}
		})
	}
}

func TestSSHServer_KeepAliveClosesSilentConnection(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("test command requires a POSIX shell")
	}
	ctx := testutil.Context(t, testutil.WaitLong)
	reporter := &testConnectionReporter{}
	s, err := agentssh.NewServer(ctx, testutil.Logger(t), prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer,
		&agentssh.Config{ConnectionReporter: reporter, MaxTimeout: 3 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.UpdateHostSigner(42))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = s.Serve(ln) }()

	conn, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	silent := &silentConn{Conn: conn}
	session, err := sshClientConn(t, silent).NewSession()
	require.NoError(t, err)
	stdout := expecter.NewAttachedToSSHSession(t, session)
	require.NoError(t, session.Start("echo ready; exec sleep 120"))
	stdout.ExpectMatch(ctx, "ready")

	silent.silent.Store(true)
	require.Eventually(t, func() bool {
		reporter.mu.Lock()
		defer reporter.mu.Unlock()
		return len(reporter.disconnects) == 1
	}, testutil.WaitLong, testutil.IntervalFast)
	require.Equal(t, string(codersdk.DisconnectReasonNetworkError), reporter.disconnects[0].Reason)
}

func TestSSHServer_ReadErrorReportsNetworkError(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("test command requires a POSIX shell")
	}
	ctx := testutil.Context(t, testutil.WaitLong)
	sink := testutil.NewFakeSink(t)
	reporter := &testConnectionReporter{}
	s, err := agentssh.NewServer(ctx, sink.Logger(), prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, &agentssh.Config{ConnectionReporter: reporter})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.UpdateHostSigner(42))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	failing := &failingListener{Listener: ln}
	go func() { _ = s.Serve(failing) }()

	client := sshClient(t, ln.Addr().String())
	session, err := client.NewSession()
	require.NoError(t, err)
	stdout := expecter.NewAttachedToSSHSession(t, session)
	require.NoError(t, session.Start("echo ready; exec sleep 120"))
	stdout.ExpectMatch(ctx, "ready")

	failing.fail.Store(true)
	// Any client data makes the agent read and hit the failure.
	go func() { _, _, _ = client.SendRequest("keepalive@openssh.com", true, nil) }()
	require.Eventually(t, func() bool {
		reporter.mu.Lock()
		defer reporter.mu.Unlock()
		return len(reporter.disconnects) == 1
	}, testutil.WaitLong, testutil.IntervalFast)
	require.Equal(t, string(codersdk.DisconnectReasonNetworkError), reporter.disconnects[0].Reason)
	entries := sink.Entries(func(e slog.SinkEntry) bool { return e.Message == "ssh session closed" })
	require.Len(t, entries, 1)
	var detail any
	for _, field := range entries[0].Fields {
		if field.Name == "disconnect_detail" {
			detail = field.Value
		}
	}
	require.Contains(t, detail, "operation timed out")
}

func TestSSHServer_ConnectionFailedLogsClientSessionID(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	sink := testutil.NewFakeSink(t)
	s, err := agentssh.NewServer(ctx, sink.Logger(), prometheus.NewRegistry(), afero.NewMemMapFs(), agentexec.DefaultExecer, &agentssh.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.UpdateHostSigner(42))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	clientSessionID := uuid.New().String()
	go func() { _ = s.Serve(&wrappedListener{Listener: ln, clientSessionID: clientSessionID}) }()

	conn, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	_, err = conn.Write([]byte("not ssh\r\n"))
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	var entries []slog.SinkEntry
	require.Eventually(t, func() bool {
		entries = sink.Entries(func(e slog.SinkEntry) bool { return e.Message == "ssh connection failed" })
		return len(entries) == 1
	}, testutil.WaitLong, testutil.IntervalFast)
	var got any
	for _, field := range entries[0].Fields {
		if field.Name == "client_session_id" {
			got = field.Value
		}
	}
	require.Equal(t, clientSessionID, got)
}

// failingListener makes accepted connections fail every read once fail is
// set, like a tailnet connection that ran out of TCP retries.
type failingListener struct {
	net.Listener
	fail atomic.Bool
}

func (ln *failingListener) Accept() (net.Conn, error) {
	conn, err := ln.Listener.Accept()
	return &failingConn{Conn: conn, fail: &ln.fail}, err
}

type failingConn struct {
	net.Conn
	fail *atomic.Bool
}

func (c *failingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if c.fail.Load() {
		return 0, &net.OpError{Op: "read", Net: "tcp", Err: xerrors.New("operation timed out")}
	}
	return n, err
}

// silentConn drops writes once silent is set, like a client that vanished.
type silentConn struct {
	net.Conn
	silent atomic.Bool
}

func (c *silentConn) Write(b []byte) (int, error) {
	if c.silent.Load() {
		return len(b), nil
	}
	return c.Conn.Write(b)
}

func sshClient(t *testing.T, addr string) *ssh.Client {
	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	return sshClientConn(t, conn)
}

func sshClientConn(t *testing.T, conn net.Conn) *ssh.Client {
	t.Cleanup(func() {
		_ = conn.Close()
	})

	sshConn, channels, requests, err := ssh.NewClientConn(conn, "localhost:22", &ssh.ClientConfig{
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // This is a test.
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = sshConn.Close()
	})
	c := ssh.NewClient(sshConn, channels, requests)
	t.Cleanup(func() {
		_ = c.Close()
	})
	return c
}
