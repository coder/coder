package coderd

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

// workspaceAccessRequestReasonMaxLength keeps a reason short enough to show
// in a notification.
const workspaceAccessRequestReasonMaxLength = 500

// @Summary Ask for access to a workspace
// @Description Asks the owner of a workspace for access to it for a limited time.
// @Description Use it when owner workspace access is disabled and an admin needs to
// @Description connect to a workspace they do not own. The request gives no access
// @Description until the workspace owner accepts it.
// @ID ask-for-access-to-a-workspace
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Workspaces
// @Param workspace path string true "Workspace ID" format(uuid)
// @Param request body codersdk.CreateWorkspaceAccessRequest true "Access request"
// @Success 201 {object} codersdk.WorkspaceAccessRequest
// @Router /api/experimental/workspaces/{workspace}/access-requests [post]
func (api *API) postWorkspaceAccessRequest(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx       = r.Context()
		workspace = httpmw.WorkspaceParam(r)
		apiKey    = httpmw.APIKey(r)
	)

	var req codersdk.CreateWorkspaceAccessRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if !api.allowWorkspaceSharing(ctx, rw, workspace.OrganizationID) {
		return
	}

	if workspace.OwnerID == apiKey.UserID {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "You cannot ask for access to your own workspace.",
		})
		return
	}

	// Only a role gives share on every workspace in an organization.
	// Owning a workspace does not, so members cannot ask.
	if !api.Authorize(r, policy.ActionShare, rbac.ResourceWorkspace.InOrg(workspace.OrganizationID)) {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "You are not allowed to ask for access to workspaces in this organization.",
		})
		return
	}

	var validErrs []codersdk.ValidationError
	reason := strings.TrimSpace(req.Reason)
	switch {
	case reason == "":
		validErrs = append(validErrs, codersdk.ValidationError{Field: "reason", Detail: "A reason is required."})
	case len(reason) > workspaceAccessRequestReasonMaxLength:
		validErrs = append(validErrs, codersdk.ValidationError{Field: "reason", Detail: fmt.Sprintf("The reason must be at most %d characters.", workspaceAccessRequestReasonMaxLength)})
	}
	duration := time.Duration(req.DurationSeconds) * time.Second
	switch {
	case req.DurationSeconds <= 0:
		validErrs = append(validErrs, codersdk.ValidationError{Field: "duration_seconds", Detail: "The duration must be more than zero."})
	case duration > WorkspaceShareMaxDuration:
		validErrs = append(validErrs, codersdk.ValidationError{Field: "duration_seconds", Detail: fmt.Sprintf("The duration is longer than the maximum of %s.", WorkspaceShareMaxDuration)})
	}
	if len(validErrs) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid access request.",
			Validations: validErrs,
		})
		return
	}

	request, err := api.Database.InsertWorkspaceAccessRequest(ctx, database.InsertWorkspaceAccessRequestParams{
		ID:             uuid.New(),
		WorkspaceID:    workspace.ID,
		OrganizationID: workspace.OrganizationID,
		RequesterID:    apiKey.UserID,
		Reason:         reason,
		Duration:       int64(duration),
		CreatedAt:      dbtime.Now(),
	})
	if database.IsUniqueViolation(err, database.UniqueWorkspaceAccessRequestsOneOpen) {
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "You already have a request or access for this workspace.",
		})
		return
	}
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	converted, err := api.convertWorkspaceAccessRequests(ctx, []database.WorkspaceAccessRequest{request})
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusCreated, converted[0])
}

// @Summary List access requests for a workspace
// @Description Lists every access request made for one workspace, newest first.
// @Description Use it to show the workspace owner who asked for access and why.
// @ID list-access-requests-for-a-workspace
// @Security CoderSessionToken
// @Produce json
// @Tags Workspaces
// @Param workspace path string true "Workspace ID" format(uuid)
// @Success 200 {array} codersdk.WorkspaceAccessRequest
// @Router /api/experimental/workspaces/{workspace}/access-requests [get]
func (api *API) workspaceAccessRequestsByWorkspace(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx       = r.Context()
		workspace = httpmw.WorkspaceParam(r)
	)

	requests, err := api.Database.GetWorkspaceAccessRequestsByWorkspaceID(ctx, workspace.ID)
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	api.writeWorkspaceAccessRequests(ctx, rw, requests)
}

// @Summary List my workspace access requests
// @Description Lists the access requests the caller made and the requests made for
// @Description workspaces the caller owns, newest first.
// @ID list-my-workspace-access-requests
// @Security CoderSessionToken
// @Produce json
// @Tags Workspaces
// @Success 200 {array} codersdk.WorkspaceAccessRequest
// @Router /api/experimental/workspace-access-requests [get]
func (api *API) workspaceAccessRequests(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	requests, err := api.Database.GetWorkspaceAccessRequestsForUser(ctx, httpmw.APIKey(r).UserID)
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	api.writeWorkspaceAccessRequests(ctx, rw, requests)
}

func (api *API) writeWorkspaceAccessRequests(ctx context.Context, rw http.ResponseWriter, requests []database.WorkspaceAccessRequest) {
	converted, err := api.convertWorkspaceAccessRequests(ctx, requests)
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, converted)
}

// convertWorkspaceAccessRequests adds the workspace and requester names.
//
// The caller was already allowed to read these requests. The names are read
// as the system because the workspace owner cannot read the requester's
// user record, and the requester cannot always read the workspace.
func (api *API) convertWorkspaceAccessRequests(ctx context.Context, requests []database.WorkspaceAccessRequest) ([]codersdk.WorkspaceAccessRequest, error) {
	//nolint:gocritic // See the function comment.
	sysCtx := dbauthz.AsSystemRestricted(ctx)
	workspaces := map[uuid.UUID]database.Workspace{}
	requesters := map[uuid.UUID]database.User{}
	converted := make([]codersdk.WorkspaceAccessRequest, 0, len(requests))
	for _, request := range requests {
		workspace, ok := workspaces[request.WorkspaceID]
		if !ok {
			var err error
			workspace, err = api.Database.GetWorkspaceByID(sysCtx, request.WorkspaceID)
			if err != nil {
				return nil, err
			}
			workspaces[request.WorkspaceID] = workspace
		}
		requester, ok := requesters[request.RequesterID]
		if !ok {
			var err error
			requester, err = api.Database.GetUserByID(sysCtx, request.RequesterID)
			if err != nil {
				return nil, err
			}
			requesters[request.RequesterID] = requester
		}

		out := codersdk.WorkspaceAccessRequest{
			ID:               request.ID,
			OrganizationID:   request.OrganizationID,
			WorkspaceID:      request.WorkspaceID,
			WorkspaceName:    workspace.Name,
			WorkspaceOwnerID: workspace.OwnerID,
			RequesterID:      request.RequesterID,
			RequesterName:    requester.Username,
			Reason:           request.Reason,
			DurationSeconds:  int64(time.Duration(request.Duration) / time.Second),
			Status:           codersdk.WorkspaceAccessRequestStatus(request.Status),
			CreatedAt:        request.CreatedAt,
		}
		if request.AnsweredAt.Valid {
			out.AnsweredAt = &request.AnsweredAt.Time
		}
		if request.ShareExpiresAt.Valid {
			out.ShareExpiresAt = &request.ShareExpiresAt.Time
		}
		if request.ShareEndedAt.Valid {
			out.ShareEndedAt = &request.ShareEndedAt.Time
		}
		if request.ShareEndCause.Valid {
			out.ShareEndCause = codersdk.WorkspaceShareEndCause(request.ShareEndCause.WorkspaceShareEndCause)
		}
		converted = append(converted, out)
	}
	return converted, nil
}
