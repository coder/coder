package coderd_test

import (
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

	const (
		conns  = 3
		period = 3 * time.Second
	)

	t.Run("ClosesWebsocketsEvenly", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		mClock := quartz.NewMock(t)
		trap := mClock.Trap().NewTimer("websocketDrain")
		defer trap.Close()
		client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{Clock: mClock})

		// Each goroutine reads without a timeout until the connection ends,
		// so a send on closed means that the server closed that websocket.
		closed := make(chan int, conns)
		wsURL := strings.Replace(client.URL.String(), "http", "ws", 1) + "/api/v2/derp-map"
		for i := range conns {
			//nolint:bodyclose // The websocket library owns the upgrade response body.
			conn, _, err := websocket.Dial(ctx, wsURL, nil)
			require.NoError(t, err)
			defer conn.CloseNow()
			go func() {
				for {
					if _, _, err := conn.Read(ctx); err != nil {
						break
					}
				}
				closed <- i
			}()
		}

		api.BeginDrain(period)

		// The first websocket closes right away. Then one more closes after
		// each interval, so the last one closes at the end of the period.
		seen := map[int]bool{}
		seen[testutil.RequireReceive(ctx, t, closed)] = true
		for range conns - 1 {
			call := trap.MustWait(ctx)
			call.MustRelease(ctx)
			require.Equal(t, period/conns, call.Duration)
			select {
			case i := <-closed:
				t.Fatalf("websocket %d closed before its turn", i)
			default:
			}
			mClock.Advance(call.Duration).MustWait(ctx)
			seen[testutil.RequireReceive(ctx, t, closed)] = true
		}
		require.Len(t, seen, conns, "every websocket closes exactly once")
	})

	t.Run("RefusesNewWebsockets", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		client, _, api := coderdtest.NewWithAPI(t, nil)
		wsURL := strings.Replace(client.URL.String(), "http", "ws", 1) + "/api/v2/derp-map"

		api.BeginDrain(period)

		//nolint:bodyclose // The websocket library owns the upgrade response body.
		_, resp, err := websocket.Dial(ctx, wsURL, nil)
		require.Error(t, err)
		require.NotNil(t, resp)
		require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)

		// Readiness does not change, and other requests still work.
		healthz, err := http.NewRequestWithContext(ctx, http.MethodGet, client.URL.String()+"/healthz", nil)
		require.NoError(t, err)
		res, err := http.DefaultClient.Do(healthz)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
	})
}
