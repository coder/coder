package database_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/mcp/producerevents"
	"github.com/coder/coder/v2/testutil"
)

// readProducerEvents numbers the committed events, as events/poll does, and
// returns those of one type after a position.
func readProducerEvents(ctx context.Context, db database.Store, eventType string, afterSeq int64) ([]database.MCPServerProducerEvent, error) {
	if _, err := producerevents.Number(ctx, db); err != nil {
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

		rows, err := readProducerEvents(ctx, db, eventType, 0)
		require.NoError(t, err)
		require.Len(t, rows, 3)
		require.JSONEq(t, `{"status":"running"}`, string(rows[0].Data))
		require.JSONEq(t, `{"status":"waiting"}`, string(rows[1].Data))
		require.JSONEq(t, `{"status":"running"}`, string(rows[2].Data))
	})

	// Writers commit in any order while several readers number and page at
	// the same time. Each reader must get every event once, in seq order.
	t.Run("ConcurrentReadersMissNothing", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)
		const (
			eventType  = "test.concurrent"
			writers    = 8
			perWriter  = 50
			readers    = 3
			wantEvents = writers * perWriter
		)
		var eg errgroup.Group
		for range writers {
			eg.Go(func() error {
				for range perWriter {
					if err := db.InTx(func(tx database.Store) error {
						if err := insertProducerEvent(ctx, tx, eventType, uuid.New()); err != nil {
							return err
						}
						// Another round trip with the event written
						// and not committed, so that commits overlap.
						_, err := tx.GetMCPServerProducerEventsHead(ctx)
						return err
					}, nil); err != nil {
						return err
					}
				}
				return nil
			})
		}
		for range readers {
			eg.Go(func() error {
				seen := make(map[int64]bool, wantEvents)
				var after int64
				for len(seen) < wantEvents {
					rows, err := readProducerEvents(ctx, db, eventType, after)
					if err != nil {
						return xerrors.Errorf("read after %d with %d of %d events: %w", after, len(seen), wantEvents, err)
					}
					for _, row := range rows {
						if seen[row.ID] {
							return xerrors.Errorf("event %d arrived twice", row.ID)
						}
						// The type is the only one here, so its
						// numbers have no gaps.
						if row.Seq.Int64 != after+1 {
							return xerrors.Errorf("event %d has seq %d after %d", row.ID, row.Seq.Int64, after)
						}
						seen[row.ID] = true
						after = row.Seq.Int64
					}
				}
				return nil
			})
		}
		require.NoError(t, eg.Wait())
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

		rows, err := readProducerEvents(ctx, db, eventType, 0)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, kept, rows[0].ResourceID)
		require.NoError(t, purge.Commit())

		head, err := db.GetMCPServerProducerEventsHead(ctx)
		require.NoError(t, err)
		require.Equal(t, database.GetMCPServerProducerEventsHeadRow{LastSeq: 1, MaxUnnumberedID: 0}, head)
	})

	// A poll that waited for the counter lock while another numbered its
	// events returns without numbering, even though a newer event waits.
	t.Run("SkipNumberedWhileWaiting", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		const eventType = "test.skip_numbered"
		first, later := uuid.New(), uuid.New()
		require.NoError(t, insertProducerEvent(ctx, db, eventType, first))
		var firstID int64
		require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT id FROM mcp_server_producer_events WHERE resource_id = $1`, first).Scan(&firstID))

		holder, err := sqlDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = holder.Rollback() }()
		var holderSeq int64
		require.NoError(t, holder.QueryRowContext(ctx, `SELECT last_seq FROM mcp_server_producer_event_counter FOR UPDATE`).Scan(&holderSeq))

		type result struct {
			seq int64
			err error
		}
		done := make(chan result, 1)
		go func() {
			seq, err := producerevents.Number(ctx, db)
			done <- result{seq: seq, err: err}
		}()
		require.True(t, testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			var waiting bool
			err := sqlDB.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database()
					AND pid <> pg_backend_pid()
					AND wait_event_type = 'Lock'
					AND query LIKE '%mcp_server_producer_event_counter%FOR UPDATE%'
			)`).Scan(&waiting)
			return err == nil && waiting
		}, testutil.IntervalFast, "Number does not wait for the counter lock"))

		holderSeq++
		_, err = holder.ExecContext(ctx, `UPDATE mcp_server_producer_events SET seq = $1 WHERE id = $2`, holderSeq, firstID)
		require.NoError(t, err)
		_, err = holder.ExecContext(ctx, `UPDATE mcp_server_producer_event_counter SET last_seq = $1`, holderSeq)
		require.NoError(t, err)
		require.NoError(t, insertProducerEvent(ctx, db, eventType, later))
		require.NoError(t, holder.Commit())

		var got result
		select {
		case got = <-done:
		case <-ctx.Done():
			t.Fatal("timed out waiting for Number")
		}
		require.NoError(t, got.err)
		require.Equal(t, holderSeq, got.seq)
		var laterSeq sql.NullInt64
		require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT seq FROM mcp_server_producer_events WHERE resource_id = $1`, later).Scan(&laterSeq))
		require.False(t, laterSeq.Valid, "the later event was numbered")

		seq, err := producerevents.Number(ctx, db)
		require.NoError(t, err)
		require.Equal(t, holderSeq+1, seq)
		rows, err := readProducerEvents(ctx, db, eventType, holderSeq)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, later, rows[0].ResourceID)
		require.Equal(t, holderSeq+1, rows[0].Seq.Int64)
	})
}
