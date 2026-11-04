package wsbuilder_test

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/files"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/wsbuilder"
	"github.com/coder/coder/v2/testutil"
)

// foundationFixture is a workspace whose template can be attached to a
// foundation. Builds run through dbauthz as the workspace owner, an
// organization member without foundation permissions.
type foundationFixture struct {
	db         database.Store
	authzDB    database.Store
	owner      database.User
	template   database.Template
	version    database.TemplateVersion
	workspace  database.Workspace
	foundation database.Foundation
	nextBuild  int32
}

func newFoundationFixture(t *testing.T) *foundationFixture {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	db, _ := dbtestutil.NewDB(t)
	logger := slogtest.Make(t, nil)
	authzDB := dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), logger, coderdtest.AccessControlStorePointer())

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: owner.ID})
	admin := dbgen.User(t, db, database.User{})

	versionID := uuid.New()
	template := dbgen.Template(t, db, database.Template{
		OrganizationID:          org.ID,
		CreatedBy:               admin.ID,
		ActiveVersionID:         versionID,
		UseClassicParameterFlow: true,
	})
	importJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		InitiatorID:    admin.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
		CompletedAt:    sql.NullTime{Time: dbtime.Now(), Valid: true},
	})
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		ID:             versionID,
		TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
		OrganizationID: org.ID,
		CreatedBy:      admin.ID,
		JobID:          importJob.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        owner.ID,
		TemplateID:     template.ID,
	})
	f := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: admin.ID})
	fullWorkspace, err := db.GetWorkspaceByID(ctx, workspace.ID)
	require.NoError(t, err)

	return &foundationFixture{
		db:         db,
		authzDB:    authzDB,
		owner:      owner,
		template:   template,
		version:    version,
		workspace:  fullWorkspace,
		foundation: f,
		nextBuild:  1,
	}
}

// attach attaches the workspace's template to the foundation.
func (f *foundationFixture) attach(t *testing.T) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	require.NoError(t, f.db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
		ID:           f.template.ID,
		FoundationID: uuid.NullUUID{UUID: f.foundation.ID, Valid: true},
		UpdatedAt:    dbtime.Now(),
	}))
}

// ownerCtx returns a context acting as the workspace owner, who holds no
// foundation permissions.
func (f *foundationFixture) ownerCtx(ctx context.Context, t *testing.T) context.Context {
	t.Helper()
	return dbauthz.As(ctx, coderdtest.AuthzUserSubjectWithDB(ctx, t, f.db, db2sdk.User(f.owner, nil)))
}

// publishSnapshot runs a successful Apply of the foundation that publishes a
// new current snapshot.
func (f *foundationFixture) publishSnapshot(t *testing.T) uuid.UUID {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	build := dbgen.FoundationBuild(t, f.db, database.FoundationBuild{
		FoundationID: f.foundation.ID,
		Action:       database.FoundationBuildActionApply,
	})
	snapshot := dbgen.FoundationOutputSnapshot(t, f.db, database.FoundationOutputSnapshot{
		FoundationID: f.foundation.ID,
		BuildID:      build.ID,
	})
	_, err := f.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: f.foundation.ID,
		BuildID:      build.ID,
	})
	require.NoError(t, err)
	_, err = f.db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		FoundationID:     f.foundation.ID,
		BuildID:          build.ID,
		Status:           database.FoundationStatusApplied,
		StateBuildID:     uuid.NullUUID{UUID: build.ID, Valid: true},
		OutputSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
	})
	require.NoError(t, err)
	return snapshot.ID
}

// startFoundationBuild makes a build with the given action the foundation's
// active build.
func (f *foundationFixture) startFoundationBuild(t *testing.T, action database.FoundationBuildAction) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	build := dbgen.FoundationBuild(t, f.db, database.FoundationBuild{
		FoundationID: f.foundation.ID,
		Action:       action,
	})
	_, err := f.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: f.foundation.ID,
		BuildID:      build.ID,
	})
	require.NoError(t, err)
}

// seedBuild inserts a finished workspace build with the given snapshots.
func (f *foundationFixture) seedBuild(t *testing.T, transition database.WorkspaceTransition, pinned, statePaired uuid.NullUUID) database.WorkspaceBuild {
	t.Helper()

	job := dbgen.ProvisionerJob(t, f.db, nil, database.ProvisionerJob{
		OrganizationID: f.workspace.OrganizationID,
		InitiatorID:    f.owner.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		CompletedAt:    sql.NullTime{Time: dbtime.Now(), Valid: true},
	})
	build := dbgen.WorkspaceBuild(t, f.db, database.WorkspaceBuild{
		WorkspaceID:               f.workspace.ID,
		TemplateVersionID:         f.version.ID,
		BuildNumber:               f.nextBuild,
		Transition:                transition,
		InitiatorID:               f.owner.ID,
		JobID:                     job.ID,
		FoundationSnapshotID:      pinned,
		StateFoundationSnapshotID: statePaired,
	})
	f.nextBuild++
	return build
}

// build creates a workspace build as the workspace owner.
func (f *foundationFixture) build(ctx context.Context, t *testing.T, transition database.WorkspaceTransition, options ...func(wsbuilder.Builder) wsbuilder.Builder) (*database.WorkspaceBuild, *database.ProvisionerJob, error) {
	t.Helper()
	return f.buildAs(f.ownerCtx(ctx, t), t, transition, func(policy.Action, rbac.Objecter) bool { return true }, options...)
}

func (f *foundationFixture) buildAs(ctx context.Context, t *testing.T, transition database.WorkspaceTransition, authFunc func(policy.Action, rbac.Objecter) bool, options ...func(wsbuilder.Builder) wsbuilder.Builder) (*database.WorkspaceBuild, *database.ProvisionerJob, error) {
	t.Helper()

	builder := wsbuilder.New(f.workspace, transition, wsbuilder.NoopUsageChecker{}).ActiveVersion()
	for _, option := range options {
		builder = option(builder)
	}
	fc := files.New(prometheus.NewRegistry(), &coderdtest.FakeAuthorizer{})
	build, job, _, err := builder.Build(ctx, f.authzDB, fc, authFunc, audit.WorkspaceBuildBaggage{})
	if err == nil {
		f.nextBuild++
	}
	return build, job, err
}

func nullUUID(id uuid.UUID) uuid.NullUUID {
	return uuid.NullUUID{UUID: id, Valid: true}
}

func useCurrentFoundationSnapshot(b wsbuilder.Builder) wsbuilder.Builder {
	return b.UseCurrentFoundationSnapshot()
}

func requireBuildError(t *testing.T, err error, status int) wsbuilder.BuildError {
	t.Helper()
	var buildErr wsbuilder.BuildError
	require.ErrorAs(t, err, &buildErr)
	require.Equal(t, status, buildErr.Status, "unexpected status: %s", buildErr.Message)
	return buildErr
}

func TestBuilderFoundationSnapshots(t *testing.T) {
	t.Parallel()

	t.Run("StartPinsCurrentSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.attach(t)
		current := f.publishSnapshot(t)

		build, job, err := f.build(ctx, t, database.WorkspaceTransitionStart)
		require.NoError(t, err)
		require.Equal(t, nullUUID(current), build.FoundationSnapshotID)
		// The first build has no state, so nothing is paired yet.
		require.False(t, build.StateFoundationSnapshotID.Valid)
		require.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)
	})

	t.Run("AutostartPinsCurrentSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.attach(t)
		current := f.publishSnapshot(t)

		//nolint:gocritic // Autostart builds as its own subject.
		build, job, err := f.buildAs(dbauthz.AsAutostart(ctx), t, database.WorkspaceTransitionStart, nil, func(b wsbuilder.Builder) wsbuilder.Builder {
			return b.Reason(database.BuildReasonAutostart)
		})
		require.NoError(t, err)
		require.Equal(t, nullUUID(current), build.FoundationSnapshotID)
		require.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)
	})

	t.Run("StartWithoutSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.attach(t)

		build, job, err := f.build(ctx, t, database.WorkspaceTransitionStart)
		require.NoError(t, err)
		require.False(t, build.FoundationSnapshotID.Valid)
		// An attached template still needs a daemon that supplies outputs.
		require.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)
	})

	t.Run("NoFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.publishSnapshot(t)

		build, job, err := f.build(ctx, t, database.WorkspaceTransitionStart)
		require.NoError(t, err)
		require.False(t, build.FoundationSnapshotID.Valid)
		require.False(t, build.StateFoundationSnapshotID.Valid)
		require.Zero(t, job.RequiredAPIMinor)
	})

	t.Run("StartPairsPreviousState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.attach(t)
		old := f.publishSnapshot(t)
		f.seedBuild(t, database.WorkspaceTransitionStart, nullUUID(old), nullUUID(old))
		current := f.publishSnapshot(t)

		build, _, err := f.build(ctx, t, database.WorkspaceTransitionStart)
		require.NoError(t, err)
		require.Equal(t, nullUUID(current), build.FoundationSnapshotID)
		// Until the build returns authoritative state, its state is the
		// previous build's, paired with the old snapshot.
		require.Equal(t, nullUUID(old), build.StateFoundationSnapshotID)
	})

	for _, transition := range []database.WorkspaceTransition{database.WorkspaceTransitionStop, database.WorkspaceTransitionDelete} {
		t.Run("StatePairedSnapshot/"+string(transition), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			f := newFoundationFixture(t)
			f.attach(t)
			old := f.publishSnapshot(t)
			f.seedBuild(t, database.WorkspaceTransitionStart, nullUUID(old), nullUUID(old))
			current := f.publishSnapshot(t)
			// A start that pinned the current snapshot but failed without
			// authoritative state keeps the old pairing.
			f.seedBuild(t, database.WorkspaceTransitionStart, nullUUID(current), nullUUID(old))

			build, job, err := f.build(ctx, t, transition)
			require.NoError(t, err)
			require.Equal(t, nullUUID(old), build.FoundationSnapshotID)
			require.Equal(t, nullUUID(old), build.StateFoundationSnapshotID)
			require.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)
		})

		t.Run("UseCurrentSnapshot/"+string(transition), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			f := newFoundationFixture(t)
			f.attach(t)
			old := f.publishSnapshot(t)
			f.seedBuild(t, database.WorkspaceTransitionStart, nullUUID(old), nullUUID(old))
			current := f.publishSnapshot(t)

			build, _, err := f.build(ctx, t, transition, useCurrentFoundationSnapshot)
			require.NoError(t, err)
			require.Equal(t, nullUUID(current), build.FoundationSnapshotID)
			// The state is still the one built with the old snapshot.
			require.Equal(t, nullUUID(old), build.StateFoundationSnapshotID)
		})

		t.Run("UseCurrentSnapshotRequiresTemplateUpdate/"+string(transition), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			f := newFoundationFixture(t)
			f.attach(t)
			old := f.publishSnapshot(t)
			f.seedBuild(t, database.WorkspaceTransitionStart, nullUUID(old), nullUUID(old))

			denyTemplateUpdate := func(action policy.Action, object rbac.Objecter) bool {
				return action != policy.ActionUpdate || object.RBACObject().Type != rbac.ResourceTemplate.Type
			}
			_, _, err := f.buildAs(f.ownerCtx(ctx, t), t, transition, denyTemplateUpdate, useCurrentFoundationSnapshot)
			requireBuildError(t, err, http.StatusForbidden)

			// Without the option the same caller may build.
			_, _, err = f.buildAs(f.ownerCtx(ctx, t), t, transition, denyTemplateUpdate)
			require.NoError(t, err)
		})
	}

	t.Run("UseCurrentSnapshotRejectedForStart", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.attach(t)
		f.publishSnapshot(t)

		_, _, err := f.build(ctx, t, database.WorkspaceTransitionStart, useCurrentFoundationSnapshot)
		requireBuildError(t, err, http.StatusBadRequest)
	})

	t.Run("OrphanDeleteSuppliesNothing", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.attach(t)
		old := f.publishSnapshot(t)
		f.seedBuild(t, database.WorkspaceTransitionStart, nullUUID(old), nullUUID(old))

		build, _, err := f.build(ctx, t, database.WorkspaceTransitionDelete, func(b wsbuilder.Builder) wsbuilder.Builder {
			return b.Orphan()
		})
		require.NoError(t, err)
		require.False(t, build.FoundationSnapshotID.Valid)
		require.False(t, build.StateFoundationSnapshotID.Valid)
	})

	t.Run("RejectStartDuringDestroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.attach(t)
		old := f.publishSnapshot(t)
		f.seedBuild(t, database.WorkspaceTransitionStop, nullUUID(old), nullUUID(old))
		f.startFoundationBuild(t, database.FoundationBuildActionDestroy)

		_, _, err := f.build(ctx, t, database.WorkspaceTransitionStart)
		buildErr := requireBuildError(t, err, http.StatusConflict)
		require.Contains(t, buildErr.Message, f.foundation.Name)

		// Stops and deletes clean up, so they are still allowed.
		build, _, err := f.build(ctx, t, database.WorkspaceTransitionDelete)
		require.NoError(t, err)
		require.Equal(t, nullUUID(old), build.FoundationSnapshotID)
	})

	t.Run("StartDuringApply", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.attach(t)
		current := f.publishSnapshot(t)
		f.startFoundationBuild(t, database.FoundationBuildActionApply)

		build, _, err := f.build(ctx, t, database.WorkspaceTransitionStart)
		require.NoError(t, err)
		require.Equal(t, nullUUID(current), build.FoundationSnapshotID)
	})

	t.Run("NoFoundationDuringDestroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := newFoundationFixture(t)
		f.startFoundationBuild(t, database.FoundationBuildActionDestroy)

		_, _, err := f.build(ctx, t, database.WorkspaceTransitionStart)
		require.NoError(t, err)
	})
}
