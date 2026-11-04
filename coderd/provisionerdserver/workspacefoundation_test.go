package provisionerdserver_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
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
	return setupWorkspaceFoundationWith(t, nil)
}

func setupWorkspaceFoundationWith(t *testing.T, ov *overrides) workspaceFoundationEnv {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	env := workspaceFoundationEnv{foundationEnv: setupFoundationWith(t, false, ov)}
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

// undecryptableStore fails to decrypt the sensitive values of every
// snapshot, the way the enterprise database encryption store does when the
// key that encrypted them is not configured.
type undecryptableStore struct {
	database.Store
}

func (s undecryptableStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(undecryptableStore{Store: tx})
	}, opts)
}

func (s undecryptableStore) GetFoundationOutputSnapshotByID(ctx context.Context, id uuid.UUID) (database.FoundationOutputSnapshot, error) {
	if _, err := s.Store.GetFoundationOutputSnapshotByID(ctx, id); err != nil {
		return database.FoundationOutputSnapshot{}, err
	}
	return database.FoundationOutputSnapshot{}, xerrors.Errorf("decrypt sensitive values: %w", database.ErrDecryptFailed)
}

func TestAcquireJob_UndecryptableFoundationOutputs(t *testing.T) {
	t.Parallel()

	setupUndecryptable := func(t *testing.T) (templateJobFoundation, *recordingSlogSink) {
		t.Helper()
		sink := &recordingSlogSink{}
		logger := slog.Make(sink)
		env := setupWorkspaceFoundationWith(t, &overrides{
			wrapDB: func(db database.Store) database.Store {
				return undecryptableStore{Store: db}
			},
			provisionerdLogger: &logger,
		})
		published := env.snapshot(t, database.FoundationOutputSnapshot{
			PublicValues:    json.RawMessage(`{"namespace":"shared"}`),
			SensitiveValues: []byte(`{"token":"secret"}`),
			OutputMetadata: json.RawMessage(`{
				"namespace": {"type": "string", "sensitive": false},
				"token": {"type": "string", "sensitive": true}
			}`),
			TemplateIDs: []uuid.UUID{env.template.ID},
		})
		return templateJobFoundation{workspaceFoundationEnv: env, published: published}, sink
	}

	// requireFallback asserts that the job received the public outputs and a
	// null value for every sensitive output, and that both the job log and
	// the server log say so without including any value.
	requireFallback := func(ctx context.Context, t *testing.T, env templateJobFoundation, sink *recordingSlogSink, jobID uuid.UUID, metadata *sdkproto.Metadata) {
		t.Helper()
		require.Equal(t, env.foundation.ID.String(), metadata.GetFoundationId())
		require.Equal(t, env.published.ID.String(), metadata.GetFoundationSnapshotId())
		require.Equal(t, []string{env.template.ID.String()}, metadata.GetFoundationTemplateIds())
		outputs := metadata.GetFoundationOutputs()
		require.Len(t, outputs, 2)
		require.Equal(t, "namespace", outputs[0].GetName())
		require.JSONEq(t, `"shared"`, string(outputs[0].GetValue()))
		require.Equal(t, "token", outputs[1].GetName())
		require.True(t, outputs[1].GetSensitive())
		require.JSONEq(t, `null`, string(outputs[1].GetValue()))

		logs, err := env.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: jobID})
		require.NoError(t, err)
		require.Len(t, logs, 1)
		require.Equal(t, database.LogLevelWarn, logs[0].Level)
		require.Equal(t, database.LogSourceProvisionerDaemon, logs[0].Source)
		require.Contains(t, logs[0].Output, "Sensitive foundation outputs were unavailable")
		require.Contains(t, logs[0].Output, env.published.ID.String())
		require.NotContains(t, logs[0].Output, "secret")
		job, err := env.db.GetProvisionerJobByID(ctx, jobID)
		require.NoError(t, err)
		require.EqualValues(t, len(logs[0].Output), job.LogsLength)
		require.False(t, job.CompletedAt.Valid, "the job must not fail")

		var warned bool
		for _, entry := range sink.Entries() {
			if entry.Level != slog.LevelWarn {
				continue
			}
			fields := slogFieldsByName(entry.Fields)
			if fields["foundation_snapshot_id"] == env.published.ID {
				warned = true
				require.Equal(t, jobID, fields["job_id"])
			}
			require.NotContains(t, entry.Message, "secret")
		}
		require.True(t, warned, "expected a warning naming the snapshot")
	}

	// A workspace whose state was built with the snapshot can still be
	// deleted.
	t.Run("WorkspaceBuild", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, sink := setupUndecryptable(t)
		build := env.queueWorkspaceBuild(t, database.WorkspaceTransitionDelete, someID(env.published.ID), someID(env.published.ID))

		metadata := env.acquireWorkspaceBuild(ctx, t, build).GetMetadata()
		requireFallback(ctx, t, env, sink, build.JobID, metadata)
	})

	t.Run("Import", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, sink := setupUndecryptable(t)
		version := dbgen.TemplateVersion(t, env.db, database.TemplateVersion{
			OrganizationID:             env.foundation.OrganizationID,
			CreatedBy:                  env.user.ID,
			TemplateID:                 someID(env.template.ID),
			JobID:                      uuid.New(),
			ImportFoundationSnapshotID: someID(env.published.ID),
		})
		env.queueJob(t, database.ProvisionerJobTypeTemplateVersionImport, version.JobID, provisionerdserver.TemplateVersionImportJob{
			TemplateID:        someID(env.template.ID),
			TemplateVersionID: version.ID,
		})

		acquired, err := env.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, version.JobID.String(), acquired.JobId)
		requireFallback(ctx, t, env, sink, version.JobID, acquired.GetTemplateImport().GetMetadata())
	})

	t.Run("DryRun", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, sink := setupUndecryptable(t)
		jobID := uuid.New()
		env.queueJob(t, database.ProvisionerJobTypeTemplateVersionDryRun, jobID, provisionerdserver.TemplateVersionDryRunJob{
			TemplateVersionID:    env.templateVersion.ID,
			WorkspaceName:        "preview",
			FoundationSnapshotID: someID(env.published.ID),
		})

		acquired, err := env.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, jobID.String(), acquired.JobId)
		requireFallback(ctx, t, env, sink, jobID, acquired.GetTemplateDryRun().GetMetadata())
	})
}
