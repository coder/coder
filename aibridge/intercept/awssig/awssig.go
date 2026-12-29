// Package awssig holds the shared AWS SigV4 signing and Bedrock Mantle
// routing helpers used by both the anthropic-go and openai-go interceptors.
// It imports neither SDK so each interceptor can use it without pulling in
// the other SDK.
//
// # Mantle URL layout
//
// A Mantle upstream URL is the configured base URL, a path chosen by the API,
// and the operation:
//
//	Messages, token counting:    {base}/v1/messages[/count_tokens]
//	Chat Completions, Responses: {root}{vendor}/chat/completions, /responses
//	Model discovery:             {root}/v1/models[/{model}]
//
// {base} is the base URL path as configured, so it must name the Messages
// endpoint: /anthropic on AWS. {root} is {base} without one trailing vendor
// suffix (/anthropic, /anthropic/v1, /openai or /openai/v1), which leaves any
// proxy prefix in place. A bare /v1 is not a vendor suffix: it can be part of
// a proxy prefix. {vendor} depends on the model, see MantlePathForModel. All
// paths are escaped, so a prefix such as /tenant%2Fone keeps its encoding.
package awssig

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/utils"
	"github.com/coder/coder/v2/buildinfo"
)

// ServiceBedrockMantle is the AWS SigV4 service name for Bedrock Mantle.
const ServiceBedrockMantle = "bedrock-mantle"

// PRMUserAgent is Coder's AWS Partner Revenue Measurement (PRM) attribution
// marker for outbound Bedrock requests. It is appended to the User-Agent
// header so AWS can recognize the traffic as Coder-associated Bedrock usage.
//
// It is Bedrock-specific. Other AWS-signed endpoints must not send it
// without their own attribution agreement.
const PRMUserAgent = "sdk-ua-app-id/APN_1.1%2Fpc_cdfmjwn8i6u8l9fwz8h82e4w3%24"

// CredentialTimeout bounds credential retrieval (for example STS or IMDS) for
// a signed request without imposing a deadline on the response.
const CredentialTimeout = 30 * time.Second

const (
	// Mantle vendor path segments appended to, or trimmed from, the base URL.
	mantleAnthropicPath   = "/anthropic"
	mantleAnthropicV1Path = "/anthropic/v1"
	mantleOpenAIPath      = "/openai"
	mantleOpenAIV1Path    = "/openai/v1"
	mantleRootV1Path      = "/v1"

	// Bedrock model ID prefixes that select a vendor-specific Mantle path.
	anthropicModelPrefix = "anthropic."
	openAIModelPrefix    = "openai."
	gptOSSModelPrefix    = "openai.gpt-oss-"
)

// MantleConfig carries only what the OpenAI-shaped interceptors need to reach
// Bedrock Mantle: the signing region and credentials, and the base URL that
// MantleBaseURL rewrites per model. It deliberately excludes the InvokeModel
// fields (Model, SmallFastModel, Protocol) that those interceptors never use;
// the messages interceptor keeps the full messages.BedrockRuntime for those.
type MantleConfig struct {
	BaseURL string
	Region  string
	Creds   aws.CredentialsProvider
}

// AppendPRMUserAgent appends the Coder PRM attribution marker to the request's
// User-Agent header.
func AppendPRMUserAgent(req *http.Request) {
	if ua := req.Header.Get("User-Agent"); ua != "" {
		req.Header.Set("User-Agent", ua+" "+PRMUserAgent)
	}
}

// RoundTrip sends req through mw to inner. The middleware receives a clone,
// so auth headers stay private to the attempt and retries are authenticated
// again. The request body is closed when mw fails before forwarding, as the
// http.RoundTripper contract requires.
func RoundTrip(inner http.RoundTripper, req *http.Request, mw utils.SDKMiddleware) (*http.Response, error) {
	req = req.Clone(req.Context())

	// The inner transport owns the body once the request reaches it.
	forwarded := false
	defer func() {
		if !forwarded && req.Body != nil {
			_ = req.Body.Close()
		}
	}()

	return mw(req, func(req *http.Request) (*http.Response, error) {
		forwarded = true
		return inner.RoundTrip(req)
	})
}

// SignMiddleware returns HTTP middleware that SigV4-signs the request
// for the named AWS service. It reads and restores the body for hashing, then
// signs with the given credentials and region. Callers wrap it in their
// SDK-specific option.WithMiddleware adapter.
//
// Credential retrieval is limited to CredentialTimeout, so callers do not
// bound it themselves. The limit does not apply to the upstream response.
//
// The caller is responsible for service-specific headers and user-agent
// attribution.
func SignMiddleware(creds aws.CredentialsProvider, region string, service string) utils.SDKMiddleware {
	signer := v4.NewSigner()
	return func(req *http.Request, next utils.SDKMiddlewareNext) (*http.Response, error) {
		credCtx, cancel := context.WithTimeout(req.Context(), CredentialTimeout)
		resolved, err := creds.Retrieve(credCtx)
		cancel()
		if err != nil {
			return nil, xerrors.Errorf("%s SigV4: resolve AWS credentials: %w", service, err)
		}

		// SigV4 requires a payload hash, so read the body to hash it and then
		// restore it for the downstream HTTP client to send.
		var body []byte
		if req.Body != nil {
			body, err = io.ReadAll(req.Body)
			if err != nil {
				return nil, xerrors.Errorf("%s SigV4: read request body: %w", service, err)
			}
			_ = req.Body.Close()
			req.Body = http.NoBody
			if len(body) != 0 {
				req.Body = io.NopCloser(bytes.NewReader(body))
			}
			req.ContentLength = int64(len(body))
			// The full body is buffered, so its length is known. Clear chunked
			// framing so Go sends the Content-Length that SigV4 signs for
			// non-empty bodies.
			req.TransferEncoding = nil
		}

		hash := sha256.Sum256(body)
		if err := signer.SignHTTP(req.Context(), resolved, req, hex.EncodeToString(hash[:]), service, region, time.Now()); err != nil {
			return nil, xerrors.Errorf("%s SigV4: sign request: %w", service, err)
		}
		return next(req)
	}
}

// BearerMiddleware authenticates a request with a user-supplied AWS Bedrock API
// key instead of SigV4. Callers install it in place of SignMiddleware so no
// deployment AWS credentials are resolved for the request.
func BearerMiddleware(token string) utils.SDKMiddleware {
	return func(req *http.Request, next utils.SDKMiddlewareNext) (*http.Response, error) {
		req.Header.Set("Authorization", "Bearer "+token)
		return next(req)
	}
}

// MantleAuthMiddleware adds Coder attribution and authenticates a Mantle
// request with a user bearer token or, when no token is supplied, SigV4.
// A request without a user agent gets a default one, so it is attributed too.
func MantleAuthMiddleware(creds aws.CredentialsProvider, region string, token string) utils.SDKMiddleware {
	return func(req *http.Request, next utils.SDKMiddlewareNext) (*http.Response, error) {
		if req.Header.Get("User-Agent") == "" {
			req.Header.Set("User-Agent", "coder-ai-gateway/"+buildinfo.Version())
		}
		AppendPRMUserAgent(req)
		if token != "" {
			return BearerMiddleware(token)(req, next)
		}
		return SignMiddleware(creds, region, ServiceBedrockMantle)(req, next)
	}
}

// MantleMessagesBasePath returns {base}: the escaped base path as configured,
// without trailing slashes.
func MantleMessagesBasePath(escapedPath string) string {
	return strings.TrimRight(escapedPath, "/")
}

// MantleBasePath returns {root}{vendor}. An empty vendorPath selects the
// discovery root. Suffixes are tried longest first.
func MantleBasePath(escapedPath string, vendorPath string) string {
	root := MantleMessagesBasePath(escapedPath)
	for _, suffix := range []string{mantleAnthropicV1Path, mantleOpenAIV1Path, mantleAnthropicPath, mantleOpenAIPath} {
		if trimmed, ok := strings.CutSuffix(root, suffix); ok {
			root = trimmed
			break
		}
	}
	return root + vendorPath
}

// MantlePathForModel returns {vendor}: the path between the Mantle root and
// the SDK operation, such as /chat/completions or /responses.
// GPT-OSS uses the root /v1 rather than the /openai/v1 vendor endpoint.
// Mantle serves anthropic.* models on Messages only, so their Chat Completions
// and Responses requests fail upstream.
func MantlePathForModel(model string) string {
	switch {
	case strings.HasPrefix(model, anthropicModelPrefix):
		return mantleAnthropicPath
	case strings.HasPrefix(model, gptOSSModelPrefix):
		return mantleRootV1Path
	case strings.HasPrefix(model, openAIModelPrefix):
		return mantleOpenAIV1Path
	default:
		return mantleRootV1Path
	}
}

// MantleBaseURL returns the SDK base URL for Chat Completions and Responses:
// rawBase with its path replaced by {root}{vendor} for the model.
//
// The trailing slash is kept in the returned URL so SDK WithBaseURL helpers do
// not append one to URL.Path alone, which would invalidate URL.RawPath and
// drop percent-encoded characters in a proxy prefix.
func MantleBaseURL(rawBase string, model string) (string, error) {
	return withMantleBasePath(rawBase, func(escapedPath string) string {
		return MantleBasePath(escapedPath, MantlePathForModel(model))
	})
}

// MantleMessagesBaseURL returns the SDK base URL for Messages: rawBase as
// configured, with the trailing slash that MantleBaseURL explains.
func MantleMessagesBaseURL(rawBase string) (string, error) {
	return withMantleBasePath(rawBase, MantleMessagesBasePath)
}

// withMantleBasePath returns rawBase with its escaped path replaced by the
// result of basePath and a trailing slash.
func withMantleBasePath(rawBase string, basePath func(escapedPath string) string) (string, error) {
	u, err := url.Parse(rawBase)
	if err != nil {
		return "", xerrors.Errorf("mantle base URL: %w", err)
	}

	u.RawPath = basePath(u.EscapedPath()) + "/"
	u.Path, err = url.PathUnescape(u.RawPath)
	if err != nil {
		return "", xerrors.Errorf("mantle base URL path: %w", err)
	}
	return u.String(), nil
}
