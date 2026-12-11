package codersdk

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
)

// AppPreviewSignInRequest names one preview of a workspace the caller owns, for
// the preview address and sign-in endpoints. The workspace is in the path.
type AppPreviewSignInRequest struct {
	AgentName string `json:"agent_name"`
	// PreviewSlug is the preview's app slug, such as "preview--0123abcd" or
	// "preview--8080".
	PreviewSlug string `json:"preview_slug"`
	// URLPath is the path and query the preview opens at. Empty opens the
	// root.
	URLPath string `json:"url_path,omitempty"`
	// RegionID picks the primary or a workspace proxy. Empty picks the
	// primary.
	RegionID uuid.UUID `json:"region_id,omitzero" format:"uuid"`
}

// AppPreviewSignInResponse is how the dashboard frames a preview.
type AppPreviewSignInResponse struct {
	// URL is the preview URL. From sign-in, it also carries a sign-in token
	// for the preview's host, valid for one minute, plus up to one minute of
	// clock leeway between coderd and the server that checks it.
	URL string `json:"url"`
	// Origin is the preview's origin. Clients should allow their frame to
	// load only this origin.
	Origin string `json:"origin"`
	// Sandbox is the iframe sandbox to frame the preview with.
	Sandbox string `json:"sandbox"`
	// Watchable reports whether the preview is a file or directory preview that
	// can be watched via the app-previews/watch endpoint.
	Watchable bool `json:"watchable,omitempty"`
}

// PreviewWatchUnavailableCloseCode is the WebSocket close status code sent by
// coderd when a file preview is unpublished or the workspace agent does not
// support watching. Clients should not reconnect after receiving this code.
const PreviewWatchUnavailableCloseCode = 4004

// AppPreviewWatchEvent is sent over the preview watch WebSocket on connect
// and whenever the published preview's on-disk revision changes.
type AppPreviewWatchEvent struct {
	// Revision is an opaque fingerprint of the preview's served files. Compare
	// only for equality; it is not ordered.
	Revision string `json:"revision"`
	// Truncated is true when some served subdirectories are not watched
	// (because they are excluded dependency dirs, exceed the watcher's
	// directory limit, or failed to re-watch).
	Truncated bool `json:"truncated,omitempty"`
}

// AppPreviewAddress returns where a preview loads, without signing in.
func (c *ExperimentalClient) AppPreviewAddress(ctx context.Context, workspaceID uuid.UUID, req AppPreviewSignInRequest) (AppPreviewSignInResponse, error) {
	return c.previewFrame(ctx, fmt.Sprintf("/api/experimental/workspaces/%s/app-previews/address", workspaceID), req)
}

// AppPreviewSignIn returns a URL that signs the browser in to a preview.
func (c *ExperimentalClient) AppPreviewSignIn(ctx context.Context, workspaceID uuid.UUID, req AppPreviewSignInRequest) (AppPreviewSignInResponse, error) {
	return c.previewFrame(ctx, fmt.Sprintf("/api/experimental/workspaces/%s/app-previews/sign-in", workspaceID), req)
}

func (c *ExperimentalClient) previewFrame(ctx context.Context, path string, req AppPreviewSignInRequest) (AppPreviewSignInResponse, error) {
	res, err := c.Request(ctx, http.MethodPost, path, req)
	if err != nil {
		return AppPreviewSignInResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AppPreviewSignInResponse{}, ReadBodyAsError(res)
	}
	var resp AppPreviewSignInResponse
	return resp, ReadBodyAsJSON(res, &resp)
}
