package agentpreview_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/agent/agentpreview"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
)

func publishForTest(t *testing.T, srv *httptest.Server, target string) workspacesdk.OpenPreviewResponse {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	body, err := json.Marshal(workspacesdk.OpenPreviewRequest{Path: target})
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/", bytes.NewReader(body))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out workspacesdk.OpenPreviewResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out
}

func readWatchEvent(t *testing.T, ctx context.Context, conn *websocket.Conn) agentpreview.WatchEvent {
	t.Helper()
	_, msg, err := conn.Read(ctx)
	require.NoError(t, err)
	var ev agentpreview.WatchEvent
	require.NoError(t, json.Unmarshal(msg, &ev))
	require.NotEmpty(t, ev.Revision)
	return ev
}

func TestWatchSingleFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	page := filepath.Join(dir, "index.html")
	sibling := filepath.Join(dir, "other.html")
	require.NoError(t, os.WriteFile(page, []byte("<h1>v1</h1>"), 0o600))
	require.NoError(t, os.WriteFile(sibling, []byte("<h1>other</h1>"), 0o600))

	srv := httptest.NewServer(agentpreview.NewAPI().Routes())
	defer srv.Close()

	published := publishForTest(t, srv, page)

	ctx := testutil.Context(t, testutil.WaitShort)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/watch/" + string(published.ID)
	conn, resp, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	defer func() { _ = conn.CloseNow() }()

	// Initial revision is sent immediately on connect.
	initial := readWatchEvent(t, ctx, conn)

	// Editing a sibling file should not trigger a revision change.
	require.NoError(t, os.WriteFile(sibling, []byte("<h1>other v2</h1>"), 0o600))
	// Editing the previewed file should emit a new revision.
	require.NoError(t, os.WriteFile(page, []byte("<h1>version 2</h1>"), 0o600))

	updated := readWatchEvent(t, ctx, conn)
	require.NotEqual(t, initial.Revision, updated.Revision)

	// Reconnecting with no further edits reports the same revision.
	conn2, resp2, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	if resp2 != nil && resp2.Body != nil {
		_ = resp2.Body.Close()
	}
	defer func() { _ = conn2.CloseNow() }()
	reconnected := readWatchEvent(t, ctx, conn2)
	require.Equal(t, updated.Revision, reconnected.Revision)
}

func TestWatchDirectoryAndAtomicRename(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sub := filepath.Join(dir, "assets")
	require.NoError(t, os.MkdirAll(sub, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>v1</h1>"), 0o600))
	css := filepath.Join(sub, "app.css")
	require.NoError(t, os.WriteFile(css, []byte("body{}"), 0o600))

	srv := httptest.NewServer(agentpreview.NewAPI().Routes())
	defer srv.Close()

	published := publishForTest(t, srv, dir)

	ctx := testutil.Context(t, testutil.WaitShort)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/watch/" + string(published.ID)
	conn, resp, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	defer func() { _ = conn.CloseNow() }()

	initial := readWatchEvent(t, ctx, conn)

	// Simulate an atomic save via write-to-temp + rename inside a subdirectory.
	tmp := filepath.Join(sub, ".app.css.tmp")
	require.NoError(t, os.WriteFile(tmp, []byte("body{color:red}"), 0o600))
	require.NoError(t, os.Rename(tmp, css))

	updated := readWatchEvent(t, ctx, conn)
	require.NotEqual(t, initial.Revision, updated.Revision)

	// A second edit after the debounce timer has already fired must also
	// deliver a new revision.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>v2</h1>"), 0o600))
	second := readWatchEvent(t, ctx, conn)
	require.NotEqual(t, updated.Revision, second.Revision)
}

func TestWatchUnpublishedReturns404(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(agentpreview.NewAPI().Routes())
	defer srv.Close()

	ctx := testutil.Context(t, testutil.WaitShort)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/watch/deadbeef"
	_, resp, err := websocket.Dial(ctx, wsURL, nil)
	require.Error(t, err)
	require.NotNil(t, resp)
	defer resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestWatchIgnoresHiddenFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>v1</h1>"), 0o600))

	srv := httptest.NewServer(agentpreview.NewAPI().Routes())
	defer srv.Close()

	published := publishForTest(t, srv, dir)

	ctx := testutil.Context(t, testutil.WaitShort)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/watch/" + string(published.ID)
	conn, resp, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	defer func() { _ = conn.CloseNow() }()

	_ = readWatchEvent(t, ctx, conn)

	require.NoError(t, os.WriteFile(filepath.Join(dir, ".hidden"), []byte("secret"), 0o600))

	readCtx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	_, _, err = conn.Read(readCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
