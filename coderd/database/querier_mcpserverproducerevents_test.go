package database_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/testutil"
)

// readAllProducerEvents returns the visible events of one type. Visibility
// waits on every open transaction of the Postgres cluster, which includes
// transactions of parallel tests, so callers poll until rows appear.
func readAllProducerEvents(ctx context.Context, t *testing.T, db database.Store, eventType string) []database.MCPServerProducerEvent {
	t.Helper()
	rows, err := db.GetMCPServerProducerEventsAfter(ctx, database.GetMCPServerProducerEventsAfterParams{
		EventType:    eventType,
		CreatedAfter: time.Unix(0, 0),
		LimitCount:   100,
	})
	require.NoError(t, err)
	return rows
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

		var rows []database.MCPServerProducerEvent
		testutil.Eventually(ctx, t, func(context.Context) bool {
			rows = readAllProducerEvents(ctx, t, db, eventType)
			return len(rows) >= 3
		}, testutil.IntervalFast)
		require.Len(t, rows, 3)
		require.JSONEq(t, `{"status":"running"}`, string(rows[0].Data))
		require.JSONEq(t, `{"status":"waiting"}`, string(rows[1].Data))
		require.JSONEq(t, `{"status":"running"}`, string(rows[2].Data))
	})

	t.Run("SkipRepeatDeliveryOrder", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		eventType := "test.skip_repeat_order"
		resourceID := uuid.New()
		insert := func(status string) {
			t.Helper()
			require.NoError(t, db.InsertMCPServerProducerEvent(ctx, database.InsertMCPServerProducerEventParams{
				EventType:      eventType,
				OrganizationID: uuid.New(),
				OwnerID:        uuid.New(),
				ResourceID:     resourceID,
				Data:           []byte(`{"status":"` + status + `"}`),
				SkipRepeat:     true,
			}))
		}

		// The older transaction takes its xid first and writes its row
		// last, so the row ID order and the delivery order differ.
		older, err := sqlDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = older.Rollback() }()
		_, err = older.ExecContext(ctx, `SELECT pg_current_xact_id()`)
		require.NoError(t, err)
		insert("waiting")
		_, err = older.ExecContext(ctx, `
			INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data)
			VALUES ($1, $2, $3, $4, '{"status":"running"}')
		`, eventType, uuid.New(), uuid.New(), resourceID)
		require.NoError(t, err)
		require.NoError(t, older.Commit())

		// Readers delivered running, then waiting. A new running event is
		// a change from what they saw last, so it is written.
		insert("running")
		var rows []database.MCPServerProducerEvent
		testutil.Eventually(ctx, t, func(context.Context) bool {
			rows = readAllProducerEvents(ctx, t, db, eventType)
			return len(rows) >= 3
		}, testutil.IntervalFast)
		require.Len(t, rows, 3)
		require.JSONEq(t, `{"status":"running"}`, string(rows[0].Data))
		require.JSONEq(t, `{"status":"waiting"}`, string(rows[1].Data))
		require.JSONEq(t, `{"status":"running"}`, string(rows[2].Data))
	})
}
