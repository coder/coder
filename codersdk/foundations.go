package codersdk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// FoundationStatus is the state of a foundation's infrastructure.
type FoundationStatus string

const (
	FoundationStatusNeverApplied FoundationStatus = "never_applied"
	FoundationStatusApplied      FoundationStatus = "applied"
	FoundationStatusFailed       FoundationStatus = "failed"
	FoundationStatusDestroyed    FoundationStatus = "destroyed"
	// FoundationStatusNeedsReconciliation means an Apply or Destroy was
	// interrupted and its outcome is unknown. Apply and Destroy are blocked
	// until an operator reconciles the state.
	FoundationStatusNeedsReconciliation FoundationStatus = "needs_reconciliation"
)

// FoundationBuildAction is the Terraform operation a foundation build runs.
type FoundationBuildAction string

const (
	FoundationBuildActionPlan    FoundationBuildAction = "plan"
	FoundationBuildActionApply   FoundationBuildAction = "apply"
	FoundationBuildActionDestroy FoundationBuildAction = "destroy"
)

// FoundationStateDisposition reports what happened to the foundation's
// authoritative state when an Apply or Destroy finished.
type FoundationStateDisposition string

const (
	// FoundationStateDispositionUnchanged means Terraform never started
	// applying, so the stored state was kept.
	FoundationStateDispositionUnchanged FoundationStateDisposition = "unchanged"
	// FoundationStateDispositionCheckpoint means Terraform exited normally,
	// even if it failed, and its state replaced the stored state.
	FoundationStateDispositionCheckpoint FoundationStateDisposition = "checkpoint"
	// FoundationStateDispositionUnknown means the build was interrupted. The
	// stored state was kept and the foundation needs reconciliation.
	FoundationStateDispositionUnknown FoundationStateDisposition = "unknown"
)

// Foundation is an organization-scoped Terraform deployment of shared
// infrastructure that templates attach to.
type Foundation struct {
	ID                           uuid.UUID         `json:"id" format:"uuid"`
	OrganizationID               uuid.UUID         `json:"organization_id" format:"uuid"`
	Name                         string            `json:"name"`
	DisplayName                  string            `json:"display_name"`
	Description                  string            `json:"description"`
	Icon                         string            `json:"icon"`
	Provisioner                  ProvisionerType   `json:"provisioner" enums:"terraform"`
	ProvisionerTags              map[string]string `json:"provisioner_tags"`
	Status                       FoundationStatus  `json:"status" enums:"never_applied,applied,failed,destroyed,needs_reconciliation"`
	PreventDestroyWithWorkspaces bool              `json:"prevent_destroy_with_workspaces"`
	// LatestVersionID is the most recently saved version. Nil until the
	// first version is created.
	LatestVersionID *uuid.UUID `json:"latest_version_id,omitempty" format:"uuid"`
	// AppliedVersionID is the version that produced the current
	// infrastructure. Nil before the first Apply and after Destroy.
	AppliedVersionID *uuid.UUID `json:"applied_version_id,omitempty" format:"uuid"`
	// StateBuildID is the build holding the authoritative Terraform state.
	StateBuildID *uuid.UUID `json:"state_build_id,omitempty" format:"uuid"`
	// ActiveBuildID is the build currently holding the one-build-at-a-time
	// fence, if any.
	ActiveBuildID *uuid.UUID `json:"active_build_id,omitempty" format:"uuid"`
	// OutputSnapshotID identifies the outputs that new workspace starts pin.
	// Nil before the first Apply and after Destroy.
	OutputSnapshotID *uuid.UUID `json:"output_snapshot_id,omitempty" format:"uuid"`
	// Outputs come from OutputSnapshotID. Sensitive values are omitted.
	Outputs []FoundationOutput `json:"outputs"`
	// Templates lists templates attached now or included in the last Apply.
	Templates []FoundationTemplate `json:"templates"`
	CreatedBy MinimalUser          `json:"created_by"`
	CreatedAt time.Time            `json:"created_at" format:"date-time"`
	UpdatedAt time.Time            `json:"updated_at" format:"date-time"`
}

// FoundationOutput is a Terraform root output published by a foundation.
type FoundationOutput struct {
	Name string `json:"name"`
	// Type is the Terraform type, JSON encoded, for example `"string"` or
	// `["map","string"]`.
	Type      json.RawMessage `json:"type" swaggertype:"object"`
	Sensitive bool            `json:"sensitive"`
	// Value is the JSON encoded value. Omitted when Sensitive is true.
	Value json.RawMessage `json:"value,omitempty" swaggertype:"object"`
}

// WorkspaceBuildFoundation is the foundation snapshot supplied to a workspace
// build. Set on WorkspaceBuild.Foundation.
type WorkspaceBuildFoundation struct {
	ID         uuid.UUID `json:"id" format:"uuid"`
	Name       string    `json:"name"`
	SnapshotID uuid.UUID `json:"snapshot_id" format:"uuid"`
}

// FoundationTemplate is a template attached to a foundation, included in its
// last successful Apply, or both.
type FoundationTemplate struct {
	ID          uuid.UUID `json:"id" format:"uuid"`
	Name        string    `json:"name"`
	DisplayName string    `json:"display_name"`
	Icon        string    `json:"icon"`
	// Associated is true when the template is attached to the foundation.
	Associated bool `json:"associated"`
	// InLastApply is true when the template was included in the last
	// successful Apply. Associated without InLastApply means the template is
	// pending Apply; the reverse means it was detached since.
	InLastApply bool `json:"in_last_apply"`
}

// FoundationVersion is an immutable revision of a foundation's Terraform
// files.
type FoundationVersion struct {
	ID             uuid.UUID   `json:"id" format:"uuid"`
	FoundationID   uuid.UUID   `json:"foundation_id" format:"uuid"`
	OrganizationID uuid.UUID   `json:"organization_id" format:"uuid"`
	Name           string      `json:"name"`
	Message        string      `json:"message"`
	FileID         uuid.UUID   `json:"file_id" format:"uuid"`
	CreatedBy      MinimalUser `json:"created_by"`
	CreatedAt      time.Time   `json:"created_at" format:"date-time"`
}

// FoundationBuild is a Plan, Apply, or Destroy of a foundation version.
type FoundationBuild struct {
	ID                  uuid.UUID             `json:"id" format:"uuid"`
	FoundationID        uuid.UUID             `json:"foundation_id" format:"uuid"`
	FoundationVersionID uuid.UUID             `json:"foundation_version_id" format:"uuid"`
	BuildNumber         int32                 `json:"build_number"`
	Action              FoundationBuildAction `json:"action" enums:"plan,apply,destroy"`
	Initiator           MinimalUser           `json:"initiator"`
	Job                 ProvisionerJob        `json:"job"`
	// TemplateIDs are the templates attached when the build was created.
	// Terraform sees them as `data.coder_foundation.<name>.template_ids`.
	TemplateIDs []uuid.UUID `json:"template_ids" format:"uuid"`
	// InputStateBuildID is the state build this build started from. A Plan
	// whose InputStateBuildID isn't the foundation's StateBuildID is stale.
	InputStateBuildID *uuid.UUID `json:"input_state_build_id,omitempty" format:"uuid"`
	// PlanSummary is set once Terraform has planned.
	PlanSummary *FoundationPlanSummary `json:"plan_summary,omitempty"`
	// StateDisposition is set when an Apply or Destroy finishes.
	StateDisposition *FoundationStateDisposition `json:"state_disposition,omitempty" enums:"unchanged,checkpoint,unknown"`
	// DeleteOnSuccess is true for the Destroy queued by deleting the
	// foundation.
	DeleteOnSuccess bool      `json:"delete_on_success"`
	CreatedAt       time.Time `json:"created_at" format:"date-time"`
	UpdatedAt       time.Time `json:"updated_at" format:"date-time"`
}

// FoundationPlanSummary is the sanitized result of a Terraform plan. It never
// contains resource attributes or output values.
type FoundationPlanSummary struct {
	ResourceChanges []FoundationResourceChange `json:"resource_changes"`
	OutputChanges   []FoundationOutputChange   `json:"output_changes"`
}

// FoundationResourceChange is a planned change to one resource.
type FoundationResourceChange struct {
	Address string `json:"address"`
	// Actions are Terraform plan actions. A replacement is `delete` and
	// `create` in either order.
	Actions []string `json:"actions"`
}

// FoundationOutputChange is a planned change to one root output.
type FoundationOutputChange struct {
	Name    string   `json:"name"`
	Actions []string `json:"actions"`
	// AfterUnknown is true when the value is not known until Apply.
	AfterUnknown bool `json:"after_unknown"`
	Sensitive    bool `json:"sensitive"`
	// TypeChanged is true when an existing output's Terraform type changes.
	// Consumers that rely on the old type break.
	TypeChanged bool `json:"type_changed"`
	// SensitivityChanged is true when an existing output flips between
	// sensitive and non-sensitive. Consumers read sensitive outputs
	// differently, so this breaks them.
	SensitivityChanged bool `json:"sensitivity_changed"`
}

// FoundationImpact estimates what an Apply or Destroy affects. It is advisory,
// not a compatibility guarantee.
type FoundationImpact struct {
	Action    FoundationBuildAction `json:"action" enums:"apply,destroy"`
	VersionID uuid.UUID             `json:"version_id" format:"uuid"`
	// PlanBuildID is the Plan that ResourceChanges and OutputChanges come
	// from. Nil when there is no Plan of this version against the current
	// state, in which case changes are unknown.
	PlanBuildID     *uuid.UUID                 `json:"plan_build_id,omitempty" format:"uuid"`
	Templates       []FoundationImpactTemplate `json:"templates"`
	ResourceChanges []FoundationResourceChange `json:"resource_changes"`
	OutputChanges   []FoundationOutputChange   `json:"output_changes"`
	// References are template versions in use that reference a changed
	// output.
	References []FoundationOutputReference `json:"references"`
	// DestroyBlocked is true when destroy protection rejects this Destroy.
	DestroyBlocked bool `json:"destroy_blocked"`
}

// FoundationImpactTemplate counts dependent workspaces for one template.
type FoundationImpactTemplate struct {
	TemplateID   uuid.UUID `json:"template_id" format:"uuid"`
	TemplateName string    `json:"template_name"`
	// Associated is false for templates that switched or detached but still
	// have workspaces whose state was built with this foundation.
	Associated bool `json:"associated"`
	// InLastApply without Associated means this Apply drops the template
	// from template_ids, and its workspaces lose coverage.
	InLastApply bool  `json:"in_last_apply"`
	Running     int64 `json:"running"`
	Stopped     int64 `json:"stopped"`
	Other       int64 `json:"other"`
}

// FoundationOutputReference is a template version that may use changed
// outputs.
type FoundationOutputReference struct {
	TemplateID        uuid.UUID `json:"template_id" format:"uuid"`
	TemplateVersionID uuid.UUID `json:"template_version_id" format:"uuid"`
	OutputNames       []string  `json:"output_names"`
	// Resolved is false when the scan could not tell which outputs the
	// version uses, for example through modules or dynamic indexing.
	Resolved bool `json:"resolved"`
}

// FoundationOutputSnapshot is an output snapshot of a foundation that is
// current or still used by workspaces.
type FoundationOutputSnapshot struct {
	ID      uuid.UUID `json:"id" format:"uuid"`
	BuildID uuid.UUID `json:"build_id" format:"uuid"`
	// BuildNumber is the number of the Apply that published the snapshot.
	BuildNumber int32     `json:"build_number"`
	CreatedAt   time.Time `json:"created_at" format:"date-time"`
	// Current is true for the snapshot new workspace starts pin.
	Current bool `json:"current"`
	// Workspaces counts non-deleted workspaces, prebuilds included, whose
	// latest build pinned this snapshot or whose retained state is paired
	// with it.
	Workspaces int64 `json:"workspaces"`
}

// TemplateFoundationSwitchImpact estimates what switching a template to
// another foundation breaks. It is advisory.
type TemplateFoundationSwitchImpact struct {
	FoundationID uuid.UUID `json:"foundation_id" format:"uuid"`
	// BreakingOutputs are outputs of the template's current foundation
	// that the target lacks or publishes with a different type or
	// sensitivity. Empty when the template has no foundation.
	BreakingOutputs []string `json:"breaking_outputs"`
	// References are template versions that reference any output the
	// target lacks or changes, from the same static scan impact uses.
	References []FoundationOutputReference `json:"references"`
}

// CreateFoundationRequest creates a foundation. No build is started.
type CreateFoundationRequest struct {
	Name            string            `json:"name" validate:"template_name,required"`
	DisplayName     string            `json:"display_name,omitempty" validate:"template_display_name"`
	Description     string            `json:"description,omitempty" validate:"lt=128"`
	Icon            string            `json:"icon,omitempty"`
	ProvisionerTags map[string]string `json:"provisioner_tags,omitempty"`
	// FileID optionally creates the first version from an uploaded archive.
	FileID uuid.UUID `json:"file_id,omitempty" format:"uuid"`
	// PreventDestroyWithWorkspaces defaults to true. Setting it to false
	// requires the foundation apply permission.
	PreventDestroyWithWorkspaces *bool `json:"prevent_destroy_with_workspaces,omitempty"`
}

// UpdateFoundationRequest updates foundation settings. Nil fields are left
// unchanged.
type UpdateFoundationRequest struct {
	Name            *string            `json:"name,omitempty" validate:"omitempty,template_name"`
	DisplayName     *string            `json:"display_name,omitempty" validate:"omitempty,template_display_name"`
	Description     *string            `json:"description,omitempty" validate:"omitempty,lt=128"`
	Icon            *string            `json:"icon,omitempty"`
	ProvisionerTags *map[string]string `json:"provisioner_tags,omitempty"`
	// PreventDestroyWithWorkspaces requires the foundation apply permission.
	PreventDestroyWithWorkspaces *bool `json:"prevent_destroy_with_workspaces,omitempty"`
}

// CreateFoundationVersionRequest saves a new immutable version. Exactly one of
// FileID or FromVersionID is required. FromVersionID copies an earlier
// version's files, which is how rollback works.
type CreateFoundationVersionRequest struct {
	Name          string    `json:"name,omitempty" validate:"omitempty,template_version_name"`
	Message       string    `json:"message,omitempty" validate:"lt=1048577"`
	FileID        uuid.UUID `json:"file_id,omitempty" format:"uuid" validate:"required_without=FromVersionID,excluded_with=FromVersionID"`
	FromVersionID uuid.UUID `json:"from_version_id,omitempty" format:"uuid" validate:"required_without=FileID,excluded_with=FileID"`
}

// CreateFoundationBuildRequest starts a Plan, Apply, or Destroy.
type CreateFoundationBuildRequest struct {
	Action FoundationBuildAction `json:"action" validate:"oneof=plan apply destroy,required" enums:"plan,apply,destroy"`
	// VersionID defaults to the latest version for Plan, and for Apply to
	// the version of PlanBuildID when set, else the latest version. Destroy
	// always uses the version that produced the current state and rejects
	// this field.
	VersionID uuid.UUID `json:"version_id,omitempty" format:"uuid"`
	// PlanBuildID is the reviewed Plan for an Apply. The Apply aborts before
	// changing anything if the fresh plan's resource actions or template IDs
	// differ from it.
	PlanBuildID uuid.UUID `json:"plan_build_id,omitempty" format:"uuid"`
	// AllowDestructive permits deletes and replacements while dependent
	// workspaces exist when PlanBuildID is not set.
	AllowDestructive bool `json:"allow_destructive,omitempty"`
}

// ReconcileFoundationRequest clears needs_reconciliation.
type ReconcileFoundationRequest struct {
	// State replaces the authoritative Terraform state. When empty, the last
	// authoritative state is kept.
	State []byte `json:"state,omitempty"`
}

// UpdateTemplateFoundationRequest attaches a template to a foundation, or
// switches it from its current one.
type UpdateTemplateFoundationRequest struct {
	FoundationID uuid.UUID `json:"foundation_id" format:"uuid" validate:"required"`
}

func organizationFoundationsPath(organizationID uuid.UUID) string {
	return fmt.Sprintf("/api/experimental/organizations/%s/foundations", organizationID)
}

func foundationPath(foundationID uuid.UUID) string {
	return fmt.Sprintf("/api/experimental/foundations/%s", foundationID)
}

func templateFoundationPath(templateID uuid.UUID) string {
	return fmt.Sprintf("/api/experimental/templates/%s/foundation", templateID)
}

func foundationVersionsPath(foundationID uuid.UUID) string {
	return foundationPath(foundationID) + "/versions"
}

// Foundations lists the foundations in an organization that the caller can
// read.
func (c *ExperimentalClient) Foundations(ctx context.Context, organizationID uuid.UUID) ([]Foundation, error) {
	res, err := c.Request(ctx, http.MethodGet, organizationFoundationsPath(organizationID), nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var foundations []Foundation
	return foundations, ReadBodyAsJSON(res, &foundations)
}

// CreateFoundation creates a foundation in an organization, and its first
// version when the request has a file ID.
func (c *ExperimentalClient) CreateFoundation(ctx context.Context, organizationID uuid.UUID, req CreateFoundationRequest) (Foundation, error) {
	res, err := c.Request(ctx, http.MethodPost, organizationFoundationsPath(organizationID), req)
	if err != nil {
		return Foundation{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return Foundation{}, ReadBodyAsError(res)
	}
	var foundation Foundation
	return foundation, ReadBodyAsJSON(res, &foundation)
}

// Foundation returns a foundation by ID.
func (c *ExperimentalClient) Foundation(ctx context.Context, foundationID uuid.UUID) (Foundation, error) {
	res, err := c.Request(ctx, http.MethodGet, foundationPath(foundationID), nil)
	if err != nil {
		return Foundation{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Foundation{}, ReadBodyAsError(res)
	}
	var foundation Foundation
	return foundation, ReadBodyAsJSON(res, &foundation)
}

// UpdateFoundation updates a foundation's settings.
func (c *ExperimentalClient) UpdateFoundation(ctx context.Context, foundationID uuid.UUID, req UpdateFoundationRequest) (Foundation, error) {
	res, err := c.Request(ctx, http.MethodPatch, foundationPath(foundationID), req)
	if err != nil {
		return Foundation{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Foundation{}, ReadBodyAsError(res)
	}
	var foundation Foundation
	return foundation, ReadBodyAsJSON(res, &foundation)
}

// FoundationVersions lists a foundation's versions, newest first.
func (c *ExperimentalClient) FoundationVersions(ctx context.Context, foundationID uuid.UUID) ([]FoundationVersion, error) {
	res, err := c.Request(ctx, http.MethodGet, foundationVersionsPath(foundationID), nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var versions []FoundationVersion
	return versions, ReadBodyAsJSON(res, &versions)
}

// CreateFoundationVersion saves a new version of a foundation's files.
func (c *ExperimentalClient) CreateFoundationVersion(ctx context.Context, foundationID uuid.UUID, req CreateFoundationVersionRequest) (FoundationVersion, error) {
	res, err := c.Request(ctx, http.MethodPost, foundationVersionsPath(foundationID), req)
	if err != nil {
		return FoundationVersion{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return FoundationVersion{}, ReadBodyAsError(res)
	}
	var version FoundationVersion
	return version, ReadBodyAsJSON(res, &version)
}

// FoundationVersion returns a version of a foundation by ID.
func (c *ExperimentalClient) FoundationVersion(ctx context.Context, foundationID, versionID uuid.UUID) (FoundationVersion, error) {
	res, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("%s/%s", foundationVersionsPath(foundationID), versionID), nil)
	if err != nil {
		return FoundationVersion{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return FoundationVersion{}, ReadBodyAsError(res)
	}
	var version FoundationVersion
	return version, ReadBodyAsJSON(res, &version)
}

func foundationBuildsPath(foundationID uuid.UUID) string {
	return foundationPath(foundationID) + "/builds"
}

func foundationBuildPath(foundationID, buildID uuid.UUID) string {
	return fmt.Sprintf("%s/%s", foundationBuildsPath(foundationID), buildID)
}

// DeleteFoundation deletes a foundation. A foundation whose Terraform state
// still holds resources is destroyed first: the Destroy build that deletes
// the foundation when it succeeds is returned. Otherwise the foundation is
// deleted right away and the build is nil.
func (c *ExperimentalClient) DeleteFoundation(ctx context.Context, foundationID uuid.UUID) (*FoundationBuild, error) {
	res, err := c.Request(ctx, http.MethodDelete, foundationPath(foundationID), nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return nil, nil //nolint:nilnil // No build means the foundation was deleted right away.
	case http.StatusAccepted:
		var build FoundationBuild
		if err := ReadBodyAsJSON(res, &build); err != nil {
			return nil, err
		}
		return &build, nil
	default:
		return nil, ReadBodyAsError(res)
	}
}

// ReconcileFoundation clears needs_reconciliation after an interrupted Apply
// or Destroy, keeping the last authoritative state or replacing it.
func (c *ExperimentalClient) ReconcileFoundation(ctx context.Context, foundationID uuid.UUID, req ReconcileFoundationRequest) (Foundation, error) {
	res, err := c.Request(ctx, http.MethodPost, foundationPath(foundationID)+"/reconcile", req)
	if err != nil {
		return Foundation{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Foundation{}, ReadBodyAsError(res)
	}
	var foundation Foundation
	return foundation, ReadBodyAsJSON(res, &foundation)
}

// FoundationBuilds lists a foundation's builds, newest first.
func (c *ExperimentalClient) FoundationBuilds(ctx context.Context, foundationID uuid.UUID, pagination Pagination) ([]FoundationBuild, error) {
	res, err := c.Request(ctx, http.MethodGet, foundationBuildsPath(foundationID), nil, pagination.asRequestOption())
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var builds []FoundationBuild
	return builds, ReadBodyAsJSON(res, &builds)
}

// CreateFoundationBuild queues a Plan, Apply, or Destroy of a foundation.
func (c *ExperimentalClient) CreateFoundationBuild(ctx context.Context, foundationID uuid.UUID, req CreateFoundationBuildRequest) (FoundationBuild, error) {
	res, err := c.Request(ctx, http.MethodPost, foundationBuildsPath(foundationID), req)
	if err != nil {
		return FoundationBuild{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return FoundationBuild{}, ReadBodyAsError(res)
	}
	var build FoundationBuild
	return build, ReadBodyAsJSON(res, &build)
}

// FoundationBuild returns a build of a foundation by ID.
func (c *ExperimentalClient) FoundationBuild(ctx context.Context, foundationID, buildID uuid.UUID) (FoundationBuild, error) {
	res, err := c.Request(ctx, http.MethodGet, foundationBuildPath(foundationID, buildID), nil)
	if err != nil {
		return FoundationBuild{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return FoundationBuild{}, ReadBodyAsError(res)
	}
	var build FoundationBuild
	return build, ReadBodyAsJSON(res, &build)
}

// FoundationBuildLogsAfter streams the logs of a foundation build that come
// after the log with the given ID.
func (c *ExperimentalClient) FoundationBuildLogsAfter(ctx context.Context, foundationID, buildID uuid.UUID, after int64) (<-chan ProvisionerJobLog, io.Closer, error) {
	return c.provisionerJobLogsAfter(ctx, foundationBuildPath(foundationID, buildID)+"/logs", after)
}

// CancelFoundationBuild cancels a foundation build. A build that has not
// started is canceled right away; a running build is asked to stop.
func (c *ExperimentalClient) CancelFoundationBuild(ctx context.Context, foundationID, buildID uuid.UUID) error {
	res, err := c.Request(ctx, http.MethodPatch, foundationBuildPath(foundationID, buildID)+"/cancel", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ReadBodyAsError(res)
	}
	return nil
}

// FoundationBuildState returns the raw Terraform state of a foundation
// build.
func (c *ExperimentalClient) FoundationBuildState(ctx context.Context, foundationID, buildID uuid.UUID) ([]byte, error) {
	res, err := c.Request(ctx, http.MethodGet, foundationBuildPath(foundationID, buildID)+"/state", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	return io.ReadAll(res.Body)
}

// FoundationImpact estimates what an Apply or Destroy of a foundation
// affects. For an Apply, versionID defaults to the latest version when it is
// uuid.Nil. A Destroy always uses the version that produced the current
// state, so versionID must be uuid.Nil.
func (c *ExperimentalClient) FoundationImpact(ctx context.Context, foundationID uuid.UUID, action FoundationBuildAction, versionID uuid.UUID) (FoundationImpact, error) {
	opts := []RequestOption{WithQueryParam("action", string(action))}
	if versionID != uuid.Nil {
		opts = append(opts, WithQueryParam("version_id", versionID.String()))
	}
	res, err := c.Request(ctx, http.MethodGet, foundationPath(foundationID)+"/impact", nil, opts...)
	if err != nil {
		return FoundationImpact{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return FoundationImpact{}, ReadBodyAsError(res)
	}
	var impact FoundationImpact
	return impact, ReadBodyAsJSON(res, &impact)
}

// FoundationOutputSnapshots lists a foundation's current output snapshot and
// every older snapshot that workspaces still use, newest first. Counts
// include workspaces the caller cannot read.
func (c *ExperimentalClient) FoundationOutputSnapshots(ctx context.Context, foundationID uuid.UUID) ([]FoundationOutputSnapshot, error) {
	res, err := c.Request(ctx, http.MethodGet, foundationPath(foundationID)+"/snapshots", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var snapshots []FoundationOutputSnapshot
	return snapshots, ReadBodyAsJSON(res, &snapshots)
}

// TemplateFoundationSwitchImpact estimates what switching a template to
// another foundation in its organization breaks, without switching it.
func (c *ExperimentalClient) TemplateFoundationSwitchImpact(ctx context.Context, templateID, foundationID uuid.UUID) (TemplateFoundationSwitchImpact, error) {
	res, err := c.Request(ctx, http.MethodGet, templateFoundationPath(templateID)+"/switch-impact", nil,
		WithQueryParam("foundation_id", foundationID.String()))
	if err != nil {
		return TemplateFoundationSwitchImpact{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return TemplateFoundationSwitchImpact{}, ReadBodyAsError(res)
	}
	var impact TemplateFoundationSwitchImpact
	return impact, ReadBodyAsJSON(res, &impact)
}

// UpdateTemplateFoundation attaches a template to a foundation, or switches
// it from its current one. Switching also requires permission to use the
// current foundation. No Terraform runs: the foundation's next Apply covers
// the template, and new workspace builds receive its outputs.
func (c *ExperimentalClient) UpdateTemplateFoundation(ctx context.Context, templateID uuid.UUID, req UpdateTemplateFoundationRequest) (Template, error) {
	res, err := c.Request(ctx, http.MethodPut, templateFoundationPath(templateID), req)
	if err != nil {
		return Template{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Template{}, ReadBodyAsError(res)
	}
	var template Template
	return template, ReadBodyAsJSON(res, &template)
}

// DeleteTemplateFoundation detaches a template from its foundation. It
// requires permission to use the current foundation.
func (c *ExperimentalClient) DeleteTemplateFoundation(ctx context.Context, templateID uuid.UUID) (Template, error) {
	res, err := c.Request(ctx, http.MethodDelete, templateFoundationPath(templateID), nil)
	if err != nil {
		return Template{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Template{}, ReadBodyAsError(res)
	}
	var template Template
	return template, ReadBodyAsJSON(res, &template)
}
