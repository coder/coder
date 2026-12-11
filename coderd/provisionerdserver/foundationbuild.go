package provisionerdserver

import (
	"context"
	"encoding/json"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// acquireFoundationBuild returns the foundation build of the job as a
// provisioner daemon is handed it. The pick-up runs under the lock on the
// foundation's row: it reads the state and the plan file and records the
// build whose state was read. An error that foundations.PickUpRefusal knows
// is a build that is not handed out. The error is errFoundationBuildEnded
// for a build whose job is completed.
func (s *server) acquireFoundationBuild(ctx context.Context, job database.ProvisionerJob) (*proto.AcquiredJob_FoundationBuild, error) {
	var input FoundationBuildJob
	if err := json.Unmarshal(job.Input, &input); err != nil {
		return nil, xerrors.Errorf("unmarshal job input %q: %w", job.Input, err)
	}
	build, err := s.Database.GetFoundationBuildByID(ctx, input.FoundationBuildID)
	if err != nil {
		return nil, xerrors.Errorf("get foundation build: %w", err)
	}
	if build.JobID != job.ID {
		return nil, xerrors.Errorf("job %s is not the job of foundation build %s", job.ID, build.ID)
	}
	action, err := convertFoundationBuildAction(build.Action)
	if err != nil {
		return nil, err
	}
	foundation, err := s.Database.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		return nil, xerrors.Errorf("get foundation: %w", err)
	}
	if foundation.Deleted {
		return nil, foundations.ErrFoundationDeleted
	}

	var (
		pickUp foundations.PickUp
		// lockHeld is true once the foundation's row is locked.
		lockHeld bool
	)
	err = foundations.WithLock(ctx, s.Database, s.Authorizer, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
		lockHeld = true
		var err error
		pickUp, err = locked.PickUp(ctx, build, s.timeNow())
		return err
	})
	if err != nil {
		if !lockHeld && isFoundationGone(err) {
			return nil, foundations.ErrFoundationDeleted
		}
		return nil, err
	}
	if pickUp.Ended {
		return nil, errFoundationBuildEnded
	}

	metadata := &sdkproto.Metadata{
		CoderUrl:       s.AccessURL.String(),
		FoundationId:   foundation.ID.String(),
		FoundationName: foundation.Name,
	}
	destroyPlan := build.PlanMode.Valid && build.PlanMode.FoundationPlanMode == database.FoundationPlanModeDestroy
	if destroyPlan || build.Action == database.FoundationBuildActionDestroy {
		metadata.WorkspaceTransition = sdkproto.WorkspaceTransition_DESTROY
	}
	planModuleFilesID := ""
	if pickUp.PlanModuleFilesID.Valid {
		planModuleFilesID = pickUp.PlanModuleFilesID.UUID.String()
	}
	return &proto.AcquiredJob_FoundationBuild{
		FoundationBuildId: build.ID.String(),
		Action:            action,
		State:             pickUp.State,
		Metadata:          metadata,
		PlanFile:          pickUp.PlanFile,
		PlanModuleFilesId: planModuleFilesID,
	}, nil
}

func convertFoundationBuildAction(action database.FoundationBuildAction) (proto.FoundationBuildAction, error) {
	switch action {
	case database.FoundationBuildActionPlan:
		return proto.FoundationBuildAction_FOUNDATION_PLAN, nil
	case database.FoundationBuildActionApply:
		return proto.FoundationBuildAction_FOUNDATION_APPLY, nil
	case database.FoundationBuildActionDestroy:
		return proto.FoundationBuildAction_FOUNDATION_DESTROY, nil
	default:
		return 0, xerrors.Errorf("unknown foundation build action %q", action)
	}
}
