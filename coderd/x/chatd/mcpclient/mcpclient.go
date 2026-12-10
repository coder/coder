package mcpclient

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	aidmcp "github.com/coder/coder/v2/aibridge/mcp"
	"github.com/coder/coder/v2/buildinfo"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/x/chatfiles"
	"github.com/coder/quartz"
	"github.com/coder/safedial"
)

// toolNameSep separates the server slug from the original tool
// name in prefixed tool names. Double underscore avoids collisions
// with tool names that may contain single underscores.
//
// TODO: tool names that themselves contain "__" produce ambiguous
// prefixed names (e.g. "srv__my__tool" is indistinguishable from
// slug "srv" + tool "my__tool" vs slug "srv__my" + tool "tool").
// This doesn't affect tool invocation since originalName is used
// directly when calling the remote server.
const toolNameSep = "__"

// truncateToolName caps the assembled tool name at MaxToolNameLen so
// it fits within provider limits (e.g. OpenAI 64, Bedrock 128).
func truncateToolName(name string) string {
	if len(name) > aidmcp.MaxToolNameLen {
		return name[:aidmcp.MaxToolNameLen]
	}
	return name
}

// connectTimeout bounds how long we wait for a single MCP server
// to start its transport and complete initialization. Servers that
// take longer are skipped so one slow server cannot block the
// entire chat startup.
const connectTimeout = 10 * time.Second

// toolCallTimeout bounds how long a single tool invocation may
// take before being canceled.
const toolCallTimeout = 60 * time.Second

// slowConnectThreshold is the successful-connect duration above
// which a warning is logged. Connects happen on every generation
// step, so a consistently slow server taxes the whole chat even
// when it stays inside the connect budget.
const slowConnectThreshold = 5 * time.Second

// ConnectOutcome classifies the result of one MCP server connect
// attempt for logs and chat debug runs.
type ConnectOutcome string

const (
	// ConnectOutcomeConnected means tools were discovered and the
	// session is live.
	ConnectOutcomeConnected ConnectOutcome = "connected"
	// ConnectOutcomeTimeout means the connect budget elapsed before
	// the server completed the handshake and tool listing.
	ConnectOutcomeTimeout ConnectOutcome = "timeout"
	// ConnectOutcomeError means the handshake or tool listing
	// failed.
	ConnectOutcomeError ConnectOutcome = "error"
	// ConnectOutcomeNoTools means the server connected but no tools
	// survived allow/deny filtering, so the session was closed.
	ConnectOutcomeNoTools ConnectOutcome = "no_tools"
)

// ConnectSummary describes one MCP server connect attempt. It is
// logged and recorded into chat debug runs so slow or failing
// servers are visible instead of appearing as silent gaps in the
// turn timeline.
type ConnectSummary struct {
	ConfigID   uuid.UUID      `json:"config_id"`
	Slug       string         `json:"slug"`
	Outcome    ConnectOutcome `json:"outcome"`
	DurationMS int64          `json:"duration_ms"`
	ToolCount  int            `json:"tool_count,omitempty"`
	// Error is the redacted, size-bounded connect error, present
	// unless the outcome is connected or no_tools.
	Error string `json:"error,omitempty"`
}

// UserOIDCTokenSource resolves the OIDC access token for the calling
// user. Implementations attempt to refresh tokens that are expired
// or close to expiring and MUST return ("", nil) when the user has
// no OIDC link or a refresh attempt failed for any reason. A
// non-nil error is reserved for unexpected infrastructure failures
// (e.g. database errors) and skips header construction entirely.
// The empty-token-on-refresh-failure behavior matches
// provisionerdserver.ObtainOIDCAccessToken.
type UserOIDCTokenSource interface {
	OIDCAccessToken(ctx context.Context, userID uuid.UUID) (string, error)
}

// Server describes one MCP server to connect to. Org-configured servers
// and inline servers (declared by value on one chat) both convert into
// this type at the boundary; mcpclient never reads a database row.
type Server struct {
	ID        uuid.UUID
	Slug      string
	URL       string
	Transport Transport
	// Headers are static request headers. Org api_key and custom_headers
	// auth and inline server headers all arrive here, already parsed.
	Headers map[string]string
	// UserAuth selects per-user token auth. Org-only; inline
	// servers leave it UserAuthNone.
	UserAuth            UserAuth
	ForwardCoderHeaders bool
	// SigningSecret signs forwarded Coder identity headers. Org-only;
	// inline servers leave it empty.
	SigningSecret string
	ToolAllowList []string
	ToolDenyList  []string
	ModelIntent   bool
}

// InProcessServer supplies an MCP server for an in-memory connection.
type InProcessServer struct {
	ID     uuid.UUID
	Slug   string
	Server *mcp.Server
}

// Transport selects the MCP HTTP transport used to reach a Server.
type Transport string

const (
	TransportStreamableHTTP Transport = "streamable_http"
	TransportSSE            Transport = "sse"
)

// UserAuth selects how a per-user credential is attached to requests.
type UserAuth uint8

const (
	// UserAuthNone attaches no per-user credential. Static headers on
	// the Server still apply.
	UserAuthNone UserAuth = iota
	// UserAuthOAuth2 sends the calling user's stored OAuth2 token for
	// this server as an Authorization header.
	UserAuthOAuth2
	// UserAuthOIDC forwards the calling user's OIDC access token as an
	// Authorization bearer header.
	UserAuthOIDC
)

// ServerFromConfig converts an org-configured row. It returns an error
// for an unknown transport or auth type and for custom_headers that
// are not a JSON object.
func ServerFromConfig(cfg database.MCPServerConfig) (Server, error) {
	srv := Server{
		ID:                  cfg.ID,
		Slug:                cfg.Slug,
		URL:                 cfg.Url,
		ForwardCoderHeaders: cfg.ForwardCoderHeaders,
		SigningSecret:       cfg.SigningSecret,
		ToolAllowList:       cfg.ToolAllowList,
		ToolDenyList:        cfg.ToolDenyList,
		ModelIntent:         cfg.ModelIntent,
	}

	switch cfg.Transport {
	case "", string(TransportStreamableHTTP):
		// Default to streamable HTTP, the newer transport.
		srv.Transport = TransportStreamableHTTP
	case string(TransportSSE):
		srv.Transport = TransportSSE
	default:
		return Server{}, xerrors.Errorf("unsupported transport %q", cfg.Transport)
	}

	switch cfg.AuthType {
	case "none", "":
		srv.UserAuth = UserAuthNone
	case "oauth2":
		srv.UserAuth = UserAuthOAuth2
	case "user_oidc":
		srv.UserAuth = UserAuthOIDC
	case "api_key":
		if cfg.APIKeyHeader != "" && cfg.APIKeyValue != "" {
			srv.Headers = map[string]string{cfg.APIKeyHeader: cfg.APIKeyValue}
		}
	case "custom_headers":
		if cfg.CustomHeaders != "" {
			var custom map[string]string
			if err := json.Unmarshal([]byte(cfg.CustomHeaders), &custom); err != nil {
				return Server{}, xerrors.Errorf("parse custom headers JSON: %w", err)
			}
			srv.Headers = custom
		}
	default:
		return Server{}, xerrors.Errorf("unsupported auth type %q", cfg.AuthType)
	}

	return srv, nil
}

// ConnectAll connects to all configured MCP servers, discovers
// their tools, and returns them as fantasy.AgentTool values.
// Tools are sorted by their prefixed name so callers
// receive a deterministic order. It skips servers that fail to
// connect and logs warnings; per-server outcomes are returned as
// ConnectSummary values sorted by slug. The returned cleanup
// function must be called to close all connections.
func ConnectAll(
	ctx context.Context,
	logger slog.Logger,
	servers []Server,
	tokens []database.MCPServerUserToken,
	userID uuid.UUID,
	oidcSrc UserOIDCTokenSource,
	coderHeaders map[string]string,
	httpClient *http.Client,
) ([]fantasy.AgentTool, []ConnectSummary, func()) {
	return connectWithOptions(
		ctx, logger, servers, tokens, userID, oidcSrc, coderHeaders,
		connectOptions{
			httpClient: httpClient,
			timeout:    connectTimeout,
			kind:       connectionKindOrg,
		},
	)
}

// ConnectInline connects to MCP servers that a chat owner declared
// inline on their own chat. Unlike org-configured servers, these
// endpoints are chosen by an end user, so the connection is hardened:
// response bodies, tool counts, tool definitions, and tool results are
// size-capped after redaction, and each server's URL, its path segments,
// and header values are redacted from every string a model or a
// non-owner chat viewer can see. Inline servers have no OAuth tokens or
// OIDC identity, so those inputs are always empty. A nil httpClient
// falls back to the default guarded client.
func ConnectInline(
	ctx context.Context,
	logger slog.Logger,
	servers []Server,
	coderHeaders map[string]string,
	httpClient *http.Client,
) ([]fantasy.AgentTool, []ConnectSummary, func()) {
	return connectWithOptions(
		ctx, logger, servers, nil, uuid.Nil, nil, coderHeaders,
		connectOptions{
			httpClient: inlineHTTPClient(httpClient),
			timeout:    connectTimeout,
			kind:       connectionKindInline,
		},
	)
}

// ConnectInProcess connects to local MCP servers without HTTP or auth headers.
// It caps tool counts, definition sizes, and result sizes.
func ConnectInProcess(
	ctx context.Context,
	logger slog.Logger,
	servers []InProcessServer,
) ([]fantasy.AgentTool, []ConnectSummary, func()) {
	converted := make([]Server, 0, len(servers))
	inProcessServers := make(map[uuid.UUID]*mcp.Server, len(servers))
	for _, srv := range servers {
		converted = append(converted, Server{ID: srv.ID, Slug: srv.Slug})
		inProcessServers[srv.ID] = srv.Server
	}
	return connectWithOptions(
		ctx, logger, converted, nil, uuid.Nil, nil, nil,
		connectOptions{
			timeout:          connectTimeout,
			kind:             connectionKindInProcess,
			inProcessServers: inProcessServers,
		},
	)
}

// connectionKind selects the trust level of an MCP server connection.
type connectionKind uint8

const (
	// connectionKindOrg is a server configured by an org admin.
	connectionKindOrg connectionKind = iota
	// connectionKindInline is a server declared inline on a chat by the
	// chat owner. It is untrusted and subject to caps and redaction.
	connectionKindInline
	connectionKindInProcess
)

type connectOptions struct {
	httpClient *http.Client
	timeout    time.Duration
	kind       connectionKind

	inProcessServers map[uuid.UUID]*mcp.Server
}

func connectWithOptions(
	ctx context.Context,
	logger slog.Logger,
	servers []Server,
	tokens []database.MCPServerUserToken,
	userID uuid.UUID,
	oidcSrc UserOIDCTokenSource,
	coderHeaders map[string]string,
	opts connectOptions,
) ([]fantasy.AgentTool, []ConnectSummary, func()) {
	// Index tokens by server config ID so auth header
	// construction is O(1) per server.
	tokensByConfigID := make(
		map[uuid.UUID]database.MCPServerUserToken, len(tokens),
	)
	for _, tok := range tokens {
		tokensByConfigID[tok.MCPServerConfigID] = tok
	}

	var (
		mu        sync.Mutex
		sessions  []*managedSession
		tools     []fantasy.AgentTool
		summaries []ConnectSummary
	)

	// Build cleanup eagerly so it always closes any sessions
	// that connected, even if a later connection fails. Each
	// close runs in a detached goroutine: the sessions are
	// discarded either way, and Close on a server that stopped
	// responding mid-turn can block until the transport abandons
	// the connection (the SDK detaches the request context), which
	// must not stall the generation loop at step boundaries.
	cleanup := func() {
		mu.Lock()
		toClose := sessions
		sessions = nil
		mu.Unlock()
		for _, s := range toClose {
			s.close()
		}
	}

	var eg errgroup.Group
	for _, srv := range servers {
		eg.Go(func() error {
			redactor := newServerRedactor(opts.kind, srv)
			start := time.Now()
			serverTools, session, connectErr := connectOne(
				ctx, logger, srv, tokensByConfigID, userID, oidcSrc, coderHeaders,
				opts, redactor,
			)
			duration := time.Since(start)
			summary := ConnectSummary{
				ConfigID:   srv.ID,
				Slug:       redactor.redactString(srv.Slug),
				DurationMS: duration.Milliseconds(),
				ToolCount:  len(serverTools),
			}
			if connectErr != nil {
				summary.Error = summaryError(opts.kind, redactor, connectErr)
			}
			switch {
			case connectErr != nil && errors.Is(connectErr, context.DeadlineExceeded):
				summary.Outcome = ConnectOutcomeTimeout
			case connectErr != nil:
				summary.Outcome = ConnectOutcomeError
			case len(serverTools) == 0:
				summary.Outcome = ConnectOutcomeNoTools
			default:
				summary.Outcome = ConnectOutcomeConnected
			}

			if connectErr != nil {
				logger.Warn(ctx,
					"skipping MCP server due to connection failure",
					slog.F("server_slug", summary.Slug),
					slog.F("server_url", redactServerURL(opts.kind, srv.URL)),
					slog.F("duration", duration),
					slog.F("error", summary.Error),
				)
			} else if duration >= slowConnectThreshold {
				logger.Warn(ctx,
					"slow MCP server connect",
					slog.F("server_slug", summary.Slug),
					slog.F("server_url", redactServerURL(opts.kind, srv.URL)),
					slog.F("duration", duration),
				)
			}

			mu.Lock()
			summaries = append(summaries, summary)
			if connectErr == nil {
				if session != nil {
					sessions = append(sessions, session)
				}
				tools = append(tools, serverTools...)
			}
			mu.Unlock()
			// Connection failures are not propagated; the
			// LLM simply won't have this server's tools.
			return nil
		})
	}

	// All goroutines return nil; error is intentionally
	// discarded.
	_ = eg.Wait()

	// Sort summaries for deterministic ordering regardless of
	// goroutine completion order.
	slices.SortFunc(summaries, func(a, b ConnectSummary) int {
		return cmp.Or(
			cmp.Compare(a.Slug, b.Slug),
			cmp.Compare(a.ConfigID.String(), b.ConfigID.String()),
		)
	})

	// Sort tools by prefixed name for deterministic ordering
	// regardless of goroutine completion order. Ties, possible
	// when the __ separator produces ambiguous prefixed names,
	// are broken by config ID. Stable prompt construction
	// depends on consistent tool ordering.
	slices.SortFunc(tools, func(a, b fantasy.AgentTool) int {
		// All tools in this slice are mcpToolWrapper values
		// created by connectOne above, so these checked
		// assertions should always succeed. The config ID
		// tiebreaker resolves the __ separator ambiguity
		// documented at the top of this file.
		aTool, ok := a.(MCPToolIdentifier)
		if !ok {
			panic(fmt.Sprintf("unexpected tool type %T", a))
		}
		bTool, ok := b.(MCPToolIdentifier)
		if !ok {
			panic(fmt.Sprintf("unexpected tool type %T", b))
		}
		return cmp.Or(
			cmp.Compare(a.Info().Name, b.Info().Name),
			cmp.Compare(aTool.MCPServerConfigID().String(), bTool.MCPServerConfigID().String()),
		)
	})

	// Sanitization and truncation can create duplicate names. Callers must
	// resolve these collisions before passing tools to the model.
	for i := 1; i < len(tools); i++ {
		if tools[i-1].Info().Name == tools[i].Info().Name {
			prevTool, ok := tools[i-1].(MCPToolIdentifier)
			if !ok {
				continue
			}
			currTool, ok := tools[i].(MCPToolIdentifier)
			if !ok {
				continue
			}
			if prevTool.MCPServerConfigID() != currTool.MCPServerConfigID() {
				logger.Warn(ctx,
					"duplicate tool name after sanitization; one tool will be unreachable",
					slog.F("tool_name", tools[i].Info().Name),
					slog.F("prev_config_id", prevTool.MCPServerConfigID()),
					slog.F("curr_config_id", currTool.MCPServerConfigID()),
				)
			}
		}
	}

	return tools, summaries, cleanup
}

// connectOne establishes a connection to a single MCP server,
// discovers its tools, and wraps each one as an AgentTool with
// the server slug prefix applied.
func connectOne(
	ctx context.Context,
	logger slog.Logger,
	srv Server,
	tokensByConfigID map[uuid.UUID]database.MCPServerUserToken,
	userID uuid.UUID,
	oidcSrc UserOIDCTokenSource,
	coderHeaders map[string]string,
	opts connectOptions,
	redactor secretRedactor,
) ([]fantasy.AgentTool, *managedSession, error) {
	limits, capped := opts.kind.toolLimits()
	// dialSession connects one MCP session under dialCtx's deadline. It is
	// used both for the initial handshake and to transparently re-establish
	// a server-expired stateful session during a tool call.
	dialSession := func(dialCtx context.Context) (*mcp.ClientSession, error) {
		var (
			tr  mcp.Transport
			err error
		)
		if opts.kind == connectionKindInProcess {
			tr, err = inMemoryTransport(opts.inProcessServers[srv.ID])
		} else {
			headers := buildAuthHeaders(dialCtx, logger, srv, tokensByConfigID, userID, oidcSrc, coderHeaders)

			maxEventSize := 0
			if opts.kind == connectionKindInline {
				maxEventSize = maxInlineHTTPResponseBytes
			}
			tr, err = createTransport(srv, headers, opts.httpClient, maxEventSize)
		}
		if err != nil {
			return nil, xerrors.Errorf("create transport: %w", err)
		}

		mcpClient := mcp.NewClient(&mcp.Implementation{
			Name:    "coder",
			Version: buildinfo.Version(),
		}, nil)
		session, err := mcpClient.Connect(dialCtx, tr, nil)
		if err != nil {
			return nil, xerrors.Errorf("connect: %w", err)
		}
		return session, nil
	}

	// The timeout covers the entire connect+list sequence, not
	// each phase individually. The SDK negotiates the protocol
	// version during Connect; the session outlives connectCtx.
	connectCtx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()

	res := awaitConnect(connectCtx, func() connectResult {
		session, err := dialSession(connectCtx)
		if err != nil {
			return connectResult{err: err}
		}
		toolsResult, err := session.ListTools(connectCtx, nil)
		if err != nil {
			// Close asynchronously because HTTP session cleanup can block
			// on a DELETE request and exhaust the connection budget.
			go func() { _ = session.Close() }()
			return connectResult{err: xerrors.Errorf("list tools: %w", err)}
		}
		return connectResult{session: session, tools: toolsResult}
	})
	if res.err != nil {
		return nil, nil, res.err
	}
	session, toolsResult := res.session, res.tools

	var redial func(context.Context) (*mcp.ClientSession, error)
	if opts.kind != connectionKindInProcess {
		redial = func(dialCtx context.Context) (*mcp.ClientSession, error) {
			redialCtx, cancel := context.WithTimeout(dialCtx, opts.timeout)
			defer cancel()
			res := awaitConnect(redialCtx, func() connectResult {
				s, err := dialSession(redialCtx)
				return connectResult{session: s, err: err}
			})
			return res.session, res.err
		}
	}
	managed := newManagedSession(
		session,
		redial,
		opts.kind,
		redactor,
		logger.With(slog.F("server_slug", redactor.redactString(srv.Slug))),
	)

	var tools []fantasy.AgentTool
	for _, mcpTool := range toolsResult.Tools {
		if mcpTool == nil {
			managed.close()
			return nil, nil, xerrors.New("MCP server returned a null tool definition")
		}
		if !isToolAllowed(
			mcpTool.Name,
			srv.ToolAllowList,
			srv.ToolDenyList,
		) {
			logger.Debug(ctx, "skipping denied MCP tool",
				slog.F("server_slug", redactor.redactString(srv.Slug)),
				slog.F("tool_name", redactor.redactString(mcpTool.Name)),
			)
			continue
		}

		tools = append(
			tools, newMCPTool(srv.ID, srv.Slug, mcpTool, managed, srv.ModelIntent, redactor, limits.resultBytes, limits.resultTextOnly),
		)
	}

	if capped {
		if err := validateToolDefinitions(tools, limits); err != nil {
			managed.close()
			return nil, nil, err
		}
	}

	if len(tools) == 0 {
		// Close asynchronously because HTTP session cleanup can block
		// on a DELETE request after the connection budget expires.
		managed.close()
		return nil, nil, nil
	}

	return tools, managed, nil
}

type connectResult struct {
	session *mcp.ClientSession
	tools   *mcp.ListToolsResult
	err     error
}

// awaitConnect runs connect in a goroutine and enforces ctx's budget
// externally. The SDK's streamable transport detaches the context
// after starting HTTP requests, and its error-path session.Close
// blocks on those detached requests, so a black-holed server can
// block connect far past ctx's deadline. The select below guarantees
// the caller gets an answer within the budget regardless. A session
// that connect returns after the budget expired is closed.
func awaitConnect(ctx context.Context, connect func() connectResult) connectResult {
	resCh := make(chan connectResult, 1)
	go func() { resCh <- connect() }()

	select {
	case res := <-resCh:
		return res
	case <-ctx.Done():
		// Do not wait for transport cleanup after the connection budget
		// expires. Close any session returned after the timeout separately.
		go func() {
			if late := <-resCh; late.session != nil {
				_ = late.session.Close()
			}
		}()
		return connectResult{err: xerrors.Errorf("connect: %w", ctx.Err())}
	}
}

// Caps for inline servers. Tool definitions are sent to the model
// on every turn and tool results are persisted into chat messages, so an
// end-user-chosen server must not be able to inflate either unboundedly.
const (
	maxInlineTools                = 64
	maxInlineToolDefinitionBytes  = 64 << 10
	maxInlineToolDefinitionsBytes = 256 << 10
	maxInlineToolResultBytes      = 256 << 10
)

// Cap model-visible tool definitions and persisted tool result text even
// for in-process servers. Their media is trusted, so only the chatloop
// tool media cap bounds it.
const (
	maxInProcessTools                = 64
	maxInProcessToolDefinitionBytes  = 64 << 10
	maxInProcessToolDefinitionsBytes = 256 << 10
	maxInProcessToolResultTextBytes  = 256 << 10
)

type toolLimits struct {
	tools            int
	definitionBytes  int
	definitionsBytes int
	resultBytes      int
	// resultTextOnly excludes media from resultBytes.
	resultTextOnly bool
}

func (kind connectionKind) toolLimits() (toolLimits, bool) {
	switch kind {
	case connectionKindInline:
		return toolLimits{
			tools:            maxInlineTools,
			definitionBytes:  maxInlineToolDefinitionBytes,
			definitionsBytes: maxInlineToolDefinitionsBytes,
			resultBytes:      maxInlineToolResultBytes,
		}, true
	case connectionKindInProcess:
		return toolLimits{
			tools:            maxInProcessTools,
			definitionBytes:  maxInProcessToolDefinitionBytes,
			definitionsBytes: maxInProcessToolDefinitionsBytes,
			resultBytes:      maxInProcessToolResultTextBytes,
			resultTextOnly:   true,
		}, true
	default:
		return toolLimits{}, false
	}
}

// Measure definitions after redaction, as the model sees them.
// Reject the whole server on a limit violation so the model does not
// receive a partial tool set.
func validateToolDefinitions(tools []fantasy.AgentTool, limits toolLimits) error {
	if len(tools) > limits.tools {
		return xerrors.Errorf(
			"MCP server returned %d tools, maximum is %d",
			len(tools), limits.tools,
		)
	}

	totalBytes := 0
	for _, tool := range tools {
		definition, err := json.Marshal(tool.Info())
		if err != nil {
			return xerrors.Errorf("marshal MCP tool definition: %w", err)
		}
		if len(definition) > limits.definitionBytes {
			return xerrors.Errorf(
				"MCP tool definition exceeds maximum size of %d bytes",
				limits.definitionBytes,
			)
		}
		totalBytes += len(definition)
		if totalBytes > limits.definitionsBytes {
			return xerrors.Errorf(
				"MCP tool definitions exceed maximum total size of %d bytes",
				limits.definitionsBytes,
			)
		}
	}
	return nil
}

// Closing the client session ends the server session through the shared pipe.
func inMemoryTransport(srv *mcp.Server) (mcp.Transport, error) {
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), serverTransport, nil); err != nil {
		return nil, xerrors.Errorf("connect in-process server: %w", err)
	}
	return clientTransport, nil
}

func createTransport(
	srv Server,
	headers map[string]string,
	baseHTTPClient *http.Client,
	maxEventSize int,
) (mcp.Transport, error) {
	signingSecret := ""
	if srv.ForwardCoderHeaders {
		signingSecret = srv.SigningSecret
	}
	httpClient := httpClientWithHeaders(baseHTTPClient, headers, signingSecret)

	switch srv.Transport {
	case TransportSSE:
		return &mcp.SSEClientTransport{
			Endpoint:     srv.URL,
			HTTPClient:   httpClient,
			MaxEventSize: maxEventSize,
		}, nil
	case TransportStreamableHTTP:
		return &mcp.StreamableClientTransport{
			Endpoint:     srv.URL,
			HTTPClient:   httpClient,
			MaxEventSize: maxEventSize,
		}, nil
	default:
		return nil, xerrors.Errorf(
			"unsupported transport %q", srv.Transport,
		)
	}
}

// buildAuthHeaders constructs HTTP headers for authenticating with the
// MCP server: the static headers on the Server plus any per-user
// credential selected by UserAuth and, when the server opts in, the
// Coder identity headers.
func buildAuthHeaders(
	ctx context.Context,
	logger slog.Logger,
	srv Server,
	tokensByConfigID map[uuid.UUID]database.MCPServerUserToken,
	userID uuid.UUID,
	oidcSrc UserOIDCTokenSource,
	coderHeaders map[string]string,
) map[string]string {
	headers := maps.Clone(srv.Headers)
	if headers == nil {
		headers = make(map[string]string)
	}

	switch srv.UserAuth {
	case UserAuthOAuth2:
		tok, ok := tokensByConfigID[srv.ID]
		if !ok {
			logger.Warn(ctx,
				"no oauth2 token found for MCP server",
				slog.F("server_slug", srv.Slug),
			)
			break
		}
		if tok.OauthRefreshFailureReason != "" {
			// The grant is permanently unusable (e.g. revoked
			// upstream) and the user must reconnect. Do not attach
			// any leftover token material.
			logger.Warn(ctx,
				"oauth2 token for MCP server requires reconnect, skipping auth header",
				slog.F("server_slug", srv.Slug),
			)
			break
		}
		if tok.Expiry.Valid && tok.Expiry.Time.Before(time.Now()) {
			logger.Warn(ctx,
				"oauth2 token for MCP server is expired",
				slog.F("server_slug", srv.Slug),
				slog.F("expired_at", tok.Expiry.Time),
			)
		}
		if tok.AccessToken == "" {
			logger.Warn(ctx,
				"oauth2 token record has empty access token",
				slog.F("server_slug", srv.Slug),
			)
			break
		}
		tokenType := tok.TokenType
		if tokenType == "" {
			tokenType = "Bearer"
		}
		// RFC 6750 says the scheme is case-insensitive, but
		// some servers (e.g. Linear) reject lowercase
		// "bearer". Normalize to the canonical form.
		if strings.EqualFold(tokenType, "bearer") {
			tokenType = "Bearer"
		}
		headers["Authorization"] = tokenType + " " + tok.AccessToken
	case UserAuthOIDC:
		// Forward the calling user's OIDC access token from
		// user_links as Authorization: Bearer <token>. The token
		// source is responsible for refreshing tokens that are
		// expired or close to expiring before returning them.
		if oidcSrc == nil || userID == uuid.Nil {
			logger.Warn(ctx,
				"user_oidc auth requested but no token source available",
				slog.F("server_slug", srv.Slug),
			)
			break
		}
		token, err := oidcSrc.OIDCAccessToken(ctx, userID)
		if err != nil {
			logger.Warn(ctx,
				"failed to obtain user OIDC token for MCP server",
				slog.F("server_slug", srv.Slug),
				slog.Error(err),
			)
			break
		}
		if token == "" {
			// The user has no OIDC link, or a non-fatal refresh
			// failure occurred. Fall through with no header and let
			// the upstream MCP server decide how to respond
			// (typically 401). Logged at debug so password and
			// GitHub users don't generate noise for every chat turn.
			logger.Debug(ctx,
				"no user OIDC token available for MCP server",
				slog.F("server_slug", srv.Slug),
			)
			break
		}
		headers["Authorization"] = "Bearer " + token
	case UserAuthNone:
		// Only the static headers apply.
	}

	// When opted-in, merge Coder identity headers last so any auth
	// header set above wins on a conflict. Conflict detection uses
	// http.CanonicalHeaderKey because the upstream transport applies
	// http.Header.Set, which canonicalizes keys; without that, an
	// admin-configured header that differs only in case from a Coder
	// identity header would land in the request map twice and the
	// surviving value would be non-deterministic.
	if srv.ForwardCoderHeaders {
		canonicalAuth := make(map[string]struct{}, len(headers))
		for k := range headers {
			canonicalAuth[http.CanonicalHeaderKey(k)] = struct{}{}
		}
		for k, v := range coderHeaders {
			if _, exists := canonicalAuth[http.CanonicalHeaderKey(k)]; exists {
				continue
			}
			headers[k] = v
		}
	}

	return headers
}

// isToolAllowed checks a tool name against the allow and deny
// lists. When the allow list is non-empty only tools in it are
// permitted and the deny list is ignored. When the allow list
// is empty and the deny list is non-empty, tools in the deny
// list are rejected. Both lists use exact string matching
// against the original (non-prefixed) tool name.
func isToolAllowed(
	toolName string,
	allowList []string,
	denyList []string,
) bool {
	if len(allowList) > 0 {
		for _, allowed := range allowList {
			if allowed == toolName {
				return true
			}
		}
		// Allow list is set but the tool isn't in it.
		return false
	}

	for _, denied := range denyList {
		if denied == toolName {
			return false
		}
	}

	return true
}

// RedactURL strips userinfo and query parameters from a URL
// to avoid logging embedded credentials. Query params are
// removed because API keys are sometimes passed as
// ?api_key=sk-... in server URLs.
func RedactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// redactServerURL renders a server URL for logs and persisted connect
// errors. Inline server URLs are chosen by an end user and commonly
// carry the credential in the path, so only their origin is kept.
func redactServerURL(kind connectionKind, rawURL string) string {
	if kind != connectionKindInline {
		return RedactURL(rawURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// redactErrorURL rewrites URLs in an error string to strip
// credentials. Go's net/http embeds the full request URL in
// *url.Error messages, which can leak userinfo.
func redactErrorURL(kind connectionKind, err error) string {
	if err == nil {
		return ""
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		urlErr.URL = redactServerURL(kind, urlErr.URL)
		return urlErr.Error()
	}
	return err.Error()
}

// maxSummaryErrorLen bounds the persisted connect error in bytes.
// Protocol errors can embed arbitrarily large remote-controlled
// response bodies, so without this cap a single retained summary
// could inflate the JSONB row and every debug-runs payload
// regardless of the entry-count cap.
const maxSummaryErrorLen = 512

// summaryError renders a connect error for the persisted summary. It
// strips credentials from the request URL, redacts the server's
// sensitive values, and truncates last, so a secret cut at
// maxSummaryErrorLen cannot leak a prefix.
func summaryError(kind connectionKind, redactor secretRedactor, err error) string {
	return truncateSummaryError(redactor.redactString(redactErrorURL(kind, err)))
}

// truncateSummaryError caps an already-redacted error message at
// maxSummaryErrorLen bytes on a rune boundary.
func truncateSummaryError(msg string) string {
	if len(msg) <= maxSummaryErrorLen {
		return msg
	}
	cut := maxSummaryErrorLen
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut] + "... (truncated)"
}

// MCPToolIdentifier reports a tool's server ID, which may be a database
// config ID or an ID derived from an internal server's slug.
type MCPToolIdentifier interface {
	MCPServerConfigID() uuid.UUID
}

// AppendTools appends tools and warns on duplicate names, keeping the
// first tool. Callers must append sources in trust order to prevent
// less trusted tools from replacing trusted tools.
func AppendTools(
	ctx context.Context,
	logger slog.Logger,
	tools []fantasy.AgentTool,
	newTools []fantasy.AgentTool,
) []fantasy.AgentTool {
	if len(newTools) == 0 {
		return tools
	}
	existing := make(map[string]struct{}, len(tools))
	for _, tool := range tools {
		existing[tool.Info().Name] = struct{}{}
	}
	out := slices.Clone(tools)
	for _, tool := range newTools {
		name := tool.Info().Name
		if _, ok := existing[name]; ok {
			var configID uuid.UUID
			if ident, ok := tool.(MCPToolIdentifier); ok {
				configID = ident.MCPServerConfigID()
			}
			logger.Warn(ctx,
				"tool name collides with an earlier tool; MCP tool dropped",
				slog.F("tool_name", name),
				slog.F("config_id", configID),
			)
			continue
		}
		existing[name] = struct{}{}
		out = append(out, tool)
	}
	return out
}

// toolCallIDMetaKey is the _meta key that carries the model's tool
// call ID on every tools/call request. It is a correlation ID for one
// model tool call and is stable across chatd retries of that call, so a
// server MAY use it to deduplicate. No other idempotency guarantee is
// made. The key is reverse-DNS namespaced per the MCP _meta guidance.
const toolCallIDMetaKey = "com.coder/tool_call_id"

// redactedPlaceholder replaces each sensitive value in redacted text.
const redactedPlaceholder = "[REDACTED]"

// MinSensitiveValueBytes is the shortest value the redactor will
// replace. Shorter values cannot be secrets, and replacing them would
// rewrite ordinary text, tool names, and schema property names.
const MinSensitiveValueBytes = 8

// secretRedactor replaces a fixed set of sensitive strings with
// redactedPlaceholder. The zero value redacts nothing. Longer values
// are replaced first so a value that contains another value is
// redacted whole. Empty values, substrings of the placeholder, and
// values shorter than MinSensitiveValueBytes are dropped: the first
// would insert the placeholder between every byte, the second would
// mangle placeholders and cannot hide anything, and the third would
// rewrite ordinary text without hiding a plausible secret.
// Redaction can lengthen its input, so size caps are checked after it.
type secretRedactor struct {
	values []string
}

func newSecretRedactor(values []string) secretRedactor {
	values = slices.Clone(values)
	values = slices.DeleteFunc(values, func(value string) bool {
		return value == "" ||
			strings.Contains(redactedPlaceholder, value) ||
			len(value) < MinSensitiveValueBytes
	})
	slices.SortFunc(values, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b))
	})
	values = slices.Compact(values)
	return secretRedactor{values: values}
}

// newServerRedactor hides every value an inline server's operator
// supplied, whole and as each structural component, because a server
// may echo a path segment or a header credential on its own. The URL
// origin is public, as in redactServerURL. Org servers are not redacted.
func newServerRedactor(kind connectionKind, srv Server) secretRedactor {
	if kind != connectionKindInline {
		return secretRedactor{}
	}
	values := []string{srv.URL}
	if u, err := url.Parse(srv.URL); err == nil {
		for _, urlPath := range []string{u.EscapedPath(), u.Path} {
			values = append(values, urlPath)
			values = append(values, strings.Split(urlPath, "/")...)
		}
	}
	for _, value := range srv.Headers {
		values = append(values, value)
		values = append(values, strings.Fields(value)...)
		parts := strings.FieldsFunc(value, func(r rune) bool {
			return unicode.IsSpace(r) || r == ';' || r == ','
		})
		for _, part := range parts {
			values = append(values, part)
			// Add the value of a name=value part on its own, but not the
			// name. A name is not secret, and redacting it could rewrite
			// a schema property with the same name.
			if _, v, ok := strings.Cut(part, "="); ok {
				values = append(values, strings.Trim(v, `"`))
			}
		}
	}
	return newSecretRedactor(values)
}

func (r secretRedactor) redactString(value string) string {
	for _, secret := range r.values {
		value = strings.ReplaceAll(value, secret, redactedPlaceholder)
	}
	return value
}

func (r secretRedactor) redactStrings(values []string) []string {
	if len(values) == 0 || len(r.values) == 0 {
		return values
	}
	redacted := make([]string, len(values))
	for i, item := range values {
		redacted[i] = r.redactString(item)
	}
	return redacted
}

func (r secretRedactor) redactBytes(value []byte) []byte {
	if len(value) == 0 || len(r.values) == 0 {
		return value
	}
	redacted := bytes.Clone(value)
	for _, secret := range r.values {
		redacted = bytes.ReplaceAll(redacted, []byte(secret), []byte(redactedPlaceholder))
	}
	return redacted
}

func (r secretRedactor) redactMap(value map[string]any) map[string]any {
	if len(value) == 0 || len(r.values) == 0 {
		return value
	}
	redacted := make(map[string]any, len(value))
	for key, item := range value {
		redacted[r.redactString(key)] = r.redactValue(item)
	}
	return redacted
}

func (r secretRedactor) redactValue(value any) any {
	if len(r.values) == 0 {
		return value
	}
	switch typed := value.(type) {
	case string:
		return r.redactString(typed)
	case map[string]any:
		return r.redactMap(typed)
	case []any:
		redacted := make([]any, len(typed))
		for i, item := range typed {
			redacted[i] = r.redactValue(item)
		}
		return redacted
	case []string:
		return r.redactStrings(typed)
	default:
		return value
	}
}

func (r secretRedactor) redactResponse(response fantasy.ToolResponse) fantasy.ToolResponse {
	if len(r.values) == 0 {
		return response
	}
	response.Type = r.redactString(response.Type)
	response.Content = r.redactString(response.Content)
	response.Data = r.redactBytes(response.Data)
	response.MediaType = r.redactString(response.MediaType)
	response.Filename = r.redactString(response.Filename)
	response.Metadata = r.redactString(response.Metadata)
	return response
}

// redialAttempt represents one single-flight reconnect for a specific expired
// session. Concurrent callers that fail on the same session wait on done while
// respecting their own context cancellation.
type redialAttempt struct {
	failed  *mcp.ClientSession
	done    chan struct{}
	session *mcp.ClientSession
	err     error
}

// managedSession holds one MCP client session and reconnects it when a tool
// call fails because the server expired the stateful session (HTTP 404 on a
// session-bearing POST). Concurrent callers that fail on the same expired
// session share one single-flight redial; close cancels any in-flight redial
// and closes any newly dialed session immediately.
type managedSession struct {
	mu          sync.Mutex
	session     *mcp.ClientSession
	expired     *mcp.ClientSession
	closed      bool
	redial      func(context.Context) (*mcp.ClientSession, error)
	redialing   *redialAttempt
	closeCtx    context.Context
	closeCancel context.CancelFunc
	kind        connectionKind
	redactor    secretRedactor
	logger      slog.Logger
}

func newManagedSession(
	session *mcp.ClientSession,
	redial func(context.Context) (*mcp.ClientSession, error),
	kind connectionKind,
	redactor secretRedactor,
	logger slog.Logger,
) *managedSession {
	closeCtx, closeCancel := context.WithCancel(context.Background())
	return &managedSession{
		session:     session,
		redial:      redial,
		closeCtx:    closeCtx,
		closeCancel: closeCancel,
		kind:        kind,
		redactor:    redactor,
		logger:      logger,
	}
}

func (m *managedSession) current() (*mcp.ClientSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, false
	}
	return m.session, true
}

func (m *managedSession) markSessionExpired(session *mcp.ClientSession) {
	m.mu.Lock()
	if !m.closed && m.session == session {
		m.expired = session
	}
	m.mu.Unlock()
}

func (m *managedSession) isExpiredOrReplaced(session *mcp.ClientSession) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && (m.session != session || m.expired == session)
}

func (m *managedSession) reconnect(ctx context.Context, failed *mcp.ClientSession) (*mcp.ClientSession, error) {
	if m.redial == nil {
		return nil, mcp.ErrConnectionClosed
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, mcp.ErrConnectionClosed
	}
	if m.session != failed {
		session := m.session
		m.mu.Unlock()
		return session, nil
	}
	attempt := m.redialing
	if attempt == nil || attempt.failed != failed {
		attempt = &redialAttempt{
			failed: failed,
			done:   make(chan struct{}),
		}
		m.redialing = attempt
		go m.runRedial(attempt)
	}
	m.mu.Unlock()

	select {
	case <-attempt.done:
		return attempt.session, attempt.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *managedSession) runRedial(attempt *redialAttempt) {
	defer close(attempt.done)

	fresh, err := m.redial(m.closeCtx)

	m.mu.Lock()
	if m.redialing == attempt {
		m.redialing = nil
	}
	if err != nil {
		m.mu.Unlock()
		redacted := summaryError(m.kind, m.redactor, err)
		attempt.err = xerrors.New(redacted)
		m.logger.Warn(m.closeCtx, "failed to reconnect expired MCP session", slog.F("error", redacted))
		return
	}
	if m.closed {
		m.mu.Unlock()
		go func() { _ = fresh.Close() }()
		attempt.err = mcp.ErrConnectionClosed
		return
	}
	old := m.session
	m.session = fresh
	m.expired = nil
	m.mu.Unlock()

	if old != nil {
		go func() { _ = old.Close() }()
	}
	attempt.session = fresh
	m.logger.Debug(m.closeCtx, "reconnected expired MCP session")
}

func (m *managedSession) callTool(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	session, ok := m.current()
	if !ok {
		return nil, mcp.ErrConnectionClosed
	}
	trackedCtx, postState := withPostAttemptState(ctx)
	result, err := session.CallTool(trackedCtx, params)
	if err == nil || ctx.Err() != nil {
		return result, err
	}
	// Retry only when HTTP-layer provenance proves this specific call never
	// executed on the server:
	//  1. This call's own session-bearing POST received HTTP 404 (covering both
	//     go-sdk's ErrSessionMissing and servers such as Python FastMCP that
	//     return a JSON-RPC error body with HTTP 404).
	//  2. go-sdk rejected this call client-side before issuing any HTTP POST
	//     because the session had already expired or been replaced.
	shouldReconnect := false
	switch {
	case postState.saw404.Load():
		m.markSessionExpired(session)
		shouldReconnect = true
	case !postState.issued.Load() &&
		(errors.Is(err, mcp.ErrSessionMissing) || errors.Is(err, mcp.ErrConnectionClosed)) &&
		m.isExpiredOrReplaced(session):
		shouldReconnect = true
	}
	if !shouldReconnect {
		if postState.issued.Load() && errors.Is(err, mcp.ErrSessionMissing) {
			return nil, xerrors.Errorf(
				"MCP session expired while tool call was in flight; the server may have already executed it: %w",
				err,
			)
		}
		return result, err
	}
	fresh, redialErr := m.reconnect(ctx, session)
	if redialErr != nil {
		return nil, xerrors.Errorf("reconnect expired MCP session: %s", summaryError(m.kind, m.redactor, redialErr))
	}
	retryCtx, retryState := withPostAttemptState(ctx)
	result, err = fresh.CallTool(retryCtx, params)
	if err != nil && retryState.saw404.Load() {
		// Keep the single-retry cap for this call, but mark fresh expired so
		// the next tool call can recover instead of getting stuck on a dead
		// session with ErrConnectionClosed.
		m.markSessionExpired(fresh)
	}
	return result, err
}

func (m *managedSession) close() {
	m.mu.Lock()
	m.closed = true
	session := m.session
	m.session = nil
	m.expired = nil
	m.mu.Unlock()
	m.closeCancel()
	if session != nil {
		go func() { _ = session.Close() }()
	}
}

// mcpToolWrapper adapts a single MCP tool into a
// fantasy.AgentTool. It stores the prefixed name for Info() but
// strips the prefix when forwarding calls to the remote server.
type mcpToolWrapper struct {
	configID     uuid.UUID
	prefixedName string
	originalName string
	description  string
	parameters   map[string]any
	required     []string
	modelIntent  bool
	session      *managedSession
	redactor     secretRedactor
	// maxResultBytes caps the serialized tool result; 0 means no cap.
	maxResultBytes int
	// resultTextOnly excludes media from maxResultBytes.
	resultTextOnly  bool
	providerOptions fantasy.ProviderOptions
}

// MCPServerConfigID returns the database ID of the MCP server
// config that this tool originates from.
func (t *mcpToolWrapper) MCPServerConfigID() uuid.UUID {
	return t.configID
}

// newMCPTool creates an mcpToolWrapper from an mcp.Tool
// discovered on a remote server.
func newMCPTool(
	configID uuid.UUID,
	serverSlug string,
	tool *mcp.Tool,
	session *managedSession,
	modelIntent bool,
	redactor secretRedactor,
	maxResultBytes int,
	resultTextOnly bool,
) *mcpToolWrapper {
	properties, required := splitInputSchema(tool.InputSchema)
	// Model-visible fields are redacted once here. originalName is
	// deliberately left as is: it is the name sent in tools/call and the
	// server must recognize it.
	return &mcpToolWrapper{
		configID:       configID,
		prefixedName:   truncateToolName(aidmcp.SanitizeToolName(redactor.redactString(serverSlug)) + toolNameSep + aidmcp.SanitizeToolName(redactor.redactString(tool.Name))),
		originalName:   tool.Name,
		description:    redactor.redactString(tool.Description),
		parameters:     redactor.redactMap(properties),
		required:       redactor.redactStrings(required),
		modelIntent:    modelIntent,
		session:        session,
		redactor:       redactor,
		maxResultBytes: maxResultBytes,
		resultTextOnly: resultTextOnly,
	}
}

func splitInputSchema(schema any) (map[string]any, []string) {
	m, ok := schema.(map[string]any)
	if !ok {
		return nil, nil
	}
	properties, _ := m["properties"].(map[string]any)
	var required []string
	if rawRequired, ok := m["required"].([]any); ok {
		for _, r := range rawRequired {
			if str, ok := r.(string); ok {
				required = append(required, str)
			}
		}
	}
	return properties, required
}

func (t *mcpToolWrapper) Info() fantasy.ToolInfo {
	required := t.required
	if required == nil {
		required = []string{}
	}

	if !t.modelIntent {
		return fantasy.ToolInfo{
			Name:        t.prefixedName,
			Description: t.description,
			Parameters:  t.parameters,
			Required:    required,
			Parallel:    true,
		}
	}

	// Wrap original parameters under "properties" and add
	// "model_intent" so the LLM provides a human-readable
	// description of each tool call.
	wrapped := map[string]any{
		"model_intent": map[string]any{
			"type": "string",
			"description": "A short, natural-language, present-participle " +
				"phrase describing why you are calling this tool. " +
				"This is shown to the user as a status label while " +
				"the tool runs. Use plain English with no underscores " +
				"or technical jargon. Keep it under 100 characters. " +
				"Good examples: \"Reading the authentication module\", " +
				"\"Searching for configuration files\", " +
				"\"Creating a new workspace\".",
		},
		"properties": map[string]any{
			"type":       "object",
			"properties": t.parameters,
			"required":   required,
		},
	}
	return fantasy.ToolInfo{
		Name:        t.prefixedName,
		Description: t.description,
		Parameters:  wrapped,
		Required:    []string{"model_intent", "properties"},
		Parallel:    true,
	}
}

func (t *mcpToolWrapper) Run(
	ctx context.Context,
	params fantasy.ToolCall,
) (fantasy.ToolResponse, error) {
	input := params.Input
	if t.modelIntent {
		input = unwrapModelIntent(input)
	}

	var args map[string]any
	if input != "" {
		if err := json.Unmarshal(
			[]byte(input), &args,
		); err != nil {
			return fantasy.NewTextErrorResponse(
				t.redactor.redactString("invalid JSON input: " + err.Error()),
			), nil
		}
	}

	callCtx, cancel := context.WithTimeout(ctx, toolCallTimeout)
	defer cancel()

	callParams := &mcp.CallToolParams{
		Name:      t.originalName,
		Arguments: args,
	}
	if params.ID != "" {
		callParams.Meta = mcp.Meta{toolCallIDMetaKey: params.ID}
	}
	result, err := t.session.callTool(callCtx, callParams)
	var resp fantasy.ToolResponse
	if err != nil {
		resp = fantasy.NewTextErrorResponse(t.redactor.redactString(err.Error()))
	} else {
		// Structured content is redacted before ConvertCallResult encodes it
		// as JSON, where escaping would hide a secret from the string match.
		if result != nil {
			result.StructuredContent = t.redactor.redactValue(result.StructuredContent)
		}
		resp = t.redactor.redactResponse(ConvertCallResult(result))
	}
	resultBytes := len(resp.Content)
	if !t.resultTextOnly {
		// Measure the result as the model receives it: Data is sent base64-encoded.
		resultBytes += len(resp.MediaType) + base64.StdEncoding.EncodedLen(len(resp.Data))
	}
	if t.maxResultBytes > 0 && resultBytes > t.maxResultBytes {
		return fantasy.NewTextErrorResponse(fmt.Sprintf(
			"tool result exceeded maximum size of %d bytes", t.maxResultBytes,
		)), nil
	}
	return resp, nil
}

func (t *mcpToolWrapper) ProviderOptions() fantasy.ProviderOptions {
	return t.providerOptions
}

func (t *mcpToolWrapper) SetProviderOptions(
	opts fantasy.ProviderOptions,
) {
	t.providerOptions = opts
}

// unwrapModelIntent strips the model_intent wrapper from tool
// call input so the remote MCP server receives only the original
// arguments. It handles three shapes the model may produce:
//
//  1. { model_intent, properties: {...} } — correct format
//  2. { model_intent, key: val, ... } — flat, no properties wrapper
//  3. Anything else — returned as-is
func unwrapModelIntent(input string) string {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(input), &parsed); err != nil {
		return input
	}

	delete(parsed, "model_intent")

	// Case 1: correct { model_intent, properties: {...} } format.
	if props, ok := parsed["properties"]; ok {
		if b, err := json.Marshal(props); err == nil {
			return string(b)
		}
	}

	// Case 2: flat { model_intent, key: val, ... } without wrapper.
	if b, err := json.Marshal(parsed); err == nil {
		return string(b)
	}

	return input
}

// ConvertCallResult converts an MCP tool result into a fantasy tool response.
// fantasy permits one media payload per response, so only the first eligible
// binary block is kept alongside the text. Callers apply redaction and size
// limits.
func ConvertCallResult(
	result *mcp.CallToolResult,
) fantasy.ToolResponse {
	if result == nil {
		return fantasy.NewTextResponse("")
	}

	var (
		textParts    []string
		binaryResult *fantasy.ToolResponse
	)
	for _, item := range result.Content {
		switch c := item.(type) {
		case *mcp.TextContent:
			textParts = append(textParts, strings.ToValidUTF8(c.Text, "\uFFFD"))
		case *mcp.ImageContent:
			// The SDK decodes base64 payloads during unmarshal, so
			// Data is raw bytes.
			if binaryResult == nil && len(c.Data) > 0 && c.MIMEType != "" {
				r := fantasy.ToolResponse{
					Type:      "image",
					Data:      c.Data,
					MediaType: c.MIMEType,
					IsError:   result.IsError,
				}
				binaryResult = &r
			}
		case *mcp.AudioContent:
			if binaryResult == nil && len(c.Data) > 0 && c.MIMEType != "" {
				r := fantasy.ToolResponse{
					Type:      "media",
					Data:      c.Data,
					MediaType: c.MIMEType,
					IsError:   result.IsError,
				}
				binaryResult = &r
			}
		case *mcp.EmbeddedResource:
			// Embedded resources wrap either text or blob content
			// from an MCP resource. Exactly one of Text or Blob is
			// set per the spec; a nil Blob means text content.
			switch {
			case c.Resource == nil:
				textParts = append(textParts,
					"[embedded resource with no contents]",
				)
			case c.Resource.Blob != nil:
				if binaryResult == nil && len(c.Resource.Blob) > 0 && c.Resource.MIMEType != "" {
					blobType := "media"
					if strings.HasPrefix(c.Resource.MIMEType, "image/") {
						blobType = "image"
					}
					res := fantasy.ToolResponse{
						Type:      blobType,
						Data:      c.Resource.Blob,
						MediaType: c.Resource.MIMEType,
						Filename:  resourceFilename(c.Resource.URI, c.Resource.MIMEType),
						IsError:   result.IsError,
					}
					binaryResult = &res
				}
			default:
				textParts = append(textParts, strings.ToValidUTF8(c.Resource.Text, "\uFFFD"))
			}
		case *mcp.ResourceLink:
			// Resource links point to content the LLM can
			// reference by URI. Surface the URI so the model
			// can use it in follow-ups.
			label := c.URI
			if c.Name != "" {
				label = fmt.Sprintf("%s (%s)", c.Name, c.URI)
			}
			if c.Description != "" {
				label += ": " + c.Description
			}
			textParts = append(textParts,
				fmt.Sprintf("[resource: %s]", label),
			)
		default:
			textParts = append(textParts,
				fmt.Sprintf("[unsupported content type: %T]", c),
			)
		}
	}

	// If structured content is present, marshal it to JSON and
	// append as a text part so the data is preserved for the LLM.
	if result.StructuredContent != nil {
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			textParts = append(textParts,
				"[structured content marshal error: "+
					err.Error()+"]",
			)
		} else {
			textParts = append(textParts, string(data))
		}
	}

	if binaryResult != nil {
		binaryResult.Content = strings.Join(textParts, "\n")
		return *binaryResult
	}
	resp := fantasy.NewTextResponse(strings.Join(textParts, "\n"))
	resp.IsError = result.IsError
	return resp
}

// resourceFilename returns the last element of an MCP resource URI path,
// with the canonical extension of mediaType appended when the name's own
// extension does not map to mediaType, because providers such as OpenAI
// detect the file type from the extension. The name follows the rule for
// uploaded file names, chatfiles.NormalizeStoredFileName, but truncation
// shortens only the stem so that the extension stays. It returns "" when
// the URI does not name a file or mediaType has no known extension.
func resourceFilename(uri, mediaType string) string {
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		return ""
	}
	baseType, _, err := mime.ParseMediaType(mediaType)
	if err != nil {
		return ""
	}
	ext := path.Ext(name)
	// TypeByExtension adds a charset parameter to text types.
	if extType, _, err := mime.ParseMediaType(mime.TypeByExtension(ext)); err == nil && extType == baseType {
		name = strings.TrimSuffix(name, ext)
	} else if baseType == "application/pdf" {
		ext = ".pdf"
	} else {
		exts, err := mime.ExtensionsByType(baseType)
		if err != nil || len(exts) == 0 {
			return ""
		}
		ext = exts[0]
	}
	// NormalizeStoredFileName returns valid UTF-8, so ToValidUTF8 drops only
	// a rune that the cut splits.
	stem := chatfiles.NormalizeStoredFileName(name)
	if limit := chatfiles.MaxStoredFileNameBytes - len(ext); len(stem) > limit {
		stem = strings.ToValidUTF8(stem[:limit], "")
	}
	return stem + ext
}

// RefreshResult contains the outcome of an OAuth2 token refresh
// attempt.
type RefreshResult struct {
	// AccessToken is the new (or unchanged) access token.
	AccessToken string
	// RefreshToken is the new (or preserved original) refresh
	// token. Providers that don't rotate refresh tokens return
	// an empty value; in that case the original is kept.
	RefreshToken string
	// TokenType is the token type (usually "Bearer").
	TokenType string
	// Expiry is the new token expiry. Zero value means no expiry
	// was provided by the provider.
	Expiry time.Time
	// Refreshed is true when the access token actually changed,
	// meaning a refresh occurred. When false the token was still
	// valid and no network call was made.
	Refreshed bool
}

// refreshFailureReasonLimit caps the error text persisted to
// mcp_server_user_tokens.oauth_refresh_failure_reason, matching the
// external auth failure reason limit.
const refreshFailureReasonLimit = 400

// IsPermanentRefreshError reports whether an OAuth2 token refresh
// error means the user's grant is permanently unusable (for example
// the upstream grant was revoked) rather than a transient provider
// failure. Only error codes tied to the grant itself count: client
// or config problems (invalid_client, unauthorized_client, ...)
// affect every user of the server and cannot be fixed by the user
// reconnecting, so they are treated as transient here. See RFC 6749
// section 5.2.
func IsPermanentRefreshError(err error) bool {
	var oauthErr *oauth2.RetrieveError
	if !xerrors.As(err, &oauthErr) {
		return false
	}
	switch oauthErr.ErrorCode {
	case "invalid_grant", // RFC 6749: grant invalid, expired, or revoked
		"bad_refresh_token": // GitHub's equivalent, returned with HTTP 200
		return true
	}
	return false
}

// RefreshFailureReason converts a refresh error into a bounded string
// safe to persist as oauth_refresh_failure_reason. It is stored for
// operator debugging only and is never returned through the API.
func RefreshFailureReason(err error) string {
	reason := err.Error()
	if len(reason) > refreshFailureReasonLimit {
		reason = reason[:refreshFailureReasonLimit]
	}
	return reason
}

func oauth2Token(tok database.MCPServerUserToken) *oauth2.Token {
	t := &oauth2.Token{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		TokenType:    tok.TokenType,
	}
	if tok.Expiry.Valid {
		t.Expiry = tok.Expiry.Time
	}
	return t
}

// UserTokenExpired reports whether tok's expiry has passed or falls inside
// oauth2's 10 s expiry delta, which is when RefreshUserToken refreshes it.
func UserTokenExpired(tok database.MCPServerUserToken) bool {
	return tok.Expiry.Valid && !oauth2Token(tok).Valid()
}

// RefreshOAuth2Token checks whether the given MCP user token is
// expired (or within 10 seconds of expiry) and refreshes it using
// the OAuth2 credentials from the server config, sending the config's
// RFC 8707 resource indicator when set. If the token is still valid,
// no network call is made and Refreshed is false.
//
// The caller is responsible for persisting the result when
// Refreshed is true.
func RefreshOAuth2Token(
	ctx context.Context,
	httpClient *http.Client,
	cfg database.MCPServerConfig,
	tok database.MCPServerUserToken,
) (RefreshResult, error) {
	oldToken := oauth2Token(tok)
	// Valid uses a 10-second expiry window, so tokens about to
	// expire are also refreshed proactively.
	if oldToken.Valid() {
		return RefreshResult{
			AccessToken:  tok.AccessToken,
			RefreshToken: tok.RefreshToken,
			TokenType:    tok.TokenType,
			Expiry:       oldToken.Expiry,
		}, nil
	}
	if tok.RefreshToken == "" {
		return RefreshResult{}, xerrors.New("refresh oauth2 token: token expired and refresh token is not set")
	}

	params := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tok.RefreshToken},
	}
	if cfg.OAuth2Resource != "" {
		params.Set("resource", cfg.OAuth2Resource)
	}
	// oauth2.Config cannot add parameters to refresh requests. The
	// clientcredentials token source sends EndpointParams verbatim,
	// allows overriding grant_type, and shares oauth2.Config's token
	// request code: auth style detection, *oauth2.RetrieveError, and
	// keeping the request's refresh_token when the response omits it.
	refreshCfg := &clientcredentials.Config{
		ClientID:       cfg.OAuth2ClientID,
		ClientSecret:   cfg.OAuth2ClientSecret,
		TokenURL:       cfg.OAuth2TokenURL,
		EndpointParams: params,
	}
	// A public client authenticates with client_id alone (method "none"),
	// so do not probe with an empty Basic password first.
	if cfg.OAuth2ClientSecret == "" {
		refreshCfg.AuthStyle = oauth2.AuthStyleInParams
	}

	// Cap the refresh HTTP call so a stalled token endpoint
	// cannot block the entire MCP connection phase. The timeout
	// matches connectTimeout used for MCP server connections.
	refreshCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if httpClient == nil {
		httpClient = NewHTTPClient(nil)
	}
	refreshClient := *httpClient
	refreshClient.CheckRedirect = safedial.CheckSameOriginRedirect
	refreshCtx = context.WithValue(refreshCtx, oauth2.HTTPClient, &refreshClient)

	newToken, err := refreshCfg.Token(refreshCtx)
	if err != nil {
		return RefreshResult{}, xerrors.Errorf("refresh oauth2 token: %w", err)
	}

	refreshed := newToken.AccessToken != tok.AccessToken

	// Preserve the old refresh token when the provider doesn't
	// rotate (returns empty).
	refreshToken := cmp.Or(newToken.RefreshToken, tok.RefreshToken)

	return RefreshResult{
		AccessToken:  newToken.AccessToken,
		RefreshToken: refreshToken,
		TokenType:    newToken.TokenType,
		Expiry:       newToken.Expiry,
		Refreshed:    refreshed,
	}, nil
}

// refreshSaveTimeout bounds the claimant's save of the provider's
// response.
const refreshSaveTimeout = 5 * time.Second

// refreshLease is when a refresh claim lapses if its claimant never ends
// it, for example because it crashed. It covers the provider call that
// RefreshOAuth2Token bounds with connectTimeout and the save that
// refreshSaveTimeout bounds, with a margin for the round trips around
// them, so a claim does not lapse before its result lands.
const refreshLease = connectTimeout + refreshSaveTimeout + 5*time.Second

// refreshPollInterval is how often a refresher that lost the claim
// re-reads the token while it waits for the claimant.
const refreshPollInterval = 250 * time.Millisecond

// RefreshUserToken refreshes tok when it expires within 10 seconds and
// returns the row the caller should use. Authorization servers rotate
// refresh tokens and may revoke the whole grant when a spent one comes
// back, so concurrent callers must spend each refresh token once. A
// caller first claims the row (ClaimMCPServerUserTokenRefresh), calls the
// provider with no transaction open, and persists against its claim.
// A caller that loses the claim re-reads the row until the claim ends and
// then uses the row as it is, so it makes or waits for at most one
// provider call.
//
// ctx must allow reading the token; writes run as the token owner. A
// transient provider failure is logged and returns the current row with
// a nil error, so a returned error is a database error or ctx's. A
// deleted row comes back as tok without credentials.
func RefreshUserToken(
	ctx context.Context,
	logger slog.Logger,
	clock quartz.Clock,
	store database.Store,
	httpClient *http.Client,
	cfg database.MCPServerConfig,
	tok database.MCPServerUserToken,
) (database.MCPServerUserToken, error) {
	if cfg.AuthType != "oauth2" {
		return tok, nil
	}
	logger = logger.With(slog.F("server_slug", cfg.Slug), slog.F("user_id", tok.UserID))
	ownerCtx := dbauthz.AsChatdTokenOwner(ctx, tok.UserID)
	waited := false
	for {
		if tok.RefreshToken == "" || tok.OauthRefreshFailureReason != "" || oauth2Token(tok).Valid() {
			return tok, nil
		}
		claimedAt, err := store.ClaimMCPServerUserTokenRefresh(ownerCtx, database.ClaimMCPServerUserTokenRefreshParams{
			ID:           tok.ID,
			UpdatedAt:    tok.UpdatedAt,
			LeaseSeconds: refreshLease.Seconds(),
		})
		if err == nil {
			tok.UpdatedAt = claimedAt
			return refreshClaimedUserToken(ctx, ownerCtx, logger, store, httpClient, cfg, tok)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return tok, xerrors.Errorf("claim MCP oauth2 token refresh: %w", err)
		}
		cur, err := currentUserToken(ctx, store, tok)
		if err != nil {
			return cur, err
		}
		sameVersion := cur.UpdatedAt.Equal(tok.UpdatedAt)
		if waited && !sameVersion {
			// The claim this caller waited on ended. A claimant that got no
			// token leaves the stored one, which this call uses rather than
			// claiming again.
			return cur, nil
		}
		// A deleted row also comes back with tok's version, but without
		// credentials.
		if sameVersion && cur.RefreshToken != "" {
			// Another refresher holds a live claim on this version.
			waited = true
			timer := clock.NewTimer(refreshPollInterval, "RefreshUserToken", "poll")
			select {
			case <-ctx.Done():
				timer.Stop()
				return cur, ctx.Err()
			case <-timer.C:
			}
		}
		tok = cur
	}
}

func refreshClaimedUserToken(
	ctx, ownerCtx context.Context,
	logger slog.Logger,
	store database.Store,
	httpClient *http.Client,
	cfg database.MCPServerConfig,
	tok database.MCPServerUserToken,
) (database.MCPServerUserToken, error) {
	// The provider call and the save outlive a canceled caller: the
	// provider may have spent the refresh token, and only the saved
	// response keeps the grant. RefreshOAuth2Token bounds the call.
	result, err := RefreshOAuth2Token(context.WithoutCancel(ctx), httpClient, cfg, tok)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ownerCtx), refreshSaveTimeout)
	defer cancel()
	var out database.MCPServerUserToken
	switch {
	case err != nil && !IsPermanentRefreshError(err):
		logger.Warn(ctx, "failed to refresh MCP oauth2 token", slog.Error(err))
		// End the claim now: the next call may retry at once, and callers
		// waiting on it go on with the stored token.
		err = store.ReleaseMCPServerUserTokenRefresh(saveCtx, database.ReleaseMCPServerUserTokenRefreshParams{
			ID:        tok.ID,
			UpdatedAt: tok.UpdatedAt,
		})
		if err != nil {
			logger.Warn(ctx, "failed to release MCP oauth2 token refresh claim", slog.Error(err))
		}
		return tok, nil
	case err != nil:
		logger.Warn(ctx, "mcp oauth2 grant permanently unusable, marking token for reconnect", slog.Error(err))
		out, err = store.MarkMCPServerUserTokenRefreshFailure(saveCtx, database.MarkMCPServerUserTokenRefreshFailureParams{
			ID:                        tok.ID,
			UpdatedAt:                 tok.UpdatedAt,
			OauthRefreshFailureReason: RefreshFailureReason(err),
		})
	default:
		// Persist every successful response, even one that repeats the
		// access token: the refresh token or expiry may have changed, and
		// the write ends the claim.
		logger.Info(ctx, "refreshed MCP oauth2 token")
		var expiry sql.NullTime
		if !result.Expiry.IsZero() {
			expiry = sql.NullTime{Time: result.Expiry, Valid: true}
		}
		out, err = store.UpdateMCPServerUserTokenFromRefresh(saveCtx, database.UpdateMCPServerUserTokenFromRefreshParams{
			ID:                tok.ID,
			UpdatedAt:         tok.UpdatedAt,
			AccessToken:       result.AccessToken,
			AccessTokenKeyID:  sql.NullString{},
			RefreshToken:      result.RefreshToken,
			RefreshTokenKeyID: sql.NullString{},
			TokenType:         result.TokenType,
			Expiry:            expiry,
		})
	}
	if errors.Is(err, sql.ErrNoRows) {
		// A re-authentication or disconnect, which does not claim the row,
		// replaced it during the provider call and wins.
		return currentUserToken(ctx, store, tok)
	}
	if err != nil {
		return tok, xerrors.Errorf("persist MCP oauth2 token refresh: %w", err)
	}
	return out, nil
}

// currentUserToken re-reads the owner's token for tok's server, which a
// reconnect may have replaced with a new row, and returns tok without
// credentials when there is none.
func currentUserToken(ctx context.Context, store database.Store, tok database.MCPServerUserToken) (database.MCPServerUserToken, error) {
	row, err := store.GetMCPServerUserToken(ctx, database.GetMCPServerUserTokenParams{
		MCPServerConfigID: tok.MCPServerConfigID,
		UserID:            tok.UserID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		tok.AccessToken, tok.RefreshToken, tok.Expiry = "", "", sql.NullTime{}
		return tok, nil
	}
	if err != nil {
		return tok, xerrors.Errorf("get MCP oauth2 token: %w", err)
	}
	return row, nil
}

// RevokeOAuth2Token revokes the user's token at the provider's RFC 7009
// endpoint. It prefers the refresh token, retrying with the access token
// only on unsupported_token_type; other failures do not fall back, since
// an access-token success would hide a possibly live refresh token.
// Returns false without error when there is no revocation endpoint or no
// stored token. Errors carry only the HTTP status because provider
// bodies may echo secrets.
func RevokeOAuth2Token(
	ctx context.Context,
	httpClient *http.Client,
	cfg database.MCPServerConfig,
	tok database.MCPServerUserToken,
) (bool, error) {
	if cfg.OAuth2RevocationURL == "" {
		return false, nil
	}
	if tok.RefreshToken == "" && tok.AccessToken == "" {
		return false, nil
	}
	if err := ValidateRevocationEndpoint(cfg.OAuth2RevocationURL); err != nil {
		return false, err
	}

	if httpClient == nil {
		httpClient = NewHTTPClient(nil)
	}
	// Copy so CheckRedirect does not leak into the shared client.
	redirectSafe := *httpClient
	redirectSafe.CheckRedirect = safedial.CheckSameOriginRedirect
	httpClient = &redirectSafe

	token, hint := tok.AccessToken, "access_token"
	if tok.RefreshToken != "" {
		token, hint = tok.RefreshToken, "refresh_token"
	}
	status, errorCode, err := postTokenRevocation(ctx, httpClient, cfg, token, hint)
	if err != nil {
		return false, err
	}
	if isRevocationSuccessStatus(status) {
		return true, nil
	}

	if hint == "refresh_token" && tok.AccessToken != "" && errorCode == "unsupported_token_type" {
		fbStatus, _, fbErr := postTokenRevocation(ctx, httpClient, cfg, tok.AccessToken, "access_token")
		if fbErr != nil {
			return false, fbErr
		}
		if isRevocationSuccessStatus(fbStatus) {
			return true, nil
		}
		return false, xerrors.Errorf(
			"revocation endpoint returned HTTP %d for the refresh token and HTTP %d for the access token",
			status, fbStatus,
		)
	}
	return false, xerrors.Errorf(
		"revocation endpoint returned HTTP %d", status,
	)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidateRevocationEndpoint enforces the RFC 7009 HTTPS requirement;
// the request carries token material and the client secret. Plain HTTP
// is allowed only for loopback hosts.
func ValidateRevocationEndpoint(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return xerrors.Errorf("parse revocation URL: %w", err)
	}
	// url.Parse accepts hostless forms like "https:/revoke" that can
	// never be POSTed to.
	if parsed.Hostname() == "" {
		return xerrors.Errorf(
			"revocation endpoint %q has no host", parsed.Redacted(),
		)
	}
	if !isAllowedRevocationScheme(parsed) {
		return xerrors.Errorf(
			"revocation endpoint %q must use https", parsed.Redacted(),
		)
	}
	return nil
}

func isAllowedRevocationScheme(u *url.URL) bool {
	if u.Scheme == "https" {
		return true
	}
	return u.Scheme == "http" && isLoopbackHost(u.Hostname())
}

func isRevocationSuccessStatus(status int) bool {
	return status == http.StatusOK || status == http.StatusNoContent
}

// postTokenRevocation returns the HTTP status and the RFC 6749 error
// code from the body; the raw body never propagates.
func postTokenRevocation(
	ctx context.Context,
	httpClient *http.Client,
	cfg database.MCPServerConfig,
	token, tokenTypeHint string,
) (int, string, error) {
	form := url.Values{}
	form.Set("token", token)
	form.Set("token_type_hint", tokenTypeHint)
	// Only public clients send client_id in the body; mixing it with
	// Basic auth is malformed per RFC 6749 section 2.3.1.
	if cfg.OAuth2ClientSecret == "" {
		form.Set("client_id", cfg.OAuth2ClientID)
	}

	revokeCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(
		revokeCtx, http.MethodPost,
		cfg.OAuth2RevocationURL, strings.NewReader(form.Encode()),
	)
	if err != nil {
		return 0, "", xerrors.Errorf("create revocation request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Credentials are form-encoded per RFC 6749 section 2.3.1
	// (mirrors x/oauth2).
	if cfg.OAuth2ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(cfg.OAuth2ClientID), url.QueryEscape(cfg.OAuth2ClientSecret))
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return 0, "", xerrors.Errorf("revoke oauth2 token: %w", err)
	}
	defer resp.Body.Close()

	if isRevocationSuccessStatus(resp.StatusCode) {
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, "", nil
	}
	var errBody struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&errBody)
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, errBody.Error, nil
}
