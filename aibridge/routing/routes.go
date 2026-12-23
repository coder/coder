// Package routing provides shared provider routing for AI Gateway handlers.
package routing

import (
	"fmt"
	"net/http"

	"cdr.dev/slog/v3"
)

// ErrorCodeProviderDisabled is the code written in the response
// body when a request targets a configured-but-disabled provider.
// Paired with HTTP 503.
const ErrorCodeProviderDisabled = "provider_disabled"

// NewProviderMux returns a mux with a fallback for unsupported routes.
func NewProviderMux(logger slog.Logger) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		logger.Debug(r.Context(), "route not supported", slog.F("path", r.URL.Path), slog.F("method", r.Method))
		http.Error(w, fmt.Sprintf("route not supported: %s %s", r.Method, r.URL.Path), http.StatusNotFound)
	})
	return mux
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
