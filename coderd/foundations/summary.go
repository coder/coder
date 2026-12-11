// Package foundations holds the rules that are derived from a foundation's
// builds: its status, the build whose outputs workspaces get, the build that
// holds its state, and whether an Apply, a Destroy, a state push or a switch
// of a template may go ahead.
package foundations

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
)

// JobErrorCodeTerraformKilled is the error code of the job of a build whose
// Terraform was killed.
const JobErrorCodeTerraformKilled = string(codersdk.TerraformKilled)

// Summary is what a foundation's versions and builds say about it at the
// moment they were read. None of it is stored on the foundation.
type Summary struct {
	FoundationID uuid.UUID
	// LatestVersionID is the version with the highest number.
	LatestVersionID uuid.NullUUID
	// AppliedBuildID is the Apply whose outputs new workspace builds get:
	// the newest successful Apply, unless a later Destroy has not finished
	// or was picked up by a provisioner.
	AppliedBuildID uuid.NullUUID
	// StateBuildID is the build that holds the current state: the newest
	// build that holds state. StateBuildNumber is its build number.
	StateBuildID     uuid.NullUUID
	StateBuildNumber int32
	// InProgress is the Apply or Destroy that has not finished. It is nil
	// when there is none.
	InProgress *InProgressBuild
	// Finished is the newest Apply or Destroy that finished after a
	// provisioner picked it up. It is nil when there is none.
	Finished *FinishedBuild
}

// InProgressBuild is an Apply or a Destroy whose job has not completed.
type InProgressBuild struct {
	ID     uuid.UUID
	Number int32
	Action database.FoundationBuildAction
	// PickedUp is true once a provisioner took the build's job.
	PickedUp bool
	// LastHeartbeatAt is when the provisioner last updated the build's job.
	// It is zero until the job is picked up.
	LastHeartbeatAt time.Time
}

// FinishedBuild is an Apply or a Destroy whose job completed after a
// provisioner picked it up.
type FinishedBuild struct {
	ID          uuid.UUID
	Number      int32
	Action      database.FoundationBuildAction
	JobStatus   database.ProvisionerJobStatus
	CompletedAt time.Time
	// HasState is true when the build holds state.
	HasState bool
	// TerraformKilled is true when the build's Terraform was killed.
	TerraformKilled bool
}

// Status is the outcome of the newest Apply or Destroy that finished after a
// provisioner picked it up. One that was canceled counts as failed.
func (s Summary) Status() codersdk.FoundationStatus {
	switch {
	case s.Finished == nil:
		return codersdk.FoundationStatusNeverApplied
	case s.Finished.JobStatus != database.ProvisionerJobStatusSucceeded:
		return codersdk.FoundationStatusFailed
	case s.Finished.Action == database.FoundationBuildActionDestroy:
		return codersdk.FoundationStatusDestroyed
	default:
		return codersdk.FoundationStatusApplied
	}
}

// StateMayBeIncomplete is true when the current state may lack resources that
// Terraform created: the newest Apply or Destroy that finished holds no
// state, or had its Terraform killed, and no later build holds state.
func (s Summary) StateMayBeIncomplete() bool {
	if s.Finished == nil {
		return false
	}
	if s.StateBuildID.Valid && s.StateBuildNumber > s.Finished.Number {
		return false
	}
	return !s.Finished.HasState || s.Finished.TerraformKilled
}

// StateNotStored is true when the newest Apply or Destroy that finished
// succeeded and holds no state, and no later build holds state. A build that
// carries a pushed state ends it.
func (s Summary) StateNotStored() bool {
	if s.Finished == nil || s.Finished.HasState || s.Finished.JobStatus != database.ProvisionerJobStatusSucceeded {
		return false
	}
	return !s.StateBuildID.Valid || s.StateBuildNumber < s.Finished.Number
}

// Summaries returns the summary of each of the given foundations, by
// foundation ID. A foundation that does not exist, or that the caller cannot
// read, has no entry.
func Summaries(ctx context.Context, db database.Store, foundationIDs []uuid.UUID) (map[uuid.UUID]Summary, error) {
	rows, err := db.GetFoundationSummariesByIDs(ctx, foundationIDs)
	if err != nil {
		return nil, xerrors.Errorf("get foundation summaries: %w", err)
	}
	summaries := make(map[uuid.UUID]Summary, len(rows))
	for _, row := range rows {
		summary, err := summaryFromRow(row)
		if err != nil {
			return nil, xerrors.Errorf("read summary of foundation %s: %w", row.FoundationID, err)
		}
		summaries[row.FoundationID] = summary
	}
	return summaries, nil
}

// SummaryByID returns the summary of one foundation. The error is
// sql.ErrNoRows when the foundation does not exist or the caller cannot read
// it.
func SummaryByID(ctx context.Context, db database.Store, foundationID uuid.UUID) (Summary, error) {
	summaries, err := Summaries(ctx, db, []uuid.UUID{foundationID})
	if err != nil {
		return Summary{}, err
	}
	summary, ok := summaries[foundationID]
	if !ok {
		return Summary{}, xerrors.Errorf("get summary of foundation %s: %w", foundationID, sql.ErrNoRows)
	}
	return summary, nil
}

func summaryFromRow(row database.GetFoundationSummariesByIDsRow) (Summary, error) {
	summary := Summary{
		FoundationID:     row.FoundationID,
		LatestVersionID:  row.LatestVersionID,
		AppliedBuildID:   row.AppliedBuildID,
		StateBuildID:     row.StateBuildID,
		StateBuildNumber: row.StateBuildNumber.Int32,
	}
	if row.UnfinishedBuildID.Valid {
		if !isApplyOrDestroy(row.UnfinishedBuildAction) {
			return Summary{}, xerrors.Errorf("unfinished build %s has the action %q", row.UnfinishedBuildID.UUID, row.UnfinishedBuildAction.FoundationBuildAction)
		}
		inProgress := &InProgressBuild{
			ID:       row.UnfinishedBuildID.UUID,
			Number:   row.UnfinishedBuildNumber.Int32,
			Action:   row.UnfinishedBuildAction.FoundationBuildAction,
			PickedUp: row.UnfinishedJobWorkerID.Valid,
		}
		if inProgress.PickedUp {
			inProgress.LastHeartbeatAt = row.UnfinishedJobUpdatedAt.Time
		}
		summary.InProgress = inProgress
	}
	if row.FinishedBuildID.Valid {
		if !isApplyOrDestroy(row.FinishedBuildAction) {
			return Summary{}, xerrors.Errorf("finished build %s has the action %q", row.FinishedBuildID.UUID, row.FinishedBuildAction.FoundationBuildAction)
		}
		if !row.FinishedJobStatus.Valid || !row.FinishedJobCompletedAt.Valid {
			return Summary{}, xerrors.Errorf("finished build %s has a job that has not completed", row.FinishedBuildID.UUID)
		}
		summary.Finished = &FinishedBuild{
			ID:              row.FinishedBuildID.UUID,
			Number:          row.FinishedBuildNumber.Int32,
			Action:          row.FinishedBuildAction.FoundationBuildAction,
			JobStatus:       row.FinishedJobStatus.ProvisionerJobStatus,
			CompletedAt:     row.FinishedJobCompletedAt.Time,
			HasState:        row.FinishedBuildHasState,
			TerraformKilled: row.FinishedJobErrorCode.String == JobErrorCodeTerraformKilled,
		}
	}
	return summary, nil
}

func isApplyOrDestroy(action database.NullFoundationBuildAction) bool {
	if !action.Valid {
		return false
	}
	return action.FoundationBuildAction == database.FoundationBuildActionApply ||
		action.FoundationBuildAction == database.FoundationBuildActionDestroy
}
