package migrations_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/testutil"
)

func testMigration000661WorkspaceBuildDeadlineReason(t *testing.T, sqlDB *sql.DB, next migrationStepper) {
	ctx := testutil.Context(t, testutil.WaitLong)
	db := database.New(sqlDB)
	// Avoid GetDefaultOrganization: it reads columns added by later migrations.
	var orgID uuid.UUID
	err := sqlDB.QueryRowContext(ctx, `SELECT id FROM organizations WHERE is_default`).Scan(&orgID)
	require.NoError(t, err)
	user := dbgen.User(t, db, database.User{})
	template := dbgen.Template(t, db, database.Template{OrganizationID: orgID, CreatedBy: user.ID})
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: orgID,
		TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
		CreatedBy:      user.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: orgID,
		OwnerID:        user.ID,
		TemplateID:     template.ID,
	})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{OrganizationID: orgID})

	// GIVEN: A build whose deadline was set before the migration. (Avoid
	// dbgen.WorkspaceBuild: its view query expects the new columns.)
	buildID := uuid.New()
	deadline := dbtime.Now().Add(time.Hour)
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO workspace_builds
		(id, created_at, updated_at, workspace_id, template_version_id, build_number, transition, initiator_id, job_id, deadline)
		VALUES ($1, NOW(), NOW(), $2, $3, 1, 'start', $4, $5, $6)`,
		buildID, workspace.ID, version.ID, user.ID, job.ID, deadline)
	require.NoError(t, err)

	v, _, err := next()
	require.NoError(t, err)
	require.Equal(t, uint(661), v)

	// A previous server can still extend the original deadline without attribution.
	var got time.Time
	var empty bool
	err = sqlDB.QueryRowContext(ctx, `UPDATE workspace_builds
		SET deadline = deadline + interval '1 hour', updated_at = NOW() WHERE id = $1
		RETURNING deadline, deadline_reason IS NULL AND deadline_changed_at IS NULL
			AND deadline_changed_by IS NULL AND deadline_sources = '[]'::jsonb`, buildID).Scan(&got, &empty)
	require.NoError(t, err)
	require.Equal(t, deadline.Add(time.Hour), got.UTC())
	require.True(t, empty, "a legacy build must not have an invented explanation")
}
