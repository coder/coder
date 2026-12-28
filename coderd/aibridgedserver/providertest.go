package aibridgedserver

import (
	"context"
	"sync"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/aibridged/proto"
)

// ErrNoGatewayAvailable is returned by [ProviderTestDispatcher.Dispatch] when
// no AI Gateway on this coderd replica can take the test, because none is
// connected or every connected gateway is busy.
var ErrNoGatewayAvailable = xerrors.New("no AI Gateway available")

// providerTestBuffer bounds the tests queued for one gateway. A gateway that
// falls this far behind is skipped in favor of another.
const providerTestBuffer = 8

// ProviderTestDispatcher hands AI provider connection tests to the AI Gateways
// connected to this coderd replica and collects their results. Tests are held
// in memory only, so they do not reach gateways connected to another replica.
type ProviderTestDispatcher struct {
	mu       sync.Mutex
	watchers map[chan *proto.AIProviderTest]struct{}
	results  map[string]chan *proto.AIProviderTestResult
}

// NewProviderTestDispatcher returns a dispatcher with no connected gateways.
func NewProviderTestDispatcher() *ProviderTestDispatcher {
	return &ProviderTestDispatcher{
		watchers: make(map[chan *proto.AIProviderTest]struct{}),
		results:  make(map[string]chan *proto.AIProviderTestResult),
	}
}

// Dispatch sends provider to one watching gateway, the way a load balancer
// sends a client request to one gateway replica, and returns its result. It
// returns [ErrNoGatewayAvailable] when no gateway can take the test, and the
// context error when the gateway does not report before ctx ends.
//
// SECURITY: provider carries plaintext API keys. Do not log it.
func (d *ProviderTestDispatcher) Dispatch(ctx context.Context, provider *proto.AIProvider) (*proto.AIProviderTestResult, error) {
	test := &proto.AIProviderTest{Id: uuid.NewString(), Provider: provider}
	result := make(chan *proto.AIProviderTestResult, 1)

	d.mu.Lock()
	sent := false
	for watcher := range d.watchers {
		select {
		case watcher <- test:
			sent = true
		default:
		}
		if sent {
			break
		}
	}
	if sent {
		d.results[test.Id] = result
	}
	d.mu.Unlock()
	if !sent {
		return nil, ErrNoGatewayAvailable
	}
	defer func() {
		d.mu.Lock()
		delete(d.results, test.Id)
		d.mu.Unlock()
	}()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-result:
		return res, nil
	}
}

// watch registers a gateway for tests until the returned function is called.
func (d *ProviderTestDispatcher) watch() (<-chan *proto.AIProviderTest, func()) {
	tests := make(chan *proto.AIProviderTest, providerTestBuffer)
	d.mu.Lock()
	d.watchers[tests] = struct{}{}
	d.mu.Unlock()
	return tests, func() {
		d.mu.Lock()
		delete(d.watchers, tests)
		d.mu.Unlock()
	}
}

// report completes the test with the given ID. Results for unknown or
// completed tests are dropped.
func (d *ProviderTestDispatcher) report(id string, result *proto.AIProviderTestResult) {
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case d.results[id] <- result:
	default:
	}
}
