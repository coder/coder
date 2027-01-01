package coderd_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestPostCSPViolations(t *testing.T) {
	t.Parallel()

	client := coderdtest.New(t, nil)

	// oversizedReportBody builds a JSON body well over the 64KB limit
	// enforced by coderd.cspReportMaxBytes, mirroring the Cure53 PoC of
	// posting oversized bodies to force unbounded heap allocation.
	oversizedReportBody := func() []byte {
		padding := strings.Repeat("a", 128*1024)
		return []byte(`{"csp-report":{"padding":"` + padding + `"}}`)
	}

	tests := []struct {
		name           string
		body           any
		expectedStatus int
	}{
		{
			name: "OK",
			body: map[string]any{
				"csp-report": map[string]any{
					"document-uri":       "https://example.com",
					"violated-directive": "script-src",
				},
			},
			expectedStatus: http.StatusOK,
		},
		{
			name:           "OversizedBody",
			body:           oversizedReportBody(),
			expectedStatus: http.StatusRequestEntityTooLarge,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
			res, err := client.Request(ctx, http.MethodPost, "/api/v2/csp/reports", tt.body)
			require.NoError(t, err)
			defer res.Body.Close()

			if tt.expectedStatus != http.StatusOK {
				apiErr := codersdk.ReadBodyAsError(res)
				var sdkErr *codersdk.Error
				require.ErrorAs(t, apiErr, &sdkErr)
				require.Equal(t, tt.expectedStatus, sdkErr.StatusCode())
				return
			}
			require.Equal(t, tt.expectedStatus, res.StatusCode)
		})
	}
}

func TestCSPFrameSrcAdmitsPrimaryRegion(t *testing.T) {
	t.Parallel()

	client := coderdtest.New(t, &coderdtest.Options{
		AppHostname: "*.test.coder.com",
	})
	_ = coderdtest.CreateFirstUser(t, client)

	ctx := testutil.Context(t, testutil.WaitShort)
	regions, err := client.Regions(ctx)
	require.NoError(t, err)
	require.Len(t, regions, 1)
	primary := regions[0]
	require.Equal(t, "*.test.coder.com:"+client.URL.Port(), primary.WildcardHostname)

	res, err := client.Request(ctx, http.MethodGet, "/login", nil)
	require.NoError(t, err)
	defer res.Body.Close()

	var frameSrc []string
	for directive := range strings.SplitSeq(res.Header.Get("Content-Security-Policy"), ";") {
		fields := strings.Fields(directive)
		if len(fields) > 0 && fields[0] == "frame-src" {
			frameSrc = fields[1:]
		}
	}
	require.Contains(t, frameSrc, "*.test.coder.com:"+client.URL.Port())
}

// TestCSPScriptSrcWasm checks that dashboard pages may compile WebAssembly
// only when the ghostty-web experiment is named explicitly, and that the
// policy never allows JavaScript eval.
func TestCSPScriptSrcWasm(t *testing.T) {
	t.Parallel()

	const embedPath = "/agents/3f2b8c1e-0000-4000-8000-000000000001/embed"

	cases := []struct {
		name        string
		experiments []string
		wantWasm    bool
	}{
		{name: "Default", experiments: nil, wantWasm: false},
		{name: "SafeWildcard", experiments: []string{"*"}, wantWasm: false},
		{name: "GhosttyWeb", experiments: []string{string(codersdk.ExperimentGhosttyWeb)}, wantWasm: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			client := coderdtest.New(t, &coderdtest.Options{
				DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
					dv.Experiments = tc.experiments
				}),
			})

			for _, path := range []string{"/login", embedPath} {
				ctx := testutil.Context(t, testutil.WaitShort)
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.URL.String()+path, nil)
				require.NoError(t, err)
				res, err := client.HTTPClient.Do(req)
				require.NoError(t, err)
				_ = res.Body.Close()

				var scriptSrc []string
				for directive := range strings.SplitSeq(res.Header.Get("Content-Security-Policy"), ";") {
					fields := strings.Fields(directive)
					if len(fields) > 0 && fields[0] == "script-src" {
						scriptSrc = fields[1:]
					}
				}
				require.Contains(t, scriptSrc, "'self'", path)
				require.NotContains(t, scriptSrc, "'unsafe-eval'", path)
				if tc.wantWasm {
					require.Contains(t, scriptSrc, "'wasm-unsafe-eval'", path)
				} else {
					require.NotContains(t, scriptSrc, "'wasm-unsafe-eval'", path)
				}
			}
		})
	}
}
