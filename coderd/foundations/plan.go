package foundations

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// MaxPlanDiffBytes is the most that a build stores of the diff of a Plan.
const MaxPlanDiffBytes = 1 << 20

// planDiffCut ends a stored diff that was cut.
const planDiffCut = "\n(The plan is longer than 1 MiB and is cut here.)\n"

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

// planActionDelete is Terraform's change action for a resource that a Plan
// destroys.
const planActionDelete = "delete"

// RemovesEveryResource reports whether the Plan leaves no resource: it lists
// at least one resource, and each resource it lists has delete as its only
// action. A resource that the Plan replaces is not removed, and neither is
// one that it leaves as it is.
func (s PlanSummary) RemovesEveryResource() bool {
	if len(s.ResourceChanges) == 0 {
		return false
	}
	for _, change := range s.ResourceChanges {
		if len(change.Actions) != 1 || change.Actions[0] != planActionDelete {
			return false
		}
	}
	return true
}

// EncodePlanSummary encodes a summary as a Plan stores it.
func EncodePlanSummary(summary PlanSummary) ([]byte, error) {
	raw, err := json.Marshal(summary)
	if err != nil {
		return nil, xerrors.Errorf("marshal plan summary: %w", err)
	}
	return raw, nil
}

// PlanSummaryFromProto converts the summary that a provisioner sent with the
// result of a Plan. Its texts are cleaned with CleanText.
func PlanSummaryFromProto(summary *sdkproto.FoundationPlanSummary) PlanSummary {
	converted := PlanSummary{
		ResourceChanges: make([]PlanResourceChange, 0, len(summary.GetResourceChanges())),
		OutputChanges:   make([]PlanOutputChange, 0, len(summary.GetOutputChanges())),
	}
	for _, change := range summary.GetResourceChanges() {
		converted.ResourceChanges = append(converted.ResourceChanges, PlanResourceChange{
			Address: CleanText(change.GetAddress()),
			Actions: cleanTexts(change.GetActions()),
		})
	}
	for _, change := range summary.GetOutputChanges() {
		converted.OutputChanges = append(converted.OutputChanges, PlanOutputChange{
			Name:         CleanText(change.GetName()),
			Actions:      cleanTexts(change.GetActions()),
			AfterUnknown: change.GetAfterUnknown(),
			Sensitive:    change.GetSensitive(),
		})
	}
	return converted
}

// CleanText returns a text that a provisioner sent with the result of a
// build as the build and its job store it: without NUL characters, and
// without bytes that are not valid UTF-8. PostgreSQL stores neither in a
// text or a jsonb column.
func CleanText(text string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), "")
}

// cleanTexts returns the texts, each cleaned with CleanText.
func cleanTexts(texts []string) []string {
	cleaned := make([]string, 0, len(texts))
	for _, text := range texts {
		cleaned = append(cleaned, CleanText(text))
	}
	return cleaned
}

// CleanPlanDiff returns the diff of a Plan as a build stores it: cleaned
// with CleanText, and no longer than MaxPlanDiffBytes. A longer diff is cut
// at a character boundary and ends in a line that says it was cut.
func CleanPlanDiff(diff string) string {
	diff = CleanText(diff)
	if len(diff) <= MaxPlanDiffBytes {
		return diff
	}
	end := MaxPlanDiffBytes - len(planDiffCut)
	for end > 0 && !utf8.RuneStart(diff[end]) {
		end--
	}
	return diff[:end] + planDiffCut
}

// ReviewPlan returns the refusal that a request to run the Plan would get
// now, or nil when the Plan can be run: as an Apply for a normal Plan, as a
// Destroy for a destroy Plan. planJob is the Plan's job, payload is what
// Summary.RunPayload returns for the Plan, and dependents are the
// foundation's dependent workspace counts by template.
//
// Nothing is locked, so the answer is for display: it can be out of date by
// the time such a request arrives. Locked.CheckRun decides then.
func (s Summary) ReviewPlan(foundation database.Foundation, plan database.FoundationBuild, planJob database.ProvisionerJob, payload JobPayload, dependents []database.GetFoundationDependentWorkspaceCountsByTemplateRow) error {
	action := database.FoundationBuildActionApply
	if plan.PlanMode.Valid && plan.PlanMode.FoundationPlanMode == database.FoundationPlanModeDestroy {
		action = database.FoundationBuildActionDestroy
	}
	if err := s.checkRun(plan, planJob, action); err != nil {
		return err
	}
	if err := CheckJobFits(payload); err != nil {
		return err
	}
	destroys, err := runDestroysEverything(plan, action)
	if err != nil {
		return err
	}
	if destroys && foundation.PreventDestroyWithWorkspaces && hasDependentWorkspaces(dependents) {
		return ErrDestroyProtected
	}
	return nil
}

// runDestroysEverything reports whether running the Plan as the given action
// leaves the foundation with no resource: a Destroy does, and so does an
// Apply of a Plan whose summary removes every resource. Destroy protection
// holds back a run that does. A Plan that stores no summary is not known
// to, and its Apply is not held back.
func runDestroysEverything(plan database.FoundationBuild, action database.FoundationBuildAction) (bool, error) {
	if action == database.FoundationBuildActionDestroy {
		return true, nil
	}
	if !plan.PlanSummary.Valid {
		return false, nil
	}
	summary, err := ParsePlanSummary(plan.PlanSummary.RawMessage)
	if err != nil {
		return false, xerrors.Errorf("plan build %s: %w", plan.ID, err)
	}
	return summary.RemovesEveryResource(), nil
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
// of the summary's foundation. It does not cover the size of the job or
// destroy protection.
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
