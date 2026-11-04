// Package wsbuilder provides the Builder object, which encapsulates the common business logic of inserting a new
// workspace build into the database.
package wsbuilder

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/dynamicparameters"
	"github.com/coder/coder/v2/coderd/files"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpapi/httperror"
	"github.com/coder/coder/v2/coderd/prebuilds"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/terraform/tfparse"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	previewtypes "github.com/coder/preview/types"
)

// Builder encapsulates the business logic of inserting a new workspace build into the database.
//
// Builder follows the so-called "Builder" pattern where options that customize the kind of build you get return
// a new instance of the Builder with the option applied.
//
// Example:
//
// b = wsbuilder.New(workspace, transition).VersionID(vID).Initiator(me)
// build, job, err := b.Build(...)
type Builder struct {
	// settings that control the kind of build you get
	workspace        database.Workspace
	trans            database.WorkspaceTransition
	version          versionTarget
	state            stateTarget
	logLevel         string
	deploymentValues *codersdk.DeploymentValues
	experiments      codersdk.Experiments
	usageChecker     UsageChecker

	richParameterValues     []codersdk.WorkspaceBuildParameter
	secrets                 []codersdk.WorkspaceSecretInput
	initiator               uuid.UUID
	reason                  database.BuildReason
	templateVersionPresetID uuid.UUID
	// useCurrentFoundationSnapshot supplies a stop or delete build with the
	// template's current foundation snapshot instead of the state-paired one.
	useCurrentFoundationSnapshot bool

	// used during build, makes function arguments less verbose
	ctx       context.Context
	store     database.Store
	fileCache *files.CacheCloser

	// cache of objects, so we only fetch once
	template                             *database.Template
	templateVersion                      *database.TemplateVersion
	templateVersionJob                   *database.ProvisionerJob
	terraformValues                      *database.TemplateVersionTerraformValue
	templateVersionParameters            *[]previewtypes.Parameter
	templateVersionVariables             *[]database.TemplateVersionVariable
	templateVersionWorkspaceTags         *[]database.TemplateVersionWorkspaceTag
	lastBuild                            *database.WorkspaceBuild
	lastBuildErr                         *error
	lastBuildParameters                  *[]database.WorkspaceBuildParameter
	lastBuildJob                         *database.ProvisionerJob
	parameterNames                       *[]string
	parameterValues                      *[]string
	templateVersionPresetParameterValues *[]database.TemplateVersionPresetParameter
	parameterRender                      dynamicparameters.Renderer
	workspaceTags                        *map[string]string

	prebuiltWorkspaceBuildStage  sdkproto.PrebuiltWorkspaceBuildStage
	verifyNoLegacyParametersOnce bool

	buildMetrics *Metrics
}

type UsageChecker interface {
	CheckBuildUsage(ctx context.Context, store database.Store, templateVersion *database.TemplateVersion, transition database.WorkspaceTransition) (UsageCheckResponse, error)
}

type UsageCheckResponse struct {
	Permitted bool
	Message   string
}

type NoopUsageChecker struct{}

var _ UsageChecker = NoopUsageChecker{}

func (NoopUsageChecker) CheckBuildUsage(_ context.Context, _ database.Store, _ *database.TemplateVersion, _ database.WorkspaceTransition) (UsageCheckResponse, error) {
	return UsageCheckResponse{
		Permitted: true,
	}, nil
}

// versionTarget expresses how to determine the template version for the build.
//
// The zero value of this struct means to use the version from the last build.  If there is no last build,
// the build will fail.
//
// setting active: true means to use the active version from the template.
//
// setting specific to a non-nil value means to use the provided template version ID.
//
// active and specific are mutually exclusive and setting them both results in undefined behavior.
type versionTarget struct {
	active   bool
	specific *uuid.UUID
}

// stateTarget expresses how to determine the provisioner state for the build.
//
// The zero value of this struct means to use state from the last build.  If there is no last build, no state is
// provided (i.e. first build on a newly created workspace).
//
// setting orphan: true means not to send any state.  This can be used to deleted orphaned workspaces
//
// setting explicit to a non-nil value means to use the provided state
//
// orphan and explicit are mutually exclusive and setting them both results in undefined behavior.
type stateTarget struct {
	orphan   bool
	explicit *[]byte
}

func New(w database.Workspace, t database.WorkspaceTransition, uc UsageChecker) Builder {
	return Builder{workspace: w, trans: t, usageChecker: uc}
}

// Methods that customize the build are public, have a struct receiver and return a new Builder.

func (b Builder) VersionID(v uuid.UUID) Builder {
	// nolint: revive
	b.version = versionTarget{specific: &v}
	return b
}

func (b Builder) ActiveVersion() Builder {
	// nolint: revive
	b.version = versionTarget{active: true}
	return b
}

func (b Builder) State(state []byte) Builder {
	// nolint: revive
	b.state = stateTarget{explicit: &state}
	return b
}

func (b Builder) Orphan() Builder {
	// nolint: revive
	b.state = stateTarget{orphan: true}
	return b
}

// UseCurrentFoundationSnapshot supplies a stop or delete build with the
// template's current foundation snapshot instead of the snapshot paired with
// the workspace's state. It is the way out when the paired snapshot is stale,
// for example because the foundation rotated a credential the template's
// provider config reads. It requires template update and is rejected for
// starts, which always use the current snapshot.
func (b Builder) UseCurrentFoundationSnapshot() Builder {
	// nolint: revive
	b.useCurrentFoundationSnapshot = true
	return b
}

func (b Builder) LogLevel(l string) Builder {
	// nolint: revive
	b.logLevel = l
	return b
}

func (b Builder) DeploymentValues(dv *codersdk.DeploymentValues) Builder {
	// nolint: revive
	b.deploymentValues = dv
	return b
}

func (b Builder) Experiments(exp codersdk.Experiments) Builder {
	// nolint: revive
	cpy := make(codersdk.Experiments, len(exp))
	copy(cpy, exp)
	b.experiments = cpy
	return b
}

func (b Builder) Initiator(u uuid.UUID) Builder {
	// nolint: revive
	b.initiator = u
	return b
}

func (b Builder) Reason(r database.BuildReason) Builder {
	// nolint: revive
	b.reason = r
	return b
}

func (b Builder) RichParameterValues(p []codersdk.WorkspaceBuildParameter) Builder {
	// nolint: revive
	b.richParameterValues = p
	return b
}

// Secrets sets or removes workspace secrets in the same transaction as the
// build. Secrets are never forwarded to the provisioner; the agent manifest
// delivers them at runtime. Inputs must already be validated.
func (b Builder) Secrets(s []codersdk.WorkspaceSecretInput) Builder {
	//nolint:revive // Builder methods return a modified copy by value.
	b.secrets = s
	return b
}

// MarkPrebuild indicates that a prebuilt workspace is being built.
func (b Builder) MarkPrebuild() Builder {
	// nolint: revive
	b.prebuiltWorkspaceBuildStage = sdkproto.PrebuiltWorkspaceBuildStage_CREATE
	return b
}

// MarkPrebuiltWorkspaceClaim indicates that a prebuilt workspace is being claimed.
func (b Builder) MarkPrebuiltWorkspaceClaim() Builder {
	// nolint: revive
	b.prebuiltWorkspaceBuildStage = sdkproto.PrebuiltWorkspaceBuildStage_CLAIM
	return b
}

// SetLastWorkspaceBuildInTx prepopulates the Builder's cache with the last workspace build.  This allows us
// to avoid a repeated database query when the Builder's caller also needs the workspace build, e.g. auto-start &
// auto-stop.
//
// CAUTION: only call this method from within a database transaction with RepeatableRead isolation.  This transaction
// MUST be the database.Store you call Build() with.
func (b Builder) SetLastWorkspaceBuildInTx(build *database.WorkspaceBuild) Builder {
	// nolint: revive
	b.lastBuild = build
	return b
}

// SetLastWorkspaceBuildJobInTx prepopulates the Builder's cache with the last workspace build job.  This allows us
// to avoid a repeated database query when the Builder's caller also needs the workspace build job, e.g. auto-start &
// auto-stop.
//
// CAUTION: only call this method from within a database transaction with RepeatableRead isolation.  This transaction
// MUST be the database.Store you call Build() with.
func (b Builder) SetLastWorkspaceBuildJobInTx(job *database.ProvisionerJob) Builder {
	// nolint: revive
	b.lastBuildJob = job
	return b
}

func (b Builder) TemplateVersionPresetID(id uuid.UUID) Builder {
	// nolint: revive
	b.templateVersionPresetID = id
	return b
}

func (b Builder) BuildMetrics(m *Metrics) Builder {
	// nolint: revive
	b.buildMetrics = m
	return b
}

// ErrParameterValidation is a sentinel indicating that a workspace
// build failed because a template-version parameter could not be
// validated (missing required value, immutable change, etc.).
var ErrParameterValidation = xerrors.New("parameter validation failed")

type BuildError struct {
	// Status is a suitable HTTP status code
	Status  int
	Message string
	Wrapped error
}

func (e BuildError) Error() string {
	if e.Wrapped == nil {
		return e.Message
	}
	return e.Wrapped.Error()
}

func (e BuildError) Unwrap() error {
	return e.Wrapped
}

func (e BuildError) Response() (int, codersdk.Response) {
	// If the wrapped error knows how to produce its own response
	// (e.g. DiagnosticError with Validations), prefer that over
	// the generic BuildError response.
	if inner, ok := httperror.IsResponder(e.Wrapped); ok {
		return inner.Response()
	}

	return e.Status, codersdk.Response{
		Message: e.Message,
		Detail:  e.Error(),
	}
}

// Build computes and inserts a new workspace build into the database.  If authFunc is provided, it also performs
// authorization preflight checks.
func (b *Builder) Build(
	ctx context.Context,
	store database.Store,
	fileCache *files.Cache,
	authFunc func(action policy.Action, object rbac.Objecter) bool,
	auditBaggage audit.WorkspaceBuildBaggage,
) (
	*database.WorkspaceBuild, *database.ProvisionerJob, []database.GetEligibleProvisionerDaemonsByProvisionerJobIDsRow, error,
) {
	var err error
	b.ctx, err = audit.BaggageToContext(ctx, auditBaggage)
	if err != nil {
		return nil, nil, nil, xerrors.Errorf("create audit baggage: %w", err)
	}

	b.fileCache = files.NewCacheCloser(fileCache)
	// Always close opened files during the build
	defer b.fileCache.Close()

	// Run the build in a transaction with RepeatableRead isolation, and retries.
	// RepeatableRead isolation ensures that we get a consistent view of the database while
	// computing the new build.  This simplifies the logic so that we do not need to worry if
	// later reads are consistent with earlier ones.
	var workspaceBuild *database.WorkspaceBuild
	var provisionerJob *database.ProvisionerJob
	var provisionerDaemons []database.GetEligibleProvisionerDaemonsByProvisionerJobIDsRow
	err = database.ReadModifyUpdate(store, func(tx database.Store) error {
		var err error
		b.store = tx
		workspaceBuild, provisionerJob, provisionerDaemons, err = b.buildTx(authFunc)
		return err
	})
	if err != nil {
		b.recordBuildMetrics(provisionerJob, err)
		return nil, nil, nil, xerrors.Errorf("build tx: %w", err)
	}
	b.recordBuildMetrics(provisionerJob, nil)
	return workspaceBuild, provisionerJob, provisionerDaemons, nil
}

// recordBuildMetrics records the workspace build enqueue metric if metrics are
// configured. It determines the appropriate build reason label, using "prebuild"
// for prebuild operations instead of the database reason.
func (b *Builder) recordBuildMetrics(job *database.ProvisionerJob, err error) {
	if b.buildMetrics == nil {
		return
	}
	if job == nil || !job.Provisioner.Valid() {
		return
	}

	// Determine the build reason for metrics. Prebuilds use BuildReasonInitiator
	// in the database but we want to track them separately in metrics.
	buildReason := string(b.reason)
	if b.prebuiltWorkspaceBuildStage == sdkproto.PrebuiltWorkspaceBuildStage_CREATE {
		buildReason = provisionerdserver.BuildReasonPrebuild
	}

	b.buildMetrics.RecordBuildEnqueued(string(job.Provisioner), buildReason, string(b.trans), err)
}

// buildTx contains the business logic of computing a new build.  Attributes of the new database objects are computed
// in a functional style, rather than imperative, to emphasize the logic of how they are defined.  A simple cache
// of database-fetched objects is stored on the struct to ensure we only fetch things once, even if they are used in
// the calculation of multiple attributes.
//
// In order to utilize this cache, the functions that compute build attributes use a pointer receiver type.
func (b *Builder) buildTx(authFunc func(action policy.Action, object rbac.Objecter) bool) (
	*database.WorkspaceBuild, *database.ProvisionerJob, []database.GetEligibleProvisionerDaemonsByProvisionerJobIDsRow, error,
) {
	if b.useCurrentFoundationSnapshot && b.trans == database.WorkspaceTransitionStart {
		msg := "The current foundation snapshot can only be requested for stop and delete builds. Starts always use it."
		return nil, nil, nil, BuildError{http.StatusBadRequest, msg, xerrors.New(msg)}
	}
	if authFunc != nil {
		err := b.authorize(authFunc)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	err := b.checkTemplateVersionMatchesTemplate()
	if err != nil {
		return nil, nil, nil, err
	}
	err = b.checkTemplateJobStatus()
	if err != nil {
		return nil, nil, nil, err
	}
	err = b.checkUsage()
	if err != nil {
		return nil, nil, nil, err
	}
	err = b.checkRunningBuild()
	if err != nil {
		return nil, nil, nil, err
	}

	template, err := b.getTemplate()
	if err != nil {
		return nil, nil, nil, BuildError{http.StatusInternalServerError, "failed to fetch template", err}
	}

	snapshots, err := b.getFoundationSnapshots()
	if err != nil {
		return nil, nil, nil, err // already wrapped BuildError
	}

	templateVersionJob, err := b.getTemplateVersionJob()
	if err != nil {
		return nil, nil, nil, BuildError{
			http.StatusInternalServerError, "failed to fetch template version job", err,
		}
	}

	// if we haven't been told specifically who initiated, default to owner
	if b.initiator == uuid.Nil {
		b.initiator = b.workspace.OwnerID
	}
	// default reason is initiator
	if b.reason == "" {
		b.reason = database.BuildReasonInitiator
	}

	workspaceBuildID := uuid.New()
	input, err := json.Marshal(provisionerdserver.WorkspaceProvisionJob{
		WorkspaceBuildID:             workspaceBuildID,
		LogLevel:                     b.logLevel,
		PrebuiltWorkspaceBuildStage:  b.prebuiltWorkspaceBuildStage,
		UseCurrentFoundationSnapshot: b.useCurrentFoundationSnapshot,
	})
	if err != nil {
		return nil, nil, nil, BuildError{
			http.StatusInternalServerError,
			"marshal provision job",
			err,
		}
	}
	traceMetadataRaw, err := json.Marshal(tracing.MetadataFromContext(b.ctx))
	if err != nil {
		return nil, nil, nil, BuildError{http.StatusInternalServerError, "marshal metadata", err}
	}

	tags, err := b.getProvisionerTags()
	if err != nil {
		return nil, nil, nil, err // already wrapped BuildError
	}

	now := dbtime.Now()
	provisionerJob, err := b.store.InsertProvisionerJob(b.ctx, database.InsertProvisionerJobParams{
		ID:             uuid.New(),
		CreatedAt:      now,
		UpdatedAt:      now,
		InitiatorID:    b.initiator,
		OrganizationID: template.OrganizationID,
		Provisioner:    template.Provisioner,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		StorageMethod:  templateVersionJob.StorageMethod,
		FileID:         templateVersionJob.FileID,
		Input:          input,
		Tags:           tags,
		TraceMetadata: pqtype.NullRawMessage{
			Valid:      true,
			RawMessage: traceMetadataRaw,
		},
		LogsOverflowed:   false,
		RequiredAPIMinor: snapshots.requiredAPIMinor,
	})
	if err != nil {
		return nil, nil, nil, BuildError{http.StatusInternalServerError, "insert provisioner job", err}
	}

	// nolint:gocritic // The user performing this request may not have permission
	// to read all provisioner daemons. We need to retrieve the eligible
	// provisioner daemons for this job to show in the UI if there is no
	// matching provisioner daemon.
	provisionerDaemons, err := b.store.GetEligibleProvisionerDaemonsByProvisionerJobIDs(dbauthz.AsWorkspaceBuilder(b.ctx), []uuid.UUID{provisionerJob.ID})
	if err != nil {
		// NOTE: we do **not** want to fail a workspace build if we fail to
		// retrieve provisioner daemons. This is just to show in the UI if there
		// is no matching provisioner daemon for the job.
		provisionerDaemons = []database.GetEligibleProvisionerDaemonsByProvisionerJobIDsRow{}
	}

	templateVersionID, err := b.getTemplateVersionID()
	if err != nil {
		return nil, nil, nil, BuildError{http.StatusInternalServerError, "compute template version ID", err}
	}
	buildNum, err := b.getBuildNumber()
	if err != nil {
		return nil, nil, nil, BuildError{http.StatusInternalServerError, "compute build number", err}
	}
	state, err := b.getState()
	if err != nil {
		return nil, nil, nil, BuildError{http.StatusInternalServerError, "compute build state", err}
	}

	var workspaceBuild database.WorkspaceBuild
	err = b.store.InTx(func(store database.Store) error {
		names, values, err := b.getParameters()
		if err != nil {
			// getParameters already wraps errors in BuildError
			return err
		}

		if b.templateVersionPresetID == uuid.Nil {
			presetID, err := prebuilds.FindMatchingPresetID(b.ctx, store, templateVersionID, names, values)
			if err != nil {
				return BuildError{http.StatusInternalServerError, "find matching preset", err}
			}
			b.templateVersionPresetID = presetID
		}

		err = store.InsertWorkspaceBuild(b.ctx, database.InsertWorkspaceBuildParams{
			ID:                workspaceBuildID,
			CreatedAt:         now,
			UpdatedAt:         now,
			WorkspaceID:       b.workspace.ID,
			TemplateVersionID: templateVersionID,
			BuildNumber:       buildNum,
			ProvisionerState:  state,
			InitiatorID:       b.initiator,
			Transition:        b.trans,
			JobID:             provisionerJob.ID,
			Reason:            b.reason,
			Deadline:          time.Time{}, // set by provisioner upon completion
			MaxDeadline:       time.Time{}, // set by provisioner upon completion
			TemplateVersionPresetID: uuid.NullUUID{
				UUID:  b.templateVersionPresetID,
				Valid: b.templateVersionPresetID != uuid.Nil,
			},
			FoundationSnapshotID:      snapshots.pinned,
			StateFoundationSnapshotID: snapshots.statePaired,
		})
		if err != nil {
			code := http.StatusInternalServerError
			if rbac.IsUnauthorizedError(err) {
				code = http.StatusForbidden
			} else if database.IsUniqueViolation(err) {
				// Concurrent builds may result in duplicate
				// workspace_builds_workspace_id_build_number_key.
				code = http.StatusConflict
			}
			return BuildError{code, "insert workspace build", err}
		}

		err = store.InsertWorkspaceBuildParameters(b.ctx, database.InsertWorkspaceBuildParametersParams{
			WorkspaceBuildID: workspaceBuildID,
			Name:             names,
			Value:            values,
		})
		if err != nil {
			return BuildError{http.StatusInternalServerError, "insert workspace build parameters: %w", err}
		}

		if err := b.persistSecrets(store, workspaceBuildID); err != nil {
			return err
		}

		workspaceBuild, err = store.GetWorkspaceBuildByID(b.ctx, workspaceBuildID)
		if err != nil {
			return BuildError{http.StatusInternalServerError, "get workspace build", err}
		}

		// If the requestor is trying to orphan-delete a workspace and there are no
		// provisioners available, we should complete the build and mark the
		// workspace as deleted ourselves.
		// There are cases where tagged provisioner daemons have been decommissioned
		// without deleting the relevant workspaces, and without any provisioners
		// available these workspaces cannot be deleted.
		// Orphan-deleting a workspace sends an empty state to Terraform, which means
		// it won't actually delete anything. So we actually don't need to execute a
		// provisioner job at all for an orphan delete, but deleting without a workspace
		// build or provisioner job would result in no audit log entry, which is a deal-breaker.
		hasActiveEligibleProvisioner := false
		for _, pd := range provisionerDaemons {
			age := now.Sub(pd.ProvisionerDaemon.LastSeenAt.Time)
			if age <= provisionerdserver.StaleInterval {
				hasActiveEligibleProvisioner = true
				break
			}
		}
		if b.state.orphan && !hasActiveEligibleProvisioner {
			// nolint: gocritic // User won't necessarily have the permission to do this so we act as a system user.
			if err := store.UpdateProvisionerJobWithCompleteWithStartedAtByID(dbauthz.AsWorkspaceBuilder(b.ctx), database.UpdateProvisionerJobWithCompleteWithStartedAtByIDParams{
				CompletedAt: sql.NullTime{Valid: true, Time: now},
				Error:       sql.NullString{Valid: false},
				ErrorCode:   sql.NullString{Valid: false},
				ID:          provisionerJob.ID,
				StartedAt:   sql.NullTime{Valid: true, Time: now},
				UpdatedAt:   now,
			}); err != nil {
				return BuildError{http.StatusInternalServerError, "mark orphan-delete provisioner job as completed", err}
			}

			// Re-fetch the completed provisioner job.
			if pj, err := store.GetProvisionerJobByID(b.ctx, provisionerJob.ID); err == nil {
				provisionerJob = pj
			}

			if err := store.UpdateWorkspaceDeletedByID(b.ctx, database.UpdateWorkspaceDeletedByIDParams{
				ID:      b.workspace.ID,
				Deleted: true,
			}); err != nil {
				return BuildError{http.StatusInternalServerError, "mark workspace as deleted", err}
			}

			//nolint:gocritic // Clearing a deleted workspace's secrets is bookkeeping, not a user write.
			if err := store.ClearWorkspaceSecretsByWorkspaceID(dbauthz.AsWorkspaceSecretManager(b.ctx), b.workspace.ID); err != nil {
				return BuildError{http.StatusInternalServerError, "clear workspace secrets on orphan delete", err}
			}

			// Soft-delete any agents tied to this workspace so the
			// aws-instance-identity handler doesn't keep seeing
			// orphaned rows. Mirrors the path in
			// provisionerdserver.CompleteJob. See #25155.
			//nolint:gocritic // System-restricted: bookkeeping inside an already-authorized delete transaction.
			if err := store.SoftDeleteWorkspaceAgentsByWorkspaceID(dbauthz.AsSystemRestricted(b.ctx), b.workspace.ID); err != nil {
				return BuildError{http.StatusInternalServerError, "soft-delete workspace agents on orphan delete", err}
			}
		}

		return nil
	}, nil)
	if err != nil {
		return nil, nil, nil, err
	}

	return &workspaceBuild, &provisionerJob, provisionerDaemons, nil
}

// persistSecrets links workspace secrets to the new build inside the build
// transaction. Earlier builds' rows are not cleared here: the previous
// build's agent may still be running until this build's job completes, so
// provisionerdserver clears them on completion.
//
// Copying forward is bookkeeping, not a user writing secrets,
// so it runs as the workspace secret manager. This lets autostart, the build
// orchestrator, and other non-user initiators rebuild workspaces that hold
// secrets. Secrets in the request are authorized as the build's actor, and
// removals are authorized in authorize.
func (b *Builder) persistSecrets(store database.Store, workspaceBuildID uuid.UUID) error {
	requestedNames := make(map[string]struct{}, len(b.secrets))
	claimedEnvNames := make(map[string]struct{}, len(b.secrets))
	claimedFilePaths := make(map[string]struct{}, len(b.secrets))
	for _, secret := range b.secrets {
		requestedNames[secret.Name] = struct{}{}
		if secret.IsRemoval() {
			continue
		}
		if secret.EnvName != "" {
			claimedEnvNames[secret.EnvName] = struct{}{}
		}
		if secret.FilePath != "" {
			claimedFilePaths[secret.FilePath] = struct{}{}
		}
	}

	//nolint:gocritic // See the function comment.
	managerCtx := dbauthz.AsWorkspaceSecretManager(b.ctx)

	var previous []database.WorkspaceSecret
	lastBuild, err := b.getLastBuild()
	switch {
	case xerrors.Is(err, sql.ErrNoRows):
		// First build; nothing to copy forward.
	case err != nil:
		return BuildError{http.StatusInternalServerError, "get last build", err}
	case b.prebuiltWorkspaceBuildStage == sdkproto.PrebuiltWorkspaceBuildStage_CLAIM:
		// The previous build belongs to the prebuild's system owner. Its
		// secrets must not transfer to the claimant; only secrets the
		// claimant sends apply. The prebuild's rows are cleared when this
		// build completes.
	default:
		// getLastBuild was cached before the new build row was inserted, so
		// it is the build being superseded.
		previous, err = store.ListActiveWorkspaceSecrets(managerCtx, lastBuild.ID)
		if err != nil {
			return BuildError{http.StatusInternalServerError, "list workspace secrets", err}
		}
	}

	for _, prev := range previous {
		if prev.Ephemeral {
			continue
		}
		if _, named := requestedNames[prev.Name]; named {
			continue
		}
		// A secret applies as a whole: a requested secret that claims any of
		// its targets supersedes it entirely.
		if _, claimed := claimedEnvNames[prev.EnvName]; claimed && prev.EnvName != "" {
			continue
		}
		if _, claimed := claimedFilePaths[prev.FilePath]; claimed && prev.FilePath != "" {
			continue
		}
		if err := b.insertSecret(managerCtx, store, workspaceBuildID, codersdk.WorkspaceSecretInput{
			Name:     prev.Name,
			EnvName:  prev.EnvName,
			FilePath: prev.FilePath,
		}, prev.Value.String, database.WorkspaceSecretSourceCarryForward); err != nil {
			return err
		}
	}

	for _, secret := range b.secrets {
		if secret.IsRemoval() {
			continue
		}
		if err := b.insertSecret(b.ctx, store, workspaceBuildID, secret, *secret.Value, database.WorkspaceSecretSourceRequest); err != nil {
			return err
		}
	}
	return nil
}

// insertSecret links a secret with the given value to the build. The input's
// Value is ignored.
func (b *Builder) insertSecret(ctx context.Context, store database.Store, workspaceBuildID uuid.UUID, secret codersdk.WorkspaceSecretInput, value string, source database.WorkspaceSecretSource) error {
	_, err := store.InsertWorkspaceSecret(ctx, database.InsertWorkspaceSecretParams{
		ID:               uuid.New(),
		WorkspaceID:      b.workspace.ID,
		WorkspaceBuildID: workspaceBuildID,
		Name:             secret.Name,
		Value:            sql.NullString{String: value, Valid: true},
		ValueKeyID:       sql.NullString{}, // dbcrypt sets this when encryption is enabled.
		EnvName:          secret.EnvName,
		FilePath:         secret.FilePath,
		Ephemeral:        secret.Ephemeral,
		Source:           source,
	})
	if err == nil {
		return nil
	}
	switch {
	case database.IsUniqueViolation(err, database.UniqueWorkspaceSecretsBuildEnvNameIndex):
		return BuildError{http.StatusBadRequest, fmt.Sprintf("workspace secret %q: env_name is already used by another workspace secret", secret.Name), err}
	case database.IsUniqueViolation(err, database.UniqueWorkspaceSecretsBuildFilePathIndex):
		return BuildError{http.StatusBadRequest, fmt.Sprintf("workspace secret %q: file_path is already used by another workspace secret", secret.Name), err}
	case database.IsCheckViolation(err):
		// The per-build limit triggers are the only check violations a
		// validated request can reach.
		return BuildError{http.StatusBadRequest, fmt.Sprintf("Workspace secret %q exceeds a per-build limit on the number of secrets, their total value bytes, or their env value bytes.", secret.Name), err}
	case rbac.IsUnauthorizedError(err):
		return BuildError{http.StatusForbidden, fmt.Sprintf("Not authorized to set workspace secret %q on this workspace.", secret.Name), err}
	}
	return BuildError{http.StatusInternalServerError, fmt.Sprintf("set workspace secret %q", secret.Name), err}
}

func (b *Builder) getTemplate() (*database.Template, error) {
	if b.template != nil {
		return b.template, nil
	}
	t, err := b.store.GetTemplateByID(b.ctx, b.workspace.TemplateID)
	if err != nil {
		return nil, xerrors.Errorf("get template %s: %w", b.workspace.TemplateID, err)
	}
	b.template = &t
	return b.template, nil
}

func (b *Builder) getTemplateVersionJob() (*database.ProvisionerJob, error) {
	if b.templateVersionJob != nil {
		return b.templateVersionJob, nil
	}
	v, err := b.getTemplateVersion()
	if err != nil {
		return nil, xerrors.Errorf("get template version so we can get provisioner job: %w", err)
	}
	j, err := b.store.GetProvisionerJobByID(b.ctx, v.JobID)
	if err != nil {
		return nil, xerrors.Errorf("get template provisioner job %s: %w", v.JobID, err)
	}
	b.templateVersionJob = &j
	return b.templateVersionJob, err
}

func (b *Builder) getTemplateVersion() (*database.TemplateVersion, error) {
	if b.templateVersion != nil {
		return b.templateVersion, nil
	}
	id, err := b.getTemplateVersionID()
	if err != nil {
		return nil, xerrors.Errorf("get template version ID so we can get version: %w", err)
	}
	v, err := b.store.GetTemplateVersionByID(b.ctx, id)
	if err != nil {
		return nil, xerrors.Errorf("get template version %s: %w", id, err)
	}
	b.templateVersion = &v
	return b.templateVersion, err
}

func (b *Builder) getTemplateVersionID() (uuid.UUID, error) {
	if b.version.specific != nil {
		return *b.version.specific, nil
	}
	if b.version.active {
		t, err := b.getTemplate()
		if err != nil {
			return uuid.Nil, xerrors.Errorf("get template so we can get active version: %w", err)
		}
		return t.ActiveVersionID, nil
	}
	// default is prior version
	bld, err := b.getLastBuild()
	if err != nil {
		return uuid.Nil, xerrors.Errorf("get last build so we can get version: %w", err)
	}
	return bld.TemplateVersionID, nil
}

func (b *Builder) getTemplateTerraformValues() (*database.TemplateVersionTerraformValue, error) {
	if b.terraformValues != nil {
		return b.terraformValues, nil
	}
	v, err := b.getTemplateVersion()
	if err != nil {
		return nil, xerrors.Errorf("get template version so we can get terraform values: %w", err)
	}
	vals, err := b.store.GetTemplateVersionTerraformValues(b.ctx, v.ID)
	if err != nil {
		if !xerrors.Is(err, sql.ErrNoRows) {
			return nil, xerrors.Errorf("builder get template version terraform values %s: %w", v.JobID, err)
		}

		// Old versions do not have terraform values, so we can ignore ErrNoRows and use an empty value.
		vals = database.TemplateVersionTerraformValue{
			TemplateVersionID:   v.ID,
			UpdatedAt:           time.Time{},
			CachedPlan:          nil,
			CachedModuleFiles:   uuid.NullUUID{},
			ProvisionerdVersion: "",
		}
	}
	b.terraformValues = &vals
	return b.terraformValues, nil
}

func (b *Builder) getDynamicParameterRenderer() (dynamicparameters.Renderer, error) {
	if b.parameterRender != nil {
		return b.parameterRender, nil
	}

	tv, err := b.getTemplateVersion()
	if err != nil {
		return nil, xerrors.Errorf("get template version to get parameters: %w", err)
	}

	job, err := b.getTemplateVersionJob()
	if err != nil {
		return nil, xerrors.Errorf("get template version job to get parameters: %w", err)
	}

	tfVals, err := b.getTemplateTerraformValues()
	if err != nil {
		return nil, xerrors.Errorf("get template version terraform values: %w", err)
	}

	variableValues, err := b.getTemplateVersionVariables()
	if err != nil {
		return nil, xerrors.Errorf("get template version variables: %w", err)
	}

	renderer, err := dynamicparameters.Prepare(b.ctx, b.store, b.fileCache, tv.ID,
		dynamicparameters.WithTemplateVersion(*tv),
		dynamicparameters.WithProvisionerJob(*job),
		dynamicparameters.WithTerraformValues(*tfVals),
		dynamicparameters.WithTemplateVariableValues(variableValues),
		dynamicparameters.WithPreviewOptions(dynamicparameters.PreviewOptions(b.deploymentValues)...),
	)
	if err != nil {
		return nil, xerrors.Errorf("get template version renderer: %w", err)
	}

	b.parameterRender = renderer
	return renderer, nil
}

func (b *Builder) getLastBuild() (*database.WorkspaceBuild, error) {
	if b.lastBuild != nil {
		return b.lastBuild, nil
	}
	// last build might not exist, so we also store the error to prevent repeated queries
	// for a non-existing build
	if b.lastBuildErr != nil {
		return nil, *b.lastBuildErr
	}
	bld, err := b.store.GetLatestWorkspaceBuildByWorkspaceID(b.ctx, b.workspace.ID)
	if err != nil {
		err = xerrors.Errorf("get workspace %s last build: %w", b.workspace.ID, err)
		b.lastBuildErr = &err
		return nil, err
	}
	b.lastBuild = &bld
	return b.lastBuild, nil
}

// firstBuild returns true if this is the first build of the workspace, i.e. there are no prior builds.
func (b *Builder) firstBuild() (bool, error) {
	_, err := b.getLastBuild()
	if xerrors.Is(err, sql.ErrNoRows) {
		// first build!
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, nil
}

func (b *Builder) getBuildNumber() (int32, error) {
	bld, err := b.getLastBuild()
	if xerrors.Is(err, sql.ErrNoRows) {
		// first build!
		return 1, nil
	}
	if err != nil {
		return 0, xerrors.Errorf("get last build to compute build number: %w", err)
	}
	return bld.BuildNumber + 1, nil
}

func (b *Builder) getState() ([]byte, error) {
	if b.state.orphan {
		// Orphan means empty state.
		return nil, nil
	}
	if b.state.explicit != nil {
		return *b.state.explicit, nil
	}
	// Default is to use state from prior build
	bld, err := b.getLastBuild()
	if xerrors.Is(err, sql.ErrNoRows) {
		// last build does not exist, which implies empty state
		return nil, nil
	}
	if err != nil {
		return nil, xerrors.Errorf("get last build to get state: %w", err)
	}
	// nolint: gocritic // Workspace builder needs to read provisioner state for the new build.
	state, err := b.store.GetWorkspaceBuildProvisionerStateByID(dbauthz.AsWorkspaceBuilder(b.ctx), bld.ID)
	if err != nil {
		return nil, xerrors.Errorf("get workspace build provisioner state: %w", err)
	}
	return state.ProvisionerState, nil
}

// foundationSnapshots is what a new build gets from its template's
// foundation.
type foundationSnapshots struct {
	// pinned is the snapshot whose outputs the build receives.
	pinned uuid.NullUUID
	// statePaired is the snapshot paired with the provisioner state the build
	// starts from. Completion overwrites it only when the build returns
	// authoritative state, so builds that the job reaper completes or that
	// are canceled while pending keep the right pairing.
	statePaired uuid.NullUUID
	// requiredAPIMinor is the provisionerd API minor version the build's job
	// needs. Builds with a foundation context need a daemon that supplies
	// foundation outputs.
	requiredAPIMinor int32
}

// getFoundationSnapshots works out the foundation snapshots of the new build.
// Starts pin the template's current snapshot. Stops and deletes reuse the
// snapshot paired with the state they act on, unless the caller asked for the
// current one, and orphan deletes get none. No foundation lock is taken; a
// Destroy that starts after this read checks for dependent workspaces again
// when its job is acquired.
func (b *Builder) getFoundationSnapshots() (foundationSnapshots, error) {
	template, err := b.getTemplate()
	if err != nil {
		return foundationSnapshots{}, BuildError{http.StatusInternalServerError, "failed to fetch template", err}
	}

	var snapshots foundationSnapshots
	// Explicit state keeps the previous pairing, since nothing says which
	// snapshot it was produced with. Orphan deletes start without state.
	if !b.state.orphan {
		lastBuild, err := b.getLastBuild()
		switch {
		case xerrors.Is(err, sql.ErrNoRows):
			// The first build starts without state.
		case err != nil:
			return foundationSnapshots{}, BuildError{http.StatusInternalServerError, "failed to fetch prior build", err}
		default:
			snapshots.statePaired = lastBuild.StateFoundationSnapshotID
		}
	}

	switch {
	case b.trans == database.WorkspaceTransitionStart:
		current, attached, err := b.getTemplateFoundation(template)
		if err != nil {
			return foundationSnapshots{}, err
		}
		if attached {
			if err := b.checkFoundationNotDestroying(current); err != nil {
				return foundationSnapshots{}, err
			}
			snapshots.pinned = current.OutputSnapshotID
		}
	case b.state.orphan:
		// Terraform gets no state to act on, so it needs no outputs.
	case b.useCurrentFoundationSnapshot:
		current, attached, err := b.getTemplateFoundation(template)
		if err != nil {
			return foundationSnapshots{}, err
		}
		if attached {
			snapshots.pinned = current.OutputSnapshotID
		}
	default:
		snapshots.pinned = snapshots.statePaired
	}

	if snapshots.pinned.Valid || template.FoundationID.Valid {
		snapshots.requiredAPIMinor = foundation.RequiredAPIMinor
	}
	return snapshots, nil
}

// getTemplateFoundation returns the foundation the template is attached to.
// attached is false when the template is not attached to one that exists.
func (b *Builder) getTemplateFoundation(template *database.Template) (current database.Foundation, attached bool, err error) {
	if !template.FoundationID.Valid {
		return database.Foundation{}, false, nil
	}
	// Workspace owners need no foundation permissions to build, and
	// autostart, prebuilds and chats build as subjects without them. The
	// workspace builder subject reads foundations, but not snapshot values.
	// nolint:gocritic // See above.
	current, err = b.store.GetFoundationByID(dbauthz.AsWorkspaceBuilder(b.ctx), template.FoundationID.UUID)
	if err != nil {
		return database.Foundation{}, false, BuildError{http.StatusInternalServerError, "failed to fetch the template's foundation", err}
	}
	if current.Deleted {
		return database.Foundation{}, false, nil
	}
	return current, true, nil
}

// checkFoundationNotDestroying rejects a start while the foundation's active
// build is a Destroy, since the workspace would depend on infrastructure that
// is going away.
func (b *Builder) checkFoundationNotDestroying(current database.Foundation) error {
	if !current.ActiveBuildID.Valid {
		return nil
	}
	// nolint:gocritic // See getTemplateFoundation.
	active, err := b.store.GetFoundationBuildByID(dbauthz.AsWorkspaceBuilder(b.ctx), current.ActiveBuildID.UUID)
	if err != nil {
		return BuildError{http.StatusInternalServerError, "failed to fetch the foundation's active build", err}
	}
	if active.Action == database.FoundationBuildActionDestroy {
		msg := fmt.Sprintf("The template's foundation %q is being destroyed. Workspaces of this template can't start until the Destroy finishes.", current.Name)
		return BuildError{http.StatusConflict, msg, xerrors.New(msg)}
	}
	return nil
}

func (b *Builder) getParameters() (names, values []string, err error) {
	if b.parameterNames != nil {
		return *b.parameterNames, *b.parameterValues, nil
	}

	// Always reject legacy parameters.
	err = b.verifyNoLegacyParameters()
	if err != nil {
		return nil, nil, BuildError{http.StatusBadRequest, "Unable to build workspace with unsupported parameters", err}
	}

	if b.usingDynamicParameters() {
		names, values, err = b.getDynamicParameters()
	} else {
		names, values, err = b.getClassicParameters()
	}

	if err != nil {
		return nil, nil, xerrors.Errorf("get parameters: %w", err)
	}

	b.parameterNames = &names
	b.parameterValues = &values
	return names, values, nil
}

func (b *Builder) getDynamicParameters() (names, values []string, err error) {
	lastBuildParameters, err := b.getLastBuildParameters()
	if err != nil {
		return nil, nil, BuildError{http.StatusInternalServerError, "failed to fetch last build parameters", err}
	}

	presetParameterValues, err := b.getPresetParameterValues()
	if err != nil {
		return nil, nil, BuildError{http.StatusInternalServerError, "failed to fetch preset parameter values", err}
	}

	render, err := b.getDynamicParameterRenderer()
	if err != nil {
		return nil, nil, BuildError{http.StatusInternalServerError, "failed to get dynamic parameter renderer", err}
	}

	firstBuild, err := b.firstBuild()
	if err != nil {
		return nil, nil, BuildError{http.StatusInternalServerError, "failed to check if first build", err}
	}

	buildValues, err := dynamicparameters.ResolveParameters(b.ctx, b.workspace.OwnerID, render, firstBuild,
		b.trans,
		lastBuildParameters,
		b.richParameterValues,
		presetParameterValues)
	if err != nil {
		return nil, nil, BuildError{http.StatusBadRequest, "resolve parameters", err}
	}

	names = make([]string, 0, len(buildValues))
	values = make([]string, 0, len(buildValues))
	for k, v := range buildValues {
		names = append(names, k)
		values = append(values, v)
	}

	return names, values, nil
}

func (b *Builder) getClassicParameters() (names, values []string, err error) {
	templateVersionParameters, err := b.getTemplateVersionParameters()
	if err != nil {
		return nil, nil, BuildError{http.StatusInternalServerError, "failed to fetch template version parameters", err}
	}
	lastBuildParameters, err := b.getLastBuildParameters()
	if err != nil {
		return nil, nil, BuildError{http.StatusInternalServerError, "failed to fetch last build parameters", err}
	}
	presetParameterValues, err := b.getPresetParameterValues()
	if err != nil {
		return nil, nil, BuildError{http.StatusInternalServerError, "failed to fetch preset parameter values", err}
	}

	lastBuildParameterValues := db2sdk.WorkspaceBuildParameters(lastBuildParameters)
	resolver := codersdk.ParameterResolver{
		Rich: lastBuildParameterValues,
	}

	for _, templateVersionParameter := range templateVersionParameters {
		tvp, err := db2sdk.TemplateVersionParameterFromPreview(templateVersionParameter)
		if err != nil {
			return nil, nil, BuildError{http.StatusInternalServerError, "failed to convert template version parameter", err}
		}

		value, err := resolver.ValidateResolve(
			tvp,
			b.findNewBuildParameterValue(templateVersionParameter.Name, presetParameterValues),
		)
		if err != nil {
			// At this point, we've queried all the data we need from the database,
			// so the only errors are problems with the request (missing data, failed
			// validation, immutable parameters, etc.)
			return nil, nil, BuildError{http.StatusBadRequest, fmt.Sprintf("Unable to validate parameter %q", templateVersionParameter.Name), errors.Join(ErrParameterValidation, err)}
		}

		names = append(names, templateVersionParameter.Name)
		values = append(values, value)
	}

	// An alternate stop version may omit parameters that the next start
	// still needs. Only start builds should narrow the stored parameter set.
	// Delete builds also keep them so a failed delete doesn't leave the
	// workspace with a truncated set, matching the dynamic parameter path.
	if b.trans != database.WorkspaceTransitionStart {
		for _, parameter := range lastBuildParameters {
			if slices.Contains(names, parameter.Name) {
				continue
			}
			names = append(names, parameter.Name)
			values = append(values, parameter.Value)
		}
	}

	b.parameterNames = &names
	b.parameterValues = &values
	return names, values, nil
}

func (b *Builder) findNewBuildParameterValue(name string, presets []database.TemplateVersionPresetParameter) *codersdk.WorkspaceBuildParameter {
	for _, v := range presets {
		if v.Name == name {
			return &codersdk.WorkspaceBuildParameter{
				Name:  v.Name,
				Value: v.Value,
			}
		}
	}

	for _, v := range b.richParameterValues {
		if v.Name == name {
			return &v
		}
	}
	return nil
}

func (b *Builder) getLastBuildParameters() ([]database.WorkspaceBuildParameter, error) {
	if b.lastBuildParameters != nil {
		return *b.lastBuildParameters, nil
	}
	bld, err := b.getLastBuild()
	if xerrors.Is(err, sql.ErrNoRows) {
		// if the build doesn't exist, then clearly there can be no parameters.
		b.lastBuildParameters = &[]database.WorkspaceBuildParameter{}
		return *b.lastBuildParameters, nil
	}
	if err != nil {
		return nil, xerrors.Errorf("get last build to get parameters: %w", err)
	}
	values, err := b.store.GetWorkspaceBuildParameters(b.ctx, bld.ID)
	if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
		return nil, xerrors.Errorf("get last build %s parameters: %w", bld.ID, err)
	}
	b.lastBuildParameters = &values
	return values, nil
}

func (b *Builder) getTemplateVersionParameters() ([]previewtypes.Parameter, error) {
	if b.templateVersionParameters != nil {
		return *b.templateVersionParameters, nil
	}
	tvID, err := b.getTemplateVersionID()
	if err != nil {
		return nil, xerrors.Errorf("get template version ID to get parameters: %w", err)
	}
	tvp, err := b.store.GetTemplateVersionParameters(b.ctx, tvID)
	if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
		return nil, xerrors.Errorf("get template version %s parameters: %w", tvID, err)
	}
	b.templateVersionParameters = ptr.Ref(slice.List(tvp, dynamicparameters.TemplateVersionParameter))
	return *b.templateVersionParameters, nil
}

func (b *Builder) getTemplateVersionVariables() ([]database.TemplateVersionVariable, error) {
	if b.templateVersionVariables != nil {
		return *b.templateVersionVariables, nil
	}
	tvID, err := b.getTemplateVersionID()
	if err != nil {
		return nil, xerrors.Errorf("get template version ID to get variables: %w", err)
	}
	tvs, err := b.store.GetTemplateVersionVariables(b.ctx, tvID)
	if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
		return nil, xerrors.Errorf("get template version %s variables: %w", tvID, err)
	}
	b.templateVersionVariables = &tvs
	return tvs, nil
}

// verifyNoLegacyParameters verifies that initiator can't start the workspace build
// if it uses legacy parameters (database.ParameterSchemas).
func (b *Builder) verifyNoLegacyParameters() error {
	if b.verifyNoLegacyParametersOnce {
		return nil
	}
	b.verifyNoLegacyParametersOnce = true

	// Block starting the workspace with legacy parameters.
	if b.trans != database.WorkspaceTransitionStart {
		return nil
	}

	templateVersionJob, err := b.getTemplateVersionJob()
	if err != nil {
		return xerrors.Errorf("failed to fetch template version job: %w", err)
	}

	parameterSchemas, err := b.store.GetParameterSchemasByJobID(b.ctx, templateVersionJob.ID)
	if xerrors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return xerrors.Errorf("failed to get parameter schemas: %w", err)
	}

	if len(parameterSchemas) > 0 {
		return xerrors.Errorf("Legacy parameters in use on this version are not supported anymore. Contact your administrator for assistance.")
	}
	return nil
}

func (b *Builder) getLastBuildJob() (*database.ProvisionerJob, error) {
	if b.lastBuildJob != nil {
		return b.lastBuildJob, nil
	}
	bld, err := b.getLastBuild()
	if err != nil {
		return nil, xerrors.Errorf("get last build to get job: %w", err)
	}
	job, err := b.store.GetProvisionerJobByID(b.ctx, bld.JobID)
	if err != nil {
		return nil, xerrors.Errorf("get build provisioner job %s: %w", bld.JobID, err)
	}
	b.lastBuildJob = &job
	return b.lastBuildJob, nil
}

func (b *Builder) getProvisionerTags() (map[string]string, error) {
	if b.workspaceTags != nil {
		return *b.workspaceTags, nil
	}

	var tags map[string]string
	var err error

	if b.usingDynamicParameters() {
		tags, err = b.getDynamicProvisionerTags()
	} else {
		tags, err = b.getClassicProvisionerTags()
	}
	if err != nil {
		return nil, xerrors.Errorf("get provisioner tags: %w", err)
	}

	b.workspaceTags = &tags
	return *b.workspaceTags, nil
}

func (b *Builder) getDynamicProvisionerTags() (map[string]string, error) {
	// Step 1: Mutate template manually set version tags
	templateVersionJob, err := b.getTemplateVersionJob()
	if err != nil {
		return nil, BuildError{http.StatusInternalServerError, "failed to fetch template version job", err}
	}
	annotationTags := provisionersdk.MutateTags(b.workspace.OwnerID, templateVersionJob.Tags)

	tags := map[string]string{}
	for name, value := range annotationTags {
		tags[name] = value
	}

	// Step 2: Fetch tags from the template
	render, err := b.getDynamicParameterRenderer()
	if err != nil {
		return nil, BuildError{http.StatusInternalServerError, "failed to get dynamic parameter renderer", err}
	}

	names, values, err := b.getParameters()
	if err != nil {
		return nil, xerrors.Errorf("tags render: %w", err)
	}

	vals := make(map[string]string, len(names))
	for i, name := range names {
		if i >= len(values) {
			return nil, BuildError{
				http.StatusInternalServerError,
				fmt.Sprintf("parameter names and values mismatch, %d names & %d values", len(names), len(values)),
				xerrors.New("names and values mismatch"),
			}
		}
		vals[name] = values[i]
	}

	output, diags := render.Render(b.ctx, b.workspace.OwnerID, vals)
	tagErr := dynamicparameters.CheckTags(output, diags)
	if tagErr != nil {
		return nil, BuildError{http.StatusBadRequest, "workspace tags validation failed", tagErr}
	}

	for k, v := range output.WorkspaceTags.Tags() {
		tags[k] = v
	}

	return tags, nil
}

func (b *Builder) getClassicProvisionerTags() (map[string]string, error) {
	// Step 1: Mutate template version tags
	templateVersionJob, err := b.getTemplateVersionJob()
	if err != nil {
		return nil, BuildError{http.StatusInternalServerError, "failed to fetch template version job", err}
	}
	annotationTags := provisionersdk.MutateTags(b.workspace.OwnerID, templateVersionJob.Tags)

	tags := map[string]string{}
	for name, value := range annotationTags {
		tags[name] = value
	}

	// Step 2: Mutate workspace tags:
	// - Get workspace tags from the template version job
	// - Get template version variables from the template version as they can be
	//   referenced in workspace tags
	// - Get parameters from the workspace build as they can also be referenced
	//   in workspace tags
	// - Evaluate workspace tags given the above inputs
	workspaceTags, err := b.getTemplateVersionWorkspaceTags()
	if err != nil {
		return nil, BuildError{http.StatusInternalServerError, "failed to fetch template version workspace tags", err}
	}
	tvs, err := b.getTemplateVersionVariables()
	if err != nil {
		return nil, BuildError{http.StatusInternalServerError, "failed to fetch template version variables", err}
	}
	varsM := make(map[string]string)
	for _, tv := range tvs {
		// FIXME: do this in Terraform? This is a bit of a hack.
		if tv.Value == "" {
			varsM[tv.Name] = tv.DefaultValue
		} else {
			varsM[tv.Name] = tv.Value
		}
	}
	parameterNames, parameterValues, err := b.getParameters()
	if err != nil {
		return nil, err // already wrapped BuildError
	}
	paramsM := make(map[string]string)
	for i, name := range parameterNames {
		paramsM[name] = parameterValues[i]
	}

	evalCtx := tfparse.BuildEvalContext(varsM, paramsM)
	for _, workspaceTag := range workspaceTags {
		expr, diags := hclsyntax.ParseExpression([]byte(workspaceTag.Value), "expression.hcl", hcl.InitialPos)
		if diags.HasErrors() {
			return nil, BuildError{http.StatusBadRequest, "failed to parse workspace tag value", xerrors.Errorf(diags.Error())}
		}

		val, diags := expr.Value(evalCtx)
		if diags.HasErrors() {
			return nil, BuildError{http.StatusBadRequest, "failed to evaluate workspace tag value", xerrors.Errorf(diags.Error())}
		}

		// Do not use "val.AsString()" as it can panic
		str, err := tfparse.CtyValueString(val)
		if err != nil {
			return nil, BuildError{http.StatusBadRequest, "failed to marshal cty.Value as string", err}
		}
		tags[workspaceTag.Key] = str
	}
	return tags, nil
}

func (b *Builder) getTemplateVersionWorkspaceTags() ([]database.TemplateVersionWorkspaceTag, error) {
	if b.templateVersionWorkspaceTags != nil {
		return *b.templateVersionWorkspaceTags, nil
	}

	templateVersion, err := b.getTemplateVersion()
	if err != nil {
		return nil, xerrors.Errorf("get template version: %w", err)
	}

	workspaceTags, err := b.store.GetTemplateVersionWorkspaceTags(b.ctx, templateVersion.ID)
	if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
		return nil, xerrors.Errorf("get template version workspace tags: %w", err)
	}

	b.templateVersionWorkspaceTags = &workspaceTags
	return *b.templateVersionWorkspaceTags, nil
}

func (b *Builder) getPresetParameterValues() ([]database.TemplateVersionPresetParameter, error) {
	if b.templateVersionPresetParameterValues != nil {
		return *b.templateVersionPresetParameterValues, nil
	}

	if b.templateVersionPresetID == uuid.Nil {
		return []database.TemplateVersionPresetParameter{}, nil
	}

	// Fetch and cache these, since we'll need them to override requested values if a preset was chosen
	presetParameters, err := b.store.GetPresetParametersByPresetID(b.ctx, b.templateVersionPresetID)
	if err != nil {
		return nil, xerrors.Errorf("failed to get preset parameters: %w", err)
	}
	b.templateVersionPresetParameterValues = ptr.Ref(presetParameters)
	return *b.templateVersionPresetParameterValues, nil
}

// authorize performs build authorization pre-checks using the provided authFunc
func (b *Builder) authorize(authFunc func(action policy.Action, object rbac.Objecter) bool) error {
	// Doing this up front saves a lot of work if the user doesn't have permission.
	// This is checked again in the dbauthz layer, but the check is cached
	// and will be a noop later.
	var action policy.Action
	switch b.trans {
	case database.WorkspaceTransitionDelete:
		action = policy.ActionDelete
	case database.WorkspaceTransitionStart:
		action = policy.ActionWorkspaceStart
		if b.workspace.DormantAt.Valid {
			// Dormant workspaces can't be started directly; they are
			// first "woken" by unsetting dormancy, which makes the
			// workspace.start permission apply.
			action = policy.ActionUpdate
		}
	case database.WorkspaceTransitionStop:
		action = policy.ActionWorkspaceStop
	default:
		msg := fmt.Sprintf("Transition %q not supported.", b.trans)
		return BuildError{http.StatusBadRequest, msg, xerrors.New(msg)}
	}

	// Try default workspace authorization first
	authorized := authFunc(action, b.workspace)

	// Special handling for prebuilt workspace deletion
	if !authorized && action == policy.ActionDelete && b.workspace.IsPrebuild() {
		authorized = authFunc(action, b.workspace.AsPrebuild())
	}

	if !authorized {
		if authFunc(policy.ActionRead, b.workspace) {
			// If the user can read the workspace, but not delete/create/update. Show
			// a more helpful error. They are allowed to know the workspace exists.
			return BuildError{
				Status:  http.StatusForbidden,
				Message: fmt.Sprintf("You do not have permission to %s this workspace.", action),
				Wrapped: xerrors.New(httpapi.ResourceForbiddenResponse.Detail),
			}
		}
		// We use the same wording as the httpapi to avoid leaking the existence of the workspace
		return BuildError{http.StatusNotFound, httpapi.ResourceNotFoundResponse.Message, xerrors.New(httpapi.ResourceNotFoundResponse.Message)}
	}

	// Removals delete a stored secret without inserting a row, so dbauthz
	// never sees them; authorize them here.
	for _, secret := range b.secrets {
		if !secret.IsRemoval() {
			continue
		}
		if !authFunc(policy.ActionUpdate, b.workspace.WorkspaceSecretRBACObject()) {
			msg := fmt.Sprintf("Not authorized to remove workspace secret %q on this workspace.", secret.Name)
			return BuildError{http.StatusForbidden, msg, xerrors.New(msg)}
		}
		break
	}

	template, err := b.getTemplate()
	if err != nil {
		return BuildError{http.StatusInternalServerError, "failed to fetch template", err}
	}

	// If custom state, deny request since user could be corrupting or leaking
	// cloud state.
	if b.state.explicit != nil || b.state.orphan {
		if !authFunc(policy.ActionUpdate, template.RBACObject()) {
			return BuildError{http.StatusForbidden, "Only template managers may provide custom state", xerrors.New("Only template managers may provide custom state")}
		}
	}

	// Supplying outputs the state was not built with can change what
	// Terraform destroys, so it takes the same permission as custom state.
	if b.useCurrentFoundationSnapshot && !authFunc(policy.ActionUpdate, template.RBACObject()) {
		msg := "Only template managers may use the current foundation snapshot."
		return BuildError{http.StatusForbidden, msg, xerrors.New(msg)}
	}

	if b.logLevel != "" && !authFunc(policy.ActionRead, rbac.ResourceDeploymentConfig) {
		return BuildError{
			http.StatusBadRequest,
			"Workspace builds with a custom log level are restricted to administrators only.",
			xerrors.New("Workspace builds with a custom log level are restricted to administrators only."),
		}
	}

	if b.logLevel != "" && b.deploymentValues != nil && !b.deploymentValues.EnableTerraformDebugMode {
		return BuildError{
			http.StatusBadRequest,
			"Terraform debug mode is disabled in the deployment configuration.",
			xerrors.New("Terraform debug mode is disabled in the deployment configuration."),
		}
	}
	return nil
}

func (b *Builder) checkTemplateVersionMatchesTemplate() error {
	template, err := b.getTemplate()
	if err != nil {
		return BuildError{http.StatusInternalServerError, "failed to fetch template", err}
	}
	templateVersion, err := b.getTemplateVersion()
	if xerrors.Is(err, sql.ErrNoRows) {
		return BuildError{http.StatusBadRequest, "template version does not exist", err}
	}
	if err != nil {
		return BuildError{http.StatusInternalServerError, "failed to fetch template version", err}
	}
	if !templateVersion.TemplateID.Valid || templateVersion.TemplateID.UUID != template.ID {
		return BuildError{
			http.StatusBadRequest,
			"template version doesn't match template",
			xerrors.Errorf("templateVersion.TemplateID = %+v, template.ID = %s",
				templateVersion.TemplateID, template.ID),
		}
	}
	return nil
}

func (b *Builder) checkTemplateJobStatus() error {
	templateVersion, err := b.getTemplateVersion()
	if err != nil {
		return BuildError{http.StatusInternalServerError, "failed to fetch template version", err}
	}

	templateVersionJob, err := b.getTemplateVersionJob()
	if err != nil {
		return BuildError{
			http.StatusInternalServerError, "failed to fetch template version job", err,
		}
	}

	templateVersionJobStatus := codersdk.ProvisionerJobStatus(templateVersionJob.JobStatus)
	switch templateVersionJobStatus {
	case codersdk.ProvisionerJobPending, codersdk.ProvisionerJobRunning:
		msg := fmt.Sprintf("The provided template version is %s. Wait for it to complete importing!", templateVersionJobStatus)

		return BuildError{
			http.StatusNotAcceptable,
			msg,
			xerrors.New(msg),
		}
	case codersdk.ProvisionerJobFailed:
		msg := fmt.Sprintf("The provided template version %q has failed to import: %q. You cannot build workspaces with it!", templateVersion.Name, templateVersionJob.Error.String)
		return BuildError{
			http.StatusBadRequest,
			msg,
			xerrors.New(msg),
		}
	case codersdk.ProvisionerJobCanceled:
		msg := fmt.Sprintf("The provided template version %q has failed to import: %q. You cannot build workspaces with it!", templateVersion.Name, templateVersionJob.Error.String)
		return BuildError{
			http.StatusBadRequest,
			msg,
			xerrors.New(msg),
		}
	}
	return nil
}

func (b *Builder) checkUsage() error {
	templateVersion, err := b.getTemplateVersion()
	if err != nil {
		return BuildError{http.StatusInternalServerError, "Failed to fetch template version", err}
	}

	resp, err := b.usageChecker.CheckBuildUsage(b.ctx, b.store, templateVersion, b.trans)
	if err != nil {
		return BuildError{http.StatusInternalServerError, "Failed to check build usage", err}
	}
	if !resp.Permitted {
		return BuildError{http.StatusForbidden, "Build is not permitted: " + resp.Message, nil}
	}

	return nil
}

func (b *Builder) checkRunningBuild() error {
	job, err := b.getLastBuildJob()
	if xerrors.Is(err, sql.ErrNoRows) {
		// no prior build, so it can't be running!
		return nil
	}
	if err != nil {
		return BuildError{http.StatusInternalServerError, "failed to fetch prior build", err}
	}
	if codersdk.ProvisionerJobStatus(job.JobStatus).Active() {
		msg := "A workspace build is already active."
		return BuildError{
			http.StatusConflict,
			msg,
			xerrors.New(msg),
		}
	}
	return nil
}

func (b *Builder) usingDynamicParameters() bool {
	tpl, err := b.getTemplate()
	if err != nil {
		return false // Let another part of the code get this error
	}
	return !tpl.UseClassicParameterFlow
}
