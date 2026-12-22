package mcp_test

import (
	"context"
	"encoding/base64"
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
		require.Equal(t, []string{mcpserver.EventWorkspaceBuildCompleted, mcpserver.EventChatStatusChanged}, names)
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
	insertBuildCompleted(ctx, t, db, ownerWS, mcpserver.WorkspaceBuildStatusFailed)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusFailed)
	events, cursor := pollN(ctx, t, session, cursor, nil, 1)
	require.Equal(t, memberWS.Workspace.ID, buildCompletedData(t, events[0]).WorkspaceID)

	t.Log("Step: arguments filter events")
	otherWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: member.ID}).Do()
	insertBuildCompleted(ctx, t, db, otherWS, mcpserver.WorkspaceBuildStatusFailed)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusFailed)
	events, cursor = pollN(ctx, t, session, cursor, map[string]any{
		"workspace_id": memberWS.Workspace.ID.String(),
		"status":       string(mcpserver.WorkspaceBuildStatusFailed),
	}, 1)
	data := buildCompletedData(t, events[0])
	require.Equal(t, memberWS.Workspace.ID, data.WorkspaceID)
	require.Equal(t, mcpserver.WorkspaceBuildStatusFailed, data.Status)

	t.Log("Step: a page holds at most maxEvents")
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	page, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: cursor, MaxEvents: ptr.Ref[int64](1)})
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	require.True(t, page.HasMore)
	_, cursor = pollN(ctx, t, session, page.Cursor, nil, 1)

	t.Log("Step: an open transaction holds back no other event, and its own is not skipped")
	// T1 writes first and commits last, so its row has the lower id. A
	// reader in id order would deliver T2's row and then skip T1's.
	tx, err := sqlDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data) VALUES ($1, $2, $3, $4, $5)`,
		mcpserver.EventWorkspaceBuildCompleted, memberWS.Workspace.OrganizationID, memberWS.Workspace.OwnerID, memberWS.Workspace.ID,
		buildCompletedJSON(t, memberWS, mcpserver.WorkspaceBuildStatusCanceled))
	require.NoError(t, err)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	events, cursor = pollN(ctx, t, session, cursor, nil, 1)
	require.Equal(t, mcpserver.WorkspaceBuildStatusSucceeded, buildCompletedData(t, events[0]).Status)
	require.NoError(t, tx.Commit())
	events, cursor = pollN(ctx, t, session, cursor, nil, 1)
	require.Equal(t, mcpserver.WorkspaceBuildStatusCanceled, buildCompletedData(t, events[0]).Status)

	t.Log("Step: an old row that the caller cannot read does not report truncated")
	_, err = sqlDB.ExecContext(ctx,
		`INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		mcpserver.EventWorkspaceBuildCompleted, ownerWS.Workspace.OrganizationID, ownerWS.Workspace.OwnerID, ownerWS.Workspace.ID,
		buildCompletedJSON(t, ownerWS, mcpserver.WorkspaceBuildStatusFailed), time.Now().Add(-2*time.Hour))
	require.NoError(t, err)
	insertBuildCompleted(ctx, t, db, memberWS, mcpserver.WorkspaceBuildStatusSucceeded)
	res, err := session.Poll(ctx, mcpclient.PollParams{
		Name:     mcpserver.EventWorkspaceBuildCompleted,
		Cursor:   cursor,
		MaxAgeMs: ptr.Ref(time.Hour.Milliseconds()),
	})
	require.NoError(t, err)
	require.Len(t, res.Events, 1)
	require.False(t, res.Truncated, "a hidden row reports nothing")
	cursor = res.Cursor

	t.Log("Step: a row older than maxAgeMs is skipped and reported as truncated")
	_, err = sqlDB.ExecContext(ctx,
		`INSERT INTO mcp_server_producer_events (event_type, organization_id, owner_id, resource_id, data, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		mcpserver.EventWorkspaceBuildCompleted, memberWS.Workspace.OrganizationID, memberWS.Workspace.OwnerID, memberWS.Workspace.ID,
		buildCompletedJSON(t, memberWS, mcpserver.WorkspaceBuildStatusFailed), time.Now().Add(-2*time.Hour))
	require.NoError(t, err)
	res, err = session.Poll(ctx, mcpclient.PollParams{
		Name:     mcpserver.EventWorkspaceBuildCompleted,
		Cursor:   cursor,
		MaxAgeMs: ptr.Ref(time.Hour.Milliseconds()),
	})
	require.NoError(t, err)
	require.Empty(t, res.Events)
	require.True(t, res.Truncated)

	t.Log("Step: bad arguments are refused")
	_, err = session.Poll(ctx, mcpclient.PollParams{
		Name:      mcpserver.EventWorkspaceBuildCompleted,
		Arguments: map[string]any{"status": "running"},
		Cursor:    cursor,
	})
	var eventsErr *mcpclient.EventsError
	require.ErrorAs(t, err, &eventsErr)
	require.EqualValues(t, -32602, eventsErr.Code)

	t.Log("Step: a cursor older than the retention reports truncated")
	current, err := mcpserver.DecodeEventCursor(*cursor)
	require.NoError(t, err)
	// Its rows can have been purged, so the first row after it proves
	// nothing.
	current.At = current.At.Add(-database.MCPServerProducerEventsRetention - time.Hour)
	stale := current.Encode()
	res, err = session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: &stale})
	require.NoError(t, err)
	require.True(t, res.Truncated)
	res, err = session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: res.Cursor})
	require.NoError(t, err)
	require.False(t, res.Truncated, "the cursor returned with truncated is current")

	t.Log("Step: polls and deliveries are measured")
	latency := promhelp.HistogramValue(t, api.PrometheusRegistry, "coderd_mcp_producer_events_created_to_delivered_seconds",
		prometheus.Labels{"event_type": mcpserver.EventWorkspaceBuildCompleted})
	require.NotNil(t, latency)
	require.GreaterOrEqual(t, latency.GetSampleCount(), uint64(5), "one sample per delivered event")
	failed := promhelp.HistogramValue(t, api.PrometheusRegistry, "coderd_mcp_producer_events_poll_duration_seconds",
		prometheus.Labels{"event_type": mcpserver.EventWorkspaceBuildCompleted, "result": "invalid_params"})
	require.NotNil(t, failed)
	require.EqualValues(t, 1, failed.GetSampleCount(), "the poll with bad arguments")
}

// TestMCPHTTP_ProducerEvents_OpenTransaction checks that a transaction that is
// open in another database of the Postgres cluster does not hold back events.
// Transaction IDs belong to the cluster, so an order that depends on them lets
// a long migration or batch write elsewhere stop delivery.
func TestMCPHTTP_ProducerEvents_OpenTransaction(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	client, closer, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database:         db,
		Pubsub:           ps,
		DeploymentValues: producerEventsDeploymentValues(t),
	})
	defer closer.Close()
	owner := coderdtest.CreateFirstUser(t, client)
	ws := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{OrganizationID: owner.OrganizationID, OwnerID: owner.UserID}).Do()
	_, _, otherDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	session := connectEvents(ctx, t, api.AccessURL.String()+mcpserver.MCPEndpoint, client.SessionToken())
	start, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted})
	require.NoError(t, err)

	holder, err := otherDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	var holderXid, xmin int64
	require.NoError(t, holder.QueryRowContext(ctx, `SELECT pg_current_xact_id()::text::bigint`).Scan(&holderXid))
	require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT pg_snapshot_xmin(pg_current_snapshot())::text::bigint`).Scan(&xmin))
	require.LessOrEqual(t, xmin, holderXid, "both databases are in one cluster")

	insertBuildCompleted(ctx, t, db, ws, mcpserver.WorkspaceBuildStatusSucceeded)
	events, _ := pollN(ctx, t, session, start.Cursor, nil, 1)
	require.Equal(t, ws.Workspace.ID, buildCompletedData(t, events[0]).WorkspaceID)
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

// pollN polls once from cursor and requires n events. An event is ready as
// soon as the change that it describes has committed.
func pollN(ctx context.Context, t *testing.T, s *mcpclient.EventsSession, cursor *string, args map[string]any, n int) ([]mcpclient.EventOccurrence, *string) {
	t.Helper()
	res, err := s.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Arguments: args, Cursor: cursor})
	require.NoError(t, err)
	require.Len(t, res.Events, n)
	return res.Events, res.Cursor
}

// fakeEventSource serves a fixed head, start and page.
type fakeEventSource struct {
	head    mcpserver.EventCursor
	start   mcpserver.EventCursor
	page    mcpserver.EventPage
	readErr error
}

func (f *fakeEventSource) Head(context.Context) (mcpserver.EventCursor, error) {
	return f.head, nil
}

func (f *fakeEventSource) Start(context.Context) (mcpserver.EventCursor, error) {
	return f.start, nil
}

func (f *fakeEventSource) Read(context.Context, mcpserver.EventReadParams) (mcpserver.EventPage, error) {
	return f.page, f.readErr
}

// TestProducerEventsPollCursor checks the cursor that events/poll returns
// against the head, without a database.
func TestProducerEventsPollCursor(t *testing.T) {
	t.Parallel()
	after := mcpserver.EventCursor{Seq: 100}

	pollFrom := func(t *testing.T, src *fakeEventSource, cursor *string) (mcpclient.PollResult, error) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitShort)
		srv, err := mcpserver.NewServer(slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), mcpserver.WithEvents())
		require.NoError(t, err)
		require.NoError(t, srv.RegisterEvents(ctx, src, nil))
		httpSrv := httptest.NewServer(srv)
		t.Cleanup(httpSrv.Close)
		session := connectEvents(ctx, t, httpSrv.URL, "unused")
		return session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted, Cursor: cursor})
	}
	poll := func(t *testing.T, src *fakeEventSource) (mcpclient.PollResult, error) {
		t.Helper()
		return pollFrom(t, src, ptr.Ref(after.Encode()))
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
			head: mcpserver.EventCursor{Seq: 200},
			page: mcpserver.EventPage{Next: after},
		}
		res, err := poll(t, src)
		require.NoError(t, err)
		require.Equal(t, int64(200), decode(t, res).Seq)
	})

	t.Run("StaysPastHead", func(t *testing.T) {
		t.Parallel()
		// Another poll numbered a row after this one read the head, and
		// the page has it. Moving back to the head would deliver it again.
		next := mcpserver.EventCursor{Seq: 205}
		src := &fakeEventSource{
			head: mcpserver.EventCursor{Seq: 200},
			page: mcpserver.EventPage{Next: next},
		}
		res, err := poll(t, src)
		require.NoError(t, err)
		require.Equal(t, next.Seq, decode(t, res).Seq)
	})

	// A reader that starts from now gets the start, not the head: the head
	// can be below events that committed before the poll.
	t.Run("NullCursor", func(t *testing.T) {
		t.Parallel()
		src := &fakeEventSource{head: mcpserver.EventCursor{Seq: 40}, start: mcpserver.EventCursor{Seq: 50}}
		res, err := pollFrom(t, src, nil)
		require.NoError(t, err)
		require.False(t, res.Truncated)
		require.Equal(t, int64(50), decode(t, res).Seq)
	})

	t.Run("ForeignCursor", func(t *testing.T) {
		t.Parallel()
		// After a restore the numbers restart below the cursor.
		src := &fakeEventSource{head: mcpserver.EventCursor{Seq: 40}, start: mcpserver.EventCursor{Seq: 50}}
		res, err := poll(t, src)
		require.NoError(t, err)
		require.True(t, res.Truncated)
		require.Equal(t, int64(50), decode(t, res).Seq)
	})

	t.Run("OldCursor", func(t *testing.T) {
		t.Parallel()
		// Version 1 cursors hold a transaction ID and a row ID.
		old := base64.RawURLEncoding.EncodeToString([]byte("v1:12345:6:1766361600000"))
		src := &fakeEventSource{head: mcpserver.EventCursor{Seq: 40}, start: mcpserver.EventCursor{Seq: 50}}
		res, err := pollFrom(t, src, &old)
		require.NoError(t, err)
		require.True(t, res.Truncated)
		require.Equal(t, int64(50), decode(t, res).Seq)
	})

	t.Run("BadCursor", func(t *testing.T) {
		t.Parallel()
		_, err := pollFrom(t, &fakeEventSource{}, ptr.Ref("not a cursor"))
		var eventsErr *mcpclient.EventsError
		require.ErrorAs(t, err, &eventsErr)
		require.EqualValues(t, -32602, eventsErr.Code)
	})

	t.Run("InternalError", func(t *testing.T) {
		t.Parallel()
		src := &fakeEventSource{
			head:    mcpserver.EventCursor{Seq: 200},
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
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	session := connectEvents(ctx, t, client.URL.String()+mcpserver.MCPEndpoint, client.SessionToken())
	start, err := session.Poll(ctx, mcpclient.PollParams{Name: mcpserver.EventWorkspaceBuildCompleted})
	require.NoError(t, err)

	awaitBuildEvent := func(ws codersdk.Workspace, build codersdk.WorkspaceBuild) mcpserver.WorkspaceBuildCompletedData {
		t.Helper()
		events, _ := pollN(ctx, t, session, start.Cursor, map[string]any{"workspace_id": ws.ID.String()}, 1)
		data := buildCompletedData(t, events[0])
		require.Equal(t, build.ID, data.BuildID)
		require.Equal(t, ws.TemplateID, data.TemplateID)
		require.Equal(t, string(build.Transition), data.Transition)
		return data
	}

	t.Log("Step: a successful build records succeeded")
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	okWS := coderdtest.CreateWorkspace(t, client, template.ID)
	okBuild := coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, okWS.LatestBuild.ID)
	require.Equal(t, mcpserver.WorkspaceBuildStatusSucceeded, awaitBuildEvent(okWS, okBuild).Status)

	t.Log("Step: a failed build records failed")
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
	require.NoError(t, closeDaemon.Close())
	_, err = sqlDB.ExecContext(ctx, `DELETE FROM provisioner_daemons`)
	require.NoError(t, err)
	stopBuild, err := client.CreateWorkspaceBuild(ctx, okWS.ID, codersdk.CreateWorkspaceBuildRequest{Transition: codersdk.WorkspaceTransitionStop})
	require.NoError(t, err)
	require.NoError(t, client.CancelWorkspaceBuild(ctx, stopBuild.ID, codersdk.CancelWorkspaceBuildParams{
		ExpectStatus: codersdk.CancelWorkspaceBuildStatusPending,
	}))
	events, _ := pollN(ctx, t, session, start.Cursor, map[string]any{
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

// TestMCPHTTP_ProducerEvents_ExperimentOff checks that no producer writes
// to the outbox while the experiment is off.
func TestMCPHTTP_ProducerEvents_ExperimentOff(t *testing.T) {
	t.Parallel()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	client, closeDaemon := coderdtest.NewWithProvisionerCloser(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   ps,
		IncludeProvisionerDaemon: true,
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
