package agentpreview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/go-chi/chi/v5"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw/loggermw"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/websocket"
)

const (
	// watchDebounce coalesces rapid filesystem events (e.g. build tools or
	// atomic write-and-rename saves) into a single revision check.
	watchDebounce = 150 * time.Millisecond

	// maxWatchedDirs caps recursive directory watches so previewing a large
	// tree cannot exhaust Linux inotify watch limits.
	maxWatchedDirs = 256
)

// WatchEvent is sent over the preview watch WebSocket on connect and whenever
// the preview's on-disk revision changes.
type WatchEvent = codersdk.AppPreviewWatchEvent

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

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	defer func() { _ = watcher.Close() }()

	if err := addPreviewWatches(watcher, p); err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	conn, err := websocket.Accept(rw, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionNoContextTakeover,
	})
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()

	// CloseRead handles control frames (pings/pongs/close) and cancels
	// readCtx as soon as the peer closes the connection.
	readCtx := conn.CloseRead(ctx)

	sendRevision := func(revision string) error {
		payload, err := json.Marshal(WatchEvent{Revision: revision})
		if err != nil {
			return err
		}
		writeCtx, cancel := context.WithTimeout(readCtx, 10*time.Second)
		defer cancel()
		return conn.Write(writeCtx, websocket.MessageText, payload)
	}

	lastRevision := p.fingerprint()
	if err := sendRevision(lastRevision); err != nil {
		return
	}

	logger := loggermw.RequestLoggerFromContext(ctx)
	var debounce <-chan time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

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
			if p.file == "" && event.Has(fsnotify.Create) {
				p.maybeWatchNewDir(watcher, event.Name)
			}
			if timer == nil {
				timer = time.NewTimer(watchDebounce)
			} else {
				timer.Reset(watchDebounce)
			}
			debounce = timer.C

		case watchErr, ok := <-watcher.Errors:
			if !ok {
				return
			}
			if logger != nil {
				logger.WithFields(slog.Error(watchErr))
			}

		case <-debounce:
			debounce = nil
			rev := p.fingerprint()
			if rev == lastRevision {
				continue
			}
			lastRevision = rev
			if err := sendRevision(rev); err != nil {
				return
			}
		}
	}
}

// fingerprint returns a short hex digest of the served file(s)' relative path,
// size, and modification time.
func (p preview) fingerprint() string {
	h := sha256.New()
	if p.file != "" {
		if info, err := os.Stat(p.path); err == nil && info.Mode().IsRegular() {
			_, _ = h.Write([]byte(statEntry(p.file, info)))
		}
		return hex.EncodeToString(h.Sum(nil)[:8])
	}

	var entries []string
	_ = p.walkWatched(func(_ string, rel string, d fs.DirEntry) error {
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
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func statEntry(rel string, info fs.FileInfo) string {
	return rel + "\x00" + strconv.FormatInt(info.Size(), 10) + "\x00" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "\n"
}

func addPreviewWatches(w *fsnotify.Watcher, p preview) error {
	// Single-file previews watch the parent directory so atomic saves
	// (write temp file + rename over target) are caught reliably.
	if p.file != "" {
		return w.Add(p.dir)
	}
	return p.walkWatched(func(path, _ string, d fs.DirEntry) error {
		if !d.IsDir() {
			return nil
		}
		if err := w.Add(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

// walkWatched walks p.dir, skipping hidden/unsafe entries and capping visited
// directories at maxWatchedDirs.
func (p preview) walkWatched(fn func(path, rel string, d fs.DirEntry) error) error {
	visitedDirs := 0
	return filepath.WalkDir(p.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if path != p.dir && !isWatchedPathComponent(d.Name()) {
				return filepath.SkipDir
			}
			if visitedDirs >= maxWatchedDirs {
				return filepath.SkipDir
			}
			visitedDirs++
		} else if !isWatchedPathComponent(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(p.dir, path)
		if err != nil {
			return nil
		}
		return fn(path, filepath.ToSlash(rel), d)
	})
}

func (p preview) maybeWatchNewDir(w *fsnotify.Watcher, name string) {
	if len(w.WatchList()) >= maxWatchedDirs || !p.isWatchedRelPath(name) {
		return
	}
	info, err := os.Stat(name)
	if err != nil || !info.IsDir() {
		return
	}
	_ = w.Add(name)
}

func (p preview) matchesEvent(ev fsnotify.Event) bool {
	if !ev.Has(fsnotify.Write | fsnotify.Create | fsnotify.Remove | fsnotify.Rename) {
		return false
	}
	if p.file != "" {
		return filepath.Clean(ev.Name) == p.path
	}
	return p.isWatchedRelPath(ev.Name)
}

func (p preview) isWatchedRelPath(name string) bool {
	rel, err := filepath.Rel(p.dir, filepath.Clean(name))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if !isWatchedPathComponent(part) {
			return false
		}
	}
	return true
}

func isWatchedPathComponent(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(name, windowsUnsafeNameChars) {
		return false
	}
	return true
}
