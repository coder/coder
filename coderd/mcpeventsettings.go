package coderd

import (
	"fmt"
	"net/http"
	"slices"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

// @Summary Get organization MCP event settings
// @ID get-organization-mcp-event-settings
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Success 200 {object} codersdk.OrganizationMCPEventSettings
// @Router /api/experimental/organizations/{organization}/mcp-event-settings [get]
// @x-apidocgen {"skip": true}
func (api *API) getOrganizationMCPEventSettings(rw http.ResponseWriter, r *http.Request) { //nolint:revive // Method name matches route.
	organization := httpmw.OrganizationParam(r)
	httpapi.Write(r.Context(), rw, http.StatusOK, organizationMCPEventSettings(organization))
}

// @Summary Update organization MCP event settings
// @ID update-organization-mcp-event-settings
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param request body codersdk.UpdateOrganizationMCPEventSettingsRequest true "Update organization MCP event settings request"
// @Success 200 {object} codersdk.OrganizationMCPEventSettings
// @Router /api/experimental/organizations/{organization}/mcp-event-settings [put]
// @x-apidocgen {"skip": true}
func (api *API) putOrganizationMCPEventSettings(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		organization      = httpmw.OrganizationParam(r)
		auditor           = api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.Organization](rw, &audit.RequestParams{
			Audit:          *auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: organization.ID,
		})
	)
	defer commitAudit()
	aReq.Old = organization
	if !api.Authorize(r, policy.ActionUpdate, organization) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.UpdateOrganizationMCPEventSettingsRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	var validations []codersdk.ValidationError
	for _, name := range req.EnabledEventTypes {
		if _, ok := mcp.LookupEventType(name); !ok {
			validations = append(validations, codersdk.ValidationError{
				Field:  "enabled_event_types",
				Detail: fmt.Sprintf("Unknown MCP event type %q.", name),
			})
		}
	}
	if len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid request to update organization MCP event settings.",
			Validations: validations,
		})
		return
	}
	// Store the types in catalog order without repeats, so that equal
	// settings compare equal in the audit log.
	enabled := []string{}
	for _, et := range mcp.EventCatalog {
		if slices.Contains(req.EnabledEventTypes, et.Name) {
			enabled = append(enabled, et.Name)
		}
	}

	updated, err := api.Database.UpdateOrganizationMCPEventTypes(ctx, database.UpdateOrganizationMCPEventTypesParams{
		ID:            organization.ID,
		MCPEventTypes: enabled,
		UpdatedAt:     dbtime.Now(),
	})
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	aReq.New = updated

	httpapi.Write(ctx, rw, http.StatusOK, organizationMCPEventSettings(updated))
}

// @Summary Get organization MCP event preferences for a member
// @ID get-organization-mcp-event-preferences-for-a-member
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param user path string true "User ID, name, or me"
// @Success 200 {object} codersdk.OrganizationMCPEventPreferences
// @Router /api/experimental/organizations/{organization}/members/{user}/mcp-event-preferences [get]
// @x-apidocgen {"skip": true}
func (api *API) getOrganizationMCPEventPreferences(rw http.ResponseWriter, r *http.Request) { //nolint:revive // Method name matches route.
	var (
		ctx          = r.Context()
		organization = httpmw.OrganizationParam(r)
		member       = httpmw.OrganizationMemberParam(r)
	)
	optedIn, err := api.Database.GetOrganizationMemberMCPEventTypes(ctx, database.GetOrganizationMemberMCPEventTypesParams{
		OrganizationID: member.OrganizationID,
		UserID:         member.UserID,
	})
	if err != nil {
		if httpapi.Is404Error(err) {
			httpapi.ResourceNotFound(rw)
			return
		}
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, organizationMCPEventPreferences(organization, optedIn))
}

// @Summary Update organization MCP event preferences for a member
// @ID update-organization-mcp-event-preferences-for-a-member
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param user path string true "User ID, name, or me"
// @Param request body codersdk.UpdateOrganizationMCPEventPreferencesRequest true "Update organization MCP event preferences request"
// @Success 200 {object} codersdk.OrganizationMCPEventPreferences
// @Router /api/experimental/organizations/{organization}/members/{user}/mcp-event-preferences [patch]
// @x-apidocgen {"skip": true}
func (api *API) patchOrganizationMCPEventPreferences(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx          = r.Context()
		organization = httpmw.OrganizationParam(r)
		member       = httpmw.OrganizationMemberParam(r)
	)
	if !api.Authorize(r, policy.ActionUpdatePersonal, rbac.ResourceUserObject(member.UserID)) {
		httpapi.ResourceNotFound(rw)
		return
	}

	var req codersdk.UpdateOrganizationMCPEventPreferencesRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if len(req.EventTypes) == 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid request to update organization MCP event preferences.",
			Detail:  "Set at least one entry in event_types.",
		})
		return
	}
	names := make([]string, 0, len(req.EventTypes))
	for name := range req.EventTypes {
		names = append(names, name)
	}
	slices.Sort(names)
	var validations []codersdk.ValidationError
	for _, name := range names {
		if _, ok := mcp.LookupEventType(name); !ok {
			validations = append(validations, codersdk.ValidationError{
				Field:  "event_types." + name,
				Detail: fmt.Sprintf("Unknown MCP event type %q.", name),
			})
		}
	}
	if len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid request to update organization MCP event preferences.",
			Validations: validations,
		})
		return
	}
	for _, name := range names {
		if req.EventTypes[name] && !slices.Contains(organization.MCPEventTypes, name) {
			httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
				Message: fmt.Sprintf("This organization does not record %s events.", name),
				Detail:  "An organization admin must turn the event type on first.",
			})
			return
		}
	}

	err := api.Database.InTx(func(tx database.Store) error {
		for _, name := range names {
			if req.EventTypes[name] {
				err := tx.InsertOrganizationMemberMCPEventType(ctx, database.InsertOrganizationMemberMCPEventTypeParams{
					OrganizationID: member.OrganizationID,
					UserID:         member.UserID,
					EventType:      name,
				})
				if err != nil {
					return xerrors.Errorf("insert organization member MCP event type: %w", err)
				}
				continue
			}
			err := tx.DeleteOrganizationMemberMCPEventType(ctx, database.DeleteOrganizationMemberMCPEventTypeParams{
				OrganizationID: member.OrganizationID,
				UserID:         member.UserID,
				EventType:      name,
			})
			if err != nil {
				return xerrors.Errorf("delete organization member MCP event type: %w", err)
			}
		}
		return nil
	}, nil)
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}

	optedIn, err := api.Database.GetOrganizationMemberMCPEventTypes(ctx, database.GetOrganizationMemberMCPEventTypesParams{
		OrganizationID: member.OrganizationID,
		UserID:         member.UserID,
	})
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, organizationMCPEventPreferences(organization, optedIn))
}

func organizationMCPEventSettings(organization database.Organization) codersdk.OrganizationMCPEventSettings {
	settings := codersdk.OrganizationMCPEventSettings{
		EventTypes: make([]codersdk.OrganizationMCPEventType, 0, len(mcp.EventCatalog)),
	}
	for _, et := range mcp.EventCatalog {
		settings.EventTypes = append(settings.EventTypes, codersdk.OrganizationMCPEventType{
			Name:        et.Name,
			Group:       et.Group,
			Description: et.Description,
			Enabled:     slices.Contains(organization.MCPEventTypes, et.Name),
		})
	}
	return settings
}

func organizationMCPEventPreferences(organization database.Organization, optedIn []string) codersdk.OrganizationMCPEventPreferences {
	prefs := codersdk.OrganizationMCPEventPreferences{
		EventTypes: make([]codersdk.OrganizationMCPEventPreference, 0, len(mcp.EventCatalog)),
	}
	for _, et := range mcp.EventCatalog {
		prefs.EventTypes = append(prefs.EventTypes, codersdk.OrganizationMCPEventPreference{
			Name:                  et.Name,
			Group:                 et.Group,
			Description:           et.Description,
			EnabledByOrganization: slices.Contains(organization.MCPEventTypes, et.Name),
			Enabled:               slices.Contains(optedIn, et.Name),
		})
	}
	return prefs
}
