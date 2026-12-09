package mcp_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	mcpserver "github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/coderd/mcp/producerevents"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type testEventsListParams struct {
	mcp.ParamsBase
}

type testEventsListResult struct {
	mcp.ResultBase
	Events []mcpclient.EventType `json:"events"`
}

// connectEventsClient opens an MCP session that can send the events/*
// methods, with the same wire types as Coder's own events client.
func connectEventsClient(ctx context.Context, t *testing.T, url, token string) *mcp.ClientSession {
	t.Helper()
	httpClient := coderdtest.NewIsolatedHTTPClient(nil)
	httpClient.Transport = &headerRoundTripper{
		base:    httpClient.Transport,
		headers: map[string]string{"Authorization": "Bearer " + token},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "events-test", Version: "1.0.0"}, nil)
	require.NoError(t, mcp.AddSendingCustomMethod[*testEventsListParams, *testEventsListResult](client, "events/list"))
	require.NoError(t, mcp.AddSendingCustomMethod[*mcpclient.PollParams, *mcpclient.PollResult](client, "events/poll"))
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: httpClient}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func poll(ctx context.Context, t *testing.T, s *mcp.ClientSession, cursor *string, args map[string]any) *mcpclient.PollResult {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := mcp.CallCustomMethod[*mcpclient.PollParams, *mcpclient.PollResult](ctx, s, "events/poll", &mcpclient.PollParams{
		Name:      producerevents.WorkspaceBuildFailed,
		Arguments: args,
		Cursor:    cursor,
	})
	require.NoError(t, err)
	return res
}

// pollUntil polls from cursor until it has collected n events. Delivery
// waits for every older transaction in the Postgres cluster to end, so
// transactions of parallel tests can delay it.
func pollUntil(ctx context.Context, t *testing.T, s *mcp.ClientSession, cursor *string, args map[string]any, n int) ([]mcpclient.EventOccurrence, *string) {
	t.Helper()
	var events []mcpclient.EventOccurrence
	testutil.Eventually(ctx, t, func(context.Context) bool {
		res := poll(ctx, t, s, cursor, args)
		events = append(events, res.Events...)
		cursor = res.Cursor
		return len(events) >= n
	}, testutil.IntervalFast)
	require.Len(t, events, n)
	return events, cursor
}

func TestMCPHTTP_ProducerEvents_ExperimentOff(t *testing.T) {
	t.Parallel()
	client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: mcpDeploymentValues(t)})
	defer closer.Close()
	_ = coderdtest.CreateFirstUser(t, client)
	ctx := testutil.Context(t, testutil.WaitLong)

	session := connectEventsClient(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint, client.SessionToken())
	require.NotContains(t, session.InitializeResult().Capabilities.Extensions, mcpserver.EventsExtensionID)
	_, err := mcp.CallCustomMethod[*testEventsListParams, *testEventsListResult](ctx, session, "events/list", &testEventsListParams{})
	// The SDK refuses a method that no handler registered.
	require.ErrorContains(t, err, "unsupported")
}

func TestMCPHTTP_ProducerEvents(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database: db,
		Pubsub:   ps,
		DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
			dv.Experiments = []string{
				string(codersdk.ExperimentMCPServerHTTP),
				string(codersdk.ExperimentMCPServerProducerEvents),
			}
		}),
	})
	defer closer.Close()
	owner := coderdtest.CreateFirstUser(t, client)
	memberClient, member := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	ctx := testutil.Context(t, testutil.WaitLong)
	url := api.AccessURL.String() + mcpserver.MCPEndpoint

	ownerWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: owner.UserID}).Do()
	memberWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: member.ID}).Do()

	session := connectEventsClient(ctx, t, url, memberClient.SessionToken())
	require.Contains(t, session.InitializeResult().Capabilities.Extensions, mcpserver.EventsExtensionID)

	list, err := mcp.CallCustomMethod[*testEventsListParams, *testEventsListResult](ctx, session, "events/list", &testEventsListParams{})
	require.NoError(t, err)
	names := make([]string, 0, len(list.Events))
	for _, et := range list.Events {
		names = append(names, et.Name)
	}
	require.ElementsMatch(t, []string{producerevents.WorkspaceBuildFailed, producerevents.ChatStatusChanged}, names)

	// A null cursor starts from now.
	start := poll(ctx, t, session, nil, nil)
	require.Empty(t, start.Events)
	require.NotNil(t, start.Cursor)

	record := func(ws dbfake.WorkspaceResponse) {
		t.Helper()
		require.NoError(t, producerevents.RecordWorkspaceBuildFailed(ctx, db, ws.Workspace, ws.Build, "REQUIRED_TEMPLATE_VARIABLES"))
	}

	// Step: only readable events.
	{
		record(ownerWS)
		record(memberWS)
		// The member cannot read the owner's workspace, so only one event
		// arrives.
		events, cursor := pollUntil(ctx, t, session, start.Cursor, nil, 1)
		var data producerevents.WorkspaceBuildFailedData
		require.NoError(t, json.Unmarshal(events[0].Data, &data))
		require.Equal(t, memberWS.Workspace.ID, data.WorkspaceID)
		require.Equal(t, "REQUIRED_TEMPLATE_VARIABLES", data.ErrorCode)
		start.Cursor = cursor
	}

	// Step: argument filter.
	{
		otherWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: member.ID}).Do()
		record(otherWS)
		record(memberWS)
		events, cursor := pollUntil(ctx, t, session, start.Cursor, map[string]any{"workspace_id": memberWS.Workspace.ID.String()}, 1)
		require.Contains(t, string(events[0].Data), memberWS.Workspace.ID.String())
		start.Cursor = cursor
	}

	// Step: late commit is not skipped.
	{
		// T1 starts first and commits last. A (time, id) cursor would
		// move past T1's row once T2's row is read.
		tx, err := sqlDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		insertRaw(ctx, t, tx, memberWS)
		record(memberWS)

		blocked := poll(ctx, t, session, start.Cursor, nil)
		require.Empty(t, blocked.Events, "events wait while an older transaction is open")

		require.NoError(t, tx.Commit())
		events, _ := pollUntil(ctx, t, session, blocked.Cursor, nil, 2)
		// The row of the transaction that started first comes first.
		require.Less(t, events[0].EventID, events[1].EventID)
	}

	// Step: bad arguments.
	{
		_, err := mcp.CallCustomMethod[*mcpclient.PollParams, *mcpclient.PollResult](ctx, session, "events/poll", &mcpclient.PollParams{
			Name:      producerevents.WorkspaceBuildFailed,
			Arguments: map[string]any{"nope": "x"},
			Cursor:    start.Cursor,
		})
		require.ErrorContains(t, err, "unknown argument")
	}
}

func insertRaw(ctx context.Context, t *testing.T, tx *sql.Tx, ws dbfake.WorkspaceResponse) {
	t.Helper()
	data, err := json.Marshal(producerevents.WorkspaceBuildFailedData{WorkspaceID: ws.Workspace.ID, BuildID: uuid.New()})
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data) VALUES ($1, $2, $3, $4, $5)`,
		producerevents.WorkspaceBuildFailed, ws.Workspace.OrganizationID, ws.Workspace.OwnerID, ws.Workspace.ID, data)
	require.NoError(t, err)
}
