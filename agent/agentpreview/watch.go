package agentpreview

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/go-chi/chi/v5"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	watchDebounce     = 150 * time.Millisecond
	watchMaxWait      = 3 * time.Second
	watchMinInterval  = time.Second
	watchWriteTimeout = 10 * time.Second

	// Each preview also watches one ancestor to detect rebuilds.
	maxWatchedDirs   = 256
	maxActiveWatches = 32
)

var errWatchLimit = xerrors.New("Too many active preview watchers on this workspace agent.")

var skippedWatchDirs = map[string]struct{}{
	"node_modules": {},
	"__pycache__":  {},
	"vendor":       {},
	"target":       {},
}

type previewWatch struct {
	// Protected by api.mu.
	subscribers int
	idleSince   time.Time

	clock quartz.Clock
	stop  chan struct{}
	done  chan struct{}
	err   error // Set before done closes.

	mu      sync.Mutex
	event   codersdk.AppPreviewWatchEvent
	changed chan struct{}
}

func (w *previewWatch) close() {
	close(w.stop)
	<-w.done
}

type subscription struct {
	api      *API
	id       appurl.PreviewID
	watch    *previewWatch
	revision string
}

func (api *API) subscribe(ctx context.Context, id appurl.PreviewID, logger slog.Logger) (*subscription, error) {
	w, err := api.acquireWatch(id, logger)
	if err != nil {
		return nil, err
	}
	sub := &subscription{api: api, id: id, watch: w}
	// Check registration before upgrading. Next reads the latest revision.
	if _, err := w.next(ctx, ""); err != nil {
		sub.Close()
		return nil, err
	}
	return sub, nil
}

func (s *subscription) Close() {
	s.api.mu.Lock()
	defer s.api.mu.Unlock()
	w := s.watch
	w.subscribers--
	if w.subscribers != 0 {
		return
	}
	w.idleSince = time.Now()
	// Open descendant handles prevent Windows builds from renaming directories.
	if runtime.GOOS == "windows" && s.api.watches[s.id] == w {
		w.close()
		delete(s.api.watches, s.id)
	}
}

func (s *subscription) Next(ctx context.Context) (codersdk.AppPreviewWatchEvent, error) {
	event, err := s.watch.next(ctx, s.revision)
	if err == nil {
		s.revision = event.Revision
	}
	return event, err
}

func (w *previewWatch) next(ctx context.Context, previous string) (codersdk.AppPreviewWatchEvent, error) {
	for {
		w.mu.Lock()
		event, changed := w.event, w.changed
		w.mu.Unlock()
		if event.Revision != previous {
			return event, nil
		}
		select {
		case <-ctx.Done():
			return codersdk.AppPreviewWatchEvent{}, ctx.Err()
		case <-w.done:
			return codersdk.AppPreviewWatchEvent{}, w.err
		case <-changed:
		}
	}
}

func (api *API) acquireWatch(id appurl.PreviewID, logger slog.Logger) (*previewWatch, error) {
	api.mu.Lock()
	defer api.mu.Unlock()
	p, ok := api.previews[id]
	if !ok {
		return nil, errUnpublished
	}
	if api.watches == nil {
		return nil, net.ErrClosed
	}
	if w := api.watches[id]; w != nil {
		select {
		case <-w.done:
			delete(api.watches, id)
		default:
			w.subscribers++
			return w, nil
		}
	}
	if len(api.watches) >= maxActiveWatches {
		var oldest *previewWatch
		var evict appurl.PreviewID
		for key, w := range api.watches {
			if w.subscribers == 0 && (oldest == nil || w.idleSince.Before(oldest.idleSince)) {
				oldest, evict = w, key
			}
		}
		if oldest == nil {
			return nil, errWatchLimit
		}
		oldest.close()
		delete(api.watches, evict)
	}
	w := &previewWatch{
		subscribers: 1,
		clock:       quartz.NewReal(),
		stop:        make(chan struct{}),
		done:        make(chan struct{}),
		changed:     make(chan struct{}),
	}
	api.watches[id] = w
	go func() {
		defer close(w.done)
		w.err = w.run(p, logger)
	}()
	return w, nil
}

func (api *API) handleWatch(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := appurl.PreviewID(chi.URLParam(r, "id"))
	logger := api.logger.With(slog.F("preview_id", id))
	sub, err := api.subscribe(ctx, id, logger)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, errUnpublished):
			httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{Message: err.Error()})
		case errors.Is(err, errWatchLimit), errors.Is(err, net.ErrClosed):
			httpapi.Write(ctx, rw, http.StatusServiceUnavailable, codersdk.Response{Message: err.Error()})
		default:
			httpapi.InternalServerError(rw, err)
		}
		return
	}
	defer sub.Close()

	conn, err := websocket.Accept(rw, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionNoContextTakeover,
	})
	if err != nil {
		return
	}
	defer func() {
		if err := conn.CloseNow(); err != nil && !errors.Is(err, net.ErrClosed) {
			logger.Debug(ctx, "close preview watch websocket", slog.Error(err))
		}
	}()
	readCtx := api.wsWatcher.Watch(conn.CloseRead(ctx), logger, conn)
	for {
		event, err := sub.Next(readCtx)
		if err != nil {
			return
		}
		writeCtx, cancel := context.WithTimeout(readCtx, watchWriteTimeout)
		err = wsjson.Write(writeCtx, conn, event)
		cancel()
		if err != nil {
			return
		}
	}
}

func (w *previewWatch) run(p preview, logger slog.Logger) error {
	for {
		watcher, err := fsnotify.NewWatcher()
		if err != nil {
			return xerrors.Errorf("create fsnotify watcher (check fs.inotify.max_user_instances): %w", err)
		}
		err = w.watchTree(p, watcher, logger)
		_ = watcher.Close()
		if err != nil {
			if w.event.Revision != "" {
				logger.Warn(context.Background(), "resync preview watches failed", slog.F("path", p.dir), slog.Error(err))
			}
			return xerrors.Errorf("watch preview path %q: %w", p.dir, err)
		}
		select {
		case <-w.stop:
			return net.ErrClosed
		default:
		}
	}
}

// publish broadcasts a new revision and updates the pending change schedule.
func (w *previewWatch) publish(truncated bool, pending *pendingChange) {
	w.mu.Lock()
	initial := w.event.Revision == ""
	w.event = codersdk.AppPreviewWatchEvent{Revision: rand.Text(), Truncated: truncated}
	close(w.changed)
	w.changed = make(chan struct{})
	w.mu.Unlock()

	// Skip the interval on a previewWatch's first revision so its first
	// change only waits for watchDebounce. Starting the interval at
	// publication also limits how often we walk the tree.
	if !initial {
		pending.earliest = pending.clock.Now().Add(watchMinInterval)
	}

	// A revision covers pending writes, but a changed tree still needs a resync.
	if pending.needsResync {
		pending.add(true)
	} else {
		pending.deadline = time.Time{}
		pending.flushAt = nil
	}
}

type pendingChange struct {
	clock       quartz.Clock
	earliest    time.Time
	deadline    time.Time
	flushAt     <-chan time.Time
	needsResync bool
}

func (c *pendingChange) add(resync bool) {
	c.needsResync = c.needsResync || resync
	if c.deadline.IsZero() {
		c.deadline = c.clock.Now().Add(watchMaxWait)
	}
	delay := min(watchDebounce, c.clock.Until(c.deadline))
	c.flushAt = c.clock.NewTimer(max(c.clock.Until(c.earliest), delay), "agentpreview", "flush").C
}

func resolveWatchRoot(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if runtime.GOOS != "windows" || !errors.Is(err, syscall.ENOTDIR) {
		return resolved, err
	}

	// Windows volume mounts can look like non-directories to EvalSymlinks.
	// Follow just the final links, using the same hop limit as EvalSymlinks.
	for range 255 {
		target, linkErr := os.Readlink(dir)
		if linkErr != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(dir), target)
		}
		if info, statErr := os.Lstat(target); statErr == nil && info.IsDir() {
			return target, nil
		}
		dir = target
	}
	return "", err
}

func (w *previewWatch) watchTree(p preview, watcher *fsnotify.Watcher, logger slog.Logger) error {
	// kqueue can register a symlink as a file when watching its parent.
	resolved, err := resolveWatchRoot(p.dir)
	root := resolved
	if err != nil {
		// A dangling link needs a retry. Ordinary directories can be watched as given.
		if info, statErr := os.Lstat(p.dir); statErr == nil && info.Mode()&fs.ModeSymlink != 0 {
			return err
		}
		root = p.dir
	}
	// On Windows, Add waits for the same goroutine that delivers events.
	var truncated bool
	registered := make(chan error, 1)
	go func() {
		var err error
		truncated, err = syncPreviewWatches(watcher, p, root)
		registered <- err
	}()

	rootChanged := func() bool {
		target, err := resolveWatchRoot(p.dir)
		if err != nil {
			return resolved != ""
		}
		return target != resolved
	}
	var checkLink <-chan time.Time
	pending := pendingChange{clock: w.clock}
	for {
		stop, flush := w.stop, pending.flushAt
		if registered != nil {
			// Drain events until registration finishes before closing or rebuilding.
			stop, flush = nil, nil
		}
		select {
		case <-stop:
			return nil
		case err := <-registered:
			if err != nil {
				return err
			}
			registered = nil
			// A link can change between resolving the root and installing watches.
			if rootChanged() {
				return nil
			}
			// kqueue and indirect symlink chains can miss link replacement events.
			if resolved != p.dir {
				checkLink = w.clock.NewTimer(watchMinInterval, "agentpreview", "check_link").C
			}
			w.publish(truncated, &pending)
		case <-checkLink:
			if rootChanged() {
				pending.add(true)
			} else {
				checkLink = w.clock.NewTimer(watchMinInterval, "agentpreview", "check_link").C
			}
		case event, ok := <-watcher.Events:
			if !ok {
				return net.ErrClosed
			}
			if p.matchesEvent(event, root) {
				pending.add(event.Has(fsnotify.Create | fsnotify.Remove | fsnotify.Rename))
			}
		case watchErr, ok := <-watcher.Errors:
			if !ok {
				return net.ErrClosed
			}
			logger.Warn(context.Background(), "preview watcher error", slog.Error(watchErr))
			if errors.Is(watchErr, fsnotify.ErrEventOverflow) {
				pending.add(true)
			}
		case <-flush:
			if pending.needsResync {
				return nil
			}
			w.publish(truncated, &pending)
		}
	}
}

func syncPreviewWatches(w *fsnotify.Watcher, p preview, root string) (bool, error) {
	truncated := false
	ancestor := filepath.Dir(p.dir)
	for ; ; ancestor = filepath.Dir(ancestor) {
		err := w.Add(ancestor)
		if !errors.Is(err, fs.ErrNotExist) || ancestor == filepath.Dir(ancestor) {
			truncated = err != nil
			break
		}
	}
	// Replacing a symlink changes its containing directory, not its target.
	visitedDirs := 0
	for dir := ancestor; runtime.GOOS != "darwin" && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if visitedDirs >= maxWatchedDirs-1 || w.Add(filepath.Dir(dir)) != nil {
			truncated = true
			continue
		}
		visitedDirs++
	}
	if p.file != "" {
		if err := w.Add(root); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		info, err := os.Lstat(p.path)
		return truncated || (err == nil && info.Mode()&fs.ModeSymlink != 0), nil
	}

	// Follow the published root, but not symlinks inside it.
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil {
			if path != root && !isServedComponent(d.Name()) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				truncated = truncated || d.Type()&fs.ModeSymlink != 0
				return nil
			}
			if _, skipped := skippedWatchDirs[d.Name()]; (path != root && skipped) || visitedDirs >= maxWatchedDirs {
				truncated = true
				return fs.SkipDir
			}
			visitedDirs++
			err = w.Add(path)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if path != root && errors.Is(err, fs.ErrPermission) {
			truncated = true
			return fs.SkipDir
		}
		return err
	})
	return truncated, err
}

func (p preview) matchesEvent(ev fsnotify.Event, root string) bool {
	if !ev.Has(fsnotify.Write | fsnotify.Create | fsnotify.Remove | fsnotify.Rename) {
		return false
	}
	name := filepath.Clean(ev.Name)
	// Windows can also report a write to the parent of an excluded entry.
	// Only the child event tells us whether the change affects the preview.
	if runtime.GOOS == "windows" && ev.Op == fsnotify.Write {
		if info, err := os.Lstat(name); err == nil && info.IsDir() {
			return false
		}
	}
	if rel, err := filepath.Rel(name, p.dir); err == nil && filepath.IsLocal(rel) {
		return true
	}
	if p.file != "" {
		return name == filepath.Join(root, p.file) || name == root
	}
	rel, err := filepath.Rel(root, name)
	return err == nil && filepath.IsLocal(rel) && (rel == "." || isServedComponent(filepath.Base(name)))
}
