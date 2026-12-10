package chattool_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/hcl/v2"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/dynamicparameters"
	"github.com/coder/coder/v2/coderd/httpapi/httperror"
	"github.com/coder/coder/v2/coderd/wsbuilder"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

func TestStartWorkspace(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	noopConn := func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return nil, func() {}, nil }
	forbidBuild := func(t *testing.T) func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
		return func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
			t.Fatal("BuildFn should not be called")
			return codersdk.WorkspaceBuild{}, nil
		}
	}

	t.Run("NoOrDeletedOrFailingWorkspace", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			seed    chatWorkspaceSeed
			authz   bool
			failDB  bool
			wantErr bool
			want    []string
			notWant string
		}{
			{"NoWorkspace", chatWorkspaceSeed{noWorkspace: true}, false, false, false, []string{"no workspace"}, ""},
			{"Deleted", chatWorkspaceSeed{deleted: true, transition: database.WorkspaceTransitionDelete}, false, false, false, []string{"workspace was deleted"}, ""},
			{"DormantDeleted", chatWorkspaceSeed{deleted: true, dormant: true, transition: database.WorkspaceTransitionDelete}, true, false, false, []string{"workspace was deleted", "create_workspace"}, "forbidden"},
			{"LoadErrorGuidance", chatWorkspaceSeed{}, false, true, true, []string{"load workspace: workspace store offline", chattool.WorkspaceUnavailableHint}, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				env := newChatWorkspaceEnv(t, db, tc.seed)
				store := db
				runCtx := ctx
				if tc.authz {
					store = newAuthzDB(t, db)
					runCtx = dbauthz.AsChatd(ctx)
				}
				if tc.failDB {
					store = &failingWorkspaceStore{Store: db}
				}
				tool := chattool.StartWorkspace(store, env.chat.ID, chattool.StartWorkspaceOptions{
					OwnerID: env.user.ID, BuildFn: forbidBuild(t), WorkspaceMu: &sync.Mutex{},
				})
				resp := runToolCtx(runCtx, t, tool, "start_workspace", "{}")
				if tc.wantErr {
					require.True(t, resp.IsError)
				}
				for _, w := range tc.want {
					require.Contains(t, resp.Content, w)
				}
				if tc.notWant != "" {
					require.NotContains(t, resp.Content, tc.notWant)
				}
			})
		}
	})

	t.Run("AlreadyRunning", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			withAgent   func([]*sdkproto.Agent) []*sdkproto.Agent
			readyAgents bool
			forbidConn  bool
			wantStatus  string
			wantErrSub  string
			wantPref    string
			checkRepair bool
		}{
			{name: "RepairsStaleBinding", checkRepair: true},
			{
				name: "PrefersChatSuffixAgent", readyAgents: true, wantPref: "dev-coderd-chat",
				withAgent: func(agents []*sdkproto.Agent) []*sdkproto.Agent {
					agents[0].Name = "dev"
					return append(agents, &sdkproto.Agent{Id: uuid.NewString(), Name: "dev-coderd-chat", Auth: &sdkproto.Agent_Token{Token: uuid.NewString()}, Env: map[string]string{}})
				},
			},
			{name: "NoAgentsReturnsNoAgent", forbidConn: true, wantStatus: "no_agent", withAgent: func([]*sdkproto.Agent) []*sdkproto.Agent { return nil }},
			{
				name: "PreservesSelectionError", forbidConn: true, wantStatus: "selection_error", wantErrSub: "multiple agents match the chat suffix",
				withAgent: func(agents []*sdkproto.Agent) []*sdkproto.Agent {
					agents[0].Name = "alpha-coderd-chat"
					return append(agents, &sdkproto.Agent{Id: uuid.NewString(), Name: "beta-coderd-chat", Auth: &sdkproto.Agent_Token{Token: uuid.NewString()}, Env: map[string]string{}})
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStart, withAgent: tc.withAgent})
				var wantAgentID uuid.UUID
				if tc.readyAgents {
					now := time.Now().UTC()
					for _, a := range env.agents {
						if a.Name == tc.wantPref {
							wantAgentID = a.ID
						}
						require.NoError(t, db.UpdateWorkspaceAgentLifecycleStateByID(ctx, database.UpdateWorkspaceAgentLifecycleStateByIDParams{
							ID: a.ID, LifecycleState: database.WorkspaceAgentLifecycleStateReady, StartedAt: sql.NullTime{Time: now, Valid: true}, ReadyAt: sql.NullTime{Time: now, Valid: true},
						}))
					}
				}
				var gotAgentID uuid.UUID
				tool := chattool.StartWorkspace(db, env.chat.ID, chattool.StartWorkspaceOptions{
					OwnerID: env.user.ID, BuildFn: forbidBuild(t), WorkspaceMu: &sync.Mutex{},
					AgentConnFn: func(_ context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
						if tc.forbidConn {
							t.Fatal("AgentConnFn should not be called")
						}
						gotAgentID = id
						return nil, func() {}, nil
					},
				})
				res := decodeJSON[map[string]any](t, runToolCtx(ctx, t, tool, "start_workspace", "{}"))
				require.Equal(t, true, res["started"])
				if tc.checkRepair {
					require.Nil(t, res["build_id"])
					require.Equal(t, true, res["no_build"])
					bound, err := db.GetChatByID(ctx, env.chat.ID)
					require.NoError(t, err)
					require.Equal(t, uuid.NullUUID{UUID: env.build.ID, Valid: true}, bound.BuildID)
				}
				if tc.wantPref != "" {
					require.Equal(t, wantAgentID, gotAgentID)
				}
				if tc.wantStatus != "" {
					require.Equal(t, tc.wantStatus, res["agent_status"])
				}
				if tc.wantErrSub != "" {
					require.Contains(t, res["agent_error"], tc.wantErrSub)
				}
			})
		}
	})

	t.Run("StoppedAndParameters", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, input string
			wantParams  []codersdk.WorkspaceBuildParameter
		}{
			{"BareStart", "{}", nil},
			{"WithParameters", `{"parameters":{"region":"us-east-1","size":"large"}}`, []codersdk.WorkspaceBuildParameter{{Name: "region", Value: "us-east-1"}, {Name: "size", Value: "large"}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStop})
				var buildID uuid.UUID
				tool := chattool.StartWorkspace(db, env.chat.ID, chattool.StartWorkspaceOptions{
					OwnerID: env.user.ID, AgentConnFn: noopConn, WorkspaceMu: &sync.Mutex{},
					BuildFn: func(_ context.Context, _, wsID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
						require.Equal(t, codersdk.WorkspaceTransitionStart, req.Transition)
						require.Equal(t, env.ws.ID, wsID)
						require.ElementsMatch(t, tc.wantParams, req.RichParameterValues)
						b := dbfake.WorkspaceBuild(t, db, env.ws).Seed(database.WorkspaceBuild{Transition: database.WorkspaceTransitionStart, BuildNumber: 2}).Do()
						buildID = b.Build.ID
						return codersdk.WorkspaceBuild{ID: buildID}, nil
					},
				})
				res := decodeJSON[map[string]any](t, runToolCtx(ctx, t, tool, "start_workspace", tc.input))
				require.Equal(t, true, res["started"])
				require.Equal(t, buildID.String(), res["build_id"])
				require.Nil(t, res["no_build"])
			})
		}
	})

	t.Run("ActiveVersionPolicy", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name                                                string
			requireActive, outdated, wantActiveVer, wantUpdated bool
		}{
			{"NotRequired", false, true, false, false},
			{"RequiredAndCurrent", true, false, true, false},
			{"RequiredAndOutdated", true, true, true, true},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStop})
				if tt.requireActive {
					setRequireActiveVersion(ctx, t, db, env.ws.TemplateID)
				}
				activeVer := env.build.TemplateVersionID
				if tt.outdated {
					activeVer = promoteNewTemplateVersion(t, db, env.ws)
				}
				var gotVer uuid.UUID
				tool := chattool.StartWorkspace(db, env.chat.ID, chattool.StartWorkspaceOptions{
					OwnerID: env.user.ID, AgentConnFn: noopConn, WorkspaceMu: &sync.Mutex{},
					BuildFn: func(_ context.Context, _, _ uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
						gotVer = req.TemplateVersionID
						b := dbfake.WorkspaceBuild(t, db, env.ws).Seed(database.WorkspaceBuild{Transition: database.WorkspaceTransitionStart, BuildNumber: 2}).Do()
						return codersdk.WorkspaceBuild{ID: b.Build.ID}, nil
					},
				})
				res := decodeJSON[map[string]any](t, runToolCtx(ctx, t, tool, "start_workspace", "{}"))
				wantVer := uuid.Nil
				if tt.wantActiveVer {
					wantVer = activeVer
				}
				require.Equal(t, wantVer, gotVer)
				require.Equal(t, true, res["started"])
				if !tt.wantUpdated {
					require.NotContains(t, res, "updated_to_active_version")
					return
				}
				require.Equal(t, true, res["updated_to_active_version"])
				require.Equal(t, "template requires active versions", res["update_reason"])
				require.Contains(t, res["message"], "updated to the active template version")
			})
		}
	})

	t.Run("RejectedStart", func(t *testing.T) {
		t.Parallel()
		regionReq := hcl.Diagnostics{{Severity: hcl.DiagError, Summary: "Required parameter not provided", Detail: "region must be set"}}
		regionVals := []codersdk.ValidationError{{Field: "region", Detail: "Required parameter not provided; region must be set"}}
		keyedDiag := wsbuilder.BuildError{Status: http.StatusBadRequest, Message: "resolve parameters", Wrapped: &dynamicparameters.DiagnosticError{Message: "Unable to validate parameters", KeyedDiagnostics: map[string]hcl.Diagnostics{"region": regionReq}}}

		for _, tt := range []struct {
			name, wantErr, wantDetail string
			requireActive, wantTmplID bool
			err                       error
			wantVals                  []codersdk.ValidationError
		}{
			{name: "KeyedDiagnostics", requireActive: true, err: keyedDiag, wantDetail: keyedDiag.Error(), wantVals: regionVals, wantTmplID: true},
			{name: "KeyedAndTopLevel", requireActive: true, err: wsbuilder.BuildError{Status: http.StatusBadRequest, Message: "resolve parameters", Wrapped: &dynamicparameters.DiagnosticError{Message: "Unable to validate parameters", Diagnostics: hcl.Diagnostics{{Severity: hcl.DiagError, Summary: "Invalid template", Detail: "owner data is unavailable"}}, KeyedDiagnostics: map[string]hcl.Diagnostics{"region": regionReq}}}, wantDetail: "Invalid template; owner data is unavailable", wantVals: regionVals, wantTmplID: true},
			{name: "ClassicParameter", requireActive: true, err: wsbuilder.BuildError{Status: http.StatusBadRequest, Message: `Unable to validate parameter "region"`, Wrapped: errors.Join(dynamicparameters.ErrParameterValidation, xerrors.New("region is required"))}, wantDetail: "Unable to validate parameter \"region\": parameter validation failed\nregion is required", wantTmplID: true},
			{name: "MessageOnly", requireActive: true, err: &dynamicparameters.DiagnosticError{Message: "Unable to validate parameters"}, wantDetail: "Unable to validate parameters", wantTmplID: true},
			{name: "NotAParameterError", requireActive: true, err: httperror.NewResponseError(http.StatusBadGateway, codersdk.Response{Message: "workspace start failed", Detail: "temporary provisioner outage"}), wantErr: "workspace start failed", wantDetail: "temporary provisioner outage"},
			{name: "ParameterErrorWithoutUpdate", err: keyedDiag, wantErr: "Unable to validate parameters", wantVals: regionVals, wantTmplID: true},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStop})
				if tt.requireActive {
					setRequireActiveVersion(ctx, t, db, env.ws.TemplateID)
				}
				promoteNewTemplateVersion(t, db, env.ws)
				tool := chattool.StartWorkspace(db, env.chat.ID, chattool.StartWorkspaceOptions{
					OwnerID: env.user.ID, WorkspaceMu: &sync.Mutex{},
					BuildFn: func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
						return codersdk.WorkspaceBuild{}, tt.err
					},
				})
				resp := runToolCtx(ctx, t, tool, "start_workspace", "{}")
				require.False(t, resp.IsError)
				res := decodeJSON[struct {
					Error       string                     `json:"error"`
					Detail      string                     `json:"detail"`
					TemplateID  string                     `json:"template_id"`
					Validations []codersdk.ValidationError `json:"validations"`
				}](t, resp)
				if tt.wantErr == "" {
					require.Contains(t, res.Error, "read_template")
					require.Contains(t, res.Error, "retry start_workspace")
				} else {
					require.Equal(t, tt.wantErr, res.Error)
				}
				require.Equal(t, tt.wantDetail, res.Detail)
				require.Equal(t, tt.wantVals, res.Validations)
				wantTID := ""
				if tt.wantTmplID {
					wantTID = env.ws.TemplateID.String()
				}
				require.Equal(t, wantTID, res.TemplateID)
			})
		}
	})

	t.Run("AsyncBuilds", func(t *testing.T) {
		t.Parallel()
		t.Run("InProgressBuild", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStart, starting: true})
			jobRead := make(chan struct{}, 1)
			var onUpdated atomic.Bool
			tool := chattool.StartWorkspace(&jobInterceptStore{Store: db, jobRead: jobRead}, env.chat.ID, chattool.StartWorkspaceOptions{
				OwnerID: env.user.ID, AgentConnFn: noopConn, BuildFn: forbidBuild(t), WorkspaceMu: &sync.Mutex{},
				Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), OnChatUpdated: func(database.Chat) { onUpdated.Store(true) },
			})
			resp := runAsyncToolWithJob(ctx, t, db, jobRead, 1, tool, "start_workspace", ctx, func() uuid.UUID { return env.build.JobID }, "", "", nil)
			res := decodeJSON[map[string]any](t, resp)
			require.Equal(t, true, res["started"])
			require.Equal(t, env.build.ID.String(), res["build_id"])
			require.True(t, onUpdated.Load())
		})

		t.Run("FailedBuildQuota", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStart, starting: true, dailyCost: 40, everyoneAllowance: 40})
			jobRead := make(chan struct{}, 1)
			tool := chattool.StartWorkspace(&jobInterceptStore{Store: newAuthzDB(t, db), jobRead: jobRead}, env.chat.ID, chattool.StartWorkspaceOptions{
				OwnerID: env.user.ID, AgentConnFn: noopConn, BuildFn: forbidBuild(t), WorkspaceMu: &sync.Mutex{}, Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
			})
			resp := runAsyncToolWithJob(ctx, t, db, jobRead, 1, tool, "start_workspace", dbauthz.AsChatd(ctx), func() uuid.UUID { return env.build.JobID }, "insufficient quota", string(codersdk.InsufficientQuota), nil)
			require.False(t, resp.IsError)
			res := decodeJSON[map[string]any](t, resp)
			require.Contains(t, res["error"], "waiting for in-progress build")
			require.Equal(t, string(codersdk.InsufficientQuota), res["error_code"])
			require.Equal(t, "Workspace quota reached", res["title"])
			require.Contains(t, res["message"], "workspace quota is full")
			require.Equal(t, env.build.ID.String(), res["build_id"])
			quota := res["quota"].(map[string]any)
			require.Equal(t, float64(40), quota["credits_consumed"])
			require.Equal(t, float64(40), quota["budget"])
		})

		t.Run("StartTriggeredBuildFailure", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			env := newChatWorkspaceEnv(t, db, chatWorkspaceSeed{transition: database.WorkspaceTransitionStop})
			var buildJobID, buildID uuid.UUID
			jobRead := make(chan struct{}, 2)
			tool := chattool.StartWorkspace(&jobInterceptStore{Store: db, jobRead: jobRead}, env.chat.ID, chattool.StartWorkspaceOptions{
				OwnerID: env.user.ID, AgentConnFn: noopConn, WorkspaceMu: &sync.Mutex{}, Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
				BuildFn: func(_ context.Context, _, wsID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
					require.Equal(t, codersdk.WorkspaceTransitionStart, req.Transition)
					require.Equal(t, env.ws.ID, wsID)
					b := dbfake.WorkspaceBuild(t, db, env.ws).Seed(database.WorkspaceBuild{Transition: database.WorkspaceTransitionStart, BuildNumber: 2}).Starting().Do()
					buildJobID, buildID = b.Build.JobID, b.Build.ID
					return codersdk.WorkspaceBuild{ID: buildID}, nil
				},
			})
			resp := runAsyncToolWithJob(ctx, t, db, jobRead, 2, tool, "start_workspace", ctx, func() uuid.UUID { return buildJobID }, "terraform apply failed", "", nil)
			require.False(t, resp.IsError)
			res := decodeJSON[map[string]any](t, resp)
			require.Contains(t, res["error"], "workspace start build failed")
			require.Equal(t, buildID.String(), res["build_id"])
			require.NotContains(t, res, "error_code")
			require.NotContains(t, res, "quota")
		})
	})
}

type failingWorkspaceStore struct{ database.Store }

func (*failingWorkspaceStore) GetWorkspaceByID(context.Context, uuid.UUID) (database.Workspace, error) {
	return database.Workspace{}, xerrors.New("workspace store offline")
}

func setRequireActiveVersion(ctx context.Context, t *testing.T, db database.Store, templateID uuid.UUID) {
	t.Helper()
	require.NoError(t, db.UpdateTemplateAccessControlByID(ctx, database.UpdateTemplateAccessControlByIDParams{ID: templateID, RequireActiveVersion: true}))
}

func promoteNewTemplateVersion(t *testing.T, db database.Store, ws database.WorkspaceTable) uuid.UUID {
	t.Helper()
	return dbfake.TemplateVersion(t, db).Seed(database.TemplateVersion{
		TemplateID: uuid.NullUUID{UUID: ws.TemplateID, Valid: true}, OrganizationID: ws.OrganizationID, CreatedBy: ws.OwnerID,
	}).Do().TemplateVersion.ID
}
