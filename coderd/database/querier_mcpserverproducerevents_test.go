package database_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/mcp/producerevents"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

// newNumberer returns a Numberer that the test closes when it ends.
func newNumberer(t *testing.T, db database.Store, clock quartz.Clock) *producerevents.Numberer {
	t.Helper()
	numberer := producerevents.NewNumberer(testutil.Logger(t), db, clock)
	t.Cleanup(numberer.Close)
	return numberer
}

type numberResult struct {
	seq int64
	err error
}

// goNumberCommitted calls NumberCommitted on a goroutine of its own.
func goNumberCommitted(ctx context.Context, numberer *producerevents.Numberer) <-chan numberResult {
	done := make(chan numberResult, 1)
	go func() {
		seq, err := numberer.NumberCommitted(ctx)
		done <- numberResult{seq, err}
	}()
	return done
}

// readProducerEvents numbers every committed event and returns those of one
// type after a position.
func readProducerEvents(ctx context.Context, t *testing.T, db database.Store, eventType string, afterSeq int64) ([]database.MCPServerProducerEvent, error) {
	if _, err := newNumberer(t, db, quartz.NewReal()).NumberCommitted(ctx); err != nil {
		return nil, err
	}
	return db.GetMCPServerProducerEventsAfter(ctx, database.GetMCPServerProducerEventsAfterParams{
		EventType:    eventType,
		AfterSeq:     afterSeq,
		CreatedAfter: time.Unix(0, 0),
		LimitCount:   100,
	})
}

func insertProducerEvent(ctx context.Context, db database.Store, eventType string, resourceID uuid.UUID) error {
	return db.InsertMCPServerProducerEvent(ctx, database.InsertMCPServerProducerEventParams{
		EventType:      eventType,
		OrganizationID: uuid.New(),
		OwnerID:        uuid.New(),
		ResourceID:     resourceID,
		Data:           json.RawMessage(`{}`),
	})
}

// insertProducerEventBacklog writes n events in one transaction, as writes
// do while no reader polls.
func insertProducerEventBacklog(ctx context.Context, t *testing.T, db database.Store, eventType string, n int) {
	t.Helper()
	require.NoError(t, db.InTx(func(tx database.Store) error {
		for range n {
			if err := insertProducerEvent(ctx, tx, eventType, uuid.New()); err != nil {
				return err
			}
		}
		return nil
	}, nil))
}

func countUnnumberedProducerEvents(ctx context.Context, t *testing.T, sqlDB *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM mcp_server_producer_events WHERE seq IS NULL`).Scan(&n))
	return n
}

// lockProducerEventCounter holds the counter lock, as another reader that
// numbers events does, until the returned transaction ends.
func lockProducerEventCounter(ctx context.Context, t *testing.T, sqlDB *sql.DB) *sql.Tx {
	t.Helper()
	holder, err := sqlDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = holder.Rollback() })
	_, err = holder.ExecContext(ctx, `SELECT FROM mcp_server_producer_event_counter FOR UPDATE`)
	require.NoError(t, err)
	return holder
}

// occurrences counts what has happened and wakes those that wait for it.
type occurrences struct {
	mu sync.Mutex
	n  int
	ch chan struct{}
}

func newOccurrences() *occurrences {
	return &occurrences{ch: make(chan struct{})}
}

func (o *occurrences) add() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.n++
	close(o.ch)
	o.ch = make(chan struct{})
}

func (o *occurrences) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.n
}

// wait returns once n occurrences have happened, or once stop is closed.
func (o *occurrences) wait(ctx context.Context, n int, stop <-chan struct{}) error {
	for {
		o.mu.Lock()
		if o.n >= n {
			o.mu.Unlock()
			return nil
		}
		ch := o.ch
		o.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stop:
			return nil
		case <-ch:
		}
	}
}

// failHeadStore fails one call of GetMCPServerProducerEventsHead: the
// failCall-th.
type failHeadStore struct {
	database.Store
	calls    atomic.Int32
	failCall int32
}

func (s *failHeadStore) GetMCPServerProducerEventsHead(ctx context.Context, upToID int64) (database.GetMCPServerProducerEventsHeadRow, error) {
	if s.calls.Add(1) == s.failCall {
		return database.GetMCPServerProducerEventsHeadRow{}, xerrors.New("injected failure")
	}
	return s.Store.GetMCPServerProducerEventsHead(ctx, upToID)
}

func TestMCPServerProducerEvents(t *testing.T) {
	t.Parallel()

	t.Run("SkipRepeat", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, _ := dbtestutil.NewDB(t)
		eventType := "test.skip_repeat"
		resourceID := uuid.New()
		insert := func(status string) {
			data, err := json.Marshal(map[string]string{"status": status})
			require.NoError(t, err)
			require.NoError(t, db.InsertMCPServerProducerEvent(ctx, database.InsertMCPServerProducerEventParams{
				EventType:      eventType,
				OrganizationID: uuid.New(),
				OwnerID:        uuid.New(),
				ResourceID:     resourceID,
				Data:           data,
				SkipRepeat:     true,
			}))
		}

		insert("running")
		insert("running") // Same as the latest event: skipped.
		insert("waiting")
		// Same as an earlier event but not the latest: written, so a chat
		// that goes back to running produces a second running event.
		insert("running")

		rows, err := readProducerEvents(ctx, t, db, eventType, 0)
		require.NoError(t, err)
		require.Len(t, rows, 3)
		require.JSONEq(t, `{"status":"running"}`, string(rows[0].Data))
		require.JSONEq(t, `{"status":"waiting"}`, string(rows[1].Data))
		require.JSONEq(t, `{"status":"running"}`, string(rows[2].Data))
	})

	// Writers, purges, readers that follow their cursors from the first
	// event, and readers that start from now run at the same time on two
	// connection pools, as on two coderd replicas. Some writes stay open
	// across polls, some roll back, and one writes more than a batch at
	// once. A logical clock orders what the test observes:
	//
	//   - Every reader gets each event at most once, in seq order, and no
	//     event that rolled back.
	//   - A reader that follows from the first event gets every committed
	//     event.
	//   - A reader that starts from now gets no event whose commit returned
	//     before it started, and every event whose insert began after its
	//     start returned. An event in between may go either way.
	//   - Once the writes end, every reader catches up within a bounded
	//     number of polls.
	//
	// The decisions come from the logged seed.
	t.Run("ConcurrentPolls", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		url, err := dbtestutil.Open(t)
		require.NoError(t, err)
		dbA, _, sqlDB := dbtestutil.NewDBWithSQLDB(t, dbtestutil.WithURL(url), dbtestutil.WithLazyPubsub())
		dbB, _ := dbtestutil.NewDB(t, dbtestutil.WithURL(url), dbtestutil.WithLazyPubsub())
		pools := []database.Store{dbA, dbB}
		// One numberer per pool, as each coderd has its own.
		numberers := []*producerevents.Numberer{
			newNumberer(t, dbA, quartz.NewReal()),
			newNumberer(t, dbB, quartz.NewReal()),
		}
		seed := time.Now().UnixNano()
		t.Logf("seed %d", seed)
		newRand := func(stream int) *rand.Rand {
			return rand.New(rand.NewPCG(uint64(seed), uint64(stream))) //nolint:gosec // The test decisions need no cryptographic randomness, and the values are positive.
		}

		const (
			eventType = "test.concurrent"
			// Events of another type, old enough for the purge, share the
			// counter and the numbering.
			oldEventType  = "test.concurrent.old"
			writers       = 6
			perWriter     = 60
			burst         = 1500
			followers     = 3
			starters      = 10
			maxCatchUp    = 200
			maxHeldPolls  = 3
			rollbackEvery = 10
		)
		// Every write and the burst count as one attempt each.
		const attempts = writers*perWriter + 1

		type event struct {
			insertStart int64
			commitAck   int64 // Zero when the write rolled back.
		}
		type reader struct {
			name     string
			starts   bool // Starts from now instead of from the first event.
			startAt  int64
			returnAt int64
			got      []database.MCPServerProducerEvent
		}
		var (
			tick     atomic.Int64
			eventsMu sync.Mutex
			events   = map[uuid.UUID]*event{}
			polls    = newOccurrences()
			tried    = newOccurrences()
			wrote    = make(chan struct{})
			writing  sync.WaitGroup
			readers  []*reader
		)
		errRollback := xerrors.New("roll back")
		track := func(id uuid.UUID) *event {
			e := &event{}
			eventsMu.Lock()
			events[id] = e
			eventsMu.Unlock()
			return e
		}
		eg, egCtx := errgroup.WithContext(ctx)

		for i := range writers {
			writing.Add(1)
			rng := newRand(i)
			eg.Go(func() error {
				defer writing.Done()
				for range perWriter {
					id := uuid.New()
					e := track(id)
					hold := rng.IntN(maxHeldPolls + 1)
					rollback := rng.IntN(rollbackEvery) == 0
					err := pools[rng.IntN(len(pools))].InTx(func(tx database.Store) error {
						e.insertStart = tick.Add(1)
						if err := insertProducerEvent(egCtx, tx, eventType, id); err != nil {
							return err
						}
						// Keep the event written and not committed while
						// readers poll.
						if err := polls.wait(egCtx, polls.count()+hold, nil); err != nil {
							return err
						}
						if rollback {
							return errRollback
						}
						return nil
					}, nil)
					switch {
					case errors.Is(err, errRollback):
					case err != nil:
						return xerrors.Errorf("write: %w", err)
					default:
						e.commitAck = tick.Add(1)
					}
					tried.add()
				}
				return nil
			})
		}

		// More than a batch at once, so numbering takes several batches
		// while readers start.
		writing.Add(1)
		burstRand := newRand(writers)
		eg.Go(func() error {
			defer writing.Done()
			if err := tried.wait(egCtx, burstRand.IntN(attempts/2), nil); err != nil {
				return err
			}
			ids := make([]uuid.UUID, burst)
			burstEvents := make([]*event, burst)
			for i := range ids {
				ids[i] = uuid.New()
				burstEvents[i] = track(ids[i])
			}
			start := tick.Add(1)
			err := dbA.InTx(func(tx database.Store) error {
				for _, id := range ids {
					if err := insertProducerEvent(egCtx, tx, eventType, id); err != nil {
						return err
					}
				}
				return nil
			}, nil)
			if err != nil {
				return xerrors.Errorf("write burst: %w", err)
			}
			ack := tick.Add(1)
			for _, e := range burstEvents {
				e.insertStart, e.commitAck = start, ack
			}
			tried.add()
			return nil
		})
		eg.Go(func() error {
			writing.Wait()
			close(wrote)
			return nil
		})
		writesEnded := func() bool {
			select {
			case <-wrote:
				return true
			default:
				return false
			}
		}

		// The retention purge deletes old events while readers number
		// them, and sometimes holds its rows across polls or rolls back.
		purgeRand := newRand(writers + 1)
		eg.Go(func() error {
			for !writesEnded() {
				_, err := sqlDB.ExecContext(egCtx, `
					INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, created_at)
					SELECT $1, gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), now() - interval '8 days'
					FROM generate_series(1, $2)`, oldEventType, 1+purgeRand.IntN(20))
				if err != nil {
					return xerrors.Errorf("write old events: %w", err)
				}
				hold := 1 + purgeRand.IntN(maxHeldPolls)
				rollback := purgeRand.IntN(2) == 0
				err = dbA.InTx(func(tx database.Store) error {
					_, err := tx.DeleteOldMCPServerProducerEvents(egCtx, database.DeleteOldMCPServerProducerEventsParams{
						BeforeTime: time.Now().Add(-database.MCPServerProducerEventsRetention),
						LimitCount: int32(1 + purgeRand.IntN(20)), //nolint:gosec // At most 20.
					})
					if err != nil {
						return err
					}
					// The readers stop polling once the writes have ended
					// and they have every event, so stop holding then too.
					if err := polls.wait(egCtx, polls.count()+hold, wrote); err != nil {
						return err
					}
					if rollback {
						return errRollback
					}
					return nil
				}, nil)
				if err != nil && !errors.Is(err, errRollback) {
					return xerrors.Errorf("purge: %w", err)
				}
			}
			return nil
		})

		// follow polls as events/poll does until the writes have ended and
		// the reader has every event.
		follow := func(r *reader, rng *rand.Rand, cursor int64) error {
			catchUp := 0
			for {
				replica := rng.IntN(len(pools))
				db := pools[replica]
				head, err := numberers[replica].Number(egCtx)
				if err != nil {
					return xerrors.Errorf("%s: number: %w", r.name, err)
				}
				limit := 1 + rng.IntN(50)
				rows, err := db.GetMCPServerProducerEventsAfter(egCtx, database.GetMCPServerProducerEventsAfterParams{
					EventType:    eventType,
					AfterSeq:     cursor,
					CreatedAfter: time.Unix(0, 0),
					LimitCount:   int32(limit), //nolint:gosec // At most 50.
				})
				if err != nil {
					return xerrors.Errorf("%s: read: %w", r.name, err)
				}
				next := cursor
				for _, row := range rows {
					r.got = append(r.got, row)
					next = row.Seq.Int64
				}
				// A short page moves the cursor to the head.
				if len(rows) < limit && next <= head {
					next = head
				}
				cursor = next
				polls.add()
				if len(rows) > 0 || !writesEnded() {
					continue
				}
				latest, err := db.GetMCPServerProducerEventsHead(egCtx, math.MaxInt64)
				if err != nil {
					return xerrors.Errorf("%s: head: %w", r.name, err)
				}
				if !latest.Pending && cursor >= latest.LastSeq {
					return nil
				}
				catchUp++
				if catchUp > maxCatchUp {
					return xerrors.Errorf("%s: not caught up after %d polls past the writes, at %d of %d", r.name, catchUp, cursor, latest.LastSeq)
				}
			}
		}
		for i := range followers {
			r := &reader{name: fmt.Sprintf("follower %d", i)}
			readers = append(readers, r)
			rng := newRand(100 + i)
			eg.Go(func() error { return follow(r, rng, 0) })
		}
		for i := range starters {
			r := &reader{name: fmt.Sprintf("starter %d", i), starts: true}
			readers = append(readers, r)
			rng := newRand(200 + i)
			eg.Go(func() error {
				if err := tried.wait(egCtx, rng.IntN(attempts), nil); err != nil {
					return err
				}
				r.startAt = tick.Add(1)
				cursor, err := numberers[rng.IntN(len(numberers))].NumberCommitted(egCtx)
				if err != nil {
					return xerrors.Errorf("%s: start: %w", r.name, err)
				}
				r.returnAt = tick.Add(1)
				return follow(r, rng, cursor)
			})
		}
		require.NoError(t, eg.Wait())

		committed := 0
		for _, e := range events {
			if e.commitAck != 0 {
				committed++
			}
		}
		t.Logf("%d events, %d committed, %d polls", len(events), committed, polls.count())
		for _, r := range readers {
			var lastSeq int64
			got := make(map[uuid.UUID]bool, len(r.got))
			for _, row := range r.got {
				e := events[row.ResourceID]
				require.NotNil(t, e, "%s got an event that no writer wrote", r.name)
				require.NotZero(t, e.commitAck, "%s got an event that rolled back", r.name)
				require.False(t, got[row.ResourceID], "%s got event %d twice", r.name, row.ID)
				require.Greater(t, row.Seq.Int64, lastSeq, "%s got event %d out of order", r.name, row.ID)
				if r.starts {
					require.Greater(t, e.commitAck, r.startAt, "%s got event %d, which committed before it started", r.name, row.ID)
				}
				got[row.ResourceID] = true
				lastSeq = row.Seq.Int64
			}
			for id, e := range events {
				if e.commitAck == 0 || got[id] {
					continue
				}
				if !r.starts || e.insertStart > r.returnAt {
					require.Failf(t, "event skipped", "%s did not get the event of resource %s (insert at %d, commit at %d, reader started at %d and returned at %d)",
						r.name, id, e.insertStart, e.commitAck, r.startAt, r.returnAt)
				}
			}
		}
	})

	// The retention purge can delete events that no reader has numbered. The
	// numbering must not wait for it.
	t.Run("PurgeInProgress", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		const eventType = "test.purge"
		purged, kept := uuid.New(), uuid.New()
		require.NoError(t, insertProducerEvent(ctx, db, eventType, purged))
		require.NoError(t, insertProducerEvent(ctx, db, eventType, kept))

		purge, err := sqlDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = purge.Rollback() }()
		_, err = purge.ExecContext(ctx, `DELETE FROM mcp_server_producer_events WHERE resource_id = $1`, purged)
		require.NoError(t, err)

		rows, err := readProducerEvents(ctx, t, db, eventType, 0)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, kept, rows[0].ResourceID)
		require.NoError(t, purge.Commit())

		head, err := db.GetMCPServerProducerEventsHead(ctx, math.MaxInt64)
		require.NoError(t, err)
		require.EqualValues(t, 1, head.LastSeq)
		require.False(t, head.Pending)
	})

	// A poll does not wait while another holds the counter lock. It returns
	// the last number given, and a later poll numbers the event.
	t.Run("LockHeld", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		const eventType = "test.lock_held"
		resourceID := uuid.New()
		require.NoError(t, insertProducerEvent(ctx, db, eventType, resourceID))

		holder := lockProducerEventCounter(ctx, t, sqlDB)
		// A poll that waited for the lock would fail with this deadline.
		shortCtx := testutil.Context(t, testutil.WaitShort)
		seq, err := newNumberer(t, db, quartz.NewMock(t)).Number(shortCtx)
		require.NoError(t, err)
		require.Zero(t, seq)
		require.Equal(t, 1, countUnnumberedProducerEvents(ctx, t, sqlDB), "the event was numbered while another held the lock")

		require.NoError(t, holder.Rollback())
		rows, err := readProducerEvents(ctx, t, db, eventType, seq)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, resourceID, rows[0].ResourceID)
		require.EqualValues(t, 1, rows[0].Seq.Int64)
	})

	// A reader that starts from now while another reader holds the counter
	// lock waits for it, and then starts after every event that committed
	// before it, here a backlog of more than one batch. Returning the last
	// number given instead would replay the backlog to the reader.
	t.Run("StartWaitsForLock", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		const backlog = 1500
		insertProducerEventBacklog(ctx, t, db, "test.start_waits", backlog)
		holder := lockProducerEventCounter(ctx, t, sqlDB)

		clock := quartz.NewMock(t)
		retry := clock.Trap().NewTimer("producerevents", "retry")
		defer retry.Close()
		done := goNumberCommitted(ctx, newNumberer(t, db, clock))

		retry.MustWait(ctx).MustRelease(ctx)
		require.NoError(t, holder.Rollback())
		_, w := clock.AdvanceNext()
		w.MustWait(ctx)
		res := testutil.RequireReceive(ctx, t, done)
		require.NoError(t, res.err)
		require.EqualValues(t, backlog, res.seq)
		require.Zero(t, countUnnumberedProducerEvents(ctx, t, sqlDB))
	})

	// A reader that starts from now waits only for events that committed
	// before it started. Under constant writes, newer events always wait for
	// a number, so waiting for them too could last until the wait bound.
	t.Run("StartIgnoresLaterEvents", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		const eventType = "test.start_ignores_later"
		before, later := uuid.New(), uuid.New()
		require.NoError(t, insertProducerEvent(ctx, db, eventType, before))
		holder := lockProducerEventCounter(ctx, t, sqlDB)

		clock := quartz.NewMock(t)
		retry := clock.Trap().NewTimer("producerevents", "retry")
		defer retry.Close()
		done := goNumberCommitted(ctx, newNumberer(t, db, clock))
		retry.MustWait(ctx).MustRelease(ctx)

		// The holder numbers the earlier event. Then a later event commits,
		// and another reader takes the lock before the retry.
		_, err := holder.ExecContext(ctx, `UPDATE mcp_server_producer_events SET seq = 1 WHERE resource_id = $1`, before)
		require.NoError(t, err)
		_, err = holder.ExecContext(ctx, `UPDATE mcp_server_producer_event_counter SET last_seq = 1`)
		require.NoError(t, err)
		require.NoError(t, holder.Commit())
		require.NoError(t, insertProducerEvent(ctx, db, eventType, later))
		lockProducerEventCounter(ctx, t, sqlDB)

		_, w := clock.AdvanceNext()
		w.MustWait(ctx)
		res := testutil.RequireReceive(ctx, t, done)
		require.NoError(t, res.err)
		require.EqualValues(t, 1, res.seq)
		require.Equal(t, 1, countUnnumberedProducerEvents(ctx, t, sqlDB))
	})

	// A reader that starts while a round runs waits for the next round: the
	// running round can miss events that committed after it started and
	// before the reader did. Readers that wait at the same time share it.
	t.Run("StartWaitsForLaterRound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		const eventType = "test.start_waits_for_later_round"
		first, later := uuid.New(), uuid.New()
		require.NoError(t, insertProducerEvent(ctx, db, eventType, first))
		holder := lockProducerEventCounter(ctx, t, sqlDB)

		clock := quartz.NewMock(t)
		retry := clock.Trap().NewTimer("producerevents", "retry")
		defer retry.Close()
		wait := clock.Trap().NewTimer("producerevents", "wait")
		defer wait.Close()
		numberer := newNumberer(t, db, clock)
		// The first reader starts a round, which waits for the lock.
		early := goNumberCommitted(ctx, numberer)
		wait.MustWait(ctx).MustRelease(ctx)
		retry.MustWait(ctx).MustRelease(ctx)

		// The holder numbers the first event, and the later event commits
		// before two more readers start. Another reader then takes the lock,
		// so the next round waits too.
		_, err := holder.ExecContext(ctx, `UPDATE mcp_server_producer_events SET seq = 1 WHERE resource_id = $1`, first)
		require.NoError(t, err)
		_, err = holder.ExecContext(ctx, `UPDATE mcp_server_producer_event_counter SET last_seq = 1`)
		require.NoError(t, err)
		require.NoError(t, holder.Commit())
		require.NoError(t, insertProducerEvent(ctx, db, eventType, later))
		holder = lockProducerEventCounter(ctx, t, sqlDB)
		late := []<-chan numberResult{goNumberCommitted(ctx, numberer), goNumberCommitted(ctx, numberer)}
		wait.MustWait(ctx).MustRelease(ctx)
		wait.MustWait(ctx).MustRelease(ctx)

		// The running round ends without the later event.
		_, w := clock.AdvanceNext()
		w.MustWait(ctx)
		res := testutil.RequireReceive(ctx, t, early)
		require.NoError(t, res.err)
		require.EqualValues(t, 1, res.seq)

		// The next round numbers it once the lock is free.
		retry.MustWait(ctx).MustRelease(ctx)
		require.NoError(t, holder.Rollback())
		_, w = clock.AdvanceNext()
		w.MustWait(ctx)
		for _, done := range late {
			res := testutil.RequireReceive(ctx, t, done)
			require.NoError(t, res.err)
			require.EqualValues(t, 2, res.seq)
		}
		require.Zero(t, countUnnumberedProducerEvents(ctx, t, sqlDB))
	})

	// A reader that starts from now returns an error, and no number, when
	// another reader holds the counter lock for too long.
	t.Run("StartTimesOut", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		require.NoError(t, insertProducerEvent(ctx, db, "test.start_times_out", uuid.New()))
		lockProducerEventCounter(ctx, t, sqlDB)

		clock := quartz.NewMock(t)
		retry := clock.Trap().NewTimer("producerevents", "retry")
		defer retry.Close()
		wait := clock.Trap().NewTimer("producerevents", "wait")
		defer wait.Close()
		done := goNumberCommitted(ctx, newNumberer(t, db, clock))
		waitCall := wait.MustWait(ctx)
		waitCall.MustRelease(ctx)

		// The round waits for the lock, which stays held past the wait
		// bound.
		call := retry.MustWait(ctx)
		d, w := clock.AdvanceNext()
		require.Equal(t, waitCall.Duration, d, "the next timer is not the wait bound")
		w.MustWait(ctx)
		call.MustRelease(ctx)
		res := testutil.RequireReceive(ctx, t, done)
		require.ErrorIs(t, res.err, producerevents.ErrNumberTimeout)
		require.Equal(t, 1, countUnnumberedProducerEvents(ctx, t, sqlDB))
	})

	// A round that fails gives no number to the readers that wait for it.
	// After a pause, the next round does.
	t.Run("StartRetriesFailedRound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		require.NoError(t, insertProducerEvent(ctx, db, "test.start_retries", uuid.New()))
		// The first call is the reader's own check, the second the round's.
		store := &failHeadStore{Store: db, failCall: 2}

		clock := quartz.NewMock(t)
		pause := clock.Trap().NewTimer("producerevents", "error")
		defer pause.Close()
		numberer := producerevents.NewNumberer(slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), store, clock)
		t.Cleanup(numberer.Close)
		done := goNumberCommitted(ctx, numberer)

		pause.MustWait(ctx).MustRelease(ctx)
		_, w := clock.AdvanceNext()
		w.MustWait(ctx)
		res := testutil.RequireReceive(ctx, t, done)
		require.NoError(t, res.err)
		require.EqualValues(t, 1, res.seq)
		require.Zero(t, countUnnumberedProducerEvents(ctx, t, sqlDB))
	})

	// The numberer also numbers on its own at an interval, so events do not
	// pile up while no reader polls.
	t.Run("IntervalRound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		insertProducerEventBacklog(ctx, t, db, "test.interval_round", 1500)

		clock := quartz.NewMock(t)
		newNumberer(t, db, clock)
		_, w := clock.AdvanceNext()
		w.MustWait(ctx)
		testutil.Eventually(ctx, t, func(context.Context) bool {
			return countUnnumberedProducerEvents(ctx, t, sqlDB) == 0
		}, testutil.IntervalFast)
	})

	// Close ends the calls that wait for a round.
	t.Run("CloseEndsStart", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		require.NoError(t, insertProducerEvent(ctx, db, "test.close_ends_start", uuid.New()))
		lockProducerEventCounter(ctx, t, sqlDB)

		clock := quartz.NewMock(t)
		retry := clock.Trap().NewTimer("producerevents", "retry")
		defer retry.Close()
		numberer := newNumberer(t, db, clock)
		done := goNumberCommitted(ctx, numberer)
		retry.MustWait(ctx).MustRelease(ctx)
		numberer.Close()
		res := testutil.RequireReceive(ctx, t, done)
		require.Error(t, res.err)
		require.Zero(t, res.seq)
	})

	// A reader that holds a cursor stops numbering a large backlog when its
	// time budget is used up, and the next poll numbers the rest. No event
	// is skipped.
	t.Run("NumberBudget", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		const backlog = 2500
		insertProducerEventBacklog(ctx, t, db, "test.number_budget", backlog)

		clock := quartz.NewMock(t)
		numberer := newNumberer(t, db, clock)
		budget := clock.Trap().Since("producerevents", "budget")
		done := make(chan numberResult, 1)
		go func() {
			seq, err := numberer.Number(ctx)
			done <- numberResult{seq, err}
		}()

		// Past the budget, and before the first round of the numberer.
		call := budget.MustWait(ctx)
		clock.Advance(time.Second).MustWait(ctx)
		call.MustRelease(ctx)
		res := testutil.RequireReceive(ctx, t, done)
		budget.Close()
		require.NoError(t, res.err)
		require.Greater(t, res.seq, int64(0))
		require.Less(t, res.seq, int64(backlog))
		require.Equal(t, backlog-int(res.seq), countUnnumberedProducerEvents(ctx, t, sqlDB))

		seq, err := numberer.Number(ctx)
		require.NoError(t, err)
		require.EqualValues(t, backlog, seq)
		var distinct, maxSeq int64
		require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT count(DISTINCT seq), max(seq) FROM mcp_server_producer_events`).Scan(&distinct, &maxSeq))
		require.EqualValues(t, backlog, distinct)
		require.EqualValues(t, backlog, maxSeq)
	})
}
