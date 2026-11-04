package migrations_test

import (
	"database/sql"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/testutil"
)

// testMigration000640Foundations checks the database rules the foundations
// migration adds: a foundation name is unique per organization regardless of
// case until the foundation is soft deleted, and a non-deleted foundation
// blocks organization deletion. It then round trips the migration with
// foundation rows present.
func testMigration000640Foundations(t *testing.T, sqlDB *sql.DB, next migrationStepper) {
	const migrationVersion = 640

	ctx := testutil.Context(t, testutil.WaitLong)

	version, _, err := next()
	require.NoError(t, err)
	require.EqualValues(t, migrationVersion, version)

	userID := uuid.New()
	_, err = sqlDB.ExecContext(ctx,
		"INSERT INTO users (id, username, email, hashed_password, created_at, updated_at) VALUES ($1, $2, $3, '', NOW(), NOW())",
		userID, userID.String(), userID.String()+"@test.com")
	require.NoError(t, err)

	insertFoundation := func(orgID uuid.UUID, name string) (uuid.UUID, error) {
		id := uuid.New()
		_, err := sqlDB.ExecContext(ctx,
			"INSERT INTO foundations (id, organization_id, name, created_by, created_at, updated_at) VALUES ($1, $2, $3, $4, NOW(), NOW())",
			id, orgID, name, userID)
		return id, err
	}
	softDeleteFoundation := func(id uuid.UUID) {
		t.Helper()
		_, err := sqlDB.ExecContext(ctx, "UPDATE foundations SET deleted = true WHERE id = $1", id)
		require.NoError(t, err)
	}
	deleteOrganization := func(orgID uuid.UUID) error {
		_, err := sqlDB.ExecContext(ctx, "UPDATE organizations SET deleted = true WHERE id = $1", orgID)
		return err
	}

	orgID := insertMigrationTestOrganization(ctx, t, sqlDB, []string{})
	otherOrgID := insertMigrationTestOrganization(ctx, t, sqlDB, []string{})

	firstID, err := insertFoundation(orgID, "network-policy")
	require.NoError(t, err)

	_, err = insertFoundation(orgID, "Network-Policy")
	require.True(t, database.IsUniqueViolation(err, database.UniqueFoundationsOrganizationIDNameIndex),
		"names differing only in case must collide within an organization, got %v", err)

	_, err = insertFoundation(otherOrgID, "network-policy")
	require.NoError(t, err, "names are only unique within an organization")

	err = deleteOrganization(orgID)
	require.ErrorContains(t, err, "cannot delete organization: organization has 1 foundations that must be deleted first")

	// Soft deleting frees the name.
	softDeleteFoundation(firstID)
	secondID, err := insertFoundation(orgID, "NETWORK-POLICY")
	require.NoError(t, err)

	err = deleteOrganization(orgID)
	require.ErrorContains(t, err, "1 foundations")

	softDeleteFoundation(secondID)
	require.NoError(t, deleteOrganization(orgID))

	tableExists := func(name string) bool {
		t.Helper()
		var exists bool
		err := sqlDB.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&exists)
		require.NoError(t, err)
		return exists
	}
	protectFunction := func() string {
		t.Helper()
		var def string
		err := sqlDB.QueryRowContext(ctx,
			"SELECT pg_get_functiondef('protect_deleting_organizations'::regproc)").Scan(&def)
		require.NoError(t, err)
		return def
	}
	foundationTables := []string{"foundations", "foundation_versions", "foundation_builds", "foundation_output_snapshots"}

	downSQL, err := os.ReadFile("000640_foundations.down.sql")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, string(downSQL))
	require.NoError(t, err)
	for _, table := range foundationTables {
		require.False(t, tableExists(table), "%s should be dropped", table)
	}
	require.NotContains(t, protectFunction(), "foundation")

	// The up migration must apply again over the enum values the down
	// migration leaves behind.
	upSQL, err := os.ReadFile("000640_foundations.up.sql")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, string(upSQL))
	require.NoError(t, err)
	for _, table := range foundationTables {
		require.True(t, tableExists(table), "%s should exist", table)
	}
	require.Contains(t, protectFunction(), "foundation_count")
}
