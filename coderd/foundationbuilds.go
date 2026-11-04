package coderd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/provisionerjobs"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpapi/httperror"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk"
)

// foundationBuildMaxAttempts bounds how often creating a build is retried
// after a concurrent build took its build number. Every retry follows a
// build that another request committed, so this many requests for one
// foundation can race without any of them failing.
const foundationBuildMaxAttempts = 5

// foundationBuildAuditFields are the additional fields of the audit entry
// for a foundation build.
type foundationBuildAuditFields struct {
	FoundationID   uuid.UUID `json:"foundation_id"`
	FoundationName string    `json:"foundation_name"`
}

// foundationReconcileAuditFields are the additional fields of the audit entry
// that records reconciling a foundation. Status and the state build are not
// tracked on the foundation itself, so they are recorded here.
type foundationReconcileAuditFields struct {
	// StateReplaced is true when the request uploaded the authoritative
	// state.
	StateReplaced bool `json:"state_replaced"`
	// StateBuildID is the build holding the authoritative state afterwards.
	StateBuildID *uuid.UUID `json:"state_build_id,omitempty"`
}

// foundationBuildParams describes a foundation build to queue.
type foundationBuildParams struct {
	action database.FoundationBuildAction
	// versionID is the requested version of a Plan or Apply. Nil picks the
	// reviewed Plan's version for an Apply with planBuildID, else the
	// latest version.
	versionID uuid.UUID
	// planBuildID is the reviewed Plan of an Apply.
	planBuildID      uuid.UUID
	allowDestructive bool
	deleteOnSuccess  bool
}

// @Summary Get foundation builds
// @ID get-foundation-builds
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param after_id query string false "After ID" format(uuid)
// @Param limit query int false "Page limit"
// @Param offset query int false "Page offset"
// @Success 200 {array} codersdk.FoundationBuild
// @Router /api/experimental/foundations/{foundation}/builds [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationBuilds(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	parent := httpmw.FoundationParam(r)

	page, ok := ParsePagination(rw, r)
	if !ok {
		return
	}
	if page.AfterID != uuid.Nil {
		// The page query cannot tell a missing cursor from the end of the
		// list, so check that the cursor is a build of this foundation.
		after, err := api.Database.GetFoundationBuildByID(ctx, page.AfterID)
		if httpapi.Is404Error(err) || (err == nil && after.FoundationID != parent.ID) {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: fmt.Sprintf("Record at \"after_id\" (%q) does not exist.", page.AfterID.String()),
			})
			return
		}
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error fetching foundation build at \"after_id\".",
				Detail:  err.Error(),
			})
			return
		}
	}

	builds, err := api.Database.GetFoundationBuildsByFoundationID(ctx, database.GetFoundationBuildsByFoundationIDParams{
		FoundationID: parent.ID,
		AfterID:      page.AfterID,
		// #nosec G115 - Pagination offsets are small and fit in int32
		OffsetOpt: int32(page.Offset),
		// #nosec G115 - Pagination limits are small and fit in int32
		LimitOpt: int32(page.Limit),
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching foundation builds.",
			Detail:  err.Error(),
		})
		return
	}

	converted, err := api.convertFoundationBuilds(ctx, builds)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error converting foundation builds.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, converted)
}

// @Summary Create foundation build
// @Description Queues a Plan, Apply, or Destroy of the foundation. Only one
// @Description Apply or Destroy runs at a time; Plans run alongside them.
// @ID create-foundation-build
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param request body codersdk.CreateFoundationBuildRequest true "Create foundation build request"
// @Success 201 {object} codersdk.FoundationBuild
// @Router /api/experimental/foundations/{foundation}/builds [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundationBuild(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx         = r.Context()
		apiKey      = httpmw.APIKey(r)
		parent      = httpmw.FoundationParam(r)
		auditParams = &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionCreate,
			OrganizationID: parent.OrganizationID,
			AdditionalFields: foundationBuildAuditFields{
				FoundationID:   parent.ID,
				FoundationName: parent.Name,
			},
		}
		aReq, commitAudit = audit.InitRequest[database.FoundationBuild](rw, auditParams)
		req               codersdk.CreateFoundationBuildRequest
	)
	defer commitAudit()

	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	action := database.FoundationBuildAction(req.Action)

	var validations []codersdk.ValidationError
	if action == database.FoundationBuildActionDestroy && req.VersionID != uuid.Nil {
		validations = append(validations, codersdk.ValidationError{
			Field:  "version_id",
			Detail: "Destroy always uses the version that produced the current state.",
		})
	}
	if action != database.FoundationBuildActionApply && req.PlanBuildID != uuid.Nil {
		validations = append(validations, codersdk.ValidationError{
			Field:  "plan_build_id",
			Detail: "Only an Apply takes a reviewed Plan.",
		})
	}
	if action != database.FoundationBuildActionApply && req.AllowDestructive {
		validations = append(validations, codersdk.ValidationError{
			Field:  "allow_destructive",
			Detail: "Only an Apply can allow destructive changes.",
		})
	}
	if len(validations) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid create foundation build request.",
			Validations: validations,
		})
		return
	}

	permission, err := foundationBuildPermission(action)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid create foundation build request.",
			Detail:  err.Error(),
		})
		return
	}
	if !api.Authorize(r, permission, parent) {
		httpapi.Forbidden(rw)
		return
	}

	build, job, err := api.createFoundationBuild(ctx, parent.ID, apiKey.UserID, foundationBuildParams{
		action:           action,
		versionID:        req.VersionID,
		planBuildID:      req.PlanBuildID,
		allowDestructive: req.AllowDestructive,
	})
	if err != nil {
		writeFoundationBuildError(ctx, rw, err)
		return
	}
	aReq.New = build

	api.writeFoundationBuild(ctx, rw, http.StatusCreated, build, job)
}

// @Summary Get foundation build
// @ID get-foundation-build
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param foundationbuild path string true "Foundation build ID" format(uuid)
// @Success 200 {object} codersdk.FoundationBuild
// @Router /api/experimental/foundations/{foundation}/builds/{foundationbuild} [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationBuild(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	build := httpmw.FoundationBuildParam(r)

	converted, err := api.convertFoundationBuilds(ctx, []database.FoundationBuild{build})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error converting foundation build.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, converted[0])
}

// @Summary Get foundation build logs
// @ID get-foundation-build-logs
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param foundationbuild path string true "Foundation build ID" format(uuid)
// @Param before query int false "Before log id"
// @Param after query int false "After log id"
// @Param follow query bool false "Follow log stream"
// @Param format query string false "Log output format. Accepted: 'json' (default), 'text' (plain text with RFC3339 timestamps and ANSI colors). Not supported with follow=true." Enums(json,text)
// @Success 200 {array} codersdk.ProvisionerJobLog
// @Router /api/experimental/foundations/{foundation}/builds/{foundationbuild}/logs [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationBuildLogs(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	build := httpmw.FoundationBuildParam(r)

	job, err := api.Database.GetProvisionerJobByID(ctx, build.JobID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching provisioner job.",
			Detail:  err.Error(),
		})
		return
	}
	api.provisionerJobLogs(rw, r, job)
}

// @Summary Cancel foundation build
// @Description A build that has not started is canceled right away. A running
// @Description build is asked to stop, and finishes once Terraform exits.
// @ID cancel-foundation-build
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param foundationbuild path string true "Foundation build ID" format(uuid)
// @Success 200 {object} codersdk.Response
// @Router /api/experimental/foundations/{foundation}/builds/{foundationbuild}/cancel [patch]
// @x-apidocgen {"skip": true}
func (api *API) patchCancelFoundationBuild(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	parent := httpmw.FoundationParam(r)
	build := httpmw.FoundationBuildParam(r)

	// Canceling a build takes the same permission as creating it.
	permission, err := foundationBuildPermission(build.Action)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error canceling foundation build.",
			Detail:  err.Error(),
		})
		return
	}
	if !api.Authorize(r, permission, parent) {
		httpapi.Forbidden(rw)
		return
	}

	// finished is set when the cancellation completes the job, which only
	// happens before a provisioner acquires it. A running build is counted
	// once the provisioner reports how it stopped.
	var finished *foundation.FinishedBuild
	err = api.Database.InTx(func(tx database.Store) error {
		finished = nil
		// The lock keeps provisioners from acquiring the job until the
		// cancellation commits.
		job, err := tx.GetProvisionerJobByIDWithLock(ctx, build.JobID)
		if err != nil {
			return xerrors.Errorf("get provisioner job: %w", err)
		}
		if job.CompletedAt.Valid {
			return httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
				Message: "Job has already completed!",
			})
		}
		if job.CanceledAt.Valid {
			return httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
				Message: "Job has already been marked as canceled!",
			})
		}

		now := dbtime.Now()
		started := job.WorkerID.Valid
		err = tx.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
			ID:         job.ID,
			CanceledAt: sql.NullTime{Time: now, Valid: true},
			// A running job completes once the provisioner reports how
			// Terraform left the state.
			CompletedAt: sql.NullTime{Time: now, Valid: !started},
		})
		if err != nil {
			return xerrors.Errorf("cancel provisioner job: %w", err)
		}
		if started {
			return nil
		}
		// Terraform never ran, so the state disposition is never unknown.
		finished = &foundation.FinishedBuild{
			Action: build.Action,
			Result: foundation.BuildResult(true, false, database.NullFoundationStateDisposition{}),
		}
		if build.Action == database.FoundationBuildActionPlan {
			return nil
		}

		// Terraform never ran, so the stored state is still authoritative.
		err = tx.UpdateFoundationBuildResultByID(ctx, database.UpdateFoundationBuildResultByIDParams{
			ID:          build.ID,
			PlanSummary: build.PlanSummary,
			StateDisposition: database.NullFoundationStateDisposition{
				FoundationStateDisposition: database.FoundationStateDispositionUnchanged,
				Valid:                      true,
			},
			UpdatedAt: now,
		})
		if err != nil {
			return xerrors.Errorf("update foundation build result: %w", err)
		}
		_, err = tx.ReleaseFoundationBuildFence(ctx, database.ReleaseFoundationBuildFenceParams{
			FoundationID: build.FoundationID,
			BuildID:      build.ID,
		})
		if err != nil {
			return xerrors.Errorf("release foundation build fence: %w", err)
		}
		return nil
	}, database.DefaultTXOptions().WithID("cancelFoundationBuild"))
	if err != nil {
		writeFoundationBuildError(ctx, rw, err)
		return
	}
	finished.Record(api.ProvisionerdServerMetrics)

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.Response{
		Message: "Job has been marked as canceled...",
	})
}

// @Summary Get foundation build state
// @Description Returns the raw Terraform state of a foundation build.
// @ID get-foundation-build-state
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param foundationbuild path string true "Foundation build ID" format(uuid)
// @Success 200
// @Router /api/experimental/foundations/{foundation}/builds/{foundationbuild}/state [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationBuildState(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	parent := httpmw.FoundationParam(r)
	build := httpmw.FoundationBuildParam(r)

	// Terraform state holds secrets, so reading it takes the permission to
	// change the infrastructure. dbauthz enforces this too.
	if !api.Authorize(r, policy.ActionApply, parent) {
		writeFoundationApplyPermissionRequired(ctx, rw, "Reading Terraform state")
		return
	}
	row, err := api.Database.GetFoundationBuildProvisionerStateByID(ctx, build.ID)
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching foundation build state.",
			Detail:  err.Error(),
		})
		return
	}
	if len(row.ProvisionerState) == 0 {
		httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
			Message: "This foundation build has no Terraform state.",
		})
		return
	}

	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusOK)
	_, _ = rw.Write(row.ProvisionerState)
}

// checkFoundationDestroyProtection returns a conflict error when destroy
// protection is on and workspaces depend on the foundation. Destroy and
// Delete both call it.
func checkFoundationDestroyProtection(ctx context.Context, db database.Store, current database.Foundation) error {
	if !current.PreventDestroyWithWorkspaces {
		return nil
	}
	dependents, err := db.CountFoundationDependentWorkspaces(ctx, current.ID)
	if err != nil {
		return xerrors.Errorf("count dependent workspaces: %w", err)
	}
	if dependents > 0 {
		return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
			Message: fmt.Sprintf("Destroy protection is on and %d workspaces depend on the foundation.", dependents),
			Detail:  "Delete the dependent workspaces, or detach their templates and restart the workspaces, or turn off destroy protection.",
		})
	}
	return nil
}

// @Summary Delete foundation
// @Description Deletes a foundation right away when its Terraform state holds
// @Description nothing. Otherwise it queues a Destroy that deletes the
// @Description foundation when it succeeds, and returns that build.
// @ID delete-foundation
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Success 202 {object} codersdk.FoundationBuild
// @Success 204
// @Router /api/experimental/foundations/{foundation} [delete]
// @x-apidocgen {"skip": true}
func (api *API) deleteFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx    = r.Context()
		apiKey = httpmw.APIKey(r)
		parent = httpmw.FoundationParam(r)
		// A delete that only queues a Destroy is recorded as that build;
		// every other outcome is recorded as a delete of the foundation.
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionDelete,
			OrganizationID: parent.OrganizationID,
		})
		buildAReq, commitBuildAudit = audit.InitRequest[database.FoundationBuild](rw, &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionCreate,
			OrganizationID: parent.OrganizationID,
			AdditionalFields: foundationBuildAuditFields{
				FoundationID:   parent.ID,
				FoundationName: parent.Name,
			},
		})
	)
	defer commitAudit()
	defer commitBuildAudit()
	aReq.Old = parent

	if !api.Authorize(r, policy.ActionDelete, parent) {
		httpapi.Forbidden(rw)
		return
	}
	if parent.ActiveBuildID.Valid {
		writeFoundationBuildError(ctx, rw, foundationBuildInProgressError(parent.ActiveBuildID.UUID))
		return
	}

	if !foundationHasInfrastructure(parent) {
		err := api.Database.InTx(func(tx database.Store) error {
			current, err := tx.GetFoundationByID(ctx, parent.ID)
			if err != nil {
				return xerrors.Errorf("get foundation: %w", err)
			}
			if current.Deleted {
				return httperror.ErrResourceNotFound
			}
			if current.ActiveBuildID.Valid {
				return foundationBuildInProgressError(current.ActiveBuildID.UUID)
			}
			if current.Status == database.FoundationStatusNeedsReconciliation {
				return foundationNeedsReconciliationError()
			}
			if foundationHasInfrastructure(current) {
				return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
					Message: "The foundation was applied while it was being deleted. Try again.",
				})
			}
			// Without infrastructure there is nothing to destroy, but the
			// delete still detaches templates from under their workspaces.
			if err := checkFoundationDestroyProtection(ctx, tx, current); err != nil {
				return err
			}
			now := dbtime.Now()
			err = tx.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
				ID:        current.ID,
				UpdatedAt: now,
			})
			if err != nil {
				return xerrors.Errorf("delete foundation: %w", err)
			}
			err = tx.ClearTemplatesFoundationByFoundationID(ctx, database.ClearTemplatesFoundationByFoundationIDParams{
				FoundationID: current.ID,
				UpdatedAt:    now,
			})
			if err != nil {
				return xerrors.Errorf("detach templates: %w", err)
			}
			return nil
		}, &database.TxOptions{
			// A build that takes the fence or moves the state after the
			// checks above makes the delete fail to serialize, and the
			// retry sees it.
			Isolation:    sql.LevelRepeatableRead,
			TxIdentifier: "deleteFoundation",
		})
		if err != nil {
			writeFoundationBuildError(ctx, rw, err)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
		return
	}

	// The state still holds resources, so they are destroyed first.
	if !api.Authorize(r, policy.ActionApply, parent) {
		writeFoundationApplyPermissionRequired(ctx, rw, "Deleting a foundation that still has infrastructure")
		return
	}
	build, job, err := api.createFoundationBuild(ctx, parent.ID, apiKey.UserID, foundationBuildParams{
		action:          database.FoundationBuildActionDestroy,
		deleteOnSuccess: true,
	})
	if err != nil {
		writeFoundationBuildError(ctx, rw, err)
		return
	}
	aReq.Old = database.Foundation{}
	buildAReq.New = build

	api.writeFoundationBuild(ctx, rw, http.StatusAccepted, build, job)
}

// @Summary Reconcile foundation
// @Description Clears needs_reconciliation after an interrupted Apply or
// @Description Destroy. The last authoritative state is kept unless the request
// @Description uploads a replacement, which is stored on the interrupted build.
// @ID reconcile-foundation
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param request body codersdk.ReconcileFoundationRequest true "Reconcile foundation request"
// @Success 200 {object} codersdk.Foundation
// @Router /api/experimental/foundations/{foundation}/reconcile [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundationReconcile(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx         = r.Context()
		parent      = httpmw.FoundationParam(r)
		auditParams = &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: parent.OrganizationID,
		}
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, auditParams)
		req               codersdk.ReconcileFoundationRequest
	)
	defer commitAudit()
	aReq.Old = parent

	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if !api.Authorize(r, policy.ActionApply, parent) {
		writeFoundationApplyPermissionRequired(ctx, rw, "Reconciling a foundation")
		return
	}
	if parent.Status != database.FoundationStatusNeedsReconciliation {
		writeFoundationBuildError(ctx, rw, foundationNotNeedingReconciliationError())
		return
	}

	replaceState := len(req.State) > 0
	var header foundation.StateHeader
	if replaceState {
		var err error
		header, err = foundation.ParseStateHeader(req.State)
		if foundation.IsStateError(err) {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: fmt.Sprintf("Invalid Terraform state: %s.", err.Error()),
				Validations: []codersdk.ValidationError{{
					Field:  "state",
					Detail: err.Error(),
				}},
			})
			return
		}
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error parsing Terraform state.",
				Detail:  err.Error(),
			})
			return
		}
	}

	var updated database.Foundation
	err := api.Database.InTx(func(tx database.Store) error {
		current, err := tx.GetFoundationByID(ctx, parent.ID)
		if err != nil {
			return xerrors.Errorf("get foundation: %w", err)
		}
		if current.Status != database.FoundationStatusNeedsReconciliation {
			return foundationNotNeedingReconciliationError()
		}
		stateBuildID := current.StateBuildID
		if replaceState {
			stateBuildID, err = replaceFoundationState(ctx, tx, current, req.State, header)
			if err != nil {
				return err
			}
		}
		updated, err = tx.UpdateFoundationStatusByID(ctx, database.UpdateFoundationStatusByIDParams{
			ID:           current.ID,
			Status:       database.FoundationStatusFailed,
			StateBuildID: stateBuildID,
		})
		if err != nil {
			return xerrors.Errorf("update foundation status: %w", err)
		}
		return nil
	}, &database.TxOptions{
		// Reconcile races with nothing that can start, since Apply and
		// Destroy are blocked, but a second reconcile must see the first.
		Isolation:    sql.LevelRepeatableRead,
		TxIdentifier: "reconcileFoundation",
	})
	if err != nil {
		writeFoundationBuildError(ctx, rw, err)
		return
	}
	aReq.New = updated
	auditParams.AdditionalFields = foundationReconcileAuditFields{
		StateReplaced: replaceState,
		StateBuildID:  nullUUIDPtr(updated.StateBuildID),
	}

	api.writeFoundation(ctx, rw, http.StatusOK, updated)
}

// replaceFoundationState stores an uploaded Terraform state on the Apply or
// Destroy that was interrupted, and returns that build so it becomes the
// foundation's state build. The upload must continue the lineage of the
// current authoritative state, if that state has one.
func replaceFoundationState(ctx context.Context, tx database.Store, current database.Foundation, state []byte, header foundation.StateHeader) (uuid.NullUUID, error) {
	// No Apply or Destroy can start while the foundation needs
	// reconciliation, so the latest one is the interrupted build.
	interrupted, err := tx.GetLatestFoundationBuildByFoundationIDAndActions(ctx, database.GetLatestFoundationBuildByFoundationIDAndActionsParams{
		FoundationID: current.ID,
		Actions:      []database.FoundationBuildAction{database.FoundationBuildActionApply, database.FoundationBuildActionDestroy},
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return uuid.NullUUID{}, xerrors.Errorf("get interrupted build: %w", err)
	}
	if errors.Is(err, sql.ErrNoRows) || !interrupted.StateDisposition.Valid ||
		interrupted.StateDisposition.FoundationStateDisposition != database.FoundationStateDispositionUnknown {
		return uuid.NullUUID{}, httperror.NewResponseError(http.StatusConflict, codersdk.Response{
			Message: "There is no interrupted Apply or Destroy to store the uploaded state on.",
			Detail:  "Reconcile without uploading state to keep the last authoritative state.",
		})
	}

	if current.StateBuildID.Valid {
		authoritative, err := tx.GetFoundationBuildProvisionerStateByID(ctx, current.StateBuildID.UUID)
		if err != nil {
			return uuid.NullUUID{}, xerrors.Errorf("get authoritative state: %w", err)
		}
		if len(authoritative.ProvisionerState) > 0 {
			// Stored state that cannot be parsed has no lineage to keep.
			currentHeader, err := foundation.ParseStateHeader(authoritative.ProvisionerState)
			if err == nil && currentHeader.Lineage != header.Lineage {
				return uuid.NullUUID{}, httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
					Message: "The uploaded state belongs to a different deployment.",
					Detail:  fmt.Sprintf("The current state has lineage %q, but the uploaded state has lineage %q.", currentHeader.Lineage, header.Lineage),
					Validations: []codersdk.ValidationError{{
						Field:  "state",
						Detail: "The lineage must match the current state's lineage.",
					}},
				})
			}
		}
	}

	err = tx.UpdateFoundationBuildProvisionerStateByID(ctx, database.UpdateFoundationBuildProvisionerStateByIDParams{
		ID:               interrupted.ID,
		ProvisionerState: state,
		UpdatedAt:        dbtime.Now(),
	})
	if err != nil {
		return uuid.NullUUID{}, xerrors.Errorf("store uploaded state: %w", err)
	}
	return uuid.NullUUID{UUID: interrupted.ID, Valid: true}, nil
}

// createFoundationBuild queues a foundation build and its provisioner job,
// retrying when a concurrent build takes its build number. Errors that
// should reach the caller are httperror responses.
func (api *API) createFoundationBuild(ctx context.Context, foundationID, initiatorID uuid.UUID, params foundationBuildParams) (database.FoundationBuild, database.ProvisionerJob, error) {
	traceMetadata, err := json.Marshal(tracing.MetadataFromContext(ctx))
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, xerrors.Errorf("marshal trace metadata: %w", err)
	}

	var (
		build database.FoundationBuild
		job   database.ProvisionerJob
	)
	for attempt := 1; ; attempt++ {
		err = api.Database.InTx(func(tx database.Store) error {
			var err error
			build, job, err = insertFoundationBuild(ctx, tx, foundationID, initiatorID, params, traceMetadata)
			return err
		}, database.DefaultTXOptions().WithID("createFoundationBuild"))
		if attempt < foundationBuildMaxAttempts &&
			database.IsUniqueViolation(err, database.UniqueFoundationBuildsFoundationIDBuildNumberKey) {
			continue
		}
		break
	}
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, err
	}

	err = provisionerjobs.PostJob(api.Pubsub, job)
	if err != nil {
		// The job is queued either way, and provisioners also poll for jobs.
		api.Logger.Error(ctx, "failed to post foundation build job to pubsub", slog.Error(err))
	}
	return build, job, nil
}

// insertFoundationBuild inserts a foundation build and its provisioner job.
// Apply and Destroy also take the foundation's build fence, so only one of
// them runs at a time. It must run in a transaction.
func insertFoundationBuild(ctx context.Context, tx database.Store, foundationID, initiatorID uuid.UUID, params foundationBuildParams, traceMetadata []byte) (database.FoundationBuild, database.ProvisionerJob, error) {
	current, err := tx.GetFoundationByID(ctx, foundationID)
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, xerrors.Errorf("get foundation: %w", err)
	}
	if current.Deleted {
		return database.FoundationBuild{}, database.ProvisionerJob{}, httperror.ErrResourceNotFound
	}
	fenced := params.action != database.FoundationBuildActionPlan
	if fenced && current.Status == database.FoundationStatusNeedsReconciliation {
		return database.FoundationBuild{}, database.ProvisionerJob{}, foundationNeedsReconciliationError()
	}

	var plan *database.FoundationBuild
	if params.planBuildID != uuid.Nil {
		reviewed, err := foundationReviewedPlan(ctx, tx, current, params.planBuildID)
		if err != nil {
			return database.FoundationBuild{}, database.ProvisionerJob{}, err
		}
		plan = &reviewed
	}
	version, err := foundationBuildVersion(ctx, tx, current, params, plan)
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, err
	}
	templateIDs, err := foundationAttachedTemplateIDs(ctx, tx, current.ID)
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, err
	}

	jobInput := provisionerdserver.FoundationBuildJob{FoundationBuildID: uuid.New()}
	switch params.action {
	case database.FoundationBuildActionApply:
		if plan != nil {
			err = checkFoundationPlanCurrent(current, version, *plan, templateIDs)
			if err != nil {
				return database.FoundationBuild{}, database.ProvisionerJob{}, err
			}
			jobInput.PlanBuildID = uuid.NullUUID{UUID: plan.ID, Valid: true}
			break
		}
		if !params.allowDestructive {
			dependents, err := tx.CountFoundationDependentWorkspaces(ctx, current.ID)
			if err != nil {
				return database.FoundationBuild{}, database.ProvisionerJob{}, xerrors.Errorf("count dependent workspaces: %w", err)
			}
			// Nobody reviewed what this Apply deletes or replaces, so it
			// must not do either while workspaces depend on the foundation.
			jobInput.DenyDestructive = dependents > 0
		}
	case database.FoundationBuildActionDestroy:
		if err := checkFoundationDestroyProtection(ctx, tx, current); err != nil {
			return database.FoundationBuild{}, database.ProvisionerJob{}, err
		}
	}
	input, err := json.Marshal(jobInput)
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, xerrors.Errorf("marshal job input: %w", err)
	}

	now := dbtime.Now()
	job, err := tx.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
		ID:               uuid.New(),
		CreatedAt:        now,
		UpdatedAt:        now,
		OrganizationID:   current.OrganizationID,
		InitiatorID:      initiatorID,
		Provisioner:      current.Provisioner,
		StorageMethod:    database.ProvisionerStorageMethodFile,
		FileID:           version.FileID,
		Type:             database.ProvisionerJobTypeFoundationBuild,
		Input:            input,
		Tags:             current.ProvisionerTags,
		TraceMetadata:    pqtype.NullRawMessage{RawMessage: traceMetadata, Valid: true},
		LogsOverflowed:   false,
		RequiredAPIMinor: foundation.RequiredAPIMinor,
	})
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, xerrors.Errorf("insert provisioner job: %w", err)
	}
	err = tx.InsertFoundationBuild(ctx, database.InsertFoundationBuildParams{
		ID:                  jobInput.FoundationBuildID,
		FoundationID:        current.ID,
		OrganizationID:      current.OrganizationID,
		FoundationVersionID: version.ID,
		Action:              params.action,
		InitiatorID:         initiatorID,
		JobID:               job.ID,
		TemplateIDs:         templateIDs,
		// The provisioner server records the state build when the build
		// starts.
		InputStateBuildID: uuid.NullUUID{},
		DeleteOnSuccess:   params.deleteOnSuccess,
		CreatedAt:         now,
		UpdatedAt:         now,
	})
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, xerrors.Errorf("insert foundation build: %w", err)
	}

	if fenced {
		fence, err := tx.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
			FoundationID: current.ID,
			BuildID:      jobInput.FoundationBuildID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return database.FoundationBuild{}, database.ProvisionerJob{}, foundationFenceError(ctx, tx, current.ID)
		}
		if err != nil {
			return database.FoundationBuild{}, database.ProvisionerJob{}, xerrors.Errorf("acquire foundation build fence: %w", err)
		}
		// An Apply or Destroy that finished after the foundation was read
		// may have moved the state that the checks above relied on.
		if fence.StateBuildID != current.StateBuildID || fence.Status != current.Status {
			return database.FoundationBuild{}, database.ProvisionerJob{}, httperror.NewResponseError(http.StatusConflict, codersdk.Response{
				Message: "The foundation's state changed while the build was being created. Try again.",
			})
		}
	}

	build, err := tx.GetFoundationBuildByID(ctx, jobInput.FoundationBuildID)
	if err != nil {
		return database.FoundationBuild{}, database.ProvisionerJob{}, xerrors.Errorf("get foundation build: %w", err)
	}
	return build, job, nil
}

// foundationReviewedPlan fetches the Plan an Apply was reviewed with and
// checks that it is a successful Plan of the foundation.
func foundationReviewedPlan(ctx context.Context, tx database.Store, current database.Foundation, planBuildID uuid.UUID) (database.FoundationBuild, error) {
	invalid := func(detail string) error {
		return httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
			Message: "Invalid reviewed Plan.",
			Validations: []codersdk.ValidationError{{
				Field:  "plan_build_id",
				Detail: detail,
			}},
		})
	}

	plan, err := tx.GetFoundationBuildByID(ctx, planBuildID)
	if httpapi.Is404Error(err) || (err == nil && plan.FoundationID != current.ID) {
		return database.FoundationBuild{}, invalid("Foundation build does not exist in this foundation.")
	}
	if err != nil {
		return database.FoundationBuild{}, xerrors.Errorf("get reviewed plan: %w", err)
	}
	if plan.Action != database.FoundationBuildActionPlan {
		return database.FoundationBuild{}, invalid(fmt.Sprintf("Foundation build is a %s, not a Plan.", plan.Action))
	}
	job, err := tx.GetProvisionerJobByID(ctx, plan.JobID)
	if err != nil {
		return database.FoundationBuild{}, xerrors.Errorf("get reviewed plan job: %w", err)
	}
	if job.JobStatus != database.ProvisionerJobStatusSucceeded {
		return database.FoundationBuild{}, invalid(fmt.Sprintf("The Plan has not succeeded; its job is %s.", job.JobStatus))
	}
	return plan, nil
}

// checkFoundationPlanCurrent rejects an Apply whose reviewed Plan no longer
// describes what the Apply would do: a different version, older state, or
// different attached templates.
func checkFoundationPlanCurrent(current database.Foundation, version database.FoundationVersion, plan database.FoundationBuild, templateIDs []uuid.UUID) error {
	if plan.FoundationVersionID != version.ID {
		return httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
			Message: "The reviewed Plan is of a different version.",
			Validations: []codersdk.ValidationError{{
				Field:  "plan_build_id",
				Detail: fmt.Sprintf("The Plan is of version %s, but the Apply would use version %s.", plan.FoundationVersionID, version.ID),
			}},
		})
	}
	if plan.InputStateBuildID != current.StateBuildID {
		return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
			Message: "The reviewed Plan is stale.",
			Detail:  "The foundation's state changed after the Plan ran. Run a new Plan and review it.",
		})
	}
	if !foundation.SameTemplateIDs(plan.TemplateIDs, templateIDs) {
		return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
			Message: "The reviewed Plan is stale.",
			Detail:  "Templates were attached to or detached from the foundation after the Plan ran. Run a new Plan and review it.",
		})
	}
	return nil
}

// foundationBuildVersion picks the version a build runs. Destroy runs the
// version that produced the current state, since provider configuration lives
// in the files. Plan and Apply run the requested version, else the reviewed
// Plan's, else the latest.
func foundationBuildVersion(ctx context.Context, tx database.Store, current database.Foundation, params foundationBuildParams, plan *database.FoundationBuild) (database.FoundationVersion, error) {
	if params.action == database.FoundationBuildActionDestroy {
		if !foundationHasInfrastructure(current) {
			return database.FoundationVersion{}, httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
				Message: "The foundation has no infrastructure to destroy.",
			})
		}
		stateBuild, err := tx.GetFoundationBuildByID(ctx, current.StateBuildID.UUID)
		if err != nil {
			return database.FoundationVersion{}, xerrors.Errorf("get state build: %w", err)
		}
		version, err := tx.GetFoundationVersionByID(ctx, stateBuild.FoundationVersionID)
		if err != nil {
			return database.FoundationVersion{}, xerrors.Errorf("get state build version: %w", err)
		}
		return version, nil
	}

	versionID := params.versionID
	if versionID == uuid.Nil && plan != nil {
		versionID = plan.FoundationVersionID
	}
	if versionID == uuid.Nil {
		version, err := tx.GetLatestFoundationVersionByFoundationID(ctx, current.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return database.FoundationVersion{}, httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
				Message: "The foundation has no versions. Create a version first.",
			})
		}
		if err != nil {
			return database.FoundationVersion{}, xerrors.Errorf("get latest version: %w", err)
		}
		return version, nil
	}
	version, err := tx.GetFoundationVersionByID(ctx, versionID)
	if httpapi.Is404Error(err) || (err == nil && version.FoundationID != current.ID) {
		return database.FoundationVersion{}, httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf("Foundation version %s does not exist in this foundation.", versionID),
			Validations: []codersdk.ValidationError{{
				Field:  "version_id",
				Detail: "Foundation version does not exist in this foundation.",
			}},
		})
	}
	if err != nil {
		return database.FoundationVersion{}, xerrors.Errorf("get version: %w", err)
	}
	return version, nil
}

// foundationAttachedTemplateIDs returns the templates attached to a
// foundation, which a build passes to Terraform. Every attached template
// counts, including ones the caller cannot read.
func foundationAttachedTemplateIDs(ctx context.Context, tx database.Store, foundationID uuid.UUID) ([]uuid.UUID, error) {
	//nolint:gocritic // Builds cover every attached template, not only the ones the caller can read.
	templates, err := tx.GetTemplatesByFoundationID(dbauthz.AsSystemRestricted(ctx), foundationID)
	if err != nil {
		return nil, xerrors.Errorf("get attached templates: %w", err)
	}
	ids := make([]uuid.UUID, 0, len(templates))
	for _, template := range templates {
		ids = append(ids, template.ID)
	}
	return foundation.SortedTemplateIDs(ids), nil
}

// foundationFenceError explains why an Apply or Destroy could not take the
// foundation's build fence.
func foundationFenceError(ctx context.Context, tx database.Store, foundationID uuid.UUID) error {
	current, err := tx.GetFoundationByID(ctx, foundationID)
	if err != nil {
		return xerrors.Errorf("get foundation: %w", err)
	}
	switch {
	case current.Deleted:
		return httperror.ErrResourceNotFound
	case current.Status == database.FoundationStatusNeedsReconciliation:
		return foundationNeedsReconciliationError()
	case current.ActiveBuildID.Valid:
		return foundationBuildInProgressError(current.ActiveBuildID.UUID)
	default:
		return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
			Message: "The foundation changed while the build was being created. Try again.",
		})
	}
}

func foundationBuildInProgressError(activeBuildID uuid.UUID) error {
	return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
		Message: fmt.Sprintf("Another Apply or Destroy is in progress: foundation build %s.", activeBuildID),
		Detail:  "Wait for it to finish or cancel it.",
	})
}

func foundationNeedsReconciliationError() error {
	return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
		Message: "The foundation needs reconciliation.",
		Detail:  "An Apply or Destroy was interrupted and left the state unknown. Reconcile the foundation before running another Apply or Destroy.",
	})
}

func foundationNotNeedingReconciliationError() error {
	return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
		Message: "The foundation does not need reconciliation.",
	})
}

// foundationHasInfrastructure reports whether the foundation's authoritative
// state may hold resources that a Destroy has to remove.
func foundationHasInfrastructure(f database.Foundation) bool {
	return f.StateBuildID.Valid && f.Status != database.FoundationStatusDestroyed
}

// foundationBuildPermission returns the foundation permission that creating
// or canceling a build takes.
func foundationBuildPermission(action database.FoundationBuildAction) (policy.Action, error) {
	switch action {
	case database.FoundationBuildActionPlan:
		return policy.ActionUpdate, nil
	case database.FoundationBuildActionApply, database.FoundationBuildActionDestroy:
		return policy.ActionApply, nil
	default:
		return "", xerrors.Errorf("unknown foundation build action %q", action)
	}
}

// writeFoundationBuildError writes the response for an error from creating
// or changing a foundation build.
func writeFoundationBuildError(ctx context.Context, rw http.ResponseWriter, err error) {
	if _, ok := httperror.IsResponder(err); ok {
		httperror.WriteResponseError(ctx, rw, err)
		return
	}
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
		Message: "Internal error updating foundation.",
		Detail:  err.Error(),
	})
}

func writeFoundationApplyPermissionRequired(ctx context.Context, rw http.ResponseWriter, operation string) {
	httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
		Message: fmt.Sprintf("%s requires permission to apply the foundation.", operation),
	})
}

// writeFoundationBuild converts a newly created build and writes it as the
// response.
func (api *API) writeFoundationBuild(ctx context.Context, rw http.ResponseWriter, status int, build database.FoundationBuild, job database.ProvisionerJob) {
	jobs, err := api.Database.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
		IDs:             []uuid.UUID{job.ID},
		StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
	})
	if err != nil || len(jobs) == 0 {
		// The build was created, so fall back to the job without its queue
		// position rather than failing the request.
		api.Logger.Warn(ctx, "failed to fetch queue position of foundation build job",
			slog.F("job_id", job.ID), slog.Error(err))
		jobs = []database.GetProvisionerJobsByIDsWithQueuePositionRow{{ProvisionerJob: job}}
	}
	converted, err := convertFoundationBuild(build, convertProvisionerJob(jobs[0]))
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error converting foundation build.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, status, converted)
}

// convertFoundationBuilds converts builds for an API response, with their
// jobs and queue positions.
func (api *API) convertFoundationBuilds(ctx context.Context, builds []database.FoundationBuild) ([]codersdk.FoundationBuild, error) {
	converted := make([]codersdk.FoundationBuild, 0, len(builds))
	if len(builds) == 0 {
		return converted, nil
	}
	jobIDs := make([]uuid.UUID, 0, len(builds))
	for _, build := range builds {
		jobIDs = append(jobIDs, build.JobID)
	}
	jobs, err := api.Database.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
		IDs:             jobIDs,
		StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
	})
	if err != nil {
		return nil, xerrors.Errorf("get provisioner jobs: %w", err)
	}
	jobsByID := make(map[uuid.UUID]database.GetProvisionerJobsByIDsWithQueuePositionRow, len(jobs))
	for _, job := range jobs {
		jobsByID[job.ProvisionerJob.ID] = job
	}

	for _, build := range builds {
		job, ok := jobsByID[build.JobID]
		if !ok {
			return nil, xerrors.Errorf("provisioner job %s of foundation build %s not found", build.JobID, build.ID)
		}
		c, err := convertFoundationBuild(build, convertProvisionerJob(job))
		if err != nil {
			return nil, xerrors.Errorf("convert foundation build %s: %w", build.ID, err)
		}
		converted = append(converted, c)
	}
	return converted, nil
}

func convertFoundationBuild(build database.FoundationBuild, job codersdk.ProvisionerJob) (codersdk.FoundationBuild, error) {
	templateIDs := build.TemplateIDs
	if templateIDs == nil {
		templateIDs = []uuid.UUID{}
	}
	converted := codersdk.FoundationBuild{
		ID:                  build.ID,
		FoundationID:        build.FoundationID,
		FoundationVersionID: build.FoundationVersionID,
		BuildNumber:         build.BuildNumber,
		Action:              codersdk.FoundationBuildAction(build.Action),
		Initiator: codersdk.MinimalUser{
			ID:        build.InitiatorID,
			Username:  build.InitiatorByUsername,
			Name:      build.InitiatorByName,
			AvatarURL: build.InitiatorByAvatarUrl,
		},
		Job:               job,
		TemplateIDs:       templateIDs,
		InputStateBuildID: nullUUIDPtr(build.InputStateBuildID),
		DeleteOnSuccess:   build.DeleteOnSuccess,
		CreatedAt:         build.CreatedAt,
		UpdatedAt:         build.UpdatedAt,
	}
	if build.StateDisposition.Valid {
		disposition := codersdk.FoundationStateDisposition(build.StateDisposition.FoundationStateDisposition)
		converted.StateDisposition = &disposition
	}
	if build.PlanSummary.Valid {
		summary, err := decodeFoundationPlanSummary(build.PlanSummary.RawMessage)
		if err != nil {
			return codersdk.FoundationBuild{}, xerrors.Errorf("decode plan summary: %w", err)
		}
		converted.PlanSummary = &summary
	}
	return converted, nil
}
