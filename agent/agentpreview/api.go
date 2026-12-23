package agentpreview

import (
	"net/http"
	"sync"

	"github.com/go-chi/chi/v5"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/quartz"
)

// API publishes workspace files as previews and serves them.
type API struct {
	mu        sync.RWMutex
	previews  map[appurl.PreviewID]preview
	logger    slog.Logger
	wsWatcher *httpapi.WSWatcher
	watches   map[appurl.PreviewID]*previewWatch
}

// NewAPI creates a preview API handler.
func NewAPI(logger ...slog.Logger) *API {
	log := slog.Make()
	if len(logger) > 0 {
		log = logger[0]
	}
	return &API{
		previews:  make(map[appurl.PreviewID]preview),
		watches:   make(map[appurl.PreviewID]*previewWatch),
		logger:    log,
		wsWatcher: httpapi.NewWSWatcher(quartz.NewReal(), nil),
	}
}

// Close stops all preview watchers, including those without subscribers.
func (api *API) Close() {
	api.mu.Lock()
	defer api.mu.Unlock()
	for _, w := range api.watches {
		w.close()
	}
	api.watches = nil
}

// Routes returns the handler that publishes previews and serves them under
// /{id}/.
func (api *API) Routes() http.Handler {
	r := chi.NewRouter()
	r.Post("/", api.handlePublish)
	r.Get("/watch/{id}", api.handleWatch)
	r.Get("/{id}/*", api.handleServe)
	r.Head("/{id}/*", api.handleServe)
	return r
}

func (api *API) handlePublish(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req workspacesdk.OpenPreviewRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	published, status, err := api.publish(req.Path)
	if err != nil {
		httpapi.Write(ctx, rw, status, codersdk.Response{
			Message: "Could not open preview.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, status, published)
}
