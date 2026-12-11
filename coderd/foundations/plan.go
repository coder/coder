package foundations

import (
	"encoding/json"
	"time"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
)

// PlanSummary lists what a Plan changes, as a build stores it. It holds no
// values.
type PlanSummary struct {
	ResourceChanges []PlanResourceChange `json:"resource_changes"`
	OutputChanges   []PlanOutputChange   `json:"output_changes"`
}

// PlanResourceChange is a resource that a Plan changes.
type PlanResourceChange struct {
	// Address is the Terraform address of the resource.
	Address string `json:"address"`
	// Actions are Terraform's change actions, such as create or delete.
	Actions []string `json:"actions"`
}

// PlanOutputChange is an output that a Plan changes.
type PlanOutputChange struct {
	Name string `json:"name"`
	// Actions are Terraform's change actions, such as create or delete.
	Actions []string `json:"actions"`
	// AfterUnknown is true when the value is only known after the Apply.
	AfterUnknown bool `json:"after_unknown"`
	// Sensitive is true when the output is sensitive before or after the
	// change.
	Sensitive bool `json:"sensitive"`
}

// ParsePlanSummary decodes the summary a Plan stores.
func ParsePlanSummary(raw []byte) (PlanSummary, error) {
	var summary PlanSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return PlanSummary{}, xerrors.Errorf("unmarshal plan summary: %w", err)
	}
	return summary, nil
}

// ReviewPlan returns the refusal that a request to run the Plan would get
// now, or nil when the Plan can be run: as an Apply for a normal Plan, as a
// Destroy for a destroy Plan. planJob is the Plan's job, and dependents are
// the foundation's dependent workspace counts by template.
//
// Nothing is locked, so the answer is for display: it can be out of date by
// the time such a request arrives. Locked.CheckRun decides then.
func (s Summary) ReviewPlan(foundation database.Foundation, plan database.FoundationBuild, planJob database.ProvisionerJob, dependents []database.GetFoundationDependentWorkspaceCountsByTemplateRow) error {
	action := database.FoundationBuildActionApply
	if plan.PlanMode.Valid && plan.PlanMode.FoundationPlanMode == database.FoundationPlanModeDestroy {
		action = database.FoundationBuildActionDestroy
	}
	if err := s.checkRun(plan, planJob, action); err != nil {
		return err
	}
	if action == database.FoundationBuildActionDestroy && foundation.PreventDestroyWithWorkspaces && hasDependentWorkspaces(dependents) {
		return ErrDestroyProtected
	}
	return nil
}

// hasDependentWorkspaces reports whether one of the templates has workspaces
// that depend on the foundation. A template that is attached and has no
// workspace has none.
func hasDependentWorkspaces(templates []database.GetFoundationDependentWorkspaceCountsByTemplateRow) bool {
	for _, template := range templates {
		if template.DependentWorkspaces > 0 {
			return true
		}
	}
	return false
}

// checkRun returns the refusal for running the Plan as an Apply or a Destroy
// of the summary's foundation. It does not cover destroy protection.
func (s Summary) checkRun(plan database.FoundationBuild, planJob database.ProvisionerJob, action database.FoundationBuildAction) error {
	var mode database.FoundationPlanMode
	switch action {
	case database.FoundationBuildActionApply:
		mode = database.FoundationPlanModeNormal
	case database.FoundationBuildActionDestroy:
		mode = database.FoundationPlanModeDestroy
	default:
		return xerrors.Errorf("a %q build does not run a plan", action)
	}
	if planJob.ID != plan.JobID {
		return xerrors.Errorf("job %s is not the job of build %s", planJob.ID, plan.ID)
	}

	if plan.FoundationID != s.FoundationID ||
		plan.Action != database.FoundationBuildActionPlan ||
		planJob.JobStatus != database.ProvisionerJobStatusSucceeded {
		return ErrNotSucceededPlan
	}
	if !plan.PlanMode.Valid || plan.PlanMode.FoundationPlanMode != mode {
		return ErrPlanModeMismatch
	}
	if !plan.HasPlanFile {
		return ErrPlanFileMissing
	}
	if s.InProgress != nil {
		return BuildInProgressError{Build: *s.InProgress}
	}
	if s.StateNotStored() {
		return ErrStateNotStored
	}
	if s.planIsStale(plan, planJob.StartedAt.Time) {
		return ErrPlanStale
	}
	return nil
}

// planIsStale reports whether the foundation changed since the Plan started.
// It is only asked while no Apply or Destroy is in progress.
func (s Summary) planIsStale(plan database.FoundationBuild, planStartedAt time.Time) bool {
	// The state build is not the one the Plan read.
	if plan.InputStateBuildID != s.StateBuildID {
		return true
	}
	if s.Finished == nil {
		return false
	}
	// An Apply or a Destroy was created after the Plan and ran. No clock is
	// read for it, so a Plan that waited for a provisioner until such a
	// build finished is stale too, although it read that build's state.
	if s.Finished.Number > plan.BuildNumber {
		return true
	}
	// An Apply or a Destroy was created before the Plan and was still
	// running when the Plan started. The two times can come from the clocks
	// of different coderd replicas.
	return !s.Finished.CompletedAt.Before(planStartedAt)
}
