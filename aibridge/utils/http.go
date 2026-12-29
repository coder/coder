package utils

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/coder/v2/buildinfo"
)

// SDKMiddlewareNext calls the next middleware or the underlying transport.
type SDKMiddlewareNext = func(*http.Request) (*http.Response, error)

// SDKMiddleware is the HTTP middleware accepted by both the Anthropic and
// OpenAI SDKs' WithMiddleware options.
type SDKMiddleware = func(*http.Request, SDKMiddlewareNext) (*http.Response, error)

// DefaultUserAgent identifies the gateway on upstream requests whose client
// sent no user agent.
func DefaultUserAgent() string {
	return "coder-ai-gateway/" + buildinfo.Version()
}

// NewStreamingTransport returns an HTTP transport for long-lived provider
// responses. It intentionally omits both dial and response-header timeouts so
// slow connection establishment and first-token latency are not cut off here.
func NewStreamingTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// NewJSONErrorResponse builds an *http.Response with a JSON body
// and optional Retry-After header. Used to synthesize bridge-side
// error responses (e.g. key-pool exhaustion, marshaling
// fallbacks). Retry-After is set to whole seconds (rounded up)
// when retryAfter is positive, and omitted otherwise.
func NewJSONErrorResponse(status int, retryAfter time.Duration, body []byte) *http.Response {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	if retryAfter > 0 {
		h.Set("Retry-After", strconv.Itoa(int(math.Ceil(retryAfter.Seconds()))))
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode:    status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}
