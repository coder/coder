package provisionerdserver_test

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/jobreaper"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// foundationEnv is a provisioner daemon session and a foundation whose builds
// the daemon can acquire.
type foundationEnv struct {
	srv        proto.DRPCProvisionerDaemonServer
	db         database.Store
	ps         pubsub.Pubsub
	pd         database.ProvisionerDaemon
	user       database.User
	foundation database.Foundation
	version    database.FoundationVersion
	archive    []byte
}

func setupFoundation(t *testing.T) foundationEnv {
	t.Helper()
	return setupFoundationLogs(t, false)
}

func setupFoundationLogs(t *testing.T, ignoreLogErrors bool) foundationEnv {
	t.Helper()
	return setupFoundationWith(t, ignoreLogErrors, nil)
}

func setupFoundationWith(t *testing.T, ignoreLogErrors bool, ov *overrides) foundationEnv {
	t.Helper()
	srv, db, ps, pd := setup(t, ignoreLogErrors, ov)
	user := dbgen.User(t, db, database.User{})
	f := dbgen.Foundation(t, db, database.Foundation{
		OrganizationID: pd.OrganizationID,
		CreatedBy:      user.ID,
		Provisioner:    database.ProvisionerTypeEcho,
	})
	hash := uuid.New()
	archive := []byte("foundation archive " + hash.String())
	file := dbgen.File(t, db, database.File{
		Hash:      hex.EncodeToString(hash[:]),
		CreatedBy: user.ID,
		Data:      archive,
	})
	version := dbgen.FoundationVersion(t, db, database.FoundationVersion{
		FoundationID: f.ID,
		CreatedBy:    user.ID,
		FileID:       file.ID,
	})
	return foundationEnv{
		srv:        srv,
		db:         db,
		ps:         ps,
		pd:         pd,
		user:       user,
		foundation: f,
		version:    version,
		archive:    archive,
	}
}

type queueOptions struct {
	planBuildID     uuid.NullUUID
	denyDestructive bool
	templateIDs     []uuid.UUID
	deleteOnSuccess bool
}

// queue inserts a foundation build and its job the way the build API does,
// taking the build fence for an Apply or Destroy.
func (e foundationEnv) queue(ctx context.Context, t *testing.T, action database.FoundationBuildAction, opts queueOptions) database.FoundationBuild {
	t.Helper()
	buildID := uuid.New()
	input, err := json.Marshal(provisionerdserver.FoundationBuildJob{
		FoundationBuildID: buildID,
		PlanBuildID:       opts.planBuildID,
		DenyDestructive:   opts.denyDestructive,
	})
	require.NoError(t, err)
	job := dbgen.ProvisionerJob(t, e.db, nil, database.ProvisionerJob{
		OrganizationID:   e.foundation.OrganizationID,
		InitiatorID:      e.user.ID,
		Provisioner:      database.ProvisionerTypeEcho,
		StorageMethod:    database.ProvisionerStorageMethodFile,
		FileID:           e.version.FileID,
		Type:             database.ProvisionerJobTypeFoundationBuild,
		Input:            input,
		Tags:             e.pd.Tags,
		RequiredAPIMinor: foundation.RequiredAPIMinor,
	})
	build := dbgen.FoundationBuild(t, e.db, database.FoundationBuild{
		ID:                  buildID,
		FoundationID:        e.foundation.ID,
		FoundationVersionID: e.version.ID,
		Action:              action,
		InitiatorID:         e.user.ID,
		JobID:               job.ID,
		TemplateIDs:         opts.templateIDs,
		DeleteOnSuccess:     opts.deleteOnSuccess,
	})
	if action != database.FoundationBuildActionPlan {
		_, err = e.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
			FoundationID: e.foundation.ID,
			BuildID:      build.ID,
		})
		require.NoError(t, err)
	}
	return build
}

// acquire acquires the only queued job for the daemon.
func (e foundationEnv) acquire(ctx context.Context, t *testing.T, build database.FoundationBuild) *proto.AcquiredJob_FoundationBuild {
	t.Helper()
	acquired, err := e.srv.AcquireJob(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, build.JobID.String(), acquired.JobId)
	payload := acquired.GetFoundationBuild()
	require.NotNil(t, payload)
	return payload
}

// applied makes the foundation look like an Apply succeeded: a build holding
// state and a published snapshot that the foundation points at.
func (e foundationEnv) applied(ctx context.Context, t *testing.T, state []byte) (database.FoundationBuild, database.FoundationOutputSnapshot) {
	t.Helper()
	// The job is a Terraform job, so the echo daemon never acquires it.
	build := dbgen.FoundationBuild(t, e.db, database.FoundationBuild{
		FoundationID:        e.foundation.ID,
		FoundationVersionID: e.version.ID,
		Action:              database.FoundationBuildActionApply,
		InitiatorID:         e.user.ID,
		StateDisposition: database.NullFoundationStateDisposition{
			FoundationStateDisposition: database.FoundationStateDispositionCheckpoint,
			Valid:                      true,
		},
	})
	err := e.db.UpdateFoundationBuildProvisionerStateByID(ctx, database.UpdateFoundationBuildProvisionerStateByIDParams{
		ID:               build.ID,
		ProvisionerState: state,
		UpdatedAt:        dbtime.Now(),
	})
	require.NoError(t, err)
	snapshot := dbgen.FoundationOutputSnapshot(t, e.db, database.FoundationOutputSnapshot{
		FoundationID: e.foundation.ID,
		BuildID:      build.ID,
		PublicValues: json.RawMessage(`{"namespace":"previous"}`),
	})
	_, err = e.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: e.foundation.ID,
		BuildID:      build.ID,
	})
	require.NoError(t, err)
	_, err = e.db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		Status:           database.FoundationStatusApplied,
		StateBuildID:     uuid.NullUUID{UUID: build.ID, Valid: true},
		OutputSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
		FoundationID:     e.foundation.ID,
		BuildID:          build.ID,
	})
	require.NoError(t, err)
	return build, snapshot
}

func (e foundationEnv) getFoundation(ctx context.Context, t *testing.T) database.Foundation {
	t.Helper()
	f, err := e.db.GetFoundationByID(ctx, e.foundation.ID)
	require.NoError(t, err)
	return f
}

func (e foundationEnv) getBuild(ctx context.Context, t *testing.T, id uuid.UUID) database.FoundationBuild {
	t.Helper()
	build, err := e.db.GetFoundationBuildByID(ctx, id)
	require.NoError(t, err)
	return build
}

func (e foundationEnv) getState(ctx context.Context, t *testing.T, buildID uuid.UUID) []byte {
	t.Helper()
	row, err := e.db.GetFoundationBuildProvisionerStateByID(ctx, buildID)
	require.NoError(t, err)
	return row.ProvisionerState
}

func (e foundationEnv) getJob(ctx context.Context, t *testing.T, id uuid.UUID) database.ProvisionerJob {
	t.Helper()
	job, err := e.db.GetProvisionerJobByID(ctx, id)
	require.NoError(t, err)
	return job
}

// attachWorkspace attaches a new template to the foundation and creates a
// workspace of it, which depends on the foundation.
func (e foundationEnv) attachWorkspace(ctx context.Context, t *testing.T) database.Template {
	t.Helper()
	template := dbgen.Template(t, e.db, database.Template{
		OrganizationID: e.foundation.OrganizationID,
		CreatedBy:      e.user.ID,
	})
	err := e.db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
		ID:           template.ID,
		FoundationID: uuid.NullUUID{UUID: e.foundation.ID, Valid: true},
		UpdatedAt:    dbtime.Now(),
	})
	require.NoError(t, err)
	dbgen.Workspace(t, e.db, database.WorkspaceTable{
		OrganizationID: e.foundation.OrganizationID,
		OwnerID:        e.user.ID,
		TemplateID:     template.ID,
	})
	return template
}

func disposition(d database.FoundationStateDisposition) database.NullFoundationStateDisposition {
	return database.NullFoundationStateDisposition{FoundationStateDisposition: d, Valid: true}
}

func someID(id uuid.UUID) uuid.NullUUID {
	return uuid.NullUUID{UUID: id, Valid: true}
}

func testTimings() []*sdkproto.Timing {
	now := time.Now()
	return []*sdkproto.Timing{{
		Start:    timestamppb.New(now.Add(-time.Minute)),
		End:      timestamppb.New(now),
		Action:   "create",
		Source:   "kubernetes",
		Resource: "kubernetes_namespace.shared",
		Stage:    "apply",
	}}
}

func TestAcquireJob_FoundationBuild(t *testing.T) {
	t.Parallel()

	t.Run("Apply", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		state := []byte(`{"version":4,"lineage":"apply-lineage"}`)
		stateBuild, _ := env.applied(ctx, t, state)

		summary := codersdk.FoundationPlanSummary{
			ResourceChanges: []codersdk.FoundationResourceChange{{Address: "kubernetes_namespace.shared", Actions: []string{"update"}}},
			OutputChanges:   []codersdk.FoundationOutputChange{{Name: "namespace", Actions: []string{"no-op"}}},
		}
		rawSummary, err := json.Marshal(summary)
		require.NoError(t, err)
		plan := dbgen.FoundationBuild(t, env.db, database.FoundationBuild{
			FoundationID:        env.foundation.ID,
			FoundationVersionID: env.version.ID,
			InitiatorID:         env.user.ID,
			PlanSummary:         pqtype.NullRawMessage{RawMessage: rawSummary, Valid: true},
		})
		templateIDs := []uuid.UUID{uuid.New(), uuid.New()}
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{
			planBuildID:     someID(plan.ID),
			denyDestructive: true,
			templateIDs:     templateIDs,
		})

		acquired, err := env.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, build.JobID.String(), acquired.JobId)
		require.Equal(t, env.archive, acquired.TemplateSourceArchive)
		require.Equal(t, env.user.Username, acquired.UserName)
		payload := acquired.GetFoundationBuild()
		require.NotNil(t, payload)
		require.Equal(t, proto.FoundationBuildAction_FOUNDATION_APPLY, payload.Action)
		require.Equal(t, state, payload.State)
		require.True(t, payload.DenyDestructive)
		require.True(t, protobuf.Equal(foundation.PlanSummaryToProto(summary), payload.ExpectedPlan),
			"expected plan %v", payload.ExpectedPlan)

		metadata := payload.Metadata
		require.NotNil(t, metadata)
		require.Equal(t, sdkproto.WorkspaceTransition_START, metadata.WorkspaceTransition)
		require.Equal(t, env.foundation.ID.String(), metadata.FoundationId)
		require.Equal(t, env.foundation.Name, metadata.FoundationName)
		require.Equal(t, []string{templateIDs[0].String(), templateIDs[1].String()}, metadata.FoundationTemplateIds)
		// A foundation does not consume its own outputs.
		require.Empty(t, metadata.FoundationSnapshotId)
		require.Empty(t, metadata.FoundationOutputs)

		got := env.getBuild(ctx, t, build.ID)
		require.Equal(t, someID(stateBuild.ID), got.InputStateBuildID)
	})

	t.Run("FirstPlan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		build := env.queue(ctx, t, database.FoundationBuildActionPlan, queueOptions{})

		payload := env.acquire(ctx, t, build)
		require.Equal(t, proto.FoundationBuildAction_FOUNDATION_PLAN, payload.Action)
		require.Empty(t, payload.State)
		require.Nil(t, payload.ExpectedPlan)
		require.False(t, payload.DenyDestructive)
		require.Empty(t, payload.Metadata.FoundationTemplateIds)

		got := env.getBuild(ctx, t, build.ID)
		require.False(t, got.InputStateBuildID.Valid)
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		state := []byte(`{"version":4,"lineage":"destroy-lineage"}`)
		stateBuild, _ := env.applied(ctx, t, state)
		build := env.queue(ctx, t, database.FoundationBuildActionDestroy, queueOptions{})

		payload := env.acquire(ctx, t, build)
		require.Equal(t, proto.FoundationBuildAction_FOUNDATION_DESTROY, payload.Action)
		require.Equal(t, sdkproto.WorkspaceTransition_DESTROY, payload.Metadata.WorkspaceTransition)
		require.Equal(t, state, payload.State)
		require.Equal(t, someID(stateBuild.ID), env.getBuild(ctx, t, build.ID).InputStateBuildID)
	})

	t.Run("DestroyProtectionRecheck", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		stateBuild, snapshot := env.applied(ctx, t, []byte(`{"version":4,"lineage":"protected"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionDestroy, queueOptions{})
		// A workspace starts depending on the foundation after the Destroy
		// was created.
		env.attachWorkspace(ctx, t)

		_, err := env.srv.AcquireJob(ctx, nil)
		require.ErrorContains(t, err, "Destroy protection is on and 1 workspaces depend on the foundation")

		job := env.getJob(ctx, t, build.JobID)
		require.True(t, job.CompletedAt.Valid)
		require.Contains(t, job.Error.String, "Destroy protection is on")
		got := env.getBuild(ctx, t, build.ID)
		require.Equal(t, disposition(database.FoundationStateDispositionUnchanged), got.StateDisposition)
		f := env.getFoundation(ctx, t)
		require.False(t, f.ActiveBuildID.Valid)
		require.Equal(t, database.FoundationStatusApplied, f.Status)
		require.Equal(t, someID(stateBuild.ID), f.StateBuildID)
		require.Equal(t, someID(snapshot.ID), f.OutputSnapshotID)
	})

	t.Run("DestroyProtectionOff", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		env.applied(ctx, t, []byte(`{"version":4,"lineage":"unprotected"}`))
		_, err := env.db.UpdateFoundationDestroyProtectionByID(ctx, database.UpdateFoundationDestroyProtectionByIDParams{
			ID:                           env.foundation.ID,
			PreventDestroyWithWorkspaces: false,
			UpdatedAt:                    dbtime.Now(),
		})
		require.NoError(t, err)
		build := env.queue(ctx, t, database.FoundationBuildActionDestroy, queueOptions{})
		env.attachWorkspace(ctx, t)

		payload := env.acquire(ctx, t, build)
		require.Equal(t, proto.FoundationBuildAction_FOUNDATION_DESTROY, payload.Action)
	})

	t.Run("UndeliveredReleasesFence", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		// The server logs the failed send as an error.
		env := setupFoundationLogs(t, true)
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})

		// The daemon never receives the build, so Terraform never runs.
		err := env.srv.AcquireJobWithCancel(&failingSendStream{fakeStream: newFakeStream(ctx)})
		require.ErrorContains(t, err, "send failed")

		job := env.getJob(ctx, t, build.JobID)
		require.True(t, job.CompletedAt.Valid)
		require.Equal(t, disposition(database.FoundationStateDispositionUnchanged), env.getBuild(ctx, t, build.ID).StateDisposition)
		f := env.getFoundation(ctx, t)
		require.False(t, f.ActiveBuildID.Valid)
		require.Equal(t, database.FoundationStatusNeverApplied, f.Status)
	})

	t.Run("ReviewedPlanWithoutSummary", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		plan := dbgen.FoundationBuild(t, env.db, database.FoundationBuild{
			FoundationID:        env.foundation.ID,
			FoundationVersionID: env.version.ID,
			InitiatorID:         env.user.ID,
		})
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{planBuildID: someID(plan.ID)})

		// The Apply cannot be checked against its Plan, so it never
		// reaches the daemon and gives up the fence.
		_, err := env.srv.AcquireJob(ctx, nil)
		require.ErrorContains(t, err, "has no plan summary")
		require.True(t, env.getJob(ctx, t, build.JobID).CompletedAt.Valid)
		require.Equal(t, disposition(database.FoundationStateDispositionUnchanged), env.getBuild(ctx, t, build.ID).StateDisposition)
		f := env.getFoundation(ctx, t)
		require.False(t, f.ActiveBuildID.Valid)
		require.Equal(t, database.FoundationStatusNeverApplied, f.Status)
	})
}

func TestCompleteJob_FoundationBuild(t *testing.T) {
	t.Parallel()

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		build := env.queue(ctx, t, database.FoundationBuildActionPlan, queueOptions{})
		env.acquire(ctx, t, build)

		summary := &sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{{Address: "kubernetes_namespace.shared", Actions: []string{"create"}}},
			OutputChanges:   []*sdkproto.FoundationPlanSummary_OutputChange{{Name: "namespace", Actions: []string{"create"}, AfterUnknown: true}},
		}
		_, err := env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				PlanSummary: summary,
				Timings:     testTimings(),
			}},
		})
		require.NoError(t, err)

		got := env.getBuild(ctx, t, build.ID)
		require.True(t, got.PlanSummary.Valid)
		var stored codersdk.FoundationPlanSummary
		require.NoError(t, json.Unmarshal(got.PlanSummary.RawMessage, &stored))
		require.Equal(t, foundation.PlanSummaryFromProto(summary), stored)
		require.False(t, got.StateDisposition.Valid)

		job := env.getJob(ctx, t, build.JobID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, job.JobStatus)
		timings, err := env.db.GetProvisionerJobTimingsByJobID(ctx, build.JobID)
		require.NoError(t, err)
		require.Len(t, timings, 1)
		require.Equal(t, env.getFoundation(ctx, t).Status, database.FoundationStatusNeverApplied)
	})

	t.Run("Apply", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		templateIDs := []uuid.UUID{uuid.New()}
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{templateIDs: templateIDs})
		env.acquire(ctx, t, build)

		state := []byte(`{"version":4,"lineage":"applied"}`)
		_, err := env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State: state,
				Outputs: []*sdkproto.FoundationOutput{
					{Name: "namespace", Value: []byte(`"shared"`), Type: []byte(`"string"`)},
					{Name: "token", Value: []byte(`"secret-token"`), Type: []byte(`"string"`), Sensitive: true},
				},
				Timings: testTimings(),
			}},
		})
		require.NoError(t, err)

		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusApplied, f.Status)
		require.Equal(t, someID(build.ID), f.StateBuildID)
		require.False(t, f.ActiveBuildID.Valid)
		require.True(t, f.OutputSnapshotID.Valid)

		snapshot, err := env.db.GetFoundationOutputSnapshotByID(ctx, f.OutputSnapshotID.UUID)
		require.NoError(t, err)
		require.Equal(t, build.ID, snapshot.BuildID)
		require.Equal(t, templateIDs, snapshot.TemplateIDs)
		require.JSONEq(t, `{"namespace":"shared"}`, string(snapshot.PublicValues))
		require.NotContains(t, string(snapshot.PublicValues), "secret-token")
		require.NotContains(t, string(snapshot.OutputMetadata), "secret-token")
		require.JSONEq(t, `{"token":"secret-token"}`, string(snapshot.SensitiveValues))
		require.JSONEq(t, `{"namespace":{"type":"string","sensitive":false},"token":{"type":"string","sensitive":true}}`, string(snapshot.OutputMetadata))

		got := env.getBuild(ctx, t, build.ID)
		require.Equal(t, disposition(database.FoundationStateDispositionCheckpoint), got.StateDisposition)
		require.Equal(t, state, env.getState(ctx, t, build.ID))
		job := env.getJob(ctx, t, build.JobID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, job.JobStatus)
		timings, err := env.db.GetProvisionerJobTimingsByJobID(ctx, build.JobID)
		require.NoError(t, err)
		require.Len(t, timings, 1)
	})

	t.Run("ApplyOutputsTooLarge", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		_, previous := env.applied(ctx, t, []byte(`{"version":4,"lineage":"large"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		large, err := json.Marshal(strings.Repeat("a", foundation.MaxOutputsSize))
		require.NoError(t, err)
		state := []byte(`{"version":4,"lineage":"large","serial":2}`)
		_, err = env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State:   state,
				Outputs: []*sdkproto.FoundationOutput{{Name: "blob", Value: large, Type: []byte(`"string"`)}},
			}},
		})
		require.NoError(t, err)

		// The state moves to the Apply, but the previous outputs stay.
		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusFailed, f.Status)
		require.Equal(t, someID(build.ID), f.StateBuildID)
		require.Equal(t, someID(previous.ID), f.OutputSnapshotID)
		require.False(t, f.ActiveBuildID.Valid)
		require.Equal(t, state, env.getState(ctx, t, build.ID))
		require.Equal(t, disposition(database.FoundationStateDispositionCheckpoint), env.getBuild(ctx, t, build.ID).StateDisposition)

		job := env.getJob(ctx, t, build.JobID)
		require.Equal(t, database.ProvisionerJobStatusFailed, job.JobStatus)
		require.Contains(t, job.Error.String, "outputs were not published")
		require.Contains(t, job.Error.String, "exceeds the limit")
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		env.applied(ctx, t, []byte(`{"version":4,"lineage":"destroyed"}`))
		template := env.attachWorkspace(ctx, t)
		// Turn off destroy protection so the attached workspace does not
		// block the Destroy.
		_, err := env.db.UpdateFoundationDestroyProtectionByID(ctx, database.UpdateFoundationDestroyProtectionByIDParams{
			ID:        env.foundation.ID,
			UpdatedAt: dbtime.Now(),
		})
		require.NoError(t, err)
		build := env.queue(ctx, t, database.FoundationBuildActionDestroy, queueOptions{})
		env.acquire(ctx, t, build)

		state := []byte(`{"version":4,"lineage":"destroyed","serial":3}`)
		_, err = env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State: state,
			}},
		})
		require.NoError(t, err)

		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusDestroyed, f.Status)
		require.Equal(t, someID(build.ID), f.StateBuildID)
		require.False(t, f.OutputSnapshotID.Valid)
		require.False(t, f.ActiveBuildID.Valid)
		require.False(t, f.Deleted)
		require.Equal(t, state, env.getState(ctx, t, build.ID))
		require.Equal(t, disposition(database.FoundationStateDispositionCheckpoint), env.getBuild(ctx, t, build.ID).StateDisposition)
		// Without delete_on_success the templates stay attached.
		gotTemplate, err := env.db.GetTemplateByID(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, someID(env.foundation.ID), gotTemplate.FoundationID)
	})

	t.Run("DestroyDeleteOnSuccess", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		env.applied(ctx, t, []byte(`{"version":4,"lineage":"deleted"}`))
		template := dbgen.Template(t, env.db, database.Template{
			OrganizationID: env.foundation.OrganizationID,
			CreatedBy:      env.user.ID,
		})
		err := env.db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
			ID:           template.ID,
			FoundationID: someID(env.foundation.ID),
			UpdatedAt:    dbtime.Now(),
		})
		require.NoError(t, err)
		build := env.queue(ctx, t, database.FoundationBuildActionDestroy, queueOptions{deleteOnSuccess: true})
		env.acquire(ctx, t, build)

		_, err = env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State: []byte(`{"version":4,"lineage":"deleted","serial":2}`),
			}},
		})
		require.NoError(t, err)

		f := env.getFoundation(ctx, t)
		require.True(t, f.Deleted)
		require.Equal(t, database.FoundationStatusDestroyed, f.Status)
		require.False(t, f.ActiveBuildID.Valid)
		gotTemplate, err := env.db.GetTemplateByID(ctx, template.ID)
		require.NoError(t, err)
		require.False(t, gotTemplate.FoundationID.Valid)
	})

	t.Run("LateAfterReap", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		stateBuild, snapshot := env.applied(ctx, t, []byte(`{"version":4,"lineage":"late"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)
		reapFoundationBuild(ctx, t, env.db, build)

		late := []byte(`{"version":4,"lineage":"late","serial":2}`)
		_, err := env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State:   late,
				Outputs: []*sdkproto.FoundationOutput{{Name: "namespace", Value: []byte(`"late"`), Type: []byte(`"string"`)}},
			}},
		})
		require.ErrorContains(t, err, "job already completed")

		// The state is kept as a candidate, and nothing else changes.
		require.Equal(t, late, env.getState(ctx, t, build.ID))
		require.Equal(t, disposition(database.FoundationStateDispositionUnknown), env.getBuild(ctx, t, build.ID).StateDisposition)
		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusNeedsReconciliation, f.Status)
		require.Equal(t, someID(stateBuild.ID), f.StateBuildID)
		require.Equal(t, someID(snapshot.ID), f.OutputSnapshotID)
		require.False(t, f.ActiveBuildID.Valid)
		job := env.getJob(ctx, t, build.JobID)
		require.Equal(t, database.ProvisionerJobStatusFailed, job.JobStatus)
		require.Contains(t, job.Error.String, "reaper")
	})

	t.Run("LateKeepsReconciledState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		env.applied(ctx, t, []byte(`{"version":4,"lineage":"reconciled"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)
		reapFoundationBuild(ctx, t, env.db, build)

		// Reconcile stores an uploaded state on the interrupted build and
		// makes it authoritative.
		uploaded := []byte(`{"version":4,"lineage":"reconciled","serial":5}`)
		err := env.db.UpdateFoundationBuildProvisionerStateByID(ctx, database.UpdateFoundationBuildProvisionerStateByIDParams{
			ID:               build.ID,
			ProvisionerState: uploaded,
			UpdatedAt:        dbtime.Now(),
		})
		require.NoError(t, err)
		_, err = env.db.UpdateFoundationStatusByID(ctx, database.UpdateFoundationStatusByIDParams{
			ID:           env.foundation.ID,
			Status:       database.FoundationStatusFailed,
			StateBuildID: someID(build.ID),
		})
		require.NoError(t, err)

		_, err = env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State: []byte(`{"version":4,"lineage":"reconciled","serial":4}`),
			}},
		})
		require.ErrorContains(t, err, "job already completed")
		require.Equal(t, uploaded, env.getState(ctx, t, build.ID))
	})

	t.Run("PayloadMismatch", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		_, err := env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type:  &proto.CompletedJob_WorkspaceBuild_{WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{}},
		})
		require.ErrorContains(t, err, "does not match the foundation build job")
		require.False(t, env.getJob(ctx, t, build.JobID).CompletedAt.Valid)
		require.Equal(t, someID(build.ID), env.getFoundation(ctx, t).ActiveBuildID)
	})
}

func TestFailJob_FoundationBuild(t *testing.T) {
	t.Parallel()

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		build := env.queue(ctx, t, database.FoundationBuildActionPlan, queueOptions{})
		env.acquire(ctx, t, build)

		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     build.JobID.String(),
			Error:     "plan failed",
			ErrorCode: "PLAN_ERROR",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				Timings: testTimings(),
			}},
		})
		require.NoError(t, err)

		job := env.getJob(ctx, t, build.JobID)
		require.Equal(t, database.ProvisionerJobStatusFailed, job.JobStatus)
		require.Equal(t, "plan failed", job.Error.String)
		require.Equal(t, "PLAN_ERROR", job.ErrorCode.String)
		timings, err := env.db.GetProvisionerJobTimingsByJobID(ctx, build.JobID)
		require.NoError(t, err)
		require.Len(t, timings, 1)
		require.False(t, env.getBuild(ctx, t, build.ID).StateDisposition.Valid)
		require.Equal(t, database.FoundationStatusNeverApplied, env.getFoundation(ctx, t).Status)
	})

	t.Run("Checkpoint", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		_, previous := env.applied(ctx, t, []byte(`{"version":4,"lineage":"checkpoint"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		state := []byte(`{"version":4,"lineage":"checkpoint","serial":2}`)
		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     build.JobID.String(),
			Error:     "apply failed",
			ErrorCode: "APPLY_ERROR",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				State:            state,
				StateDisposition: proto.StateDisposition_CHECKPOINT,
				Timings:          testTimings(),
			}},
		})
		require.NoError(t, err)

		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusFailed, f.Status)
		require.Equal(t, someID(build.ID), f.StateBuildID)
		require.Equal(t, someID(previous.ID), f.OutputSnapshotID)
		require.False(t, f.ActiveBuildID.Valid)
		require.Equal(t, state, env.getState(ctx, t, build.ID))
		require.Equal(t, disposition(database.FoundationStateDispositionCheckpoint), env.getBuild(ctx, t, build.ID).StateDisposition)
		job := env.getJob(ctx, t, build.JobID)
		require.Equal(t, "apply failed", job.Error.String)
		require.Equal(t, "APPLY_ERROR", job.ErrorCode.String)
		timings, err := env.db.GetProvisionerJobTimingsByJobID(ctx, build.JobID)
		require.NoError(t, err)
		require.Len(t, timings, 1)
	})

	t.Run("Unchanged", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		stateBuild, snapshot := env.applied(ctx, t, []byte(`{"version":4,"lineage":"unchanged"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionDestroy, queueOptions{})
		env.acquire(ctx, t, build)

		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "init failed",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				StateDisposition: proto.StateDisposition_UNCHANGED,
			}},
		})
		require.NoError(t, err)

		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusApplied, f.Status)
		require.Equal(t, someID(stateBuild.ID), f.StateBuildID)
		require.Equal(t, someID(snapshot.ID), f.OutputSnapshotID)
		require.False(t, f.ActiveBuildID.Valid)
		require.Equal(t, disposition(database.FoundationStateDispositionUnchanged), env.getBuild(ctx, t, build.ID).StateDisposition)
		require.Empty(t, env.getState(ctx, t, build.ID))
		require.Equal(t, "init failed", env.getJob(ctx, t, build.JobID).Error.String)
	})

	t.Run("Unknown", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		stateBuild, snapshot := env.applied(ctx, t, []byte(`{"version":4,"lineage":"unknown"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		partial := []byte(`{"version":4,"lineage":"unknown","serial":2}`)
		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "terraform crashed",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				State:            partial,
				StateDisposition: proto.StateDisposition_UNKNOWN,
			}},
		})
		require.NoError(t, err)

		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusNeedsReconciliation, f.Status)
		require.Equal(t, someID(stateBuild.ID), f.StateBuildID)
		require.Equal(t, someID(snapshot.ID), f.OutputSnapshotID)
		require.False(t, f.ActiveBuildID.Valid)
		require.Equal(t, disposition(database.FoundationStateDispositionUnknown), env.getBuild(ctx, t, build.ID).StateDisposition)
		require.Equal(t, partial, env.getState(ctx, t, build.ID))
	})

	t.Run("NoPayload", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		stateBuild, _ := env.applied(ctx, t, []byte(`{"version":4,"lineage":"no-payload"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		// Without a payload nothing says whether Terraform ran.
		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "send periodic update: connection lost",
		})
		require.NoError(t, err)

		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusNeedsReconciliation, f.Status)
		require.Equal(t, someID(stateBuild.ID), f.StateBuildID)
		require.False(t, f.ActiveBuildID.Valid)
		require.Equal(t, disposition(database.FoundationStateDispositionUnknown), env.getBuild(ctx, t, build.ID).StateDisposition)
	})

	t.Run("CheckpointWithoutState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		stateBuild, _ := env.applied(ctx, t, []byte(`{"version":4,"lineage":"empty"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "apply failed",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				StateDisposition: proto.StateDisposition_CHECKPOINT,
			}},
		})
		require.NoError(t, err)

		// An empty checkpoint must not replace the authoritative state.
		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusNeedsReconciliation, f.Status)
		require.Equal(t, someID(stateBuild.ID), f.StateBuildID)
	})

	t.Run("LateAfterReap", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupFoundation(t)
		stateBuild, _ := env.applied(ctx, t, []byte(`{"version":4,"lineage":"late-fail"}`))
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)
		reapFoundationBuild(ctx, t, env.db, build)

		state := []byte(`{"version":4,"lineage":"late-fail","serial":2}`)
		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "apply failed",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				State:            state,
				StateDisposition: proto.StateDisposition_CHECKPOINT,
			}},
		})
		require.ErrorContains(t, err, "job already completed")

		require.Equal(t, state, env.getState(ctx, t, build.ID))
		f := env.getFoundation(ctx, t)
		require.Equal(t, database.FoundationStatusNeedsReconciliation, f.Status)
		require.Equal(t, someID(stateBuild.ID), f.StateBuildID)
	})
}

// failingSendStream fails to deliver acquired jobs to the daemon.
type failingSendStream struct {
	*fakeStream
}

func (*failingSendStream) Send(*proto.AcquiredJob) error {
	return xerrors.New("send failed")
}

// reapFoundationBuild completes a running foundation build's job the way the
// job reaper does.
func reapFoundationBuild(ctx context.Context, t *testing.T, db database.Store, build database.FoundationBuild) {
	t.Helper()
	now := dbtime.Now()
	err := db.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
		ID:          build.JobID,
		UpdatedAt:   now,
		CompletedAt: sql.NullTime{Time: now, Valid: true},
		Error:       sql.NullString{String: "Coder: Build has been terminated by the reaper.", Valid: true},
	})
	require.NoError(t, err)
	build, err = db.GetFoundationBuildByID(ctx, build.ID)
	require.NoError(t, err)
	err = foundation.InterruptBuild(ctx, db, build, nil, now)
	require.NoError(t, err)
}

// setupWithRecorder returns a foundation environment whose server counts
// finished builds, the registry the counter is registered on, and the
// metrics to share with other recorders such as the job reaper.
func setupWithRecorder(t *testing.T, ignoreLogErrors bool) (foundationEnv, *prometheus.Registry, *provisionerdserver.Metrics) {
	t.Helper()
	reg := prometheus.NewRegistry()
	metrics := provisionerdserver.NewMetrics(testutil.Logger(t))
	require.NoError(t, metrics.Register(reg))
	return setupFoundationWith(t, ignoreLogErrors, &overrides{metrics: metrics}), reg, metrics
}

func TestFoundationBuildMetrics(t *testing.T) {
	t.Parallel()

	setupWithMetrics := func(t *testing.T, ignoreLogErrors bool) (foundationEnv, *prometheus.Registry) {
		t.Helper()
		env, reg, _ := setupWithRecorder(t, ignoreLogErrors)
		return env, reg
	}
	requireCount := func(t *testing.T, reg *prometheus.Registry, action database.FoundationBuildAction, result string) {
		t.Helper()
		families, err := reg.Gather()
		require.NoError(t, err)
		var series int
		for _, family := range families {
			if family.GetName() == "coderd_foundation_builds_total" {
				series = len(family.GetMetric())
			}
		}
		require.Equal(t, 1, series, "expected exactly one series")
		require.Equal(t, 1, promhelp.CounterValue(t, reg, "coderd_foundation_builds_total", prometheus.Labels{
			"action": string(action),
			"result": result,
		}))
	}

	t.Run("PlanSucceeded", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, reg := setupWithMetrics(t, false)
		build := env.queue(ctx, t, database.FoundationBuildActionPlan, queueOptions{})
		env.acquire(ctx, t, build)

		_, err := env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				PlanSummary: &sdkproto.FoundationPlanSummary{},
			}},
		})
		require.NoError(t, err)
		requireCount(t, reg, database.FoundationBuildActionPlan, foundation.BuildResultSuccess)
	})

	t.Run("ApplyFailed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, reg := setupWithMetrics(t, false)
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "apply failed",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				State:            []byte(`{"version":4,"lineage":"checkpoint"}`),
				StateDisposition: proto.StateDisposition_CHECKPOINT,
			}},
		})
		require.NoError(t, err)
		requireCount(t, reg, database.FoundationBuildActionApply, foundation.BuildResultFailed)
	})

	t.Run("ApplyUnknown", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, reg := setupWithMetrics(t, false)
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		_, err := env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "terraform crashed",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				StateDisposition: proto.StateDisposition_UNKNOWN,
			}},
		})
		require.NoError(t, err)
		require.Equal(t, database.FoundationStatusNeedsReconciliation, env.getFoundation(ctx, t).Status)
		requireCount(t, reg, database.FoundationBuildActionApply, foundation.BuildResultUnknown)
	})

	t.Run("ApplyWithoutStateUnknown", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, reg := setupWithMetrics(t, false)
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		// A completed Apply without state is failed with an unknown outcome.
		_, err := env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{}},
		})
		require.NoError(t, err)
		requireCount(t, reg, database.FoundationBuildActionApply, foundation.BuildResultUnknown)
	})

	t.Run("DestroyCanceled", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, reg := setupWithMetrics(t, false)
		build := env.queue(ctx, t, database.FoundationBuildActionDestroy, queueOptions{})
		env.acquire(ctx, t, build)
		err := env.db.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
			ID:         build.JobID,
			CanceledAt: sql.NullTime{Time: dbtime.Now(), Valid: true},
		})
		require.NoError(t, err)

		// The daemon reports a canceled build as failed.
		_, err = env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "canceled",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				StateDisposition: proto.StateDisposition_UNCHANGED,
			}},
		})
		require.NoError(t, err)
		requireCount(t, reg, database.FoundationBuildActionDestroy, foundation.BuildResultCanceled)
	})

	t.Run("AcquisitionFailed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, reg := setupWithMetrics(t, true)
		build := env.queue(ctx, t, database.FoundationBuildActionPlan, queueOptions{})
		require.NoError(t, env.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			ID:        env.foundation.ID,
			UpdatedAt: dbtime.Now(),
		}))

		_, err := env.srv.AcquireJob(ctx, nil)
		require.ErrorContains(t, err, "The foundation was deleted.")
		require.Equal(t, database.ProvisionerJobStatusFailed, env.getJob(ctx, t, build.JobID).JobStatus)
		requireCount(t, reg, database.FoundationBuildActionPlan, foundation.BuildResultFailed)
	})

	t.Run("Undelivered", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		// The server logs the failed send as an error.
		env, reg := setupWithMetrics(t, true)
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})

		err := env.srv.AcquireJobWithCancel(&failingSendStream{fakeStream: newFakeStream(ctx)})
		require.ErrorContains(t, err, "send failed")
		require.True(t, env.getJob(ctx, t, build.JobID).CompletedAt.Valid)
		requireCount(t, reg, database.FoundationBuildActionApply, foundation.BuildResultFailed)
	})

	t.Run("LateCompleteAfterReaper", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env, reg, metrics := setupWithRecorder(t, false)
		build := env.queue(ctx, t, database.FoundationBuildActionApply, queueOptions{})
		env.acquire(ctx, t, build)

		// The daemon stops sending updates, so the reaper terminates the
		// build and counts it with the same metrics.
		now := time.Now()
		require.NoError(t, env.db.UpdateProvisionerJobByID(ctx, database.UpdateProvisionerJobByIDParams{
			ID:        build.JobID,
			UpdatedAt: now.Add(-2 * jobreaper.HungJobDuration),
		}))
		tickCh := make(chan time.Time)
		statsCh := make(chan jobreaper.Stats)
		detector := jobreaper.New(ctx, env.db, env.ps, testutil.Logger(t), tickCh).
			WithStatsChannel(statsCh).
			WithFoundationBuildRecorder(metrics)
		detector.Start()
		t.Cleanup(detector.Close)
		testutil.RequireSend(ctx, t, tickCh, now)
		stats := testutil.RequireReceive(ctx, t, statsCh)
		require.NoError(t, stats.Error)
		require.Equal(t, []uuid.UUID{build.JobID}, stats.TerminatedJobIDs)
		requireCount(t, reg, database.FoundationBuildActionApply, foundation.BuildResultUnknown)

		// The daemon's result arrives late. It is kept as a candidate
		// state, and the build is not counted again.
		late := []byte(`{"version":4,"lineage":"late","serial":2}`)
		_, err := env.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State: late,
			}},
		})
		require.ErrorContains(t, err, "job already completed")
		require.Equal(t, late, env.getState(ctx, t, build.ID))
		requireCount(t, reg, database.FoundationBuildActionApply, foundation.BuildResultUnknown)

		// A late failure is not counted either.
		_, err = env.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "terraform interrupted",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				State:            late,
				StateDisposition: proto.StateDisposition_UNKNOWN,
			}},
		})
		require.ErrorContains(t, err, "job already completed")
		requireCount(t, reg, database.FoundationBuildActionApply, foundation.BuildResultUnknown)
	})

	t.Run("NilMetrics", func(t *testing.T) {
		t.Parallel()
		var metrics *provisionerdserver.Metrics
		require.NotPanics(t, func() {
			metrics.RecordFoundationBuild(database.FoundationBuildActionApply, foundation.BuildResultSuccess)
			finished := &foundation.FinishedBuild{Action: database.FoundationBuildActionApply, Result: foundation.BuildResultSuccess}
			finished.Record(metrics)
		})
	})
}
