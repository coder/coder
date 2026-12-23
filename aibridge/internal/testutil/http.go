package testutil

import (
	"net/http"
	"testing"
)

// NewHTTPClient returns a client with its own connection pool so that closing
// an unrelated httptest.Server cannot interrupt this test's requests.
func NewHTTPClient(t testing.TB) *http.Client {
	t.Helper()

	var transport *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = dt.Clone()
	} else {
		transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}
