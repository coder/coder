package workspaceconnwatcher_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/rolestore"
	"github.com/coder/coder/v2/coderd/workspaceconnwatcher"
	"github.com/coder/coder/v2/coderd/wspubsub"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/wsjson"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
)

var (
	workspaceID = uuid.UUID{1}
	userID      = uuid.UUID{2}
	orgID       = uuid.UUID{3}
	agentID     = uuid.UUID{4}
)

type harness struct {
	db      *dbmock.MockStore
	watcher *workspaceconnwatcher.Watcher
	pub     pubsub.Publisher
	logger  slog.Logger

	// Initialized, but overridable before Dial()
	workspace     database.Workspace
	userID, orgID uuid.UUID
}

type subscribePublisher interface {
	pubsub.Subscriber
	pubsub.Publisher
}

func newHarness(ctx context.Context, t *testing.T, logger slog.Logger) *harness {
	return newHarnessWithPubsub(ctx, t, logger, pubsub.NewInMemory())
}

func newHarnessWithPubsub(ctx context.Context, t *testing.T, logger slog.Logger, ps subscribePublisher) *harness {
	h := &harness{
		workspace: database.Workspace{
			ID:             workspaceID,
			OrganizationID: orgID,
			OwnerID:        userID,
		},
		orgID:  orgID,
		userID: userID,
		logger: logger,
	}
	h.pub = ps

	var authzDB database.Store
	_, h.db, authzDB, _ = coderdtest.MockedDatabaseWithAuthz(t, logger)
	h.watcher = workspaceconnwatcher.New(ctx, logger.Named("watcher"), ps, authzDB)
	t.Cleanup(h.watcher.Close)
	return h
}

func (h *harness) Dial(ctx context.Context, url string) (*wsjson.Decoder[workspacesdk.ConnectionWatchEvent], error) {
	rt := testutil.InMemWebsocketRoundTripper{
		Handler: http.HandlerFunc(h.watcher.WorkspaceAgentConnectionWatch),
		CtxMutator: func(ctx context.Context) context.Context {
			ctx = httpmw.WithWorkspaceParam(ctx, h.workspace)
			ctx = dbauthz.As(ctx, memberSubject(userID, orgID))
			return ctx
		},
		Logger: h.logger.Named("roundtripper"),
	}
	// nolint: bodyclose
	clientSock, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: rt},
	})
	if err != nil {
		if resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, codersdk.ReadBodyAsError(resp)
		}
		return nil, err
	}

	dec := wsjson.NewDecoder[workspacesdk.ConnectionWatchEvent](
		clientSock, websocket.MessageText, h.logger.Named("decoder"))
	return dec, nil
}

func TestWatcher_Agents(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name                   string
		agents                 []database.WorkspaceAgent
		agentDBError           error
		url                    string
		expectedAgentUpdate    *workspacesdk.AgentUpdate
		expectedErrorCode      workspacesdk.WatchErrorCode
		expectedErrorRetryable bool
	}{
		{
			name: "noNameSingleAgent",
			agents: []database.WorkspaceAgent{
				{
					Name:           "test",
					ID:             agentID,
					LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
				},
			},
			url: "wss://local.test/",
			expectedAgentUpdate: &workspacesdk.AgentUpdate{
				Lifecycle: codersdk.WorkspaceAgentLifecycleCreated,
				ID:        agentID,
			},
		},
		{
			name: "noNameMultiAgent",
			agents: []database.WorkspaceAgent{
				{
					Name:           "agent0",
					ID:             agentID,
					LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
				},
				{
					Name:           "agent1",
					ID:             uuid.UUID{77},
					LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
				},
			},
			url:                    "wss://local.test/",
			expectedErrorCode:      workspacesdk.WatchErrorTooManyAgents,
			expectedErrorRetryable: false,
		},
		{
			name: "namedAgentMultiAgent",
			agents: []database.WorkspaceAgent{
				{
					Name:           "agent0",
					ID:             agentID,
					LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
				},
				{
					Name:           "agent1",
					ID:             uuid.UUID{77},
					LifecycleState: database.WorkspaceAgentLifecycleStateReady,
				},
			},
			url: "wss://local.test/?agent_name=agent0",
			expectedAgentUpdate: &workspacesdk.AgentUpdate{
				Lifecycle: codersdk.WorkspaceAgentLifecycleCreated,
				ID:        agentID,
			},
		},
		{
			name: "namedAgentNonexistent",
			agents: []database.WorkspaceAgent{
				{
					Name:           "agent0",
					ID:             agentID,
					LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
				},
				{
					Name:           "agent1",
					ID:             uuid.UUID{77},
					LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
				},
			},
			url:                    "wss://local.test/?agent_name=agent2",
			expectedErrorCode:      workspacesdk.WatchErrorNameNotFound,
			expectedErrorRetryable: false,
		},
		{
			name:                   "dbError",
			agentDBError:           xerrors.New("a bad thing happened"),
			url:                    "wss://local.test/",
			expectedErrorCode:      workspacesdk.WatchErrorDatabase,
			expectedErrorRetryable: true,
		},
		{
			name:                   "unauthorized",
			agentDBError:           dbauthz.NotAuthorizedError{Err: xerrors.New("not allowed")},
			url:                    "wss://local.test/",
			expectedErrorCode:      workspacesdk.WatchErrorDatabase,
			expectedErrorRetryable: false,
		},
		{
			name:                   "noAgents",
			agents:                 []database.WorkspaceAgent{},
			url:                    "wss://local.test/",
			expectedErrorCode:      workspacesdk.WatchErrorNoAgents,
			expectedErrorRetryable: false,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
			logger := testutil.Logger(t)
			h := newHarness(ctx, t, logger)

			h.db.EXPECT().GetLatestWorkspaceBuildWithStatusByWorkspaceID(gomock.Any(), h.workspace.ID).
				Times(1).
				Return(database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{
					Transition:  database.WorkspaceTransitionStart,
					BuildNumber: 1,
					JobStatus:   database.ProvisionerJobStatusSucceeded,
					WorkspaceTable: database.WorkspaceTable{
						ID:             h.workspace.ID,
						OwnerID:        userID,
						OrganizationID: orgID,
					},
				}, nil)
			// RBAC check for agent query
			h.db.EXPECT().GetWorkspaceByID(gomock.Any(), h.workspace.ID).
				Times(1).
				Return(h.workspace, nil)
			h.db.EXPECT().GetWorkspaceAgentsByWorkspaceAndBuildNumber(
				gomock.Any(),
				database.GetWorkspaceAgentsByWorkspaceAndBuildNumberParams{
					WorkspaceID: h.workspace.ID,
					BuildNumber: 1,
				}).
				Times(1).
				Return(tc.agents, tc.agentDBError)

			dec, err := h.Dial(ctx, tc.url)
			require.NoError(t, err)
			defer dec.Close()
			events := dec.Chan()
			e0 := testutil.RequireReceive(ctx, t, events)
			require.Equal(t, workspacesdk.ConnectionWatchEvent{
				BuildUpdate: &workspacesdk.BuildUpdate{
					Transition: codersdk.WorkspaceTransitionStart,
					JobStatus:  codersdk.ProvisionerJobSucceeded,
				},
			}, e0)

			e1 := testutil.RequireReceive(ctx, t, events)
			if tc.expectedAgentUpdate != nil {
				require.Equal(t, workspacesdk.ConnectionWatchEvent{AgentUpdate: tc.expectedAgentUpdate}, e1)
			} else {
				require.NotNil(t, e1.Error)
				require.Equal(t, tc.expectedErrorRetryable, e1.Error.Retryable)
				require.Equal(t, tc.expectedErrorCode, e1.Error.Code)
			}
		})
	}
}

func TestWatcher_LostAccess(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	logger := testutil.Logger(t)
	h := newHarness(ctx, t, logger)

	h.db.EXPECT().GetLatestWorkspaceBuildWithStatusByWorkspaceID(gomock.Any(), h.workspace.ID).
		Times(1).
		Return(database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{
			Transition:  database.WorkspaceTransitionStart,
			BuildNumber: 1,
			JobStatus:   database.ProvisionerJobStatusSucceeded,
			WorkspaceTable: database.WorkspaceTable{
				ID:             h.workspace.ID,
				OwnerID:        uuid.UUID{99}, // workspace gets a new owner, e.g.
				OrganizationID: orgID,
			},
		}, nil)

	dec, err := h.Dial(ctx, "wss://local.test/")
	require.NoError(t, err)
	defer func() {
		_ = dec.Close()
	}()
	events := dec.Chan()
	e0 := testutil.RequireReceive(ctx, t, events)
	require.NotNil(t, e0.Error)
	require.Equal(t, workspacesdk.WatchErrorDatabase, e0.Error.Code)
	require.False(t, e0.Error.Retryable)
	require.Equal(t, "unauthorized", e0.Error.Details, "should not leak internal auth details")
}

func TestWatcher_PublishChanges(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := testutil.Logger(t)
	h := newHarness(ctx, t, logger)

	// Initial build update, job is running.
	build0 := h.db.EXPECT().GetLatestWorkspaceBuildWithStatusByWorkspaceID(gomock.Any(), h.workspace.ID).
		Times(1).
		Return(database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{
			Transition:  database.WorkspaceTransitionStart,
			BuildNumber: 1,
			JobStatus:   database.ProvisionerJobStatusRunning,
			WorkspaceTable: database.WorkspaceTable{
				ID:             h.workspace.ID,
				OwnerID:        userID,
				OrganizationID: orgID,
			},
		}, nil)

	dec, err := h.Dial(ctx, "wss://local.test/")
	require.NoError(t, err)
	defer func() {
		_ = dec.Close()
	}()
	events := dec.Chan()

	e0 := testutil.RequireReceive(ctx, t, events)
	require.Equal(t, workspacesdk.ConnectionWatchEvent{
		BuildUpdate: &workspacesdk.BuildUpdate{
			Transition: codersdk.WorkspaceTransitionStart,
			JobStatus:  codersdk.ProvisionerJobRunning,
		},
	}, e0)

	// Since job is still running, we don't immediately query for agents. Next we set up the db queries and send in an
	// update over the pubsub to kick  a new query.
	build1 := h.db.EXPECT().GetLatestWorkspaceBuildWithStatusByWorkspaceID(gomock.Any(), h.workspace.ID).
		After(build0).
		Times(1).
		Return(database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{
			Transition:  database.WorkspaceTransitionStart,
			BuildNumber: 1,
			JobStatus:   database.ProvisionerJobStatusSucceeded,
			WorkspaceTable: database.WorkspaceTable{
				ID:             h.workspace.ID,
				OwnerID:        userID,
				OrganizationID: orgID,
			},
		}, nil)
	// RBAC check for agent query
	h.db.EXPECT().GetWorkspaceByID(gomock.Any(), h.workspace.ID).
		After(build1).
		Times(2). // these queries are identical between the initial and the update below
		Return(h.workspace, nil)
	agent0 := h.db.EXPECT().GetWorkspaceAgentsByWorkspaceAndBuildNumber(
		gomock.Any(),
		database.GetWorkspaceAgentsByWorkspaceAndBuildNumberParams{
			WorkspaceID: h.workspace.ID,
			BuildNumber: 1,
		}).
		After(build1).
		Times(1).
		Return([]database.WorkspaceAgent{
			{
				Name:           "test",
				ID:             agentID,
				LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
			},
		}, nil)
	changeMsg := wspubsub.WorkspaceEvent{
		Kind:        wspubsub.WorkspaceEventKindStateChange,
		WorkspaceID: h.workspace.ID,
	}
	changeBytes, err := json.Marshal(changeMsg)
	require.NoError(t, err)
	err = h.pub.Publish(wspubsub.WorkspaceEventChannel(h.workspace.OwnerID), changeBytes)
	require.NoError(t, err)

	e1 := testutil.RequireReceive(ctx, t, events)
	require.Equal(t, workspacesdk.ConnectionWatchEvent{
		BuildUpdate: &workspacesdk.BuildUpdate{
			Transition: codersdk.WorkspaceTransitionStart,
			JobStatus:  codersdk.ProvisionerJobSucceeded,
		},
	}, e1)
	e2 := testutil.RequireReceive(ctx, t, events)
	require.Equal(t, workspacesdk.ConnectionWatchEvent{AgentUpdate: &workspacesdk.AgentUpdate{
		ID:        agentID,
		Lifecycle: codersdk.WorkspaceAgentLifecycleCreated,
	}}, e2)

	// Finally, send in a change event for the agent. But first, program the mock for the expected query.
	h.db.EXPECT().GetWorkspaceAgentsByWorkspaceAndBuildNumber(
		gomock.Any(),
		database.GetWorkspaceAgentsByWorkspaceAndBuildNumberParams{
			WorkspaceID: h.workspace.ID,
			BuildNumber: 1,
		}).
		After(agent0).
		Times(1).
		Return([]database.WorkspaceAgent{
			{
				Name:           "test",
				ID:             agentID,
				LifecycleState: database.WorkspaceAgentLifecycleStateReady,
			},
		}, nil)
	changeMsg = wspubsub.WorkspaceEvent{
		Kind:        wspubsub.WorkspaceEventKindAgentLifecycleUpdate,
		WorkspaceID: h.workspace.ID,
		AgentID:     &agentID,
	}
	changeBytes, err = json.Marshal(changeMsg)
	require.NoError(t, err)
	err = h.pub.Publish(wspubsub.WorkspaceEventChannel(h.workspace.OwnerID), changeBytes)
	require.NoError(t, err)

	e3 := testutil.RequireReceive(ctx, t, events)
	require.Equal(t, workspacesdk.ConnectionWatchEvent{AgentUpdate: &workspacesdk.AgentUpdate{
		ID:        agentID,
		Lifecycle: codersdk.WorkspaceAgentLifecycleReady,
	}}, e3)
}

// waitingPubsub delivers a message to the current listeners before Publish
// returns, and the cancel func of a subscription waits for that listener's
// in-flight deliveries, as an unsubscribe that waits for callbacks does.
// Unlike the in-memory pubsub it never holds a lock while a listener runs, so
// if a callback never returns every goroutine is durably blocked and synctest
// advances the clock to the test's deadline instead of hanging.
type waitingPubsub struct {
	mu        sync.Mutex
	listeners map[string]map[*waitingListener]struct{}
}

type waitingListener struct {
	fn       pubsub.ListenerWithErr
	inflight sync.WaitGroup
}

func newWaitingPubsub() *waitingPubsub {
	return &waitingPubsub{listeners: map[string]map[*waitingListener]struct{}{}}
}

func (p *waitingPubsub) Subscribe(event string, fn pubsub.Listener) (func(), error) {
	return p.SubscribeWithErr(event, func(ctx context.Context, msg []byte, _ error) { fn(ctx, msg) })
}

func (p *waitingPubsub) SubscribeWithErr(event string, fn pubsub.ListenerWithErr) (func(), error) {
	l := &waitingListener{fn: fn}
	p.mu.Lock()
	if p.listeners[event] == nil {
		p.listeners[event] = map[*waitingListener]struct{}{}
	}
	p.listeners[event][l] = struct{}{}
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.listeners[event], l)
		p.mu.Unlock()
		l.inflight.Wait()
	}, nil
}

func (p *waitingPubsub) Publish(event string, msg []byte) error {
	p.mu.Lock()
	listeners := make([]*waitingListener, 0, len(p.listeners[event]))
	for l := range p.listeners[event] {
		l.inflight.Add(1)
		listeners = append(listeners, l)
	}
	p.mu.Unlock()
	for _, l := range listeners {
		l.fn(context.Background(), msg, nil)
		l.inflight.Done()
	}
	return nil
}

func TestWatcher_DisconnectWithPendingEvent(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// waitingPubsub makes a callback that is never released fail the
		// test at the deadline below instead of hanging it.
		h := newHarnessWithPubsub(t.Context(), t, testutil.Logger(t), newWaitingPubsub())
		// The initial lookup returns only once the handler's context ends,
		// so nothing but the client disconnect lets the handler exit.
		h.db.EXPECT().GetLatestWorkspaceBuildWithStatusByWorkspaceID(gomock.Any(), h.workspace.ID).
			DoAndReturn(func(ctx context.Context, _ uuid.UUID) (database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow, error) {
				<-ctx.Done()
				return database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{}, ctx.Err()
			})

		dec, err := h.Dial(t.Context(), "wss://local.test/")
		require.NoError(t, err)
		// Read from the socket so the client answers heartbeat pings while
		// it is connected. Otherwise the handler's heartbeat fails even
		// without a disconnect.
		_ = dec.Chan()
		synctest.Wait()

		// While the initial lookup is pending, queue one update and leave the next in flight.
		channel := wspubsub.WorkspaceEventChannel(h.workspace.OwnerID)
		msg, err := json.Marshal(wspubsub.WorkspaceEvent{
			WorkspaceID: h.workspace.ID,
			Kind:        wspubsub.WorkspaceEventKindStateChange,
		})
		require.NoError(t, err)
		require.NoError(t, h.pub.Publish(channel, msg))
		published := make(chan error, 1)
		go func() { published <- h.pub.Publish(channel, msg) }()
		synctest.Wait()
		require.Empty(t, published)

		// The handler sees the disconnect on its next heartbeat, which ends
		// the pending lookup and must release the in-flight event. The wait
		// is in fake time, so it costs nothing when the event is released.
		require.NoError(t, dec.Close())
		select {
		case err := <-published:
			require.NoError(t, err)
		case <-time.After(3 * httpapi.HeartbeatInterval):
			t.Fatal("in-flight event was not released after the client disconnected")
		}
	})
}

// TestWatcher_UnhandledEventsDoNotBlock verifies that workspace events the
// watcher does not act on, such as periodic stats updates, neither block
// pubsub delivery nor delay a later state change while the watcher is busy.
func TestWatcher_UnhandledEventsDoNotBlock(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := testutil.Logger(t)
	h := newHarness(ctx, t, logger)

	buildRow := func(status database.ProvisionerJobStatus) database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow {
		return database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{
			Transition:  database.WorkspaceTransitionStop,
			BuildNumber: 1,
			JobStatus:   status,
			WorkspaceTable: database.WorkspaceTable{
				ID:             h.workspace.ID,
				OwnerID:        userID,
				OrganizationID: orgID,
			},
		}
	}

	// Hold the watcher inside its initial build query so it cannot drain the
	// event channel while events are published.
	entered := make(chan struct{})
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer releaseOnce()
	build0 := h.db.EXPECT().GetLatestWorkspaceBuildWithStatusByWorkspaceID(gomock.Any(), h.workspace.ID).
		Times(1).
		DoAndReturn(func(ctx context.Context, _ uuid.UUID) (database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow, error) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{}, ctx.Err()
			}
			return buildRow(database.ProvisionerJobStatusRunning), nil
		})
	h.db.EXPECT().GetLatestWorkspaceBuildWithStatusByWorkspaceID(gomock.Any(), h.workspace.ID).
		After(build0).
		Times(1).
		Return(buildRow(database.ProvisionerJobStatusSucceeded), nil)

	dec, err := h.Dial(ctx, "wss://local.test/")
	require.NoError(t, err)
	defer func() {
		_ = dec.Close()
	}()
	events := dec.Chan()
	testutil.TryReceive(ctx, t, entered)

	publish := func(kind wspubsub.WorkspaceEventKind) error {
		msg, err := json.Marshal(wspubsub.WorkspaceEvent{
			Kind:        kind,
			WorkspaceID: h.workspace.ID,
			AgentID:     &agentID,
		})
		if err != nil {
			return err
		}
		return h.pub.Publish(wspubsub.WorkspaceEventChannel(h.workspace.OwnerID), msg)
	}

	// The in-memory pubsub returns from Publish only after the listener
	// returns, so these publishes complete only if the watcher drops events
	// instead of waiting for room in its event channel.
	unhandled := []wspubsub.WorkspaceEventKind{
		wspubsub.WorkspaceEventKindStatsUpdate,
		wspubsub.WorkspaceEventKindMetadataUpdate,
		wspubsub.WorkspaceEventKindAppHealthUpdate,
		wspubsub.WorkspaceEventKindAgentConnectionUpdate,
		wspubsub.WorkspaceEventKindAgentFirstLogs,
		wspubsub.WorkspaceEventKindAgentLogsOverflow,
		wspubsub.WorkspaceEventKindAgentTimeout,
		wspubsub.WorkspaceEventKindAgentAppStatusUpdate,
	}
	published := make(chan error, 1)
	go func() {
		for _, kind := range unhandled {
			if err := publish(kind); err != nil {
				published <- err
				return
			}
		}
		published <- nil
	}()
	require.NoError(t, testutil.TryReceive(ctx, t, published))

	// A state change published while the watcher is still busy must be kept
	// and handled once the watcher is free.
	require.NoError(t, publish(wspubsub.WorkspaceEventKindStateChange))
	releaseOnce()

	e0 := testutil.RequireReceive(ctx, t, events)
	require.Equal(t, workspacesdk.ConnectionWatchEvent{
		BuildUpdate: &workspacesdk.BuildUpdate{
			Transition: codersdk.WorkspaceTransitionStop,
			JobStatus:  codersdk.ProvisionerJobRunning,
		},
	}, e0)
	e1 := testutil.RequireReceive(ctx, t, events)
	require.Equal(t, workspacesdk.ConnectionWatchEvent{
		BuildUpdate: &workspacesdk.BuildUpdate{
			Transition: codersdk.WorkspaceTransitionStop,
			JobStatus:  codersdk.ProvisionerJobSucceeded,
		},
	}, e1)
}

func TestWatcher_ClosedBeforeDial(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := testutil.Logger(t)
	h := newHarness(ctx, t, logger)
	h.watcher.Close()
	_, err := h.Dial(ctx, "wss://local.test/")
	var sdkError *codersdk.Error
	require.True(t, errors.As(err, &sdkError))
	require.Equal(t, http.StatusServiceUnavailable, sdkError.StatusCode())
}

func TestWatcher_ClosedAfterDial(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := testutil.Logger(t)
	h := newHarness(ctx, t, logger)

	h.db.EXPECT().GetLatestWorkspaceBuildWithStatusByWorkspaceID(gomock.Any(), h.workspace.ID).
		Times(1).
		Return(database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{
			Transition:  database.WorkspaceTransitionStop,
			BuildNumber: 1,
			JobStatus:   database.ProvisionerJobStatusSucceeded,
			WorkspaceTable: database.WorkspaceTable{
				ID:             h.workspace.ID,
				OwnerID:        userID,
				OrganizationID: orgID,
			},
		}, nil)

	dec, err := h.Dial(ctx, "wss://local.test/")
	require.NoError(t, err)
	events := dec.Chan()
	_ = testutil.RequireReceive(ctx, t, events)

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		h.watcher.Close()
	}()

	e := testutil.RequireReceive(ctx, t, events)
	require.NotNil(t, e.Error)
	require.Equal(t, workspacesdk.WatchErrorServerShutdown, e.Error.Code)
	require.True(t, e.Error.Retryable)

	select {
	case <-ctx.Done():
		t.Fatal("context timed out")
	case _, ok := <-events:
		require.False(t, ok, "socket not closed")
	}
	testutil.TryReceive(ctx, t, closed)
}

// memberSubject builds an RBAC subject scoped as a basic org member, used to
// drive the watcher handler through dbauthz checks. Kept local to this test
// because no other package needs it.
func memberSubject(userID, orgID uuid.UUID) rbac.Subject {
	memberRole, err := rbac.RoleByName(rbac.RoleMember())
	if err != nil {
		panic(err)
	}
	orgMember, err := rolestore.TestingGetSystemRole(
		rbac.RoleOrgMember(),
		orgID,
		rbac.OrgSettings{ShareableWorkspaceOwners: rbac.ShareableWorkspaceOwnersNone},
	)
	if err != nil {
		panic(err)
	}
	// organization-workspace-access carries the workspace perms; the
	// organization-member role alone is only the floor.
	wsAccess, err := rbac.RoleByName(rbac.ScopedRoleOrgWorkspaceAccess(orgID))
	if err != nil {
		panic(err)
	}
	return rbac.Subject{
		FriendlyName: "coderdtest-member",
		Email:        "member@coderd.test",
		Type:         rbac.SubjectTypeUser,
		ID:           userID.String(),
		Roles:        rbac.Roles{memberRole, orgMember, wsAccess},
		Scope:        rbac.ScopeAll,
	}.WithCachedASTValue()
}
