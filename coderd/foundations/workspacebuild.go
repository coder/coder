package foundations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
)

// ErrFoundationRowChanged is returned by AppliedBuildForWorkspaceStart when
// the foundation's row changed after the snapshot of the repeatable read
// transaction that creates the workspace build.
var ErrFoundationRowChanged = xerrors.New("the foundation's row changed while the workspace build was created")

// AppliedBuildForWorkspaceStart locks the foundation's row in tx with a
// share lock, and then returns the foundation's applied build. A foundation
// that is deleted has none. tx is the transaction that creates the start, and
// the lock is held until it ends.
//
// At read committed the read sees what was committed while the lock was
// waited for. At repeatable read the lock fails when the row changed after
// the transaction's snapshot, and the error wraps ErrFoundationRowChanged.
func AppliedBuildForWorkspaceStart(ctx context.Context, tx database.Store, foundationID uuid.UUID) (uuid.NullUUID, error) {
	foundation, err := tx.GetFoundationByIDForShare(ctx, foundationID)
	if err != nil {
		if database.IsSerializedError(err) {
			return uuid.NullUUID{}, xerrors.Errorf("foundation %s: %w", foundationID, ErrFoundationRowChanged)
		}
		return uuid.NullUUID{}, xerrors.Errorf("lock foundation %s: %w", foundationID, err)
	}
	if foundation.Deleted {
		return uuid.NullUUID{}, nil
	}
	summary, err := SummaryByID(ctx, tx, foundationID)
	if err != nil {
		return uuid.NullUUID{}, err
	}
	return summary.AppliedBuildID, nil
}

// SetBackPins gives the workspace build of the job the foundation builds
// that its previous build pins, by the rules of
// UpdateWorkspaceBuildFoundationBuildsFromPreviousBuild. When every rule but
// the one of the state holds, it reads the states of the two builds and counts
// the state as unchanged when their managed resources are equal. A state that
// is no Terraform state file, or that the subject of ctx cannot read, counts
// as changed. It does nothing for a job that is not a workspace build's. It
// runs its statements on db and leaves the transaction to its caller.
func SetBackPins(ctx context.Context, db database.Store, jobID uuid.UUID) error {
	build, err := db.GetWorkspaceBuildByJobID(ctx, jobID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return xerrors.Errorf("get workspace build of job %s: %w", jobID, err)
	}
	if build.Transition != database.WorkspaceTransitionStart {
		return nil
	}
	arg := database.UpdateWorkspaceBuildFoundationBuildsFromPreviousBuildParams{
		WorkspaceBuildID:      build.ID,
		ManagedResourcesEqual: false,
	}
	result, err := db.UpdateWorkspaceBuildFoundationBuildsFromPreviousBuild(ctx, arg)
	if err != nil {
		return xerrors.Errorf("set back the foundation builds of workspace build %s: %w", build.ID, err)
	}
	if result.Removed > 0 || result.Written > 0 || !result.AllButStateHeld {
		return nil
	}
	equal, err := sameManagedResources(ctx, db, build)
	if err != nil {
		return err
	}
	if !equal {
		return nil
	}
	arg.ManagedResourcesEqual = true
	if _, err := db.UpdateWorkspaceBuildFoundationBuildsFromPreviousBuild(ctx, arg); err != nil {
		return xerrors.Errorf("set back the foundation builds of workspace build %s: %w", build.ID, err)
	}
	return nil
}

// sameManagedResources reads the states of the build and of its previous build
// and returns whether their managed resources are equal. A state that the
// subject of ctx cannot read counts as changed.
func sameManagedResources(ctx context.Context, db database.Store, build database.WorkspaceBuild) (bool, error) {
	previous, err := db.GetWorkspaceBuildByWorkspaceIDAndBuildNumber(ctx, database.GetWorkspaceBuildByWorkspaceIDAndBuildNumberParams{
		WorkspaceID: build.WorkspaceID,
		BuildNumber: build.BuildNumber - 1,
	})
	if err != nil {
		return false, xerrors.Errorf("get the previous build of workspace build %s: %w", build.ID, err)
	}
	states := make([][]byte, 0, 2)
	for _, id := range []uuid.UUID{build.ID, previous.ID} {
		row, err := db.GetWorkspaceBuildProvisionerStateByID(ctx, id)
		if err != nil {
			if dbauthz.IsNotAuthorizedError(err) {
				return false, nil
			}
			return false, xerrors.Errorf("get the state of workspace build %s: %w", id, err)
		}
		states = append(states, row.ProvisionerState)
	}
	return managedResourcesEqual(states[0], states[1]), nil
}
