package coderd

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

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
	"github.com/coder/coder/v2/codersdk"
)

// registerExperimentalTemplateFoundationRoutes registers the routes that
// change which foundation a template is attached to.
func (api *API) registerExperimentalTemplateFoundationRoutes(r chi.Router, apiKeyMiddleware func(http.Handler) http.Handler) {
	r.Route("/templates/{template}/foundation", func(r chi.Router) {
		r.Use(
			apiKeyMiddleware,
			httpmw.RequireExperiment(api.Experiments, codersdk.ExperimentFoundations),
			httpmw.ExtractTemplateParam(api.Database),
		)
		r.Put("/", api.putTemplateFoundation)
		r.Delete("/", api.deleteTemplateFoundation)
	})
}

var (
	// errAttachCurrentFoundation says that the caller may not attach
	// templates to the foundation that the template is attached to.
	errAttachCurrentFoundation = xerrors.New("caller may not attach templates to the template's foundation")
	// errTemplateDeleted says that the template was deleted after the
	// request resolved it.
	errTemplateDeleted = xerrors.New("template is deleted")
)

// @Summary Update template foundation
// @ID update-template-foundation
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Templates
// @Param template path string true "Template ID" format(uuid)
// @Param request body codersdk.UpdateTemplateFoundationRequest true "Update template foundation request"
// @Success 200 {object} codersdk.Template
// @Router /api/experimental/templates/{template}/foundation [put]
// @x-apidocgen {"skip": true}
func (api *API) putTemplateFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		template          = httpmw.TemplateParam(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.Template](rw, &audit.RequestParams{
			Audit:          auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: template.OrganizationID,
		})
	)
	defer commitAudit()
	aReq.Old = template

	if !api.Authorize(r, policy.ActionUpdate, template) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.UpdateTemplateFoundationRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	// A foundation of another organization, and one the caller cannot read,
	// get the answer of one that does not exist.
	foundation, err := api.Database.GetFoundationByID(ctx, req.FoundationID)
	if httpapi.Is404Error(err) || (err == nil && foundation.OrganizationID != template.OrganizationID) {
		foundationshttp.WriteError(ctx, rw, foundations.ErrFoundationNotFound)
		return
	}
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get foundation %s: %w", req.FoundationID, err))
		return
	}

	// The template is attached under the lock of the foundation's row, which
	// a delete of the foundation takes too.
	var before, updated database.Template
	err = foundations.WithLock(ctx, api.Database, api.Authorizer, foundation, policy.ActionAttach, func(tx database.Store, _ *foundations.Locked) error {
		var err error
		before, updated, err = api.moveTemplate(r, tx, template.ID, uuid.NullUUID{UUID: foundation.ID, Valid: true}, req.Force)
		return err
	})
	if before.ID != uuid.Nil {
		aReq.Old = before
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = foundations.ErrFoundationNotFound
	}
	if err != nil {
		writeTemplateFoundationError(ctx, rw, err)
		return
	}
	aReq.New = updated

	httpapi.Write(ctx, rw, http.StatusOK, api.convertTemplate(updated))
}

// @Summary Delete template foundation
// @ID delete-template-foundation
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param template path string true "Template ID" format(uuid)
// @Param force query boolean false "Detach although the foundation publishes outputs"
// @Success 200 {object} codersdk.Template
// @Router /api/experimental/templates/{template}/foundation [delete]
// @x-apidocgen {"skip": true}
func (api *API) deleteTemplateFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		template          = httpmw.TemplateParam(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.Template](rw, &audit.RequestParams{
			Audit:          auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: template.OrganizationID,
		})
	)
	defer commitAudit()
	aReq.Old = template

	if !api.Authorize(r, policy.ActionUpdate, template) {
		httpapi.Forbidden(rw)
		return
	}

	parser := httpapi.NewQueryParamParser()
	force := parser.Boolean(r.URL.Query(), false, "force")
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid query parameters.",
			Validations: parser.Errors,
		})
		return
	}

	var before, updated database.Template
	err := api.Database.InTx(func(tx database.Store) error {
		var err error
		before, updated, err = api.moveTemplate(r, tx, template.ID, uuid.NullUUID{}, force)
		return err
	}, nil)
	if before.ID != uuid.Nil {
		aReq.Old = before
	}
	if err != nil {
		writeTemplateFoundationError(ctx, rw, err)
		return
	}
	aReq.New = updated

	httpapi.Write(ctx, rw, http.StatusOK, api.convertTemplate(updated))
}

// moveTemplate attaches the template to the foundation to through tx, or
// detaches it when to is not valid. It returns the template as the
// transaction read it and as it is afterwards. Moving a template away from a
// foundation needs attach on that foundation, and is refused with a
// DroppedOutputsError when it drops an output and force is not set.
//
//nolint:revive // force is the request's override of the outputs check.
func (api *API) moveTemplate(r *http.Request, tx database.Store, templateID uuid.UUID, to uuid.NullUUID, force bool) (database.Template, database.Template, error) {
	ctx := r.Context()
	before, err := tx.GetTemplateByID(ctx, templateID)
	if err != nil {
		return database.Template{}, database.Template{}, xerrors.Errorf("get template %s: %w", templateID, err)
	}
	if before.Deleted {
		return database.Template{}, database.Template{}, errTemplateDeleted
	}
	from := before.FoundationID
	if from == to {
		return before, before, nil
	}
	if from.Valid {
		current := rbac.ResourceFoundation.WithID(from.UUID).InOrg(before.OrganizationID)
		if !api.Authorize(r, policy.ActionAttach, current) {
			return before, database.Template{}, errAttachCurrentFoundation
		}
		if !force {
			if err := foundations.CheckOutputsKept(ctx, tx, from, to); err != nil {
				return before, database.Template{}, err
			}
		}
	}
	changed, err := tx.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
		FoundationID:        to,
		UpdatedAt:           dbtime.Now(),
		ID:                  before.ID,
		CurrentFoundationID: from,
	})
	if err != nil {
		return before, database.Template{}, xerrors.Errorf("update foundation of template %s: %w", templateID, err)
	}
	after, err := tx.GetTemplateByID(ctx, templateID)
	if err != nil {
		return before, database.Template{}, xerrors.Errorf("get template %s after the update: %w", templateID, err)
	}
	// Nothing was written when the template's foundation changed after the
	// transaction read it. The request is done all the same when the
	// template is where it asks for.
	if changed == 0 && after.FoundationID != to {
		return before, database.Template{}, foundations.ErrTemplateFoundationChanged
	}
	return before, after, nil
}

// writeTemplateFoundationError writes the response for an error of a route
// that changes the foundation of a template.
func writeTemplateFoundationError(ctx context.Context, rw http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errAttachCurrentFoundation):
		httpapi.Forbidden(rw)
	case errors.Is(err, errTemplateDeleted):
		httpapi.ResourceNotFound(rw)
	default:
		foundationshttp.WriteError(ctx, rw, err)
	}
}
