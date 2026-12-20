package coderd

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/codersdk"
)

// @Summary Upsert workspace agent port share
// @Description Shares a port on one of a workspace's agents at the given `share_level`, or updates the share if the port is already shared.
// @Description The `port` must be from 9 to 65535, the `share_level` is `authenticated`, `organization`, or `public`, and the `protocol` is `http` or `https`.
// @Description Requires permission to update the workspace.
// @Description With a Premium license, the template's `max_port_share_level` limits the levels you can set.
// @ID upsert-workspace-agent-port-share
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags PortSharing
// @Param workspace path string true "Workspace ID." format(uuid)
// @Param request body codersdk.UpsertWorkspaceAgentPortShareRequest true "Port share to create or update. `agent_name` must name an agent in the workspace's latest build, and `port`, `share_level`, and `protocol` are as described above."
// @Success 200 {object} codersdk.WorkspaceAgentPortShare
// @Router /api/v2/workspaces/{workspace}/port-share [post]
func (api *API) postWorkspaceAgentPortShare(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspace := httpmw.WorkspaceParam(r)
	portSharer := *api.PortSharer.Load()
	var req codersdk.UpsertWorkspaceAgentPortShareRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if !req.ShareLevel.ValidPortShareLevel() {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Port sharing level not allowed.",
			Validations: []codersdk.ValidationError{
				{
					Field:  "share_level",
					Detail: "Port sharing level not allowed.",
				},
			},
		})
		return
	}

	if req.Port < 9 || req.Port > 65535 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Port must be between 9 and 65535.",
			Validations: []codersdk.ValidationError{
				{
					Field:  "port",
					Detail: "Port must be between 9 and 65535.",
				},
			},
		})
		return
	}
	if !req.Protocol.ValidPortProtocol() {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Port protocol not allowed.",
		})
		return
	}

	template, err := api.Database.GetTemplateByID(ctx, workspace.TemplateID)
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	err = portSharer.AuthorizedLevel(template, req.ShareLevel)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: err.Error(),
		})
		return
	}

	agents, err := api.Database.GetWorkspaceAgentsInLatestBuildByWorkspaceID(ctx, workspace.ID)
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	found := false
	for _, agent := range agents {
		if agent.Name == req.AgentName {
			found = true
			break
		}
	}
	if !found {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Agent not found.",
		})
		return
	}

	// Serialize writers of this share with a transaction-scoped advisory
	// lock so the audit entry records the row this request replaced. Under
	// the default READ COMMITTED isolation each statement takes a new
	// snapshot, so the read below sees any share committed by a writer that
	// held the lock before us. Requests for other shares do not contend.
	var old, share database.WorkspaceAgentPortShare
	err = api.Database.InTx(func(tx database.Store) error {
		err := tx.AcquireLock(ctx, database.LockIDWorkspaceAgentPortShare(workspace.ID, req.AgentName, req.Port))
		if err != nil {
			return xerrors.Errorf("acquire port share lock: %w", err)
		}
		old, err = tx.GetWorkspaceAgentPortShare(ctx, database.GetWorkspaceAgentPortShareParams{
			WorkspaceID: workspace.ID,
			AgentName:   req.AgentName,
			Port:        req.Port,
		})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		share, err = tx.UpsertWorkspaceAgentPortShare(ctx, database.UpsertWorkspaceAgentPortShareParams{
			WorkspaceID: workspace.ID,
			AgentName:   req.AgentName,
			Port:        req.Port,
			ShareLevel:  database.AppSharingLevel(req.ShareLevel),
			Protocol:    database.PortShareProtocol(req.Protocol),
		})
		return err
	}, nil)
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	action := database.AuditActionCreate
	if old.WorkspaceID == workspace.ID {
		action = database.AuditActionWrite
	}
	auditReq, commitAudit := api.initPortShareAudit(rw, r, workspace, share, action)
	defer commitAudit()
	auditReq.Old = old
	auditReq.New = share

	httpapi.Write(ctx, rw, http.StatusOK, convertPortShare(share))
}

// @Summary Get workspace agent port shares
// @Description Returns the ports that a workspace's agents share, ordered by port number, with each port's share level and protocol.
// @Description Requires permission to read the workspace.
// @ID get-workspace-agent-port-shares
// @Security CoderSessionToken
// @Produce json
// @Tags PortSharing
// @Param workspace path string true "Workspace ID." format(uuid)
// @Success 200 {object} codersdk.WorkspaceAgentPortShares
// @Router /api/v2/workspaces/{workspace}/port-share [get]
func (api *API) workspaceAgentPortShares(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspace := httpmw.WorkspaceParam(r)

	shares, err := api.Database.ListWorkspaceAgentPortShares(ctx, workspace.ID)
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.WorkspaceAgentPortShares{
		Shares: convertPortShares(shares),
	})
}

// @Summary Delete workspace agent port share
// @Description Stops sharing a port on one of a workspace's agents.
// @Description Returns `404` if the port isn't shared.
// @Description Requires permission to update the workspace.
// @ID delete-workspace-agent-port-share
// @Security CoderSessionToken
// @Accept json
// @Tags PortSharing
// @Param workspace path string true "Workspace ID." format(uuid)
// @Param request body codersdk.DeleteWorkspaceAgentPortShareRequest true "Port share to delete, identified by `agent_name` and `port`."
// @Success 200
// @Router /api/v2/workspaces/{workspace}/port-share [delete]
func (api *API) deleteWorkspaceAgentPortShare(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspace := httpmw.WorkspaceParam(r)
	var req codersdk.DeleteWorkspaceAgentPortShareRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	// DELETE ... RETURNING gives the removed row for the audit entry in one
	// statement. The lock orders this delete against concurrent upserts of
	// the same share, so an upsert never audits a row deleted under it.
	var share database.WorkspaceAgentPortShare
	err := api.Database.InTx(func(tx database.Store) error {
		err := tx.AcquireLock(ctx, database.LockIDWorkspaceAgentPortShare(workspace.ID, req.AgentName, req.Port))
		if err != nil {
			return xerrors.Errorf("acquire port share lock: %w", err)
		}
		share, err = tx.DeleteWorkspaceAgentPortShare(ctx, database.DeleteWorkspaceAgentPortShareParams{
			WorkspaceID: workspace.ID,
			AgentName:   req.AgentName,
			Port:        req.Port,
		})
		return err
	}, nil)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
				Message: "Port share not found.",
			})
			return
		}

		httpapi.InternalServerError(rw, err)
		return
	}

	auditReq, commitAudit := api.initPortShareAudit(rw, r, workspace, share, database.AuditActionDelete)
	defer commitAudit()
	auditReq.Old = share

	rw.WriteHeader(http.StatusOK)
}

func (api *API) initPortShareAudit(rw http.ResponseWriter, r *http.Request, workspace database.Workspace, share database.WorkspaceAgentPortShare, action database.AuditAction) (*audit.Request[database.WorkspaceAgentPortShare], func()) {
	return audit.InitRequest[database.WorkspaceAgentPortShare](rw, &audit.RequestParams{
		Audit:          *api.Auditor.Load(),
		Log:            api.Logger,
		Request:        r,
		OrganizationID: workspace.OrganizationID,
		Action:         action,
		AdditionalFields: struct {
			codersdk.WorkspaceAgentPortShare
			WorkspaceName  string `json:"workspace_name"`
			WorkspaceOwner string `json:"workspace_owner"`
		}{convertPortShare(share), workspace.Name, workspace.OwnerUsername},
	})
}

func convertPortShares(shares []database.WorkspaceAgentPortShare) []codersdk.WorkspaceAgentPortShare {
	converted := []codersdk.WorkspaceAgentPortShare{}
	for _, share := range shares {
		converted = append(converted, convertPortShare(share))
	}
	slices.SortFunc(converted, func(i, j codersdk.WorkspaceAgentPortShare) int {
		return (int)(i.Port - j.Port)
	})
	return converted
}

func convertPortShare(share database.WorkspaceAgentPortShare) codersdk.WorkspaceAgentPortShare {
	return codersdk.WorkspaceAgentPortShare{
		WorkspaceID: share.WorkspaceID,
		AgentName:   share.AgentName,
		Port:        share.Port,
		ShareLevel:  codersdk.WorkspaceAgentPortShareLevel(share.ShareLevel),
		Protocol:    codersdk.WorkspaceAgentPortShareProtocol(share.Protocol),
	}
}
