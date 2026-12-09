package coderd

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/provisionerjobs"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationshttp"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
)

// @Summary Create foundation plan
// @ID create-foundation-plan
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param request body codersdk.CreateFoundationPlanRequest true "Create foundation plan request"
// @Success 201 {object} codersdk.FoundationBuild
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/plan [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundationPlan(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		apiKey     = httpmw.APIKey(r)
		foundation = httpmw.FoundationParam(r)
	)
	if !api.Authorize(r, policy.ActionUpdate, foundation) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.CreateFoundationPlanRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	planRequest := foundations.PlanRequest{
		Mode:      database.FoundationPlanModeNormal,
		VersionID: uuid.NullUUID{},
	}
	if req.PlanMode != "" {
		planRequest.Mode = database.FoundationPlanMode(req.PlanMode)
	}
	if req.VersionID != nil {
		planRequest.VersionID = uuid.NullUUID{UUID: *req.VersionID, Valid: true}
	}

	var created createdFoundationBuild
	err := foundations.WithLock(ctx, api.Database, api.Authorizer, foundation, policy.ActionUpdate, func(tx database.Store, locked *foundations.Locked) error {
		version, err := locked.CheckPlan(ctx, planRequest)
		if err != nil {
			return err
		}
		created, err = insertFoundationBuild(ctx, tx, newFoundationBuild{
			Foundation:  locked.Foundation(),
			Version:     version,
			InitiatorID: apiKey.UserID,
			Action:      database.FoundationBuildActionPlan,
			PlanMode:    database.NullFoundationPlanMode{FoundationPlanMode: planRequest.Mode, Valid: true},
			PlanBuildID: uuid.NullUUID{},
			Tags:        locked.Foundation().ProvisionerTags,
		})
		return err
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}

	api.postFoundationBuildJob(ctx, created.Job)
	httpapi.Write(ctx, rw, http.StatusCreated, convertFoundationBuild(created.Build, created.Version.Name, database.GetProvisionerJobsByIDsWithQueuePositionRow{
		ProvisionerJob: created.Job,
		QueuePosition:  0,
		QueueSize:      0,
	}))
}

// @Summary Create foundation apply
// @ID create-foundation-apply
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param request body codersdk.CreateFoundationApplyRequest true "Create foundation apply request"
// @Success 201 {object} codersdk.FoundationBuild
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/apply [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundationApply(rw http.ResponseWriter, r *http.Request) {
	if !api.Authorize(r, policy.ActionApply, httpmw.FoundationParam(r)) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.CreateFoundationApplyRequest
	if !httpapi.Read(r.Context(), rw, r, &req) {
		return
	}
	api.runFoundationPlan(rw, r, database.FoundationBuildActionApply, req.PlanBuildID)
}

// @Summary Create foundation destroy
// @ID create-foundation-destroy
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param request body codersdk.CreateFoundationDestroyRequest true "Create foundation destroy request"
// @Success 201 {object} codersdk.FoundationBuild
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/destroy [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundationDestroy(rw http.ResponseWriter, r *http.Request) {
	if !api.Authorize(r, policy.ActionApply, httpmw.FoundationParam(r)) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.CreateFoundationDestroyRequest
	if !httpapi.Read(r.Context(), rw, r, &req) {
		return
	}
	api.runFoundationPlan(rw, r, database.FoundationBuildActionDestroy, req.PlanBuildID)
}

// runFoundationPlan creates the Apply or the Destroy, which is what action
// names, that runs the Plan with the given ID, and writes the response.
func (api *API) runFoundationPlan(rw http.ResponseWriter, r *http.Request, action database.FoundationBuildAction, planBuildID uuid.UUID) {
	var (
		ctx        = r.Context()
		apiKey     = httpmw.APIKey(r)
		foundation = httpmw.FoundationParam(r)
	)

	var created createdFoundationBuild
	err := foundations.WithLock(ctx, api.Database, api.Authorizer, foundation, policy.ActionApply, func(tx database.Store, locked *foundations.Locked) error {
		plan, err := locked.CheckRun(ctx, planBuildID, action)
		if err != nil {
			return err
		}
		planJob, err := tx.GetProvisionerJobByID(ctx, plan.JobID)
		if err != nil {
			return xerrors.Errorf("get job of plan build %s: %w", plan.ID, err)
		}
		version, err := tx.GetFoundationVersionByID(ctx, plan.FoundationVersionID)
		if err != nil {
			return xerrors.Errorf("get version of plan build %s: %w", plan.ID, err)
		}
		created, err = insertFoundationBuild(ctx, tx, newFoundationBuild{
			Foundation:  locked.Foundation(),
			Version:     version,
			InitiatorID: apiKey.UserID,
			Action:      action,
			PlanMode:    database.NullFoundationPlanMode{},
			PlanBuildID: uuid.NullUUID{UUID: plan.ID, Valid: true},
			Tags:        planJob.Tags,
		})
		return err
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}

	api.postFoundationBuildJob(ctx, created.Job)
	httpapi.Write(ctx, rw, http.StatusCreated, convertFoundationBuild(created.Build, created.Version.Name, database.GetProvisionerJobsByIDsWithQueuePositionRow{
		ProvisionerJob: created.Job,
		QueuePosition:  0,
		QueueSize:      0,
	}))
}

// newFoundationBuild is a build to create.
type newFoundationBuild struct {
	Foundation  database.Foundation
	Version     database.FoundationVersion
	InitiatorID uuid.UUID
	Action      database.FoundationBuildAction
	// PlanMode is only set for a Plan.
	PlanMode database.NullFoundationPlanMode
	// PlanBuildID is the Plan that an Apply or a Destroy runs.
	PlanBuildID uuid.NullUUID
	// Tags are the provisioner tags of the build's job: the foundation's
	// for a Plan, and those of the Plan's job for an Apply or a Destroy.
	Tags map[string]string
}

// createdFoundationBuild is a build as it was created, with the job that
// runs it and its version.
type createdFoundationBuild struct {
	Build   database.FoundationBuild
	Job     database.ProvisionerJob
	Version database.FoundationVersion
}

// insertFoundationBuild inserts a build and the job that runs it. tx holds
// the lock on the foundation's row.
func insertFoundationBuild(ctx context.Context, tx database.Store, build newFoundationBuild) (createdFoundationBuild, error) {
	buildID := uuid.New()
	input, err := json.Marshal(provisionerdserver.FoundationBuildJob{FoundationBuildID: buildID})
	if err != nil {
		return createdFoundationBuild{}, xerrors.Errorf("marshal job input: %w", err)
	}
	traceMetadata, err := json.Marshal(tracing.MetadataFromContext(ctx))
	if err != nil {
		return createdFoundationBuild{}, xerrors.Errorf("marshal job metadata: %w", err)
	}

	now := dbtime.Now()
	job, err := tx.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
		ID:             uuid.New(),
		CreatedAt:      now,
		UpdatedAt:      now,
		OrganizationID: build.Foundation.OrganizationID,
		InitiatorID:    build.InitiatorID,
		Provisioner:    build.Foundation.Provisioner,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		FileID:         build.Version.FileID,
		Type:           database.ProvisionerJobTypeFoundationBuild,
		Input:          input,
		// A foundation build runs on organization-scoped provisioners.
		Tags: provisionersdk.MutateTags(uuid.Nil, build.Tags, map[string]string{
			provisionersdk.TagScope: provisionersdk.ScopeOrganization,
		}),
		TraceMetadata:  pqtype.NullRawMessage{RawMessage: traceMetadata, Valid: true},
		LogsOverflowed: false,
	})
	if err != nil {
		return createdFoundationBuild{}, xerrors.Errorf("insert provisioner job: %w", err)
	}
	err = tx.InsertFoundationBuild(ctx, database.InsertFoundationBuildParams{
		ID:                    buildID,
		CreatedAt:             now,
		UpdatedAt:             now,
		FoundationID:          build.Foundation.ID,
		OrganizationID:        build.Foundation.OrganizationID,
		FoundationVersionID:   build.Version.ID,
		Action:                build.Action,
		PlanMode:              build.PlanMode,
		InitiatorID:           build.InitiatorID,
		JobID:                 job.ID,
		PlanBuildID:           build.PlanBuildID,
		InputStateBuildID:     uuid.NullUUID{},
		ProvisionerState:      nil,
		ProvisionerStateKeyID: sql.NullString{},
	})
	if err != nil {
		return createdFoundationBuild{}, xerrors.Errorf("insert foundation build: %w", err)
	}
	inserted, err := tx.GetFoundationBuildByID(ctx, buildID)
	if err != nil {
		return createdFoundationBuild{}, xerrors.Errorf("get inserted foundation build: %w", err)
	}
	return createdFoundationBuild{Build: inserted, Job: job, Version: build.Version}, nil
}

// postFoundationBuildJob tells provisioners that a job is waiting.
func (api *API) postFoundationBuildJob(ctx context.Context, job database.ProvisionerJob) {
	if err := provisionerjobs.PostJob(api.Pubsub, job); err != nil {
		// The job is stored, and provisioners also find it without the
		// message.
		api.Logger.Error(ctx, "failed to post provisioner job to pubsub", slog.Error(err))
	}
}

func convertFoundationBuild(build database.FoundationBuild, versionName string, job database.GetProvisionerJobsByIDsWithQueuePositionRow) codersdk.FoundationBuild {
	apiBuild := codersdk.FoundationBuild{
		ID:                    build.ID,
		FoundationID:          build.FoundationID,
		FoundationVersionID:   build.FoundationVersionID,
		FoundationVersionName: versionName,
		BuildNumber:           build.BuildNumber,
		Action:                codersdk.FoundationBuildAction(build.Action),
		InitiatorID:           build.InitiatorID,
		InitiatorName:         build.InitiatorByUsername,
		Job:                   convertProvisionerJob(job),
		HasState:              build.HasState,
		CreatedAt:             build.CreatedAt,
		UpdatedAt:             build.UpdatedAt,
	}
	if build.PlanMode.Valid {
		apiBuild.PlanMode = codersdk.FoundationPlanMode(build.PlanMode.FoundationPlanMode)
	}
	if build.PlanBuildID.Valid {
		apiBuild.PlanBuildID = &build.PlanBuildID.UUID
	}
	if build.InputStateBuildID.Valid {
		apiBuild.InputStateBuildID = &build.InputStateBuildID.UUID
	}
	return apiBuild
}
