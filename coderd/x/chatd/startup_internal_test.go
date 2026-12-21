package chatd

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/quartz"
)

func TestGetWorkspaceConn_BlockingStartup(t *testing.T) {
	t.Parallel()

	for _, cached := range []bool{false, true} {
		name := "NewConnection"
		if cached {
			name = "CachedConnection"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name        string
				state       database.WorkspaceAgentLifecycleState
				cachedState database.WorkspaceAgentLifecycleState
				blocking    bool
				wantErr     bool
			}{
				{"Created", database.WorkspaceAgentLifecycleStateCreated, "", true, true},
				{"Starting", database.WorkspaceAgentLifecycleStateStarting, "", true, true},
				{"StaleReady", database.WorkspaceAgentLifecycleStateStarting, database.WorkspaceAgentLifecycleStateReady, true, true},
				{"NonBlocking", database.WorkspaceAgentLifecycleStateStarting, "", false, false},
				{"Ready", database.WorkspaceAgentLifecycleStateReady, "", true, false},
				{"StartError", database.WorkspaceAgentLifecycleStateStartError, "", true, false},
				{"StartTimeout", database.WorkspaceAgentLifecycleStateStartTimeout, "", true, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					ctrl := gomock.NewController(t)
					db := dbmock.NewMockStore(ctrl)
					clock := quartz.NewMock(t)
					ownerID := uuid.New()
					orgID := uuid.New()
					//nolint:gocritic // Exercise startup checks without system permissions.
					ctx := dbauthz.As(t.Context(), rbac.Subject{
						ID: ownerID.String(), Scope: rbac.ScopeAll,
						Roles: rbac.Roles{{
							Identifier: rbac.RoleIdentifier{Name: "workspace-reader"},
							ByOrgID: map[string]rbac.OrgPermissions{orgID.String(): {
								Member: rbac.Permissions(map[string][]policy.Action{
									rbac.ResourceWorkspace.Type: {policy.ActionRead},
								}),
							}},
						}},
					})
					db.EXPECT().Wrappers().Return(nil).AnyTimes()
					authzDB := dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), slogtest.Make(t, nil), nil)
					agent := database.WorkspaceAgent{
						ID: uuid.New(), LifecycleState: tc.state,
						FirstConnectedAt: sql.NullTime{Time: clock.Now(), Valid: true},
						LastConnectedAt:  sql.NullTime{Time: clock.Now(), Valid: true},
					}
					chat := database.Chat{
						ID:          uuid.New(),
						OwnerID:     ownerID,
						WorkspaceID: uuid.NullUUID{UUID: uuid.New(), Valid: true},
						AgentID:     uuid.NullUUID{UUID: agent.ID, Valid: true},
					}
					db.EXPECT().GetWorkspaceByAgentID(gomock.Any(), agent.ID).
						Return(database.Workspace{ID: chat.WorkspaceID.UUID, OwnerID: ownerID, OrganizationID: orgID}, nil).AnyTimes()
					// The agent cached during preparation may still say starting
					// after startup finishes. Read the live lifecycle on retry.
					state := tc.state
					if tc.cachedState != "" {
						agent.LifecycleState = tc.cachedState
					}
					db.EXPECT().GetWorkspaceAgentByID(gomock.Any(), agent.ID).
						DoAndReturn(func(context.Context, uuid.UUID) (database.WorkspaceAgent, error) {
							fresh := agent
							fresh.LifecycleState = state
							return fresh, nil
						}).AnyTimes()
					db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), agent.ID).
						DoAndReturn(func(context.Context, uuid.UUID) (database.GetWorkspaceAgentLifecycleStateByIDRow, error) {
							return database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: state}, nil
						}).AnyTimes()
					db.EXPECT().GetWorkspaceAgentScriptsByAgentIDs(gomock.Any(), []uuid.UUID{agent.ID}).
						Return([]database.GetWorkspaceAgentScriptsByAgentIDsRow{{
							WorkspaceAgentID: agent.ID, RunOnStart: true, StartBlocksLogin: tc.blocking,
						}}, nil).AnyTimes()

					conn := agentconnmock.NewMockAgentConn(ctrl)
					conn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
					server := &Server{
						db: authzDB, clock: clock, logger: slogtest.Make(t, nil),
						agentInactiveDisconnectTimeout: time.Minute, dialTimeout: time.Minute,
						agentConnFn: func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
							return conn, func() {}, nil
						},
					}
					workspaceCtx := turnWorkspaceContext{
						server: server, chatStateMu: &sync.Mutex{}, currentChat: &chat,
						agent: agent, agentLoaded: true, cachedWorkspaceID: chat.WorkspaceID,
					}
					if cached {
						workspaceCtx.conn = conn
						workspaceCtx.releaseConn = func() {}
					}
					t.Cleanup(workspaceCtx.close)

					got, err := workspaceCtx.getWorkspaceConn(ctx)
					if tc.wantErr {
						require.ErrorContains(t, err, "startup scripts are still running")
						require.Nil(t, got)
						state = database.WorkspaceAgentLifecycleStateReady
						got, err = workspaceCtx.getWorkspaceConn(ctx)
					}
					require.NoError(t, err)
					require.Same(t, conn, got)
				})
			}
		})
	}
}
