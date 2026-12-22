package idpsync_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/idpsync"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/runtimeconfig"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestRoleSyncRequiresSettingsPermission(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	auth := rbac.NewAuthorizer(prometheus.NewRegistry())
	s := idpsync.NewAGPLSync(auth, slogtest.Make(t, nil), runtimeconfig.NewManager(), idpsync.DeploymentSyncSettings{})
	ctx := dbauthz.As(testutil.Context(t, testutil.WaitLong), rbac.Subject{
		ID: uuid.NewString(), Scope: rbac.ScopeAll, Roles: rbac.RoleIdentifiers{rbac.RoleMember()},
	})
	// A no-op requires settings permission even when there are no roles to check.
	_, _, err := s.UpdateRoleSyncSettings(ctx, uuid.New(), db, codersdk.RoleSyncSettings{})
	denied := idpsync.IsHTTPError(err)
	require.NotNil(t, denied, "%v", err)
	require.Equal(t, http.StatusForbidden, denied.Code)
}

func TestRoleSyncDeniedMappingPreservesAuditSnapshot(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	auth := rbac.NewAuthorizer(prometheus.NewRegistry())
	s := idpsync.NewAGPLSync(auth, slogtest.Make(t, nil), runtimeconfig.NewManager(), idpsync.DeploymentSyncSettings{})
	orgID := uuid.New()
	initial := idpsync.RoleSyncSettings{Field: "roles", Mapping: map[string][]string{"team": {rbac.RoleOrgMember()}}}
	SetupOrganization(t, s, db, dbgen.User(t, db, database.User{}), orgID, orgSetupDefinition{RoleSettings: &initial})
	ctx := dbauthz.As(testutil.Context(t, testutil.WaitLong), rbac.Subject{
		ID: uuid.NewString(), Scope: rbac.ScopeAll, Roles: rbac.RoleIdentifiers{rbac.RoleUserAdmin()},
	})
	old, _, err := s.UpdateRoleSyncMapping(ctx, orgID, db, codersdk.PatchRoleIDPSyncMappingRequest{
		Add: []codersdk.IDPSyncMapping[string]{{Given: "team", Gets: rbac.RoleOrgAdmin()}},
	})
	denied := idpsync.IsHTTPError(err)
	require.NotNil(t, denied, "%v", err)
	require.Equal(t, http.StatusForbidden, denied.Code)
	require.Equal(t, initial, old)
	stored, err := s.RoleSyncSettings(ctx, orgID, db)
	require.NoError(t, err)
	require.Equal(t, initial, *stored)
}

func TestRoleSyncRemoveMappingRestoresAdmin(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	auth := rbac.NewAuthorizer(prometheus.NewRegistry())
	s := idpsync.NewAGPLSync(auth, slogtest.Make(t, nil), runtimeconfig.NewManager(), idpsync.DeploymentSyncSettings{})
	orgID := uuid.New()
	user := dbgen.User(t, db, database.User{RBACRoles: []string{rbac.RoleUserAdmin().Name}})
	old := idpsync.RoleSyncSettings{
		Field:   "roles",
		Mapping: map[string][]string{rbac.RoleOrgAdmin(): {rbac.RoleOrgMember()}},
	}
	SetupOrganization(t, s, db, user, orgID, orgSetupDefinition{RoleSettings: &old})
	actor := rbac.Subject{
		ID: user.ID.String(), Scope: rbac.ScopeAll,
		Roles: rbac.RoleIdentifiers{rbac.RoleMember(), rbac.RoleUserAdmin()},
	}
	ctx := dbauthz.As(testutil.Context(t, testutil.WaitLong), actor)
	syncRoles := func() []string {
		t.Helper()
		err := s.SyncRoles(ctx, db, user, idpsync.RoleParams{
			SyncEntitled: true,
			MergedClaims: map[string]any{"roles": []string{rbac.RoleOrgAdmin()}},
		})
		require.NoError(t, err)
		members, err := db.OrganizationMembers(ctx, database.OrganizationMembersParams{OrganizationID: orgID, UserID: user.ID})
		require.NoError(t, err)
		require.Len(t, members, 1)
		return members[0].OrganizationMember.Roles
	}
	require.NotContains(t, syncRoles(), rbac.RoleOrgAdmin())

	// The explicit diff only removes organization-member. The missing key
	// lets the same claim pass through as organization-admin on the next sync.
	require.NoError(t, auth.Authorize(ctx, actor, policy.ActionUpdate, rbac.ResourceIdpsyncSettings.InOrg(orgID)))
	require.False(t, rbac.CanAssignRole(actor.Roles, rbac.ScopedRoleOrgAdmin(orgID)))
	_, _, err := s.UpdateRoleSyncSettings(ctx, orgID, db, codersdk.RoleSyncSettings{Field: old.Field})
	if err != nil {
		denied := idpsync.IsHTTPError(err)
		require.NotNil(t, denied, "%v", err)
		require.Equal(t, http.StatusForbidden, denied.Code)
	}
	require.NotContains(t, syncRoles(), rbac.RoleOrgAdmin())
}

//nolint:paralleltest, tparallel
func TestRoleSyncTable(t *testing.T) {
	t.Parallel()

	userClaims := map[string]any{
		"roles": []string{
			"foo", "bar", "baz",
			"create-bar", "create-baz",
			"legacy-bar", rbac.RoleOrgAuditor(),
			// Some arbitrary values to attempt to trip up the SQL in the matching.
			"Role with (Special Characters)",
			"NULL",
		},
		// bad-claim is a number, and will fail any role sync
		"bad-claim": 100,
		"empty":     []string{},
	}

	testCases := []orgSetupDefinition{
		{
			Name:              "NoSync",
			OrganizationRoles: []string{},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{},
			},
		},
		{
			Name: "SyncDisabled",
			OrganizationRoles: []string{
				rbac.RoleOrgAdmin(),
			},
			RoleSettings: &idpsync.RoleSyncSettings{},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAdmin(),
				},
			},
		},
		{
			// Audit role from claim
			Name: "RawAudit",
			OrganizationRoles: []string{
				rbac.RoleOrgAdmin(),
			},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field:   "roles",
				Mapping: map[string][]string{},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAuditor(),
				},
			},
		},
		{
			Name: "CustomRole",
			OrganizationRoles: []string{
				rbac.RoleOrgAdmin(),
			},
			CustomRoles: []string{"foo"},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field:   "roles",
				Mapping: map[string][]string{},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAuditor(),
					"foo",
				},
			},
		},
		{
			Name: "RoleMapping",
			OrganizationRoles: []string{
				rbac.RoleOrgAdmin(),
				"invalid", // Throw in an extra invalid role that will be removed
			},
			CustomRoles: []string{"custom"},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field: "roles",
				Mapping: map[string][]string{
					"foo": {"custom", rbac.RoleOrgTemplateAdmin()},
				},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAuditor(),
					rbac.RoleOrgTemplateAdmin(),
					"custom",
				},
			},
		},
		{
			// InvalidClaims will log an error, but do not block authentication.
			// This is to prevent a misconfigured organization from blocking
			// a user from authenticating.
			Name:              "InvalidClaim",
			OrganizationRoles: []string{rbac.RoleOrgAdmin()},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field: "bad-claim",
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAdmin(),
				},
			},
		},
		{
			Name:              "NoChange",
			OrganizationRoles: []string{rbac.RoleOrgAdmin(), rbac.RoleOrgTemplateAdmin(), rbac.RoleOrgAuditor()},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field: "roles",
				Mapping: map[string][]string{
					"foo": {rbac.RoleOrgAuditor(), rbac.RoleOrgTemplateAdmin()},
					"bar": {rbac.RoleOrgAdmin()},
				},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAdmin(), rbac.RoleOrgAuditor(), rbac.RoleOrgTemplateAdmin(),
				},
			},
		},
		{
			// InvalidOriginalRole starts the user with an invalid role.
			// In practice, this should not happen, as it means a role was
			// inserted into the database that does not exist.
			// For the purposes of syncing, it does not matter, and the sync
			// should succeed.
			Name:              "InvalidOriginalRole",
			OrganizationRoles: []string{"something-bad"},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field:   "roles",
				Mapping: map[string][]string{},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAuditor(),
				},
			},
		},
		{
			// agents-access removed from the org defaults is granted
			// through role sync like any other role.
			Name:                  "AgentsAccessNotDefault",
			OrganizationRoles:     []string{},
			DefaultOrgMemberRoles: []string{rbac.RoleOrgWorkspaceAccess()},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field: "roles",
				Mapping: map[string][]string{
					"foo": {rbac.RoleAgentsAccess()},
				},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAuditor(),
					rbac.RoleAgentsAccess(),
				},
			},
		},
		{
			// While agents-access is a default it is implicit, so role
			// sync neither stores nor strips it.
			Name:              "AgentsAccessDefault",
			OrganizationRoles: []string{},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field: "roles",
				Mapping: map[string][]string{
					"foo": {rbac.RoleAgentsAccess()},
				},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{
					rbac.RoleOrgAuditor(),
				},
			},
		},
		{
			Name:              "NonExistentClaim",
			OrganizationRoles: []string{rbac.RoleOrgAuditor()},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field:   "not-exists",
				Mapping: map[string][]string{},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{},
			},
		},
		{
			Name:              "EmptyClaim",
			OrganizationRoles: []string{rbac.RoleOrgAuditor()},
			RoleSettings: &idpsync.RoleSyncSettings{
				Field:   "empty",
				Mapping: map[string][]string{},
			},
			assertRoles: &orgRoleAssert{
				ExpectedOrgRoles: []string{},
			},
		},
	}

	for _, tc := range testCases {
		// The final test, "AllTogether", cannot run in parallel.
		// These tests are nearly instant using the memory db, so
		// this is still fast without being in parallel.
		//nolint:paralleltest, tparallel
		t.Run(tc.Name, func(t *testing.T) {
			db, _ := dbtestutil.NewDB(t)
			manager := runtimeconfig.NewManager()
			s := idpsync.NewAGPLSync(&coderdtest.FakeAuthorizer{}, slogtest.Make(t, &slogtest.Options{
				IgnoreErrors: true,
			}),
				manager,
				idpsync.DeploymentSyncSettings{
					SiteRoleField: "roles",
				},
			)

			ctx := testutil.Context(t, testutil.WaitSuperLong)
			user := dbgen.User(t, db, database.User{})
			orgID := uuid.New()
			SetupOrganization(t, s, db, user, orgID, tc)

			// Do the role sync!
			err := s.SyncRoles(ctx, db, user, idpsync.RoleParams{
				SyncEntitled: true,
				SyncSiteWide: false,
				MergedClaims: userClaims,
			})
			require.NoError(t, err)

			tc.Assert(t, orgID, db, user)
		})
	}

	// AllTogether runs the entire tabled test as a singular user and
	// deployment. This tests all organizations being synced together.
	// The reason we do them individually, is that it is much easier to
	// debug a single test case.
	//nolint:paralleltest, tparallel // This should run after all the individual tests
	t.Run("AllTogether", func(t *testing.T) {
		db, _ := dbtestutil.NewDB(t)
		manager := runtimeconfig.NewManager()
		s := idpsync.NewAGPLSync(&coderdtest.FakeAuthorizer{}, slogtest.Make(t, &slogtest.Options{
			IgnoreErrors: true,
		}),
			manager,
			// Also sync some site wide roles
			idpsync.DeploymentSyncSettings{
				GroupField:    "groups",
				SiteRoleField: "roles",
				// Site sync settings do not matter,
				// as we are not testing the site parse here.
				// Only the sync, assuming the parse is correct.
			},
		)

		ctx := testutil.Context(t, testutil.WaitSuperLong)
		user := dbgen.User(t, db, database.User{})

		var asserts []func(t *testing.T)

		for _, tc := range testCases {
			orgID := uuid.New()
			SetupOrganization(t, s, db, user, orgID, tc)
			asserts = append(asserts, func(t *testing.T) {
				t.Run(tc.Name, func(t *testing.T) {
					t.Parallel()
					tc.Assert(t, orgID, db, user)
				})
			})
		}

		err := s.SyncRoles(ctx, db, user, idpsync.RoleParams{
			SyncEntitled: true,
			SyncSiteWide: true,
			SiteWideRoles: []string{
				rbac.RoleTemplateAdmin().Name, // Duplicate this value to test deduplication
				rbac.RoleTemplateAdmin().Name, rbac.RoleAuditor().Name,
			},
			MergedClaims: userClaims,
		})
		require.NoError(t, err)

		for _, assert := range asserts {
			assert(t)
		}

		// Also assert site wide roles
		allRoles, err := db.GetAuthorizationUserRoles(ctx, user.ID)
		require.NoError(t, err)

		allRoleIDs, err := allRoles.RoleNames()
		require.NoError(t, err)

		// Remove the org roles
		siteRoles := slices.DeleteFunc(allRoleIDs, func(r rbac.RoleIdentifier) bool {
			return r.IsOrgRole()
		})

		require.ElementsMatch(t, []rbac.RoleIdentifier{
			rbac.RoleTemplateAdmin(), rbac.RoleAuditor(), rbac.RoleMember(),
		}, siteRoles)
	})
}

// TestNoopNoDiff verifies if no role change occurs, no database call is taken
// per organization. This limits the number of db calls to O(1) if there
// are no changes. Which is the usual case, as user's roles do not change often.
func TestNoopNoDiff(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ctrl := gomock.NewController(t)
	mDB := dbmock.NewMockStore(ctrl)

	mgr := runtimeconfig.NewManager()
	s := idpsync.NewAGPLSync(&coderdtest.FakeAuthorizer{}, slogtest.Make(t, &slogtest.Options{}), mgr, idpsync.DeploymentSyncSettings{
		SiteRoleField:    "",
		SiteRoleMapping:  nil,
		SiteDefaultRoles: nil,
	})

	userID := uuid.New()
	orgID := uuid.New()
	siteRoles := []string{rbac.RoleTemplateAdmin().Name, rbac.RoleAuditor().Name}
	orgRoles := []string{rbac.RoleOrgAuditor(), rbac.RoleOrgAdmin()}
	// The DB mock expects.
	// If this test fails, feel free to add more expectations.
	// The primary expectations to avoid is 'UpdateUserRoles'
	// and 'UpdateMemberRoles'.
	mDB.EXPECT().InTx(
		gomock.Any(), gomock.Any(),
	).DoAndReturn(func(f func(database.Store) error, _ *database.TxOptions) error {
		err := f(mDB)
		return err
	})

	mDB.EXPECT().OrganizationMembers(gomock.Any(), database.OrganizationMembersParams{
		UserID: userID,
	}).Return([]database.OrganizationMembersRow{
		{
			OrganizationMember: database.OrganizationMember{
				UserID:         userID,
				OrganizationID: orgID,
				Roles:          orgRoles,
			},
		},
	}, nil)

	// SyncRoles fetches the org to union implicit roles into the diff filter.
	mDB.EXPECT().GetOrganizationByID(gomock.Any(), orgID).Return(database.Organization{
		ID:                    orgID,
		DefaultOrgMemberRoles: []string{},
	}, nil)

	mDB.EXPECT().GetRuntimeConfig(gomock.Any(), gomock.Any()).Return(
		string(must(json.Marshal(idpsync.RoleSyncSettings{
			Field:   "roles",
			Mapping: nil,
		}))), nil)

	err := s.SyncRoles(ctx, mDB, database.User{
		ID:        userID,
		Email:     "alice@email.com",
		Username:  "alice",
		Status:    database.UserStatusActive,
		RBACRoles: siteRoles,
		LoginType: database.LoginTypePassword,
	}, idpsync.RoleParams{
		SyncEntitled:  true,
		SyncSiteWide:  true,
		SiteWideRoles: siteRoles,
		MergedClaims: map[string]any{
			"roles": orgRoles,
		},
	})
	require.NoError(t, err)
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}
