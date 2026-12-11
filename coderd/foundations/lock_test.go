package foundations_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationstest"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestWithLock(t *testing.T) {
	t.Parallel()

	t.Run("NoFoundation", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		readable := f.foundation(t, database.Foundation{})
		deleted := f.foundation(t, database.Foundation{Deleted: true})
		ctx := testutil.Context(t, testutil.WaitShort)

		unknown := readable
		unknown.ID = uuid.New()
		for name, tc := range map[string]struct {
			ctx        context.Context
			foundation testFoundation
		}{
			"Unknown":     {ctx: f.asAdmin(ctx), foundation: unknown},
			"Deleted":     {ctx: f.asAdmin(ctx), foundation: deleted},
			"NotReadable": {ctx: f.asMember(ctx), foundation: readable},
		} {
			called := false
			err := f.withLock(tc.ctx, tc.foundation, policy.ActionApply, func(database.Store, *foundations.Locked) error {
				called = true
				return nil
			})
			require.ErrorIs(t, err, sql.ErrNoRows, name)
			require.False(t, httpapi.IsUnauthorizedError(err), name)
			require.False(t, called, name)
		}
	})

	// A change that another transaction commits while the lock is held is
	// seen by the next check.
	t.Run("ReadsCommittedChanges", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		foundation := f.foundation(t, database.Foundation{})
		apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, runningJob(minute(0)))
		ctx := f.asAdmin(testutil.Context(t, testutil.WaitShort))

		err := f.withLock(ctx, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
			err := locked.CheckNoBuildInProgress(ctx)
			var inProgress foundations.BuildInProgressError
			if !errors.As(err, &inProgress) {
				return xerrors.Errorf("the running apply is not reported: %v", err)
			}
			if inProgress.Build.ID != apply.ID {
				return xerrors.Errorf("build %s is reported", inProgress.Build.ID)
			}

			now := dbtime.Now()
			err = f.seedDB.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
				ID:          apply.JobID,
				UpdatedAt:   now,
				CompletedAt: sql.NullTime{Time: now, Valid: true},
			})
			if err != nil {
				return err
			}
			return locked.CheckNoBuildInProgress(ctx)
		})
		require.NoError(t, err)
	})

	// A request waits while another holds the lock, and then sees what the
	// other committed.
	t.Run("WaitsForTheLock", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		foundation := f.foundation(t, database.Foundation{})
		ctx := f.asAdmin(testutil.Context(t, testutil.WaitLong))

		// The first request passes the check and holds the lock until
		// released. Only then does it create its Apply.
		locked, release := make(chan struct{}), make(chan struct{})
		first := make(chan error, 1)
		go func() {
			first <- f.withLock(ctx, foundation, policy.ActionApply, func(tx database.Store, l *foundations.Locked) error {
				if err := l.CheckNoBuildInProgress(ctx); err != nil {
					return err
				}
				close(locked)
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				return foundation.insertApply(ctx, tx)
			})
		}()
		testutil.TryReceive(ctx, t, locked)

		second := make(chan error, 1)
		go func() {
			second <- f.withLock(ctx, foundation, policy.ActionApply, func(_ database.Store, l *foundations.Locked) error {
				return l.CheckNoBuildInProgress(ctx)
			})
		}()

		foundationstest.RequireWaitsForLock(ctx, t, f.sqlDB)
		select {
		case err := <-second:
			require.FailNow(t, "the second request finished while the first held the lock", "error: %v", err)
		default:
		}

		close(release)
		require.NoError(t, testutil.TryReceive(ctx, t, first))
		var inProgress foundations.BuildInProgressError
		require.ErrorAs(t, testutil.TryReceive(ctx, t, second), &inProgress)
		require.Equal(t, actionApply, inProgress.Build.Action)
		require.False(t, inProgress.Build.PickedUp)
	})

	// The caller's permission is asked before the lock is taken: a caller
	// who may not act is refused while another request holds the lock.
	t.Run("NotAuthorized", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		foundation := f.foundation(t, database.Foundation{})
		ctx := testutil.Context(t, testutil.WaitLong)

		locked, release := make(chan struct{}), make(chan struct{})
		holder := make(chan error, 1)
		go func() {
			holder <- f.withLock(f.asAdmin(ctx), foundation, policy.ActionApply, func(database.Store, *foundations.Locked) error {
				close(locked)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
		testutil.TryReceive(ctx, t, locked)

		for name, tc := range map[string]struct {
			as     []policy.Action
			action policy.Action
		}{
			"ApplyByReader":   {as: []policy.Action{policy.ActionRead}, action: policy.ActionApply},
			"ApplyByPlanner":  {as: []policy.Action{policy.ActionRead, policy.ActionUpdate}, action: policy.ActionApply},
			"UpdateByReader":  {as: []policy.Action{policy.ActionRead}, action: policy.ActionUpdate},
			"DeleteByApplier": {as: []policy.Action{policy.ActionRead, policy.ActionApply}, action: policy.ActionDelete},
		} {
			// The lock is held for longer than this request may take.
			callerCtx, cancel := context.WithTimeout(f.as(ctx, tc.as...), testutil.WaitShort)
			called := false
			err := f.withLock(callerCtx, foundation, tc.action, func(database.Store, *foundations.Locked) error {
				called = true
				return nil
			})
			cancel()
			require.True(t, httpapi.IsUnauthorizedError(err), "%s: unexpected error: %v", name, err)
			require.NotErrorIs(t, err, sql.ErrNoRows, name)
			require.False(t, called, name)
		}

		close(release)
		require.NoError(t, testutil.TryReceive(ctx, t, holder))
	})

	// Inside a transaction of another isolation level the checks would read
	// that transaction's snapshot, so the lock is refused.
	t.Run("NotReadCommitted", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t)
		foundation := f.foundation(t, database.Foundation{})
		ctx := f.asAdmin(testutil.Context(t, testutil.WaitShort))

		for _, isolation := range []sql.IsolationLevel{sql.LevelRepeatableRead, sql.LevelSerializable} {
			called := false
			err := f.db.InTx(func(tx database.Store) error {
				return foundations.WithLock(ctx, tx, f.auth, foundation.Foundation, policy.ActionApply, func(database.Store, *foundations.Locked) error {
					called = true
					return nil
				})
			}, &database.TxOptions{Isolation: isolation})
			require.ErrorContains(t, err, "read committed", isolation.String())
			require.False(t, called, isolation.String())
		}

		// A read committed transaction of the caller is used as it is.
		called := false
		err := f.db.InTx(func(tx database.Store) error {
			return foundations.WithLock(ctx, tx, f.auth, foundation.Foundation, policy.ActionApply, func(database.Store, *foundations.Locked) error {
				called = true
				return nil
			})
		}, &database.TxOptions{Isolation: sql.LevelReadCommitted})
		require.NoError(t, err)
		require.True(t, called)
	})
}

func TestLocked_CheckDestroyProtection(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		protected     bool
		hasDependents bool
		want          error
	}{
		{name: "ProtectedWithDependents", protected: true, hasDependents: true, want: foundations.ErrDestroyProtected},
		{name: "ProtectedWithoutDependents", protected: true, hasDependents: false},
		{name: "UnprotectedWithDependents", protected: false, hasDependents: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newFixture(t)
			foundation := f.foundation(t, database.Foundation{})
			ctx := f.asAdmin(testutil.Context(t, testutil.WaitShort))
			if tc.hasDependents {
				foundation.dependentWorkspace(ctx, t)
			}
			// The setting is read when the row is locked, not from the
			// foundation as it was read earlier.
			require.True(t, foundation.PreventDestroyWithWorkspaces)
			if !tc.protected {
				foundation.disableDestroyProtection(ctx, t)
			}

			err := f.withLock(ctx, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
				if locked.Foundation().PreventDestroyWithWorkspaces != tc.protected {
					return xerrors.New("the locked foundation has another setting")
				}
				return locked.CheckDestroyProtection(ctx)
			})
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestLocked_CheckRun(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	otherOrg := dbgen.Organization(t, f.seedDB, database.Organization{})

	// appliedFoundation returns a foundation whose build 1 is an Apply that
	// holds the state and finished at minute 1.
	appliedFoundation := func(t *testing.T) (testFoundation, database.FoundationBuild) {
		foundation := f.foundation(t, database.Foundation{})
		apply := foundation.build(t, database.FoundationBuildTable{
			Action:           actionApply,
			ProvisionerState: []byte("state"),
		}, succeededJob(minute(0), minute(1)))
		return foundation, apply
	}
	// planOf returns a Plan that read the state of the given build, started
	// at minute 2 and succeeded.
	planOf := func(t *testing.T, foundation testFoundation, stateBuild database.FoundationBuild, mode database.NullFoundationPlanMode) database.FoundationBuild {
		return foundation.build(t, database.FoundationBuildTable{
			Action:            actionPlan,
			PlanMode:          mode,
			InputStateBuildID: nullUUID(stateBuild.ID),
		}, succeededJob(minute(2), minute(3)))
	}
	// planThatChanges returns a normal Plan like planOf's, whose summary
	// lists one resource for each of the given lists of actions.
	planThatChanges := func(t *testing.T, foundation testFoundation, stateBuild database.FoundationBuild, actions ...[]string) database.FoundationBuild {
		return foundation.build(t, database.FoundationBuildTable{
			Action:            actionPlan,
			PlanMode:          planModeNormal,
			InputStateBuildID: nullUUID(stateBuild.ID),
			PlanSummary:       planSummary(t, actions...),
		}, succeededJob(minute(2), minute(3)))
	}

	type testCase struct {
		// foundation is the foundation that is locked, planBuildID the
		// build that is asked for, and action what it is to be run as.
		foundation  testFoundation
		planBuildID uuid.UUID
		action      database.FoundationBuildAction
		// want is the refusal. nil means the Plan may be run.
		want error
		// wantInProgress is the build a BuildInProgressError names.
		wantInProgress uuid.UUID
		// wantError is set when the answer is an error that is no refusal.
		wantError bool
	}
	for name, setup := range map[string]func(ctx context.Context, t *testing.T) testCase{
		"Apply": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply}
		},
		"FirstApply": func(_ context.Context, t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, succeededJob(minute(2), minute(3)))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply}
		},
		"Destroy": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeDestroy)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionDestroy}
		},
		"UnknownBuild": func(_ context.Context, t *testing.T) testCase {
			foundation, _ := appliedFoundation(t)
			return testCase{foundation: foundation, planBuildID: uuid.New(), action: actionApply, want: foundations.ErrPlanBuildNotFound}
		},
		"PlanOfAnotherFoundation": func(_ context.Context, t *testing.T) testCase {
			foundation, _ := appliedFoundation(t)
			other, otherApply := appliedFoundation(t)
			plan := planOf(t, other, otherApply, planModeNormal)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrNotSucceededPlan}
		},
		"PlanOfAFoundationThatIsNotReadable": func(_ context.Context, t *testing.T) testCase {
			foundation, _ := appliedFoundation(t)
			unreadable := testFoundation{f: f, Foundation: dbgen.Foundation(t, f.seedDB, database.Foundation{OrganizationID: otherOrg.ID, CreatedBy: f.admin.ID})}
			unreadable.version = dbgen.FoundationVersion(t, f.seedDB, database.FoundationVersion{FoundationID: unreadable.ID, FileID: f.file.ID, CreatedBy: f.admin.ID})
			plan := unreadable.build(t, database.FoundationBuildTable{Action: actionPlan}, succeededJob(minute(2), minute(3)))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrPlanBuildNotFound}
		},
		"PlanOfADeletedFoundation": func(_ context.Context, t *testing.T) testCase {
			foundation, _ := appliedFoundation(t)
			deleted := f.foundation(t, database.Foundation{Deleted: true})
			plan := deleted.build(t, database.FoundationBuildTable{Action: actionPlan}, succeededJob(minute(2), minute(3)))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrPlanBuildNotFound}
		},
		// The Apply succeeded and holds no state.
		"StateNotStored": func(_ context.Context, t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
			plan := planOf(t, foundation, apply, planModeNormal)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrStateNotStored}
		},
		"BuildIsAnApply": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			return testCase{foundation: foundation, planBuildID: apply.ID, action: actionApply, want: foundations.ErrNotSucceededPlan}
		},
		"PlanFailed": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan, InputStateBuildID: nullUUID(apply.ID)}, failedJob(minute(2), minute(3), ""))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrNotSucceededPlan}
		},
		"PlanRunning": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan, InputStateBuildID: nullUUID(apply.ID)}, runningJob(minute(2)))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrNotSucceededPlan}
		},
		"PlanQueued": func(_ context.Context, t *testing.T) testCase {
			foundation, _ := appliedFoundation(t)
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, queuedJob())
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrNotSucceededPlan}
		},
		"DestroyPlanAsApply": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeDestroy)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrPlanModeMismatch}
		},
		"NormalPlanAsDestroy": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionDestroy, want: foundations.ErrPlanModeMismatch}
		},
		"AsAPlan": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionPlan, wantError: true}
		},
		"ApplyQueued": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			queued := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, wantInProgress: queued.ID}
		},
		"DestroyRunning": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			running := foundation.build(t, database.FoundationBuildTable{Action: actionDestroy}, runningJob(minute(4)))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, wantInProgress: running.ID}
		},
		"StatePushedSince": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			foundation.build(t, database.FoundationBuildTable{Action: actionPlan, ProvisionerState: []byte("pushed state")}, queuedJob())
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrPlanStale}
		},
		"ApplyFailedSince": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, failedJob(minute(4), minute(5), ""))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrPlanStale}
		},
		"ApplyCanceledWhileQueuedSince": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, canceledWhileQueuedJob(minute(4)))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply}
		},
		"ApplyFinishedWhileThePlanRan": func(_ context.Context, t *testing.T) testCase {
			// The Apply saved no state, so the state build is the same
			// before and after it.
			foundation := f.foundation(t, database.Foundation{})
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, failedJob(minute(0), minute(5), ""))
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, succeededJob(minute(2), minute(3)))
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrPlanStale}
		},
		"DestroyWithDependents": func(ctx context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeDestroy)
			foundation.dependentWorkspace(ctx, t)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionDestroy, want: foundations.ErrDestroyProtected}
		},
		"ApplyWithDependents": func(ctx context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planOf(t, foundation, apply, planModeNormal)
			foundation.dependentWorkspace(ctx, t)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply}
		},
		"ApplyThatRemovesEveryResourceWithDependents": func(ctx context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planThatChanges(t, foundation, apply, []string{"delete"}, []string{"delete"})
			foundation.dependentWorkspace(ctx, t)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply, want: foundations.ErrDestroyProtected}
		},
		"ApplyThatRemovesEveryResource": func(_ context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planThatChanges(t, foundation, apply, []string{"delete"})
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply}
		},
		"ApplyThatRemovesEveryResourceWithDependentsAndNoProtection": func(ctx context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planThatChanges(t, foundation, apply, []string{"delete"})
			foundation.dependentWorkspace(ctx, t)
			foundation.disableDestroyProtection(ctx, t)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply}
		},
		"ApplyThatKeepsAResourceWithDependents": func(ctx context.Context, t *testing.T) testCase {
			foundation, apply := appliedFoundation(t)
			plan := planThatChanges(t, foundation, apply, []string{"delete"}, []string{"delete", "create"})
			foundation.dependentWorkspace(ctx, t)
			return testCase{foundation: foundation, planBuildID: plan.ID, action: actionApply}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := f.asAdmin(testutil.Context(t, testutil.WaitShort))

			tc := setup(ctx, t)
			var got database.FoundationBuild
			err := f.withLock(ctx, tc.foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
				plan, err := locked.CheckRun(ctx, tc.planBuildID, tc.action)
				got = plan
				return err
			})
			switch {
			case tc.wantError:
				require.Error(t, err)
				require.NotErrorIs(t, err, foundations.ErrNotSucceededPlan)
				require.NotErrorIs(t, err, foundations.ErrPlanModeMismatch)
			case tc.wantInProgress != uuid.Nil:
				var inProgress foundations.BuildInProgressError
				require.ErrorAs(t, err, &inProgress)
				require.Equal(t, tc.wantInProgress, inProgress.Build.ID)
			case tc.want != nil:
				require.ErrorIs(t, err, tc.want)
			default:
				require.NoError(t, err)
				require.Equal(t, tc.planBuildID, got.ID)
			}
			if err != nil {
				require.Equal(t, database.FoundationBuild{}, got)
			}
		})
	}
}

func TestLocked_PickUp(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	var (
		state      = []byte(`{"version": 4, "serial": 1, "lineage": "a", "resources": []}`)
		otherState = []byte(`{"version": 4, "serial": 2, "lineage": "a", "resources": []}`)
		planFile   = []byte("the plan file")
	)
	moduleFiles := uuid.NullUUID{UUID: f.file.ID, Valid: true}
	// applied returns a foundation whose build 1 is an Apply that succeeded
	// and holds state.
	applied := func(t *testing.T) (testFoundation, database.FoundationBuild) {
		foundation := f.foundation(t, database.Foundation{})
		apply := foundation.build(t, database.FoundationBuildTable{
			Action:           actionApply,
			ProvisionerState: state,
		}, succeededJob(minute(0), minute(1)))
		return foundation, apply
	}
	// planThatRead returns a Plan that succeeded, with a plan file and a
	// module archive, and that read the state of the given build.
	planThatRead := func(t *testing.T, foundation testFoundation, stateBuildID uuid.NullUUID, mode database.NullFoundationPlanMode) database.FoundationBuild {
		return foundation.build(t, database.FoundationBuildTable{
			Action:            actionPlan,
			PlanMode:          mode,
			InputStateBuildID: stateBuildID,
			PlanFile:          planFile,
			ModuleFilesID:     moduleFiles,
		}, succeededJob(minute(2), minute(3)))
	}

	type testCase struct {
		foundation testFoundation
		// locked is the foundation whose row is locked, when it is not
		// foundation.
		locked *testFoundation
		build  database.FoundationBuild
		// want is what the provisioner is handed, and wantInputState the
		// build's input state afterwards.
		want           foundations.PickUp
		wantInputState uuid.NullUUID
		// wantRefusal is the refusal. wantError is set when the answer is an
		// error that is no refusal.
		wantRefusal error
		wantError   bool
	}
	for name, setup := range map[string]func(t *testing.T) testCase{
		"PlanWithNoState": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, queuedJob())
			return testCase{foundation: foundation, build: plan}
		},
		"PlanWithState": func(t *testing.T) testCase {
			foundation, apply := applied(t)
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, queuedJob())
			return testCase{foundation: foundation, build: plan, want: foundations.PickUp{State: state}, wantInputState: nullUUID(apply.ID)}
		},
		// The Plan of a state push reads the state it carries, although a
		// later push holds the current state.
		"PlanThatCarriesState": func(t *testing.T) testCase {
			foundation, _ := applied(t)
			id := uuid.New()
			plan := foundation.build(t, database.FoundationBuildTable{
				ID:                id,
				Action:            actionPlan,
				InputStateBuildID: nullUUID(id),
				ProvisionerState:  otherState,
			}, queuedJob())
			later := uuid.New()
			foundation.build(t, database.FoundationBuildTable{
				ID:                later,
				Action:            actionPlan,
				InputStateBuildID: nullUUID(later),
				ProvisionerState:  state,
			}, queuedJob())
			return testCase{foundation: foundation, build: plan, want: foundations.PickUp{State: otherState}, wantInputState: nullUUID(id)}
		},
		"Apply": func(t *testing.T) testCase {
			foundation, apply := applied(t)
			plan := planThatRead(t, foundation, nullUUID(apply.ID), planModeNormal)
			build := foundation.build(t, database.FoundationBuildTable{Action: actionApply, PlanBuildID: nullUUID(plan.ID)}, queuedJob())
			return testCase{
				foundation:     foundation,
				build:          build,
				want:           foundations.PickUp{State: state, PlanFile: planFile, PlanModuleFilesID: moduleFiles},
				wantInputState: nullUUID(apply.ID),
			}
		},
		"FirstApply": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			plan := planThatRead(t, foundation, uuid.NullUUID{}, planModeNormal)
			build := foundation.build(t, database.FoundationBuildTable{Action: actionApply, PlanBuildID: nullUUID(plan.ID)}, queuedJob())
			return testCase{foundation: foundation, build: build, want: foundations.PickUp{PlanFile: planFile, PlanModuleFilesID: moduleFiles}}
		},
		"Destroy": func(t *testing.T) testCase {
			foundation, apply := applied(t)
			plan := planThatRead(t, foundation, nullUUID(apply.ID), planModeDestroy)
			build := foundation.build(t, database.FoundationBuildTable{Action: actionDestroy, PlanBuildID: nullUUID(plan.ID)}, queuedJob())
			return testCase{
				foundation:     foundation,
				build:          build,
				want:           foundations.PickUp{State: state, PlanFile: planFile, PlanModuleFilesID: moduleFiles},
				wantInputState: nullUUID(apply.ID),
			}
		},
		// Another build holds the current state than the one the Plan read.
		"ApplyAfterTheStateChanged": func(t *testing.T) testCase {
			foundation, apply := applied(t)
			plan := planThatRead(t, foundation, nullUUID(apply.ID), planModeNormal)
			id := uuid.New()
			foundation.build(t, database.FoundationBuildTable{
				ID:                id,
				Action:            actionPlan,
				InputStateBuildID: nullUUID(id),
				ProvisionerState:  otherState,
			}, queuedJob())
			build := foundation.build(t, database.FoundationBuildTable{Action: actionApply, PlanBuildID: nullUUID(plan.ID)}, queuedJob())
			return testCase{foundation: foundation, build: build, wantRefusal: foundations.ErrPickUpStateChanged}
		},
		"ApplyOfAPlanWithNoPlanFile": func(t *testing.T) testCase {
			foundation, apply := applied(t)
			plan := foundation.build(t, database.FoundationBuildTable{
				Action:            actionPlan,
				PlanMode:          planModeNormal,
				InputStateBuildID: nullUUID(apply.ID),
				PlanFile:          []byte{},
			}, succeededJob(minute(2), minute(3)))
			build := foundation.build(t, database.FoundationBuildTable{Action: actionApply, PlanBuildID: nullUUID(plan.ID)}, queuedJob())
			return testCase{foundation: foundation, build: build, wantRefusal: foundations.ErrPlanFileMissing}
		},
		// The Apply succeeded and holds no state.
		"StateNotStored": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, queuedJob())
			return testCase{foundation: foundation, build: plan, wantRefusal: foundations.ErrStateNotStored}
		},
		"BuildOfAnotherFoundation": func(t *testing.T) testCase {
			foundation, _ := applied(t)
			other := f.foundation(t, database.Foundation{})
			plan := foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, queuedJob())
			return testCase{foundation: foundation, locked: &other, build: plan, wantError: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A provisioner daemon picks a build up.
			ctx := dbauthz.AsProvisionerd(testutil.Context(t, testutil.WaitShort))

			tc := setup(t)
			locked := tc.foundation
			if tc.locked != nil {
				locked = *tc.locked
			}
			var got foundations.PickUp
			err := f.withLock(ctx, locked, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
				var err error
				got, err = locked.PickUp(ctx, tc.build, dbtime.Now())
				return err
			})
			stored, readErr := f.seedDB.GetFoundationBuildByID(ctx, tc.build.ID)
			require.NoError(t, readErr)
			switch {
			case tc.wantError:
				require.Error(t, err)
				_, isRefusal := foundations.PickUpRefusal(err)
				require.False(t, isRefusal, "unexpected refusal: %v", err)
			case tc.wantRefusal != nil:
				require.ErrorIs(t, err, tc.wantRefusal)
				_, isRefusal := foundations.PickUpRefusal(err)
				require.True(t, isRefusal)
			default:
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
				require.Equal(t, tc.wantInputState, stored.InputStateBuildID)
			}
			if err != nil {
				require.Equal(t, foundations.PickUp{}, got)
				require.Equal(t, tc.build.InputStateBuildID, stored.InputStateBuildID, "a refused pick-up records nothing")
			}
		})
	}
}

func TestLocked_CheckReturnedState(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	stateFile := func(lineage string, serial int) []byte {
		return []byte(fmt.Sprintf(`{"version": 4, "serial": %d, "lineage": %q, "resources": []}`, serial, lineage))
	}
	// run returns an Apply that a provisioner picked up, of a foundation
	// whose build 1 holds the given state, which the Apply read. The Apply
	// read no state when the given state is nil.
	run := func(t *testing.T, read []byte) (testFoundation, database.FoundationBuild) {
		foundation := f.foundation(t, database.Foundation{})
		var input uuid.NullUUID
		if read != nil {
			first := foundation.build(t, database.FoundationBuildTable{
				Action:           actionApply,
				ProvisionerState: read,
			}, succeededJob(minute(0), minute(1)))
			input = nullUUID(first.ID)
		}
		apply := foundation.build(t, database.FoundationBuildTable{
			Action:            actionApply,
			InputStateBuildID: input,
		}, runningJob(minute(2)))
		return foundation, apply
	}

	type testCase struct {
		foundation testFoundation
		// locked is the foundation whose row is locked, when it is not
		// foundation.
		locked   *testFoundation
		build    database.FoundationBuild
		returned []byte
		// wantRefusal is what the build's job says when the state is
		// refused. wantError is set when the answer is an error that is no
		// refusal.
		wantRefusal string
		wantError   bool
	}
	for name, setup := range map[string]func(t *testing.T) testCase{
		"HigherSerial": func(t *testing.T) testCase {
			foundation, apply := run(t, stateFile("a", 3))
			return testCase{foundation: foundation, build: apply, returned: stateFile("a", 4)}
		},
		"EqualSerial": func(t *testing.T) testCase {
			foundation, apply := run(t, stateFile("a", 3))
			return testCase{foundation: foundation, build: apply, returned: stateFile("a", 3)}
		},
		"LowerSerial": func(t *testing.T) testCase {
			foundation, apply := run(t, stateFile("a", 3))
			return testCase{
				foundation:  foundation,
				build:       apply,
				returned:    stateFile("a", 2),
				wantRefusal: "The build's state was not saved: it has the serial 2, and the state that the build read has 3.",
			}
		},
		"AnotherLineage": func(t *testing.T) testCase {
			foundation, apply := run(t, stateFile("a", 3))
			return testCase{
				foundation:  foundation,
				build:       apply,
				returned:    stateFile("b", 4),
				wantRefusal: "The build's state was not saved: it has another lineage than the state that the build read.",
			}
		},
		// A build that read no state may return any state.
		"ReadNoState": func(t *testing.T) testCase {
			foundation, apply := run(t, nil)
			return testCase{foundation: foundation, build: apply, returned: stateFile("b", 0)}
		},
		// The build that held the state that the Apply read holds none any
		// more.
		"ReadStateIsNotStored": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			first := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(0), minute(1)))
			apply := foundation.build(t, database.FoundationBuildTable{
				Action:            actionApply,
				InputStateBuildID: nullUUID(first.ID),
			}, runningJob(minute(2)))
			return testCase{foundation: foundation, build: apply, returned: stateFile("b", 0)}
		},
		"NotAStateFile": func(t *testing.T) testCase {
			foundation, apply := run(t, stateFile("a", 3))
			return testCase{
				foundation:  foundation,
				build:       apply,
				returned:    []byte("not a state file"),
				wantRefusal: "The build's state was not saved: it is not a Terraform state file, it is not JSON.",
			}
		},
		"Empty": func(t *testing.T) testCase {
			foundation, apply := run(t, nil)
			return testCase{
				foundation:  foundation,
				build:       apply,
				wantRefusal: "The build's state was not saved: it is not a Terraform state file, it is empty.",
			}
		},
		"TooLarge": func(t *testing.T) testCase {
			foundation, apply := run(t, nil)
			return testCase{
				foundation:  foundation,
				build:       apply,
				returned:    make([]byte, foundations.MaxStateBytes+1),
				wantRefusal: fmt.Sprintf("The build's state was not saved: it is %d bytes, and at most %d are stored.", foundations.MaxStateBytes+1, foundations.MaxStateBytes),
			}
		},
		"BuildOfAnotherFoundation": func(t *testing.T) testCase {
			foundation, apply := run(t, stateFile("a", 3))
			other := f.foundation(t, database.Foundation{})
			return testCase{foundation: foundation, locked: &other, build: apply, returned: stateFile("a", 4), wantError: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A provisioner daemon returns the state.
			ctx := dbauthz.AsProvisionerd(testutil.Context(t, testutil.WaitShort))

			tc := setup(t)
			locked := tc.foundation
			if tc.locked != nil {
				locked = *tc.locked
			}
			err := f.withLock(ctx, locked, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
				return locked.CheckReturnedState(ctx, tc.build, tc.returned)
			})
			refusal, refused := foundations.ReturnedStateRefusal(err)
			switch {
			case tc.wantError:
				require.Error(t, err)
				require.False(t, refused, "unexpected refusal: %v", err)
			case tc.wantRefusal != "":
				require.True(t, refused, "got %v", err)
				require.Equal(t, tc.wantRefusal, refusal)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestLocked_Cancel(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	now := dbtime.Now()

	type testCase struct {
		foundation testFoundation
		// locked is the foundation whose row is locked, when it is not
		// foundation.
		locked *testFoundation
		build  database.FoundationBuild
		// caller is what the caller may do with the foundation. A template
		// admin calls when it is empty.
		caller []policy.Action
		// wantCompleted is true when the cancel completes the job.
		wantCompleted bool
		// wantRefusal is the refusal. wantNotAuthorized is set when the
		// caller may not cancel the build, and wantError when the answer
		// is another error.
		wantRefusal       error
		wantNotAuthorized bool
		wantError         bool
	}
	withJob := func(t *testing.T, action database.FoundationBuildAction, job database.ProvisionerJob) (testFoundation, database.FoundationBuild) {
		foundation := f.foundation(t, database.Foundation{})
		return foundation, foundation.build(t, database.FoundationBuildTable{Action: action}, job)
	}
	for name, setup := range map[string]func(t *testing.T) testCase{
		"QueuedPlan": func(t *testing.T) testCase {
			foundation, plan := withJob(t, actionPlan, queuedJob())
			return testCase{foundation: foundation, build: plan, caller: []policy.Action{policy.ActionRead, policy.ActionUpdate}, wantCompleted: true}
		},
		"QueuedApply": func(t *testing.T) testCase {
			foundation, apply := withJob(t, actionApply, queuedJob())
			return testCase{foundation: foundation, build: apply, caller: []policy.Action{policy.ActionRead, policy.ActionApply}, wantCompleted: true}
		},
		"RunningPlan": func(t *testing.T) testCase {
			foundation, plan := withJob(t, actionPlan, runningJob(minute(2)))
			return testCase{foundation: foundation, build: plan}
		},
		"RunningDestroy": func(t *testing.T) testCase {
			foundation, destroy := withJob(t, actionDestroy, runningJob(minute(2)))
			return testCase{foundation: foundation, build: destroy, caller: []policy.Action{policy.ActionRead, policy.ActionApply}}
		},
		"Ended": func(t *testing.T) testCase {
			foundation, apply := withJob(t, actionApply, succeededJob(minute(2), minute(3)))
			return testCase{foundation: foundation, build: apply, wantRefusal: foundations.ErrBuildEnded}
		},
		"CanceledWhileQueued": func(t *testing.T) testCase {
			foundation, apply := withJob(t, actionApply, canceledWhileQueuedJob(minute(3)))
			return testCase{foundation: foundation, build: apply, wantRefusal: foundations.ErrBuildEnded}
		},
		"CancelRequested": func(t *testing.T) testCase {
			job := runningJob(minute(2))
			job.CanceledAt = minute(3)
			foundation, apply := withJob(t, actionApply, job)
			return testCase{foundation: foundation, build: apply, wantRefusal: foundations.ErrCancelRequested}
		},
		"ApplyByACallerWhoMayNotApply": func(t *testing.T) testCase {
			foundation, apply := withJob(t, actionApply, queuedJob())
			return testCase{foundation: foundation, build: apply, caller: []policy.Action{policy.ActionRead, policy.ActionUpdate}, wantNotAuthorized: true}
		},
		"PlanByACallerWhoMayNotUpdate": func(t *testing.T) testCase {
			foundation, plan := withJob(t, actionPlan, queuedJob())
			return testCase{foundation: foundation, build: plan, caller: []policy.Action{policy.ActionRead, policy.ActionApply}, wantNotAuthorized: true}
		},
		"BuildOfAnotherFoundation": func(t *testing.T) testCase {
			foundation, apply := withJob(t, actionApply, queuedJob())
			other := f.foundation(t, database.Foundation{})
			return testCase{foundation: foundation, locked: &other, build: apply, wantError: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			tc := setup(t)
			callerCtx := f.asAdmin(ctx)
			if len(tc.caller) > 0 {
				callerCtx = f.as(ctx, tc.caller...)
			}
			locked := tc.foundation
			if tc.locked != nil {
				locked = *tc.locked
			}
			before := tc.foundation.job(ctx, t, tc.build)
			var completed bool
			// The lock is taken for a read. What the caller may cancel is
			// decided by what Cancel writes.
			err := f.withLock(callerCtx, locked, policy.ActionRead, func(_ database.Store, locked *foundations.Locked) error {
				var err error
				completed, err = locked.Cancel(callerCtx, tc.build, now)
				return err
			})
			after := tc.foundation.job(ctx, t, tc.build)
			if tc.wantRefusal != nil || tc.wantNotAuthorized || tc.wantError {
				require.Error(t, err)
				if tc.wantRefusal != nil {
					require.ErrorIs(t, err, tc.wantRefusal)
				} else {
					require.NotErrorIs(t, err, foundations.ErrBuildEnded)
					require.NotErrorIs(t, err, foundations.ErrCancelRequested)
				}
				require.Equal(t, tc.wantNotAuthorized, dbauthz.IsNotAuthorizedError(err), "got %v", err)
				require.False(t, completed)
				require.Equal(t, before, after, "a refused cancel changes nothing")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantCompleted, completed)
			require.True(t, after.CanceledAt.Valid)
			require.WithinDuration(t, now, after.CanceledAt.Time, 0)
			if tc.wantCompleted {
				require.Equal(t, database.ProvisionerJobStatusCanceled, after.JobStatus)
				require.WithinDuration(t, now, after.CompletedAt.Time, 0)
			} else {
				require.Equal(t, database.ProvisionerJobStatusCanceling, after.JobStatus)
				require.False(t, after.CompletedAt.Valid)
			}
			require.False(t, after.ErrorCode.Valid)
			require.False(t, after.Error.Valid)
		})
	}
}

func TestLocked_ForceCancel(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	now := dbtime.Now()
	killed := sql.NullString{String: foundations.JobErrorCodeTerraformKilled, Valid: true}
	requireTime := func(t *testing.T, want time.Time, got sql.NullTime) {
		t.Helper()
		require.True(t, got.Valid)
		require.WithinDuration(t, want, got.Time, 0)
	}

	type testCase struct {
		foundation testFoundation
		// locked is the foundation whose row is locked, when it is not
		// foundation.
		locked *testFoundation
		build  database.FoundationBuild
		// caller is what the caller may do with the foundation. A template
		// admin calls when it is empty.
		caller []policy.Action
		// wantCanceledAt is when the job was canceled, when that is not
		// now. wantErrorCode is the job's error code afterwards.
		wantCanceledAt sql.NullTime
		wantErrorCode  sql.NullString
		// wantRefusal is the refusal. wantNotAuthorized is set when the
		// caller may not end the build, and wantError when the answer is
		// another error.
		wantRefusal       error
		wantNotAuthorized bool
		wantError         bool
	}
	running := func(t *testing.T, action database.FoundationBuildAction) (testFoundation, database.FoundationBuild) {
		foundation := f.foundation(t, database.Foundation{})
		return foundation, foundation.build(t, database.FoundationBuildTable{Action: action}, runningJob(minute(2)))
	}
	for name, setup := range map[string]func(t *testing.T) testCase{
		"Apply": func(t *testing.T) testCase {
			foundation, apply := running(t, actionApply)
			return testCase{foundation: foundation, build: apply, wantErrorCode: killed}
		},
		"Destroy": func(t *testing.T) testCase {
			foundation, destroy := running(t, actionDestroy)
			return testCase{foundation: foundation, build: destroy, caller: []policy.Action{policy.ActionRead, policy.ActionApply}, wantErrorCode: killed}
		},
		"Plan": func(t *testing.T) testCase {
			foundation, plan := running(t, actionPlan)
			return testCase{foundation: foundation, build: plan, caller: []policy.Action{policy.ActionRead, policy.ActionUpdate}}
		},
		// No provisioner holds the job.
		"QueuedApply": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())
			return testCase{foundation: foundation, build: apply}
		},
		"AfterACancelRequest": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			job := runningJob(minute(2))
			job.CanceledAt = minute(3)
			apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, job)
			return testCase{foundation: foundation, build: apply, wantCanceledAt: minute(3), wantErrorCode: killed}
		},
		"Ended": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(2), minute(3)))
			return testCase{foundation: foundation, build: apply, wantRefusal: foundations.ErrBuildEnded}
		},
		"EndedByAForcedCancel": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, forceCanceledJob(minute(2), minute(3)))
			return testCase{foundation: foundation, build: apply, wantRefusal: foundations.ErrBuildEnded}
		},
		"ApplyByACallerWhoMayNotApply": func(t *testing.T) testCase {
			foundation, apply := running(t, actionApply)
			return testCase{foundation: foundation, build: apply, caller: []policy.Action{policy.ActionRead, policy.ActionUpdate}, wantNotAuthorized: true}
		},
		"PlanByACallerWhoMayNotUpdate": func(t *testing.T) testCase {
			foundation, plan := running(t, actionPlan)
			return testCase{foundation: foundation, build: plan, caller: []policy.Action{policy.ActionRead, policy.ActionApply}, wantNotAuthorized: true}
		},
		"BuildOfAnotherFoundation": func(t *testing.T) testCase {
			foundation, apply := running(t, actionApply)
			other := f.foundation(t, database.Foundation{})
			return testCase{foundation: foundation, locked: &other, build: apply, wantError: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			tc := setup(t)
			callerCtx := f.asAdmin(ctx)
			if len(tc.caller) > 0 {
				callerCtx = f.as(ctx, tc.caller...)
			}
			locked := tc.foundation
			if tc.locked != nil {
				locked = *tc.locked
			}
			before := tc.foundation.job(ctx, t, tc.build)
			var got foundations.ForceCanceled
			// The lock is taken for a read. What the caller may end is
			// decided by what ForceCancel writes.
			err := f.withLock(callerCtx, locked, policy.ActionRead, func(_ database.Store, locked *foundations.Locked) error {
				var err error
				got, err = locked.ForceCancel(callerCtx, tc.build, now)
				return err
			})
			after := tc.foundation.job(ctx, t, tc.build)
			if tc.wantRefusal != nil || tc.wantNotAuthorized || tc.wantError {
				require.Error(t, err)
				require.Equal(t, tc.wantRefusal != nil, errors.Is(err, foundations.ErrBuildEnded), "got %v", err)
				require.Equal(t, tc.wantNotAuthorized, dbauthz.IsNotAuthorizedError(err), "got %v", err)
				require.Equal(t, foundations.ForceCanceled{}, got)
				require.Equal(t, before, after, "a refused cancel changes nothing")
				return
			}
			require.NoError(t, err)
			require.Equal(t, before.WorkerID, got.WorkerID)
			if before.WorkerID.Valid {
				require.WithinDuration(t, before.UpdatedAt, got.LastHeartbeatAt, 0)
			} else {
				require.Zero(t, got.LastHeartbeatAt)
			}

			require.Equal(t, database.ProvisionerJobStatusCanceled, after.JobStatus)
			wantCanceledAt := now
			if tc.wantCanceledAt.Valid {
				wantCanceledAt = tc.wantCanceledAt.Time
			}
			requireTime(t, wantCanceledAt, after.CanceledAt)
			requireTime(t, now, after.CompletedAt)
			require.Equal(t, tc.wantErrorCode, after.ErrorCode)
			require.False(t, after.Error.Valid)
			require.Equal(t, before.WorkerID, after.WorkerID)
		})
	}

	// The build that the foundation waited for has ended.
	t.Run("TheFoundationAfterwards", func(t *testing.T) {
		t.Parallel()
		ctx := f.asAdmin(testutil.Context(t, testutil.WaitShort))

		foundation := f.foundation(t, database.Foundation{})
		first := foundation.build(t, database.FoundationBuildTable{
			Action:           actionApply,
			ProvisionerState: []byte(`{"version": 4, "serial": 1, "lineage": "a", "resources": []}`),
		}, succeededJob(minute(0), minute(1)))
		apply := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, runningJob(minute(2)))

		var inProgress foundations.BuildInProgressError
		err := f.withLock(ctx, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
			return locked.CheckNoBuildInProgress(ctx)
		})
		require.ErrorAs(t, err, &inProgress)

		err = f.withLock(ctx, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
			_, err := locked.ForceCancel(ctx, apply, now)
			return err
		})
		require.NoError(t, err)

		var summary foundations.Summary
		err = f.withLock(ctx, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
			if err := locked.CheckNoBuildInProgress(ctx); err != nil {
				return err
			}
			var err error
			summary, err = locked.Summary(ctx)
			return err
		})
		require.NoError(t, err)
		require.Nil(t, summary.InProgress)
		require.Equal(t, apply.ID, summary.Finished.ID)
		require.Equal(t, codersdk.FoundationStatusFailed, summary.Status())
		require.True(t, summary.StateMayBeIncomplete())
		require.Equal(t, nullUUID(first.ID), summary.StateBuildID)
	})
}

func TestLocked_StoreLateResult(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	now := dbtime.Now()
	stateFile := func(lineage string, serial int) []byte {
		return []byte(fmt.Sprintf(`{"version": 4, "serial": %d, "lineage": %q, "resources": []}`, serial, lineage))
	}
	killed := sql.NullString{String: foundations.JobErrorCodeTerraformKilled, Valid: true}
	// withJob returns a build of the given action with the given job, of a
	// foundation whose build 1 holds the state with the serial 3, which the
	// build read.
	withJob := func(t *testing.T, action database.FoundationBuildAction, job database.ProvisionerJob) (testFoundation, database.FoundationBuild) {
		foundation := f.foundation(t, database.Foundation{})
		first := foundation.build(t, database.FoundationBuildTable{
			Action:           actionApply,
			ProvisionerState: stateFile("a", 3),
		}, succeededJob(minute(0), minute(1)))
		build := foundation.build(t, database.FoundationBuildTable{
			Action:            action,
			InputStateBuildID: nullUUID(first.ID),
		}, job)
		return foundation, build
	}
	// canceled returns an Apply that a forced cancel ended while a
	// provisioner held it.
	canceled := func(t *testing.T) (testFoundation, database.FoundationBuild) {
		return withJob(t, actionApply, forceCanceledJob(minute(2), minute(3)))
	}
	var (
		stateAndKill = foundations.LateResult{State: stateFile("a", 4), KillReported: true, TerraformKilled: true}
		stateNoKill  = foundations.LateResult{State: stateFile("a", 4), KillReported: true, TerraformKilled: false}
		saved        = foundations.LateResultStored{Awaited: true, StateSaved: true}
	)

	type testCase struct {
		foundation testFoundation
		// locked is the foundation whose row is locked, when it is not
		// foundation.
		locked *testFoundation
		build  database.FoundationBuild
		// results arrive one after the other, and want is what the last
		// of them stored.
		results []foundations.LateResult
		want    foundations.LateResultStored
		// wantState is the state that the build holds afterwards, and
		// wantErrorCode the error code of its job.
		wantState     []byte
		wantErrorCode sql.NullString
		// wantStateBuild is the build that holds the current state
		// afterwards, when it is another build.
		wantStateBuild uuid.NullUUID
		wantError      bool
	}
	for name, setup := range map[string]func(t *testing.T) testCase{
		"StateAndKill": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateAndKill},
				want:    saved, wantState: stateAndKill.State, wantErrorCode: killed,
			}
		},
		"Destroy": func(t *testing.T) testCase {
			foundation, destroy := withJob(t, actionDestroy, forceCanceledJob(minute(2), minute(3)))
			return testCase{
				foundation: foundation, build: destroy,
				results: []foundations.LateResult{stateAndKill},
				want:    saved, wantState: stateAndKill.State, wantErrorCode: killed,
			}
		},
		"StateAndNoKill": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateNoKill},
				want:    saved, wantState: stateNoKill.State,
			}
		},
		"NoKillAndNoState": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{{KillReported: true, TerraformKilled: false}},
				want:    foundations.LateResultStored{Awaited: true},
			}
		},
		// A failure with no type does not say whether Terraform was killed.
		"KillNotReported": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{{}},
				want:    foundations.LateResultStored{Awaited: true}, wantErrorCode: killed,
			}
		},
		"StateIsRefused": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{{State: stateFile("b", 4), KillReported: true, TerraformKilled: true}},
				want: foundations.LateResultStored{
					Awaited:      true,
					StateRefusal: "The build's state was not saved: it has another lineage than the state that the build read.",
				},
				wantErrorCode: killed,
			}
		},
		// The state of the first result stays.
		"BuildHoldsState": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateAndKill, {State: stateFile("b", 9), KillReported: true, TerraformKilled: true}},
				want:    foundations.LateResultStored{Awaited: true}, wantState: stateAndKill.State, wantErrorCode: killed,
			}
		},
		// With the error code gone, nothing more is stored for the build.
		"AfterNoKillWasReported": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{{KillReported: true, TerraformKilled: false}, stateAndKill},
				want:    foundations.LateResultStored{},
			}
		},
		"LaterApplyIsPickedUp": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, runningJob(minute(5)))
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateNoKill},
				want:    saved, wantState: stateNoKill.State, wantErrorCode: killed,
			}
		},
		// The later Destroy holds the current state.
		"LaterDestroyFinished": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			later := foundation.build(t, database.FoundationBuildTable{
				Action:           actionDestroy,
				ProvisionerState: stateFile("a", 7),
			}, succeededJob(minute(5), minute(6)))
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateNoKill},
				want:    saved, wantState: stateNoKill.State, wantErrorCode: killed,
				wantStateBuild: nullUUID(later.ID),
			}
		},
		"LaterApplyIsQueued": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateNoKill},
				want:    saved, wantState: stateNoKill.State,
			}
		},
		"LaterApplyWasCanceledWhileQueued": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, canceledWhileQueuedJob(minute(5)))
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateNoKill},
				want:    saved, wantState: stateNoKill.State,
			}
		},
		"LaterPlanIsPickedUp": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionPlan}, runningJob(minute(5)))
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateNoKill},
				want:    saved, wantState: stateNoKill.State,
			}
		},
		// A state was pushed after the forced cancel. The build that carries
		// it holds the current state.
		"LaterBuildHoldsState": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			id := uuid.New()
			foundation.build(t, database.FoundationBuildTable{
				ID:                id,
				Action:            actionPlan,
				InputStateBuildID: nullUUID(id),
				ProvisionerState:  stateFile("a", 9),
			}, queuedJob())
			return testCase{
				foundation: foundation, build: apply,
				results: []foundations.LateResult{stateNoKill},
				want:    saved, wantState: stateNoKill.State,
				wantStateBuild: nullUUID(id),
			}
		},
		// Its provisioner daemon ended the Apply, and reported the kill.
		"EndedByItsDaemon": func(t *testing.T) testCase {
			foundation, apply := withJob(t, actionApply, failedJob(minute(2), minute(3), foundations.JobErrorCodeTerraformKilled))
			return testCase{
				foundation: foundation, build: apply,
				results:       []foundations.LateResult{stateNoKill},
				wantErrorCode: killed,
			}
		},
		// A canceled Apply that its provisioner daemon completed.
		"CanceledAndCompletedByItsDaemon": func(t *testing.T) testCase {
			job := forceCanceledJob(minute(2), minute(3))
			job.ErrorCode = sql.NullString{}
			foundation, apply := withJob(t, actionApply, job)
			return testCase{foundation: foundation, build: apply, results: []foundations.LateResult{stateAndKill}}
		},
		"BuildOfAnotherFoundation": func(t *testing.T) testCase {
			foundation, apply := canceled(t)
			other := f.foundation(t, database.Foundation{})
			return testCase{
				foundation: foundation, locked: &other, build: apply,
				results:   []foundations.LateResult{{KillReported: true, TerraformKilled: false}},
				wantError: true, wantErrorCode: killed,
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A provisioner daemon returns the result.
			ctx := dbauthz.AsProvisionerd(testutil.Context(t, testutil.WaitShort))

			tc := setup(t)
			locked := tc.foundation
			if tc.locked != nil {
				locked = *tc.locked
			}
			before := tc.foundation.job(ctx, t, tc.build)
			var (
				got foundations.LateResultStored
				err error
			)
			for _, result := range tc.results {
				err = f.withLock(ctx, locked, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
					var err error
					got, err = locked.StoreLateResult(ctx, tc.build, result, now)
					return err
				})
			}
			if tc.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, got)

			state, err := f.seedDB.GetFoundationBuildProvisionerStateByID(ctx, tc.build.ID)
			require.NoError(t, err)
			require.Equal(t, string(tc.wantState), string(state.ProvisionerState))
			build, err := f.seedDB.GetFoundationBuildByID(ctx, tc.build.ID)
			require.NoError(t, err)
			require.False(t, build.HasOutputs)

			after := tc.foundation.job(ctx, t, tc.build)
			require.Equal(t, tc.wantErrorCode, after.ErrorCode)
			// Nothing else of the job changes.
			after.ErrorCode = before.ErrorCode
			require.Equal(t, before, after)

			if tc.wantStateBuild.Valid {
				summary, err := foundations.SummaryByID(ctx, f.seedDB, tc.foundation.ID)
				require.NoError(t, err)
				require.Equal(t, tc.wantStateBuild, summary.StateBuildID)
			}
		})
	}
}

func TestLocked_CheckStatePush(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	stateFile := func(lineage string, serial int64) []byte {
		return []byte(fmt.Sprintf(`{"version": 4, "serial": %d, "lineage": %q, "resources": []}`, serial, lineage))
	}
	// withState returns a foundation whose build 1 holds the given state.
	withState := func(t *testing.T, state []byte) (testFoundation, database.FoundationBuild) {
		foundation := f.foundation(t, database.Foundation{})
		apply := foundation.build(t, database.FoundationBuildTable{
			Action:           actionApply,
			ProvisionerState: state,
		}, succeededJob(minute(0), minute(1)))
		return foundation, apply
	}

	// otherVersion returns a second, newer version of the foundation.
	otherVersion := func(t *testing.T, foundation testFoundation) database.FoundationVersion {
		return dbgen.FoundationVersion(t, f.seedDB, database.FoundationVersion{FoundationID: foundation.ID, FileID: f.file.ID, CreatedBy: f.admin.ID})
	}

	type testCase struct {
		foundation testFoundation
		pushed     foundations.State
		expected   uuid.NullUUID
		force      bool
		// version is the version the push names. Not valid means none.
		version uuid.NullUUID
		// wantVersion is the version the Plan of the push runs. It is only
		// compared when the state may be pushed, and uuid.Nil stands for the
		// foundation's first version.
		wantVersion uuid.UUID
		// want is the refusal. nil means the state may be pushed.
		want error
		// wantInProgress is the build a BuildInProgressError names.
		wantInProgress uuid.UUID
		// wantError is set when the answer is an error that is no refusal.
		wantError bool
	}
	for name, setup := range map[string]func(t *testing.T) testCase{
		"NoStateYet": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			return testCase{foundation: foundation, pushed: foundations.State{Lineage: "b", Serial: 0}, version: nullUUID(foundation.version.ID)}
		},
		"NoStateYetAndNoVersion": func(t *testing.T) testCase {
			return testCase{
				foundation: f.foundation(t, database.Foundation{}),
				pushed:     foundations.State{Lineage: "b", Serial: 0},
				want:       foundations.ErrStatePushNeedsVersion,
			}
		},
		"NoStateYetButOneExpected": func(t *testing.T) testCase {
			foundation := f.foundation(t, database.Foundation{})
			expected := nullUUID(uuid.New())
			return testCase{
				foundation: foundation,
				pushed:     foundations.State{Lineage: "b", Serial: 0},
				expected:   expected,
				version:    nullUUID(foundation.version.ID),
				want:       foundations.StateBuildChangedError{Expected: expected, Current: uuid.NullUUID{}},
			}
		},
		"VersionOfTheStateBuildAlthoughANewerOneExists": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			otherVersion(t, foundation)
			return testCase{foundation: foundation, pushed: foundations.State{Lineage: "a", Serial: 6}, expected: nullUUID(apply.ID)}
		},
		"NamedVersion": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			named := otherVersion(t, foundation)
			return testCase{
				foundation:  foundation,
				pushed:      foundations.State{Lineage: "a", Serial: 6},
				expected:    nullUUID(apply.ID),
				version:     nullUUID(named.ID),
				wantVersion: named.ID,
			}
		},
		"VersionOfAnotherFoundation": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{
				foundation: foundation,
				pushed:     foundations.State{Lineage: "a", Serial: 6},
				expected:   nullUUID(apply.ID),
				version:    nullUUID(f.foundation(t, database.Foundation{}).version.ID),
				want:       foundations.ErrVersionNotOfFoundation,
			}
		},
		"VersionOfADeletedFoundation": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{
				foundation: foundation,
				pushed:     foundations.State{Lineage: "a", Serial: 6},
				expected:   nullUUID(apply.ID),
				version:    nullUUID(f.foundation(t, database.Foundation{Deleted: true}).version.ID),
				want:       foundations.ErrVersionNotFound,
			}
		},
		"UnknownVersion": func(t *testing.T) testCase {
			return testCase{
				foundation: f.foundation(t, database.Foundation{}),
				pushed:     foundations.State{Lineage: "b", Serial: 0},
				version:    nullUUID(uuid.New()),
				want:       foundations.ErrVersionNotFound,
			}
		},
		"VersionOfAFoundationThatIsNotReadable": func(t *testing.T) testCase {
			otherOrg := dbgen.Organization(t, f.seedDB, database.Organization{})
			unreadable := dbgen.Foundation(t, f.seedDB, database.Foundation{OrganizationID: otherOrg.ID, CreatedBy: f.admin.ID})
			version := dbgen.FoundationVersion(t, f.seedDB, database.FoundationVersion{FoundationID: unreadable.ID, FileID: f.file.ID, CreatedBy: f.admin.ID})
			return testCase{
				foundation: f.foundation(t, database.Foundation{}),
				pushed:     foundations.State{Lineage: "b", Serial: 0},
				version:    nullUUID(version.ID),
				want:       foundations.ErrVersionNotFound,
			}
		},
		"StateButNoneExpected": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{
				foundation: foundation,
				pushed:     foundations.State{Lineage: "a", Serial: 6},
				want:       foundations.StateBuildChangedError{Expected: uuid.NullUUID{}, Current: nullUUID(apply.ID)},
			}
		},
		"StateOnAnotherBuildThanExpected": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			pushed := foundation.build(t, database.FoundationBuildTable{Action: actionPlan, ProvisionerState: stateFile("a", 6)}, queuedJob())
			return testCase{
				foundation: foundation,
				pushed:     foundations.State{Lineage: "a", Serial: 7},
				expected:   nullUUID(apply.ID),
				want:       foundations.StateBuildChangedError{Expected: nullUUID(apply.ID), Current: nullUUID(pushed.ID)},
			}
		},
		"HigherSerial": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{foundation: foundation, pushed: foundations.State{Lineage: "a", Serial: 6}, expected: nullUUID(apply.ID)}
		},
		"EqualSerial": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{foundation: foundation, pushed: foundations.State{Lineage: "a", Serial: 5}, expected: nullUUID(apply.ID)}
		},
		"LowerSerial": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{
				foundation: foundation,
				pushed:     foundations.State{Lineage: "a", Serial: 4},
				expected:   nullUUID(apply.ID),
				want:       foundations.StateSerialError{Previous: 5, Next: 4},
			}
		},
		"AnotherLineage": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{
				foundation: foundation,
				pushed:     foundations.State{Lineage: "b", Serial: 6},
				expected:   nullUUID(apply.ID),
				want:       foundations.StateLineageError{Previous: "a", Next: "b"},
			}
		},
		"ForcedPastLineageAndSerial": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{foundation: foundation, pushed: foundations.State{Lineage: "b", Serial: 1}, expected: nullUUID(apply.ID), force: true}
		},
		"ForcedWithStateOnAnotherBuildThanExpected": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			return testCase{
				foundation: foundation,
				pushed:     foundations.State{Lineage: "a", Serial: 6},
				force:      true,
				want:       foundations.StateBuildChangedError{Expected: uuid.NullUUID{}, Current: nullUUID(apply.ID)},
			}
		},
		"WhileApplyQueued": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			queued := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())
			return testCase{
				foundation:     foundation,
				pushed:         foundations.State{Lineage: "a", Serial: 6},
				expected:       nullUUID(apply.ID),
				wantInProgress: queued.ID,
			}
		},
		"ForcedWhileApplyQueued": func(t *testing.T) testCase {
			foundation, apply := withState(t, stateFile("a", 5))
			queued := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())
			return testCase{
				foundation:     foundation,
				pushed:         foundations.State{Lineage: "a", Serial: 6},
				expected:       nullUUID(apply.ID),
				force:          true,
				wantInProgress: queued.ID,
			}
		},
		"CurrentStateIsNoStateFile": func(t *testing.T) testCase {
			foundation, apply := withState(t, []byte("not a state file"))
			return testCase{foundation: foundation, pushed: foundations.State{Lineage: "a", Serial: 6}, expected: nullUUID(apply.ID), wantError: true}
		},
		"ForcedOverAStateThatIsNoStateFile": func(t *testing.T) testCase {
			foundation, apply := withState(t, []byte("not a state file"))
			return testCase{foundation: foundation, pushed: foundations.State{Lineage: "a", Serial: 6}, expected: nullUUID(apply.ID), force: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := f.asAdmin(testutil.Context(t, testutil.WaitShort))

			tc := setup(t)
			var got database.FoundationVersion
			err := f.withLock(ctx, tc.foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
				var err error
				got, err = locked.CheckStatePush(ctx, foundations.StatePush{
					State:                tc.pushed,
					ExpectedStateBuildID: tc.expected,
					Force:                tc.force,
					VersionID:            tc.version,
				})
				return err
			})
			switch {
			case tc.wantError:
				require.Error(t, err)
				var invalid foundations.StateInvalidError
				require.False(t, errors.As(err, &invalid), "the pushed state is not at fault")
			case tc.wantInProgress != uuid.Nil:
				var inProgress foundations.BuildInProgressError
				require.ErrorAs(t, err, &inProgress)
				require.Equal(t, tc.wantInProgress, inProgress.Build.ID)
			case tc.want != nil:
				// WithLock wraps the refusal, so compare what it unwraps to.
				require.ErrorIs(t, err, tc.want)
			default:
				require.NoError(t, err)
				wantVersion := tc.wantVersion
				if wantVersion == uuid.Nil {
					wantVersion = tc.foundation.version.ID
				}
				require.Equal(t, wantVersion, got.ID)
			}
		})
	}
}

func TestLocked_CheckDelete(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	const (
		managedResource = `{"mode": "managed", "type": "null_resource", "name": "a", "instances": []}`
		dataSource      = `{"mode": "data", "type": "null_data_source", "name": "b", "instances": []}`
	)
	stateFile := func(resources string) []byte {
		return []byte(fmt.Sprintf(`{"version": 4, "serial": 1, "lineage": "a", "resources": [%s]}`, resources))
	}
	// applied returns a foundation whose only build is an Apply that
	// succeeded and holds the given state.
	applied := func(t *testing.T, state []byte) testFoundation {
		foundation := f.foundation(t, database.Foundation{})
		foundation.build(t, database.FoundationBuildTable{
			Action:           actionApply,
			ProvisionerState: state,
		}, succeededJob(minute(0), minute(1)))
		return foundation
	}
	neverApplied := func(t *testing.T) testFoundation {
		return f.foundation(t, database.Foundation{})
	}
	var (
		orphan         = foundations.DeleteOverrides{Orphan: true}
		force          = foundations.DeleteOverrides{Force: true}
		orphanAndForce = foundations.DeleteOverrides{Orphan: true, Force: true}
	)

	type testCase struct {
		foundation testFoundation
		overrides  foundations.DeleteOverrides
		// asDeleter runs the check for a caller who can read and delete the
		// foundation, and nothing else. asApplier runs it for a caller who
		// can read and apply the foundation, and nothing else.
		// asDeleterWithAttach runs it for a caller who can read and delete
		// the foundation and attach templates to it, and nothing else.
		// asDeleterWithApply runs it for a caller who can read, delete and
		// apply the foundation, and nothing else.
		asDeleter           bool
		asApplier           bool
		asDeleterWithAttach bool
		asDeleterWithApply  bool
		// want is the refusal. nil means the foundation may be deleted.
		want error
		// wantInProgress is the build a BuildInProgressError names, and
		// wantAttached the templates a TemplatesAttachedError lists.
		wantInProgress uuid.UUID
		wantAttached   []uuid.UUID
		// wantUnauthorized and wantError are set when the answer is an error
		// that is no refusal.
		wantUnauthorized bool
		wantError        bool
	}
	for name, setup := range map[string]func(ctx context.Context, t *testing.T) testCase{
		"NeverApplied": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: neverApplied(t)}
		},
		"NeverAppliedByDeleter": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: neverApplied(t), asDeleter: true}
		},
		"StateHoldsNoResources": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile(""))}
		},
		"StateHoldsOnlyDataSources": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile(dataSource))}
		},
		"StateHoldsResources": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile(dataSource+","+managedResource)), want: foundations.ErrStateHoldsResources}
		},
		"StateHoldsResourcesOrphan": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile(managedResource)), overrides: orphan}
		},
		"StateHoldsResourcesForce": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile(managedResource)), overrides: force, want: foundations.ErrStateHoldsResources}
		},
		// A foundation that has state: one caller may apply and not delete,
		// one may delete and not apply, and the template admin may do both.
		"StateByDeleter": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile("")), asDeleter: true, want: foundations.ErrDeleteNeedsApply}
		},
		"StateByApplier": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile("")), asApplier: true, wantUnauthorized: true}
		},
		"StateHoldsResourcesByDeleter": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile(managedResource)), asDeleter: true, want: foundations.ErrDeleteNeedsApply}
		},
		"StateHoldsResourcesOrphanByDeleter": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile(managedResource)), overrides: orphan, asDeleter: true, want: foundations.ErrDeleteNeedsApply}
		},
		"NeverAppliedOrphanByDeleter": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: neverApplied(t), overrides: orphan, asDeleter: true, want: foundations.ErrDeleteNeedsApply}
		},
		"ApplyFailedWithNoStateOrphanByDeleter": func(_ context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, failedJob(minute(0), minute(1), ""))
			return testCase{foundation: foundation, overrides: orphan, asDeleter: true, want: foundations.ErrDeleteNeedsApply}
		},
		// The permission is reported before a build in progress.
		"ApplyQueuedByDeleter": func(_ context.Context, t *testing.T) testCase {
			foundation := applied(t, stateFile(""))
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())
			return testCase{foundation: foundation, asDeleter: true, want: foundations.ErrDeleteNeedsApply}
		},
		// A forced delete of a foundation that no template is attached to,
		// by a caller who may not attach. The permission is reported before
		// a build in progress.
		"ApplyQueuedForceByDeleter": func(_ context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())
			return testCase{foundation: foundation, overrides: force, asDeleter: true, want: foundations.ErrDeleteNeedsAttach}
		},
		"TemplateAttachedForceByDeleterWithAttach": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.attachTemplate(ctx, t)
			return testCase{foundation: foundation, overrides: force, asDeleterWithAttach: true}
		},
		// apply is reported before attach.
		"StateForceByDeleter": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile("")), overrides: force, asDeleter: true, want: foundations.ErrDeleteNeedsApply}
		},
		"StateForceByDeleterWithApply": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, stateFile("")), overrides: force, asDeleterWithApply: true, want: foundations.ErrDeleteNeedsAttach}
		},
		"StoredStateIsNoStateFile": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, []byte("not a state file")), wantError: true}
		},
		"StoredStateIsNoStateFileOrphan": func(_ context.Context, t *testing.T) testCase {
			return testCase{foundation: applied(t, []byte("not a state file")), overrides: orphan}
		},
		"ApplyFailedWithNoState": func(_ context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, failedJob(minute(0), minute(1), ""))
			return testCase{foundation: foundation, want: foundations.ErrStateMayBeIncomplete}
		},
		"ApplyFailedWithNoStateByDeleter": func(_ context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, failedJob(minute(0), minute(1), ""))
			return testCase{foundation: foundation, asDeleter: true, want: foundations.ErrStateMayBeIncomplete}
		},
		"ApplyFailedWithNoStateOrphan": func(_ context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.build(t, database.FoundationBuildTable{Action: actionApply}, failedJob(minute(0), minute(1), ""))
			return testCase{foundation: foundation, overrides: orphan}
		},
		"TerraformKilled": func(_ context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.build(t, database.FoundationBuildTable{
				Action:           actionApply,
				ProvisionerState: stateFile(""),
			}, failedJob(minute(0), minute(1), foundations.JobErrorCodeTerraformKilled))
			return testCase{foundation: foundation, want: foundations.ErrStateMayBeIncomplete}
		},
		"TemplateAttached": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			first := foundation.attachTemplate(ctx, t)
			second := foundation.attachTemplate(ctx, t)
			attached := []uuid.UUID{first.ID, second.ID}
			slices.SortFunc(attached, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
			return testCase{foundation: foundation, wantAttached: attached}
		},
		"TemplateAttachedOrphan": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			template := foundation.attachTemplate(ctx, t)
			return testCase{foundation: foundation, overrides: orphan, wantAttached: []uuid.UUID{template.ID}}
		},
		"TemplateAttachedForce": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.attachTemplate(ctx, t)
			return testCase{foundation: foundation, overrides: force}
		},
		// Attached templates are reported before the state.
		"TemplateAttachedAndStateHoldsResources": func(ctx context.Context, t *testing.T) testCase {
			foundation := applied(t, stateFile(managedResource))
			template := foundation.attachTemplate(ctx, t)
			return testCase{foundation: foundation, wantAttached: []uuid.UUID{template.ID}}
		},
		// Dependent workspaces are reported before attached templates.
		"DependentWorkspaces": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.dependentWorkspace(ctx, t)
			return testCase{foundation: foundation, want: foundations.ErrDestroyProtected}
		},
		// Neither override lifts dependent workspaces.
		"DependentWorkspacesOrphanAndForce": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.dependentWorkspace(ctx, t)
			return testCase{foundation: foundation, overrides: orphanAndForce, want: foundations.ErrDestroyProtected}
		},
		"DependentWorkspacesUnprotected": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			template := foundation.dependentWorkspace(ctx, t)
			foundation.disableDestroyProtection(ctx, t)
			return testCase{foundation: foundation, wantAttached: []uuid.UUID{template.ID}}
		},
		"DependentWorkspacesUnprotectedForce": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.dependentWorkspace(ctx, t)
			foundation.disableDestroyProtection(ctx, t)
			return testCase{foundation: foundation, overrides: force}
		},
		// A build in progress is reported before dependent workspaces, and
		// neither override lifts it.
		"ApplyQueued": func(ctx context.Context, t *testing.T) testCase {
			foundation := neverApplied(t)
			foundation.dependentWorkspace(ctx, t)
			queued := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, queuedJob())
			return testCase{foundation: foundation, overrides: orphanAndForce, wantInProgress: queued.ID}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			tc := setup(ctx, t)
			ctx = f.asAdmin(ctx)
			if tc.asDeleter {
				ctx = f.asDeleter(ctx)
			}
			if tc.asApplier {
				ctx = f.as(ctx, policy.ActionRead, policy.ActionApply)
			}
			if tc.asDeleterWithAttach {
				ctx = f.as(ctx, policy.ActionRead, policy.ActionDelete, policy.ActionAttach)
			}
			if tc.asDeleterWithApply {
				ctx = f.as(ctx, policy.ActionRead, policy.ActionDelete, policy.ActionApply)
			}
			err := f.withLock(ctx, tc.foundation, policy.ActionDelete, func(_ database.Store, locked *foundations.Locked) error {
				return locked.CheckDelete(ctx, tc.overrides)
			})
			var (
				inProgress foundations.BuildInProgressError
				attached   foundations.TemplatesAttachedError
			)
			switch {
			case tc.wantUnauthorized:
				require.True(t, httpapi.IsUnauthorizedError(err), "unexpected error: %v", err)
			case tc.wantError:
				require.Error(t, err)
				require.False(t, httpapi.IsUnauthorizedError(err))
				require.NotErrorIs(t, err, foundations.ErrStateHoldsResources)
				var invalid foundations.StateInvalidError
				require.False(t, errors.As(err, &invalid), "no state was pushed")
			case tc.wantInProgress != uuid.Nil:
				require.ErrorAs(t, err, &inProgress)
				require.Equal(t, tc.wantInProgress, inProgress.Build.ID)
			case tc.wantAttached != nil:
				require.ErrorAs(t, err, &attached)
				require.Equal(t, tc.wantAttached, attached.TemplateIDs)
			case tc.want != nil:
				require.ErrorIs(t, err, tc.want)
			default:
				require.NoError(t, err)
			}
		})
	}
}
