package awssig_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/intercept/awssig"
	"github.com/coder/coder/v2/aibridge/utils"
)

var testCreds = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
	return aws.Credentials{AccessKeyID: "test-key", SecretAccessKey: "test-secret"}, nil
})

// TestSignMiddlewareService verifies that the signing service is taken from the
// caller rather than hardcoded, so a non-Bedrock AWS upstream is signed under
// its own service name. The credential scope in the Authorization header is the
// observable proof of which service was signed for.
func TestSignMiddlewareService(t *testing.T) {
	t.Parallel()

	for _, service := range []string{"bedrock-mantle", "aws-external-anthropic"} {
		t.Run(service, func(t *testing.T) {
			t.Parallel()

			var gotAuth, gotUserAgent string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				gotUserAgent = r.Header.Get("User-Agent")
				w.WriteHeader(http.StatusOK)
			}))
			defer upstream.Close()

			//nolint:bodyclose // the caller below closes the response returned by the middleware.
			mw := awssig.SignMiddleware(testCreds, "us-east-1", service)

			req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, upstream.URL, strings.NewReader(`{"hello":"world"}`))
			require.NoError(t, err)
			req.Header.Set("User-Agent", "aibridge")
			if service == "aws-external-anthropic" {
				req.Header.Set("session_id", "session")
			}

			resp, err := mw(req, func(r *http.Request) (*http.Response, error) {
				return upstream.Client().Do(r)
			})
			require.NoError(t, err)
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)

			require.True(t, strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256"), "missing SigV4 auth: %q", gotAuth)
			require.Contains(t, gotAuth, "/us-east-1/"+service+"/aws4_request",
				"signature must be scoped to the caller's service")

			// Signing must not add Bedrock's PRM attribution marker: that is
			// Bedrock-specific and applied by the Bedrock option builders.
			require.NotContains(t, gotUserAgent, awssig.PRMUserAgent)
			if service == "aws-external-anthropic" {
				require.Contains(t, gotAuth, "session_id")
			}
		})
	}
}

// TestSignMiddlewareRestoresBody verifies the upstream receives the payload
// and the signed content length even when the original request is chunked.
func TestSignMiddlewareRestoresBody(t *testing.T) {
	t.Parallel()

	const payload = `{"hello":"world"}`

	var gotBody, gotAuth string
	var gotLength int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		gotBody = string(body)
		gotAuth = r.Header.Get("Authorization")
		gotLength = r.ContentLength
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	//nolint:bodyclose // the caller below closes the response returned by the middleware.
	mw := awssig.SignMiddleware(testCreds, "us-east-1", "aws-external-anthropic")

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, upstream.URL, strings.NewReader(payload))
	require.NoError(t, err)
	req.ContentLength = -1
	req.TransferEncoding = []string{"chunked"}

	resp, err := mw(req, func(r *http.Request) (*http.Response, error) {
		return upstream.Client().Do(r)
	})
	require.NoError(t, err)
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	require.Equal(t, payload, gotBody)
	require.Contains(t, gotAuth, "content-length")
	require.EqualValues(t, len(payload), gotLength)
}

type closeCountingBody struct {
	io.Reader
	closes int
}

func (b *closeCountingBody) Close() error {
	b.closes++
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// TestRoundTrip verifies the transport contract shared by the provider
// transports: the body is closed exactly once whether or not the middleware
// forwards the request, and the caller's request is left unchanged.
func TestRoundTrip(t *testing.T) {
	t.Parallel()

	innerErr := xerrors.New("inner transport failed")
	outerErr := xerrors.New("middleware failed")

	cases := []struct {
		name            string
		innerErr        error
		mw              utils.SDKMiddleware
		wantErr         error
		wantInnerCalled bool
	}{
		{
			name:     "middleware_fails",
			innerErr: innerErr,
			mw: func(req *http.Request, _ utils.SDKMiddlewareNext) (*http.Response, error) {
				req.Header.Set("Authorization", "secret")
				return nil, outerErr
			},
			wantErr:         outerErr,
			wantInnerCalled: false,
		},
		{
			name:     "inner_fails",
			innerErr: innerErr,
			mw: func(req *http.Request, next utils.SDKMiddlewareNext) (*http.Response, error) {
				req.Header.Set("Authorization", "secret")
				return next(req)
			},
			wantErr:         innerErr,
			wantInnerCalled: true,
		},
		{
			name: "success",
			mw: func(req *http.Request, next utils.SDKMiddlewareNext) (*http.Response, error) {
				req.Header.Set("Authorization", "secret")
				return next(req)
			},
			wantInnerCalled: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			innerCalled := false
			inner := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				innerCalled = true
				assert.Equal(t, "secret", req.Header.Get("Authorization"))
				assert.NoError(t, req.Body.Close())
				if tc.innerErr != nil {
					return nil, tc.innerErr
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			})
			body := &closeCountingBody{Reader: strings.NewReader("request")}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://aws.example.com", body)

			resp, err := awssig.RoundTrip(inner, req, tc.mw)
			if resp != nil {
				defer resp.Body.Close()
			}
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantErr == nil {
				require.NotNil(t, resp)
				require.Equal(t, http.StatusOK, resp.StatusCode)
			}
			require.Equal(t, tc.wantInnerCalled, innerCalled)
			require.Equal(t, 1, body.closes)
			require.Empty(t, req.Header.Get("Authorization"), "caller's request must not be modified")
		})
	}
}

// TestAppendPRMUserAgent verifies the Bedrock attribution marker is appended to
// an existing user-agent and never sets one on a request that has none.
func TestAppendPRMUserAgent(t *testing.T) {
	t.Parallel()

	t.Run("appends to existing", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		req.Header.Set("User-Agent", "aibridge")

		awssig.AppendPRMUserAgent(req)
		require.Equal(t, "aibridge "+awssig.PRMUserAgent, req.Header.Get("User-Agent"))
	})

	t.Run("no-op without user agent", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)

		awssig.AppendPRMUserAgent(req)
		require.Empty(t, req.Header.Get("User-Agent"))
	})
}

// TestBearerMiddleware verifies a user Bedrock API key is sent as a bearer token
// with the body and path untouched, and that no SigV4 headers are produced.
func TestBearerMiddleware(t *testing.T) {
	t.Parallel()

	const token = "bedrock-api-key" //nolint:gosec // G101: test-only fake credential.
	body := `{"model":"anthropic.claude-x","max_tokens":1}`

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		"https://bedrock-mantle.us-east-1.api.aws/anthropic/v1/messages", strings.NewReader(body))
	require.NoError(t, err)

	var captured *http.Request
	var capturedBody string
	//nolint:bodyclose // next returns a synthetic no-op response body.
	_, err = awssig.BearerMiddleware(token)(req, func(r *http.Request) (*http.Response, error) {
		captured = r
		b, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		capturedBody = string(b)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	require.NoError(t, err)
	require.NotNil(t, captured)

	require.Equal(t, "Bearer "+token, captured.Header.Get("Authorization"))
	require.Empty(t, captured.Header.Get("X-Amz-Date"))
	require.Equal(t, "/anthropic/v1/messages", captured.URL.Path)
	require.JSONEq(t, body, capturedBody)
}

// TestMantleAuthMiddlewareBearerSkipsAWSCredentials verifies a user token
// authenticates a Mantle request without resolving deployment AWS credentials,
// which a BYOK request must not depend on.
func TestMantleAuthMiddlewareBearerSkipsAWSCredentials(t *testing.T) {
	t.Parallel()

	const token = "user-bedrock-api-key" //nolint:gosec // G101: test-only fake credential.

	creds := aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		t.Fatal("bearer auth should not look up AWS credentials")
		return aws.Credentials{}, nil
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"https://bedrock-mantle.us-east-1.api.aws/anthropic/v1/messages", nil)

	var gotAuth string
	resp, err := awssig.MantleAuthMiddleware(creds, "us-east-1", token)(req, func(r *http.Request) (*http.Response, error) {
		gotAuth = r.Header.Get("Authorization")
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, "Bearer "+token, gotAuth)
}

func TestMantleBaseURL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		base    string
		model   string
		want    string
		wantErr bool
	}{
		// anthropic.* models route to the /anthropic/ prefix; the
		// anthropic-go SDK appends /v1/messages itself.
		{name: "anthropic from bare host", base: "https://bedrock-mantle.us-east-1.api.aws", model: "anthropic.claude-sonnet-5", want: "https://bedrock-mantle.us-east-1.api.aws/anthropic/"},
		{name: "anthropic keeps stored /anthropic", base: "https://bedrock-mantle.us-east-1.api.aws/anthropic", model: "anthropic.claude-opus-4-8", want: "https://bedrock-mantle.us-east-1.api.aws/anthropic/"},

		// OpenAI models other than GPT-OSS use /openai/v1/. The SDK appends
		// /responses or /chat/completions.
		{name: "openai from bare host", base: "https://bedrock-mantle.us-east-1.api.aws", model: "openai.gpt-5.6-luna", want: "https://bedrock-mantle.us-east-1.api.aws/openai/v1/"},
		{name: "openai trims stored /anthropic", base: "https://bedrock-mantle.us-east-1.api.aws/anthropic", model: "openai.gpt-5.5", want: "https://bedrock-mantle.us-east-1.api.aws/openai/v1/"},
		{name: "openai keeps stored /openai/v1", base: "https://bedrock-mantle.us-east-1.api.aws/openai/v1", model: "openai.gpt-5.4", want: "https://bedrock-mantle.us-east-1.api.aws/openai/v1/"},

		// Third-party models use the root /v1/ prefix; Mantle serves them on
		// /v1/chat/completions only.
		{name: "third-party from bare host", base: "https://bedrock-mantle.us-east-1.api.aws", model: "mistral.ministral-3-3b-instruct", want: "https://bedrock-mantle.us-east-1.api.aws/v1/"},
		{name: "third-party trims stored /anthropic", base: "https://bedrock-mantle.us-east-1.api.aws/anthropic", model: "moonshotai.kimi-k2.5", want: "https://bedrock-mantle.us-east-1.api.aws/v1/"},

		// Trailing slashes and deeper stored prefixes are trimmed first.
		{name: "trailing slash", base: "https://bedrock-mantle.us-east-1.api.aws/", model: "openai.gpt-5.5", want: "https://bedrock-mantle.us-east-1.api.aws/openai/v1/"},
		{name: "stored /anthropic/v1", base: "https://bedrock-mantle.us-east-1.api.aws/anthropic/v1", model: "anthropic.claude-sonnet-5", want: "https://bedrock-mantle.us-east-1.api.aws/anthropic/"},
		{name: "stored /openai", base: "https://bedrock-mantle.us-east-1.api.aws/openai", model: "openai.gpt-5.4", want: "https://bedrock-mantle.us-east-1.api.aws/openai/v1/"},

		// Non-vendor path segments survive trimming.
		{name: "proxy prefix preserved", base: "https://proxy.example.com/mantle", model: "openai.gpt-5.4", want: "https://proxy.example.com/mantle/openai/v1/"},
		// A bare /v1 can be a proxy prefix, such as an API gateway stage.
		{name: "proxy_prefix_v1_preserved", base: "https://gateway.example.com/v1", model: "openai.gpt-5.4", want: "https://gateway.example.com/v1/openai/v1/"},
		{name: "escaped prefix preserved", base: "https://proxy.example.com/tenant%2Fone/anthropic", model: "openai.gpt-5.4", want: "https://proxy.example.com/tenant%2Fone/openai/v1/"},
		{name: "query and fragment preserved", base: "https://proxy.example.com/mantle/anthropic?proxy=1#endpoint", model: "openai.gpt-5.4", want: "https://proxy.example.com/mantle/openai/v1/?proxy=1#endpoint"},
		{name: "only one vendor segment trimmed", base: "https://proxy.example.com/openai/anthropic", model: "openai.gpt-5.4", want: "https://proxy.example.com/openai/openai/v1/"},

		{name: "invalid base URL", base: "://not-a-url", model: "openai.gpt-5.4", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := awssig.MantleBaseURL(tc.base, tc.model)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestMantleMessagesBaseURL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		base    string
		want    string
		wantErr bool
	}{
		// Messages uses the base URL as configured. Only slashes are normalized.
		{name: "documented_endpoint", base: "https://bedrock-mantle.us-east-1.api.aws/anthropic", want: "https://bedrock-mantle.us-east-1.api.aws/anthropic/"},
		{name: "host_root", base: "https://proxy.example.com", want: "https://proxy.example.com/"},
		{name: "escaped_path_and_trailing_slashes", base: "https://proxy.example.com/tenant%2Fone//", want: "https://proxy.example.com/tenant%2Fone/"},
		{name: "other_vendor_suffix_kept", base: "https://proxy.example.com/mantle/openai/v1", want: "https://proxy.example.com/mantle/openai/v1/"},

		{name: "invalid_base_url", base: "://not-a-url", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := awssig.MantleMessagesBaseURL(tc.base)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
