package workspaceapps

import (
	"maps"
	"sync"
	"time"

	"golang.org/x/xerrors"
)

// DefaultReplayCacheSize bounds the sign-in IDs a server remembers. IDs stay
// for one minute (subdomain apps) to two minutes (path apps), so this allows
// roughly 500 to 1,000 sign-ins per second on one server.
const DefaultReplayCacheSize = 64 * 1024

var (
	// ErrReplayed means the payload was already redeemed on this server.
	ErrReplayed = xerrors.New("payload was already used")
	// ErrReplayCacheFull means the server remembers too many unexpired IDs
	// to take another.
	ErrReplayCacheFull = xerrors.New("replay cache is full")
)

// ReplayCache remembers the IDs of redeemed sign-in payloads until they
// expire, so each payload is redeemed at most once per server. It is not
// shared between coderd replicas or workspace proxies.
type ReplayCache struct {
	max int

	mu      sync.Mutex
	expires map[string]time.Time
	// earliest is no later than the earliest expiry in expires, so a full
	// cache with nothing expired is refused without a scan.
	earliest time.Time
	// purgedThrough is the latest time a purge removed expired IDs at. A
	// caller that validated its payload earlier can still arrive after the
	// purge, so an absent ID that expires by then may have been used.
	purgedThrough time.Time
}

// NewReplayCache returns a ReplayCache that remembers up to maxEntries IDs.
func NewReplayCache(maxEntries int) *ReplayCache {
	return &ReplayCache{
		max:     maxEntries,
		expires: make(map[string]time.Time),
	}
}

// Use records that the payload with id was redeemed at now, the time its
// validity was checked at, and remembers id until expiry, the last time at
// which that check accepts the payload. Reading the clock once for both
// checks leaves no gap at expiry in which a replay is accepted.
//
// It returns ErrReplayed if id was used before, or may have been and was
// purged since. It returns ErrReplayCacheFull if the cache is full of
// unexpired IDs, so a flood of sign-ins fails closed instead of evicting IDs
// that could then be replayed.
func (c *ReplayCache) Use(id string, expiry, now time.Time) error {
	if id == "" {
		return xerrors.New("payload has no ID")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	exp, ok := c.expires[id]
	if ok && !now.After(exp) {
		return ErrReplayed
	}
	if !ok && !expiry.After(c.purgedThrough) {
		return ErrReplayed
	}
	if len(c.expires) >= c.max {
		if !now.After(c.earliest) {
			return ErrReplayCacheFull
		}
		c.earliest = time.Time{}
		if now.After(c.purgedThrough) {
			c.purgedThrough = now
		}
		maps.DeleteFunc(c.expires, func(_ string, exp time.Time) bool {
			if now.After(exp) {
				return true
			}
			if c.earliest.IsZero() || exp.Before(c.earliest) {
				c.earliest = exp
			}
			return false
		})
		if len(c.expires) >= c.max {
			return ErrReplayCacheFull
		}
	}
	c.expires[id] = expiry
	if c.earliest.IsZero() || expiry.Before(c.earliest) {
		c.earliest = expiry
	}
	return nil
}
