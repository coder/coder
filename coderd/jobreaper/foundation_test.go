package jobreaper_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/jobreaper"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/testutil"
)

const foundationBuildsMetric = "coderd_foundation_builds_total"

// newFoundationBuildMetrics returns the provisionerdserver metrics that
// production gives the detector, registered on a fresh registry.
func newFoundationBuildMetrics(t *testing.T) (*provisionerdserver.Metrics, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	metrics := provisionerdserver.NewMetrics(testutil.Logger(t))
	require.NoError(t, metrics.Register(reg))
	return metrics, reg
}

// requireFoundationBuildCounts requires coderd_foundation_builds_total to
// hold exactly one series per entry in want, each counted once.
func requireFoundationBuildCounts(t *testing.T, reg *prometheus.Registry, want ...foundation.FinishedBuild) {
	t.Helper()
	series, err := promtest.GatherAndCount(reg, foundationBuildsMetric)
	require.NoError(t, err)
	require.Equal(t, len(want), series)
	for _, build := range want {
		require.Equal(t, 1, promhelp.CounterValue(t, reg, foundationBuildsMetric, prometheus.Labels{
			"action": string(build.Action),
			"result": build.Result,
		}), "action %s, result %s", build.Action, build.Result)
	}
}

func TestDetectorFoundationBuilds(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	metrics, reg := newFoundationBuildMetrics(t)
	env := newDetectorTestEnvWithRecorder(ctx, t, metrics)
	defer env.close()

	var (
		now              = time.Now()
		thirtyFiveMinAgo = now.Add(-35 * time.Minute)
		tenMinAgo        = now.Add(-10 * time.Minute)
		sixMinAgo        = now.Add(-6 * time.Minute)
	)

	// appliedFoundation creates a foundation whose last Apply succeeded, so
	// it has a state build and a published snapshot.
	appliedFoundation := func() (database.Foundation, database.FoundationBuild, database.FoundationOutputSnapshot) {
		f := dbgen.Foundation(t, env.DB, database.Foundation{})
		stateBuild := dbgen.FoundationBuild(t, env.DB, database.FoundationBuild{
			FoundationID: f.ID,
			Action:       database.FoundationBuildActionApply,
		})
		snapshot := dbgen.FoundationOutputSnapshot(t, env.DB, database.FoundationOutputSnapshot{
			FoundationID: f.ID,
			BuildID:      stateBuild.ID,
		})
		_, err := env.DB.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
			FoundationID: f.ID,
			BuildID:      stateBuild.ID,
		})
		require.NoError(t, err)
		f, err = env.DB.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
			Status:           database.FoundationStatusApplied,
			StateBuildID:     uuid.NullUUID{UUID: stateBuild.ID, Valid: true},
			OutputSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
			FoundationID:     f.ID,
			BuildID:          stateBuild.ID,
		})
		require.NoError(t, err)
		return f, stateBuild, snapshot
	}

	// queue inserts a foundation build whose job is pending, or running
	// when started is set, and has not been updated since updatedAt.
	queue := func(f database.Foundation, action database.FoundationBuildAction, started bool, updatedAt time.Time) database.FoundationBuild {
		seed := database.ProvisionerJob{
			CreatedAt:      updatedAt,
			UpdatedAt:      updatedAt,
			OrganizationID: f.OrganizationID,
			Provisioner:    database.ProvisionerTypeEcho,
			StorageMethod:  database.ProvisionerStorageMethodFile,
			Type:           database.ProvisionerJobTypeFoundationBuild,
		}
		if started {
			seed.CreatedAt = tenMinAgo
			seed.StartedAt = sql.NullTime{Time: tenMinAgo, Valid: true}
		}
		job := dbgen.ProvisionerJob(t, env.DB, env.Pubsub, seed)
		if started {
			// Acquiring the job moved updated_at to started_at.
			require.NoError(t, env.DB.UpdateProvisionerJobByID(ctx, database.UpdateProvisionerJobByIDParams{
				ID:        job.ID,
				UpdatedAt: updatedAt,
			}))
		}
		build := dbgen.FoundationBuild(t, env.DB, database.FoundationBuild{
			FoundationID: f.ID,
			Action:       action,
			JobID:        job.ID,
		})
		if action != database.FoundationBuildActionPlan {
			_, err := env.DB.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
				FoundationID: f.ID,
				BuildID:      build.ID,
			})
			require.NoError(t, err)
		}
		return build
	}

	getFoundation := func(id uuid.UUID) database.Foundation {
		f, err := env.DB.GetFoundationByID(ctx, id)
		require.NoError(t, err)
		return f
	}
	getBuild := func(id uuid.UUID) database.FoundationBuild {
		build, err := env.DB.GetFoundationBuildByID(ctx, id)
		require.NoError(t, err)
		return build
	}
	getJob := func(id uuid.UUID) database.ProvisionerJob {
		job, err := env.DB.GetProvisionerJobByID(ctx, id)
		require.NoError(t, err)
		return job
	}

	// An Apply that a provisioner acquired may have changed infrastructure.
	startedApplyFoundation, startedApplyState, startedApplySnapshot := appliedFoundation()
	startedApply := queue(startedApplyFoundation, database.FoundationBuildActionApply, true, sixMinAgo)
	// A Destroy that no provisioner acquired never ran Terraform.
	pendingDestroyFoundation, pendingDestroyState, pendingDestroySnapshot := appliedFoundation()
	pendingDestroy := queue(pendingDestroyFoundation, database.FoundationBuildActionDestroy, false, thirtyFiveMinAgo)
	// A Plan changes nothing even if it ran.
	planFoundation := dbgen.Foundation(t, env.DB, database.Foundation{})
	startedPlan := queue(planFoundation, database.FoundationBuildActionPlan, true, sixMinAgo)
	// A Plan that was asked to cancel but never reported back.
	canceledPlan := queue(planFoundation, database.FoundationBuildActionPlan, true, sixMinAgo)
	require.NoError(t, env.DB.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
		ID:         canceledPlan.JobID,
		CanceledAt: sql.NullTime{Time: tenMinAgo, Valid: true},
	}))

	stats := env.tick(ctx, now)
	require.NoError(t, stats.Error)
	require.ElementsMatch(t, []uuid.UUID{startedApply.JobID, pendingDestroy.JobID, startedPlan.JobID, canceledPlan.JobID}, stats.TerminatedJobIDs)

	// Each reaped build is counted once. The interrupted Apply's outcome is
	// unknown, and the others failed or were canceled without running
	// Terraform to completion.
	requireFoundationBuildCounts(t, reg,
		foundation.FinishedBuild{Action: database.FoundationBuildActionApply, Result: foundation.BuildResultUnknown},
		foundation.FinishedBuild{Action: database.FoundationBuildActionDestroy, Result: foundation.BuildResultFailed},
		foundation.FinishedBuild{Action: database.FoundationBuildActionPlan, Result: foundation.BuildResultFailed},
		foundation.FinishedBuild{Action: database.FoundationBuildActionPlan, Result: foundation.BuildResultCanceled},
	)

	// A later run finds nothing left to reap and counts nothing more.
	stats = env.tick(ctx, now)
	require.NoError(t, stats.Error)
	require.Empty(t, stats.TerminatedJobIDs)
	requireFoundationBuildCounts(t, reg,
		foundation.FinishedBuild{Action: database.FoundationBuildActionApply, Result: foundation.BuildResultUnknown},
		foundation.FinishedBuild{Action: database.FoundationBuildActionDestroy, Result: foundation.BuildResultFailed},
		foundation.FinishedBuild{Action: database.FoundationBuildActionPlan, Result: foundation.BuildResultFailed},
		foundation.FinishedBuild{Action: database.FoundationBuildActionPlan, Result: foundation.BuildResultCanceled},
	)

	requireTerminatedJob(ctx, t, env.DB, startedApply.JobID, now, jobreaper.Hung)
	require.Contains(t, getJob(startedApply.JobID).Error.String, "outcome unknown; reconcile required")
	require.Equal(t, database.NullFoundationStateDisposition{
		FoundationStateDisposition: database.FoundationStateDispositionUnknown,
		Valid:                      true,
	}, getBuild(startedApply.ID).StateDisposition)
	f := getFoundation(startedApplyFoundation.ID)
	require.Equal(t, database.FoundationStatusNeedsReconciliation, f.Status)
	require.Equal(t, uuid.NullUUID{UUID: startedApplyState.ID, Valid: true}, f.StateBuildID)
	require.Equal(t, uuid.NullUUID{UUID: startedApplySnapshot.ID, Valid: true}, f.OutputSnapshotID)
	require.False(t, f.ActiveBuildID.Valid)

	requireTerminatedJob(ctx, t, env.DB, pendingDestroy.JobID, now, jobreaper.Pending)
	require.NotContains(t, getJob(pendingDestroy.JobID).Error.String, "reconcile")
	require.Equal(t, database.NullFoundationStateDisposition{
		FoundationStateDisposition: database.FoundationStateDispositionUnchanged,
		Valid:                      true,
	}, getBuild(pendingDestroy.ID).StateDisposition)
	f = getFoundation(pendingDestroyFoundation.ID)
	require.Equal(t, database.FoundationStatusApplied, f.Status)
	require.Equal(t, uuid.NullUUID{UUID: pendingDestroyState.ID, Valid: true}, f.StateBuildID)
	require.Equal(t, uuid.NullUUID{UUID: pendingDestroySnapshot.ID, Valid: true}, f.OutputSnapshotID)
	require.False(t, f.ActiveBuildID.Valid)

	requireTerminatedJob(ctx, t, env.DB, startedPlan.JobID, now, jobreaper.Hung)
	require.NotContains(t, getJob(startedPlan.JobID).Error.String, "reconcile")
	require.False(t, getBuild(startedPlan.ID).StateDisposition.Valid)
	require.Equal(t, database.FoundationStatusNeverApplied, getFoundation(planFoundation.ID).Status)

	requireTerminatedJob(ctx, t, env.DB, canceledPlan.JobID, now, jobreaper.Hung)
	require.False(t, getBuild(canceledPlan.ID).StateDisposition.Valid)
}

// A started Apply that no longer holds the fence must not touch the
// foundation, even though its outcome is unknown.
func TestDetectorFoundationBuildWithoutFence(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	metrics, reg := newFoundationBuildMetrics(t)
	env := newDetectorTestEnvWithRecorder(ctx, t, metrics)
	defer env.close()

	now := time.Now()
	tenMinAgo := now.Add(-10 * time.Minute)
	f := dbgen.Foundation(t, env.DB, database.Foundation{})
	job := dbgen.ProvisionerJob(t, env.DB, env.Pubsub, database.ProvisionerJob{
		CreatedAt:      tenMinAgo,
		UpdatedAt:      tenMinAgo,
		StartedAt:      sql.NullTime{Time: tenMinAgo, Valid: true},
		OrganizationID: f.OrganizationID,
		Provisioner:    database.ProvisionerTypeEcho,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		Type:           database.ProvisionerJobTypeFoundationBuild,
	})
	build := dbgen.FoundationBuild(t, env.DB, database.FoundationBuild{
		FoundationID: f.ID,
		Action:       database.FoundationBuildActionApply,
		JobID:        job.ID,
	})
	// Another build holds the fence.
	other := dbgen.FoundationBuild(t, env.DB, database.FoundationBuild{
		FoundationID: f.ID,
		Action:       database.FoundationBuildActionApply,
	})
	_, err := env.DB.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: f.ID,
		BuildID:      other.ID,
	})
	require.NoError(t, err)

	stats := env.tick(ctx, now)
	require.NoError(t, stats.Error)
	require.Equal(t, []uuid.UUID{job.ID}, stats.TerminatedJobIDs)

	got, err := env.DB.GetFoundationByID(ctx, f.ID)
	require.NoError(t, err)
	require.Equal(t, database.FoundationStatusNeverApplied, got.Status)
	require.Equal(t, uuid.NullUUID{UUID: other.ID, Valid: true}, got.ActiveBuildID)
	gotBuild, err := env.DB.GetFoundationBuildByID(ctx, build.ID)
	require.NoError(t, err)
	require.Equal(t, database.FoundationStateDispositionUnknown, gotBuild.StateDisposition.FoundationStateDisposition)
	requireFoundationBuildCounts(t, reg,
		foundation.FinishedBuild{Action: database.FoundationBuildActionApply, Result: foundation.BuildResultUnknown},
	)
}

// TestDetectorWorkspaceBuildFoundationPairing ensures that reaping a
// workspace build keeps the foundation snapshot paired with its state when
// the build was created: the build never returned authoritative state, so
// its state is still the one built with the previous snapshot.
func TestDetectorWorkspaceBuildFoundationPairing(t *testing.T) {
	t.Parallel()

	for _, pending := range []bool{true, false} {
		name := "Hung"
		if pending {
			name = "Pending"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			env := newDetectorTestEnv(ctx, t)
			defer env.close()

			var (
				now              = time.Now()
				thirtyFiveMinAgo = now.Add(-35 * time.Minute)
				twentyMinAgo     = now.Add(-20 * time.Minute)
				tenMinAgo        = now.Add(-10 * time.Minute)
				sixMinAgo        = now.Add(-6 * time.Minute)
				org              = dbgen.Organization(t, env.DB, database.Organization{})
				user             = dbgen.User(t, env.DB, database.User{})
				f                = dbgen.Foundation(t, env.DB, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
				previous         = uuid.NullUUID{UUID: dbgen.FoundationOutputSnapshot(t, env.DB, database.FoundationOutputSnapshot{FoundationID: f.ID}).ID, Valid: true}
				current          = uuid.NullUUID{UUID: dbgen.FoundationOutputSnapshot(t, env.DB, database.FoundationOutputSnapshot{FoundationID: f.ID}).ID, Valid: true}
			)

			previousBuild := dbfake.WorkspaceBuild(t, env.DB, database.WorkspaceTable{
				OrganizationID: org.ID,
				OwnerID:        user.ID,
			}).Pubsub(env.Pubsub).Seed(database.WorkspaceBuild{
				FoundationSnapshotID:      previous,
				StateFoundationSnapshotID: previous,
			}).ProvisionerState([]byte(`{"previous":true}`)).
				Succeeded(dbfake.WithJobCompletedAt(twentyMinAgo)).
				Do()

			// A start that pinned the current snapshot. wsbuilder copied the
			// previous build's state and its pairing.
			builder := dbfake.WorkspaceBuild(t, env.DB, previousBuild.Workspace).
				Pubsub(env.Pubsub).
				Seed(database.WorkspaceBuild{
					BuildNumber:               2,
					FoundationSnapshotID:      current,
					StateFoundationSnapshotID: previous,
				}).ProvisionerState([]byte(`{"previous":true}`))
			reapType := jobreaper.Hung
			if pending {
				builder = builder.Pending(dbfake.WithJobCreatedAt(thirtyFiveMinAgo), dbfake.WithJobUpdatedAt(thirtyFiveMinAgo))
				reapType = jobreaper.Pending
			} else {
				builder = builder.Starting(dbfake.WithJobStartedAt(tenMinAgo), dbfake.WithJobUpdatedAt(sixMinAgo))
			}
			currentBuild := builder.Do()

			stats := env.tick(ctx, now)
			require.NoError(t, stats.Error)
			require.Equal(t, []uuid.UUID{currentBuild.Build.JobID}, stats.TerminatedJobIDs)
			requireTerminatedJob(ctx, t, env.DB, currentBuild.Build.JobID, now, reapType)

			build, err := env.DB.GetWorkspaceBuildByID(ctx, currentBuild.Build.ID)
			require.NoError(t, err)
			require.Equal(t, current, build.FoundationSnapshotID)
			require.Equal(t, previous, build.StateFoundationSnapshotID)
		})
	}
}
