package foundations

import (
	"context"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
)

// jobOverheadBytes is what the job of a build holds beside the version's
// files, the state and the plan file, and what a stored payload holds beside
// its content.
const jobOverheadBytes = 64 << 10

// MaxJobPayloadBytes is the most that the version's files, the state and the
// plan file of a build hold together when the build's job fits in a message
// to a provisioner daemon.
const MaxJobPayloadBytes = drpcsdk.MaxProvisionerMessageSize - jobOverheadBytes

// JobPayload is the sizes in bytes of what the job of a build carries.
type JobPayload struct {
	VersionFilesBytes int64
	StateBytes        int64
	PlanFileBytes     int64
}

// Bytes is the size of the whole payload.
func (p JobPayload) Bytes() int64 {
	return p.VersionFilesBytes + p.StateBytes + p.PlanFileBytes
}

// CheckJobFits refuses, with a JobTooLargeError, a payload that is larger
// than MaxJobPayloadBytes.
func CheckJobFits(payload JobPayload) error {
	if payload.Bytes() > MaxJobPayloadBytes {
		return JobTooLargeError{Payload: payload}
	}
	return nil
}

// RunPayload returns the payload of the job of an Apply or a Destroy that
// runs the Plan now: the files of the Plan's version, the current state and
// the Plan's plan file, in the sizes they are stored with.
func (s Summary) RunPayload(ctx context.Context, db database.Store, plan database.FoundationBuild) (JobPayload, error) {
	return jobPayload(ctx, db, plan.FoundationVersionID, uuid.NullUUID{UUID: plan.ID, Valid: true}, s.StateBuildID)
}

// jobPayload reads the sizes of the files of the version, of the plan file
// of the Plan and of the state of the state build. A build that is not
// valid counts 0.
func jobPayload(ctx context.Context, db database.Store, versionID uuid.UUID, planBuildID, stateBuildID uuid.NullUUID) (JobPayload, error) {
	sizes, err := db.GetFoundationJobPayloadSizes(ctx, database.GetFoundationJobPayloadSizesParams{
		PlanBuildID:         planBuildID,
		StateBuildID:        stateBuildID,
		FoundationVersionID: versionID,
	})
	if err != nil {
		return JobPayload{}, xerrors.Errorf("get job payload sizes of version %s: %w", versionID, err)
	}
	return JobPayload{
		VersionFilesBytes: sizes.VersionFilesBytes,
		StateBytes:        sizes.StateBytes,
		PlanFileBytes:     sizes.PlanFileBytes,
	}, nil
}
