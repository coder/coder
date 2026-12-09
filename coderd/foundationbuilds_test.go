package coderd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

// foundationStateFile is a Terraform state file that holds no resources.
var foundationStateFile = []byte(`{"version": 4, "serial": 1, "lineage": "a", "resources": []}`)

// finishedBuild inserts a build of the version whose job succeeded and ran
// from the given minute after foundationJobBase to the next.
func (ft *foundationsTest) finishedBuild(t *testing.T, version database.FoundationVersion, seed database.FoundationBuildTable, minute int) database.FoundationBuild {
	t.Helper()
	return ft.build(t, version, seed, succeededFoundationJob(minute))
}

// builds returns the foundation's builds as they are stored, newest first.
func (ft *foundationsTest) builds(ctx context.Context, t *testing.T, foundation database.Foundation) []database.FoundationBuild {
	t.Helper()
	builds, err := ft.db.GetFoundationBuildsByFoundationID(ctx, database.GetFoundationBuildsByFoundationIDParams{
		FoundationID: foundation.ID,
	})
	require.NoError(t, err)
	return builds
}

func TestPostFoundationPlan(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.version(t, foundation)
		latest := ft.version(t, foundation)

		// A caller who can read and update the foundation, and nothing else.
		build, err := ft.planner.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		require.NoError(t, err)
		require.Equal(t, foundation.ID, build.FoundationID)
		require.Equal(t, latest.ID, build.FoundationVersionID)
		require.Equal(t, latest.Name, build.FoundationVersionName)
		require.EqualValues(t, 1, build.BuildNumber)
		require.Equal(t, codersdk.FoundationBuildActionPlan, build.Action)
		require.Equal(t, codersdk.FoundationPlanModeNormal, build.PlanMode)
		require.Nil(t, build.PlanBuildID)
		require.Nil(t, build.InputStateBuildID)
		require.False(t, build.HasState)
		me, err := ft.planner.User(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, me.ID, build.InitiatorID)
		require.Equal(t, me.Username, build.InitiatorName)

		// The job waits for a provisioner, with the version's files.
		require.Equal(t, codersdk.ProvisionerJobPending, build.Job.Status)
		require.Equal(t, codersdk.ProvisionerJobTypeFoundationBuild, build.Job.Type)
		require.Equal(t, latest.FileID, build.Job.FileID)
		require.Equal(t, me.ID, build.Job.InitiatorID)
		require.Equal(t, map[string]string{
			provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			provisionersdk.TagOwner: "",
		}, build.Job.Tags)

		stored := ft.builds(ctx, t, foundation)
		require.Len(t, stored, 1)
		require.Equal(t, build.ID, stored[0].ID)
		job, err := ft.db.GetProvisionerJobByID(ctx, stored[0].JobID)
		require.NoError(t, err)
		require.Equal(t, build.Job.ID, job.ID)
		require.Equal(t, database.ProvisionerTypeTerraform, job.Provisioner)
		require.Equal(t, database.ProvisionerStorageMethodFile, job.StorageMethod)
		var input provisionerdserver.FoundationBuildJob
		require.NoError(t, json.Unmarshal(job.Input, &input))
		require.Equal(t, build.ID, input.FoundationBuildID)

		// A second Plan takes the next build number.
		second, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.ID.String(), codersdk.CreateFoundationPlanRequest{})
		require.NoError(t, err)
		require.EqualValues(t, 2, second.BuildNumber)
	})

	t.Run("Version", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		first := ft.version(t, foundation)
		ft.version(t, foundation)
		other := ft.foundation(t)
		otherVersion := ft.version(t, other)
		otherOrgFoundation := dbgen.Foundation(t, ft.db, database.Foundation{OrganizationID: ft.otherOrgID, CreatedBy: ft.userID})
		otherOrgVersion := ft.version(t, otherOrgFoundation)

		build, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{VersionID: &first.ID})
		require.NoError(t, err)
		require.Equal(t, first.ID, build.FoundationVersionID)
		require.Equal(t, first.FileID, build.Job.FileID)

		_, err = ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{VersionID: &otherVersion.ID})
		sdkErr := requireStatus(t, err, http.StatusBadRequest)
		require.Len(t, sdkErr.Validations, 1)
		require.Equal(t, "version_id", sdkErr.Validations[0].Field)
		// A version that the caller cannot read answers as an ID that names
		// no version.
		for name, versionID := range map[string]uuid.UUID{
			"a version of another organization's foundation": otherOrgVersion.ID,
			"no version": uuid.New(),
		} {
			_, err = ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{VersionID: &versionID})
			sdkErr = requireStatus(t, err, http.StatusNotFound)
			require.Equal(t, "The version does not exist.", sdkErr.Message, name)
		}
		require.Len(t, ft.builds(ctx, t, foundation), 1)
		require.Empty(t, ft.builds(ctx, t, other))
		require.Empty(t, ft.builds(ctx, t, otherOrgFoundation))
	})

	t.Run("NoVersion", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		_, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		requireStatus(t, err, http.StatusConflict)
		require.Empty(t, ft.builds(ctx, t, foundation))
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		first := ft.version(t, foundation)
		destroy := codersdk.CreateFoundationPlanRequest{PlanMode: codersdk.FoundationPlanModeDestroy}

		// With no state there is nothing to plan the removal of.
		_, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, destroy)
		requireStatus(t, err, http.StatusConflict)
		require.Empty(t, ft.builds(ctx, t, foundation))

		// The state is on a build of the first version. A destroy Plan runs
		// that version, although a later one exists.
		ft.finishedBuild(t, first, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
		}, 0)
		latest := ft.version(t, foundation)
		build, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, destroy)
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationBuildActionPlan, build.Action)
		require.Equal(t, codersdk.FoundationPlanModeDestroy, build.PlanMode)
		require.Equal(t, first.ID, build.FoundationVersionID)

		// A normal Plan of the same foundation runs the latest version.
		build, err = ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationPlanModeNormal, build.PlanMode)
		require.Equal(t, latest.ID, build.FoundationVersionID)

		// It runs another version when the request names one.
		destroy.VersionID = &latest.ID
		build, err = ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, destroy)
		require.NoError(t, err)
		require.Equal(t, latest.ID, build.FoundationVersionID)
	})

	// The job can only be matched by organization-scoped provisioners,
	// whatever the foundation's tags hold.
	t.Run("JobIsForOrganizationProvisioners", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const production = "production"
		daemon := func(tags database.StringMap) uuid.UUID {
			return dbgen.ProvisionerDaemon(t, ft.db, database.ProvisionerDaemon{OrganizationID: ft.orgID, Tags: tags}).ID
		}
		orgDaemon := daemon(database.StringMap{provisionersdk.TagScope: provisionersdk.ScopeOrganization, provisionersdk.TagOwner: ""})
		orgProductionDaemon := daemon(database.StringMap{provisionersdk.TagScope: provisionersdk.ScopeOrganization, provisionersdk.TagOwner: "", "environment": production})
		// Daemons of a user, which no foundation build may reach.
		daemon(database.StringMap{provisionersdk.TagScope: provisionersdk.ScopeUser, provisionersdk.TagOwner: ft.readerID.String()})
		daemon(database.StringMap{provisionersdk.TagScope: provisionersdk.ScopeUser, provisionersdk.TagOwner: ft.readerID.String(), "environment": production})

		for _, tc := range []struct {
			name string
			// tags are the foundation's stored tags. nil is stored as JSON
			// null.
			tags       database.StringMap
			wantTags   map[string]string
			wantDaemon uuid.UUID
		}{
			{
				name:       "an empty map",
				tags:       database.StringMap{},
				wantTags:   map[string]string{provisionersdk.TagScope: provisionersdk.ScopeOrganization, provisionersdk.TagOwner: ""},
				wantDaemon: orgDaemon,
			},
			{
				name:       "JSON null",
				tags:       nil,
				wantTags:   map[string]string{provisionersdk.TagScope: provisionersdk.ScopeOrganization, provisionersdk.TagOwner: ""},
				wantDaemon: orgDaemon,
			},
			{
				name:       "a user's scope and owner",
				tags:       database.StringMap{provisionersdk.TagScope: provisionersdk.ScopeUser, provisionersdk.TagOwner: ft.readerID.String(), "environment": production},
				wantTags:   map[string]string{provisionersdk.TagScope: provisionersdk.ScopeOrganization, provisionersdk.TagOwner: "", "environment": production},
				wantDaemon: orgProductionDaemon,
			},
		} {
			now := dbtime.Now()
			foundation, err := ft.db.InsertFoundation(ctx, database.InsertFoundationParams{
				ID:              uuid.New(),
				CreatedAt:       now,
				UpdatedAt:       now,
				OrganizationID:  ft.orgID,
				Name:            testutil.GetRandomName(t),
				DisplayName:     "",
				Description:     "",
				Icon:            "",
				Provisioner:     database.ProvisionerTypeTerraform,
				ProvisionerTags: tc.tags,
				CreatedBy:       ft.userID,
			})
			require.NoError(t, err, tc.name)
			require.Equal(t, tc.tags, foundation.ProvisionerTags, tc.name)
			ft.version(t, foundation)

			build, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
			require.NoError(t, err, tc.name)
			job, err := ft.db.GetProvisionerJobByID(ctx, build.Job.ID)
			require.NoError(t, err, tc.name)
			require.Equal(t, database.StringMap(tc.wantTags), job.Tags, tc.name)

			matching, err := ft.db.GetProvisionerDaemonsByOrganization(ctx, database.GetProvisionerDaemonsByOrganizationParams{
				OrganizationID: ft.orgID,
				WantTags:       job.Tags,
			})
			require.NoError(t, err, tc.name)
			require.Len(t, matching, 1, tc.name)
			require.Equal(t, tc.wantDaemon, matching[0].ID, tc.name)
		}
	})

	// The job of a build is among the organization's provisioner jobs.
	t.Run("ProvisionerJob", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.version(t, foundation)
		build, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		require.NoError(t, err)

		jobs, err := ft.admin.OrganizationProvisionerJobs(ctx, ft.orgID, &codersdk.OrganizationProvisionerJobsOptions{IDs: []uuid.UUID{build.Job.ID}})
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		require.Equal(t, build.Job.ID, jobs[0].ID)
		require.Equal(t, codersdk.ProvisionerJobTypeFoundationBuild, jobs[0].Type)
		require.Equal(t, codersdk.ProvisionerJobPending, jobs[0].Status)
		job, err := ft.admin.OrganizationProvisionerJob(ctx, ft.orgID, build.Job.ID)
		require.NoError(t, err)
		require.Equal(t, codersdk.ProvisionerJobTypeFoundationBuild, job.Type)

		// A caller who can read the foundation and no provisioner jobs.
		_, err = ft.reader.OrganizationProvisionerJobs(ctx, ft.orgID, &codersdk.OrganizationProvisionerJobsOptions{IDs: []uuid.UUID{build.Job.ID}})
		requireStatus(t, err, http.StatusNotFound)
		_, err = ft.reader.OrganizationProvisionerJob(ctx, ft.orgID, build.Job.ID)
		requireStatus(t, err, http.StatusNotFound)
	})

	// An Apply that has not finished does not hold a Plan back.
	t.Run("WhileApplyInProgress", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		ft.build(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, database.ProvisionerJob{})

		build, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		require.NoError(t, err)
		require.EqualValues(t, 2, build.BuildNumber)
	})

	t.Run("UnknownPlanMode", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.version(t, foundation)
		_, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{PlanMode: "refresh"})
		requireStatus(t, err, http.StatusBadRequest)
		require.Empty(t, ft.builds(ctx, t, foundation))
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.version(t, foundation)

		// The reader can see the foundation and may not plan it, and
		// neither may a caller who can apply it and cannot update it.
		// Neither is told what a Plan would be refused for.
		_, err := ft.reader.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		requireStatus(t, err, http.StatusForbidden)
		_, err = ft.applier.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		requireStatus(t, err, http.StatusForbidden)
		unknownVersion := uuid.New()
		_, err = ft.reader.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{VersionID: &unknownVersion})
		requireStatus(t, err, http.StatusForbidden)
		// The permission is asked before the body is read.
		invalid := codersdk.CreateFoundationPlanRequest{PlanMode: "sideways"}
		_, err = ft.planner.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, invalid)
		requireStatus(t, err, http.StatusBadRequest)
		_, err = ft.reader.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, invalid)
		requireStatus(t, err, http.StatusForbidden)
		// The others cannot see it.
		_, err = ft.member.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		requireStatus(t, err, http.StatusNotFound)
		_, err = ft.otherOrgAdmin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		requireStatus(t, err, http.StatusNotFound)

		// None of them left a build or a job behind.
		require.Empty(t, ft.builds(ctx, t, foundation))
		jobs, err := ft.db.GetProvisionerJobsCreatedAfter(ctx, dbtime.Now().Add(-testutil.WaitLong))
		require.NoError(t, err)
		for _, job := range jobs {
			require.NotEqual(t, ft.readerID, job.InitiatorID)
		}
	})
}
