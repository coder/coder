package mcpclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/safedial"
)

func TestSummaryErrorTruncation(t *testing.T) {
	t.Parallel()

	t.Run("short errors pass through", func(t *testing.T) {
		t.Parallel()
		got := summaryError(connectionKindOrg, secretRedactor{}, xerrors.New("connect refused"))
		require.Equal(t, "connect refused", got)
	})

	t.Run("large remote-controlled errors are bounded", func(t *testing.T) {
		t.Parallel()
		huge := strings.Repeat("x", 1<<20)
		got := summaryError(connectionKindOrg, secretRedactor{}, xerrors.New(huge))
		require.Len(t, got, maxSummaryErrorLen+len("... (truncated)"))
		require.True(t, strings.HasSuffix(got, "... (truncated)"))
		require.True(t, strings.HasPrefix(got, "xxx"))
	})

	t.Run("truncation lands on a rune boundary", func(t *testing.T) {
		t.Parallel()
		// A two-byte rune straddles the cap boundary, so the cut
		// must back up instead of splitting it.
		msg := strings.Repeat("a", maxSummaryErrorLen-1) +
			strings.Repeat("é", 20)
		got := summaryError(connectionKindOrg, secretRedactor{}, xerrors.New(msg))
		require.True(t, utf8.ValidString(got))
		require.True(t, strings.HasSuffix(got, "... (truncated)"))
		require.Len(t, got, maxSummaryErrorLen-1+len("... (truncated)"))
	})
}

func TestBuildAuthHeadersSkipsFailedToken(t *testing.T) {
	t.Parallel()

	logger := slogtest.Make(t, nil)
	cfg := Server{
		ID:       uuid.New(),
		Slug:     "revoked",
		UserAuth: UserAuthOAuth2,
	}

	t.Run("FailureReasonSet", func(t *testing.T) {
		t.Parallel()
		headers := buildAuthHeaders(
			context.Background(), logger, cfg,
			map[uuid.UUID]database.MCPServerUserToken{
				cfg.ID: {
					MCPServerConfigID:         cfg.ID,
					AccessToken:               "leftover",
					OauthRefreshFailureReason: "invalid_grant",
				},
			},
			uuid.New(), nil, nil,
		)
		require.NotContains(t, headers, "Authorization")
	})

	t.Run("HealthyToken", func(t *testing.T) {
		t.Parallel()
		headers := buildAuthHeaders(
			context.Background(), logger, cfg,
			map[uuid.UUID]database.MCPServerUserToken{
				cfg.ID: {
					MCPServerConfigID: cfg.ID,
					AccessToken:       "valid",
					TokenType:         "Bearer",
				},
			},
			uuid.New(), nil, nil,
		)
		require.Equal(t, "Bearer valid", headers["Authorization"])
	})
}

// TestManagedSession_CloseDuringRedialClosesFreshSession deterministically
// exercises the post-redial m.closed guard: redial returns a live stateful
// session AFTER close() has already marked managedSession closed, and
// runRedial must immediately close that fresh session (delivering DELETE to
// the server) with zero leaks.
func TestManagedSession_CloseDuringRedialClosesFreshSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	var (
		mu         sync.Mutex
		deletedIDs = make(map[string]int)
	)
	srv := mcp.NewServer(&mcp.Implementation{Name: "fresh-close", Version: "1.0.0"}, nil)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			if sid := r.Header.Get(mcpSessionIDHeader); sid != "" {
				mu.Lock()
				deletedIDs[sid]++
				mu.Unlock()
			}
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	httpClient := NewHTTPClient(nil, safedial.WithAllowedPrefixes(
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("::1/128"),
	))
	dial := func(dialCtx context.Context) (*mcp.ClientSession, error) {
		client := mcp.NewClient(&mcp.Implementation{Name: "coder", Version: "test"}, nil)
		return client.Connect(dialCtx, &mcp.StreamableClientTransport{
			Endpoint:   ts.URL,
			HTTPClient: httpClient,
		}, nil)
	}

	initial, err := dial(ctx)
	require.NoError(t, err)

	redialReady := make(chan struct{})
	releaseRedial := make(chan struct{})
	var freshID string

	managed := newManagedSession(initial, func(_ context.Context) (*mcp.ClientSession, error) {
		// Dial a live session using background ctx (ignoring closeCtx) so it
		// deterministically returns a real session right after close() runs.
		fresh, dialErr := dial(ctx)
		if dialErr != nil {
			return nil, dialErr
		}
		mu.Lock()
		freshID = fresh.ID()
		mu.Unlock()
		close(redialReady)
		<-releaseRedial
		return fresh, nil
	}, connectionKindOrg, secretRedactor{}, logger)

	reconnectErrCh := make(chan error, 1)
	go func() {
		_, rErr := managed.reconnect(ctx, initial)
		reconnectErrCh <- rErr
	}()

	select {
	case <-redialReady:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for redial to establish fresh session")
	}

	managed.close()
	close(releaseRedial)

	select {
	case rErr := <-reconnectErrCh:
		require.ErrorIs(t, rErr, mcp.ErrConnectionClosed)
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for reconnect to finish")
	}

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return freshID != "" && deletedIDs[freshID] == 1
	}, testutil.WaitShort, testutil.IntervalFast, "fresh session returned after close() was not closed via DELETE")
}
