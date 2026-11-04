package foundation_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/testutil"
)

func TestBuildLifecycle(t *testing.T) {
	t.Parallel()

	// fenced returns a foundation whose last Apply succeeded and a build of
	// action that holds its fence.
	fenced := func(ctx context.Context, t *testing.T, db database.Store, action database.FoundationBuildAction) (database.Foundation, database.FoundationBuild) {
		t.Helper()
		f := dbgen.Foundation(t, db, database.Foundation{})
		previous := dbgen.FoundationBuild(t, db, database.FoundationBuild{FoundationID: f.ID, Action: database.FoundationBuildActionApply})
		snapshot := dbgen.FoundationOutputSnapshot(t, db, database.FoundationOutputSnapshot{FoundationID: f.ID, BuildID: previous.ID})
		_, err := db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{FoundationID: f.ID, BuildID: previous.ID})
		require.NoError(t, err)
		_, err = db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
			Status:           database.FoundationStatusApplied,
			StateBuildID:     uuid.NullUUID{UUID: previous.ID, Valid: true},
			OutputSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
			FoundationID:     f.ID,
			BuildID:          previous.ID,
		})
		require.NoError(t, err)
		build := dbgen.FoundationBuild(t, db, database.FoundationBuild{FoundationID: f.ID, Action: action})
		f, err = db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{FoundationID: f.ID, BuildID: build.ID})
		require.NoError(t, err)
		return f, build
	}

	t.Run("ReleaseUnstartedBuild", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		before, build := fenced(ctx, t, db, database.FoundationBuildActionDestroy)

		require.NoError(t, foundation.ReleaseUnstartedBuild(ctx, db, build, dbtime.Now()))

		after, err := db.GetFoundationByID(ctx, before.ID)
		require.NoError(t, err)
		require.False(t, after.ActiveBuildID.Valid)
		require.Equal(t, before.Status, after.Status)
		require.Equal(t, before.StateBuildID, after.StateBuildID)
		require.Equal(t, before.OutputSnapshotID, after.OutputSnapshotID)
		got, err := db.GetFoundationBuildByID(ctx, build.ID)
		require.NoError(t, err)
		require.Equal(t, database.FoundationStateDispositionUnchanged, got.StateDisposition.FoundationStateDisposition)
	})

	t.Run("InterruptBuild", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		before, build := fenced(ctx, t, db, database.FoundationBuildActionApply)
		partial := []byte(`{"version":4,"lineage":"partial"}`)

		require.NoError(t, foundation.InterruptBuild(ctx, db, build, partial, dbtime.Now()))

		after, err := db.GetFoundationByID(ctx, before.ID)
		require.NoError(t, err)
		require.False(t, after.ActiveBuildID.Valid)
		require.Equal(t, database.FoundationStatusNeedsReconciliation, after.Status)
		require.Equal(t, before.StateBuildID, after.StateBuildID)
		require.Equal(t, before.OutputSnapshotID, after.OutputSnapshotID)
		got, err := db.GetFoundationBuildByID(ctx, build.ID)
		require.NoError(t, err)
		require.Equal(t, database.FoundationStateDispositionUnknown, got.StateDisposition.FoundationStateDisposition)
		state, err := db.GetFoundationBuildProvisionerStateByID(ctx, build.ID)
		require.NoError(t, err)
		require.Equal(t, partial, state.ProvisionerState)
	})

	t.Run("PlansAreLeftAlone", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		plan := dbgen.FoundationBuild(t, db, database.FoundationBuild{})

		require.NoError(t, foundation.ReleaseUnstartedBuild(ctx, db, plan, dbtime.Now()))
		require.NoError(t, foundation.InterruptBuild(ctx, db, plan, []byte("state"), dbtime.Now()))

		got, err := db.GetFoundationBuildByID(ctx, plan.ID)
		require.NoError(t, err)
		require.False(t, got.StateDisposition.Valid)
		f, err := db.GetFoundationByID(ctx, plan.FoundationID)
		require.NoError(t, err)
		require.Equal(t, database.FoundationStatusNeverApplied, f.Status)
	})
}
