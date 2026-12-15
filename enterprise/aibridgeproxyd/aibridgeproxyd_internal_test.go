package aibridgeproxyd

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/elazarl/goproxy"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
)

// TestHandleRequestRejectsOtherAuthorities verifies that a decrypted
// request must target the host:port its CONNECT was accepted for.
func TestHandleRequestRejectsOtherAuthorities(t *testing.T) {
	t.Parallel()

	t.Run("MissingURL", func(t *testing.T) {
		t.Parallel()
		_, resp := (&Server{}).handleRequest(&http.Request{}, &goproxy.ProxyCtx{})
		require.NotNil(t, resp)
		defer resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	tests := []struct {
		name, connect, target, host string
		wantStatus                  int
	}{
		// Positive control: case and the default port are canonicalized.
		{name: "Match", connect: "ALPHA.example.com:443", target: "https://alpha.example.com/v1", host: "alpha.example.com"},
		{name: "OtherProvider", connect: "alpha.example.com:443", target: "https://beta.example.com/v1", host: "beta.example.com", wantStatus: http.StatusForbidden},
		{name: "Unmanaged", connect: "alpha.example.com:443", target: "https://other.example.com/v1", host: "other.example.com", wantStatus: http.StatusForbidden},
		{name: "NoDefaultPort", connect: "alpha.example.com:80", target: "other://alpha.example.com/v1", host: "alpha.example.com", wantStatus: http.StatusForbidden},
		{name: "OtherPort", connect: "alpha.example.com:443", target: "https://alpha.example.com:8443/v1", host: "alpha.example.com:8443", wantStatus: http.StatusForbidden},
		{name: "HostHeader", connect: "alpha.example.com:443", target: "https://alpha.example.com/v1", host: "beta.example.com", wantStatus: http.StatusForbidden},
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
				ctx:          t.Context(),
				logger:       slogtest.Make(t, nil),
				gatewayURL:   &url.URL{Scheme: "http", Host: "gateway.test"},
				allowedPorts: ports,
			}
			s.providerRouter.Store(router)

			connect := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: tt.connect}, Header: http.Header{
				"Proxy-Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte("u:coder-token"))},
			}}
			ctx := &goproxy.ProxyCtx{Req: connect}
			action, _ := s.authMiddleware(tt.connect, ctx)
			require.Equal(t, goproxy.MitmConnect, action)

			req := httptest.NewRequest(http.MethodPost, tt.target, nil)
			req.Host = tt.host
			got, resp := s.handleRequest(req, ctx)
			if tt.wantStatus == 0 {
				require.Nil(t, resp)
				require.Equal(t, "gateway.test", got.URL.Host)
				return
			}
			require.NotNil(t, resp)
			defer resp.Body.Close()
			require.Equal(t, tt.wantStatus, resp.StatusCode)
			require.NotEqual(t, "gateway.test", got.URL.Host)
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
