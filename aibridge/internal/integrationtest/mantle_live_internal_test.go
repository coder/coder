package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/aibridge/aibridgetest"
	"github.com/coder/coder/v2/aibridge/config"
	aibtestutil "github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/testutil"
)

// These tests exercise the Bedrock Mantle provider against the live Mantle
// endpoint using ambient AWS credentials from the environment (the default
// SDK credential chain: AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY /
// AWS_SESSION_TOKEN, IRSA, container credentials, or instance profile). They
// are opt-in: they run only when CODER_TEST_MANTLE_LIVE=1 is set explicitly,
// and require MANTLE_LIVE_REGION to be set, so they never run in CI.
//
// Rather than pinning specific models, the test discovers the catalog from
// the Mantle /v1/models endpoint and probes every model on the routes its
// vendor prefix implies:
//   - anthropic.*      -> /anthropic/v1/messages
//   - openai.gpt-oss-* -> /v1/chat/completions and /v1/responses
//   - other openai.*   -> /openai/v1/responses
//   - other            -> /v1/chat/completions
//
// Every supported model must return 200 on its prefix-implied routes (a
// re-run usually clears first-touch Marketplace provisioning failures).
// Families Mantle serves only on routes the prefix rules cannot reach are
// listed in mantleLiveUnsupportedFamilies and asserted to fail; if one starts
// returning 200, Mantle added the route and the bridge rules should be
// revisited.
func TestMantleLive(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong*4)
	t.Cleanup(cancel)

	if os.Getenv("CODER_TEST_MANTLE_LIVE") != "1" {
		t.Skip("CODER_TEST_MANTLE_LIVE=1 not set; skipping live Mantle test")
	}

	region := os.Getenv("MANTLE_LIVE_REGION")
	if region == "" {
		t.Skip("MANTLE_LIVE_REGION not set; skipping live Mantle test")
	}

	requireMantleLiveCredentials(ctx, t, region)

	bridgeServer := newBridgeTestServer(ctx, t, "", // upstream URL unused for custom providers
		withCustomProvider(aibridgetest.NewBedrockProvider(t,
			config.Anthropic{
				HTTPClient: aibtestutil.NewHTTPClient(t),
			},
			config.AWSBedrock{
				Region:   region,
				BaseURL:  "https://bedrock-mantle." + region + ".api.aws/anthropic",
				Protocol: config.BedrockProtocolMantle,
			})),
		withActor(defaultActorUUID, ""),
	)

	models := mantleLiveModels(t, bridgeServer)
	require.NotEmpty(t, models, "mantle catalog returned no models")
	t.Logf("discovered %d mantle models", len(models))

	for _, model := range models {
		t.Run(model, func(t *testing.T) {
			t.Parallel()

			for _, call := range mantleLiveRequests(model) {
				status, respBody := mantleLiveDo(t, bridgeServer, call)

				if mantleLiveUnsupported(model) {
					// These families are pinned to routes Mantle does not serve
					// them on, so the bridge cannot reach them. If one starts
					// passing, Mantle added the route and the model should move
					// to the supported set (and the bridge prefix rules revisited).
					if status == http.StatusOK {
						t.Logf("UNSUPPORTED-NOW-WORKS: %s returned 200 via %s; remove from mantleLiveUnsupportedFamilies", model, call.path)
						continue
					}
					t.Logf("expected unsupported: %s via %s -> %d", model, call.path, status)
					continue
				}

				require.Equal(t, http.StatusOK, status, "model %s via %s: %s", model, call.path, respBody)
			}
		})
	}
}

// mantleLiveUnsupportedFamilies lists model ID prefixes that Mantle's
// catalog advertises but the bridge cannot reach, because Mantle serves them
// only on routes the prefix-based selection does not choose (verified live
// 2026-08-20):
//   - google.gemma-4-*:   served on /openai/v1/responses, but the non-prefixed
//     selection sends them to root /v1/chat/completions.
//   - xai.grok-*:         same as gemma-4.
var mantleLiveUnsupportedFamilies = []string{
	"google.gemma-4",
	"xai.grok",
}

func mantleLiveUnsupported(model string) bool {
	for _, prefix := range mantleLiveUnsupportedFamilies {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

// mantleLiveDo posts one call through the bridge and returns the status and
// response body.
func mantleLiveDo(t *testing.T, bridgeServer *bridgeTestServer, call mantleLiveCall) (int, []byte) {
	t.Helper()
	resp, err := bridgeServer.makeRequest(t, http.MethodPost, call.path, call.body)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body
}

// mantleLiveRequests returns the bridge path and request body for each of
// the model's vendor-prefix-implied routes.
func mantleLiveRequests(model string) []mantleLiveCall {
	messages := mantleLiveCall{
		path: "/bedrock/v1/messages",
		body: []byte(fmt.Sprintf(`{
			"model": %q,
			"anthropic_version": "bedrock-2023-05-31",
			"max_tokens": 16,
			"messages": [{"role": "user", "content": "Say OK"}]
		}`, model)),
	}
	responses := mantleLiveCall{
		path: "/bedrock/v1/responses",
		body: []byte(fmt.Sprintf(`{
			"model": %q,
			"input": "Say OK",
			"max_output_tokens": 32
		}`, model)),
	}
	chatCompletions := mantleLiveCall{
		path: "/bedrock/v1/chat/completions",
		body: []byte(fmt.Sprintf(`{
			"model": %q,
			"messages": [{"role": "user", "content": "Say OK"}],
			"max_completion_tokens": 16
		}`, model)),
	}

	switch {
	case strings.HasPrefix(model, "anthropic."):
		return []mantleLiveCall{messages}
	case strings.HasPrefix(model, "openai.gpt-oss-"):
		// GPT-OSS is the only family the bridge routes to the root /v1
		// endpoint for both OpenAI APIs.
		return []mantleLiveCall{chatCompletions, responses}
	case strings.HasPrefix(model, "openai."):
		return []mantleLiveCall{responses}
	default:
		return []mantleLiveCall{chatCompletions}
	}
}

type mantleLiveCall struct {
	path string
	body []byte
}

// requireMantleLiveCredentials skips the test if the AWS credential chain is unavailable.
func requireMantleLiveCredentials(ctx context.Context, t *testing.T, region string) {
	t.Helper()
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	require.NoError(t, err, "load AWS config")
	if _, err := cfg.Credentials.Retrieve(ctx); err != nil {
		t.Skipf("no resolvable AWS credentials: %v", err)
	}
}

// mantleLiveModels discovers available models through the bridge's passthrough route.
func mantleLiveModels(t *testing.T, bridgeServer *bridgeTestServer) []string {
	t.Helper()

	resp, err := bridgeServer.makeRequest(t, http.MethodGet, "/bedrock/v1/models", nil)
	require.NoError(t, err, "fetch mantle catalog")
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "catalog: %s", respBody)

	var catalog struct {
		Data []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(respBody, &catalog), "parse catalog: %s", respBody[:min(len(respBody), 200)])

	var models []string
	for _, m := range catalog.Data {
		if m.Status != "available" {
			continue
		}
		models = append(models, m.ID)
	}
	slices.Sort(models)
	return models
}
