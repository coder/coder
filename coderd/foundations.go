package coderd

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationshttp"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
)

// registerExperimentalOrganizationFoundationRoutes mounts the Foundations
// routes of an organization; r must already extract the organization
// parameter.
func (api *API) registerExperimentalOrganizationFoundationRoutes(r chi.Router) {
	r.Route("/foundations", func(r chi.Router) {
		r.Use(httpmw.RequireExperiment(api.Experiments, codersdk.ExperimentFoundations))
		r.Get("/", api.foundationsByOrganization)
		r.Post("/", api.postFoundation)
		r.Route("/{foundation}", func(r chi.Router) {
			r.Use(httpmw.ExtractFoundationParam(api.Database))
			r.Get("/", api.foundation)
			r.Patch("/", api.patchFoundation)
			r.Delete("/", api.deleteFoundation)
			r.Get("/versions", api.foundationVersions)
			r.Post("/versions", api.postFoundationVersion)
			r.Route("/versions/{version}", func(r chi.Router) {
				r.Use(httpmw.ExtractFoundationVersionParam(api.Database))
				r.Get("/", api.foundationVersion)
			})
			r.Post("/plan", api.postFoundationPlan)
			r.Post("/apply", api.postFoundationApply)
			r.Post("/destroy", api.postFoundationDestroy)
			r.Get("/builds", api.foundationBuilds)
			r.Route("/builds/{build}", func(r chi.Router) {
				r.Use(httpmw.ExtractFoundationBuildParam(api.Database))
				r.Get("/", api.foundationBuild)
				r.Get("/logs", api.foundationBuildLogs)
				r.Get("/state", api.foundationBuildState)
				r.Patch("/cancel", api.patchFoundationBuildCancel)
			})
			r.Get("/state", api.foundationState)
			r.Put("/state", api.putFoundationState)
		})
	})
}

// @Summary List foundations
// @ID list-foundations
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Success 200 {array} codersdk.Foundation
// @Router /api/experimental/organizations/{organization}/foundations [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationsByOrganization(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx          = r.Context()
		organization = httpmw.OrganizationParam(r)
	)

	rows, err := api.Database.GetFoundationsByOrganizationID(ctx, database.GetFoundationsByOrganizationIDParams{
		OrganizationID: organization.ID,
		Deleted:        false,
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get foundations: %w", err))
		return
	}
	apiFoundations := make([]codersdk.Foundation, 0, len(rows))
	if len(rows) == 0 {
		httpapi.Write(ctx, rw, http.StatusOK, apiFoundations)
		return
	}

	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	summaries, err := foundations.Summaries(ctx, api.Database, ids)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	for _, row := range rows {
		summary, ok := summaries[row.ID]
		if !ok {
			// The foundation was listed and can no longer be read.
			continue
		}
		apiFoundations = append(apiFoundations, convertFoundation(row, summary))
	}
	httpapi.Write(ctx, rw, http.StatusOK, apiFoundations)
}

// @Summary Create foundation
// @ID create-foundation
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param request body codersdk.CreateFoundationRequest true "Create foundation request"
// @Success 201 {object} codersdk.Foundation
// @Router /api/experimental/organizations/{organization}/foundations [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		organization      = httpmw.OrganizationParam(r)
		apiKey            = httpmw.APIKey(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, &audit.RequestParams{
			Audit:          auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionCreate,
			OrganizationID: organization.ID,
		})
	)
	defer commitAudit()

	if !api.Authorize(r, policy.ActionCreate, rbac.ResourceFoundation.InOrg(organization.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.CreateFoundationRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if err := checkFoundationName(req.Name); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if err := foundations.CheckTexts(req.DisplayName, req.Description, req.Icon); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if err := foundations.CheckProvisionerTags(req.ProvisionerTags); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}

	now := dbtime.Now()
	foundation, err := api.Database.InsertFoundation(ctx, database.InsertFoundationParams{
		ID:              uuid.New(),
		CreatedAt:       now,
		UpdatedAt:       now,
		OrganizationID:  organization.ID,
		Name:            req.Name,
		DisplayName:     req.DisplayName,
		Description:     req.Description,
		Icon:            req.Icon,
		Provisioner:     database.ProvisionerTypeTerraform,
		ProvisionerTags: storedProvisionerTags(req.ProvisionerTags),
		CreatedBy:       apiKey.UserID,
	})
	if database.IsUniqueViolation(err, database.UniqueFoundationsOrganizationIDNameIndex) {
		foundationshttp.WriteError(ctx, rw, foundations.NameTakenError{Name: req.Name})
		return
	}
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("insert foundation: %w", err))
		return
	}
	aReq.New = foundation

	// A foundation that was just created has no version and no build.
	httpapi.Write(ctx, rw, http.StatusCreated, convertFoundation(foundation, foundations.Summary{FoundationID: foundation.ID}))
}

// @Summary Get foundation
// @ID get-foundation
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Success 200 {object} codersdk.Foundation
// @Router /api/experimental/organizations/{organization}/foundations/{foundation} [get]
// @x-apidocgen {"skip": true}
func (api *API) foundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		foundation = httpmw.FoundationParam(r)
	)

	summary, err := foundations.SummaryByID(ctx, api.Database, foundation.ID)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	apiFoundation := convertFoundation(foundation, summary)

	outputs, err := summary.PublishedOutputs(ctx, api.Database)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	apiFoundation.Outputs = convertFoundationOutputs(outputs)

	// Every template that is attached to the foundation or has workspaces
	// that depend on it is listed, with its name.
	templates, err := api.Database.GetFoundationDependentWorkspaceCountsByTemplate(ctx, foundation.ID)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get dependent workspace counts: %w", err))
		return
	}
	apiFoundation.Templates = convertFoundationTemplates(templates)

	httpapi.Write(ctx, rw, http.StatusOK, apiFoundation)
}

// @Summary Update foundation
// @ID update-foundation
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param request body codersdk.UpdateFoundationRequest true "Update foundation request"
// @Success 200 {object} codersdk.Foundation
// @Router /api/experimental/organizations/{organization}/foundations/{foundation} [patch]
// @x-apidocgen {"skip": true}
func (api *API) patchFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		foundation        = httpmw.FoundationParam(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, &audit.RequestParams{
			Audit:          auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: foundation.OrganizationID,
		})
	)
	defer commitAudit()
	aReq.Old = foundation

	if !api.Authorize(r, policy.ActionUpdate, foundation) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.UpdateFoundationRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if req.Name != nil {
		if err := checkFoundationName(*req.Name); err != nil {
			foundationshttp.WriteError(ctx, rw, err)
			return
		}
	}
	if err := foundations.CheckTexts(ptr.NilToEmpty(req.DisplayName), ptr.NilToEmpty(req.Description), ptr.NilToEmpty(req.Icon)); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if req.ProvisionerTags != nil {
		if err := foundations.CheckProvisionerTags(*req.ProvisionerTags); err != nil {
			foundationshttp.WriteError(ctx, rw, err)
			return
		}
	}

	var (
		updated database.Foundation
		summary foundations.Summary
	)
	err := foundations.WithLock(ctx, api.Database, api.Authorizer, foundation, policy.ActionUpdate, func(tx database.Store, locked *foundations.Locked) error {
		// The settings that the request does not name are kept as they are
		// now, so they are read from the locked row.
		current := locked.Foundation()
		aReq.Old = current
		updated = current

		if req.PreventDestroyWithWorkspaces != nil {
			if err := locked.CheckDestroyProtectionChange(ctx, *req.PreventDestroyWithWorkspaces); err != nil {
				return err
			}
		}

		var err error
		meta := database.UpdateFoundationMetaByIDParams{
			ID:              current.ID,
			UpdatedAt:       dbtime.Now(),
			Name:            current.Name,
			DisplayName:     current.DisplayName,
			Description:     current.Description,
			Icon:            current.Icon,
			ProvisionerTags: current.ProvisionerTags,
		}
		if req.Name != nil {
			meta.Name = *req.Name
		}
		if req.DisplayName != nil {
			meta.DisplayName = *req.DisplayName
		}
		if req.Description != nil {
			meta.Description = *req.Description
		}
		if req.Icon != nil {
			meta.Icon = *req.Icon
		}
		if req.ProvisionerTags != nil {
			meta.ProvisionerTags = storedProvisionerTags(*req.ProvisionerTags)
		}
		if meta.Name != current.Name {
			if err := checkFoundationNameFree(ctx, tx, current, meta.Name); err != nil {
				return err
			}
		}
		metaChanged := meta.Name != current.Name ||
			meta.DisplayName != current.DisplayName ||
			meta.Description != current.Description ||
			meta.Icon != current.Icon ||
			!maps.Equal(meta.ProvisionerTags, current.ProvisionerTags)
		if metaChanged {
			updated, err = tx.UpdateFoundationMetaByID(ctx, meta)
			if err != nil {
				return xerrors.Errorf("update foundation: %w", err)
			}
		}
		if req.PreventDestroyWithWorkspaces != nil && *req.PreventDestroyWithWorkspaces != current.PreventDestroyWithWorkspaces {
			updated, err = tx.UpdateFoundationPreventDestroyWithWorkspacesByID(ctx, database.UpdateFoundationPreventDestroyWithWorkspacesByIDParams{
				ID:                           current.ID,
				UpdatedAt:                    meta.UpdatedAt,
				PreventDestroyWithWorkspaces: *req.PreventDestroyWithWorkspaces,
			})
			if err != nil {
				return xerrors.Errorf("update prevent_destroy_with_workspaces: %w", err)
			}
		}
		// The summary is read in the transaction, so that nothing can fail
		// after the commit.
		summary, err = locked.Summary(ctx)
		return err
	})
	if database.IsUniqueViolation(err, database.UniqueFoundationsOrganizationIDNameIndex) {
		foundationshttp.WriteError(ctx, rw, foundations.NameTakenError{Name: *req.Name})
		return
	}
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	aReq.New = updated

	httpapi.Write(ctx, rw, http.StatusOK, convertFoundation(updated, summary))
}

// checkFoundationName refuses a name of a foundation or of a version that
// the routes read as an ID.
func checkFoundationName(name string) error {
	if _, isID := httpmw.FoundationParamAsID(name); isID {
		return foundations.NameIsIDError{Name: name}
	}
	return nil
}

// checkFoundationNameFree refuses, with a NameTakenError, a new name of the
// foundation that another foundation of its organization has.
func checkFoundationNameFree(ctx context.Context, tx database.Store, foundation database.Foundation, name string) error {
	other, err := tx.GetFoundationByOrganizationAndName(ctx, database.GetFoundationByOrganizationAndNameParams{
		OrganizationID: foundation.OrganizationID,
		Name:           name,
	})
	if err != nil {
		if httpapi.Is404Error(err) {
			// The unique index decides when the read finds no foundation.
			return nil
		}
		return xerrors.Errorf("get foundation by name: %w", err)
	}
	if other.ID == foundation.ID {
		return nil
	}
	return foundations.NameTakenError{Name: name}
}

// storedProvisionerTags returns the tags as a foundation stores them: tags
// that are not given are an empty map.
func storedProvisionerTags(tags map[string]string) database.StringMap {
	if tags == nil {
		return database.StringMap{}
	}
	return tags
}

// convertFoundation converts a foundation with what its versions and builds
// say about it.
func convertFoundation(foundation database.Foundation, summary foundations.Summary) codersdk.Foundation {
	tags := map[string]string(foundation.ProvisionerTags)
	if tags == nil {
		tags = map[string]string{}
	}
	apiFoundation := codersdk.Foundation{
		ID:                           foundation.ID,
		OrganizationID:               foundation.OrganizationID,
		Name:                         foundation.Name,
		DisplayName:                  foundation.DisplayName,
		Description:                  foundation.Description,
		Icon:                         foundation.Icon,
		Provisioner:                  codersdk.ProvisionerType(foundation.Provisioner),
		ProvisionerTags:              tags,
		PreventDestroyWithWorkspaces: foundation.PreventDestroyWithWorkspaces,
		CreatedByID:                  foundation.CreatedBy,
		CreatedAt:                    foundation.CreatedAt,
		UpdatedAt:                    foundation.UpdatedAt,
		Status:                       summary.Status(),
		StateMayBeIncomplete:         summary.StateMayBeIncomplete(),
		LatestVersionID:              nil,
		AppliedBuildID:               nil,
		StateBuildID:                 nil,
		InProgressBuildID:            nil,
		Outputs:                      nil,
		Templates:                    nil,
	}
	if summary.LatestVersionID.Valid {
		apiFoundation.LatestVersionID = &summary.LatestVersionID.UUID
	}
	if summary.AppliedBuildID.Valid {
		apiFoundation.AppliedBuildID = &summary.AppliedBuildID.UUID
	}
	if summary.StateBuildID.Valid {
		apiFoundation.StateBuildID = &summary.StateBuildID.UUID
	}
	if summary.InProgress != nil {
		apiFoundation.InProgressBuildID = &summary.InProgress.ID
	}
	return apiFoundation
}

// @Summary Delete foundation
// @ID delete-foundation
// @Security CoderSessionToken
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param orphan query boolean false "Delete a foundation whose state still holds resources, and leave them in place. It needs apply."
// @Param force query boolean false "Delete a foundation that templates are attached to, and detach them. It needs attach."
// @Success 204
// @Router /api/experimental/organizations/{organization}/foundations/{foundation} [delete]
// @x-apidocgen {"skip": true}
func (api *API) deleteFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx         = r.Context()
		foundation  = httpmw.FoundationParam(r)
		auditor     = *api.Auditor.Load()
		auditParams = &audit.RequestParams{
			Audit:          auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionDelete,
			OrganizationID: foundation.OrganizationID,
		}
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, auditParams)
	)
	defer commitAudit()
	aReq.Old = foundation

	if !api.Authorize(r, policy.ActionDelete, foundation) {
		httpapi.Forbidden(rw)
		return
	}

	parser := httpapi.NewQueryParamParser()
	overrides := foundations.DeleteOverrides{
		Orphan: parser.Boolean(r.URL.Query(), false, "orphan"),
		Force:  parser.Boolean(r.URL.Query(), false, "force"),
	}
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid query parameters.",
			Validations: parser.Errors,
		})
		return
	}

	var detached []uuid.UUID
	err := foundations.WithLock(ctx, api.Database, api.Authorizer, foundation, policy.ActionDelete, func(tx database.Store, locked *foundations.Locked) error {
		aReq.Old = locked.Foundation()
		if err := locked.CheckDelete(ctx, overrides); err != nil {
			return err
		}
		now := dbtime.Now()
		if overrides.Force {
			var err error
			detached, err = tx.ClearTemplateFoundationIDByFoundationID(ctx, database.ClearTemplateFoundationIDByFoundationIDParams{
				UpdatedAt:    now,
				FoundationID: foundation.ID,
			})
			if err != nil {
				return xerrors.Errorf("detach the templates of foundation %s: %w", foundation.ID, err)
			}
		}
		err := tx.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			UpdatedAt: now,
			ID:        foundation.ID,
		})
		if err != nil {
			return xerrors.Errorf("delete foundation %s: %w", foundation.ID, err)
		}
		return nil
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if len(detached) > 0 {
		slices.SortFunc(detached, func(a, b uuid.UUID) int {
			return strings.Compare(a.String(), b.String())
		})
		auditParams.AdditionalFields = deletedFoundationAuditFields{DetachedTemplateIDs: detached}
	}

	rw.WriteHeader(http.StatusNoContent)
}

// deletedFoundationAuditFields are the additional fields of the audit entry
// of a foundation delete.
type deletedFoundationAuditFields struct {
	// DetachedTemplateIDs are the templates that a forced delete detached,
	// in the order of their IDs.
	DetachedTemplateIDs []uuid.UUID `json:"detached_template_ids"`
}
