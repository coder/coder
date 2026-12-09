package coderd_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations/foundationstest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// appliedFoundation inserts a foundation whose state is on an Apply that
// finished, with a destroy Plan and a normal Plan that both read that state
// after it.
func (ft *foundationsTest) appliedFoundation(t *testing.T) (foundation database.Foundation, destroyPlan, normalPlan database.FoundationBuild) {
	t.Helper()
	foundation = ft.foundation(t)
	version := ft.version(t, foundation)
	stateBuild := ft.finishedBuild(t, version, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: foundationStateFile,
	}, 0)
	readState := uuid.NullUUID{UUID: stateBuild.ID, Valid: true}
	destroyPlan = ft.finishedBuild(t, version, database.FoundationBuildTable{
		Action:            database.FoundationBuildActionPlan,
		PlanMode:          database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true},
		InputStateBuildID: readState,
	}, 2)
	normalPlan = ft.finishedBuild(t, version, database.FoundationBuildTable{
		Action:            database.FoundationBuildActionPlan,
		InputStateBuildID: readState,
	}, 2)
	return foundation, destroyPlan, normalPlan
}

// TestPatchFoundationAndDestroyShareTheRowLock sends an edit of
// prevent_destroy_with_workspaces and a Destroy while the row is held, in a
// known order, and requires that the Destroy is decided from the setting as
// the edit left it.
func TestPatchFoundationAndDestroyShareTheRowLock(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// protected is the setting before the requests.
		protected bool
		// patchFirst is true when the edit waits for the row before the
		// Destroy does.
		patchFirst  bool
		wantDestroy int
	}{
		{name: "TurnedOnBeforeTheDestroy", protected: false, patchFirst: true, wantDestroy: http.StatusConflict},
		{name: "TurnedOnAfterTheDestroy", protected: false, patchFirst: false, wantDestroy: http.StatusCreated},
		{name: "TurnedOffBeforeTheDestroy", protected: true, patchFirst: true, wantDestroy: http.StatusCreated},
		{name: "TurnedOffAfterTheDestroy", protected: true, patchFirst: false, wantDestroy: http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// A database of its own: the waits are looked for in all of it.
			ft := newFoundationsTest(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			foundation, destroyPlan, _ := ft.appliedFoundation(t)
			ft.dependentWorkspace(ctx, t, foundation)
			_, err := ft.db.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
				ID:                           foundation.ID,
				UpdatedAt:                    dbtime.Now(),
				PreventDestroyWithWorkspaces: tc.protected,
			})
			require.NoError(t, err)

			patched, destroyed := make(chan error, 1), make(chan error, 1)
			patch := func() {
				_, err := ft.operator.UpdateFoundation(ctx, ft.orgID, foundation.ID.String(), codersdk.UpdateFoundationRequest{
					PreventDestroyWithWorkspaces: new(!tc.protected),
				})
				patched <- err
			}
			destroy := func() {
				_, err := ft.applier.CreateFoundationDestroy(ctx, ft.orgID, foundation.ID.String(), codersdk.CreateFoundationDestroyRequest{PlanBuildID: destroyPlan.ID})
				destroyed <- err
			}
			first, second := patch, destroy
			if !tc.patchFirst {
				first, second = destroy, patch
			}

			release, held := ft.holdFoundationRow(ctx, t, foundation.ID, func(database.Store, database.Foundation) error { return nil })
			go first()
			foundationstest.RequireRowLockWaiters(ctx, t, ft.sqlDB, "foundations", 1)
			go second()
			foundationstest.RequireRowLockWaiters(ctx, t, ft.sqlDB, "foundations", 2)
			close(release)
			require.NoError(t, testutil.TryReceive(ctx, t, held))

			require.NoError(t, testutil.TryReceive(ctx, t, patched))
			destroyErr := testutil.TryReceive(ctx, t, destroyed)
			var destroys int
			for _, build := range ft.builds(ctx, t, foundation) {
				if build.Action == database.FoundationBuildActionDestroy {
					destroys++
				}
			}
			if tc.wantDestroy == http.StatusCreated {
				require.NoError(t, destroyErr)
				require.Equal(t, 1, destroys)
			} else {
				sdkErr := requireStatus(t, destroyErr, tc.wantDestroy)
				require.Contains(t, sdkErr.Detail, "prevent_destroy_with_workspaces")
				require.Zero(t, destroys)
			}
			row, err := ft.db.GetFoundationByID(ctx, foundation.ID)
			require.NoError(t, err)
			require.Equal(t, !tc.protected, row.PreventDestroyWithWorkspaces)
		})
	}
}

// TestPatchFoundationAndBuildsAtOnce sends three edits, a Plan and an Apply
// of one foundation at the same moment, with nothing holding the row.
func TestPatchFoundationAndBuildsAtOnce(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	const rounds = 8
	type round struct {
		foundation database.Foundation
		errs       chan error
	}
	start := make(chan struct{})
	all := make([]round, rounds)
	for i := range all {
		foundation, _, normalPlan := ft.appliedFoundation(t)
		all[i] = round{foundation: foundation, errs: make(chan error, 5)}
		name := foundation.ID.String()
		for _, request := range []func() error{
			func() error {
				_, err := ft.planner.UpdateFoundation(ctx, ft.orgID, name, codersdk.UpdateFoundationRequest{Description: new("Edited.")})
				return err
			},
			func() error {
				_, err := ft.planner.UpdateFoundation(ctx, ft.orgID, name, codersdk.UpdateFoundationRequest{Icon: new("/emojis/1f310.png")})
				return err
			},
			func() error {
				_, err := ft.operator.UpdateFoundation(ctx, ft.orgID, name, codersdk.UpdateFoundationRequest{PreventDestroyWithWorkspaces: new(false)})
				return err
			},
			func() error {
				_, err := ft.planner.CreateFoundationPlan(ctx, ft.orgID, name, codersdk.CreateFoundationPlanRequest{})
				return err
			},
			func() error {
				_, err := ft.applier.CreateFoundationApply(ctx, ft.orgID, name, codersdk.CreateFoundationApplyRequest{PlanBuildID: normalPlan.ID})
				return err
			},
		} {
			go func() {
				<-start
				all[i].errs <- request()
			}()
		}
	}
	close(start)

	for _, round := range all {
		for range 5 {
			require.NoError(t, testutil.TryReceive(ctx, t, round.errs))
		}
		row, err := ft.db.GetFoundationByID(ctx, round.foundation.ID)
		require.NoError(t, err)
		require.Equal(t, "Edited.", row.Description)
		require.Equal(t, "/emojis/1f310.png", row.Icon)
		require.False(t, row.PreventDestroyWithWorkspaces)

		// Three seeded builds, the Plan and the Apply, numbered in a row.
		builds := ft.builds(ctx, t, round.foundation)
		require.Len(t, builds, 5)
		numbers := make([]int32, 0, len(builds))
		for _, build := range builds {
			numbers = append(numbers, build.BuildNumber)
			require.False(t, row.UpdatedAt.Before(build.CreatedAt), "updated_at of the foundation is before build %d", build.BuildNumber)
		}
		require.ElementsMatch(t, []int32{1, 2, 3, 4, 5}, numbers)
	}
}
