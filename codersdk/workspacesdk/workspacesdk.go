package workspacesdk

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/baggage"
	"golang.org/x/xerrors"
	"tailscale.com/tailcfg"
	"tailscale.com/wgengine/capture"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/tailnet"
	"github.com/coder/coder/v2/tailnet/proto"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
)

var ErrSkipClose = xerrors.New("skip tailnet close")

// ErrDialAbandoned is a cancel cause for a dial whose result the caller no
// longer wants, such as a dial to an agent that a rebuild replaced. A dial
// canceled with it is not counted as an unreachable agent.
var ErrDialAbandoned = xerrors.New("dial abandoned")

// ErrReadinessProbeTimeout is a timeout cause for one attempt in a loop that
// waits for a starting agent to come online. The agent is expected to be
// missing until it boots, so a dial that times out with it is not counted as
// an unreachable agent.
var ErrReadinessProbeTimeout = xerrors.New("agent readiness probe timed out")

const (
	AgentSSHPort             = tailnet.WorkspaceAgentSSHPort
	AgentStandardSSHPort     = tailnet.WorkspaceAgentStandardSSHPort
	AgentReconnectingPTYPort = tailnet.WorkspaceAgentReconnectingPTYPort
	AgentSpeedtestPort       = tailnet.WorkspaceAgentSpeedtestPort
	// AgentHTTPAPIServerPort serves a HTTP server with endpoints for e.g.
	// gathering agent statistics.
	AgentHTTPAPIServerPort = 4

	// AgentMinimumListeningPort is the minimum port that the listening-ports
	// endpoint will return to the client, and the minimum port that is accepted
	// by the proxy applications endpoint. Coder consumes ports 1-4 at the
	// moment, and we reserve some extra ports for future use. Port 9 and up are
	// available for the user.
	//
	// This is not enforced in the CLI intentionally as we don't really care
	// *that* much. The user could bypass this in the CLI by using SSH instead
	// anyways.
	AgentMinimumListeningPort = 9
)

const (
	AgentAPIMismatchMessage = "Unknown or unsupported API version"

	CoordinateAPIInvalidResumeToken = "Invalid resume token"
)

// AgentIgnoredListeningPorts contains a list of ports to ignore when looking for
// running applications inside a workspace. We want to ignore non-HTTP servers,
// so we pre-populate this list with common ports that are not HTTP servers.
//
// This is implemented as a map for fast lookup.
var AgentIgnoredListeningPorts = map[uint16]struct{}{
	0: {},
	// Ports 1-8 are reserved for future use by the Coder agent.
	1: {},
	2: {},
	3: {},
	4: {},
	5: {},
	6: {},
	7: {},
	8: {},
	// ftp
	20: {},
	21: {},
	// ssh
	22: {},
	// telnet
	23: {},
	// smtp
	25: {},
	// dns over TCP
	53: {},
	// pop3
	110: {},
	// imap
	143: {},
	// bgp
	179: {},
	// ldap
	389: {},
	636: {},
	// smtps
	465: {},
	// smtp
	587: {},
	// ftps
	989: {},
	990: {},
	// imaps
	993: {},
	// pop3s
	995: {},
	// mysql
	3306: {},
	// rdp
	3389: {},
	// postgres
	5432: {},
	// mongodb
	27017: {},
	27018: {},
	27019: {},
	28017: {},
}

func init() {
	if !strings.HasSuffix(os.Args[0], ".test") {
		return
	}
	// Add a thousand more ports to the ignore list during tests so it's easier
	// to find an available port.
	for i := 63000; i < 64000; i++ {
		// #nosec G115 - Safe conversion as port numbers are within uint16 range (0-65535)
		AgentIgnoredListeningPorts[uint16(i)] = struct{}{}
	}
}

type Resolver interface {
	LookupIP(ctx context.Context, network, host string) ([]net.IP, error)
}

type Client struct {
	client *codersdk.Client
}

func New(c *codersdk.Client) *Client {
	return &Client{client: c}
}

// AgentConnectionInfo returns required information for establishing
// a connection with a workspace.
// @typescript-ignore AgentConnectionInfo
type AgentConnectionInfo struct {
	DERPMap                  *tailcfg.DERPMap `json:"derp_map"`
	DERPForceWebSockets      bool             `json:"derp_force_websockets"`
	DisableDirectConnections bool             `json:"disable_direct_connections"`
	HostnameSuffix           string           `json:"hostname_suffix,omitempty"`
}

func (c *Client) AgentConnectionInfoGeneric(ctx context.Context) (AgentConnectionInfo, error) {
	res, err := c.client.Request(ctx, http.MethodGet, "/api/v2/workspaceagents/connection", nil)
	if err != nil {
		return AgentConnectionInfo{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AgentConnectionInfo{}, codersdk.ReadBodyAsError(res)
	}

	var connInfo AgentConnectionInfo
	return connInfo, codersdk.ReadBodyAsJSON(res, &connInfo)
}

func (c *Client) AgentConnectionInfo(ctx context.Context, agentID uuid.UUID) (AgentConnectionInfo, error) {
	res, err := c.client.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/workspaceagents/%s/connection", agentID), nil)
	if err != nil {
		return AgentConnectionInfo{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AgentConnectionInfo{}, codersdk.ReadBodyAsError(res)
	}

	var connInfo AgentConnectionInfo
	return connInfo, codersdk.ReadBodyAsJSON(res, &connInfo)
}

// AgentConnFunc returns a new connection to the specified agent. If release is
// non-nil, callers must invoke it after they are done with the AgentConn.
type AgentConnFunc func(ctx context.Context, agentID uuid.UUID) (conn AgentConn, release func(), err error)

// @typescript-ignore DialAgentOptions
type DialAgentOptions struct {
	Logger slog.Logger
	// ConnectionInfo is dialed with as given when set. A caller that already
	// has it from AgentConnectionInfo saves DialAgent the request.
	ConnectionInfo *AgentConnectionInfo
	// BlockEndpoints forced a direct connection through DERP. The Client may
	// have DisableDirect set which will override this value.
	BlockEndpoints bool
	// CaptureHook is a callback that captures Disco packets and packets sent
	// into the tailnet tunnel.
	CaptureHook capture.Callback
	// Whether the client will send network telemetry events.
	// Enable instead of Disable so it's initialized to false (in tests).
	EnableTelemetry bool
	// ClientSessionID, when set, is attached to network telemetry events as
	// client_session_id so the session can be correlated across the client's
	// logs, requests, and telemetry.
	ClientSessionID string
}

// RewriteDERPMap rewrites the DERP map to use the configured access URL of the
// client as the "embedded relay" access URL.
//
// See tailnet.RewriteDERPMapDefaultRelay for more details on why this is
// necessary.
func (c *Client) RewriteDERPMap(derpMap *tailcfg.DERPMap) {
	tailnet.RewriteDERPMapDefaultRelay(context.Background(), c.client.Logger(), derpMap, c.client.URL)
}

// clientSessionIDBaggage returns the W3C baggage header value carrying sessionID
// under the client_session_id key, so coderd and the agent's tracing middleware
// can log requests against the client's session. The bool is false when
// sessionID is empty or not a valid baggage value.
func clientSessionIDBaggage(sessionID string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	member, err := baggage.NewMemberRaw(tracing.SessionIDBaggageKey, sessionID)
	if err != nil {
		return "", false
	}
	bag, err := baggage.New(member)
	if err != nil {
		return "", false
	}
	return bag.String(), true
}

// setClientSessionIDBaggage attaches sessionID as a W3C baggage member under the
// client_session_id key on the websocket handshake headers, so coderd's tracing
// middleware can log it against the coordinate request. It is a no-op when
// sessionID is empty or not a valid baggage value.
func setClientSessionIDBaggage(wsOptions *websocket.DialOptions, sessionID string) {
	value, ok := clientSessionIDBaggage(sessionID)
	if !ok {
		return
	}
	if wsOptions.HTTPHeader == nil {
		wsOptions.HTTPHeader = http.Header{}
	}
	wsOptions.HTTPHeader.Set("baggage", value)
}

func (c *Client) DialAgent(dialCtx context.Context, agentID uuid.UUID, options *DialAgentOptions) (agentConn AgentConn, err error) {
	if options == nil {
		options = &DialAgentOptions{}
	}

	connInfo := options.ConnectionInfo
	if connInfo == nil {
		fetched, err := c.AgentConnectionInfo(dialCtx, agentID)
		if err != nil {
			return nil, xerrors.Errorf("get connection info: %w", err)
		}
		connInfo = &fetched
	}
	if connInfo.DisableDirectConnections {
		options.BlockEndpoints = true
	}

	wsOptions := &websocket.DialOptions{
		HTTPClient: c.client.HTTPClient,
		// Need to disable compression to avoid a data-race.
		CompressionMode: websocket.CompressionDisabled,
	}
	c.client.SessionTokenProvider.SetDialOption(wsOptions)

	// Attach the client session ID as W3C baggage on the coordinate handshake
	// so coderd's tracing middleware logs it against the
	// /api/v2/workspaceagents/{id}/coordinate request. This is set explicitly at
	// the dial site (like the session token) so it does not rely on a
	// baggage-injecting client transport, which non-CLI callers may not have.
	setClientSessionIDBaggage(wsOptions, options.ClientSessionID)

	// New context, separate from dialCtx. We don't want to cancel the
	// connection if dialCtx is canceled.
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		if err != nil {
			cancel()
		}
	}()

	coordinateURL, err := c.client.URL.Parse(fmt.Sprintf("/api/v2/workspaceagents/%s/coordinate", agentID))
	if err != nil {
		return nil, xerrors.Errorf("parse url: %w", err)
	}

	dialer := NewWebsocketDialer(options.Logger, coordinateURL, wsOptions)
	clk := quartz.NewReal()
	controller := tailnet.NewController(options.Logger, dialer)
	controller.ResumeTokenCtrl = tailnet.NewBasicResumeTokenController(options.Logger, clk)

	ip := tailnet.TailscaleServicePrefix.RandomAddr()
	var getHeaders func() http.Header
	if headerTransport, ok := c.client.HTTPClient.Transport.(*codersdk.HeaderTransport); ok && headerTransport.Provider != nil {
		getHeaders = func() http.Header {
			refreshCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			headers, err := headerTransport.Provider.Headers(refreshCtx)
			if err != nil {
				options.Logger.Error(ctx, "get connection headers", slog.Error(err))
				return nil
			}
			return headers
		}
	}
	var telemetrySink tailnet.TelemetrySink
	if options.EnableTelemetry {
		basicTel := tailnet.NewBasicTelemetryController(options.Logger)
		telemetrySink = basicTel
		controller.TelemetryCtrl = basicTel
	}

	// The rewrite is in place, so it must not touch the caller's map.
	derpMap := connInfo.DERPMap.Clone()
	c.RewriteDERPMap(derpMap)
	conn, err := tailnet.NewConn(&tailnet.Options{
		Addresses:           []netip.Prefix{netip.PrefixFrom(ip, 128)},
		DERPMap:             derpMap,
		DERPGetHeaders:      getHeaders,
		DERPTLSConfig:       c.client.DERPTLSConfig(),
		DERPForceWebSockets: connInfo.DERPForceWebSockets,
		Logger:              options.Logger,
		BlockEndpoints:      c.client.DisableDirectConnections || options.BlockEndpoints,
		CaptureHook:         options.CaptureHook,
		ClientType:          proto.TelemetryEvent_CLI,
		ClientSessionID:     options.ClientSessionID,
		TelemetrySink:       telemetrySink,
	})
	if err != nil {
		return nil, xerrors.Errorf("create tailnet: %w", err)
	}
	defer func() {
		if err != nil {
			// getHeaders may block on a refresh while holding the DERP lock.
			// Cancel its context before Close waits for that lock.
			cancel()
			_ = conn.Close()
		}
	}()
	coordCtrl := tailnet.NewTunnelSrcCoordController(options.Logger, conn)
	coordCtrl.AddDestination(agentID)
	controller.CoordCtrl = coordCtrl
	controller.DERPCtrl = tailnet.NewBasicDERPController(options.Logger, c, conn)
	controller.Run(ctx)

	options.Logger.Debug(ctx, "running tailnet API v2+ connector")

	select {
	case <-dialCtx.Done():
		return nil, xerrors.Errorf("timed out waiting for coordinator and derp map: %w", dialCtx.Err())
	case err = <-dialer.Connected():
		if err != nil {
			options.Logger.Error(ctx, "failed to connect to tailnet v2+ API", slog.Error(err))
			return nil, xerrors.Errorf("start connector: %w", err)
		}
		options.Logger.Debug(ctx, "connected to tailnet v2+ API")
	}

	agentConn = NewAgentConn(conn, AgentConnOptions{
		AgentID: agentID,
		CloseFunc: func() error {
			cancel()
			<-controller.Closed()
			return conn.Close()
		},
		Logger: options.Logger,
	})

	// Agent HTTP API requests use a separate per-request HTTP client that does
	// not go through the CLI's baggage transport, so attach the session ID to the
	// conn's extra headers to propagate it to the agent's tracing middleware.
	if value, ok := clientSessionIDBaggage(options.ClientSessionID); ok {
		header := http.Header{}
		header.Set("baggage", value)
		agentConn.SetExtraHeaders(header)
	}

	if !agentConn.AwaitReachable(dialCtx) {
		_ = agentConn.Close()
		return nil, xerrors.Errorf("timed out waiting for agent to become reachable: %w", dialCtx.Err())
	}

	return agentConn, nil
}

// @typescript-ignore:WorkspaceAgentReconnectingPTYOpts
type WorkspaceAgentReconnectingPTYOpts struct {
	AgentID   uuid.UUID
	Reconnect uuid.UUID
	Width     uint16
	Height    uint16
	Command   string

	// SignedToken is an optional signed token from the
	// issue-reconnecting-pty-signed-token endpoint. If set, the session token
	// on the client will not be sent.
	SignedToken string

	// Experimental: Container, if set, will attempt to exec into a running container
	// visible to the agent. This should be a unique container ID
	// (implementation-dependent).
	// ContainerUser is the user as which to exec into the container.
	// NOTE: This feature is currently experimental and is currently "opt-in".
	// In order to use this feature, the agent must have the environment variable
	// CODER_AGENT_DEVCONTAINERS_ENABLE set to "true".
	Container     string
	ContainerUser string

	// BackendType is the type of backend to use for the PTY. If not set, the
	// workspace agent will attempt to determine the preferred backend type.
	// Supported values are "screen" and "buffered".
	BackendType string
}

// AgentReconnectingPTY spawns a PTY that reconnects using the token provided.
// It communicates using `agent.ReconnectingPTYRequest` marshaled as JSON.
// Responses are PTY output that can be rendered.
func (c *Client) AgentReconnectingPTY(ctx context.Context, opts WorkspaceAgentReconnectingPTYOpts) (net.Conn, error) {
	serverURL, err := c.client.URL.Parse(fmt.Sprintf("/api/v2/workspaceagents/%s/pty", opts.AgentID))
	if err != nil {
		return nil, xerrors.Errorf("parse url: %w", err)
	}
	q := serverURL.Query()
	q.Set("reconnect", opts.Reconnect.String())
	q.Set("width", strconv.Itoa(int(opts.Width)))
	q.Set("height", strconv.Itoa(int(opts.Height)))
	q.Set("command", opts.Command)
	if opts.Container != "" {
		q.Set("container", opts.Container)
	}
	if opts.ContainerUser != "" {
		q.Set("container_user", opts.ContainerUser)
	}
	if opts.BackendType != "" {
		q.Set("backend_type", opts.BackendType)
	}
	// If we're using a signed token, set the query parameter.
	if opts.SignedToken != "" {
		q.Set(codersdk.SignedAppTokenQueryParameter, opts.SignedToken)
	}
	serverURL.RawQuery = q.Encode()

	// Shallow-clone the HTTP client so we never inherit a caller-provided
	// cookie jar. Non-browser websocket auth uses the Coder-Session-Token
	// header or a signed-token query param — never cookies. A stale jar
	// cookie would take precedence on the server (cookies are checked
	// before headers) and cause spurious 401s.
	wsHTTPClient := *c.client.HTTPClient
	wsHTTPClient.Jar = nil

	headers := http.Header{}
	// If we're not using a signed token, set the session token header.
	if opts.SignedToken == "" {
		headers.Set(codersdk.SessionTokenHeader, c.client.SessionToken())
	}
	//nolint:bodyclose
	conn, res, err := websocket.Dial(ctx, serverURL.String(), &websocket.DialOptions{
		HTTPClient: &wsHTTPClient,
		HTTPHeader: headers,
	})
	if err != nil {
		if res == nil {
			return nil, err
		}
		return nil, codersdk.ReadBodyAsError(res)
	}
	return &reconnectingPTYConn{
		Conn: websocket.NetConn(context.Background(), conn, websocket.MessageBinary),
	}, nil
}

// ReconnectingPTYExitedCloseCode is the websocket close code coderd uses when
// a reconnecting PTY session ends because its process exited, as opposed to
// the connection dropping. The close reason holds the decimal exit code, or is
// empty if the code is unknown. Clients should not reconnect to the session.
const ReconnectingPTYExitedCloseCode websocket.StatusCode = 4000

// reconnectingPTYConn reports a session whose process exited as io.EOF, the
// same as a normal close.
type reconnectingPTYConn struct {
	net.Conn
}

func (c *reconnectingPTYConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if websocket.CloseStatus(err) == ReconnectingPTYExitedCloseCode {
		return n, io.EOF
	}
	return n, err
}

func WithTestOnlyCoderContextResolver(ctx context.Context, r Resolver) context.Context {
	return context.WithValue(ctx, dnsResolverContextKey{}, r)
}

type dnsResolverContextKey struct{}

type CoderConnectQueryOptions struct {
	HostnameSuffix string
}

// IsCoderConnectRunning checks if Coder Connect (OS level tunnel to workspaces) is running on the system. If you
// already know the hostname suffix your deployment uses, you can pass it in the CoderConnectQueryOptions to avoid an
// API call to AgentConnectionInfoGeneric.
func (c *Client) IsCoderConnectRunning(ctx context.Context, o CoderConnectQueryOptions) (bool, error) {
	suffix := o.HostnameSuffix
	if suffix == "" {
		info, err := c.AgentConnectionInfoGeneric(ctx)
		if err != nil {
			return false, xerrors.Errorf("get agent connection info: %w", err)
		}
		suffix = info.HostnameSuffix
	}
	domainName := fmt.Sprintf(tailnet.IsCoderConnectEnabledFmtString, suffix)
	return ExistsViaCoderConnect(ctx, domainName)
}

func testOrDefaultResolver(ctx context.Context) Resolver {
	// check the context for a non-default resolver. This is only used in testing.
	resolver, ok := ctx.Value(dnsResolverContextKey{}).(Resolver)
	if !ok || resolver == nil {
		resolver = net.DefaultResolver
	}
	return resolver
}

// ExistsViaCoderConnect checks if the given hostname exists via Coder Connect. This doesn't guarantee the
// workspace is actually reachable, if, for example, its agent is unhealthy, but rather that Coder Connect knows about
// the workspace and advertises the hostname via DNS.
func ExistsViaCoderConnect(ctx context.Context, hostname string) (bool, error) {
	resolver := testOrDefaultResolver(ctx)
	var dnsError *net.DNSError
	ips, err := resolver.LookupIP(ctx, "ip6", hostname)
	if xerrors.As(err, &dnsError) {
		if dnsError.IsNotFound {
			return false, nil
		}
	}
	if err != nil {
		return false, xerrors.Errorf("lookup DNS %s: %w", hostname, err)
	}

	// The returned IP addresses are probably from the Coder Connect DNS server, but there are sometimes weird captive
	// internet setups where the DNS server is configured to return an address for any IP query. So, to avoid false
	// positives, check if we can find an address from our service prefix.
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			continue
		}
		if tailnet.CoderServicePrefix.AsNetip().Contains(addr) {
			return true, nil
		}
	}
	return false, nil
}
