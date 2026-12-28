//go:build !slim

package cli_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli"
	"github.com/coder/coder/v2/coderd/aibridged"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/coder/v2/coderd/aibridgedserver"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// TestEmbeddedGatewayProviderTest dispatches provider tests on coderd and
// expects the embedded gateway to probe the upstream named in the test, with
// the test's key, without adding the provider to the routes it serves.
func TestEmbeddedGatewayProviderTest(t *testing.T) {
	t.Parallel()

	const goodKey = "good-key"

	for _, mode := range []struct {
		name        string
		experiments []string
	}{
		{name: "Interception"},
		{name: "Proxy", experiments: []string{string(codersdk.ExperimentAIGatewayReverseProxy)}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			// The upstream accepts goodKey in the header each provider type
			// authenticates with, and records the last path requested.
			var lastPath atomic.Pointer[string]
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				lastPath.Store(&r.URL.Path)
				if r.Header.Get("Authorization") != "Bearer "+goodKey && r.Header.Get("X-Api-Key") != goodKey {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = w.Write([]byte(`{"data":[]}`))
			}))
			t.Cleanup(upstream.Close)
			// Drops every connection. A closed server would free its port for
			// another test to bind.
			unreachable := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				panic(http.ErrAbortHandler)
			}))
			t.Cleanup(unreachable.Close)

			dv := coderdtest.DeploymentValues(t)
			dv.Experiments = append(dv.Experiments, mode.experiments...)
			_, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: dv})
			srv, stop, err := cli.NewAIBridgeDaemon(ctx, cli.AIBridgeDaemonOptions{
				API:        api,
				Config:     dv.AI.BridgeConfig,
				Registerer: prometheus.NewRegistry(),
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, srv.Close()) })
			t.Cleanup(stop)
			conn, err := srv.Client(ctx)
			require.NoError(t, err)

			for _, tc := range []struct {
				name        string
				provider    *proto.AIProvider
				wantOK      bool
				wantPath    string
				wantMessage string
			}{
				{
					name:     "OpenAI",
					provider: &proto.AIProvider{Type: "openai", BaseUrl: upstream.URL, Keys: []string{goodKey}},
					wantOK:   true,
					wantPath: "/models",
				},
				{
					name:     "Anthropic",
					provider: &proto.AIProvider{Type: "anthropic", BaseUrl: upstream.URL, Keys: []string{goodKey}},
					wantOK:   true,
					wantPath: "/v1/models",
				},
				{
					// OpenRouter lists models without a key, so the probe must
					// use a route that requires one.
					name:     "OpenRouter",
					provider: &proto.AIProvider{Type: "openrouter", BaseUrl: upstream.URL, Keys: []string{goodKey}},
					wantOK:   true,
					wantPath: "/models/user",
				},
				{
					name:        "RejectedKey",
					provider:    &proto.AIProvider{Type: "openai", BaseUrl: upstream.URL, Keys: []string{"bad-key"}},
					wantPath:    "/models",
					wantMessage: "rejected the API key",
				},
				{
					name:        "Unreachable",
					provider:    &proto.AIProvider{Type: "openai", BaseUrl: unreachable.URL, Keys: []string{goodKey}},
					wantMessage: unreachable.URL,
				},
			} {
				tc.provider.Name = "under-test"
				lastPath.Store(nil)

				var result *proto.AIProviderTestResult
				// The gateway starts watching for tests asynchronously.
				testutil.Eventually(ctx, t, func(ctx context.Context) bool {
					var err error
					result, err = api.AIProviderTests.Dispatch(ctx, tc.provider)
					if errors.Is(err, aibridgedserver.ErrNoGatewayAvailable) {
						return false
					}
					require.NoError(t, err, tc.name)
					return true
				}, testutil.IntervalFast)

				require.Equal(t, tc.wantOK, result.GetOk(), "%s: %s", tc.name, result.GetMessage())
				require.Contains(t, result.GetMessage(), tc.wantMessage, tc.name)
				if tc.wantPath != "" {
					require.Equal(t, tc.wantPath, *lastPath.Load(), tc.name)
				}
			}

			// The gateway keeps its coderd connection and still has no route
			// for the tested provider.
			select {
			case <-conn.DRPCConn().Closed():
				t.Fatal("provider test closed the gateway's coderd connection")
			default:
			}
			handler, err := srv.GetRequestHandler(ctx, aibridged.Request{})
			require.NoError(t, err)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/under-test/v1/models", nil))
			require.Equal(t, http.StatusNotFound, rec.Code)
		})
	}
}
