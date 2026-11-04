package coderd_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// createFoundation creates a foundation with one version through the API.
func (e foundationsTestEnv) createFoundation(t *testing.T) codersdk.Foundation {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	created, err := e.owner.CreateFoundation(ctx, e.ownerUser.OrganizationID, codersdk.CreateFoundationRequest{
		Name:            testutil.GetRandomNameHyphenated(t),
		ProvisionerTags: map[string]string{"pool": "foundations"},
		FileID:          uploadFoundationArchive(t, e.owner, validFoundationFiles()),
	})
	require.NoError(t, err)
	require.NotNil(t, created.LatestVersionID)
	return created
}

// createVersion adds a version to a foundation through the API.
func (e foundationsTestEnv) createVersion(t *testing.T, foundationID uuid.UUID) codersdk.FoundationVersion {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	version, err := e.owner.CreateFoundationVersion(ctx, foundationID, codersdk.CreateFoundationVersionRequest{
		FileID: uploadFoundationArchive(t, e.owner, validFoundationFiles()),
	})
	require.NoError(t, err)
	return version
}

// attachTemplate attaches a new template to the foundation.
func (e foundationsTestEnv) attachTemplate(t *testing.T, foundationID uuid.UUID) database.Template {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	template := dbgen.Template(t, e.db, database.Template{
		OrganizationID: e.ownerUser.OrganizationID,
		CreatedBy:      e.ownerUser.UserID,
	})
	require.NoError(t, e.db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
		ID:           template.ID,
		FoundationID: uuid.NullUUID{UUID: foundationID, Valid: true},
		UpdatedAt:    dbtime.Now(),
	}))
	return template
}

// addDependentWorkspace attaches a template with a workspace to the
// foundation, so the workspace depends on it.
func (e foundationsTestEnv) addDependentWorkspace(t *testing.T, foundationID uuid.UUID) {
	t.Helper()

	template := e.attachTemplate(t, foundationID)
	dbgen.Workspace(t, e.db, database.WorkspaceTable{
		OwnerID:        e.ownerUser.UserID,
		OrganizationID: e.ownerUser.OrganizationID,
		TemplateID:     template.ID,
	})
}

// seedFoundationState records a successful Apply of the version, with the
// given Terraform state, as a provisioner would.
func (e foundationsTestEnv) seedFoundationState(t *testing.T, foundationID, versionID uuid.UUID, state string) database.FoundationBuild {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	build := dbgen.FoundationBuild(t, e.db, database.FoundationBuild{
		FoundationID:        foundationID,
		FoundationVersionID: versionID,
		Action:              database.FoundationBuildActionApply,
		InitiatorID:         e.ownerUser.UserID,
	})
	succeedFoundationJob(t, e.db, build.JobID)
	require.NoError(t, e.db.UpdateFoundationBuildProvisionerStateByID(ctx, database.UpdateFoundationBuildProvisionerStateByIDParams{
		ID:               build.ID,
		ProvisionerState: []byte(state),
		UpdatedAt:        dbtime.Now(),
	}))
	_, err := e.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: foundationID,
		BuildID:      build.ID,
	})
	require.NoError(t, err)
	_, err = e.db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		FoundationID: foundationID,
		BuildID:      build.ID,
		Status:       database.FoundationStatusApplied,
		StateBuildID: uuid.NullUUID{UUID: build.ID, Valid: true},
	})
	require.NoError(t, err)
	return build
}

// interruptFoundation records an Apply that was interrupted, leaving the
// foundation needing reconciliation.
func (e foundationsTestEnv) interruptFoundation(t *testing.T, foundationID, versionID uuid.UUID) database.FoundationBuild {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	current, err := e.db.GetFoundationByID(ctx, foundationID)
	require.NoError(t, err)
	build := dbgen.FoundationBuild(t, e.db, database.FoundationBuild{
		FoundationID:        foundationID,
		FoundationVersionID: versionID,
		Action:              database.FoundationBuildActionApply,
		InitiatorID:         e.ownerUser.UserID,
		InputStateBuildID:   current.StateBuildID,
		StateDisposition: database.NullFoundationStateDisposition{
			FoundationStateDisposition: database.FoundationStateDispositionUnknown,
			Valid:                      true,
		},
	})
	_, err = e.db.UpdateFoundationStatusByID(ctx, database.UpdateFoundationStatusByIDParams{
		ID:           foundationID,
		Status:       database.FoundationStatusNeedsReconciliation,
		StateBuildID: current.StateBuildID,
	})
	require.NoError(t, err)
	return build
}

// succeedFoundationJob marks a foundation build's job as succeeded.
func succeedFoundationJob(t *testing.T, db database.Store, jobID uuid.UUID) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	now := dbtime.Now()
	require.NoError(t, db.UpdateProvisionerJobWithCompleteWithStartedAtByID(ctx, database.UpdateProvisionerJobWithCompleteWithStartedAtByIDParams{
		ID:          jobID,
		UpdatedAt:   now,
		StartedAt:   sql.NullTime{Time: now, Valid: true},
		CompletedAt: sql.NullTime{Time: now, Valid: true},
	}))
}

// foundationJobInput returns the provisioner job input of a build.
func foundationJobInput(t *testing.T, db database.Store, jobID uuid.UUID) provisionerdserver.FoundationBuildJob {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	job, err := db.GetProvisionerJobByID(ctx, jobID)
	require.NoError(t, err)
	var input provisionerdserver.FoundationBuildJob
	require.NoError(t, json.Unmarshal(job.Input, &input))
	return input
}

// terraformState returns a minimal Terraform state file.
func terraformState(lineage string, serial int) string {
	return fmt.Sprintf(`{"version": 4, "terraform_version": "1.9.0", "serial": %d, "lineage": %q, "outputs": {}, "resources": []}`, serial, lineage)
}

func TestFoundationBuilds(t *testing.T) {
	t.Parallel()

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID
		f := env.createFoundation(t)
		version, err := env.owner.FoundationVersion(ctx, f.ID, *f.LatestVersionID)
		require.NoError(t, err)
		attached := env.attachTemplate(t, f.ID)

		env.auditor.ResetLogs()
		build, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		assert.Equal(t, f.ID, build.FoundationID)
		assert.Equal(t, version.ID, build.FoundationVersionID)
		assert.Equal(t, int32(1), build.BuildNumber)
		assert.Equal(t, codersdk.FoundationBuildActionPlan, build.Action)
		assert.Equal(t, env.ownerUser.UserID, build.Initiator.ID)
		assert.NotEmpty(t, build.Initiator.Username)
		assert.Equal(t, []uuid.UUID{attached.ID}, build.TemplateIDs)
		assert.Nil(t, build.InputStateBuildID, "the provisioner records the input state")
		assert.Nil(t, build.PlanSummary)
		assert.Nil(t, build.StateDisposition)
		assert.False(t, build.DeleteOnSuccess)
		assert.Equal(t, codersdk.ProvisionerJobPending, build.Job.Status)
		assert.Equal(t, codersdk.ProvisionerJobTypeFoundationBuild, build.Job.Type)
		assert.Equal(t, version.FileID, build.Job.FileID)
		assert.Equal(t, f.ProvisionerTags, build.Job.Tags)

		job, err := env.db.GetProvisionerJobByID(ctx, build.Job.ID)
		require.NoError(t, err)
		assert.Equal(t, database.ProvisionerJobTypeFoundationBuild, job.Type)
		assert.Equal(t, orgID, job.OrganizationID)
		assert.Equal(t, env.ownerUser.UserID, job.InitiatorID)
		assert.Equal(t, database.ProvisionerTypeTerraform, job.Provisioner)
		assert.Equal(t, database.ProvisionerStorageMethodFile, job.StorageMethod)
		assert.Equal(t, database.StringMap(f.ProvisionerTags), job.Tags)
		assert.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)
		assert.Equal(t, int32(21), job.RequiredAPIMinor)
		assert.Equal(t, provisionerdserver.FoundationBuildJob{FoundationBuildID: build.ID}, foundationJobInput(t, env.db, build.Job.ID))

		// Plans do not take the fence.
		got, err := env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		assert.Nil(t, got.ActiveBuildID)

		require.Len(t, env.auditor.AuditLogs(), 1)
		auditLog := env.auditor.AuditLogs()[0]
		assert.Equal(t, database.AuditActionCreate, auditLog.Action)
		assert.Equal(t, database.ResourceTypeFoundationBuild, auditLog.ResourceType)
		assert.Equal(t, build.ID, auditLog.ResourceID)
		assert.Equal(t, "plan #1", auditLog.ResourceTarget)
		assert.Equal(t, orgID, auditLog.OrganizationID)
		var fields struct {
			FoundationID   uuid.UUID `json:"foundation_id"`
			FoundationName string    `json:"foundation_name"`
		}
		require.NoError(t, json.Unmarshal(auditLog.AdditionalFields, &fields))
		assert.Equal(t, f.ID, fields.FoundationID)
		assert.Equal(t, f.Name, fields.FoundationName)

		// Reads return the same build.
		read, err := env.owner.FoundationBuild(ctx, f.ID, build.ID)
		require.NoError(t, err)
		assert.Equal(t, build, read)

		// The provisioner job list shows the foundation.
		jobs, err := env.owner.OrganizationProvisionerJobs(ctx, orgID, nil)
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		require.NotNil(t, jobs[0].Metadata.FoundationID)
		assert.Equal(t, f.ID, *jobs[0].Metadata.FoundationID)
		assert.Equal(t, f.Name, jobs[0].Metadata.FoundationName)
		assert.Nil(t, jobs[0].Metadata.WorkspaceID)
		// The input identifies the build, so clients can cancel it.
		require.NotNil(t, jobs[0].Input.FoundationBuildID)
		assert.Equal(t, build.ID, *jobs[0].Input.FoundationBuildID)
	})

	t.Run("ListAndRead", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		other := env.createFoundation(t)

		var created []codersdk.FoundationBuild
		for range 3 {
			build, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
				Action: codersdk.FoundationBuildActionPlan,
			})
			require.NoError(t, err)
			created = append(created, build)
		}
		otherBuild, err := env.owner.CreateFoundationBuild(ctx, other.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		assert.Equal(t, int32(1), otherBuild.BuildNumber, "build numbers are per foundation")

		builds, err := env.owner.FoundationBuilds(ctx, f.ID, codersdk.Pagination{})
		require.NoError(t, err)
		require.Len(t, builds, 3)
		for i, build := range builds {
			assert.Equal(t, created[2-i].ID, build.ID, "newest first")
			assert.Equal(t, created[2-i].BuildNumber, build.BuildNumber)
		}

		page, err := env.owner.FoundationBuilds(ctx, f.ID, codersdk.Pagination{Limit: 1, AfterID: created[2].ID})
		require.NoError(t, err)
		require.Len(t, page, 1)
		assert.Equal(t, created[1].ID, page[0].ID)

		page, err = env.owner.FoundationBuilds(ctx, f.ID, codersdk.Pagination{Offset: 2})
		require.NoError(t, err)
		require.Len(t, page, 1)
		assert.Equal(t, created[0].ID, page[0].ID)

		_, err = env.owner.FoundationBuilds(ctx, f.ID, codersdk.Pagination{AfterID: otherBuild.ID})
		requireSDKStatus(t, err, http.StatusBadRequest)

		// Builds of other foundations are not found under this one.
		_, err = env.owner.FoundationBuild(ctx, f.ID, otherBuild.ID)
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = env.owner.FoundationBuild(ctx, f.ID, uuid.New())
		requireSDKStatus(t, err, http.StatusNotFound)
	})

	t.Run("PlanValidation", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		other := env.createFoundation(t)

		// A version of another foundation is rejected.
		_, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:    codersdk.FoundationBuildActionPlan,
			VersionID: *other.LatestVersionID,
		})
		requireSDKStatus(t, err, http.StatusBadRequest)

		// An explicit version is used.
		older := *f.LatestVersionID
		env.createVersion(t, f.ID)
		build, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:    codersdk.FoundationBuildActionPlan,
			VersionID: older,
		})
		require.NoError(t, err)
		assert.Equal(t, older, build.FoundationVersionID)

		for _, req := range []codersdk.CreateFoundationBuildRequest{
			{Action: "refresh"},
			{Action: codersdk.FoundationBuildActionPlan, PlanBuildID: build.ID},
			{Action: codersdk.FoundationBuildActionPlan, AllowDestructive: true},
		} {
			_, err = env.owner.CreateFoundationBuild(ctx, f.ID, req)
			requireSDKStatus(t, err, http.StatusBadRequest)
		}

		// A foundation without versions cannot be built.
		empty, err := env.owner.CreateFoundation(ctx, env.ownerUser.OrganizationID, codersdk.CreateFoundationRequest{Name: "empty"})
		require.NoError(t, err)
		_, err = env.owner.CreateFoundationBuild(ctx, empty.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		requireSDKStatus(t, err, http.StatusBadRequest)
	})

	t.Run("ApplyFence", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		env.seedFoundationState(t, f.ID, *f.LatestVersionID, terraformState(uuid.NewString(), 1))

		apply, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionApply,
		})
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationBuildActionApply, apply.Action)
		assert.Equal(t, provisionerdserver.FoundationBuildJob{FoundationBuildID: apply.ID}, foundationJobInput(t, env.db, apply.Job.ID))
		got, err := env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		require.NotNil(t, got.ActiveBuildID)
		assert.Equal(t, apply.ID, *got.ActiveBuildID)

		// Another Apply or Destroy waits for the fence.
		for _, action := range []codersdk.FoundationBuildAction{codersdk.FoundationBuildActionApply, codersdk.FoundationBuildActionDestroy} {
			_, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{Action: action})
			sdkErr := requireSDKStatus(t, err, http.StatusConflict)
			assert.Contains(t, sdkErr.Message, apply.ID.String())
		}

		// Plans run alongside it.
		plan, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		assert.Equal(t, apply.BuildNumber+1, plan.BuildNumber, "rejected builds do not use up build numbers")
		got, err = env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		require.NotNil(t, got.ActiveBuildID)
		assert.Equal(t, apply.ID, *got.ActiveBuildID)
	})

	t.Run("Concurrent", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		const count = 4

		// Concurrent builds retry until each gets its own build number.
		plans := make([]codersdk.FoundationBuild, count)
		var eg errgroup.Group
		for i := range count {
			eg.Go(func() error {
				var err error
				plans[i], err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
					Action: codersdk.FoundationBuildActionPlan,
				})
				return err
			})
		}
		require.NoError(t, eg.Wait())
		numbers := make([]int32, 0, count)
		for _, plan := range plans {
			numbers = append(numbers, plan.BuildNumber)
		}
		assert.ElementsMatch(t, []int32{1, 2, 3, 4}, numbers)

		// Only one of several concurrent Applies takes the fence.
		errs := make([]error, count)
		for i := range count {
			eg.Go(func() error {
				_, errs[i] = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
					Action: codersdk.FoundationBuildActionApply,
				})
				return nil
			})
		}
		require.NoError(t, eg.Wait())
		var succeeded int
		for _, err := range errs {
			if err == nil {
				succeeded++
				continue
			}
			requireSDKStatus(t, err, http.StatusConflict)
		}
		assert.Equal(t, 1, succeeded)
	})

	t.Run("ApplyReviewedPlan", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		env.attachTemplate(t, f.ID)
		// Dependents do not matter when the Apply was reviewed.
		env.addDependentWorkspace(t, f.ID)

		plan, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)

		// The Plan must have succeeded.
		_, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:      codersdk.FoundationBuildActionApply,
			PlanBuildID: plan.ID,
		})
		requireSDKStatus(t, err, http.StatusBadRequest)
		succeedFoundationJob(t, env.db, plan.Job.ID)

		// The Plan's version is applied, even after a newer one is saved.
		newer := env.createVersion(t, f.ID)
		_, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:      codersdk.FoundationBuildActionApply,
			VersionID:   newer.ID,
			PlanBuildID: plan.ID,
		})
		requireSDKStatus(t, err, http.StatusBadRequest)

		apply, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:      codersdk.FoundationBuildActionApply,
			PlanBuildID: plan.ID,
		})
		require.NoError(t, err)
		assert.Equal(t, plan.FoundationVersionID, apply.FoundationVersionID)
		assert.Equal(t, plan.TemplateIDs, apply.TemplateIDs)
		assert.Equal(t, provisionerdserver.FoundationBuildJob{
			FoundationBuildID: apply.ID,
			PlanBuildID:       uuid.NullUUID{UUID: plan.ID, Valid: true},
		}, foundationJobInput(t, env.db, apply.Job.ID))
	})

	t.Run("ApplyRejectsInvalidPlan", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		other := env.createFoundation(t)

		otherPlan, err := env.owner.CreateFoundationBuild(ctx, other.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		succeedFoundationJob(t, env.db, otherPlan.Job.ID)
		state := env.seedFoundationState(t, f.ID, *f.LatestVersionID, terraformState(uuid.NewString(), 1))

		for _, planBuildID := range []uuid.UUID{uuid.New(), otherPlan.ID, state.ID} {
			_, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
				Action:      codersdk.FoundationBuildActionApply,
				PlanBuildID: planBuildID,
			})
			requireSDKStatus(t, err, http.StatusBadRequest)
		}
	})

	t.Run("ApplyRejectsStalePlan", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		versionID := *f.LatestVersionID

		// A Plan that ran before the current state was written is stale.
		stalePlan := dbgen.FoundationBuild(t, env.db, database.FoundationBuild{
			FoundationID:        f.ID,
			FoundationVersionID: versionID,
			Action:              database.FoundationBuildActionPlan,
		})
		succeedFoundationJob(t, env.db, stalePlan.JobID)
		state := env.seedFoundationState(t, f.ID, versionID, terraformState(uuid.NewString(), 1))
		_, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:      codersdk.FoundationBuildActionApply,
			PlanBuildID: stalePlan.ID,
		})
		requireSDKStatus(t, err, http.StatusConflict)

		// A Plan against the current state is not, until templates are
		// attached after it ran.
		currentPlan := dbgen.FoundationBuild(t, env.db, database.FoundationBuild{
			FoundationID:        f.ID,
			FoundationVersionID: versionID,
			Action:              database.FoundationBuildActionPlan,
			InputStateBuildID:   uuid.NullUUID{UUID: state.ID, Valid: true},
		})
		succeedFoundationJob(t, env.db, currentPlan.JobID)
		env.attachTemplate(t, f.ID)
		_, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:      codersdk.FoundationBuildActionApply,
			PlanBuildID: currentPlan.ID,
		})
		requireSDKStatus(t, err, http.StatusConflict)

		got, err := env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		assert.Nil(t, got.ActiveBuildID, "rejected Applies do not hold the fence")
	})

	t.Run("ApplyWithoutPlanDeniesDestructive", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		env.addDependentWorkspace(t, f.ID)

		apply, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionApply,
		})
		require.NoError(t, err)
		assert.True(t, foundationJobInput(t, env.db, apply.Job.ID).DenyDestructive)
		require.NoError(t, env.owner.CancelFoundationBuild(ctx, f.ID, apply.ID))

		apply, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:           codersdk.FoundationBuildActionApply,
			AllowDestructive: true,
		})
		require.NoError(t, err)
		assert.False(t, foundationJobInput(t, env.db, apply.Job.ID).DenyDestructive)

		// Without dependents there is nothing to protect.
		lone := env.createFoundation(t)
		apply, err = env.owner.CreateFoundationBuild(ctx, lone.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionApply,
		})
		require.NoError(t, err)
		assert.False(t, foundationJobInput(t, env.db, apply.Job.ID).DenyDestructive)
	})

	t.Run("NeedsReconciliationBlocksApplyAndDestroy", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		env.seedFoundationState(t, f.ID, *f.LatestVersionID, terraformState(uuid.NewString(), 1))
		env.interruptFoundation(t, f.ID, *f.LatestVersionID)

		for _, action := range []codersdk.FoundationBuildAction{codersdk.FoundationBuildActionApply, codersdk.FoundationBuildActionDestroy} {
			_, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{Action: action})
			requireSDKStatus(t, err, http.StatusConflict)
		}
		_, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		appliedVersion := *f.LatestVersionID

		_, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action:    codersdk.FoundationBuildActionDestroy,
			VersionID: appliedVersion,
		})
		requireSDKStatus(t, err, http.StatusBadRequest)

		// Nothing has been applied, so there is nothing to destroy.
		_, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionDestroy,
		})
		sdkErr := requireSDKStatus(t, err, http.StatusBadRequest)
		assert.Contains(t, sdkErr.Message, "no infrastructure to destroy")

		env.seedFoundationState(t, f.ID, appliedVersion, terraformState(uuid.NewString(), 1))
		env.createVersion(t, f.ID)
		env.addDependentWorkspace(t, f.ID)

		// Destroy protection keeps the infrastructure while workspaces
		// depend on it.
		_, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionDestroy,
		})
		sdkErr = requireSDKStatus(t, err, http.StatusConflict)
		assert.Contains(t, sdkErr.Message, "1 workspaces")

		_, err = env.owner.UpdateFoundation(ctx, f.ID, codersdk.UpdateFoundationRequest{
			PreventDestroyWithWorkspaces: ptr.Ref(false),
		})
		require.NoError(t, err)
		destroy, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionDestroy,
		})
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationBuildActionDestroy, destroy.Action)
		assert.Equal(t, appliedVersion, destroy.FoundationVersionID, "Destroy uses the version that produced the state")
		assert.False(t, destroy.DeleteOnSuccess)
		got, err := env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		require.NotNil(t, got.ActiveBuildID)
		assert.Equal(t, destroy.ID, *got.ActiveBuildID)
	})

	t.Run("Permissions", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		state := env.seedFoundationState(t, f.ID, *f.LatestVersionID, terraformState(uuid.NewString(), 1))

		editor := env.customRoleUser(t, policy.ActionRead, policy.ActionUpdate)
		plan, err := editor.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		// Editors see every attached template in the builds they create.
		assert.NotNil(t, plan.TemplateIDs)

		for _, action := range []codersdk.FoundationBuildAction{codersdk.FoundationBuildActionApply, codersdk.FoundationBuildActionDestroy} {
			_, err = editor.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{Action: action})
			requireSDKStatus(t, err, http.StatusForbidden)
		}
		_, err = editor.FoundationBuildState(ctx, f.ID, state.ID)
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = editor.ReconcileFoundation(ctx, f.ID, codersdk.ReconcileFoundationRequest{})
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = editor.DeleteFoundation(ctx, f.ID)
		requireSDKStatus(t, err, http.StatusForbidden)

		// Editors can read builds and cancel their Plans, but not Applies.
		builds, err := editor.FoundationBuilds(ctx, f.ID, codersdk.Pagination{})
		require.NoError(t, err)
		assert.Len(t, builds, 2)
		apply, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionApply,
		})
		require.NoError(t, err)
		err = editor.CancelFoundationBuild(ctx, f.ID, apply.ID)
		requireSDKStatus(t, err, http.StatusForbidden)
		require.NoError(t, editor.CancelFoundationBuild(ctx, f.ID, plan.ID))

		// Readers can only read.
		reader := env.customRoleUser(t, policy.ActionRead)
		_, err = reader.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = reader.FoundationBuild(ctx, f.ID, apply.ID)
		require.NoError(t, err)

		// Members who cannot read the foundation see nothing.
		memberClient, _ := coderdtest.CreateAnotherUser(t, env.owner.Client, env.ownerUser.OrganizationID)
		member := codersdk.NewExperimentalClient(memberClient)
		_, err = member.FoundationBuilds(ctx, f.ID, codersdk.Pagination{})
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = member.FoundationBuild(ctx, f.ID, apply.ID)
		requireSDKStatus(t, err, http.StatusNotFound)

		// Appliers can do everything but delete.
		applier := env.customRoleUser(t, policy.ActionRead, policy.ActionApply)
		require.NoError(t, applier.CancelFoundationBuild(ctx, f.ID, apply.ID))
		stateBytes, err := applier.FoundationBuildState(ctx, f.ID, state.ID)
		require.NoError(t, err)
		assert.NotEmpty(t, stateBytes)
	})

	t.Run("Cancel", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)

		apply, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionApply,
		})
		require.NoError(t, err)
		require.NoError(t, env.owner.CancelFoundationBuild(ctx, f.ID, apply.ID))

		canceled, err := env.owner.FoundationBuild(ctx, f.ID, apply.ID)
		require.NoError(t, err)
		assert.Equal(t, codersdk.ProvisionerJobCanceled, canceled.Job.Status)
		require.NotNil(t, canceled.StateDisposition)
		assert.Equal(t, codersdk.FoundationStateDispositionUnchanged, *canceled.StateDisposition)
		got, err := env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		assert.Nil(t, got.ActiveBuildID, "canceling a pending Apply releases the fence")

		err = env.owner.CancelFoundationBuild(ctx, f.ID, apply.ID)
		requireSDKStatus(t, err, http.StatusBadRequest)

		// Plans hold no state, so they get no disposition.
		plan, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		require.NoError(t, env.owner.CancelFoundationBuild(ctx, f.ID, plan.ID))
		canceled, err = env.owner.FoundationBuild(ctx, f.ID, plan.ID)
		require.NoError(t, err)
		assert.Equal(t, codersdk.ProvisionerJobCanceled, canceled.Job.Status)
		assert.Nil(t, canceled.StateDisposition)

		// A running build is only marked canceled. The provisioner reports
		// how it left the state.
		job := dbgen.ProvisionerJob(t, env.db, nil, database.ProvisionerJob{
			OrganizationID: env.ownerUser.OrganizationID,
			InitiatorID:    env.ownerUser.UserID,
			Provisioner:    database.ProvisionerTypeTerraform,
			Type:           database.ProvisionerJobTypeFoundationBuild,
			StartedAt:      sql.NullTime{Time: dbtime.Now(), Valid: true},
			WorkerID:       uuid.NullUUID{UUID: uuid.New(), Valid: true},
		})
		running := dbgen.FoundationBuild(t, env.db, database.FoundationBuild{
			FoundationID:        f.ID,
			FoundationVersionID: *f.LatestVersionID,
			Action:              database.FoundationBuildActionApply,
			JobID:               job.ID,
		})
		_, err = env.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
			FoundationID: f.ID,
			BuildID:      running.ID,
		})
		require.NoError(t, err)
		require.NoError(t, env.owner.CancelFoundationBuild(ctx, f.ID, running.ID))
		canceled, err = env.owner.FoundationBuild(ctx, f.ID, running.ID)
		require.NoError(t, err)
		assert.Equal(t, codersdk.ProvisionerJobCanceling, canceled.Job.Status)
		assert.Nil(t, canceled.StateDisposition)
		got, err = env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		require.NotNil(t, got.ActiveBuildID)
		assert.Equal(t, running.ID, *got.ActiveBuildID)
	})

	t.Run("CancelMetrics", func(t *testing.T) {
		t.Parallel()
		reg := prometheus.NewRegistry()
		metrics := provisionerdserver.NewMetrics(testutil.Logger(t))
		require.NoError(t, metrics.Register(reg))
		env := newFoundationsTestEnvWith(t, func(o *coderdtest.Options) {
			o.ProvisionerdServerMetrics = metrics
		})
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		requireCanceledCounts := func(want ...database.FoundationBuildAction) {
			t.Helper()
			series, err := promtest.GatherAndCount(reg, "coderd_foundation_builds_total")
			require.NoError(t, err)
			require.Equal(t, len(want), series)
			for _, action := range want {
				require.Equal(t, 1, promhelp.CounterValue(t, reg, "coderd_foundation_builds_total", prometheus.Labels{
					"action": string(action),
					"result": foundation.BuildResultCanceled,
				}), "action %s", action)
			}
		}

		// Canceling a pending build completes its job, so the API counts
		// it.
		apply, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionApply,
		})
		require.NoError(t, err)
		require.NoError(t, env.owner.CancelFoundationBuild(ctx, f.ID, apply.ID))
		requireCanceledCounts(database.FoundationBuildActionApply)

		plan, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		require.NoError(t, env.owner.CancelFoundationBuild(ctx, f.ID, plan.ID))
		requireCanceledCounts(database.FoundationBuildActionApply, database.FoundationBuildActionPlan)

		// A rejected second cancel counts nothing.
		err = env.owner.CancelFoundationBuild(ctx, f.ID, plan.ID)
		requireSDKStatus(t, err, http.StatusBadRequest)
		requireCanceledCounts(database.FoundationBuildActionApply, database.FoundationBuildActionPlan)

		// A running build is counted once the provisioner reports how it
		// stopped, not when it is asked to cancel.
		job := dbgen.ProvisionerJob(t, env.db, nil, database.ProvisionerJob{
			OrganizationID: env.ownerUser.OrganizationID,
			InitiatorID:    env.ownerUser.UserID,
			Provisioner:    database.ProvisionerTypeTerraform,
			Type:           database.ProvisionerJobTypeFoundationBuild,
			StartedAt:      sql.NullTime{Time: dbtime.Now(), Valid: true},
			WorkerID:       uuid.NullUUID{UUID: uuid.New(), Valid: true},
		})
		running := dbgen.FoundationBuild(t, env.db, database.FoundationBuild{
			FoundationID:        f.ID,
			FoundationVersionID: *f.LatestVersionID,
			Action:              database.FoundationBuildActionDestroy,
			JobID:               job.ID,
		})
		_, err = env.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
			FoundationID: f.ID,
			BuildID:      running.ID,
		})
		require.NoError(t, err)
		require.NoError(t, env.owner.CancelFoundationBuild(ctx, f.ID, running.ID))
		requireCanceledCounts(database.FoundationBuildActionApply, database.FoundationBuildActionPlan)
	})

	t.Run("Logs", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)

		plan, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		_, err = env.db.InsertProvisionerJobLogs(ctx, database.InsertProvisionerJobLogsParams{
			JobID:     plan.Job.ID,
			CreatedAt: []time.Time{dbtime.Now(), dbtime.Now()},
			Source:    []database.LogSource{database.LogSourceProvisioner, database.LogSourceProvisioner},
			Level:     []database.LogLevel{database.LogLevelInfo, database.LogLevelInfo},
			Stage:     []string{"Planning", "Planning"},
			Output:    []string{"terraform init", "terraform plan"},
		})
		require.NoError(t, err)
		succeedFoundationJob(t, env.db, plan.Job.ID)

		logs, closer, err := env.owner.FoundationBuildLogsAfter(ctx, f.ID, plan.ID, 0)
		require.NoError(t, err)
		defer closer.Close()
		var outputs []string
		for log := range logs {
			outputs = append(outputs, log.Output)
		}
		assert.Equal(t, []string{"terraform init", "terraform plan"}, outputs)
	})

	t.Run("State", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		state := terraformState(uuid.NewString(), 3)
		applied := env.seedFoundationState(t, f.ID, *f.LatestVersionID, state)

		got, err := env.owner.FoundationBuildState(ctx, f.ID, applied.ID)
		require.NoError(t, err)
		assert.JSONEq(t, state, string(got))

		plan, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionPlan,
		})
		require.NoError(t, err)
		_, err = env.owner.FoundationBuildState(ctx, f.ID, plan.ID)
		requireSDKStatus(t, err, http.StatusNotFound)
	})

	t.Run("ExperimentDisabled", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, nil)
		_ = coderdtest.CreateFirstUser(t, client)
		exp := codersdk.NewExperimentalClient(client)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := exp.FoundationBuilds(ctx, uuid.New(), codersdk.Pagination{})
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = exp.CreateFoundationBuild(ctx, uuid.New(), codersdk.CreateFoundationBuildRequest{Action: codersdk.FoundationBuildActionPlan})
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = exp.DeleteFoundation(ctx, uuid.New())
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = exp.ReconcileFoundation(ctx, uuid.New(), codersdk.ReconcileFoundationRequest{})
		requireSDKStatus(t, err, http.StatusForbidden)
	})
}

func TestDeleteFoundation(t *testing.T) {
	t.Parallel()

	t.Run("WithoutState", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		attached := env.attachTemplate(t, f.ID)

		env.auditor.ResetLogs()
		build, err := env.owner.DeleteFoundation(ctx, f.ID)
		require.NoError(t, err)
		assert.Nil(t, build)

		_, err = env.owner.Foundation(ctx, f.ID)
		requireSDKStatus(t, err, http.StatusNotFound)
		template, err := env.db.GetTemplateByID(ctx, attached.ID)
		require.NoError(t, err)
		assert.False(t, template.FoundationID.Valid, "deleting a foundation detaches its templates")

		require.Len(t, env.auditor.AuditLogs(), 1)
		auditLog := env.auditor.AuditLogs()[0]
		assert.Equal(t, database.AuditActionDelete, auditLog.Action)
		assert.Equal(t, database.ResourceTypeFoundation, auditLog.ResourceType)
		assert.Equal(t, f.ID, auditLog.ResourceID)
		assert.Equal(t, int32(http.StatusNoContent), auditLog.StatusCode)

		// The name is free again.
		_, err = env.owner.CreateFoundation(ctx, env.ownerUser.OrganizationID, codersdk.CreateFoundationRequest{Name: f.Name})
		require.NoError(t, err)
	})

	t.Run("WithStateQueuesDestroy", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		env.seedFoundationState(t, f.ID, *f.LatestVersionID, terraformState(uuid.NewString(), 1))

		env.auditor.ResetLogs()
		build, err := env.owner.DeleteFoundation(ctx, f.ID)
		require.NoError(t, err)
		require.NotNil(t, build)
		assert.Equal(t, codersdk.FoundationBuildActionDestroy, build.Action)
		assert.True(t, build.DeleteOnSuccess)

		// The foundation stays until the Destroy succeeds.
		got, err := env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		require.NotNil(t, got.ActiveBuildID)
		assert.Equal(t, build.ID, *got.ActiveBuildID)

		require.Len(t, env.auditor.AuditLogs(), 1)
		auditLog := env.auditor.AuditLogs()[0]
		assert.Equal(t, database.AuditActionCreate, auditLog.Action)
		assert.Equal(t, database.ResourceTypeFoundationBuild, auditLog.ResourceType)
		assert.Equal(t, build.ID, auditLog.ResourceID)
		assert.Equal(t, int32(http.StatusAccepted), auditLog.StatusCode)

		// An active build blocks deletion.
		_, err = env.owner.DeleteFoundation(ctx, f.ID)
		requireSDKStatus(t, err, http.StatusConflict)
	})

	t.Run("ActiveBuild", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)

		_, err := env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionApply,
		})
		require.NoError(t, err)
		env.auditor.ResetLogs()
		_, err = env.owner.DeleteFoundation(ctx, f.ID)
		requireSDKStatus(t, err, http.StatusConflict)
		require.Len(t, env.auditor.AuditLogs(), 1)
		assert.Equal(t, database.AuditActionDelete, env.auditor.AuditLogs()[0].Action)
		assert.Equal(t, int32(http.StatusConflict), env.auditor.AuditLogs()[0].StatusCode)

		_, err = env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
	})

	t.Run("DestroyProtection", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		env.seedFoundationState(t, f.ID, *f.LatestVersionID, terraformState(uuid.NewString(), 1))
		env.addDependentWorkspace(t, f.ID)

		_, err := env.owner.DeleteFoundation(ctx, f.ID)
		requireSDKStatus(t, err, http.StatusConflict)
	})

	t.Run("DestroyProtectionWithoutState", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		env.addDependentWorkspace(t, f.ID)

		_, err := env.owner.DeleteFoundation(ctx, f.ID)
		requireSDKStatus(t, err, http.StatusConflict)
		_, err = env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)

		off := false
		_, err = env.owner.UpdateFoundation(ctx, f.ID, codersdk.UpdateFoundationRequest{PreventDestroyWithWorkspaces: &off})
		require.NoError(t, err)
		build, err := env.owner.DeleteFoundation(ctx, f.ID)
		require.NoError(t, err)
		assert.Nil(t, build)
	})

	t.Run("RequiresApplyToDestroy", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		withState := env.createFoundation(t)
		env.seedFoundationState(t, withState.ID, *withState.LatestVersionID, terraformState(uuid.NewString(), 1))
		withoutState := env.createFoundation(t)

		deleter := env.customRoleUser(t, policy.ActionRead, policy.ActionDelete)
		_, err := deleter.DeleteFoundation(ctx, withState.ID)
		requireSDKStatus(t, err, http.StatusForbidden)
		build, err := deleter.DeleteFoundation(ctx, withoutState.ID)
		require.NoError(t, err)
		assert.Nil(t, build)
	})
}

func TestReconcileFoundation(t *testing.T) {
	t.Parallel()

	t.Run("NotNeeded", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)

		_, err := env.owner.ReconcileFoundation(ctx, f.ID, codersdk.ReconcileFoundationRequest{})
		requireSDKStatus(t, err, http.StatusConflict)
	})

	t.Run("KeepState", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		state := env.seedFoundationState(t, f.ID, *f.LatestVersionID, terraformState(uuid.NewString(), 1))
		env.interruptFoundation(t, f.ID, *f.LatestVersionID)

		env.auditor.ResetLogs()
		reconciled, err := env.owner.ReconcileFoundation(ctx, f.ID, codersdk.ReconcileFoundationRequest{})
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationStatusFailed, reconciled.Status)
		require.NotNil(t, reconciled.StateBuildID)
		assert.Equal(t, state.ID, *reconciled.StateBuildID)

		require.Len(t, env.auditor.AuditLogs(), 1)
		auditLog := env.auditor.AuditLogs()[0]
		assert.Equal(t, database.AuditActionWrite, auditLog.Action)
		assert.Equal(t, database.ResourceTypeFoundation, auditLog.ResourceType)
		assert.Equal(t, f.ID, auditLog.ResourceID)
		var fields struct {
			StateReplaced bool       `json:"state_replaced"`
			StateBuildID  *uuid.UUID `json:"state_build_id"`
		}
		require.NoError(t, json.Unmarshal(auditLog.AdditionalFields, &fields))
		assert.False(t, fields.StateReplaced)
		require.NotNil(t, fields.StateBuildID)
		assert.Equal(t, state.ID, *fields.StateBuildID)

		// Apply works again.
		_, err = env.owner.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
			Action: codersdk.FoundationBuildActionApply,
		})
		require.NoError(t, err)
	})

	t.Run("ReplaceState", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		lineage := uuid.NewString()
		env.seedFoundationState(t, f.ID, *f.LatestVersionID, terraformState(lineage, 1))
		interrupted := env.interruptFoundation(t, f.ID, *f.LatestVersionID)

		for _, state := range []string{
			`not json`,
			`[]`,
			`{"lineage": "` + lineage + `"}`,
			`{"version": 4}`,
		} {
			_, err := env.owner.ReconcileFoundation(ctx, f.ID, codersdk.ReconcileFoundationRequest{State: []byte(state)})
			requireSDKStatus(t, err, http.StatusBadRequest)
		}
		// State from another deployment is rejected.
		_, err := env.owner.ReconcileFoundation(ctx, f.ID, codersdk.ReconcileFoundationRequest{
			State: []byte(terraformState(uuid.NewString(), 2)),
		})
		requireSDKStatus(t, err, http.StatusBadRequest)

		replacement := terraformState(lineage, 2)
		reconciled, err := env.owner.ReconcileFoundation(ctx, f.ID, codersdk.ReconcileFoundationRequest{
			State: []byte(replacement),
		})
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationStatusFailed, reconciled.Status)
		require.NotNil(t, reconciled.StateBuildID)
		assert.Equal(t, interrupted.ID, *reconciled.StateBuildID)

		got, err := env.owner.FoundationBuildState(ctx, f.ID, interrupted.ID)
		require.NoError(t, err)
		assert.JSONEq(t, replacement, string(got))

		_, err = env.owner.ReconcileFoundation(ctx, f.ID, codersdk.ReconcileFoundationRequest{})
		requireSDKStatus(t, err, http.StatusConflict)
	})

	t.Run("ReplaceStateOfFirstApply", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		// The first Apply was interrupted, so there is no lineage to keep.
		interrupted := env.interruptFoundation(t, f.ID, *f.LatestVersionID)

		reconciled, err := env.owner.ReconcileFoundation(ctx, f.ID, codersdk.ReconcileFoundationRequest{
			State: []byte(terraformState(uuid.NewString(), 1)),
		})
		require.NoError(t, err)
		require.NotNil(t, reconciled.StateBuildID)
		assert.Equal(t, interrupted.ID, *reconciled.StateBuildID)
	})
}
