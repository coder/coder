package coderd

import (
	"context"
	"net/http"
	"time"

	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
)

// BeginDrain starts draining the API before a shutdown. From now on
// trackWebsocket refuses new websockets, so that the agents and clients that
// try to connect move to another replica. The websockets that are already
// registered are closed one at a time with an equal delay between them, so
// that the last one closes at the end of period and the reconnects of the
// clients are spread evenly. Later calls have no effect.
func (api *API) BeginDrain(period time.Duration) {
	api.drainMu.Lock()
	if api.draining {
		api.drainMu.Unlock()
		return
	}
	api.draining = true
	cancels := make([]context.CancelFunc, 0, len(api.websockets))
	for _, cancel := range api.websockets {
		cancels = append(cancels, cancel)
	}
	api.drainMu.Unlock()

	go api.closeWebsockets(cancels, period)
}

// closeWebsockets cancels each of cancels, the first one right away and then one
// every period/len(cancels), so that the last one is canceled at the end of
// period.
func (api *API) closeWebsockets(cancels []context.CancelFunc, period time.Duration) {
	if len(cancels) == 0 {
		return
	}
	interval := period / time.Duration(len(cancels))
	for i, cancel := range cancels {
		if i > 0 && interval > 0 {
			timer := api.Clock.NewTimer(interval, "websocketDrain")
			select {
			case <-api.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		cancel()
	}
}

// trackWebsocket registers a long-lived connection with WebsocketWaitGroup. The
// returned context is canceled when a drain closes the connection. The
// returned function must be called when the handler ends. While the API is
// draining, it writes a 503 response and returns false, and the handler must
// return without using the connection.
func (api *API) trackWebsocket(ctx context.Context, rw http.ResponseWriter) (context.Context, func(), bool) {
	api.drainMu.Lock()
	if api.draining {
		api.drainMu.Unlock()
		httpapi.Write(ctx, rw, http.StatusServiceUnavailable, codersdk.Response{
			Message: "The server is shutting down. Try again to reach another replica.",
		})
		return ctx, nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	id := api.nextWebsocketID
	api.nextWebsocketID++
	api.websockets[id] = cancel
	api.drainMu.Unlock()

	api.WebsocketWaitMutex.Lock()
	api.WebsocketWaitGroup.Add(1)
	api.WebsocketWaitMutex.Unlock()

	return ctx, func() {
		cancel()
		api.drainMu.Lock()
		delete(api.websockets, id)
		api.drainMu.Unlock()
		api.WebsocketWaitGroup.Done()
	}, true
}
