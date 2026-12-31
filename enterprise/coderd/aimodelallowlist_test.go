package coderd_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func allowlistGroupIDs(allowlist codersdk.AIModelAllowlist) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(allowlist.Groups))
	for _, group := range allowlist.Groups {
		ids = append(ids, group.ID)
	}
	return ids
}

func TestOrganizationAIModelAllowlist(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	model := s.insertModel(t, s.orgID, s.provider.ID, "claude-allowlist")
	alpha := dbgen.Group(t, s.db, database.Group{OrganizationID: s.orgID, Name: "alpha"})
	beta := dbgen.Group(t, s.db, database.Group{OrganizationID: s.orgID, Name: "beta"})
	gamma := dbgen.Group(t, s.db, database.Group{OrganizationID: s.orgID, Name: "gamma"})

	got, err := s.owner.AIModelAllowlist(ctx, s.orgID, model.ID)
	require.NoError(t, err)
	require.Equal(t, model.ID, got.AIModelID)
	require.Equal(t, s.orgID, got.OrganizationID)
	require.Empty(t, got.Groups)

	got, err = s.owner.UpdateAIModelAllowlist(ctx, s.orgID, model.ID, codersdk.UpdateAIModelAllowlistRequest{GroupIDs: []uuid.UUID{beta.ID, alpha.ID}})
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{alpha.ID, beta.ID}, allowlistGroupIDs(got))
	addedAlpha := got.Groups[0].AddedAt

	// Replacing the list keeps the entry of a group that stays on it.
	got, err = s.owner.UpdateAIModelAllowlist(ctx, s.orgID, model.ID, codersdk.UpdateAIModelAllowlistRequest{GroupIDs: []uuid.UUID{alpha.ID, gamma.ID}})
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{alpha.ID, gamma.ID}, allowlistGroupIDs(got))
	require.True(t, addedAlpha.Equal(got.Groups[0].AddedAt), "alpha keeps the time it was added")

	// Adding and removing one group can be repeated without a change.
	for range 2 {
		require.NoError(t, s.owner.AddAIModelAllowlistGroup(ctx, s.orgID, model.ID, beta.ID))
	}
	for range 2 {
		require.NoError(t, s.owner.RemoveAIModelAllowlistGroup(ctx, s.orgID, model.ID, gamma.ID))
	}
	got, err = s.owner.AIModelAllowlist(ctx, s.orgID, model.ID)
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{alpha.ID, beta.ID}, allowlistGroupIDs(got))

	// The Group page lists the model for each group on its allowlist.
	models, err := s.owner.GroupAIModels(ctx, s.orgID, beta.Name)
	require.NoError(t, err)
	require.Len(t, models, 1)
	require.Equal(t, codersdk.AIGroupAllowedModel{
		AIModelID:    model.ID,
		ProviderID:   s.provider.ID,
		ProviderName: s.provider.Name,
		Model:        model.Model,
		AddedAt:      models[0].AddedAt,
	}, models[0])
	models, err = s.owner.GroupAIModels(ctx, s.orgID, gamma.Name)
	require.NoError(t, err)
	require.Empty(t, models)

	// An empty list clears the allowlist.
	got, err = s.owner.UpdateAIModelAllowlist(ctx, s.orgID, model.ID, codersdk.UpdateAIModelAllowlistRequest{GroupIDs: []uuid.UUID{}})
	require.NoError(t, err)
	require.Empty(t, got.Groups)
}

func TestOrganizationAIModelAllowlistErrors(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	model := s.insertModel(t, s.orgID, s.provider.ID, "claude-allowlist-errors")
	group := dbgen.Group(t, s.db, database.Group{OrganizationID: s.orgID})
	otherOrgGroup := dbgen.Group(t, s.db, database.Group{OrganizationID: s.otherOrgID})

	t.Run("InvalidGroups", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		for _, tc := range []struct {
			name     string
			groupIDs []uuid.UUID
			field    string
		}{
			{name: "Missing", groupIDs: nil, field: "group_ids"},
			{name: "Duplicate", groupIDs: []uuid.UUID{group.ID, group.ID}, field: "group_ids[1]"},
			{name: "Unknown", groupIDs: []uuid.UUID{group.ID, uuid.New()}, field: "group_ids[1]"},
			{name: "OtherOrganization", groupIDs: []uuid.UUID{otherOrgGroup.ID}, field: "group_ids[0]"},
		} {
			_, err := s.owner.UpdateAIModelAllowlist(ctx, s.orgID, model.ID, codersdk.UpdateAIModelAllowlistRequest{GroupIDs: tc.groupIDs})
			requireAIModelError(t, err, http.StatusBadRequest, tc.field)
		}

		err := s.owner.AddAIModelAllowlistGroup(ctx, s.orgID, model.ID, otherOrgGroup.ID)
		requireAIModelError(t, err, http.StatusBadRequest, "group")
		err = s.owner.AddAIModelAllowlistGroup(ctx, s.orgID, model.ID, uuid.New())
		requireAIModelStatus(t, err, http.StatusNotFound)

		got, err := s.owner.AIModelAllowlist(ctx, s.orgID, model.ID)
		require.NoError(t, err)
		require.Empty(t, got.Groups, "a rejected change saves nothing")
	})

	t.Run("NotChangeable", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		retired := s.insertModel(t, s.orgID, s.provider.ID, "claude-allowlist-retired")
		require.NoError(t, s.owner.AddAIModelAllowlistGroup(ctx, s.orgID, retired.ID, group.ID))
		_, err := s.db.RetireAIModel(ctx, retired.ID)
		require.NoError(t, err)
		elsewhere := s.insertModel(t, s.otherOrgID, s.provider.ID, "claude-allowlist-elsewhere")

		for name, id := range map[string]uuid.UUID{
			"Unknown":  uuid.New(),
			"Retired":  retired.ID,
			"OtherOrg": elsewhere.ID,
		} {
			_, err := s.owner.UpdateAIModelAllowlist(ctx, s.orgID, id, codersdk.UpdateAIModelAllowlistRequest{GroupIDs: []uuid.UUID{}})
			requireAIModelStatus(t, err, http.StatusNotFound)
			err = s.owner.AddAIModelAllowlistGroup(ctx, s.orgID, id, group.ID)
			requireAIModelStatus(t, err, http.StatusNotFound)
			err = s.owner.RemoveAIModelAllowlistGroup(ctx, s.orgID, id, group.ID)
			requireAIModelStatus(t, err, http.StatusNotFound)
			if name != "Retired" {
				_, err = s.owner.AIModelAllowlist(ctx, s.orgID, id)
				requireAIModelStatus(t, err, http.StatusNotFound)
			}
		}

		// A retired model's allowlist can still be read, unchanged, and the
		// Group page no longer lists the model.
		got, err := s.owner.AIModelAllowlist(ctx, s.orgID, retired.ID)
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{group.ID}, allowlistGroupIDs(got))
		models, err := s.owner.GroupAIModels(ctx, s.orgID, group.Name)
		require.NoError(t, err)
		require.Empty(t, models)
	})
}

func TestOrganizationAIModelAllowlistRoleAccess(t *testing.T) {
	t.Parallel()
	s := setupAIModelsTest(t)
	model := s.insertModel(t, s.orgID, s.provider.ID, "claude-allowlist-roles")
	group := dbgen.Group(t, s.db, database.Group{OrganizationID: s.orgID})
	orgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAdmin(s.orgID))
	orgAuditorClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID, rbac.ScopedRoleOrgAuditor(s.orgID))
	memberClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.orgID)
	otherOrgAdminClient, _ := coderdtest.CreateAnotherUser(t, s.ownerClient, s.otherOrgID, rbac.ScopedRoleOrgAdmin(s.otherOrgID))

	for _, tc := range []struct {
		name            string
		client          *codersdk.Client
		wantReadStatus  int // zero means the request succeeds
		wantWriteStatus int
	}{
		{name: "OrgAdmin", client: orgAdminClient},
		// Auditors read allowlists but cannot change them.
		{name: "OrgAuditor", client: orgAuditorClient, wantWriteStatus: http.StatusForbidden},
		{name: "Member", client: memberClient, wantReadStatus: http.StatusForbidden, wantWriteStatus: http.StatusForbidden},
		// An admin of another organization cannot see this one, so it is not found.
		{name: "OtherOrgAdmin", client: otherOrgAdminClient, wantReadStatus: http.StatusNotFound, wantWriteStatus: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			client := codersdk.NewExperimentalClient(tc.client)
			_, err := client.AIModelAllowlist(ctx, s.orgID, model.ID)
			requireAIModelStatus(t, err, tc.wantReadStatus)
			_, err = client.UpdateAIModelAllowlist(ctx, s.orgID, model.ID, codersdk.UpdateAIModelAllowlistRequest{GroupIDs: []uuid.UUID{group.ID}})
			requireAIModelStatus(t, err, tc.wantWriteStatus)
			err = client.AddAIModelAllowlistGroup(ctx, s.orgID, model.ID, group.ID)
			requireAIModelStatus(t, err, tc.wantWriteStatus)
			err = client.RemoveAIModelAllowlistGroup(ctx, s.orgID, model.ID, group.ID)
			requireAIModelStatus(t, err, tc.wantWriteStatus)
			if tc.wantReadStatus != http.StatusForbidden {
				// Members cannot read every group, so their status for the
				// Group page depends on the group, not on this endpoint.
				_, err = client.GroupAIModels(ctx, s.orgID, group.Name)
				requireAIModelStatus(t, err, tc.wantReadStatus)
			}
		})
	}
}
