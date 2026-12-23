package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	mcpserver "github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/testutil"
)

// producerEventsDeploymentValues turns on the MCP HTTP endpoint and
// producer events.
func producerEventsDeploymentValues(t testing.TB) *codersdk.DeploymentValues {
	return coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
		dv.Experiments = []string{
			string(codersdk.ExperimentMCPServerHTTP),
			string(codersdk.ExperimentMCPServerProducerEvents),
		}
	})
}

// connectEvents opens a session with Coder's own events client, the one
// that Automations uses, so the tests check what that consumer sees.
func connectEvents(ctx context.Context, t *testing.T, url, token string) *mcpclient.EventsSession {
	t.Helper()
	session, err := mcpclient.ConnectEvents(ctx, slogtest.Make(t, nil), database.MCPServerConfig{
		Url:          url,
		AuthType:     "api_key",
		APIKeyHeader: codersdk.SessionTokenHeader,
		APIKeyValue:  token,
	}, nil, nil, coderdtest.NewIsolatedHTTPClient(nil))
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestMCPHTTP_ProducerEvents_List(t *testing.T) {
	t.Parallel()

	t.Run("ExperimentOff", func(t *testing.T) {
		t.Parallel()
		client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: mcpDeploymentValues(t)})
		defer closer.Close()
		_ = coderdtest.CreateFirstUser(t, client)
		ctx := testutil.Context(t, testutil.WaitLong)

		session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint, client.SessionToken())
		require.False(t, session.Supported())
	})

	t.Run("ExperimentOn", func(t *testing.T) {
		t.Parallel()
		client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: producerEventsDeploymentValues(t)})
		defer closer.Close()
		_ = coderdtest.CreateFirstUser(t, client)
		ctx := testutil.Context(t, testutil.WaitLong)

		session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint, client.SessionToken())
		require.True(t, session.Supported())
		types, err := session.List(ctx)
		require.NoError(t, err)
		names := make([]string, 0, len(types))
		for _, et := range types {
			names = append(names, et.Name)
		}
		require.Equal(t, []string{mcpserver.EventWorkspaceBuildCompleted, mcpserver.EventChatStatusChanged, mcpserver.EventChatAutomationRunCompleted}, names)
	})

	t.Run("ChatGPTToolset", func(t *testing.T) {
		t.Parallel()
		client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: producerEventsDeploymentValues(t)})
		defer closer.Close()
		_ = coderdtest.CreateFirstUser(t, client)
		ctx := testutil.Context(t, testutil.WaitLong)

		session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint+"?toolset=chatgpt", client.SessionToken())
		require.False(t, session.Supported(), "the ChatGPT toolset does not offer events")
	})
}

func TestMCPHTTP_ProducerEvents_Poll(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database:         db,
		Pubsub:           ps,
		DeploymentValues: producerEventsDeploymentValues(t),
	})
	defer closer.Close()
	owner := coderdtest.CreateFirstUser(t, client)
	memberClient, member := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	// Events wait for every older transaction of the shared Postgres
	// cluster, so each step gets its own timeout instead of sharing one.
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	ownerWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: owner.UserID}).Do()
	memberWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: member.ID}).Do()

	session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint, memberClient.SessionToken())

	// A null cursor starts from now.
	start, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted})
	require.NoError(t, err)
	require.Empty(t, start.Events)
	require.NotNil(t, start.Cursor)
	cursor := start.Cursor

	t.Log("Step: only events of readable workspaces arrive")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	insertBuildCompleted(ctx, t, db, ownerWS, mcpserver.WorkspaceBuildStatusFailed)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusFailed)
	events, cursor := pollUntil(ctx, t, session, cursor, nil, 1)
	require.Equal(t, memberWS.Workspace.ID, buildCompletedData(t, events[0]).WorkspaceID)

	t.Log("Step: arguments filter events")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	otherWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: member.ID}).Do()
	insertBuildCompleted(ctx, t, db, otherWS, mcpserver.WorkspaceBuildStatusFailed)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusFailed)
	events, cursor = pollUntil(ctx, t, session, cursor, map[string]any{
		"workspace_id": memberWS.Workspace.ID.String(),
		"status":       string(mcpserver.WorkspaceBuildStatusFailed),
	}, 1)
	data := buildCompletedData(t, events[0])
	require.Equal(t, memberWS.Workspace.ID, data.WorkspaceID)
	require.Equal(t, mcpserver.WorkspaceBuildStatusFailed, data.Status)

	t.Log("Step: a page holds at most maxEvents")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	var page mcpclient.PollResult
	testutil.Eventually(ctx, t, func(context.Context) bool {
		page, err = session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: cursor, MaxEvents: ptr.Ref[int64](1)})
		require.NoError(t, err)
		return len(page.Events) == 1
	}, testutil.IntervalFast)
	require.True(t, page.HasMore)
	_, cursor = pollUntil(ctx, t, session, page.Cursor, nil, 1)

	t.Log("Step: a row of a transaction that commits late is not skipped")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	// T1 takes its transaction ID first, T2 then writes and commits, and
	// T1 writes last. T1's row has the lower xid but the higher id, so a
	// reader in id order would deliver T2's row and then skip T1's.
	tx, err := sqlDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	// An open transaction holds back xmin for every test on the cluster.
	t.Cleanup(func() { _ = tx.Rollback() })
	_, err = tx.ExecContext(ctx, `SELECT pg_current_xact_id()`)
	require.NoError(t, err)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	blocked, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: cursor})
	require.NoError(t, err)
	require.Empty(t, blocked.Events, "events wait while an older transaction is open")
	_, err = tx.ExecContext(ctx,
		`INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data) VALUES ($1, $2, $3, $4, $5)`,
		mcpserver.EventWorkspaceBuildCompleted, memberWS.Workspace.OrganizationID, memberWS.Workspace.OwnerID, memberWS.Workspace.ID,
		buildCompletedJSON(t, memberWS, mcpserver.WorkspaceBuildStatusCanceled))
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	events, cursor = pollUntil(ctx, t, session, blocked.Cursor, nil, 2)
	require.Equal(t, mcpserver.WorkspaceBuildStatusCanceled, buildCompletedData(t, events[0]).Status,
		"the row of the transaction that started first comes first")
	require.Equal(t, mcpserver.WorkspaceBuildStatusSucceeded, buildCompletedData(t, events[1]).Status)

	t.Log("Step: an old row that the caller cannot read does not report truncated")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	_, err = sqlDB.ExecContext(ctx,
		`INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		mcpserver.EventWorkspaceBuildCompleted, ownerWS.Workspace.OrganizationID, ownerWS.Workspace.OwnerID, ownerWS.Workspace.ID,
		buildCompletedJSON(t, ownerWS, mcpserver.WorkspaceBuildStatusFailed), time.Now().Add(-2*time.Hour))
	require.NoError(t, err)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	// The member's row was written after the hidden row, so the poll that
	// returns it has the hidden row in view too.
	testutil.Eventually(ctx, t, func(context.Context) bool {
		res, err := session.Poll(ctx, mcpclient.PollParams{
			Name:     mcpserver.EventWorkspaceBuildCompleted,
			Cursor:   cursor,
			MaxAgeMs: ptr.Ref(time.Hour.Milliseconds()),
		})
		require.NoError(t, err)
		require.False(t, res.Truncated, "a hidden row reports nothing")
		if len(res.Events) == 0 {
			return false
		}
		cursor = res.Cursor
		return true
	}, testutil.IntervalFast)

	t.Log("Step: a row older than maxAgeMs is skipped and reported as truncated")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	_, err = sqlDB.ExecContext(ctx,
		`INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		mcpserver.EventWorkspaceBuildCompleted, memberWS.Workspace.OrganizationID, memberWS.Workspace.OwnerID, memberWS.Workspace.ID,
		buildCompletedJSON(t, memberWS, mcpserver.WorkspaceBuildStatusFailed), time.Now().Add(-2*time.Hour))
	require.NoError(t, err)
	testutil.Eventually(ctx, t, func(context.Context) bool {
		res, err := session.Poll(ctx, mcpclient.PollParams{
			Name:     mcpserver.EventWorkspaceBuildCompleted,
			Cursor:   cursor,
			MaxAgeMs: ptr.Ref(time.Hour.Milliseconds()),
		})
		require.NoError(t, err)
		require.Empty(t, res.Events)
		return res.Truncated
	}, testutil.IntervalFast)

	t.Log("Step: bad arguments are refused")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	_, err = session.Poll(ctx, mcpclient.PollParams{
		Name:      mcpserver.EventWorkspaceBuildCompleted,
		Arguments: map[string]any{"status": "running"},
		Cursor:    cursor,
	})
	var eventsErr *mcpclient.EventsError
	require.ErrorAs(t, err, &eventsErr)
	require.EqualValues(t, -32602, eventsErr.Code)

	t.Log("Step: a cursor older than the retention reports truncated")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	current, err := mcpserver.DecodeEventCursor(*cursor)
	require.NoError(t, err)
	// Its rows can have been purged, so the first row after it proves
	// nothing.
	current.At = current.At.Add(-database.MCPServerProducerEventsRetention - time.Hour)
	stale := current.Encode()
	res, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: &stale})
	require.NoError(t, err)
	require.True(t, res.Truncated)
	res, err = session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: res.Cursor})
	require.NoError(t, err)
	require.False(t, res.Truncated, "the cursor returned with truncated is current")

	t.Log("Step: polls and deliveries are measured")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	latency := promhelp.HistogramValue(t, api.PrometheusRegistry, "coderd_mcp_producer_events_created_to_delivered_seconds",
		prometheus.Labels{"event_type": mcpserver.EventWorkspaceBuildCompleted})
	require.NotNil(t, latency)
	require.GreaterOrEqual(t, latency.GetSampleCount(), uint64(5), "one sample per delivered event")
	failed := promhelp.HistogramValue(t, api.PrometheusRegistry, "coderd_mcp_producer_events_poll_duration_seconds",
		prometheus.Labels{"event_type": mcpserver.EventWorkspaceBuildCompleted, "result": "invalid_params"})
	require.NotNil(t, failed)
	require.EqualValues(t, 1, failed.GetSampleCount(), "the poll with bad arguments")
}

func TestMCPHTTP_ProducerEvents_PollRequiresMcpName(t *testing.T) {
	t.Parallel()
	client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: producerEventsDeploymentValues(t)})
	t.Cleanup(func() { _ = closer.Close() })
	_ = coderdtest.CreateFirstUser(t, client)

	body := `{"jsonrpc":"2.0","id":7,"method":"events/poll","params":{"name":"workspace.build.completed","arguments":{},"cursor":null}}`
	for _, tc := range []struct {
		name    string
		body    string
		mcpName string
	}{
		{name: "Missing", body: body},
		{name: "Mismatch", body: body, mcpName: "chat.status_changed"},
		{
			// The SDK reads only the exact key "name", so a key that
			// differs in case must not satisfy the check.
			name:    "KeyCase",
			body:    `{"jsonrpc":"2.0","id":7,"method":"events/poll","params":{"name":"chat.status_changed","NAME":"workspace.build.completed","arguments":{},"cursor":null}}`,
			mcpName: "workspace.build.completed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, api.AccessURL.String()+mcpserver.MCPEndpoint, strings.NewReader(tc.body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set(codersdk.SessionTokenHeader, client.SessionToken())
			req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
			req.Header.Set("Mcp-Method", "events/poll")
			if tc.mcpName != "" {
				req.Header.Set("Mcp-Name", tc.mcpName)
			}
			resp, err := coderdtest.NewIsolatedHTTPClient(nil).Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			var msg struct {
				ID    int `json:"id"`
				Error struct {
					Code int `json:"code"`
				} `json:"error"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&msg))
			require.Equal(t, 7, msg.ID)
			require.Equal(t, -32020, msg.Error.Code)
		})
	}
}

func buildCompletedJSON(t *testing.T, ws dbfake.WorkspaceResponse, status mcpserver.WorkspaceBuildStatus) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(mcpserver.WorkspaceBuildCompletedData{
		WorkspaceID: ws.Workspace.ID,
		TemplateID:  ws.Workspace.TemplateID,
		BuildID:     uuid.New(),
		BuildNumber: ws.Build.BuildNumber,
		Transition:  string(ws.Build.Transition),
		Status:      status,
	})
	require.NoError(t, err)
	return data
}

func insertBuildCompleted(ctx context.Context, t *testing.T, db database.Store, ws dbfake.WorkspaceResponse, status mcpserver.WorkspaceBuildStatus) {
	t.Helper()
	require.NoError(t, db.InsertMCPServerProducerEvent(ctx, database.InsertMCPServerProducerEventParams{
		EventType:      mcpserver.EventWorkspaceBuildCompleted,
		OrganizationID: ws.Workspace.OrganizationID,
		OwnerID:        ws.Workspace.OwnerID,
		ResourceID:     ws.Workspace.ID,
		Data:           buildCompletedJSON(t, ws, status),
	}))
}

func buildCompletedData(t *testing.T, e mcpclient.EventOccurrence) mcpserver.WorkspaceBuildCompletedData {
	t.Helper()
	var d mcpserver.WorkspaceBuildCompletedData
	require.NoError(t, json.Unmarshal(e.Data, &d))
	return d
}

// pollUntil polls workspace.build.completed with pollEventsUntil.
func pollUntil(ctx context.Context, t *testing.T, s *mcpclient.EventsSession, cursor *string, args map[string]any, n int) ([]mcpclient.EventOccurrence, *string) {
	t.Helper()
	return pollEventsUntil(ctx, t, s, mcpserver.EventWorkspaceBuildCompleted, cursor, args, n)
}

// pollEventsUntil polls name from cursor until it has collected n events.
// Delivery waits for every older transaction in the Postgres cluster to end,
// so transactions of parallel tests can delay it.
func pollEventsUntil(ctx context.Context, t *testing.T, s *mcpclient.EventsSession, name string, cursor *string, args map[string]any, n int) ([]mcpclient.EventOccurrence, *string) {
	t.Helper()
	var events []mcpclient.EventOccurrence
	testutil.Eventually(ctx, t, func(context.Context) bool {
		res, err := s.Poll(ctx, mcpclient.PollParams{Name: name, Arguments: args, Cursor: cursor})
		require.NoError(t, err)
		events = append(events, res.Events...)
		cursor = res.Cursor
		return len(events) >= n
	}, testutil.IntervalFast)
	require.Len(t, events, n)
	return events, cursor
}

// fakeEventSource serves a fixed head and page.
type fakeEventSource struct {
	head    mcpserver.EventHead
	page    mcpserver.EventPage
	readErr error
}

func (f *fakeEventSource) Head(context.Context) (mcpserver.EventHead, error) {
	return f.head, nil
}

func (f *fakeEventSource) Read(context.Context, mcpserver.EventReadParams) (mcpserver.EventPage, error) {
	return f.page, f.readErr
}

// TestProducerEventsPollCursor checks the cursor that events/poll returns
// against the head, without a database.
func TestProducerEventsPollCursor(t *testing.T) {
	t.Parallel()
	after := mcpserver.EventCursor{Xid: 100, ID: 5}
	afterStr := after.Encode()

	poll := func(t *testing.T, src *fakeEventSource) (mcpclient.PollResult, error) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitShort)
		srv, err := mcpserver.NewServer(slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), mcpserver.WithEvents())
		require.NoError(t, err)
		require.NoError(t, srv.RegisterEvents(ctx, src, nil))
		httpSrv := httptest.NewServer(srv)
		t.Cleanup(httpSrv.Close)
		session := connectEvents(ctx, t, httpSrv.URL, "unused")
		return session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: &afterStr})
	}
	decode := func(t *testing.T, res mcpclient.PollResult) mcpserver.EventCursor {
		t.Helper()
		require.NotNil(t, res.Cursor)
		c, err := mcpserver.DecodeEventCursor(*res.Cursor)
		require.NoError(t, err)
		return c
	}

	t.Run("MovesToHead", func(t *testing.T) {
		t.Parallel()
		src := &fakeEventSource{
			head: mcpserver.EventHead{Cursor: mcpserver.EventCursor{Xid: 200}, NextXid: 210},
			page: mcpserver.EventPage{Next: after},
		}
		res, err := poll(t, src)
		require.NoError(t, err)
		require.Equal(t, int64(200), decode(t, res).Xid)
	})

	t.Run("StaysPastHead", func(t *testing.T) {
		t.Parallel()
		// A row of a transaction newer than the head was read. Moving
		// back to the head would deliver it again.
		next := mcpserver.EventCursor{Xid: 205, ID: 9}
		src := &fakeEventSource{
			head: mcpserver.EventHead{Cursor: mcpserver.EventCursor{Xid: 200}, NextXid: 210},
			page: mcpserver.EventPage{Next: next},
		}
		res, err := poll(t, src)
		require.NoError(t, err)
		got := decode(t, res)
		require.Equal(t, next.Xid, got.Xid)
		require.Equal(t, next.ID, got.ID)
	})

	t.Run("ForeignCursor", func(t *testing.T) {
		t.Parallel()
		// After a restore the cluster's xids restart below the cursor.
		src := &fakeEventSource{head: mcpserver.EventHead{Cursor: mcpserver.EventCursor{Xid: 40}, NextXid: 50}}
		res, err := poll(t, src)
		require.NoError(t, err)
		require.True(t, res.Truncated)
		require.Equal(t, int64(40), decode(t, res).Xid)
	})

	t.Run("InternalError", func(t *testing.T) {
		t.Parallel()
		src := &fakeEventSource{
			head:    mcpserver.EventHead{Cursor: mcpserver.EventCursor{Xid: 200}, NextXid: 210},
			readErr: xerrors.New("pq: secret detail"),
		}
		_, err := poll(t, src)
		var eventsErr *mcpclient.EventsError
		require.ErrorAs(t, err, &eventsErr)
		require.EqualValues(t, -32603, eventsErr.Code)
		require.NotContains(t, eventsErr.Message, "secret")
	})
}

// TestMCPHTTP_ProducerEvents_BuildCompleted checks that real builds record
// workspace.build.completed with the right status.
func TestMCPHTTP_ProducerEvents_BuildCompleted(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	client, closeDaemon := coderdtest.NewWithProvisionerCloser(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   ps,
		IncludeProvisionerDaemon: true,
		DeploymentValues:         producerEventsDeploymentValues(t),
	})
	t.Cleanup(func() { _ = closeDaemon.Close() })
	owner := coderdtest.CreateFirstUser(t, client)
	// Events wait for every older transaction of the shared Postgres
	// cluster, so each step gets its own timeout instead of sharing one.
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	session := connectEvents(ctx, t, client.URL.String()+mcpserver.MCPEndpoint, client.SessionToken())
	start, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted})
	require.NoError(t, err)

	awaitBuildEvent := func(ws codersdk.Workspace, build codersdk.WorkspaceBuild) mcpserver.WorkspaceBuildCompletedData {
		t.Helper()
		events, _ := pollUntil(ctx, t, session, start.Cursor, map[string]any{"workspace_id": ws.ID.String()}, 1)
		data := buildCompletedData(t, events[0])
		require.Equal(t, build.ID, data.BuildID)
		require.Equal(t, ws.TemplateID, data.TemplateID)
		require.Equal(t, string(build.Transition), data.Transition)
		return data
	}

	t.Log("Step: a successful build records succeeded")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	okWS := coderdtest.CreateWorkspace(t, client, template.ID)
	okBuild := coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, okWS.LatestBuild.ID)
	require.Equal(t, mcpserver.WorkspaceBuildStatusSucceeded, awaitBuildEvent(okWS, okBuild).Status)

	t.Log("Step: a failed build records failed")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	failVersion := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, &echo.Responses{
		Parse:          echo.ParseComplete,
		ProvisionInit:  echo.InitComplete,
		ProvisionPlan:  echo.PlanComplete,
		ProvisionApply: echo.ApplyFailed,
		ProvisionGraph: echo.GraphComplete,
	})
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, failVersion.ID)
	failTemplate := coderdtest.CreateTemplate(t, client, owner.OrganizationID, failVersion.ID)
	failWS := coderdtest.CreateWorkspace(t, client, failTemplate.ID)
	failBuild := coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, failWS.LatestBuild.ID)
	require.Equal(t, codersdk.WorkspaceStatusFailed, failBuild.Status)
	require.Equal(t, mcpserver.WorkspaceBuildStatusFailed, awaitBuildEvent(failWS, failBuild).Status)

	t.Log("Step: canceling a build that no provisioner picked up records canceled")
	ctx = testutil.Context(t, testutil.WaitSuperLong)
	require.NoError(t, closeDaemon.Close())
	_, err = sqlDB.ExecContext(ctx, `DELETE FROM provisioner_daemons`)
	require.NoError(t, err)
	stopBuild, err := client.CreateWorkspaceBuild(ctx, okWS.ID, codersdk.CreateWorkspaceBuildRequest{Transition: codersdk.WorkspaceTransitionStop})
	require.NoError(t, err)
	require.NoError(t, client.CancelWorkspaceBuild(ctx, stopBuild.ID, codersdk.CancelWorkspaceBuildParams{
		ExpectStatus: codersdk.CancelWorkspaceBuildStatusPending,
	}))
	events, _ := pollUntil(ctx, t, session, start.Cursor, map[string]any{
		"workspace_id": okWS.ID.String(),
		"status":       string(mcpserver.WorkspaceBuildStatusCanceled),
	}, 1)
	data := buildCompletedData(t, events[0])
	require.Equal(t, stopBuild.ID, data.BuildID)
	require.Equal(t, string(codersdk.WorkspaceTransitionStop), data.Transition)
}

func TestMCPHTTP_ProducerEvents_ChatStatus(t *testing.T) {
	t.Parallel()
	client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: producerEventsDeploymentValues(t)})
	t.Cleanup(func() { _ = closer.Close() })
	owner := coderdtest.CreateFirstUser(t, client)
	memberClient, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	_ = coderdtest.CreateOpenAICompatChatModel(t, codersdk.NewExperimentalClient(client), "")

	session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint, memberClient.SessionToken())
	start, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventChatStatusChanged})
	require.NoError(t, err)

	// Chats are created through the API, so chatd's status writes record
	// the events.
	createChat := func(c *codersdk.Client) codersdk.Chat {
		t.Helper()
		chat, err := codersdk.NewExperimentalClient(c).CreateChat(ctx, codersdk.CreateChatRequest{
			OrganizationID: owner.OrganizationID,
			Content:        []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: "hello"}},
		})
		require.NoError(t, err)
		return chat
	}
	ownerChat := createChat(client)
	memberChat := createChat(memberClient)

	// The owner's chat was created first, so its events come first. The
	// member cannot read it, so every event is about the member's chat.
	var events []mcpclient.EventOccurrence
	cursor := start.Cursor
	testutil.Eventually(ctx, t, func(context.Context) bool {
		res, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventChatStatusChanged, Cursor: cursor})
		require.NoError(t, err)
		events = append(events, res.Events...)
		cursor = res.Cursor
		return len(events) >= 1
	}, testutil.IntervalFast)
	for _, e := range events {
		var data mcpserver.ChatStatusChangedData
		require.NoError(t, json.Unmarshal(e.Data, &data))
		require.Equal(t, memberChat.ID, data.ChatID)
		require.True(t, database.ChatStatus(data.Status).Valid(), "status %q", data.Status)
	}

	// The owner's chat committed its events before the member's chat was
	// created, so they are in the outbox below the cursor the member
	// reached: the read filter hid them.
	//nolint:gocritic // The test reads the outbox directly.
	rows, err := api.Database.GetMCPServerProducerEventsAfter(dbauthz.AsSystemRestricted(ctx), database.GetMCPServerProducerEventsAfterParams{
		EventType:    mcpserver.EventChatStatusChanged,
		CreatedAfter: time.Now().Add(-time.Hour),
		LimitCount:   100,
	})
	require.NoError(t, err)
	var ownerRows int
	for _, row := range rows {
		if row.ResourceID == ownerChat.ID {
			ownerRows++
		}
	}
	require.Positive(t, ownerRows, "the owner's chat recorded events")
}

// TestMCPHTTP_ProducerEvents_ChatAutomationRun checks that runs record
// chat_automation.run.completed, and that a caller sees only the runs of
// automations it can read.
func TestMCPHTTP_ProducerEvents_ChatAutomationRun(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	values := producerEventsDeploymentValues(t)
	values.Experiments = append(values.Experiments, string(codersdk.ExperimentChatAutomations))
	client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database:         db,
		Pubsub:           ps,
		DeploymentValues: values,
		// An accepted run sends to an idle chat, and no turn starts.
		ChatWorkerDisabled: true,
	})
	t.Cleanup(func() { _ = closer.Close() })
	owner := coderdtest.CreateFirstUser(t, client)
	memberClient, member := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	provider := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		OrganizationID: owner.OrganizationID, AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true}, IsDefault: true,
	})
	// schedule seeds an enabled schedule of ownerID. Without a target chat,
	// a run is refused as target_unavailable.
	schedule := func(ownerID uuid.UUID, withTarget bool) database.ChatAutomation {
		seed := database.ChatAutomation{OrganizationID: owner.OrganizationID, OwnerID: ownerID, Enabled: true}
		if withTarget {
			chat := dbgen.Chat(t, db, database.Chat{OrganizationID: owner.OrganizationID, OwnerID: ownerID, LastModelConfigID: model.ID})
			seed.TargetChatID = uuid.NullUUID{UUID: chat.ID, Valid: true}
		}
		return dbgen.ChatAutomation(t, db, seed)
	}
	ownerAutomation := schedule(owner.UserID, true)
	memberAccepted := schedule(member.ID, true)
	memberRefused := schedule(member.ID, false)

	endpoint := api.AccessURL.String() + mcpserver.MCPEndpoint
	ownerSession := connectEvents(ctx, t, endpoint, client.SessionToken())
	memberSession := connectEvents(ctx, t, endpoint, memberClient.SessionToken())
	start, err := memberSession.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventChatAutomationRunCompleted})
	require.NoError(t, err)

	run := func(c *codersdk.Client, a database.ChatAutomation, want codersdk.ChatAutomationRunOutcome) {
		t.Helper()
		result, err := codersdk.NewExperimentalClient(c).RunChatAutomation(ctx, owner.OrganizationID, a.ID)
		require.NoError(t, err)
		require.Equal(t, want, result.Outcome)
	}
	run(client, ownerAutomation, codersdk.ChatAutomationRunOutcomeAccepted)
	run(memberClient, memberAccepted, codersdk.ChatAutomationRunOutcomeAccepted)
	run(memberClient, memberRefused, codersdk.ChatAutomationRunOutcomeRefused)

	runData := func(e mcpclient.EventOccurrence) mcpserver.ChatAutomationRunCompletedData {
		t.Helper()
		var d mcpserver.ChatAutomationRunCompletedData
		require.NoError(t, json.Unmarshal(e.Data, &d))
		return d
	}

	t.Log("Step: the member sees the runs of its own automations only")
	events, _ := pollEventsUntil(ctx, t, memberSession, mcpserver.EventChatAutomationRunCompleted, start.Cursor, nil, 2)
	require.Equal(t, mcpserver.ChatAutomationRunCompletedData{
		AutomationID: memberAccepted.ID,
		Trigger:      mcpserver.ChatAutomationRunTriggerRunNow,
		Outcome:      string(database.ChatAutomationRunOutcomeAccepted),
		ChatID:       &memberAccepted.TargetChatID.UUID,
	}, runData(events[0]))
	require.Equal(t, mcpserver.ChatAutomationRunCompletedData{
		AutomationID: memberRefused.ID,
		Trigger:      mcpserver.ChatAutomationRunTriggerRunNow,
		Outcome:      string(database.ChatAutomationRunOutcomeRefused),
		Reason:       "target_unavailable",
	}, runData(events[1]))

	t.Log("Step: arguments filter runs")
	events, _ = pollEventsUntil(ctx, t, memberSession, mcpserver.EventChatAutomationRunCompleted, start.Cursor, map[string]any{
		"trigger": string(mcpserver.ChatAutomationRunTriggerRunNow),
		"outcome": string(database.ChatAutomationRunOutcomeRefused),
	}, 1)
	require.Equal(t, memberRefused.ID, runData(events[0]).AutomationID)

	t.Log("Step: the owner's run was recorded, so the member's read filter hid it")
	events, _ = pollEventsUntil(ctx, t, ownerSession, mcpserver.EventChatAutomationRunCompleted, start.Cursor, map[string]any{
		"automation_id": ownerAutomation.ID.String(),
	}, 1)
	require.Equal(t, ownerAutomation.ID, runData(events[0]).AutomationID)
}

// TestMCPHTTP_ProducerEvents_ExperimentOff checks that no producer writes
// to the outbox while the experiment is off.
func TestMCPHTTP_ProducerEvents_ExperimentOff(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	client, closeDaemon := coderdtest.NewWithProvisionerCloser(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   ps,
		IncludeProvisionerDaemon: true,
		DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
			dv.Experiments = []string{string(codersdk.ExperimentChatAutomations)}
		}),
	})
	t.Cleanup(func() { _ = closeDaemon.Close() })
	owner := coderdtest.CreateFirstUser(t, client)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	t.Log("Step: a chat is created, which sets its status")
	_ = coderdtest.CreateOpenAICompatChatModel(t, codersdk.NewExperimentalClient(client), "")
	_, err := codersdk.NewExperimentalClient(client).CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: owner.OrganizationID,
		Content:        []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: "hello"}},
	})
	require.NoError(t, err)

	t.Log("Step: a chat automation run is recorded")
	// Without a target chat the run is refused, which records it.
	automation := dbgen.ChatAutomation(t, db, database.ChatAutomation{OrganizationID: owner.OrganizationID, OwnerID: owner.UserID, Enabled: true})
	runResult, err := codersdk.NewExperimentalClient(client).RunChatAutomation(ctx, owner.OrganizationID, automation.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.ChatAutomationRunOutcomeRefused, runResult.Outcome)

	t.Log("Step: a build succeeds and a build fails")
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	okWS := coderdtest.CreateWorkspace(t, client, template.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, okWS.LatestBuild.ID)
	failVersion := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, &echo.Responses{
		Parse:          echo.ParseComplete,
		ProvisionInit:  echo.InitComplete,
		ProvisionPlan:  echo.PlanComplete,
		ProvisionApply: echo.ApplyFailed,
		ProvisionGraph: echo.GraphComplete,
	})
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, failVersion.ID)
	failTemplate := coderdtest.CreateTemplate(t, client, owner.OrganizationID, failVersion.ID)
	failWS := coderdtest.CreateWorkspace(t, client, failTemplate.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, failWS.LatestBuild.ID)

	t.Log("Step: a build that no provisioner picked up is canceled")
	require.NoError(t, closeDaemon.Close())
	_, err = sqlDB.ExecContext(ctx, `DELETE FROM provisioner_daemons`)
	require.NoError(t, err)
	stopBuild, err := client.CreateWorkspaceBuild(ctx, okWS.ID, codersdk.CreateWorkspaceBuildRequest{Transition: codersdk.WorkspaceTransitionStop})
	require.NoError(t, err)
	require.NoError(t, client.CancelWorkspaceBuild(ctx, stopBuild.ID, codersdk.CancelWorkspaceBuildParams{
		ExpectStatus: codersdk.CancelWorkspaceBuildStatusPending,
	}))

	// Each producer writes in the transaction of its change, which has
	// committed, so a plain count sees every row.
	var count int
	require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM mcp_server_producer_events`).Scan(&count))
	require.Zero(t, count)
}

// TestMCPServerProducerEventsPendingAge checks the query behind the stall
// monitor: a committed event that an older open transaction holds back
// reports its age, and 0 once the transaction ends.
func TestMCPServerProducerEventsPendingAge(t *testing.T) {
	t.Parallel()
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitSuperLong)

	holder, err := sqlDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	// Take a transaction ID, which holds back every later row.
	_, err = holder.ExecContext(ctx, `SELECT pg_current_xact_id()`)
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `
		INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, created_at)
		VALUES ($1, $2, $3, $4, now() - interval '1 hour')
	`, mcpserver.EventWorkspaceBuildCompleted, uuid.New(), uuid.New(), uuid.New())
	require.NoError(t, err)

	age, err := db.GetMCPServerProducerEventsPendingAge(ctx, mcpserver.EventWorkspaceBuildCompleted)
	require.NoError(t, err)
	require.GreaterOrEqual(t, age, time.Hour.Seconds()-60)
	age, err = db.GetMCPServerProducerEventsPendingAge(ctx, mcpserver.EventChatStatusChanged)
	require.NoError(t, err)
	require.Zero(t, age, "no event of the type waits")

	require.NoError(t, holder.Rollback())
	// Other transactions of the cluster can still be open, so this waits.
	testutil.Eventually(ctx, t, func(context.Context) bool {
		age, err := db.GetMCPServerProducerEventsPendingAge(ctx, mcpserver.EventWorkspaceBuildCompleted)
		require.NoError(t, err)
		return age == 0
	}, testutil.IntervalFast)
}
