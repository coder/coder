package producerevents_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/mcp/producerevents"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestRecordChatStatusChanges(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	ps := producerevents.RecordChatStatusChanges(pubsub.NewInMemory(), db, testutil.Logger(t))

	chat := codersdk.Chat{ID: uuid.New(), OrganizationID: uuid.New(), OwnerID: uuid.New(), Status: codersdk.ChatStatusRequiresAction}
	publish := func(kind codersdk.ChatWatchEventKind) {
		msg, err := json.Marshal(codersdk.ChatWatchEvent{Kind: kind, Chat: chat})
		require.NoError(t, err)
		require.NoError(t, ps.Publish(coderdpubsub.ChatWatchEventChannel(chat.OwnerID), msg))
	}
	publish(codersdk.ChatWatchEventKindTitleChange)
	publish(codersdk.ChatWatchEventKindStatusChange)

	var rows []database.MCPServerProducerEvent
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		var err error
		rows, err = db.GetMCPServerProducerEventsAfter(ctx, database.GetMCPServerProducerEventsAfterParams{
			EventType:    producerevents.ChatStatusChanged,
			CreatedAfter: time.Now().Add(-time.Hour),
			LimitCount:   10,
		})
		require.NoError(t, err)
		return len(rows) > 0
	}, testutil.IntervalFast)
	require.Len(t, rows, 1, "only the status_change event is recorded")
	require.Equal(t, chat.ID, rows[0].ResourceID)
	require.Equal(t, chat.OwnerID, rows[0].OwnerID)
	var data producerevents.ChatStatusChangedData
	require.NoError(t, json.Unmarshal(rows[0].Data, &data))
	require.Equal(t, string(codersdk.ChatStatusRequiresAction), data.Status)
}
