package coderd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations/foundationstest"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestFoundationsExperiment(t *testing.T) {
	t.Parallel()

	// The request names a foundation that does not exist, so the routes
	// answer it with the same 404 whichever of them are registered.
	for _, tc := range []struct {
		name        string
		experiments []string
		wantStatus  int
		wantMessage string
	}{
		{
			name:        "Disabled",
			experiments: nil,
			wantStatus:  http.StatusForbidden,
			wantMessage: string(codersdk.ExperimentFoundations),
		},
		{
			name:        "Enabled",
			experiments: []string{string(codersdk.ExperimentFoundations)},
			wantStatus:  http.StatusNotFound,
			wantMessage: httpapi.ResourceNotFoundResponse.Message,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ownerClient := coderdtest.New(t, &coderdtest.Options{
				DeploymentValues: coderdtest.DeploymentValues(t, func(v *codersdk.DeploymentValues) {
					v.Experiments = tc.experiments
				}),
			})
			owner := coderdtest.CreateFirstUser(t, ownerClient)
			client, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))

			ctx := testutil.Context(t, testutil.WaitLong)
			res, err := client.Request(ctx, http.MethodGet,
				fmt.Sprintf("/api/experimental/organizations/%s/foundations/%s", owner.OrganizationID, uuid.New()), nil)
			require.NoError(t, err)
			defer res.Body.Close()

			sdkErr, ok := codersdk.AsError(codersdk.ReadBodyAsError(res))
			require.True(t, ok)
			require.Equal(t, tc.wantStatus, sdkErr.StatusCode())
			require.Contains(t, sdkErr.Message, tc.wantMessage)
		})
	}
}

// requireFoundationsEqual compares foundations as the API returns them. Times
// are compared as instants.
func requireFoundationsEqual(t *testing.T, want, got []codersdk.Foundation) {
	t.Helper()
	require.Len(t, got, len(want))
	for i := range want {
		require.True(t, want[i].CreatedAt.Equal(got[i].CreatedAt), "created_at of %q", want[i].Name)
		require.True(t, want[i].UpdatedAt.Equal(got[i].UpdatedAt), "updated_at of %q", want[i].Name)
		got[i].CreatedAt = want[i].CreatedAt
		got[i].UpdatedAt = want[i].UpdatedAt
	}
	require.Equal(t, want, got)
}

func TestFoundationsByOrganization(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	// Three foundations that differ in every field the list shows, one that
	// is deleted and one of another organization.
	neverApplied := dbgen.Foundation(t, ft.db, database.Foundation{
		OrganizationID:  ft.orgID,
		CreatedBy:       ft.userID,
		Provisioner:     database.ProvisionerTypeTerraform,
		Name:            "alpha",
		DisplayName:     "Alpha",
		Description:     "The network.",
		Icon:            "/emojis/1f310.png",
		ProvisionerTags: database.StringMap{"cluster": "a"},
	})

	// The names differ in case, and the list ignores it.
	applied := dbgen.Foundation(t, ft.db, database.Foundation{
		OrganizationID: ft.orgID,
		CreatedBy:      ft.readerID,
		Provisioner:    database.ProvisionerTypeTerraform,
		Name:           "Bravo",
	})
	appliedVersion := ft.version(t, applied)
	state := []byte(`{"version": 4, "serial": 1, "lineage": "a", "resources": []}`)
	appliedBuild := ft.build(t, appliedVersion, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: state,
	}, succeededFoundationJob(0))
	// A Plan that carries pushed state holds the current state from then on.
	stateBuild := ft.build(t, appliedVersion, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionPlan,
		ProvisionerState: state,
	}, succeededFoundationJob(2))

	// An Apply failed and left no state, and the next one is running. The
	// second version is the latest.
	// Its tags are stored as a JSON null.
	failed, err := ft.db.InsertFoundation(ctx, database.InsertFoundationParams{
		ID:              uuid.New(),
		CreatedAt:       dbtime.Now(),
		UpdatedAt:       dbtime.Now(),
		OrganizationID:  ft.orgID,
		Name:            "charlie",
		DisplayName:     "",
		Description:     "",
		Icon:            "",
		Provisioner:     database.ProvisionerTypeTerraform,
		ProvisionerTags: nil,
		CreatedBy:       ft.userID,
	})
	require.NoError(t, err)
	require.Nil(t, failed.ProvisionerTags)
	failed, err = ft.db.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
		ID:                           failed.ID,
		UpdatedAt:                    dbtime.Now(),
		PreventDestroyWithWorkspaces: false,
	})
	require.NoError(t, err)
	failedVersion := ft.version(t, failed)
	ft.build(t, failedVersion, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, failedFoundationJob(0))
	failedLatestVersion := ft.version(t, failed)
	inProgressBuild := ft.build(t, failedLatestVersion, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, runningFoundationJob(2))

	dbgen.Foundation(t, ft.db, database.Foundation{
		OrganizationID: ft.orgID,
		CreatedBy:      ft.userID,
		Provisioner:    database.ProvisionerTypeTerraform,
		Name:           "delta",
		Deleted:        true,
	})
	dbgen.Foundation(t, ft.db, database.Foundation{
		OrganizationID: ft.otherOrgID,
		CreatedBy:      ft.userID,
		Provisioner:    database.ProvisionerTypeTerraform,
		Name:           "echo",
	})

	// Inserting a build updates the foundation, so the times are read back.
	applied, err = ft.db.GetFoundationByID(ctx, applied.ID)
	require.NoError(t, err)
	failed, err = ft.db.GetFoundationByID(ctx, failed.ID)
	require.NoError(t, err)

	want := []codersdk.Foundation{
		{
			ID:                           neverApplied.ID,
			OrganizationID:               ft.orgID,
			Name:                         "alpha",
			DisplayName:                  "Alpha",
			Description:                  "The network.",
			Icon:                         "/emojis/1f310.png",
			Provisioner:                  codersdk.ProvisionerTypeTerraform,
			ProvisionerTags:              map[string]string{"cluster": "a"},
			PreventDestroyWithWorkspaces: true,
			CreatedByID:                  ft.userID,
			CreatedAt:                    neverApplied.CreatedAt,
			UpdatedAt:                    neverApplied.UpdatedAt,
			Status:                       codersdk.FoundationStatusNeverApplied,
		},
		{
			ID:                           applied.ID,
			OrganizationID:               ft.orgID,
			Name:                         "Bravo",
			Provisioner:                  codersdk.ProvisionerTypeTerraform,
			ProvisionerTags:              map[string]string{},
			PreventDestroyWithWorkspaces: true,
			CreatedByID:                  ft.readerID,
			CreatedAt:                    applied.CreatedAt,
			UpdatedAt:                    applied.UpdatedAt,
			Status:                       codersdk.FoundationStatusApplied,
			LatestVersionID:              &appliedVersion.ID,
			AppliedBuildID:               &appliedBuild.ID,
			StateBuildID:                 &stateBuild.ID,
		},
		{
			ID:                   failed.ID,
			OrganizationID:       ft.orgID,
			Name:                 "charlie",
			Provisioner:          codersdk.ProvisionerTypeTerraform,
			ProvisionerTags:      map[string]string{},
			CreatedByID:          ft.userID,
			CreatedAt:            failed.CreatedAt,
			UpdatedAt:            failed.UpdatedAt,
			Status:               codersdk.FoundationStatusFailed,
			StateMayBeIncomplete: true,
			LatestVersionID:      &failedLatestVersion.ID,
			InProgressBuildID:    &inProgressBuild.ID,
		},
	}

	// The reader holds read and nothing else.
	got, err := ft.reader.Foundations(ctx, ft.orgID)
	require.NoError(t, err)
	requireFoundationsEqual(t, want, got)

	// A member with no role reads the organization and none of its
	// foundations.
	got, err = ft.member.Foundations(ctx, ft.orgID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Empty(t, got)

	// A caller with create and no read is in the same position.
	got, err = ft.creator.Foundations(ctx, ft.orgID)
	require.NoError(t, err)
	require.Empty(t, got)

	_, err = ft.otherOrgAdmin.Foundations(ctx, ft.orgID)
	var apiErr *codersdk.Error
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, http.StatusNotFound, apiErr.StatusCode())
}

func TestPostFoundation(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	// stored returns the organization's foundations with the given name,
	// deleted or not, as they are stored.
	stored := func(ctx context.Context, t *testing.T, name string) []database.Foundation {
		t.Helper()
		var found []database.Foundation
		for _, deleted := range []bool{false, true} {
			rows, err := ft.db.GetFoundationsByOrganizationID(ctx, database.GetFoundationsByOrganizationIDParams{
				OrganizationID: ft.orgID,
				Deleted:        deleted,
			})
			require.NoError(t, err)
			for _, row := range rows {
				if strings.EqualFold(row.Name, name) {
					found = append(found, row)
				}
			}
		}
		return found
	}

	t.Run("Created", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// The creator holds create and nothing else.
		got, err := ft.creator.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{
			Name:            "Network-A",
			DisplayName:     "Created",
			Description:     "The network.",
			Icon:            "/emojis/1f310.png",
			ProvisionerTags: map[string]string{"cluster": "a"},
		})
		require.NoError(t, err)

		rows := stored(ctx, t, "Network-A")
		require.Len(t, rows, 1)
		row := rows[0]
		require.Equal(t, database.Foundation{
			ID:                           got.ID,
			OrganizationID:               ft.orgID,
			Name:                         "Network-A",
			DisplayName:                  "Created",
			Description:                  "The network.",
			Icon:                         "/emojis/1f310.png",
			Provisioner:                  database.ProvisionerTypeTerraform,
			ProvisionerTags:              database.StringMap{"cluster": "a"},
			PreventDestroyWithWorkspaces: true,
			CreatedBy:                    ft.creatorID,
			CreatedAt:                    row.CreatedAt,
			UpdatedAt:                    row.CreatedAt,
			Deleted:                      false,
		}, row)
		require.WithinDuration(t, dbtime.Now(), row.CreatedAt, testutil.WaitLong)

		requireFoundationsEqual(t, []codersdk.Foundation{{
			ID:                           row.ID,
			OrganizationID:               ft.orgID,
			Name:                         "Network-A",
			DisplayName:                  "Created",
			Description:                  "The network.",
			Icon:                         "/emojis/1f310.png",
			Provisioner:                  codersdk.ProvisionerTypeTerraform,
			ProvisionerTags:              map[string]string{"cluster": "a"},
			PreventDestroyWithWorkspaces: true,
			CreatedByID:                  ft.creatorID,
			CreatedAt:                    row.CreatedAt,
			UpdatedAt:                    row.UpdatedAt,
			Status:                       codersdk.FoundationStatusNeverApplied,
		}}, []codersdk.Foundation{got})

		require.True(t, ft.auditor.Contains(t, database.AuditLog{
			Action:         database.AuditActionCreate,
			ResourceType:   database.ResourceTypeFoundation,
			ResourceID:     row.ID,
			ResourceTarget: "Network-A",
			UserID:         ft.creatorID,
			OrganizationID: ft.orgID,
			StatusCode:     http.StatusCreated,
		}), "audit entry of the create")
	})

	t.Run("TagsNotGiven", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		for name, tags := range map[string]map[string]string{
			"tags-absent": nil,
			"tags-empty":  {},
		} {
			got, err := ft.creator.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{
				Name:            name,
				ProvisionerTags: tags,
			})
			require.NoError(t, err)
			require.Equal(t, map[string]string{}, got.ProvisionerTags)

			// The row holds an empty map, not a JSON null.
			rows := stored(ctx, t, name)
			require.Len(t, rows, 1)
			require.Equal(t, database.StringMap{}, rows[0].ProvisionerTags)
		}
	})

	t.Run("NotAllowed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// None of these callers holds create. The planner holds read and
		// update, and the deleter read and delete.
		for name, caller := range map[string]*codersdk.ExperimentalClient{
			"reader":  ft.reader,
			"planner": ft.planner,
			"deleter": ft.deleter,
			"member":  ft.member,
		} {
			_, err := caller.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{Name: "refused-" + name})
			requireStatus(t, err, http.StatusForbidden)
			require.Empty(t, stored(ctx, t, "refused-"+name))
		}

		// A caller without create is told so, whatever the request holds.
		_, err := ft.member.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{Name: "not a name"})
		requireStatus(t, err, http.StatusForbidden)

		_, err = ft.otherOrgAdmin.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{Name: "refused-other-org"})
		requireStatus(t, err, http.StatusNotFound)
		require.Empty(t, stored(ctx, t, "refused-other-org"))
	})

	t.Run("NameParsesAsID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// 32 hexadecimal digits are a valid name and a UUID without hyphens.
		const name = "0123456789abcdef0123456789abcdef"
		_, err := ft.creator.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{Name: name})
		apiErr := requireStatus(t, err, http.StatusBadRequest)
		require.Equal(t, "The name parses as an ID.", apiErr.Message)
		require.Len(t, apiErr.Validations, 1)
		require.Equal(t, "name", apiErr.Validations[0].Field)
		require.Empty(t, stored(ctx, t, name))
	})

	t.Run("ReservedTags", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		for name, tags := range map[string]map[string]string{
			"tags-scope": {"cluster": "a", "scope": "organization"},
			"tags-owner": {"owner": ""},
		} {
			_, err := ft.creator.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{
				Name:            name,
				ProvisionerTags: tags,
			})
			apiErr := requireStatus(t, err, http.StatusBadRequest)
			require.Equal(t, "The provisioner tags hold a key that a foundation cannot set.", apiErr.Message)
			require.Len(t, apiErr.Validations, 1)
			require.Equal(t, "provisioner_tags", apiErr.Validations[0].Field)
			require.Empty(t, stored(ctx, t, name))
		}
	})

	t.Run("NameTaken", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		first, err := ft.creator.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{Name: "taken"})
		require.NoError(t, err)

		// Names differ by more than their case.
		_, err = ft.creator.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{Name: "Taken"})
		apiErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, `A foundation named "Taken" already exists in the organization.`, apiErr.Message)
		require.Len(t, apiErr.Validations, 1)
		require.Equal(t, "name", apiErr.Validations[0].Field)
		require.Len(t, stored(ctx, t, "taken"), 1)

		// The name of a deleted foundation is free.
		err = ft.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			ID:        first.ID,
			UpdatedAt: dbtime.Now(),
		})
		require.NoError(t, err)
		second, err := ft.creator.CreateFoundation(ctx, ft.orgID, codersdk.CreateFoundationRequest{Name: "Taken"})
		require.NoError(t, err)
		require.NotEqual(t, first.ID, second.ID)
	})

	t.Run("InvalidRequest", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		for _, tc := range []struct {
			field string
			req   codersdk.CreateFoundationRequest
		}{
			{field: "name", req: codersdk.CreateFoundationRequest{Name: "not a name"}},
			{field: "display_name", req: codersdk.CreateFoundationRequest{Name: "invalid-display-name", DisplayName: " padded "}},
			{field: "description", req: codersdk.CreateFoundationRequest{Name: "invalid-description", Description: strings.Repeat("a", 129)}},
			{field: "icon", req: codersdk.CreateFoundationRequest{Name: "invalid-icon", Icon: strings.Repeat("a", 257)}},
			// A NUL character.
			{field: "display_name", req: codersdk.CreateFoundationRequest{Name: "nul-display-name", DisplayName: "a\x00b"}},
			{field: "description", req: codersdk.CreateFoundationRequest{Name: "nul-description", Description: "a\x00b"}},
			{field: "icon", req: codersdk.CreateFoundationRequest{Name: "nul-icon", Icon: "a\x00b"}},
		} {
			_, err := ft.creator.CreateFoundation(ctx, ft.orgID, tc.req)
			apiErr := requireStatus(t, err, http.StatusBadRequest)
			require.Len(t, apiErr.Validations, 1, tc.field)
			require.Equal(t, tc.field, apiErr.Validations[0].Field)
			require.Empty(t, stored(ctx, t, tc.req.Name), tc.field)
		}
	})
}

func TestPatchFoundation(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	// seed inserts a foundation with every setting set, so that a request
	// that leaves one out can be seen to keep it.
	seed := func(t *testing.T) database.Foundation {
		t.Helper()
		return dbgen.Foundation(t, ft.db, database.Foundation{
			OrganizationID:  ft.orgID,
			CreatedBy:       ft.userID,
			Provisioner:     database.ProvisionerTypeTerraform,
			Name:            "before-" + uuid.NewString()[:8],
			DisplayName:     "Before",
			Description:     "Before the edit.",
			Icon:            "/emojis/1f3d7.png",
			ProvisionerTags: database.StringMap{"cluster": "a"},
			CreatedAt:       dbtime.Now().Add(-time.Hour),
			UpdatedAt:       dbtime.Now().Add(-time.Hour),
		})
	}
	stored := func(ctx context.Context, t *testing.T, id uuid.UUID) database.Foundation {
		t.Helper()
		row, err := ft.db.GetFoundationByID(ctx, id)
		require.NoError(t, err)
		return row
	}

	t.Run("EverySetting", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		before := seed(t)
		version := ft.version(t, before)

		// The operator holds read, update and apply.
		got, err := ft.operator.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{
			Name:                         new("after-" + before.ID.String()[:8]),
			DisplayName:                  new("After"),
			Description:                  new("After the edit."),
			Icon:                         new("/emojis/1f310.png"),
			ProvisionerTags:              &map[string]string{"cluster": "b", "region": "c"},
			PreventDestroyWithWorkspaces: new(false),
		})
		require.NoError(t, err)

		row := stored(ctx, t, before.ID)
		require.True(t, row.UpdatedAt.After(before.UpdatedAt), "updated_at")
		require.Equal(t, database.Foundation{
			ID:                           before.ID,
			OrganizationID:               ft.orgID,
			Name:                         "after-" + before.ID.String()[:8],
			DisplayName:                  "After",
			Description:                  "After the edit.",
			Icon:                         "/emojis/1f310.png",
			Provisioner:                  database.ProvisionerTypeTerraform,
			ProvisionerTags:              database.StringMap{"cluster": "b", "region": "c"},
			PreventDestroyWithWorkspaces: false,
			CreatedBy:                    ft.userID,
			CreatedAt:                    before.CreatedAt,
			UpdatedAt:                    row.UpdatedAt,
			Deleted:                      false,
		}, row)

		// The answer is the foundation as it is stored, with what its
		// versions and builds say about it.
		requireFoundationsEqual(t, []codersdk.Foundation{{
			ID:                           row.ID,
			OrganizationID:               ft.orgID,
			Name:                         row.Name,
			DisplayName:                  "After",
			Description:                  "After the edit.",
			Icon:                         "/emojis/1f310.png",
			Provisioner:                  codersdk.ProvisionerTypeTerraform,
			ProvisionerTags:              map[string]string{"cluster": "b", "region": "c"},
			PreventDestroyWithWorkspaces: false,
			CreatedByID:                  ft.userID,
			CreatedAt:                    row.CreatedAt,
			UpdatedAt:                    row.UpdatedAt,
			Status:                       codersdk.FoundationStatusNeverApplied,
			LatestVersionID:              &version.ID,
		}}, []codersdk.Foundation{got})

		require.True(t, ft.auditor.Contains(t, database.AuditLog{
			Action:         database.AuditActionWrite,
			ResourceType:   database.ResourceTypeFoundation,
			ResourceID:     row.ID,
			ResourceTarget: row.Name,
			UserID:         ft.operatorID,
			OrganizationID: ft.orgID,
			StatusCode:     http.StatusOK,
		}), "audit entry of the edit")
		audited, auditedAfter := ft.audited(t, database.AuditActionWrite, row.ID)
		require.Equal(t, before.Name, audited.Name)
		require.True(t, audited.PreventDestroyWithWorkspaces)
		require.Equal(t, row.Name, auditedAfter.Name)
		require.False(t, auditedAfter.PreventDestroyWithWorkspaces)
	})

	t.Run("KeepsWhatIsNotNamed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// Each request names one setting. The planner holds read and update.
		// The foundation is named by its ID.
		for _, tc := range []struct {
			setting string
			req     codersdk.UpdateFoundationRequest
			want    func(row *database.Foundation)
		}{
			{
				setting: "name",
				req:     codersdk.UpdateFoundationRequest{Name: new("Only-This")},
				want:    func(row *database.Foundation) { row.Name = "Only-This" },
			},
			{
				setting: "display_name",
				req:     codersdk.UpdateFoundationRequest{DisplayName: new("Only This")},
				want:    func(row *database.Foundation) { row.DisplayName = "Only This" },
			},
			{
				setting: "description",
				req:     codersdk.UpdateFoundationRequest{Description: new("Only this.")},
				want:    func(row *database.Foundation) { row.Description = "Only this." },
			},
			{
				setting: "icon",
				req:     codersdk.UpdateFoundationRequest{Icon: new("/emojis/1f310.png")},
				want:    func(row *database.Foundation) { row.Icon = "/emojis/1f310.png" },
			},
			{
				// Tags that are set to an empty map are stored as one.
				setting: "provisioner_tags",
				req:     codersdk.UpdateFoundationRequest{ProvisionerTags: &map[string]string{}},
				want:    func(row *database.Foundation) { row.ProvisionerTags = database.StringMap{} },
			},
		} {
			before := seed(t)
			got, err := ft.planner.UpdateFoundation(ctx, ft.orgID, before.ID.String(), tc.req)
			require.NoError(t, err, tc.setting)

			want := before
			tc.want(&want)
			row := stored(ctx, t, before.ID)
			require.True(t, row.UpdatedAt.After(before.UpdatedAt), "updated_at after an edit of %s", tc.setting)
			want.UpdatedAt = row.UpdatedAt
			require.Equal(t, want, row, tc.setting)

			require.Equal(t, want.Name, got.Name, tc.setting)
			require.Equal(t, want.DisplayName, got.DisplayName, tc.setting)
			require.Equal(t, want.Description, got.Description, tc.setting)
			require.Equal(t, want.Icon, got.Icon, tc.setting)
			require.Equal(t, map[string]string(want.ProvisionerTags), got.ProvisionerTags, tc.setting)
		}
	})

	t.Run("NothingToChange", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		before := seed(t)
		for _, req := range []codersdk.UpdateFoundationRequest{
			{},
			{
				Name:                         new(before.Name),
				DisplayName:                  new(before.DisplayName),
				Description:                  new(before.Description),
				Icon:                         new(before.Icon),
				ProvisionerTags:              &map[string]string{"cluster": "a"},
				PreventDestroyWithWorkspaces: new(true),
			},
		} {
			got, err := ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, req)
			require.NoError(t, err)
			require.Equal(t, before.ID, got.ID)
			require.Equal(t, before, stored(ctx, t, before.ID))
		}
	})

	t.Run("PreventDestroyWithWorkspaces", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		before := seed(t)
		require.True(t, before.PreventDestroyWithWorkspaces)

		// The planner cannot change it, and nothing else of the request is
		// stored either.
		_, err := ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{
			Description:                  new("Not stored."),
			PreventDestroyWithWorkspaces: new(false),
		})
		apiErr := requireStatus(t, err, http.StatusForbidden)
		require.Equal(t, "Changing prevent_destroy_with_workspaces needs the apply permission.", apiErr.Message)
		require.Equal(t, before, stored(ctx, t, before.ID))

		// The applier holds read and apply, and not update.
		_, err = ft.applier.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{
			PreventDestroyWithWorkspaces: new(false),
		})
		requireStatus(t, err, http.StatusForbidden)
		require.Equal(t, before, stored(ctx, t, before.ID))

		got, err := ft.operator.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{
			PreventDestroyWithWorkspaces: new(false),
		})
		require.NoError(t, err)
		require.False(t, got.PreventDestroyWithWorkspaces)
		row := stored(ctx, t, before.ID)
		require.False(t, row.PreventDestroyWithWorkspaces)
		require.True(t, row.UpdatedAt.After(before.UpdatedAt), "updated_at")

		// The planner may name the value it has.
		got, err = ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{
			Description:                  new("Stored."),
			PreventDestroyWithWorkspaces: new(false),
		})
		require.NoError(t, err)
		require.Equal(t, "Stored.", got.Description)
		require.False(t, got.PreventDestroyWithWorkspaces)
	})

	t.Run("NotAllowed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		before := seed(t)
		req := codersdk.UpdateFoundationRequest{Description: new("Not stored.")}

		// These callers can read the foundation and hold no update.
		for name, caller := range map[string]*codersdk.ExperimentalClient{
			"reader":  ft.reader,
			"applier": ft.applier,
			"deleter": ft.deleter,
		} {
			_, err := caller.UpdateFoundation(ctx, ft.orgID, before.Name, req)
			requireStatus(t, err, http.StatusForbidden)
			require.Equal(t, before, stored(ctx, t, before.ID), name)
		}
		// They are told so, whatever the request holds.
		_, err := ft.reader.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{Name: new("not a name")})
		requireStatus(t, err, http.StatusForbidden)

		// These cannot read it.
		for name, caller := range map[string]*codersdk.ExperimentalClient{
			"member":        ft.member,
			"creator":       ft.creator,
			"otherOrgAdmin": ft.otherOrgAdmin,
		} {
			_, err := caller.UpdateFoundation(ctx, ft.orgID, before.Name, req)
			requireStatus(t, err, http.StatusNotFound)
			require.Equal(t, before, stored(ctx, t, before.ID), name)
		}
	})

	t.Run("Refused", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		before := seed(t)
		other := seed(t)

		_, err := ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{
			Name: new("0123456789abcdef0123456789abcdef"),
		})
		apiErr := requireStatus(t, err, http.StatusBadRequest)
		require.Equal(t, "The name parses as an ID.", apiErr.Message)

		for _, tags := range []map[string]string{
			{"scope": "organization"},
			{"cluster": "b", "owner": ""},
		} {
			_, err = ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{
				Description:     new("Not stored."),
				ProvisionerTags: &tags,
			})
			apiErr = requireStatus(t, err, http.StatusBadRequest)
			require.Equal(t, "The provisioner tags hold a key that a foundation cannot set.", apiErr.Message)
		}

		// The name of another foundation, in another case.
		taken := strings.ToUpper(other.Name)
		_, err = ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{
			Description: new("Not stored."),
			Name:        &taken,
		})
		apiErr = requireStatus(t, err, http.StatusConflict)
		require.Equal(t, fmt.Sprintf("A foundation named %q already exists in the organization.", taken), apiErr.Message)

		for _, tc := range []struct {
			field string
			req   codersdk.UpdateFoundationRequest
		}{
			{field: "name", req: codersdk.UpdateFoundationRequest{Name: new("not a name")}},
			{field: "name", req: codersdk.UpdateFoundationRequest{Name: new("")}},
			{field: "display_name", req: codersdk.UpdateFoundationRequest{DisplayName: new(" padded ")}},
			{field: "description", req: codersdk.UpdateFoundationRequest{Description: new(strings.Repeat("a", 129))}},
			{field: "icon", req: codersdk.UpdateFoundationRequest{Icon: new(strings.Repeat("a", 257))}},
			// A NUL character.
			{field: "display_name", req: codersdk.UpdateFoundationRequest{DisplayName: new("a\x00b")}},
			{field: "description", req: codersdk.UpdateFoundationRequest{Description: new("a\x00b")}},
			{field: "icon", req: codersdk.UpdateFoundationRequest{Icon: new("a\x00b")}},
		} {
			_, err = ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, tc.req)
			apiErr = requireStatus(t, err, http.StatusBadRequest)
			require.Len(t, apiErr.Validations, 1, tc.field)
			require.Equal(t, tc.field, apiErr.Validations[0].Field)
		}

		require.Equal(t, before, stored(ctx, t, before.ID))

		// Its own name in another case is not taken.
		own := strings.ToUpper(before.Name)
		got, err := ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{Name: &own})
		require.NoError(t, err)
		require.Equal(t, own, got.Name)
	})

	t.Run("TakenNameDoesNotWait", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		before := seed(t)
		other := seed(t)

		// Another edit holds the row of the other foundation and has given
		// its name up, and has not committed. A write of that name waits
		// for it.
		release, holder := ft.holdFoundationRow(ctx, t, other.ID, func(tx database.Store, current database.Foundation) error {
			_, err := tx.UpdateFoundationMetaByID(ctx, database.UpdateFoundationMetaByIDParams{
				ID:              current.ID,
				UpdatedAt:       dbtime.Now(),
				Name:            "given-up-" + current.ID.String()[:8],
				DisplayName:     current.DisplayName,
				Description:     current.Description,
				Icon:            current.Icon,
				ProvisionerTags: current.ProvisionerTags,
			})
			return err
		})

		// The edit is answered while the row is held.
		_, err := ft.planner.UpdateFoundation(ctx, ft.orgID, before.Name, codersdk.UpdateFoundationRequest{Name: &other.Name})
		apiErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, fmt.Sprintf("A foundation named %q already exists in the organization.", other.Name), apiErr.Message)

		close(release)
		require.NoError(t, testutil.TryReceive(ctx, t, holder))
		require.Equal(t, before, stored(ctx, t, before.ID))
	})

	t.Run("Deleted", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		deleted := dbgen.Foundation(t, ft.db, database.Foundation{
			OrganizationID: ft.orgID,
			CreatedBy:      ft.userID,
			Provisioner:    database.ProvisionerTypeTerraform,
			Deleted:        true,
		})
		_, err := ft.planner.UpdateFoundation(ctx, ft.orgID, deleted.ID.String(), codersdk.UpdateFoundationRequest{
			Description: new("Not stored."),
		})
		requireStatus(t, err, http.StatusNotFound)
		require.Empty(t, stored(ctx, t, deleted.ID).Description)
	})
}

// holdFoundationRow locks the row of a foundation in a transaction, runs
// change in it and keeps the transaction open. It returns when the row is
// locked and changed. Closing release commits the transaction, and done then
// receives its error.
func (ft *foundationsTest) holdFoundationRow(ctx context.Context, t *testing.T, id uuid.UUID, change func(tx database.Store, current database.Foundation) error) (release chan<- struct{}, done <-chan error) {
	t.Helper()

	locked, releaseCh, doneCh := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		doneCh <- ft.db.InTx(func(tx database.Store) error {
			current, err := tx.GetFoundationByIDForUpdate(ctx, id)
			if err != nil {
				return err
			}
			if err := change(tx, current); err != nil {
				return err
			}
			close(locked)
			select {
			case <-releaseCh:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}, nil)
	}()
	testutil.TryReceive(ctx, t, locked)
	return releaseCh, doneCh
}

// TestPatchFoundationKeepsConcurrentEdit shows that an edit keeps what
// another edit of the same foundation stored while it waited.
func TestPatchFoundationKeepsConcurrentEdit(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	before := ft.foundation(t)

	// Another edit holds the row and has changed the description.
	release, first := ft.holdFoundationRow(ctx, t, before.ID, func(tx database.Store, current database.Foundation) error {
		_, err := tx.UpdateFoundationMetaByID(ctx, database.UpdateFoundationMetaByIDParams{
			ID:              current.ID,
			UpdatedAt:       dbtime.Now(),
			Name:            current.Name,
			DisplayName:     current.DisplayName,
			Description:     "From the first edit.",
			Icon:            current.Icon,
			ProvisionerTags: current.ProvisionerTags,
		})
		return err
	})

	second := make(chan error, 1)
	go func() {
		_, err := ft.planner.UpdateFoundation(ctx, ft.orgID, before.ID.String(), codersdk.UpdateFoundationRequest{
			Icon: new("/emojis/1f310.png"),
		})
		second <- err
	}()
	foundationstest.RequireWaitsForLock(ctx, t, ft.sqlDB)
	close(release)
	require.NoError(t, testutil.TryReceive(ctx, t, first))
	require.NoError(t, testutil.TryReceive(ctx, t, second))

	row, err := ft.db.GetFoundationByID(ctx, before.ID)
	require.NoError(t, err)
	require.Equal(t, "From the first edit.", row.Description)
	require.Equal(t, "/emojis/1f310.png", row.Icon)

	// The audit entry of the second edit starts from what the first stored.
	audited, auditedAfter := ft.audited(t, database.AuditActionWrite, before.ID)
	require.Equal(t, "From the first edit.", audited.Description)
	require.Empty(t, audited.Icon)
	require.Equal(t, "/emojis/1f310.png", auditedAfter.Icon)
}

// TestPatchFoundationSettingChangedMeanwhile shows that an edit compares
// prevent_destroy_with_workspaces with the value the foundation has when its
// row is locked. Each edit names true, the value the foundation has when the
// edit is sent, while another edit holds the row and has turned it off.
func TestPatchFoundationSettingChangedMeanwhile(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		caller func(ft *foundationsTest) *codersdk.ExperimentalClient
		// wantStatus is 0 when the edit is stored.
		wantStatus int
	}{
		{
			// The operator holds apply. The value it names is stored.
			name:   "WithApply",
			caller: func(ft *foundationsTest) *codersdk.ExperimentalClient { return ft.operator },
		},
		{
			// The planner holds no apply. Its edit is refused.
			name:       "WithoutApply",
			caller:     func(ft *foundationsTest) *codersdk.ExperimentalClient { return ft.planner },
			wantStatus: http.StatusForbidden,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ft := newFoundationsTest(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			before := ft.foundation(t)
			require.True(t, before.PreventDestroyWithWorkspaces)

			release, first := ft.holdFoundationRow(ctx, t, before.ID, func(tx database.Store, current database.Foundation) error {
				_, err := tx.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
					ID:                           current.ID,
					UpdatedAt:                    dbtime.Now(),
					PreventDestroyWithWorkspaces: false,
				})
				return err
			})

			second := make(chan error, 1)
			go func() {
				_, err := tc.caller(ft).UpdateFoundation(ctx, ft.orgID, before.ID.String(), codersdk.UpdateFoundationRequest{
					Description:                  new("With the setting."),
					PreventDestroyWithWorkspaces: new(true),
				})
				second <- err
			}()
			foundationstest.RequireWaitsForLock(ctx, t, ft.sqlDB)
			close(release)
			require.NoError(t, testutil.TryReceive(ctx, t, first))
			err := testutil.TryReceive(ctx, t, second)

			row, getErr := ft.db.GetFoundationByID(ctx, before.ID)
			require.NoError(t, getErr)
			if tc.wantStatus == 0 {
				require.NoError(t, err)
				require.True(t, row.PreventDestroyWithWorkspaces)
				require.Equal(t, "With the setting.", row.Description)
				return
			}
			apiErr := requireStatus(t, err, tc.wantStatus)
			require.Equal(t, "Changing prevent_destroy_with_workspaces needs the apply permission.", apiErr.Message)
			require.False(t, row.PreventDestroyWithWorkspaces)
			require.Empty(t, row.Description)
		})
	}
}

// TestPatchFoundationEditsAtOnce sends two edits of one foundation at the
// same moment, with nothing holding its row, and requires that both are
// stored.
func TestPatchFoundationEditsAtOnce(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	const rounds = 8
	type round struct {
		id   uuid.UUID
		errs chan error
	}
	start := make(chan struct{})
	all := make([]round, rounds)
	for i := range all {
		foundation := ft.foundation(t)
		all[i] = round{id: foundation.ID, errs: make(chan error, 2)}
		for _, req := range []codersdk.UpdateFoundationRequest{
			{Description: new("At once.")},
			{Icon: new("/emojis/1f310.png")},
		} {
			go func() {
				<-start
				_, err := ft.planner.UpdateFoundation(ctx, ft.orgID, foundation.ID.String(), req)
				all[i].errs <- err
			}()
		}
	}
	close(start)

	for _, round := range all {
		require.NoError(t, testutil.TryReceive(ctx, t, round.errs))
		require.NoError(t, testutil.TryReceive(ctx, t, round.errs))
		row, err := ft.db.GetFoundationByID(ctx, round.id)
		require.NoError(t, err)
		require.Equal(t, "At once.", row.Description)
		require.Equal(t, "/emojis/1f310.png", row.Icon)
	}
}

func TestDeleteFoundation(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	// A caller who can read, delete and apply the organization's
	// foundations, and nothing else.
	deleterWithApply, _ := ft.caller(t, onFoundations(policy.ActionRead, policy.ActionDelete, policy.ActionApply))
	// A caller who can read and delete the organization's foundations and
	// attach templates to them, and nothing else.
	deleterWithAttach, _ := ft.caller(t, onFoundations(policy.ActionRead, policy.ActionDelete, policy.ActionAttach))
	stateFile := func(resources string) []byte {
		return []byte(fmt.Sprintf(`{"version": 4, "serial": 1, "lineage": "a", "resources": [%s]}`, resources))
	}
	// applied returns a foundation, with its version, whose only build is
	// an Apply that succeeded and holds the given state.
	applied := func(t *testing.T, state []byte) (database.Foundation, database.FoundationVersion) {
		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		ft.build(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: state,
		}, succeededFoundationJob(0))
		return foundation, version
	}
	// requireDeleted requires that the foundation is stored as deleted, or
	// as not deleted.
	requireDeleted := func(ctx context.Context, t *testing.T, foundation database.Foundation, want bool) {
		t.Helper()
		stored, err := ft.db.GetFoundationByID(ctx, foundation.ID)
		require.NoError(t, err)
		require.Equal(t, want, stored.Deleted)
	}

	t.Run("NeverApplied", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.version(t, foundation)

		// A caller who can read and delete the foundation, and nothing
		// else.
		err := ft.deleter.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
		require.NoError(t, err)
		requireDeleted(ctx, t, foundation, true)
		require.True(t, ft.auditor.Contains(t, database.AuditLog{
			Action:         database.AuditActionDelete,
			ResourceType:   database.ResourceTypeFoundation,
			ResourceID:     foundation.ID,
			OrganizationID: ft.orgID,
			StatusCode:     http.StatusNoContent,
		}), "audit entry of the delete")

		// It is gone for the routes.
		err = ft.deleter.DeleteFoundation(ctx, ft.orgID, foundation.ID.String(), codersdk.DeleteFoundationOptions{})
		requireStatus(t, err, http.StatusNotFound)
	})

	t.Run("WithState", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// A state that holds no resources.
		foundation, _ := applied(t, stateFile(""))

		err := ft.deleter.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
		sdkErr := requireStatus(t, err, http.StatusForbidden)
		require.Equal(t, "Deleting this foundation needs the apply permission.", sdkErr.Message)
		requireDeleted(ctx, t, foundation, false)

		err = deleterWithApply.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
		require.NoError(t, err)
		requireDeleted(ctx, t, foundation, true)
	})

	t.Run("StateHoldsResources", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, _ := applied(t, stateFile(`{"mode": "managed", "type": "null_resource", "name": "a", "instances": []}`))

		err := deleterWithApply.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, "The foundation's state holds resources.", sdkErr.Message)
		// An orphan delete needs apply.
		err = ft.deleter.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{Orphan: true})
		sdkErr = requireStatus(t, err, http.StatusForbidden)
		require.Equal(t, "Deleting this foundation needs the apply permission.", sdkErr.Message)
		requireDeleted(ctx, t, foundation, false)

		err = deleterWithApply.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{Orphan: true})
		require.NoError(t, err)
		requireDeleted(ctx, t, foundation, true)
	})

	t.Run("StateMayBeIncomplete", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// An Apply that failed and saved no state.
		foundation := ft.foundation(t)
		ft.build(t, ft.version(t, foundation), database.FoundationBuildTable{
			Action: database.FoundationBuildActionApply,
		}, failedFoundationJob(0))

		err := ft.deleter.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, "The foundation's state may be incomplete.", sdkErr.Message)
		requireDeleted(ctx, t, foundation, false)

		err = deleterWithApply.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{Orphan: true})
		require.NoError(t, err)
		requireDeleted(ctx, t, foundation, true)
	})

	t.Run("BuildInProgress", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation, version := applied(t, stateFile(""))
		ft.build(t, version, database.FoundationBuildTable{
			Action: database.FoundationBuildActionApply,
		}, runningFoundationJob(2))

		for _, opts := range []codersdk.DeleteFoundationOptions{{}, {Orphan: true, Force: true}} {
			err := ft.admin.DeleteFoundation(ctx, ft.orgID, foundation.Name, opts)
			sdkErr := requireStatus(t, err, http.StatusConflict)
			require.Equal(t, "An Apply or a Destroy of this foundation has not finished.", sdkErr.Message)
		}
		requireDeleted(ctx, t, foundation, false)
	})

	t.Run("DependentWorkspaces", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.dependentWorkspace(ctx, t, foundation)

		for _, opts := range []codersdk.DeleteFoundationOptions{{}, {Orphan: true, Force: true}} {
			err := ft.admin.DeleteFoundation(ctx, ft.orgID, foundation.Name, opts)
			sdkErr := requireStatus(t, err, http.StatusConflict)
			require.Equal(t, "Workspaces depend on this foundation.", sdkErr.Message)
		}
		requireDeleted(ctx, t, foundation, false)
	})

	t.Run("TemplatesAttached", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// A template with no workspace is attached.
		foundation := ft.foundation(t)
		template := ft.attachedTemplate(ctx, t, foundation)

		err := ft.deleter.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, "Templates are attached to this foundation.", sdkErr.Message)
		require.Contains(t, sdkErr.Detail, template.ID.String())
		requireDeleted(ctx, t, foundation, false)
		require.Equal(t, uuid.NullUUID{UUID: foundation.ID, Valid: true}, ft.templateFoundation(ctx, t, template))

		// A force with no value is read as not set.
		res, err := ft.deleter.Request(ctx, http.MethodDelete, fmt.Sprintf("/api/experimental/organizations/%s/foundations/%s?force", ft.orgID, foundation.Name), nil)
		require.NoError(t, err)
		defer res.Body.Close()
		sdkErr = requireStatus(t, codersdk.ReadBodyAsError(res), http.StatusConflict)
		require.Contains(t, sdkErr.Detail, "Set force to true")
		requireDeleted(ctx, t, foundation, false)

		// A forced delete needs attach.
		err = ft.deleter.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{Force: true})
		sdkErr = requireStatus(t, err, http.StatusForbidden)
		require.Equal(t, "Deleting this foundation with force needs the attach permission.", sdkErr.Message)
		requireDeleted(ctx, t, foundation, false)
		require.Equal(t, uuid.NullUUID{UUID: foundation.ID, Valid: true}, ft.templateFoundation(ctx, t, template))

		// A forced delete detaches it, and a second template with it. Its
		// audit entry names both.
		second := ft.attachedTemplate(ctx, t, foundation)
		err = deleterWithAttach.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{Force: true})
		require.NoError(t, err)
		requireDeleted(ctx, t, foundation, true)
		require.False(t, ft.templateFoundation(ctx, t, template).Valid)
		require.False(t, ft.templateFoundation(ctx, t, second).Valid)
		ids := []string{template.ID.String(), second.ID.String()}
		slices.Sort(ids)
		fields, err := json.Marshal(map[string][]string{"detached_template_ids": ids})
		require.NoError(t, err)
		require.True(t, ft.auditor.Contains(t, database.AuditLog{
			Action:           database.AuditActionDelete,
			ResourceType:     database.ResourceTypeFoundation,
			ResourceID:       foundation.ID,
			AdditionalFields: fields,
			StatusCode:       http.StatusNoContent,
		}), "audit entry of the forced delete")
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)

		// Callers who can read the foundation and cannot delete it.
		for _, client := range []*codersdk.ExperimentalClient{ft.reader, ft.planner, ft.applier} {
			err := client.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
			requireStatus(t, err, http.StatusForbidden)
		}
		// The permission is asked before the query is read.
		invalid := fmt.Sprintf("/api/experimental/organizations/%s/foundations/%s?orphan=maybe", ft.orgID, foundation.Name)
		for client, status := range map[*codersdk.ExperimentalClient]int{ft.deleter: http.StatusBadRequest, ft.applier: http.StatusForbidden} {
			res, err := client.Request(ctx, http.MethodDelete, invalid, nil)
			require.NoError(t, err)
			_ = res.Body.Close()
			require.Equal(t, status, res.StatusCode)
		}
		// The others cannot see it.
		for _, client := range []*codersdk.ExperimentalClient{ft.member, ft.otherOrgAdmin} {
			err := client.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
			requireStatus(t, err, http.StatusNotFound)
		}

		requireDeleted(ctx, t, foundation, false)
	})

	// Each round deletes a foundation and attaches a template to it at the
	// same moment. Whichever comes first, the other is refused for it.
	t.Run("AtOnceWithAnAttach", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const rounds = 8
		type round struct {
			foundation database.Foundation
			template   database.Template
			deleted    chan error
			attached   chan error
		}
		start := make(chan struct{})
		all := make([]round, rounds)
		for i := range all {
			foundation, template := ft.foundation(t), ft.template(t)
			all[i] = round{foundation: foundation, template: template, deleted: make(chan error, 1), attached: make(chan error, 1)}
			go func() {
				<-start
				all[i].deleted <- ft.admin.DeleteFoundation(ctx, ft.orgID, foundation.ID.String(), codersdk.DeleteFoundationOptions{})
			}()
			go func() {
				<-start
				_, err := ft.admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: foundation.ID})
				all[i].attached <- err
			}()
		}
		close(start)

		for _, round := range all {
			deleteErr := testutil.RequireReceive(ctx, t, round.deleted)
			attachErr := testutil.RequireReceive(ctx, t, round.attached)
			if deleteErr == nil {
				// The delete came first, and the foundation is gone for
				// the attach.
				sdkErr := requireStatus(t, attachErr, http.StatusNotFound)
				require.Equal(t, "The foundation was not found.", sdkErr.Message)
				requireDeleted(ctx, t, round.foundation, true)
				require.False(t, ft.templateFoundation(ctx, t, round.template).Valid)
				continue
			}
			// The attach came first, and the delete is refused for the
			// attached template.
			require.NoError(t, attachErr)
			sdkErr := requireStatus(t, deleteErr, http.StatusConflict)
			require.Equal(t, "Templates are attached to this foundation.", sdkErr.Message)
			requireDeleted(ctx, t, round.foundation, false)
			require.Equal(t, uuid.NullUUID{UUID: round.foundation.ID, Valid: true}, ft.templateFoundation(ctx, t, round.template))
		}
	})
}

func TestDeleteFoundationWaitsForTheRowLock(t *testing.T) {
	t.Parallel()

	// A database of its own: the wait is looked for in all of it.
	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	foundation := ft.foundation(t)
	template := ft.template(t)

	// The holder locks the foundation's row and attaches a template to the
	// foundation.
	release, holder := ft.holdFoundationRow(ctx, t, foundation.ID, func(tx database.Store, _ database.Foundation) error {
		_, err := tx.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
			FoundationID:        uuid.NullUUID{UUID: foundation.ID, Valid: true},
			UpdatedAt:           dbtime.Now(),
			ID:                  template.ID,
			CurrentFoundationID: uuid.NullUUID{},
		})
		return err
	})

	request := make(chan error, 1)
	go func() {
		request <- ft.deleter.DeleteFoundation(ctx, ft.orgID, foundation.Name, codersdk.DeleteFoundationOptions{})
	}()
	foundationstest.RequireWaitsForLock(ctx, t, ft.sqlDB)
	select {
	case err := <-request:
		require.FailNow(t, "the request finished while the row lock was held", "error: %v", err)
	default:
	}

	close(release)
	require.NoError(t, testutil.TryReceive(ctx, t, holder))
	sdkErr := requireStatus(t, testutil.TryReceive(ctx, t, request), http.StatusConflict)
	require.Equal(t, "Templates are attached to this foundation.", sdkErr.Message)
	stored, err := ft.db.GetFoundationByID(ctx, foundation.ID)
	require.NoError(t, err)
	require.False(t, stored.Deleted)
}

func TestFoundation(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)

	t.Run("Applied", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := dbgen.Foundation(t, ft.db, database.Foundation{
			OrganizationID:  ft.orgID,
			CreatedBy:       ft.plannerID,
			Provisioner:     database.ProvisionerTypeTerraform,
			Name:            "network",
			DisplayName:     "Network",
			Description:     "The network.",
			Icon:            "/emojis/1f310.png",
			ProvisionerTags: database.StringMap{"cluster": "a"},
		})
		version := ft.version(t, foundation)
		apply := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
			Outputs: []byte(`{
				"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"},
				"token": {"type": "string", "sensitive": true, "value": "hunter2"}
			}`),
		}, 0)

		// An attached template with a workspace that has no build and one
		// that is running.
		attached := ft.dependentWorkspace(ctx, t, foundation)
		attachedVersion := dbgen.TemplateVersion(t, ft.db, database.TemplateVersion{
			OrganizationID: ft.orgID,
			TemplateID:     uuid.NullUUID{UUID: attached.ID, Valid: true},
			CreatedBy:      ft.userID,
		})
		ft.workspaceWithBuild(ctx, t, attached, attachedVersion.ID, database.WorkspaceTransitionStart, succeededFoundationJob(4), uuid.Nil)
		// A template that is attached to no foundation, with a workspace
		// whose queued start runs with the outputs of the Apply.
		detached := ft.template(t)
		detachedVersion := dbgen.TemplateVersion(t, ft.db, database.TemplateVersion{
			OrganizationID: ft.orgID,
			TemplateID:     uuid.NullUUID{UUID: detached.ID, Valid: true},
			CreatedBy:      ft.userID,
		})
		ft.workspaceWithBuild(ctx, t, detached, detachedVersion.ID, database.WorkspaceTransitionStart, database.ProvisionerJob{}, apply.ID)

		stored, err := ft.db.GetFoundationByID(ctx, foundation.ID)
		require.NoError(t, err)
		want := codersdk.Foundation{
			ID:                           foundation.ID,
			OrganizationID:               ft.orgID,
			Name:                         "network",
			DisplayName:                  "Network",
			Description:                  "The network.",
			Icon:                         "/emojis/1f310.png",
			Provisioner:                  codersdk.ProvisionerTypeTerraform,
			ProvisionerTags:              map[string]string{"cluster": "a"},
			PreventDestroyWithWorkspaces: true,
			CreatedByID:                  ft.plannerID,
			CreatedAt:                    stored.CreatedAt,
			UpdatedAt:                    stored.UpdatedAt,
			Status:                       codersdk.FoundationStatusApplied,
			LatestVersionID:              &version.ID,
			AppliedBuildID:               &apply.ID,
			StateBuildID:                 &apply.ID,
		}
		wantTemplates := map[uuid.UUID]codersdk.FoundationTemplate{
			attached.ID: {
				ID:                  attached.ID,
				Name:                attached.Name,
				Attached:            true,
				DependentWorkspaces: 2,
				RunningWorkspaces:   1,
			},
			detached.ID: {
				ID:                  detached.ID,
				Name:                detached.Name,
				DependentWorkspaces: 1,
				ActiveBuilds:        1,
			},
		}

		// The reader holds read on the organization's foundations and
		// nothing else.
		for _, name := range []string{"network", foundation.ID.String()} {
			got, err := ft.reader.Foundation(ctx, ft.orgID, name)
			require.NoError(t, err)

			// The outputs are ordered by name, and the value of a sensitive
			// one is left out.
			require.Len(t, got.Outputs, 2)
			require.Equal(t, "token", got.Outputs[0].Name)
			require.True(t, got.Outputs[0].Sensitive)
			require.JSONEq(t, `"string"`, string(got.Outputs[0].Type))
			require.Empty(t, got.Outputs[0].Value)
			require.Equal(t, "vpc_id", got.Outputs[1].Name)
			require.False(t, got.Outputs[1].Sensitive)
			require.JSONEq(t, `"string"`, string(got.Outputs[1].Type))
			require.JSONEq(t, `"vpc-1"`, string(got.Outputs[1].Value))

			gotTemplates := make(map[uuid.UUID]codersdk.FoundationTemplate, len(got.Templates))
			for _, template := range got.Templates {
				gotTemplates[template.ID] = template
			}
			require.Len(t, got.Templates, len(wantTemplates))
			require.Equal(t, wantTemplates, gotTemplates)

			got.Outputs, got.Templates = nil, nil
			requireFoundationsEqual(t, []codersdk.Foundation{want}, []codersdk.Foundation{got})
		}

		// The reader cannot read either template.
		for _, template := range []database.Template{attached, detached} {
			_, err := ft.reader.Template(ctx, template.ID)
			requireStatus(t, err, http.StatusNotFound)
		}
	})

	t.Run("NoBuild", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		got, err := ft.reader.Foundation(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		requireFoundationsEqual(t, []codersdk.Foundation{{
			ID:                           foundation.ID,
			OrganizationID:               ft.orgID,
			Name:                         foundation.Name,
			Provisioner:                  codersdk.ProvisionerTypeTerraform,
			ProvisionerTags:              map[string]string{},
			PreventDestroyWithWorkspaces: true,
			CreatedByID:                  ft.userID,
			CreatedAt:                    foundation.CreatedAt,
			UpdatedAt:                    foundation.UpdatedAt,
			Status:                       codersdk.FoundationStatusNeverApplied,
		}}, []codersdk.Foundation{got})
	})

	t.Run("DestroyCreated", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		version := ft.version(t, foundation)
		apply := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: foundationStateFile,
			Outputs:          []byte(`{"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"}}`),
		}, 0)
		destroyPlan := ft.finishedBuild(t, version, database.FoundationBuildTable{
			Action:            database.FoundationBuildActionPlan,
			PlanMode:          database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true},
			InputStateBuildID: uuid.NullUUID{UUID: apply.ID, Valid: true},
		}, 2)
		// A template with no workspace is attached. It is listed before and
		// after the Destroy.
		template := ft.attachedTemplate(ctx, t, foundation)
		wantTemplates := []codersdk.FoundationTemplate{{ID: template.ID, Name: template.Name, Attached: true}}

		got, err := ft.reader.Foundation(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Equal(t, &apply.ID, got.AppliedBuildID)
		require.Len(t, got.Outputs, 1)
		require.Equal(t, wantTemplates, got.Templates)

		// A Destroy that no provisioner has picked up.
		destroy := ft.build(t, version, database.FoundationBuildTable{
			Action:      database.FoundationBuildActionDestroy,
			PlanBuildID: uuid.NullUUID{UUID: destroyPlan.ID, Valid: true},
		}, database.ProvisionerJob{})

		got, err = ft.reader.Foundation(ctx, ft.orgID, foundation.Name)
		require.NoError(t, err)
		require.Empty(t, got.Outputs)
		require.Equal(t, wantTemplates, got.Templates)
		require.Nil(t, got.AppliedBuildID)
		require.Equal(t, &destroy.ID, got.InProgressBuildID)
		require.Equal(t, &apply.ID, got.StateBuildID)
		require.Equal(t, codersdk.FoundationStatusApplied, got.Status)
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		// A member with no role, a caller with create and no read, and an
		// admin of another organization.
		for _, client := range []*codersdk.ExperimentalClient{ft.member, ft.creator, ft.otherOrgAdmin} {
			_, err := client.Foundation(ctx, ft.orgID, foundation.ID.String())
			requireStatus(t, err, http.StatusNotFound)
		}
	})
}
