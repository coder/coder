package codersdk

import (
	"context"
	"encoding/json"
	"fmt"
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

func organizationFoundationsPath(organizationID uuid.UUID) string {
	return fmt.Sprintf("/api/experimental/organizations/%s/foundations", organizationID)
}

func foundationPath(foundationID uuid.UUID) string {
	return fmt.Sprintf("/api/experimental/foundations/%s", foundationID)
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
