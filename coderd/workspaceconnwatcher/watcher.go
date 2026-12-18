package workspaceconnwatcher

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"

	"github.com/google/uuid"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/wspubsub"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/wsjson"
	"github.com/coder/websocket"
)

type Watcher struct {
	logger slog.Logger
	sub    pubsub.Subscriber
	db     database.Store
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	wg     sync.WaitGroup
	closed bool
}

// resync is local to the watcher, not a published workspace event.
const resync wspubsub.WorkspaceEventKind = "resync"

func New(ctx context.Context, logger slog.Logger, sub pubsub.Subscriber, db database.Store) *Watcher {
	ctx, cancel := context.WithCancel(ctx)
	w := &Watcher{
		logger: logger.Named("wsconnwatcher"),
		ctx:    ctx,
		cancel: cancel,
		sub:    sub,
		db:     db,
	}
	go func() {
		<-ctx.Done()
		w.Close()
	}()
	return w
}

// @Summary Workspace Agent Connection Watch
// @Description Upgrades to a WebSocket and sends one `workspacesdk.ConnectionWatchEvent` JSON message per event, so that a client can wait for a workspace agent to be ready.
// @Description A `build_update` message holds the `transition` and `job_status` of the latest build, and the server sends one first and again whenever the build number, `transition`, or `job_status` changes.
// @Description An `agent_update` message holds the agent's `id` and `lifecycle` state, and the server sends it only while the latest `start` build has succeeded.
// @Description An `error` message holds a `code`, `retryable`, and `message` and is the last message before the server closes the connection.
// @Description The server closes the connection if you send a message.
// @ID workspace-agent-connection-watch
// @Security CoderSessionToken
// @Produce json
// @Tags Workspaces
// @Param workspace path string true "Workspace ID" format(uuid)
// @Param agent_name query string false "Name of the agent to watch. Required when the workspace has more than one agent."
// @Success 101 {object} workspacesdk.ConnectionWatchEvent
// @Router /api/v2/workspaces/{workspace}/agent-connection-watch [get]
func (w *Watcher) WorkspaceAgentConnectionWatch(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspace := httpmw.WorkspaceParam(r)
	agentName := r.URL.Query().Get("agent_name")

	filteredEvents := make(chan wspubsub.WorkspaceEventKind, 1)
	filteredEvents <- resync
	done := make(chan struct{})
	cancelWorkspaceSubscribe, err := w.sub.SubscribeWithErr(wspubsub.WorkspaceEventChannel(workspace.OwnerID),
		wspubsub.HandleWorkspaceEvent(
			func(ctx context.Context, payload wspubsub.WorkspaceEvent, err error) {
				kind := payload.Kind
				switch {
				case err != nil:
					kind = resync
				case payload.WorkspaceID != workspace.ID:
					return
				case kind != wspubsub.WorkspaceEventKindStateChange && kind != wspubsub.WorkspaceEventKindAgentLifecycleUpdate:
					// Periodic stats and other unrelated events must not fill the queue.
					return
				}
				select {
				case filteredEvents <- kind:
				case <-ctx.Done():
				case <-done:
				}
			}))
	if err != nil {
		w.logger.Error(ctx, "failed to subscribe to workspace events",
			slog.Error(err), slog.F("owner_id", workspace.OwnerID))
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error setting up workspace event subscription",
			// Don't include the error in case it leaks infra details about the pubsub
		})
		return
	}
	defer cancelWorkspaceSubscribe()
	// Release blocked callbacks before unsubscribe waits for them. The
	// pubsub callback context does not follow the watch's lifetime.
	defer close(done)

	closed := false
	w.mu.Lock()
	closed = w.closed
	if !closed {
		w.wg.Add(1)
	}
	w.mu.Unlock()
	if closed {
		w.logger.Debug(ctx, "server is closed, writing error")
		httpapi.Write(ctx, rw, http.StatusServiceUnavailable, codersdk.Response{
			Message: "Server instance is shutting down",
		})
		return
	}
	defer w.wg.Done()

	conn, err := websocket.Accept(rw, r, nil)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Failed to accept WebSocket.",
			Detail:  err.Error(),
		})
		return
	}

	// CloseRead starts a goroutine to read and discard messages from the client,
	// including Pong messages sent in response to our Ping heartbeats.
	_ = conn.CloseRead(ctx)

	ctx, cancel := context.WithCancel(ctx)
	go httpapi.HeartbeatClose(ctx, w.logger, cancel, conn)
	defer cancel()

	u := &updater{
		db:          w.db,
		watcherCtx:  w.ctx,
		connCtx:     ctx,
		conn:        conn,
		workspaceID: workspace.ID,
		events:      filteredEvents,
		agentName:   agentName,
	}
	u.run()
}

func (w *Watcher) Close() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()

	w.cancel()
	w.wg.Wait()
}

type updater struct {
	db          database.Store
	watcherCtx  context.Context
	connCtx     context.Context
	conn        *websocket.Conn
	enc         *wsjson.Encoder[workspacesdk.ConnectionWatchEvent]
	workspaceID uuid.UUID
	events      <-chan wspubsub.WorkspaceEventKind
	agentName   string

	lastBuild database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow
}

func (u *updater) run() {
	u.enc = wsjson.NewEncoder[workspacesdk.ConnectionWatchEvent](u.conn, websocket.MessageText)
	defer func() {
		// this is a no-op if we have already closed for some other reason.
		_ = u.enc.Close(websocket.StatusNormalClosure)
	}()

	for {
		select {
		case <-u.watcherCtx.Done():
			u.errorThenClose(workspacesdk.WatchError{
				Code:      workspacesdk.WatchErrorServerShutdown,
				Retryable: true,
				Message:   "server is shutting down",
			})
			return
		case <-u.connCtx.Done():
			return
		case kind := <-u.events:
			switch kind {
			case resync, wspubsub.WorkspaceEventKindStateChange:
				if kind == resync {
					// Send the current build even if it hasn't changed.
					u.lastBuild = database.GetLatestWorkspaceBuildWithStatusByWorkspaceIDRow{}
				}
				if !u.buildUpdate() {
					return
				}
			case wspubsub.WorkspaceEventKindAgentLifecycleUpdate:
				if !u.maybeSendAgentUpdate() {
					return
				}
			}
		}
	}
}

func (u *updater) buildUpdate() bool {
	build, err := u.db.GetLatestWorkspaceBuildWithStatusByWorkspaceID(u.connCtx, u.workspaceID)
	if err != nil {
		retryable := true
		details := err.Error()
		if errors.Is(err, sql.ErrNoRows) {
			// There is no build (unlikely), or the workspace was deleted. In both cases, retrying won't help.
			retryable = false
		}
		if dbauthz.IsNotAuthorizedError(err) {
			retryable = false
			details = "unauthorized" // security: don't leak internal authz details
		}
		u.errorThenClose(workspacesdk.WatchError{
			Code:      workspacesdk.WatchErrorDatabase,
			Retryable: retryable,
			Message:   "failed to fetch latest workspace build",
			Details:   details,
		})
		return false
	}

	if build.BuildNumber != u.lastBuild.BuildNumber ||
		build.JobStatus != u.lastBuild.JobStatus ||
		build.Transition != u.lastBuild.Transition {
		u.lastBuild = build
		err = u.enc.Encode(workspacesdk.ConnectionWatchEvent{BuildUpdate: &workspacesdk.BuildUpdate{
			Transition: codersdk.WorkspaceTransition(build.Transition),
			JobStatus:  codersdk.ProvisionerJobStatus(build.JobStatus),
		}})
		if err != nil {
			// probably this is just that the connection is closed, but in case there is some actual JSON serialization
			// error, send a close frame.
			_ = u.conn.Close(websocket.StatusInternalError, "failed to encode build update")
			return false
		}
		return u.maybeSendAgentUpdate()
	}
	return true
}

func (u *updater) maybeSendAgentUpdate() (ok bool) {
	if u.lastBuild.Transition != database.WorkspaceTransitionStart ||
		u.lastBuild.JobStatus != database.ProvisionerJobStatusSucceeded {
		// only send agent updates for successfully started workspaces
		return true
	}

	agents, err := u.db.GetWorkspaceAgentsByWorkspaceAndBuildNumber(u.connCtx,
		database.GetWorkspaceAgentsByWorkspaceAndBuildNumberParams{
			WorkspaceID: u.workspaceID,
			BuildNumber: u.lastBuild.BuildNumber,
		})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		details := err.Error()
		retryable := true
		if dbauthz.IsNotAuthorizedError(err) {
			retryable = false
			details = "unauthorized"
		}
		u.errorThenClose(workspacesdk.WatchError{
			Code:      workspacesdk.WatchErrorDatabase,
			Retryable: retryable,
			Message:   "failed to fetch workspace agents",
			Details:   details,
		})
		return false
	}
	if len(agents) == 0 {
		u.errorThenClose(workspacesdk.WatchError{
			Code:      workspacesdk.WatchErrorNoAgents,
			Retryable: false,
			Message:   "no agents found for workspace",
		})
		return false
	}
	if len(agents) > 1 && u.agentName == "" {
		u.errorThenClose(workspacesdk.WatchError{
			Code:      workspacesdk.WatchErrorTooManyAgents,
			Retryable: false,
			Message:   "more than one agent on workspace and target not specified",
		})
		return false
	}
	var agent database.WorkspaceAgent
	if u.agentName == "" {
		agent = agents[0]
	} else {
		for _, a := range agents {
			if a.Name == u.agentName {
				agent = a
				break
			}
		}
		if agent.ID == uuid.Nil {
			u.errorThenClose(workspacesdk.WatchError{
				Code:      workspacesdk.WatchErrorNameNotFound,
				Retryable: false,
				Message:   "target agent not found by name",
			})
			return false
		}
	}

	err = u.enc.Encode(workspacesdk.ConnectionWatchEvent{AgentUpdate: &workspacesdk.AgentUpdate{
		Lifecycle: codersdk.WorkspaceAgentLifecycle(agent.LifecycleState),
		ID:        agent.ID,
	}})
	if err != nil {
		// probably this is just that the connection is closed, but in case there is some actual JSON serialization
		// error, send a close frame.
		_ = u.conn.Close(websocket.StatusInternalError, "failed to encode agent update")
		return false
	}
	return true
}

func (u *updater) errorThenClose(err workspacesdk.WatchError) {
	_ = u.enc.Encode(workspacesdk.ConnectionWatchEvent{Error: &err})
	// ignore encoding errors above because in any case, we are going to close the connection.
	_ = u.conn.Close(websocket.StatusNormalClosure, "error")
}
