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

	clock := quartz.NewMock(t)
	w := previewWatch{changed: make(chan struct{})}
	pending := pendingChange{clock: clock}
	ctx := testutil.Context(t, testutil.WaitShort)
	requireFlushAfter := func(want time.Duration) {
		t.Helper()
		elapsed, waiter := clock.AdvanceNext()
		waiter.MustWait(ctx)
		require.Equal(t, want, elapsed)
		testutil.RequireReceive(ctx, t, pending.flushAt)
	}

	w.publish(false, &pending)
	pending.add(true)
	requireFlushAfter(watchDebounce)

	// A write arrives during a slow registration.
	pending = pendingChange{clock: clock}
	clock.Advance(2 * watchMinInterval).MustWait(ctx)
	pending.add(false)
	clock.Advance(watchDebounce).MustWait(ctx)
	w.publish(false, &pending)
	require.Nil(t, pending.flushAt)
	pending.add(false)
	requireFlushAfter(watchMinInterval)

	w.publish(false, &pending)
	clock.Advance(watchMaxWait).MustWait(ctx)
	pending.add(false)
	requireFlushAfter(watchDebounce)

	w.publish(false, &pending)
	pending.add(true)
	requireFlushAfter(watchMinInterval)

	// Another directory changes during registration.
	pending = pendingChange{clock: clock}
	pending.add(true)
	clock.Advance(watchDebounce).MustWait(ctx)
	w.publish(false, &pending)
	requireFlushAfter(watchMinInterval)
}

func TestWatchTreeWriteAfterRebuild(t *testing.T) {
	t.Parallel()

	dir := testutil.TempDirResolved(t)
	watcher, err := fsnotify.NewWatcher()
	require.NoError(t, err)
	t.Cleanup(func() { _ = watcher.Close() })

	clock := quartz.NewMock(t)
	w := previewWatch{
		clock:   clock,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		changed: make(chan struct{}),
	}
	const previous = "before-rebuild"
	w.event.Revision = previous
	logger := testutil.Logger(t)
	go func() {
		defer close(w.done)
		w.err = w.watchTree(preview{dir: dir}, watcher, logger)
	}()
	t.Cleanup(w.close)

	ctx := testutil.Context(t, testutil.WaitLong)
	rebuilt, err := w.next(ctx, previous)
	require.NoError(t, err)

	// A real file write can generate multiple notifications.
	flush := clock.Trap().NewTimer("agentpreview", "flush")
	defer flush.Close()
	testutil.RequireSend(ctx, t, watcher.Events, fsnotify.Event{
		Name: filepath.Join(dir, "index.html"),
		Op:   fsnotify.Write,
	})
	flush.MustWait(ctx).MustRelease(ctx)

	elapsed, waiter := clock.AdvanceNext()
	waiter.MustWait(ctx)
	require.Equal(t, watchMinInterval, elapsed)
	updated, err := w.next(ctx, rebuilt.Revision)
	require.NoError(t, err)
	require.NotEmpty(t, updated.Revision)
}
