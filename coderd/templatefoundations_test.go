package coderd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// denyFoundationUseAuthorizer authorizes with RBAC, except that it denies
// chosen users use of chosen foundations. Built-in roles grant foundation
// actions organization-wide, so this is how a test gives a user use of one
// foundation in an organization but not another.
type denyFoundationUseAuthorizer struct {
	rbac.Authorizer

	mu     sync.Mutex
	denied map[string]struct{}
}

func denyFoundationUseKey(userID string, foundationID string) string {
	return userID + "/" + foundationID
}

// deny makes the user unable to use the foundations.
func (a *denyFoundationUseAuthorizer) deny(userID uuid.UUID, foundationIDs ...uuid.UUID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range foundationIDs {
		a.denied[denyFoundationUseKey(userID.String(), id.String())] = struct{}{}
	}
}

func (a *denyFoundationUseAuthorizer) Authorize(ctx context.Context, subject rbac.Subject, action policy.Action, object rbac.Object) error {
	if action == policy.ActionUse && object.Type == rbac.ResourceFoundation.Type {
		a.mu.Lock()
		_, denied := a.denied[denyFoundationUseKey(subject.ID, object.ID)]
		a.mu.Unlock()
		if denied {
			return xerrors.Errorf("use of foundation %s denied by test", object.ID)
		}
	}
	return a.Authorizer.Authorize(ctx, subject, action, object)
}

type templateFoundationTestEnv struct {
	foundationsTestEnv
	authz *denyFoundationUseAuthorizer
}

// newTemplateFoundationTestEnv starts a deployment with the foundations
// experiment and a provisioner daemon, whose authorizer can deny use of
// chosen foundations.
func newTemplateFoundationTestEnv(t *testing.T) templateFoundationTestEnv {
	t.Helper()

	db, pubsub := dbtestutil.NewDB(t)
	auditor := audit.NewMock()
	authz := &denyFoundationUseAuthorizer{
		Authorizer: rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()),
		denied:     map[string]struct{}{},
	}
	client := coderdtest.New(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   pubsub,
		Auditor:                  auditor,
		Authorizer:               authz,
		IncludeProvisionerDaemon: true,
		DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
			dv.Experiments = []string{string(codersdk.ExperimentFoundations)}
		}),
	})
	ownerUser := coderdtest.CreateFirstUser(t, client)
	return templateFoundationTestEnv{
		foundationsTestEnv: foundationsTestEnv{
			owner:     codersdk.NewExperimentalClient(client),
			ownerUser: ownerUser,
			db:        db,
			auditor:   auditor,
		},
		authz: authz,
	}
}

func (e templateFoundationTestEnv) foundation(t *testing.T) database.Foundation {
	t.Helper()
	return dbgen.Foundation(t, e.db, database.Foundation{
		OrganizationID: e.ownerUser.OrganizationID,
		CreatedBy:      e.ownerUser.UserID,
	})
}

func (e templateFoundationTestEnv) template(t *testing.T) database.Template {
	t.Helper()
	return dbgen.Template(t, e.db, database.Template{
		OrganizationID: e.ownerUser.OrganizationID,
		CreatedBy:      e.ownerUser.UserID,
	})
}

// templateWithVersion creates a template whose active version imported
// successfully, through the API.
func (e templateFoundationTestEnv) templateWithVersion(t *testing.T, mutators ...func(*codersdk.CreateTemplateRequest)) codersdk.Template {
	t.Helper()
	version := coderdtest.CreateTemplateVersion(t, e.owner.Client, e.ownerUser.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, e.owner.Client, version.ID)
	return coderdtest.CreateTemplate(t, e.owner.Client, e.ownerUser.OrganizationID, version.ID, mutators...)
}

// setTemplateFoundation attaches or detaches a template without
// authorization checks.
func (e templateFoundationTestEnv) setTemplateFoundation(t *testing.T, templateID uuid.UUID, foundationID uuid.NullUUID) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	require.NoError(t, e.db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
		ID:           templateID,
		FoundationID: foundationID,
		UpdatedAt:    dbtime.Now(),
	}))
}

func (e templateFoundationTestEnv) templateFoundationID(t *testing.T, templateID uuid.UUID) uuid.NullUUID {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	template, err := e.db.GetTemplateByID(ctx, templateID)
	require.NoError(t, err)
	return template.FoundationID
}

// startDestroy makes a Destroy the foundation's active build.
func (e templateFoundationTestEnv) startDestroy(t *testing.T, foundationID uuid.UUID) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	build := dbgen.FoundationBuild(t, e.db, database.FoundationBuild{
		FoundationID: foundationID,
		Action:       database.FoundationBuildActionDestroy,
		InitiatorID:  e.ownerUser.UserID,
	})
	_, err := e.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: foundationID,
		BuildID:      build.ID,
	})
	require.NoError(t, err)
}

func someUUID(id uuid.UUID) uuid.NullUUID {
	return uuid.NullUUID{UUID: id, Valid: true}
}

func TestTemplateFoundation(t *testing.T) {
	t.Parallel()

	env := newTemplateFoundationTestEnv(t)
	admin, adminUser := env.templateAdmin(t)

	t.Run("AttachSwitchDetach", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		first := env.foundation(t)
		second := env.foundation(t)
		template := env.template(t)

		attached, err := admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: first.ID})
		require.NoError(t, err)
		require.Equal(t, &first.ID, attached.FoundationID)
		got, err := admin.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, &first.ID, got.FoundationID)

		switched, err := admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: second.ID})
		require.NoError(t, err)
		require.Equal(t, &second.ID, switched.FoundationID)
		require.Equal(t, someUUID(second.ID), env.templateFoundationID(t, template.ID))

		detached, err := admin.DeleteTemplateFoundation(ctx, template.ID)
		require.NoError(t, err)
		require.Nil(t, detached.FoundationID)
		got, err = admin.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Nil(t, got.FoundationID)

		// Detaching a template that is not attached changes nothing.
		detached, err = admin.DeleteTemplateFoundation(ctx, template.ID)
		require.NoError(t, err)
		require.Nil(t, detached.FoundationID)

		require.True(t, env.auditor.Contains(t, database.AuditLog{
			ResourceType: database.ResourceTypeTemplate,
			ResourceID:   template.ID,
			Action:       database.AuditActionWrite,
			UserID:       adminUser.ID,
			StatusCode:   http.StatusOK,
		}))
	})

	t.Run("SwitchRequiresUseOfCurrent", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		current := env.foundation(t)
		next := env.foundation(t)
		template := env.template(t)
		env.setTemplateFoundation(t, template.ID, someUUID(current.ID))
		env.authz.deny(adminUser.ID, current.ID)

		_, err := admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: next.ID})
		requireSDKStatus(t, err, http.StatusForbidden)
		require.Equal(t, someUUID(current.ID), env.templateFoundationID(t, template.ID))

		// The owner can use both foundations.
		switched, err := env.owner.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: next.ID})
		require.NoError(t, err)
		require.Equal(t, &next.ID, switched.FoundationID)
	})

	t.Run("DetachRequiresUseOfCurrent", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		current := env.foundation(t)
		template := env.template(t)
		env.setTemplateFoundation(t, template.ID, someUUID(current.ID))
		env.authz.deny(adminUser.ID, current.ID)

		_, err := admin.DeleteTemplateFoundation(ctx, template.ID)
		requireSDKStatus(t, err, http.StatusForbidden)
		require.Equal(t, someUUID(current.ID), env.templateFoundationID(t, template.ID))
	})

	t.Run("AttachRequiresUse", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		template := env.template(t)
		env.authz.deny(adminUser.ID, f.ID)

		_, err := admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: f.ID})
		requireSDKStatus(t, err, http.StatusForbidden)
		require.False(t, env.templateFoundationID(t, template.ID).Valid)
	})

	t.Run("AttachRequiresTemplateUpdate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		template := env.templateWithVersion(t)
		// Members can read and use the template, and here every
		// foundation, but not update the template.
		member := env.customRoleUser(t, policy.ActionRead, policy.ActionUse)

		_, err := member.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: f.ID})
		requireSDKStatus(t, err, http.StatusForbidden)
		require.False(t, env.templateFoundationID(t, template.ID).Valid)
	})

	t.Run("OtherOrganization", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		otherOrg := dbgen.Organization(t, env.db, database.Organization{})
		other := dbgen.Foundation(t, env.db, database.Foundation{OrganizationID: otherOrg.ID, CreatedBy: env.ownerUser.UserID})
		template := env.template(t)

		// The owner can read the foundation, so the organization mismatch
		// is reported.
		_, err := env.owner.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: other.ID})
		requireSDKStatus(t, err, http.StatusBadRequest)
		// The organization's template admin can't see it at all.
		_, err = admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: other.ID})
		requireSDKStatus(t, err, http.StatusNotFound)
		require.False(t, env.templateFoundationID(t, template.ID).Valid)
	})

	t.Run("MissingOrDeletedFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		deleted := env.foundation(t)
		require.NoError(t, env.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			ID:        deleted.ID,
			UpdatedAt: dbtime.Now(),
		}))
		template := env.template(t)

		_, err := admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: deleted.ID})
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: uuid.New()})
		requireSDKStatus(t, err, http.StatusNotFound)
		require.False(t, env.templateFoundationID(t, template.ID).Valid)
	})

	t.Run("DuringDestroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		env.startDestroy(t, f.ID)
		template := env.template(t)

		_, err := admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: f.ID})
		sdkErr := requireSDKStatus(t, err, http.StatusConflict)
		require.Contains(t, sdkErr.Message, "is being destroyed")
		require.False(t, env.templateFoundationID(t, template.ID).Valid)

		// An Apply in progress doesn't block attaching.
		applying := env.foundation(t)
		build := dbgen.FoundationBuild(t, env.db, database.FoundationBuild{
			FoundationID: applying.ID,
			Action:       database.FoundationBuildActionApply,
			InitiatorID:  env.ownerUser.UserID,
		})
		_, err = env.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
			FoundationID: applying.ID,
			BuildID:      build.ID,
		})
		require.NoError(t, err)
		attached, err := admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: applying.ID})
		require.NoError(t, err)
		require.Equal(t, &applying.ID, attached.FoundationID)
	})

	t.Run("ConcurrentAttach", func(t *testing.T) {
		t.Parallel()
		// The template admin may use only the second foundation. If the
		// owner's attach of the first commits while the admin's attach of
		// the second is being authorized, the admin must be checked against
		// the first, or it would replace a foundation it can't use. Either
		// order therefore ends with the template on the first foundation.
		first := env.foundation(t)
		second := env.foundation(t)
		env.authz.deny(adminUser.ID, first.ID)

		for range 5 {
			ctx := testutil.Context(t, testutil.WaitLong)
			template := env.template(t)

			var (
				start    = make(chan struct{})
				group    errgroup.Group
				adminErr error
			)
			group.Go(func() error {
				<-start
				_, err := env.owner.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: first.ID})
				return err
			})
			group.Go(func() error {
				<-start
				_, adminErr = admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: second.ID})
				return nil
			})
			close(start)
			require.NoError(t, group.Wait())

			require.Equal(t, someUUID(first.ID), env.templateFoundationID(t, template.ID))
			if adminErr != nil {
				requireSDKStatus(t, adminErr, http.StatusForbidden)
			}
		}
	})

	t.Run("CreateTemplate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		version := coderdtest.CreateTemplateVersion(t, admin.Client, env.ownerUser.OrganizationID, nil)

		template, err := admin.CreateTemplate(ctx, env.ownerUser.OrganizationID, codersdk.CreateTemplateRequest{
			Name:         testutil.GetRandomNameHyphenated(t),
			VersionID:    version.ID,
			FoundationID: &f.ID,
		})
		require.NoError(t, err)
		require.Equal(t, &f.ID, template.FoundationID)
		require.Equal(t, someUUID(f.ID), env.templateFoundationID(t, template.ID))

		// Every template response includes the foundation.
		got, err := admin.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, &f.ID, got.FoundationID)
		list, err := admin.TemplatesByOrganization(ctx, env.ownerUser.OrganizationID)
		require.NoError(t, err)
		var listed bool
		for _, item := range list {
			if item.ID == template.ID {
				listed = true
				require.Equal(t, &f.ID, item.FoundationID)
			}
		}
		require.True(t, listed)

		require.True(t, env.auditor.Contains(t, database.AuditLog{
			ResourceType: database.ResourceTypeTemplate,
			ResourceID:   template.ID,
			Action:       database.AuditActionCreate,
			StatusCode:   http.StatusCreated,
		}))
	})

	t.Run("CreateTemplateRequiresUse", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		env.authz.deny(adminUser.ID, f.ID)
		version := coderdtest.CreateTemplateVersion(t, admin.Client, env.ownerUser.OrganizationID, nil)
		name := testutil.GetRandomNameHyphenated(t)

		_, err := admin.CreateTemplate(ctx, env.ownerUser.OrganizationID, codersdk.CreateTemplateRequest{
			Name:         name,
			VersionID:    version.ID,
			FoundationID: &f.ID,
		})
		requireSDKStatus(t, err, http.StatusForbidden)
		// Nothing was created.
		_, err = admin.TemplateByName(ctx, env.ownerUser.OrganizationID, name)
		requireSDKStatus(t, err, http.StatusNotFound)
	})

	t.Run("CreateTemplateInvalidFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		destroying := env.foundation(t)
		env.startDestroy(t, destroying.ID)
		version := coderdtest.CreateTemplateVersion(t, admin.Client, env.ownerUser.OrganizationID, nil)

		_, err := admin.CreateTemplate(ctx, env.ownerUser.OrganizationID, codersdk.CreateTemplateRequest{
			Name:         testutil.GetRandomNameHyphenated(t),
			VersionID:    version.ID,
			FoundationID: ptr.Ref(uuid.New()),
		})
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = admin.CreateTemplate(ctx, env.ownerUser.OrganizationID, codersdk.CreateTemplateRequest{
			Name:         testutil.GetRandomNameHyphenated(t),
			VersionID:    version.ID,
			FoundationID: &destroying.ID,
		})
		requireSDKStatus(t, err, http.StatusConflict)
	})

	t.Run("DeleteTemplateDetaches", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		template := env.templateWithVersion(t)
		env.setTemplateFoundation(t, template.ID, someUUID(f.ID))
		// Deleting needs no permission on the foundation, since a deleted
		// template has no workspaces left for it to cover.
		env.authz.deny(adminUser.ID, f.ID)

		require.NoError(t, admin.DeleteTemplate(ctx, template.ID))

		deleted, err := env.db.GetTemplateByID(ctx, template.ID)
		require.NoError(t, err)
		require.True(t, deleted.Deleted)
		require.False(t, deleted.FoundationID.Valid)
	})

	t.Run("ImportWithRequestedFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		snapshotID := publishWorkspaceFoundationSnapshot(t, env.db, f.ID)

		version := coderdtest.CreateTemplateVersion(t, admin.Client, env.ownerUser.OrganizationID, nil, func(req *codersdk.CreateTemplateVersionRequest) {
			req.FoundationID = &f.ID
		})
		require.Equal(t, &snapshotID, version.ImportFoundationSnapshotID)
		job, err := env.db.GetProvisionerJobByID(ctx, version.Job.ID)
		require.NoError(t, err)
		require.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)

		// The daemon receives the outputs and the import succeeds.
		version = coderdtest.AwaitTemplateVersionJobCompleted(t, admin.Client, version.ID)
		require.Equal(t, codersdk.ProvisionerJobSucceeded, version.Job.Status)
		got, err := admin.TemplateVersion(ctx, version.ID)
		require.NoError(t, err)
		require.Equal(t, &snapshotID, got.ImportFoundationSnapshotID)
	})

	t.Run("ImportWithTemplateFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		snapshotID := publishWorkspaceFoundationSnapshot(t, env.db, f.ID)
		template := env.templateWithVersion(t)
		env.setTemplateFoundation(t, template.ID, someUUID(f.ID))
		// Pushing versions of an attached template needs no permission on
		// its foundation.
		env.authz.deny(adminUser.ID, f.ID)

		version := coderdtest.CreateTemplateVersion(t, admin.Client, env.ownerUser.OrganizationID, nil, func(req *codersdk.CreateTemplateVersionRequest) {
			req.TemplateID = template.ID
		})
		require.Equal(t, &snapshotID, version.ImportFoundationSnapshotID)
		job, err := env.db.GetProvisionerJobByID(ctx, version.Job.ID)
		require.NoError(t, err)
		require.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)
		version = coderdtest.AwaitTemplateVersionJobCompleted(t, admin.Client, version.ID)
		require.Equal(t, codersdk.ProvisionerJobSucceeded, version.Job.Status)
	})

	t.Run("ImportWithFoundationWithoutOutputs", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		template := env.templateWithVersion(t)
		env.setTemplateFoundation(t, template.ID, someUUID(f.ID))

		// The foundation was never applied, so there are no outputs, but the
		// import still needs a daemon that supplies foundation context.
		version := coderdtest.CreateTemplateVersion(t, admin.Client, env.ownerUser.OrganizationID, nil, func(req *codersdk.CreateTemplateVersionRequest) {
			req.TemplateID = template.ID
		})
		require.Nil(t, version.ImportFoundationSnapshotID)
		job, err := env.db.GetProvisionerJobByID(ctx, version.Job.ID)
		require.NoError(t, err)
		require.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)
	})

	t.Run("ImportWithoutFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		version := coderdtest.CreateTemplateVersion(t, admin.Client, env.ownerUser.OrganizationID, nil)
		require.Nil(t, version.ImportFoundationSnapshotID)
		job, err := env.db.GetProvisionerJobByID(ctx, version.Job.ID)
		require.NoError(t, err)
		require.Zero(t, job.RequiredAPIMinor)
	})

	t.Run("ImportRequestedFoundationRequiresUse", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		publishWorkspaceFoundationSnapshot(t, env.db, f.ID)
		env.authz.deny(adminUser.ID, f.ID)
		fileID := uploadFoundationArchive(t, admin, map[string]string{"main.tf": `resource "null_resource" "a" {}`})

		_, err := admin.CreateTemplateVersion(ctx, env.ownerUser.OrganizationID, codersdk.CreateTemplateVersionRequest{
			StorageMethod: codersdk.ProvisionerStorageMethodFile,
			FileID:        fileID,
			Provisioner:   codersdk.ProvisionerTypeEcho,
			FoundationID:  &f.ID,
		})
		requireSDKStatus(t, err, http.StatusForbidden)
	})

	t.Run("ImportRequestedFoundationInOtherOrganization", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		otherOrg := dbgen.Organization(t, env.db, database.Organization{})
		other := dbgen.Foundation(t, env.db, database.Foundation{OrganizationID: otherOrg.ID, CreatedBy: env.ownerUser.UserID})
		fileID := uploadFoundationArchive(t, env.owner, map[string]string{"main.tf": `resource "null_resource" "a" {}`})

		_, err := env.owner.CreateTemplateVersion(ctx, env.ownerUser.OrganizationID, codersdk.CreateTemplateVersionRequest{
			StorageMethod: codersdk.ProvisionerStorageMethodFile,
			FileID:        fileID,
			Provisioner:   codersdk.ProvisionerTypeEcho,
			FoundationID:  &other.ID,
		})
		requireSDKStatus(t, err, http.StatusBadRequest)
	})

	t.Run("DryRun", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.foundation(t)
		template := env.templateWithVersion(t)
		env.setTemplateFoundation(t, template.ID, someUUID(f.ID))
		snapshotID := publishWorkspaceFoundationSnapshot(t, env.db, f.ID)

		// The dry run previews a start, which receives the template's
		// current snapshot.
		dryRun, err := admin.CreateTemplateVersionDryRun(ctx, template.ActiveVersionID, codersdk.CreateTemplateVersionDryRunRequest{
			WorkspaceName: "preview",
		})
		require.NoError(t, err)
		job, err := env.db.GetProvisionerJobByID(ctx, dryRun.ID)
		require.NoError(t, err)
		require.Equal(t, foundation.RequiredAPIMinor, job.RequiredAPIMinor)
		var input provisionerdserver.TemplateVersionDryRunJob
		require.NoError(t, json.Unmarshal(job.Input, &input))
		require.Equal(t, someUUID(snapshotID), input.FoundationSnapshotID)

		// Without a foundation the dry run has no foundation context.
		plain := env.templateWithVersion(t)
		dryRun, err = admin.CreateTemplateVersionDryRun(ctx, plain.ActiveVersionID, codersdk.CreateTemplateVersionDryRunRequest{
			WorkspaceName: "preview",
		})
		require.NoError(t, err)
		job, err = env.db.GetProvisionerJobByID(ctx, dryRun.ID)
		require.NoError(t, err)
		require.Zero(t, job.RequiredAPIMinor)
		input = provisionerdserver.TemplateVersionDryRunJob{}
		require.NoError(t, json.Unmarshal(job.Input, &input))
		require.False(t, input.FoundationSnapshotID.Valid)
	})

	t.Run("WorkspaceTagsReferencingFoundation", func(t *testing.T) {
		t.Parallel()

		const files = `
			data "coder_foundation" "current" {}
			locals {
				pool = data.coder_foundation.current.outputs["pool"]
			}
			data "coder_workspace_tags" "tags" {
				tags = {
					"pool" = local.pool
				}
			}`
		classic := env.templateWithVersion(t, func(req *codersdk.CreateTemplateRequest) {
			req.UseClassicParameterFlow = ptr.Ref(true)
		})
		dynamic := env.templateWithVersion(t, func(req *codersdk.CreateTemplateRequest) {
			req.UseClassicParameterFlow = ptr.Ref(false)
		})
		for _, tc := range []struct {
			name       string
			templateID uuid.UUID
		}{
			{name: "Classic", templateID: classic.ID},
			{name: "Dynamic", templateID: dynamic.ID},
			{name: "NoTemplate"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				file, err := admin.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(testutil.CreateTar(t, map[string]string{"main.tf": files})))
				require.NoError(t, err)
				_, err = admin.CreateTemplateVersion(ctx, env.ownerUser.OrganizationID, codersdk.CreateTemplateVersionRequest{
					TemplateID:    tc.templateID,
					StorageMethod: codersdk.ProvisionerStorageMethodFile,
					FileID:        file.ID,
					Provisioner:   codersdk.ProvisionerTypeTerraform,
				})
				sdkErr := requireSDKStatus(t, err, http.StatusBadRequest)
				require.Contains(t, sdkErr.Message, "can't reference coder_foundation")
				require.Contains(t, sdkErr.Detail, "data.coder_foundation.current")
			})
		}
	})
}

func TestTemplateFoundationExperimentDisabled(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{Database: db, Pubsub: pubsub})
	owner := coderdtest.CreateFirstUser(t, client)
	f := dbgen.Foundation(t, db, database.Foundation{OrganizationID: owner.OrganizationID, CreatedBy: owner.UserID})
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	experimental := codersdk.NewExperimentalClient(client)

	_, err := experimental.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: f.ID})
	requireSDKStatus(t, err, http.StatusForbidden)
	_, err = experimental.DeleteTemplateFoundation(ctx, template.ID)
	requireSDKStatus(t, err, http.StatusForbidden)

	_, err = client.CreateTemplate(ctx, owner.OrganizationID, codersdk.CreateTemplateRequest{
		Name:         testutil.GetRandomNameHyphenated(t),
		VersionID:    coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil).ID,
		FoundationID: &f.ID,
	})
	requireSDKStatus(t, err, http.StatusBadRequest)

	_, err = client.CreateTemplateVersion(ctx, owner.OrganizationID, codersdk.CreateTemplateVersionRequest{
		StorageMethod: codersdk.ProvisionerStorageMethodFile,
		FileID:        version.Job.FileID,
		Provisioner:   codersdk.ProvisionerTypeEcho,
		FoundationID:  &f.ID,
	})
	requireSDKStatus(t, err, http.StatusBadRequest)
}
