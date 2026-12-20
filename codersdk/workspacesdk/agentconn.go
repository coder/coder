package workspacesdk

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	neturl "net/url"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/go-multierror"
	"golang.org/x/crypto/ssh"
	"golang.org/x/xerrors"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/speedtest"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/healthsdk"
	"github.com/coder/coder/v2/codersdk/wsjson"
	"github.com/coder/coder/v2/tailnet"
	"github.com/coder/websocket"
)

// NewAgentConn creates a new WorkspaceAgentConn. `conn` may be unique
// to the WorkspaceAgentConn, or it may be shared in the case of coderd. If the
// conn is shared and closing it is undesirable, you may return ErrNoClose from
// opts.CloseFunc. This will ensure the underlying conn is not closed.
func NewAgentConn(conn *tailnet.Conn, opts AgentConnOptions) AgentConn {
	return &agentConn{
		Conn: conn,
		opts: opts,
	}
}

// WrapAgentConn returns an AgentConn that delegates every operation to conn and
// applies closeFunc exactly once when the logical session is closed.
//
// If conn is nil, any provided closeFunc is invoked immediately so logical
// session cleanup is not silently dropped.
func WrapAgentConn(conn AgentConn, closeFunc func() error) AgentConn {
	if conn == nil {
		if closeFunc != nil {
			_ = closeFunc()
		}
		return nil
	}
	if closeFunc == nil {
		closeFunc = func() error { return nil }
	}
	return &wrappedAgentConn{AgentConn: conn, closeFunc: closeFunc}
}

type wrappedAgentConn struct {
	AgentConn
	closeFunc func() error
	closeOnce sync.Once
	closeErr  error
}

func (c *wrappedAgentConn) Close() error {
	c.closeOnce.Do(func() {
		// Close the underlying connection before releasing the logical session so
		// the lease remains held until teardown is complete.
		c.closeErr = errors.Join(c.AgentConn.Close(), c.closeFunc())
	})
	return c.closeErr
}

const (
	// CoderChatIDHeader is the HTTP header containing the current
	// chat ID. Set by coderd on agentconn requests originating
	// from chatd.
	CoderChatIDHeader = "Coder-Chat-Id"
	// CoderAncestorChatIDsHeader is the HTTP header containing a
	// JSON array of ancestor chat UUIDs.
	CoderAncestorChatIDsHeader = "Coder-Ancestor-Chat-Ids"
)

// AgentConn represents a connection to a workspace agent.
// @typescript-ignore AgentConn
type AgentConn interface {
	AgentID() uuid.UUID
	ListACPHarnesses(ctx context.Context) ([]ACPHarness, error)
	CreateACPSession(ctx context.Context, req ACPCreateSessionRequest) (ACPSession, error)
	ReadACPSession(ctx context.Context, id ACPSessionID, opts ACPReadOptions) (ACPSessionResponse, error)
	SendACPMessage(ctx context.Context, id ACPSessionID, req ACPMessageRequest) (ACPMessageResponse, error)
	InterruptACPSession(ctx context.Context, id ACPSessionID) (ACPSession, error)
	WatchACPSession(ctx context.Context, logger slog.Logger, id ACPSessionID, opts ACPReadOptions) (<-chan ACPEvent, io.Closer, error)
	TailnetConn() *tailnet.Conn
	SetExtraHeaders(h http.Header)

	AwaitReachable(ctx context.Context) bool
	CallMCPTool(ctx context.Context, req CallMCPToolRequest) (CallMCPToolResponse, error)
	Close() error
	ContextConfig(ctx context.Context) (ContextConfigResponse, error)
	DebugLogs(ctx context.Context, opts ...DebugLogsOption) ([]byte, error)
	DebugMagicsock(ctx context.Context) ([]byte, error)
	DebugManifest(ctx context.Context) ([]byte, error)
	DialContext(ctx context.Context, network string, addr string) (net.Conn, error)
	AppHTTPClient() *http.Client
	GetPeerDiagnostics() tailnet.PeerDiagnostics
	ListContainers(ctx context.Context) (codersdk.WorkspaceAgentListContainersResponse, error)
	ListProcesses(ctx context.Context) (ListProcessesResponse, error)
	ListeningPorts(ctx context.Context) (codersdk.WorkspaceAgentListeningPortsResponse, error)
	Netcheck(ctx context.Context) (healthsdk.AgentNetcheckReport, error)
	OpenPreview(ctx context.Context, request OpenPreviewRequest) (OpenPreviewResponse, error)
	WatchPreview(ctx context.Context, logger slog.Logger, id appurl.PreviewID) (<-chan codersdk.AppPreviewWatchEvent, io.Closer, error)
	Ping(ctx context.Context) (time.Duration, bool, *ipnstate.PingResult, error)
	ProcessOutput(ctx context.Context, id string, opts *ProcessOutputOptions) (ProcessOutputResponse, error)
	PrometheusMetrics(ctx context.Context) ([]byte, error)
	ReconnectingPTY(ctx context.Context, id uuid.UUID, height uint16, width uint16, command string, initOpts ...AgentReconnectingPTYInitOption) (net.Conn, error)
	ReconnectingPTYStatus(ctx context.Context, id uuid.UUID) (ReconnectingPTYStatus, error)
	DeleteDevcontainer(ctx context.Context, devcontainerID string) error
	RecreateDevcontainer(ctx context.Context, devcontainerID string) (codersdk.Response, error)
	SignalProcess(ctx context.Context, id string, signal string) error
	StartProcess(ctx context.Context, req StartProcessRequest) (StartProcessResponse, error)
	CancelToolCall(ctx context.Context, id uuid.UUID) (CancelToolCallResponse, error)
	LS(ctx context.Context, path string, req LSRequest) (LSResponse, error)
	ResolvePath(ctx context.Context, path string) (string, error)
	ReadFile(ctx context.Context, path string, offset, limit int64) (io.ReadCloser, string, error)
	ReadFileInRoot(ctx context.Context, root, path string, offset, limit int64) (io.ReadCloser, string, error)
	ReadFileLines(ctx context.Context, path string, offset, limit int64, limits ReadFileLinesLimits) (ReadFileLinesResponse, error)
	WriteFile(ctx context.Context, path string, reader io.Reader) error
	UploadChatFile(ctx context.Context, req UploadChatFileRequest) (AgentUploadChatFileResponse, error)
	EditFiles(ctx context.Context, edits FileEditRequest) (FileEditResponse, error)
	BundleFiles(ctx context.Context, req BundleFilesRequest) ([]byte, error)
	// Deprecated: Use SSHTCPConn instead.
	SSH(ctx context.Context) (*gonet.TCPConn, error)
	SSHTCPConn(ctx context.Context) (TCPConn, error)
	SSHClient(ctx context.Context) (*ssh.Client, error)
	SSHClientOnPort(ctx context.Context, port uint16) (*ssh.Client, error)
	SSHOnPort(ctx context.Context, port uint16) (*gonet.TCPConn, error)
	Speedtest(ctx context.Context, direction speedtest.Direction, duration time.Duration) ([]speedtest.Result, error)
	WatchContainers(ctx context.Context, logger slog.Logger) (<-chan codersdk.WorkspaceAgentListContainersResponse, io.Closer, error)
	WatchGit(ctx context.Context, logger slog.Logger, chatID uuid.UUID) (*wsjson.Stream[codersdk.WorkspaceAgentGitServerMessage, codersdk.WorkspaceAgentGitClientMessage], error)
	ConnectDesktopVNC(ctx context.Context) (net.Conn, error)
	ExecuteDesktopAction(ctx context.Context, action DesktopAction) (DesktopActionResponse, error)
	StartDesktopRecording(ctx context.Context, req StartDesktopRecordingRequest) error
	StopDesktopRecording(ctx context.Context, req StopDesktopRecordingRequest) (StopDesktopRecordingResponse, error)
}

// AgentConn represents a connection to a workspace agent.
// @typescript-ignore AgentConn
type agentConn struct {
	*tailnet.Conn
	opts         AgentConnOptions
	headersMu    sync.RWMutex
	extraHeaders http.Header
}

func (c *agentConn) AgentID() uuid.UUID {
	return c.opts.AgentID
}

func (c *agentConn) TailnetConn() *tailnet.Conn {
	return c.Conn
}

func (c *agentConn) SetExtraHeaders(h http.Header) {
	c.headersMu.Lock()
	c.extraHeaders = h
	c.headersMu.Unlock()
}

// @typescript-ignore AgentConnOptions
type AgentConnOptions struct {
	AgentID   uuid.UUID
	CloseFunc func() error
	Logger    slog.Logger
}

func (c *agentConn) agentAddress() netip.Addr {
	return tailnet.TailscaleServicePrefix.AddrFromUUID(c.opts.AgentID)
}

// AwaitReachable waits for the agent to be reachable.
func (c *agentConn) AwaitReachable(ctx context.Context) bool {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	return c.Conn.AwaitReachable(ctx, c.agentAddress())
}

// Ping pings the agent and returns the round-trip time.
// The bool returns true if the ping was made P2P.
func (c *agentConn) Ping(ctx context.Context) (time.Duration, bool, *ipnstate.PingResult, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	return c.Conn.Ping(ctx, c.agentAddress())
}

// Close ends the connection to the workspace agent.
func (c *agentConn) Close() error {
	var cerr error
	if c.opts.CloseFunc != nil {
		cerr = c.opts.CloseFunc()
		if xerrors.Is(cerr, ErrSkipClose) {
			return nil
		}
	}
	if cerr != nil {
		return multierror.Append(cerr, c.Conn.Close())
	}
	return c.Conn.Close()
}

// AgentReconnectingPTYInit initializes a new reconnecting PTY session.
// @typescript-ignore AgentReconnectingPTYInit
type AgentReconnectingPTYInit struct {
	ID      uuid.UUID
	Height  uint16
	Width   uint16
	Command string
	// Container, if set, will attempt to exec into a running container visible to the agent.
	// This should be a unique container ID (implementation-dependent).
	Container string
	// ContainerUser, if set, will set the target user when execing into a container.
	// This can be a username or UID, depending on the underlying implementation.
	// This is ignored if Container is not set.
	ContainerUser string

	BackendType string
}

// AgentReconnectingPTYInitOption is a functional option for AgentReconnectingPTYInit.
type AgentReconnectingPTYInitOption func(*AgentReconnectingPTYInit)

// AgentReconnectingPTYInitWithContainer sets the container and container user for the reconnecting PTY session.
func AgentReconnectingPTYInitWithContainer(container, containerUser string) AgentReconnectingPTYInitOption {
	return func(init *AgentReconnectingPTYInit) {
		init.Container = container
		init.ContainerUser = containerUser
	}
}

// ReconnectingPTYRequest is sent from the client to the server
// to pipe data to a PTY.
// @typescript-ignore ReconnectingPTYRequest
type ReconnectingPTYRequest struct {
	Data   string `json:"data,omitempty"`
	Height uint16 `json:"height,omitempty"`
	Width  uint16 `json:"width,omitempty"`
}

// ReconnectingPTYStatus describes a reconnecting PTY session on the agent.
// @typescript-ignore ReconnectingPTYStatus
type ReconnectingPTYStatus struct {
	// Exited is true once the session's process has exited on its own. An
	// exited session does not start its command again on reconnect.
	Exited bool `json:"exited"`
	// ExitCode is the process's exit code, if known.
	ExitCode *int `json:"exit_code,omitempty"`
}

// ReconnectingPTY spawns a new reconnecting terminal session.
// `ReconnectingPTYRequest` should be JSON marshaled and written to the returned net.Conn.
// Raw terminal output will be read from the returned net.Conn.
func (c *agentConn) ReconnectingPTY(ctx context.Context, id uuid.UUID, height, width uint16, command string, initOpts ...AgentReconnectingPTYInitOption) (net.Conn, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	if !c.AwaitReachable(ctx) {
		return nil, xerrors.Errorf("workspace agent not reachable in time: %v", ctx.Err())
	}

	c.headersMu.RLock()
	extraHeaders := c.extraHeaders.Clone()
	c.headersMu.RUnlock()

	addr := netip.AddrPortFrom(c.agentAddress(), AgentHTTPAPIServerPort)
	conn, err := DialTCPUpgrade(ctx, addr.String(), c.apiClient(ctx), extraHeaders, AgentReconnectingPTYPort)
	if errors.Is(err, ErrAgentTCPUpgradeUnsupported) {
		// Fall back to dialing the port directly.
		conn, err = c.DialContextTCP(ctx, netip.AddrPortFrom(c.agentAddress(), AgentReconnectingPTYPort))
	}
	if err != nil {
		return nil, err
	}
	rptyInit := AgentReconnectingPTYInit{
		ID:      id,
		Height:  height,
		Width:   width,
		Command: command,
	}
	for _, o := range initOpts {
		o(&rptyInit)
	}
	if err := writePTYInit(ctx, conn, rptyInit); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func writePTYInit(ctx context.Context, conn net.Conn, init AgentReconnectingPTYInit) error {
	data, err := json.Marshal(init)
	if err != nil {
		return err
	}
	data = append(make([]byte, 2), data...)
	// #nosec G115 - Safe conversion as the data length is expected to be within uint16 range for PTY initialization
	binary.LittleEndian.PutUint16(data, uint16(len(data)-2))

	// An upgraded connection does not implement write deadlines. Close it
	// to interrupt a stalled init write, but detach cancellation before
	// returning the established session to the caller.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	_, err = conn.Write(data)
	if !stop() {
		return ctx.Err()
	}
	return err
}

// SSH pipes the SSH protocol over the returned gonet.TCPConn.
// This connects to the built-in SSH server in the workspace agent.
func (c *agentConn) SSH(ctx context.Context) (*gonet.TCPConn, error) {
	return c.SSHOnPort(ctx, AgentSSHPort)
}

// SSHTCPConn makes an HTTP request with the client session ID that then
// upgrades into an SSH connection.  If the agent does not support the endpoint,
// falls back to dialing the port directly.
func (c *agentConn) SSHTCPConn(ctx context.Context) (TCPConn, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	if !c.AwaitReachable(ctx) {
		return nil, xerrors.Errorf("workspace agent not reachable in time: %v", ctx.Err())
	}

	c.SendConnectedTelemetry(c.agentAddress(), tailnet.TelemetryApplicationSSH)

	c.headersMu.RLock()
	extraHeaders := c.extraHeaders.Clone()
	c.headersMu.RUnlock()

	addr := netip.AddrPortFrom(c.agentAddress(), AgentHTTPAPIServerPort)
	conn, err := DialTCPUpgrade(ctx, addr.String(), c.apiClient(ctx), extraHeaders, AgentStandardSSHPort)
	if errors.Is(err, ErrAgentTCPUpgradeUnsupported) {
		// Fall back to dialing the port directly.
		return c.DialContextTCP(ctx, netip.AddrPortFrom(c.agentAddress(), AgentStandardSSHPort))
	}
	return conn, err
}

// SSHOnPort pipes the SSH protocol over the returned net.Conn.
// This connects to the built-in SSH server in the workspace agent on the specified port.
func (c *agentConn) SSHOnPort(ctx context.Context, port uint16) (*gonet.TCPConn, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	if !c.AwaitReachable(ctx) {
		return nil, xerrors.Errorf("workspace agent not reachable in time: %v", ctx.Err())
	}

	c.SendConnectedTelemetry(c.agentAddress(), tailnet.TelemetryApplicationSSH)
	return c.DialContextTCP(ctx, netip.AddrPortFrom(c.agentAddress(), port))
}

// SSHClient makes an HTTP request with the client session ID that then upgrades
// into an SSH client connection.  If the agent does not support the endpoint,
// falls back to dialing the port directly.
func (c *agentConn) SSHClient(ctx context.Context) (*ssh.Client, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	netConn, err := c.SSHTCPConn(ctx)
	if err != nil {
		return nil, xerrors.Errorf("ssh: %w", err)
	}

	sshConn, channels, requests, err := ssh.NewClientConn(netConn, "localhost:22", &ssh.ClientConfig{
		// SSH host validation isn't helpful, because obtaining a peer
		// connection already signifies user-intent to dial a workspace.
		// #nosec
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		return nil, xerrors.Errorf("ssh conn: %w", err)
	}

	return ssh.NewClient(sshConn, channels, requests), nil
}

// SSHClientOnPort calls SSH to create a client on a specific port
func (c *agentConn) SSHClientOnPort(ctx context.Context, port uint16) (*ssh.Client, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	netConn, err := c.SSHOnPort(ctx, port)
	if err != nil {
		return nil, xerrors.Errorf("ssh: %w", err)
	}

	sshConn, channels, requests, err := ssh.NewClientConn(netConn, "localhost:22", &ssh.ClientConfig{
		// SSH host validation isn't helpful, because obtaining a peer
		// connection already signifies user-intent to dial a workspace.
		// #nosec
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		return nil, xerrors.Errorf("ssh conn: %w", err)
	}

	return ssh.NewClient(sshConn, channels, requests), nil
}

type TCPConn interface {
	net.Conn
	CloseWrite() error
}

var ErrAgentTCPUpgradeUnsupported = xerrors.New("agent does not support the tcp upgrade endpoint")

// DialTCPUpgrade dials the agent's /tcp HTTP endpoint which allows sending
// extra data to the agent via headers.  These must include the client session
// ID or the connection will be refused.  The agent will then upgrade the
// connection based on the port.  Returns ErrAgentTCPUpgradeUnsupported if the
// agent does not support the endpoint.
func DialTCPUpgrade(ctx context.Context, addr string, client *http.Client, headers http.Header, port uint16) (TCPConn, error) {
	apiURL := fmt.Sprintf("http://%s/api/v0/tcp/%d", addr, port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, xerrors.Errorf("new http api request to %q: %w", apiURL, err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")

	// The client session ID baggage is found in the extra headers.
	for k, v := range headers {
		req.Header[k] = v
	}

	//nolint:bodyclose // On success the caller is responsible for closing.
	resp, err := client.Do(req)
	if err != nil {
		return nil, xerrors.Errorf("do upgrade request to %q: %w", apiURL, err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = resp.Body.Close()
		return nil, ErrAgentTCPUpgradeUnsupported
	}

	respBody := resp.Body
	conn, ok := respBody.(rawConn)
	if !ok {
		_ = respBody.Close()
		return nil, xerrors.Errorf("response body is not a rawConn: %T", respBody)
	}

	return &upgradedConn{
		rawConn:    conn,
		remoteAddr: upgradeAddr{"tcp", addr},
		// For now setting a fake local address.
		localAddr: upgradeAddr{"ssh", "ssh"},
	}, nil
}

type rawConn interface {
	io.ReadWriteCloser
	CloseWrite() error
}

type upgradedConn struct {
	rawConn
	remoteAddr net.Addr
	localAddr  net.Addr
}

func (u *upgradedConn) LocalAddr() net.Addr              { return u.localAddr }
func (u *upgradedConn) RemoteAddr() net.Addr             { return u.remoteAddr }
func (*upgradedConn) SetDeadline(_ time.Time) error      { return nil }
func (*upgradedConn) SetReadDeadline(_ time.Time) error  { return nil }
func (*upgradedConn) SetWriteDeadline(_ time.Time) error { return nil }

type upgradeAddr struct {
	network string
	addr    string
}

func (u upgradeAddr) Network() string { return u.network }
func (u upgradeAddr) String() string  { return u.addr }

// Speedtest runs a speedtest against the workspace agent.
func (c *agentConn) Speedtest(ctx context.Context, direction speedtest.Direction, duration time.Duration) ([]speedtest.Result, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	if !c.AwaitReachable(ctx) {
		return nil, xerrors.Errorf("workspace agent not reachable in time: %v", ctx.Err())
	}

	c.SendConnectedTelemetry(c.agentAddress(), tailnet.TelemetryApplicationSpeedtest)
	speedConn, err := c.DialContextTCP(ctx, netip.AddrPortFrom(c.agentAddress(), AgentSpeedtestPort))
	if err != nil {
		return nil, xerrors.Errorf("dial speedtest: %w", err)
	}

	results, err := speedtest.RunClientWithConn(direction, duration, speedConn)
	if err != nil {
		return nil, xerrors.Errorf("run speedtest: %w", err)
	}

	return results, err
}

// DialContext dials the address provided in the workspace agent.
// The network must be "tcp" or "udp".
func (c *agentConn) DialContext(ctx context.Context, network string, addr string) (net.Conn, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	if !c.AwaitReachable(ctx) {
		return nil, xerrors.Errorf("workspace agent not reachable in time: %v", ctx.Err())
	}

	_, rawPort, _ := net.SplitHostPort(addr)
	port, _ := strconv.ParseUint(rawPort, 10, 16)
	ipp := netip.AddrPortFrom(c.agentAddress(), uint16(port))

	switch network {
	case "tcp":
		return c.DialContextTCP(ctx, ipp)
	case "udp":
		return c.DialContextUDP(ctx, ipp)
	default:
		return nil, xerrors.Errorf("unknown network %q", network)
	}
}

// AppHTTPClient returns an HTTP client for reaching HTTP apps served by this
// workspace agent. Redirects are blocked to prevent misuse.
func (c *agentConn) AppHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			// Disable keep-alives so these short-lived clients don't leave
			// idle connections (and their goroutines) lingering after they're
			// discarded.
			DisableKeepAlives: true,
			// Host locked to agent, port from URL.
			DialContext: c.DialContext,
		},
	}
}

// ListeningPorts lists the ports that are currently in use by the workspace.
func (c *agentConn) ListeningPorts(ctx context.Context) (codersdk.WorkspaceAgentListeningPortsResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/api/v0/listening-ports", nil)
	if err != nil {
		return codersdk.WorkspaceAgentListeningPortsResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return codersdk.WorkspaceAgentListeningPortsResponse{}, readAgentError(res)
	}

	var resp codersdk.WorkspaceAgentListeningPortsResponse
	return resp, decodeAgentJSON(res, &resp)
}

// ReconnectingPTYStatus reports whether the reconnecting PTY session with the
// given ID has exited. Agents without the endpoint, and sessions the agent does
// not know about, return an error.
func (c *agentConn) ReconnectingPTYStatus(ctx context.Context, id uuid.UUID) (ReconnectingPTYStatus, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/api/v0/reconnecting-pty/"+id.String(), nil)
	if err != nil {
		return ReconnectingPTYStatus{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ReconnectingPTYStatus{}, readAgentError(res)
	}

	var resp ReconnectingPTYStatus
	return resp, decodeAgentJSON(res, &resp)
}

// Netcheck returns a network check report from the workspace agent.
func (c *agentConn) Netcheck(ctx context.Context) (healthsdk.AgentNetcheckReport, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/api/v0/netcheck", nil)
	if err != nil {
		return healthsdk.AgentNetcheckReport{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return healthsdk.AgentNetcheckReport{}, readAgentError(res)
	}

	var resp healthsdk.AgentNetcheckReport
	return resp, decodeAgentJSON(res, &resp)
}

// DebugMagicsock makes a request to the workspace agent's magicsock debug endpoint.
func (c *agentConn) DebugMagicsock(ctx context.Context) ([]byte, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/debug/magicsock", nil)
	if err != nil {
		return nil, xerrors.Errorf("do request: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, readAgentError(res)
	}
	defer res.Body.Close()
	bs, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, xerrors.Errorf("read response body: %w", err)
	}
	return bs, nil
}

// DebugManifest returns the agent's in-memory manifest. Unfortunately this must
// be returns as a []byte to avoid an import cycle.
func (c *agentConn) DebugManifest(ctx context.Context) ([]byte, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/debug/manifest", nil)
	if err != nil {
		return nil, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, readAgentError(res)
	}
	bs, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, xerrors.Errorf("read response body: %w", err)
	}
	return bs, nil
}

// BundleFilesRequest configures a workspace-side file collection.
type BundleFilesRequest struct {
	Paths []string `json:"paths"`
}

// BundleFilesManifest is the manifest.json of the archive returned by
// BundleFiles.
type BundleFilesManifest struct {
	Requested []string                   `json:"requested"`
	Files     []BundleFilesManifestEntry `json:"files"`
	Errors    []BundleFilesManifestError `json:"errors"`
	Truncated bool                       `json:"truncated"`
	Limits    BundleFilesLimits          `json:"limits"`
}

// BundleFilesManifestEntry describes one file collected into the archive.
type BundleFilesManifestEntry struct {
	Requested    string    `json:"requested"`
	Path         string    `json:"path"`
	ArchivePath  string    `json:"archive_path"`
	Size         int64     `json:"size"`
	ModTime      time.Time `json:"mod_time"`
	BytesWritten int64     `json:"bytes_written"`
	Truncated    bool      `json:"truncated"`
}

// BundleFilesManifestError records a path that could not be collected.
type BundleFilesManifestError struct {
	Requested string `json:"requested"`
	Path      string `json:"path,omitempty"`
	Reason    string `json:"reason"`
}

// BundleFilesLimits are the collection limits the agent applied.
type BundleFilesLimits struct {
	MaxFiles        int   `json:"max_files"`
	MaxBytesPerFile int64 `json:"max_bytes_per_file"`
	MaxTotalBytes   int64 `json:"max_total_bytes"`
}

// bundleFilesResponseMaxBytes guards against a misbehaving agent; the
// agent itself caps collection at 100 MiB.
const bundleFilesResponseMaxBytes int64 = 110 * 1024 * 1024

// BundleFiles returns a tar archive of explicitly requested workspace
// files.
func (c *agentConn) BundleFiles(ctx context.Context, req BundleFilesRequest) ([]byte, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequestWithOptions(ctx, http.MethodPost, "/api/v0/bundle-files", req, agentRequestOptions{
		maxResponseBytes: bundleFilesResponseMaxBytes,
	})
	if err != nil {
		return nil, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, readAgentError(res)
	}
	bs, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, xerrors.Errorf("read response body: %w", err)
	}
	return bs, nil
}

// DebugLogsOption configures a DebugLogs request.
type DebugLogsOption func(*debugLogsConfig)

type debugLogsConfig struct {
	after time.Time
}

// WithLogsAfter also returns rotated logs modified at or after t, separated by
// boundary markers (100 MiB combined cap).
func WithLogsAfter(t time.Time) DebugLogsOption {
	return func(c *debugLogsConfig) { c.after = t }
}

// debugLogsResponseMaxBytes matches the agent's combined cap on the logs
// it returns, section headers included.
const debugLogsResponseMaxBytes int64 = 100 << 20

// DebugLogs returns up to 10 MiB of the active agent log. Pass WithLogsAfter to
// also include rotated logs.
func (c *agentConn) DebugLogs(ctx context.Context, opts ...DebugLogsOption) ([]byte, error) {
	var cfg debugLogsConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequestWithOptions(ctx, http.MethodGet, debugLogsPath(cfg.after), nil, agentRequestOptions{
		maxResponseBytes: debugLogsResponseMaxBytes,
	})
	if err != nil {
		return nil, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, readAgentError(res)
	}
	bs, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, xerrors.Errorf("read response body: %w", err)
	}
	return bs, nil
}

func debugLogsPath(after time.Time) string {
	query := neturl.Values{}
	if !after.IsZero() {
		query.Set("after", after.UTC().Format(time.RFC3339Nano))
	}
	return agentAPIPath("/debug/logs", query)
}

// PrometheusMetrics returns a response from the agent's prometheus metrics endpoint
func (c *agentConn) PrometheusMetrics(ctx context.Context) ([]byte, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/debug/prometheus", nil)
	if err != nil {
		return nil, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, readAgentError(res)
	}
	bs, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, xerrors.Errorf("read response body: %w", err)
	}
	return bs, nil
}

// ListContainers returns a response from the agent's containers endpoint
func (c *agentConn) ListContainers(ctx context.Context) (codersdk.WorkspaceAgentListContainersResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/api/v0/containers", nil)
	if err != nil {
		return codersdk.WorkspaceAgentListContainersResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return codersdk.WorkspaceAgentListContainersResponse{}, readAgentError(res)
	}
	var resp codersdk.WorkspaceAgentListContainersResponse
	return resp, decodeAgentJSON(res, &resp)
}

func (c *agentConn) WatchContainers(ctx context.Context, logger slog.Logger) (<-chan codersdk.WorkspaceAgentListContainersResponse, io.Closer, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	host := net.JoinHostPort(c.agentAddress().String(), strconv.Itoa(AgentHTTPAPIServerPort))
	url := fmt.Sprintf("http://%s%s", host, "/api/v0/containers/watch")

	conn, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient: c.apiClient(ctx),

		// We want `NoContextTakeover` compression to balance improving
		// bandwidth cost/latency with minimal memory usage overhead.
		CompressionMode: websocket.CompressionNoContextTakeover,
	})
	if err != nil {
		if res == nil {
			return nil, nil, err
		}
		return nil, nil, readAgentError(res)
	}
	if res != nil && res.Body != nil {
		defer res.Body.Close()
	}

	// When a workspace has a few devcontainers running, or a single devcontainer
	// has a large amount of apps, then each payload can easily exceed 32KiB.
	// We up the limit to 4MiB to give us plenty of headroom for workspaces that
	// have lots of dev containers with lots of apps.
	conn.SetReadLimit(1 << 22) // 4MiB

	d := wsjson.NewDecoder[codersdk.WorkspaceAgentListContainersResponse](conn, websocket.MessageText, logger)
	return d.Chan(), d, nil
}

// WatchGit opens a bidirectional WebSocket to the agent's git watch
// endpoint and returns a stream for sending subscribe/refresh messages
// and receiving change notifications.
func (c *agentConn) WatchGit(ctx context.Context, logger slog.Logger, chatID uuid.UUID) (*wsjson.Stream[codersdk.WorkspaceAgentGitServerMessage, codersdk.WorkspaceAgentGitClientMessage], error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	host := net.JoinHostPort(c.agentAddress().String(), strconv.Itoa(AgentHTTPAPIServerPort))

	dialOpts := &websocket.DialOptions{
		HTTPClient:      c.apiClient(ctx),
		CompressionMode: websocket.CompressionNoContextTakeover,
	}
	c.headersMu.RLock()
	if len(c.extraHeaders) > 0 {
		dialOpts.HTTPHeader = c.extraHeaders.Clone()
	}
	c.headersMu.RUnlock()

	url := fmt.Sprintf("http://%s%s", host, "/api/v0/git/watch")
	if chatID != uuid.Nil {
		url += "?chat_id=" + chatID.String()
	}

	conn, res, err := websocket.Dial(ctx, url, dialOpts)
	if err != nil {
		if res == nil {
			return nil, err
		}
		return nil, readAgentError(res)
	}
	if res != nil && res.Body != nil {
		defer res.Body.Close()
	}

	conn.SetReadLimit(1 << 22) // 4MiB

	return wsjson.NewStream[
		codersdk.WorkspaceAgentGitServerMessage,
		codersdk.WorkspaceAgentGitClientMessage,
	](conn, websocket.MessageText, websocket.MessageText, logger), nil
}

// ConnectDesktopVNC opens a WebSocket to the agent's desktop endpoint and
// returns a net.Conn carrying raw RFB (VNC) binary data.
func (c *agentConn) ConnectDesktopVNC(ctx context.Context) (net.Conn, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	host := net.JoinHostPort(c.agentAddress().String(), strconv.Itoa(AgentHTTPAPIServerPort))

	dialOpts := &websocket.DialOptions{
		HTTPClient:      c.apiClient(ctx),
		CompressionMode: websocket.CompressionDisabled,
	}
	c.headersMu.RLock()
	if len(c.extraHeaders) > 0 {
		dialOpts.HTTPHeader = c.extraHeaders.Clone()
	}
	c.headersMu.RUnlock()

	url := fmt.Sprintf("http://%s/api/v0/desktop/vnc", host)
	conn, res, err := websocket.Dial(ctx, url, dialOpts)
	if err != nil {
		if res == nil {
			return nil, err
		}
		return nil, readAgentError(res)
	}
	if res != nil && res.Body != nil {
		defer res.Body.Close()
	}

	// No read limit — RFB framebuffer updates can be large.
	conn.SetReadLimit(-1)

	return websocket.NetConn(ctx, conn, websocket.MessageBinary), nil
}

// DesktopAction is the request body for the desktop action
// endpoint.
type DesktopAction struct {
	Action          string  `json:"action"`
	Coordinate      *[2]int `json:"coordinate,omitempty"`
	StartCoordinate *[2]int `json:"start_coordinate,omitempty"`
	Text            *string `json:"text,omitempty"`
	Duration        *int    `json:"duration,omitempty"`
	ScrollAmount    *int    `json:"scroll_amount,omitempty"`
	ScrollDirection *string `json:"scroll_direction,omitempty"`
	// Along with `scaled_height`, carries the declared model-facing desktop
	// geometry used for screenshot sizing and coordinate mapping.
	ScaledWidth  *int `json:"scaled_width,omitempty"`
	ScaledHeight *int `json:"scaled_height,omitempty"`
}

// DesktopActionResponse is the response from the desktop action
// endpoint.
type DesktopActionResponse struct {
	Output           string `json:"output,omitempty"`
	ScreenshotData   string `json:"screenshot_data,omitempty"`
	ScreenshotWidth  int    `json:"screenshot_width,omitempty"`
	ScreenshotHeight int    `json:"screenshot_height,omitempty"`
}

// StartDesktopRecordingRequest is the request body for starting a
// desktop recording session.
type StartDesktopRecordingRequest struct {
	RecordingID string `json:"recording_id"`
}

// StopDesktopRecordingRequest is the request body for stopping a
// desktop recording session.
type StopDesktopRecordingRequest struct {
	RecordingID string `json:"recording_id"`
}

// StopDesktopRecordingResponse wraps the response from stopping a
// desktop recording. Body contains the recording data as a
// multipart/mixed stream. ContentType holds the Content-Type
// header (including boundary) so callers can parse the body.
type StopDesktopRecordingResponse struct {
	Body        io.ReadCloser
	ContentType string
}

// MaxRecordingSize is the largest desktop recording (in bytes)
// that will be accepted. Used by both the agent-side stop handler
// and the server-side storage pipeline.
const MaxRecordingSize = 100 << 20 // 100 MB

// MaxThumbnailSize is the largest thumbnail (in bytes) that will
// be accepted. Applied both agent-side (before streaming) and
// server-side (when parsing multipart parts).
const MaxThumbnailSize = 10 << 20 // 10 MB

// ExecuteDesktopAction executes a mouse/keyboard/scroll action on the
// agent's desktop.
func (c *agentConn) ExecuteDesktopAction(ctx context.Context, action DesktopAction) (DesktopActionResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	resp, err := c.apiRequestWithOptions(ctx, http.MethodPost, "/api/v0/desktop/action", action, agentRequestOptions{
		header: http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		return DesktopActionResponse{}, xerrors.Errorf("action request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return DesktopActionResponse{}, readAgentError(resp)
	}

	var result DesktopActionResponse
	if err := decodeAgentJSON(resp, &result); err != nil {
		return DesktopActionResponse{}, xerrors.Errorf("decode action response: %w", err)
	}
	return result, nil
}

// StartDesktopRecording starts a desktop recording session on the
// agent with the given recording ID. The recording ID is
// caller-provided and must be unique. Idempotent — if the ID is
// already recording, returns success.
func (c *agentConn) StartDesktopRecording(ctx context.Context, req StartDesktopRecordingRequest) error {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodPost, "/api/v0/desktop/recording/start", req)
	if err != nil {
		return xerrors.Errorf("start recording request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return readAgentError(res)
	}
	return nil
}

// StopDesktopRecording stops a desktop recording session on the
// agent and returns the recording as a StopDesktopRecordingResponse.
// The response body is a multipart/mixed stream containing the
// video (and optionally a JPEG thumbnail). The caller is
// responsible for closing the returned Body. Idempotent — safe
// to call on an already-stopped recording.
func (c *agentConn) StopDesktopRecording(ctx context.Context, req StopDesktopRecordingRequest) (StopDesktopRecordingResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequestWithOptions(ctx, http.MethodPost, "/api/v0/desktop/recording/stop", req, agentRequestOptions{
		// The multipart framing adds a little to the video and thumbnail.
		maxResponseBytes: MaxRecordingSize + MaxThumbnailSize + 1<<20,
	})
	if err != nil {
		return StopDesktopRecordingResponse{}, xerrors.Errorf("stop recording request: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return StopDesktopRecordingResponse{}, readAgentError(res)
	}
	// Caller is responsible for closing res.Body.
	return StopDesktopRecordingResponse{
		Body:        res.Body,
		ContentType: res.Header.Get("Content-Type"),
	}, nil
}

// DeleteDevcontainer deletes the provided devcontainer.
// This is a blocking call and will wait for the container to be deleted.
func (c *agentConn) DeleteDevcontainer(ctx context.Context, devcontainerID string) error {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodDelete, "/api/v0/containers/devcontainers/"+devcontainerID, nil)
	if err != nil {
		return xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return readAgentError(res)
	}
	return nil
}

// RecreateDevcontainer recreates a devcontainer with the given container.
// This is a blocking call and will wait for the container to be recreated.
func (c *agentConn) RecreateDevcontainer(ctx context.Context, devcontainerID string) (codersdk.Response, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodPost, "/api/v0/containers/devcontainers/"+devcontainerID+"/recreate", nil)
	if err != nil {
		return codersdk.Response{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		return codersdk.Response{}, readAgentError(res)
	}
	var m codersdk.Response
	if err := decodeAgentJSON(res, &m); err != nil {
		return codersdk.Response{}, xerrors.Errorf("decode response body: %w", err)
	}
	return m, nil
}

// StartProcessRequest is the request body for starting a
// process on the workspace agent.
type StartProcessRequest struct {
	Command    string            `json:"command"`
	WorkDir    string            `json:"workdir,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Background bool              `json:"background,omitempty"`
	// The wait timeout in milliseconds after the process starts. See
	// ProcessOutputOptions.TimeoutFromStartProcess. Not allowed with `background`.
	TimeoutMs int64 `json:"timeout_ms,omitempty"`
}

// StartProcessResponse is returned when a process is started.
type StartProcessResponse struct {
	ID      string `json:"id"`
	Started bool   `json:"started"`
}

// ListProcessesResponse contains information about tracked
// processes on the workspace agent.
type ListProcessesResponse struct {
	Processes []ProcessInfo `json:"processes"`
}

// ProcessInfo describes a tracked process on the agent.
type ProcessInfo struct {
	ID         string `json:"id"`
	Command    string `json:"command"`
	WorkDir    string `json:"workdir,omitempty"`
	Background bool   `json:"background"`
	Running    bool   `json:"running"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	StartedAt  int64  `json:"started_at_unix"`
	ExitedAt   *int64 `json:"exited_at_unix,omitempty"`
}

// ProcessOutputResponse contains the output of a process.
type ProcessOutputResponse struct {
	Output    string             `json:"output"`
	Truncated *ProcessTruncation `json:"truncated,omitempty"`
	Running   bool               `json:"running"`
	ExitCode  *int               `json:"exit_code,omitempty"`
	Command   string             `json:"command,omitempty"`
	TimedOut  bool               `json:"timed_out,omitempty"` // running past StartProcessRequest.TimeoutMs
	Canceled  bool               `json:"canceled,omitempty"`  // its tool call was canceled while it ran
}

// ProcessOutputOptions configures blocking behavior for
// process output retrieval.
type ProcessOutputOptions struct {
	// Wait enables blocking mode. When true, the request
	// blocks until the process exits or the context expires.
	Wait bool
	// TimeoutFromStartProcess also ends a blocking wait at
	// StartProcessRequest.TimeoutMs.
	TimeoutFromStartProcess bool
}

// ProcessTruncation describes how process output was truncated.
type ProcessTruncation struct {
	OriginalBytes int    `json:"original_bytes"`
	RetainedBytes int    `json:"retained_bytes"`
	OmittedBytes  int    `json:"omitted_bytes"`
	Strategy      string `json:"strategy"`
}

// SignalProcessRequest is the request body for signaling a
// process on the workspace agent.
type SignalProcessRequest struct {
	Signal string `json:"signal"`
}

type LSRequest struct {
	// e.g. [], ["repos", "coder"],
	Path []string `json:"path"`
	// Whether the supplied path is relative to the user's home directory,
	// or the root directory.
	Relativity LSRelativity `json:"relativity"`
}

type LSRelativity string

const (
	LSRelativityRoot LSRelativity = "root"
	LSRelativityHome LSRelativity = "home"
)

type LSResponse struct {
	AbsolutePath []string `json:"absolute_path"`
	// Returned so clients can display the full path to the user, and
	// copy it to configure file sync
	// e.g. Windows: "C:\\Users\\coder"
	//      Linux: "/home/coder"
	AbsolutePathString string   `json:"absolute_path_string"`
	Contents           []LSFile `json:"contents"`
}

type LSFile struct {
	Name string `json:"name"`
	// e.g. "C:\\Users\\coder\\hello.txt"
	//      "/home/coder/hello.txt"
	AbsolutePathString string `json:"absolute_path_string"`
	IsDir              bool   `json:"is_dir"`
}

// LS lists a directory.
func (c *agentConn) LS(ctx context.Context, path string, req LSRequest) (LSResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	res, err := c.apiRequestWithOptions(ctx, http.MethodPost, agentAPIPath("/api/v0/list-directory", neturl.Values{
		"path": []string{path},
	}), req, agentRequestOptions{maxResponseValues: lsResponseMaxValues})
	if err != nil {
		return LSResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return LSResponse{}, readAgentError(res)
	}

	var m LSResponse
	if err := decodeAgentJSON(res, &m); err != nil {
		return LSResponse{}, xerrors.Errorf("decode response body: %w", err)
	}
	return m, nil
}

// ResolvePathResponse is the response from the agent's path-resolution endpoint.
type ResolvePathResponse struct {
	ResolvedPath string `json:"resolved_path"`
}

// ResolvePath resolves the existing portion of an absolute path through any
// symlinks and preserves missing trailing components.
func (c *agentConn) ResolvePath(ctx context.Context, path string) (string, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	res, err := c.apiRequest(ctx, http.MethodGet, agentAPIPath("/api/v0/resolve-path", neturl.Values{
		"path": []string{path},
	}), nil)
	if err != nil {
		return "", xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", readAgentError(res)
	}

	var m ResolvePathResponse
	if err := decodeAgentJSON(res, &m); err != nil {
		return "", xerrors.Errorf("decode response body: %w", err)
	}
	return m.ResolvedPath, nil
}

// ReadFileLines reads a file with line-based offset and limit, returning
// line-numbered content with safety limits.
func (c *agentConn) ReadFileLines(ctx context.Context, path string, offset, limit int64, limits ReadFileLinesLimits) (ReadFileLinesResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	// The requested byte budget applies before JSON escaping, which can
	// expand a byte to six characters. Keep the default for small reads.
	var opts agentRequestOptions
	if limits.MaxResponseBytes >= int(agentResponseMaxBytes)/6 {
		opts.maxResponseBytes = 64 << 20
	}
	res, err := c.apiRequestWithOptions(ctx, http.MethodGet, agentAPIPath("/api/v0/read-file-lines", neturl.Values{
		"path":               []string{path},
		"offset":             []string{strconv.FormatInt(offset, 10)},
		"limit":              []string{strconv.FormatInt(limit, 10)},
		"max_file_size":      []string{strconv.FormatInt(limits.MaxFileSize, 10)},
		"max_line_bytes":     []string{strconv.Itoa(limits.MaxLineBytes)},
		"max_response_lines": []string{strconv.Itoa(limits.MaxResponseLines)},
		"max_response_bytes": []string{strconv.Itoa(limits.MaxResponseBytes)},
	}), nil, opts)
	if err != nil {
		return ReadFileLinesResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ReadFileLinesResponse{}, readAgentError(res)
	}

	var resp ReadFileLinesResponse
	if err := decodeAgentJSON(res, &resp); err != nil {
		return ReadFileLinesResponse{}, xerrors.Errorf("decode response: %w", err)
	}
	return resp, nil
}

// ReadFile reads from a file from the workspace, returning a file reader and
// the mime type. A limit of 0 reads at most 32 MiB.
func (c *agentConn) ReadFile(ctx context.Context, path string, offset, limit int64) (io.ReadCloser, string, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	return c.readFileRequest(ctx, "", path, offset, limit)
}

// ReadFileInRoot reads from a file at path, relative to the absolute
// directory root, returning a file reader and the mime type. The agent
// refuses a root that is a symlink, and a path that leaves root,
// through symlinks included. Agents that predate root support reject
// the request. A limit of 0 reads at most 32 MiB.
func (c *agentConn) ReadFileInRoot(ctx context.Context, root, path string, offset, limit int64) (io.ReadCloser, string, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	return c.readFileRequest(ctx, root, path, offset, limit)
}

func (c *agentConn) readFileRequest(ctx context.Context, root, path string, offset, limit int64) (io.ReadCloser, string, error) {
	query := neturl.Values{
		"path":   []string{path},
		"offset": []string{strconv.FormatInt(offset, 10)},
		"limit":  []string{strconv.FormatInt(limit, 10)},
	}
	if root != "" {
		query.Set("root", root)
	}

	// The agent sends at most limit bytes.
	opts := agentRequestOptions{}
	if limit > 0 {
		opts.maxResponseBytes = limit
	}
	//nolint:bodyclose // we want to return the body so the caller can stream.
	res, err := c.apiRequestWithOptions(ctx, http.MethodGet, agentAPIPath("/api/v0/read-file", query), nil, opts)
	if err != nil {
		return nil, "", xerrors.Errorf("do request: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		// readAgentError will close the body.
		return nil, "", readAgentError(res)
	}

	mimeType := res.Header.Get("Content-Type")
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	return res.Body, mimeType, nil
}

// WriteFile writes to a file in the workspace.
func (c *agentConn) WriteFile(ctx context.Context, path string, reader io.Reader) error {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	res, err := c.toolCallRequest(ctx, http.MethodPost, agentAPIPath("/api/v0/write-file", neturl.Values{
		"path": []string{path},
	}), reader)
	if err != nil {
		return xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	return readWriteFileResponse(res)
}

func readWriteFileResponse(res *http.Response) error {
	if res.StatusCode != http.StatusOK {
		return readAgentError(res)
	}

	var m codersdk.Response
	if err := decodeAgentJSON(res, &m); err != nil {
		return xerrors.Errorf("decode response body: %w", err)
	}
	return nil
}

// UploadChatFileRequest is the streaming request for the agent's
// chat-file upload endpoint.
type UploadChatFileRequest struct {
	// ChatID is the full chat UUID used to namespace the upload directory.
	ChatID string
	// Name is the filename. Coderd sanitizes it before the call; the
	// agent sanitizes again as defense in depth for direct tailnet
	// callers.
	Name string
	// Body must remain readable until UploadChatFile returns.
	Body io.Reader
}

// AgentUploadChatFileResponse is the response from uploading to a workspace agent.
type AgentUploadChatFileResponse struct {
	// The absolute path where the file was written on the workspace.
	Path string `json:"path"`
	// The final basename after sanitization and collision suffixing.
	Name string `json:"name"`
	// The number of bytes written to the workspace.
	Size int64 `json:"size"`
}

// UploadChatFile streams a file body to the workspace agent.
func (c *agentConn) UploadChatFile(ctx context.Context, req UploadChatFileRequest) (AgentUploadChatFileResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	res, err := c.apiRequest(ctx, http.MethodPost, agentAPIPath("/api/v0/upload-chat-file", neturl.Values{
		"chat_id": []string{req.ChatID},
		"name":    []string{req.Name},
	}), req.Body)
	if err != nil {
		return AgentUploadChatFileResponse{}, xerrors.Errorf("upload chat file: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AgentUploadChatFileResponse{}, readAgentError(res)
	}

	var out AgentUploadChatFileResponse
	if err := decodeAgentJSON(res, &out); err != nil {
		return AgentUploadChatFileResponse{}, xerrors.Errorf("decode upload chat file response: %w", err)
	}
	return out, nil
}

// ReadFileLinesResponse is the response from the line-based file reader.
type ReadFileLinesResponse struct {
	Success    bool   `json:"success"`
	FileSize   int64  `json:"file_size,omitempty"`
	TotalLines int    `json:"total_lines,omitempty"`
	LinesRead  int    `json:"lines_read,omitempty"`
	Content    string `json:"content,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ReadFileLinesLimits contains configurable safety limits for the line-based
// file reader. These are sent as query parameters so callers can tune them
// without requiring an agent redeployment.
type ReadFileLinesLimits struct {
	// MaxFileSize is the maximum file size (in bytes) that will be opened.
	MaxFileSize int64
	// MaxLineBytes is the per-line byte cap before truncation.
	MaxLineBytes int
	// MaxResponseLines is the maximum number of lines in a single response.
	MaxResponseLines int
	// MaxResponseBytes is the maximum total bytes of formatted output.
	MaxResponseBytes int
}

const (
	// DefaultMaxFileSize is the default maximum file size (1 MB).
	DefaultMaxFileSize int64 = 1 << 20
	// DefaultMaxLineBytes is the default per-line truncation threshold.
	DefaultMaxLineBytes int64 = 1024
	// DefaultMaxResponseLines is the default max lines per response.
	DefaultMaxResponseLines int64 = 2000
	// DefaultMaxResponseBytes is the default max response size (32 KB).
	DefaultMaxResponseBytes int64 = 32768
)

// DefaultReadFileLinesLimits returns the default limits.
func DefaultReadFileLinesLimits() ReadFileLinesLimits {
	return ReadFileLinesLimits{
		MaxFileSize:      DefaultMaxFileSize,
		MaxLineBytes:     int(DefaultMaxLineBytes),
		MaxResponseLines: int(DefaultMaxResponseLines),
		MaxResponseBytes: int(DefaultMaxResponseBytes),
	}
}

// FileEdit is a single old_text -> new_text replacement applied
// to one file. The fields use old_text/new_text instead of the
// earlier search/replace because models confused the direction
// (CODAGT-312); the old keys are not decoded.
type FileEdit struct {
	OldText    string `json:"old_text" description:"Existing text in the file to replace. Matching is fuzzy: whitespace and indentation differences are tolerated."`
	NewText    string `json:"new_text" description:"Text that replaces old_text."`
	ReplaceAll bool   `json:"replace_all,omitempty" description:"Replace every match of old_text instead of erroring when it matches more than once."`
}

// FileEdits carries the model-facing schema descriptions so the
// chat tool's generated schema includes per-field guidance.
type FileEdits struct {
	Path  string     `json:"path" description:"The absolute path of the file to edit, for example /home/coder/project/main.go."`
	Edits []FileEdit `json:"edits" description:"Edits that replace old text with new text, applied to this file in order."`
}

type FileEditRequest struct {
	Files []FileEdits `json:"files"`
	// Asks the agent to compute a unified diff per file and return it in
	// FileEditResponse.Files[i].Diff. When false (default) the agent skips diff
	// computation and Files is nil.
	IncludeDiff bool `json:"include_diff,omitempty"`
}

// FileEditResponse is the success response for the edit-files endpoint.
// When the request's IncludeDiff flag is set, Files contains one entry
// per edited file in request order. Each entry's Path matches the
// caller-supplied path (pre-symlink resolution).
//
// The slice is named Files (rather than Diffs) so future work can
// hang per-file errors or status off each element without a second
// wire break.
type FileEditResponse struct {
	Files []FileEditResult `json:"files,omitempty"`
}

// FileEditResult carries the outcome of editing one file. Path is
// the original caller-supplied path, not any symlink-resolved
// target. Diff is the unified-diff string produced when the
// caller set FileEditRequest.IncludeDiff; it is empty for no-op
// edits or when diffs were not requested.
type FileEditResult struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

// MCPToolInfo describes a single tool discovered from an MCP
// server configured in the workspace's .mcp.json file.
type MCPToolInfo struct {
	// The key from .mcp.json (e.g. "github").
	ServerName string `json:"server_name"`
	// The prefixed tool name: "serverName__toolName".
	Name string `json:"name"`
	// The tool's human-readable description.
	Description string `json:"description"`
	// The JSON Schema for the tool's input parameters.
	Schema map[string]any `json:"schema"`
	// Lists required parameter names.
	Required []string `json:"required"`
}

// ContextConfigResponse is the response from the agent's context
// configuration endpoint. Contains pre-read instruction file
// contents and discovered skill metadata as chat message parts.
type ContextConfigResponse struct {
	Parts []codersdk.ChatMessagePart `json:"parts"`
}

// CallMCPToolRequest is the request body for proxying an MCP
// tool call through the workspace agent.
type CallMCPToolRequest struct {
	// The prefixed tool name (e.g. "github__create_issue").
	ToolName string `json:"tool_name"`
	// The tool input as key-value pairs.
	Arguments map[string]any `json:"arguments"`
	// IncludeResult asks the agent to return the MCP result in Result
	// instead of Content. Older agents ignore it and return Content.
	IncludeResult bool `json:"include_result,omitempty"`
}

// CallMCPToolResponse is the response from a proxied MCP tool call.
type CallMCPToolResponse struct {
	Content []MCPToolContent `json:"content"`
	IsError bool             `json:"is_error"`
	// Result is the MCP CallToolResult in MCP wire format. The agent sets
	// it, and leaves Content empty, only when the request sets
	// IncludeResult.
	Result json.RawMessage `json:"result,omitempty"`
}

// MCPToolContent is a single content block in an MCP tool response.
type MCPToolContent struct {
	Type      string `json:"type"` // "text", "image", "audio", "resource"
	Text      string `json:"text,omitempty"`
	Data      string `json:"data,omitempty"` // base64 for binary
	MediaType string `json:"media_type,omitempty"`
}

// OpenPreviewRequest publishes an absolute path to an .html file, or
// to a directory that contains index.html. Publishing a path again keeps its
// preview ID. Below a published directory, a name that starts with a dot is
// not served, and neither is a symlink that leads outside the directory.
type OpenPreviewRequest struct {
	Path string `json:"path"`
}

// OpenPreviewResponse describes a published preview. The agent serves it
// under /api/v0/previews/{id}/ on AgentHTTPAPIServerPort until it restarts.
// Path is the published path, cleaned. A File preview serves only that file,
// at the preview's root.
type OpenPreviewResponse struct {
	ID   appurl.PreviewID `json:"id"`
	Path string           `json:"path"`
	File bool             `json:"file"`
}

// ErrPreviewsUnsupported is returned by OpenPreview when the workspace agent
// predates file previews.
var ErrPreviewsUnsupported = xerrors.New("workspace agent does not support file previews")

// OpenPreview publishes a workspace file or directory as a preview.
func (c *agentConn) OpenPreview(ctx context.Context, req OpenPreviewRequest) (OpenPreviewResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodPost, "/api/v0/previews", req)
	if err != nil {
		return OpenPreviewResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return OpenPreviewResponse{}, ErrPreviewsUnsupported
	}
	if res.StatusCode != http.StatusOK {
		return OpenPreviewResponse{}, codersdk.ReadBodyAsError(res)
	}
	var resp OpenPreviewResponse
	return resp, decodeAgentJSON(res, &resp)
}

// WatchPreview opens a WebSocket to the agent's preview file watcher and
// streams change events. The first event carries the current revision. ctx
// bounds only the dial; callers must close the returned io.Closer to stop the
// stream and release the agent watcher.
func (c *agentConn) WatchPreview(ctx context.Context, logger slog.Logger, id appurl.PreviewID) (<-chan codersdk.AppPreviewWatchEvent, io.Closer, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	host := net.JoinHostPort(c.agentAddress().String(), strconv.Itoa(AgentHTTPAPIServerPort))
	url := fmt.Sprintf("http://%s/api/v0/previews/watch/%s", host, id)

	conn, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient:      c.apiClient(ctx),
		CompressionMode: websocket.CompressionNoContextTakeover,
	})
	if err != nil {
		if res == nil {
			return nil, nil, err
		}
		return nil, nil, readAgentError(res)
	}
	if res != nil && res.Body != nil {
		defer res.Body.Close()
	}

	d := wsjson.NewDecoder[codersdk.AppPreviewWatchEvent](conn, websocket.MessageText, logger)
	return d.Chan(), d, nil
}

// StartProcess starts a new process on the workspace agent.
func (c *agentConn) StartProcess(ctx context.Context, req StartProcessRequest) (StartProcessResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.toolCallRequest(ctx, http.MethodPost, "/api/v0/processes/start", req)
	if err != nil {
		return StartProcessResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	return readStartProcessResponse(res)
}

func readStartProcessResponse(res *http.Response) (StartProcessResponse, error) {
	if res.StatusCode != http.StatusOK {
		return StartProcessResponse{}, readAgentError(res)
	}
	var resp StartProcessResponse
	return resp, decodeAgentJSON(res, &resp)
}

// CancelToolCall cancels tool call id of the connection's chat. The agent
// refuses later requests for it, waits for a running request, stops its
// process, and returns the saved response.
func (c *agentConn) CancelToolCall(ctx context.Context, id uuid.UUID) (CancelToolCallResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodPost, "/api/v0/tool-calls/"+id.String()+"/cancel", nil)
	if err != nil {
		return CancelToolCallResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return CancelToolCallResponse{}, readAgentError(res)
	}
	var resp CancelToolCallResponse
	return resp, decodeAgentJSON(res, &resp)
}

// ListProcesses returns information about tracked processes on the agent.
func (c *agentConn) ListProcesses(ctx context.Context) (ListProcessesResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/api/v0/processes/list", nil)
	if err != nil {
		return ListProcessesResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ListProcessesResponse{}, readAgentError(res)
	}
	var resp ListProcessesResponse
	return resp, decodeAgentJSON(res, &resp)
}

// ContextConfig returns the resolved context configuration from
// the workspace agent.
func (c *agentConn) ContextConfig(ctx context.Context) (ContextConfigResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodGet, "/api/v0/context-config", nil)
	if err != nil {
		return ContextConfigResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ContextConfigResponse{}, readAgentError(res)
	}
	var resp ContextConfigResponse
	return resp, decodeAgentJSON(res, &resp)
}

// CallMCPTool proxies a tool call to an MCP server running in
// the workspace.
func (c *agentConn) CallMCPTool(ctx context.Context, req CallMCPToolRequest) (CallMCPToolResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	// Allow room for base64 media. decodeAgentJSON bounds the values in
	// the whole body, including result.structuredContent and _meta.
	res, err := c.apiRequestWithOptions(ctx, http.MethodPost, "/api/v0/mcp/call-tool", req, agentRequestOptions{
		maxResponseBytes: 64 << 20,
	})
	if err != nil {
		return CallMCPToolResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return CallMCPToolResponse{}, readAgentError(res)
	}
	var resp CallMCPToolResponse
	return resp, decodeAgentJSON(res, &resp)
}

// ProcessOutput returns the output of a tracked process on the agent.
func (c *agentConn) ProcessOutput(ctx context.Context, id string, opts *ProcessOutputOptions) (ProcessOutputResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	query := neturl.Values{}
	if opts != nil && opts.Wait {
		query.Set("wait", "true")
		if opts.TimeoutFromStartProcess {
			query.Set("timeout_from_start_process", "true")
		}
	}
	res, err := c.apiRequest(ctx, http.MethodGet, agentAPIPath("/api/v0/processes/"+id+"/output", query), nil)
	if err != nil {
		return ProcessOutputResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ProcessOutputResponse{}, readAgentError(res)
	}
	var resp ProcessOutputResponse
	return resp, decodeAgentJSON(res, &resp)
}

// SignalProcess sends a signal to a tracked process on the agent.
func (c *agentConn) SignalProcess(ctx context.Context, id string, signal string) error {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()
	res, err := c.apiRequest(ctx, http.MethodPost, "/api/v0/processes/"+id+"/signal", SignalProcessRequest{Signal: signal})
	if err != nil {
		return xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return readAgentError(res)
	}
	var m codersdk.Response
	if err := decodeAgentJSON(res, &m); err != nil {
		return xerrors.Errorf("decode response body: %w", err)
	}
	return nil
}

// EditFiles replaces old_text with new_text on one or more files.
// When edits.IncludeDiff is true, the returned FileEditResponse
// carries a unified diff per edited file.
func (c *agentConn) EditFiles(ctx context.Context, edits FileEditRequest) (FileEditResponse, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	res, err := c.toolCallRequest(ctx, http.MethodPost, "/api/v0/edit-files", edits)
	if err != nil {
		return FileEditResponse{}, xerrors.Errorf("do request: %w", err)
	}
	defer res.Body.Close()
	return readEditFilesResponse(res)
}

func readEditFilesResponse(res *http.Response) (FileEditResponse, error) {
	if res.StatusCode != http.StatusOK {
		return FileEditResponse{}, readAgentError(res)
	}

	var resp FileEditResponse
	if err := decodeAgentJSON(res, &resp); err != nil {
		return FileEditResponse{}, xerrors.Errorf("decode response body: %w", err)
	}
	return resp, nil
}

func agentAPIPath(path string, query neturl.Values) string {
	if len(query) == 0 {
		return path
	}

	return path + "?" + query.Encode()
}

// apiRequest makes a request to the workspace agent's HTTP API server.
func (c *agentConn) apiRequest(ctx context.Context, method, path string, body interface{}) (*http.Response, error) {
	return c.apiRequestWithOptions(ctx, method, path, body, agentRequestOptions{})
}

// toolCallRequest is apiRequest with CoderToolCallIDHeader from ctx. Use
// it only for requests that perform the tool call: the agent responds to
// any other request carrying the ID with the saved response.
func (c *agentConn) toolCallRequest(ctx context.Context, method, path string, body interface{}) (*http.Response, error) {
	header := http.Header{}
	if id, ok := ToolCallIDFromContext(ctx); ok {
		header.Set(CoderToolCallIDHeader, id.String())
	}
	return c.apiRequestWithOptions(ctx, method, path, body, agentRequestOptions{header: header})
}

// agentRequestOptions configures apiRequestWithOptions.
type agentRequestOptions struct {
	// header is set on the request after the connection's extra headers.
	header http.Header
	// maxResponseBytes bounds the response body. Zero means
	// agentResponseMaxBytes.
	maxResponseBytes int64
	// maxResponseValues bounds the JSON values decodeAgentJSON accepts.
	// Zero means agentResponseMaxValues.
	maxResponseValues int
}

// responseLimit returns the response body limit for the request.
func (o agentRequestOptions) responseLimit() int64 {
	if o.maxResponseBytes <= 0 {
		return agentResponseMaxBytes
	}
	return o.maxResponseBytes
}

// valueLimit returns the JSON value budget for the request.
func (o agentRequestOptions) valueLimit() int {
	if o.maxResponseValues <= 0 {
		return agentResponseMaxValues
	}
	return o.maxResponseValues
}

// apiRequestWithOptions makes a request to the workspace agent's HTTP API
// server. Workspace code can impersonate the agent API, so reads of the
// returned body fail past opts.maxResponseBytes. readAgentError reads
// error bodies with the smaller agentErrorResponseMaxBytes limit.
func (c *agentConn) apiRequestWithOptions(ctx context.Context, method, path string, body interface{}, opts agentRequestOptions) (*http.Response, error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	host := net.JoinHostPort(c.agentAddress().String(), strconv.Itoa(AgentHTTPAPIServerPort))
	url := fmt.Sprintf("http://%s%s", host, path)

	var r io.Reader
	if body != nil {
		switch data := body.(type) {
		case io.Reader:
			r = data
		case []byte:
			r = bytes.NewReader(data)
		default:
			// Assume JSON in all other cases.
			buf := bytes.NewBuffer(nil)
			enc := json.NewEncoder(buf)
			enc.SetEscapeHTML(false)
			err := enc.Encode(body)
			if err != nil {
				return nil, xerrors.Errorf("encode body: %w", err)
			}
			r = buf
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return nil, xerrors.Errorf("new http api request to %q: %w", url, err)
	}

	c.headersMu.RLock()
	extraHeaders := c.extraHeaders.Clone()
	c.headersMu.RUnlock()
	for key, values := range extraHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	for key, values := range opts.header {
		req.Header[key] = values
	}

	res, err := c.apiClient(ctx).Do(req)
	if err != nil {
		return nil, err
	}
	limited := newLimitedResponseBody(res.Body, opts.responseLimit())
	limited.maxValues = opts.valueLimit()
	res.Body = limited
	return res, nil
}

const (
	// agentResponseMaxBytes bounds coderd memory against workspace code
	// impersonating the agent API. It is the default; a few endpoints
	// that return media or file contents set a larger limit. Legitimate
	// JSON responses are far smaller: MCP results and screenshots carry
	// media sized for model providers, whose whole request limits are
	// about this size.
	agentResponseMaxBytes int64 = 32 << 20
	// agentErrorResponseMaxBytes bounds agent error bodies, which only
	// carry a short codersdk.Response.
	agentErrorResponseMaxBytes int64 = 64 << 10

	// agentResponseMaxValues bounds the JSON values in an agent response
	// body. A byte limit alone does not bound decoded memory: each value
	// costs a Go allocation that is far larger than its JSON text, so a
	// 32 MiB body of "{}," decodes to about 1.5 GiB and a 64 MiB MCP
	// result of "[]," to about 5 GiB. The costliest shape measured,
	// "[]," in an MCP result, peaks at about 220 bytes of heap per value,
	// so this budget keeps the worst case near 220 MiB per response.
	// Legitimate responses other than LS (ports, processes, containers,
	// MCP results meant for a model) hold far fewer values.
	agentResponseMaxValues = 1 << 20
	// lsResponseMaxValues lets LS return every listing that fits in
	// agentResponseMaxBytes. Each entry holds four values (the object
	// and its three fields) in at least len(lsMinEntry) bytes, and 4,096
	// more values cover the response's own fields and path components.
	// LS decodes into a fixed struct, so its worst case, a body of empty
	// entries, peaks near 300 MiB.
	lsResponseMaxValues = 4*int(agentResponseMaxBytes)/len(lsMinEntry) + 4096
	// lsMinEntry is the shortest realistic directory entry.
	lsMinEntry = `{"name":"a","absolute_path_string":"/a","is_dir":true},`
	// agentResponseMaxDepth bounds array and object nesting in an agent
	// response. Agent response types nest a few levels, and the rest
	// leaves room for MCP structured results. It keeps recursive
	// consumers of decoded values, such as model provider encoders, far
	// from encoding/json's own limit of 10,000.
	agentResponseMaxDepth = 128
)

// readAgentError is codersdk.ReadBodyAsError with a bounded body read.
// It reads at most agentErrorResponseMaxBytes of the body, whatever the
// status, so an unexpected 2xx or a websocket handshake response cannot
// use a larger limit. A body that cannot be read or decoded still yields
// a *codersdk.Error carrying the agent's status code.
func readAgentError(res *http.Response) error {
	res.Body = newLimitedResponseBody(res.Body, agentErrorResponseMaxBytes)
	err := codersdk.ReadBodyAsError(res)
	var sdkErr *codersdk.Error
	if errors.As(err, &sdkErr) {
		return err
	}
	return codersdk.NewError(res.StatusCode, codersdk.Response{
		Message: fmt.Sprintf("unexpected status code %d, response body could not be read", res.StatusCode),
		Detail:  err.Error(),
	})
}

// limitedResponseBody fails reads once more than limit bytes arrive. It
// follows net/http's maxBytesReader, whose error text describes request
// bodies.
type limitedResponseBody struct {
	io.ReadCloser
	remaining int64
	limit     int64
	// maxValues is the JSON value budget decodeAgentJSON applies.
	maxValues int
}

func newLimitedResponseBody(body io.ReadCloser, limit int64) *limitedResponseBody {
	return &limitedResponseBody{ReadCloser: body, remaining: limit, limit: limit, maxValues: agentResponseMaxValues}
}

func (b *limitedResponseBody) Read(p []byte) (int, error) {
	if b.remaining < 0 {
		return 0, b.exceeded()
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining+1]
	}
	n, err := b.ReadCloser.Read(p)
	if int64(n) > b.remaining {
		n = int(b.remaining)
		b.remaining = -1
		return n, b.exceeded()
	}
	b.remaining -= int64(n)
	return n, err
}

func (b *limitedResponseBody) exceeded() error {
	return xerrors.Errorf("workspace agent response exceeds %d bytes", b.limit)
}

// decodeAgentJSON decodes an agent-direct HTTP response body. Agent
// endpoints are served by the workspace agent over tailnet, not the
// Coder control plane, so no reverse proxy or SSO portal can intercept
// the response and codersdk.ReadBodyAsJSON's proxy/SSO-oriented error
// guidance would be misleading here.
//
// Workspace code can impersonate the agent API, so the body is read
// within its byte limit and checked against its JSON value budget and
// agentResponseMaxDepth before any Go value is decoded. As with
// json.Decoder, only the first JSON value in the body is decoded.
//
//nolint:gocritic // See doc comment.
func decodeAgentJSON(res *http.Response, v any) error {
	body, ok := res.Body.(*limitedResponseBody)
	if !ok {
		body = newLimitedResponseBody(res.Body, agentResponseMaxBytes)
	}
	var buf bytes.Buffer
	if res.ContentLength > 0 && res.ContentLength <= body.limit {
		buf.Grow(int(res.ContentLength) + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(body); err != nil {
		return err
	}
	data := buf.Bytes()
	n, err := scanAgentJSON(data, body.maxValues, agentResponseMaxDepth)
	if err != nil {
		return err
	}
	return json.Unmarshal(data[:n], v)
}

// scanAgentJSON returns the length of the first JSON value in data, or
// an error once that value holds more than maxValues values or nests
// arrays and objects deeper than maxDepth. Every object, array, string,
// number, true, false, and null counts as one value; object keys do
// not. The scan does not allocate.
//
// The scan does not validate data. json.Unmarshal checks the syntax of
// the returned value before it decodes any of it, and the count is exact
// for valid JSON, so invalid JSON that the scan miscounts fails to
// decode.
func scanAgentJSON(data []byte, maxValues, maxDepth int) (int, error) {
	values, depth := 0, 0
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case ' ', '\t', '\n', '\r', ',', ':':
			continue
		case '}', ']':
			depth--
			if depth == 0 {
				return i + 1, nil
			}
			continue
		case '{', '[':
			depth++
			if depth > maxDepth {
				return 0, xerrors.Errorf("workspace agent response exceeds JSON nesting depth %d", maxDepth)
			}
		case '"':
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
			// A string followed by a colon is an object key.
			j := i + 1
			for j < len(data) && isJSONSpace(data[j]) {
				j++
			}
			if j < len(data) && data[j] == ':' {
				i = j
				continue
			}
		default:
			// A number or literal ends at the next structural byte.
			for i+1 < len(data) && !isJSONStructural(data[i+1]) {
				i++
			}
		}
		values++
		if values > maxValues {
			return 0, xerrors.Errorf("workspace agent response exceeds %d JSON values", maxValues)
		}
		if depth == 0 {
			return min(i+1, len(data)), nil
		}
	}
	return len(data), nil
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func isJSONStructural(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', ',', ':', '[', ']', '{', '}', '"':
		return true
	}
	return false
}

// apiClient returns an HTTP client that can be used to make
// requests to the workspace agent's HTTP API server. The client is
// scoped to a single request: its transport cancels in-flight dials
// once reqCtx ends.
func (c *agentConn) apiClient(reqCtx context.Context) *http.Client {
	agentAddr := netip.AddrPortFrom(c.agentAddress(), AgentHTTPAPIServerPort)
	return &http.Client{
		// Redirects are blocked to prevent misuse.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			// Disable keep alives as we're usually only making a single
			// request, and this triggers goleak in tests
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if network != "tcp" {
					return nil, xerrors.Errorf("network must be tcp")
				}

				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, xerrors.Errorf("split host port %q: %w", addr, err)
				}
				if port != strconv.Itoa(AgentHTTPAPIServerPort) {
					return nil, xerrors.Errorf("request %q does not appear to be for http api", addr)
				}
				if reqAddr, err := netip.ParseAddr(host); err != nil || reqAddr != agentAddr.Addr() {
					c.opts.Logger.Warn(ctx, "blocked workspace agent API request to unintended host",
						slog.F("agent_id", c.opts.AgentID),
						slog.F("request_host", host),
						slog.F("intended_agent_addr", agentAddr.Addr()),
					)
					return nil, xerrors.Errorf("request host %q does not match intended agent %q", host, agentAddr.Addr())
				}

				// http.Transport detaches ctx from the request context so
				// a pending dial can outlive its request and serve future
				// requests. This client is request-scoped with keep-alives
				// disabled, so a detached dial can never be reused. Without
				// re-linking cancellation, a canceled request would leave
				// the dial blocked in AwaitReachable until the agent becomes
				// reachable, which may be never.
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				stop := context.AfterFunc(reqCtx, cancel)
				defer stop()

				if !c.AwaitReachable(ctx) {
					return nil, xerrors.Errorf("workspace agent not reachable in time: %v", ctx.Err())
				}

				// Always dial the pinned agent address, never the request host.
				conn, err := c.DialContextTCP(ctx, agentAddr)
				if err != nil {
					return nil, xerrors.Errorf("dial http api: %w", err)
				}

				return conn, nil
			},
		},
	}
}

func (c *agentConn) GetPeerDiagnostics() tailnet.PeerDiagnostics {
	return c.Conn.GetPeerDiagnostics(c.opts.AgentID)
}
