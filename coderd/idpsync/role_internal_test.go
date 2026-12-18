package idpsync

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/rbac"
)

func TestImplicitRoleChanges(t *testing.T) {
	t.Parallel()

	orgID := uuid.New()
	before := map[string][]string{
		"reviewer":              {},
		"unknown":               {},
		rbac.RoleOrgAdmin():     {},
		rbac.RoleOrgUserAdmin(): {"reviewer"},
	}
	after := map[string][]string{
		"operator":              {},
		rbac.RoleOrgUserAdmin(): {},
	}

	// Resolve changed keys from both directions in one lookup.
	db := dbmock.NewMockStore(gomock.NewController(t))
	db.EXPECT().CustomRoles(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, params database.CustomRolesParams) ([]database.CustomRole, error) {
		require.ElementsMatch(t, []database.NameOrganizationPair{
			{Name: "reviewer", OrganizationID: orgID},
			{Name: "operator", OrganizationID: orgID},
			{Name: "unknown", OrganizationID: orgID},
		}, params.LookupRoles)
		org := uuid.NullUUID{UUID: orgID, Valid: true}
		return []database.CustomRole{
			{Name: "reviewer", OrganizationID: org},
			{Name: "operator", OrganizationID: org},
		}, nil
	})

	added, removed, err := implicitRoleChanges(t.Context(), db, orgID, before, after)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"reviewer", rbac.RoleOrgAdmin()}, added)
	require.Equal(t, []string{"operator"}, removed)
}
