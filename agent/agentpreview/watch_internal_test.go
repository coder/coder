package agentpreview

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestWatchRevisionSpacing(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T) (*previewWatch, *pendingChange, *quartz.Mock) {
		t.Helper()
		clock := quartz.NewMock(t)
		w := &previewWatch{clock: clock, changed: make(chan struct{})}
		pending := &pendingChange{clock: clock}
		w.publish(false, pending)
		return w, pending, clock
	}

	requireFlushAfter := func(t *testing.T, pending *pendingChange, clock *quartz.Mock, want time.Duration) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitShort)
		elapsed, waiter := clock.AdvanceNext()
		waiter.MustWait(ctx)
		require.Equal(t, want, elapsed)
		testutil.RequireReceive(ctx, t, pending.flushAt)
	}

	afterWrite := func(t *testing.T) (*pendingChange, *quartz.Mock) {
		t.Helper()
		w, pending, clock := setup(t)
		pending.add(false)
		requireFlushAfter(t, pending, clock, watchDebounce)
		w.publish(false, pending)
		return pending, clock
	}

	t.Run("FirstChange", func(t *testing.T) {
		t.Parallel()
		_, pending, clock := setup(t)
		pending.add(true)
		requireFlushAfter(t, pending, clock, watchDebounce)
	})

	t.Run("WriteDuringSlowRegistration", func(t *testing.T) {
		t.Parallel()
		w, pending, clock := setup(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		clock.Advance(2 * watchMinInterval).MustWait(ctx)
		pending.add(false)
		clock.Advance(watchDebounce).MustWait(ctx)
		w.publish(false, pending)
		require.Nil(t, pending.flushAt)

		pending.add(false)
		requireFlushAfter(t, pending, clock, watchMinInterval)
	})

	t.Run("WriteAfterIdle", func(t *testing.T) {
		t.Parallel()
		pending, clock := afterWrite(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		clock.Advance(watchMaxWait).MustWait(ctx)
		pending.add(false)
		requireFlushAfter(t, pending, clock, watchDebounce)
	})

	t.Run("ResyncAfterWrite", func(t *testing.T) {
		t.Parallel()
		pending, clock := afterWrite(t)
		pending.add(true)
		requireFlushAfter(t, pending, clock, watchMinInterval)
	})

	t.Run("ResyncDuringRegistration", func(t *testing.T) {
		t.Parallel()
		w, pending, clock := setup(t)
		pending.add(true)
		ctx := testutil.Context(t, testutil.WaitShort)
		clock.Advance(watchDebounce).MustWait(ctx)
		w.publish(false, pending)
		requireFlushAfter(t, pending, clock, watchMinInterval)
	})
}

const revisionBeforeRebuild = "before-rebuild"

func startWatchTree(t *testing.T, clock quartz.Clock, dir string) (*previewWatch, chan<- fsnotify.Event) {
	t.Helper()
	// NewWatcher buffers events on Windows. These tests need synchronous sends.
	watcher, err := fsnotify.NewBufferedWatcher(0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = watcher.Close() })

	w := &previewWatch{
		clock:   clock,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		changed: make(chan struct{}),
	}
	w.event.Revision = revisionBeforeRebuild
	logger := testutil.Logger(t)
	go func() {
		defer close(w.done)
		w.err = w.watchTree(preview{dir: dir}, watcher, logger)
	}()
	t.Cleanup(w.close)
	return w, watcher.Events
}

func TestWatchTreeWriteAfterRebuild(t *testing.T) {
	t.Parallel()

	dir := testutil.TempDirResolved(t)
	clock := quartz.NewMock(t)
	w, events := startWatchTree(t, clock, dir)
	ctx := testutil.Context(t, testutil.WaitLong)
	latest, err := w.next(ctx, revisionBeforeRebuild)
	require.NoError(t, err)
	require.NotEmpty(t, latest.Revision)

	for i := range 2 {
		// Inject one write event. A real write can produce multiple
		// notifications, each of which would restart the timer.
		testutil.RequireSend(ctx, t, events, fsnotify.Event{
			Name: filepath.Join(dir, "index.html"),
			Op:   fsnotify.Write,
		})
		// The loop can only receive this ignored event once it has handled the write.
		testutil.RequireSend(ctx, t, events, fsnotify.Event{Op: fsnotify.Chmod})
		current, err := w.next(ctx, "")
		require.NoError(t, err)
		require.Equal(t, latest.Revision, current.Revision, "write %d published early", i+1)

		elapsed, waiter := clock.AdvanceNext()
		waiter.MustWait(ctx)
		require.Equal(t, watchMinInterval, elapsed, "write %d", i+1)
		latest, err = w.next(ctx, latest.Revision)
		require.NoError(t, err)
		require.NotEmpty(t, latest.Revision)
	}
}

func TestWatchTreeResyncAfterSlowRegistration(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(testutil.TempDirResolved(t), "dist")
	clock := quartz.NewMock(t)
	checkLink := clock.Trap().NewTimer("agentpreview", "checkLink")
	w, events := startWatchTree(t, clock, dir)
	ctx := testutil.Context(t, testutil.WaitLong)

	// A missing root arms a recheck just before publication. Hold it
	// there so registration consumes a full interval on the mock clock.
	func() {
		defer checkLink.Close()
		call := checkLink.MustWait(ctx)
		defer call.MustRelease(ctx)
		clock.Advance(watchMinInterval).MustWait(ctx)
	}()
	rebuilt, err := w.next(ctx, revisionBeforeRebuild)
	require.NoError(t, err)
	require.NotEmpty(t, rebuilt.Revision)

	flush := clock.Trap().NewTimer("agentpreview", "flush")
	defer flush.Close()
	testutil.RequireSend(ctx, t, events, fsnotify.Event{Name: dir, Op: fsnotify.Create})
	call := flush.MustWait(ctx)
	call.MustRelease(ctx)
	require.Equal(t, watchMinInterval, call.Duration)

	clock.Advance(watchMinInterval).MustWait(ctx)
	testutil.TryReceive(ctx, t, w.done)
	require.NoError(t, w.err)
}
