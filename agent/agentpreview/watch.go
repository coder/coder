package agentpreview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/go-chi/chi/v5"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	watchDebounce     = 150 * time.Millisecond
	watchMaxWait      = 3 * time.Second
	watchMinInterval  = time.Second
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
		httpapi.InternalServerError(rw, xerrors.Errorf("create fsnotify watcher (check fs.inotify.max_user_instances): %w", err))
		return
	}
	defer func() { _ = watcher.Close() }()

	syncTruncated, err := syncPreviewWatches(watcher, p)
	if err != nil {
		httpapi.InternalServerError(rw, xerrors.Errorf("watch preview path %q: %w", p.dir, err))
		return
	}

	conn, err := websocket.Accept(rw, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionNoContextTakeover,
	})
	if err != nil {
		return
	}
	logger := api.logger.With(slog.F("preview_id", id))
	defer func() {
		if err := conn.CloseNow(); err != nil && !errors.Is(err, net.ErrClosed) {
			logger.Debug(ctx, "close preview watch websocket", slog.Error(err))
		}
	}()

	readCtx := api.wsWatcher.Watch(conn.CloseRead(ctx), logger, conn)

	var last codersdk.AppPreviewWatchEvent
	flush := func(resync bool) bool {
		if resync {
			truncated, err := syncPreviewWatches(watcher, p)
			if err != nil {
				logger.Warn(readCtx, "resync preview watches failed", slog.F("path", p.dir), slog.Error(err))
				syncTruncated = true
			} else {
				syncTruncated = truncated
			}
		}
		ev := p.fingerprint()
		ev.Truncated = ev.Truncated || syncTruncated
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

	// Each event pushes the flush back by watchDebounce, but never past
	// watchMaxWait after the first unflushed event nor sooner than
	// watchMinInterval after the previous flush.
	var flushAt <-chan time.Time
	var deadline, nextFlush time.Time
	needsResync := false
	arm := func(resync bool) {
		needsResync = needsResync || resync
		if deadline.IsZero() {
			deadline = time.Now().Add(watchMaxWait)
		}
		flushAt = time.After(max(time.Until(nextFlush), min(watchDebounce, time.Until(deadline))))
	}

	for {
		select {
		case <-readCtx.Done():
			return

		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if p.matchesEvent(event) {
				arm(event.Has(fsnotify.Create | fsnotify.Remove | fsnotify.Rename))
			}

		case watchErr, ok := <-watcher.Errors:
			if !ok {
				return
			}
			logger.Warn(readCtx, "preview watcher error", slog.Error(watchErr))
			if errors.Is(watchErr, fsnotify.ErrEventOverflow) {
				arm(true)
			}

		case <-flushAt:
			resync := needsResync
			flushAt, deadline, needsResync = nil, time.Time{}, false
			nextFlush = time.Now().Add(watchMinInterval)
			if !flush(resync) {
				return
			}
		}
	}
}

// fingerprint hashes served regular files' relative path, size, and mtime.
// Symlinked content, skipped dependency dirs (node_modules, __pycache__,
// vendor, target), and directories past maxWatchedDirs are not watched; skipped
// dirs and cap/resync failures set Truncated.
func (p preview) fingerprint() codersdk.AppPreviewWatchEvent {
	h := sha256.New()
	hashFile := func(rel string, info fs.FileInfo) {
		if info.Mode().IsRegular() {
			_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\n", rel, info.Size(), info.ModTime().UnixNano())
		}
	}
	var truncated bool
	if p.file != "" {
		if info, err := os.Stat(p.path); err == nil {
			hashFile(p.file, info)
		}
	} else {
		// WalkDir visits entries in lexical order, so the hash is stable.
		var err error
		truncated, err = p.walkWatched(func(_, rel string, d fs.DirEntry) error {
			if info, err := d.Info(); err == nil {
				hashFile(rel, info)
			}
			return nil
		})
		// A failed walk hashed only part of the tree.
		truncated = truncated || err != nil
	}
	return codersdk.AppPreviewWatchEvent{
		Revision:  hex.EncodeToString(h.Sum(nil)[:revisionBytes]),
		Truncated: truncated,
	}
}

func syncPreviewWatches(w *fsnotify.Watcher, p preview) (bool, error) {
	// Watch the nearest existing ancestor of p.dir so deleting/renaming p.dir
	// or any ancestor (`rm -rf build && build`) is detected and re-watched.
	for dir := filepath.Dir(p.dir); ; dir = filepath.Dir(dir) {
		if err := w.Add(dir); !errors.Is(err, fs.ErrNotExist) || dir == filepath.Dir(dir) {
			break
		}
	}
	if p.file != "" {
		if err := w.Add(p.dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return false, nil
	}
	return p.walkWatched(func(path, _ string, d fs.DirEntry) error {
		if !d.IsDir() {
			return nil
		}
		// Always call w.Add so renamed/recreated subdirectories rebind to the new inode.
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
			if path != p.dir && errors.Is(err, fs.ErrPermission) {
				truncated = true
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return err
		}
		if d.IsDir() {
			if path != p.dir {
				if !isServedComponent(d.Name()) {
					return filepath.SkipDir
				}
				if _, skipped := skippedWatchDirs[d.Name()]; skipped {
					truncated = true
					return filepath.SkipDir
				}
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
		if err := fn(path, filepath.ToSlash(rel), d); err != nil {
			if path != p.dir && errors.Is(err, fs.ErrPermission) {
				truncated = true
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return err
		}
		return nil
	})
	return truncated, err
}

// matchesEvent reports whether ev can change p's fingerprint or watches:
// p.dir or an ancestor, or a served entry in a watched dir (only served dirs
// are watched).
func (p preview) matchesEvent(ev fsnotify.Event) bool {
	if !ev.Has(fsnotify.Write | fsnotify.Create | fsnotify.Remove | fsnotify.Rename) {
		return false
	}
	name := filepath.Clean(ev.Name)
	if rel, err := filepath.Rel(name, p.dir); err == nil && filepath.IsLocal(rel) {
		return true
	}
	if p.file != "" {
		return name == p.path
	}
	rel, err := filepath.Rel(p.dir, name)
	return err == nil && filepath.IsLocal(rel) && isServedComponent(filepath.Base(name))
}
