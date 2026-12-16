package coderd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/agentsdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/codersdk/wsjson"
	"github.com/coder/coder/v2/tailnet"
	"github.com/coder/coder/v2/tailnet/tailnettest"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
)

type fakeAgentProvider struct {
	agentConn func(ctx context.Context, agentID uuid.UUID) (_ workspacesdk.AgentConn, release func(), _ error)
}

func (fakeAgentProvider) ReverseProxy(targetURL, dashboardURL *url.URL, agentID uuid.UUID, app appurl.ApplicationURL, wildcardHost string) *httputil.ReverseProxy {
	panic("unimplemented")
}

func (f fakeAgentProvider) AgentConn(ctx context.Context, agentID uuid.UUID) (_ workspacesdk.AgentConn, release func(), _ error) {
	if f.agentConn != nil {
		return f.agentConn(ctx, agentID)
	}

	panic("unimplemented")
}

func (fakeAgentProvider) ServeHTTPDebug(w http.ResponseWriter, r *http.Request) {
	panic("unimplemented")
}

func (fakeAgentProvider) Close() error {
	return nil
}

type channelCloser struct {
	closeFn func()
}

func (c *channelCloser) Close() error {
	c.closeFn()
	return nil
}

// mockAuthorizer is a permissive rbac.Authorizer used by the mock-based
// handler tests in this file. Authorization behavior is tested
// separately in coderd/exp_chats_test.go against a real coderdtest
// server.
type mockAuthorizer struct{}

func (*mockAuthorizer) Authorize(context.Context, rbac.Subject, policy.Action, rbac.Object) error {
	return nil
}

func (*mockAuthorizer) Prepare(context.Context, rbac.Subject, policy.Action, string) (rbac.PreparedAuthorized, error) {
	//nolint:nilnil
	return nil, nil
}

var _ rbac.Authorizer = (*mockAuthorizer)(nil)

// injectSystemActor is a test-only middleware that seeds an RBAC actor
// into the request context so handlers using api.Authorize do not panic
// via httpmw.UserAuthorization. Pair it with mockAuthorizer to
// short-circuit authorization in tests that focus on plumbing rather
// than RBAC.
func injectSystemActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(rw, r.WithContext(dbauthz.AsSystemRestricted(r.Context())))
	})
}

// runWatchChatGitWorkspaceLookupTest exercises the GetWorkspaceByID
// error branches in authorizeChatWorkspaceExec. The chat middleware
// always succeeds; the workspace lookup returns workspaceErr, and the
// handler is expected to respond with wantStatus.
func runWatchChatGitWorkspaceLookupTest(t *testing.T, workspaceErr error, wantStatus int) {
	t.Helper()

	var (
		ctx    = testutil.Context(t, testutil.WaitShort)
		logger = slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug).Named("coderd")

		mCtrl = gomock.NewController(t)
		mDB   = dbmock.NewMockStore(mCtrl)

		chatID      = uuid.New()
		workspaceID = uuid.New()

		r = chi.NewMux()

		api = API{
			ctx: ctx,
			Options: &Options{
				AgentInactiveDisconnectTimeout: testutil.WaitShort,
				Database:                       mDB,
				Logger:                         logger,
				DeploymentValues:               &codersdk.DeploymentValues{},
			},
			HTTPAuth: &HTTPAuthorizer{
				Authorizer: &mockAuthorizer{},
				Logger:     logger,
			},
			wsWatcher: httpapi.NewWSWatcher(quartz.NewReal(), nil),
		}
	)

	mDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(database.Chat{
		ID:          chatID,
		OwnerID:     uuid.New(),
		WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
	}, nil)

	mDB.EXPECT().GetWorkspaceByID(gomock.Any(), workspaceID).Return(database.Workspace{}, workspaceErr)

	r.With(injectSystemActor, httpmw.ExtractChatParam(mDB)).
		Get("/chats/{chat}/stream/git", api.watchChatGit)

	srv := httptest.NewServer(r)
	defer srv.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/chats/%s/stream/git", srv.URL, chatID), nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, wantStatus, resp.StatusCode)
}

func TestWatchChatGit(t *testing.T) {
	t.Parallel()

	t.Run("ChatWithNoWorkspaceReturns400", func(t *testing.T) {
		t.Parallel()

		// This test ensures that a chat with no workspace ID
		// returns a 400 error.

		var (
			ctx    = testutil.Context(t, testutil.WaitShort)
			logger = slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug).Named("coderd")

			mCtrl = gomock.NewController(t)
			mDB   = dbmock.NewMockStore(mCtrl)

			chatID = uuid.New()

			r = chi.NewMux()

			api = API{
				ctx: ctx,
				Options: &Options{
					AgentInactiveDisconnectTimeout: testutil.WaitShort,
					Database:                       mDB,
					Logger:                         logger,
					DeploymentValues:               &codersdk.DeploymentValues{},
				},
				wsWatcher: httpapi.NewWSWatcher(quartz.NewReal(), nil),
			}
		)

		// Setup: Return a chat with no workspace ID.
		mDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(database.Chat{
			ID:          chatID,
			OwnerID:     uuid.New(),
			WorkspaceID: uuid.NullUUID{Valid: false},
		}, nil)

		// And: We mount the HTTP handler.
		r.With(httpmw.ExtractChatParam(mDB)).
			Get("/chats/{chat}/stream/git", api.watchChatGit)

		// Given: We create the HTTP server.
		srv := httptest.NewServer(r)
		defer srv.Close()

		// When: We make a request.
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			fmt.Sprintf("%s/chats/%s/stream/git", srv.URL, chatID), nil)
		require.NoError(t, err)

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()

		// Then: We expect a 400 response.
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	t.Run("WorkspaceLookupErrors", func(t *testing.T) {
		t.Parallel()

		// Covers the GetWorkspaceByID branches in
		// authorizeChatWorkspaceExec: 404-class errors return 400,
		// other errors return 500.
		t.Run("NotFound", func(t *testing.T) {
			t.Parallel()
			runWatchChatGitWorkspaceLookupTest(t, sql.ErrNoRows, http.StatusBadRequest)
		})

		t.Run("InternalError", func(t *testing.T) {
			t.Parallel()
			runWatchChatGitWorkspaceLookupTest(t, xerrors.New("simulated db failure"), http.StatusInternalServerError)
		})
	})

	t.Run("UnauthorizedUsersCannotWatch", func(t *testing.T) {
		t.Parallel()

		// This test ensures that if the chat middleware returns
		// an error (e.g. unauthorized), the handler is not
		// reached.

		var (
			ctx    = testutil.Context(t, testutil.WaitShort)
			logger = slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug).Named("coderd")

			mCtrl = gomock.NewController(t)
			mDB   = dbmock.NewMockStore(mCtrl)

			chatID = uuid.New()

			r = chi.NewMux()

			api = API{
				ctx: ctx,
				Options: &Options{
					AgentInactiveDisconnectTimeout: testutil.WaitShort,
					Database:                       mDB,
					Logger:                         logger,
					DeploymentValues:               &codersdk.DeploymentValues{},
				},
				wsWatcher: httpapi.NewWSWatcher(quartz.NewReal(), nil),
			}
		)

		// Setup: Return an error from the DB to simulate
		// unauthorized access.
		mDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(
			database.Chat{}, sql.ErrNoRows,
		)

		// And: We mount the HTTP handler.
		r.With(httpmw.ExtractChatParam(mDB)).
			Get("/chats/{chat}/stream/git", api.watchChatGit)

		// Given: We create the HTTP server.
		srv := httptest.NewServer(r)
		defer srv.Close()

		// When: We make a request.
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			fmt.Sprintf("%s/chats/%s/stream/git", srv.URL, chatID), nil)
		require.NoError(t, err)

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()

		// Then: We expect a 404 (not found) since sql.ErrNoRows
		// is treated as a 404 by httpapi.Is404Error.
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
	})

	t.Run("DisconnectedAgentRejected", func(t *testing.T) {
		t.Parallel()

		// The handler must reject a disconnected agent with a 400
		// and select the root agent when a sub-agent precedes it.

		var (
			ctx    = testutil.Context(t, testutil.WaitShort)
			logger = slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug).Named("coderd")

			mCtrl        = gomock.NewController(t)
			mDB          = dbmock.NewMockStore(mCtrl)
			mCoordinator = tailnettest.NewMockCoordinator(mCtrl)

			chatID      = uuid.New()
			workspaceID = uuid.New()
			subAgentID  = uuid.New()
			agentID     = uuid.New()
			resourceID  = uuid.New()

			r = chi.NewMux()

			api = API{
				ctx: ctx,
				Options: &Options{
					AgentInactiveDisconnectTimeout: testutil.WaitShort,
					Database:                       mDB,
					Logger:                         logger,
					DeploymentValues:               &codersdk.DeploymentValues{},
					TailnetCoordinator:             tailnettest.NewFakeCoordinator(),
				},
				HTTPAuth: &HTTPAuthorizer{
					Authorizer: &mockAuthorizer{},
					Logger:     logger,
				},
			}
		)

		var tailnetCoordinator tailnet.Coordinator = mCoordinator
		api.TailnetCoordinator.Store(&tailnetCoordinator)

		// Setup: Return a chat with a valid workspace ID.
		mDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(database.Chat{
			ID:          chatID,
			OwnerID:     uuid.New(),
			WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
		}, nil)

		// And: Return the workspace so the handler's
		// workspace-level authz check can run.
		mDB.EXPECT().GetWorkspaceByID(gomock.Any(), workspaceID).Return(database.Workspace{
			ID: workspaceID,
		}, nil)

		mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), workspaceID).
			Return([]database.WorkspaceAgent{
				{
					ID:             subAgentID,
					ParentID:       uuid.NullUUID{UUID: agentID, Valid: true},
					Name:           "dev-container",
					ResourceID:     resourceID,
					LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
				},
				{
					ID:             agentID,
					Name:           "main",
					ResourceID:     resourceID,
					LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
				},
			}, nil)

		// Node(agentID) proves the root agent was selected.
		mCoordinator.EXPECT().Node(agentID).Return(nil)

		// And: We mount the HTTP handler.
		r.With(injectSystemActor, httpmw.ExtractChatParam(mDB)).
			Get("/chats/{chat}/stream/git", api.watchChatGit)

		// Given: We create the HTTP server.
		srv := httptest.NewServer(r)
		defer srv.Close()

		// When: We make a request.
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			fmt.Sprintf("%s/chats/%s/stream/git", srv.URL, chatID), nil)
		require.NoError(t, err)

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()

		// Then: We expect a 400 response since the agent is
		// not connected.
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	t.Run("BidirectionalProxyWorks", func(t *testing.T) {
		t.Parallel()

		// This test ensures that messages flow bidirectionally
		// between the client websocket and the agent websocket
		// through the coderd proxy.

		var (
			ctx    = testutil.Context(t, testutil.WaitLong)
			logger = slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug).Named("coderd")

			mCtrl        = gomock.NewController(t)
			mDB          = dbmock.NewMockStore(mCtrl)
			mCoordinator = tailnettest.NewMockCoordinator(mCtrl)
			mAgentConn   = agentconnmock.NewMockAgentConn(mCtrl)

			chatID      = uuid.New()
			workspaceID = uuid.New()
			agentID     = uuid.New()
			resourceID  = uuid.New()

			r = chi.NewMux()

			fAgentProvider = fakeAgentProvider{
				agentConn: func(ctx context.Context, aID uuid.UUID) (_ workspacesdk.AgentConn, release func(), _ error) {
					return mAgentConn, func() {}, nil
				},
			}

			api = API{
				ctx: ctx,
				Options: &Options{
					AgentInactiveDisconnectTimeout: testutil.WaitShort,
					Database:                       mDB,
					Logger:                         logger,
					DeploymentValues:               &codersdk.DeploymentValues{},
					TailnetCoordinator:             tailnettest.NewFakeCoordinator(),
				},
				HTTPAuth: &HTTPAuthorizer{
					Authorizer: &mockAuthorizer{},
					Logger:     logger,
				},
				wsWatcher: httpapi.NewWSWatcher(quartz.NewReal(), nil),
			}
		)

		var tailnetCoordinator tailnet.Coordinator = mCoordinator
		api.TailnetCoordinator.Store(&tailnetCoordinator)
		api.agentProvider = fAgentProvider

		// Setup: Create a fake agent-side websocket server that
		// we can interact with.
		agentDone := make(chan struct{})
		closeAgentDone := sync.OnceFunc(func() { close(agentDone) })
		t.Cleanup(closeAgentDone)
		agentStreamReady := make(chan *wsjson.Stream[
			codersdk.WorkspaceAgentGitClientMessage,
			codersdk.WorkspaceAgentGitServerMessage,
		], 1)
		agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			// Create stream typed from the agent's perspective:
			// reads client messages, writes server messages.
			s := wsjson.NewStream[
				codersdk.WorkspaceAgentGitClientMessage,
				codersdk.WorkspaceAgentGitServerMessage,
			](ws, websocket.MessageText, websocket.MessageText, logger)
			agentStreamReady <- s
			// Keep the handler alive until test signals done.
			<-agentDone
		}))
		defer agentSrv.Close()

		// And: Return a chat with a valid workspace ID.
		mDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(database.Chat{
			ID:          chatID,
			OwnerID:     uuid.New(),
			WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
		}, nil)

		// And: Return the workspace so the handler's
		// workspace-level authz check can run.
		mDB.EXPECT().GetWorkspaceByID(gomock.Any(), workspaceID).Return(database.Workspace{
			ID: workspaceID,
		}, nil)

		// And: Return a connected agent.
		mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), workspaceID).
			Return([]database.WorkspaceAgent{{
				ID:               agentID,
				ResourceID:       resourceID,
				LifecycleState:   database.WorkspaceAgentLifecycleStateReady,
				FirstConnectedAt: sql.NullTime{Valid: true, Time: dbtime.Now()},
				LastConnectedAt:  sql.NullTime{Valid: true, Time: dbtime.Now()},
			}}, nil)

		// And: Allow db2sdk.WorkspaceAgent to complete.
		mCoordinator.EXPECT().Node(gomock.Any()).Return(nil)

		// And: WatchGit dials our fake agent server and returns
		// the stream.
		mAgentConn.EXPECT().WatchGit(gomock.Any(), gomock.Any(), chatID).
			DoAndReturn(func(ctx context.Context, _ slog.Logger, _ uuid.UUID) (*wsjson.Stream[codersdk.WorkspaceAgentGitServerMessage, codersdk.WorkspaceAgentGitClientMessage], error) {
				agentURL := strings.Replace(agentSrv.URL, "http://", "ws://", 1)
				conn, resp, err := websocket.Dial(ctx, agentURL, nil)
				if err != nil {
					return nil, err
				}
				if resp != nil && resp.Body != nil {
					defer resp.Body.Close()
				}
				// From coderd's perspective: reads server messages
				// from agent, writes client messages to agent.
				s := wsjson.NewStream[
					codersdk.WorkspaceAgentGitServerMessage,
					codersdk.WorkspaceAgentGitClientMessage,
				](conn, websocket.MessageText, websocket.MessageText, logger)
				return s, nil
			})
		// And: We mount the HTTP handler.
		r.With(injectSystemActor, httpmw.ExtractChatParam(mDB)).
			Get("/chats/{chat}/stream/git", api.watchChatGit)

		// Given: We create the HTTP server.
		coderdSrv := httptest.NewServer(r)
		defer coderdSrv.Close()

		// And: Dial the WebSocket as a client.
		wsURL := strings.Replace(coderdSrv.URL, "http://", "ws://", 1)
		clientConn, resp, err := websocket.Dial(ctx, fmt.Sprintf("%s/chats/%s/stream/git", wsURL, chatID), nil)
		require.NoError(t, err)
		if resp.Body != nil {
			defer resp.Body.Close()
		}

		// And: Create a client stream.
		clientStream := wsjson.NewStream[
			codersdk.WorkspaceAgentGitServerMessage,
			codersdk.WorkspaceAgentGitClientMessage,
		](clientConn, websocket.MessageText, websocket.MessageText, logger)
		clientCh := clientStream.Chan()

		// And: Wait for the agent stream to be ready.
		agentStream := testutil.RequireReceive(ctx, t, agentStreamReady)

		// Test agent → client: Send a server message from the
		// agent and verify the client receives it.
		err = agentStream.Send(codersdk.WorkspaceAgentGitServerMessage{
			Type:    codersdk.WorkspaceAgentGitServerMessageTypeChanges,
			Message: "test-changes",
		})
		require.NoError(t, err)

		serverMsg := testutil.RequireReceive(ctx, t, clientCh)
		require.Equal(t, codersdk.WorkspaceAgentGitServerMessageTypeChanges, serverMsg.Type)
		require.Equal(t, "test-changes", serverMsg.Message)

		// Test client → agent: Send a client message and verify
		// the agent receives it.
		agentCh := agentStream.Chan()
		err = clientStream.Send(codersdk.WorkspaceAgentGitClientMessage{
			Type: codersdk.WorkspaceAgentGitClientMessageTypeRefresh,
		})
		require.NoError(t, err)

		clientMsg := testutil.RequireReceive(ctx, t, agentCh)
		require.Equal(t, codersdk.WorkspaceAgentGitClientMessageTypeRefresh, clientMsg.Type)

		// Cleanup: Close the client connection to unwind the
		// proxy chain before closing the servers.
		_ = clientStream.Close(websocket.StatusNormalClosure)
		closeAgentDone()
		coderdSrv.Close()
		agentSrv.Close()
	})

	t.Run("ClientDisconnectTearsDown", func(t *testing.T) {
		t.Parallel()

		// This test ensures that closing the client websocket
		// causes the agent stream to be closed.

		var (
			ctx    = testutil.Context(t, testutil.WaitLong)
			logger = slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug).Named("coderd")

			mCtrl        = gomock.NewController(t)
			mDB          = dbmock.NewMockStore(mCtrl)
			mCoordinator = tailnettest.NewMockCoordinator(mCtrl)
			mAgentConn   = agentconnmock.NewMockAgentConn(mCtrl)

			chatID      = uuid.New()
			workspaceID = uuid.New()
			agentID     = uuid.New()
			resourceID  = uuid.New()

			r = chi.NewMux()

			fAgentProvider = fakeAgentProvider{
				agentConn: func(ctx context.Context, aID uuid.UUID) (_ workspacesdk.AgentConn, release func(), _ error) {
					return mAgentConn, func() {}, nil
				},
			}

			api = API{
				ctx: ctx,
				Options: &Options{
					AgentInactiveDisconnectTimeout: testutil.WaitShort,
					Database:                       mDB,
					Logger:                         logger,
					DeploymentValues:               &codersdk.DeploymentValues{},
					TailnetCoordinator:             tailnettest.NewFakeCoordinator(),
				},
				HTTPAuth: &HTTPAuthorizer{
					Authorizer: &mockAuthorizer{},
					Logger:     logger,
				},
				wsWatcher: httpapi.NewWSWatcher(quartz.NewReal(), nil),
			}
		)

		var tailnetCoordinator tailnet.Coordinator = mCoordinator
		api.TailnetCoordinator.Store(&tailnetCoordinator)
		api.agentProvider = fAgentProvider

		// Setup: Create a fake agent-side websocket server.
		agentDone := make(chan struct{})
		closeAgentDone := sync.OnceFunc(func() { close(agentDone) })
		t.Cleanup(closeAgentDone)
		agentStreamReady := make(chan *wsjson.Stream[
			codersdk.WorkspaceAgentGitClientMessage,
			codersdk.WorkspaceAgentGitServerMessage,
		], 1)
		agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			s := wsjson.NewStream[
				codersdk.WorkspaceAgentGitClientMessage,
				codersdk.WorkspaceAgentGitServerMessage,
			](ws, websocket.MessageText, websocket.MessageText, logger)
			agentStreamReady <- s
			// Keep the handler alive until test signals done.
			<-agentDone
		}))
		defer agentSrv.Close()

		// And: Return a chat with a valid workspace ID.
		mDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(database.Chat{
			ID:          chatID,
			OwnerID:     uuid.New(),
			WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
		}, nil)

		// And: Return the workspace so the handler's
		// workspace-level authz check can run.
		mDB.EXPECT().GetWorkspaceByID(gomock.Any(), workspaceID).Return(database.Workspace{
			ID: workspaceID,
		}, nil)

		// And: Return a connected agent.
		mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), workspaceID).
			Return([]database.WorkspaceAgent{{
				ID:               agentID,
				ResourceID:       resourceID,
				LifecycleState:   database.WorkspaceAgentLifecycleStateReady,
				FirstConnectedAt: sql.NullTime{Valid: true, Time: dbtime.Now()},
				LastConnectedAt:  sql.NullTime{Valid: true, Time: dbtime.Now()},
			}}, nil)

		// And: Allow db2sdk.WorkspaceAgent to complete.
		mCoordinator.EXPECT().Node(gomock.Any()).Return(nil)

		// And: WatchGit dials our fake agent server.
		mAgentConn.EXPECT().WatchGit(gomock.Any(), gomock.Any(), chatID).
			DoAndReturn(func(ctx context.Context, _ slog.Logger, _ uuid.UUID) (*wsjson.Stream[codersdk.WorkspaceAgentGitServerMessage, codersdk.WorkspaceAgentGitClientMessage], error) {
				agentURL := strings.Replace(agentSrv.URL, "http://", "ws://", 1)
				conn, resp, err := websocket.Dial(ctx, agentURL, nil)
				if err != nil {
					return nil, err
				}
				if resp != nil && resp.Body != nil {
					defer resp.Body.Close()
				}
				s := wsjson.NewStream[
					codersdk.WorkspaceAgentGitServerMessage,
					codersdk.WorkspaceAgentGitClientMessage,
				](conn, websocket.MessageText, websocket.MessageText, logger)
				return s, nil
			})
		// And: We mount the HTTP handler.
		r.With(injectSystemActor, httpmw.ExtractChatParam(mDB)).
			Get("/chats/{chat}/stream/git", api.watchChatGit)

		// Given: We create the HTTP server.
		coderdSrv := httptest.NewServer(r)
		defer coderdSrv.Close()

		// And: Dial the WebSocket as a client.
		wsURL := strings.Replace(coderdSrv.URL, "http://", "ws://", 1)
		clientConn, resp, err := websocket.Dial(ctx, fmt.Sprintf("%s/chats/%s/stream/git", wsURL, chatID), nil)
		require.NoError(t, err)
		if resp.Body != nil {
			defer resp.Body.Close()
		}

		// And: Wait for the agent stream to be ready.
		agentStream := testutil.RequireReceive(ctx, t, agentStreamReady)
		agentCh := agentStream.Chan()

		// And: Verify the proxy is working first by sending a
		// message from agent to client.
		err = agentStream.Send(codersdk.WorkspaceAgentGitServerMessage{
			Type:    codersdk.WorkspaceAgentGitServerMessageTypeChanges,
			Message: "hello",
		})
		require.NoError(t, err)

		clientDecoder := wsjson.NewDecoder[codersdk.WorkspaceAgentGitServerMessage](clientConn, websocket.MessageText, logger)
		decodeCh := clientDecoder.Chan()
		serverMsg := testutil.RequireReceive(ctx, t, decodeCh)
		require.Equal(t, "hello", serverMsg.Message)

		// When: We close the client WebSocket.
		clientConn.Close(websocket.StatusNormalClosure, "test closing connection")

		// Then: We expect agentCh to be closed, indicating
		// teardown propagated to the agent side.
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for agent channel to close")

		case _, ok := <-agentCh:
			require.False(t, ok, "agent channel is expected to be closed")
		}

		// Cleanup: Close the servers in the correct order.
		closeAgentDone()
		coderdSrv.Close()
		agentSrv.Close()
	})
}

func TestWatchAgentContainers(t *testing.T) {
	t.Parallel()

	t.Run("CoderdWebSocketCanHandleClientClosing", func(t *testing.T) {
		t.Parallel()

		// This test ensures that the agent containers `/watch` websocket can gracefully
		// handle the client websocket closing. This test was created in
		// response to this issue: https://github.com/coder/coder/issues/19449

		var (
			ctx    = testutil.Context(t, testutil.WaitShort)
			logger = slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug).Named("coderd")
			mClock = quartz.NewMock(t)

			mCtrl        = gomock.NewController(t)
			mDB          = dbmock.NewMockStore(mCtrl)
			mCoordinator = tailnettest.NewMockCoordinator(mCtrl)
			mAgentConn   = agentconnmock.NewMockAgentConn(mCtrl)

			fAgentProvider = fakeAgentProvider{
				agentConn: func(ctx context.Context, agentID uuid.UUID) (_ workspacesdk.AgentConn, release func(), _ error) {
					return mAgentConn, func() {}, nil
				},
			}

			workspaceID = uuid.New()
			agentID     = uuid.New()
			resourceID  = uuid.New()

			containersCh = make(chan codersdk.WorkspaceAgentListContainersResponse)

			r = chi.NewMux()

			api = API{
				ctx: ctx,
				Options: &Options{
					AgentInactiveDisconnectTimeout: testutil.WaitShort,
					Database:                       mDB,
					Logger:                         logger,
					Clock:                          mClock,
					DeploymentValues:               &codersdk.DeploymentValues{},
					TailnetCoordinator:             tailnettest.NewFakeCoordinator(),
				},
				wsWatcher: httpapi.NewWSWatcher(mClock, nil),
			}
		)

		trap := mClock.Trap().NewTicker("WSWatcher")

		defer trap.Close()

		var tailnetCoordinator tailnet.Coordinator = mCoordinator
		api.TailnetCoordinator.Store(&tailnetCoordinator)
		api.agentProvider = fAgentProvider

		// Setup: Allow `ExtractWorkspaceAgentParams` to complete.
		mDB.EXPECT().GetWorkspaceAgentAndWorkspaceByID(gomock.Any(), agentID).Return(database.GetWorkspaceAgentAndWorkspaceByIDRow{
			WorkspaceAgent: database.WorkspaceAgent{
				ID:               agentID,
				ResourceID:       resourceID,
				LifecycleState:   database.WorkspaceAgentLifecycleStateReady,
				FirstConnectedAt: sql.NullTime{Valid: true, Time: dbtime.Now()},
				LastConnectedAt:  sql.NullTime{Valid: true, Time: dbtime.Now()},
			},
			WorkspaceTable: database.WorkspaceTable{
				ID: workspaceID,
			},
		}, nil)

		// And: Allow `db2dsk.WorkspaceAgent` to complete.
		mCoordinator.EXPECT().Node(gomock.Any()).Return(nil)

		// And: Allow `WatchContainers` to be called, returing our `containersCh` channel.
		mAgentConn.EXPECT().WatchContainers(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ slog.Logger) (<-chan codersdk.WorkspaceAgentListContainersResponse, io.Closer, error) {
				return containersCh, &channelCloser{closeFn: func() {
					close(containersCh)
				}}, nil
			})

		// And: We mount the HTTP Handler
		r.With(httpmw.ExtractWorkspaceAgentAndWorkspaceParam(mDB)).
			Get("/workspaceagents/{workspaceagent}/containers/watch", api.watchWorkspaceAgentContainers)

		// Given: We create the HTTP server
		srv := httptest.NewServer(r)
		defer srv.Close()

		// And: Dial the WebSocket
		wsURL := strings.Replace(srv.URL, "http://", "ws://", 1)
		conn, resp, err := websocket.Dial(ctx, fmt.Sprintf("%s/workspaceagents/%s/containers/watch", wsURL, agentID), nil)
		require.NoError(t, err)
		if resp.Body != nil {
			defer resp.Body.Close()
		}

		trap.MustWait(ctx).MustRelease(ctx)

		// And: Create a streaming decoder
		decoder := wsjson.NewDecoder[codersdk.WorkspaceAgentListContainersResponse](conn, websocket.MessageText, logger)
		defer decoder.Close()
		decodeCh := decoder.Chan()

		// And: We can successfully send through the channel.
		testutil.RequireSend(ctx, t, containersCh, codersdk.WorkspaceAgentListContainersResponse{
			Containers: []codersdk.WorkspaceAgentContainer{{
				ID: "test-container-id",
			}},
		})

		// And: Receive the data.
		containerResp := testutil.RequireReceive(ctx, t, decodeCh)
		require.Len(t, containerResp.Containers, 1)
		require.Equal(t, "test-container-id", containerResp.Containers[0].ID)

		// When: We close the WebSocket
		conn.Close(websocket.StatusNormalClosure, "test closing connection")
		mClock.Advance(httpapi.HeartbeatInterval).MustWait(ctx)

		// Then: We expect `containersCh` to be closed.
		select {
		case <-ctx.Done():
			t.Fail()

		case _, ok := <-containersCh:
			require.False(t, ok, "channel is expected to be closed")
		}
	})

	t.Run("CoderdWebSocketCanHandleAgentClosing", func(t *testing.T) {
		t.Parallel()

		// This test ensures that the agent containers `/watch` websocket can gracefully
		// handle the underlying websocket unexpectedly closing. This test was created in
		// response to this issue: https://github.com/coder/coder/issues/19372

		var (
			ctx    = testutil.Context(t, testutil.WaitShort)
			logger = slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug).Named("coderd")

			mCtrl        = gomock.NewController(t)
			mDB          = dbmock.NewMockStore(mCtrl)
			mCoordinator = tailnettest.NewMockCoordinator(mCtrl)
			mAgentConn   = agentconnmock.NewMockAgentConn(mCtrl)

			fAgentProvider = fakeAgentProvider{
				agentConn: func(ctx context.Context, agentID uuid.UUID) (_ workspacesdk.AgentConn, release func(), _ error) {
					return mAgentConn, func() {}, nil
				},
			}

			workspaceID = uuid.New()
			agentID     = uuid.New()
			resourceID  = uuid.New()

			containersCh = make(chan codersdk.WorkspaceAgentListContainersResponse)

			r = chi.NewMux()

			api = API{
				ctx: ctx,
				Options: &Options{
					AgentInactiveDisconnectTimeout: testutil.WaitShort,
					Database:                       mDB,
					Logger:                         logger,
					Clock:                          quartz.NewReal(),
					DeploymentValues:               &codersdk.DeploymentValues{},
					TailnetCoordinator:             tailnettest.NewFakeCoordinator(),
				},
				wsWatcher: httpapi.NewWSWatcher(quartz.NewReal(), nil),
			}
		)

		var tailnetCoordinator tailnet.Coordinator = mCoordinator
		api.TailnetCoordinator.Store(&tailnetCoordinator)
		api.agentProvider = fAgentProvider

		// Setup: Allow `ExtractWorkspaceAgentParams` to complete.
		mDB.EXPECT().GetWorkspaceAgentAndWorkspaceByID(gomock.Any(), agentID).Return(database.GetWorkspaceAgentAndWorkspaceByIDRow{
			WorkspaceAgent: database.WorkspaceAgent{
				ID:               agentID,
				ResourceID:       resourceID,
				LifecycleState:   database.WorkspaceAgentLifecycleStateReady,
				FirstConnectedAt: sql.NullTime{Valid: true, Time: dbtime.Now()},
				LastConnectedAt:  sql.NullTime{Valid: true, Time: dbtime.Now()},
			},
			WorkspaceTable: database.WorkspaceTable{
				ID: workspaceID,
			},
		}, nil)

		// And: Allow `db2dsk.WorkspaceAgent` to complete.
		mCoordinator.EXPECT().Node(gomock.Any()).Return(nil)

		// And: Allow `WatchContainers` to be called, returing our `containersCh` channel.
		mAgentConn.EXPECT().WatchContainers(gomock.Any(), gomock.Any()).
			Return(containersCh, io.NopCloser(&bytes.Buffer{}), nil)

		// And: We mount the HTTP Handler
		r.With(httpmw.ExtractWorkspaceAgentAndWorkspaceParam(mDB)).
			Get("/workspaceagents/{workspaceagent}/containers/watch", api.watchWorkspaceAgentContainers)

		// Given: We create the HTTP server
		srv := httptest.NewServer(r)
		defer srv.Close()

		// And: Dial the WebSocket
		wsURL := strings.Replace(srv.URL, "http://", "ws://", 1)
		conn, resp, err := websocket.Dial(ctx, fmt.Sprintf("%s/workspaceagents/%s/containers/watch", wsURL, agentID), nil)
		require.NoError(t, err)
		if resp.Body != nil {
			defer resp.Body.Close()
		}

		// And: Create a streaming decoder
		decoder := wsjson.NewDecoder[codersdk.WorkspaceAgentListContainersResponse](conn, websocket.MessageText, logger)
		defer decoder.Close()
		decodeCh := decoder.Chan()

		// And: We can successfully send through the channel.
		testutil.RequireSend(ctx, t, containersCh, codersdk.WorkspaceAgentListContainersResponse{
			Containers: []codersdk.WorkspaceAgentContainer{{
				ID: "test-container-id",
			}},
		})

		// And: Receive the data.
		containerResp := testutil.RequireReceive(ctx, t, decodeCh)
		require.Len(t, containerResp.Containers, 1)
		require.Equal(t, "test-container-id", containerResp.Containers[0].ID)

		// When: We close the `containersCh`
		close(containersCh)

		// Then: We expect `decodeCh` to be closed.
		select {
		case <-ctx.Done():
			t.Fail()

		case _, ok := <-decodeCh:
			require.False(t, ok, "channel is expected to be closed")
		}
	})
}

func TestCreateExternalAuthResponse(t *testing.T) {
	t.Parallel()

	// Use a fixed future time.
	expiry := dbtime.Now().Add(8 * time.Hour).UTC()

	assertExpiry := func(t *testing.T, resp agentsdk.ExternalAuthResponse, want time.Time) {
		t.Helper()
		require.Equal(t, want.UTC(), resp.ExpiresAt.UTC(),
			"ExpiresAt should match the expiry passed to createExternalAuthResponse")
	}

	t.Run("WithExpiry", func(t *testing.T) {
		t.Parallel()

		resp, err := createExternalAuthResponse("github", "tok", pqtype.NullRawMessage{}, expiry)
		require.NoError(t, err)
		assertExpiry(t, resp, expiry)
		require.Equal(t, "tok", resp.AccessToken)
	})

	t.Run("ZeroExpiry", func(t *testing.T) {
		t.Parallel()

		// A zero expiry means the token never expires. ExpiresAt should stay zero.
		resp, err := createExternalAuthResponse("github", "tok", pqtype.NullRawMessage{}, time.Time{})
		require.NoError(t, err)
		require.True(t, resp.ExpiresAt.IsZero(), "ExpiresAt should be zero when no expiry is set")
	})

	// Each provider type maps the token into a different Username/Password pair.
	// All of them must also carry ExpiresAt through unchanged.
	providerTests := []struct {
		name         string
		typ          string
		token        string
		wantUsername string
		wantPassword string
	}{
		{
			name:         "GitHub",
			typ:          codersdk.EnhancedExternalAuthProviderGitHub.String(),
			token:        "ghtoken",
			wantUsername: "ghtoken",
			wantPassword: "",
		},
		{
			name:         "GitLab",
			typ:          codersdk.EnhancedExternalAuthProviderGitLab.String(),
			token:        "gltoken",
			wantUsername: "oauth2",
			wantPassword: "gltoken",
		},
		{
			name:         "BitbucketCloud",
			typ:          codersdk.EnhancedExternalAuthProviderBitBucketCloud.String(),
			token:        "bbtoken",
			wantUsername: "x-token-auth",
			wantPassword: "bbtoken",
		},
		{
			name:         "BitbucketServer",
			typ:          codersdk.EnhancedExternalAuthProviderBitBucketServer.String(),
			token:        "bbtoken",
			wantUsername: "x-token-auth",
			wantPassword: "bbtoken",
		},
	}
	for _, tt := range providerTests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			resp, err := createExternalAuthResponse(tt.typ, tt.token, pqtype.NullRawMessage{}, expiry)
			require.NoError(t, err)
			require.Equal(t, tt.wantUsername, resp.Username)
			require.Equal(t, tt.wantPassword, resp.Password)
			require.Equal(t, tt.token, resp.AccessToken)
			assertExpiry(t, resp, expiry)
		})
	}

	t.Run("WithTokenExtra", func(t *testing.T) {
		t.Parallel()

		extra := pqtype.NullRawMessage{
			RawMessage: []byte(`{"user_id":"u_42","scope":"repo"}`),
			Valid:      true,
		}
		resp, err := createExternalAuthResponse("slack", "slacktoken", extra, expiry)
		require.NoError(t, err)
		require.Equal(t, "u_42", resp.TokenExtra["user_id"])
		require.Equal(t, "repo", resp.TokenExtra["scope"])
		assertExpiry(t, resp, expiry)
	})

	t.Run("InvalidExtraJSON", func(t *testing.T) {
		t.Parallel()

		// Malformed JSON in the extra field should produce an error but
		// ExpiresAt should still reflect the expiry that was passed in.
		extra := pqtype.NullRawMessage{
			RawMessage: []byte(`not-valid-json`),
			Valid:      true,
		}
		_, err := createExternalAuthResponse("github", "tok", extra, expiry)
		require.Error(t, err, "malformed extra JSON should produce an error")
	})
}

func TestWriteAgentError(t *testing.T) {
	t.Parallel()

	agentResponse := codersdk.Response{
		Message:     "Agent message.",
		Detail:      "agent detail" + strings.Repeat("x", 4096),
		Validations: []codersdk.ValidationError{{Field: "name", Detail: "agent-validation"}},
	}
	write := func(t *testing.T, agentStatus int) (int, codersdk.Response) {
		t.Helper()
		rw := httptest.NewRecorder()
		err := xerrors.Errorf("wrapped: %w", codersdk.NewError(agentStatus, agentResponse))
		require.True(t, writeAgentError(context.Background(), rw, err, "Failed."))
		var got codersdk.Response
		require.NoError(t, json.NewDecoder(rw.Body).Decode(&got))
		return rw.Code, got
	}

	for _, agentStatus := range []int{http.StatusConflict, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("Relayed%d", agentStatus), func(t *testing.T) {
			t.Parallel()

			code, got := write(t, agentStatus)
			require.Equal(t, agentStatus, code)
			require.Equal(t, agentResponse, got)
		})
	}

	for _, agentStatus := range []int{http.StatusUnauthorized, http.StatusProxyAuthRequired, http.StatusFound} {
		t.Run(fmt.Sprintf("Blocked%d", agentStatus), func(t *testing.T) {
			t.Parallel()

			code, got := write(t, agentStatus)
			require.Equal(t, http.StatusBadGateway, code)
			require.Equal(t, "Failed.", got.Message)
			wantDetail := fmt.Sprintf("The workspace agent responded with status %d: Agent message: agent detail", agentStatus)
			require.True(t, strings.HasPrefix(got.Detail, wantDetail), got.Detail)
			require.Less(t, len(got.Detail), 1024)
			require.Empty(t, got.Validations)
		})
	}
}

func newChatAgentTestHandler(
	t *testing.T,
	logger slog.Logger,
	dialAgent func(ctx context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error),
) (http.Handler, string) {
	t.Helper()

	var (
		mCtrl        = gomock.NewController(t)
		mDB          = dbmock.NewMockStore(mCtrl)
		mCoordinator = tailnettest.NewMockCoordinator(mCtrl)
		workspaceID  = uuid.New()
		agentID      = uuid.New()
		r            = chi.NewMux()
		api          = API{
			ctx: t.Context(),
			Options: &Options{
				AgentInactiveDisconnectTimeout: testutil.WaitShort,
				Database:                       mDB,
				Logger:                         logger,
				DeploymentValues:               &codersdk.DeploymentValues{},
			},
			HTTPAuth: &HTTPAuthorizer{
				Authorizer: &mockAuthorizer{},
				Logger:     logger,
			},
		}
	)
	chatID := uuid.New()
	var tailnetCoordinator tailnet.Coordinator = mCoordinator
	api.TailnetCoordinator.Store(&tailnetCoordinator)
	api.agentProvider = fakeAgentProvider{agentConn: dialAgent}

	mDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(database.Chat{
		ID:          chatID,
		OwnerID:     uuid.New(),
		WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
	}, nil).AnyTimes()
	mDB.EXPECT().GetWorkspaceByID(gomock.Any(), workspaceID).Return(database.Workspace{ID: workspaceID}, nil).AnyTimes()
	mDB.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), workspaceID).
		Return([]database.WorkspaceAgent{{
			ID:               agentID,
			ResourceID:       uuid.New(),
			LifecycleState:   database.WorkspaceAgentLifecycleStateReady,
			FirstConnectedAt: sql.NullTime{Valid: true, Time: dbtime.Now()},
			LastConnectedAt:  sql.NullTime{Valid: true, Time: dbtime.Now()},
		}}, nil).AnyTimes()
	mCoordinator.EXPECT().Node(gomock.Any()).Return(nil).AnyTimes()

	r.With(injectSystemActor, httpmw.ExtractChatParam(mDB)).Route("/chats/{chat}", func(r chi.Router) {
		r.Get("/stream/git", api.watchChatGit)
		r.Get("/diff/local-file", api.getChatDiffLocalFile)
	})
	return r, "/chats/" + chatID.String()
}

func TestChatWorkspaceAgentFailures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name               string
		err                error
		status             int
		wantText           string
		warn, inBody, dial bool
	}{
		{name: "DialFailureHidesError", err: xerrors.New("dial tcp [fd7a:115c:a1e0::1]:4"), status: http.StatusBadGateway, dial: true},
		{name: "DialCanceled", err: context.Canceled, dial: true},
		{name: "OutdatedAgent", err: codersdk.NewError(http.StatusBadRequest, codersdk.Response{
			Message:     "Query parameters have invalid values.",
			Validations: []codersdk.ValidationError{{Field: "root", Detail: "Query param \"root\" is not a valid query param"}},
		}), status: http.StatusConflict, wantText: "Restart the workspace"},
		{name: "FileMissing", err: codersdk.NewError(http.StatusNotFound, codersdk.Response{}), status: http.StatusNotFound, wantText: "Refresh to load the latest changes."},
		{name: "AgentUnauthorized", err: codersdk.NewError(http.StatusUnauthorized, codersdk.Response{Message: "agent says unauthorized"}), status: http.StatusBadGateway, wantText: "Failed to read workspace file."},
		{name: "TransportError", err: xerrors.New("private upstream detail"), status: http.StatusBadGateway, wantText: chatWorkspaceAgentUnreachableDetail, warn: true},
		{name: "BodyReadFails", err: xerrors.New("private upstream detail"), status: http.StatusBadGateway, wantText: "The file transfer ended early. Retry.", warn: true, inBody: true},
		{name: "ShortBody", err: xerrors.Errorf("private upstream detail: %w", io.ErrUnexpectedEOF), status: http.StatusBadGateway, wantText: "The file may have changed during the read. Retry.", warn: true, inBody: true},
		{name: "ReadTimeout", err: context.DeadlineExceeded, status: http.StatusGatewayTimeout, wantText: "did not send the file within", warn: true},
		{name: "BodyTimeout", err: context.DeadlineExceeded, status: http.StatusGatewayTimeout, wantText: "did not send the file within", warn: true, inBody: true},
		{name: "ReadCanceled", err: context.Canceled},
		{name: "BodyCanceled", err: context.Canceled, inBody: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				sink := testutil.NewFakeSink(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				mAgentConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
				if !tc.dial {
					mAgentConn.EXPECT().ReadFileInRoot(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
						DoAndReturn(func(readCtx context.Context, _, _ string, _, _ int64) (io.ReadCloser, string, error) {
							fail := chatAgentReadFunc(func() error {
								if errors.Is(tc.err, context.Canceled) {
									cancel()
								}
								if errors.Is(tc.err, context.DeadlineExceeded) || errors.Is(tc.err, context.Canceled) {
									<-readCtx.Done()
									return readCtx.Err()
								}
								return tc.err
							})
							if tc.inBody {
								return io.NopCloser(fail), "text/plain", nil
							}
							return nil, "", fail()
						})
				}
				h, path := newChatAgentTestHandler(t, sink.Logger(slog.LevelDebug), func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					if tc.dial {
						if errors.Is(tc.err, context.Canceled) {
							cancel()
						}
						return nil, nil, tc.err
					}
					return mAgentConn, func() {}, nil
				})
				if tc.dial {
					path += "/stream/git"
				} else {
					path += "/diff/local-file?repo_root=/repo&path=main.go"
				}
				rw := httptest.NewRecorder()
				rw.Code = 0 // Distinguish no write from an explicit HTTP 200.
				h.ServeHTTP(rw, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
				require.Equal(t, tc.status, rw.Code)
				require.NotContains(t, rw.Body.String(), "private upstream detail")
				require.NotContains(t, rw.Body.String(), "fd7a")
				require.Contains(t, rw.Body.String(), tc.wantText)
				if tc.warn {
					require.Contains(t, rw.Body.String(), "Failed to read workspace file.")
				}
				if tc.dial {
					require.Equal(t, tc.status != 0, len(loggedEntries(sink, slog.LevelError)) > 0)
				} else {
					require.Equal(t, tc.warn, len(loggedEntries(sink, slog.LevelWarn)) > 0)
				}
			})
		})
	}
}

type chatAgentReadFunc func() error

func (f chatAgentReadFunc) Read([]byte) (int, error) { return 0, f() }
