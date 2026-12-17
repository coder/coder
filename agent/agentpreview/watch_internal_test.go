package agentpreview

import (
	"testing"
	"time"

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

	// Registration takes longer than the minimum interval.
	pending = pendingChange{clock: clock}
	clock.Advance(2 * watchMinInterval).MustWait(ctx)
	w.publish(false, &pending)
	pending.add(false)
	requireFlushAfter(watchMinInterval)

	w.publish(false, &pending)
	pending.add(true)
	requireFlushAfter(watchMinInterval)

	// Another directory changes while the new watches are being registered.
	pending = pendingChange{clock: clock}
	pending.add(true)
	clock.Advance(watchDebounce).MustWait(ctx)
	w.publish(false, &pending)
	requireFlushAfter(watchMinInterval)
}
