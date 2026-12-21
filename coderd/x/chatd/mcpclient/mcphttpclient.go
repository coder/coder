package mcpclient

import (
	"net/http"

	"github.com/coder/safedial"
)

// JSON-response servers may not send headers until the tool finishes.
// Limit the wait for headers without capping long-lived SSE bodies.
const responseHeaderTimeout = toolCallTimeout

// NewHTTPClient builds an SSRF-guarded HTTP client for MCP traffic.
func NewHTTPClient(base *http.Client, opts ...safedial.Option) *http.Client {
	if base == nil {
		// safedial's nil default sets a timeout on the entire SSE stream.
		base = &http.Client{}
	}
	client := safedial.NewHTTPClient(base, opts...)
	if tr, ok := client.Transport.(*http.Transport); ok {
		tr.ResponseHeaderTimeout = responseHeaderTimeout
	}
	return client
}

func httpClientWithHeaders(base *http.Client, headers map[string]string) *http.Client {
	if base == nil || base.Transport == nil {
		base = NewHTTPClient(base)
	}
	client := *base
	client.CheckRedirect = safedial.CheckSameOriginRedirect
	if len(headers) == 0 {
		return &client
	}
	transport := base.Transport
	client.Transport = &headerRoundTripper{
		base:    transport,
		headers: headers,
	}
	return &client
}

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for k, v := range h.headers {
		clone.Header.Set(k, v)
	}
	return h.base.RoundTrip(clone)
}
