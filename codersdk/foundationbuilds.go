package codersdk

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"
)

// FoundationBuildAction is what a foundation build runs.
type FoundationBuildAction string

const (
	FoundationBuildActionPlan    FoundationBuildAction = "plan"
	FoundationBuildActionApply   FoundationBuildAction = "apply"
	FoundationBuildActionDestroy FoundationBuildAction = "destroy"
)

// FoundationPlanMode is what a Plan prepares: an Apply for normal, a Destroy
// for destroy.
type FoundationPlanMode string

const (
	FoundationPlanModeNormal  FoundationPlanMode = "normal"
	FoundationPlanModeDestroy FoundationPlanMode = "destroy"
)

// FoundationBuild is a Plan, an Apply or a Destroy of one version of a
// foundation.
type FoundationBuild struct {
	ID                    uuid.UUID             `json:"id" format:"uuid"`
	FoundationID          uuid.UUID             `json:"foundation_id" format:"uuid"`
	FoundationVersionID   uuid.UUID             `json:"foundation_version_id" format:"uuid"`
	FoundationVersionName string                `json:"foundation_version_name"`
	BuildNumber           int32                 `json:"build_number"`
	Action                FoundationBuildAction `json:"action"`
	// PlanMode is only set on a Plan.
	PlanMode      FoundationPlanMode `json:"plan_mode,omitempty"`
	InitiatorID   uuid.UUID          `json:"initiator_id" format:"uuid"`
	InitiatorName string             `json:"initiator_name"`
	Job           ProvisionerJob     `json:"job"`
	// PlanBuildID is the Plan that an Apply or a Destroy runs.
	PlanBuildID *uuid.UUID `json:"plan_build_id,omitempty" format:"uuid"`
	// InputStateBuildID is the build that held the current state when this
	// build started.
	InputStateBuildID *uuid.UUID `json:"input_state_build_id,omitempty" format:"uuid"`
	// HasState is true when the build holds state. A Plan only holds state
	// when a state push created it.
	HasState  bool      `json:"has_state"`
	CreatedAt time.Time `json:"created_at" format:"date-time"`
	UpdatedAt time.Time `json:"updated_at" format:"date-time"`
	// LastHeartbeatAt is when a provisioner last updated the build's job.
	LastHeartbeatAt *time.Time `json:"last_heartbeat_at,omitempty" format:"date-time"`

	// PlanSummary is set on a Plan that stored one: a Plan that succeeded, or
	// one that failed after Terraform wrote its plan.
	PlanSummary *FoundationPlanSummary `json:"plan_summary,omitempty"`

	// PlanDiff, PlanReview and Outputs are only set when a single build is
	// fetched. PlanDiff is Terraform's rendering of a Plan. PlanReview is
	// set on a Plan that succeeded, and Outputs on an Apply that succeeded.
	PlanDiff   string                `json:"plan_diff,omitempty"`
	PlanReview *FoundationPlanReview `json:"plan_review,omitempty"`
	Outputs    []FoundationOutput    `json:"outputs,omitempty"`
}

// FoundationPlanSummary lists what a Plan changes, without any values.
type FoundationPlanSummary struct {
	ResourceChanges []FoundationResourceChange `json:"resource_changes"`
	OutputChanges   []FoundationOutputChange   `json:"output_changes"`
}

// FoundationResourceChange is a resource that a Plan changes.
type FoundationResourceChange struct {
	// Address is the Terraform address of the resource.
	Address string `json:"address"`
	// Actions are Terraform's change actions, such as create or delete.
	Actions []string `json:"actions"`
}

// FoundationOutputChange is an output that a Plan changes.
type FoundationOutputChange struct {
	Name string `json:"name"`
	// Actions are Terraform's change actions, such as create or delete.
	Actions []string `json:"actions"`
	// AfterUnknown is true when the value is only known after the Apply.
	AfterUnknown bool `json:"after_unknown"`
	// Sensitive is true when the output is sensitive before or after the
	// change.
	Sensitive bool `json:"sensitive"`
}

// FoundationPlanReview is whether a Plan can be run, and the templates whose
// workspaces running it may affect. It is computed when the Plan is fetched.
type FoundationPlanReview struct {
	CanApply bool `json:"can_apply"`
	// BlockedReason is only set when CanApply is false.
	BlockedReason FoundationPlanBlockedReason `json:"blocked_reason,omitempty"`
	Templates     []FoundationTemplate        `json:"templates"`
}

// FoundationPlanBlockedReason is why a Plan cannot be run.
type FoundationPlanBlockedReason string

const (
	// FoundationPlanBlockedReasonStale means a new Plan is needed: the state
	// changed, or an Apply or a Destroy ran, after the Plan started, or the
	// Plan's plan file is no longer stored.
	FoundationPlanBlockedReasonStale FoundationPlanBlockedReason = "stale"
	// FoundationPlanBlockedReasonBuildInProgress means an Apply or a Destroy
	// has not finished.
	FoundationPlanBlockedReasonBuildInProgress FoundationPlanBlockedReason = "build_in_progress"
	// FoundationPlanBlockedReasonDestroyProtection means the Plan is a
	// destroy Plan or removes every resource, workspaces depend on the
	// foundation, and PreventDestroyWithWorkspaces is on.
	FoundationPlanBlockedReasonDestroyProtection FoundationPlanBlockedReason = "destroy_protection"
	// FoundationPlanBlockedReasonTooLarge means the version's files, the
	// state and the plan file together are too large to hand to a
	// provisioner.
	FoundationPlanBlockedReasonTooLarge FoundationPlanBlockedReason = "too_large"
)

// CreateFoundationPlanRequest starts a Plan of a foundation.
type CreateFoundationPlanRequest struct {
	// VersionID defaults to the latest version for a normal Plan, and to the
	// version of the build that holds the current state for a destroy Plan.
	VersionID *uuid.UUID `json:"version_id,omitempty" format:"uuid"`
	// PlanMode defaults to normal.
	PlanMode FoundationPlanMode `json:"plan_mode,omitempty" validate:"omitempty,oneof=normal destroy"`
}

// CreateFoundationApplyRequest starts an Apply that runs a Plan.
type CreateFoundationApplyRequest struct {
	// PlanBuildID is a normal Plan that succeeded and is not stale.
	PlanBuildID uuid.UUID `json:"plan_build_id" format:"uuid" validate:"required"`
}

// CreateFoundationDestroyRequest starts a Destroy that runs a destroy Plan.
type CreateFoundationDestroyRequest struct {
	// PlanBuildID is a destroy Plan that succeeded and is not stale.
	PlanBuildID uuid.UUID `json:"plan_build_id" format:"uuid" validate:"required"`
}

// SetFoundationStateRequest replaces the state of a foundation.
type SetFoundationStateRequest struct {
	// State is the Terraform state file. JSON carries it as a base64 string.
	// The route checks its size. The field has no validation tag for it.
	State []byte `json:"state" swaggertype:"string" format:"byte" validate:"required"`
	// ExpectedStateBuildID is the build the caller takes to hold the current
	// state. It is unset when the foundation has no state.
	ExpectedStateBuildID *uuid.UUID `json:"expected_state_build_id,omitempty" format:"uuid"`
	// Force skips the comparison of the pushed state's lineage and serial
	// with the current state's.
	Force bool `json:"force,omitempty"`
	// VersionID is the version the Plan that carries the state runs. It
	// defaults to the version of the build whose state is replaced, and is
	// required when the foundation has no state.
	VersionID *uuid.UUID `json:"version_id,omitempty" format:"uuid"`
}

// CreateFoundationPlan starts a Plan of a foundation, which is named by its
// name or ID.
func (c *ExperimentalClient) CreateFoundationPlan(ctx context.Context, organizationID uuid.UUID, foundation string, req CreateFoundationPlanRequest) (FoundationBuild, error) {
	return requestJSON[FoundationBuild](ctx, c.Client, http.MethodPost, foundationPath(organizationID, foundation, "plan"), http.StatusCreated, req)
}

// CreateFoundationApply starts an Apply that runs a Plan of a foundation,
// which is named by its name or ID.
func (c *ExperimentalClient) CreateFoundationApply(ctx context.Context, organizationID uuid.UUID, foundation string, req CreateFoundationApplyRequest) (FoundationBuild, error) {
	return requestJSON[FoundationBuild](ctx, c.Client, http.MethodPost, foundationPath(organizationID, foundation, "apply"), http.StatusCreated, req)
}

// CreateFoundationDestroy starts a Destroy that runs a destroy Plan of a
// foundation, which is named by its name or ID.
func (c *ExperimentalClient) CreateFoundationDestroy(ctx context.Context, organizationID uuid.UUID, foundation string, req CreateFoundationDestroyRequest) (FoundationBuild, error) {
	return requestJSON[FoundationBuild](ctx, c.Client, http.MethodPost, foundationPath(organizationID, foundation, "destroy"), http.StatusCreated, req)
}

// FoundationBuilds lists the builds of a foundation, which is named by its
// name or ID, newest first.
func (c *ExperimentalClient) FoundationBuilds(ctx context.Context, organizationID uuid.UUID, foundation string, pagination Pagination) ([]FoundationBuild, error) {
	return requestJSON[[]FoundationBuild](ctx, c.Client, http.MethodGet, foundationPath(organizationID, foundation, "builds"), http.StatusOK, nil, pagination.asRequestOption())
}

// FoundationBuild returns a build of a foundation, which is named by its name
// or ID. The build is named by its build number or ID.
func (c *ExperimentalClient) FoundationBuild(ctx context.Context, organizationID uuid.UUID, foundation string, build string) (FoundationBuild, error) {
	return requestJSON[FoundationBuild](ctx, c.Client, http.MethodGet, foundationPath(organizationID, foundation, "builds", build), http.StatusOK, nil)
}

// FoundationBuildLogsAfter streams the logs of a build of a foundation until
// the build has finished. It leaves out the logs up to the one with the ID
// after. The foundation is named by its name or ID, and the build by its
// build number or ID.
func (c *ExperimentalClient) FoundationBuildLogsAfter(ctx context.Context, organizationID uuid.UUID, foundation string, build string, after int64) (<-chan ProvisionerJobLog, io.Closer, error) {
	return c.provisionerJobLogsAfter(ctx, foundationPath(organizationID, foundation, "builds", build, "logs"), after)
}

// CancelFoundationBuildOptions are the query parameters of a cancel of a
// foundation build.
type CancelFoundationBuildOptions struct {
	// Force ends the build at once, whether or not a provisioner holds it.
	Force bool `json:"force,omitempty"`
}

// CancelFoundationBuild cancels a build of a foundation, which is named by
// its name or ID. The build is named by its build number or ID. The response
// says what the cancel did.
func (c *ExperimentalClient) CancelFoundationBuild(ctx context.Context, organizationID uuid.UUID, foundation string, build string, opts CancelFoundationBuildOptions) (Response, error) {
	var reqOpts []RequestOption
	if opts.Force {
		reqOpts = append(reqOpts, WithQueryParam("force", "true"))
	}
	return requestJSON[Response](ctx, c.Client, http.MethodPatch, foundationPath(organizationID, foundation, "builds", build, "cancel"), http.StatusOK, nil, reqOpts...)
}

// FoundationStateBuildIDHeader is a header of the responses that carry a
// Terraform state file. It holds the ID of the build that holds the state.
const FoundationStateBuildIDHeader = "Coder-Foundation-State-Build-Id"

// FoundationBuildState returns the Terraform state file that a build of a
// foundation holds. The foundation is named by its name or ID, and the build
// by its build number or ID.
func (c *ExperimentalClient) FoundationBuildState(ctx context.Context, organizationID uuid.UUID, foundation string, build string) ([]byte, error) {
	state, _, err := c.foundationStateFile(ctx, foundationPath(organizationID, foundation, "builds", build, "state"))
	return state, err
}

// FoundationState returns the Terraform state file that is the current state
// of a foundation, which is named by its name or ID, and the ID of the build
// that holds it. A push that replaces this state names that build as its
// ExpectedStateBuildID.
func (c *ExperimentalClient) FoundationState(ctx context.Context, organizationID uuid.UUID, foundation string) ([]byte, uuid.UUID, error) {
	return c.foundationStateFile(ctx, foundationPath(organizationID, foundation, "state"))
}

// SetFoundationState replaces the state of a foundation, which is named by
// its name or ID. It returns the Plan that carries the pushed state.
func (c *ExperimentalClient) SetFoundationState(ctx context.Context, organizationID uuid.UUID, foundation string, req SetFoundationStateRequest) (FoundationBuild, error) {
	return requestJSON[FoundationBuild](ctx, c.Client, http.MethodPut, foundationPath(organizationID, foundation, "state"), http.StatusCreated, req)
}

// foundationStateFile requests a route that responds with a Terraform state
// file. It returns the file and the ID of the build that holds it.
func (c *ExperimentalClient) foundationStateFile(ctx context.Context, path string) ([]byte, uuid.UUID, error) {
	res, err := c.Request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, uuid.Nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, uuid.Nil, ReadBodyAsError(res)
	}
	buildID, err := uuid.Parse(res.Header.Get(FoundationStateBuildIDHeader))
	if err != nil {
		return nil, uuid.Nil, xerrors.Errorf("parse the %s header: %w", FoundationStateBuildIDHeader, err)
	}
	state, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, uuid.Nil, xerrors.Errorf("read the state file: %w", err)
	}
	return state, buildID, nil
}
