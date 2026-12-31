package codersdk

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
)

type WorkspaceAccessRequestStatus string

const (
	WorkspaceAccessRequestStatusWaiting   WorkspaceAccessRequestStatus = "waiting"
	WorkspaceAccessRequestStatusAccepted  WorkspaceAccessRequestStatus = "accepted"
	WorkspaceAccessRequestStatusDeclined  WorkspaceAccessRequestStatus = "declined"
	WorkspaceAccessRequestStatusWithdrawn WorkspaceAccessRequestStatus = "withdrawn"
	WorkspaceAccessRequestStatusTimedOut  WorkspaceAccessRequestStatus = "timed_out"
	// WorkspaceAccessRequestStatusWorkspaceDeleted is a request that was
	// still waiting when its workspace was deleted.
	WorkspaceAccessRequestStatusWorkspaceDeleted WorkspaceAccessRequestStatus = "workspace_deleted"
)

type WorkspaceShareEndCause string

const (
	WorkspaceShareEndCauseExpired WorkspaceShareEndCause = "expired"
	WorkspaceShareEndCauseRevoked WorkspaceShareEndCause = "revoked"
	// WorkspaceShareEndCauseWorkspaceDeleted is access that was still
	// running when its workspace was deleted.
	WorkspaceShareEndCauseWorkspaceDeleted WorkspaceShareEndCause = "workspace_deleted"
	// WorkspaceShareEndCauseReplaced is access that the workspace owner
	// replaced by sharing with the requester again. The requester keeps
	// the access the owner gave, which no longer belongs to the request.
	WorkspaceShareEndCauseReplaced WorkspaceShareEndCause = "replaced"
)

// WorkspaceAccessRequest is a request by one user for time-limited access
// to another user's workspace. The workspace owner answers it.
type WorkspaceAccessRequest struct {
	ID               uuid.UUID `json:"id" format:"uuid"`
	OrganizationID   uuid.UUID `json:"organization_id" format:"uuid"`
	WorkspaceID      uuid.UUID `json:"workspace_id" format:"uuid"`
	WorkspaceName    string    `json:"workspace_name"`
	WorkspaceOwnerID uuid.UUID `json:"workspace_owner_id" format:"uuid"`
	RequesterID      uuid.UUID `json:"requester_id" format:"uuid"`
	RequesterName    string    `json:"requester_name"`
	Reason           string    `json:"reason"`
	// DurationSeconds is how long the access lasts, counted from the
	// moment the request is accepted.
	DurationSeconds int64                        `json:"duration_seconds"`
	Status          WorkspaceAccessRequestStatus `json:"status" enums:"waiting,accepted,declined,withdrawn,timed_out,workspace_deleted"`
	CreatedAt       time.Time                    `json:"created_at" format:"date-time"`
	AnsweredAt      *time.Time                   `json:"answered_at,omitempty" format:"date-time"`
	// ShareExpiresAt is when the access given by an accepted request ends.
	ShareExpiresAt *time.Time `json:"share_expires_at,omitempty" format:"date-time"`
	// ShareEndedAt is when that access was removed, at its end time or
	// earlier.
	ShareEndedAt  *time.Time             `json:"share_ended_at,omitempty" format:"date-time"`
	ShareEndCause WorkspaceShareEndCause `json:"share_end_cause,omitempty" enums:"expired,revoked,workspace_deleted,replaced"`
}

type CreateWorkspaceAccessRequest struct {
	// Reason tells the workspace owner why access is needed.
	Reason          string `json:"reason"`
	DurationSeconds int64  `json:"duration_seconds"`
}

// CreateWorkspaceAccessRequest asks the owner of the workspace for
// time-limited access to it.
func (c *ExperimentalClient) CreateWorkspaceAccessRequest(ctx context.Context, workspaceID uuid.UUID, req CreateWorkspaceAccessRequest) (WorkspaceAccessRequest, error) {
	res, err := c.Request(ctx, http.MethodPost, fmt.Sprintf("/api/experimental/workspaces/%s/access-requests", workspaceID), req)
	if err != nil {
		return WorkspaceAccessRequest{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return WorkspaceAccessRequest{}, ReadBodyAsError(res)
	}
	var request WorkspaceAccessRequest
	return request, ReadBodyAsJSON(res, &request)
}

// WorkspaceAccessRequestsByWorkspace lists the access requests for one
// workspace, newest first.
func (c *ExperimentalClient) WorkspaceAccessRequestsByWorkspace(ctx context.Context, workspaceID uuid.UUID) ([]WorkspaceAccessRequest, error) {
	return c.listWorkspaceAccessRequests(ctx, fmt.Sprintf("/api/experimental/workspaces/%s/access-requests", workspaceID))
}

// WorkspaceAccessRequests lists the access requests the caller made and
// the ones made for workspaces the caller owns, newest first.
func (c *ExperimentalClient) WorkspaceAccessRequests(ctx context.Context) ([]WorkspaceAccessRequest, error) {
	return c.listWorkspaceAccessRequests(ctx, "/api/experimental/workspace-access-requests")
}

func (c *ExperimentalClient) listWorkspaceAccessRequests(ctx context.Context, path string) ([]WorkspaceAccessRequest, error) {
	res, err := c.Request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var requests []WorkspaceAccessRequest
	return requests, ReadBodyAsJSON(res, &requests)
}

// AcceptWorkspaceAccessRequest gives the requester access to the workspace
// for the duration they asked for. Only the workspace owner can accept.
func (c *ExperimentalClient) AcceptWorkspaceAccessRequest(ctx context.Context, id uuid.UUID) (WorkspaceAccessRequest, error) {
	return c.answerWorkspaceAccessRequest(ctx, id, "accept")
}

// DeclineWorkspaceAccessRequest refuses the request. Only the workspace
// owner can decline.
func (c *ExperimentalClient) DeclineWorkspaceAccessRequest(ctx context.Context, id uuid.UUID) (WorkspaceAccessRequest, error) {
	return c.answerWorkspaceAccessRequest(ctx, id, "decline")
}

// WithdrawWorkspaceAccessRequest takes back a request that is still
// waiting. Only the user who made it can withdraw it.
func (c *ExperimentalClient) WithdrawWorkspaceAccessRequest(ctx context.Context, id uuid.UUID) (WorkspaceAccessRequest, error) {
	return c.answerWorkspaceAccessRequest(ctx, id, "withdraw")
}

func (c *ExperimentalClient) answerWorkspaceAccessRequest(ctx context.Context, id uuid.UUID, answer string) (WorkspaceAccessRequest, error) {
	res, err := c.Request(ctx, http.MethodPost, fmt.Sprintf("/api/experimental/workspace-access-requests/%s/%s", id, answer), nil)
	if err != nil {
		return WorkspaceAccessRequest{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return WorkspaceAccessRequest{}, ReadBodyAsError(res)
	}
	var request WorkspaceAccessRequest
	return request, ReadBodyAsJSON(res, &request)
}
