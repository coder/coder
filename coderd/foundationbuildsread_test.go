package coderd_test

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"

	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// buildReadHooks are run once each by a store of runsBuildReadHooks.
type buildReadHooks struct {
	// beforeSnapshot runs before a read-only transaction at repeatable read
	// begins.
	beforeSnapshot atomic.Pointer[func()]
	// atJobsRead runs before jobs are read with their places in the queue,
	// in and out of a transaction.
	atJobsRead atomic.Pointer[func()]
}

// runsBuildReadHooks is a store that runs hooks at the reads of the routes
// that answer with builds.
type runsBuildReadHooks struct {
	database.Store
	hooks *buildReadHooks
}

func (s runsBuildReadHooks) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	if opts != nil && opts.ReadOnly && opts.Isolation == sql.LevelRepeatableRead {
		if hook := s.hooks.beforeSnapshot.Swap(nil); hook != nil {
			(*hook)()
		}
	}
	return s.Store.InTx(func(tx database.Store) error {
		return fn(runsBuildReadHooks{Store: tx, hooks: s.hooks})
	}, opts)
}

func (s runsBuildReadHooks) GetProvisionerJobsByIDsWithQueuePosition(ctx context.Context, arg database.GetProvisionerJobsByIDsWithQueuePositionParams) ([]database.GetProvisionerJobsByIDsWithQueuePositionRow, error) {
	if hook := s.hooks.atJobsRead.Swap(nil); hook != nil {
		(*hook)()
	}
	return s.Store.GetProvisionerJobsByIDsWithQueuePosition(ctx, arg)
}

// The result of a Plan is stored while a route that answers with the Plan
// reads. The route answers with the Plan and its job as of one moment: a job
// that is not completed, with no diff, or the completed job with the result's
// summary.
func TestFoundationBuild_ResultStoredDuringTheRead(t *testing.T) {
	t.Parallel()

	summary, err := foundations.EncodePlanSummary(foundations.PlanSummary{
		ResourceChanges: []foundations.PlanResourceChange{{Address: "null_resource.a", Actions: []string{"create"}}},
		OutputChanges:   nil,
	})
	require.NoError(t, err)

	readBuild := func(ctx context.Context, ft *foundationsTest, foundation database.Foundation, plan database.FoundationBuild) (codersdk.FoundationBuild, error) {
		return ft.reader.FoundationBuild(ctx, ft.orgID, foundation.Name, plan.ID.String())
	}
	readBuilds := func(ctx context.Context, ft *foundationsTest, foundation database.Foundation, _ database.FoundationBuild) (codersdk.FoundationBuild, error) {
		builds, err := ft.reader.FoundationBuilds(ctx, ft.orgID, foundation.Name, codersdk.Pagination{})
		if err != nil {
			return codersdk.FoundationBuild{}, err
		}
		if len(builds) != 1 {
			return codersdk.FoundationBuild{}, xerrors.Errorf("got %d builds", len(builds))
		}
		return builds[0], nil
	}
	beforeSnapshot := func(hooks *buildReadHooks) *atomic.Pointer[func()] { return &hooks.beforeSnapshot }
	atJobsRead := func(hooks *buildReadHooks) *atomic.Pointer[func()] { return &hooks.atJobsRead }
	for _, tc := range []struct {
		name string
		// read returns the Plan as a route answers it.
		read func(ctx context.Context, ft *foundationsTest, foundation database.Foundation, plan database.FoundationBuild) (codersdk.FoundationBuild, error)
		// review is true when the route answers with a succeeded Plan's
		// review.
		review bool
		// when returns the hook that stores the result, and stored is true
		// when the route then answers with the result.
		when   func(hooks *buildReadHooks) *atomic.Pointer[func()]
		stored bool
	}{
		// The route read the Plan to find it, and has not read it again.
		{name: "BuildBeforeItIsReadAgain", read: readBuild, review: true, when: beforeSnapshot, stored: true},
		{name: "BuildBeforeItsJobIsRead", read: readBuild, review: true, when: atJobsRead, stored: false},
		{name: "BuildsBeforeTheirJobsAreRead", read: readBuilds, review: false, when: atJobsRead, stored: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hooks := &buildReadHooks{}
			ft := newFoundationsTestWithStore(t, func(store database.Store) database.Store {
				return runsBuildReadHooks{Store: store, hooks: hooks}
			})
			when := tc.when(hooks)
			ctx := testutil.Context(t, testutil.WaitLong)

			foundation := ft.foundation(t)
			plan := ft.build(t, ft.version(t, foundation), database.FoundationBuildTable{}, runningFoundationJob(0))
			storeResult := func() {
				err := ft.db.InTx(func(tx database.Store) error {
					now := dbtime.Now()
					rows, err := tx.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
						PlanFile:    []byte("plan file"),
						PlanSummary: pqtype.NullRawMessage{RawMessage: summary, Valid: true},
						PlanDiff:    sql.NullString{String: "the diff", Valid: true},
						UpdatedAt:   now,
						ID:          plan.ID,
					})
					if err != nil {
						return err
					}
					if rows != 1 {
						return xerrors.Errorf("%d rows changed", rows)
					}
					return tx.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
						ID:          plan.JobID,
						UpdatedAt:   now,
						CompletedAt: sql.NullTime{Time: now, Valid: true},
					})
				}, nil)
				assert.NoError(t, err)
			}
			when.Store(&storeResult)

			got, err := tc.read(ctx, ft, foundation, plan)
			require.NoError(t, err)
			require.Nil(t, when.Load(), "the result was stored while the route read")
			if !tc.stored {
				require.Nil(t, got.Job.CompletedAt)
				require.Nil(t, got.PlanSummary)
				require.Empty(t, got.PlanDiff)
				require.Nil(t, got.PlanReview)

				got, err = tc.read(ctx, ft, foundation, plan)
				require.NoError(t, err)
			}
			require.Equal(t, codersdk.ProvisionerJobSucceeded, got.Job.Status)
			require.NotNil(t, got.PlanSummary)
			require.Len(t, got.PlanSummary.ResourceChanges, 1)
			require.Equal(t, tc.review, got.PlanReview != nil)
		})
	}
}
