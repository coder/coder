package foundations_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/testutil"
)

// fixture is an organization with a template admin, and a user with no role
// in it. Rows are seeded through seedDB. The code under test reads through db, which
// authorizes every call for the subject of its context.
type fixture struct {
	seedDB database.Store
	// sqlDB is the connection pool under seedDB.
	sqlDB *sql.DB
	db    database.Store
	// auth is the authorizer that db asks.
	auth   rbac.Authorizer
	org    database.Organization
	admin  database.User
	member database.User
	file   database.File
}

func newFixture(t *testing.T) fixture {
	t.Helper()

	seedDB, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	auth := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())
	f := fixture{
		seedDB: seedDB,
		sqlDB:  sqlDB,
		db:     dbauthz.New(seedDB, auth, testutil.Logger(t), coderdtest.AccessControlStorePointer()),
		auth:   auth,
		org:    dbgen.Organization(t, seedDB, database.Organization{}),
		admin:  dbgen.User(t, seedDB, database.User{}),
		member: dbgen.User(t, seedDB, database.User{}),
	}
	f.file = dbgen.File(t, seedDB, database.File{CreatedBy: f.admin.ID})
	return f
}

// asAdmin returns a context whose subject is a template admin of the
// fixture's organization.
func (f fixture) asAdmin(ctx context.Context) context.Context {
	return dbauthz.As(ctx, rbac.Subject{
		ID: f.admin.ID.String(),
		Roles: rbac.RoleIdentifiers{
			rbac.RoleMember(),
			rbac.ScopedRoleOrgTemplateAdmin(f.org.ID),
		},
		Groups: []string{},
		Scope:  rbac.ScopeAll,
	})
}

// asMember returns a context whose subject is a user with no role in the
// fixture's organization, who cannot read its foundations.
func (f fixture) asMember(ctx context.Context) context.Context {
	return dbauthz.As(ctx, rbac.Subject{
		ID:     f.member.ID.String(),
		Roles:  rbac.RoleIdentifiers{rbac.RoleMember()},
		Groups: []string{},
		Scope:  rbac.ScopeAll,
	})
}

// asDeleter returns a context whose subject can read and delete the
// foundations of the fixture's organization, and nothing else.
func (f fixture) asDeleter(ctx context.Context) context.Context {
	return f.as(ctx, policy.ActionRead, policy.ActionDelete)
}

// as returns a context whose subject can do the given actions with the
// foundations of the fixture's organization, and nothing else.
func (f fixture) as(ctx context.Context, actions ...policy.Action) context.Context {
	role := rbac.Role{
		Identifier:  rbac.RoleIdentifier{Name: "foundation-custom", OrganizationID: f.org.ID},
		DisplayName: "Foundation Custom",
		ByOrgID: map[string]rbac.OrgPermissions{
			f.org.ID.String(): {
				Org: rbac.Permissions(map[string][]policy.Action{
					rbac.ResourceFoundation.Type: actions,
				}),
			},
		},
	}
	return dbauthz.As(ctx, rbac.Subject{
		ID:     f.member.ID.String(),
		Roles:  rbac.Roles{role},
		Groups: []string{},
		Scope:  rbac.ScopeAll,
	})
}

// withLock runs fn with the foundation's row locked, for a caller who is
// about to do action with the foundation.
func (f fixture) withLock(ctx context.Context, foundation testFoundation, action policy.Action, fn func(tx database.Store, locked *foundations.Locked) error) error {
	return foundations.WithLock(ctx, f.db, f.auth, foundation.Foundation, action, fn)
}

// testFoundation is a foundation with one version.
type testFoundation struct {
	f fixture
	database.Foundation
	version database.FoundationVersion
}

func (f fixture) foundation(t *testing.T, seed database.Foundation) testFoundation {
	t.Helper()

	seed.OrganizationID = f.org.ID
	seed.CreatedBy = f.admin.ID
	foundation := dbgen.Foundation(t, f.seedDB, seed)
	return testFoundation{
		f:          f,
		Foundation: foundation,
		version: dbgen.FoundationVersion(t, f.seedDB, database.FoundationVersion{
			FoundationID: foundation.ID,
			FileID:       f.file.ID,
			CreatedBy:    f.admin.ID,
		}),
	}
}

// foundationWithFiles inserts a foundation whose version has the given
// files.
func (f fixture) foundationWithFiles(t *testing.T, files []byte) testFoundation {
	t.Helper()

	foundation := dbgen.Foundation(t, f.seedDB, database.Foundation{OrganizationID: f.org.ID, CreatedBy: f.admin.ID})
	file := dbgen.File(t, f.seedDB, database.File{Hash: uuid.NewString(), CreatedBy: f.admin.ID, Data: files})
	return testFoundation{
		f:          f,
		Foundation: foundation,
		version: dbgen.FoundationVersion(t, f.seedDB, database.FoundationVersion{
			FoundationID: foundation.ID,
			FileID:       file.ID,
			CreatedBy:    f.admin.ID,
		}),
	}
}

// jobBase is the time the jobs of a test are placed around.
var jobBase = dbtime.Now().Add(-time.Hour)

// minute returns the time a number of minutes after jobBase.
func minute(n int) sql.NullTime {
	return sql.NullTime{Time: jobBase.Add(time.Duration(n) * time.Minute), Valid: true}
}

// queuedJob has not been picked up by a provisioner.
func queuedJob() database.ProvisionerJob {
	return database.ProvisionerJob{}
}

// runningJob was picked up and has not completed.
func runningJob(startedAt sql.NullTime) database.ProvisionerJob {
	return database.ProvisionerJob{
		StartedAt: startedAt,
		WorkerID:  uuid.NullUUID{UUID: uuid.New(), Valid: true},
	}
}

// succeededJob was picked up and completed with no error.
func succeededJob(startedAt, completedAt sql.NullTime) database.ProvisionerJob {
	job := runningJob(startedAt)
	job.CompletedAt = completedAt
	return job
}

// failedJob was picked up and completed with an error.
func failedJob(startedAt, completedAt sql.NullTime, errorCode string) database.ProvisionerJob {
	job := succeededJob(startedAt, completedAt)
	job.Error = sql.NullString{String: "terraform failed", Valid: true}
	job.ErrorCode = sql.NullString{String: errorCode, Valid: errorCode != ""}
	return job
}

// forceCanceledJob was picked up and then ended by a forced cancel.
func forceCanceledJob(startedAt, endedAt sql.NullTime) database.ProvisionerJob {
	job := runningJob(startedAt)
	job.CanceledAt = endedAt
	job.CompletedAt = endedAt
	job.ErrorCode = sql.NullString{String: foundations.JobErrorCodeTerraformKilled, Valid: true}
	return job
}

// canceledWhileQueuedJob completed without being picked up.
func canceledWhileQueuedJob(at sql.NullTime) database.ProvisionerJob {
	return database.ProvisionerJob{
		CanceledAt:  at,
		CompletedAt: at,
	}
}

// build inserts a build of the foundation with the given job.
func (tf testFoundation) build(t *testing.T, seed database.FoundationBuildTable, job database.ProvisionerJob) database.FoundationBuild {
	t.Helper()

	job.OrganizationID = tf.OrganizationID
	job.InitiatorID = tf.f.admin.ID
	job.Type = database.ProvisionerJobTypeFoundationBuild
	seed.FoundationID = tf.ID
	seed.FoundationVersionID = tf.version.ID
	seed.InitiatorID = tf.f.admin.ID
	seed.JobID = dbgen.ProvisionerJob(t, tf.f.seedDB, nil, job).ID
	isPlan := seed.Action == "" || seed.Action == actionPlan
	if isPlan && seed.PlanFile == nil && job.CompletedAt.Valid && !job.Error.Valid && !job.CanceledAt.Valid {
		seed.PlanFile = []byte("plan file")
	}
	return dbgen.FoundationBuild(t, tf.f.seedDB, seed)
}

// insertApply inserts an Apply of the foundation with a job that waits for a
// provisioner, through the given store.
func (tf testFoundation) insertApply(ctx context.Context, store database.Store) error {
	return tf.insertBuild(ctx, store, actionApply)
}

// insertBuild inserts a build of the foundation with the given action and a
// job that waits for a provisioner, through the given store.
func (tf testFoundation) insertBuild(ctx context.Context, store database.Store, action database.FoundationBuildAction) error {
	now := dbtime.Now()
	job, err := store.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
		ID:             uuid.New(),
		CreatedAt:      now,
		UpdatedAt:      now,
		OrganizationID: tf.OrganizationID,
		InitiatorID:    tf.f.admin.ID,
		Provisioner:    database.ProvisionerTypeEcho,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		FileID:         tf.f.file.ID,
		Type:           database.ProvisionerJobTypeFoundationBuild,
		Input:          []byte("{}"),
		Tags:           database.StringMap{},
		TraceMetadata:  pqtype.NullRawMessage{},
		LogsOverflowed: false,
	})
	if err != nil {
		return err
	}
	return store.InsertFoundationBuild(ctx, database.InsertFoundationBuildParams{
		ID:                    uuid.New(),
		CreatedAt:             now,
		UpdatedAt:             now,
		FoundationID:          tf.ID,
		OrganizationID:        tf.OrganizationID,
		FoundationVersionID:   tf.version.ID,
		Action:                action,
		PlanMode:              database.NullFoundationPlanMode{},
		InitiatorID:           tf.f.admin.ID,
		JobID:                 job.ID,
		PlanBuildID:           uuid.NullUUID{},
		InputStateBuildID:     uuid.NullUUID{},
		ProvisionerState:      nil,
		ProvisionerStateKeyID: sql.NullString{},
	})
}

// job returns the job of a build as it is stored.
func (tf testFoundation) job(ctx context.Context, t *testing.T, build database.FoundationBuild) database.ProvisionerJob {
	t.Helper()

	job, err := tf.f.seedDB.GetProvisionerJobByID(ctx, build.JobID)
	require.NoError(t, err)
	return job
}

// attachTemplate attaches a new template to the foundation.
func (tf testFoundation) attachTemplate(ctx context.Context, t *testing.T) database.Template {
	t.Helper()

	template := dbgen.Template(t, tf.f.seedDB, database.Template{OrganizationID: tf.OrganizationID, CreatedBy: tf.f.admin.ID})
	attached, err := tf.f.seedDB.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
		FoundationID:        uuid.NullUUID{UUID: tf.ID, Valid: true},
		UpdatedAt:           dbtime.Now(),
		ID:                  template.ID,
		CurrentFoundationID: uuid.NullUUID{},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, attached)
	return template
}

// dependentWorkspace attaches a new template to the foundation and gives the
// template a workspace.
func (tf testFoundation) dependentWorkspace(ctx context.Context, t *testing.T) database.Template {
	t.Helper()

	template := tf.attachTemplate(ctx, t)
	dbgen.Workspace(t, tf.f.seedDB, database.WorkspaceTable{
		OwnerID:        tf.f.admin.ID,
		OrganizationID: tf.OrganizationID,
		TemplateID:     template.ID,
	})
	return template
}

// disableDestroyProtection turns prevent_destroy_with_workspaces off.
func (tf testFoundation) disableDestroyProtection(ctx context.Context, t *testing.T) {
	t.Helper()

	_, err := tf.f.seedDB.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
		ID:                           tf.ID,
		PreventDestroyWithWorkspaces: false,
		UpdatedAt:                    dbtime.Now(),
	})
	require.NoError(t, err)
}

const (
	actionPlan    = database.FoundationBuildActionPlan
	actionApply   = database.FoundationBuildActionApply
	actionDestroy = database.FoundationBuildActionDestroy
)

var (
	planModeNormal  = database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeNormal, Valid: true}
	planModeDestroy = database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true}
)

// planSummary returns the summary of a Plan as a build stores it. The Plan
// lists one resource for each of the given lists of actions.
func planSummary(t *testing.T, actions ...[]string) pqtype.NullRawMessage {
	t.Helper()

	summary := foundations.PlanSummary{
		ResourceChanges: make([]foundations.PlanResourceChange, 0, len(actions)),
		OutputChanges:   []foundations.PlanOutputChange{},
	}
	for i, resourceActions := range actions {
		summary.ResourceChanges = append(summary.ResourceChanges, foundations.PlanResourceChange{
			Address: fmt.Sprintf("null_resource.r%d", i),
			Actions: resourceActions,
		})
	}
	raw, err := foundations.EncodePlanSummary(summary)
	require.NoError(t, err)
	return pqtype.NullRawMessage{RawMessage: raw, Valid: true}
}

func nullUUID(id uuid.UUID) uuid.NullUUID {
	return uuid.NullUUID{UUID: id, Valid: true}
}
