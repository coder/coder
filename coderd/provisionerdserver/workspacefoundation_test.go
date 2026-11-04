package provisionerdserver_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// workspaceFoundationEnv is a workspace whose template is attached to a
// foundation, and a daemon session that can acquire its builds.
type workspaceFoundationEnv struct {
	foundationEnv
	template        database.Template
	templateVersion database.TemplateVersion
	workspace       database.WorkspaceTable
	file            database.File
}

func setupWorkspaceFoundation(t *testing.T) workspaceFoundationEnv {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	env := workspaceFoundationEnv{foundationEnv: setupFoundation(t)}
	env.template = env.attachWorkspace(ctx, t)
	env.templateVersion = dbgen.TemplateVersion(t, env.db, database.TemplateVersion{
		OrganizationID: env.foundation.OrganizationID,
		CreatedBy:      env.user.ID,
		TemplateID:     uuid.NullUUID{UUID: env.template.ID, Valid: true},
	})
	env.workspace = dbgen.Workspace(t, env.db, database.WorkspaceTable{
		OrganizationID: env.foundation.OrganizationID,
		OwnerID:        env.user.ID,
		TemplateID:     env.template.ID,
	})
	hash := uuid.New()
	env.file = dbgen.File(t, env.db, database.File{
		Hash:      hex.EncodeToString(hash[:]),
		CreatedBy: env.user.ID,
	})
	return env
}

// snapshot inserts an output snapshot of the foundation.
func (e workspaceFoundationEnv) snapshot(t *testing.T, seed database.FoundationOutputSnapshot) database.FoundationOutputSnapshot {
	t.Helper()
	build := dbgen.FoundationBuild(t, e.db, database.FoundationBuild{
		FoundationID:        e.foundation.ID,
		FoundationVersionID: e.version.ID,
		Action:              database.FoundationBuildActionApply,
		InitiatorID:         e.user.ID,
	})
	seed.FoundationID = e.foundation.ID
	seed.BuildID = build.ID
	return dbgen.FoundationOutputSnapshot(t, e.db, seed)
}

// queueWorkspaceBuild inserts a workspace build and its pending job, the way
// wsbuilder does.
func (e workspaceFoundationEnv) queueWorkspaceBuild(t *testing.T, transition database.WorkspaceTransition, pinned, statePaired uuid.NullUUID) database.WorkspaceBuild {
	t.Helper()
	buildID := uuid.New()
	job := dbgen.ProvisionerJob(t, e.db, nil, database.ProvisionerJob{
		OrganizationID: e.foundation.OrganizationID,
		InitiatorID:    e.user.ID,
		Provisioner:    database.ProvisionerTypeEcho,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		FileID:         e.file.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
			WorkspaceBuildID: buildID,
		})),
		Tags:             e.pd.Tags,
		RequiredAPIMinor: foundation.RequiredAPIMinor,
	})
	return dbgen.WorkspaceBuild(t, e.db, database.WorkspaceBuild{
		ID:                        buildID,
		WorkspaceID:               e.workspace.ID,
		TemplateVersionID:         e.templateVersion.ID,
		BuildNumber:               1,
		Transition:                transition,
		InitiatorID:               e.user.ID,
		JobID:                     job.ID,
		FoundationSnapshotID:      pinned,
		StateFoundationSnapshotID: statePaired,
	})
}

func (e workspaceFoundationEnv) acquireWorkspaceBuild(ctx context.Context, t *testing.T, build database.WorkspaceBuild) *proto.AcquiredJob_WorkspaceBuild {
	t.Helper()
	acquired, err := e.srv.AcquireJob(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, build.JobID.String(), acquired.JobId)
	payload := acquired.GetWorkspaceBuild()
	require.NotNil(t, payload)
	return payload
}

func (e workspaceFoundationEnv) getWorkspaceBuild(ctx context.Context, t *testing.T, id uuid.UUID) database.WorkspaceBuild {
	t.Helper()
	build, err := e.db.GetWorkspaceBuildByID(ctx, id)
	require.NoError(t, err)
	return build
}

func TestAcquireJob_WorkspaceBuildFoundation(t *testing.T) {
	t.Parallel()

	t.Run("SuppliesSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupWorkspaceFoundation(t)
		otherTemplate := uuid.New()
		snapshot := env.snapshot(t, database.FoundationOutputSnapshot{
			PublicValues:    json.RawMessage(`{"namespace":"shared","cidrs":["10.0.0.0/8"]}`),
			SensitiveValues: []byte(`{"database_url":"postgres://secret"}`),
			OutputMetadata: json.RawMessage(`{
				"namespace": {"type": "string", "sensitive": false},
				"cidrs": {"type": ["list", "string"], "sensitive": false},
				"database_url": {"type": "string", "sensitive": true}
			}`),
			TemplateIDs: []uuid.UUID{env.template.ID, otherTemplate},
		})
		build := env.queueWorkspaceBuild(t, database.WorkspaceTransitionStart, someID(snapshot.ID), uuid.NullUUID{})

		payload := env.acquireWorkspaceBuild(ctx, t, build)
		metadata := payload.GetMetadata()
		require.Equal(t, env.foundation.ID.String(), metadata.GetFoundationId())
		require.Equal(t, env.foundation.Name, metadata.GetFoundationName())
		require.Equal(t, snapshot.ID.String(), metadata.GetFoundationSnapshotId())
		require.Equal(t, []string{env.template.ID.String(), otherTemplate.String()}, metadata.GetFoundationTemplateIds())

		// Every output reaches the daemon, sensitive ones included, and the
		// provisioner splits them.
		want := []*sdkproto.FoundationOutput{
			{Name: "cidrs", Value: []byte(`["10.0.0.0/8"]`), Type: []byte(`["list", "string"]`)},
			{Name: "database_url", Value: []byte(`"postgres://secret"`), Type: []byte(`"string"`), Sensitive: true},
			{Name: "namespace", Value: []byte(`"shared"`), Type: []byte(`"string"`)},
		}
		got := metadata.GetFoundationOutputs()
		require.Len(t, got, len(want))
		for i := range want {
			require.Equal(t, want[i].GetName(), got[i].GetName())
			require.JSONEq(t, string(want[i].GetValue()), string(got[i].GetValue()))
			require.JSONEq(t, string(want[i].GetType()), string(got[i].GetType()))
			require.Equal(t, want[i].GetSensitive(), got[i].GetSensitive())
		}
	})

	t.Run("DeletedFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupWorkspaceFoundation(t)
		snapshot := env.snapshot(t, database.FoundationOutputSnapshot{
			PublicValues:   json.RawMessage(`{"namespace":"shared"}`),
			OutputMetadata: json.RawMessage(`{"namespace": {"type": "string", "sensitive": false}}`),
		})
		require.NoError(t, env.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			ID:        env.foundation.ID,
			UpdatedAt: dbtime.Now(),
		}))
		// Deleting the workspace still needs the outputs its state was built
		// with.
		build := env.queueWorkspaceBuild(t, database.WorkspaceTransitionDelete, someID(snapshot.ID), someID(snapshot.ID))

		metadata := env.acquireWorkspaceBuild(ctx, t, build).GetMetadata()
		require.Equal(t, env.foundation.Name, metadata.GetFoundationName())
		require.Equal(t, snapshot.ID.String(), metadata.GetFoundationSnapshotId())
		require.Len(t, metadata.GetFoundationOutputs(), 1)
	})

	t.Run("NoSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupWorkspaceFoundation(t)
		build := env.queueWorkspaceBuild(t, database.WorkspaceTransitionStart, uuid.NullUUID{}, uuid.NullUUID{})

		metadata := env.acquireWorkspaceBuild(ctx, t, build).GetMetadata()
		require.Empty(t, metadata.GetFoundationId())
		require.Empty(t, metadata.GetFoundationName())
		require.Empty(t, metadata.GetFoundationSnapshotId())
		require.Empty(t, metadata.GetFoundationTemplateIds())
		require.Empty(t, metadata.GetFoundationOutputs())
	})
}

func TestWorkspaceBuildFoundationStatePairing(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		// detached supplies no snapshot to the build, as when the template
		// was detached since the previous build.
		detached bool
		finish   func(ctx context.Context, t *testing.T, srv proto.DRPCProvisionerDaemonServer, jobID string) error
		// paired is true when the build's state ends up paired with the
		// snapshot it was supplied.
		paired bool
	}{
		{
			name: "CompleteJob",
			finish: func(ctx context.Context, _ *testing.T, srv proto.DRPCProvisionerDaemonServer, jobID string) error {
				_, err := srv.CompleteJob(ctx, &proto.CompletedJob{
					JobId: jobID,
					Type: &proto.CompletedJob_WorkspaceBuild_{WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
						State: []byte("new state"),
					}},
				})
				return err
			},
			paired: true,
		},
		{
			name:     "CompleteJobWithoutSnapshot",
			detached: true,
			finish: func(ctx context.Context, _ *testing.T, srv proto.DRPCProvisionerDaemonServer, jobID string) error {
				_, err := srv.CompleteJob(ctx, &proto.CompletedJob{
					JobId: jobID,
					Type: &proto.CompletedJob_WorkspaceBuild_{WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
						State: []byte("new state"),
					}},
				})
				return err
			},
			paired: true,
		},
		{
			name: "FailJobCheckpoint",
			finish: func(ctx context.Context, _ *testing.T, srv proto.DRPCProvisionerDaemonServer, jobID string) error {
				_, err := srv.FailJob(ctx, &proto.FailedJob{
					JobId: jobID,
					Error: "apply failed",
					Type: &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{
						State:             []byte("checkpoint state"),
						StateIsCheckpoint: true,
					}},
				})
				return err
			},
			paired: true,
		},
		{
			name: "FailJobStateNotCheckpoint",
			finish: func(ctx context.Context, _ *testing.T, srv proto.DRPCProvisionerDaemonServer, jobID string) error {
				_, err := srv.FailJob(ctx, &proto.FailedJob{
					JobId: jobID,
					Error: "apply failed",
					Type: &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{
						State: []byte("uncertain state"),
					}},
				})
				return err
			},
			paired: false,
		},
		{
			name: "FailJobWithoutState",
			finish: func(ctx context.Context, _ *testing.T, srv proto.DRPCProvisionerDaemonServer, jobID string) error {
				_, err := srv.FailJob(ctx, &proto.FailedJob{
					JobId: jobID,
					Error: "plan failed",
					Type: &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{
						StateIsCheckpoint: true,
					}},
				})
				return err
			},
			paired: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			env := setupWorkspaceFoundation(t)
			previous := env.snapshot(t, database.FoundationOutputSnapshot{})
			pinned := someID(env.snapshot(t, database.FoundationOutputSnapshot{}).ID)
			if tc.detached {
				pinned = uuid.NullUUID{}
			}
			build := env.queueWorkspaceBuild(t, database.WorkspaceTransitionStart, pinned, someID(previous.ID))
			env.acquireWorkspaceBuild(ctx, t, build)

			require.NoError(t, tc.finish(ctx, t, env.srv, build.JobID.String()))

			got := env.getWorkspaceBuild(ctx, t, build.ID)
			require.Equal(t, pinned, got.FoundationSnapshotID)
			if tc.paired {
				require.Equal(t, pinned, got.StateFoundationSnapshotID)
			} else {
				require.Equal(t, someID(previous.ID), got.StateFoundationSnapshotID)
			}
		})
	}
}
