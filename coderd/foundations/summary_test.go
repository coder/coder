package foundations_test

import (
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestSummary_Status(t *testing.T) {
	t.Parallel()

	finished := func(action database.FoundationBuildAction, status database.ProvisionerJobStatus) *foundations.FinishedBuild {
		return &foundations.FinishedBuild{Action: action, JobStatus: status}
	}
	for _, tc := range []struct {
		name     string
		finished *foundations.FinishedBuild
		want     codersdk.FoundationStatus
	}{
		{name: "NothingFinished", finished: nil, want: codersdk.FoundationStatusNeverApplied},
		{name: "ApplySucceeded", finished: finished(actionApply, database.ProvisionerJobStatusSucceeded), want: codersdk.FoundationStatusApplied},
		{name: "ApplyFailed", finished: finished(actionApply, database.ProvisionerJobStatusFailed), want: codersdk.FoundationStatusFailed},
		{name: "ApplyCanceled", finished: finished(actionApply, database.ProvisionerJobStatusCanceled), want: codersdk.FoundationStatusFailed},
		{name: "DestroySucceeded", finished: finished(actionDestroy, database.ProvisionerJobStatusSucceeded), want: codersdk.FoundationStatusDestroyed},
		{name: "DestroyFailed", finished: finished(actionDestroy, database.ProvisionerJobStatusFailed), want: codersdk.FoundationStatusFailed},
		{name: "DestroyCanceled", finished: finished(actionDestroy, database.ProvisionerJobStatusCanceled), want: codersdk.FoundationStatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// An Apply in progress does not change the status.
			summary := foundations.Summary{
				Finished:   tc.finished,
				InProgress: &foundations.InProgressBuild{Action: actionApply, PickedUp: true},
			}
			require.Equal(t, tc.want, summary.Status())
		})
	}
}

func TestSummary_StateMayBeIncomplete(t *testing.T) {
	t.Parallel()

	stateBuild := uuid.NullUUID{UUID: uuid.UUID{1}, Valid: true}
	for _, tc := range []struct {
		name    string
		summary foundations.Summary
		want    bool
	}{
		{
			name:    "NothingFinished",
			summary: foundations.Summary{},
			want:    false,
		},
		{
			name: "NothingFinishedWithPushedState",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 1,
			},
			want: false,
		},
		{
			name: "FinishedHoldsState",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 2,
				Finished: &foundations.FinishedBuild{Number: 2, HasState: true},
			},
			want: false,
		},
		{
			name: "FinishedHoldsNoStateAndNoneExists",
			summary: foundations.Summary{
				Finished: &foundations.FinishedBuild{Number: 2},
			},
			want: true,
		},
		{
			name: "FinishedHoldsNoStateAndAnEarlierBuildDoes",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 1,
				Finished: &foundations.FinishedBuild{Number: 2},
			},
			want: true,
		},
		{
			name: "FinishedHoldsNoStateAndALaterBuildDoes",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 3,
				Finished: &foundations.FinishedBuild{Number: 2},
			},
			want: false,
		},
		{
			name: "TerraformKilled",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 2,
				Finished: &foundations.FinishedBuild{Number: 2, HasState: true, TerraformKilled: true},
			},
			want: true,
		},
		{
			name: "TerraformKilledAndALaterBuildHoldsState",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 3,
				Finished: &foundations.FinishedBuild{Number: 2, HasState: true, TerraformKilled: true},
			},
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, tc.summary.StateMayBeIncomplete())
		})
	}
}

func TestSummaries(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	// A foundation with a second version, an Apply that succeeded with
	// state, and a Destroy that a provisioner is running.
	destroying := f.foundation(t, database.Foundation{})
	latestVersion := dbgen.FoundationVersion(t, f.seedDB, database.FoundationVersion{
		FoundationID: destroying.ID,
		FileID:       f.file.ID,
		CreatedBy:    f.admin.ID,
	})
	destroying.build(t, database.FoundationBuildTable{Action: actionPlan}, succeededJob(minute(0), minute(1)))
	applied := destroying.build(t, database.FoundationBuildTable{Action: actionApply, ProvisionerState: []byte("state")}, succeededJob(minute(2), minute(3)))
	destroy := destroying.build(t, database.FoundationBuildTable{Action: actionDestroy}, runningJob(minute(4)))

	// A foundation whose only Apply waits for a provisioner.
	queued := f.foundation(t, database.Foundation{})
	queuedApply := queued.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())

	// A foundation whose Apply had its Terraform killed, and one whose
	// Apply failed for another reason.
	killed := f.foundation(t, database.Foundation{})
	killedApply := killed.build(t, database.FoundationBuildTable{Action: actionApply}, failedJob(minute(0), minute(1), foundations.JobErrorCodeTerraformKilled))
	failed := f.foundation(t, database.Foundation{})
	failed.build(t, database.FoundationBuildTable{Action: actionApply}, failedJob(minute(0), minute(1), "ANOTHER_CODE"))

	// A foundation with nothing but its version.
	empty := f.foundation(t, database.Foundation{})

	ids := []uuid.UUID{destroying.ID, queued.ID, killed.ID, failed.ID, empty.ID, uuid.New()}
	summaries, err := foundations.Summaries(f.asAdmin(ctx), f.db, ids)
	require.NoError(t, err)
	require.Len(t, summaries, 5)

	got := summaries[destroying.ID]
	require.Equal(t, destroying.ID, got.FoundationID)
	require.Equal(t, nullUUID(latestVersion.ID), got.LatestVersionID)
	// The Destroy withdraws the outputs of the Apply before it.
	require.False(t, got.AppliedBuildID.Valid)
	require.Equal(t, nullUUID(applied.ID), got.StateBuildID)
	require.Equal(t, applied.BuildNumber, got.StateBuildNumber)
	require.NotNil(t, got.InProgress)
	require.Equal(t, destroy.ID, got.InProgress.ID)
	require.Equal(t, destroy.BuildNumber, got.InProgress.Number)
	require.Equal(t, actionDestroy, got.InProgress.Action)
	require.True(t, got.InProgress.PickedUp)
	require.True(t, destroying.job(ctx, t, destroy).UpdatedAt.Equal(got.InProgress.LastHeartbeatAt))
	require.NotNil(t, got.Finished)
	require.Equal(t, applied.ID, got.Finished.ID)
	require.Equal(t, applied.BuildNumber, got.Finished.Number)
	require.Equal(t, actionApply, got.Finished.Action)
	require.Equal(t, database.ProvisionerJobStatusSucceeded, got.Finished.JobStatus)
	require.True(t, minute(3).Time.Equal(got.Finished.CompletedAt))
	require.True(t, got.Finished.HasState)
	require.False(t, got.Finished.TerraformKilled)
	require.Equal(t, codersdk.FoundationStatusApplied, got.Status())
	require.False(t, got.StateMayBeIncomplete())

	got = summaries[queued.ID]
	require.Equal(t, nullUUID(queued.version.ID), got.LatestVersionID)
	require.NotNil(t, got.InProgress)
	require.Equal(t, queuedApply.ID, got.InProgress.ID)
	require.Equal(t, actionApply, got.InProgress.Action)
	require.False(t, got.InProgress.PickedUp)
	require.True(t, got.InProgress.LastHeartbeatAt.IsZero())
	require.Nil(t, got.Finished)
	require.Equal(t, codersdk.FoundationStatusNeverApplied, got.Status())

	got = summaries[killed.ID]
	require.NotNil(t, got.Finished)
	require.Equal(t, killedApply.ID, got.Finished.ID)
	require.Equal(t, database.ProvisionerJobStatusFailed, got.Finished.JobStatus)
	require.False(t, got.Finished.HasState)
	require.True(t, got.Finished.TerraformKilled)
	require.Nil(t, got.InProgress)
	require.Equal(t, codersdk.FoundationStatusFailed, got.Status())
	require.True(t, got.StateMayBeIncomplete())

	got = summaries[failed.ID]
	require.NotNil(t, got.Finished)
	require.False(t, got.Finished.TerraformKilled)

	require.Equal(t, foundations.Summary{
		FoundationID:    empty.ID,
		LatestVersionID: nullUUID(empty.version.ID),
	}, summaries[empty.ID])

	// One foundation is read through the same query.
	one, err := foundations.SummaryByID(f.asAdmin(ctx), f.db, destroying.ID)
	require.NoError(t, err)
	require.Equal(t, summaries[destroying.ID].InProgress, one.InProgress)
	require.Equal(t, summaries[destroying.ID].StateBuildID, one.StateBuildID)

	// A foundation that does not exist has no summary, and neither has one
	// the caller cannot read.
	_, err = foundations.SummaryByID(f.asAdmin(ctx), f.db, uuid.New())
	require.ErrorIs(t, err, sql.ErrNoRows)
	summaries, err = foundations.Summaries(f.asMember(ctx), f.db, ids)
	require.NoError(t, err)
	require.Empty(t, summaries)
	_, err = foundations.SummaryByID(f.asMember(ctx), f.db, destroying.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestSummary_StateNotStored(t *testing.T) {
	t.Parallel()

	stateBuild := uuid.NullUUID{UUID: uuid.UUID{1}, Valid: true}
	succeeded := database.ProvisionerJobStatusSucceeded
	for _, tc := range []struct {
		name    string
		summary foundations.Summary
		want    bool
	}{
		{
			name:    "NothingFinished",
			summary: foundations.Summary{},
			want:    false,
		},
		{
			name: "SucceededHoldsState",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 2,
				Finished: &foundations.FinishedBuild{Number: 2, JobStatus: succeeded, HasState: true},
			},
			want: false,
		},
		{
			name: "FailedHoldsNoState",
			summary: foundations.Summary{
				Finished: &foundations.FinishedBuild{Number: 2, JobStatus: database.ProvisionerJobStatusFailed},
			},
			want: false,
		},
		{
			name: "SucceededHoldsNoState",
			summary: foundations.Summary{
				Finished: &foundations.FinishedBuild{Number: 2, JobStatus: succeeded},
			},
			want: true,
		},
		{
			name: "SucceededHoldsNoStateAndAnOlderBuildDoes",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 1,
				Finished: &foundations.FinishedBuild{Number: 2, JobStatus: succeeded},
			},
			want: true,
		},
		{
			name: "SucceededHoldsNoStateAndALaterBuildDoes",
			summary: foundations.Summary{
				StateBuildID: stateBuild, StateBuildNumber: 3,
				Finished: &foundations.FinishedBuild{Number: 2, JobStatus: succeeded},
			},
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, tc.summary.StateNotStored())
		})
	}
}
