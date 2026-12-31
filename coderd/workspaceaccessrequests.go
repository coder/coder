package coderd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/shareexpiry"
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
	case strings.ContainsAny(reason, "\r\n"):
		// A reason on several lines can look like a separate part of the
		// notification the owner reads.
		validErrs = append(validErrs, codersdk.ValidationError{Field: "reason", Detail: "The reason must be on one line."})
	case len(reason) > workspaceAccessRequestReasonMaxLength:
		validErrs = append(validErrs, codersdk.ValidationError{Field: "reason", Detail: fmt.Sprintf("The reason must be at most %d characters.", workspaceAccessRequestReasonMaxLength)})
	}
	duration := time.Duration(req.DurationSeconds) * time.Second
	switch {
	case req.DurationSeconds <= 0:
		validErrs = append(validErrs, codersdk.ValidationError{Field: "duration_seconds", Detail: "The duration must be more than zero."})
	case duration > WorkspaceShareMaxDuration:
		validErrs = append(validErrs, codersdk.ValidationError{Field: "duration_seconds", Detail: fmt.Sprintf("The duration is longer than the maximum of %s.", humanDuration(WorkspaceShareMaxDuration))})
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

	api.auditWorkspaceAccess(ctx, r, workspace.WorkspaceTable(), workspace.WorkspaceTable(), shareexpiry.AuditFields{
		Event:           shareexpiry.EventRequested,
		UserID:          request.RequesterID,
		RequestID:       request.ID,
		Reason:          request.Reason,
		DurationSeconds: converted[0].DurationSeconds,
	})
	api.notifyWorkspaceAccess(ctx, workspace.OwnerID, notifications.TemplateWorkspaceAccessRequested, workspace, map[string]string{
		"requester": converted[0].RequesterName,
		"duration":  humanDuration(duration),
		"reason":    request.Reason,
		// The owner answers with this ID. Nothing else in the notification
		// leads to the request.
		"access_request_id": request.ID.String(),
	})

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

// removedShareUsers returns the users the update removes from the share
// list.
func removedShareUsers(req codersdk.UpdateWorkspaceACL) []uuid.UUID {
	removed := []uuid.UUID{}
	for id, role := range req.UserRoles {
		if role != codersdk.WorkspaceRoleDeleted {
			continue
		}
		if userID, err := uuid.Parse(id); err == nil {
			removed = append(removed, userID)
		}
	}
	return removed
}

// replacedShareUsers returns the users a share update writes an entry for.
// A new entry replaces whatever entry the user had.
func replacedShareUsers(req codersdk.UpdateWorkspaceACL) []uuid.UUID {
	replaced := []uuid.UUID{}
	for id, role := range req.UserRoles {
		if role == codersdk.WorkspaceRoleDeleted {
			continue
		}
		if userID, err := uuid.Parse(id); err == nil {
			replaced = append(replaced, userID)
		}
	}
	return replaced
}

// endRequestedShares records on accepted requests that their access ended
// before its end time, for the given cause. A nil list of requesters means
// all of them.
func (api *API) endRequestedShares(ctx context.Context, tx database.Store, workspaceID uuid.UUID, requesters []uuid.UUID, cause database.WorkspaceShareEndCause) ([]database.WorkspaceAccessRequest, error) {
	if !api.Experiments.Enabled(codersdk.ExperimentWorkspaceAccessRequests) {
		return nil, nil
	}
	if requesters != nil && len(requesters) == 0 {
		return nil, nil
	}
	ended, err := tx.EndWorkspaceAccessRequestShares(ctx, database.EndWorkspaceAccessRequestSharesParams{
		WorkspaceID:   workspaceID,
		AllRequesters: requesters == nil,
		RequesterIds:  requesters,
		EndedAt:       sql.NullTime{Time: dbtime.Now(), Valid: true},
		Cause:         database.NullWorkspaceShareEndCause{WorkspaceShareEndCause: cause, Valid: true},
	})
	if err != nil {
		return nil, xerrors.Errorf("end requested shares: %w", err)
	}
	return ended, nil
}

// auditEndedShares records that requested access was taken back or replaced
// early. The share list change itself is already in the audit entry of the
// call that changed the entry.
func (api *API) auditEndedShares(ctx context.Context, r *http.Request, workspace database.WorkspaceTable, ended []database.WorkspaceAccessRequest) {
	for _, request := range ended {
		api.auditWorkspaceAccess(ctx, r, workspace, workspace, shareexpiry.AuditFields{
			Event:     shareexpiry.EventShareEnded,
			Cause:     string(request.ShareEndCause.WorkspaceShareEndCause),
			UserID:    request.RequesterID,
			RequestID: request.ID,
			ExpiresAt: request.ShareExpiresAt.Time,
		})
	}
}

// auditWorkspaceAccess writes one audit entry on the workspace for an
// access event, with the caller as the user.
func (api *API) auditWorkspaceAccess(ctx context.Context, r *http.Request, old, updated database.WorkspaceTable, fields shareexpiry.AuditFields) {
	api.WorkspaceAccessMetrics.Count(fields)
	api.Logger.Info(ctx, "workspace access event",
		slog.F("event", fields.Event),
		slog.F("cause", fields.Cause),
		slog.F("workspace_id", updated.ID),
		slog.F("organization_id", updated.OrganizationID),
		slog.F("workspace_owner_id", updated.OwnerID),
		slog.F("user_id", fields.UserID),
		// The request logger already uses request_id for the HTTP request.
		slog.F("access_request_id", fields.RequestID),
	)
	audit.BackgroundAudit(ctx, &audit.BackgroundAuditParams[database.WorkspaceTable]{
		Audit:            *api.Auditor.Load(),
		Log:              api.Logger,
		UserID:           httpmw.APIKey(r).UserID,
		RequestID:        httpmw.RequestID(r),
		Time:             dbtime.Now(),
		Status:           http.StatusOK,
		Action:           database.AuditActionWrite,
		OrganizationID:   updated.OrganizationID,
		IP:               r.RemoteAddr,
		UserAgent:        r.UserAgent(),
		AdditionalFields: shareexpiry.MarshalAuditFields(fields),
		Old:              old,
		New:              updated,
	})
}

// notifyWorkspaceAccess tells one user about a request. A failure is
// logged and does not fail the call, because the request itself is stored.
func (api *API) notifyWorkspaceAccess(ctx context.Context, userID, template uuid.UUID, workspace database.Workspace, labels map[string]string) {
	labels["workspace"] = workspace.Name
	labels["workspace_owner"] = workspace.OwnerUsername
	_, err := api.NotificationsEnqueuer.Enqueue(
		//nolint:gocritic // Only the notifier may create notification messages.
		dbauthz.AsNotifier(ctx),
		userID, template, labels, "api-workspace-access-requests",
		workspace.ID, workspace.OwnerID, workspace.OrganizationID,
	)
	if err != nil {
		api.Logger.Warn(ctx, "notify about a workspace access request", slog.F("workspace_id", workspace.ID), slog.Error(err))
	}
}

// humanDuration writes a duration the way a notification or an error message
// should read.
func humanDuration(d time.Duration) string {
	plural := func(n int64, unit string) string {
		if n == 1 {
			return fmt.Sprintf("1 %s", unit)
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	if d >= time.Hour && d%time.Hour == 0 {
		return plural(int64(d/time.Hour), "hour")
	}
	return plural(int64(d.Round(time.Minute)/time.Minute), "minute")
}

// @Summary Accept a workspace access request
// @Description Gives the requester access to the workspace for the time they asked
// @Description for, counted from this call. Only the workspace owner can accept, and
// @Description only while the request is waiting.
// @ID accept-a-workspace-access-request
// @Security CoderSessionToken
// @Produce json
// @Tags Workspaces
// @Param request path string true "Access request ID" format(uuid)
// @Success 200 {object} codersdk.WorkspaceAccessRequest
// @Router /api/experimental/workspace-access-requests/{request}/accept [post]
func (api *API) acceptWorkspaceAccessRequest(rw http.ResponseWriter, r *http.Request) {
	api.answerWorkspaceAccessRequest(rw, r, database.WorkspaceAccessRequestStatusAccepted)
}

// @Summary Decline a workspace access request
// @Description Refuses a waiting access request. Only the workspace owner can
// @Description decline. The requester gets no access and can ask again.
// @ID decline-a-workspace-access-request
// @Security CoderSessionToken
// @Produce json
// @Tags Workspaces
// @Param request path string true "Access request ID" format(uuid)
// @Success 200 {object} codersdk.WorkspaceAccessRequest
// @Router /api/experimental/workspace-access-requests/{request}/decline [post]
func (api *API) declineWorkspaceAccessRequest(rw http.ResponseWriter, r *http.Request) {
	api.answerWorkspaceAccessRequest(rw, r, database.WorkspaceAccessRequestStatusDeclined)
}

// @Summary Withdraw a workspace access request
// @Description Takes back an access request that is still waiting. Only the user who
// @Description made the request can withdraw it.
// @ID withdraw-a-workspace-access-request
// @Security CoderSessionToken
// @Produce json
// @Tags Workspaces
// @Param request path string true "Access request ID" format(uuid)
// @Success 200 {object} codersdk.WorkspaceAccessRequest
// @Router /api/experimental/workspace-access-requests/{request}/withdraw [post]
func (api *API) withdrawWorkspaceAccessRequest(rw http.ResponseWriter, r *http.Request) {
	api.answerWorkspaceAccessRequest(rw, r, database.WorkspaceAccessRequestStatusWithdrawn)
}

func (api *API) answerWorkspaceAccessRequest(rw http.ResponseWriter, r *http.Request, status database.WorkspaceAccessRequestStatus) {
	var (
		ctx    = r.Context()
		apiKey = httpmw.APIKey(r)
	)

	id, err := uuid.Parse(chi.URLParam(r, "request"))
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid access request ID.",
			Detail:  err.Error(),
		})
		return
	}
	request, err := api.Database.GetWorkspaceAccessRequestByID(ctx, id)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	workspace, err := api.Database.GetWorkspaceByID(ctx, request.WorkspaceID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	// An admin can share any workspace, so the permission check alone
	// would let the admin accept their own request.
	if status == database.WorkspaceAccessRequestStatusWithdrawn {
		if request.RequesterID != apiKey.UserID {
			httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
				Message: "Only the user who made this request can withdraw it.",
			})
			return
		}
	} else if workspace.OwnerID != apiKey.UserID {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "Only the owner of this workspace can answer this request.",
		})
		return
	}

	accept := status == database.WorkspaceAccessRequestStatusAccepted
	if accept && workspace.Deleted {
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "This workspace was deleted, so the request cannot be accepted.",
		})
		return
	}
	if accept && !api.allowWorkspaceSharing(ctx, rw, workspace.OrganizationID) {
		return
	}

	now := dbtime.Now()
	// The time counts from the answer, not from the request, so the
	// requester gets all of it however long the owner took.
	arg := database.AnswerWorkspaceAccessRequestParams{
		ID:             request.ID,
		Status:         status,
		AnsweredAt:     sql.NullTime{Time: now, Valid: true},
		AnsweredBy:     uuid.NullUUID{UUID: apiKey.UserID, Valid: true},
		ShareExpiresAt: sql.NullTime{Time: now.Add(time.Duration(request.Duration)), Valid: accept},
	}

	before := workspace.WorkspaceTable()
	err = api.Database.InTx(func(tx database.Store) error {
		var err error
		request, err = tx.AnswerWorkspaceAccessRequest(ctx, arg)
		if err != nil {
			return err
		}
		if !accept {
			return nil
		}
		workspace, err = tx.GetWorkspaceByID(ctx, request.WorkspaceID)
		if err != nil {
			return xerrors.Errorf("get workspace: %w", err)
		}
		before = workspace.WorkspaceTable()
		// The map is copied so the audit entry can show the list before
		// and after.
		acl := make(database.WorkspaceACL, len(workspace.UserACL)+1)
		for id, entry := range workspace.UserACL {
			acl[id] = entry
		}
		acl[request.RequesterID.String()] = database.WorkspaceACLEntry{
			Permissions: db2sdk.WorkspaceRoleActions(codersdk.WorkspaceRoleUse),
			ExpiresAt:   arg.ShareExpiresAt.Time,
		}
		workspace.UserACL = acl
		err = tx.UpdateWorkspaceACLByID(ctx, database.UpdateWorkspaceACLByIDParams{
			ID:       workspace.ID,
			UserACL:  workspace.UserACL,
			GroupACL: workspace.GroupACL,
		})
		if err != nil {
			return xerrors.Errorf("update share list: %w", err)
		}
		return nil
	}, nil)
	if errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "This request is no longer waiting for an answer.",
		})
		return
	}
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	fields := shareexpiry.AuditFields{
		UserID:    request.RequesterID,
		RequestID: request.ID,
	}
	switch status {
	case database.WorkspaceAccessRequestStatusAccepted:
		fields.Event = shareexpiry.EventAccepted
		fields.ExpiresAt = request.ShareExpiresAt.Time
		api.notifyWorkspaceAccess(ctx, request.RequesterID, notifications.TemplateWorkspaceAccessRequestAccepted, workspace, map[string]string{
			"duration": humanDuration(time.Duration(request.Duration)),
		})
	case database.WorkspaceAccessRequestStatusDeclined:
		fields.Event = shareexpiry.EventDeclined
		api.notifyWorkspaceAccess(ctx, request.RequesterID, notifications.TemplateWorkspaceAccessRequestDeclined, workspace, map[string]string{})
	default:
		// The owner is not told about a withdrawal. The request leaves
		// their list.
		fields.Event = shareexpiry.EventWithdrawn
	}
	api.auditWorkspaceAccess(ctx, r, before, workspace.WorkspaceTable(), fields)

	converted, err := api.convertWorkspaceAccessRequests(ctx, []database.WorkspaceAccessRequest{request})
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, converted[0])
}
