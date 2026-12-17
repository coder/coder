package aibridgeproxyd

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/elazarl/goproxy"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/testutil"
)

// TestHandleRequestTunnelDestination verifies that a decrypted request stays
// on the tunnel's host and port and within its AI Gateway provider route.
func TestHandleRequestTunnelDestination(t *testing.T) {
	t.Parallel()

	t.Run("MissingURL", func(t *testing.T) {
		t.Parallel()
		_, resp := (&Server{}).handleRequest(&http.Request{}, &goproxy.ProxyCtx{})
		require.NotNil(t, resp)
		defer resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	tests := []struct {
		name, connect, requestURL, host string
		wantGatewayPath                 string
		wantForbidden                   bool
	}{
		{name: "AllowedMatchingDestination", connect: "alpha.example.com:443", requestURL: "https://alpha.example.com/v1", host: "alpha.example.com", wantGatewayPath: "/api/v2/aibridge/alpha/v1"},
		{name: "AllowedMixedCaseHostname", connect: "ALPHA.example.com:443", requestURL: "https://alpha.example.com/v1", host: "alpha.example.com", wantGatewayPath: "/api/v2/aibridge/alpha/v1"},
		{name: "AllowedHTTPDefaultPort", connect: "alpha.example.com:80", requestURL: "http://alpha.example.com/v1", host: "alpha.example.com", wantGatewayPath: "/api/v2/aibridge/alpha/v1"},
		{name: "AllowedMatchingNonDefaultPort", connect: "alpha.example.com:8443", requestURL: "https://alpha.example.com:8443/v1", host: "alpha.example.com:8443", wantGatewayPath: "/api/v2/aibridge/alpha/v1"},
		{name: "AllowedEncodedProviderPath", connect: "alpha.example.com:443", requestURL: "https://alpha.example.com/v1/models/a%2Fb/?tag=a%2Bb", host: "alpha.example.com", wantGatewayPath: "/api/v2/aibridge/alpha/v1/models/a%2Fb/"},
		{name: "AllowedChildProviderPath", connect: "alpha.example.com:443", requestURL: "https://alpha.example.com/alpha-backup/v1", host: "alpha.example.com", wantGatewayPath: "/api/v2/aibridge/alpha/alpha-backup/v1"},
		{name: "RejectedSiblingProviderPath", connect: "alpha.example.com:443", requestURL: "https://alpha.example.com/../alpha-backup/v1", host: "alpha.example.com", wantForbidden: true},
		{name: "RejectedEncodedParentPath", connect: "alpha.example.com:443", requestURL: "https://alpha.example.com/%2e%2e/beta/v1", host: "alpha.example.com", wantForbidden: true},
		{name: "RejectedAmbiguousEncoding", connect: "alpha.example.com:443", requestURL: "https://alpha.example.com/v1/%252e%252e/models", host: "alpha.example.com", wantForbidden: true},
		{name: "RejectedMismatchedPort", connect: "alpha.example.com:443", requestURL: "https://alpha.example.com:8443/v1", host: "alpha.example.com:8443", wantForbidden: true},
		{name: "RejectedDifferentProvider", connect: "alpha.example.com:443", requestURL: "https://beta.example.com/v1", host: "beta.example.com", wantForbidden: true},
		{name: "RejectedUnmanagedHost", connect: "alpha.example.com:443", requestURL: "https://other.example.com/v1", host: "other.example.com", wantForbidden: true},
		{name: "RejectedMismatchedHostHeader", connect: "alpha.example.com:443", requestURL: "https://alpha.example.com/v1", host: "beta.example.com", wantForbidden: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := []string{"80", "443", "8443"}
			router, err := buildProviderRouter(ProviderReload{Providers: []ReloadedProvider{
				enabledProvider("alpha", "alpha.example.com"),
				enabledProvider("beta", "beta.example.com"),
			}}, ports)
			require.NoError(t, err)
			s := &Server{
				ctx:            t.Context(),
				logger:         slogtest.Make(t, nil),
				coderAccessURL: &url.URL{Scheme: "http", Host: "coder.test"},
				allowedPorts:   ports,
			}
			s.providerRouter.Store(router)

			connect := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: tt.connect}, Header: http.Header{
				"Proxy-Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte("u:coder-token"))},
			}}
			ctx := &goproxy.ProxyCtx{Req: connect}
			action, _ := s.authMiddleware(tt.connect, ctx)
			require.Equal(t, goproxy.MitmConnect, action)

			req := httptest.NewRequest(http.MethodPost, tt.requestURL, nil)
			req.Host = tt.host
			originalQuery := req.URL.RawQuery
			got, resp := s.handleRequest(req, ctx)
			if !tt.wantForbidden {
				require.Nil(t, resp)
				require.Equal(t, "coder.test", got.URL.Host)
				require.Equal(t, tt.wantGatewayPath, got.URL.EscapedPath())
				require.Equal(t, originalQuery, got.URL.RawQuery)
				return
			}
			require.NotNil(t, resp)
			defer resp.Body.Close()
			require.Equal(t, http.StatusForbidden, resp.StatusCode)
			require.Equal(t, tt.requestURL, got.URL.String())
		})
	}
}

// TestBridgedTransportAIGateway verifies that the bridged transport
// reaches only the configured AI Gateway host and port, independently of the
// request handler.
func TestBridgedTransportAIGateway(t *testing.T) {
	t.Parallel()

	var reached sync.Map
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { reached.Store(r.URL.Path, struct{}{}) })
	gateway, other := httptest.NewServer(handler), httptest.NewServer(handler)
	t.Cleanup(gateway.Close)
	t.Cleanup(other.Close)
	gatewayURL, err := url.Parse(gateway.URL)
	require.NoError(t, err)
	gatewayPort := gatewayURL.Port()

	for _, tc := range []struct {
		name, dialHost, host string
		wantErr              bool
	}{
		// AI Gateway listens on a private loopback address and a port
		// outside the default allowed passthrough ports.
		{name: "Gateway", dialHost: gatewayURL.Hostname(), host: gatewayURL.Host},
		{name: "WrongPort", dialHost: gatewayURL.Hostname(), host: other.Listener.Addr().String(), wantErr: true},
		{name: "WrongHost", dialHost: gatewayURL.Hostname(), host: net.JoinHostPort("localhost", gatewayPort), wantErr: true},
		{name: "EmptyGatewayHost", host: net.JoinHostPort("", gatewayPort), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := &Server{logger: slogtest.Make(t, nil), gatewayDialHost: tc.dialHost, coderAccessPort: gatewayPort}
			transport := s.newGatewayTransport(&tls.Config{MinVersion: tls.VersionTLS12})
			t.Cleanup(transport.CloseIdleConnections)

			path := "/api/v2/aibridge/" + tc.name
			req, err := http.NewRequestWithContext(testutil.Context(t, testutil.WaitShort), http.MethodGet, "http://"+tc.host+path, nil)
			require.NoError(t, err)
			resp, err := transport.RoundTrip(req)
			_, ok := reached.Load(path)
			if tc.wantErr {
				require.ErrorContains(t, err, "may only dial the configured AI Gateway host and port")
				require.False(t, ok, "bridged transport must not reach a destination other than AI Gateway")
				return
			}
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.True(t, ok, "bridged transport must reach AI Gateway")
		})
	}
}

// TestReadErrorBodyForLog verifies that reading an aibridged error
// response body for logging leaves the body intact for downstream
// consumers (the proxy forwards it, and the response dumper reads it
// again), and that the logged rendering is capped.
func TestReadErrorBodyForLog(t *testing.T) {
	t.Parallel()

	newResponse := func(body string) *http.Response {
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}

	t.Run("ReturnsBodyAndRestores", func(t *testing.T) {
		t.Parallel()
		s := &Server{ctx: t.Context(), logger: slogtest.Make(t, nil)}
		resp := newResponse(`{"error":"bad request"}`)

		got := s.readErrorBodyForLog(resp, s.logger)
		require.Equal(t, `{"error":"bad request"}`, got)

		// The body must still be readable in full for the proxy and the
		// response dumper.
		restored, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, `{"error":"bad request"}`, string(restored))
	})

	t.Run("TruncatesLargeBodyButRestoresFull", func(t *testing.T) {
		t.Parallel()
		s := &Server{ctx: t.Context(), logger: slogtest.Make(t, nil)}
		full := bytes.Repeat([]byte("a"), maxLoggedErrorBodyBytes+512)
		resp := newResponse(string(full))

		got := s.readErrorBodyForLog(resp, s.logger)
		require.Len(t, got, maxLoggedErrorBodyBytes+len("...(truncated)"))
		require.True(t, strings.HasSuffix(got, "...(truncated)"))

		// Truncation only affects the log string; the restored body is
		// the complete payload.
		restored, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, full, restored)
	})

	t.Run("NilBody", func(t *testing.T) {
		t.Parallel()
		s := &Server{ctx: t.Context(), logger: slogtest.Make(t, nil)}
		resp := &http.Response{StatusCode: http.StatusInternalServerError, Body: nil}

		require.Equal(t, "", s.readErrorBodyForLog(resp, s.logger))
	})
}
