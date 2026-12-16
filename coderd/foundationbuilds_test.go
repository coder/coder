package coderd_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationstest"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/notifications/notificationstest"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

// rfc3339Time matches a time as time.RFC3339 formats it.
var rfc3339Time = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(Z|[+-]\d{2}:\d{2})`)

// foundationStateFile is a Terraform state file that holds no resources.
var foundationStateFile = []byte(`{"version": 4, "serial": 1, "lineage": "a", "resources": []}`)

// finishedBuild inserts a build of the version whose job succeeded and ran
// from the given minute after foundationJobBase to the next.
func (ft *foundationsTest) finishedBuild(t *testing.T, version database.FoundationVersion, seed database.FoundationBuildTable, minute int) database.FoundationBuild {
	t.Helper()
	return ft.build(t, version, seed, succeededFoundationJob(minute))
}

// planJobTags returns the tags that an Apply or a Destroy of the Plan gets:
// those of the Plan's job, for the organization's provisioners.
func (ft *foundationsTest) planJobTags(ctx context.Context, t *testing.T, plan database.FoundationBuild) map[string]string {
	t.Helper()
	job, err := ft.db.GetProvisionerJobByID(ctx, plan.JobID)
	require.NoError(t, err)
	tags := maps.Clone(map[string]string(job.Tags))
	tags[provisionersdk.TagScope] = provisionersdk.ScopeOrganization
	tags[provisionersdk.TagOwner] = ""
	return tags
}

// dependentWorkspace attaches a new template to the foundation and gives the
// template a workspace. The template is shared with nobody.
func (ft *foundationsTest) dependentWorkspace(ctx context.Context, t *testing.T, foundation database.Foundation) database.Template {
	t.Helper()
	template := ft.attachedTemplate(ctx, t, foundation)
	dbgen.Workspace(t, ft.db, database.WorkspaceTable{
		OwnerID:        ft.userID,
		OrganizationID: ft.orgID,
		TemplateID:     template.ID,
	})
	return template
}

// completePlan ends the job of a Plan that a route created as a provisioner
// would end one that succeeded, and stores a plan file.
func (ft *foundationsTest) completePlan(ctx context.Context, t *testing.T, plan codersdk.FoundationBuild) {
	t.Helper()
	now := dbtime.Now()
	require.NoError(t, ft.db.UpdateProvisionerJobWithCompleteWithStartedAtByID(ctx, database.UpdateProvisionerJobWithCompleteWithStartedAtByIDParams{
		ID:          plan.Job.ID,
		UpdatedAt:   now,
		StartedAt:   sql.NullTime{Time: now, Valid: true},
		CompletedAt: sql.NullTime{Time: now, Valid: true},
	}))
	stored, err := ft.db.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
		ID:        plan.ID,
		PlanFile:  []byte("plan file"),
		UpdatedAt: now,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, stored)
}

// insertQueuedApply inserts an Apply of the Plan with a job that waits for a
// provisioner, through the given store.
func (ft *foundationsTest) insertQueuedApply(ctx context.Context, store database.Store, version database.FoundationVersion, plan database.FoundationBuild) error {
	now := dbtime.Now()
	job, err := store.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
		ID:             uuid.New(),
		CreatedAt:      now,
		UpdatedAt:      now,
		OrganizationID: ft.orgID,
		InitiatorID:    ft.userID,
		Provisioner:    database.ProvisionerTypeTerraform,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		FileID:         version.FileID,
		Type:           database.ProvisionerJobTypeFoundationBuild,
		Input:          []byte("{}"),
		Tags:           database.StringMap{},
		TraceMetadata:  pqtype.NullRawMessage{},
		LogsOverflowed: false,
	})
	if err != nil {
		return err
	}
	return store.InsertFoundationBuild(ctx, database.InsertFoundationBuildParams{
		ID:                    uuid.New(),
		CreatedAt:             now,
		UpdatedAt:             now,
		FoundationID:          version.FoundationID,
		OrganizationID:        ft.orgID,
		FoundationVersionID:   version.ID,
		Action:                database.FoundationBuildActionApply,
		PlanMode:              database.NullFoundationPlanMode{},
		InitiatorID:           ft.userID,
		JobID:                 job.ID,
		PlanBuildID:           uuid.NullUUID{UUID: plan.ID, Valid: true},
		InputStateBuildID:     uuid.NullUUID{},
		ProvisionerState:      nil,
		ProvisionerStateKeyID: sql.NullString{},
	})
}

// workspaceWithBuild gives the template a workspace whose only build has the
// given transition and job. pinned, when it is set, is the foundation build
// whose outputs the workspace build runs with.
func (ft *foundationsTest) workspaceWithBuild(ctx context.Context, t *testing.T, template database.Template, templateVersionID uuid.UUID, transition database.WorkspaceTransition, job database.ProvisionerJob, pinned uuid.UUID) {
	t.Helper()
	workspace := dbgen.Workspace(t, ft.db, database.WorkspaceTable{
		OwnerID:        ft.userID,
		OrganizationID: ft.orgID,
		TemplateID:     template.ID,
	})
	job.OrganizationID = ft.orgID
	job.InitiatorID = ft.userID
	job.Type = database.ProvisionerJobTypeWorkspaceBuild
	build := dbgen.WorkspaceBuild(t, ft.db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: templateVersionID,
		BuildNumber:       1,
		Transition:        transition,
		InitiatorID:       ft.userID,
		JobID:             dbgen.ProvisionerJob(t, ft.db, nil, job).ID,
	})
	if pinned != uuid.Nil {
		// InsertWorkspaceBuildFoundationBuild writes only a pin of the
		// template's foundation, and these tests need any pin.
		inserted, err := ft.sqlDB.ExecContext(ctx, `
			INSERT INTO workspace_build_foundation_builds (workspace_build_id, foundation_id, foundation_build_id)
			SELECT $1, foundation_id, id FROM foundation_builds WHERE id = $2`, build.ID, pinned)
		require.NoError(t, err)
		rows, err := inserted.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, 1, rows, "pinned foundation builds")
	}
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

	// The newest Apply succeeded and holds no state.
	t.Run("StateNotStored", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, 0)

		_, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, "The foundation's state is not stored.", sdkErr.Message)
		require.Len(t, ft.builds(ctx, t, foundation), 1)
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

func TestPostFoundationApply(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	normalPlan := database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}
	apply := func(ctx context.Context, client *codersdk.ExperimentalClient, foundation database.Foundation, planBuildID uuid.UUID) (codersdk.FoundationBuild, error) {
		return client.CreateFoundationApply(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: planBuildID})
	}
	// applies returns the foundation's stored Applies.
	applies := func(ctx context.Context, t *testing.T, foundation database.Foundation) []database.FoundationBuild {
		var found []database.FoundationBuild
		for _, build := range ft.builds(ctx, t, foundation) {
			if build.Action == database.FoundationBuildActionApply {
				found = append(found, build)
			}
		}
		return found
	}

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		planned := ft.version(t, foundation)
		plan := ft.finishedBuild(t, planned, normalPlan, 0)
		// A version pushed after the Plan is not the one the Apply runs.
		ft.version(t, foundation)

		// A caller who can read and apply the foundation, and nothing else.
		build, err := apply(ctx, ft.applier, foundation, plan.ID)
		require.NoError(t, err)
		me, err := ft.applier.User(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, me.ID, build.InitiatorID)
		require.Equal(t, me.ID, build.Job.InitiatorID)
		require.Equal(t, codersdk.FoundationBuildActionApply, build.Action)
		require.Empty(t, build.PlanMode)
		require.Equal(t, &plan.ID, build.PlanBuildID)
		require.Equal(t, planned.ID, build.FoundationVersionID)
		require.Equal(t, planned.Name, build.FoundationVersionName)
		require.EqualValues(t, 2, build.BuildNumber)
		require.Equal(t, codersdk.ProvisionerJobPending, build.Job.Status)
		require.Equal(t, codersdk.ProvisionerJobTypeFoundationBuild, build.Job.Type)
		require.Equal(t, planned.FileID, build.Job.FileID)
		require.Equal(t, ft.planJobTags(ctx, t, plan), build.Job.Tags)

		stored := applies(ctx, t, foundation)
		require.Len(t, stored, 1)
		require.Equal(t, build.ID, stored[0].ID)
		require.Equal(t, uuid.NullUUID{UUID: plan.ID, Valid: true}, stored[0].PlanBuildID)
		job, err := ft.db.GetProvisionerJobByID(ctx, stored[0].JobID)
		require.NoError(t, err)
		var input provisionerdserver.FoundationBuildJob
		require.NoError(t, json.Unmarshal(job.Input, &input))
		require.Equal(t, build.ID, input.FoundationBuildID)
	})

	// A Plan that read the current state, after the Apply that wrote it
	// finished, can be applied.
	t.Run("WithState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		stateBuild := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
		}, 0)
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			InputStateBuildID: uuid.NullUUID{UUID: stateBuild.ID, Valid: true},
		}, 2)

		build, err := apply(ctx, ft.admin, foundation, plan.ID)
		require.NoError(t, err)
		require.Equal(t, &plan.ID, build.PlanBuildID)
	})

	t.Run("NotAPlanThatCanBeApplied", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		other := ft.foundation(t)
		otherPlan := ft.finishedBuild(t, ft.version(t, other), normalPlan, 0)
		otherOrgFoundation := dbgen.Foundation(t, ft.db, database.Foundation{OrganizationID: ft.otherOrgID, CreatedBy: ft.userID})
		otherOrgPlan := ft.finishedBuild(t, ft.version(t, otherOrgFoundation), normalPlan, 0)
		failedPlan := ft.build(t, version, normalPlan, failedFoundationJob(0))
		runningPlan := ft.build(t, version, normalPlan, runningFoundationJob(0))
		destroyPlan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:   database.FoundationBuildActionPlan,
			PlanMode: database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true},
		}, 0)
		canceledApply := ft.build(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, database.ProvisionerJob{
			CanceledAt:  sql.NullTime{Time: foundationJobBase, Valid: true},
			CompletedAt: sql.NullTime{Time: foundationJobBase, Valid: true},
		})

		for name, planBuildID := range map[string]uuid.UUID{
			"no ID":                        uuid.Nil,
			"a Plan of another foundation": otherPlan.ID,
			"a Plan that failed":           failedPlan.ID,
			"a Plan that has not finished": runningPlan.ID,
			"a destroy Plan":               destroyPlan.ID,
			"a build that is not a Plan":   canceledApply.ID,
		} {
			_, err := apply(ctx, ft.admin, foundation, planBuildID)
			sdkErr := requireStatus(t, err, http.StatusBadRequest)
			require.Len(t, sdkErr.Validations, 1, name)
			require.Equal(t, "plan_build_id", sdkErr.Validations[0].Field, name)
		}
		// A Plan that the caller cannot read answers as an ID that names no
		// build.
		for name, planBuildID := range map[string]uuid.UUID{
			"no build": uuid.New(),
			"a Plan of another organization's foundation": otherOrgPlan.ID,
		} {
			_, err := apply(ctx, ft.admin, foundation, planBuildID)
			sdkErr := requireStatus(t, err, http.StatusNotFound)
			require.Equal(t, "The Plan does not exist.", sdkErr.Message, name)
		}
		require.Len(t, applies(ctx, t, foundation), 1, "only the seeded Apply")
		require.Empty(t, applies(ctx, t, other))
		require.Empty(t, applies(ctx, t, otherOrgFoundation))
	})

	// An Apply's job has the tags of its Plan's job, whatever the
	// foundation's tags have become since.
	t.Run("TagsOfThePlan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const environment = "environment"
		withTags := func(tags database.StringMap) database.Foundation {
			return dbgen.Foundation(t, ft.db, database.Foundation{
				OrganizationID:  ft.orgID,
				CreatedBy:       ft.userID,
				Provisioner:     database.ProvisionerTypeTerraform,
				ProvisionerTags: tags,
			})
		}

		foundation := withTags(database.StringMap{environment: "production"})
		ft.version(t, foundation)
		plan, err := ft.planner.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		require.NoError(t, err)
		ft.completePlan(ctx, t, plan)
		// The foundation's tags change after the Plan.
		_, err = ft.db.UpdateFoundationMetaByID(ctx, database.UpdateFoundationMetaByIDParams{
			ID:              foundation.ID,
			UpdatedAt:       dbtime.Now(),
			Name:            foundation.Name,
			DisplayName:     foundation.DisplayName,
			Description:     foundation.Description,
			Icon:            foundation.Icon,
			ProvisionerTags: database.StringMap{environment: "staging"},
		})
		require.NoError(t, err)

		build, err := apply(ctx, ft.applier, foundation, plan.ID)
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			provisionersdk.TagOwner: "",
			environment:             "production",
		}, build.Job.Tags)

		// The job of this Plan names the provisioners of a user.
		userTagged := withTags(database.StringMap{})
		planJob := succeededFoundationJob(0)
		planJob.Tags = database.StringMap{
			provisionersdk.TagScope: provisionersdk.ScopeUser,
			provisionersdk.TagOwner: ft.readerID.String(),
			environment:             "production",
		}
		userPlan := ft.build(t, ft.version(t, userTagged), database.FoundationBuildTable{
			Action:   database.FoundationBuildActionPlan,
			PlanFile: []byte("plan file"),
		}, planJob)
		storedPlanJob, err := ft.db.GetProvisionerJobByID(ctx, userPlan.JobID)
		require.NoError(t, err)
		require.Equal(t, provisionersdk.ScopeUser, storedPlanJob.Tags[provisionersdk.TagScope])
		require.Equal(t, ft.readerID.String(), storedPlanJob.Tags[provisionersdk.TagOwner])

		// The scope and the owner are replaced, and the other tags stay.
		build, err = apply(ctx, ft.applier, userTagged, userPlan.ID)
		require.NoError(t, err)
		require.Equal(t, ft.planJobTags(ctx, t, userPlan), build.Job.Tags)
		require.Equal(t, "production", build.Job.Tags[environment])
	})

	// A Plan whose plan file is no longer stored cannot be applied.
	t.Run("PlanFileMissing", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		plan := ft.finishedBuild(t, ft.version(t, foundation), database.FoundationBuildTable{
			Action:   database.FoundationBuildActionPlan,
			PlanFile: []byte{},
		}, 0)

		_, err := apply(ctx, ft.admin, foundation, plan.ID)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Contains(t, sdkErr.Message, "plan file")
		require.Empty(t, applies(ctx, t, foundation))
	})

	// The version's files alone are as large as a build's job carries, and
	// the Plan has a plan file.
	t.Run("TooLarge", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.versionWithFiles(t, foundation, make([]byte, foundations.MaxJobPayloadBytes))
		plan := ft.finishedBuild(t, version, normalPlan, 0)

		_, err := apply(ctx, ft.admin, foundation, plan.ID)
		sdkErr := requireStatus(t, err, http.StatusBadRequest)
		require.Equal(t, "The build is too large for a provisioner.", sdkErr.Message)
		require.Contains(t, sdkErr.Detail, fmt.Sprintf("files (%d bytes)", foundations.MaxJobPayloadBytes))
		require.Empty(t, applies(ctx, t, foundation))

		// A caller who can only read the foundation sees why.
		build, err := ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, plan.ID.String())
		require.NoError(t, err)
		require.Equal(t, &codersdk.FoundationPlanReview{
			CanApply:      false,
			BlockedReason: codersdk.FoundationPlanBlockedReasonTooLarge,
			Templates:     []codersdk.FoundationTemplate{},
		}, build.PlanReview)
	})

	t.Run("StalePlan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		plan := ft.finishedBuild(t, version, normalPlan, 0)
		// A state push after the Plan: the state is now on another build
		// than the one the Plan read.
		ft.build(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionPlan,
			ProvisionerState: foundationStateFile,
		}, database.ProvisionerJob{})

		_, err := apply(ctx, ft.admin, foundation, plan.ID)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Contains(t, sdkErr.Message, "stale")
		require.Empty(t, applies(ctx, t, foundation))
	})

	t.Run("AnotherInProgress", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		for name, action := range map[string]database.FoundationBuildAction{
			"an Apply":  database.FoundationBuildActionApply,
			"a Destroy": database.FoundationBuildActionDestroy,
		} {
			foundation := ft.foundation(t)
			version := ft.version(t, foundation)
			plan := ft.finishedBuild(t, version, normalPlan, 0)
			inProgress := ft.build(t, version, database.FoundationBuildTable{Action: action}, runningFoundationJob(2))

			_, err := apply(ctx, ft.admin, foundation, plan.ID)
			sdkErr := requireStatus(t, err, http.StatusConflict)
			// The response names the build and when its provisioner was
			// last heard from.
			require.Contains(t, sdkErr.Detail, inProgress.ID.String(), name)
			heardFrom, err := time.Parse(time.RFC3339, rfc3339Time.FindString(sdkErr.Detail))
			require.NoError(t, err, "%s: no time in %q", name, sdkErr.Detail)
			require.WithinDuration(t, foundationJobBase.Add(2*time.Minute), heardFrom, time.Second, name)
			require.Len(t, ft.builds(ctx, t, foundation), 2, name)
		}
	})

	// The same Plan cannot be applied again while its Apply has not
	// finished.
	t.Run("Repeated", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		plan := ft.finishedBuild(t, ft.version(t, foundation), normalPlan, 0)

		first, err := apply(ctx, ft.admin, foundation, plan.ID)
		require.NoError(t, err)
		_, err = apply(ctx, ft.admin, foundation, plan.ID)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Contains(t, sdkErr.Detail, first.ID.String())
		require.Len(t, applies(ctx, t, foundation), 1)
	})

	// Requests that arrive at once create one Apply between them.
	t.Run("AtOnce", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const requests = 8
		foundation := ft.foundation(t)
		plan := ft.finishedBuild(t, ft.version(t, foundation), normalPlan, 0)

		start := make(chan struct{})
		results := make(chan error, requests)
		for range requests {
			go func() {
				<-start
				_, err := apply(ctx, ft.admin, foundation, plan.ID)
				results <- err
			}()
		}
		close(start)

		created := 0
		for range requests {
			err := testutil.RequireReceive(ctx, t, results)
			if err == nil {
				created++
				continue
			}
			requireStatus(t, err, http.StatusConflict)
		}
		require.Equal(t, 1, created)
		require.Len(t, applies(ctx, t, foundation), 1)
	})

	// An Apply whose Plan removes every resource is held back as a Destroy
	// is, while workspaces depend on the foundation.
	t.Run("RemovesEveryResource", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		removesEveryResource := normalPlan
		removesEveryResource.PlanSummary = foundationPlanSummary(t, []string{"delete"}, []string{"delete"})
		foundation := ft.foundation(t)
		plan := ft.finishedBuild(t, ft.version(t, foundation), removesEveryResource, 0)
		ft.dependentWorkspace(ctx, t, foundation)

		_, err := apply(ctx, ft.applier, foundation, plan.ID)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, "Workspaces depend on this foundation.", sdkErr.Message)
		require.Contains(t, sdkErr.Detail, "an Apply whose Plan removes every resource")
		require.Empty(t, applies(ctx, t, foundation))

		// With the protection off the same request goes ahead.
		_, err = ft.db.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
			ID:                           foundation.ID,
			PreventDestroyWithWorkspaces: false,
			UpdatedAt:                    dbtime.Now(),
		})
		require.NoError(t, err)
		_, err = apply(ctx, ft.applier, foundation, plan.ID)
		require.NoError(t, err)
		require.Len(t, applies(ctx, t, foundation), 1)

		// A Plan that replaces a resource leaves it.
		keepsAResource := normalPlan
		keepsAResource.PlanSummary = foundationPlanSummary(t, []string{"delete"}, []string{"delete", "create"})
		protected := ft.foundation(t)
		protectedPlan := ft.finishedBuild(t, ft.version(t, protected), keepsAResource, 0)
		ft.dependentWorkspace(ctx, t, protected)
		_, err = apply(ctx, ft.applier, protected, protectedPlan.ID)
		require.NoError(t, err)
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		plan := ft.finishedBuild(t, ft.version(t, foundation), normalPlan, 0)

		// A caller who may plan the foundation may not apply it, and
		// neither may one who can only read it.
		_, err := apply(ctx, ft.planner, foundation, plan.ID)
		requireStatus(t, err, http.StatusForbidden)
		_, err = apply(ctx, ft.reader, foundation, plan.ID)
		requireStatus(t, err, http.StatusForbidden)
		// Neither is told what an Apply would be refused for.
		for _, client := range []*codersdk.ExperimentalClient{ft.planner, ft.reader} {
			_, err = apply(ctx, client, foundation, uuid.New())
			requireStatus(t, err, http.StatusForbidden)
		}
		// The permission is asked before the body is read.
		_, err = apply(ctx, ft.applier, foundation, uuid.Nil)
		requireStatus(t, err, http.StatusBadRequest)
		_, err = apply(ctx, ft.reader, foundation, uuid.Nil)
		requireStatus(t, err, http.StatusForbidden)
		// The others cannot see it.
		_, err = apply(ctx, ft.member, foundation, plan.ID)
		requireStatus(t, err, http.StatusNotFound)
		_, err = apply(ctx, ft.otherOrgAdmin, foundation, plan.ID)
		requireStatus(t, err, http.StatusNotFound)

		require.Empty(t, applies(ctx, t, foundation))
	})
}

func TestPostFoundationDestroy(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	destroyMode := database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true}
	destroy := func(ctx context.Context, client *codersdk.ExperimentalClient, foundation database.Foundation, planBuildID uuid.UUID) (codersdk.FoundationBuild, error) {
		return client.CreateFoundationDestroy(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationDestroyRequest{PlanBuildID: planBuildID})
	}
	applied := ft.appliedFoundation
	// destroys returns the foundation's stored Destroys.
	destroys := func(ctx context.Context, t *testing.T, foundation database.Foundation) []database.FoundationBuild {
		var found []database.FoundationBuild
		for _, build := range ft.builds(ctx, t, foundation) {
			if build.Action == database.FoundationBuildActionDestroy {
				found = append(found, build)
			}
		}
		return found
	}

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, destroyPlan, _ := applied(t)
		// A caller who can read and apply the foundation, and nothing else.
		build, err := destroy(ctx, ft.applier, foundation, destroyPlan.ID)
		require.NoError(t, err)
		me, err := ft.applier.User(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, me.ID, build.InitiatorID)
		require.Equal(t, codersdk.FoundationBuildActionDestroy, build.Action)
		require.Empty(t, build.PlanMode)
		require.Equal(t, &destroyPlan.ID, build.PlanBuildID)
		require.Equal(t, destroyPlan.FoundationVersionID, build.FoundationVersionID)
		require.Equal(t, codersdk.ProvisionerJobPending, build.Job.Status)
		require.Equal(t, ft.planJobTags(ctx, t, destroyPlan), build.Job.Tags)

		stored := destroys(ctx, t, foundation)
		require.Len(t, stored, 1)
		require.Equal(t, build.ID, stored[0].ID)
		require.Equal(t, uuid.NullUUID{UUID: destroyPlan.ID, Valid: true}, stored[0].PlanBuildID)

		// A second Destroy is refused while the first has not finished.
		_, err = destroy(ctx, ft.applier, foundation, destroyPlan.ID)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Contains(t, sdkErr.Detail, build.ID.String())
		require.Len(t, destroys(ctx, t, foundation), 1)
	})

	t.Run("NormalPlan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, _, normalPlan := applied(t)
		_, err := destroy(ctx, ft.admin, foundation, normalPlan.ID)
		sdkErr := requireStatus(t, err, http.StatusBadRequest)
		require.Len(t, sdkErr.Validations, 1)
		require.Equal(t, "plan_build_id", sdkErr.Validations[0].Field)

		// The destroy Plan of a foundation of another organization answers
		// as an ID that names no build.
		otherOrgFoundation := dbgen.Foundation(t, ft.db, database.Foundation{OrganizationID: ft.otherOrgID, CreatedBy: ft.userID})
		otherOrgPlan := ft.finishedBuild(t, ft.version(t, otherOrgFoundation), database.FoundationBuildTable{
			Action:   database.FoundationBuildActionPlan,
			PlanMode: destroyMode,
		}, 0)
		for _, planBuildID := range []uuid.UUID{otherOrgPlan.ID, uuid.New()} {
			_, err := destroy(ctx, ft.admin, foundation, planBuildID)
			sdkErr := requireStatus(t, err, http.StatusNotFound)
			require.Equal(t, "The Plan does not exist.", sdkErr.Message)
		}
		require.Empty(t, destroys(ctx, t, foundation))
		require.Empty(t, destroys(ctx, t, otherOrgFoundation))
	})

	t.Run("DependentWorkspaces", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, destroyPlan, _ := applied(t)
		ft.dependentWorkspace(ctx, t, foundation)

		_, err := destroy(ctx, ft.admin, foundation, destroyPlan.ID)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Contains(t, sdkErr.Detail, "prevent_destroy_with_workspaces")
		require.Empty(t, destroys(ctx, t, foundation))

		// With the protection off the same request goes ahead.
		_, err = ft.db.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
			ID:                           foundation.ID,
			PreventDestroyWithWorkspaces: false,
			UpdatedAt:                    dbtime.Now(),
		})
		require.NoError(t, err)
		_, err = destroy(ctx, ft.admin, foundation, destroyPlan.ID)
		require.NoError(t, err)
		require.Len(t, destroys(ctx, t, foundation), 1)

		// The protection does not hold an Apply back.
		protected, _, protectedNormalPlan := applied(t)
		ft.dependentWorkspace(ctx, t, protected)
		_, err = ft.admin.CreateFoundationApply(ctx, ft.orgID, protected.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: protectedNormalPlan.ID})
		require.NoError(t, err)
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, destroyPlan, _ := applied(t)
		_, err := destroy(ctx, ft.planner, foundation, destroyPlan.ID)
		requireStatus(t, err, http.StatusForbidden)
		_, err = destroy(ctx, ft.reader, foundation, destroyPlan.ID)
		requireStatus(t, err, http.StatusForbidden)
		// Neither is told what a Destroy would be refused for.
		for _, client := range []*codersdk.ExperimentalClient{ft.planner, ft.reader} {
			_, err = destroy(ctx, client, foundation, uuid.New())
			requireStatus(t, err, http.StatusForbidden)
		}
		// The permission is asked before the body is read.
		_, err = destroy(ctx, ft.applier, foundation, uuid.Nil)
		requireStatus(t, err, http.StatusBadRequest)
		_, err = destroy(ctx, ft.reader, foundation, uuid.Nil)
		requireStatus(t, err, http.StatusForbidden)
		_, err = destroy(ctx, ft.member, foundation, destroyPlan.ID)
		requireStatus(t, err, http.StatusNotFound)
		_, err = destroy(ctx, ft.otherOrgAdmin, foundation, destroyPlan.ID)
		requireStatus(t, err, http.StatusNotFound)

		require.Empty(t, destroys(ctx, t, foundation))
	})
}

func TestFoundationBuilds(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		first := ft.version(t, foundation)
		second := ft.version(t, foundation)
		// A Plan that succeeded with a summary, the Apply that ran it and
		// holds state, and a Plan of the second version that waits for a
		// provisioner.
		plan := ft.finishedBuild(t, first, database.FoundationBuildTable{
			Action:   database.FoundationBuildActionPlan,
			PlanDiff: sql.NullString{String: "  + resource", Valid: true},
			PlanSummary: pqtype.NullRawMessage{Valid: true, RawMessage: json.RawMessage(`{
				"resource_changes": [{"address": "null_resource.a", "actions": ["create"]}, {"address": "null_resource.b", "actions": ["delete", "create"]}],
				"output_changes": [{"name": "vpc_id", "actions": ["create"], "after_unknown": true}, {"name": "token", "actions": ["update"], "sensitive": true}]
			}`)},
		}, 0)
		applied := ft.finishedBuild(t, first, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			PlanBuildID:      uuid.NullUUID{UUID: plan.ID, Valid: true},
			ProvisionerState: foundationStateFile,
			Outputs:          []byte(`{"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"}}`),
		}, 2)
		// A provisioner's heartbeat moves the job's updated_at on from the
		// time the job started.
		require.NoError(t, ft.db.UpdateProvisionerJobByID(ctx, database.UpdateProvisionerJobByIDParams{
			ID:        applied.JobID,
			UpdatedAt: foundationJobBase.Add(150 * time.Second),
		}))
		queued := ft.build(t, second, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			PlanMode:          database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true},
			InputStateBuildID: uuid.NullUUID{UUID: applied.ID, Valid: true},
		}, database.ProvisionerJob{})
		// Builds of another foundation are not listed.
		other := ft.foundation(t)
		ft.finishedBuild(t, ft.version(t, other), database.FoundationBuildTable{}, 0)

		// A caller who can only read the foundation gets the list.
		builds, err := ft.reader.FoundationBuilds(ctx, ft.orgID, foundation.Name, codersdk.Pagination{})
		require.NoError(t, err)
		require.Len(t, builds, 3)

		// Newest first.
		got := builds[0]
		require.Equal(t, queued.ID, got.ID)
		require.EqualValues(t, 3, got.BuildNumber)
		require.Equal(t, codersdk.FoundationBuildActionPlan, got.Action)
		require.Equal(t, codersdk.FoundationPlanModeDestroy, got.PlanMode)
		require.Equal(t, second.ID, got.FoundationVersionID)
		require.Equal(t, second.Name, got.FoundationVersionName)
		require.Equal(t, &applied.ID, got.InputStateBuildID)
		require.Equal(t, codersdk.ProvisionerJobPending, got.Job.Status)
		require.Nil(t, got.LastHeartbeatAt)
		require.Nil(t, got.PlanSummary)
		require.False(t, got.HasState)

		got = builds[1]
		require.Equal(t, applied.ID, got.ID)
		require.Equal(t, codersdk.FoundationBuildActionApply, got.Action)
		require.Empty(t, got.PlanMode)
		require.Equal(t, &plan.ID, got.PlanBuildID)
		require.Equal(t, first.Name, got.FoundationVersionName)
		require.Equal(t, codersdk.ProvisionerJobSucceeded, got.Job.Status)
		require.True(t, got.HasState)
		appliedJob, err := ft.db.GetProvisionerJobByID(ctx, applied.JobID)
		require.NoError(t, err)
		require.NotNil(t, got.LastHeartbeatAt)
		require.False(t, appliedJob.UpdatedAt.Equal(appliedJob.StartedAt.Time))
		require.True(t, appliedJob.UpdatedAt.Equal(*got.LastHeartbeatAt), "the job was last updated at %s, got %s", appliedJob.UpdatedAt, got.LastHeartbeatAt)
		require.Nil(t, got.PlanSummary)

		got = builds[2]
		require.Equal(t, plan.ID, got.ID)
		require.EqualValues(t, 1, got.BuildNumber)
		require.Equal(t, codersdk.FoundationPlanModeNormal, got.PlanMode)
		require.Nil(t, got.PlanBuildID)
		require.Nil(t, got.InputStateBuildID)
		require.False(t, got.HasState)
		require.Equal(t, &codersdk.FoundationPlanSummary{
			ResourceChanges: []codersdk.FoundationResourceChange{
				{Address: "null_resource.a", Actions: []string{"create"}},
				{Address: "null_resource.b", Actions: []string{"delete", "create"}},
			},
			OutputChanges: []codersdk.FoundationOutputChange{
				{Name: "vpc_id", Actions: []string{"create"}, AfterUnknown: true},
				{Name: "token", Actions: []string{"update"}, Sensitive: true},
			},
		}, got.PlanSummary)
		// The list holds nothing that only a single build carries.
		for _, build := range builds {
			require.Empty(t, build.PlanDiff)
			require.Nil(t, build.PlanReview)
			require.Empty(t, build.Outputs)
		}
	})

	// The job of a build that waits carries its place in the queue.
	t.Run("QueuePosition", func(t *testing.T) {
		t.Parallel()

		// A deployment of its own: the queue is the organization's.
		ft := newFoundationsTest(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		dbgen.ProvisionerDaemon(t, ft.db, database.ProvisionerDaemon{
			OrganizationID: ft.orgID,
			Provisioners:   []database.ProvisionerType{database.ProvisionerTypeTerraform},
			JobTypes:       []database.ProvisionerJobType{database.ProvisionerJobTypeFoundationBuild},
			Tags:           database.StringMap{provisionersdk.TagScope: provisionersdk.ScopeOrganization, provisionersdk.TagOwner: ""},
		})
		foundation := ft.foundation(t)
		ft.version(t, foundation)
		for range 2 {
			_, err := ft.admin.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
			require.NoError(t, err)
		}

		builds, err := ft.reader.FoundationBuilds(ctx, ft.orgID, foundation.Name, codersdk.Pagination{})
		require.NoError(t, err)
		require.Len(t, builds, 2)
		require.EqualValues(t, 2, builds[0].Job.QueuePosition)
		require.EqualValues(t, 2, builds[0].Job.QueueSize)
		require.EqualValues(t, 1, builds[1].Job.QueuePosition)
		require.EqualValues(t, 2, builds[1].Job.QueueSize)

		build, err := ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, "2")
		require.NoError(t, err)
		require.EqualValues(t, 2, build.Job.QueuePosition)
		require.EqualValues(t, 2, build.Job.QueueSize)
	})

	t.Run("NoBuilds", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		builds, err := ft.admin.FoundationBuilds(ctx, ft.orgID, foundation.ID.String(), codersdk.Pagination{})
		require.NoError(t, err)
		require.NotNil(t, builds)
		require.Empty(t, builds)
	})

	t.Run("Pages", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		stored := make([]database.FoundationBuild, 5)
		for i := range stored {
			stored[i] = ft.finishedBuild(t, version, database.FoundationBuildTable{}, i)
		}
		other := ft.foundation(t)
		otherBuild := ft.finishedBuild(t, ft.version(t, other), database.FoundationBuildTable{}, 0)

		numbers := func(pagination codersdk.Pagination) []int32 {
			builds, err := ft.admin.FoundationBuilds(ctx, ft.orgID, foundation.Name, pagination)
			require.NoError(t, err)
			got := make([]int32, 0, len(builds))
			for _, build := range builds {
				got = append(got, build.BuildNumber)
			}
			return got
		}
		require.Equal(t, []int32{5, 4, 3, 2, 1}, numbers(codersdk.Pagination{}))
		require.Equal(t, []int32{5, 4}, numbers(codersdk.Pagination{Limit: 2}))
		require.Equal(t, []int32{4, 3}, numbers(codersdk.Pagination{Limit: 2, Offset: 1}))
		// The page after build 4 starts at build 3.
		require.Equal(t, []int32{3, 2}, numbers(codersdk.Pagination{AfterID: stored[3].ID, Limit: 2}))

		// A cursor has to be a build of this foundation.
		for _, afterID := range []uuid.UUID{otherBuild.ID, uuid.New()} {
			_, err := ft.admin.FoundationBuilds(ctx, ft.orgID, foundation.Name, codersdk.Pagination{AfterID: afterID})
			requireStatus(t, err, http.StatusBadRequest)
		}
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.finishedBuild(t, ft.version(t, foundation), database.FoundationBuildTable{}, 0)

		_, err := ft.member.FoundationBuilds(ctx, ft.orgID, foundation.Name, codersdk.Pagination{})
		requireStatus(t, err, http.StatusNotFound)
		_, err = ft.otherOrgAdmin.FoundationBuilds(ctx, ft.orgID, foundation.Name, codersdk.Pagination{})
		requireStatus(t, err, http.StatusNotFound)
	})
}

func TestFoundationBuild(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	destroyMode := database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true}
	// review returns the review of a Plan, as a caller who can only read
	// the foundation gets it.
	review := func(ctx context.Context, t *testing.T, foundation database.Foundation, plan database.FoundationBuild) codersdk.FoundationPlanReview {
		t.Helper()
		build, err := ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, plan.ID.String())
		require.NoError(t, err)
		require.NotNil(t, build.PlanReview)
		return *build.PlanReview
	}
	// applied returns a foundation whose state is on an Apply that finished,
	// and its version.
	applied := func(t *testing.T) (database.Foundation, database.FoundationVersion, database.FoundationBuild) {
		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		stateBuild := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
		}, 0)
		return foundation, version, stateBuild
	}

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		const diff = "  # null_resource.a will be created\n  + resource \"null_resource\" \"a\" {}\n"
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:      database.FoundationBuildActionPlan,
			PlanDiff:    sql.NullString{String: diff, Valid: true},
			PlanSummary: pqtype.NullRawMessage{Valid: true, RawMessage: json.RawMessage(`{"resource_changes": [{"address": "null_resource.a", "actions": ["create"]}], "output_changes": []}`)},
		}, 0)
		template := ft.dependentWorkspace(ctx, t, foundation)

		// A caller who can only read the foundation gets the build, by its
		// number and by its ID.
		for _, name := range []string{"1", plan.ID.String()} {
			got, err := ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, name)
			require.NoError(t, err)
			require.Equal(t, plan.ID, got.ID)
			require.Equal(t, codersdk.FoundationBuildActionPlan, got.Action)
			require.Equal(t, codersdk.FoundationPlanModeNormal, got.PlanMode)
			require.Equal(t, version.Name, got.FoundationVersionName)
			require.Equal(t, codersdk.ProvisionerJobSucceeded, got.Job.Status)
			require.Equal(t, &codersdk.FoundationPlanSummary{
				ResourceChanges: []codersdk.FoundationResourceChange{{Address: "null_resource.a", Actions: []string{"create"}}},
				OutputChanges:   []codersdk.FoundationOutputChange{},
			}, got.PlanSummary)
			require.Equal(t, diff, got.PlanDiff)
			require.Equal(t, &codersdk.FoundationPlanReview{
				CanApply: true,
				Templates: []codersdk.FoundationTemplate{{
					ID:                  template.ID,
					Name:                template.Name,
					Attached:            true,
					DependentWorkspaces: 1,
				}},
			}, got.PlanReview)
			require.Empty(t, got.Outputs)
		}

		// The review lists the template although the caller cannot read it.
		_, err := ft.admin.Template(ctx, template.ID)
		require.NoError(t, err)
		_, err = ft.reader.Template(ctx, template.ID)
		requireStatus(t, err, http.StatusNotFound)
	})

	t.Run("PlanNotSucceeded", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		// A Plan that failed after Terraform wrote its plan keeps the diff.
		failed := ft.build(t, version, database.FoundationBuildTable{
			Action:   database.FoundationBuildActionPlan,
			PlanDiff: sql.NullString{String: "  + resource", Valid: true},
		}, failedFoundationJob(0))
		queued := ft.build(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, database.ProvisionerJob{})

		got, err := ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, failed.ID.String())
		require.NoError(t, err)
		require.Equal(t, codersdk.ProvisionerJobFailed, got.Job.Status)
		require.Equal(t, "  + resource", got.PlanDiff)
		require.Nil(t, got.PlanReview)

		got, err = ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, queued.ID.String())
		require.NoError(t, err)
		require.Equal(t, codersdk.ProvisionerJobPending, got.Job.Status)
		require.Empty(t, got.PlanDiff)
		require.Nil(t, got.PlanReview)
	})

	// A Plan whose plan file is no longer stored needs a new Plan.
	t.Run("PlanFileMissing", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		plan := ft.finishedBuild(t, ft.version(t, foundation), database.FoundationBuildTable{
			Action:   database.FoundationBuildActionPlan,
			PlanFile: []byte{},
		}, 0)
		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:      false,
			BlockedReason: codersdk.FoundationPlanBlockedReasonStale,
			Templates:     []codersdk.FoundationTemplate{},
		}, review(ctx, t, foundation, plan))
	})

	t.Run("PlanStale", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 0)
		second := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 0)
		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:  true,
			Templates: []codersdk.FoundationTemplate{},
		}, review(ctx, t, foundation, second))

		// The Apply of the first Plan wrote state that the second did not
		// read.
		ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			PlanBuildID:      uuid.NullUUID{UUID: plan.ID, Valid: true},
			ProvisionerState: foundationStateFile,
		}, 2)
		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:      false,
			BlockedReason: codersdk.FoundationPlanBlockedReasonStale,
			Templates:     []codersdk.FoundationTemplate{},
		}, review(ctx, t, foundation, second))
	})

	// The newest Apply succeeded and holds no state. A Plan that started
	// after it needs a new Plan, of a pushed state.
	t.Run("PlanWhileStateNotStored", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, 0)
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 2)
		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:      false,
			BlockedReason: codersdk.FoundationPlanBlockedReasonStale,
			Templates:     []codersdk.FoundationTemplate{},
		}, review(ctx, t, foundation, plan))
	})

	t.Run("PlanWhileBuildInProgress", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 0)
		second := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 0)
		ft.build(t, version, database.FoundationBuildTable{
			Action:      database.FoundationBuildActionApply,
			PlanBuildID: uuid.NullUUID{UUID: plan.ID, Valid: true},
		}, runningFoundationJob(2))

		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:      false,
			BlockedReason: codersdk.FoundationPlanBlockedReasonBuildInProgress,
			Templates:     []codersdk.FoundationTemplate{},
		}, review(ctx, t, foundation, second))
	})

	t.Run("DestroyPlanWithDependentWorkspaces", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, version, stateBuild := applied(t)
		readState := uuid.NullUUID{UUID: stateBuild.ID, Valid: true}
		destroyPlan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			PlanMode:          destroyMode,
			InputStateBuildID: readState,
		}, 2)
		normalPlan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			InputStateBuildID: readState,
		}, 2)
		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:  true,
			Templates: []codersdk.FoundationTemplate{},
		}, review(ctx, t, foundation, destroyPlan))

		template := ft.dependentWorkspace(ctx, t, foundation)
		templates := []codersdk.FoundationTemplate{{
			ID:                  template.ID,
			Name:                template.Name,
			Attached:            true,
			DependentWorkspaces: 1,
		}}
		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:      false,
			BlockedReason: codersdk.FoundationPlanBlockedReasonDestroyProtection,
			Templates:     templates,
		}, review(ctx, t, foundation, destroyPlan))
		// The protection does not block a normal Plan.
		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:  true,
			Templates: templates,
		}, review(ctx, t, foundation, normalPlan))

		// With the protection off the destroy Plan can be run.
		_, err := ft.db.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
			ID:                           foundation.ID,
			PreventDestroyWithWorkspaces: false,
			UpdatedAt:                    dbtime.Now(),
		})
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationPlanReview{
			CanApply:  true,
			Templates: templates,
		}, review(ctx, t, foundation, destroyPlan))
	})

	// A normal Plan that removes every resource is reviewed as a destroy
	// Plan is.
	t.Run("PlanThatRemovesEveryResourceWithDependentWorkspaces", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, version, stateBuild := applied(t)
		readState := uuid.NullUUID{UUID: stateBuild.ID, Valid: true}
		removesEveryResource := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			InputStateBuildID: readState,
			PlanSummary:       foundationPlanSummary(t, []string{"delete"}),
		}, 2)
		keepsAResource := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			InputStateBuildID: readState,
			PlanSummary:       foundationPlanSummary(t, []string{"delete"}, []string{"no-op"}),
		}, 2)
		require.True(t, review(ctx, t, foundation, removesEveryResource).CanApply)

		ft.dependentWorkspace(ctx, t, foundation)
		blocked := review(ctx, t, foundation, removesEveryResource)
		require.False(t, blocked.CanApply)
		require.Equal(t, codersdk.FoundationPlanBlockedReasonDestroyProtection, blocked.BlockedReason)
		require.True(t, review(ctx, t, foundation, keepsAResource).CanApply)

		_, err := ft.db.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
			ID:                           foundation.ID,
			PreventDestroyWithWorkspaces: false,
			UpdatedAt:                    dbtime.Now(),
		})
		require.NoError(t, err)
		require.True(t, review(ctx, t, foundation, removesEveryResource).CanApply)
	})

	// The review carries each count of each template, also of one that is
	// no longer attached.
	t.Run("PlanTemplates", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, version, stateBuild := applied(t)
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			InputStateBuildID: uuid.NullUUID{UUID: stateBuild.ID, Valid: true},
		}, 2)

		// An attached template with one running and two stopped workspaces.
		attached := ft.dependentWorkspace(ctx, t, foundation)
		attachedVersion := dbgen.TemplateVersion(t, ft.db, database.TemplateVersion{
			OrganizationID: ft.orgID,
			TemplateID:     uuid.NullUUID{UUID: attached.ID, Valid: true},
			CreatedBy:      ft.userID,
		})
		ft.workspaceWithBuild(ctx, t, attached, attachedVersion.ID, database.WorkspaceTransitionStart, succeededFoundationJob(4), uuid.Nil)
		ft.workspaceWithBuild(ctx, t, attached, attachedVersion.ID, database.WorkspaceTransitionStop, succeededFoundationJob(4), uuid.Nil)
		ft.workspaceWithBuild(ctx, t, attached, attachedVersion.ID, database.WorkspaceTransitionStop, succeededFoundationJob(4), uuid.Nil)
		// A template that is not attached, with a workspace whose queued
		// start runs with the outputs of the foundation's Apply.
		detached := dbgen.Template(t, ft.db, database.Template{OrganizationID: ft.orgID, CreatedBy: ft.userID})
		detachedVersion := dbgen.TemplateVersion(t, ft.db, database.TemplateVersion{
			OrganizationID: ft.orgID,
			TemplateID:     uuid.NullUUID{UUID: detached.ID, Valid: true},
			CreatedBy:      ft.userID,
		})
		ft.workspaceWithBuild(ctx, t, detached, detachedVersion.ID, database.WorkspaceTransitionStart, database.ProvisionerJob{}, stateBuild.ID)

		got := review(ctx, t, foundation, plan)
		require.True(t, got.CanApply)
		byID := make(map[uuid.UUID]codersdk.FoundationTemplate, len(got.Templates))
		for _, template := range got.Templates {
			byID[template.ID] = template
		}
		require.Equal(t, map[uuid.UUID]codersdk.FoundationTemplate{
			attached.ID: {
				ID:       attached.ID,
				Name:     attached.Name,
				Attached: true,
				// dependentWorkspace gave the template a workspace with no
				// build.
				DependentWorkspaces: 4,
				RunningWorkspaces:   1,
				StoppedWorkspaces:   2,
			},
			detached.ID: {
				ID:                  detached.ID,
				Name:                detached.Name,
				DependentWorkspaces: 1,
				ActiveBuilds:        1,
			},
		}, byID)
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, version, stateBuild := applied(t)
		destroyPlan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			PlanMode:          destroyMode,
			PlanDiff:          sql.NullString{String: "  - resource", Valid: true},
			InputStateBuildID: uuid.NullUUID{UUID: stateBuild.ID, Valid: true},
		}, 2)
		destroyed := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionDestroy,
			PlanBuildID:      uuid.NullUUID{UUID: destroyPlan.ID, Valid: true},
			ProvisionerState: foundationStateFile,
		}, 4)

		got, err := ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, destroyed.ID.String())
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationBuildActionDestroy, got.Action)
		require.Equal(t, codersdk.ProvisionerJobSucceeded, got.Job.Status)
		require.Equal(t, &destroyPlan.ID, got.PlanBuildID)
		require.True(t, got.HasState)
		require.Empty(t, got.PlanMode)
		require.Empty(t, got.PlanDiff)
		require.Nil(t, got.PlanReview)
		require.Empty(t, got.Outputs)
	})

	t.Run("Apply", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		outputs := []byte(`{
			"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"},
			"token": {"type": "string", "sensitive": true, "value": "hunter2"},
			"subnets": {"type": ["list", "string"], "sensitive": false, "value": ["a", "b"]}
		}`)
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:   database.FoundationBuildActionPlan,
			PlanDiff: sql.NullString{String: "  + resource", Valid: true},
		}, 0)
		failed := ft.build(t, version, database.FoundationBuildTable{
			Action:      database.FoundationBuildActionApply,
			PlanBuildID: uuid.NullUUID{UUID: plan.ID, Valid: true},
			Outputs:     outputs,
		}, failedFoundationJob(2))
		succeeded := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			PlanBuildID:      uuid.NullUUID{UUID: plan.ID, Valid: true},
			ProvisionerState: foundationStateFile,
			Outputs:          outputs,
		}, 4)

		// The outputs are ordered by name, and the value of a sensitive one
		// is left out.
		got, err := ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, succeeded.ID.String())
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationBuildActionApply, got.Action)
		require.Equal(t, &plan.ID, got.PlanBuildID)
		require.True(t, got.HasState)
		require.Len(t, got.Outputs, 3)
		require.Equal(t, "subnets", got.Outputs[0].Name)
		require.False(t, got.Outputs[0].Sensitive)
		require.JSONEq(t, `["list", "string"]`, string(got.Outputs[0].Type))
		require.JSONEq(t, `["a", "b"]`, string(got.Outputs[0].Value))
		require.Equal(t, "token", got.Outputs[1].Name)
		require.True(t, got.Outputs[1].Sensitive)
		require.JSONEq(t, `"string"`, string(got.Outputs[1].Type))
		require.Empty(t, got.Outputs[1].Value)
		require.Equal(t, "vpc_id", got.Outputs[2].Name)
		require.JSONEq(t, `"vpc-1"`, string(got.Outputs[2].Value))
		// An Apply carries nothing of its Plan.
		require.Empty(t, got.PlanDiff)
		require.Nil(t, got.PlanReview)

		// An Apply that failed shows no outputs.
		got, err = ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, failed.ID.String())
		require.NoError(t, err)
		require.Equal(t, codersdk.ProvisionerJobFailed, got.Job.Status)
		require.Empty(t, got.Outputs)
	})

	t.Run("NotFound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		build := ft.finishedBuild(t, ft.version(t, foundation), database.FoundationBuildTable{}, 0)
		other := ft.foundation(t)
		otherBuild := ft.finishedBuild(t, ft.version(t, other), database.FoundationBuildTable{}, 0)

		// A caller who cannot read the foundation.
		_, err := ft.member.FoundationBuild(ctx, ft.orgID, foundation.Name, build.ID.String())
		requireStatus(t, err, http.StatusNotFound)
		_, err = ft.otherOrgAdmin.FoundationBuild(ctx, ft.orgID, foundation.Name, build.ID.String())
		requireStatus(t, err, http.StatusNotFound)

		// A build of another foundation, and a build number that is not
		// taken.
		_, err = ft.admin.FoundationBuild(ctx, ft.orgID, foundation.Name, otherBuild.ID.String())
		requireStatus(t, err, http.StatusNotFound)
		_, err = ft.admin.FoundationBuild(ctx, ft.orgID, foundation.Name, "2")
		requireStatus(t, err, http.StatusNotFound)
		_, err = ft.admin.FoundationBuild(ctx, ft.orgID, foundation.Name, "latest")
		requireStatus(t, err, http.StatusBadRequest)
	})
}

func TestFoundationBuildLogs(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	// logged returns a foundation whose first build finished and logged the
	// given lines. A second build logged a line of its own.
	logged := func(t *testing.T, lines ...string) (database.Foundation, []database.ProvisionerJobLog) {
		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		build := ft.finishedBuild(t, version, database.FoundationBuildTable{}, 0)
		logs := make([]database.ProvisionerJobLog, 0, len(lines))
		for _, line := range lines {
			logs = append(logs, dbgen.ProvisionerJobLog(t, ft.db, database.ProvisionerJobLog{JobID: build.JobID, Stage: "Planning", Output: line}))
		}
		other := ft.finishedBuild(t, version, database.FoundationBuildTable{}, 2)
		dbgen.ProvisionerJobLog(t, ft.db, database.ProvisionerJobLog{JobID: other.JobID, Output: "of the second build"})
		return foundation, logs
	}
	// outputs reads a stream of logs to its end.
	outputs := func(ctx context.Context, t *testing.T, logs <-chan codersdk.ProvisionerJobLog) []string {
		t.Helper()
		var got []string
		for {
			select {
			case log, ok := <-logs:
				if !ok {
					return got
				}
				got = append(got, log.Output)
			case <-ctx.Done():
				require.FailNow(t, "the stream of logs did not end")
			}
		}
	}

	t.Run("Follow", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, seeded := logged(t, "first", "second", "third")
		// A caller who can only read the foundation follows the logs of a
		// build that finished to their end.
		logs, closer, err := ft.reader.FoundationBuildLogsAfter(ctx, ft.orgID, foundation.Name, "1", 0)
		require.NoError(t, err)
		defer closer.Close()
		require.Equal(t, []string{"first", "second", "third"}, outputs(ctx, t, logs))

		// Only the logs after the given one.
		logs, closer, err = ft.reader.FoundationBuildLogsAfter(ctx, ft.orgID, foundation.ID.String(), "1", seeded[0].ID)
		require.NoError(t, err)
		defer closer.Close()
		require.Equal(t, []string{"second", "third"}, outputs(ctx, t, logs))
	})

	t.Run("NotFollowed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, seeded := logged(t, "first", "second")
		res, err := ft.reader.Request(ctx, http.MethodGet, fmt.Sprintf("/api/experimental/organizations/%s/foundations/%s/builds/1/logs", ft.orgID, foundation.Name), nil)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		var logs []codersdk.ProvisionerJobLog
		require.NoError(t, json.NewDecoder(res.Body).Decode(&logs))
		require.Len(t, logs, 2)
		require.Equal(t, seeded[0].ID, logs[0].ID)
		require.Equal(t, "first", logs[0].Output)
		require.Equal(t, "Planning", logs[0].Stage)
		require.Equal(t, "second", logs[1].Output)
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, _ := logged(t, "first")
		other := ft.foundation(t)
		for _, client := range []*codersdk.ExperimentalClient{ft.member, ft.otherOrgAdmin} {
			_, _, err := client.FoundationBuildLogsAfter(ctx, ft.orgID, foundation.Name, "1", 0)
			requireStatus(t, err, http.StatusNotFound)
		}
		// A foundation with no such build.
		_, _, err := ft.reader.FoundationBuildLogsAfter(ctx, ft.orgID, other.Name, "1", 0)
		requireStatus(t, err, http.StatusNotFound)
	})
}

func TestPatchFoundationBuildCancel(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	cancel := func(ctx context.Context, client *codersdk.ExperimentalClient, foundation database.Foundation, build string, force bool) (codersdk.Response, error) {
		return client.CancelFoundationBuild(ctx, ft.orgID, foundation.Name, build, codersdk.CancelFoundationBuildOptions{Force: force})
	}
	// built returns a foundation whose build 1 has the given action and job.
	built := func(t *testing.T, action database.FoundationBuildAction, job database.ProvisionerJob) (database.Foundation, database.FoundationBuild) {
		foundation := ft.foundation(t)
		return foundation, ft.build(t, ft.version(t, foundation), database.FoundationBuildTable{Action: action}, job)
	}
	queued := database.ProvisionerJob{}
	job := func(ctx context.Context, t *testing.T, build database.FoundationBuild) database.ProvisionerJob {
		t.Helper()
		stored, err := ft.db.GetProvisionerJobByID(ctx, build.JobID)
		require.NoError(t, err)
		return stored
	}
	// requireNotAudited requires that no audit entry names the build.
	requireNotAudited := func(t *testing.T, build database.FoundationBuild) {
		t.Helper()
		for _, entry := range ft.auditor.AuditLogs() {
			require.NotEqual(t, build.ID, entry.ResourceID)
		}
	}
	// notified returns the users told that the build failed. Each message
	// names the status canceled.
	notified := func(t *testing.T, build database.FoundationBuild) []uuid.UUID {
		t.Helper()
		var users []uuid.UUID
		for _, notification := range ft.notifications.Sent(notificationstest.WithTemplateID(notifications.TemplateFoundationBuildFailed)) {
			if !slices.Contains(notification.Targets, build.ID) {
				continue
			}
			require.Equal(t, "canceled", notification.Labels["status"])
			users = append(users, notification.UserID)
		}
		return users
	}
	// The recipients of the builds: the initiator and the organization's
	// template admin.
	recipients := []uuid.UUID{ft.userID, ft.adminID}

	// No provisioner holds the job, so the cancel completes it, and a
	// follower of the build's logs reaches their end.
	t.Run("QueuedPlan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, plan := built(t, database.FoundationBuildActionPlan, queued)
		logs, closer, err := ft.reader.FoundationBuildLogsAfter(ctx, ft.orgID, foundation.Name, "1", 0)
		require.NoError(t, err)
		defer closer.Close()

		// A caller who can read and update the foundation, and nothing else.
		response, err := cancel(ctx, ft.planner, foundation, "1", false)
		require.NoError(t, err)
		require.Equal(t, codersdk.Response{Message: "The build was canceled."}, response)
		stored := job(ctx, t, plan)
		require.Equal(t, database.ProvisionerJobStatusCanceled, stored.JobStatus)
		require.False(t, stored.ErrorCode.Valid)
		select {
		case log, open := <-logs:
			require.False(t, open, "got the log %q", log.Output)
		case <-ctx.Done():
			require.FailNow(t, "the stream of logs did not end")
		}
		requireNotAudited(t, plan)
	})

	// A Plan is canceled with update, and an Apply with apply.
	t.Run("Callers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		plan := ft.build(t, version, database.FoundationBuildTable{}, queued)
		apply := ft.build(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, queued)

		for _, client := range []*codersdk.ExperimentalClient{ft.member, ft.otherOrgAdmin} {
			for _, build := range []string{"1", "2"} {
				_, err := cancel(ctx, client, foundation, build, false)
				requireStatus(t, err, http.StatusNotFound)
			}
		}
		for _, refused := range []struct {
			client *codersdk.ExperimentalClient
			build  string
		}{
			{ft.reader, "1"},
			{ft.reader, "2"},
			{ft.applier, "1"},
			{ft.planner, "2"},
		} {
			for _, force := range []bool{false, true} {
				_, err := cancel(ctx, refused.client, foundation, refused.build, force)
				requireStatus(t, err, http.StatusForbidden)
			}
		}
		require.Equal(t, database.ProvisionerJobStatusPending, job(ctx, t, plan).JobStatus)
		require.Equal(t, database.ProvisionerJobStatusPending, job(ctx, t, apply).JobStatus)

		_, err := cancel(ctx, ft.planner, foundation, "1", false)
		require.NoError(t, err)
		_, err = cancel(ctx, ft.applier, foundation, "2", false)
		require.NoError(t, err)
		require.Equal(t, database.ProvisionerJobStatusCanceled, job(ctx, t, plan).JobStatus)
		require.Equal(t, database.ProvisionerJobStatusCanceled, job(ctx, t, apply).JobStatus)
		require.Empty(t, notified(t, apply))
	})

	// The Destroy withdrew the outputs when it was created. After its
	// cancel the foundation reads as before it.
	t.Run("QueuedDestroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		applied := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
			Outputs:          []byte(`{"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"}}`),
		}, 0)
		destroyPlan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			PlanMode:          database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true},
			InputStateBuildID: uuid.NullUUID{UUID: applied.ID, Valid: true},
		}, 2)
		before, err := ft.reader.Foundation(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationStatusApplied, before.Status)
		require.Len(t, before.Outputs, 1)

		destroy, err := ft.applier.CreateFoundationDestroy(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationDestroyRequest{PlanBuildID: destroyPlan.ID})
		require.NoError(t, err)
		waiting, err := ft.reader.Foundation(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Empty(t, waiting.Outputs)

		// The build is named by its ID.
		_, err = cancel(ctx, ft.applier, foundation, destroy.ID.String(), false)
		require.NoError(t, err)
		after, err := ft.reader.Foundation(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, before.Status, after.Status)
		require.Equal(t, before.AppliedBuildID, after.AppliedBuildID)
		require.Nil(t, after.InProgressBuildID)
		require.Equal(t, before.Outputs, after.Outputs)
	})

	// A provisioner holds the job. The build ends when the provisioner
	// returns, or with a forced cancel.
	t.Run("Running", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, apply := built(t, database.FoundationBuildActionApply, runningFoundationJob(0))
		response, err := cancel(ctx, ft.applier, foundation, "1", false)
		require.NoError(t, err)
		require.Equal(t, "The cancel of the build was requested.", response.Message)
		canceling := job(ctx, t, apply)
		require.Equal(t, database.ProvisionerJobStatusCanceling, canceling.JobStatus)
		require.Empty(t, notified(t, apply))
		inProgress, err := ft.reader.Foundation(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, &apply.ID, inProgress.InProgressBuildID)

		_, err = cancel(ctx, ft.applier, foundation, "1", false)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, "A cancel of the build is already requested.", sdkErr.Message)
		require.Equal(t, canceling, job(ctx, t, apply))

		// A forced cancel is accepted. The job keeps the time of the
		// cancel request.
		response, err = cancel(ctx, ft.applier, foundation, "1", true)
		require.NoError(t, err)
		require.Equal(t, "The build was ended.", response.Message)
		ended := job(ctx, t, apply)
		require.Equal(t, database.ProvisionerJobStatusCanceled, ended.JobStatus)
		require.Equal(t, canceling.CanceledAt, ended.CanceledAt)
		require.Equal(t, string(codersdk.TerraformKilled), ended.ErrorCode.String)
		requireNotAudited(t, apply)
		require.ElementsMatch(t, recipients, notified(t, apply))
	})

	// The answer names the provisioner that held the build. The foundation
	// then takes a new Plan and Apply.
	t.Run("Force", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		daemon := dbgen.ProvisionerDaemon(t, ft.db, database.ProvisionerDaemon{OrganizationID: ft.orgID})
		running := runningFoundationJob(0)
		running.WorkerID = uuid.NullUUID{UUID: daemon.ID, Valid: true}
		foundation, apply := built(t, database.FoundationBuildActionApply, running)
		lastUpdate := job(ctx, t, apply).UpdatedAt
		logs, closer, err := ft.reader.FoundationBuildLogsAfter(ctx, ft.orgID, foundation.Name, "1", 0)
		require.NoError(t, err)
		defer closer.Close()

		response, err := cancel(ctx, ft.admin, foundation, "1", true)
		require.NoError(t, err)
		require.Equal(t, codersdk.Response{
			Message: "The build was ended.",
			Detail: fmt.Sprintf("Provisioner %q (%s) held the build. It was last heard from at %s.",
				daemon.Name, daemon.ID, lastUpdate.Format(time.RFC3339)),
		}, response)
		// A follower of the build's logs reaches their end.
		select {
		case log, open := <-logs:
			require.False(t, open, "got the log %q", log.Output)
		case <-ctx.Done():
			require.FailNow(t, "the stream of logs did not end")
		}
		ended := job(ctx, t, apply)
		require.Equal(t, database.ProvisionerJobStatusCanceled, ended.JobStatus)
		require.Equal(t, string(codersdk.TerraformKilled), ended.ErrorCode.String)
		after, err := ft.reader.Foundation(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationStatusFailed, after.Status)
		require.True(t, after.StateMayBeIncomplete)
		require.Nil(t, after.InProgressBuildID)

		plan, err := ft.planner.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
		require.NoError(t, err)
		ft.completePlan(ctx, t, plan)
		_, err = ft.applier.CreateFoundationApply(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
		require.NoError(t, err)
	})

	// The provisioner that held the build is not stored any more.
	t.Run("ForceWhenTheProvisionerIsGone", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, destroy := built(t, database.FoundationBuildActionDestroy, runningFoundationJob(0))
		running := job(ctx, t, destroy)

		response, err := cancel(ctx, ft.applier, foundation, "1", true)
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("Provisioner %s held the build. It was last heard from at %s.",
			running.WorkerID.UUID, running.UpdatedAt.Format(time.RFC3339)), response.Detail)
	})

	// No provisioner holds the job: a forced cancel is a cancel.
	t.Run("ForceQueued", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, apply := built(t, database.FoundationBuildActionApply, queued)
		response, err := cancel(ctx, ft.applier, foundation, "1", true)
		require.NoError(t, err)
		require.Equal(t, codersdk.Response{Message: "The build was canceled."}, response)
		stored := job(ctx, t, apply)
		require.Equal(t, database.ProvisionerJobStatusCanceled, stored.JobStatus)
		require.False(t, stored.ErrorCode.Valid)
		require.Empty(t, notified(t, apply))
	})

	// A forced cancel of a Plan that a provisioner held tells no one.
	t.Run("ForceRunningPlan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, plan := built(t, database.FoundationBuildActionPlan, runningFoundationJob(0))
		response, err := cancel(ctx, ft.operator, foundation, "1", true)
		require.NoError(t, err)
		require.Equal(t, "The build was ended.", response.Message)
		require.Equal(t, database.ProvisionerJobStatusCanceled, job(ctx, t, plan).JobStatus)
		require.Empty(t, notified(t, plan))
	})

	// force with no value is a cancel with no force.
	t.Run("ForceWithNoValue", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, plan := built(t, database.FoundationBuildActionPlan, runningFoundationJob(0))
		path := fmt.Sprintf("/api/experimental/organizations/%s/foundations/%s/builds/1/cancel", ft.orgID, foundation.Name)
		res, err := ft.planner.Request(ctx, http.MethodPatch, path+"?force", nil)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		require.Equal(t, database.ProvisionerJobStatusCanceling, job(ctx, t, plan).JobStatus)

		res, err = ft.planner.Request(ctx, http.MethodPatch, path+"?force=perhaps", nil)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusBadRequest, res.StatusCode)
		require.Equal(t, database.ProvisionerJobStatusCanceling, job(ctx, t, plan).JobStatus)
	})

	t.Run("Ended", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, apply := built(t, database.FoundationBuildActionApply, succeededFoundationJob(0))
		ended := job(ctx, t, apply)
		for _, build := range []string{"1", apply.ID.String()} {
			for _, force := range []bool{false, true} {
				_, err := cancel(ctx, ft.applier, foundation, build, force)
				sdkErr := requireStatus(t, err, http.StatusConflict)
				require.Equal(t, "The build has ended.", sdkErr.Message)
			}
		}
		require.Equal(t, ended, job(ctx, t, apply))
		require.Empty(t, notified(t, apply))
	})

	t.Run("BuildOfAnotherFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, _ := built(t, database.FoundationBuildActionPlan, queued)
		_, other := built(t, database.FoundationBuildActionPlan, queued)
		_, err := cancel(ctx, ft.admin, foundation, other.ID.String(), true)
		requireStatus(t, err, http.StatusNotFound)
		_, err = cancel(ctx, ft.admin, foundation, "2", false)
		requireStatus(t, err, http.StatusNotFound)
		require.Equal(t, database.ProvisionerJobStatusPending, job(ctx, t, other).JobStatus)
	})
}

// TestFoundationBuildProvisionerJob reads the job of a foundation build
// through the job routes of the organization.
func TestFoundationBuildProvisionerJob(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	foundation := ft.foundation(t)
	ft.version(t, foundation)
	plan, err := ft.planner.CreateFoundationPlan(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
	require.NoError(t, err)

	requireFoundationJob := func(t *testing.T, job codersdk.ProvisionerJob) {
		t.Helper()
		require.Equal(t, plan.Job.ID, job.ID)
		require.Equal(t, codersdk.ProvisionerJobTypeFoundationBuild, job.Type)
		require.Equal(t, &plan.ID, job.Input.FoundationBuildID)
		require.Equal(t, codersdk.ProvisionerJobMetadata{FoundationID: &foundation.ID, FoundationName: foundation.Name}, job.Metadata)
	}
	job, err := ft.admin.OrganizationProvisionerJob(ctx, ft.orgID, plan.Job.ID)
	require.NoError(t, err)
	requireFoundationJob(t, job)

	jobs, err := ft.admin.OrganizationProvisionerJobs(ctx, ft.orgID, &codersdk.OrganizationProvisionerJobsOptions{IDs: []uuid.UUID{plan.Job.ID}})
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	requireFoundationJob(t, jobs[0])
}

func TestFoundationBuildState(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		first := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
		}, 0)
		secondState := []byte(`{"version": 4, "serial": 2, "lineage": "a", "resources": []}`)
		second := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: secondState,
		}, 2)

		// Each build returns the state it wrote, by its number and by its
		// ID, to a caller who can apply the foundation.
		state, err := ft.applier.FoundationBuildState(ctx, ft.orgID, foundation.Name, "1")
		require.NoError(t, err)
		require.Equal(t, foundationStateFile, state)
		state, err = ft.applier.FoundationBuildState(ctx, ft.orgID, foundation.Name, first.ID.String())
		require.NoError(t, err)
		require.Equal(t, foundationStateFile, state)
		state, err = ft.applier.FoundationBuildState(ctx, ft.orgID, foundation.Name, second.ID.String())
		require.NoError(t, err)
		require.Equal(t, secondState, state)

		// The response says which build holds the state.
		res, err := ft.applier.Request(ctx, http.MethodGet, fmt.Sprintf("/api/experimental/organizations/%s/foundations/%s/builds/2/state", ft.orgID, foundation.Name), nil)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		require.Equal(t, "application/json", res.Header.Get("Content-Type"))
		require.Equal(t, second.ID.String(), res.Header.Get(codersdk.FoundationStateBuildIDHeader))
	})

	t.Run("NoState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
		}, 0)
		// A Plan reads the state and holds none.
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 2)

		_, err := ft.applier.FoundationBuildState(ctx, ft.orgID, foundation.Name, plan.ID.String())
		sdkErr := requireStatus(t, err, http.StatusNotFound)
		require.Equal(t, "The build holds no state.", sdkErr.Message)
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		build := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
		}, 0)
		plan := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 2)

		// Callers who can read the foundation and cannot apply it, for a
		// build with state and for one without.
		for _, client := range []*codersdk.ExperimentalClient{ft.planner, ft.reader} {
			_, err := client.FoundationBuildState(ctx, ft.orgID, foundation.Name, build.ID.String())
			requireStatus(t, err, http.StatusForbidden)
			_, err = client.FoundationBuildState(ctx, ft.orgID, foundation.Name, plan.ID.String())
			requireStatus(t, err, http.StatusForbidden)
		}
		_, err := ft.member.FoundationBuildState(ctx, ft.orgID, foundation.Name, build.ID.String())
		requireStatus(t, err, http.StatusNotFound)
		_, err = ft.otherOrgAdmin.FoundationBuildState(ctx, ft.orgID, foundation.Name, build.ID.String())
		requireStatus(t, err, http.StatusNotFound)
	})
}

func TestFoundationState(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	// applied returns a foundation whose state is on an Apply that finished,
	// with a Plan after it that holds none.
	applied := func(t *testing.T) (database.Foundation, database.FoundationVersion) {
		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
		}, 0)
		ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 2)
		return foundation, version
	}

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, version := applied(t)
		// A caller who can apply the foundation gets the state of the newest
		// build that holds one.
		state, stateBuildID, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, foundationStateFile, state)
		// The Apply, which is the foundation's first build.
		stored := ft.builds(ctx, t, foundation)
		require.Equal(t, stored[len(stored)-1].ID, stateBuildID)

		// A Plan that holds state is the current state from then on,
		// although the applied build is still the Apply.
		pushed := []byte(`{"version": 4, "serial": 2, "lineage": "a", "resources": []}`)
		pushedBuild := ft.build(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionPlan,
			ProvisionerState: pushed,
		}, database.ProvisionerJob{})
		state, stateBuildID, err = ft.applier.FoundationState(ctx, ft.orgID, foundation.ID.String())
		require.NoError(t, err)
		require.Equal(t, pushed, state)
		require.Equal(t, pushedBuild.ID, stateBuildID)

		res, err := ft.applier.Request(ctx, http.MethodGet, fmt.Sprintf("/api/experimental/organizations/%s/foundations/%s/state", ft.orgID, foundation.Name), nil)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		require.Equal(t, "application/json", res.Header.Get("Content-Type"))
		require.Equal(t, pushedBuild.ID.String(), res.Header.Get(codersdk.FoundationStateBuildIDHeader))
	})

	t.Run("NoState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.finishedBuild(t, ft.version(t, foundation), database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 0)

		_, _, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		sdkErr := requireStatus(t, err, http.StatusNotFound)
		require.Equal(t, "The foundation has no state.", sdkErr.Message)
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		withState, _ := applied(t)
		withoutState := ft.foundation(t)

		// Callers who can read the foundation and cannot apply it, whether
		// or not it has state.
		for _, client := range []*codersdk.ExperimentalClient{ft.planner, ft.reader} {
			_, _, err := client.FoundationState(ctx, ft.orgID, withState.Name)
			requireStatus(t, err, http.StatusForbidden)
			_, _, err = client.FoundationState(ctx, ft.orgID, withoutState.Name)
			requireStatus(t, err, http.StatusForbidden)
		}
		_, _, err := ft.member.FoundationState(ctx, ft.orgID, withState.Name)
		requireStatus(t, err, http.StatusNotFound)
		_, _, err = ft.otherOrgAdmin.FoundationState(ctx, ft.orgID, withState.Name)
		requireStatus(t, err, http.StatusNotFound)
	})
}

func TestPutFoundationState(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	stateFile := func(lineage string, serial int) []byte {
		return []byte(fmt.Sprintf(`{"version": 4, "serial": %d, "lineage": %q, "resources": []}`, serial, lineage))
	}
	push := func(ctx context.Context, client *codersdk.ExperimentalClient, foundation database.Foundation, req codersdk.SetFoundationStateRequest) (codersdk.FoundationBuild, error) {
		return client.SetFoundationState(ctx, ft.orgID, foundation.Name, req)
	}
	// applied returns a foundation whose state, of lineage "a" and serial 5,
	// is on an Apply that finished.
	applied := func(t *testing.T) (database.Foundation, database.FoundationVersion, database.FoundationBuild) {
		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		stateBuild := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: stateFile("a", 5),
		}, 0)
		return foundation, version, stateBuild
	}
	// stateBuilds returns the foundation's stored builds that hold state,
	// newest first.
	stateBuilds := func(ctx context.Context, t *testing.T, foundation database.Foundation) []database.FoundationBuild {
		var found []database.FoundationBuild
		for _, build := range ft.builds(ctx, t, foundation) {
			if build.HasState {
				found = append(found, build)
			}
		}
		return found
	}

	t.Run("FirstState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// The foundation's stored tags name a user's provisioners.
		foundation := dbgen.Foundation(t, ft.db, database.Foundation{
			OrganizationID:  ft.orgID,
			CreatedBy:       ft.userID,
			Provisioner:     database.ProvisionerTypeTerraform,
			ProvisionerTags: database.StringMap{provisionersdk.TagScope: provisionersdk.ScopeUser, provisionersdk.TagOwner: ft.readerID.String(), "environment": "production"},
		})
		version := ft.version(t, foundation)
		// A newer version, which the push does not name.
		ft.version(t, foundation)

		// A caller who can apply the foundation and cannot update it.
		state := stateFile("a", 1)
		build, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: state, VersionID: &version.ID})
		require.NoError(t, err)
		me, err := ft.applier.User(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, me.ID, build.InitiatorID)
		require.Equal(t, codersdk.FoundationBuildActionPlan, build.Action)
		require.Equal(t, codersdk.FoundationPlanModeNormal, build.PlanMode)
		require.True(t, build.HasState)
		require.Equal(t, version.ID, build.FoundationVersionID)
		require.Nil(t, build.PlanBuildID)
		require.Equal(t, codersdk.ProvisionerJobPending, build.Job.Status)
		// The job has the foundation's tags, for the organization's
		// provisioners.
		require.Equal(t, map[string]string{
			provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			provisionersdk.TagOwner: "",
			"environment":           "production",
		}, build.Job.Tags)

		// The pushed state is the current state, on the Plan.
		stored := stateBuilds(ctx, t, foundation)
		require.Len(t, stored, 1)
		require.Equal(t, build.ID, stored[0].ID)
		current, _, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, state, current)
	})

	t.Run("ReplacesState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, version, stateBuild := applied(t)
		// A newer version. The Plan runs the version of the build whose
		// state is replaced.
		ft.version(t, foundation)

		next := stateFile("a", 6)
		build, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: next, ExpectedStateBuildID: &stateBuild.ID})
		require.NoError(t, err)
		require.Equal(t, version.ID, build.FoundationVersionID)

		current, _, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, next, current)
		// The Apply keeps the state it wrote.
		previous, err := ft.applier.FoundationBuildState(ctx, ft.orgID, foundation.Name, stateBuild.ID.String())
		require.NoError(t, err)
		require.Equal(t, stateFile("a", 5), previous)
	})

	// The Plan of a push read the state it carries, so it can be applied
	// once a provisioner ran it.
	t.Run("PlanCanBeApplied", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, _, stateBuild := applied(t)
		plan, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &stateBuild.ID})
		require.NoError(t, err)
		require.Equal(t, &plan.ID, plan.InputStateBuildID)

		ft.completePlan(ctx, t, plan)

		_, err = ft.applier.CreateFoundationApply(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
		require.NoError(t, err)
	})

	// Two editors pull the same state and each push an edit of it. The
	// second push names a build that no longer holds the state.
	t.Run("TwoEditors", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, _, stateBuild := applied(t)
		_, firstPulled, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		_, secondPulled, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, stateBuild.ID, firstPulled)
		require.Equal(t, stateBuild.ID, secondPulled)

		first, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &firstPulled})
		require.NoError(t, err)
		_, err = push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &secondPulled})
		requireStatus(t, err, http.StatusConflict)

		// The first edit is the current state.
		_, current, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, first.ID, current)
	})

	// A state file larger than a foundation stores is refused, although the
	// request is within the limit of its body.
	t.Run("TooLarge", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		state := []byte(fmt.Sprintf(`{"version": 4, "serial": 1, "lineage": "a", "resources": [], "padding": %q}`, strings.Repeat("x", foundations.MaxStateBytes)))
		_, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: state, VersionID: &version.ID})
		sdkErr := requireStatus(t, err, http.StatusBadRequest)
		require.Equal(t, "The state is too large.", sdkErr.Message)
		require.Len(t, sdkErr.Validations, 1)
		require.Equal(t, "state", sdkErr.Validations[0].Field)
		require.Empty(t, ft.builds(ctx, t, foundation))
	})

	// The state fits, and not together with the version's files.
	t.Run("TooLargeWithTheVersionsFiles", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.versionWithFiles(t, foundation, make([]byte, foundations.MaxJobPayloadBytes))
		_, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: foundationStateFile, VersionID: &version.ID})
		sdkErr := requireStatus(t, err, http.StatusBadRequest)
		require.Equal(t, "The build is too large for a provisioner.", sdkErr.Message)
		require.Contains(t, sdkErr.Detail, fmt.Sprintf("the state (%d bytes)", len(foundationStateFile)))
		require.Empty(t, ft.builds(ctx, t, foundation))
	})

	t.Run("Forced", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// Another lineage and a lower serial.
		foundation, _, stateBuild := applied(t)
		forced := stateFile("b", 1)
		_, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: forced, ExpectedStateBuildID: &stateBuild.ID, Force: true})
		require.NoError(t, err)
		current, _, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, forced, current)
	})

	t.Run("Refused", func(t *testing.T) {
		t.Parallel()

		type testCase struct {
			foundation database.Foundation
			req        codersdk.SetFoundationStateRequest
			status     int
			// field is the field of the one validation, if any.
			field string
		}
		for name, setup := range map[string]func(t *testing.T) testCase{
			"NotAStateFile": func(t *testing.T) testCase {
				foundation, _, stateBuild := applied(t)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: []byte("not a state file"), ExpectedStateBuildID: &stateBuild.ID},
					status:     http.StatusBadRequest,
					field:      "state",
				}
			},
			"AnotherLineage": func(t *testing.T) testCase {
				foundation, _, stateBuild := applied(t)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("b", 6), ExpectedStateBuildID: &stateBuild.ID},
					status:     http.StatusBadRequest,
				}
			},
			"LowerSerial": func(t *testing.T) testCase {
				foundation, _, stateBuild := applied(t)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 4), ExpectedStateBuildID: &stateBuild.ID},
					status:     http.StatusBadRequest,
				}
			},
			"NoExpectedBuild": func(t *testing.T) testCase {
				foundation, _, _ := applied(t)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 6)},
					status:     http.StatusConflict,
				}
			},
			"AnotherExpectedBuild": func(t *testing.T) testCase {
				foundation, version, _ := applied(t)
				plan := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 2)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &plan.ID},
					status:     http.StatusConflict,
				}
			},
			"ForcedWithAnotherExpectedBuild": func(t *testing.T) testCase {
				foundation, version, _ := applied(t)
				plan := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 2)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &plan.ID, Force: true},
					status:     http.StatusConflict,
				}
			},
			"ExpectedBuildButNoState": func(t *testing.T) testCase {
				foundation := ft.foundation(t)
				version := ft.version(t, foundation)
				plan := ft.finishedBuild(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, 0)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 1), ExpectedStateBuildID: &plan.ID, VersionID: &version.ID},
					status:     http.StatusConflict,
				}
			},
			"ForcedWhileAnApplyHasNotFinished": func(t *testing.T) testCase {
				foundation, version, stateBuild := applied(t)
				ft.build(t, version, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, runningFoundationJob(2))
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &stateBuild.ID, Force: true},
					status:     http.StatusConflict,
				}
			},
			"NoVersionAndNoState": func(t *testing.T) testCase {
				foundation := ft.foundation(t)
				ft.version(t, foundation)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 1)},
					status:     http.StatusBadRequest,
					field:      "version_id",
				}
			},
			// A version that the caller cannot read answers as one that
			// does not exist.
			"VersionOfAnotherOrganization": func(t *testing.T) testCase {
				foundation, _, stateBuild := applied(t)
				otherOrgFoundation := dbgen.Foundation(t, ft.db, database.Foundation{OrganizationID: ft.otherOrgID, CreatedBy: ft.userID})
				otherOrgVersion := ft.version(t, otherOrgFoundation)
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &stateBuild.ID, VersionID: &otherOrgVersion.ID},
					status:     http.StatusNotFound,
					field:      "version_id",
				}
			},
			"UnknownVersion": func(t *testing.T) testCase {
				foundation, _, stateBuild := applied(t)
				unknown := uuid.New()
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &stateBuild.ID, VersionID: &unknown},
					status:     http.StatusNotFound,
					field:      "version_id",
				}
			},
			"VersionOfAnotherFoundation": func(t *testing.T) testCase {
				foundation, _, stateBuild := applied(t)
				otherVersion := ft.version(t, ft.foundation(t))
				return testCase{
					foundation: foundation,
					req:        codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &stateBuild.ID, VersionID: &otherVersion.ID},
					status:     http.StatusBadRequest,
					field:      "version_id",
				}
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				tc := setup(t)
				before := len(ft.builds(ctx, t, tc.foundation))
				_, err := push(ctx, ft.applier, tc.foundation, tc.req)
				sdkErr := requireStatus(t, err, tc.status)
				if tc.field == "" {
					require.Empty(t, sdkErr.Validations)
				} else {
					require.Len(t, sdkErr.Validations, 1)
					require.Equal(t, tc.field, sdkErr.Validations[0].Field)
				}
				// Nothing is stored.
				require.Len(t, ft.builds(ctx, t, tc.foundation), before)
			})
		}
	})

	t.Run("LargerThanOtherRequestBodies", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		// Other routes read a body of at most 4 MiB.
		state := []byte(fmt.Sprintf(`{"version": 4, "serial": 1, "lineage": "a", "resources": [], "padding": %q}`, strings.Repeat("x", 5<<20)))
		_, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: state, VersionID: &version.ID})
		require.NoError(t, err)
		current, _, err := ft.applier.FoundationState(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.True(t, bytes.Equal(state, current), "the stored state is not the pushed state")
	})

	t.Run("AtOnce", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const requests = 8
		foundation, _, stateBuild := applied(t)

		start := make(chan struct{})
		results := make(chan error, requests)
		for i := range requests {
			go func() {
				<-start
				_, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: stateFile("a", 6+i), ExpectedStateBuildID: &stateBuild.ID})
				results <- err
			}()
		}
		close(start)

		// Every push expects the Apply to hold the state, so one replaces it
		// and the others are refused.
		created := 0
		for range requests {
			err := testutil.RequireReceive(ctx, t, results)
			if err == nil {
				created++
				continue
			}
			requireStatus(t, err, http.StatusConflict)
		}
		require.Equal(t, 1, created)
		require.Len(t, stateBuilds(ctx, t, foundation), 2)
	})

	t.Run("AtOnceWithAnApply", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// Each round is a foundation with a Plan that can be applied. Its
		// Apply and a push of its state are requested at the same moment.
		const rounds = 8
		type round struct {
			foundation database.Foundation
			applied    chan error
			pushed     chan error
		}
		start := make(chan struct{})
		all := make([]round, rounds)
		for i := range all {
			foundation, version, stateBuild := applied(t)
			plan := ft.finishedBuild(t, version, database.FoundationBuildTable{
				Action:            database.FoundationBuildActionPlan,
				InputStateBuildID: uuid.NullUUID{UUID: stateBuild.ID, Valid: true},
			}, 2)
			// Before the two requests the Plan can be applied, so each of
			// them can be the one that comes first.
			seeded, err := ft.applier.FoundationBuild(ctx, ft.orgID, foundation.Name, plan.ID.String())
			require.NoError(t, err)
			require.NotNil(t, seeded.PlanReview)
			require.True(t, seeded.PlanReview.CanApply, seeded.PlanReview.BlockedReason)
			all[i] = round{foundation: foundation, applied: make(chan error, 1), pushed: make(chan error, 1)}
			go func() {
				<-start
				_, err := ft.applier.CreateFoundationApply(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
				all[i].applied <- err
			}()
			go func() {
				<-start
				_, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &stateBuild.ID})
				all[i].pushed <- err
			}()
		}
		close(start)

		for _, round := range all {
			applyErr := testutil.RequireReceive(ctx, t, round.applied)
			pushErr := testutil.RequireReceive(ctx, t, round.pushed)
			var applies int
			for _, build := range ft.builds(ctx, t, round.foundation) {
				if build.Action == database.FoundationBuildActionApply {
					applies++
				}
			}
			pushes := len(stateBuilds(ctx, t, round.foundation)) - 1
			if applyErr == nil {
				// The Apply came first, and the push is refused because
				// it has not finished.
				sdkErr := requireStatus(t, pushErr, http.StatusConflict)
				require.Equal(t, "An Apply or a Destroy of this foundation has not finished.", sdkErr.Message)
				require.Equal(t, 2, applies)
				require.Equal(t, 0, pushes)
				continue
			}
			// The push came first, and the Apply is refused because its
			// Plan is stale, and for nothing else.
			sdkErr := requireStatus(t, applyErr, http.StatusConflict)
			require.Equal(t, "The Plan is stale.", sdkErr.Message)
			require.NoError(t, pushErr)
			require.Equal(t, 1, applies)
			require.Equal(t, 1, pushes)
		}
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, _, stateBuild := applied(t)
		req := codersdk.SetFoundationStateRequest{State: stateFile("a", 6), ExpectedStateBuildID: &stateBuild.ID}
		notAStateFile := codersdk.SetFoundationStateRequest{State: []byte("not a state file"), ExpectedStateBuildID: &stateBuild.ID}
		// Callers who can read the foundation and cannot apply it, whatever
		// they push.
		for _, client := range []*codersdk.ExperimentalClient{ft.planner, ft.reader} {
			_, err := push(ctx, client, foundation, req)
			requireStatus(t, err, http.StatusForbidden)
			_, err = push(ctx, client, foundation, notAStateFile)
			requireStatus(t, err, http.StatusForbidden)
		}
		// The permission is asked before the body is read.
		_, err := push(ctx, ft.applier, foundation, codersdk.SetFoundationStateRequest{})
		requireStatus(t, err, http.StatusBadRequest)
		_, err = push(ctx, ft.reader, foundation, codersdk.SetFoundationStateRequest{})
		requireStatus(t, err, http.StatusForbidden)
		_, err = push(ctx, ft.member, foundation, req)
		requireStatus(t, err, http.StatusNotFound)
		_, err = push(ctx, ft.otherOrgAdmin, foundation, req)
		requireStatus(t, err, http.StatusNotFound)

		require.Len(t, stateBuilds(ctx, t, foundation), 1)
	})
}

// A request that creates a build waits while another transaction holds the
// foundation's row lock, and then answers from what that transaction
// committed.
func TestFoundationBuildRoutesWaitForTheRowLock(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		request func(ctx context.Context, ft *foundationsTest, foundation database.Foundation, plan, stateBuild database.FoundationBuild) error
	}{
		{
			name: "Apply",
			request: func(ctx context.Context, ft *foundationsTest, foundation database.Foundation, plan, _ database.FoundationBuild) error {
				_, err := ft.applier.CreateFoundationApply(ctx, ft.orgID, foundation.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
				return err
			},
		},
		{
			name: "StatePush",
			request: func(ctx context.Context, ft *foundationsTest, foundation database.Foundation, _, stateBuild database.FoundationBuild) error {
				_, err := ft.applier.SetFoundationState(ctx, ft.orgID, foundation.Name, codersdk.SetFoundationStateRequest{
					State:                []byte(`{"version": 4, "serial": 2, "lineage": "a", "resources": []}`),
					ExpectedStateBuildID: &stateBuild.ID,
				})
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// A database of its own: the wait is looked for in all of it.
			ft := newFoundationsTest(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			foundation := ft.foundation(t)
			version := ft.version(t, foundation)
			stateBuild := ft.finishedBuild(t, version, database.FoundationBuildTable{
				Action:           database.FoundationBuildActionApply,
				ProvisionerState: foundationStateFile,
			}, 0)
			plan := ft.finishedBuild(t, version, database.FoundationBuildTable{
				Action:            database.FoundationBuildActionPlan,
				InputStateBuildID: uuid.NullUUID{UUID: stateBuild.ID, Valid: true},
			}, 2)

			// The holder locks the row and creates an Apply.
			release, holder := ft.holdFoundationRow(ctx, t, foundation.ID, func(tx database.Store, _ database.Foundation) error {
				return ft.insertQueuedApply(ctx, tx, version, plan)
			})

			request := make(chan error, 1)
			go func() {
				request <- tc.request(ctx, ft, foundation, plan, stateBuild)
			}()
			foundationstest.RequireWaitsForLock(ctx, t, ft.sqlDB)
			select {
			case err := <-request:
				require.FailNow(t, "the request finished while the row lock was held", "error: %v", err)
			default:
			}

			close(release)
			require.NoError(t, testutil.TryReceive(ctx, t, holder))
			requireStatus(t, testutil.TryReceive(ctx, t, request), http.StatusConflict)
			// The state build, the Plan and the holder's Apply.
			require.Len(t, ft.builds(ctx, t, foundation), 3)
		})
	}
}
