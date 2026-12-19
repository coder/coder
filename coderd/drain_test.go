package coderd_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
)

func TestAPI_BeginDrain(t *testing.T) {
	t.Parallel()

	const period = 2 * time.Second

	// closed reports whether the server has closed the websocket.
	closed := func(conn *websocket.Conn) bool {
		ctx, cancel := context.WithTimeout(context.Background(), testutil.IntervalFast)
		defer cancel()
		_, _, err := conn.Read(ctx)
		return websocket.CloseStatus(err) != -1 || (err != nil && ctx.Err() == nil)
	}

	setup := func(t *testing.T) (ctx context.Context, mClock *quartz.Mock, trap *quartz.Trap, healthz func() int, dial func() *websocket.Conn, beginDrain func()) {
		ctx = testutil.Context(t, testutil.WaitLong)
		mClock = quartz.NewMock(t)
		trap = mClock.Trap().NewTimer("websocketDrain")
		t.Cleanup(trap.Close)
		client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{Clock: mClock})

		healthz = func() int {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.URL.String()+"/healthz", nil)
			require.NoError(t, err)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			return resp.StatusCode
		}
		dial = func() *websocket.Conn {
			wsURL := strings.Replace(client.URL.String(), "http", "ws", 1) + "/api/v2/derp-map"
			//nolint:bodyclose // The websocket library owns the upgrade response body.
			conn, _, err := websocket.Dial(ctx, wsURL, nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.CloseNow() })
			return conn
		}
		return ctx, mClock, trap, healthz, dial, func() { api.BeginDrain(period) }
	}

	t.Run("ExistingWebsocket", func(t *testing.T) {
		t.Parallel()
		ctx, mClock, trap, healthz, dial, beginDrain := setup(t)

		require.Equal(t, http.StatusOK, healthz())
		conn := dial()

		beginDrain()
		require.Equal(t, http.StatusServiceUnavailable, healthz(), "readiness must fail as soon as the drain begins")

		// The websocket closes in the second half of the period.
		call := trap.MustWait(ctx)
		call.MustRelease(ctx)
		require.GreaterOrEqual(t, call.Duration, period/2)
		require.Less(t, call.Duration, period)

		mClock.Advance(call.Duration - time.Nanosecond).MustWait(ctx)
		require.False(t, closed(conn), "websocket closed before its drain time")
		mClock.Advance(time.Nanosecond).MustWait(ctx)
		testutil.Eventually(ctx, t, func(context.Context) bool { return closed(conn) }, testutil.IntervalFast)
	})

	t.Run("OpenedDuringDrain", func(t *testing.T) {
		t.Parallel()
		ctx, mClock, trap, _, dial, beginDrain := setup(t)

		beginDrain()
		const elapsed = period * 3 / 4
		mClock.Advance(elapsed)

		conn := dial()
		call := trap.MustWait(ctx)
		call.MustRelease(ctx)
		// The close time stays inside the drain window: at most the part of
		// the period that is left.
		require.LessOrEqual(t, call.Duration, period-elapsed)

		mClock.Advance(call.Duration).MustWait(ctx)
		testutil.Eventually(ctx, t, func(context.Context) bool { return closed(conn) }, testutil.IntervalFast)
	})
}
