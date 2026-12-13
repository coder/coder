package foundations_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationstest"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/testutil"
)

func TestAppliedBuildForWorkspaceStart(t *testing.T) {
	t.Parallel()

	t.Run("Isolation", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		applied := f.foundation(t, database.Foundation{})
		apply := applied.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
		neverApplied := f.foundation(t, database.Foundation{})
		deleted := f.foundation(t, database.Foundation{})
		deleted.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
		err := f.seedDB.UpdateFoundationDeletedByID(context.Background(), database.UpdateFoundationDeletedByIDParams{
			ID:        deleted.ID,
			UpdatedAt: dbtime.Now(),
		})
		require.NoError(t, err)

		for _, isolation := range []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead} {
			ctx := f.asAdmin(testutil.Context(t, testutil.WaitShort))
			err := f.db.InTx(func(tx database.Store) error {
				got, err := foundations.AppliedBuildForWorkspaceStart(ctx, tx, applied.ID)
				require.NoError(t, err)
				require.Equal(t, nullUUID(apply.ID), got)

				got, err = foundations.AppliedBuildForWorkspaceStart(ctx, tx, neverApplied.ID)
				require.NoError(t, err)
				require.False(t, got.Valid, "a foundation with no applied build")

				// A deleted foundation counts as one with no applied build.
				got, err = foundations.AppliedBuildForWorkspaceStart(ctx, tx, deleted.ID)
				require.NoError(t, err)
				require.False(t, got.Valid, "a deleted foundation")
				return nil
			}, &database.TxOptions{Isolation: isolation})
			require.NoError(t, err, isolation.String())
		}
	})

	// At repeatable read, a change of the foundation's row after the
	// transaction's snapshot ends the lock: the creation of a Destroy, and a
	// delete. The workspace builder runs in database.ReadModifyUpdate, which
	// runs it again in the same transaction on a serialization failure. The
	// error does not count as one, so the builder runs once.
	t.Run("RowChanged", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		changes := map[string]func(ctx context.Context, foundation testFoundation) error{
			"Destroy": func(ctx context.Context, foundation testFoundation) error {
				return foundation.insertBuild(ctx, f.seedDB, actionDestroy)
			},
			"Delete": func(ctx context.Context, foundation testFoundation) error {
				return f.seedDB.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
					ID:        foundation.ID,
					UpdatedAt: dbtime.Now(),
				})
			},
		}
		// The builds are inserted before any change: a change inserts a job
		// that waits for a provisioner.
		foundationsByChange := make(map[string]testFoundation, len(changes))
		for name := range changes {
			foundation := f.foundation(t, database.Foundation{})
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
			foundationsByChange[name] = foundation
		}
		for name, change := range changes {
			foundation := foundationsByChange[name]
			ctx := f.asAdmin(testutil.Context(t, testutil.WaitShort))

			calls := 0
			err := f.db.InTx(func(tx database.Store) error {
				// The first statement takes the snapshot.
				_, err := tx.GetFoundationByID(ctx, foundation.ID)
				require.NoError(t, err, name)
				require.NoError(t, change(ctx, foundation), name)

				return database.ReadModifyUpdate(tx, func(tx database.Store) error {
					calls++
					_, err := foundations.AppliedBuildForWorkspaceStart(ctx, tx, foundation.ID)
					return err
				})
			}, &database.TxOptions{Isolation: sql.LevelRepeatableRead})
			require.ErrorIs(t, err, foundations.ErrFoundationRowChanged, name)
			require.ErrorContains(t, err, foundation.ID.String(), name)
			require.False(t, database.IsSerializedError(err), "%s: the PostgreSQL error is not wrapped", name)
			require.Equal(t, 1, calls, name)
		}
	})

	// A start holds the lock while it creates its workspace. A Destroy
	// created meanwhile waits, and then sees the workspace.
	t.Run("DestroyWaitsForStart", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		foundation := f.foundation(t, database.Foundation{})
		foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
		ctx := testutil.Context(t, testutil.WaitLong)
		template := foundation.attachTemplate(ctx, t)

		destroy := make(chan error, 1)
		err := f.seedDB.InTx(func(tx database.Store) error {
			dbgen.Workspace(t, tx, database.WorkspaceTable{
				OwnerID:        f.member.ID,
				OrganizationID: f.org.ID,
				TemplateID:     template.ID,
			})
			_, err := foundations.AppliedBuildForWorkspaceStart(ctx, tx, foundation.ID)
			require.NoError(t, err)

			go func() {
				adminCtx := f.asAdmin(ctx)
				destroy <- f.withLock(adminCtx, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
					return locked.CheckDestroyProtection(adminCtx)
				})
			}()
			foundationstest.RequireWaitsForLock(ctx, t, f.sqlDB)
			select {
			case err := <-destroy:
				require.FailNow(t, "the Destroy's check finished while the start held the lock", "error: %v", err)
			default:
			}
			return nil
		}, &database.TxOptions{Isolation: sql.LevelReadCommitted})
		require.NoError(t, err)
		require.ErrorIs(t, testutil.TryReceive(ctx, t, destroy), foundations.ErrDestroyProtected)
	})

	// A start that waits for the creation of a Destroy gets no applied
	// build.
	t.Run("StartWaitsForDestroy", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		foundation := f.foundation(t, database.Foundation{})
		foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
		foundation.disableDestroyProtection(context.Background(), t)
		ctx := testutil.Context(t, testutil.WaitLong)

		type result struct {
			applied uuid.NullUUID
			err     error
		}
		start := make(chan result, 1)
		adminCtx := f.asAdmin(ctx)
		err := f.withLock(adminCtx, foundation, policy.ActionApply, func(tx database.Store, _ *foundations.Locked) error {
			if err := foundation.insertBuild(adminCtx, tx, actionDestroy); err != nil {
				return err
			}
			go func() {
				var r result
				r.err = f.seedDB.InTx(func(tx database.Store) error {
					var err error
					r.applied, err = foundations.AppliedBuildForWorkspaceStart(ctx, tx, foundation.ID)
					return err
				}, &database.TxOptions{Isolation: sql.LevelReadCommitted})
				start <- r
			}()
			foundationstest.RequireWaitsForLock(ctx, t, f.sqlDB)
			return nil
		})
		require.NoError(t, err)
		got := testutil.TryReceive(ctx, t, start)
		require.NoError(t, got.err)
		require.False(t, got.applied.Valid, "the start read %s", got.applied.UUID)
	})
}

func TestSetBackPins(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	foundation := f.foundation(t, database.Foundation{})
	older := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
	newer := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(2), minute(3)))
	setupCtx := testutil.Context(t, testutil.WaitShort)
	templateVersion := dbgen.TemplateVersion(t, f.seedDB, database.TemplateVersion{OrganizationID: f.org.ID, CreatedBy: f.admin.ID})
	template := foundation.attachTemplate(setupCtx, t)

	// failedStart inserts a workspace of the member whose first build is a
	// start that succeeded, pins older and stores previousState, and whose
	// second build is a start that failed, pins newer and stores state.
	failedStart := func(previousState, state []byte) database.WorkspaceBuild {
		workspace := dbgen.Workspace(t, f.seedDB, database.WorkspaceTable{
			OwnerID:        f.member.ID,
			OrganizationID: f.org.ID,
			TemplateID:     template.ID,
		})
		first := f.workspaceBuild(t, workspace, templateVersion.ID, 1, database.WorkspaceTransitionStart, succeededJob(minute(4), minute(5)), older)
		f.storeState(t, first, previousState)
		second := f.workspaceBuild(t, workspace, templateVersion.ID, 2, database.WorkspaceTransitionStart, failedJob(minute(6), minute(7), ""), newer)
		f.storeState(t, second, state)
		return second
	}
	pins := func(build database.WorkspaceBuild) []uuid.UUID {
		rows, err := f.seedDB.GetWorkspaceBuildFoundationBuildsByWorkspaceBuildIDs(setupCtx, []uuid.UUID{build.ID})
		require.NoError(t, err)
		ids := make([]uuid.UUID, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.FoundationBuildID)
		}
		return ids
	}
	// The serial, the data sources and the agent's token differ, as after an
	// apply that failed before it changed a resource: the plan's refresh
	// gives the agent a new token. The other managed resource does not
	// differ. One data source is of another provider and has an instance:
	// its mode leaves it out, not its type or its instances.
	agent := func(token string) string {
		return `{"mode": "managed", "type": "coder_agent", "name": "main", "provider": "provider[\"registry.terraform.io/coder/coder\"]", "instances": [{"attributes": {"id": "agent", "token": "` + token + `"}}]}`
	}
	applied := terraformState(t, 3,
		agent("token-1"),
		`{"mode": "managed", "type": "null_resource", "name": "a", "instances": [{"attributes": {"id": "1"}}]}`)
	failedApply := terraformState(t, 4,
		agent("token-2"),
		`{"mode": "data", "type": "coder_workspace", "name": "me", "instances": []}`,
		`{"mode": "data", "type": "null_data_source", "name": "d", "instances": [{"attributes": {"id": "d"}}]}`,
		`{"mode": "managed", "type": "null_resource", "name": "a", "instances": [{"attributes": {"id": "1"}}]}`)
	changed := terraformState(t, 4,
		agent("token-2"),
		`{"mode": "managed", "type": "null_resource", "name": "a", "instances": [{"attributes": {"id": "2"}}]}`)
	// After a failed apply, Terraform keeps an entry with no instance for a
	// counted resource that has none. The state of the build before has no
	// such entry.
	const noInstance = `{"mode": "managed", "type": "null_resource", "name": "vm", "instances": []}`
	instanceNotCreated := terraformState(t, 4,
		agent("token-2"),
		`{"mode": "data", "type": "coder_workspace", "name": "me", "instances": []}`,
		`{"mode": "managed", "type": "null_resource", "name": "a", "instances": [{"attributes": {"id": "1"}}]}`,
		noInstance)
	// The same JSON value as the managed resource of applied, in other bytes.
	otherBytes := terraformState(t, 4, `{"name": "a", "type": "null_resource", "mode": "managed", "instances": [ {"attributes": {"id": "1"}} ]}`)
	const resourceB = `{"mode": "managed", "type": "null_resource", "name": "b", "instances": [{"attributes": {"id": "1"}}]}`
	const resourceC = `{"mode": "managed", "type": "null_resource", "name": "c", "instances": [{"attributes": {"id": "1"}}]}`
	// sized is a state whose managed resource has the size, as a JSON number.
	sized := func(serial int, size string) []byte {
		return terraformState(t, serial, `{"mode": "managed", "type": "null_resource", "name": "a", "instances": [{"attributes": {"id": "1", "size": `+size+`}}]}`)
	}
	// typed is a state whose managed resources have the types and the ID.
	typed := func(serial int, id string, types ...string) []byte {
		resources := make([]string, 0, len(types))
		for _, resourceType := range types {
			resources = append(resources, `{"mode": "managed", "type": "`+resourceType+`", "name": "a", "instances": [{"attributes": {"id": "`+id+`"}}]}`)
		}
		return terraformState(t, serial, resources...)
	}

	for _, tc := range []struct {
		name          string
		previousState []byte
		state         []byte
		setBack       bool
	}{
		{name: "SameBytes", previousState: applied, state: applied, setBack: true},
		{name: "SameManagedResources", previousState: applied, state: failedApply, setBack: true},
		{name: "OtherManagedResources", previousState: applied, state: changed},
		{name: "ResourceWithNoInstance", previousState: applied, state: instanceNotCreated, setBack: true},
		{name: "ResourceAdded", previousState: terraformState(t, 3, resourceB), state: terraformState(t, 4, resourceB, resourceC)},
		// The second resource had an instance and has none.
		{name: "ResourceThatLostItsInstance", previousState: terraformState(t, 3, resourceB, resourceC), state: terraformState(t, 4, resourceB, `{"mode": "managed", "type": "null_resource", "name": "c", "instances": []}`)},
		{name: "SameManagedResourcesInOtherBytes", previousState: applied, state: otherBytes, setBack: true},
		{name: "ManagedResourcesInAnotherOrder", previousState: terraformState(t, 3, resourceB, resourceC), state: terraformState(t, 4, resourceC, resourceB)},
		{name: "NoStateFile", previousState: []byte("not a state file"), state: []byte("not a state file either")},
		{name: "JSONThatIsNoStateFile", previousState: []byte(`{"resources": []}`), state: []byte(`{"resources": [], "serial": 1}`)},
		// The two numbers are one float64.
		{name: "NumbersThatDifferAbove2To53", previousState: sized(3, "9007199254740992"), state: sized(4, "9007199254740993")},
		{name: "OneNumberInTwoTexts", previousState: sized(3, "1"), state: sized(4, "1.0")},
		{name: "OtherResourcesOfTheCoderProvider", previousState: typed(3, "1", "coder_script", "coder_external_agent"), state: typed(4, "2", "coder_script", "coder_external_agent"), setBack: true},
		// The type begins with coder and not with coder_.
		{name: "TypeOfTheCoderdProvider", previousState: typed(3, "1", "coderd_template"), state: typed(4, "2", "coderd_template")},
		{name: "TypeThatHoldsThePrefixAfterItsStart", previousState: typed(3, "1", "my_coder_thing"), state: typed(4, "2", "my_coder_thing")},
	} {
		// The provisioner and the reaper read the states.
		for name, ctx := range map[string]context.Context{
			"Provisioner": dbauthz.AsProvisionerd(setupCtx),
			"Reaper":      dbauthz.AsJobReaper(setupCtx),
		} {
			build := failedStart(tc.previousState, tc.state)
			require.NoError(t, foundations.SetBackPins(ctx, f.db, build.JobID), "%s, %s", tc.name, name)
			want := []uuid.UUID{newer.ID}
			if tc.setBack {
				want = []uuid.UUID{older.ID}
			}
			require.Equal(t, want, pins(build), "%s, %s", tc.name, name)
		}
	}

	// The owner of the workspace may set back a start that stores the
	// previous build's bytes. For a subject that cannot read the states,
	// other bytes count as a changed state.
	owner := f.asWorkspaceOwner(setupCtx)
	build := failedStart(applied, applied)
	require.NoError(t, foundations.SetBackPins(owner, f.db, build.JobID))
	require.Equal(t, []uuid.UUID{older.ID}, pins(build))
	build = failedStart(applied, failedApply)
	require.NoError(t, foundations.SetBackPins(owner, f.db, build.JobID))
	require.Equal(t, []uuid.UUID{newer.ID}, pins(build))

	// A stop and the job of a foundation build are left as they are.
	ctx := dbauthz.AsProvisionerd(setupCtx)
	workspace := dbgen.Workspace(t, f.seedDB, database.WorkspaceTable{
		OwnerID:        f.member.ID,
		OrganizationID: f.org.ID,
		TemplateID:     template.ID,
	})
	f.workspaceBuild(t, workspace, templateVersion.ID, 1, database.WorkspaceTransitionStart, succeededJob(minute(4), minute(5)), older)
	stop := f.workspaceBuild(t, workspace, templateVersion.ID, 2, database.WorkspaceTransitionStop, failedJob(minute(6), minute(7), ""), newer)
	require.NoError(t, foundations.SetBackPins(ctx, f.db, stop.JobID))
	require.Equal(t, []uuid.UUID{newer.ID}, pins(stop))
	require.NoError(t, foundations.SetBackPins(ctx, f.db, older.JobID))
}

// storeState stores the state of a workspace build.
func (f fixture) storeState(t *testing.T, build database.WorkspaceBuild, state []byte) {
	t.Helper()

	err := f.seedDB.UpdateWorkspaceBuildProvisionerStateByID(context.Background(), database.UpdateWorkspaceBuildProvisionerStateByIDParams{
		ID:               build.ID,
		ProvisionerState: state,
		UpdatedAt:        dbtime.Now(),
	})
	require.NoError(t, err)
}

// asWorkspaceOwner returns a context whose subject is the fixture's member
// with access to its own workspaces of the fixture's organization.
func (f fixture) asWorkspaceOwner(ctx context.Context) context.Context {
	return dbauthz.As(ctx, rbac.Subject{
		ID: f.member.ID.String(),
		Roles: rbac.RoleIdentifiers{
			rbac.RoleMember(),
			rbac.ScopedRoleOrgWorkspaceAccess(f.org.ID),
		},
		Groups: []string{},
		Scope:  rbac.ScopeAll,
	})
}

// terraformState returns a Terraform state file with the given serial and
// resources.
func terraformState(t *testing.T, serial int, resources ...string) []byte {
	t.Helper()

	raw := fmt.Sprintf(`{"version": 4, "terraform_version": "1.9.0", "serial": %d, "lineage": "lineage", "outputs": {}, "resources": [%s]}`,
		serial, strings.Join(resources, ", "))
	require.True(t, json.Valid([]byte(raw)))
	return []byte(raw)
}

// workspaceBuild inserts a build of the workspace with the given job, which
// pins the given foundation builds.
func (f fixture) workspaceBuild(
	t *testing.T, workspace database.WorkspaceTable, templateVersionID uuid.UUID, number int32,
	transition database.WorkspaceTransition, job database.ProvisionerJob, pins ...database.FoundationBuild,
) database.WorkspaceBuild {
	t.Helper()

	job.OrganizationID = f.org.ID
	job.InitiatorID = f.member.ID
	job.Type = database.ProvisionerJobTypeWorkspaceBuild
	build := dbgen.WorkspaceBuild(t, f.seedDB, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: templateVersionID,
		BuildNumber:       number,
		Transition:        transition,
		InitiatorID:       f.member.ID,
		JobID:             dbgen.ProvisionerJob(t, f.seedDB, nil, job).ID,
	})
	for _, pin := range pins {
		dbgen.WorkspaceBuildFoundationBuild(t, f.seedDB, build.ID, pin)
	}
	return build
}
