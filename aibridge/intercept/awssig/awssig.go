// Package awssig holds the shared AWS SigV4 signing and Bedrock Mantle
// routing helpers used by both the anthropic-go and openai-go interceptors.
// It depends only on stdlib and the AWS SDK so it can be imported from either
// SDK-specific interceptor package without pulling in the other SDK.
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
)

// ServiceBedrockMantle is the AWS SigV4 service name for Bedrock Mantle.
const ServiceBedrockMantle = "bedrock-mantle"

// PRMUserAgent is Coder's AWS Partner Revenue Measurement (PRM) attribution
// marker for outbound Bedrock requests. It is appended to the User-Agent
// header so AWS can recognize the traffic as Coder-associated Bedrock usage.
//
// It is Bedrock-specific: only the Bedrock option builders apply it. Other
// AWS-signed endpoints must not send it without their own attribution
// agreement.
const PRMUserAgent = "sdk-ua-app-id/APN_1.1%2Fpc_cdfmjwn8i6u8l9fwz8h82e4w3%24"

// MantleConfig carries only what the OpenAI-shaped interceptors need to reach
// Bedrock Mantle: the signing region and credentials, and the base URL that
// BaseURLForModel rewrites per model. It deliberately excludes the InvokeModel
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

// Middleware is an stdlib HTTP middleware. It is an alias so values can be
// passed directly to the SDK-specific option.WithMiddleware adapters.
type Middleware = func(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error)

// CredentialTimeout bounds credential retrieval (for example STS or IMDS) for
// a signed request without imposing a deadline on the response.
const CredentialTimeout = 30 * time.Second

// RoundTrip sends req through mw to inner, for transports that authenticate
// with a Middleware. mw receives a clone, so auth headers stay private to the
// attempt and retries are authenticated again. The request body is closed when
// mw fails before forwarding, as the http.RoundTripper contract requires.
func RoundTrip(inner http.RoundTripper, req *http.Request, mw Middleware) (*http.Response, error) {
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

// SignMiddleware returns an stdlib HTTP middleware that SigV4-signs the request
// for the named AWS service. It reads and restores the body for hashing, then
// signs with the given credentials and region. Callers wrap it in their
// SDK-specific option.WithMiddleware adapter.
//
// Credential retrieval is limited to CredentialTimeout, so callers do not
// bound it themselves. The limit does not apply to the upstream response.
//
// The caller is responsible for service-specific headers and user-agent
// attribution.
func SignMiddleware(creds aws.CredentialsProvider, region, service string) Middleware {
	signer := v4.NewSigner()
	return func(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
		ctx, cancel := context.WithTimeout(req.Context(), CredentialTimeout)
		resolved, err := creds.Retrieve(ctx)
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
func BearerMiddleware(token string) Middleware {
	return func(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
		req.Header.Set("Authorization", "Bearer "+token)
		return next(req)
	}
}

// MantleAuthMiddleware adds Coder attribution and authenticates a Mantle
// request with a user bearer token or, when no token is supplied, SigV4.
func MantleAuthMiddleware(creds aws.CredentialsProvider, region, token string) Middleware {
	//nolint:bodyclose // The response is returned to the caller, which closes it.
	auth := BearerMiddleware(token)
	if token == "" {
		//nolint:bodyclose // The response is returned to the caller, which closes it.
		auth = SignMiddleware(creds, region, ServiceBedrockMantle)
	}
	return func(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
		AppendPRMUserAgent(req)
		return auth(req, next)
	}
}

// TrimMantleSegments removes a trailing vendor suffix from an escaped URL
// path, leaving the Mantle root path. Suffixes are tried longest first.
func TrimMantleSegments(escapedPath string) string {
	escapedPath = strings.TrimSuffix(escapedPath, "/")
	for _, suffix := range []string{"/anthropic/v1", "/openai/v1", "/anthropic", "/openai"} {
		if trimmed, ok := strings.CutSuffix(escapedPath, suffix); ok {
			return trimmed
		}
	}
	return escapedPath
}

// BaseURLForModel resolves the upstream Mantle base URL for a given model. It
// trims the vendor path segment from rawBase, then appends the one the model
// requires: "anthropic." models use /anthropic, "openai." models use
// /openai/v1, and anything else (third-party) uses /v1 so the SDK's
// /chat/completions route hits the root /v1/chat/completions endpoint.
func BaseURLForModel(rawBase, model string) (string, error) {
	u, err := url.Parse(rawBase)
	if err != nil {
		return "", xerrors.Errorf("mantle base URL: %w", err)
	}

	suffix := "/v1" // Third-party models use the root /v1 path segment.
	switch {
	case strings.HasPrefix(model, "anthropic."):
		suffix = "/anthropic"
	case strings.HasPrefix(model, "openai."):
		suffix = "/openai/v1"
	}

	u.RawPath = TrimMantleSegments(u.EscapedPath()) + suffix
	u.Path, err = url.PathUnescape(u.RawPath)
	if err != nil {
		return "", xerrors.Errorf("mantle base URL path: %w", err)
	}
	return u.String(), nil
}
