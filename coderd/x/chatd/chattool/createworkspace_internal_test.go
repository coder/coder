package chattool

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/httpapi/httperror"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

func newCreateWorkspaceMockStore(ctrl *gomock.Controller) *dbmock.MockStore {
	db := dbmock.NewMockStore(ctrl)
	db.EXPECT().GetTemplateVersionByID(gomock.Any(), gomock.Any()).Return(database.TemplateVersion{}, sql.ErrNoRows).AnyTimes()
	return db
}

type cwFixture struct {
	t           *testing.T
	db          *dbmock.MockStore
	ownerID     uuid.UUID
	orgID       uuid.UUID
	chatID      uuid.UUID
	templateID  uuid.UUID
	workspaceID uuid.UUID
	jobID       uuid.UUID
	buildID     uuid.UUID
	agentID     uuid.UUID
}

func newCWFixture(t *testing.T, customStore bool) cwFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	var db *dbmock.MockStore
	if customStore {
		db = dbmock.NewMockStore(ctrl)
	} else {
		db = newCreateWorkspaceMockStore(ctrl)
	}
	return cwFixture{
		t: t, db: db, ownerID: uuid.New(), orgID: uuid.New(), chatID: uuid.New(),
		templateID: uuid.New(), workspaceID: uuid.New(), jobID: uuid.New(), buildID: uuid.New(), agentID: uuid.New(),
	}
}

func (f cwFixture) expectPreCreate(ttl string, ttlErr error) {
	f.db.EXPECT().GetChatByID(gomock.Any(), f.chatID).Return(database.Chat{ID: f.chatID}, nil)
	f.db.EXPECT().GetAuthorizationUserRoles(gomock.Any(), f.ownerID).Return(database.GetAuthorizationUserRolesRow{ID: f.ownerID, Roles: []string{}, Groups: []string{}, Status: database.UserStatusActive}, nil)
	f.db.EXPECT().GetTemplateByID(gomock.Any(), f.templateID).Return(database.Template{ID: f.templateID, OrganizationID: f.orgID, AgentsAllowed: true, ActiveVersionID: uuid.New()}, nil)
	f.db.EXPECT().GetChatWorkspaceTTL(gomock.Any()).Return(ttl, ttlErr)
}

func (f cwFixture) expectBuild(status database.ProvisionerJobStatus, jobErr, errCode string) {
	f.db.EXPECT().GetWorkspaceBuildByID(gomock.Any(), f.buildID).Return(database.WorkspaceBuild{ID: f.buildID, WorkspaceID: f.workspaceID, JobID: f.jobID}, nil)
	job := database.ProvisionerJob{ID: f.jobID, JobStatus: status}
	if status == database.ProvisionerJobStatusSucceeded {
		job.CompletedAt = validNullTime(time.Now())
	}
	if jobErr != "" {
		job.Error = sql.NullString{String: jobErr, Valid: true}
	}
	if errCode != "" {
		job.ErrorCode = sql.NullString{String: errCode, Valid: true}
	}
	f.db.EXPECT().GetProvisionerJobByID(gomock.Any(), f.jobID).Return(job, nil)
}

func (f cwFixture) defaultCreateFn(captured *codersdk.CreateWorkspaceRequest) func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
	return func(_ context.Context, _, _ uuid.UUID, req codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
		if captured != nil {
			*captured = req
		}
		return codersdk.Workspace{ID: f.workspaceID, Name: req.Name, OwnerName: "testuser", LatestBuild: codersdk.WorkspaceBuild{ID: f.buildID}},
			database.Chat{ID: f.chatID, WorkspaceID: uuid.NullUUID{UUID: f.workspaceID, Valid: true}, BuildID: uuid.NullUUID{UUID: f.buildID, Valid: true}}, nil
	}
}

func (f cwFixture) run(opts CreateWorkspaceOptions, input string) (fantasy.ToolResponse, map[string]any) {
	f.t.Helper()
	if opts.OwnerID == uuid.Nil {
		opts.OwnerID = f.ownerID
	}
	if opts.WorkspaceMu == nil {
		opts.WorkspaceMu = &sync.Mutex{}
	}
	opts.Logger = slogtest.Make(f.t, &slogtest.Options{IgnoreErrors: true})
	tool := CreateWorkspace(f.db, f.orgID, f.chatID, opts)
	resp, err := tool.Run(context.Background(), fantasy.ToolCall{ID: "call-1", Name: "create_workspace", Input: input})
	require.NoError(f.t, err)
	var out map[string]any
	if !resp.IsError {
		_ = json.Unmarshal([]byte(resp.Content), &out)
	}
	return resp, out
}

func validNullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: true} }

type ownerContextMatcher struct{ ownerID uuid.UUID }

func (m ownerContextMatcher) Matches(v any) bool {
	ctx, ok := v.(context.Context)
	if !ok {
		return false
	}
	actor, ok := dbauthz.ActorFromContext(ctx)
	return ok && actor.ID == m.ownerID.String()
}
func (ownerContextMatcher) String() string { return "context with owner actor" }

func expectExistingWorkspaceLookup(db *dbmock.MockStore, chatID, wsID, jobID uuid.UUID, wsName string, status database.ProvisionerJobStatus, tr database.WorkspaceTransition) {
	db.EXPECT().GetChatByID(gomock.Any(), chatID).Return(database.Chat{ID: chatID, WorkspaceID: uuid.NullUUID{UUID: wsID, Valid: true}}, nil)
	db.EXPECT().GetWorkspaceByID(gomock.Any(), wsID).Return(database.Workspace{ID: wsID, Name: wsName}, nil)
	db.EXPECT().GetLatestWorkspaceBuildByWorkspaceID(gomock.Any(), wsID).Return(database.WorkspaceBuild{WorkspaceID: wsID, JobID: jobID, Transition: tr}, nil)
	db.EXPECT().GetProvisionerJobByID(gomock.Any(), jobID).Return(database.ProvisionerJob{ID: jobID, JobStatus: status}, nil)
}

func TestCreateWorkspaceDescriptionAndNameRetry(t *testing.T) {
	t.Parallel()
	info := CreateWorkspace(newCreateWorkspaceMockStore(gomock.NewController(t)), uuid.New(), uuid.New(), CreateWorkspaceOptions{}).Info()
	for _, want := range []string{
		"missing tools, skills, MCPs, or context prevent progress",
		"Use the workspace's available context and capabilities to continue the request",
		"user explicitly asks",
		"Prefer existing tools and context when they are sufficient",
		"Readiness does not guarantee skills, MCP tools, or context have finished loading",
		"Do not recreate the workspace to retry discovery",
		"In Plan Mode, workspace MCP tools remain unavailable; do not create a workspace solely to access them",
	} {
		require.Contains(t, info.Description, want)
	}
	require.NotContains(t, info.Description, "only when workspace-backed")
	require.NotContains(t, info.Description, "Do not use this as a default first step")

	var names []string
	ws, _, err := createWorkspaceWithNameRetry(context.Background(), uuid.New(), uuid.New(), codersdk.CreateWorkspaceRequest{Name: "fun-dashboard"},
		func(_ context.Context, _, _ uuid.UUID, req codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
			names = append(names, req.Name)
			if len(names) == 1 {
				return codersdk.Workspace{}, database.Chat{}, httperror.NewResponseError(http.StatusConflict, codersdk.Response{
					Message:     fmt.Sprintf("Workspace %q already exists.", req.Name),
					Validations: []codersdk.ValidationError{{Field: "name", Detail: "This value is already in use and should be unique."}},
				})
			}
			require.Regexp(t, `^fun-dashboard-[0-9a-f]{4}$`, req.Name)
			return codersdk.Workspace{Name: req.Name}, database.Chat{}, nil
		},
	)
	require.NoError(t, err)
	require.Equal(t, []string{"fun-dashboard", ws.Name}, names)

	calls := 0
	otherConflict := httperror.NewResponseError(http.StatusConflict, codersdk.Response{Message: "quota exceeded", Validations: []codersdk.ValidationError{{Field: "quota", Detail: "quota exceeded"}}})
	_, _, err = createWorkspaceWithNameRetry(context.Background(), uuid.New(), uuid.New(), codersdk.CreateWorkspaceRequest{Name: "fun-dashboard"},
		func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
			calls++
			return codersdk.Workspace{}, database.Chat{}, otherConflict
		},
	)
	require.Same(t, otherConflict, err)
	require.Equal(t, 1, calls)
}

func TestWaitForAgentReady(t *testing.T) {
	t.Parallel()
	noopConn := func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return nil, func() {}, nil }
	canceledCtx := func() context.Context { ctx, c := context.WithCancel(context.Background()); c(); return ctx }

	t.Run("LifecycleAndConnectionStates", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			nilDB    bool
			ctx      func() context.Context
			setup    func(db *dbmock.MockStore, a database.WorkspaceAgent)
			connFn   AgentConnFunc
			wantErr  string
			wantKeys map[string]any
		}{
			{"Ready", false, context.Background, func(db *dbmock.MockStore, a database.WorkspaceAgent) {
				db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), a.ID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateReady}, nil)
			}, noopConn, "", map[string]any{}},
			{"NilConnFnReady", false, context.Background, func(db *dbmock.MockStore, a database.WorkspaceAgent) {
				db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), a.ID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateReady}, nil)
			}, nil, "", map[string]any{}},
			{"StartupFails", false, context.Background, func(db *dbmock.MockStore, a database.WorkspaceAgent) {
				db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), a.ID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateStartError}, nil)
			}, noopConn, "", map[string]any{"startup_scripts": "startup_scripts_failed", "lifecycle_state": "start_error"}},
			{"LifecycleReadError", false, context.Background, func(db *dbmock.MockStore, a database.WorkspaceAgent) {
				db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), a.ID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{}, xerrors.New("db down"))
			}, nil, "db down", nil},
			{"LifecycleDeadlineTimeout", false, func() context.Context {
				ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				t.Cleanup(cancel)
				return ctx
			}, func(db *dbmock.MockStore, a database.WorkspaceAgent) {
				db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), a.ID).DoAndReturn(func(ctx context.Context, _ uuid.UUID) (database.GetWorkspaceAgentLifecycleStateByIDRow, error) {
					return database.GetWorkspaceAgentLifecycleStateByIDRow{}, ctx.Err()
				})
			}, nil, "", map[string]any{"startup_scripts": "startup_scripts_timeout"}},
			{"ConnectTimeout", false, canceledCtx, nil, func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				return nil, nil, context.DeadlineExceeded
			}, "", map[string]any{"agent_status": "not_ready"}},
			{"NilDBTimeout", true, canceledCtx, nil, func(ctx context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				return nil, nil, ctx.Err()
			}, "", map[string]any{"agent_status": "not_ready"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				a := database.WorkspaceAgent{ID: uuid.New()}
				var store database.Store
				if !tc.nilDB {
					db := newCreateWorkspaceMockStore(gomock.NewController(t))
					if tc.setup != nil {
						tc.setup(db, a)
					}
					store = db
				}
				res, err := waitForAgentReady(tc.ctx(), store, a, tc.connFn)
				if tc.wantErr != "" {
					require.ErrorContains(t, err, tc.wantErr)
					return
				}
				require.NoError(t, err)
				for k, v := range tc.wantKeys {
					require.Equal(t, v, res[k])
				}
				if len(tc.wantKeys) == 0 {
					require.Empty(t, res)
				}
			})
		}
	})

	t.Run("ExternalAgentsAndAttemptCause", func(t *testing.T) {
		t.Parallel()
		// External agent timeout message.
		db := newCreateWorkspaceMockStore(gomock.NewController(t))
		a := database.WorkspaceAgent{ID: uuid.New(), ResourceID: uuid.New()}
		db.EXPECT().GetWorkspaceResourceByID(gomock.Any(), a.ResourceID).Return(database.WorkspaceResource{ID: a.ResourceID, Type: ExternalAgentResourceType}, nil)
		attempts := 0
		res, err := waitForAgentReady(canceledCtx(), db, a, func(_ context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			attempts++
			require.Equal(t, a.ID, id)
			return nil, nil, context.DeadlineExceeded
		})
		require.NoError(t, err)
		require.GreaterOrEqual(t, attempts, 1)
		require.Equal(t, "not_ready", res["agent_status"])
		require.Equal(t, ExternalAgentUnavailableMessage(a), res["agent_error"])

		// External agent connects on 2nd attempt.
		db2 := newCreateWorkspaceMockStore(gomock.NewController(t))
		db2.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), a.ID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateReady}, nil)
		attempts2 := 0
		res2, err := waitForAgentReady(context.Background(), db2, a, func(_ context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			attempts2++
			if attempts2 == 1 {
				return nil, nil, context.DeadlineExceeded
			}
			return nil, func() {}, nil
		})
		require.NoError(t, err)
		require.Equal(t, 2, attempts2)
		require.NotContains(t, res2, "agent_status")

		// Attempt timeout cause (new vs previously connected).
		for _, tc := range []struct {
			name             string
			firstConn        sql.NullTime
			wantProbeTimeout bool
		}{
			{"NewAgent", sql.NullTime{}, true},
			{"ConnectedBefore", validNullTime(time.Now()), false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				db3 := newCreateWorkspaceMockStore(gomock.NewController(t))
				aid := uuid.New()
				db3.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), aid).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateReady}, nil)
				var cause error
				_, _ = waitForAgentReady(context.Background(), db3, database.WorkspaceAgent{ID: aid, FirstConnectedAt: tc.firstConn}, func(ctx context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					<-ctx.Done()
					cause = context.Cause(ctx)
					return nil, func() {}, nil
				})
				require.Equal(t, tc.wantProbeTimeout, errors.Is(cause, workspacesdk.ErrReadinessProbeTimeout))
			})
		}
	})
}

func TestCreateWorkspace_AgentSelectionBuildOutcomesAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("AgentSelection", func(t *testing.T) {
		t.Parallel()
		// Prefers -coderd-chat suffix.
		f := newCWFixture(t, false)
		f.expectPreCreate("0s", nil)
		f.expectBuild(database.ProvisionerJobStatusSucceeded, "", "")
		chatAgentID := uuid.New()
		f.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return([]database.WorkspaceAgent{
			{ID: uuid.New(), Name: "dev", DisplayOrder: 0},
			{ID: chatAgentID, Name: "dev-coderd-chat", DisplayOrder: 1},
		}, nil)
		f.db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), chatAgentID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateReady}, nil)
		var gotAgent uuid.UUID
		_, res := f.run(CreateWorkspaceOptions{
			CreateFn: f.defaultCreateFn(nil),
			AgentConnFn: func(_ context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				gotAgent = id
				return nil, func() {}, nil
			},
		}, fmt.Sprintf(`{"template_id":%q,"name":"test-chat-agent"}`, f.templateID))
		require.Equal(t, chatAgentID, gotAgent)
		require.Equal(t, f.buildID.String(), res["build_id"])

		// Ambiguous -coderd-chat agents return selection_error immediately.
		f2 := newCWFixture(t, false)
		f2.expectPreCreate("0s", nil)
		f2.expectBuild(database.ProvisionerJobStatusSucceeded, "", "")
		f2.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), f2.workspaceID).Return([]database.WorkspaceAgent{
			{ID: uuid.New(), Name: "alpha-coderd-chat", DisplayOrder: 0},
			{ID: uuid.New(), Name: "beta-coderd-chat", DisplayOrder: 1},
		}, nil)
		_, res2 := f2.run(CreateWorkspaceOptions{
			CreateFn: f2.defaultCreateFn(nil),
			AgentConnFn: func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				t.Fatal("should not dial")
				return nil, nil, nil
			},
		}, fmt.Sprintf(`{"template_id":%q,"name":"test-selection-error"}`, f2.templateID))
		require.Equal(t, true, res2["created"])
		require.Equal(t, "testuser/test-selection-error", res2["workspace_name"])
		require.Equal(t, "selection_error", res2["agent_status"])
		require.Contains(t, res2["agent_error"], "multiple agents match the chat suffix")
	})

	t.Run("PostCreationBuildOutcomes", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			status  database.ProvisionerJobStatus
			jobErr  string
			errCode string
			quota   bool
			wantErr string
		}{
			{"BuildFailure", database.ProvisionerJobStatusFailed, "terraform apply failed", "", false, "workspace build failed"},
			{"QuotaFailure", database.ProvisionerJobStatusFailed, "insufficient quota", string(codersdk.InsufficientQuota), true, "workspace build failed"},
			{"CanceledJob", database.ProvisionerJobStatusCanceled, "", "", false, "build was canceled"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newCWFixture(t, false)
				f.expectPreCreate("0s", nil)
				f.expectBuild(tc.status, tc.jobErr, tc.errCode)
				if tc.quota {
					f.db.EXPECT().GetQuotaConsumedForUser(gomock.Any(), database.GetQuotaConsumedForUserParams{OwnerID: f.ownerID, OrganizationID: f.orgID}).Return(int64(40), nil)
					f.db.EXPECT().GetQuotaAllowanceForUser(gomock.Any(), database.GetQuotaAllowanceForUserParams{UserID: f.ownerID, OrganizationID: f.orgID}).Return(int64(40), nil)
				}
				resp, res := f.run(CreateWorkspaceOptions{CreateFn: f.defaultCreateFn(nil)}, fmt.Sprintf(`{"template_id":%q,"name":"ws-%s"}`, f.templateID, tc.name))
				require.False(t, resp.IsError)
				require.Contains(t, res["error"], tc.wantErr)
				require.Equal(t, f.buildID.String(), res["build_id"])
				if tc.quota {
					require.Equal(t, string(codersdk.InsufficientQuota), res["error_code"])
					require.Equal(t, "Workspace quota reached", res["title"])
					require.Contains(t, res["message"], "workspace quota is full")
					require.NotContains(t, res, "next_steps")
					q := res["quota"].(map[string]any)
					require.Equal(t, float64(40), q["credits_consumed"])
					require.Equal(t, float64(40), q["budget"])
				} else {
					require.NotContains(t, res, "error_code")
					require.NotContains(t, res, "quota")
				}
			})
		}
	})

	t.Run("ExistingBuildQuotaFailure", func(t *testing.T) {
		t.Parallel()
		f := newCWFixture(t, true)
		f.db.EXPECT().GetAuthorizationUserRoles(gomock.Any(), f.ownerID).Return(database.GetAuthorizationUserRolesRow{ID: f.ownerID, Status: database.UserStatusActive}, nil)
		f.db.EXPECT().GetChatByID(gomock.Any(), f.chatID).Return(database.Chat{ID: f.chatID, WorkspaceID: uuid.NullUUID{UUID: f.workspaceID, Valid: true}}, nil)
		f.db.EXPECT().GetWorkspaceByID(gomock.Any(), f.workspaceID).Return(database.Workspace{ID: f.workspaceID, Name: "existing-quota-ws", OrganizationID: f.orgID}, nil)
		f.db.EXPECT().GetLatestWorkspaceBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return(database.WorkspaceBuild{ID: f.buildID, WorkspaceID: f.workspaceID, JobID: f.jobID, Transition: database.WorkspaceTransitionStart}, nil)
		first := f.db.EXPECT().GetProvisionerJobByID(gomock.Any(), f.jobID).Return(database.ProvisionerJob{ID: f.jobID, JobStatus: database.ProvisionerJobStatusRunning}, nil)
		f.db.EXPECT().UpdateChatWorkspaceBinding(gomock.Any(), database.UpdateChatWorkspaceBindingParams{ID: f.chatID, WorkspaceID: uuid.NullUUID{UUID: f.workspaceID, Valid: true}, BuildID: uuid.NullUUID{UUID: f.buildID, Valid: true}}).Return(database.Chat{ID: f.chatID, WorkspaceID: uuid.NullUUID{UUID: f.workspaceID, Valid: true}}, nil)
		f.db.EXPECT().GetWorkspaceBuildByID(gomock.Any(), f.buildID).Return(database.WorkspaceBuild{ID: f.buildID, WorkspaceID: f.workspaceID, JobID: f.jobID, Transition: database.WorkspaceTransitionStart}, nil)
		f.db.EXPECT().GetProvisionerJobByID(gomock.Any(), f.jobID).Return(database.ProvisionerJob{ID: f.jobID, JobStatus: database.ProvisionerJobStatusFailed, Error: sql.NullString{String: "insufficient quota", Valid: true}, ErrorCode: sql.NullString{String: string(codersdk.InsufficientQuota), Valid: true}}, nil).After(first)
		ownerCtx := ownerContextMatcher{ownerID: f.ownerID}
		f.db.EXPECT().GetQuotaConsumedForUser(ownerCtx, database.GetQuotaConsumedForUserParams{OwnerID: f.ownerID, OrganizationID: f.orgID}).Return(int64(40), nil)
		f.db.EXPECT().GetQuotaAllowanceForUser(ownerCtx, database.GetQuotaAllowanceForUserParams{UserID: f.ownerID, OrganizationID: f.orgID}).Return(int64(40), nil)

		resp, res := f.run(CreateWorkspaceOptions{
			CreateFn: func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
				t.Fatal("CreateFn should not be called")
				return codersdk.Workspace{}, database.Chat{}, nil
			},
		}, fmt.Sprintf(`{"template_id":%q,"name":"test-existing-quota"}`, f.templateID))
		require.False(t, resp.IsError)
		require.Equal(t, string(codersdk.InsufficientQuota), res["error_code"])
		require.Contains(t, res["error"], "existing workspace build failed")
		require.Contains(t, res["message"], "could not start this workspace")
		require.Equal(t, f.buildID.String(), res["build_id"])
	})

	t.Run("CreateFnResponderAndExternalAuthErrors", func(t *testing.T) {
		t.Parallel()
		const authURL = "https://coder.example.com/external-auth/github"
		authDetail := fmt.Sprintf("The workspace owner must authenticate with the following external auth providers: GitHub (%s).", authURL)
		for _, tc := range []struct {
			name, msg, detail, wantAction string
			status                        int
			vals                          []codersdk.ValidationError
		}{
			{"StructuredFields", "missing required parameter", "region must be set", "", 400, []codersdk.ValidationError{{Field: "region", Detail: "region must be set"}}},
			{"ExternalAuth", "External auth required.", authDetail, externalAuthRequiredMessage, http.StatusForbidden, []codersdk.ValidationError{{Field: "external_auth", Detail: "github"}}},
			{"OtherValidation", "External auth required.", authDetail, "", http.StatusForbidden, []codersdk.ValidationError{{Field: "region", Detail: "region must be set"}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newCWFixture(t, false)
				f.expectPreCreate("0s", nil)
				resp, _ := f.run(CreateWorkspaceOptions{
					CreateFn: func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
						return codersdk.Workspace{}, database.Chat{}, httperror.NewResponseError(tc.status, codersdk.Response{Message: tc.msg, Detail: tc.detail, Validations: tc.vals})
					},
				}, fmt.Sprintf(`{"template_id":%q,"name":"ws"}`, f.templateID))
				require.False(t, resp.IsError)
				var res struct {
					Error          string                     `json:"error"`
					Detail         string                     `json:"detail"`
					Validations    []codersdk.ValidationError `json:"validations"`
					ActionRequired string                     `json:"action_required"`
				}
				require.NoError(t, json.Unmarshal([]byte(resp.Content), &res))
				require.Equal(t, tc.msg, res.Error)
				require.Equal(t, tc.detail, res.Detail)
				require.Equal(t, tc.vals, res.Validations)
				require.Equal(t, tc.wantAction, res.ActionRequired)
			})
		}
	})
}

func TestCreateWorkspace_TTLValidationPresetsAndCallbacks(t *testing.T) {
	t.Parallel()

	t.Run("GlobalTTL", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, ttl string
			ttlErr    error
			wantTTLMs *int64
		}{
			{"Positive", "2h", nil, new(int64(2 * time.Hour / time.Millisecond))},
			{"Zero", "0s", nil, nil},
			{"DBError", "", xerrors.New("db error"), nil},
			{"Invalid", "not-a-duration", nil, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newCWFixture(t, false)
				f.expectPreCreate(tc.ttl, tc.ttlErr)
				if tc.ttlErr == nil {
					f.expectBuild(database.ProvisionerJobStatusSucceeded, "", "")
					f.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return([]database.WorkspaceAgent{}, nil)
				}
				var got codersdk.CreateWorkspaceRequest
				resp, res := f.run(CreateWorkspaceOptions{CreateFn: f.defaultCreateFn(&got)}, fmt.Sprintf(`{"template_id":%q,"name":"ws_%s"}`, f.templateID, tc.name))
				if tc.ttlErr != nil {
					require.True(t, resp.IsError)
					require.Contains(t, resp.Content, "read chat workspace TTL: db error")
					return
				}
				require.Equal(t, f.buildID.String(), res["build_id"])
				require.Equal(t, tc.wantTTLMs, got.TTLMillis)
			})
		}
	})

	t.Run("CrossOrgExternalAndCallbacks", func(t *testing.T) {
		t.Parallel()
		// Cross-org template rejected.
		f := newCWFixture(t, false)
		f.db.EXPECT().GetChatByID(gomock.Any(), f.chatID).Return(database.Chat{ID: f.chatID}, nil)
		f.db.EXPECT().GetAuthorizationUserRoles(gomock.Any(), f.ownerID).Return(database.GetAuthorizationUserRolesRow{ID: f.ownerID, Status: database.UserStatusActive}, nil)
		f.db.EXPECT().GetTemplateByID(gomock.Any(), f.templateID).Return(database.Template{ID: f.templateID, OrganizationID: uuid.New(), AgentsAllowed: true}, nil)
		resp, _ := f.run(CreateWorkspaceOptions{CreateFn: func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
			t.Fatal("should not create")
			return codersdk.Workspace{}, database.Chat{}, nil
		}}, fmt.Sprintf(`{"template_id":%q}`, f.templateID))
		require.Contains(t, resp.Content, "organization")

		// External agent template blocked.
		fExt := newCWFixture(t, true)
		verID := uuid.New()
		fExt.db.EXPECT().GetChatByID(gomock.Any(), fExt.chatID).Return(database.Chat{ID: fExt.chatID}, nil)
		fExt.db.EXPECT().GetAuthorizationUserRoles(gomock.Any(), fExt.ownerID).Return(database.GetAuthorizationUserRolesRow{ID: fExt.ownerID, Status: database.UserStatusActive}, nil)
		fExt.db.EXPECT().GetTemplateByID(gomock.Any(), fExt.templateID).Return(database.Template{ID: fExt.templateID, OrganizationID: fExt.orgID, AgentsAllowed: true, ActiveVersionID: verID}, nil)
		fExt.db.EXPECT().GetTemplateVersionByID(gomock.Any(), verID).Return(database.TemplateVersion{ID: verID, HasExternalAgent: sql.NullBool{Bool: true, Valid: true}}, nil)
		respExt, _ := fExt.run(CreateWorkspaceOptions{CreateFn: func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
			t.Fatal("should not create")
			return codersdk.Workspace{}, database.Chat{}, nil
		}}, fmt.Sprintf(`{"template_id":%q}`, fExt.templateID))
		require.True(t, respExt.IsError)
		require.Equal(t, createWorkspaceExternalAgentMessage, respExt.Content)

		// OnChatUpdated fires twice (binding + post-build).
		fCB := newCWFixture(t, false)
		fCB.orgID = uuid.Nil
		fCB.expectPreCreate("0s", nil)
		fCB.expectBuild(database.ProvisionerJobStatusSucceeded, "", "")
		fCB.db.EXPECT().GetChatByID(gomock.Any(), fCB.chatID).Return(database.Chat{ID: fCB.chatID, WorkspaceID: uuid.NullUUID{UUID: fCB.workspaceID, Valid: true}}, nil)
		fCB.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), fCB.workspaceID).Return([]database.WorkspaceAgent{}, nil)
		var cbChats []database.Chat
		respCB, _ := fCB.run(CreateWorkspaceOptions{
			CreateFn:      fCB.defaultCreateFn(nil),
			OnChatUpdated: func(c database.Chat) { cbChats = append(cbChats, c) },
		}, fmt.Sprintf(`{"template_id":%q,"name":"cb"}`, fCB.templateID))
		require.False(t, respCB.IsError)
		require.Len(t, cbChats, 2)
		require.Equal(t, uuid.NullUUID{UUID: fCB.buildID, Valid: true}, cbChats[0].BuildID)
		require.Equal(t, fCB.workspaceID, cbChats[1].WorkspaceID.UUID)
	})

	t.Run("Presets", func(t *testing.T) {
		t.Parallel()
		presetID := uuid.New()
		for _, tc := range []struct {
			name, preset, params string
			wantErr              string
		}{
			{"ValidPreset", presetID.String(), "", ""},
			{"InvalidPreset", "not-a-uuid", "", "invalid preset_id"},
			{"PresetAndParams", presetID.String(), `,"parameters":{"region":"us-east"}`, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newCWFixture(t, false)
				f.expectPreCreate("0s", nil)
				if tc.wantErr == "" {
					f.expectBuild(database.ProvisionerJobStatusSucceeded, "", "")
					f.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return([]database.WorkspaceAgent{{ID: f.agentID, Name: "main"}}, nil)
					f.db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), f.agentID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateReady}, nil)
				}
				var got codersdk.CreateWorkspaceRequest
				resp, _ := f.run(CreateWorkspaceOptions{
					CreateFn:    f.defaultCreateFn(&got),
					AgentConnFn: func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return nil, func() {}, nil },
				}, fmt.Sprintf(`{"template_id":%q,"preset_id":%q,"name":"ws"%s}`, f.templateID, tc.preset, tc.params))
				if tc.wantErr != "" {
					require.True(t, resp.IsError)
					require.Contains(t, resp.Content, tc.wantErr)
					return
				}
				require.False(t, resp.IsError, resp.Content)
				require.Equal(t, presetID, got.TemplateVersionPresetID)
				if tc.params != "" {
					require.Equal(t, []codersdk.WorkspaceBuildParameter{{Name: "region", Value: "us-east"}}, got.RichParameterValues)
				}
			})
		}
	})
}

func TestCheckExistingWorkspace(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	baseOpts := func(connFn AgentConnFunc) CreateWorkspaceOptions {
		return CreateWorkspaceOptions{AgentConnFn: connFn, AgentInactiveDisconnectTimeout: 30 * time.Second}
	}

	t.Run("ConnectedAndPreTemplateShortCircuit", func(t *testing.T) {
		t.Parallel()
		f := newCWFixture(t, false)
		expectExistingWorkspaceLookup(f.db, f.chatID, f.workspaceID, f.jobID, "existing-workspace", database.ProvisionerJobStatusSucceeded, database.WorkspaceTransitionStart)
		f.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return([]database.WorkspaceAgent{{
			ID: f.agentID, Name: "dev", CreatedAt: now.Add(-time.Minute), FirstConnectedAt: validNullTime(now.Add(-45 * time.Second)), LastConnectedAt: validNullTime(now.Add(-5 * time.Second)),
		}}, nil)
		f.db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), f.agentID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateReady}, nil)

		resp, res := f.run(CreateWorkspaceOptions{
			AgentInactiveDisconnectTimeout: time.Minute,
			CreateFn: func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
				t.Fatal("should not create")
				return codersdk.Workspace{}, database.Chat{}, nil
			},
			AgentConnFn: func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				t.Fatal("should not dial connected agent")
				return nil, nil, nil
			},
		}, fmt.Sprintf(`{"template_id":%q}`, uuid.New()))
		require.False(t, resp.IsError)
		require.Equal(t, "already_exists", res["status"])
		require.Equal(t, "existing-workspace", res["workspace_name"])
		require.Equal(t, "workspace is already running and recently connected", res["message"])
	})

	t.Run("InProgressBuild", func(t *testing.T) {
		t.Parallel()
		for _, failed := range []bool{false, true} {
			name := "Succeeded"
			secondStatus := database.ProvisionerJobStatusSucceeded
			if failed {
				name, secondStatus = "Failed", database.ProvisionerJobStatusFailed
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := newCWFixture(t, false)
				f.db.EXPECT().GetChatByID(gomock.Any(), f.chatID).Return(database.Chat{ID: f.chatID, WorkspaceID: uuid.NullUUID{UUID: f.workspaceID, Valid: true}}, nil)
				f.db.EXPECT().GetWorkspaceByID(gomock.Any(), f.workspaceID).Return(database.Workspace{ID: f.workspaceID, Name: "building-ws"}, nil)
				f.db.EXPECT().GetLatestWorkspaceBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return(database.WorkspaceBuild{ID: f.buildID, WorkspaceID: f.workspaceID, JobID: f.jobID, Transition: database.WorkspaceTransitionStart}, nil)
				f.db.EXPECT().GetWorkspaceBuildByID(gomock.Any(), f.buildID).Return(database.WorkspaceBuild{ID: f.buildID, WorkspaceID: f.workspaceID, JobID: f.jobID, Transition: database.WorkspaceTransitionStart}, nil)
				first := f.db.EXPECT().GetProvisionerJobByID(gomock.Any(), f.jobID).Return(database.ProvisionerJob{ID: f.jobID, JobStatus: database.ProvisionerJobStatusRunning}, nil)
				f.db.EXPECT().GetProvisionerJobByID(gomock.Any(), f.jobID).Return(database.ProvisionerJob{ID: f.jobID, JobStatus: secondStatus}, nil).After(first)
				f.db.EXPECT().UpdateChatWorkspaceBinding(gomock.Any(), database.UpdateChatWorkspaceBindingParams{ID: f.chatID, WorkspaceID: uuid.NullUUID{UUID: f.workspaceID, Valid: true}, BuildID: uuid.NullUUID{UUID: f.buildID, Valid: true}}).Return(database.Chat{ID: f.chatID, WorkspaceID: uuid.NullUUID{UUID: f.workspaceID, Valid: true}}, nil)
				if !failed {
					f.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return([]database.WorkspaceAgent{}, nil)
				}
				check := baseOpts(nil).checkExistingWorkspace(context.Background(), f.db, f.chatID)
				require.NoError(t, check.Err)
				if failed {
					require.ErrorContains(t, check.BuildErr, "existing workspace build failed")
					require.Equal(t, f.buildID, check.BuildID)
					require.Equal(t, buildFailureActionStart, check.BuildAction)
					return
				}
				require.True(t, check.Done)
				require.Equal(t, false, check.Result["created"])
				require.Equal(t, "already_exists", check.Result["status"])
				require.Equal(t, f.buildID.String(), check.Result["build_id"])
			})
		}
	})

	t.Run("ConnectingDeadStoppedAndDeleted", func(t *testing.T) {
		t.Parallel()
		// Connecting agent waits.
		f := newCWFixture(t, false)
		expectExistingWorkspaceLookup(f.db, f.chatID, f.workspaceID, f.jobID, "existing-workspace", database.ProvisionerJobStatusSucceeded, database.WorkspaceTransitionStart)
		f.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return([]database.WorkspaceAgent{{ID: f.agentID, Name: "dev", CreatedAt: now, ConnectionTimeoutSeconds: 60}}, nil)
		f.db.EXPECT().GetWorkspaceAgentLifecycleStateByID(gomock.Any(), f.agentID).Return(database.GetWorkspaceAgentLifecycleStateByIDRow{LifecycleState: database.WorkspaceAgentLifecycleStateReady}, nil)
		connectCalls := 0
		chk := baseOpts(func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			connectCalls++
			return nil, func() {}, nil
		}).checkExistingWorkspace(context.Background(), f.db, f.chatID)
		require.NoError(t, chk.Err)
		require.True(t, chk.Done)
		require.Equal(t, 1, connectCalls)
		require.Equal(t, "workspace exists and the agent is still connecting", chk.Result["message"])

		// Dead agents (disconnected / timed out) allow creation.
		for _, ag := range []database.WorkspaceAgent{
			{ID: uuid.New(), Name: "disc", CreatedAt: now.Add(-2 * time.Minute), FirstConnectedAt: validNullTime(now.Add(-2 * time.Minute)), LastConnectedAt: validNullTime(now.Add(-time.Minute))},
			{ID: uuid.New(), Name: "to", CreatedAt: now.Add(-2 * time.Second), ConnectionTimeoutSeconds: 1},
		} {
			fd := newCWFixture(t, false)
			expectExistingWorkspaceLookup(fd.db, fd.chatID, fd.workspaceID, fd.jobID, "ws", database.ProvisionerJobStatusSucceeded, database.WorkspaceTransitionStart)
			fd.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), fd.workspaceID).Return([]database.WorkspaceAgent{ag}, nil)
			c := baseOpts(nil).checkExistingWorkspace(context.Background(), fd.db, fd.chatID)
			require.NoError(t, c.Err)
			require.False(t, c.Done)
		}

		// Stopped workspace returns stopped.
		fs := newCWFixture(t, false)
		expectExistingWorkspaceLookup(fs.db, fs.chatID, fs.workspaceID, fs.jobID, "stopped-ws", database.ProvisionerJobStatusSucceeded, database.WorkspaceTransitionStop)
		cs := baseOpts(nil).checkExistingWorkspace(context.Background(), fs.db, fs.chatID)
		require.NoError(t, cs.Err)
		require.True(t, cs.Done)
		require.Equal(t, "stopped", cs.Result["status"])
		require.Contains(t, cs.Result["message"], "start_workspace")

		// Deleted workspace allows creation.
		fdel := newCWFixture(t, false)
		fdel.db.EXPECT().GetChatByID(gomock.Any(), fdel.chatID).Return(database.Chat{ID: fdel.chatID, WorkspaceID: uuid.NullUUID{UUID: fdel.workspaceID, Valid: true}}, nil)
		fdel.db.EXPECT().GetWorkspaceByID(gomock.Any(), fdel.workspaceID).Return(database.Workspace{ID: fdel.workspaceID, Deleted: true}, nil)
		cdel := baseOpts(nil).checkExistingWorkspace(context.Background(), fdel.db, fdel.chatID)
		require.NoError(t, cdel.Err)
		require.False(t, cdel.Done)
	})

	t.Run("DBErrorStopsCreation", func(t *testing.T) {
		t.Parallel()
		dbErr := xerrors.New("db down")
		for _, tc := range []struct {
			name, wantErr string
			setup         func(f cwFixture)
		}{
			{"Build", "get latest build: db down", func(f cwFixture) {
				f.db.EXPECT().GetLatestWorkspaceBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return(database.WorkspaceBuild{}, dbErr)
			}},
			{"Job", "get provisioner job: db down", func(f cwFixture) {
				f.db.EXPECT().GetLatestWorkspaceBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return(database.WorkspaceBuild{ID: f.buildID, JobID: f.jobID}, nil)
				f.db.EXPECT().GetProvisionerJobByID(gomock.Any(), f.jobID).Return(database.ProvisionerJob{}, dbErr)
			}},
			{"Agents", "get workspace agents: db down", func(f cwFixture) {
				f.db.EXPECT().GetLatestWorkspaceBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return(database.WorkspaceBuild{ID: f.buildID, JobID: f.jobID, Transition: database.WorkspaceTransitionStart}, nil)
				f.db.EXPECT().GetProvisionerJobByID(gomock.Any(), f.jobID).Return(database.ProvisionerJob{ID: f.jobID, JobStatus: database.ProvisionerJobStatusSucceeded}, nil)
				f.db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), f.workspaceID).Return(nil, dbErr)
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newCWFixture(t, false)
				f.db.EXPECT().GetChatByID(gomock.Any(), f.chatID).Return(database.Chat{ID: f.chatID, WorkspaceID: uuid.NullUUID{UUID: f.workspaceID, Valid: true}}, nil)
				f.db.EXPECT().GetWorkspaceByID(gomock.Any(), f.workspaceID).Return(database.Workspace{ID: f.workspaceID}, nil)
				tc.setup(f)
				resp, _ := f.run(CreateWorkspaceOptions{CreateFn: func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
					t.Fatal("CreateFn must not run on DB error")
					return codersdk.Workspace{}, database.Chat{}, nil
				}}, fmt.Sprintf(`{"template_id":%q}`, uuid.New()))
				require.True(t, resp.IsError)
				require.Contains(t, resp.Content, tc.wantErr)
			})
		}
	})
}
