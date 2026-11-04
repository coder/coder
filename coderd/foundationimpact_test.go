package coderd_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// consumerFiles is a template that reads two foundation outputs.
var consumerFiles = map[string]string{
	"main.tf": `
data "coder_foundation" "current" {}

resource "coder_agent" "dev" {
  env = {
    NAMESPACE = data.coder_foundation.current.outputs.namespace
    REGISTRY  = data.coder_foundation.current.outputs["registry"]
  }
}
`,
}

// consumerTemplate creates a template whose active version was imported from
// an archive of files, and attaches it to the foundation unless foundationID
// is uuid.Nil.
func (e foundationsTestEnv) consumerTemplate(t *testing.T, name string, foundationID uuid.UUID, files map[string]string) (database.Template, database.TemplateVersion) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	template := dbgen.Template(t, e.db, database.Template{
		OrganizationID: e.ownerUser.OrganizationID,
		CreatedBy:      e.ownerUser.UserID,
		Name:           name,
	})
	version := e.templateVersion(t, template.ID, files)
	require.NoError(t, e.db.UpdateTemplateActiveVersionByID(ctx, database.UpdateTemplateActiveVersionByIDParams{
		ID:              template.ID,
		ActiveVersionID: version.ID,
		UpdatedAt:       dbtime.Now(),
	}))
	if foundationID != uuid.Nil {
		require.NoError(t, e.db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
			ID:           template.ID,
			FoundationID: uuid.NullUUID{UUID: foundationID, Valid: true},
			UpdatedAt:    dbtime.Now(),
		}))
	}
	template, err := e.db.GetTemplateByID(ctx, template.ID)
	require.NoError(t, err)
	return template, version
}

// templateVersion imports a version of the template from an archive of
// files.
func (e foundationsTestEnv) templateVersion(t *testing.T, templateID uuid.UUID, files map[string]string) database.TemplateVersion {
	t.Helper()

	now := dbtime.Now()
	file := dbgen.File(t, e.db, database.File{
		Hash:      uuid.NewString(),
		CreatedBy: e.ownerUser.UserID,
		Data:      foundationArchive(t, files),
	})
	job := dbgen.ProvisionerJob(t, e.db, nil, database.ProvisionerJob{
		OrganizationID: e.ownerUser.OrganizationID,
		InitiatorID:    e.ownerUser.UserID,
		FileID:         file.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
		CompletedAt:    sql.NullTime{Time: now, Valid: true},
	})
	return dbgen.TemplateVersion(t, e.db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{UUID: templateID, Valid: true},
		OrganizationID: e.ownerUser.OrganizationID,
		CreatedBy:      e.ownerUser.UserID,
		JobID:          job.ID,
	})
}

// workspace creates a workspace of the template, owned by the first user,
// whose only build is a succeeded transition of the version with state
// paired with stateSnapshot.
func (e foundationsTestEnv) workspace(t *testing.T, templateID, versionID uuid.UUID, transition database.WorkspaceTransition, stateSnapshot uuid.NullUUID) {
	t.Helper()

	ws := dbgen.Workspace(t, e.db, database.WorkspaceTable{
		OwnerID:        e.ownerUser.UserID,
		OrganizationID: e.ownerUser.OrganizationID,
		TemplateID:     templateID,
	})
	job := dbgen.ProvisionerJob(t, e.db, nil, database.ProvisionerJob{
		OrganizationID: e.ownerUser.OrganizationID,
		InitiatorID:    e.ownerUser.UserID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		CompletedAt:    sql.NullTime{Time: dbtime.Now(), Valid: true},
	})
	dbgen.WorkspaceBuild(t, e.db, database.WorkspaceBuild{
		WorkspaceID:               ws.ID,
		TemplateVersionID:         versionID,
		BuildNumber:               1,
		Transition:                transition,
		InitiatorID:               e.ownerUser.UserID,
		JobID:                     job.ID,
		StateFoundationSnapshotID: stateSnapshot,
	})
}

// seedFoundationApply records a successful Apply of the version that covered
// templateIDs and published a snapshot, as a provisioner would.
func (e foundationsTestEnv) seedFoundationApply(t *testing.T, foundationID, versionID uuid.UUID, templateIDs []uuid.UUID) (database.FoundationBuild, uuid.NullUUID) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	current, err := e.db.GetFoundationByID(ctx, foundationID)
	require.NoError(t, err)
	build := dbgen.FoundationBuild(t, e.db, database.FoundationBuild{
		FoundationID:        foundationID,
		FoundationVersionID: versionID,
		Action:              database.FoundationBuildActionApply,
		InitiatorID:         e.ownerUser.UserID,
		TemplateIDs:         templateIDs,
		InputStateBuildID:   current.StateBuildID,
	})
	succeedFoundationJob(t, e.db, build.JobID)
	snapshot := dbgen.FoundationOutputSnapshot(t, e.db, database.FoundationOutputSnapshot{
		FoundationID: foundationID,
		BuildID:      build.ID,
		TemplateIDs:  templateIDs,
	})
	_, err = e.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: foundationID,
		BuildID:      build.ID,
	})
	require.NoError(t, err)
	_, err = e.db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		FoundationID:     foundationID,
		BuildID:          build.ID,
		Status:           database.FoundationStatusApplied,
		StateBuildID:     uuid.NullUUID{UUID: build.ID, Valid: true},
		OutputSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
	})
	require.NoError(t, err)
	return build, uuid.NullUUID{UUID: snapshot.ID, Valid: true}
}

// seedFoundationPlan records a successful Plan of the version that ran
// against inputStateBuildID with templateIDs attached.
func (e foundationsTestEnv) seedFoundationPlan(t *testing.T, foundationID, versionID uuid.UUID, inputStateBuildID uuid.NullUUID, templateIDs []uuid.UUID, summary codersdk.FoundationPlanSummary) database.FoundationBuild {
	t.Helper()

	raw, err := json.Marshal(summary)
	require.NoError(t, err)
	build := dbgen.FoundationBuild(t, e.db, database.FoundationBuild{
		FoundationID:        foundationID,
		FoundationVersionID: versionID,
		Action:              database.FoundationBuildActionPlan,
		InitiatorID:         e.ownerUser.UserID,
		TemplateIDs:         templateIDs,
		InputStateBuildID:   inputStateBuildID,
		PlanSummary:         pqtype.NullRawMessage{RawMessage: raw, Valid: true},
	})
	succeedFoundationJob(t, e.db, build.JobID)
	return build
}

// breakingPlanSummary replaces a resource, updates the namespace output, and
// adds an output.
func breakingPlanSummary() codersdk.FoundationPlanSummary {
	return codersdk.FoundationPlanSummary{
		ResourceChanges: []codersdk.FoundationResourceChange{
			{Address: "kubernetes_namespace.shared", Actions: []string{"delete", "create"}},
			{Address: "kubernetes_network_policy.egress", Actions: []string{"update"}},
		},
		OutputChanges: []codersdk.FoundationOutputChange{
			{Name: "namespace", Actions: []string{"update"}},
			{Name: "registry", Actions: []string{"no-op"}},
			{Name: "cache_url", Actions: []string{"create"}},
		},
	}
}

func TestFoundationImpact(t *testing.T) {
	t.Parallel()

	t.Run("ApplyWithCurrentPlan", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)

		consumer, consumerVersion := env.consumerTemplate(t, "consumer", f.ID, consumerFiles)
		unrelated, _ := env.consumerTemplate(t, "unrelated", f.ID, map[string]string{
			"main.tf": `
data "coder_foundation" "current" {}
locals {
  registry = data.coder_foundation.current.outputs.registry
}
`,
		})
		templateIDs := []uuid.UUID{consumer.ID, unrelated.ID}
		stateBuild, snapshot := env.seedFoundationApply(t, f.ID, *f.LatestVersionID, templateIDs)
		env.workspace(t, consumer.ID, consumerVersion.ID, database.WorkspaceTransitionStart, snapshot)
		env.workspace(t, consumer.ID, consumerVersion.ID, database.WorkspaceTransitionStop, snapshot)

		next := env.createVersion(t, f.ID)
		summary := breakingPlanSummary()
		// An older Plan of the same version is superseded by the newer one.
		env.seedFoundationPlan(t, f.ID, next.ID, uuid.NullUUID{UUID: stateBuild.ID, Valid: true}, templateIDs, codersdk.FoundationPlanSummary{})
		plan := env.seedFoundationPlan(t, f.ID, next.ID, uuid.NullUUID{UUID: stateBuild.ID, Valid: true}, templateIDs, summary)

		impact, err := env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, uuid.Nil)
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationBuildActionApply, impact.Action)
		assert.Equal(t, next.ID, impact.VersionID, "Apply defaults to the latest version")
		require.NotNil(t, impact.PlanBuildID)
		assert.Equal(t, plan.ID, *impact.PlanBuildID)
		assert.Equal(t, summary.ResourceChanges, impact.ResourceChanges)
		assert.Equal(t, summary.OutputChanges, impact.OutputChanges)
		assert.Equal(t, []codersdk.FoundationImpactTemplate{
			{TemplateID: consumer.ID, TemplateName: consumer.Name, Associated: true, InLastApply: true, Running: 1, Stopped: 1},
		}, impact.Templates)
		// Only the updated namespace output can break consumers, and only the
		// consumer reads it. The unrelated template reads an unchanged output.
		assert.Equal(t, []codersdk.FoundationOutputReference{{
			TemplateID:        consumer.ID,
			TemplateVersionID: consumerVersion.ID,
			OutputNames:       []string{"namespace"},
			Resolved:          true,
		}}, impact.References)
		assert.False(t, impact.DestroyBlocked)

		// The applied version has no Plan, so its changes are unknown.
		impact, err = env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, *f.LatestVersionID)
		require.NoError(t, err)
		assert.Equal(t, *f.LatestVersionID, impact.VersionID)
		assert.Nil(t, impact.PlanBuildID)
		assert.Empty(t, impact.ResourceChanges)
		assert.Empty(t, impact.OutputChanges)
		assert.Empty(t, impact.References)
		assert.Len(t, impact.Templates, 1)
	})

	t.Run("BreakingOutputChanges", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)

		// consumer reads namespace and registry.
		consumer, consumerVersion := env.consumerTemplate(t, "consumer", f.ID, consumerFiles)
		// remover reads an output the Plan removes.
		remover, removerVersion := env.consumerTemplate(t, "remover", f.ID, map[string]string{
			"main.tf": `
data "coder_foundation" "current" {}
locals {
  cache = data.coder_foundation.current.outputs.cache_url
}
`,
		})
		templateIDs := []uuid.UUID{consumer.ID, remover.ID}
		stateBuild, _ := env.seedFoundationApply(t, f.ID, *f.LatestVersionID, templateIDs)
		next := env.createVersion(t, f.ID)
		// The Plan keeps every value but changes the contract: namespace
		// changes type, registry becomes sensitive, and cache_url is removed.
		summary := codersdk.FoundationPlanSummary{
			ResourceChanges: []codersdk.FoundationResourceChange{},
			OutputChanges: []codersdk.FoundationOutputChange{
				{Name: "namespace", Actions: []string{"no-op"}, TypeChanged: true},
				{Name: "registry", Actions: []string{"no-op"}, Sensitive: true, SensitivityChanged: true},
				{Name: "cache_url", Actions: []string{"delete"}},
			},
		}
		env.seedFoundationPlan(t, f.ID, next.ID, uuid.NullUUID{UUID: stateBuild.ID, Valid: true}, templateIDs, summary)

		impact, err := env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, next.ID)
		require.NoError(t, err)
		require.NotNil(t, impact.PlanBuildID)
		assert.Equal(t, summary.OutputChanges, impact.OutputChanges)
		assert.Equal(t, []codersdk.FoundationOutputReference{
			{
				TemplateID:        consumer.ID,
				TemplateVersionID: consumerVersion.ID,
				OutputNames:       []string{"namespace", "registry"},
				Resolved:          true,
			},
			{
				TemplateID:        remover.ID,
				TemplateVersionID: removerVersion.ID,
				OutputNames:       []string{"cache_url"},
				Resolved:          true,
			},
		}, impact.References)
	})

	t.Run("ApplyWithoutCurrentPlan", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		consumer, consumerVersion := env.consumerTemplate(t, "consumer", f.ID, consumerFiles)
		templateIDs := []uuid.UUID{consumer.ID}
		next := env.createVersion(t, f.ID)

		requireUnknownChanges := func(t *testing.T) {
			t.Helper()
			impact, err := env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, next.ID)
			require.NoError(t, err)
			assert.Equal(t, next.ID, impact.VersionID)
			assert.Nil(t, impact.PlanBuildID)
			// Empty lists, not null, so clients can tell unknown from an
			// error by PlanBuildID alone.
			assert.NotNil(t, impact.ResourceChanges)
			assert.Empty(t, impact.ResourceChanges)
			assert.NotNil(t, impact.OutputChanges)
			assert.Empty(t, impact.OutputChanges)
			assert.NotNil(t, impact.References)
			assert.Empty(t, impact.References)
		}

		// No Plan of the version at all.
		requireUnknownChanges(t)

		// A Plan against the empty state of a never-applied foundation is
		// current until the first Apply.
		neverApplied := env.seedFoundationPlan(t, f.ID, next.ID, uuid.NullUUID{}, templateIDs, breakingPlanSummary())
		impact, err := env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, next.ID)
		require.NoError(t, err)
		require.NotNil(t, impact.PlanBuildID)
		assert.Equal(t, neverApplied.ID, *impact.PlanBuildID)

		// Once the state moves on, that Plan is stale, and so is one
		// against an older state.
		first, _ := env.seedFoundationApply(t, f.ID, *f.LatestVersionID, templateIDs)
		requireUnknownChanges(t)
		_, snapshot := env.seedFoundationApply(t, f.ID, *f.LatestVersionID, templateIDs)
		env.workspace(t, consumer.ID, consumerVersion.ID, database.WorkspaceTransitionStart, snapshot)
		env.seedFoundationPlan(t, f.ID, next.ID, uuid.NullUUID{UUID: first.ID, Valid: true}, templateIDs, breakingPlanSummary())
		requireUnknownChanges(t)

		// A Plan that ran with different templates attached describes a
		// different Apply, which creating the build would reject.
		current, err := env.owner.Foundation(ctx, f.ID)
		require.NoError(t, err)
		require.NotNil(t, current.StateBuildID)
		env.seedFoundationPlan(t, f.ID, next.ID, uuid.NullUUID{UUID: *current.StateBuildID, Valid: true}, []uuid.UUID{}, breakingPlanSummary())
		requireUnknownChanges(t)
	})

	t.Run("Templates", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		other := env.createFoundation(t)

		// kept stays attached and covered.
		kept, keptVersion := env.consumerTemplate(t, "kept", f.ID, consumerFiles)
		// dropped was covered by the last Apply, then detached. It has no
		// workspaces but still loses coverage at the next Apply.
		dropped, _ := env.consumerTemplate(t, "dropped", uuid.Nil, consumerFiles)
		// switched was covered, then moved to another foundation. Its
		// workspace's state was built with this foundation, so it is
		// retained and loses coverage.
		switched, switchedVersion := env.consumerTemplate(t, "switched", other.ID, consumerFiles)
		// retained was detached before the last Apply, but its stopped
		// workspace's state still pairs with an older snapshot.
		retained, retainedVersion := env.consumerTemplate(t, "retained", uuid.Nil, consumerFiles)
		// pending was attached after the last Apply and has no workspaces.
		env.consumerTemplate(t, "pending", f.ID, consumerFiles)
		// emptyCovered is attached and covered, without workspaces.
		emptyCovered, _ := env.consumerTemplate(t, "empty-covered", f.ID, consumerFiles)

		_, oldSnapshot := env.seedFoundationApply(t, f.ID, *f.LatestVersionID, []uuid.UUID{kept.ID, retained.ID})
		env.workspace(t, retained.ID, retainedVersion.ID, database.WorkspaceTransitionStop, oldSnapshot)
		_, snapshot := env.seedFoundationApply(t, f.ID, *f.LatestVersionID, []uuid.UUID{kept.ID, dropped.ID, switched.ID, emptyCovered.ID})
		env.workspace(t, kept.ID, keptVersion.ID, database.WorkspaceTransitionStart, snapshot)
		env.workspace(t, switched.ID, switchedVersion.ID, database.WorkspaceTransitionStart, snapshot)

		want := []codersdk.FoundationImpactTemplate{
			{TemplateID: dropped.ID, TemplateName: dropped.Name, Associated: false, InLastApply: true},
			{TemplateID: kept.ID, TemplateName: kept.Name, Associated: true, InLastApply: true, Running: 1},
			{TemplateID: retained.ID, TemplateName: retained.Name, Associated: false, InLastApply: false, Stopped: 1},
			{TemplateID: switched.ID, TemplateName: switched.Name, Associated: false, InLastApply: true, Running: 1},
		}
		impact, err := env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, uuid.Nil)
		require.NoError(t, err)
		assert.Equal(t, want, impact.Templates)

		impact, err = env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionDestroy, uuid.Nil)
		require.NoError(t, err)
		assert.Equal(t, want, impact.Templates)
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		applied := *f.LatestVersionID
		consumer, consumerVersion := env.consumerTemplate(t, "consumer", f.ID, consumerFiles)
		templateIDs := []uuid.UUID{consumer.ID}

		// Nothing to destroy before the first Apply.
		_, err := env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionDestroy, uuid.Nil)
		requireSDKStatus(t, err, http.StatusBadRequest)

		stateBuild, snapshot := env.seedFoundationApply(t, f.ID, applied, templateIDs)
		next := env.createVersion(t, f.ID)
		env.seedFoundationPlan(t, f.ID, applied, uuid.NullUUID{UUID: stateBuild.ID, Valid: true}, templateIDs, breakingPlanSummary())

		// Destroy protection is on by default, but nothing depends on the
		// foundation yet.
		impact, err := env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionDestroy, uuid.Nil)
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationBuildActionDestroy, impact.Action)
		assert.Equal(t, applied, impact.VersionID, "Destroy uses the version that produced the state, not the latest")
		assert.NotEqual(t, next.ID, impact.VersionID)
		assert.False(t, impact.DestroyBlocked)
		// Destroy deletes everything, so a Plan's changes do not apply.
		assert.Nil(t, impact.PlanBuildID)
		assert.Empty(t, impact.ResourceChanges)
		assert.Empty(t, impact.OutputChanges)
		assert.Empty(t, impact.References)

		env.workspace(t, consumer.ID, consumerVersion.ID, database.WorkspaceTransitionStart, snapshot)
		impact, err = env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionDestroy, uuid.Nil)
		require.NoError(t, err)
		assert.True(t, impact.DestroyBlocked)
		assert.Equal(t, []codersdk.FoundationImpactTemplate{
			{TemplateID: consumer.ID, TemplateName: consumer.Name, Associated: true, InLastApply: true, Running: 1},
		}, impact.Templates)

		// Apply never reports destroy protection.
		impact, err = env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, uuid.Nil)
		require.NoError(t, err)
		assert.False(t, impact.DestroyBlocked)

		// Destroy rejects a version, like creating the build does.
		_, err = env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionDestroy, applied)
		sdkErr := requireSDKStatus(t, err, http.StatusBadRequest)
		require.Len(t, sdkErr.Validations, 1)
		assert.Equal(t, "version_id", sdkErr.Validations[0].Field)

		_, err = env.owner.UpdateFoundation(ctx, f.ID, codersdk.UpdateFoundationRequest{
			PreventDestroyWithWorkspaces: ptr.Ref(false),
		})
		require.NoError(t, err)
		impact, err = env.owner.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionDestroy, uuid.Nil)
		require.NoError(t, err)
		assert.False(t, impact.DestroyBlocked)
		assert.Len(t, impact.Templates, 1, "workspaces are still listed without protection")
	})

	t.Run("InvalidRequests", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		other := env.createFoundation(t)

		for _, tc := range []struct {
			name  string
			query string
			field string
		}{
			{name: "MissingAction", query: "", field: "action"},
			{name: "PlanAction", query: "action=plan", field: "action"},
			{name: "InvalidVersion", query: "action=apply&version_id=latest", field: "version_id"},
			{name: "UnknownParam", query: "action=apply&plan_build_id=" + uuid.NewString(), field: "plan_build_id"},
			{name: "OtherFoundationVersion", query: "action=apply&version_id=" + other.LatestVersionID.String(), field: "version_id"},
		} {
			res, err := env.owner.Request(ctx, http.MethodGet, "/api/experimental/foundations/"+f.ID.String()+"/impact?"+tc.query, nil)
			require.NoError(t, err, tc.name)
			sdkErr := requireSDKStatus(t, codersdk.ReadBodyAsError(res), http.StatusBadRequest)
			_ = res.Body.Close()
			require.NotEmpty(t, sdkErr.Validations, tc.name)
			assert.Equal(t, tc.field, sdkErr.Validations[0].Field, tc.name)
		}
	})

	t.Run("Permissions", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		consumer, consumerVersion := env.consumerTemplate(t, "consumer", f.ID, consumerFiles)
		templateIDs := []uuid.UUID{consumer.ID}
		stateBuild, snapshot := env.seedFoundationApply(t, f.ID, *f.LatestVersionID, templateIDs)
		env.workspace(t, consumer.ID, consumerVersion.ID, database.WorkspaceTransitionStart, snapshot)
		next := env.createVersion(t, f.ID)
		plan := env.seedFoundationPlan(t, f.ID, next.ID, uuid.NullUUID{UUID: stateBuild.ID, Valid: true}, templateIDs, breakingPlanSummary())

		// Members cannot read foundations.
		member, _ := coderdtest.CreateAnotherUser(t, env.owner.Client, env.ownerUser.OrganizationID)
		_, err := codersdk.NewExperimentalClient(member).FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, uuid.Nil)
		requireSDKStatus(t, err, http.StatusNotFound)

		// Foundation readers see every dependent workspace and reference,
		// including ones they cannot read themselves.
		reader := env.customRoleUser(t, policy.ActionRead)
		workspaces, err := reader.Workspaces(ctx, codersdk.WorkspaceFilter{})
		require.NoError(t, err)
		require.Zero(t, workspaces.Count, "the reader cannot read the workspace")

		impact, err := reader.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionApply, uuid.Nil)
		require.NoError(t, err)
		require.NotNil(t, impact.PlanBuildID)
		assert.Equal(t, plan.ID, *impact.PlanBuildID)
		assert.Equal(t, []codersdk.FoundationImpactTemplate{
			{TemplateID: consumer.ID, TemplateName: consumer.Name, Associated: true, InLastApply: true, Running: 1},
		}, impact.Templates)
		assert.Equal(t, []codersdk.FoundationOutputReference{{
			TemplateID:        consumer.ID,
			TemplateVersionID: consumerVersion.ID,
			OutputNames:       []string{"namespace"},
			Resolved:          true,
		}}, impact.References)

		impact, err = reader.FoundationImpact(ctx, f.ID, codersdk.FoundationBuildActionDestroy, uuid.Nil)
		require.NoError(t, err)
		assert.True(t, impact.DestroyBlocked)
	})
}
