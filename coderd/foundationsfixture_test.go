package coderd_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/notifications/notificationstest"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// foundationsTest is a deployment with the foundations experiment on and the
// callers the Foundations routes are tested with.
type foundationsTest struct {
	db    database.Store
	sqlDB *sql.DB
	orgID uuid.UUID
	// otherOrgID is an organization that only otherOrgAdmin belongs to.
	otherOrgID uuid.UUID
	// userID owns the rows the tests seed.
	userID uuid.UUID
	file   database.File
	// auditor records the audit entries of the deployment.
	auditor *audit.MockAuditor
	// notifications records the notifications the deployment enqueues.
	notifications *notificationstest.FakeEnqueuer

	// admin is a template admin of the organization.
	admin   *codersdk.ExperimentalClient
	adminID uuid.UUID
	// reader can read the organization's foundations and do nothing else
	// with them.
	reader   *codersdk.ExperimentalClient
	readerID uuid.UUID
	// creator can create foundations in the organization and do nothing
	// else with them.
	creator   *codersdk.ExperimentalClient
	creatorID uuid.UUID
	// planner can read and update the organization's foundations, which
	// covers a Plan and not an Apply or a Destroy.
	planner   *codersdk.ExperimentalClient
	plannerID uuid.UUID
	// applier can read and apply the organization's foundations, which
	// covers the state and not a Plan.
	applier *codersdk.ExperimentalClient
	// operator can read, update and apply the organization's foundations,
	// which covers every setting.
	operator   *codersdk.ExperimentalClient
	operatorID uuid.UUID
	// deleter can read and delete the organization's foundations.
	deleter *codersdk.ExperimentalClient
	// attacher can read the organization's foundations and attach templates
	// to them.
	attacher *codersdk.ExperimentalClient
	// member is a member of the organization with no role in it.
	member *codersdk.ExperimentalClient
	// otherOrgAdmin is a template admin of another organization.
	otherOrgAdmin *codersdk.ExperimentalClient
}

func newFoundationsTest(t *testing.T) *foundationsTest {
	t.Helper()

	return newFoundationsTestWithStore(t, func(store database.Store) database.Store { return store })
}

// newFoundationsTestWithStore is newFoundationsTest with a deployment that
// reads and writes through the store that wrap returns.
func newFoundationsTestWithStore(t *testing.T, wrap func(database.Store) database.Store) *foundationsTest {
	t.Helper()

	// The tests seed and inspect rows through db, which is the store
	// without the authorization that the deployment wraps it in.
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	// An audit entry of a foundation holds the foundation before and after,
	// and one of a template holds the template.
	auditor := audit.NewMockWithDiffFn(func(old, newVal any) audit.Map {
		switch before := old.(type) {
		case database.Foundation:
			if after, ok := newVal.(database.Foundation); ok {
				return audit.Map{"foundation": {Old: before, New: after}}
			}
		case database.Template:
			if after, ok := newVal.(database.Template); ok {
				return audit.Map{"template": {Old: before, New: after}}
			}
		}
		return audit.Map{}
	})
	enqueuer := notificationstest.NewFakeEnqueuer()
	ownerClient := coderdtest.New(t, &coderdtest.Options{
		Database:              wrap(db),
		Pubsub:                ps,
		Auditor:               auditor,
		NotificationsEnqueuer: enqueuer,
		DeploymentValues: coderdtest.DeploymentValues(t, func(v *codersdk.DeploymentValues) {
			v.Experiments = []string{string(codersdk.ExperimentFoundations)}
		}),
	})
	owner := coderdtest.CreateFirstUser(t, ownerClient)
	ctx := testutil.Context(t, testutil.WaitLong)

	// customRole inserts a role that grants the given actions on the
	// organization's foundations.
	customRole := func(name string, actions ...policy.Action) rbac.RoleIdentifier {
		permissions := make(database.CustomRolePermissions, 0, len(actions))
		for _, action := range actions {
			permissions = append(permissions, database.CustomRolePermission{ResourceType: rbac.ResourceFoundation.Type, Action: action})
		}
		_, err := db.InsertCustomRole(ctx, database.InsertCustomRoleParams{
			Name:              name,
			DisplayName:       name,
			OrganizationID:    uuid.NullUUID{UUID: owner.OrganizationID, Valid: true},
			SitePermissions:   database.CustomRolePermissions{},
			OrgPermissions:    permissions,
			UserPermissions:   database.CustomRolePermissions{},
			MemberPermissions: database.CustomRolePermissions{},
			IsSystem:          false,
		})
		require.NoError(t, err)
		return rbac.RoleIdentifier{Name: name, OrganizationID: owner.OrganizationID}
	}
	readerRole := customRole("foundation-reader", policy.ActionRead)
	creatorRole := customRole("foundation-creator", policy.ActionCreate)
	plannerRole := customRole("foundation-planner", policy.ActionRead, policy.ActionUpdate)
	applierRole := customRole("foundation-applier", policy.ActionRead, policy.ActionApply)
	operatorRole := customRole("foundation-operator", policy.ActionRead, policy.ActionUpdate, policy.ActionApply)
	deleterRole := customRole("foundation-deleter", policy.ActionRead, policy.ActionDelete)
	attacherRole := customRole("foundation-attacher", policy.ActionRead, policy.ActionAttach)

	admin, adminUser := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))
	reader, readerUser := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, readerRole)
	creator, creatorUser := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, creatorRole)
	planner, plannerUser := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, plannerRole)
	applier, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, applierRole)
	operator, operatorUser := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, operatorRole)
	deleter, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, deleterRole)
	attacher, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, attacherRole)
	member, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID)

	otherOrg := dbgen.Organization(t, db, database.Organization{})
	otherOrgUser := dbgen.User(t, db, database.User{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         otherOrgUser.ID,
		OrganizationID: otherOrg.ID,
		Roles:          []string{codersdk.RoleOrganizationTemplateAdmin},
	})
	_, otherOrgToken := dbgen.APIKey(t, db, database.APIKey{UserID: otherOrgUser.ID})
	otherOrgAdmin := codersdk.New(ownerClient.URL)
	otherOrgAdmin.SetSessionToken(otherOrgToken)

	return &foundationsTest{
		db:            db,
		sqlDB:         sqlDB,
		orgID:         owner.OrganizationID,
		otherOrgID:    otherOrg.ID,
		userID:        owner.UserID,
		file:          dbgen.File(t, db, database.File{CreatedBy: owner.UserID}),
		auditor:       auditor,
		notifications: enqueuer,
		admin:         codersdk.NewExperimentalClient(admin),
		adminID:       adminUser.ID,
		reader:        codersdk.NewExperimentalClient(reader),
		readerID:      readerUser.ID,
		creator:       codersdk.NewExperimentalClient(creator),
		creatorID:     creatorUser.ID,
		planner:       codersdk.NewExperimentalClient(planner),
		plannerID:     plannerUser.ID,
		applier:       codersdk.NewExperimentalClient(applier),
		operator:      codersdk.NewExperimentalClient(operator),
		operatorID:    operatorUser.ID,
		deleter:       codersdk.NewExperimentalClient(deleter),
		attacher:      codersdk.NewExperimentalClient(attacher),
		member:        codersdk.NewExperimentalClient(member),
		otherOrgAdmin: codersdk.NewExperimentalClient(otherOrgAdmin),
	}
}

// audited returns the foundation before and after, as the newest audit entry
// of the given action for it holds them.
func (ft *foundationsTest) audited(t *testing.T, action database.AuditAction, foundationID uuid.UUID) (before, after database.Foundation) {
	t.Helper()
	logs := ft.auditor.AuditLogs()
	for i := len(logs) - 1; i >= 0; i-- {
		if logs[i].Action != action || logs[i].ResourceType != database.ResourceTypeFoundation || logs[i].ResourceID != foundationID {
			continue
		}
		var diff map[string]struct{ Old, New database.Foundation }
		require.NoError(t, json.Unmarshal(logs[i].Diff, &diff))
		return diff["foundation"].Old, diff["foundation"].New
	}
	require.FailNow(t, "no audit entry", "%s of foundation %s", action, foundationID)
	return database.Foundation{}, database.Foundation{}
}

// foundation inserts a foundation with no version.
func (ft *foundationsTest) foundation(t *testing.T) database.Foundation {
	t.Helper()
	return dbgen.Foundation(t, ft.db, database.Foundation{
		OrganizationID: ft.orgID,
		CreatedBy:      ft.userID,
		Provisioner:    database.ProvisionerTypeTerraform,
	})
}

// version inserts a version of the foundation, with a file of its own.
func (ft *foundationsTest) version(t *testing.T, foundation database.Foundation) database.FoundationVersion {
	t.Helper()
	return ft.versionWithFiles(t, foundation, nil)
}

// versionWithFiles inserts a version of the foundation whose file holds the
// given data.
func (ft *foundationsTest) versionWithFiles(t *testing.T, foundation database.Foundation, data []byte) database.FoundationVersion {
	t.Helper()
	file := dbgen.File(t, ft.db, database.File{CreatedBy: ft.userID, Hash: uuid.NewString(), Data: data})
	return dbgen.FoundationVersion(t, ft.db, database.FoundationVersion{
		FoundationID: foundation.ID,
		FileID:       file.ID,
		CreatedBy:    ft.userID,
	})
}

// foundationJobBase is the time the jobs of seeded builds are placed around.
var foundationJobBase = dbtime.Now().Add(-time.Hour)

// succeededFoundationJob is a job that a provisioner picked up and completed
// with no error. It ran from the given minute after foundationJobBase to the
// next.
func succeededFoundationJob(minute int) database.ProvisionerJob {
	return database.ProvisionerJob{
		StartedAt:   sql.NullTime{Time: foundationJobBase.Add(time.Duration(minute) * time.Minute), Valid: true},
		CompletedAt: sql.NullTime{Time: foundationJobBase.Add(time.Duration(minute+1) * time.Minute), Valid: true},
		WorkerID:    uuid.NullUUID{UUID: uuid.New(), Valid: true},
	}
}

// failedFoundationJob is a job that a provisioner picked up and completed
// with an error, at the same times as succeededFoundationJob.
func failedFoundationJob(minute int) database.ProvisionerJob {
	job := succeededFoundationJob(minute)
	job.Error = sql.NullString{String: "terraform failed", Valid: true}
	return job
}

// runningFoundationJob is a job that a provisioner picked up at the given
// minute after foundationJobBase and has not completed.
func runningFoundationJob(minute int) database.ProvisionerJob {
	job := succeededFoundationJob(minute)
	job.CompletedAt = sql.NullTime{}
	return job
}

// build inserts a build of the version with the given job.
func (ft *foundationsTest) build(t *testing.T, version database.FoundationVersion, seed database.FoundationBuildTable, job database.ProvisionerJob) database.FoundationBuild {
	t.Helper()
	job.OrganizationID = ft.orgID
	job.InitiatorID = ft.userID
	job.Type = database.ProvisionerJobTypeFoundationBuild
	seed.FoundationID = version.FoundationID
	seed.FoundationVersionID = version.ID
	seed.InitiatorID = ft.userID
	seed.JobID = dbgen.ProvisionerJob(t, ft.db, nil, job).ID
	// A Plan that succeeded has a plan file, unless the seed has an empty
	// one.
	isPlan := seed.Action == "" || seed.Action == database.FoundationBuildActionPlan
	if isPlan && seed.PlanFile == nil && job.CompletedAt.Valid && !job.Error.Valid && !job.CanceledAt.Valid {
		seed.PlanFile = []byte("plan file")
	}
	return dbgen.FoundationBuild(t, ft.db, seed)
}

// foundationPlanSummary returns the summary of a Plan as a build stores it.
// The Plan lists one resource for each of the given lists of actions.
func foundationPlanSummary(t *testing.T, actions ...[]string) pqtype.NullRawMessage {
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

// caller returns a client of a new member of the organization whose only
// role grants the given permissions on the organization's resources, and the
// member's ID.
func (ft *foundationsTest) caller(t *testing.T, permissions database.CustomRolePermissions) (*codersdk.ExperimentalClient, uuid.UUID) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)

	role := "caller-" + uuid.NewString()[:8]
	_, err := ft.db.InsertCustomRole(ctx, database.InsertCustomRoleParams{
		Name:              role,
		DisplayName:       role,
		OrganizationID:    uuid.NullUUID{UUID: ft.orgID, Valid: true},
		SitePermissions:   database.CustomRolePermissions{},
		OrgPermissions:    permissions,
		UserPermissions:   database.CustomRolePermissions{},
		MemberPermissions: database.CustomRolePermissions{},
		IsSystem:          false,
	})
	require.NoError(t, err)
	user := dbgen.User(t, ft.db, database.User{})
	dbgen.OrganizationMember(t, ft.db, database.OrganizationMember{
		UserID:         user.ID,
		OrganizationID: ft.orgID,
		Roles:          []string{role},
	})
	_, token := dbgen.APIKey(t, ft.db, database.APIKey{UserID: user.ID})
	client := codersdk.New(ft.admin.URL)
	client.SetSessionToken(token)
	return codersdk.NewExperimentalClient(client), user.ID
}
