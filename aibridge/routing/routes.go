// Package routing provides shared provider routing for AI Gateway handlers.
package routing

import (
	"fmt"
	"net/http"
	"strings"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/headers"
)

// ErrorCodeProviderDisabled is the code written in the response
// body when a request targets a configured-but-disabled provider.
// Paired with HTTP 503.
const ErrorCodeProviderDisabled = "provider_disabled"

// NewProviderMux returns a mux with a fallback for unsupported routes.
func NewProviderMux(logger slog.Logger) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/", RouteNotSupported(logger))
	return mux
}

// RouteNotSupported answers a request that matches no provider route.
func RouteNotSupported(logger slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger.Debug(r.Context(), "route not supported", slog.F("path", r.URL.Path), slog.F("method", r.Method))
		http.Error(w, fmt.Sprintf("route not supported: %s %s", r.Method, r.URL.Path), http.StatusNotFound)
	})
}

// HandleWebSocketUpgrade lets a bridged route that is limited to one method
// still answer a WebSocket handshake, which is a GET request. The bridged
// handler rejects the handshake with 501, which tells clients to use HTTP.
// A 404 from the fallback does not. Every other GET goes to unsupported.
//
// pattern is the route's [http.ServeMux] pattern. A pattern that already
// matches GET is left alone.
func HandleWebSocketUpgrade(mux *http.ServeMux, pattern string, bridged http.Handler, unsupported http.Handler) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok || method == http.MethodGet {
		return
	}
	mux.HandleFunc(http.MethodGet+" "+path, func(w http.ResponseWriter, r *http.Request) {
		if headers.IsWebSocketUpgrade(r) {
			bridged.ServeHTTP(w, r)
			return
		}
		unsupported.ServeHTTP(w, r)
	})
}

// RegisterDisabledProvider serves 503 for all paths under name, including
// paths outside the provider's normal /v1 subtree.
func RegisterDisabledProvider(mux *http.ServeMux, name string, logger slog.Logger) {
	mux.HandleFunc(fmt.Sprintf("/%s/", name), func(w http.ResponseWriter, r *http.Request) {
		logger.Debug(r.Context(), "refusing request for disabled ai provider",
			slog.F("provider", name),
			slog.F("path", r.URL.Path),
			slog.F("method", r.Method),
		)
		http.Error(w, fmt.Sprintf("%s: AI provider %q is disabled", ErrorCodeProviderDisabled, name), http.StatusServiceUnavailable)
	})
}
