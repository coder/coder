package codersdk

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// FoundationVersion is the Terraform files of a foundation as they were
// pushed.
type FoundationVersion struct {
	ID           uuid.UUID `json:"id" format:"uuid"`
	FoundationID uuid.UUID `json:"foundation_id" format:"uuid"`
	// VersionNumber counts up from 1 for each foundation, in push order.
	VersionNumber int32     `json:"version_number"`
	Name          string    `json:"name"`
	Message       string    `json:"message"`
	FileID        uuid.UUID `json:"file_id" format:"uuid"`
	CreatedByID   uuid.UUID `json:"created_by_id" format:"uuid"`
	CreatedAt     time.Time `json:"created_at" format:"date-time"`
}

// CreateFoundationVersionRequest stores uploaded Terraform files as the next
// version of a foundation.
type CreateFoundationVersionRequest struct {
	// Name is generated when empty.
	Name    string    `json:"name,omitempty" validate:"omitempty,template_version_name"`
	Message string    `json:"message,omitempty" validate:"lt=1048577"`
	FileID  uuid.UUID `json:"file_id" format:"uuid" validate:"required"`
}

// FoundationVersions lists the versions of a foundation, which is named by
// its name or ID, newest first.
func (c *ExperimentalClient) FoundationVersions(ctx context.Context, organizationID uuid.UUID, foundation string, pagination Pagination) ([]FoundationVersion, error) {
	return requestJSON[[]FoundationVersion](ctx, c.Client, http.MethodGet, foundationPath(organizationID, foundation, "versions"), http.StatusOK, nil, pagination.asRequestOption())
}

// CreateFoundationVersion stores uploaded Terraform files as the next version
// of a foundation, which is named by its name or ID.
func (c *ExperimentalClient) CreateFoundationVersion(ctx context.Context, organizationID uuid.UUID, foundation string, req CreateFoundationVersionRequest) (FoundationVersion, error) {
	return requestJSON[FoundationVersion](ctx, c.Client, http.MethodPost, foundationPath(organizationID, foundation, "versions"), http.StatusCreated, req)
}

// FoundationVersion returns a version of a foundation. The foundation and the
// version are each named by their name or ID.
func (c *ExperimentalClient) FoundationVersion(ctx context.Context, organizationID uuid.UUID, foundation string, version string) (FoundationVersion, error) {
	return requestJSON[FoundationVersion](ctx, c.Client, http.MethodGet, foundationPath(organizationID, foundation, "versions", version), http.StatusOK, nil)
}
