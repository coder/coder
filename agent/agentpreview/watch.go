package agentpreview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/go-chi/chi/v5"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	watchDebounce     = 150 * time.Millisecond
	watchMaxWait      = time.Second
	watchWriteTimeout = 10 * time.Second
	revisionBytes     = 8

	// maxWatchedDirs caps recursive directory watches per connection.
	// Subdirectories past this cap are skipped and reported via Truncated.
	maxWatchedDirs   = 256
	maxActiveWatches = 32
)

var skippedWatchDirs = map[string]struct{}{
	"node_modules": {},
	"__pycache__":  {},
	"vendor":       {},
	"target":       {},
}

func (api *API) handleWatch(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := appurl.PreviewID(chi.URLParam(r, "id"))

	api.mu.RLock()
	p, ok := api.previews[id]
	api.mu.RUnlock()
	if !ok {
		httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
			Message: errUnpublished.Error(),
		})
		return
	}

	if api.activeWatches.Add(1) > maxActiveWatches {
		api.activeWatches.Add(-1)
		httpapi.Write(ctx, rw, http.StatusServiceUnavailable, codersdk.Response{
			Message: "Too many active preview watchers on this workspace agent.",
		})
		return
	}
	defer api.activeWatches.Add(-1)

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		httpapi.InternalServerError(rw, fmt.Errorf("create fsnotify watcher (check fs.inotify.max_user_instances): %w", err))
		return
	}
	defer func() { _ = watcher.Close() }()

	if _, err := syncPreviewWatches(watcher, p); err != nil {
		httpapi.InternalServerError(rw, fmt.Errorf("watch preview path %q (check fs.inotify.max_user_watches): %w", p.dir, err))
		return
	}

	conn, err := websocket.Accept(rw, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionNoContextTakeover,
	})
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()

	logger := api.logger.With(slog.F("preview_id", id))
	readCtx := api.wsWatcher.Watch(conn.CloseRead(ctx), logger, conn)

	var last codersdk.AppPreviewWatchEvent
	flush := func(resync bool) bool {
		var syncErr bool
		if resync && p.file == "" {
			if _, err := syncPreviewWatches(watcher, p); err != nil {
				logger.Warn(readCtx, "resync preview watches failed", slog.Error(err))
				syncErr = true
			}
		}
		ev := p.fingerprint()
		ev.Truncated = ev.Truncated || syncErr
		if ev == last && last.Revision != "" {
			return true
		}
		last = ev
		writeCtx, cancel := context.WithTimeout(readCtx, watchWriteTimeout)
		defer cancel()
		return wsjson.Write(writeCtx, conn, ev) == nil
	}

	if !flush(false) {
		return
	}

	var debounce, maxWait <-chan time.Time
	armDebounce := func() {
		debounce = time.After(watchDebounce)
		if maxWait == nil {
			maxWait = time.After(watchMaxWait)
		}
	}

	for {
		select {
		case <-readCtx.Done():
			return

		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if !p.matchesEvent(event) {
				continue
			}
			armDebounce()

		case watchErr, ok := <-watcher.Errors:
			if !ok {
				return
			}
			logger.Warn(readCtx, "preview watcher error", slog.Error(watchErr))
			if errors.Is(watchErr, fsnotify.ErrEventOverflow) {
				armDebounce()
			}

		case <-debounce:
			debounce, maxWait = nil, nil
			if !flush(true) {
				return
			}

		case <-maxWait:
			debounce, maxWait = nil, nil
			if !flush(true) {
				return
			}
		}
	}
}

// fingerprint hashes served regular files' relative path, size, and mtime.
// Symlinked content and directories past maxWatchedDirs are not watched.
func (p preview) fingerprint() codersdk.AppPreviewWatchEvent {
	h := sha256.New()
	var truncated bool
	if p.file != "" {
		if info, err := os.Stat(p.path); err == nil && info.Mode().IsRegular() {
			_, _ = h.Write([]byte(statEntry(p.file, info)))
		}
	} else {
		var entries []string
		truncated, _ = p.walkWatched(func(_ string, rel string, d fs.DirEntry) error {
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			entries = append(entries, statEntry(rel, info))
			return nil
		})
		slices.Sort(entries)
		for _, entry := range entries {
			_, _ = h.Write([]byte(entry))
		}
	}
	return codersdk.AppPreviewWatchEvent{
		Revision:  hex.EncodeToString(h.Sum(nil)[:revisionBytes]),
		Truncated: truncated,
	}
}

func statEntry(rel string, info fs.FileInfo) string {
	return rel + "\x00" + strconv.FormatInt(info.Size(), 10) + "\x00" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "\n"
}

func syncPreviewWatches(w *fsnotify.Watcher, p preview) (bool, error) {
	if p.file != "" {
		return false, w.Add(p.dir)
	}
	// Watch the root's parent so `rm -rf dist && build` is detected and re-watched.
	if parentDir := filepath.Dir(p.dir); parentDir != p.dir {
		_ = w.Add(parentDir)
	}
	existing := make(map[string]struct{}, len(w.WatchList()))
	for _, watchedPath := range w.WatchList() {
		existing[filepath.Clean(watchedPath)] = struct{}{}
	}
	return p.walkWatched(func(path, _ string, d fs.DirEntry) error {
		if !d.IsDir() {
			return nil
		}
		if _, ok := existing[filepath.Clean(path)]; ok {
			return nil
		}
		if err := w.Add(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

func (p preview) walkWatched(fn func(path, rel string, d fs.DirEntry) error) (bool, error) {
	visitedDirs := 0
	truncated := false
	err := filepath.WalkDir(p.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if path != p.dir && !isWatchedDirName(d.Name()) {
				return filepath.SkipDir
			}
			if visitedDirs >= maxWatchedDirs {
				truncated = true
				return filepath.SkipDir
			}
			visitedDirs++
		} else if !isServedComponent(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(p.dir, path)
		if err != nil {
			return nil
		}
		return fn(path, filepath.ToSlash(rel), d)
	})
	return truncated, err
}

func (p preview) matchesEvent(ev fsnotify.Event) bool {
	if !ev.Has(fsnotify.Write | fsnotify.Create | fsnotify.Remove | fsnotify.Rename) {
		return false
	}
	clean := filepath.Clean(ev.Name)
	if p.file != "" {
		return clean == p.path
	}
	if clean == p.dir {
		return true
	}
	rel, err := filepath.Rel(p.dir, clean)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, part := range parts[:len(parts)-1] {
		if !isWatchedDirName(part) {
			return false
		}
	}
	return isServedComponent(parts[len(parts)-1])
}

func isWatchedDirName(name string) bool {
	_, skipped := skippedWatchDirs[name]
	return isServedComponent(name) && !skipped
}
