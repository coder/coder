package foundation

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
)

// ReleaseUnstartedBuild records that an Apply or Destroy ended before
// Terraform ran, so the foundation's state is unchanged, and releases the
// build fence if the build holds it. Plans hold nothing and are left alone.
// The foundation's status and pointers do not change.
func ReleaseUnstartedBuild(ctx context.Context, db database.Store, build database.FoundationBuild, now time.Time) error {
	if build.Action == database.FoundationBuildActionPlan {
		return nil
	}
	err := setStateDisposition(ctx, db, build, database.FoundationStateDispositionUnchanged, now)
	if err != nil {
		return err
	}
	_, err = db.ReleaseFoundationBuildFence(ctx, database.ReleaseFoundationBuildFenceParams{
		FoundationID: build.FoundationID,
		BuildID:      build.ID,
	})
	if err != nil {
		return xerrors.Errorf("release foundation build fence: %w", err)
	}
	return nil
}

// InterruptBuild records that an Apply or Destroy stopped without
// authoritative state, so nobody knows what Terraform changed. Any state it
// returned is kept on the build as a candidate that reconcile can offer. If
// the build holds the fence, the foundation needs reconciliation and keeps its
// state and outputs; otherwise the foundation is not touched. Plans change
// nothing and are left alone.
func InterruptBuild(ctx context.Context, db database.Store, build database.FoundationBuild, state []byte, now time.Time) error {
	if build.Action == database.FoundationBuildActionPlan {
		return nil
	}
	if len(state) > 0 {
		err := db.UpdateFoundationBuildProvisionerStateByID(ctx, database.UpdateFoundationBuildProvisionerStateByIDParams{
			ID:               build.ID,
			ProvisionerState: state,
			UpdatedAt:        now,
		})
		if err != nil {
			return xerrors.Errorf("store candidate state: %w", err)
		}
	}
	err := setStateDisposition(ctx, db, build, database.FoundationStateDispositionUnknown, now)
	if err != nil {
		return err
	}

	current, err := db.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		return xerrors.Errorf("get foundation: %w", err)
	}
	if !HoldsFence(current, build.ID) {
		return nil
	}
	_, err = db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		Status:           database.FoundationStatusNeedsReconciliation,
		StateBuildID:     current.StateBuildID,
		OutputSnapshotID: current.OutputSnapshotID,
		FoundationID:     current.ID,
		BuildID:          build.ID,
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return xerrors.Errorf("complete foundation build: %w", err)
	}
	return nil
}

// HoldsFence reports whether the build is the foundation's active build.
func HoldsFence(f database.Foundation, buildID uuid.UUID) bool {
	return f.ActiveBuildID.Valid && f.ActiveBuildID.UUID == buildID
}

func setStateDisposition(ctx context.Context, db database.Store, build database.FoundationBuild, disposition database.FoundationStateDisposition, now time.Time) error {
	err := db.UpdateFoundationBuildResultByID(ctx, database.UpdateFoundationBuildResultByIDParams{
		ID:          build.ID,
		PlanSummary: build.PlanSummary,
		StateDisposition: database.NullFoundationStateDisposition{
			FoundationStateDisposition: disposition,
			Valid:                      true,
		},
		UpdatedAt: now,
	})
	if err != nil {
		return xerrors.Errorf("update foundation build result: %w", err)
	}
	return nil
}
