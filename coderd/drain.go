package coderd

import (
	"context"
	"math/rand/v2"
	"net/http"
	"time"
)

// BeginDrain starts draining the API before a shutdown. Readiness (/healthz)
// fails immediately. Each websocket that is registered with trackWebsocket is
// closed at a random time in the second half of period. The first half lets a
// load balancer stop routing to this replica, and the random time spreads the
// reconnects of the clients over the rest of the period. Later calls have no
// effect.
func (api *API) BeginDrain(period time.Duration) {
	api.drainOnce.Do(func() {
		api.drainPeriod = period
		close(api.draining)
	})
}

// trackWebsocket registers a long-lived connection with WebsocketWaitGroup. The
// returned context is canceled when a drain closes the connection. The
// returned function must be called when the handler ends.
func (api *API) trackWebsocket(ctx context.Context) (context.Context, func()) {
	api.WebsocketWaitMutex.Lock()
	api.WebsocketWaitGroup.Add(1)
	api.WebsocketWaitMutex.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-api.draining:
		}
		half := api.drainPeriod / 2
		delay := half
		if half > 0 {
			delay += rand.N(half)
		}
		timer := api.Clock.NewTimer(delay, "websocketDrain")
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
			cancel()
		}
	}()
	return ctx, func() {
		cancel()
		api.WebsocketWaitGroup.Done()
	}
}

func (api *API) healthz(rw http.ResponseWriter, _ *http.Request) {
	select {
	case <-api.draining:
		rw.WriteHeader(http.StatusServiceUnavailable)
		_, _ = rw.Write([]byte("draining"))
		return
	default:
	}
	_, _ = rw.Write([]byte("OK"))
}
