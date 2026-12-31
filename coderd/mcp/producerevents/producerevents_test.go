package producerevents_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/coderd/mcp/producerevents"
	"github.com/coder/coder/v2/testutil"
)

func TestRecordChatStatusChanges(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: owner.ID})
	dbgen.MCPEventOptIn(t, db, org.ID, owner.ID, mcp.EventChatStatusChanged)
	_ = dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "test-model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		IsDefault:            true,
		CompressionThreshold: 80,
	})
	store := producerevents.RecordChatStatusChanges(db)

	// Outside a transaction, the write and the event share a new one.
	chat := dbgen.Chat(t, store, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
		Status:            database.ChatStatusWaiting,
	})
	setStatus := func(db database.Store, status database.ChatStatus) error {
		_, err := db.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{ID: chat.ID, Status: status})
		return err
	}
	require.NoError(t, store.InTx(func(tx database.Store) error {
		if err := setStatus(tx, database.ChatStatusRunning); err != nil {
			return err
		}
		// A write that keeps the status adds no event.
		return setStatus(tx, database.ChatStatusRunning)
	}, nil))
	// A rolled back write leaves no event.
	errRollback := xerrors.New("roll back")
	require.ErrorIs(t, store.InTx(func(tx database.Store) error {
		if err := setStatus(tx, database.ChatStatusError); err != nil {
			return err
		}
		return errRollback
	}, nil), errRollback)
	require.NoError(t, setStatus(store, database.ChatStatusRequiresAction))
	_, err := store.UpdateChatStatus(ctx, database.UpdateChatStatusParams{ID: chat.ID, Status: database.ChatStatusWaiting})
	require.NoError(t, err)

	want := []string{"waiting", "running", "requires_action", "waiting"}
	var got []string
	testutil.Eventually(ctx, t, func(context.Context) bool {
		rows, err := db.GetMCPServerProducerEventsAfter(ctx, database.GetMCPServerProducerEventsAfterParams{
			EventType:    mcp.EventChatStatusChanged,
			CreatedAfter: time.Now().Add(-time.Hour),
			LimitCount:   10,
		})
		require.NoError(t, err)
		got = got[:0]
		for _, row := range rows {
			require.Equal(t, chat.ID, row.ResourceID)
			var data mcp.ChatStatusChangedData
			require.NoError(t, json.Unmarshal(row.Data, &data))
			got = append(got, data.Status)
		}
		return len(got) >= len(want)
	}, testutil.IntervalFast)
	require.Equal(t, want, got)
}
