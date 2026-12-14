package aibridged

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/x/proxy"
	agplaibridge "github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/retry"
)

const (
	// mcpConfigTimeout bounds the startup MCP discovery call. The connect loop
	// retries on failure, so exceeding it only delays mode selection.
	mcpConfigTimeout = 10 * time.Second
	// retiredBridgeRetries bounds how many replacements a request tries when
	// the bridge it acquired is retired before admitting it. Each retry needs
	// another retirement in between, such as back-to-back provider reloads.
	retiredBridgeRetries = 3
)

var (
	_ io.Closer = &Server{}

	ErrShutdown = xerrors.New("aibridged server shutdown")
)

// Server manages the AI Gateway's connection to coderd and request handlers
// for embedded and standalone deployments. It selects interception or proxy
// mode at startup, applies provider snapshots, and coordinates shutdown.
type Server struct {
	clientDialer Dialer
	clientCh     chan DRPCClient

	// backend holds the current request handler. Mode is fixed at startup.
	// Provider reloads update the pool in interception mode or atomically replace
	// the handler in proxy mode. In-flight requests retain their original router.
	backend   atomic.Pointer[backend]
	backendMu sync.Mutex

	// inflight tracks proxy requests across router snapshots. Shutdown waits
	// for completion or cancels their contexts when its deadline expires.
	inflight *aibridge.InflightGate

	// recorder is initialized once when proxy mode is selected and shared by
	// all router snapshots. It remains nil in interception mode.
	recorder recorder.Recorder

	// reverseProxyExp is the experiment flag. Proxy mode also requires no MCP configs.
	reverseProxyExp bool
	metrics         *aibridge.Metrics

	logger slog.Logger
	tracer trace.Tracer
	wg     sync.WaitGroup

	// connected tracks whether the DRPC connection to coderd is currently active.
	connected atomic.Bool
	// shuttingDown refuses new requests, initialization, and provider publication
	// while admitted proxy requests drain with DRPC still available.
	shuttingDown atomic.Bool

	// lifecycleCtx cancellation stops DRPC and cancels proxy requests. It occurs
	// after drainage, on parent cancellation, or when the connect loop exits.
	lifecycleCtx context.Context
	// cancelFn closes the lifecycleCtx with the reason it closed.
	cancelFn context.CancelCauseFunc

	// poolOptions configures the interception pool and recording in both
	// interception (old) and proxy (new) modes.
	poolOptions PoolOptions

	shutdownOnce sync.Once
}

// ServerOption configures a [Server] at construction.
type ServerOption func(*Server)

// WithPoolOptions overrides [DefaultPoolOptions] for the interception pool
// and recording policy in both gateway modes. [PoolOptionsFromConfig]
// derives these options from the deployment configuration.
func WithPoolOptions(options PoolOptions) ServerOption {
	return func(s *Server) { s.poolOptions = options }
}

// backend holds either an interception pool or a proxy router.
// Its fields are fixed after publication. Both are nil when proxy mode is
// selected but providers are not yet loaded.
type backend struct {
	pool        Pooler
	proxyRouter *proxy.Router
}

// New starts a gateway server. Creates a request pool only when interception
// mode is selected. Mode is fixed at startup and requires a restart to change.
func New(ctx context.Context, rpcDialer Dialer, logger slog.Logger, tracer trace.Tracer, experiments codersdk.Experiments, metrics *aibridge.Metrics, opts ...ServerOption) (*Server, error) {
	if rpcDialer == nil {
		return nil, xerrors.Errorf("nil rpcDialer given")
	}

	ctx, cancel := context.WithCancelCause(ctx)
	daemon := &Server{
		logger:       logger,
		tracer:       tracer,
		clientDialer: rpcDialer,
		clientCh:     make(chan DRPCClient),
		lifecycleCtx: ctx,
		cancelFn:     cancel,

		reverseProxyExp: experiments.Enabled(codersdk.ExperimentAIGatewayReverseProxy),
		metrics:         metrics,
		inflight:        aibridge.NewInflightGate(logger),
		poolOptions:     DefaultPoolOptions,
	}
	for _, opt := range opts {
		opt(daemon)
	}

	if !daemon.reverseProxyExp {
		if err := daemon.initializeInterception(); err != nil {
			cancel(err)
			return nil, err
		}
	}

	context.AfterFunc(ctx, daemon.inflight.Close)
	daemon.wg.Add(1)
	go daemon.connect()

	return daemon, nil
}

// Connect establishes a connection to coderd.
func (s *Server) connect() {
	// Log before Done so nothing is logged after Shutdown observes loop exit.
	defer s.wg.Done()
	defer s.logger.Debug(s.lifecycleCtx, "connect loop exited")
	defer func() {
		if s.lifecycleCtx.Err() == nil {
			s.cancelFn(xerrors.New("connect loop exited"))
		}
	}()

	logConnect := s.logger.With(slog.F("context", "aibridged.server")).Debug
	// An exponential back-off occurs when the connection is failing to dial.
	// This is to prevent server spam in case of a coderd outage.
connectLoop:
	for retrier := retry.New(50*time.Millisecond, 10*time.Second); retrier.Wait(s.lifecycleCtx); {
		// It's possible for the aibridge daemon to be shut down
		// before the wait is complete!
		if s.lifecycleCtx.Err() != nil {
			return
		}
		s.logger.Debug(s.lifecycleCtx, "dialing coderd")
		client, err := s.clientDialer(s.lifecycleCtx)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				if s.lifecycleCtx.Err() == nil {
					s.cancelFn(err)
				}
				return
			}
			var sdkErr *codersdk.Error
			// If something is wrong with configuration, stop trying to connect.
			if errors.As(err, &sdkErr) {
				switch sdkErr.StatusCode() {
				// These statuses are terminal failures from the /api/v2/ai-gateway/serve
				// handshake: wrong gateway key, incompatible API version, or entitlement failure.
				//
				// 404 means this coderd does not expose the AI Gateway serve
				// endpoint (older version); retrying cannot succeed. The URL is
				// expected to point directly at coderd, so a 404 from an
				// intermediary is not distinguished.
				case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
					err = xerrors.Errorf("dial coderd: %w", err)
					s.logger.Error(s.lifecycleCtx, "fatal error dialing coderd",
						slog.Error(err),
						slog.F("status_code", sdkErr.StatusCode()),
						slog.F("url", sdkErr.URL()),
					)
					s.cancelFn(err)
					return
				default:
					err = xerrors.Errorf("unexpected HTTP response dialing coderd: %w", err)
				}
			}
			if s.lifecycleCtx.Err() != nil {
				return
			}
			s.logger.Warn(s.lifecycleCtx, "coderd client failed to dial", slog.Error(err))
			continue
		}

		if err := s.initializeBackend(s.lifecycleCtx, client); err != nil {
			_ = client.DRPCConn().Close()
			s.logger.Warn(s.lifecycleCtx, "failed to initialize gateway request handler", slog.Error(err))
			continue
		}

		// Logged at info so operators of standalone (external) gateways
		// can see initial connection and reconnection after a dial
		// failure (paired with the warning logged above).
		s.logger.Info(s.lifecycleCtx, "successfully connected to coderd")
		retrier.Reset()
		s.connected.Store(true)

		// Serve the client until we are closed or it disconnects.
		for {
			select {
			case <-s.lifecycleCtx.Done():
				s.connected.Store(false)
				client.DRPCConn().Close()
				return
			case <-client.DRPCConn().Closed():
				s.connected.Store(false)
				logConnect(s.lifecycleCtx, "connection to coderd closed")
				continue connectLoop
			case s.clientCh <- client:
				continue
			}
		}
	}
}

// initializeBackend selects the backend on the server's first connection to coderd.
// A failed or malformed MCP discovery is retried on the next connection, never read as an
// empty configuration.
func (s *Server) initializeBackend(ctx context.Context, client DRPCClient) error {
	// Reconnects don't need to reinitialize backend
	// also should not wait for an in-progress provider reload.
	if s.backend.Load() != nil {
		return nil
	}
	s.backendMu.Lock()
	defer s.backendMu.Unlock()
	if s.backend.Load() != nil {
		return nil
	}
	if s.shuttingDown.Load() {
		return ErrShutdown
	}
	if err := s.lifecycleCtx.Err(); err != nil {
		return s.Err()
	}

	configCtx, cancel := context.WithTimeout(ctx, mcpConfigTimeout)
	defer cancel()
	configs, err := client.GetMCPServerConfigs(configCtx, &proto.GetMCPServerConfigsRequest{})
	if err != nil {
		return xerrors.Errorf("get MCP server configs: %w", err)
	}
	if configs == nil {
		return xerrors.New("nil MCP server configs response")
	}

	// MCP configuration requires interception mode.
	if len(configs.GetExternalAuthMcpConfigs()) != 0 || configs.GetCoderMcpConfig() != nil {
		s.logger.Info(ctx, "mcp configuration requires interception; restart to change gateway mode")
		return s.initializeInterception()
	}

	// Otherwise, use proxy mode.
	s.recorder = newRecorder(s.logger, s.tracer, s.poolOptions.StructuredLogging, s.poolOptions.DisableContentRecording, s.Client)
	s.backend.Store(&backend{})
	s.logger.Warn(ctx, "experimental proxy mode records request lifecycle only; model and token accounting are not yet supported")
	return nil
}

// initializeInterception creates and publishes the server-owned request pool.
func (s *Server) initializeInterception() error {
	pool, err := NewCachedBridgePool(s.poolOptions, nil, s.logger.Named("pool"), s.metrics, s.tracer)
	if err != nil {
		return xerrors.Errorf("create request pool: %w", err)
	}
	if s.shuttingDown.Load() {
		_ = pool.Shutdown(context.Background())
		return ErrShutdown
	}
	if err := s.lifecycleCtx.Err(); err != nil {
		_ = pool.Shutdown(context.Background())
		return s.Err()
	}
	s.backend.Store(&backend{pool: pool})
	return nil
}

// Done returns a channel that is closed when the server lifecycle ends.
// It closes on explicit shutdown and on fatal connection-loop exit.
func (s *Server) Done() <-chan struct{} {
	return s.lifecycleCtx.Done()
}

// Err returns the reason the server lifecycle ended.
func (s *Server) Err() error {
	if cause := context.Cause(s.lifecycleCtx); cause != nil {
		return cause
	}
	return s.lifecycleCtx.Err()
}

// Client acquires a [DRPCClient], blocking until the daemon is connected to
// coderd, the server lifecycle ends, or ctx is canceled.
func (s *Server) Client(ctx context.Context) (DRPCClient, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.Done():
		if err := s.Err(); err != nil {
			return nil, err
		}
		return nil, xerrors.New("context closed")
	case client := <-s.clientCh:
		return client, nil
	}
}

// GetRequestHandler retrieves the selected gateway handler for the request.
func (s *Server) GetRequestHandler(ctx context.Context, req Request) (http.Handler, error) {
	if s.isShutdown() {
		return http.HandlerFunc(shuttingDownHandler), nil
	}
	current := s.backend.Load()
	if current == nil {
		return http.HandlerFunc(notReadyHandler), nil
	}
	if current.pool != nil {
		mcpProxyFactory := NewMCPProxyFactory(s.logger, s.tracer, s.Client)
		reqBridge, err := current.pool.Acquire(ctx, req, s.Client, mcpProxyFactory)
		if err != nil {
			return nil, xerrors.Errorf("acquire request bridge: %w", err)
		}
		return &pooledHandler{
			pool:            current.pool,
			handler:         reqBridge,
			req:             req,
			clientFn:        s.Client,
			mcpProxyFactory: mcpProxyFactory,
			logger:          s.logger,
		}, nil
	}
	// Proxy mode serves every request from one handler, which does not exist
	// until the first provider snapshot arrives.
	if current.proxyRouter == nil {
		return http.HandlerFunc(notReadyHandler), nil
	}
	return current.proxyRouter, nil
}

// tryServer is implemented by handlers that can refuse a request without
// writing a response, such as a retired [*aibridge.RequestBridge].
type tryServer interface {
	TryServeHTTP(rw http.ResponseWriter, r *http.Request) bool
}

// pooledHandler serves a request on a handler acquired from a [Pooler]. The
// pool may retire that handler between Acquire and ServeHTTP, for example on
// a provider reload, so a refused request is served on its replacement.
type pooledHandler struct {
	pool            Pooler
	handler         http.Handler
	req             Request
	clientFn        ClientFunc
	mcpProxyFactory MCPProxyBuilder
	logger          slog.Logger
}

func (h *pooledHandler) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	handler := h.handler
	for range retiredBridgeRetries {
		ts, ok := handler.(tryServer)
		if !ok {
			break
		}
		if ts.TryServeHTTP(rw, r) {
			return
		}
		next, err := h.pool.Acquire(r.Context(), h.req, h.clientFn, h.mcpProxyFactory)
		if err != nil {
			h.logger.Warn(r.Context(), "failed to replace retired request bridge", slog.Error(err))
			break
		}
		handler = next
	}
	// A retired bridge rejects the request itself.
	handler.ServeHTTP(rw, r)
}

// Ready reports whether the server currently has an active DRPC connection to coderd.
func (s *Server) Ready() bool {
	return s.connected.Load()
}

// ReplaceProviders publishes a provider snapshot to the selected backend.
// Proxy requests retain their router across reloads, and a failed construction
// keeps the previous router serving. Returns an error if mode selection has
// not completed.
//
// A replaced router is not drained: in-flight requests hold it by reference
// and finish on the snapshot they started with. Shutdown drains them through
// the server's inflight gate, whichever snapshot they run on.
func (s *Server) ReplaceProviders(ctx context.Context, providers []aibridge.Provider) error {
	s.backendMu.Lock()
	defer s.backendMu.Unlock()
	if s.shuttingDown.Load() {
		return ErrShutdown
	}
	if err := s.lifecycleCtx.Err(); err != nil {
		return s.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	current := s.backend.Load()
	if current == nil {
		return xerrors.New("gateway mode not selected")
	}
	if current.pool != nil {
		current.pool.ReplaceProviders(providers)
		return nil
	}
	router, err := proxy.NewRouter(ctx, providers, s.logger, s.metrics, s.tracer, s.inflight, s.recorder)
	if err != nil {
		return xerrors.Errorf("create proxy router: %w", err)
	}
	s.backend.Store(&backend{proxyRouter: router})
	return nil
}

// newRecorder builds a reusable recorder that reads identity from each call's
// actor context and acquires the DRPC client with that call's context.
//
// revive:disable-next-line:flag-parameter // Constructor configuration flags.
func newRecorder(logger slog.Logger, tracer trace.Tracer, structuredLogging bool, disableContentRecording bool, clientFn ClientFunc) recorder.Recorder {
	middleware := []recorder.Middleware{recorder.WithoutRecordsWhen(agplaibridge.IsUnmeteredRequest)}
	if disableContentRecording {
		middleware = append(middleware, recorder.WithoutRecords(recorder.DisabledRecords{
			PromptUsage:  true,
			ToolUsage:    true,
			ModelThought: true,
		}))
	}
	return aibridge.NewRecorder(
		logger.Named("recorder"), tracer, structuredLogging,
		recorder.NewDRPCRecorder(func(ctx context.Context) (proto.DRPCRecorderClient, error) {
			return clientFn(ctx)
		}),
		middleware...,
	)
}

// PoolOptions reports the options the published interception pool was built
// with, so a caller can assert that its configuration reached the pool serving
// requests. It reports the zero value in proxy mode, which has no pool.
func (s *Server) PoolOptions() PoolOptions {
	current := s.backend.Load()
	if current == nil {
		return PoolOptions{}
	}
	pool, ok := current.pool.(*CachedBridgePool)
	if !ok {
		return PoolOptions{}
	}
	return pool.Options()
}

// KeyPoolStateCollector reports key states from the current provider snapshot.
func (s *Server) KeyPoolStateCollector() prometheus.Collector {
	return keypool.NewStateCollector(s.keyPools)
}

func (s *Server) keyPools() []*keypool.Pool {
	current := s.backend.Load()
	if current == nil {
		return nil
	}
	if current.pool != nil {
		return current.pool.KeyPools()
	}
	if current.proxyRouter != nil {
		return current.proxyRouter.KeyPools()
	}
	return nil
}

// isShutdown reports whether shutdown has begun or the connection lifecycle ended.
func (s *Server) isShutdown() bool {
	return s.shuttingDown.Load() || s.lifecycleCtx.Err() != nil
}

// Shutdown refuses new work and drains proxy requests while DRPC remains live.
// If ctx expires, proxy requests are canceled without waiting for their handlers
// or the connect loop to finish. Interception cleanup is delegated to the pool.
func (s *Server) Shutdown(ctx context.Context) error {
	var err error
	s.shutdownOnce.Do(func() {
		s.shuttingDown.Store(true)

		// Safe to call in both modes. The inflight gate is idle in
		// interception mode.
		err = s.inflight.Shutdown(ctx)
		s.inflight.Close()
		s.cancelFn(ErrShutdown)
		if err != nil {
			s.logger.Warn(ctx, "graceful shutdown failed", slog.Error(err))
			return
		}

		// Wait for connections to terminate, bounded by the shutdown deadline.
		connectionDone := make(chan struct{})
		go func() {
			s.wg.Wait()
			close(connectionDone)
		}()
		select {
		case <-connectionDone:
		case <-ctx.Done():
		}
		if err = ctx.Err(); err != nil {
			s.logger.Warn(ctx, "graceful shutdown failed", slog.Error(err))
			return
		}

		// Read after the connect loop exits so initialization cannot publish later.
		var pool Pooler
		if current := s.backend.Load(); current != nil {
			pool = current.pool
		}
		if pool != nil {
			s.logger.Info(ctx, "shutting down request pool")
			if err = pool.Shutdown(ctx); err != nil {
				s.logger.Error(ctx, "request pool shutdown failed with error", slog.Error(err))
				return
			}
		}

		s.logger.Info(ctx, "gracefully shutdown")
	})
	return err
}

// Close shuts down the server with a timeout of 5s.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()
	return s.Shutdown(ctx)
}

func notReadyHandler(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "AI Gateway is starting up, retry shortly", http.StatusServiceUnavailable)
}

func shuttingDownHandler(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "AI Gateway is shutting down", http.StatusServiceUnavailable)
}
