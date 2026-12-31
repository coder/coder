// Package sharescenario runs a whole coderd in a test and lets the test act
// as the people involved in sharing a workspace: its owner, an admin and
// other members. A test makes users and workspaces, acts as a user, then
// checks the result with conditions. Every action writes to one timeline,
// which is printed when the test fails.
//
// The option OwnerAccessOff changes the built-in roles for the whole test
// process. Tests that use it live in the execoff package and do not run in
// parallel. Tests that do not use it live in the execon package.
package sharescenario

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/notifications/notificationstest"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/shareexpiry"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/testutil"
)

const recordTest = "test"

// Scenario is one running coderd with the users and workspaces of a test.
type Scenario struct {
	t *testing.T

	Recorder *Recorder
	Auditor  *audit.MockAuditor
	Cleaner  *shareexpiry.Cleaner
	Metrics  *prometheus.Registry
	DB       database.Store
	sqlDB    *sql.DB
	Enqueuer *notificationstest.FakeEnqueuer
	OrgID    uuid.UUID

	// first is the first user of the deployment. It sets the scenario up
	// and does not act in it.
	first      *codersdk.Client
	workspaces []*Workspace
}

// User is a signed-in user of the scenario's coderd.
type User struct {
	codersdk.User
	Client *codersdk.Client
}

// Workspace is a workspace with one agent.
type Workspace struct {
	database.WorkspaceTable
	AgentID    uuid.UUID
	agentToken string
	// agentStarted is set once a real agent runs for the workspace.
	agentStarted bool
}

type config struct {
	deploymentValues *codersdk.DeploymentValues
}

// Option changes the deployment before coderd starts.
type Option func(*config)

// OwnerAccessOff starts coderd with owner workspace access disabled, so the
// Owner role can no longer connect to every workspace.
func OwnerAccessOff() Option {
	return func(c *config) {
		c.deploymentValues.DisableOwnerWorkspaceExec = true
	}
}

// AccessRequests turns on the experiment for consented, time-boxed sharing.
func AccessRequests() Option {
	return func(c *config) {
		c.deploymentValues.Experiments = []string{string(codersdk.ExperimentWorkspaceAccessRequests)}
	}
}

// New starts coderd with a real database and the first user.
func New(t *testing.T, opts ...Option) *Scenario {
	t.Helper()

	rec := NewRecorder()
	// Registered first so it runs last, after coderd has stopped.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("scenario timeline:\n%s", rec.String())
		}
	})

	cfg := &config{deploymentValues: coderdtest.DeploymentValues(t)}
	for _, opt := range opts {
		opt(cfg)
	}

	auditor := audit.NewMock()
	enqueuer := notificationstest.NewFakeEnqueuer()
	// The harness keeps the SQL connection so Advance can move the stored
	// times of access requests, which no query does.
	store, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	client, _, api, first := coderdenttest.NewWithAPI(t, &coderdenttest.Options{
		Options: &coderdtest.Options{
			DeploymentValues:      cfg.deploymentValues,
			Auditor:               auditor,
			NotificationsEnqueuer: enqueuer,
			Database:              store,
			Pubsub:                ps,
		},
	})
	db := api.Database
	// The cleaner is not started. A scenario runs a pass when it wants
	// one, so nothing happens behind the test's back.
	metrics := prometheus.NewRegistry()
	// coderd keeps its own registry. The counters the handlers share with
	// the cleaner are added to this one too, so a test reads one registry.
	api.AGPL.WorkspaceAccessMetrics.MustRegister(metrics)
	cleaner := shareexpiry.New(testutil.Logger(t).Named("shareexpiry"), db, &api.AGPL.Auditor, metrics,
		shareexpiry.WithEnqueuer(enqueuer),
		shareexpiry.WithMetrics(api.AGPL.WorkspaceAccessMetrics))
	return &Scenario{
		t:        t,
		Recorder: rec,
		Auditor:  auditor,
		Cleaner:  cleaner,
		Metrics:  metrics,
		DB:       db,
		sqlDB:    sqlDB,
		Enqueuer: enqueuer,
		OrgID:    first.OrganizationID,
		first:    client,
	}
}

func (s *Scenario) user(name string, roles ...rbac.RoleIdentifier) *User {
	s.t.Helper()
	client, user := coderdtest.CreateAnotherUserMutators(s.t, s.first, s.OrgID, roles,
		func(r *codersdk.CreateUserRequestWithOrgs) { r.Username = name })
	s.Recorder.Record(recordTest, "user %s created", name)
	return &User{User: user, Client: client}
}

// Admin creates a user with the deployment-wide Owner role.
func (s *Scenario) Admin(name string) *User {
	s.t.Helper()
	return s.user(name, rbac.RoleOwner())
}

// OrgAdmin creates a user who administers the scenario's organization.
func (s *Scenario) OrgAdmin(name string) *User {
	s.t.Helper()
	return s.user(name, rbac.ScopedRoleOrgAdmin(s.OrgID))
}

// Member creates a user with no extra role.
func (s *Scenario) Member(name string) *User {
	s.t.Helper()
	return s.user(name)
}

// Workspace creates a started workspace with one agent, owned by the user.
// The agent does not run until a test dials it.
func (s *Scenario) Workspace(owner *User, name string) *Workspace {
	s.t.Helper()
	r := dbfake.WorkspaceBuild(s.t, s.DB, database.WorkspaceTable{
		Name:           name,
		OrganizationID: s.OrgID,
		OwnerID:        owner.ID,
	}).WithAgent().Do()
	s.Recorder.Record(recordTest, "workspace %s created for %s", name, owner.Username)
	ws := &Workspace{
		WorkspaceTable: r.Workspace,
		AgentID:        r.Agents[0].ID,
		agentToken:     r.AgentToken,
	}
	s.workspaces = append(s.workspaces, ws)
	return ws
}

// Condition is one check on the state of the scenario. It returns nil when
// the state is as expected and an error that says what differs otherwise.
type Condition func(ctx context.Context) error

// Assert checks each condition once.
func (s *Scenario) Assert(conditions ...Condition) {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	for _, condition := range conditions {
		require.NoError(s.t, condition(ctx))
	}
}

// Await checks each condition again and again until it holds.
func (s *Scenario) Await(conditions ...Condition) {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	for _, condition := range conditions {
		var last error
		ok := testutil.Eventually(ctx, s.t, func(ctx context.Context) bool {
			last = condition(ctx)
			return last == nil
		}, testutil.IntervalFast)
		if !ok {
			require.NoError(s.t, last, "condition did not hold in time")
		}
	}
}
