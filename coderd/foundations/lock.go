package foundations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi/httpapiconstraints"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
)

// Locked is a foundation whose row is locked until the transaction ends. No
// build of the foundation can be created while it is, so what its checks
// read of the foundation's builds holds until the caller creates one.
//
// CheckDestroyProtection and CheckDelete also read the templates attached to
// the foundation and the workspaces that depend on it. What they read of
// those holds only against a writer that takes this lock too: the route that
// attaches a template does, and a workspace start takes a share lock on the
// row (AppliedBuildForWorkspaceStart).
//
// A Locked comes from WithLock and is not used after it returns.
type Locked struct {
	tx         database.Store
	auth       rbac.Authorizer
	foundation database.Foundation
}

// isolationReadCommitted is how PostgreSQL names the isolation level that
// the checks of Locked need.
const isolationReadCommitted = "read committed"

// WithLock runs fn in a read committed transaction that holds the lock on
// the foundation's row. foundation is the foundation as the caller read it.
//
// Before it locks, WithLock asks auth whether the subject of ctx may do
// action with the foundation. The error says that the caller is not
// authorized when it may not. The error is sql.ErrNoRows when the foundation
// does not exist, is deleted, or cannot be read by the caller.
//
// db must not be a transaction of another isolation level: the checks of
// Locked would then read that transaction's snapshot. WithLock fails when
// it is.
func WithLock(ctx context.Context, db database.Store, auth rbac.Authorizer, foundation database.Foundation, action policy.Action, fn func(tx database.Store, locked *Locked) error) error {
	if err := authorize(ctx, auth, policy.ActionRead, foundation); err != nil {
		if isUnauthorized(err) {
			return xerrors.Errorf("read foundation %s: %w", foundation.ID, sql.ErrNoRows)
		}
		return xerrors.Errorf("read foundation %s: %w", foundation.ID, err)
	}
	if err := authorize(ctx, auth, action, foundation); err != nil {
		return xerrors.Errorf("%s foundation %s: %w", action, foundation.ID, err)
	}
	return db.InTx(func(tx database.Store) error {
		locked, err := tx.GetFoundationByIDForUpdate(ctx, foundation.ID)
		if err != nil {
			if isNotFound(err) {
				return xerrors.Errorf("lock foundation %s: %w", foundation.ID, sql.ErrNoRows)
			}
			return xerrors.Errorf("lock foundation %s: %w", foundation.ID, err)
		}
		if locked.Deleted {
			return xerrors.Errorf("lock foundation %s: it is deleted: %w", foundation.ID, sql.ErrNoRows)
		}
		isolation, err := tx.GetTransactionIsolation(ctx)
		if err != nil {
			return xerrors.Errorf("get transaction isolation: %w", err)
		}
		if isolation != isolationReadCommitted {
			return xerrors.Errorf("lock foundation %s: the transaction is %s, and the checks of a locked foundation need %s", foundation.ID, isolation, isolationReadCommitted)
		}
		return fn(tx, &Locked{tx: tx, auth: auth, foundation: locked})
	}, &database.TxOptions{
		Isolation:    sql.LevelReadCommitted,
		TxIdentifier: "foundation_lock",
	})
}

// authorize asks auth whether the subject of ctx may do action with the
// foundation. The error says that the caller is not authorized when it may
// not.
func authorize(ctx context.Context, auth rbac.Authorizer, action policy.Action, foundation database.Foundation) error {
	actor, ok := dbauthz.ActorFromContext(ctx)
	if !ok {
		return dbauthz.NotAuthorizedError{Err: dbauthz.ErrNoActor}
	}
	if err := auth.Authorize(ctx, actor, action, foundation.RBACObject()); err != nil {
		return dbauthz.NotAuthorizedError{Err: err}
	}
	return nil
}

// Foundation returns the foundation as it was read when its row was locked.
func (l *Locked) Foundation() database.Foundation {
	return l.foundation
}

// Summary returns the foundation's summary.
func (l *Locked) Summary(ctx context.Context) (Summary, error) {
	return SummaryByID(ctx, l.tx, l.foundation.ID)
}

// CheckNoBuildInProgress refuses, with a BuildInProgressError, while an Apply
// or a Destroy of the foundation has not finished.
func (l *Locked) CheckNoBuildInProgress(ctx context.Context) error {
	summary, err := l.Summary(ctx)
	if err != nil {
		return err
	}
	if summary.InProgress != nil {
		return BuildInProgressError{Build: *summary.InProgress}
	}
	return nil
}

// CheckDestroyProtection refuses, with ErrDestroyProtected, while workspaces
// depend on the foundation and prevent_destroy_with_workspaces is on.
func (l *Locked) CheckDestroyProtection(ctx context.Context) error {
	if !l.foundation.PreventDestroyWithWorkspaces {
		return nil
	}
	hasDependents, err := l.tx.HasFoundationDependentWorkspaces(ctx, l.foundation.ID)
	if err != nil {
		return xerrors.Errorf("check for dependent workspaces: %w", err)
	}
	if hasDependents {
		return ErrDestroyProtected
	}
	return nil
}

// PlanRequest is a request for a new Plan of a foundation.
type PlanRequest struct {
	Mode database.FoundationPlanMode
	// VersionID is the version to plan. It is not valid when the request
	// names none.
	VersionID uuid.NullUUID
}

// CheckPlan returns the version that a new Plan of the foundation runs. A
// request that names no version gets the latest version for a normal Plan,
// and the version of the build that holds the current state for a destroy
// Plan. It refuses with:
//   - ErrStateNotStored while the newest Apply or Destroy that finished
//     succeeded and holds no state, and no later build holds state.
//   - ErrDestroyPlanNeedsState for a destroy Plan of a foundation that has no state.
//   - ErrVersionNotFound when the request names a version that does not
//     exist or that the caller cannot read.
//   - ErrVersionNotOfFoundation when the request names a version that is not
//     a version of the foundation.
//   - ErrNoVersion when the request names no version and the foundation has
//     none.
func (l *Locked) CheckPlan(ctx context.Context, req PlanRequest) (database.FoundationVersion, error) {
	switch req.Mode {
	case database.FoundationPlanModeNormal, database.FoundationPlanModeDestroy:
	default:
		return database.FoundationVersion{}, xerrors.Errorf("unknown plan mode %q", req.Mode)
	}
	summary, err := l.Summary(ctx)
	if err != nil {
		return database.FoundationVersion{}, err
	}
	if summary.StateNotStored() {
		return database.FoundationVersion{}, ErrStateNotStored
	}
	if req.Mode == database.FoundationPlanModeDestroy && !summary.StateBuildID.Valid {
		return database.FoundationVersion{}, ErrDestroyPlanNeedsState
	}

	versionID := req.VersionID
	switch {
	case versionID.Valid:
	case req.Mode == database.FoundationPlanModeDestroy:
		stateBuild, err := l.tx.GetFoundationBuildByID(ctx, summary.StateBuildID.UUID)
		if err != nil {
			return database.FoundationVersion{}, xerrors.Errorf("get state build %s: %w", summary.StateBuildID.UUID, err)
		}
		versionID = uuid.NullUUID{UUID: stateBuild.FoundationVersionID, Valid: true}
	default:
		versionID = summary.LatestVersionID
	}
	if !versionID.Valid {
		return database.FoundationVersion{}, ErrNoVersion
	}
	return l.version(ctx, versionID.UUID)
}

// version returns the version with the given ID. It refuses, with
// ErrVersionNotFound, an ID that names no version that the caller can read
// or a version of a deleted foundation, and with ErrVersionNotOfFoundation,
// a version of another foundation.
func (l *Locked) version(ctx context.Context, versionID uuid.UUID) (database.FoundationVersion, error) {
	version, err := l.tx.GetFoundationVersionByID(ctx, versionID)
	if err != nil {
		if isNotFound(err) {
			return database.FoundationVersion{}, ErrVersionNotFound
		}
		return database.FoundationVersion{}, xerrors.Errorf("get version %s: %w", versionID, err)
	}
	if version.FoundationID != l.foundation.ID {
		notFound, err := l.foundationNotFound(ctx, version.FoundationID)
		if err != nil {
			return database.FoundationVersion{}, err
		}
		if notFound {
			return database.FoundationVersion{}, ErrVersionNotFound
		}
		return database.FoundationVersion{}, ErrVersionNotOfFoundation
	}
	return version, nil
}

// foundationNotFound reports whether the foundation with the given ID does
// not exist, cannot be read by the caller, or is deleted.
func (l *Locked) foundationNotFound(ctx context.Context, foundationID uuid.UUID) (bool, error) {
	foundation, err := l.tx.GetFoundationByID(ctx, foundationID)
	if err != nil {
		if isNotFound(err) {
			return true, nil
		}
		return false, xerrors.Errorf("get foundation %s: %w", foundationID, err)
	}
	return foundation.Deleted, nil
}

// CheckRun returns the Plan with the given ID when it may be run as an Apply
// or a Destroy, which is what action names. It refuses with:
//   - ErrPlanBuildNotFound when the ID names no build that the caller can
//     read, or a build of a deleted foundation.
//   - ErrNotSucceededPlan when the build is not a Plan of the foundation
//     that succeeded.
//   - ErrPlanModeMismatch when an Apply is given a destroy Plan, or a Destroy
//     a normal one.
//   - ErrPlanFileMissing when the Plan's plan file is no longer stored.
//   - BuildInProgressError while an Apply or a Destroy has not finished.
//   - ErrStateNotStored while the newest Apply or Destroy that finished
//     succeeded and holds no state, and no later build holds state.
//   - ErrPlanStale when the state changed, or an Apply or a Destroy ran,
//     since the Plan started.
//   - JobTooLargeError when the files of the Plan's version, the current
//     state and the plan file hold more than MaxJobPayloadBytes together.
//   - ErrDestroyProtected for a Destroy, and for an Apply whose Plan
//     removes every resource, while workspaces depend on the foundation and
//     prevent_destroy_with_workspaces is on.
func (l *Locked) CheckRun(ctx context.Context, planBuildID uuid.UUID, action database.FoundationBuildAction) (database.FoundationBuild, error) {
	plan, err := l.tx.GetFoundationBuildByID(ctx, planBuildID)
	if err != nil {
		if isNotFound(err) {
			return database.FoundationBuild{}, ErrPlanBuildNotFound
		}
		return database.FoundationBuild{}, xerrors.Errorf("get plan build %s: %w", planBuildID, err)
	}
	if plan.FoundationID != l.foundation.ID {
		notFound, err := l.foundationNotFound(ctx, plan.FoundationID)
		if err != nil {
			return database.FoundationBuild{}, err
		}
		if notFound {
			return database.FoundationBuild{}, ErrPlanBuildNotFound
		}
	}
	jobs, err := l.tx.GetProvisionerJobsByIDs(ctx, []uuid.UUID{plan.JobID})
	if err != nil {
		return database.FoundationBuild{}, xerrors.Errorf("get job of plan build %s: %w", plan.ID, err)
	}
	if len(jobs) != 1 {
		return database.FoundationBuild{}, xerrors.Errorf("plan build %s has %d jobs", plan.ID, len(jobs))
	}
	summary, err := l.Summary(ctx)
	if err != nil {
		return database.FoundationBuild{}, err
	}

	if err := summary.checkRun(plan, jobs[0], action); err != nil {
		return database.FoundationBuild{}, err
	}
	payload, err := summary.RunPayload(ctx, l.tx, plan)
	if err != nil {
		return database.FoundationBuild{}, err
	}
	if err := CheckJobFits(payload); err != nil {
		return database.FoundationBuild{}, err
	}
	destroys, err := runDestroysEverything(plan, action)
	if err != nil {
		return database.FoundationBuild{}, err
	}
	if destroys {
		if err := l.CheckDestroyProtection(ctx); err != nil {
			return database.FoundationBuild{}, err
		}
	}
	return plan, nil
}

// PickUp is what a provisioner is handed with a build.
type PickUp struct {
	// Ended is true when the build's job is completed. The build is not
	// handed to a provisioner then, and the other fields are empty.
	Ended bool
	// State is the Terraform state file that the build reads. It is empty
	// when there is none.
	State []byte
	// PlanFile is the plan file of the Plan that an Apply or a Destroy
	// runs, and PlanModuleFilesID the module archive that Plan saved.
	PlanFile          []byte
	PlanModuleFilesID uuid.NullUUID
}

// PickUp returns what a provisioner is handed with the build, and records
// the build whose state that is as the build's input state. A Plan that
// carries state reads the state it carries. Every other build reads the
// current state.
//
// It locks the row of the build's job. For a job that is completed it
// returns a PickUp that says Ended, and reads and records nothing more. It
// takes JobErrorCodeTerraformKilled off such a job when ForceCancel left
// it there: no provisioner daemon has the build.
//
// It refuses with:
//   - ErrStateNotStored while the newest Apply or Destroy that finished
//     succeeded and holds no state, and no later build holds state.
//   - ErrPickUpStateChanged for an Apply or a Destroy when the build that
//     holds the current state is not the one its Plan read.
//   - ErrPlanFileMissing for an Apply or a Destroy whose Plan holds no plan
//     file.
func (l *Locked) PickUp(ctx context.Context, build database.FoundationBuild, now time.Time) (PickUp, error) {
	if build.FoundationID != l.foundation.ID {
		return PickUp{}, xerrors.Errorf("build %s is not a build of foundation %s", build.ID, l.foundation.ID)
	}
	job, err := l.tx.GetProvisionerJobByIDWithLock(ctx, build.JobID)
	if err != nil {
		return PickUp{}, xerrors.Errorf("lock job of build %s: %w", build.ID, err)
	}
	if job.CompletedAt.Valid {
		if err := ExpectNoLateResult(ctx, l.tx, job); err != nil {
			return PickUp{}, err
		}
		return PickUp{Ended: true, State: nil, PlanFile: nil, PlanModuleFilesID: uuid.NullUUID{}}, nil
	}
	summary, err := l.Summary(ctx)
	if err != nil {
		return PickUp{}, err
	}
	if summary.StateNotStored() {
		return PickUp{}, ErrStateNotStored
	}

	var pickUp PickUp
	stateBuildID := summary.StateBuildID
	switch build.Action {
	case database.FoundationBuildActionPlan:
		if build.HasState {
			stateBuildID = uuid.NullUUID{UUID: build.ID, Valid: true}
		}
	case database.FoundationBuildActionApply, database.FoundationBuildActionDestroy:
		if !build.PlanBuildID.Valid {
			return PickUp{}, xerrors.Errorf("%s build %s names no plan", build.Action, build.ID)
		}
		plan, err := l.tx.GetFoundationBuildByID(ctx, build.PlanBuildID.UUID)
		if err != nil {
			return PickUp{}, xerrors.Errorf("get plan build %s: %w", build.PlanBuildID.UUID, err)
		}
		if plan.InputStateBuildID != summary.StateBuildID {
			return PickUp{}, ErrPickUpStateChanged
		}
		planFile, err := l.tx.GetFoundationBuildPlanFileByID(ctx, plan.ID)
		if err != nil {
			return PickUp{}, xerrors.Errorf("get plan file of build %s: %w", plan.ID, err)
		}
		if len(planFile.PlanFile) == 0 {
			return PickUp{}, ErrPlanFileMissing
		}
		pickUp.PlanFile = planFile.PlanFile
		pickUp.PlanModuleFilesID = plan.ModuleFilesID
	default:
		return PickUp{}, xerrors.Errorf("unknown build action %q", build.Action)
	}

	if stateBuildID.Valid {
		state, err := l.tx.GetFoundationBuildProvisionerStateByID(ctx, stateBuildID.UUID)
		if err != nil {
			return PickUp{}, xerrors.Errorf("get state of build %s: %w", stateBuildID.UUID, err)
		}
		if len(state.ProvisionerState) == 0 {
			return PickUp{}, xerrors.Errorf("build %s holds no state", stateBuildID.UUID)
		}
		pickUp.State = state.ProvisionerState
	}
	if build.InputStateBuildID != stateBuildID {
		err := l.tx.UpdateFoundationBuildInputStateBuildIDByID(ctx, database.UpdateFoundationBuildInputStateBuildIDByIDParams{
			InputStateBuildID: stateBuildID,
			UpdatedAt:         now,
			ID:                build.ID,
		})
		if err != nil {
			return PickUp{}, xerrors.Errorf("record input state of build %s: %w", build.ID, err)
		}
	}
	return pickUp, nil
}

// PickUpRefusal returns the error that the job of a build gets when the
// build is not handed to a provisioner for err, and false when err is no
// such refusal.
func PickUpRefusal(err error) (string, bool) {
	switch {
	case errors.Is(err, ErrFoundationDeleted):
		return "The foundation was deleted.", true
	case errors.Is(err, ErrStateNotStored):
		return "The foundation's state is not stored. Push a state, then run a new Plan.", true
	case errors.Is(err, ErrPickUpStateChanged):
		return "The foundation's state changed after the Plan read it. Run a new Plan.", true
	case errors.Is(err, ErrPlanFileMissing):
		return "The Plan's plan file is no longer stored. Run a new Plan.", true
	default:
		return "", false
	}
}

// CheckReturnedState refuses a Terraform state file that the build returned
// and that is not saved on it, with:
//   - StateTooLargeError when it is larger than MaxStateBytes.
//   - StateInvalidError when it is not a Terraform state file.
//   - StateLineageError or StateSerialError when it does not continue the
//     state that the build read, which is the state of its input state
//     build. A build that read no state may return any state, and so may a
//     build whose input state build holds no state any more.
func (l *Locked) CheckReturnedState(ctx context.Context, build database.FoundationBuild, raw []byte) error {
	if build.FoundationID != l.foundation.ID {
		return xerrors.Errorf("build %s is not a build of foundation %s", build.ID, l.foundation.ID)
	}
	if err := CheckStateSize(raw); err != nil {
		return err
	}
	returned, err := ParseState(raw)
	if err != nil {
		return err
	}
	if !build.InputStateBuildID.Valid {
		return nil
	}
	row, err := l.tx.GetFoundationBuildProvisionerStateByID(ctx, build.InputStateBuildID.UUID)
	if err != nil {
		return xerrors.Errorf("get state of build %s: %w", build.InputStateBuildID.UUID, err)
	}
	if len(row.ProvisionerState) == 0 {
		return nil
	}
	read, err := ParseState(row.ProvisionerState)
	if err != nil {
		// Not wrapped: a StateInvalidError refuses the returned state, and
		// this is a stored one.
		return xerrors.Errorf("parse state of build %s: %s", build.InputStateBuildID.UUID, err.Error())
	}
	return CheckStateContinues(&read, returned)
}

// ReturnedStateRefusalStart is what every text of ReturnedStateRefusal
// starts with.
const ReturnedStateRefusalStart = "The build's state was not saved: "

// ReturnedStateRefusal returns why the state that a build returned is not
// saved, as the build's job and its log say it, and false when err is no
// refusal of CheckReturnedState.
func ReturnedStateRefusal(err error) (string, bool) {
	var (
		invalid  StateInvalidError
		tooLarge StateTooLargeError
		lineage  StateLineageError
		serial   StateSerialError
	)
	switch {
	case errors.As(err, &tooLarge):
		return fmt.Sprintf(ReturnedStateRefusalStart+"it is %d bytes, and at most %d are stored.", tooLarge.Size, MaxStateBytes), true
	case errors.As(err, &invalid):
		return fmt.Sprintf(ReturnedStateRefusalStart+"it is not a Terraform state file, %s.", invalid.Reason), true
	case errors.As(err, &lineage):
		return ReturnedStateRefusalStart + "it has another lineage than the state that the build read.", true
	case errors.As(err, &serial):
		return fmt.Sprintf(ReturnedStateRefusalStart+"it has the serial %d, and the state that the build read has %d.", serial.Next, serial.Previous), true
	default:
		return "", false
	}
}

// Cancel requests the cancel of the build: its job is canceled. A job that
// no provisioner daemon holds is completed at once, and Cancel returns true
// for it. A job that a daemon holds ends when the daemon returns its result.
//
// It refuses with ErrBuildEnded when the build's job is completed, and with
// ErrCancelRequested when the job is canceled.
func (l *Locked) Cancel(ctx context.Context, build database.FoundationBuild, now time.Time) (bool, error) {
	if build.FoundationID != l.foundation.ID {
		return false, xerrors.Errorf("build %s is not a build of foundation %s", build.ID, l.foundation.ID)
	}
	job, err := l.tx.GetProvisionerJobByIDWithLock(ctx, build.JobID)
	if err != nil {
		return false, xerrors.Errorf("lock job of build %s: %w", build.ID, err)
	}
	if job.CompletedAt.Valid {
		return false, ErrBuildEnded
	}
	if job.CanceledAt.Valid {
		return false, ErrCancelRequested
	}
	completed := !job.WorkerID.Valid
	err = l.tx.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
		ID:          job.ID,
		CanceledAt:  sql.NullTime{Time: now, Valid: true},
		CompletedAt: sql.NullTime{Time: now, Valid: completed},
	})
	if err != nil {
		return false, xerrors.Errorf("cancel job of build %s: %w", build.ID, err)
	}
	return completed, nil
}

// ForceCanceled is what a forced cancel of a build ended.
type ForceCanceled struct {
	// WorkerID is the provisioner daemon that held the build's job. It is
	// not valid when none did.
	WorkerID uuid.NullUUID
	// LastHeartbeatAt is when that daemon last updated the job.
	LastHeartbeatAt time.Time
}

// ForceCancel ends the build at once: its job is canceled and completed,
// whether or not a provisioner daemon holds it. The job keeps the time of an
// earlier cancel request.
//
// The job of an Apply or a Destroy that a daemon holds also gets the error
// code JobErrorCodeTerraformKilled. From then on StoreLateResult stores what
// the daemon still returns for the build.
//
// It refuses with ErrBuildEnded when the build's job is completed.
func (l *Locked) ForceCancel(ctx context.Context, build database.FoundationBuild, now time.Time) (ForceCanceled, error) {
	if build.FoundationID != l.foundation.ID {
		return ForceCanceled{}, xerrors.Errorf("build %s is not a build of foundation %s", build.ID, l.foundation.ID)
	}
	job, err := l.tx.GetProvisionerJobByIDWithLock(ctx, build.JobID)
	if err != nil {
		return ForceCanceled{}, xerrors.Errorf("lock job of build %s: %w", build.ID, err)
	}
	if job.CompletedAt.Valid {
		return ForceCanceled{}, ErrBuildEnded
	}
	canceledAt := job.CanceledAt
	if !canceledAt.Valid {
		canceledAt = sql.NullTime{Time: now, Valid: true}
	}
	err = l.tx.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
		ID:          job.ID,
		CanceledAt:  canceledAt,
		CompletedAt: sql.NullTime{Time: now, Valid: true},
	})
	if err != nil {
		return ForceCanceled{}, xerrors.Errorf("end job of build %s: %w", build.ID, err)
	}
	if job.WorkerID.Valid && isRun(build.Action) {
		err = l.tx.UpdateProvisionerJobErrorCodeByID(ctx, database.UpdateProvisionerJobErrorCodeByIDParams{
			ErrorCode: sql.NullString{String: JobErrorCodeTerraformKilled, Valid: true},
			ID:        job.ID,
		})
		if err != nil {
			return ForceCanceled{}, xerrors.Errorf("mark job of build %s: %w", build.ID, err)
		}
	}
	canceled := ForceCanceled{WorkerID: job.WorkerID, LastHeartbeatAt: time.Time{}}
	if job.WorkerID.Valid {
		canceled.LastHeartbeatAt = job.UpdatedAt
	}
	return canceled, nil
}

// isRun reports whether the action is an Apply or a Destroy.
func isRun(action database.FoundationBuildAction) bool {
	return action == database.FoundationBuildActionApply || action == database.FoundationBuildActionDestroy
}

// LateResult is what a provisioner daemon returns for an Apply or a Destroy
// after the build's job was ended.
type LateResult struct {
	// State is the Terraform state file in the result. It is empty when
	// the result has none.
	State []byte
	// KillReported is true when the result says whether Terraform was
	// killed, and TerraformKilled is what it says.
	KillReported    bool
	TerraformKilled bool
}

// LateResultStored is what StoreLateResult did with a late result.
type LateResultStored struct {
	// Awaited is true when the build's job was ended by a forced cancel
	// and awaited what its daemon returns. Nothing is stored when it is
	// false.
	Awaited bool
	// StateSaved is true when the state in the result was saved on the
	// build.
	StateSaved bool
	// StateRefusal is why the state in the result was not saved, as
	// ReturnedStateRefusal words it. It is empty when the state was saved,
	// the result has none, or the build holds one.
	StateRefusal string
}

// LateStateNotSavedError is the error of StoreLateResult when the store of
// the state changed Rows rows, and not the one of the build.
type LateStateNotSavedError struct {
	BuildID uuid.UUID
	Rows    int64
}

func (e LateStateNotSavedError) Error() string {
	return fmt.Sprintf("save state of build %s: %d rows changed", e.BuildID, e.Rows)
}

// StoreLateResult stores what a provisioner daemon returns for an Apply or a
// Destroy whose job a forced cancel ended while the daemon held it. It locks
// the job's row and decides under that lock.
//
// The state is saved on the build when the build holds none and
// CheckReturnedState passes. A result that says Terraform was not killed
// takes JobErrorCodeTerraformKilled off the job, unless a provisioner daemon
// picked up a later Apply or Destroy of the foundation. With the code gone, a
// further result for the build stores nothing. The job's outcome and the
// build's outputs stay as they are.
func (l *Locked) StoreLateResult(ctx context.Context, build database.FoundationBuild, result LateResult, now time.Time) (LateResultStored, error) {
	if build.FoundationID != l.foundation.ID {
		return LateResultStored{}, xerrors.Errorf("build %s is not a build of foundation %s", build.ID, l.foundation.ID)
	}
	job, err := l.tx.GetProvisionerJobByIDWithLock(ctx, build.JobID)
	if err != nil {
		return LateResultStored{}, xerrors.Errorf("lock job of build %s: %w", build.ID, err)
	}
	if !awaitsLateResult(job) {
		return LateResultStored{}, nil
	}
	stored := LateResultStored{Awaited: true, StateSaved: false, StateRefusal: ""}

	// The build as it is now: an earlier late result may have saved state.
	build, err = l.tx.GetFoundationBuildByID(ctx, build.ID)
	if err != nil {
		return LateResultStored{}, xerrors.Errorf("get build %s: %w", build.ID, err)
	}
	if len(result.State) > 0 && !build.HasState {
		err := l.CheckReturnedState(ctx, build, result.State)
		refusal, refused := ReturnedStateRefusal(err)
		switch {
		case err == nil:
			rows, err := l.tx.UpdateFoundationBuildStateAndOutputsByID(ctx, database.UpdateFoundationBuildStateAndOutputsByIDParams{
				ProvisionerState:      result.State,
				ProvisionerStateKeyID: sql.NullString{},
				Outputs:               nil,
				OutputsKeyID:          sql.NullString{},
				UpdatedAt:             now,
				ID:                    build.ID,
			})
			if err != nil {
				return LateResultStored{}, xerrors.Errorf("save state of build %s: %w", build.ID, err)
			}
			if rows != 1 {
				return LateResultStored{}, LateStateNotSavedError{BuildID: build.ID, Rows: rows}
			}
			stored.StateSaved = true
		case refused:
			stored.StateRefusal = refusal
		default:
			return LateResultStored{}, err
		}
	}

	if result.KillReported && !result.TerraformKilled {
		summary, err := l.Summary(ctx)
		if err != nil {
			return LateResultStored{}, err
		}
		laterPickedUp := (summary.InProgress != nil && summary.InProgress.PickedUp) ||
			(summary.Finished != nil && summary.Finished.Number > build.BuildNumber)
		if !laterPickedUp {
			err = l.tx.UpdateProvisionerJobErrorCodeByID(ctx, database.UpdateProvisionerJobErrorCodeByIDParams{
				ErrorCode: sql.NullString{},
				ID:        job.ID,
			})
			if err != nil {
				return LateResultStored{}, xerrors.Errorf("unmark job of build %s: %w", build.ID, err)
			}
		}
	}
	return stored, nil
}

// awaitsLateResult reports whether ForceCancel ended the job while a
// provisioner daemon held it, and no result has said since that Terraform
// was not killed. Only ForceCancel leaves JobErrorCodeTerraformKilled on a
// job that has no error.
func awaitsLateResult(job database.ProvisionerJob) bool {
	return !job.Error.Valid && job.ErrorCode.String == JobErrorCodeTerraformKilled
}

// ExpectNoLateResult takes JobErrorCodeTerraformKilled off a job that
// ForceCancel left it on. It is for a build that no provisioner daemon was
// handed, so that no result comes for it. job is the job as tx read it when
// it locked the job's row. A job that awaits no result is left as it is.
func ExpectNoLateResult(ctx context.Context, tx database.Store, job database.ProvisionerJob) error {
	if !awaitsLateResult(job) {
		return nil
	}
	err := tx.UpdateProvisionerJobErrorCodeByID(ctx, database.UpdateProvisionerJobErrorCodeByIDParams{
		ErrorCode: sql.NullString{},
		ID:        job.ID,
	})
	if err != nil {
		return xerrors.Errorf("unmark job %s: %w", job.ID, err)
	}
	return nil
}

// StatePush is a request to replace the state of a foundation.
type StatePush struct {
	// State is what the pushed state file holds, and StateBytes the size of
	// the file in bytes.
	State      State
	StateBytes int64
	// ExpectedStateBuildID is the build the pusher takes to hold the current
	// state. It is not valid when the pusher takes the foundation to have
	// none.
	ExpectedStateBuildID uuid.NullUUID
	// Force skips the comparison of the pushed state's lineage and serial
	// with the current state's.
	Force bool
	// VersionID is the version that the Plan of the push runs. It is not
	// valid when the push names none.
	VersionID uuid.NullUUID
}

// CheckStatePush returns the version that the Plan of a state push runs. A
// push that names no version gets the version of the build that holds the
// current state. It refuses a push that may not replace the foundation's
// current state, with:
//   - BuildInProgressError while an Apply or a Destroy has not finished.
//   - StateBuildChangedError when another build holds the current state than
//     the push expects.
//   - StateLineageError or StateSerialError when the pushed state does not
//     continue the current state, unless the push is forced.
//   - ErrStatePushNeedsVersion when the push names no version and the
//     foundation has no state.
//   - ErrVersionNotFound when the push names a version that does not exist
//     or that the caller cannot read.
//   - ErrVersionNotOfFoundation when the push names a version that is not a
//     version of the foundation.
//   - JobTooLargeError when the pushed state and the version's files hold
//     more than MaxJobPayloadBytes together.
func (l *Locked) CheckStatePush(ctx context.Context, push StatePush) (database.FoundationVersion, error) {
	summary, err := l.Summary(ctx)
	if err != nil {
		return database.FoundationVersion{}, err
	}
	if summary.InProgress != nil {
		return database.FoundationVersion{}, BuildInProgressError{Build: *summary.InProgress}
	}
	if summary.StateBuildID != push.ExpectedStateBuildID {
		return database.FoundationVersion{}, StateBuildChangedError{Expected: push.ExpectedStateBuildID, Current: summary.StateBuildID}
	}

	versionID := push.VersionID
	if summary.StateBuildID.Valid {
		if !push.Force {
			current, err := l.stateOfBuild(ctx, summary.StateBuildID.UUID)
			if err != nil {
				return database.FoundationVersion{}, err
			}
			if err := CheckStateContinues(&current, push.State); err != nil {
				return database.FoundationVersion{}, err
			}
		}
		if !versionID.Valid {
			stateBuild, err := l.tx.GetFoundationBuildByID(ctx, summary.StateBuildID.UUID)
			if err != nil {
				return database.FoundationVersion{}, xerrors.Errorf("get state build %s: %w", summary.StateBuildID.UUID, err)
			}
			versionID = uuid.NullUUID{UUID: stateBuild.FoundationVersionID, Valid: true}
		}
	}
	if !versionID.Valid {
		return database.FoundationVersion{}, ErrStatePushNeedsVersion
	}
	version, err := l.version(ctx, versionID.UUID)
	if err != nil {
		return database.FoundationVersion{}, err
	}
	// The Plan of the push carries the version's files and the pushed
	// state.
	payload, err := jobPayload(ctx, l.tx, version.ID, uuid.NullUUID{}, uuid.NullUUID{})
	if err != nil {
		return database.FoundationVersion{}, err
	}
	payload.StateBytes = push.StateBytes
	if err := CheckJobFits(payload); err != nil {
		return database.FoundationVersion{}, err
	}
	return version, nil
}

// stateOfBuild reads the state that a build holds.
func (l *Locked) stateOfBuild(ctx context.Context, buildID uuid.UUID) (State, error) {
	row, err := l.tx.GetFoundationBuildProvisionerStateByID(ctx, buildID)
	if err != nil {
		return State{}, xerrors.Errorf("get state of build %s: %w", buildID, err)
	}
	state, err := ParseState(row.ProvisionerState)
	if err != nil {
		// Not wrapped: a StateInvalidError refuses a pushed state, and this
		// is a stored one.
		return State{}, xerrors.Errorf("parse state of build %s: %s", buildID, err.Error())
	}
	return state, nil
}

// DeleteOverrides are what a delete of a foundation is asked to go ahead
// in spite of.
type DeleteOverrides struct {
	// Orphan deletes a foundation whose state holds resources, or may be
	// incomplete, and leaves its resources in place. CheckDelete asks for
	// apply when it is set.
	Orphan bool
	// Force deletes a foundation that templates are attached to.
	// CheckDelete asks for attach when it is set.
	Force bool
}

// CheckDelete refuses a delete of the foundation. It refuses, in this order,
// with:
//   - ErrDeleteNeedsApply when the delete is an orphan delete or the
//     foundation has state, and the caller may not apply the foundation.
//   - ErrDeleteNeedsAttach when the delete is forced and the caller may not
//     attach templates to the foundation.
//   - BuildInProgressError while an Apply or a Destroy has not finished.
//   - ErrDestroyProtected while workspaces depend on the foundation and
//     prevent_destroy_with_workspaces is on.
//   - TemplatesAttachedError while templates are attached, unless the delete
//     is forced.
//   - ErrStateMayBeIncomplete or ErrStateHoldsResources, unless the delete is
//     an orphan delete.
//
// The current state is read, to count its resources, when nothing before it
// refuses, the delete is not an orphan delete and a build holds state.
func (l *Locked) CheckDelete(ctx context.Context, overrides DeleteOverrides) error {
	summary, err := l.Summary(ctx)
	if err != nil {
		return err
	}
	if err := l.checkDeleteNeedsApply(ctx, summary, overrides); err != nil {
		return err
	}
	if err := l.checkDeleteNeedsAttach(ctx, overrides); err != nil {
		return err
	}
	if summary.InProgress != nil {
		return BuildInProgressError{Build: *summary.InProgress}
	}
	if err := l.CheckDestroyProtection(ctx); err != nil {
		return err
	}
	if !overrides.Force {
		templateIDs, err := l.tx.GetTemplateIDsByFoundationID(ctx, l.foundation.ID)
		if err != nil {
			return xerrors.Errorf("get attached templates: %w", err)
		}
		if len(templateIDs) > 0 {
			return TemplatesAttachedError{TemplateIDs: templateIDs}
		}
	}
	if overrides.Orphan {
		return nil
	}
	if summary.StateMayBeIncomplete() {
		return ErrStateMayBeIncomplete
	}
	if !summary.StateBuildID.Valid {
		return nil
	}
	state, err := l.stateOfBuild(ctx, summary.StateBuildID.UUID)
	if err != nil {
		return err
	}
	if state.ManagedResources > 0 {
		return ErrStateHoldsResources
	}
	return nil
}

// checkDeleteNeedsApply refuses, with ErrDeleteNeedsApply, a delete that
// needs apply from a caller who may not apply the foundation. An orphan
// delete needs apply, and so does a delete of a foundation that has state.
func (l *Locked) checkDeleteNeedsApply(ctx context.Context, summary Summary, overrides DeleteOverrides) error {
	if !overrides.Orphan && !summary.StateBuildID.Valid {
		return nil
	}
	err := authorize(ctx, l.auth, policy.ActionApply, l.foundation)
	if isUnauthorized(err) {
		return ErrDeleteNeedsApply
	}
	return err
}

// checkDeleteNeedsAttach refuses, with ErrDeleteNeedsAttach, a forced delete
// from a caller who may not attach templates to the foundation.
func (l *Locked) checkDeleteNeedsAttach(ctx context.Context, overrides DeleteOverrides) error {
	if !overrides.Force {
		return nil
	}
	err := authorize(ctx, l.auth, policy.ActionAttach, l.foundation)
	if isUnauthorized(err) {
		return ErrDeleteNeedsAttach
	}
	return err
}

// CheckDestroyProtectionChange refuses, with ErrProtectionChangeNeedsApply,
// a request that names the given value for prevent_destroy_with_workspaces
// from a caller who may not apply the foundation. Changing
// prevent_destroy_with_workspaces needs apply. Naming the value it has does
// not.
//
// revive:disable-next-line:flag-parameter // requested is the value the request names, not a mode of the check.
func (l *Locked) CheckDestroyProtectionChange(ctx context.Context, requested bool) error {
	if requested == l.foundation.PreventDestroyWithWorkspaces {
		return nil
	}
	err := authorize(ctx, l.auth, policy.ActionApply, l.foundation)
	if isUnauthorized(err) {
		return ErrProtectionChangeNeedsApply
	}
	return err
}

// isNotFound reports whether a read found no row that the caller can read.
func isNotFound(err error) bool {
	return errors.Is(err, sql.ErrNoRows) || isUnauthorized(err)
}

// isUnauthorized reports whether an error says that the caller is not
// authorized.
func isUnauthorized(err error) bool {
	var unauthorized httpapiconstraints.IsUnauthorizedError
	return errors.As(err, &unauthorized) && unauthorized.IsUnauthorized()
}
