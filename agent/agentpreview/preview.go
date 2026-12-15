package agentpreview

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpmw/loggermw"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

// windowsUnsafeNameChars are characters that let a requested name reach
// another file on Windows: a backslash is a path separator, and a tilde
// appears in short names such as HIDDEN~1 for .hidden. os.Root already
// refuses a colon, which would name an alternate data stream.
const windowsUnsafeNameChars = `\~`

// unpublishedPage answers a preview ID that this agent process has not
// published. Publications live in memory, so a saved preview shows this page
// after the agent restarts.
const unpublishedPage = `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Preview unavailable</title></head>
<body><p>This preview is no longer available because the workspace agent restarted. Ask the agent to open it again.</p></body>
</html>
`

var (
	errUnpublished   = xerrors.New("no preview is published with this ID")
	errIsDirectory   = xerrors.New("previews serve files, not directories")
	errNotRegular    = xerrors.New("previews serve only regular files")
	errNameNotServed = xerrors.New("previews do not serve path elements that are empty, start with a dot, or on Windows contain any of " + windowsUnsafeNameChars)
)

// preview is a published path. A directory preview has file == "" and dir
// set to the directory; a file preview has dir set to the file's parent.
type preview struct {
	path string
	dir  string
	file string
}

func (api *API) publish(name string) (workspacesdk.OpenPreviewResponse, int, error) {
	if !filepath.IsAbs(name) {
		return workspacesdk.OpenPreviewResponse{}, http.StatusBadRequest, xerrors.Errorf("preview path %q must be absolute", name)
	}
	cleaned := filepath.Clean(name)
	info, err := os.Stat(cleaned)
	if err != nil {
		return workspacesdk.OpenPreviewResponse{}, http.StatusBadRequest, err
	}

	p := preview{path: cleaned, dir: cleaned}
	if !info.IsDir() {
		if !strings.EqualFold(filepath.Ext(cleaned), ".html") {
			return workspacesdk.OpenPreviewResponse{}, http.StatusBadRequest, xerrors.New("preview requires an .html file or a directory with index.html")
		}
		p.dir, p.file = filepath.Dir(cleaned), filepath.Base(cleaned)
	}

	first := p.file
	if first == "" {
		first = "index.html"
	}
	f, err := openServed(p.dir, first)
	switch {
	case p.file == "" && errors.Is(err, fs.ErrNotExist):
		err = xerrors.Errorf("directory %s has no index.html; a directory preview needs index.html at its root", p.dir)
	case errors.Is(err, errIsDirectory):
		err = xerrors.Errorf("%s in %s is a directory, not a file", first, p.dir)
	case errors.Is(err, errNotRegular):
		err = xerrors.Errorf("%s in %s is not a regular file", first, p.dir)
	}
	if err != nil {
		return workspacesdk.OpenPreviewResponse{}, http.StatusBadRequest, err
	}
	_ = f.Close()

	id := p.id()
	api.mu.Lock()
	defer api.mu.Unlock()
	if existing, ok := api.previews[id]; ok && !existing.samePath(p) {
		return workspacesdk.OpenPreviewResponse{}, http.StatusConflict, xerrors.Errorf("preview ID %s is already used by %s; rename or move one of the two paths and publish again", id, existing.path)
	}
	if w := api.watches[id]; w != nil && api.previews[id] != p {
		w.close()
		delete(api.watches, id)
	}
	api.previews[id] = p

	return workspacesdk.OpenPreviewResponse{ID: id, Path: p.path, File: p.file != ""}, http.StatusOK, nil
}

func (api *API) handleServe(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	rw.Header().Set("Cache-Control", "no-store")

	// Take the file path from the decoded URL path, because chi route
	// parameters keep the request's percent-encoding.
	id := chi.URLParam(r, "id")
	_, name, _ := strings.Cut(r.URL.Path, "/"+id+"/")

	f, served, err := api.open(appurl.PreviewID(id), name)
	if err != nil {
		if errors.Is(err, errIsDirectory) && name != "" && !strings.HasSuffix(name, "/") {
			redirectToDirectory(rw, r)
			return
		}
		requestLogger := loggermw.RequestLoggerFromContext(r.Context())
		if requestLogger != nil {
			requestLogger.WithFields(slog.Error(err))
		}
		if errors.Is(err, errUnpublished) {
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			rw.WriteHeader(http.StatusNotFound)
			if _, err := io.WriteString(rw, unpublishedPage); err != nil && requestLogger != nil {
				requestLogger.WithFields(slog.Error(err))
			}
			return
		}
		http.NotFound(rw, r)
		return
	}
	defer f.Close()

	http.ServeContent(rw, r, served, time.Time{}, f)
}

// redirectToDirectory redirects a request for a directory that has no
// trailing slash, such as docs, to docs/, so that relative links in its
// index.html resolve inside the directory. The
// Location is relative, because the agent sees its own API path rather than
// the preview host's, and keeps the request's escaping of the last segment.
func redirectToDirectory(rw http.ResponseWriter, r *http.Request) {
	location := path.Base(r.URL.EscapedPath()) + "/"
	if strings.Contains(location, ":") {
		// A colon before the first slash would read as a URL scheme.
		location = "./" + location
	}
	if r.URL.RawQuery != "" {
		location += "?" + r.URL.RawQuery
	}
	rw.Header().Set("Location", location)
	rw.WriteHeader(http.StatusMovedPermanently)
}

func (api *API) open(id appurl.PreviewID, name string) (*os.File, string, error) {
	api.mu.RLock()
	p, ok := api.previews[id]
	api.mu.RUnlock()
	if !ok {
		return nil, "", errUnpublished
	}

	name, err := p.servedName(name)
	if err != nil {
		return nil, "", err
	}
	f, err := openServed(p.dir, name)
	return f, name, err
}

// id is the preview ID of p's path.
func (p preview) id() appurl.PreviewID {
	return appurl.NewPreviewID(p.path)
}

// samePath reports whether p and other publish the same path. Republishing a
// path keeps its ID, even when the path changed between a file and a
// directory.
func (p preview) samePath(other preview) bool {
	return p.path == other.path
}

func (p preview) servedName(name string) (string, error) {
	if p.file != "" {
		if name != "" {
			return "", fs.ErrNotExist
		}
		return p.file, nil
	}

	if name == "" || strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	if !fs.ValidPath(name) {
		return "", errNameNotServed
	}
	for component := range strings.SplitSeq(name, "/") {
		if !isServedComponent(component) {
			return "", errNameNotServed
		}
	}
	return name, nil
}

func isServedComponent(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(name, windowsUnsafeNameChars) {
		return false
	}
	return true
}

// openServed opens the regular file name inside dir. os.Root keeps name, and
// every symlink or junction it passes through, inside dir. The checks run on
// the opened file, so they describe the file that is served.
func openServed(dir, name string) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	// O_NONBLOCK keeps a FIFO from blocking the open until a writer opens it.
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	switch {
	case err != nil:
	case info.IsDir():
		err = errIsDirectory
	case !info.Mode().IsRegular():
		err = errNotRegular
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
