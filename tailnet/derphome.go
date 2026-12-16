package tailnet

import (
	"context"
	"sync"

	"tailscale.com/tailcfg"
	"tailscale.com/wgengine/magicsock"
)

// homeDERPTracker tracks whether peers can reach a Conn through its home DERP
// region.
//
// A peer reaches us through our home DERP region until a direct path is found.
// The DERP server drops packets for clients that have not connected to it yet,
// so a WireGuard handshake initiation sent before our home DERP connection is up
// is lost, and WireGuard waits 5 seconds (REKEY_TIMEOUT) before retrying.
type homeDERPTracker struct {
	mu sync.Mutex
	// changed is closed and replaced whenever the state changes.
	changed chan struct{}
	derpMap *tailcfg.DERPMap
	// gotNetInfo is true once magicsock has reported its first netcheck
	// result, which is when it picks a home DERP region.
	gotNetInfo bool
	derpState  magicsock.DERPState
}

func newHomeDERPTracker() *homeDERPTracker {
	return &homeDERPTracker{changed: make(chan struct{})}
}

// setDERPState is the magicsock DERP state callback. It must not block or call
// into magicsock.
func (t *homeDERPTracker) setDERPState(s magicsock.DERPState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.derpState = s
	t.notifyLocked()
}

func (t *homeDERPTracker) setNetInfo() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.gotNetInfo {
		return
	}
	t.gotNetInfo = true
	t.notifyLocked()
}

func (t *homeDERPTracker) setDERPMap(derpMap *tailcfg.DERPMap) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.derpMap = derpMap.Clone()
	t.notifyLocked()
}

func (t *homeDERPTracker) notifyLocked() {
	close(t.changed)
	t.changed = make(chan struct{})
}

// readyLocked reports whether there is no point waiting any longer for the home
// DERP connection.
func (t *homeDERPTracker) readyLocked() bool {
	if t.derpMap == nil || len(t.derpMap.Regions) == 0 {
		// magicsock does not use DERP without a DERP map.
		return true
	}
	if !t.gotNetInfo {
		// Netcheck has not picked a home DERP region yet.
		return false
	}
	home := t.derpState.HomeRegionID
	if home == 0 {
		// magicsock has no home DERP region.
		return true
	}
	if _, ok := t.derpMap.Regions[home]; !ok {
		// magicsock cannot connect to a region it has no map entry for.
		return true
	}
	region, ok := t.derpState.HomeRegion()
	if !ok {
		// magicsock has not started connecting yet.
		return false
	}
	// If connecting failed, magicsock retries with backoff, and waiting for it
	// is pointless.
	return region.Connected || region.Err != nil
}

// wait blocks until the home DERP connection is up, has failed, or there is no
// home DERP region, and returns true. It returns false if ctx or done ends first.
func (t *homeDERPTracker) wait(ctx context.Context, done <-chan struct{}) bool {
	for {
		t.mu.Lock()
		ready := t.readyLocked()
		changed := t.changed
		t.mu.Unlock()
		if ready {
			return true
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		case <-done:
			return false
		}
	}
}
