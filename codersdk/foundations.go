package codersdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// FoundationStatus is the outcome of the newest Apply or Destroy of a
// foundation that finished after a provisioner picked it up. One that was
// canceled while it waited for a provisioner does not change the status.
type FoundationStatus string

const (
	FoundationStatusNeverApplied FoundationStatus = "never_applied"
	FoundationStatusApplied      FoundationStatus = "applied"
	FoundationStatusFailed       FoundationStatus = "failed"
	FoundationStatusDestroyed    FoundationStatus = "destroyed"
)

// Foundation is Terraform infrastructure that the templates attached to it
// share.
type Foundation struct {
	ID             uuid.UUID       `json:"id" format:"uuid"`
	OrganizationID uuid.UUID       `json:"organization_id" format:"uuid"`
	Name           string          `json:"name"`
	DisplayName    string          `json:"display_name"`
	Description    string          `json:"description"`
	Icon           string          `json:"icon"`
	Provisioner    ProvisionerType `json:"provisioner" enums:"terraform"`
	// ProvisionerTags select the provisioners that run the foundation's
	// builds.
	ProvisionerTags map[string]string `json:"provisioner_tags"`
	// PreventDestroyWithWorkspaces refuses a Destroy, an Apply whose Plan
	// removes every resource, and a delete, while workspaces depend on the
	// foundation.
	PreventDestroyWithWorkspaces bool      `json:"prevent_destroy_with_workspaces"`
	CreatedByID                  uuid.UUID `json:"created_by_id" format:"uuid"`
	CreatedAt                    time.Time `json:"created_at" format:"date-time"`
	UpdatedAt                    time.Time `json:"updated_at" format:"date-time"`

	Status FoundationStatus `json:"status"`
	// StateMayBeIncomplete is true when the current state may lack resources
	// that Terraform created.
	StateMayBeIncomplete bool `json:"state_may_be_incomplete"`
	// LatestVersionID is the version with the highest number.
	LatestVersionID *uuid.UUID `json:"latest_version_id,omitempty" format:"uuid"`
	// AppliedBuildID is the Apply whose outputs new workspace builds get.
	AppliedBuildID *uuid.UUID `json:"applied_build_id,omitempty" format:"uuid"`
	// StateBuildID is the build that holds the current state.
	StateBuildID *uuid.UUID `json:"state_build_id,omitempty" format:"uuid"`
	// InProgressBuildID is the Apply or Destroy that has not finished.
	InProgressBuildID *uuid.UUID `json:"in_progress_build_id,omitempty" format:"uuid"`

	// Outputs and Templates are only set when a single foundation is
	// fetched.
	Outputs   []FoundationOutput   `json:"outputs,omitempty"`
	Templates []FoundationTemplate `json:"templates,omitempty"`
}

// FoundationOutput is a Terraform output of an Apply.
type FoundationOutput struct {
	Name string `json:"name"`
	// Type is the Terraform type of the output, as JSON.
	Type      json.RawMessage `json:"type"`
	Sensitive bool            `json:"sensitive"`
	// Value is the output's value, as JSON. It is not set when the output is
	// sensitive.
	Value json.RawMessage `json:"value,omitempty"`
}

// FoundationTemplate is a template that is attached to a foundation, or that
// has workspaces that depend on it. It is listed whether or not the caller
// can read the template.
type FoundationTemplate struct {
	ID       uuid.UUID `json:"id" format:"uuid"`
	Name     string    `json:"name"`
	Attached bool      `json:"attached"`
	// DependentWorkspaces counts the template's workspaces that depend on
	// the foundation, whatever their latest build is.
	DependentWorkspaces int64 `json:"dependent_workspaces"`
	// RunningWorkspaces and StoppedWorkspaces count the dependent workspaces
	// whose latest build is a start or a stop that succeeded.
	RunningWorkspaces int64 `json:"running_workspaces"`
	StoppedWorkspaces int64 `json:"stopped_workspaces"`
	// ActiveBuilds counts the workspace builds that are queued or running
	// with the foundation's outputs.
	ActiveBuilds int64 `json:"active_builds"`
}

// CreateFoundationRequest creates a foundation in an organization.
type CreateFoundationRequest struct {
	Name            string            `json:"name" validate:"template_name,required"`
	DisplayName     string            `json:"display_name,omitempty" validate:"template_display_name"`
	Description     string            `json:"description,omitempty" validate:"lte=128"`
	Icon            string            `json:"icon,omitempty" validate:"lte=256"`
	ProvisionerTags map[string]string `json:"provisioner_tags,omitempty"`
}

// UpdateFoundationRequest changes the fields that are set and keeps the
// others.
type UpdateFoundationRequest struct {
	Name            *string            `json:"name,omitempty" validate:"omitempty,template_name"`
	DisplayName     *string            `json:"display_name,omitempty" validate:"omitempty,template_display_name"`
	Description     *string            `json:"description,omitempty" validate:"omitempty,lte=128"`
	Icon            *string            `json:"icon,omitempty" validate:"omitempty,lte=256"`
	ProvisionerTags *map[string]string `json:"provisioner_tags,omitempty"`
	// Changing prevent_destroy_with_workspaces needs apply. Naming the value
	// it has does not.
	PreventDestroyWithWorkspaces *bool `json:"prevent_destroy_with_workspaces,omitempty"`
}

// DeleteFoundationOptions are the query parameters of a foundation delete.
type DeleteFoundationOptions struct {
	// Orphan deletes a foundation whose state still holds resources, and
	// leaves the resources in place. It needs apply.
	Orphan bool `json:"orphan,omitempty"`
	// Force deletes a foundation that templates are attached to, and
	// detaches them. It needs attach.
	Force bool `json:"force,omitempty"`
}

// UpdateTemplateFoundationRequest attaches a template to a foundation, or
// switches it to another one.
type UpdateTemplateFoundationRequest struct {
	FoundationID uuid.UUID `json:"foundation_id" format:"uuid" validate:"required"`
	// Force switches although the new foundation does not publish an output
	// that the current one does.
	Force bool `json:"force,omitempty"`
}

// DeleteTemplateFoundationOptions are the query parameters of detaching a
// template from its foundation.
type DeleteTemplateFoundationOptions struct {
	// Force detaches although the foundation publishes outputs.
	Force bool `json:"force,omitempty"`
}

// foundationPath returns the path of the foundations of an organization,
// followed by the given elements.
func foundationPath(organizationID uuid.UUID, elements ...string) string {
	path := fmt.Sprintf("/api/experimental/organizations/%s/foundations", organizationID)
	if len(elements) == 0 {
		return path
	}
	return path + "/" + strings.Join(elements, "/")
}

// Foundations lists the foundations of an organization, ordered by name.
func (c *ExperimentalClient) Foundations(ctx context.Context, organizationID uuid.UUID) ([]Foundation, error) {
	return requestJSON[[]Foundation](ctx, c.Client, http.MethodGet, foundationPath(organizationID), http.StatusOK, nil)
}

// CreateFoundation creates a foundation in an organization.
func (c *ExperimentalClient) CreateFoundation(ctx context.Context, organizationID uuid.UUID, req CreateFoundationRequest) (Foundation, error) {
	return requestJSON[Foundation](ctx, c.Client, http.MethodPost, foundationPath(organizationID), http.StatusCreated, req)
}

// Foundation returns a foundation, which is named by its name or ID, with its
// outputs and its templates.
func (c *ExperimentalClient) Foundation(ctx context.Context, organizationID uuid.UUID, foundation string) (Foundation, error) {
	return requestJSON[Foundation](ctx, c.Client, http.MethodGet, foundationPath(organizationID, foundation), http.StatusOK, nil)
}

// UpdateFoundation changes the settings of a foundation, which is named by
// its name or ID.
func (c *ExperimentalClient) UpdateFoundation(ctx context.Context, organizationID uuid.UUID, foundation string, req UpdateFoundationRequest) (Foundation, error) {
	return requestJSON[Foundation](ctx, c.Client, http.MethodPatch, foundationPath(organizationID, foundation), http.StatusOK, req)
}

// templateFoundationPath returns the path of the routes that change which
// foundation a template is attached to.
func templateFoundationPath(templateID uuid.UUID) string {
	return fmt.Sprintf("/api/experimental/templates/%s/foundation", templateID)
}

// UpdateTemplateFoundation attaches a template to a foundation, or switches
// it to another one.
func (c *ExperimentalClient) UpdateTemplateFoundation(ctx context.Context, templateID uuid.UUID, req UpdateTemplateFoundationRequest) (Template, error) {
	return requestJSON[Template](ctx, c.Client, http.MethodPut, templateFoundationPath(templateID), http.StatusOK, req)
}

// DeleteTemplateFoundation detaches a template from its foundation.
func (c *ExperimentalClient) DeleteTemplateFoundation(ctx context.Context, templateID uuid.UUID, opts DeleteTemplateFoundationOptions) (Template, error) {
	var reqOpts []RequestOption
	if opts.Force {
		reqOpts = append(reqOpts, WithQueryParam("force", "true"))
	}
	return requestJSON[Template](ctx, c.Client, http.MethodDelete, templateFoundationPath(templateID), http.StatusOK, nil, reqOpts...)
}

// DeleteFoundation deletes a foundation, which is named by its name or ID.
func (c *ExperimentalClient) DeleteFoundation(ctx context.Context, organizationID uuid.UUID, foundation string, opts DeleteFoundationOptions) error {
	var reqOpts []RequestOption
	if opts.Orphan {
		reqOpts = append(reqOpts, WithQueryParam("orphan", "true"))
	}
	if opts.Force {
		reqOpts = append(reqOpts, WithQueryParam("force", "true"))
	}
	return requestNoContent(ctx, c.Client, http.MethodDelete, foundationPath(organizationID, foundation), nil, reqOpts...)
}
