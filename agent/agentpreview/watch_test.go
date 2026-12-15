package agentpreview_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/agent/agentpreview"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func startWatch(ctx context.Context, t *testing.T, path string) (*httptest.Server, workspacesdk.OpenPreviewResponse, *websocket.Conn) {
	t.Helper()
	api := agentpreview.NewAPI()
	t.Cleanup(api.Close)
	srv := httptest.NewServer(api.Routes())
	t.Cleanup(srv.Close)

	published := publish(t, srv.Config.Handler, path)

	return srv, published, dialWatch(ctx, t, srv, string(published.ID))
}

func dialWatch(ctx context.Context, t *testing.T, srv *httptest.Server, id string) *websocket.Conn {
	t.Helper()
	conn, _, err := tryDialWatch(ctx, t, srv, id)
	require.NoError(t, err)
	return conn
}

func tryDialWatch(ctx context.Context, t *testing.T, srv *httptest.Server, id string) (*websocket.Conn, int, error) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/watch/" + id
	conn, resp, err := websocket.Dial(ctx, wsURL, nil)
	if err == nil {
		t.Cleanup(func() { _ = conn.CloseNow() })
	}
	if resp == nil {
		return conn, 0, err
	}
	if resp.Body != nil {
		if err != nil {
			if body, readErr := io.ReadAll(resp.Body); readErr == nil {
				err = xerrors.Errorf("%w: %s", err, body)
			}
		}
		_ = resp.Body.Close()
	}
	return conn, resp.StatusCode, err
}

func readWatchEvent(ctx context.Context, t *testing.T, conn *websocket.Conn) codersdk.AppPreviewWatchEvent {
	t.Helper()
	var ev codersdk.AppPreviewWatchEvent
	require.NoError(t, wsjson.Read(ctx, conn, &ev))
	require.NotEmpty(t, ev.Revision)
	return ev
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func requireIgnoredWrite(ctx context.Context, t *testing.T, srv *httptest.Server, id, path, content string) {
	t.Helper()
	// Separate connection so Read timeout cancellation doesn't close the caller's conn.
	// Allow for the one-second minimum interval between updates.
	conn := dialWatch(ctx, t, srv, id)
	_ = readWatchEvent(ctx, t, conn)
	writeFile(t, path, content)
	noEventCtx, cancel := context.WithTimeout(ctx, testutil.IntervalSlow+testutil.IntervalMedium)
	defer cancel()
	_, _, err := conn.Read(noEventCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestWatchSingleFile(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "dist")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	page := filepath.Join(dir, "index.html")
	sibling := filepath.Join(dir, "other.html")
	writeFile(t, page, "<h1>v1</h1>")
	writeFile(t, sibling, "<p>other</p>")

	ctx := testutil.Context(t, testutil.WaitLong)
	srv, published, conn := startWatch(ctx, t, page)
	initial := readWatchEvent(ctx, t, conn)

	requireIgnoredWrite(ctx, t, srv, string(published.ID), sibling, "<p>other changed</p>")

	writeFile(t, page, "<h1>version 2</h1>")
	updated := readWatchEvent(ctx, t, conn)
	require.NotEqual(t, initial.Revision, updated.Revision)

	conn2 := dialWatch(ctx, t, srv, string(published.ID))
	require.Equal(t, updated.Revision, readWatchEvent(ctx, t, conn2).Revision)

	// Parent directory deleted and recreated past the debounce window.
	require.NoError(t, os.RemoveAll(dir))
	deleted := readWatchEvent(ctx, t, conn)
	require.NotEqual(t, updated.Revision, deleted.Revision)
	require.Equal(t, deleted, readWatchEvent(ctx, t, conn2))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	writeFile(t, page, "<h1>rebuilt</h1>")
	rebuilt := readWatchEvent(ctx, t, conn)
	require.NotEqual(t, deleted.Revision, rebuilt.Revision)
	rebuiltAt := time.Now()
	writeFile(t, page, "<h1>rebuilt v2</h1>")
	require.NotEqual(t, rebuilt.Revision, readWatchEvent(ctx, t, conn).Revision)
	// Flushes are spaced by watchMinInterval (1s), well past watchDebounce.
	require.Greater(t, time.Since(rebuiltAt), 2*testutil.IntervalMedium)
}

func TestWatchDirectory(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	build := filepath.Join(parent, "build")
	dir := filepath.Join(build, "dist")
	sub := filepath.Join(dir, "assets")
	require.NoError(t, os.MkdirAll(sub, 0o700))
	writeFile(t, filepath.Join(dir, "index.html"), "<h1>v1</h1>")
	css := filepath.Join(sub, "app.css")
	writeFile(t, css, "body{}")
	for i := range 270 {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "node_modules", fmt.Sprintf("pkg%03d", i)), 0o700))
	}

	ctx := testutil.Context(t, testutil.WaitSuperLong)
	srv, published, conn := startWatch(ctx, t, dir)
	ev := readWatchEvent(ctx, t, conn)
	require.True(t, ev.Truncated)
	rev := ev.Revision

	requireIgnoredWrite(ctx, t, srv, string(published.ID), filepath.Join(dir, ".hidden"), "secret")

	index := filepath.Join(dir, "index.html")
	nested := filepath.Join(dir, "a", "b", "x.css")
	write := func(path, content string) func(*testing.T) {
		return func(t *testing.T) {
			writeFile(t, path, content)
		}
	}
	rebuild := func(t *testing.T) {
		require.NoError(t, os.MkdirAll(sub, 0o700))
		writeFile(t, index, "<h1>rebuilt</h1>")
	}
	steps := []struct {
		name string
		// Windows refuses to rename a directory while a subdirectory has an
		// open watch handle.
		skipOnWindows bool
		act           func(t *testing.T)
	}{
		{
			name: "atomic rename in subdir",
			act: func(t *testing.T) {
				tmp := filepath.Join(sub, ".app.css.tmp")
				writeFile(t, tmp, "body{color:red}")
				require.NoError(t, os.Rename(tmp, css))
			},
		},
		{
			name: "second edit after debounce",
			act:  write(index, "<h1>v2</h1>"),
		},
		{
			name: "nested dir created after connect",
			act: func(t *testing.T) {
				require.NoError(t, os.MkdirAll(filepath.Dir(nested), 0o700))
				writeFile(t, nested, "a{color:blue}")
			},
		},
		{
			name: "edit inside newly created nested dir",
			act:  write(nested, "a{color:green;margin:0}"),
		},
		{
			name: "root deleted",
			act: func(t *testing.T) {
				require.NoError(t, os.RemoveAll(dir))
			},
		},
		{
			name: "root recreated after debounce",
			act:  rebuild,
		},
		{
			name: "edit after root recreated",
			act:  write(index, "<h1>rebuilt v2</h1>"),
		},
		{
			name: "grandparent deleted",
			act: func(t *testing.T) {
				require.NoError(t, os.RemoveAll(build))
			},
		},
		{
			name: "grandparent recreated after debounce",
			act:  rebuild,
		},
		{
			name: "edit after grandparent recreated",
			act:  write(index, "<h1>rebuilt v3</h1>"),
		},
		{
			name:          "root renamed away and rebuilt with same subdir path",
			skipOnWindows: true,
			act: func(t *testing.T) {
				require.NoError(t, os.Rename(dir, filepath.Join(build, "dist.old")))
				require.NoError(t, os.MkdirAll(sub, 0o700))
				writeFile(t, css, "body{color:purple}")
			},
		},
		{
			name:          "edit inside subdir after root rename",
			skipOnWindows: true,
			act:           write(css, "body{color:orange;font-size:16px}"),
		},
	}

	for _, step := range steps {
		if step.skipOnWindows && runtime.GOOS == "windows" {
			continue
		}
		t.Log(step.name)
		step.act(t)
		next := readWatchEvent(ctx, t, conn)
		require.NotEqual(t, rev, next.Revision, step.name)
		rev = next.Revision
	}
}

func TestWatchSymlinkRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	page := filepath.Join(dir, "index.html")
	writeFile(t, page, "before")
	link := filepath.Join(t.TempDir(), "published")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	ctx := testutil.Context(t, testutil.WaitShort)
	srv, published, conn := startWatch(ctx, t, link)
	initial := readWatchEvent(ctx, t, conn)
	writeFile(t, page, "after")
	updated := readWatchEvent(ctx, t, conn)
	require.NotEqual(t, initial.Revision, updated.Revision)

	// The link's parent cannot detect the target being rebuilt elsewhere.
	require.NoError(t, os.RemoveAll(dir))
	_, _, err := conn.Read(ctx)
	require.Error(t, err)
	require.NoError(t, ctx.Err())
	require.NoError(t, os.Mkdir(dir, 0o700))
	writeFile(t, page, "rebuilt")
	conn = dialWatch(ctx, t, srv, string(published.ID))
	require.NotEqual(t, updated.Revision, readWatchEvent(ctx, t, conn).Revision)
}

func TestWatchBoundedDebounceUnderContinuousWrites(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	page := filepath.Join(dir, "index.html")
	logFile := filepath.Join(dir, "server.log")
	writeFile(t, page, "<h1>v1</h1>")
	// Even writes that preserve size and mtime must advance the revision.
	logTime := time.Unix(1_700_000_000, 0)
	writeFile(t, logFile, "tick 0000")
	require.NoError(t, os.Chtimes(logFile, logTime, logTime))

	ctx := testutil.Context(t, testutil.WaitShort)
	_, _, conn := startWatch(ctx, t, dir)
	initial := readWatchEvent(ctx, t, conn)

	stopWriters := make(chan struct{})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		ticker := time.NewTicker(testutil.IntervalFast)
		defer ticker.Stop()
		for i := 0; ; i++ {
			select {
			case <-stopWriters:
				return
			case <-ticker.C:
				_ = os.WriteFile(logFile, []byte(fmt.Sprintf("tick %04d", i%10000)), 0o600)
				_ = os.Chtimes(logFile, logTime, logTime)
			}
		}
	}()
	defer func() {
		close(stopWriters)
		<-writerDone
	}()

	ev := readWatchEvent(ctx, t, conn)
	require.NotEqual(t, initial.Revision, ev.Revision)
}

func TestWatchUnreadableSubdirSetsTruncated(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires non-root Unix permission checks")
	}

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "index.html"), "<h1>v1</h1>")
	locked := filepath.Join(dir, "locked")
	require.NoError(t, os.MkdirAll(locked, 0o700))
	require.NoError(t, os.Chmod(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	styles := filepath.Join(dir, "styles")
	require.NoError(t, os.MkdirAll(styles, 0o700))
	writeFile(t, filepath.Join(styles, "index.html"), "styles")
	css := filepath.Join(styles, "a.css")
	writeFile(t, css, "body{}")

	ctx := testutil.Context(t, testutil.WaitShort)
	srv, _, conn := startWatch(ctx, t, dir)
	initial := readWatchEvent(ctx, t, conn)
	require.True(t, initial.Truncated)

	// Later-sorted sibling directory still triggers updates.
	writeFile(t, css, "body{color:blue}")
	updated := readWatchEvent(ctx, t, conn)
	require.NotEqual(t, initial.Revision, updated.Revision)
	require.True(t, updated.Truncated)

	// An unreadable root fails the request so the client retries.
	published := publish(t, srv.Config.Handler, styles)
	require.NoError(t, os.Chmod(styles, 0o000))
	t.Cleanup(func() { _ = os.Chmod(styles, 0o700) })
	_, status, err := tryDialWatch(ctx, t, srv, string(published.ID))
	require.Error(t, err)
	require.Equal(t, http.StatusInternalServerError, status)
}

func TestWatchLimits(t *testing.T) {
	t.Parallel()

	// Exceeding maxWatchedDirs (256) with ordinary dirs reports Truncated.
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "index.html"), "<h1>many dirs</h1>")
	for i := range 260 {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, fmt.Sprintf("d%03d", i)), 0o700))
	}
	ctx := testutil.Context(t, testutil.WaitLong)
	srv, published, firstConn := startWatch(ctx, t, dir)
	initial := readWatchEvent(ctx, t, firstConn)
	require.True(t, initial.Truncated)

	// The new directory displaces d254 from the watched set.
	require.NoError(t, os.Mkdir(filepath.Join(dir, "a"), 0o700))
	updated := readWatchEvent(ctx, t, firstConn)
	requireIgnoredWrite(ctx, t, srv, string(published.ID), filepath.Join(dir, "d254", "ignored"), "ignored")

	// Subscribers share a slot. Only distinct previews exhaust the limit.
	files := t.TempDir()
	var id string
	for i := range 32 {
		page := filepath.Join(files, fmt.Sprintf("page%d.html", i))
		writeFile(t, page, "page")
		id = string(publish(t, srv.Config.Handler, page).ID)
		if i < 31 {
			dialWatch(ctx, t, srv, id)
		}
	}
	shared := dialWatch(ctx, t, srv, string(published.ID))
	require.Equal(t, updated, readWatchEvent(ctx, t, shared))
	_, status, err := tryDialWatch(ctx, t, srv, id)
	require.Error(t, err)
	require.Equal(t, http.StatusServiceUnavailable, status)

	require.NoError(t, firstConn.CloseNow())
	require.NoError(t, shared.CloseNow())
	var replacement *websocket.Conn
	require.Eventually(t, func() bool {
		replacement, _, err = tryDialWatch(ctx, t, srv, id)
		return err == nil
	}, testutil.WaitShort, testutil.IntervalFast)
	require.NoError(t, replacement.CloseNow())
	require.Eventually(t, func() bool {
		firstConn, _, err = tryDialWatch(ctx, t, srv, string(published.ID))
		return err == nil
	}, testutil.WaitShort, testutil.IntervalFast)
	require.NotEqual(t, updated.Revision, readWatchEvent(ctx, t, firstConn).Revision)
}

func TestWatchUnpublishedReturns404(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(agentpreview.NewAPI().Routes())
	defer srv.Close()

	ctx := testutil.Context(t, testutil.WaitShort)
	_, status, err := tryDialWatch(ctx, t, srv, "deadbeef")
	require.Error(t, err)
	require.Equal(t, http.StatusNotFound, status)
}
