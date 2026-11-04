package coderd

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpapi/httperror"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

// @Summary Update template foundation
// @Description Attaches a template to a foundation, or switches it from its
// @Description current one. Switching also requires permission to use the
// @Description current foundation. No Terraform runs: the foundation's next
// @Description Apply covers the template, and new workspace builds receive
// @Description its outputs.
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
		aReq, commitAudit = audit.InitRequest[database.Template](rw, &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: template.OrganizationID,
		})
		req codersdk.UpdateTemplateFoundationRequest
	)
	defer commitAudit()
	aReq.Old = template

	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	old, updated, err := api.updateTemplateFoundation(ctx, template.ID, uuid.NullUUID{UUID: req.FoundationID, Valid: true})
	if err != nil {
		writeTemplateFoundationError(ctx, rw, err)
		return
	}
	aReq.Old = old
	aReq.New = updated

	httpapi.Write(ctx, rw, http.StatusOK, api.convertTemplate(updated))
}

// @Summary Delete template foundation
// @Description Detaches a template from its foundation. Requires permission to
// @Description use the current foundation, since its next Apply stops covering
// @Description the template.
// @ID delete-template-foundation
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param template path string true "Template ID" format(uuid)
// @Success 200 {object} codersdk.Template
// @Router /api/experimental/templates/{template}/foundation [delete]
// @x-apidocgen {"skip": true}
func (api *API) deleteTemplateFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		template          = httpmw.TemplateParam(r)
		aReq, commitAudit = audit.InitRequest[database.Template](rw, &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: template.OrganizationID,
		})
	)
	defer commitAudit()
	aReq.Old = template

	old, updated, err := api.updateTemplateFoundation(ctx, template.ID, uuid.NullUUID{})
	if err != nil {
		writeTemplateFoundationError(ctx, rw, err)
		return
	}
	aReq.Old = old
	aReq.New = updated

	httpapi.Write(ctx, rw, http.StatusOK, api.convertTemplate(updated))
}

// updateTemplateFoundation attaches the template to foundationID, or detaches
// it when foundationID is not valid. The database wrapper authorizes the
// change: template update, and use on both the new foundation and the one the
// template is attached to.
func (api *API) updateTemplateFoundation(ctx context.Context, templateID uuid.UUID, foundationID uuid.NullUUID) (old, updated database.Template, err error) {
	err = api.Database.InTx(func(tx database.Store) error {
		// The authorization of UpdateTemplateFoundationByID reads the
		// current foundation before writing. Locking the template first
		// makes concurrent changes run one at a time, so each is authorized
		// against the foundation it replaces rather than one a concurrent
		// request replaced in between.
		if _, err := tx.LockTemplateByIDForUpdate(ctx, templateID); err != nil {
			return xerrors.Errorf("lock template: %w", err)
		}
		var err error
		old, err = tx.GetTemplateByID(ctx, templateID)
		if err != nil {
			return xerrors.Errorf("get template: %w", err)
		}
		if old.Deleted {
			return httperror.ErrResourceNotFound
		}
		if foundationID.Valid {
			if _, err := attachableFoundation(ctx, tx, old.OrganizationID, foundationID.UUID); err != nil {
				return err
			}
		}
		err = tx.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
			ID:           templateID,
			FoundationID: foundationID,
			UpdatedAt:    dbtime.Now(),
		})
		if err != nil {
			return xerrors.Errorf("update template foundation: %w", err)
		}
		updated, err = tx.GetTemplateByID(ctx, templateID)
		if err != nil {
			return xerrors.Errorf("get updated template: %w", err)
		}
		return nil
	}, database.DefaultTXOptions().WithID("updateTemplateFoundation"))
	return old, updated, err
}

// attachNewTemplate attaches a template created in the same transaction to a
// foundation. It uses the attach endpoint's query, so the database wrapper
// requires permission to use the foundation.
func attachNewTemplate(ctx context.Context, tx database.Store, organizationID, templateID, foundationID uuid.UUID) error {
	if _, err := attachableFoundation(ctx, tx, organizationID, foundationID); err != nil {
		return err
	}
	err := tx.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
		ID:           templateID,
		FoundationID: uuid.NullUUID{UUID: foundationID, Valid: true},
		UpdatedAt:    dbtime.Now(),
	})
	if err != nil {
		return xerrors.Errorf("attach template to foundation: %w", err)
	}
	return nil
}

// organizationFoundation returns a foundation in the organization that the
// caller can read. Missing, deleted, and unreadable foundations are reported
// as not found.
func organizationFoundation(ctx context.Context, db database.Store, organizationID, foundationID uuid.UUID) (database.Foundation, error) {
	found, err := db.GetFoundationByID(ctx, foundationID)
	if httpapi.Is404Error(err) || (err == nil && found.Deleted) {
		return database.Foundation{}, httperror.NewResponseError(http.StatusNotFound, codersdk.Response{
			Message: fmt.Sprintf("Foundation %s does not exist.", foundationID),
			Validations: []codersdk.ValidationError{
				{Field: "foundation_id", Detail: "Foundation does not exist."},
			},
		})
	}
	if err != nil {
		return database.Foundation{}, xerrors.Errorf("get foundation: %w", err)
	}
	if found.OrganizationID != organizationID {
		return database.Foundation{}, httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf("Foundation %q belongs to a different organization.", found.Name),
			Validations: []codersdk.ValidationError{
				{Field: "foundation_id", Detail: "Must be a foundation in the same organization."},
			},
		})
	}
	return found, nil
}

// attachableFoundation returns the foundation a template in the organization
// can be attached to. Attaching is refused while the foundation's active
// build is a Destroy, since the template's workspaces would depend on
// infrastructure that is going away.
func attachableFoundation(ctx context.Context, db database.Store, organizationID, foundationID uuid.UUID) (database.Foundation, error) {
	found, err := organizationFoundation(ctx, db, organizationID, foundationID)
	if err != nil {
		return database.Foundation{}, err
	}
	if !found.ActiveBuildID.Valid {
		return found, nil
	}
	active, err := db.GetFoundationBuildByID(ctx, found.ActiveBuildID.UUID)
	if err != nil {
		return database.Foundation{}, xerrors.Errorf("get active foundation build: %w", err)
	}
	if active.Action == database.FoundationBuildActionDestroy {
		return database.Foundation{}, httperror.NewResponseError(http.StatusConflict, codersdk.Response{
			Message: fmt.Sprintf("Foundation %q is being destroyed.", found.Name),
			Detail:  "Templates can't be attached to a foundation while a Destroy runs. Wait for it to finish or cancel it.",
		})
	}
	return found, nil
}

// writeTemplateFoundationError writes the response for an error from
// attaching a template to a foundation, detaching it, or using a foundation
// as an import context.
func writeTemplateFoundationError(ctx context.Context, rw http.ResponseWriter, err error) {
	if _, ok := httperror.IsResponder(err); ok {
		httperror.WriteResponseError(ctx, rw, err)
		return
	}
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: httpapi.ResourceForbiddenResponse.Message,
			Detail:  "Changing a template's foundation requires permission to update the template and to use the foundation. Switching or detaching also requires permission to use the foundation the template is attached to.",
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
		Message: "Internal error updating template foundation.",
		Detail:  err.Error(),
	})
}

// foundationContext is the foundation whose outputs a template version import
// or dry run receives.
type foundationContext struct {
	// valid is true when the job has a foundation context, even one without
	// outputs.
	valid bool
	// snapshotID is the output snapshot the job receives.
	snapshotID uuid.NullUUID
}

// requiredAPIMinor returns the provisionerd API minor version a job with this
// foundation context needs. Older daemons can't supply foundation outputs.
func (c foundationContext) requiredAPIMinor() int32 {
	if c.valid {
		return foundation.RequiredAPIMinor
	}
	return 0
}

// templateFoundationContext returns the foundation context of a template's
// version imports and dry runs: the current snapshot of the foundation the
// template is attached to. A deleted foundation is still a context but
// supplies no outputs, the same as for workspace builds.
func templateFoundationContext(ctx context.Context, db database.Store, template database.Template) (foundationContext, error) {
	if !template.FoundationID.Valid {
		return foundationContext{}, nil
	}
	// Attaching the template was the decision to trust it with the outputs,
	// so template authors and workspace creators need no foundation
	// permission of their own. This reads the foundation, not output values.
	//nolint:gocritic // See above.
	current, err := db.GetFoundationByID(dbauthz.AsSystemRestricted(ctx), template.FoundationID.UUID)
	if err != nil {
		return foundationContext{}, xerrors.Errorf("get template foundation: %w", err)
	}
	fc := foundationContext{valid: true}
	if !current.Deleted {
		fc.snapshotID = current.OutputSnapshotID
	}
	return fc, nil
}

// requestedImportFoundationContext returns the foundation context of an
// import whose request names a foundation. Using a foundation as an import
// context hands its outputs, sensitive ones included, to the template's
// Terraform, so it requires permission to use the foundation.
func (api *API) requestedImportFoundationContext(r *http.Request, organizationID, foundationID uuid.UUID) (foundationContext, error) {
	if !api.Experiments.Enabled(codersdk.ExperimentFoundations) {
		return foundationContext{}, foundationsExperimentRequiredError()
	}
	found, err := organizationFoundation(r.Context(), api.Database, organizationID, foundationID)
	if err != nil {
		return foundationContext{}, err
	}
	if !api.Authorize(r, policy.ActionUse, found) {
		return foundationContext{}, httperror.NewResponseError(http.StatusForbidden, codersdk.Response{
			Message: httpapi.ResourceForbiddenResponse.Message,
			Detail:  fmt.Sprintf("Importing with foundation %q requires permission to use it.", found.Name),
		})
	}
	return foundationContext{valid: true, snapshotID: found.OutputSnapshotID}, nil
}

// foundationsExperimentRequiredError rejects a foundation_id in a request to
// a stable endpoint while the foundations experiment is off.
func foundationsExperimentRequiredError() error {
	return httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
		Message: fmt.Sprintf("%s functionality requires enabling the '%s' experiment.",
			codersdk.ExperimentFoundations.DisplayName(), codersdk.ExperimentFoundations),
		Validations: []codersdk.ValidationError{
			{Field: "foundation_id", Detail: "Foundations are not enabled."},
		},
	})
}
