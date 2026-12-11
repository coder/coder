package coderd_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
)

func TestAPI_BeginDrain(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	client, _, api := coderdtest.NewWithAPI(t, nil)

	healthz := func() int {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.URL.String()+"/healthz", nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	require.Equal(t, http.StatusOK, healthz())

	wsURL := strings.Replace(client.URL.String(), "http", "ws", 1) + "/api/v2/derp-map"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	defer conn.CloseNow()

	const period = 2 * time.Second
	begin := time.Now()
	api.BeginDrain(period)
	require.Equal(t, http.StatusServiceUnavailable, healthz(), "readiness must fail as soon as the drain begins")

	// The server keeps the websocket open for the first half of the period so
	// a load balancer can stop routing to this replica, then closes it before
	// the period ends.
	for {
		_, _, err := conn.Read(ctx)
		if err != nil {
			break
		}
	}
	elapsed := time.Since(begin)
	require.GreaterOrEqual(t, elapsed, period/2, "websocket closed before the first half of the drain period")
	require.Less(t, elapsed, period+time.Second, "websocket was not closed within the drain period")
}
