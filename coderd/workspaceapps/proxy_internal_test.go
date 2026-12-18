package workspaceapps

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogjson"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
)

// Test_originLocalURL checks that originLocalURL produces a redirect target that
// stays on the current origin.
func Test_originLocalURL(t *testing.T) {
	t.Parallel()

	t.Run("RejectsOffOrigin", func(t *testing.T) {
		t.Parallel()

		// Each path models an already-percent-decoded r.URL.Path that tries to
		// smuggle a separate host into the redirect.
		cases := []struct {
			name string
			path string
		}{
			{name: "DoubleSlash", path: "//evil.com/phish"},
			{name: "TripleSlash", path: "///evil.com/phish"},
			{name: "SlashBackslash", path: "/\\evil.com/phish"},
			{name: "SlashBackslashSlash", path: "/\\/evil.com/phish"},
			{name: "DoubleBackslash", path: "\\\\evil.com/phish"},
			{name: "SlashTab", path: "/\t/evil.com/phish"},
			{name: "SlashTabBackslash", path: "/\t\\evil.com/phish"},
			{name: "SlashNewline", path: "/\n/evil.com/phish"},
			{name: "SlashCarriageReturn", path: "/\r/evil.com/phish"},
			{name: "SlashTabDoubleSlash", path: "/\t//evil.com/phish"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				loc := originLocalURL(tc.path).String()

				// The Location must parse as a relative, same-origin reference.
				require.Falsef(t, strings.HasPrefix(loc, "//"),
					"path %q produced scheme-relative Location %q", tc.path, loc)
				parsed, err := url.Parse(loc)
				require.NoErrorf(t, err, "path %q produced unparseable Location %q", tc.path, loc)
				require.Emptyf(t, parsed.Scheme, "path %q produced Location %q with a scheme", tc.path, loc)
				require.Emptyf(t, parsed.Host, "path %q produced Location %q with a host", tc.path, loc)

				// It must also be free of raw bytes a browser would normalize back
				// into an authority before resolving (a backslash becomes "/", and
				// tab/newline/CR are stripped, either of which could re-form
				// "//host"). url.URL.String() guarantees this by percent-encoding
				// them; we assert it here rather than reproducing browser
				// normalization in the code.
				for _, raw := range []string{`\`, "\t", "\n", "\r"} {
					require.NotContainsf(t, loc, raw,
						"path %q produced Location %q containing a raw %q", tc.path, loc, raw)
				}
			})
		}
	})

	t.Run("EscapesControlCharacters", func(t *testing.T) {
		t.Parallel()

		// A redirect built from a path containing a raw control character is an
		// open redirect: http.Redirect emits it verbatim (url.Parse rejects the
		// control byte and skips cleaning) and browsers strip tab/newline/CR
		// before resolving, re-forming "//evil.com". originLocalURL percent-encodes
		// each one. Assert every class is escaped so a future change that breaks
		// encoding for only one class is caught.
		cases := []struct {
			name string
			in   string
			want string
		}{
			{name: "Tab", in: "/\t/evil.com", want: "/%09/evil.com"},
			{name: "Newline", in: "/\n/evil.com", want: "/%0A/evil.com"},
			{name: "CarriageReturn", in: "/\r/evil.com", want: "/%0D/evil.com"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				require.Equalf(t, tc.want, originLocalURL(tc.in).String(),
					"originLocalURL(%q) must percent-encode the control character", tc.in)
			})
		}
	})

	t.Run("PreservesLegitPaths", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			in   string
			want string
		}{
			{name: "Empty", in: "", want: "/"},
			{name: "Root", in: "/", want: "/"},
			{name: "Simple", in: "/test", want: "/test"},
			{name: "Nested", in: "/app/sub/page", want: "/app/sub/page"},
			{name: "PathApp", in: "/@user/ws/apps/app", want: "/@user/ws/apps/app"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				require.Equalf(t, tc.want, originLocalURL(tc.in).String(), "originLocalURL(%q)", tc.in)
			})
		}
	})
}

// fakeTokenProvider returns the same token for every request.
type fakeTokenProvider struct {
	token *SignedToken
}

func (p fakeTokenProvider) FromRequest(*http.Request) (*SignedToken, bool) {
	return p.token, true
}

func (fakeTokenProvider) Issue(context.Context, http.ResponseWriter, *http.Request, IssueTokenRequest) (*SignedToken, string, bool) {
	panic("unexpected Issue call")
}

// unreachableAgentProvider fails every AgentConn with AgentUnreachableError.
type unreachableAgentProvider struct {
	fields []slog.Field
}

func (unreachableAgentProvider) ReverseProxy(*url.URL, *url.URL, uuid.UUID, appurl.ApplicationURL, string) *httputil.ReverseProxy {
	panic("unexpected ReverseProxy call")
}

func (p unreachableAgentProvider) AgentConn(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
	return nil, nil, &AgentUnreachableError{Fields: p.fields}
}

func (unreachableAgentProvider) ServeHTTPDebug(http.ResponseWriter, *http.Request) {}

func (unreachableAgentProvider) Close() error { return nil }

// pipeListener accepts in-memory connections, so the server can run inside a
// synctest bubble, where goroutines blocked on sockets are never durably
// blocked.
type pipeListener struct {
	conns     chan net.Conn
	done      chan struct{}
	closeOnce sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.closeOnce.Do(func() { close(l.done) })
	return nil
}

func (*pipeListener) Addr() net.Addr { return pipeAddr{} }

func (l *pipeListener) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	serverConn, clientConn := net.Pipe()
	select {
	case l.conns <- serverConn:
		return clientConn, nil
	case <-l.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// servePTY serves workspaceAgentPTY for agentID over in-memory connections.
// It returns the websocket URL of a new terminal session and the options to
// dial it with.
func servePTY(t *testing.T, logger slog.Logger, agentID uuid.UUID, provider AgentProvider, watcher *httpapi.WSWatcher) (string, *websocket.DialOptions) {
	t.Helper()

	basePath := fmt.Sprintf("/api/v2/workspaceagents/%s/pty", agentID)
	accessURL, err := url.Parse("http://coder.test")
	require.NoError(t, err)

	s := NewServer(ServerOptions{
		Logger:       logger,
		DashboardURL: accessURL,
		AccessURL:    accessURL,
		SignedTokenProvider: fakeTokenProvider{token: &SignedToken{
			Request: Request{
				AccessMethod:  AccessMethodTerminal,
				BasePath:      basePath,
				AgentNameOrID: agentID.String(),
			},
			AgentID: agentID,
		}},
		AgentProvider: provider,
		WSWatcher:     watcher,
	})
	r := chi.NewRouter()
	r.Use(tracing.StatusWriterMiddleware, tracing.Middleware(nil, tracing.DefaultRoutePatterns, "coderd"))
	r.Get("/api/v2/workspaceagents/{workspaceagent}/pty", s.workspaceAgentPTY)

	ln := newPipeListener()
	srv := &http.Server{
		Handler:           r,
		ReadHeaderTimeout: testutil.WaitShort,
		// Hijacked connections outlive srv.Close, so end their requests with
		// the test to stop handlers that are still waiting.
		BaseContext: func(net.Listener) context.Context { return t.Context() },
	}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(ln)
	}()
	transport := &http.Transport{DialContext: ln.DialContext}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		_ = srv.Close()
		<-serveDone
	})

	return accessURL.String() + basePath + "?reconnect=" + uuid.NewString(),
		&websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}}
}

func TestWorkspaceAgentPTY_AgentUnreachable(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	logs := testutil.NewWaitBuffer()
	logger := slog.Make(slogjson.Sink(logs)).Leveled(slog.LevelDebug)

	agentID := uuid.New()
	wsURL, dialOpts := servePTY(t, logger, agentID, unreachableAgentProvider{fields: []slog.Field{
		slog.F("agent_id", agentID),
		slog.F("reason", "no_node"),
	}}, httpapi.NewWSWatcher(quartz.NewReal(), nil))

	conn, _, err := websocket.Dial(ctx, wsURL, dialOpts) //nolint:bodyclose // The response body is nil after a successful upgrade.
	require.NoError(t, err)
	defer conn.Close(websocket.StatusNormalClosure, "")

	// The handler closes the socket once the dial fails.
	_, _, err = conn.Read(ctx)
	var closeErr websocket.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, websocket.StatusInternalError, closeErr.Code)
	require.Contains(t, closeErr.Reason, "agent is unreachable")

	var found bool
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry struct {
			Level  string         `json:"level"`
			Msg    string         `json:"msg"`
			Fields map[string]any `json:"fields"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &entry), line)
		if entry.Msg != "agent is unreachable" {
			continue
		}
		found = true
		require.Equal(t, "WARN", entry.Level)
		require.Equal(t, agentID.String(), entry.Fields["agent_id"])
		require.Equal(t, "no_node", entry.Fields["reason"])
	}
	require.True(t, found, "no agent is unreachable log line")
}

// pendingAgentProvider passes each AgentConn context to the test and waits
// for the test to supply the connection or for the context to end.
type pendingAgentProvider struct {
	dials chan context.Context
	conns chan workspacesdk.AgentConn
}

func (pendingAgentProvider) ReverseProxy(*url.URL, *url.URL, uuid.UUID, appurl.ApplicationURL, string) *httputil.ReverseProxy {
	panic("unexpected ReverseProxy call")
}

func (p pendingAgentProvider) AgentConn(ctx context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
	select {
	case p.dials <- ctx:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	select {
	case conn := <-p.conns:
		return conn, func() {}, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func (pendingAgentProvider) ServeHTTPDebug(http.ResponseWriter, *http.Request) {}

func (pendingAgentProvider) Close() error { return nil }

// TestWorkspaceAgentPTY_AgentDial checks that the wait for the agent has its
// own deadline and that liveness probing starts only once the agent answers.
// Nothing reads the websocket during the wait, so a probe running then cannot
// see its pong and would end any dial longer than one probe interval plus the
// probe timeout.
func TestWorkspaceAgentPTY_AgentDial(t *testing.T) {
	t.Parallel()
	// The bubble lets synctest.Wait prove that no probe ticker exists while the
	// dial is pending, rather than hoping the watcher goroutine already ran.
	synctest.Test(t, func(t *testing.T) {
		ctx := testutil.Context(t, testutil.WaitShort)

		mClock := quartz.NewMock(t)
		probes := make(chan httpapi.ProbeResult, 1)
		watcher := httpapi.NewWSWatcher(mClock, func(_ context.Context, r httpapi.ProbeResult) {
			probes <- r
		})
		provider := pendingAgentProvider{
			dials: make(chan context.Context, 1),
			conns: make(chan workspacesdk.AgentConn, 1),
		}
		wsURL, dialOpts := servePTY(t, testutil.Logger(t), uuid.New(), provider, watcher)

		conn, _, err := websocket.Dial(ctx, wsURL, dialOpts) //nolint:bodyclose // The response body is nil after a successful upgrade.
		require.NoError(t, err)
		defer conn.Close(websocket.StatusNormalClosure, "")
		// Read so the client answers pings.
		clientData := make(chan []byte, 1)
		go func() {
			for {
				_, b, err := conn.Read(ctx)
				if err != nil {
					return
				}
				clientData <- b
			}
		}()

		dialCtx := testutil.RequireReceive(ctx, t, provider.dials)
		deadline, ok := dialCtx.Deadline()
		require.True(t, ok, "the agent dial has no deadline")
		require.LessOrEqual(t, time.Until(deadline), ptyAgentDialTimeout)

		// The watcher is the only user of mClock, so any timer means probing
		// started while the agent dial is still pending.
		synctest.Wait()
		_, probing := mClock.Peek()
		require.False(t, probing, "liveness probing started before the agent answered")

		ptyServer, ptyAgent := net.Pipe()
		t.Cleanup(func() {
			_ = ptyServer.Close()
			_ = ptyAgent.Close()
		})
		agentConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		agentConn.EXPECT().ReconnectingPTY(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(ptyServer, nil)
		agentConn.EXPECT().ReconnectingPTYStatus(gomock.Any(), gomock.Any()).
			Return(workspacesdk.ReconnectingPTYStatus{}, xerrors.New("unsupported")).AnyTimes()
		testutil.RequireSend(ctx, t, provider.conns, workspacesdk.AgentConn(agentConn))

		// The session copies agent output to the client.
		_, err = ptyAgent.Write([]byte("ready"))
		require.NoError(t, err)
		require.Equal(t, []byte("ready"), testutil.RequireReceive(ctx, t, clientData))

		synctest.Wait()
		_, probing = mClock.Peek()
		require.True(t, probing, "liveness probing did not start after the agent answered")
		mClock.Advance(httpapi.HeartbeatInterval).MustWait(ctx)
		require.Equal(t, httpapi.ProbeOK, testutil.RequireReceive(ctx, t, probes))
	})
}

func Test_stripQueryParam(t *testing.T) {
	t.Parallel()

	const key = "coder_session_token"
	cases := []struct {
		name        string
		rawQuery    string
		want        string
		wantRemoved bool
	}{
		{name: "Empty", rawQuery: "", want: ""},
		{name: "NoMatch", rawQuery: "b=2&a=1&c=%2C", want: "b=2&a=1&c=%2C"},
		{name: "First", rawQuery: "coder_session_token=K&b=2&a=1", want: "b=2&a=1", wantRemoved: true},
		{name: "Middle", rawQuery: "b=2&coder_session_token=K&a=1", want: "b=2&a=1", wantRemoved: true},
		{name: "Last", rawQuery: "b=2&a=1&coder_session_token=K", want: "b=2&a=1", wantRemoved: true},
		{name: "Only", rawQuery: "coder_session_token=K", want: "", wantRemoved: true},
		{name: "Duplicates", rawQuery: "coder_session_token=K1&b=2&coder_session_token=K2&a=1", want: "b=2&a=1", wantRemoved: true},
		{name: "PercentEncodedKey", rawQuery: "a=1&coder%5Fsession%5Ftoken=K", want: "a=1", wantRemoved: true},
		{name: "ValueWithSemicolon", rawQuery: "coder_session_token=K;&view=1", want: "view=1", wantRemoved: true},
		{name: "KeyWithoutEquals", rawQuery: "a=1&coder_session_token&b=2", want: "a=1&b=2", wantRemoved: true},
		{name: "UnparseableFieldsKept", rawQuery: "filter=a;b&coder_session_token=K&bad=%zz&%zz=1", want: "filter=a;b&bad=%zz&%zz=1", wantRemoved: true},
		{name: "EmptyFieldsKept", rawQuery: "a=1&&b=2&coder_session_token=K&", want: "a=1&&b=2&", wantRemoved: true},
		{name: "SimilarKeysKept", rawQuery: "xcoder_session_token=1&coder_session_token_extra=1", want: "xcoder_session_token=1&coder_session_token_extra=1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, removed := stripQueryParam(tc.rawQuery, key)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.wantRemoved, removed)
		})
	}
}
