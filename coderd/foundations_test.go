package coderd_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/rbac"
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
