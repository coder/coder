package agentssh

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gliderlabs/ssh"
	"github.com/google/uuid"
	"github.com/kballard/go-shellquote"
	"github.com/pkg/sftp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/spf13/afero"
	"go.uber.org/atomic"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/agent/agentcontainers"
	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/agent/agentrsa"
	"github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/agent/usershell"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/pty"
)

const (
	// MagicSessionErrorCode indicates that something went wrong with the session, rather than the
	// command just returning a nonzero exit code, and is chosen as an arbitrary, high number
	// unlikely to shadow other exit codes, which are typically 1, 2, 3, etc.
	MagicSessionErrorCode = 229

	// MagicProcessCmdlineJetBrains is a string in a process's command line that
	// uniquely identifies it as JetBrains software.
	MagicProcessCmdlineJetBrains = "idea.vendor.name=JetBrains"
	MagicProcessCmdlineToolbox   = "com.jetbrains.toolbox"
	MagicProcessCmdlineGateway   = "remote-dev-server"

	// BlockedFileTransferErrorCode indicates that SSH server restricted the raw command from performing
	// the file transfer.
	BlockedFileTransferErrorCode    = 65 // Error code: host not allowed to connect
	BlockedFileTransferErrorMessage = "File transfer has been disabled."
)

const (
	// AppNameEnvironmentVariable carries the name of the app opening an SSH
	// connection. This is stripped from any commands being executed, and is
	// counted towards connection stats. The value keeps its original spelling
	// so existing clients keep working.
	AppNameEnvironmentVariable = "CODER_SSH_SESSION_TYPE"
	// ContainerEnvironmentVariable is used to specify the target container for an SSH connection.
	// This is stripped from any commands being executed.
	// Only available if CODER_AGENT_DEVCONTAINERS_ENABLE=true.
	ContainerEnvironmentVariable = "CODER_CONTAINER"
	// ContainerUserEnvironmentVariable is used to specify the container user for
	// an SSH connection.
	// Only available if CODER_AGENT_DEVCONTAINERS_ENABLE=true.
	ContainerUserEnvironmentVariable = "CODER_CONTAINER_USER"
)

// BlockedFileTransferCommands contains a list of restricted file transfer commands.
var BlockedFileTransferCommands = []string{"nc", "rsync", "scp", "sftp"}

// startSessionFunc counts a session until endSession is called, which must
// happen exactly once.
type startSessionFunc func(sessionType string) (endSession func())

// Config sets configuration parameters for the agent SSH server.
type Config struct {
	// MaxTimeout sets the absolute connection timeout, none if empty. If set to
	// 3 seconds or more, keep alive will be used instead.
	MaxTimeout time.Duration
	// MOTDFile returns the path to the message of the day file. If set, the
	// file will be displayed to the user upon login.
	MOTDFile func() string
	// ServiceBanner returns the configuration for the Coder service banner.
	AnnouncementBanners func() *[]codersdk.BannerConfig
	// UpdateEnv updates the environment variables for the command to be
	// executed. It can be used to add, modify or replace environment variables.
	UpdateEnv func(current []string) (updated []string, err error)
	// WorkingDirectory sets the working directory for commands and defines
	// where users will land when they connect via SSH. Default is the home
	// directory of the user.
	WorkingDirectory func() string
	// EnvInfo sources the session command environment. Default is
	// usershell.SystemEnvInfo. A container override still applies per
	// session when ExperimentalContainers is enabled.
	EnvInfo usershell.EnvInfoer
	// X11DisplayOffset is the offset to add to the X11 display number.
	// Default is 10.
	X11DisplayOffset *int
	// X11MaxPort overrides the highest port used for X11 forwarding
	// listeners. Defaults to X11MaxPort (6200). Useful in tests
	// to shrink the port range and reduce the number of sessions
	// required.
	X11MaxPort *int
	// BlockFileTransfer restricts use of file transfer applications.
	BlockFileTransfer bool
	// BlockReversePortForwarding disables reverse port forwarding (ssh -R).
	BlockReversePortForwarding bool
	// BlockLocalPortForwarding disables local port forwarding (ssh -L).
	BlockLocalPortForwarding bool
	// ConnectionReporter reports connect and disconnect events.
	ConnectionReporter proto.ConnectionReporter
	// Experimental: allow connecting to running containers via Docker exec.
	// Note that this is different from the devcontainers feature, which uses
	// subagents.
	ExperimentalContainers bool
	// X11Net allows overriding the networking implementation used for X11
	// forwarding listeners. When nil, a default implementation backed by the
	// standard library networking package is used.
	X11Net X11Network
}

type Server struct {
	mu        sync.RWMutex // Protects following.
	fs        afero.Fs
	listeners map[net.Listener]struct{}
	conns     map[net.Conn]struct{}
	sessions  map[ssh.Session]struct{}
	processes map[*os.Process]struct{}
	closing   chan struct{}
	// Wait for goroutines to exit, waited without
	// a lock on mu but protected by closing.
	wg sync.WaitGroup

	// Kept off mu, which Close holds while closing sessions.
	sessionCountsMu sync.Mutex
	sessionCounts   map[string]int64

	Execer       agentexec.Execer
	logger       slog.Logger
	srv          *ssh.Server
	x11Forwarder *x11Forwarder

	config *Config

	metrics *sshServerMetrics
}

func NewServer(ctx context.Context, logger slog.Logger, prometheusRegistry *prometheus.Registry, fs afero.Fs, execer agentexec.Execer, config *Config) (*Server, error) {
	if config == nil {
		config = &Config{}
	}
	if config.X11DisplayOffset == nil {
		offset := X11DefaultDisplayOffset
		config.X11DisplayOffset = &offset
	}
	if config.X11MaxPort == nil {
		maxPort := X11MaxPort
		config.X11MaxPort = &maxPort
	}
	if config.UpdateEnv == nil {
		config.UpdateEnv = func(current []string) ([]string, error) { return current, nil }
	}
	if config.MOTDFile == nil {
		config.MOTDFile = func() string { return "" }
	}
	if config.AnnouncementBanners == nil {
		config.AnnouncementBanners = func() *[]codersdk.BannerConfig { return &[]codersdk.BannerConfig{} }
	}
	if config.WorkingDirectory == nil {
		// Empty means unset, so resolveWorkingDirectory falls back to the
		// EnvInfo home directory.
		config.WorkingDirectory = func() string { return "" }
	}
	if config.EnvInfo == nil {
		config.EnvInfo = &usershell.SystemEnvInfo{}
	}
	if config.ConnectionReporter == nil {
		config.ConnectionReporter = &proto.NoopConnectionReporter{}
	}

	forwardHandler := &ssh.ForwardedTCPHandler{}
	unixForwardHandler := newForwardedUnixHandler(logger, config.BlockReversePortForwarding)

	metrics := newSSHServerMetrics(prometheusRegistry)
	s := &Server{
		Execer:        execer,
		listeners:     make(map[net.Listener]struct{}),
		fs:            fs,
		conns:         make(map[net.Conn]struct{}),
		sessions:      make(map[ssh.Session]struct{}),
		processes:     make(map[*os.Process]struct{}),
		sessionCounts: make(map[string]int64),
		logger:        logger,

		config: config,

		metrics: metrics,
		x11Forwarder: &x11Forwarder{
			logger:           logger,
			x11HandlerErrors: metrics.x11HandlerErrors,
			fs:               fs,
			displayOffset:    *config.X11DisplayOffset,
			maxPort:          *config.X11MaxPort,
			sessions:         make(map[*x11Session]struct{}),
			connections:      make(map[net.Conn]struct{}),
			network: func() X11Network {
				if config.X11Net != nil {
					return config.X11Net
				}
				return osNet{}
			}(),
		},
	}

	srv := &ssh.Server{
		ChannelHandlers: map[string]ssh.ChannelHandler{
			"direct-tcpip": func(srv *ssh.Server, conn *gossh.ServerConn, newChan gossh.NewChannel, ctx ssh.Context) {
				// Wrapper is designed to find and track JetBrains Gateway connections.
				wrapped := NewJetbrainsChannelWatcher(ctx, s.logger,
					s.config.ConnectionReporter,
					newChan,
					s.startSession,
					s.isClosing,
					s.trackChannel,
					clientSessionIDFromContext(ctx),
				)
				ssh.DirectTCPIPHandler(srv, conn, wrapped, ctx)
			},
			"direct-streamlocal@openssh.com": func(srv *ssh.Server, conn *gossh.ServerConn, newChan gossh.NewChannel, ctx ssh.Context) {
				if s.config.BlockLocalPortForwarding {
					s.logger.Warn(ctx, "unix local port forward blocked",
						slog.F("remote_addr", conn.RemoteAddr()),
						slog.F("local_addr", conn.LocalAddr()),
						slog.F("client_session_id", clientSessionIDFromContext(ctx)))
					_ = newChan.Reject(gossh.Prohibited, "local port forwarding is disabled")
					return
				}
				directStreamLocalHandler(srv, conn, newChan, ctx)
			},
			"session": ssh.DefaultSessionHandler,
		},
		ConnCallback: func(ctx ssh.Context, conn net.Conn) net.Conn {
			rc := newReadErrorConn(conn)
			ctx.SetValue(clientSessionIDContextKey{}, rc.ClientSessionID())
			ctx.SetValue(readErrorConnContextKey{}, rc)
			return rc
		},
		ConnectionFailedCallback: func(conn net.Conn, err error) {
			// The conn here is our readErrorConn wrapped in a ssh.serverConn, so
			// unwrap to get the client session ID from the inner conn.
			// TestSSHServer_ConnectionFailedLogsClientSessionID covers this.
			clientSessionID := ""
			val := reflect.ValueOf(conn)
			if val.Kind() == reflect.Ptr {
				val = val.Elem()
			}
			if val.Kind() == reflect.Struct {
				f := val.FieldByName("Conn")
				if f.IsValid() && f.CanInterface() {
					if inner, ok := f.Interface().(net.Conn); ok {
						clientSessionID = ClientSessionIDFromConn(inner)
					}
				}
			}
			s.logger.Flush(ctx)
			s.logger.Warn(ctx, "ssh connection failed",
				slog.F("remote_addr", conn.RemoteAddr()),
				slog.F("local_addr", conn.LocalAddr()),
				slog.F("client_session_id", clientSessionID),
				slog.Error(err))
			metrics.failedConnectionsTotal.Add(1)
		},
		Handler: s.sessionHandler,
		// HostSigners are intentionally empty, as the host key will
		// be set before we start listening.
		HostSigners: []ssh.Signer{},
		LocalPortForwardingCallback: func(ctx ssh.Context, destinationHost string, destinationPort uint32) bool {
			if s.config.BlockLocalPortForwarding {
				s.logger.Warn(ctx, "local port forward blocked",
					slog.F("destination_host", destinationHost),
					slog.F("destination_port", destinationPort))
				return false
			}
			// Allow local port forwarding all!
			s.logger.Debug(ctx, "local port forward",
				slog.F("destination_host", destinationHost),
				slog.F("destination_port", destinationPort))
			return true
		},
		PtyCallback: func(_ ssh.Context, _ ssh.Pty) bool {
			return true
		},
		ReversePortForwardingCallback: func(ctx ssh.Context, bindHost string, bindPort uint32) bool {
			if s.config.BlockReversePortForwarding {
				s.logger.Warn(ctx, "reverse port forward blocked",
					slog.F("bind_host", bindHost),
					slog.F("bind_port", bindPort))
				return false
			}
			// Allow reverse port forwarding all!
			s.logger.Debug(ctx, "reverse port forward",
				slog.F("bind_host", bindHost),
				slog.F("bind_port", bindPort))
			return true
		},
		RequestHandlers: map[string]ssh.RequestHandler{
			"tcpip-forward":                          forwardHandler.HandleSSHRequest,
			"cancel-tcpip-forward":                   forwardHandler.HandleSSHRequest,
			"streamlocal-forward@openssh.com":        unixForwardHandler.HandleSSHRequest,
			"cancel-streamlocal-forward@openssh.com": unixForwardHandler.HandleSSHRequest,
		},
		X11Callback: s.x11Callback,
		ServerConfigCallback: func(_ ssh.Context) *gossh.ServerConfig {
			return &gossh.ServerConfig{
				NoClientAuth: true,
			}
		},
		SubsystemHandlers: map[string]ssh.SubsystemHandler{
			"sftp": s.sessionHandler,
		},
	}

	// The MaxTimeout functionality has been substituted with the introduction
	// of the KeepAlive feature. In cases where very short timeouts are set, the
	// SSH server will automatically switch to the connection timeout for both
	// read and write operations.
	if config.MaxTimeout >= 3*time.Second {
		srv.ClientAliveCountMax = 3
		srv.ClientAliveInterval = config.MaxTimeout / time.Duration(srv.ClientAliveCountMax)
		srv.MaxTimeout = 0
	} else {
		srv.MaxTimeout = config.MaxTimeout
	}

	s.srv = srv
	return s, nil
}

// startSession counts a session until the returned function is called.
func (s *Server) startSession(appName string) (endSession func()) {
	key := codersdk.NormalizeAppName(appName)
	s.sessionCountsMu.Lock()
	defer s.sessionCountsMu.Unlock()
	s.sessionCounts[key]++
	return func() {
		s.sessionCountsMu.Lock()
		defer s.sessionCountsMu.Unlock()
		s.sessionCounts[key]--
		if s.sessionCounts[key] <= 0 {
			delete(s.sessionCounts, key)
		}
	}
}

// SessionCounts returns active sessions per app name, omitting zeroes. Never
// nil, so callers can merge in other sources.
func (s *Server) SessionCounts() map[string]int64 {
	s.sessionCountsMu.Lock()
	defer s.sessionCountsMu.Unlock()
	return maps.Clone(s.sessionCounts)
}

// isZedProxyCommand reports whether rawCommand starts Zed's remote server
// proxy, the long-lived session Zed keeps open for a remote project. Zed sets
// no app name, so its command line is the only signal.
func isZedProxyCommand(rawCommand string) bool {
	return strings.Contains(rawCommand, "zed-remote-server") &&
		strings.Contains(rawCommand, " proxy --identifier ")
}

func extractAppName(env []string, rawCommand string) (appName, rawAppName string, filteredEnv []string) {
	// Match the full assignment so a longer variable such as
	// CODER_SSH_SESSION_TYPE_FOO=bar is not mistaken for this one.
	prefix := AppNameEnvironmentVariable + "="
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, prefix); ok {
			// The last instance of the variable wins.
			rawAppName = value
		}
	}
	// An explicit app name wins over detection.
	if rawAppName == "" && isZedProxyCommand(rawCommand) {
		rawAppName = "zed"
	}

	if rawAppName == "" {
		appName = string(codersdk.AppFamilySSH)
	} else {
		// Normalize, don't classify: unknown names flow through.
		appName = codersdk.NormalizeAppName(rawAppName)
	}

	return appName, rawAppName, slices.DeleteFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, prefix)
	})
}

// sessionTracker is a wrapper around Session that tracks the exit code and
// transferred bytes.
type sessionTracker struct {
	ssh.Session
	exitOnce sync.Once
	code     atomic.Int64
	rxBytes  atomic.Int64
	txBytes  atomic.Int64
}

var _ ssh.Session = &sessionTracker{}

func (s *sessionTracker) track(code int) {
	s.exitOnce.Do(func() {
		s.code.Store(int64(code))
	})
}

func (s *sessionTracker) exitCode() int {
	return int(s.code.Load())
}

func (s *sessionTracker) RxBytes() int64 { return s.rxBytes.Load() }
func (s *sessionTracker) TxBytes() int64 { return s.txBytes.Load() }

func (s *sessionTracker) Read(p []byte) (int, error) {
	n, err := s.Session.Read(p)
	if n > 0 {
		s.rxBytes.Add(int64(n))
	}
	return n, err
}

func (s *sessionTracker) Write(p []byte) (int, error) {
	n, err := s.Session.Write(p)
	if n > 0 {
		s.txBytes.Add(int64(n))
	}
	return n, err
}

func (s *sessionTracker) Exit(code int) error {
	s.track(code)
	return s.Session.Exit(code)
}

func (s *sessionTracker) Close() error {
	s.track(1)
	return s.Session.Close()
}

func (s *sessionTracker) Stderr() io.ReadWriter {
	return &readWriterTracker{
		ReadWriter: s.Session.Stderr(),
		rxBytes:    &s.rxBytes,
		txBytes:    &s.txBytes,
	}
}

// readWriterTracker is a wrapper around io.ReadWriter that adds bytes
// transferred to the provided counters.
type readWriterTracker struct {
	io.ReadWriter
	rxBytes *atomic.Int64
	txBytes *atomic.Int64
}

func (rw *readWriterTracker) Read(p []byte) (int, error) {
	n, err := rw.ReadWriter.Read(p)
	if n > 0 {
		rw.rxBytes.Add(int64(n))
	}
	return n, err
}

func (rw *readWriterTracker) Write(p []byte) (int, error) {
	n, err := rw.ReadWriter.Write(p)
	if n > 0 {
		rw.txBytes.Add(int64(n))
	}
	return n, err
}

func extractContainerInfo(env []string) (container, containerUser string, filteredEnv []string) {
	for _, kv := range env {
		if strings.HasPrefix(kv, ContainerEnvironmentVariable+"=") {
			container = strings.TrimPrefix(kv, ContainerEnvironmentVariable+"=")
		}

		if strings.HasPrefix(kv, ContainerUserEnvironmentVariable+"=") {
			containerUser = strings.TrimPrefix(kv, ContainerUserEnvironmentVariable+"=")
		}
	}

	return container, containerUser, slices.DeleteFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, ContainerEnvironmentVariable+"=") || strings.HasPrefix(kv, ContainerUserEnvironmentVariable+"=")
	})
}

func (s *Server) sessionHandler(session ssh.Session) {
	ctx := session.Context()
	id := uuid.New()
	clientSessionID := clientSessionIDFromContext(ctx)
	logger := s.logger.With(
		slog.F("remote_addr", session.RemoteAddr()),
		slog.F("local_addr", session.LocalAddr()),
		// Assigning a random uuid for each session is useful for tracking
		// logs for the same ssh session.
		slog.F("id", id.String()),
		// The client session ID tracks multiple SSH sessions over the lifetime of a
		// single client (IDE) session, for debugging reconnects/disconnects.
		slog.F("client_session_id", clientSessionID),
	)
	logger.Info(ctx, "handling ssh session")

	env := session.Environ()
	appName, rawAppName, env := extractAppName(env, session.RawCommand())
	family := codersdk.AppNameFamily(appName)
	if family == codersdk.AppFamilyUnknown {
		logger.Debug(ctx, "unrecognized ssh session type",
			slog.F("app_name", appName),
			slog.F("raw_app_name", rawAppName),
		)
	}

	// App-less sessions count as SSH but report no app.
	connectionAppName := appName
	if rawAppName == "" {
		connectionAppName = ""
	}

	// It's not safe to assume RemoteAddr() returns a non-nil value. slog.F usage is fine because it correctly
	// handles nil.
	// c.f. https://github.com/coder/internal/issues/1143
	remoteAddr := session.RemoteAddr()
	remoteAddrString := ""
	if remoteAddr != nil {
		remoteAddrString = remoteAddr.String()
	}

	if !s.trackSession(session, true) {
		reason := "unable to accept new session, server is closing"
		// Report connection attempt even if we couldn't accept it.
		connReporter := s.config.ConnectionReporter.Connect(proto.ConnectEvent{
			ID:              id,
			Method:          proto.Connection_METHOD_SSH,
			AppName:         connectionAppName,
			IP:              remoteAddrString,
			ClientSessionID: clientSessionID,
		})
		defer connReporter.Disconnect(proto.DisconnectEvent{
			Code:    1,
			Reason:  reason,
			RxBytes: 0,
			TxBytes: 0,
		})

		logger.Info(ctx, reason)
		// See (*Server).Close() for why we call Close instead of Exit.
		_ = session.Close()
		return
	}
	defer s.trackSession(session, false)

	keepAlive := ctx.KeepAlive()
	conn, _ := ctx.Value(readErrorConnContextKey{}).(*readErrorConn)
	// JetBrains launches hundreds of ssh sessions, so it is tracked in its single
	// persistent tcp forwarding channel instead.
	reportSession := family != codersdk.AppFamilyJetBrains

	closeCause := func(_ string) {}
	if reportSession {
		endSession := s.startSession(appName)
		var reason codersdk.DisconnectReason
		closeCause = func(r string) { reason = codersdk.DisconnectReason(r) }

		st := &sessionTracker{Session: session}
		session = st

		connReporter := s.config.ConnectionReporter.Connect(proto.ConnectEvent{
			ID:              id,
			Method:          proto.Connection_METHOD_SSH,
			AppName:         connectionAppName,
			IP:              remoteAddrString,
			ClientSessionID: clientSessionID,
		})
		var reportOnce sync.Once
		report := func(reason codersdk.DisconnectReason) {
			reportOnce.Do(func() {
				// Count the session until its disconnect is reported, not until
				// its process exits, so session counts match the connection log.
				endSession()
				// The process may exit because the client left before ctx ends.
				if conn.closedByClient() {
					reason = codersdk.DisconnectReasonClientClosed
				}
				netErr := conn.networkError()
				if netErr != nil || keepAlive.TimedOut() {
					reason = codersdk.DisconnectReasonNetworkError
				}
				fields := []slog.Field{codersdk.ConnectionDirectionAgentToClient.SlogField(), slog.F("exit_code", st.exitCode())}
				if s.isClosing() {
					if reason != "" && reason != codersdk.DisconnectReasonGraceful {
						fields = append(fields, codersdk.SlogDisconnectDetail(string(reason)))
					}
					reason = codersdk.DisconnectReasonServerShutdown
					fields = append(fields, serverShutdownFields()...)
				} else {
					fields = append(fields, reason.SlogField(), reason.SlogExpectedField())
					if netErr != nil {
						fields = append(fields, codersdk.SlogDisconnectDetail(netErr.Error()))
					}
				}
				if !reason.Expected() {
					logger.Flush(ctx)
				}
				logger.Info(ctx, "ssh session closed",
					fields...,
				)
				connReporter.Disconnect(proto.DisconnectEvent{
					Code:    st.exitCode(),
					Reason:  string(reason),
					RxBytes: st.RxBytes(),
					TxBytes: st.TxBytes(),
				})
			})
		}
		// Non-PTY processes outlive the client like OpenSSH, so report the
		// disconnect when the connection closes, not when the process exits.
		stop := context.AfterFunc(ctx, func() { report(codersdk.DisconnectReasonClientClosed) })
		defer func() {
			stop()
			report(reason)
		}()
	}

	if s.fileTransferBlocked(session) {
		s.logger.Warn(ctx, "file transfer blocked", slog.F("session_subsystem", session.Subsystem()), slog.F("raw_command", session.RawCommand()))

		if session.Subsystem() == "" { // sftp does not expect error, otherwise it fails with "package too long"
			// Response format: <status_code><message body>\n
			errorMessage := fmt.Sprintf("\x02%s\n", BlockedFileTransferErrorMessage)
			_, _ = session.Write([]byte(errorMessage))
		}
		closeCause("file transfer blocked")
		_ = session.Exit(BlockedFileTransferErrorCode)
		return
	}

	container, containerUser, env := extractContainerInfo(env)
	if container != "" {
		s.logger.Debug(ctx, "container info",
			slog.F("container", container),
			slog.F("container_user", containerUser),
		)
	}

	switch ss := session.Subsystem(); ss {
	case "":
	case "sftp":
		if s.config.ExperimentalContainers && container != "" {
			closeCause("sftp not yet supported with containers")
			_ = session.Exit(1)
			return
		}
		err := s.sftpHandler(logger, session)
		if err != nil {
			closeCause(err.Error())
		} else {
			closeCause(string(codersdk.DisconnectReasonGraceful))
		}
		return
	default:
		logger.Warn(ctx, "unsupported subsystem", slog.F("subsystem", ss))
		closeCause(fmt.Sprintf("unsupported subsystem: %s", ss))
		_ = session.Exit(1)
		return
	}

	x11, hasX11 := session.X11()
	if hasX11 {
		display, handled := s.x11Forwarder.x11Handler(ctx, session)
		if !handled {
			logger.Error(ctx, "x11 handler failed")
			closeCause("x11 handler failed")
			_ = session.Exit(1)
			return
		}
		env = append(env, fmt.Sprintf("DISPLAY=localhost:%d.%d", display, x11.ScreenNumber))
	}

	err := s.sessionStart(logger, session, env, appName, container, containerUser)
	var exitError *exec.ExitError
	if xerrors.As(err, &exitError) {
		code := exitError.ExitCode()
		if code == -1 {
			// If we return -1 here, it will be transmitted as an
			// uint32(4294967295). This exit code is nonsense, so
			// instead we return 255 (same as OpenSSH). This is
			// also the same exit code that the shell returns for
			// -1.
			//
			// For signals, we could consider sending 128+signal
			// instead (however, OpenSSH doesn't seem to do this).
			code = 255
		}
		logger.Info(ctx, "ssh session returned",
			slog.Error(exitError),
			slog.F("process_exit_code", exitError.ExitCode()),
			slog.F("exit_code", code),
		)

		closeCause(fmt.Sprintf("process exited with error status: %d", exitError.ExitCode()))

		// TODO(mafredri): For signal exit, there's also an "exit-signal"
		// request (session.Exit sends "exit-status"), however, since it's
		// not implemented on the session interface and not used by
		// OpenSSH, we'll leave it for now.
		_ = session.Exit(code)
		return
	}
	if err != nil {
		logger.Warn(ctx, "ssh session failed", slog.Error(err))
		// This exit code is designed to be unlikely to be confused for a legit exit code
		// from the process.
		closeCause(err.Error())
		_ = session.Exit(MagicSessionErrorCode)
		return
	}
	closeCause(string(codersdk.DisconnectReasonGraceful))
	logger.Info(ctx, "normal ssh session exit")
	_ = session.Exit(0)
}

// fileTransferBlocked method checks if the file transfer commands should be blocked.
//
// Warning: consider this mechanism as "Do not trespass" sign, as a violator can still ssh to the host,
// smuggle the `scp` binary, or just manually send files outside with `curl` or `ftp`.
// If a user needs a more sophisticated and battle-proof solution, consider full endpoint security.
func (s *Server) fileTransferBlocked(session ssh.Session) bool {
	if !s.config.BlockFileTransfer {
		return false // file transfers are permitted
	}
	// File transfers are restricted.

	if session.Subsystem() == "sftp" {
		return true
	}

	cmd := session.Command()
	if len(cmd) == 0 {
		return false // no command?
	}

	c := cmd[0]
	c = filepath.Base(c) // in case the binary is absolute path, /usr/sbin/scp

	for _, cmd := range BlockedFileTransferCommands {
		if cmd == c {
			return true
		}
	}
	return false
}

func (s *Server) sessionStart(logger slog.Logger, session ssh.Session, env []string, appName, container, containerUser string) (retErr error) {
	ctx := session.Context()

	appLabel := appNameMetricLabel(appName)
	sshPty, windowSize, isPty := session.Pty()
	ptyLabel := "no"
	if isPty {
		ptyLabel = "yes"
	}

	ei := s.config.EnvInfo
	var err error
	if s.config.ExperimentalContainers && container != "" {
		ei, err = agentcontainers.EnvInfo(ctx, s.Execer, container, containerUser)
		if err != nil {
			s.metrics.sessionErrors.WithLabelValues(appLabel, ptyLabel, "container_env_info").Add(1)
			return err
		}
	}
	cmd, err := s.CreateCommand(ctx, session.RawCommand(), env, ei)
	if err != nil {
		s.metrics.sessionErrors.WithLabelValues(appLabel, ptyLabel, "create_command").Add(1)
		return err
	}

	if ssh.AgentRequested(session) {
		l, err := ssh.NewAgentListener()
		if err != nil {
			s.metrics.sessionErrors.WithLabelValues(appLabel, ptyLabel, "listener").Add(1)
			return xerrors.Errorf("new agent listener: %w", err)
		}
		defer l.Close()
		go ssh.ForwardAgentConnections(l, session)
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", "SSH_AUTH_SOCK", l.Addr().String()))
	}

	if isPty {
		return s.startPTYSession(logger, session, appLabel, cmd, sshPty, windowSize)
	}
	return s.startNonPTYSession(logger, session, appLabel, cmd.AsExec())
}

func (s *Server) startNonPTYSession(logger slog.Logger, session ssh.Session, appLabel string, cmd *exec.Cmd) error {
	s.metrics.sessionsTotal.WithLabelValues(appLabel, "no").Add(1)

	// Create a process group and send SIGHUP to child processes,
	// otherwise context cancellation will not propagate properly
	// and SSH server close may be delayed.
	cmd.SysProcAttr = cmdSysProcAttr()

	// to match OpenSSH, we don't actually tear a non-TTY command down, even if the session ends. OpenSSH closes the
	// pipes to the process when the session ends; which is what happens here since we wire the command up to the
	// session for I/O.
	// c.f. https://github.com/coder/coder/issues/18519#issuecomment-3019118271
	cmd.Cancel = nil

	cmd.Stdout = session
	cmd.Stderr = session.Stderr()
	// This blocks forever until stdin is received if we don't
	// use StdinPipe. It's unknown what causes this.
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		s.metrics.sessionErrors.WithLabelValues(appLabel, "no", "stdin_pipe").Add(1)
		return xerrors.Errorf("create stdin pipe: %w", err)
	}
	go func() {
		_, err := io.Copy(stdinPipe, session)
		if err != nil {
			s.metrics.sessionErrors.WithLabelValues(appLabel, "no", "stdin_io_copy").Add(1)
		}
		_ = stdinPipe.Close()
	}()
	err = cmd.Start()
	if err != nil {
		s.metrics.sessionErrors.WithLabelValues(appLabel, "no", "start_command").Add(1)
		return xerrors.Errorf("start: %w", err)
	}

	// Since we don't cancel the process when the session stops, we still need to tear it down if we are closing. So
	// track it here.
	if !s.trackProcess(cmd.Process, true) {
		// must be closing
		err = cmdCancel(logger, cmd.Process)
		return xerrors.Errorf("failed to track process: %w", err)
	}
	defer s.trackProcess(cmd.Process, false)

	sigs := make(chan ssh.Signal, 1)
	session.Signals(sigs)
	defer func() {
		session.Signals(nil)
		close(sigs)
	}()
	go func() {
		for sig := range sigs {
			handleSignal(logger, sig, cmd.Process, s.metrics, appLabel)
		}
	}()
	return cmd.Wait()
}

// ptySession is the interface to the ssh.Session that startPTYSession uses
// we use an interface here so that we can fake it in tests.
type ptySession interface {
	io.ReadWriter
	Context() ssh.Context
	DisablePTYEmulation()
	RawCommand() string
	Signals(chan<- ssh.Signal)
}

func (s *Server) startPTYSession(logger slog.Logger, session ptySession, appLabel string, cmd *pty.Cmd, sshPty ssh.Pty, windowSize <-chan ssh.Window) (retErr error) {
	s.metrics.sessionsTotal.WithLabelValues(appLabel, "yes").Add(1)

	ctx := session.Context()
	// Disable minimal PTY emulation set by gliderlabs/ssh (NL-to-CRNL).
	// See https://github.com/coder/coder/issues/3371.
	session.DisablePTYEmulation()

	if isLoginShell(session.RawCommand()) {
		banners := s.config.AnnouncementBanners()
		if banners != nil {
			for _, banner := range *banners {
				err := showAnnouncementBanner(session, banner)
				if err != nil {
					logger.Error(ctx, "agent failed to show announcement banner", slog.Error(err))
					s.metrics.sessionErrors.WithLabelValues(appLabel, "yes", "announcement_banner").Add(1)
					break
				}
			}
		}
	}

	if !isQuietLogin(s.fs, s.config.EnvInfo, session.RawCommand()) {
		err := showMOTD(s.fs, session, s.config.MOTDFile())
		if err != nil {
			logger.Error(ctx, "agent failed to show MOTD", slog.Error(err))
			s.metrics.sessionErrors.WithLabelValues(appLabel, "yes", "motd").Add(1)
		}
	}

	cmd.Env = append(cmd.Env, fmt.Sprintf("TERM=%s", sshPty.Term))

	// The pty package sets `SSH_TTY` on supported platforms.
	ptty, process, err := pty.Start(cmd, pty.WithPTYOption(
		pty.WithSSHRequest(sshPty),
		pty.WithLogger(slog.Stdlib(ctx, logger, slog.LevelInfo)),
	))
	if err != nil {
		s.metrics.sessionErrors.WithLabelValues(appLabel, "yes", "start_command").Add(1)
		return xerrors.Errorf("start command: %w", err)
	}
	defer func() {
		closeErr := ptty.Close()
		if closeErr != nil {
			logger.Warn(ctx, "failed to close tty", slog.Error(closeErr))
			s.metrics.sessionErrors.WithLabelValues(appLabel, "yes", "close").Add(1)
			if retErr == nil {
				retErr = closeErr
			}
		}
	}()
	sigs := make(chan ssh.Signal, 1)
	session.Signals(sigs)
	defer func() {
		session.Signals(nil)
		close(sigs)
	}()
	go func() {
		for {
			if sigs == nil && windowSize == nil {
				return
			}

			select {
			case sig, ok := <-sigs:
				if !ok {
					sigs = nil
					continue
				}
				handleSignal(logger, sig, process, s.metrics, appLabel)
			case win, ok := <-windowSize:
				if !ok {
					windowSize = nil
					continue
				}
				// #nosec G115 - Safe conversions for terminal dimensions which are expected to be within uint16 range
				resizeErr := ptty.Resize(uint16(win.Height), uint16(win.Width))
				// If the pty is closed, then command has exited, no need to log.
				if resizeErr != nil && !errors.Is(resizeErr, pty.ErrClosed) {
					logger.Warn(ctx, "failed to resize tty", slog.Error(resizeErr))
					s.metrics.sessionErrors.WithLabelValues(appLabel, "yes", "resize").Add(1)
				}
			}
		}
	}()

	go func() {
		_, err := io.Copy(ptty.InputWriter(), session)
		if err != nil {
			s.metrics.sessionErrors.WithLabelValues(appLabel, "yes", "input_io_copy").Add(1)
		}
	}()

	// We need to wait for the command output to finish copying.  It's safe to
	// just do this copy on the main handler goroutine because one of two things
	// will happen:
	//
	// 1. The command completes & closes the TTY, which then triggers an error
	//    after we've Read() all the buffered data from the PTY.
	// 2. The client hangs up, which cancels the command's Context, and go will
	//    kill the command's process.  This then has the same effect as (1).
	n, err := io.Copy(session, ptty.OutputReader())
	logger.Debug(ctx, "copy output done", slog.F("bytes", n), slog.Error(err))
	if err != nil {
		s.metrics.sessionErrors.WithLabelValues(appLabel, "yes", "output_io_copy").Add(1)
		return xerrors.Errorf("copy error: %w", err)
	}
	// We've gotten all the output, but we need to wait for the process to
	// complete so that we can get the exit code.  This returns
	// immediately if the TTY was closed as part of the command exiting.
	err = process.Wait()
	var exitErr *exec.ExitError
	// ExitErrors just mean the command we run returned a non-zero exit code, which is normal
	// and not something to be concerned about.  But, if it's something else, we should log it.
	if err != nil && !xerrors.As(err, &exitErr) {
		logger.Warn(ctx, "process wait exited with error", slog.Error(err))
		s.metrics.sessionErrors.WithLabelValues(appLabel, "yes", "wait").Add(1)
	}
	if err != nil {
		return xerrors.Errorf("process wait: %w", err)
	}
	return nil
}

func handleSignal(logger slog.Logger, ssig ssh.Signal, signaler interface{ Signal(os.Signal) error }, metrics *sshServerMetrics, appLabel string) {
	ctx := context.Background()
	sig := osSignalFrom(ssig)
	logger = logger.With(slog.F("ssh_signal", ssig), slog.F("signal", sig.String()))
	logger.Info(ctx, "received signal from client")
	err := signaler.Signal(sig)
	if err != nil {
		logger.Warn(ctx, "signaling the process failed", slog.Error(err))
		metrics.sessionErrors.WithLabelValues(appLabel, "yes", "signal").Add(1)
	}
}

func (s *Server) sftpHandler(logger slog.Logger, session ssh.Session) error {
	s.metrics.sftpConnectionsTotal.Add(1)

	ctx := session.Context()

	// Typically sftp sessions don't request a TTY, but if they do,
	// we must ensure the gliderlabs/ssh CRLF emulation is disabled.
	// Otherwise sftp will be broken. This can happen if a user sets
	// `RequestTTY force` in their SSH config.
	session.DisablePTYEmulation()

	var opts []sftp.ServerOption
	// Change current working directory to the configured
	// directory (or home directory if not set) so that SFTP
	// connections land there.
	//
	// The host EnvInfo is used here, not a container's. This is
	// correct only while SFTP is blocked for container sessions
	// (see the closeCause guard above). If container SFTP is added,
	// the container EnvInfo must be resolved and passed here.
	dir, err := s.resolveWorkingDirectory(s.config.EnvInfo)
	if err != nil {
		logger.Warn(ctx, "resolve sftp working directory failed", slog.Error(err))
	}
	if dir != "" {
		opts = append(opts, sftp.WithServerWorkingDirectory(dir))
	}

	server, err := sftp.NewServer(session, opts...)
	if err != nil {
		logger.Debug(ctx, "initialize sftp server", slog.Error(err))
		return xerrors.Errorf("initialize sftp server: %w", err)
	}
	defer server.Close()

	err = server.Serve()
	if err == nil || errors.Is(err, io.EOF) {
		// Unless we call `session.Exit(0)` here, the client won't
		// receive `exit-status` because `(*sftp.Server).Close()`
		// calls `Close()` on the underlying connection (session),
		// which actually calls `channel.Close()` because it isn't
		// wrapped. This causes sftp clients to receive a non-zero
		// exit code. Typically sftp clients don't echo this exit
		// code but `scp` on macOS does (when using the default
		// SFTP backend).
		_ = session.Exit(0)
		return nil
	}
	logger.Warn(ctx, "sftp server closed with error", slog.Error(err))
	s.metrics.sftpServerErrors.Add(1)
	_ = session.Exit(1)
	return xerrors.Errorf("sftp server closed with error: %w", err)
}

// resolveWorkingDirectory returns the working directory for a session, binding
// the server filesystem and configured directory to the shared resolver.
func (s *Server) resolveWorkingDirectory(ei usershell.EnvInfoer) (string, error) {
	return usershell.ResolveWorkingDirectory(s.fs, ei, s.config.WorkingDirectory())
}

func (s *Server) CommandEnv(ei usershell.EnvInfoer, addEnv []string) (shell, dir string, env []string, err error) {
	if ei == nil {
		ei = &usershell.SystemEnvInfo{}
	}

	currentUser, err := ei.User()
	if err != nil {
		return "", "", nil, xerrors.Errorf("get current user: %w", err)
	}
	username := currentUser.Username

	shell, err = ei.Shell(username)
	if err != nil {
		return "", "", nil, xerrors.Errorf("get user shell: %w", err)
	}

	dir, err = s.resolveWorkingDirectory(ei)
	if err != nil {
		return "", "", nil, xerrors.Errorf("resolve working dir: %w", err)
	}
	env = append(ei.Environ(), addEnv...)
	// Set login variables (see `man login`).
	env = append(env, fmt.Sprintf("USER=%s", username))
	env = append(env, fmt.Sprintf("LOGNAME=%s", username))
	env = append(env, fmt.Sprintf("SHELL=%s", shell))

	env, err = s.config.UpdateEnv(env)
	if err != nil {
		return "", "", nil, xerrors.Errorf("apply env: %w", err)
	}

	return shell, dir, env, nil
}

// CreateCommand processes raw command input with OpenSSH-like behavior.
// If the script provided is empty, it will default to the users shell.
// This injects environment variables specified by the user at launch too.
// The final argument is an interface that allows the caller to provide
// alternative implementations for the dependencies of CreateCommand.
// This is useful when creating a command to be run in a separate environment
// (for example, a Docker container). Pass in nil to use the default.
func (s *Server) CreateCommand(ctx context.Context, script string, env []string, ei usershell.EnvInfoer) (*pty.Cmd, error) {
	if ei == nil {
		ei = &usershell.SystemEnvInfo{}
	}

	shell, dir, env, err := s.CommandEnv(ei, env)
	if err != nil {
		return nil, xerrors.Errorf("prepare command env: %w", err)
	}

	// OpenSSH executes all commands with the users current shell.
	// We replicate that behavior for IDE support.
	caller := "-c"
	if runtime.GOOS == "windows" {
		caller = "/c"
	}
	name := shell
	args := []string{caller, script}

	// A preceding space is generally not idiomatic for a shebang,
	// but in Terraform it's quite standard to use <<EOF for a multi-line
	// string which would indent with spaces, so we accept it for user-ease.
	if strings.HasPrefix(strings.TrimSpace(script), "#!") {
		// If the script starts with a shebang, we should
		// execute it directly. This is useful for running
		// scripts that aren't executable.
		shebang := strings.SplitN(strings.TrimSpace(script), "\n", 2)[0]
		shebang = strings.TrimSpace(shebang)
		shebang = strings.TrimPrefix(shebang, "#!")
		words, err := shellquote.Split(shebang)
		if err != nil {
			return nil, xerrors.Errorf("split shebang: %w", err)
		}
		name = words[0]
		if len(words) > 1 {
			args = words[1:]
		} else {
			args = []string{}
		}
		args = append(args, caller, script)
	}

	// gliderlabs/ssh returns a command slice of zero
	// when a shell is requested.
	if len(script) == 0 {
		args = []string{}
		if runtime.GOOS != "windows" {
			// On Linux and macOS, we should start a login
			// shell to consume juicy environment variables!
			args = append(args, "-l")
		}
	}

	// Modify command prior to execution. This will usually be a no-op, but not
	// always. For example, to run a command in a Docker container, we need to
	// modify the command to be `docker exec -it <container> <command>`.
	modifiedName, modifiedArgs := ei.ModifyCommand(name, args...)
	// Log if the command was modified.
	if modifiedName != name && slices.Compare(modifiedArgs, args) != 0 {
		s.logger.Debug(ctx, "modified command",
			slog.F("before", append([]string{name}, args...)),
			slog.F("after", append([]string{modifiedName}, modifiedArgs...)),
		)
	}
	cmd := s.Execer.PTYCommandContext(ctx, modifiedName, modifiedArgs...)
	cmd.Dir = dir
	cmd.Env = env

	// Set SSH connection environment variables (these are also set by OpenSSH
	// and thus expected to be present by SSH clients). Since the agent does
	// networking in-memory, trying to provide accurate values here would be
	// nonsensical. For now, we hard code these values so that they're present.
	srcAddr, srcPort := "0.0.0.0", "0"
	dstAddr, dstPort := "0.0.0.0", "0"
	cmd.Env = append(cmd.Env, fmt.Sprintf("SSH_CLIENT=%s %s %s", srcAddr, srcPort, dstPort))
	cmd.Env = append(cmd.Env, fmt.Sprintf("SSH_CONNECTION=%s %s %s %s", srcAddr, srcPort, dstAddr, dstPort))

	return cmd, nil
}

// Serve starts the server to handle incoming connections on the provided
// listener.  It returns an error if no host keys are set or if there is an
// issue accepting connections.  If the listener returns UpgradedConn, then the
// client session ID will be extracted from those connections.
func (s *Server) Serve(l net.Listener) (retErr error) {
	// Ensure we're not mutating HostSigners as we're reading it.
	s.mu.RLock()
	noHostKeys := len(s.srv.HostSigners) == 0
	s.mu.RUnlock()

	if noHostKeys {
		return xerrors.New("no host keys set")
	}

	s.logger.Info(context.Background(), "started serving listener", slog.F("listen_addr", l.Addr()))
	defer func() {
		s.logger.Info(context.Background(), "stopped serving listener",
			slog.F("listen_addr", l.Addr()), slog.Error(retErr))
	}()
	defer l.Close()

	s.trackListener(l, true)
	defer s.trackListener(l, false)
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go s.handleConn(l, conn)
	}
}

// handleConn serves a single SSH connection.  l is the listener from which the
// connection was accepted.  If the conn is an UpgradedConn, then the client
// session ID will be extracted from it.
func (s *Server) handleConn(l net.Listener, c net.Conn) {
	clientSessionID := ClientSessionIDFromConn(c)
	logger := s.logger.With(
		slog.F("remote_addr", c.RemoteAddr()),
		slog.F("local_addr", c.LocalAddr()),
		slog.F("listen_addr", l.Addr()),
		slog.F("client_session_id", clientSessionID))

	registered := s.trackConn(l, c, true)
	if registered {
		// Close must wait for the completion log, including forwarding-only
		// connections that have no separate session completion report.
		defer s.trackConn(l, c, false)
	}
	defer func() {
		fields := []slog.Field{codersdk.ConnectionDirectionAgentToClient.SlogField()}
		if s.isClosing() {
			fields = append(fields, serverShutdownFields()...)
		}
		logger.Info(context.Background(), "ssh connection complete", fields...)
	}()

	defer c.Close()

	if !registered {
		// Server is closed or we no longer want
		// connections from this listener.
		logger.Info(context.Background(), "received connection after server closed")
		return
	}
	logger.Info(context.Background(), "started serving ssh connection")
	s.srv.HandleConn(c)
}

// trackListener registers the listener with the server. If the server is
// closing, the function will block until the server is closed.
//
//nolint:revive
func (s *Server) trackListener(l net.Listener, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		for s.closing != nil {
			closing := s.closing
			// Wait until close is complete before
			// serving a new listener.
			s.mu.Unlock()
			<-closing
			s.mu.Lock()
		}
		s.wg.Add(1)
		s.listeners[l] = struct{}{}
		return
	}
	s.wg.Done()
	delete(s.listeners, l)
}

// trackConn registers the connection with the server. If the server is
// closed or the listener is closed, the connection is not registered
// and should be closed.
//
//nolint:revive
func (s *Server) trackConn(l net.Listener, c net.Conn, add bool) (ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		found := false
		for ll := range s.listeners {
			if l == ll {
				found = true
				break
			}
		}
		if s.closing != nil || !found {
			// Server or listener closed.
			return false
		}
		s.wg.Add(1)
		s.conns[c] = struct{}{}
		return true
	}
	s.wg.Done()
	delete(s.conns, c)
	return true
}

// trackSession registers the session with the server. If the server is
// closing, the session is not registered and should be closed.
//
//nolint:revive
func (s *Server) trackSession(ss ssh.Session, add bool) (ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		if s.closing != nil {
			// Server closed.
			return false
		}
		s.wg.Add(1)
		s.sessions[ss] = struct{}{}
		return true
	}
	s.wg.Done()
	delete(s.sessions, ss)
	return true
}

// trackChannel registers a channel whose handler outlives its connection's
// tracking, such as a forwarded JetBrains channel. If the server is closing,
// the channel is not registered.
//
//nolint:revive // add is a control flag, matching trackConn and trackSession.
func (s *Server) trackChannel(add bool) (ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		if s.closing != nil {
			return false
		}
		s.wg.Add(1)
		return true
	}
	s.wg.Done()
	return true
}

// trackCommand registers the process with the server. If the server is
// closing, the process is not registered and should be closed.
//
//nolint:revive
func (s *Server) trackProcess(p *os.Process, add bool) (ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		if s.closing != nil {
			// Server closed.
			return false
		}
		s.wg.Add(1)
		s.processes[p] = struct{}{}
		return true
	}
	s.wg.Done()
	delete(s.processes, p)
	return true
}

// Close the server and all active connections. Server can be re-used
// after Close is done.
func (s *Server) Close() error {
	s.mu.Lock()

	// Guard against multiple calls to Close and
	// accepting new connections during close.
	if s.closing != nil {
		closing := s.closing
		s.mu.Unlock()
		<-closing
		return xerrors.New("server is closed")
	}
	s.closing = make(chan struct{})

	ctx := context.Background()

	s.logger.Debug(ctx, "closing server")

	// Stop accepting new connections.
	s.logger.Debug(ctx, "closing all active listeners", slog.F("count", len(s.listeners)))
	for l := range s.listeners {
		_ = l.Close()
	}

	// Close all active sessions to gracefully
	// terminate client connections.
	s.logger.Debug(ctx, "closing all active sessions", slog.F("count", len(s.sessions)))
	for ss := range s.sessions {
		// We call Close on the underlying channel here because we don't
		// want to send an exit status to the client (via Exit()).
		// Typically OpenSSH clients will return 255 as the exit status.
		_ = ss.Close()
	}
	s.logger.Debug(ctx, "closing all active connections", slog.F("count", len(s.conns)))
	for c := range s.conns {
		_ = c.Close()
	}

	for p := range s.processes {
		_ = cmdCancel(s.logger, p)
	}

	s.logger.Debug(ctx, "closing SSH server")
	err := s.srv.Close()

	s.mu.Unlock()

	s.logger.Debug(ctx, "closing X11 forwarding")
	_ = s.x11Forwarder.Close()

	s.logger.Debug(ctx, "waiting for all goroutines to exit")
	s.wg.Wait() // Wait for all goroutines to exit.

	s.mu.Lock()
	close(s.closing)
	s.closing = nil
	s.mu.Unlock()

	s.logger.Debug(ctx, "closing server done")

	return err
}

// Shutdown stops accepting new connections. The current implementation
// calls Close() for simplicity instead of waiting for existing
// connections to close. If the context times out, Shutdown will return
// but Close() may not have completed.
func (s *Server) Shutdown(ctx context.Context) error {
	ch := make(chan error, 1)
	go func() {
		// TODO(mafredri): Implement shutdown, SIGHUP running commands, etc.
		// For now we just close the server.
		ch <- s.Close()
	}()
	var err error
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case err = <-ch:
	}
	// Re-check for context cancellation precedence.
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return xerrors.Errorf("close server: %w", err)
	}
	return nil
}

func isLoginShell(rawCommand string) bool {
	return len(rawCommand) == 0
}

// isQuietLogin checks if the SSH server should perform a quiet login or not.
//
// https://github.com/openssh/openssh-portable/blob/25bd659cc72268f2858c5415740c442ee950049f/session.c#L816
func isQuietLogin(fs afero.Fs, ei usershell.EnvInfoer, rawCommand string) bool {
	// We are always quiet unless this is a login shell.
	if !isLoginShell(rawCommand) {
		return true
	}

	// Best effort, if we can't get the home directory,
	// we can't lookup .hushlogin.
	homedir, err := ei.HomeDir()
	if err != nil {
		return false
	}

	_, err = fs.Stat(filepath.Join(homedir, ".hushlogin"))
	return err == nil
}

// showAnnouncementBanner will write the service banner if enabled and not blank
// along with a blank line for spacing.
func showAnnouncementBanner(session io.Writer, banner codersdk.BannerConfig) error {
	if banner.Enabled && banner.Message != "" {
		// The banner supports Markdown so we might want to parse it but Markdown is
		// still fairly readable in its raw form.
		message := strings.TrimSpace(banner.Message) + "\n\n"
		return writeWithCarriageReturn(strings.NewReader(message), session)
	}
	return nil
}

// showMOTD will output the message of the day from
// the given filename to dest, if the file exists.
//
// https://github.com/openssh/openssh-portable/blob/25bd659cc72268f2858c5415740c442ee950049f/session.c#L784
func showMOTD(fs afero.Fs, dest io.Writer, filename string) error {
	if filename == "" {
		return nil
	}

	f, err := fs.Open(filename)
	if err != nil {
		if xerrors.Is(err, os.ErrNotExist) {
			// This is not an error, there simply isn't a MOTD to show.
			return nil
		}
		return xerrors.Errorf("open MOTD: %w", err)
	}
	defer f.Close()

	return writeWithCarriageReturn(f, dest)
}

// writeWithCarriageReturn writes each line with a carriage return to ensure
// that each line starts at the beginning of the terminal.
func writeWithCarriageReturn(src io.Reader, dest io.Writer) error {
	s := bufio.NewScanner(src)
	for s.Scan() {
		_, err := fmt.Fprint(dest, s.Text()+"\r\n")
		if err != nil {
			return xerrors.Errorf("write line: %w", err)
		}
	}
	if err := s.Err(); err != nil {
		return xerrors.Errorf("read line: %w", err)
	}
	return nil
}

// UpdateHostSigner updates the host signer with a new key generated from the provided seed.
// If an existing host key exists with the same algorithm, it is overwritten
func (s *Server) UpdateHostSigner(seed int64) error {
	key, err := CoderSigner(seed)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.srv.AddHostKey(key)

	return nil
}

// coderSignerCacheSize bounds the number of signers CoderSigner keeps. An agent
// uses one seed at a time, so this only matters for processes running many
// agents, such as tests.
const coderSignerCacheSize = 64

// coderSigners memoizes CoderSigner by seed. Generating the key costs tens of
// milliseconds of CPU, and the result depends only on the seed.
var coderSigners = struct {
	sync.Mutex
	bySeed map[int64]gossh.Signer
}{bySeed: make(map[int64]gossh.Signer)}

// CoderSigner generates a deterministic SSH signer based on the provided seed.
// It uses RSA with a key size of 2048 bits. Signers are memoized per seed and
// safe for concurrent use.
func CoderSigner(seed int64) (gossh.Signer, error) {
	coderSigners.Lock()
	signer, ok := coderSigners.bySeed[seed]
	coderSigners.Unlock()
	if ok {
		return signer, nil
	}

	// Clients should ignore the host key when connecting.
	// The agent needs to authenticate with coderd to SSH,
	// so SSH authentication doesn't improve security.
	coderHostKey := agentrsa.GenerateDeterministicKey(seed)

	signer, err := gossh.NewSignerFromKey(coderHostKey)
	if err != nil {
		return nil, err
	}

	coderSigners.Lock()
	defer coderSigners.Unlock()
	if len(coderSigners.bySeed) >= coderSignerCacheSize {
		// Evict an arbitrary entry to keep the cache bounded.
		for k := range coderSigners.bySeed {
			delete(coderSigners.bySeed, k)
			break
		}
	}
	coderSigners.bySeed[seed] = signer
	return signer, nil
}

type clientSessionIDContextKey struct{}

func clientSessionIDFromContext(ctx ssh.Context) string {
	id, _ := ctx.Value(clientSessionIDContextKey{}).(string)
	return id
}

// UpgradedConn is a net.Conn that has a client session ID attached.  Listeners
// can return these to augment logs for a connection with a client session ID.
type UpgradedConn interface {
	net.Conn
	ClientSessionID() string
}

func ClientSessionIDFromConn(conn net.Conn) string {
	if uc, ok := conn.(UpgradedConn); ok {
		return uc.ClientSessionID()
	}
	return ""
}

type readErrorConnContextKey struct{}

// readErrorConn records the first read error so a session can be reported as
// a network error rather than a client close. It is what ConnCallback hands to
// the SSH server, so it implements UpgradedConn to keep the client session ID
// reachable from the server's connection wrapper.
type readErrorConn struct {
	net.Conn
	clientSessionID string
	readErr         atomic.Pointer[error]
}

var _ UpgradedConn = (*readErrorConn)(nil)

func newReadErrorConn(conn net.Conn) *readErrorConn {
	return &readErrorConn{Conn: conn, clientSessionID: ClientSessionIDFromConn(conn)}
}

func (c *readErrorConn) ClientSessionID() string { return c.clientSessionID }

func (c *readErrorConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil {
		c.readErr.CompareAndSwap(nil, &err)
	}
	return n, err
}

// closedByClient reports whether the client ended the connection. The EOF is
// recorded before the SSH mux closes the channels that end its sessions.
func (c *readErrorConn) closedByClient() bool {
	if c == nil {
		return false
	}
	err := c.readErr.Load()
	return err != nil && errors.Is(*err, io.EOF)
}

// networkError returns the error the connection ended with, such as the
// tailnet TCP retry limit, or nil if it is open or either side closed it.
func (c *readErrorConn) networkError() error {
	if c == nil {
		return nil
	}
	err := c.readErr.Load()
	if err == nil || errors.Is(*err, io.EOF) || errors.Is(*err, net.ErrClosed) {
		return nil
	}
	return *err
}
