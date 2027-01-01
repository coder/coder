package chattool_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestStopWorkspace(t *testing.T) {
	t.Parallel()

	t.Run("NoWorkspace", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)

		user := dbgen.User(t, db, database.User{})
		modelCfg := seedModelConfig(t, db)
		org := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         user.ID,
			OrganizationID: org.ID,
		})
		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "test-stop-no-workspace",
		})

		tool := chattool.StopWorkspace(db, chat.ID, chattool.StopWorkspaceOptions{
			BuildFn: func(_ context.Context, _ uuid.UUID, _ uuid.UUID, _ codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
				t.Fatal("BuildFn should not be called")
				return codersdk.WorkspaceBuild{}, nil
			},
			WorkspaceMu: &sync.Mutex{},
		})

		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: "stop_workspace", Input: "{}"})
		require.NoError(t, err)
		require.Contains(t, resp.Content, "use create_workspace first")
	})

	t.Run("DeletedWorkspace", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)

		user := dbgen.User(t, db, database.User{})
		modelCfg := seedModelConfig(t, db)
		org := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         user.ID,
			OrganizationID: org.ID,
		})
		wsResp := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
			Deleted:        true,
		}).Seed(database.WorkspaceBuild{
			Transition: database.WorkspaceTransitionDelete,
		}).Do()
		ws := wsResp.Workspace

		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
			LastModelConfigID: modelCfg.ID,
			Title:             "test-stop-deleted-workspace",
		})

		tool := chattool.StopWorkspace(db, chat.ID, chattool.StopWorkspaceOptions{
			BuildFn: func(_ context.Context, _ uuid.UUID, _ uuid.UUID, _ codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
				t.Fatal("BuildFn should not be called for deleted workspace")
				return codersdk.WorkspaceBuild{}, nil
			},
			WorkspaceMu: &sync.Mutex{},
		})

		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: "stop_workspace", Input: "{}"})
		require.NoError(t, err)
		require.Contains(t, resp.Content, "workspace was deleted")
		require.Contains(t, resp.Content, "create_workspace")
	})

	// Dormancy auto-delete leaves dormant_at set, which switches the row's
	// RBAC object to workspace_dormant. The chatd actor must still read it
	// so the deleted-workspace guidance is reached instead of a permission
	// failure.
	t.Run("DormantDeletedWorkspace", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)

		user := dbgen.User(t, db, database.User{})
		modelCfg := seedModelConfig(t, db)
		org := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         user.ID,
			OrganizationID: org.ID,
		})
		wsResp := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
			Deleted:        true,
			DormantAt:      sql.NullTime{Time: time.Now(), Valid: true},
		}).Seed(database.WorkspaceBuild{
			Transition: database.WorkspaceTransitionDelete,
		}).Do()
		ws := wsResp.Workspace

		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
			LastModelConfigID: modelCfg.ID,
			Title:             "test-stop-dormant-deleted-workspace",
		})

		authzDB := dbauthz.New(
			db,
			rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()),
			slogtest.Make(t, nil),
			testAccessControlStorePointer(),
		)
		tool := chattool.StopWorkspace(authzDB, chat.ID, chattool.StopWorkspaceOptions{
			BuildFn: func(_ context.Context, _ uuid.UUID, _ uuid.UUID, _ codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
				t.Fatal("BuildFn should not be called for deleted workspace")
				return codersdk.WorkspaceBuild{}, nil
			},
			WorkspaceMu: &sync.Mutex{},
		})

		resp, err := tool.Run(
			dbauthz.AsChatd(ctx),
			fantasy.ToolCall{ID: "call-1", Name: "stop_workspace", Input: "{}"},
		)
		require.NoError(t, err)
		require.Contains(t, resp.Content, "workspace was deleted")
		require.Contains(t, resp.Content, "create_workspace")
		require.NotContains(t, resp.Content, "forbidden")
	})

	t.Run("AlreadyStopped", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)

		user := dbgen.User(t, db, database.User{})
		modelCfg := seedModelConfig(t, db)
		org := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         user.ID,
			OrganizationID: org.ID,
		})
		wsResp := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
		}).Seed(database.WorkspaceBuild{
			Transition: database.WorkspaceTransitionStart,
		}).WithAgent().Do()
		ws := wsResp.Workspace
		stopped := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{
			Transition:  database.WorkspaceTransitionStop,
			BuildNumber: 2,
		}).Do()

		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:           uuid.NullUUID{UUID: wsResp.Agents[0].ID, Valid: true},
			LastModelConfigID: modelCfg.ID,
			Title:             "test-stop-already-stopped",
		})

		tool := chattool.StopWorkspace(db, chat.ID, chattool.StopWorkspaceOptions{
			OwnerID: user.ID,
			BuildFn: func(_ context.Context, _ uuid.UUID, _ uuid.UUID, _ codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
				t.Fatal("BuildFn should not be called for already-stopped workspace")
				return codersdk.WorkspaceBuild{}, nil
			},
			WorkspaceMu: &sync.Mutex{},
		})

		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: "stop_workspace", Input: "{}"})
		require.NoError(t, err)

		var result map[string]any
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
		require.Equal(t, true, result["stopped"])
		require.Equal(t, ws.Name, result["workspace_name"])
		require.Equal(t, true, result["no_build"])
		require.Nil(t, result["build_id"])

		bound, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, uuid.NullUUID{UUID: stopped.Build.ID, Valid: true}, bound.BuildID, "a stale binding must be repaired to the latest build")
		require.Equal(t, chat.AgentID, bound.AgentID, "the prompt describes the workspace from this agent")
	})

	t.Run("RunningWorkspaceStops", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)

		user := dbgen.User(t, db, database.User{})
		modelCfg := seedModelConfig(t, db)
		org := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         user.ID,
			OrganizationID: org.ID,
		})
		wsResp := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
		}).Seed(database.WorkspaceBuild{
			Transition: database.WorkspaceTransitionStart,
		}).Do()
		ws := wsResp.Workspace

		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
			LastModelConfigID: modelCfg.ID,
			Title:             "test-stop-running-workspace",
		})

		var stopCalled atomic.Bool
		var stopBuildID uuid.UUID
		var seenBuildID uuid.UUID
		var onChatUpdatedCalls atomic.Int32
		tool := chattool.StopWorkspace(db, chat.ID, chattool.StopWorkspaceOptions{
			OwnerID: user.ID,
			BuildFn: func(_ context.Context, _ uuid.UUID, wsID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
				stopCalled.Store(true)
				require.Equal(t, ws.ID, wsID)
				require.Equal(t, codersdk.WorkspaceTransitionStop, req.Transition)
				buildResp := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{
					Transition:  database.WorkspaceTransitionStop,
					BuildNumber: 2,
				}).Do()
				stopBuildID = buildResp.Build.ID
				return codersdk.WorkspaceBuild{ID: buildResp.Build.ID}, nil
			},
			WorkspaceMu: &sync.Mutex{},
			OnChatUpdated: func(chat database.Chat) {
				onChatUpdatedCalls.Add(1)
				if chat.BuildID.Valid {
					seenBuildID = chat.BuildID.UUID
				}
			},
		})

		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: "stop_workspace", Input: "{}"})
		require.NoError(t, err)
		require.True(t, stopCalled.Load())

		var result map[string]any
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
		require.Equal(t, true, result["stopped"])
		require.Equal(t, ws.Name, result["workspace_name"])
		require.Equal(t, stopBuildID.String(), result["build_id"])
		require.Nil(t, result["no_build"])

		require.GreaterOrEqual(t, onChatUpdatedCalls.Load(), int32(1))
		require.Equal(t, stopBuildID, seenBuildID)

		updatedChat, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, updatedChat.BuildID.Valid)
		require.Equal(t, stopBuildID, updatedChat.BuildID.UUID)
	})

	t.Run("InProgressBuildWaitsThenStops", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)

		user := dbgen.User(t, db, database.User{})
		modelCfg := seedModelConfig(t, db)
		org := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         user.ID,
			OrganizationID: org.ID,
		})
		first := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
		}).Seed(database.WorkspaceBuild{
			Transition: database.WorkspaceTransitionStart,
		}).WithAgent().Do()
		ws := first.Workspace
		inProgress := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{
			Transition:  database.WorkspaceTransitionStart,
			BuildNumber: 2,
		}).Starting().Do()

		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:           uuid.NullUUID{UUID: first.Agents[0].ID, Valid: true},
			LastModelConfigID: modelCfg.ID,
			Title:             "test-stop-in-progress-build",
		})

		jobRead := make(chan struct{}, 1)
		wrappedDB := &jobInterceptStore{Store: db, jobRead: jobRead}
		var stopCalled atomic.Bool
		var stopBuildID uuid.UUID
		var onChatUpdatedCalled atomic.Bool
		tool := chattool.StopWorkspace(wrappedDB, chat.ID, chattool.StopWorkspaceOptions{
			OwnerID: user.ID,
			BuildFn: func(_ context.Context, _ uuid.UUID, wsID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
				stopCalled.Store(true)
				require.Equal(t, ws.ID, wsID)
				require.Equal(t, codersdk.WorkspaceTransitionStop, req.Transition)
				buildResp := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{
					Transition:  database.WorkspaceTransitionStop,
					BuildNumber: 3,
				}).Do()
				stopBuildID = buildResp.Build.ID
				return codersdk.WorkspaceBuild{ID: buildResp.Build.ID}, nil
			},
			WorkspaceMu: &sync.Mutex{},
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
			OnChatUpdated: func(updated database.Chat) {
				onChatUpdatedCalled.Store(true)
				assert.Equal(t, chat.AgentID, updated.AgentID, "the prompt describes the workspace from this agent")
			},
		})

		type toolResult struct {
			resp fantasy.ToolResponse
			err  error
		}
		done := make(chan toolResult, 1)
		go func() {
			resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: "stop_workspace", Input: "{}"})
			done <- toolResult{resp: resp, err: err}
		}()

		testutil.TryReceive(ctx, t, jobRead)
		require.False(t, stopCalled.Load(), "BuildFn must wait for the in-progress build")

		now := time.Now().UTC()
		require.NoError(t, db.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          inProgress.Build.JobID,
			UpdatedAt:   now,
			CompletedAt: sql.NullTime{Time: now, Valid: true},
		}))

		res := testutil.TryReceive(ctx, t, done)
		require.NoError(t, res.err)
		require.True(t, stopCalled.Load())
		require.True(t, onChatUpdatedCalled.Load())

		var result map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.resp.Content), &result))
		require.Equal(t, true, result["stopped"])
		require.Equal(t, stopBuildID.String(), result["build_id"])
	})

	t.Run("FailedLatestStopBuildStillStops", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)

		user := dbgen.User(t, db, database.User{})
		modelCfg := seedModelConfig(t, db)
		org := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         user.ID,
			OrganizationID: org.ID,
		})
		wsResp := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
		}).Seed(database.WorkspaceBuild{
			Transition: database.WorkspaceTransitionStop,
		}).Do()
		ws := wsResp.Workspace
		now := time.Now().UTC()
		require.NoError(t, db.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          wsResp.Build.JobID,
			UpdatedAt:   now,
			CompletedAt: sql.NullTime{Time: now, Valid: true},
			Error:       sql.NullString{String: "latest build failed", Valid: true},
		}))

		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
			LastModelConfigID: modelCfg.ID,
			Title:             "test-stop-failed-latest-build",
		})

		var stopCalled atomic.Bool
		tool := chattool.StopWorkspace(db, chat.ID, chattool.StopWorkspaceOptions{
			OwnerID: user.ID,
			BuildFn: func(_ context.Context, _ uuid.UUID, _ uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
				stopCalled.Store(true)
				require.Equal(t, codersdk.WorkspaceTransitionStop, req.Transition)
				buildResp := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{
					Transition:  database.WorkspaceTransitionStop,
					BuildNumber: 2,
				}).Do()
				return codersdk.WorkspaceBuild{ID: buildResp.Build.ID}, nil
			},
			WorkspaceMu: &sync.Mutex{},
		})

		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: "stop_workspace", Input: "{}"})
		require.NoError(t, err)
		require.True(t, stopCalled.Load())

		var result map[string]any
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
		require.Equal(t, true, result["stopped"])
	})

	t.Run("StopTriggeredBuildFailure", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)

		user := dbgen.User(t, db, database.User{})
		modelCfg := seedModelConfig(t, db)
		org := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         user.ID,
			OrganizationID: org.ID,
		})
		wsResp := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
		}).Seed(database.WorkspaceBuild{
			Transition: database.WorkspaceTransitionStart,
		}).Do()
		ws := wsResp.Workspace

		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
			LastModelConfigID: modelCfg.ID,
			Title:             "test-stop-triggered-build-failure",
		})

		var stopBuildJobID uuid.UUID
		var stopBuildID uuid.UUID
		stopFn := func(_ context.Context, _ uuid.UUID, wsID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
			require.Equal(t, ws.ID, wsID)
			require.Equal(t, codersdk.WorkspaceTransitionStop, req.Transition)
			buildResp := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{
				Transition:  database.WorkspaceTransitionStop,
				BuildNumber: 2,
			}).Starting().Do()
			stopBuildJobID = buildResp.Build.JobID
			stopBuildID = buildResp.Build.ID
			return codersdk.WorkspaceBuild{ID: buildResp.Build.ID}, nil
		}

		jobRead := make(chan struct{}, 2)
		wrappedDB := &jobInterceptStore{Store: db, jobRead: jobRead}
		tool := chattool.StopWorkspace(wrappedDB, chat.ID, chattool.StopWorkspaceOptions{
			OwnerID:     user.ID,
			BuildFn:     stopFn,
			WorkspaceMu: &sync.Mutex{},
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})

		type toolResult struct {
			resp fantasy.ToolResponse
			err  error
		}
		done := make(chan toolResult, 1)
		go func() {
			resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: "stop_workspace", Input: "{}"})
			done <- toolResult{resp: resp, err: err}
		}()

		testutil.TryReceive(ctx, t, jobRead)
		testutil.TryReceive(ctx, t, jobRead)

		now := time.Now().UTC()
		require.NoError(t, db.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          stopBuildJobID,
			UpdatedAt:   now,
			CompletedAt: sql.NullTime{Time: now, Valid: true},
			Error:       sql.NullString{String: "terraform destroy failed", Valid: true},
		}))

		res := testutil.TryReceive(ctx, t, done)
		require.NoError(t, res.err)

		var result map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.resp.Content), &result))
		require.Contains(t, result["error"], "workspace stop build failed")
		require.Equal(t, stopBuildID.String(), result["build_id"])
		require.False(t, res.resp.IsError,
			"buildToolResponse must not set IsError; chatprompt strips structured fields from error responses")
	})
}
