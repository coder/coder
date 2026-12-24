// Package agentheartbeat batches the steady-state connection heartbeats that
// coderd writes for workspace agents connected to this replica.
package agentheartbeat

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/quartz"
)

const (
	// DefaultFlushInterval bounds how long a heartbeat waits for its batch
	// to be written.
	DefaultFlushInterval = time.Second
	// DefaultBatchSize caps the number of agents written by one statement,
	// which bounds how long the statement holds row locks.
	DefaultBatchSize = 500
	// DefaultFlushTimeout bounds one batch statement. While a batch is being
	// written no new heartbeats are accepted, so this also bounds how long a
	// single blocked row lock can stall heartbeats for the whole replica.
	DefaultFlushTimeout = 2 * time.Second
	// DefaultFallbackTimeout bounds the per-agent write that a caller makes
	// after its batch failed, including the wait for a fallback slot.
	DefaultFallbackTimeout = 3 * time.Second
	// DefaultFallbackConcurrency caps concurrent per-agent fallback writes
	// on this replica, so a failed batch does not become a burst of
	// DefaultBatchSize simultaneous queries.
	DefaultFallbackConcurrency = 16

	finalFlushTimeout = 5 * time.Second
)

// ErrClosed is returned, possibly wrapped, when a heartbeat cannot be written
// because the batcher is shutting down. Callers should treat it like a
// canceled context rather than a database failure.
var ErrClosed = xerrors.New("agent heartbeat batcher closed")

func closedError(cause error) error {
	return fmt.Errorf("%w: %w", ErrClosed, cause) //nolint:gocritic // xerrors cannot wrap two errors.
}

// Batcher coalesces heartbeats from many agent connections into a single
// BatchUpdateWorkspaceAgentHeartbeats statement. Callers block until their
// heartbeat is written, so write errors still reach the connection that
// produced the heartbeat.
//
// If a batch fails outside of shutdown, each caller retries its own heartbeat
// as a single-agent write in its own goroutine, bounded by
// DefaultFallbackTimeout and DefaultFallbackConcurrency. One bad row or lock
// therefore fails only its own agent rather than the whole batch.
type Batcher struct {
	store           database.Store
	log             slog.Logger
	clock           quartz.Clock
	replicaID       uuid.UUID
	interval        time.Duration
	batchSize       int
	flushTimeout    time.Duration
	fallbackTimeout time.Duration
	fallbackSem     chan struct{}

	// reqCh is unbuffered so that a request is either received by run,
	// which then guarantees a result, or never accepted at all.
	reqCh   chan request
	pending map[uuid.UUID]*pendingHeartbeat

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

type request struct {
	agentID     uuid.UUID
	connectedAt time.Time
	result      chan flushResult
}

type flushResult struct {
	err error
	// fallback is set when the batch failed outside of shutdown and the
	// caller should retry its heartbeat on its own.
	fallback bool
}

type pendingHeartbeat struct {
	connectedAt time.Time
	waiters     []chan flushResult
}

// Option configures a Batcher.
type Option func(b *Batcher)

// WithInterval sets the maximum time a heartbeat waits before its batch is
// flushed. Non-positive values use DefaultFlushInterval.
func WithInterval(d time.Duration) Option {
	return func(b *Batcher) {
		b.interval = d
	}
}

// WithBatchSize sets the number of distinct agents that forces an early
// flush. Non-positive values use DefaultBatchSize.
func WithBatchSize(n int) Option {
	return func(b *Batcher) {
		b.batchSize = n
	}
}

// WithFlushTimeout bounds each batch statement. Non-positive values use
// DefaultFlushTimeout.
func WithFlushTimeout(d time.Duration) Option {
	return func(b *Batcher) {
		b.flushTimeout = d
	}
}

// WithFallback bounds per-agent fallback writes. Non-positive values use
// DefaultFallbackConcurrency and DefaultFallbackTimeout.
func WithFallback(concurrency int, timeout time.Duration) Option {
	return func(b *Batcher) {
		if concurrency > 0 {
			b.fallbackSem = make(chan struct{}, concurrency)
		}
		b.fallbackTimeout = timeout
	}
}

// WithLogger sets the logger.
func WithLogger(log slog.Logger) Option {
	return func(b *Batcher) {
		b.log = log
	}
}

// WithClock sets the clock used for flush scheduling and timestamps.
func WithClock(clock quartz.Clock) Option {
	return func(b *Batcher) {
		b.clock = clock
	}
}

// New starts a Batcher that writes heartbeats for replicaID. Canceling ctx
// or calling Close flushes pending heartbeats and stops the batcher.
func New(ctx context.Context, store database.Store, replicaID uuid.UUID, opts ...Option) *Batcher {
	b := &Batcher{
		store:     store,
		clock:     quartz.NewReal(),
		replicaID: replicaID,
		reqCh:     make(chan request),
		pending:   make(map[uuid.UUID]*pendingHeartbeat),
		done:      make(chan struct{}),
	}
	for _, opt := range opts {
		opt(b)
	}
	if b.interval <= 0 {
		b.interval = DefaultFlushInterval
	}
	if b.batchSize <= 0 {
		b.batchSize = DefaultBatchSize
	}
	if b.flushTimeout <= 0 {
		b.flushTimeout = DefaultFlushTimeout
	}
	if b.fallbackTimeout <= 0 {
		b.fallbackTimeout = DefaultFallbackTimeout
	}
	if b.fallbackSem == nil {
		b.fallbackSem = make(chan struct{}, DefaultFallbackConcurrency)
	}
	b.ctx, b.cancel = context.WithCancel(ctx)
	ticker := b.clock.NewTicker(b.interval, "agentHeartbeatBatcher")
	go b.run(ticker)
	return b
}

// Close flushes pending heartbeats and waits for the batcher to stop.
func (b *Batcher) Close() {
	b.cancel()
	<-b.done
}

// Heartbeat records that agentID was connected to this replica at
// connectedAt. It blocks until the heartbeat is written and returns the write
// error, or until ctx is done. The write is skipped when the stored
// last_connected_at is not older than connectedAt.
func (b *Batcher) Heartbeat(ctx context.Context, agentID uuid.UUID, connectedAt time.Time) error {
	req := request{
		agentID:     agentID,
		connectedAt: dbtime.Time(connectedAt),
		result:      make(chan flushResult, 1),
	}
	select {
	case b.reqCh <- req:
	case <-ctx.Done():
		return ctx.Err()
	case <-b.ctx.Done():
		return closedError(b.ctx.Err())
	}
	var res flushResult
	select {
	case res = <-req.result:
	case <-ctx.Done():
		return ctx.Err()
	}
	if res.err == nil || !res.fallback {
		return res.err
	}
	return b.fallback(ctx, req.agentID, req.connectedAt)
}

// fallback writes a single agent's heartbeat after its batch failed. It runs
// in the caller's goroutine and is bounded by the caller's context, the
// fallback timeout, and the fallback concurrency limit.
func (b *Batcher) fallback(ctx context.Context, agentID uuid.UUID, connectedAt time.Time) error {
	// Shutdown can begin between a failed batch and this retry. Do not turn
	// it into a burst of writes against a closing database.
	if err := b.ctx.Err(); err != nil {
		return closedError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, b.fallbackTimeout)
	defer cancel()
	select {
	case b.fallbackSem <- struct{}{}:
	case <-b.ctx.Done():
		return closedError(b.ctx.Err())
	case <-ctx.Done():
		return xerrors.Errorf("wait for agent heartbeat fallback slot: %w", ctx.Err())
	}
	defer func() { <-b.fallbackSem }()

	//nolint:gocritic // The batcher only updates connection times for agents connected to this replica.
	err := b.store.BatchUpdateWorkspaceAgentHeartbeats(dbauthz.AsSystemRestricted(ctx), database.BatchUpdateWorkspaceAgentHeartbeatsParams{
		ID:                     []uuid.UUID{agentID},
		LastConnectedAt:        []time.Time{connectedAt},
		LastConnectedReplicaID: b.replicaID,
		UpdatedAt:              dbtime.Time(b.clock.Now()),
	})
	if err != nil {
		return xerrors.Errorf("update agent heartbeat after batch failure: %w", err)
	}
	return nil
}

func (b *Batcher) run(ticker *quartz.Ticker) {
	defer close(b.done)
	defer ticker.Stop()

	//nolint:gocritic // The batcher only updates connection times for agents connected to this replica.
	authCtx := dbauthz.AsSystemRestricted(b.ctx)
	for {
		select {
		case req := <-b.reqCh:
			b.add(req)
			if len(b.pending) >= b.batchSize {
				b.flush(authCtx)
			}
		case <-ticker.C:
			b.flush(authCtx)
		case <-b.ctx.Done():
			// The batcher context is done, so use a fresh one to give
			// pending callers a real result.
			ctx, cancel := context.WithTimeout(context.Background(), finalFlushTimeout)
			//nolint:gocritic // See authCtx above.
			b.flush(dbauthz.AsSystemRestricted(ctx))
			cancel()
			return
		}
	}
}

func (b *Batcher) add(req request) {
	p, ok := b.pending[req.agentID]
	if !ok {
		p = &pendingHeartbeat{}
		b.pending[req.agentID] = p
	}
	// One UPDATE can apply only one row per agent, so keep the newest
	// heartbeat and answer every caller with the same result.
	if req.connectedAt.After(p.connectedAt) {
		p.connectedAt = req.connectedAt
	}
	p.waiters = append(p.waiters, req.result)
}

func (b *Batcher) flush(parent context.Context) {
	if len(b.pending) == 0 {
		return
	}
	// Sorting keeps the row lock order of concurrent batches consistent for
	// the usual plan, which drives the update from the input array.
	ids := slices.SortedFunc(maps.Keys(b.pending), func(x, y uuid.UUID) int {
		return bytes.Compare(x[:], y[:])
	})
	connectedAt := make([]time.Time, len(ids))
	for i, id := range ids {
		connectedAt[i] = b.pending[id].connectedAt
	}

	ctx, cancel := context.WithTimeout(parent, b.flushTimeout)
	defer cancel()
	start := b.clock.Now()
	err := b.store.BatchUpdateWorkspaceAgentHeartbeats(ctx, database.BatchUpdateWorkspaceAgentHeartbeatsParams{
		ID:                     ids,
		LastConnectedAt:        connectedAt,
		LastConnectedReplicaID: b.replicaID,
		UpdatedAt:              dbtime.Time(start),
	})
	var res flushResult
	if err != nil {
		res.err = xerrors.Errorf("batch update workspace agent heartbeats: %w", err)
		// Retrying per agent during shutdown would turn one failed batch
		// into a burst of writes against a closing database.
		shutdown := b.ctx.Err() != nil
		if shutdown {
			res.err = closedError(res.err)
		}
		res.fallback = !shutdown
		b.log.Warn(ctx, "failed to write agent heartbeat batch",
			slog.F("count", len(ids)),
			slog.F("elapsed", b.clock.Since(start)),
			slog.F("fallback", res.fallback),
			slog.Error(err),
		)
	}
	for _, p := range b.pending {
		for _, w := range p.waiters {
			w <- res
		}
	}
	clear(b.pending)
}
