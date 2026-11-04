package coderd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// publishWorkspaceFoundationSnapshot runs a successful Apply of the
// foundation, which publishes a new current output snapshot.
func publishWorkspaceFoundationSnapshot(t *testing.T, db database.Store, foundationID uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	build := dbgen.FoundationBuild(t, db, database.FoundationBuild{
		FoundationID: foundationID,
		Action:       database.FoundationBuildActionApply,
	})
	snapshot := dbgen.FoundationOutputSnapshot(t, db, database.FoundationOutputSnapshot{
		FoundationID: foundationID,
		BuildID:      build.ID,
	})
	_, err := db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: foundationID,
		BuildID:      build.ID,
	})
	require.NoError(t, err)
	_, err = db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		FoundationID:     foundationID,
		BuildID:          build.ID,
		Status:           database.FoundationStatusApplied,
		StateBuildID:     uuid.NullUUID{UUID: build.ID, Valid: true},
		OutputSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
	})
	require.NoError(t, err)
	return snapshot.ID
}

func TestWorkspaceBuildFoundation(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitSuperLong)
	db, ps := dbtestutil.NewDB(t)
	auditor := audit.NewMock()
	owner, daemon := coderdtest.NewWithProvisionerCloser(t, &coderdtest.Options{
		Database: db,
		Pubsub:   ps,
		Auditor:  auditor,
	})
	first := coderdtest.CreateFirstUser(t, owner)
	// The workspace owner has no foundation permissions.
	member, _ := coderdtest.CreateAnotherUser(t, owner, first.OrganizationID)

	version := coderdtest.CreateTemplateVersion(t, owner, first.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, owner, version.ID)
	template := coderdtest.CreateTemplate(t, owner, first.OrganizationID, version.ID)
	// Starts of this version fail without returning state.
	failingVersion := coderdtest.UpdateTemplateVersion(t, owner, first.OrganizationID, &echo.Responses{
		Parse:          echo.ParseComplete,
		ProvisionInit:  echo.InitComplete,
		ProvisionPlan:  echo.PlanComplete,
		ProvisionApply: echo.ApplyComplete,
		ProvisionGraph: echo.GraphComplete,
		ProvisionApplyMap: map[proto.WorkspaceTransition][]*proto.Response{
			proto.WorkspaceTransition_START: echo.ApplyFailed,
		},
	}, template.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, owner, failingVersion.ID)

	f := dbgen.Foundation(t, db, database.Foundation{OrganizationID: first.OrganizationID, CreatedBy: first.UserID})
	require.NoError(t, db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
		ID:           template.ID,
		FoundationID: uuid.NullUUID{UUID: f.ID, Valid: true},
		UpdatedAt:    dbtime.Now(),
	}))
	snapshot1 := publishWorkspaceFoundationSnapshot(t, db, f.ID)

	wantFoundation := func(snapshotID uuid.UUID) *codersdk.WorkspaceBuildFoundation {
		return &codersdk.WorkspaceBuildFoundation{ID: f.ID, Name: f.Name, SnapshotID: snapshotID}
	}
	// buildAuditFields waits for the audit entry written when the build's
	// job finished and returns its additional fields.
	buildAuditFields := func(buildID uuid.UUID) audit.AdditionalFields {
		var entry database.AuditLog
		testutil.Eventually(ctx, t, func(context.Context) bool {
			for _, log := range auditor.AuditLogs() {
				if log.ResourceType == database.ResourceTypeWorkspaceBuild && log.ResourceID == buildID {
					entry = log
					return true
				}
			}
			return false
		}, testutil.IntervalFast)
		var fields audit.AdditionalFields
		require.NoError(t, json.Unmarshal(entry.AdditionalFields, &fields))
		return fields
	}
	statePaired := func(buildID uuid.UUID) uuid.NullUUID {
		build, err := db.GetWorkspaceBuildByID(ctx, buildID)
		require.NoError(t, err)
		return build.StateFoundationSnapshotID
	}
	build := func(client *codersdk.Client, workspaceID uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) codersdk.WorkspaceBuild {
		created, err := client.CreateWorkspaceBuild(ctx, workspaceID, req)
		require.NoError(t, err)
		return coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, created.ID)
	}

	// A start pins the current snapshot, and a successful start pairs it
	// with the state it returns.
	workspace := coderdtest.CreateWorkspace(t, member, template.ID)
	require.Equal(t, wantFoundation(snapshot1), workspace.LatestBuild.Foundation)
	started := coderdtest.AwaitWorkspaceBuildJobCompleted(t, member, workspace.LatestBuild.ID)
	require.Equal(t, codersdk.WorkspaceStatusRunning, started.Status)
	require.Equal(t, wantFoundation(snapshot1), started.Foundation)
	require.Equal(t, uuid.NullUUID{UUID: snapshot1, Valid: true}, statePaired(started.ID))

	// A start that fails without authoritative state keeps the previous
	// pairing, so the stop after it uses the snapshot the state was built
	// with rather than the current one.
	snapshot2 := publishWorkspaceFoundationSnapshot(t, db, f.ID)
	failed := build(member, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition:        codersdk.WorkspaceTransitionStart,
		TemplateVersionID: failingVersion.ID,
	})
	require.Equal(t, codersdk.WorkspaceStatusFailed, failed.Status)
	require.Equal(t, wantFoundation(snapshot2), failed.Foundation)
	require.Equal(t, uuid.NullUUID{UUID: snapshot1, Valid: true}, statePaired(failed.ID))

	stopped := build(member, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition: codersdk.WorkspaceTransitionStop,
	})
	require.Equal(t, codersdk.WorkspaceStatusStopped, stopped.Status)
	require.Equal(t, wantFoundation(snapshot1), stopped.Foundation)
	require.False(t, buildAuditFields(stopped.ID).UsedCurrentFoundationSnapshot)

	started = build(member, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition:        codersdk.WorkspaceTransitionStart,
		TemplateVersionID: version.ID,
	})
	require.Equal(t, codersdk.WorkspaceStatusRunning, started.Status)
	require.Equal(t, wantFoundation(snapshot2), started.Foundation)
	require.Equal(t, uuid.NullUUID{UUID: snapshot2, Valid: true}, statePaired(started.ID))

	// Retrying with the current snapshot is for template managers, and only
	// for stops and deletes.
	snapshot3 := publishWorkspaceFoundationSnapshot(t, db, f.ID)
	_, err := member.CreateWorkspaceBuild(ctx, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition:                   codersdk.WorkspaceTransitionStop,
		UseCurrentFoundationSnapshot: true,
	})
	requireSDKStatus(t, err, http.StatusForbidden)
	_, err = owner.CreateWorkspaceBuild(ctx, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition:                   codersdk.WorkspaceTransitionStart,
		UseCurrentFoundationSnapshot: true,
	})
	requireSDKStatus(t, err, http.StatusBadRequest)
	_, err = owner.CreateWorkspaceBuild(ctx, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition:                   codersdk.WorkspaceTransitionDelete,
		Orphan:                       true,
		UseCurrentFoundationSnapshot: true,
	})
	requireSDKStatus(t, err, http.StatusBadRequest)
	stopped = build(owner, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition:                   codersdk.WorkspaceTransitionStop,
		UseCurrentFoundationSnapshot: true,
	})
	require.Equal(t, codersdk.WorkspaceStatusStopped, stopped.Status)
	require.Equal(t, wantFoundation(snapshot3), stopped.Foundation)
	// The retry is recorded on the build's audit entry.
	require.True(t, buildAuditFields(stopped.ID).UsedCurrentFoundationSnapshot)

	// Lists include the foundation of every build.
	builds, err := member.WorkspaceBuilds(ctx, codersdk.WorkspaceBuildsRequest{WorkspaceID: workspace.ID})
	require.NoError(t, err)
	wantSnapshots := map[int32]uuid.UUID{
		1: snapshot1, // start
		2: snapshot2, // failed start
		3: snapshot1, // stop with the state-paired snapshot
		4: snapshot2, // start
		5: snapshot3, // stop with the current snapshot
	}
	require.Len(t, builds, len(wantSnapshots))
	for _, b := range builds {
		require.Equal(t, wantFoundation(wantSnapshots[b.BuildNumber]), b.Foundation, "build %d", b.BuildNumber)
	}
	workspaces, err := member.Workspaces(ctx, codersdk.WorkspaceFilter{})
	require.NoError(t, err)
	require.Len(t, workspaces.Workspaces, 1)
	require.Equal(t, wantFoundation(snapshot3), workspaces.Workspaces[0].LatestBuild.Foundation)
	got, err := member.Workspace(ctx, workspace.ID)
	require.NoError(t, err)
	require.Equal(t, wantFoundation(snapshot3), got.LatestBuild.Foundation)

	// Canceling a pending start keeps the previous pairing.
	require.NoError(t, daemon.Close())
	pending, err := member.CreateWorkspaceBuild(ctx, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition: codersdk.WorkspaceTransitionStart,
	})
	require.NoError(t, err)
	require.Equal(t, wantFoundation(snapshot3), pending.Foundation)
	require.NoError(t, owner.CancelWorkspaceBuild(ctx, pending.ID, codersdk.CancelWorkspaceBuildParams{}))
	canceled, err := member.WorkspaceBuild(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.ProvisionerJobCanceled, canceled.Job.Status)
	require.Equal(t, uuid.NullUUID{UUID: snapshot3, Valid: true}, statePaired(canceled.ID))

	// Starts are rejected while the foundation is being destroyed.
	destroy := dbgen.FoundationBuild(t, db, database.FoundationBuild{
		FoundationID: f.ID,
		Action:       database.FoundationBuildActionDestroy,
	})
	_, err = db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: f.ID,
		BuildID:      destroy.ID,
	})
	require.NoError(t, err)
	_, err = member.CreateWorkspaceBuild(ctx, workspace.ID, codersdk.CreateWorkspaceBuildRequest{
		Transition: codersdk.WorkspaceTransitionStart,
	})
	sdkErr := requireSDKStatus(t, err, http.StatusConflict)
	require.Contains(t, sdkErr.Message, f.Name)
}
