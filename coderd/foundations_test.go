package coderd_test

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

type foundationsTestEnv struct {
	owner     *codersdk.ExperimentalClient
	ownerUser codersdk.CreateFirstUserResponse
	db        database.Store
	auditor   *audit.MockAuditor
}

func newFoundationsTestEnv(t *testing.T) foundationsTestEnv {
	t.Helper()
	return newFoundationsTestEnvWith(t, nil)
}

// newFoundationsTestEnvWith is newFoundationsTestEnv with a hook to adjust the
// coderd options.
func newFoundationsTestEnvWith(t *testing.T, mutate func(*coderdtest.Options)) foundationsTestEnv {
	t.Helper()

	db, pubsub := dbtestutil.NewDB(t)
	auditor := audit.NewMock()
	options := &coderdtest.Options{
		Database: db,
		Pubsub:   pubsub,
		Auditor:  auditor,
		DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
			dv.Experiments = []string{string(codersdk.ExperimentFoundations)}
		}),
	}
	if mutate != nil {
		mutate(options)
	}
	client := coderdtest.New(t, options)
	ownerUser := coderdtest.CreateFirstUser(t, client)
	return foundationsTestEnv{
		owner:     codersdk.NewExperimentalClient(client),
		ownerUser: ownerUser,
		db:        db,
		auditor:   auditor,
	}
}

// templateAdmin returns a client for a new organization template admin.
func (e foundationsTestEnv) templateAdmin(t *testing.T) (*codersdk.ExperimentalClient, codersdk.User) {
	t.Helper()
	client, user := coderdtest.CreateAnotherUser(t, e.owner.Client, e.ownerUser.OrganizationID,
		rbac.ScopedRoleOrgTemplateAdmin(e.ownerUser.OrganizationID))
	return codersdk.NewExperimentalClient(client), user
}

// customRoleUser returns a client for a new member holding an organization
// role with exactly the given foundation actions.
func (e foundationsTestEnv) customRoleUser(t *testing.T, actions ...policy.Action) *codersdk.ExperimentalClient {
	t.Helper()

	permissions := make(database.CustomRolePermissions, 0, len(actions))
	for _, action := range actions {
		permissions = append(permissions, database.CustomRolePermission{
			ResourceType: rbac.ResourceFoundation.Type,
			Action:       action,
		})
	}
	return e.customPermissionsUser(t, permissions)
}

// customPermissionsUser returns a client for a new member holding an
// organization role with exactly the given permissions.
func (e foundationsTestEnv) customPermissionsUser(t *testing.T, permissions database.CustomRolePermissions) *codersdk.ExperimentalClient {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	role, err := e.db.InsertCustomRole(ctx, database.InsertCustomRoleParams{
		Name:           testutil.GetRandomNameHyphenated(t),
		DisplayName:    "Foundation Test Role",
		OrganizationID: uuid.NullUUID{UUID: e.ownerUser.OrganizationID, Valid: true},
		OrgPermissions: permissions,
	})
	require.NoError(t, err)

	client, user := coderdtest.CreateAnotherUser(t, e.owner.Client, e.ownerUser.OrganizationID)
	_, err = e.owner.UpdateOrganizationMemberRoles(ctx, e.ownerUser.OrganizationID, user.ID.String(), codersdk.UpdateRoles{
		Roles: []string{role.Name},
	})
	require.NoError(t, err)
	return codersdk.NewExperimentalClient(client)
}

// foundationArchive builds a tar archive of the given files.
func foundationArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()

	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)

	var buf bytes.Buffer
	writer := tar.NewWriter(&buf)
	for _, name := range names {
		content := files[name]
		header := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if name[len(name)-1] == '/' {
			header = &tar.Header{Name: name, Mode: 0o755, Typeflag: tar.TypeDir}
		}
		require.NoError(t, writer.WriteHeader(header))
		if header.Typeflag == tar.TypeReg {
			_, err := writer.Write([]byte(content))
			require.NoError(t, err)
		}
	}
	require.NoError(t, writer.Close())
	return buf.Bytes()
}

func uploadFoundationArchive(t *testing.T, client *codersdk.ExperimentalClient, files map[string]string) uuid.UUID {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	res, err := client.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(foundationArchive(t, files)))
	require.NoError(t, err)
	return res.ID
}

// validFoundationFiles returns a root module with a unique output, so each
// archive gets its own file.
func validFoundationFiles() map[string]string {
	return map[string]string{
		"main.tf": `output "id" { value = "` + uuid.NewString() + `" }`,
	}
}

func requireSDKStatus(t *testing.T, err error, status int) *codersdk.Error {
	t.Helper()

	var sdkErr *codersdk.Error
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, status, sdkErr.StatusCode(), "unexpected status: %s", sdkErr.Error())
	return sdkErr
}

func foundationVersionAuditFields(t *testing.T, log database.AuditLog) (uuid.UUID, string) {
	t.Helper()

	var fields struct {
		FoundationVersionID   uuid.UUID `json:"foundation_version_id"`
		FoundationVersionName string    `json:"foundation_version_name"`
	}
	require.NoError(t, json.Unmarshal(log.AdditionalFields, &fields))
	return fields.FoundationVersionID, fields.FoundationVersionName
}

func TestFoundations(t *testing.T) {
	t.Parallel()

	t.Run("TemplateAdminLifecycle", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		admin, adminUser := env.templateAdmin(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID

		fileID := uploadFoundationArchive(t, admin, validFoundationFiles())
		env.auditor.ResetLogs()
		created, err := admin.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
			Name:            "network",
			DisplayName:     "Network",
			Description:     "Egress policy",
			Icon:            "/icon/network.svg",
			ProvisionerTags: map[string]string{"pool": "foundations"},
			FileID:          fileID,
		})
		require.NoError(t, err)
		assert.Equal(t, orgID, created.OrganizationID)
		assert.Equal(t, "network", created.Name)
		assert.Equal(t, "Network", created.DisplayName)
		assert.Equal(t, "Egress policy", created.Description)
		assert.Equal(t, "/icon/network.svg", created.Icon)
		assert.Equal(t, codersdk.ProvisionerTypeTerraform, created.Provisioner)
		assert.Equal(t, map[string]string{
			"pool":                  "foundations",
			provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			provisionersdk.TagOwner: "",
		}, created.ProvisionerTags)
		assert.Equal(t, codersdk.FoundationStatusNeverApplied, created.Status)
		assert.True(t, created.PreventDestroyWithWorkspaces)
		assert.Nil(t, created.AppliedVersionID)
		assert.Nil(t, created.StateBuildID)
		assert.Nil(t, created.ActiveBuildID)
		assert.Nil(t, created.OutputSnapshotID)
		assert.NotNil(t, created.Outputs)
		assert.Empty(t, created.Outputs)
		assert.NotNil(t, created.Templates)
		assert.Empty(t, created.Templates)
		assert.Equal(t, adminUser.ID, created.CreatedBy.ID)
		assert.Equal(t, adminUser.Username, created.CreatedBy.Username)
		require.NotNil(t, created.LatestVersionID)

		// The first version is created with the foundation.
		versions, err := admin.FoundationVersions(ctx, created.ID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		assert.Equal(t, *created.LatestVersionID, versions[0].ID)
		assert.Equal(t, fileID, versions[0].FileID)
		assert.NotEmpty(t, versions[0].Name)
		assert.Equal(t, adminUser.ID, versions[0].CreatedBy.ID)

		require.Len(t, env.auditor.AuditLogs(), 1)
		createLog := env.auditor.AuditLogs()[0]
		assert.Equal(t, database.AuditActionCreate, createLog.Action)
		assert.Equal(t, database.ResourceTypeFoundation, createLog.ResourceType)
		assert.Equal(t, created.ID, createLog.ResourceID)
		assert.Equal(t, "network", createLog.ResourceTarget)
		assert.Equal(t, orgID, createLog.OrganizationID)
		versionID, versionName := foundationVersionAuditFields(t, createLog)
		assert.Equal(t, versions[0].ID, versionID)
		assert.Equal(t, versions[0].Name, versionName)

		got, err := admin.Foundation(ctx, created.ID)
		require.NoError(t, err)
		assert.Equal(t, created, got)

		listed, err := admin.Foundations(ctx, orgID)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assert.Equal(t, created, listed[0])

		env.auditor.ResetLogs()
		updated, err := admin.UpdateFoundation(ctx, created.ID, codersdk.UpdateFoundationRequest{
			Name:            ptr.Ref("shared-network"),
			Description:     ptr.Ref("Shared egress policy"),
			ProvisionerTags: &map[string]string{"pool": "infra"},
		})
		require.NoError(t, err)
		assert.Equal(t, "shared-network", updated.Name)
		assert.Equal(t, "Network", updated.DisplayName, "omitted fields are unchanged")
		assert.Equal(t, "Shared egress policy", updated.Description)
		assert.Equal(t, "/icon/network.svg", updated.Icon)
		assert.Equal(t, "infra", updated.ProvisionerTags["pool"])
		assert.Equal(t, provisionersdk.ScopeOrganization, updated.ProvisionerTags[provisionersdk.TagScope])
		assert.True(t, updated.PreventDestroyWithWorkspaces)
		require.Len(t, env.auditor.AuditLogs(), 1)
		assert.Equal(t, database.AuditActionWrite, env.auditor.AuditLogs()[0].Action)
		assert.Equal(t, database.ResourceTypeFoundation, env.auditor.AuditLogs()[0].ResourceType)
		assert.Equal(t, created.ID, env.auditor.AuditLogs()[0].ResourceID)

		// Template admins can apply, so they can turn destroy protection off.
		updated, err = admin.UpdateFoundation(ctx, created.ID, codersdk.UpdateFoundationRequest{
			PreventDestroyWithWorkspaces: ptr.Ref(false),
		})
		require.NoError(t, err)
		assert.False(t, updated.PreventDestroyWithWorkspaces)
		assert.Equal(t, "shared-network", updated.Name)

		got, err = env.owner.Foundation(ctx, created.ID)
		require.NoError(t, err)
		assert.Equal(t, updated, got)
	})

	t.Run("CreateWithoutFile", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		created, err := env.owner.CreateFoundation(ctx, env.ownerUser.OrganizationID, codersdk.CreateFoundationRequest{
			Name: "cache",
		})
		require.NoError(t, err)
		assert.Nil(t, created.LatestVersionID)
		versions, err := env.owner.FoundationVersions(ctx, created.ID)
		require.NoError(t, err)
		assert.Empty(t, versions)
	})

	t.Run("DuplicateName", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID

		_, err := env.owner.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{Name: "network"})
		require.NoError(t, err)
		other, err := env.owner.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{Name: "cache"})
		require.NoError(t, err)

		// Names are unique regardless of case.
		_, err = env.owner.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{Name: "Network"})
		requireSDKStatus(t, err, http.StatusConflict)

		_, err = env.owner.UpdateFoundation(ctx, other.ID, codersdk.UpdateFoundationRequest{Name: ptr.Ref("network")})
		requireSDKStatus(t, err, http.StatusConflict)
	})

	t.Run("InvalidRequests", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID

		_, err := env.owner.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{Name: "not a valid name"})
		requireSDKStatus(t, err, http.StatusBadRequest)

		// Foundation builds are organization jobs.
		_, err = env.owner.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
			Name:            "network",
			ProvisionerTags: map[string]string{provisionersdk.TagScope: provisionersdk.ScopeUser},
		})
		requireSDKStatus(t, err, http.StatusBadRequest)

		created, err := env.owner.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{Name: "network"})
		require.NoError(t, err)
		_, err = env.owner.UpdateFoundation(ctx, created.ID, codersdk.UpdateFoundationRequest{
			ProvisionerTags: &map[string]string{provisionersdk.TagScope: provisionersdk.ScopeUser},
		})
		requireSDKStatus(t, err, http.StatusBadRequest)

		_, err = env.owner.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
			Name:   "missing-file",
			FileID: uuid.New(),
		})
		requireSDKStatus(t, err, http.StatusNotFound)
	})

	t.Run("MemberWithoutPermission", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID

		created, err := env.owner.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
			Name:   "network",
			FileID: uploadFoundationArchive(t, env.owner, validFoundationFiles()),
		})
		require.NoError(t, err)
		require.NotNil(t, created.LatestVersionID)

		memberClient, _ := coderdtest.CreateAnotherUser(t, env.owner.Client, orgID)
		member := codersdk.NewExperimentalClient(memberClient)

		listed, err := member.Foundations(ctx, orgID)
		require.NoError(t, err)
		assert.Empty(t, listed)

		_, err = member.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{Name: "mine"})
		requireSDKStatus(t, err, http.StatusForbidden)

		// Foundations the member cannot read are hidden.
		_, err = member.Foundation(ctx, created.ID)
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = member.UpdateFoundation(ctx, created.ID, codersdk.UpdateFoundationRequest{Description: ptr.Ref("x")})
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = member.FoundationVersions(ctx, created.ID)
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = member.FoundationVersion(ctx, created.ID, *created.LatestVersionID)
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = member.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			FromVersionID: *created.LatestVersionID,
		})
		requireSDKStatus(t, err, http.StatusNotFound)
	})

	t.Run("ReaderCannotEdit", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		created, err := env.owner.CreateFoundation(ctx, env.ownerUser.OrganizationID, codersdk.CreateFoundationRequest{
			Name:   "network",
			FileID: uploadFoundationArchive(t, env.owner, validFoundationFiles()),
		})
		require.NoError(t, err)

		reader := env.customRoleUser(t, policy.ActionRead)
		got, err := reader.Foundation(ctx, created.ID)
		require.NoError(t, err)
		assert.Equal(t, created.ID, got.ID)
		// Readers see who created the foundation.
		assert.Equal(t, env.ownerUser.UserID, got.CreatedBy.ID)
		assert.NotEmpty(t, got.CreatedBy.Username)

		_, err = reader.UpdateFoundation(ctx, created.ID, codersdk.UpdateFoundationRequest{Description: ptr.Ref("x")})
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = reader.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			FromVersionID: *created.LatestVersionID,
		})
		requireSDKStatus(t, err, http.StatusForbidden)
	})

	t.Run("DestroyProtectionRequiresApply", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID

		editor := env.customRoleUser(t, policy.ActionRead, policy.ActionCreate, policy.ActionUpdate)

		// Creating a foundation without destroy protection takes apply.
		_, err := editor.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
			Name:                         "unprotected",
			PreventDestroyWithWorkspaces: ptr.Ref(false),
		})
		requireSDKStatus(t, err, http.StatusForbidden)
		created, err := editor.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
			Name:                         "protected",
			PreventDestroyWithWorkspaces: ptr.Ref(true),
		})
		require.NoError(t, err)
		assert.True(t, created.PreventDestroyWithWorkspaces)

		// So does changing it on an existing foundation.
		env.auditor.ResetLogs()
		_, err = editor.UpdateFoundation(ctx, created.ID, codersdk.UpdateFoundationRequest{
			Description:                  ptr.Ref("changed"),
			PreventDestroyWithWorkspaces: ptr.Ref(false),
		})
		requireSDKStatus(t, err, http.StatusForbidden)
		require.Len(t, env.auditor.AuditLogs(), 1)
		assert.Equal(t, int32(http.StatusForbidden), env.auditor.AuditLogs()[0].StatusCode)

		got, err := editor.Foundation(ctx, created.ID)
		require.NoError(t, err)
		assert.True(t, got.PreventDestroyWithWorkspaces)
		assert.Empty(t, got.Description, "a rejected update changes nothing")

		// Settings other than destroy protection only take update, and
		// restating the current protection is not a change.
		updated, err := editor.UpdateFoundation(ctx, created.ID, codersdk.UpdateFoundationRequest{
			Description:                  ptr.Ref("changed"),
			PreventDestroyWithWorkspaces: ptr.Ref(true),
		})
		require.NoError(t, err)
		assert.Equal(t, "changed", updated.Description)

		applier := env.customRoleUser(t, policy.ActionRead, policy.ActionCreate, policy.ActionUpdate, policy.ActionApply)
		updated, err = applier.UpdateFoundation(ctx, created.ID, codersdk.UpdateFoundationRequest{
			PreventDestroyWithWorkspaces: ptr.Ref(false),
		})
		require.NoError(t, err)
		assert.False(t, updated.PreventDestroyWithWorkspaces)

		unprotected, err := applier.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
			Name:                         "unprotected",
			PreventDestroyWithWorkspaces: ptr.Ref(false),
		})
		require.NoError(t, err)
		assert.False(t, unprotected.PreventDestroyWithWorkspaces)
	})

	t.Run("Versions", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		admin, adminUser := env.templateAdmin(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID

		created, err := admin.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{Name: "network"})
		require.NoError(t, err)

		firstFile := uploadFoundationArchive(t, admin, validFoundationFiles())
		env.auditor.ResetLogs()
		first, err := admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			Name:    "v1",
			Message: "Initial policy",
			FileID:  firstFile,
		})
		require.NoError(t, err)
		assert.Equal(t, "v1", first.Name)
		assert.Equal(t, "Initial policy", first.Message)
		assert.Equal(t, firstFile, first.FileID)
		assert.Equal(t, created.ID, first.FoundationID)
		assert.Equal(t, orgID, first.OrganizationID)
		assert.Equal(t, adminUser.ID, first.CreatedBy.ID)

		require.Len(t, env.auditor.AuditLogs(), 1)
		versionLog := env.auditor.AuditLogs()[0]
		assert.Equal(t, database.AuditActionWrite, versionLog.Action)
		assert.Equal(t, database.ResourceTypeFoundation, versionLog.ResourceType)
		assert.Equal(t, created.ID, versionLog.ResourceID)
		versionID, versionName := foundationVersionAuditFields(t, versionLog)
		assert.Equal(t, first.ID, versionID)
		assert.Equal(t, "v1", versionName)

		second, err := admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			FileID: uploadFoundationArchive(t, admin, validFoundationFiles()),
		})
		require.NoError(t, err)
		assert.NotEmpty(t, second.Name, "a name is generated")
		assert.NotEqual(t, first.FileID, second.FileID)

		// Rolling back copies an earlier version's files.
		rollback, err := admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			Name:          "rollback",
			FromVersionID: first.ID,
		})
		require.NoError(t, err)
		assert.Equal(t, first.FileID, rollback.FileID)
		assert.NotEqual(t, first.ID, rollback.ID)

		versions, err := admin.FoundationVersions(ctx, created.ID)
		require.NoError(t, err)
		require.Len(t, versions, 3)
		assert.Equal(t, []uuid.UUID{rollback.ID, second.ID, first.ID}, []uuid.UUID{versions[0].ID, versions[1].ID, versions[2].ID})

		got, err := admin.FoundationVersion(ctx, created.ID, first.ID)
		require.NoError(t, err)
		assert.Equal(t, first, got)

		foundation, err := admin.Foundation(ctx, created.ID)
		require.NoError(t, err)
		require.NotNil(t, foundation.LatestVersionID)
		assert.Equal(t, rollback.ID, *foundation.LatestVersionID)

		_, err = admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			Name:          "v1",
			FromVersionID: first.ID,
		})
		requireSDKStatus(t, err, http.StatusConflict)

		// Exactly one source is required.
		_, err = admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{})
		requireSDKStatus(t, err, http.StatusBadRequest)
		_, err = admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			FileID:        firstFile,
			FromVersionID: first.ID,
		})
		requireSDKStatus(t, err, http.StatusBadRequest)

		// Versions of other foundations are not found through this one.
		other, err := admin.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
			Name:   "cache",
			FileID: uploadFoundationArchive(t, admin, validFoundationFiles()),
		})
		require.NoError(t, err)
		_, err = admin.FoundationVersion(ctx, created.ID, *other.LatestVersionID)
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			FromVersionID: *other.LatestVersionID,
		})
		requireSDKStatus(t, err, http.StatusNotFound)
		_, err = admin.FoundationVersion(ctx, created.ID, uuid.New())
		requireSDKStatus(t, err, http.StatusNotFound)
	})

	t.Run("ArchiveValidation", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		admin, _ := env.templateAdmin(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID

		created, err := admin.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{Name: "network"})
		require.NoError(t, err)

		for _, tc := range []struct {
			name  string
			files map[string]string
			path  string
		}{
			{
				name:  "RootState",
				files: map[string]string{"main.tf": `output "a" { value = 1 }`, "terraform.tfstate": "{}"},
				path:  "terraform.tfstate",
			},
			{
				name:  "TerraformDirectory",
				files: map[string]string{"main.tf": `output "a" { value = 2 }`, ".terraform/terraform.tfstate": "{}"},
				path:  ".terraform/",
			},
			{
				name:  "BackendBlock",
				files: map[string]string{"backend.tf": `terraform { backend "s3" {} }`},
				path:  "backend.tf",
			},
		} {
			fileID := uploadFoundationArchive(t, admin, tc.files)
			_, err := admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{FileID: fileID})
			sdkErr := requireSDKStatus(t, err, http.StatusBadRequest)
			assert.Contains(t, sdkErr.Message, tc.path, tc.name)

			// Creating a foundation with the archive fails without
			// creating the foundation.
			_, err = admin.CreateFoundation(ctx, orgID, codersdk.CreateFoundationRequest{
				Name:   "rejected",
				FileID: fileID,
			})
			sdkErr = requireSDKStatus(t, err, http.StatusBadRequest)
			assert.Contains(t, sdkErr.Message, tc.path, tc.name)
		}

		listed, err := admin.Foundations(ctx, orgID)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assert.Nil(t, listed[0].LatestVersionID)

		// Child modules may bring their own backend blocks and state, which
		// Terraform ignores.
		version, err := admin.CreateFoundationVersion(ctx, created.ID, codersdk.CreateFoundationVersionRequest{
			FileID: uploadFoundationArchive(t, admin, map[string]string{
				"main.tf":                           `module "net" { source = "./modules/net" }`,
				"modules/net/main.tf":               `terraform { backend "local" {} }`,
				"modules/net/terraform.tfstate":     "{}",
				"modules/net/terraform.tfstate.bak": "{}",
			}),
		})
		require.NoError(t, err)
		assert.Equal(t, created.ID, version.FoundationID)
	})

	t.Run("Outputs", func(t *testing.T) {
		t.Parallel()
		env := newFoundationsTestEnv(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		orgID := env.ownerUser.OrganizationID
		secret := "sensitive-output-" + uuid.NewString()

		seeded := dbgen.Foundation(t, env.db, database.Foundation{
			OrganizationID: orgID,
			CreatedBy:      env.ownerUser.UserID,
		})
		version := dbgen.FoundationVersion(t, env.db, database.FoundationVersion{FoundationID: seeded.ID})
		build := dbgen.FoundationBuild(t, env.db, database.FoundationBuild{
			FoundationID:        seeded.ID,
			FoundationVersionID: version.ID,
			Action:              database.FoundationBuildActionApply,
		})

		attached := dbgen.Template(t, env.db, database.Template{OrganizationID: orgID, CreatedBy: env.ownerUser.UserID, Name: "attached"})
		pending := dbgen.Template(t, env.db, database.Template{OrganizationID: orgID, CreatedBy: env.ownerUser.UserID, Name: "pending"})
		detached := dbgen.Template(t, env.db, database.Template{OrganizationID: orgID, CreatedBy: env.ownerUser.UserID, Name: "detached"})
		for _, template := range []database.Template{attached, pending} {
			require.NoError(t, env.db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
				ID:           template.ID,
				FoundationID: uuid.NullUUID{UUID: seeded.ID, Valid: true},
				UpdatedAt:    template.UpdatedAt,
			}))
		}

		snapshot := dbgen.FoundationOutputSnapshot(t, env.db, database.FoundationOutputSnapshot{
			FoundationID:    seeded.ID,
			BuildID:         build.ID,
			PublicValues:    json.RawMessage(`{"namespace": "shared"}`),
			SensitiveValues: []byte(`{"database_url": "` + secret + `"}`),
			OutputMetadata: json.RawMessage(`{
				"namespace": {"type": "string", "sensitive": false},
				"database_url": {"type": "string", "sensitive": true}
			}`),
			TemplateIDs: []uuid.UUID{attached.ID, detached.ID},
		})
		_, err := env.db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
			FoundationID: seeded.ID,
			BuildID:      build.ID,
		})
		require.NoError(t, err)
		_, err = env.db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
			FoundationID:     seeded.ID,
			BuildID:          build.ID,
			Status:           database.FoundationStatusApplied,
			StateBuildID:     uuid.NullUUID{UUID: build.ID, Valid: true},
			OutputSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
		})
		require.NoError(t, err)

		got, err := env.owner.Foundation(ctx, seeded.ID)
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationStatusApplied, got.Status)
		require.NotNil(t, got.AppliedVersionID)
		assert.Equal(t, version.ID, *got.AppliedVersionID)
		require.NotNil(t, got.StateBuildID)
		assert.Equal(t, build.ID, *got.StateBuildID)
		require.NotNil(t, got.OutputSnapshotID)
		assert.Equal(t, snapshot.ID, *got.OutputSnapshotID)
		assert.Nil(t, got.ActiveBuildID)
		assert.Equal(t, []codersdk.FoundationOutput{
			{Name: "database_url", Type: json.RawMessage(`"string"`), Sensitive: true},
			{Name: "namespace", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"shared"`)},
		}, got.Outputs)
		assert.Equal(t, []codersdk.FoundationTemplate{
			{ID: attached.ID, Name: attached.Name, DisplayName: attached.DisplayName, Icon: attached.Icon, Associated: true, InLastApply: true},
			{ID: detached.ID, Name: detached.Name, DisplayName: detached.DisplayName, Icon: detached.Icon, Associated: false, InLastApply: true},
			{ID: pending.ID, Name: pending.Name, DisplayName: pending.DisplayName, Icon: pending.Icon, Associated: true, InLastApply: false},
		}, got.Templates)

		// The sensitive value never appears in a response.
		for _, path := range []string{
			"/api/experimental/foundations/" + seeded.ID.String(),
			"/api/experimental/organizations/" + orgID.String() + "/foundations",
		} {
			res, err := env.owner.Request(ctx, http.MethodGet, path, nil)
			require.NoError(t, err)
			body, err := io.ReadAll(res.Body)
			_ = res.Body.Close()
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, res.StatusCode, string(body))
			assert.NotContains(t, string(body), secret)
		}
	})

	t.Run("ExperimentDisabled", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, nil)
		owner := coderdtest.CreateFirstUser(t, client)
		exp := codersdk.NewExperimentalClient(client)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := exp.Foundations(ctx, owner.OrganizationID)
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = exp.CreateFoundation(ctx, owner.OrganizationID, codersdk.CreateFoundationRequest{Name: "network"})
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = exp.Foundation(ctx, uuid.New())
		requireSDKStatus(t, err, http.StatusForbidden)
		_, err = exp.FoundationVersions(ctx, uuid.New())
		requireSDKStatus(t, err, http.StatusForbidden)
	})
}
