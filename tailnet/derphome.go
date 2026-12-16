package tailnet

import (
	"context"
	"sync"

	"tailscale.com/tailcfg"
	tslogger "tailscale.com/types/logger"

	"cdr.dev/slog/v3"
)

// These are the magicsock log format strings that report the state of a DERP
// connection. magicsock has no per-connection API for DERP connection state
// (the health package it reports to is process-wide), so homeDERPTracker
// observes these lines on the Conn's own logger instead. They must match the
// tailscale.com version in go.mod; TestConn_AwaitHomeDERP fails if the connected
// or receive error formats drift.
const (
	magicsockDERPConnectedFormat = "magicsock: derp-%d connected; connGen=%v"
	magicsockDERPRecvErrorFormat = "magicsock: [%p] derp.Recv(derp-%d): %v"
	magicsockDERPClosingFormat   = "magicsock: closing connection to derp-%v (%v), age %v"
)

// homeDERPTracker tracks whether a Conn's home DERP connection has come up.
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
	// gotNetInfo is true once magicsock has reported a home DERP decision.
	gotNetInfo    bool
	preferredDERP int
	// settled holds the DERP regions whose connection has either come up or
	// failed. Either way, waiting longer for them is pointless.
	settled map[int]bool
}

func newHomeDERPTracker() *homeDERPTracker {
	return &homeDERPTracker{
		changed: make(chan struct{}),
		settled: make(map[int]bool),
	}
}

// wrapLogf returns a Logf that records DERP connection state changes before
// passing the line on to logf.
func (t *homeDERPTracker) wrapLogf(logf tslogger.Logf) tslogger.Logf {
	return func(format string, args ...any) {
		slog.Helper()
		switch format {
		case magicsockDERPConnectedFormat:
			t.markSettled(args, 0)
		case magicsockDERPRecvErrorFormat:
			t.markSettled(args, 1)
		case magicsockDERPClosingFormat:
			t.clearSettled(args, 0)
		}
		logf(format, args...)
	}
}

// markSettled records that the connection to the DERP region in args[i] came
// up or failed.
func (t *homeDERPTracker) markSettled(args []any, i int) {
	region, ok := regionArg(args, i)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.settled[region] {
		return
	}
	t.settled[region] = true
	t.notifyLocked()
}

// clearSettled records that the connection to the DERP region in args[i] was
// closed.
func (t *homeDERPTracker) clearSettled(args []any, i int) {
	region, ok := regionArg(args, i)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.settled[region] {
		return
	}
	delete(t.settled, region)
	t.notifyLocked()
}

func regionArg(args []any, i int) (int, bool) {
	if i >= len(args) {
		return 0, false
	}
	region, ok := args[i].(int)
	return region, ok
}

func (t *homeDERPTracker) setNetInfo(ni *tailcfg.NetInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gotNetInfo = true
	t.preferredDERP = ni.PreferredDERP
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
	if t.preferredDERP == 0 {
		// magicsock has no home DERP region.
		return true
	}
	if _, ok := t.derpMap.Regions[t.preferredDERP]; !ok {
		// magicsock cannot connect to a region it has no map entry for.
		return true
	}
	return t.settled[t.preferredDERP]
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
