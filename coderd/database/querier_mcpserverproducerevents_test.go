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

	t.Run("Truncated", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, _ := dbtestutil.NewDB(t)
		eventType := "test.truncated"
		require.NoError(t, db.InsertMCPServerProducerEvent(ctx, database.InsertMCPServerProducerEventParams{
			EventType:      eventType,
			OrganizationID: uuid.New(),
			OwnerID:        uuid.New(),
			ResourceID:     uuid.New(),
			Data:           []byte(`{}`),
		}))
		var rows []database.MCPServerProducerEvent
		testutil.Eventually(ctx, t, func(context.Context) bool {
			rows = readAllProducerEvents(ctx, t, db, eventType)
			return len(rows) == 1
		}, testutil.IntervalFast)
		row := rows[0]

		truncated := func(afterXid, afterID int64, createdAfter time.Time) bool {
			got, err := db.GetMCPServerProducerEventsTruncated(ctx, database.GetMCPServerProducerEventsTruncatedParams{
				EventType:    eventType,
				AfterXid:     afterXid,
				AfterID:      afterID,
				CreatedAfter: createdAfter,
			})
			require.NoError(t, err)
			return got
		}
		require.True(t, truncated(0, 0, row.CreatedAt.Add(time.Second)), "the next row is older than the window")
		require.False(t, truncated(0, 0, row.CreatedAt.Add(-time.Second)), "the next row is in the window")
		require.False(t, truncated(row.Xid, row.ID, row.CreatedAt.Add(time.Second)), "no row after the cursor")
	})
}
