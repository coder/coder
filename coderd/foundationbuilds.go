package coderd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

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

// @Summary List foundation builds
// @ID list-foundation-builds
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param after_id query string false "After ID" format(uuid)
// @Param limit query int false "Page limit"
// @Param offset query int false "Page offset"
// @Success 200 {array} codersdk.FoundationBuild
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/builds [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationBuilds(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		foundation = httpmw.FoundationParam(r)
	)

	pagination, ok := ParsePagination(rw, r)
	if !ok {
		return
	}
	if pagination.AfterID != uuid.Nil {
		after, err := api.Database.GetFoundationBuildByID(ctx, pagination.AfterID)
		if err != nil && !httpapi.Is404Error(err) {
			foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get build at after_id: %w", err))
			return
		}
		if err != nil || after.FoundationID != foundation.ID {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: fmt.Sprintf("Record at \"after_id\" (%q) does not exist.", pagination.AfterID.String()),
			})
			return
		}
	}

	builds, jobsByID, err := api.foundationBuildsWithJobs(ctx, func(tx database.Store) ([]database.FoundationBuild, error) {
		return tx.GetFoundationBuildsByFoundationID(ctx, database.GetFoundationBuildsByFoundationIDParams{
			FoundationID: foundation.ID,
			AfterID:      pagination.AfterID,
			// #nosec G115 - Pagination offsets are small and fit in int32
			OffsetOpt: int32(pagination.Offset),
			// #nosec G115 - Pagination limits are small and fit in int32
			LimitOpt: int32(pagination.Limit),
		})
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get foundation builds: %w", err))
		return
	}
	apiBuilds, err := api.convertFoundationBuilds(ctx, builds, jobsByID)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, apiBuilds)
}

// convertFoundationBuilds converts builds with their jobs, by the job's ID,
// and the version names they need, which it reads for all of them at once.
func (api *API) convertFoundationBuilds(ctx context.Context, builds []database.FoundationBuild, jobsByID map[uuid.UUID]database.GetProvisionerJobsByIDsWithQueuePositionRow) ([]codersdk.FoundationBuild, error) {
	versionIDs := make([]uuid.UUID, 0, len(builds))
	for _, build := range builds {
		if !slices.Contains(versionIDs, build.FoundationVersionID) {
			versionIDs = append(versionIDs, build.FoundationVersionID)
		}
	}
	versions, err := api.Database.GetFoundationVersionsByIDs(ctx, versionIDs)
	if err != nil {
		return nil, xerrors.Errorf("get foundation versions: %w", err)
	}
	versionNames := make(map[uuid.UUID]string, len(versions))
	for _, version := range versions {
		versionNames[version.ID] = version.Name
	}

	apiBuilds := make([]codersdk.FoundationBuild, 0, len(builds))
	for _, build := range builds {
		versionName, ok := versionNames[build.FoundationVersionID]
		if !ok {
			return nil, xerrors.Errorf("foundation build %s has no version", build.ID)
		}
		apiBuild, err := convertFoundationBuild(build, versionName, jobsByID[build.JobID])
		if err != nil {
			return nil, err
		}
		apiBuilds = append(apiBuilds, apiBuild)
	}
	return apiBuilds, nil
}

// foundationBuildsWithJobs returns the builds that read returns, and the job
// of each of them, with its place in the queue, by the job's ID.
//
// The result of a build stores the build's row and completes its job in one
// transaction. Both reads run in one read-only transaction at repeatable
// read, so a build and its job are read as of one moment: a job that is
// completed comes with its build as the result left it.
func (api *API) foundationBuildsWithJobs(ctx context.Context, read func(tx database.Store) ([]database.FoundationBuild, error)) ([]database.FoundationBuild, map[uuid.UUID]database.GetProvisionerJobsByIDsWithQueuePositionRow, error) {
	var (
		builds   []database.FoundationBuild
		jobsByID map[uuid.UUID]database.GetProvisionerJobsByIDsWithQueuePositionRow
	)
	err := api.Database.InTx(func(tx database.Store) error {
		var err error
		builds, err = read(tx)
		if err != nil {
			return err
		}
		jobIDs := make([]uuid.UUID, 0, len(builds))
		for _, build := range builds {
			jobIDs = append(jobIDs, build.JobID)
		}
		jobs, err := tx.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
			IDs:             jobIDs,
			StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
		})
		if err != nil {
			return xerrors.Errorf("get provisioner jobs: %w", err)
		}
		jobsByID = make(map[uuid.UUID]database.GetProvisionerJobsByIDsWithQueuePositionRow, len(jobs))
		for _, job := range jobs {
			jobsByID[job.ProvisionerJob.ID] = job
		}
		for _, build := range builds {
			if _, ok := jobsByID[build.JobID]; !ok {
				return xerrors.Errorf("foundation build %s has no job", build.ID)
			}
		}
		return nil
	}, &database.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	return builds, jobsByID, nil
}

// @Summary Get foundation build
// @ID get-foundation-build
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param build path string true "Build number or ID"
// @Success 200 {object} codersdk.FoundationBuild
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/builds/{build} [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationBuild(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		foundation = httpmw.FoundationParam(r)
		build      = httpmw.FoundationBuildParam(r)
	)

	// The build is read again, as of the moment its job is read at.
	builds, jobs, err := api.foundationBuildsWithJobs(ctx, func(tx database.Store) ([]database.FoundationBuild, error) {
		build, err := tx.GetFoundationBuildByID(ctx, build.ID)
		if err != nil {
			return nil, xerrors.Errorf("get foundation build: %w", err)
		}
		return []database.FoundationBuild{build}, nil
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	build = builds[0]
	job := jobs[build.JobID]
	version, err := api.Database.GetFoundationVersionByID(ctx, build.FoundationVersionID)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get foundation version: %w", err))
		return
	}
	apiBuild, err := convertFoundationBuild(build, version.Name, job)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}

	succeeded := job.ProvisionerJob.JobStatus == database.ProvisionerJobStatusSucceeded
	switch build.Action {
	case database.FoundationBuildActionPlan:
		// The diff is stored with the Plan's result and is read after the
		// build and its job. It is given with a job that is completed.
		if job.ProvisionerJob.CompletedAt.Valid {
			diff, err := api.Database.GetFoundationBuildPlanDiffByID(ctx, build.ID)
			if err != nil {
				foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get plan diff: %w", err))
				return
			}
			apiBuild.PlanDiff = diff.PlanDiff.String
		}
		if succeeded {
			review, err := api.foundationPlanReview(ctx, foundation, build, job.ProvisionerJob)
			if err != nil {
				foundationshttp.WriteError(ctx, rw, err)
				return
			}
			apiBuild.PlanReview = &review
		}
	case database.FoundationBuildActionApply:
		if succeeded {
			row, err := api.Database.GetFoundationBuildOutputsByID(ctx, build.ID)
			if err != nil {
				foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get outputs: %w", err))
				return
			}
			outputs, err := foundations.ParseOutputs(row.Outputs)
			if err != nil {
				foundationshttp.WriteError(ctx, rw, xerrors.Errorf("parse outputs of build %s: %w", build.ID, err))
				return
			}
			apiBuild.Outputs = convertFoundationOutputs(outputs)
		}
	case database.FoundationBuildActionDestroy:
	default:
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("unhandled foundation build action %q", build.Action))
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, apiBuild)
}

// @Summary Get foundation build logs
// @ID get-foundation-build-logs
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param build path string true "Build number or ID"
// @Param after query int false "After log id"
// @Param follow query bool false "Follow log stream"
// @Param format query string false "Log output format. Accepted: 'json' (default), 'text' (plain text with RFC3339 timestamps and ANSI colors). Not supported with follow=true." Enums(json,text)
// @Success 200 {array} codersdk.ProvisionerJobLog
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/builds/{build}/logs [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationBuildLogs(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx   = r.Context()
		build = httpmw.FoundationBuildParam(r)
	)
	job, err := api.Database.GetProvisionerJobByID(ctx, build.JobID)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get job of build %s: %w", build.ID, err))
		return
	}
	api.provisionerJobLogs(rw, r, job)
}

// @Summary Cancel foundation build
// @ID cancel-foundation-build
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param build path string true "Build number or ID"
// @Param force query boolean false "End the build at once, whether or not a provisioner holds it."
// @Success 200 {object} codersdk.Response
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/builds/{build}/cancel [patch]
// @x-apidocgen {"skip": true}
func (api *API) patchFoundationBuildCancel(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		foundation = httpmw.FoundationParam(r)
		build      = httpmw.FoundationBuildParam(r)
	)
	parser := httpapi.NewQueryParamParser()
	force := parser.Boolean(r.URL.Query(), false, "force")
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid query parameters.",
			Validations: parser.Errors,
		})
		return
	}

	// A Plan is canceled with update, an Apply or a Destroy with apply.
	action := policy.ActionApply
	if build.Action == database.FoundationBuildActionPlan {
		action = policy.ActionUpdate
	}
	var (
		// completed is true when the cancel completed the build's job.
		completed bool
		forced    foundations.ForceCanceled
	)
	err := foundations.WithLock(ctx, api.Database, api.Authorizer, foundation, action, func(_ database.Store, locked *foundations.Locked) error {
		now := dbtime.Now()
		var err error
		if force {
			forced, err = locked.ForceCancel(ctx, build, now)
			if err != nil {
				return err
			}
			completed = true
			return nil
		}
		completed, err = locked.Cancel(ctx, build, now)
		return err
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if completed {
		api.publishProvisionerJobLogsEnd(ctx, build.JobID)
	}
	// A forced cancel of an Apply or a Destroy that a provisioner held ends
	// the build failed.
	if forced.WorkerID.Valid {
		foundations.NotifyBuildFailed(ctx, api.Logger, api.Database, api.NotificationsEnqueuer, foundation, build, foundations.BuildCanceled)
	}

	switch {
	case forced.WorkerID.Valid:
		httpapi.Write(ctx, rw, http.StatusOK, codersdk.Response{
			Message: "The build was ended.",
			Detail: fmt.Sprintf("Provisioner %s held the build. It was last heard from at %s.",
				api.provisionerDaemonName(ctx, foundation.OrganizationID, forced.WorkerID.UUID), forced.LastHeartbeatAt.Format(time.RFC3339)),
		})
	case completed:
		httpapi.Write(ctx, rw, http.StatusOK, codersdk.Response{
			Message: "The build was canceled.",
		})
	default:
		httpapi.Write(ctx, rw, http.StatusOK, codersdk.Response{
			Message: "The cancel of the build was requested.",
			Detail:  "The build ends when its provisioner returns.",
		})
	}
}

// publishProvisionerJobLogsEnd tells the followers of the job's logs that
// the job logs nothing more.
func (api *API) publishProvisionerJobLogsEnd(ctx context.Context, jobID uuid.UUID) {
	message, err := json.Marshal(provisionersdk.ProvisionerJobLogsNotifyMessage{EndOfLogs: true})
	if err != nil {
		api.Logger.Error(ctx, "marshal end of job logs", slog.F("job_id", jobID), slog.Error(err))
		return
	}
	if err := api.Pubsub.Publish(provisionersdk.ProvisionerJobLogsNotifyChannel(jobID), message); err != nil {
		api.Logger.Warn(ctx, "publish end of job logs", slog.F("job_id", jobID), slog.Error(err))
	}
}

// provisionerDaemonName returns how a response names a provisioner daemon of
// the organization: by its name and ID, or by its ID alone when the daemon
// is not stored any more or the caller cannot read it.
func (api *API) provisionerDaemonName(ctx context.Context, organizationID uuid.UUID, daemonID uuid.UUID) string {
	daemons, err := api.Database.GetProvisionerDaemonsByOrganization(ctx, database.GetProvisionerDaemonsByOrganizationParams{
		OrganizationID: organizationID,
		WantTags:       nil,
	})
	if err != nil {
		api.Logger.Warn(ctx, "get provisioner daemons", slog.F("organization_id", organizationID), slog.Error(err))
		return daemonID.String()
	}
	for _, daemon := range daemons {
		if daemon.ID == daemonID {
			return fmt.Sprintf("%q (%s)", daemon.Name, daemon.ID)
		}
	}
	return daemonID.String()
}

// @Summary Get foundation build state
// @ID get-foundation-build-state
// @Security CoderSessionToken
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param build path string true "Build number or ID"
// @Success 200
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/builds/{build}/state [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationBuildState(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		foundation = httpmw.FoundationParam(r)
		build      = httpmw.FoundationBuildParam(r)
	)
	if !api.Authorize(r, policy.ActionApply, foundation) {
		httpapi.Forbidden(rw)
		return
	}
	api.writeFoundationBuildState(ctx, rw, build.ID)
}

// @Summary Get foundation state
// @ID get-foundation-state
// @Security CoderSessionToken
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Success 200
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/state [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationState(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		foundation = httpmw.FoundationParam(r)
	)
	if !api.Authorize(r, policy.ActionApply, foundation) {
		httpapi.Forbidden(rw)
		return
	}
	summary, err := foundations.SummaryByID(ctx, api.Database, foundation.ID)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if !summary.StateBuildID.Valid {
		foundationshttp.WriteError(ctx, rw, foundations.ErrFoundationStateNotFound)
		return
	}
	api.writeFoundationBuildState(ctx, rw, summary.StateBuildID.UUID)
}

// maxFoundationStateRequestBytes bounds the body of a state push. The state
// file travels as base64: a file of foundations.MaxStateBytes is about 43 MiB
// on one line, and about 45.3 MiB in lines of 64 characters that end in CR
// and LF.
const maxFoundationStateRequestBytes = 46 << 20

// @Summary Push foundation state
// @ID push-foundation-state
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param request body codersdk.SetFoundationStateRequest true "Set foundation state request"
// @Success 201 {object} codersdk.FoundationBuild
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/state [put]
// @x-apidocgen {"skip": true}
func (api *API) putFoundationState(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		apiKey     = httpmw.APIKey(r)
		foundation = httpmw.FoundationParam(r)
	)
	if !api.Authorize(r, policy.ActionApply, foundation) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.SetFoundationStateRequest
	if !httpapi.ReadLimit(ctx, rw, r, maxFoundationStateRequestBytes, &req) {
		return
	}
	if err := foundations.CheckStateSize(req.State); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	state, err := foundations.ParseState(req.State)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	push := foundations.StatePush{
		State:                state,
		StateBytes:           int64(len(req.State)),
		ExpectedStateBuildID: uuid.NullUUID{},
		Force:                req.Force,
		VersionID:            uuid.NullUUID{},
	}
	if req.ExpectedStateBuildID != nil {
		push.ExpectedStateBuildID = uuid.NullUUID{UUID: *req.ExpectedStateBuildID, Valid: true}
	}
	if req.VersionID != nil {
		push.VersionID = uuid.NullUUID{UUID: *req.VersionID, Valid: true}
	}

	var created createdFoundationBuild
	err = foundations.WithLock(ctx, api.Database, api.Authorizer, foundation, policy.ActionApply, func(tx database.Store, locked *foundations.Locked) error {
		version, err := locked.CheckStatePush(ctx, push)
		if err != nil {
			return err
		}
		created, err = insertFoundationBuild(ctx, tx, newFoundationBuild{
			Foundation:  locked.Foundation(),
			Version:     version,
			InitiatorID: apiKey.UserID,
			Action:      database.FoundationBuildActionPlan,
			PlanMode:    database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeNormal, Valid: true},
			PlanBuildID: uuid.NullUUID{},
			Tags:        locked.Foundation().ProvisionerTags,
			State:       req.State,
		})
		return err
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}

	api.writeCreatedFoundationBuild(ctx, rw, created)
}

// writeFoundationBuildState writes the Terraform state file that a build
// holds as the response, with the build's ID in a header. A build that holds
// none gets 404.
func (api *API) writeFoundationBuildState(ctx context.Context, rw http.ResponseWriter, buildID uuid.UUID) {
	row, err := api.Database.GetFoundationBuildProvisionerStateByID(ctx, buildID)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get state of build %s: %w", buildID, err))
		return
	}
	if len(row.ProvisionerState) == 0 {
		foundationshttp.WriteError(ctx, rw, foundations.ErrBuildStateNotFound)
		return
	}
	rw.Header().Set(codersdk.FoundationStateBuildIDHeader, buildID.String())
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusOK)
	if _, err := rw.Write(row.ProvisionerState); err != nil {
		api.Logger.Debug(ctx, "failed to write foundation build state response", slog.F("foundation_build_id", buildID), slog.Error(err))
	}
}

// foundationPlanReview returns whether a Plan that succeeded can be run now,
// and the templates whose workspaces running it may affect.
func (api *API) foundationPlanReview(ctx context.Context, foundation database.Foundation, plan database.FoundationBuild, planJob database.ProvisionerJob) (codersdk.FoundationPlanReview, error) {
	summary, err := foundations.SummaryByID(ctx, api.Database, foundation.ID)
	if err != nil {
		return codersdk.FoundationPlanReview{}, err
	}
	dependents, err := api.Database.GetFoundationDependentWorkspaceCountsByTemplate(ctx, foundation.ID)
	if err != nil {
		return codersdk.FoundationPlanReview{}, xerrors.Errorf("get dependent workspace counts: %w", err)
	}
	payload, err := summary.RunPayload(ctx, api.Database, plan)
	if err != nil {
		return codersdk.FoundationPlanReview{}, err
	}
	review := codersdk.FoundationPlanReview{
		CanApply:      true,
		BlockedReason: "",
		Templates:     convertFoundationTemplates(dependents),
	}
	if err := summary.ReviewPlan(foundation, plan, planJob, payload, dependents); err != nil {
		reason, ok := foundationshttp.PlanBlockedReason(err)
		if !ok {
			return codersdk.FoundationPlanReview{}, xerrors.Errorf("review plan build %s: %w", plan.ID, err)
		}
		review.CanApply = false
		review.BlockedReason = reason
	}
	return review, nil
}

// convertFoundationOutputs converts outputs as coderd/foundations returns
// them, which is without the values of sensitive outputs.
func convertFoundationOutputs(outputs []foundations.Output) []codersdk.FoundationOutput {
	apiOutputs := make([]codersdk.FoundationOutput, 0, len(outputs))
	for _, output := range outputs {
		apiOutputs = append(apiOutputs, codersdk.FoundationOutput{
			Name:      output.Name,
			Type:      output.Type,
			Sensitive: output.Sensitive,
			Value:     output.Value,
		})
	}
	return apiOutputs
}

// convertFoundationTemplates converts the templates that are attached to a
// foundation or have workspaces that depend on it.
func convertFoundationTemplates(templates []database.GetFoundationDependentWorkspaceCountsByTemplateRow) []codersdk.FoundationTemplate {
	apiTemplates := make([]codersdk.FoundationTemplate, 0, len(templates))
	for _, template := range templates {
		apiTemplates = append(apiTemplates, codersdk.FoundationTemplate{
			ID:                  template.TemplateID,
			Name:                template.TemplateName,
			Attached:            template.Attached,
			DependentWorkspaces: template.DependentWorkspaces,
			RunningWorkspaces:   template.RunningWorkspaces,
			StoppedWorkspaces:   template.StoppedWorkspaces,
			ActiveBuilds:        template.ActiveBuilds,
		})
	}
	return apiTemplates
}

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

	api.writeCreatedFoundationBuild(ctx, rw, created)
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

	api.writeCreatedFoundationBuild(ctx, rw, created)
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
	// State is the Terraform state file that the Plan of a state push
	// carries.
	State []byte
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

	// A Plan that carries state reads the state it carries.
	inputStateBuildID := uuid.NullUUID{}
	if len(build.State) > 0 {
		inputStateBuildID = uuid.NullUUID{UUID: buildID, Valid: true}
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
		InputStateBuildID:     inputStateBuildID,
		ProvisionerState:      build.State,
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

// writeCreatedFoundationBuild tells provisioners that the build's job is
// waiting and writes the build as the response.
func (api *API) writeCreatedFoundationBuild(ctx context.Context, rw http.ResponseWriter, created createdFoundationBuild) {
	api.postFoundationBuildJob(ctx, created.Job)
	apiBuild, err := convertFoundationBuild(created.Build, created.Version.Name, database.GetProvisionerJobsByIDsWithQueuePositionRow{
		ProvisionerJob: created.Job,
		QueuePosition:  0,
		QueueSize:      0,
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusCreated, apiBuild)
}

// postFoundationBuildJob tells provisioners that a job is waiting.
func (api *API) postFoundationBuildJob(ctx context.Context, job database.ProvisionerJob) {
	if err := provisionerjobs.PostJob(api.Pubsub, job); err != nil {
		// The job is stored, and provisioners also find it without the
		// message.
		api.Logger.Error(ctx, "failed to post provisioner job to pubsub", slog.Error(err))
	}
}

func convertFoundationBuild(build database.FoundationBuild, versionName string, job database.GetProvisionerJobsByIDsWithQueuePositionRow) (codersdk.FoundationBuild, error) {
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
	if job.ProvisionerJob.WorkerID.Valid {
		apiBuild.LastHeartbeatAt = &job.ProvisionerJob.UpdatedAt
	}
	if build.PlanSummary.Valid {
		summary, err := foundations.ParsePlanSummary(build.PlanSummary.RawMessage)
		if err != nil {
			return codersdk.FoundationBuild{}, xerrors.Errorf("foundation build %s: %w", build.ID, err)
		}
		apiBuild.PlanSummary = &codersdk.FoundationPlanSummary{
			ResourceChanges: make([]codersdk.FoundationResourceChange, 0, len(summary.ResourceChanges)),
			OutputChanges:   make([]codersdk.FoundationOutputChange, 0, len(summary.OutputChanges)),
		}
		for _, change := range summary.ResourceChanges {
			apiBuild.PlanSummary.ResourceChanges = append(apiBuild.PlanSummary.ResourceChanges, codersdk.FoundationResourceChange{
				Address: change.Address,
				Actions: change.Actions,
			})
		}
		for _, change := range summary.OutputChanges {
			apiBuild.PlanSummary.OutputChanges = append(apiBuild.PlanSummary.OutputChanges, codersdk.FoundationOutputChange{
				Name:         change.Name,
				Actions:      change.Actions,
				AfterUnknown: change.AfterUnknown,
				Sensitive:    change.Sensitive,
			})
		}
	}
	return apiBuild, nil
}
