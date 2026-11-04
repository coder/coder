package foundation

import (
	"context"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
)

// Results of the coderd_foundation_builds_total metric.
const (
	BuildResultSuccess  = "success"
	BuildResultFailed   = "failed"
	BuildResultCanceled = "canceled"
	// BuildResultUnknown is an Apply or Destroy that stopped without
	// authoritative state, so the foundation needs reconciliation.
	BuildResultUnknown = "unknown"
)

// BuildRecorder counts finished foundation builds in the
// coderd_foundation_builds_total metric. Every path that completes a
// foundation build job (provisionerdserver, the job reaper, and canceling a
// pending build) records the build once, after its transaction commits.
type BuildRecorder interface {
	RecordFoundationBuild(action database.FoundationBuildAction, result string)
}

// BuildResult classifies a finished foundation build job for the
// coderd_foundation_builds_total metric. An unknown state disposition comes
// first, since the foundation then needs reconciliation whatever the job
// reported. A canceled job comes next, even though the daemon reports a
// canceled build as failed.
func BuildResult(canceled, failed bool, disposition database.NullFoundationStateDisposition) string {
	switch {
	case disposition.Valid && disposition.FoundationStateDisposition == database.FoundationStateDispositionUnknown:
		return BuildResultUnknown
	case canceled:
		return BuildResultCanceled
	case failed:
		return BuildResultFailed
	default:
		return BuildResultSuccess
	}
}

// FinishedBuild is a foundation build whose job was completed, as counted by
// the coderd_foundation_builds_total metric.
type FinishedBuild struct {
	Action database.FoundationBuildAction
	Result string
}

// LoadFinishedBuild classifies a foundation build whose job the caller
// completed, from the build's final state disposition. Call it in the
// transaction that completed the job, after the build's outcome is recorded,
// and record the result once the transaction commits.
func LoadFinishedBuild(ctx context.Context, db database.Store, buildID uuid.UUID, canceled, failed bool) (*FinishedBuild, error) {
	build, err := db.GetFoundationBuildByID(ctx, buildID)
	if err != nil {
		return nil, xerrors.Errorf("get foundation build: %w", err)
	}
	return &FinishedBuild{
		Action: build.Action,
		Result: BuildResult(canceled, failed, build.StateDisposition),
	}, nil
}

// Record counts the build with r. A nil build or recorder is a no-op.
func (b *FinishedBuild) Record(r BuildRecorder) {
	if b == nil || r == nil {
		return
	}
	r.RecordFoundationBuild(b.Action, b.Result)
}
