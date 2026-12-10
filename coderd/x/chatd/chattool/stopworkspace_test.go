package chattool_test

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestStopWorkspace(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	forbidBuild := func(t *testing.T) func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
		return func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
			t.Fatal("BuildFn should not be called")
			return codersdk.WorkspaceBuild{}, nil
		}
	}

	t.Run("NoOrDeletedWorkspace", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			seed    chatWorkspaceSeed
			authz   bool
			want    []string
			notWant string
		}{
			{"NoWorkspace", chatWorkspaceSeed{noWorkspace: true}, false, []string{"use create_workspace first"}, ""},
			{"Deleted", chatWorkspaceSeed{deleted: true, transition: database.WorkspaceTransitionDelete}, false, []string{"workspace was deleted", "create_workspace"}, ""},
			{"DormantDeleted", chatWorkspaceSeed{deleted: true, dormant: true, transition: database.WorkspaceTransitionDelete}, true, []string{"workspace was deleted", "create_workspace"}, "forbidden"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				env := newChatWorkspaceEnv(t, db, tc.seed)
				store, runCtx := db, ctx
				if tc.authz {
					store, runCtx = newAuthzDB(t, db), dbauthz.AsChatd(ctx)
				}
				tool := chattool.StopWorkspace(store, env.chat.ID, chattool.StopWorkspaceOptions{BuildFn: forbidBuild(t), WorkspaceMu: &sync.Mutex{}})
				resp := runToolCtx(runCtx, t, tool, "stop_workspace", "{}")
				for _, w := range tc.want {
					require.Contains(t, resp.Content, w)
				}
				if tc.notWant != "" {
					require.NotContains(t, resp.Content, tc.notWant)
				}
			})
		}
	})

	t.Run("AlreadyStopped", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStop})
		tool := chattool.StopWorkspace(db, env.chat.ID, chattool.StopWorkspaceOptions{OwnerID: env.user.ID, BuildFn: forbidBuild(t), WorkspaceMu: &sync.Mutex{}})
		res := decodeJSON[map[string]any](t, runToolCtx(ctx, t, tool, "stop_workspace", "{}"))
		require.Equal(t, true, res["stopped"])
		require.Equal(t, env.ws.Name, res["workspace_name"])
		require.Equal(t, true, res["no_build"])
		require.Nil(t, res["build_id"])

		bound, err := db.GetChatByID(ctx, env.chat.ID)
		require.NoError(t, err)
		require.Equal(t, uuid.NullUUID{UUID: env.build.ID, Valid: true}, bound.BuildID)
	})

	t.Run("RunningAndFailedLatestStop", func(t *testing.T) {
		t.Parallel()
		for _, failedStop := range []bool{false, true} {
			name := "Running"
			tr := database.WorkspaceTransitionStart
			if failedStop {
				name, tr = "FailedLatestStop", database.WorkspaceTransitionStop
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: tr})
				if failedStop {
					now := time.Now().UTC()
					require.NoError(t, db.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
						ID: env.build.JobID, UpdatedAt: now, CompletedAt: sql.NullTime{Time: now, Valid: true}, Error: sql.NullString{String: "latest build failed", Valid: true},
					}))
				}
				var stopCalled atomic.Bool
				var stopBuildID, seenBuildID uuid.UUID
				var updatedCalls atomic.Int32
				tool := chattool.StopWorkspace(db, env.chat.ID, chattool.StopWorkspaceOptions{
					OwnerID: env.user.ID, WorkspaceMu: &sync.Mutex{},
					BuildFn: func(_ context.Context, _, wsID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
						stopCalled.Store(true)
						require.Equal(t, env.ws.ID, wsID)
						require.Equal(t, codersdk.WorkspaceTransitionStop, req.Transition)
						b := dbfake.WorkspaceBuild(t, db, env.ws).Seed(database.WorkspaceBuild{Transition: database.WorkspaceTransitionStop, BuildNumber: 2}).Do()
						stopBuildID = b.Build.ID
						return codersdk.WorkspaceBuild{ID: stopBuildID}, nil
					},
					OnChatUpdated: func(c database.Chat) {
						updatedCalls.Add(1)
						if c.BuildID.Valid {
							seenBuildID = c.BuildID.UUID
						}
					},
				})
				res := decodeJSON[map[string]any](t, runToolCtx(ctx, t, tool, "stop_workspace", "{}"))
				require.True(t, stopCalled.Load())
				require.Equal(t, true, res["stopped"])
				require.Equal(t, env.ws.Name, res["workspace_name"])
				require.Equal(t, stopBuildID.String(), res["build_id"])
				require.Nil(t, res["no_build"])
				require.GreaterOrEqual(t, updatedCalls.Load(), int32(1))
				require.Equal(t, stopBuildID, seenBuildID)
				updated, err := db.GetChatByID(ctx, env.chat.ID)
				require.NoError(t, err)
				require.Equal(t, uuid.NullUUID{UUID: stopBuildID, Valid: true}, updated.BuildID)
			})
		}
	})

	t.Run("AsyncStopBuilds", func(t *testing.T) {
		t.Parallel()
		t.Run("InProgressBuildWaitsThenStops", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStart, starting: true})
			jobRead := make(chan struct{}, 1)
			var stopCalled, onUpdated atomic.Bool
			var stopBuildID uuid.UUID
			tool := chattool.StopWorkspace(&jobInterceptStore{Store: db, jobRead: jobRead}, env.chat.ID, chattool.StopWorkspaceOptions{
				OwnerID: env.user.ID, WorkspaceMu: &sync.Mutex{}, Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
				OnChatUpdated: func(database.Chat) { onUpdated.Store(true) },
				BuildFn: func(_ context.Context, _, wsID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
					stopCalled.Store(true)
					require.Equal(t, env.ws.ID, wsID)
					require.Equal(t, codersdk.WorkspaceTransitionStop, req.Transition)
					b := dbfake.WorkspaceBuild(t, db, env.ws).Seed(database.WorkspaceBuild{Transition: database.WorkspaceTransitionStop, BuildNumber: 2}).Do()
					stopBuildID = b.Build.ID
					return codersdk.WorkspaceBuild{ID: stopBuildID}, nil
				},
			})
			resp := runAsyncToolWithJob(ctx, t, db, jobRead, 1, tool, "stop_workspace", ctx, func() uuid.UUID { return env.build.JobID }, "", "", func() {
				require.False(t, stopCalled.Load())
			})
			require.True(t, stopCalled.Load() && onUpdated.Load())
			res := decodeJSON[map[string]any](t, resp)
			require.Equal(t, true, res["stopped"])
			require.Equal(t, stopBuildID.String(), res["build_id"])
		})

		t.Run("StopTriggeredBuildFailure", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStart})
			var stopJobID, stopBuildID uuid.UUID
			jobRead := make(chan struct{}, 2)
			tool := chattool.StopWorkspace(&jobInterceptStore{Store: db, jobRead: jobRead}, env.chat.ID, chattool.StopWorkspaceOptions{
				OwnerID: env.user.ID, WorkspaceMu: &sync.Mutex{}, Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
				BuildFn: func(_ context.Context, _, wsID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
					require.Equal(t, env.ws.ID, wsID)
					require.Equal(t, codersdk.WorkspaceTransitionStop, req.Transition)
					b := dbfake.WorkspaceBuild(t, db, env.ws).Seed(database.WorkspaceBuild{Transition: database.WorkspaceTransitionStop, BuildNumber: 2}).Starting().Do()
					stopJobID, stopBuildID = b.Build.JobID, b.Build.ID
					return codersdk.WorkspaceBuild{ID: stopBuildID}, nil
				},
			})
			resp := runAsyncToolWithJob(ctx, t, db, jobRead, 2, tool, "stop_workspace", ctx, func() uuid.UUID { return stopJobID }, "terraform destroy failed", "", nil)
			require.False(t, resp.IsError)
			res := decodeJSON[map[string]any](t, resp)
			require.Contains(t, res["error"], "workspace stop build failed")
			require.Equal(t, stopBuildID.String(), res["build_id"])
		})
	})
}
