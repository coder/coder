package provisionerdserver_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"storj.io/drpc/drpcerr"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// foundationAccessURLHost is the host of the access URL of the fixture's
// server, and foundationCoderURL that URL as a build's metadata holds it.
const (
	foundationAccessURLHost = "coder.example.com"
	foundationCoderURL      = "https://" + foundationAccessURLHost
)

// foundationJobTypes are the job types of a daemon that runs foundation
// builds beside the other jobs.
func foundationJobTypes() []database.ProvisionerJobType {
	return append(database.DefaultProvisionerDaemonJobTypes(), database.ProvisionerJobTypeFoundationBuild)
}

// foundationFixture is a daemon that runs foundation builds, with a
// foundation of the daemon's organization that has one version.
type foundationFixture struct {
	srv        proto.DRPCProvisionerDaemonServer
	db         database.Store
	ps         pubsub.Pubsub
	daemon     database.ProvisionerDaemon
	user       database.User
	files      []byte
	foundation database.Foundation
	version    database.FoundationVersion
}

func newFoundationFixture(t *testing.T, ov *overrides) foundationFixture {
	t.Helper()

	if ov == nil {
		ov = &overrides{}
	}
	ov.jobTypes = foundationJobTypes()
	ov.accessURL = &url.URL{Scheme: "https", Host: foundationAccessURLHost}
	srv, db, ps, daemon := setup(t, true, ov)
	f := foundationFixture{srv: srv, db: db, ps: ps, daemon: daemon, files: []byte("the version's files")}
	f.user = dbgen.User(t, db, database.User{})
	f.foundation, f.version = f.newFoundation(t, daemon.OrganizationID, f.files)
	return f
}

// newFoundation inserts a foundation of the organization with one version
// that has the given files.
func (f foundationFixture) newFoundation(t *testing.T, organizationID uuid.UUID, files []byte) (database.Foundation, database.FoundationVersion) {
	t.Helper()

	file := dbgen.File(t, f.db, database.File{Hash: uuid.NewString(), CreatedBy: f.user.ID, Data: files})
	foundation := dbgen.Foundation(t, f.db, database.Foundation{OrganizationID: organizationID, CreatedBy: f.user.ID})
	version := dbgen.FoundationVersion(t, f.db, database.FoundationVersion{
		FoundationID:   foundation.ID,
		OrganizationID: organizationID,
		FileID:         file.ID,
		CreatedBy:      f.user.ID,
	})
	return foundation, version
}

// succeeded is a job that a provisioner picked up and that succeeded.
func succeededFoundationJob() database.ProvisionerJob {
	at := sql.NullTime{Time: dbtime.Now().Add(-time.Minute), Valid: true}
	return database.ProvisionerJob{StartedAt: at, CompletedAt: at}
}

// runningFoundationJob is a job that the fixture's daemon picked up and has
// not completed.
func runningFoundationJob() database.ProvisionerJob {
	return database.ProvisionerJob{StartedAt: sql.NullTime{Time: dbtime.Now(), Valid: true}}
}

// build inserts a build of the version's foundation with its job. A job
// with no start waits for a daemon of the fixture. A job with a start and no
// worker is held by the fixture's daemon.
func (f foundationFixture) build(t *testing.T, version database.FoundationVersion, seed database.FoundationBuildTable, job database.ProvisionerJob) database.FoundationBuild {
	t.Helper()

	if seed.ID == uuid.Nil {
		seed.ID = uuid.New()
	}
	input, err := json.Marshal(provisionerdserver.FoundationBuildJob{FoundationBuildID: seed.ID})
	require.NoError(t, err)
	job.OrganizationID = version.OrganizationID
	job.InitiatorID = f.user.ID
	job.Provisioner = database.ProvisionerTypeEcho
	job.StorageMethod = database.ProvisionerStorageMethodFile
	job.FileID = version.FileID
	job.Type = database.ProvisionerJobTypeFoundationBuild
	job.Input = input
	job.Tags = f.daemon.Tags
	if job.StartedAt.Valid && !job.WorkerID.Valid {
		job.WorkerID = uuid.NullUUID{UUID: f.daemon.ID, Valid: true}
	}
	seed.FoundationID = version.FoundationID
	seed.FoundationVersionID = version.ID
	seed.InitiatorID = f.user.ID
	seed.JobID = dbgen.ProvisionerJob(t, f.db, f.ps, job).ID
	return dbgen.FoundationBuild(t, f.db, seed)
}

// refused acquires, requires that the daemon is handed no job, and returns
// the job with the given ID as it is stored. The job's error is the one line
// of the build's log, and a follower of the log is told that the log ended.
func (f foundationFixture) refused(ctx context.Context, t *testing.T, jobID uuid.UUID) database.ProvisionerJob {
	t.Helper()

	published := jobLogNotifications(t, f.ps, jobID)
	acquired, err := f.srv.AcquireJob(ctx, nil)
	require.ErrorContains(t, err, "request job was invalidated")
	require.Nil(t, acquired)
	job, err := f.db.GetProvisionerJobByID(ctx, jobID)
	require.NoError(t, err)
	require.True(t, job.CompletedAt.Valid, "the job is completed")
	f.requireHandOverLog(ctx, t, jobID, published, job.Error.String)
	return job
}

func nullID(id uuid.UUID) uuid.NullUUID {
	return uuid.NullUUID{UUID: id, Valid: true}
}

// runningTemplateImport inserts the import job of a template version that
// the fixture's daemon picked up.
func (f foundationFixture) runningTemplateImport(t *testing.T) database.ProvisionerJob {
	t.Helper()

	version := dbgen.TemplateVersion(t, f.db, database.TemplateVersion{
		CreatedBy:      f.user.ID,
		OrganizationID: f.daemon.OrganizationID,
		JobID:          uuid.New(),
	})
	return dbgen.ProvisionerJob(t, f.db, f.ps, database.ProvisionerJob{
		ID:             version.JobID,
		OrganizationID: f.daemon.OrganizationID,
		InitiatorID:    f.user.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
		StartedAt:      sql.NullTime{Time: dbtime.Now(), Valid: true},
		WorkerID:       nullID(f.daemon.ID),
		Tags:           f.daemon.Tags,
	})
}

// endOfLogs returns a channel that is closed when the end of the job's logs
// is published.
func (f foundationFixture) endOfLogs(t *testing.T, jobID uuid.UUID) <-chan struct{} {
	t.Helper()

	published := make(chan struct{})
	var once sync.Once
	cancel, err := f.ps.Subscribe(provisionersdk.ProvisionerJobLogsNotifyChannel(jobID), func(_ context.Context, raw []byte) {
		var message provisionersdk.ProvisionerJobLogsNotifyMessage
		if json.Unmarshal(raw, &message) == nil && message.EndOfLogs {
			once.Do(func() { close(published) })
		}
	})
	require.NoError(t, err)
	t.Cleanup(cancel)
	return published
}

// storedPlan is a Plan and its job as they are stored.
type storedPlan struct {
	build    database.FoundationBuild
	job      database.ProvisionerJob
	planFile []byte
	diff     string
	// summary is nil when the Plan stores none.
	summary *foundations.PlanSummary
}

func (f foundationFixture) storedPlan(ctx context.Context, t *testing.T, id uuid.UUID) storedPlan {
	t.Helper()

	build, err := f.db.GetFoundationBuildByID(ctx, id)
	require.NoError(t, err)
	job, err := f.db.GetProvisionerJobByID(ctx, build.JobID)
	require.NoError(t, err)
	planFile, err := f.db.GetFoundationBuildPlanFileByID(ctx, id)
	require.NoError(t, err)
	diff, err := f.db.GetFoundationBuildPlanDiffByID(ctx, id)
	require.NoError(t, err)
	stored := storedPlan{build: build, job: job, planFile: planFile.PlanFile, diff: diff.PlanDiff.String}
	if build.PlanSummary.Valid {
		summary, err := foundations.ParsePlanSummary(build.PlanSummary.RawMessage)
		require.NoError(t, err)
		stored.summary = &summary
	}
	return stored
}

func TestAcquireJob_FoundationBuild(t *testing.T) {
	t.Parallel()

	var (
		state      = []byte(`{"version": 4, "serial": 1, "lineage": "a", "resources": []}`)
		otherState = []byte(`{"version": 4, "serial": 7, "lineage": "b", "resources": []}`)
		planFile   = []byte("the plan file")
	)
	destroyMode := database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeDestroy, Valid: true}
	// applied inserts an Apply of the version that succeeded and holds the
	// given state.
	applied := func(t *testing.T, f foundationFixture, version database.FoundationVersion, state []byte) database.FoundationBuild {
		return f.build(t, version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: state,
		}, succeededFoundationJob())
	}
	inputState := func(ctx context.Context, t *testing.T, f foundationFixture, build database.FoundationBuild) uuid.NullUUID {
		stored, err := f.db.GetFoundationBuildByID(ctx, build.ID)
		require.NoError(t, err)
		return stored.InputStateBuildID
	}

	t.Run("PlanOfAFoundationWithNoState", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, database.ProvisionerJob{})
		job, err := f.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, plan.JobID.String(), job.JobId)
		require.Equal(t, f.files, job.TemplateSourceArchive)
		want := &proto.AcquiredJob_FoundationBuild{
			FoundationBuildId: plan.ID.String(),
			Action:            proto.FoundationBuildAction_FOUNDATION_PLAN,
			Metadata: &sdkproto.Metadata{
				CoderUrl:       foundationCoderURL,
				FoundationId:   f.foundation.ID.String(),
				FoundationName: f.foundation.Name,
			},
		}
		require.True(t, protobuf.Equal(want, job.GetFoundationBuild()), "got %v", job.GetFoundationBuild())
		require.False(t, inputState(ctx, t, f, plan).Valid)
	})

	t.Run("DestroyPlanOfAFoundationWithState", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		apply := applied(t, f, f.version, state)
		plan := f.build(t, f.version, database.FoundationBuildTable{PlanMode: destroyMode}, database.ProvisionerJob{})
		job, err := f.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		want := &proto.AcquiredJob_FoundationBuild{
			FoundationBuildId: plan.ID.String(),
			Action:            proto.FoundationBuildAction_FOUNDATION_PLAN,
			State:             state,
			Metadata: &sdkproto.Metadata{
				CoderUrl:            foundationCoderURL,
				WorkspaceTransition: sdkproto.WorkspaceTransition_DESTROY,
				FoundationId:        f.foundation.ID.String(),
				FoundationName:      f.foundation.Name,
			},
		}
		require.True(t, protobuf.Equal(want, job.GetFoundationBuild()), "got %v", job.GetFoundationBuild())
		require.Equal(t, nullID(apply.ID), inputState(ctx, t, f, plan))
	})

	// The Plan of a state push reads the state it carries, although the Plan
	// of a later push holds the current state.
	t.Run("PlanThatCarriesState", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		applied(t, f, f.version, state)
		id := uuid.New()
		plan := f.build(t, f.version, database.FoundationBuildTable{
			ID:                id,
			InputStateBuildID: nullID(id),
			ProvisionerState:  otherState,
		}, database.ProvisionerJob{CreatedAt: dbtime.Now().Add(-time.Minute)})
		later := uuid.New()
		f.build(t, f.version, database.FoundationBuildTable{
			ID:                later,
			InputStateBuildID: nullID(later),
			ProvisionerState:  state,
		}, database.ProvisionerJob{})
		job, err := f.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, plan.JobID.String(), job.JobId)
		require.Equal(t, otherState, job.GetFoundationBuild().GetState())
		require.Equal(t, nullID(id), inputState(ctx, t, f, plan))
	})

	// Another foundation of the organization has a state and a Plan of its
	// own.
	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		_, otherVersion := f.newFoundation(t, f.daemon.OrganizationID, []byte("other files"))
		otherApply := applied(t, f, otherVersion, otherState)
		f.build(t, otherVersion, database.FoundationBuildTable{
			PlanMode:          destroyMode,
			InputStateBuildID: nullID(otherApply.ID),
			PlanFile:          []byte("the other plan file"),
		}, succeededFoundationJob())

		moduleFiles := dbgen.File(t, f.db, database.File{Hash: uuid.NewString(), CreatedBy: f.user.ID})
		apply := applied(t, f, f.version, state)
		plan := f.build(t, f.version, database.FoundationBuildTable{
			PlanMode:          destroyMode,
			InputStateBuildID: nullID(apply.ID),
			PlanFile:          planFile,
			ModuleFilesID:     nullID(moduleFiles.ID),
		}, succeededFoundationJob())
		destroy := f.build(t, f.version, database.FoundationBuildTable{
			Action:      database.FoundationBuildActionDestroy,
			PlanBuildID: nullID(plan.ID),
		}, database.ProvisionerJob{})

		job, err := f.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, f.files, job.TemplateSourceArchive)
		want := &proto.AcquiredJob_FoundationBuild{
			FoundationBuildId: destroy.ID.String(),
			Action:            proto.FoundationBuildAction_FOUNDATION_DESTROY,
			State:             state,
			Metadata: &sdkproto.Metadata{
				CoderUrl:            foundationCoderURL,
				WorkspaceTransition: sdkproto.WorkspaceTransition_DESTROY,
				FoundationId:        f.foundation.ID.String(),
				FoundationName:      f.foundation.Name,
			},
			PlanFile:          planFile,
			PlanModuleFilesId: moduleFiles.ID.String(),
		}
		require.True(t, protobuf.Equal(want, job.GetFoundationBuild()), "got %v", job.GetFoundationBuild())
		require.Equal(t, nullID(apply.ID), inputState(ctx, t, f, destroy))
	})

	t.Run("Apply", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		moduleFiles := dbgen.File(t, f.db, database.File{Hash: uuid.NewString(), CreatedBy: f.user.ID})
		first := applied(t, f, f.version, state)
		plan := f.build(t, f.version, database.FoundationBuildTable{
			InputStateBuildID: nullID(first.ID),
			PlanFile:          planFile,
			ModuleFilesID:     nullID(moduleFiles.ID),
		}, succeededFoundationJob())
		apply := f.build(t, f.version, database.FoundationBuildTable{
			Action:      database.FoundationBuildActionApply,
			PlanBuildID: nullID(plan.ID),
		}, database.ProvisionerJob{})

		job, err := f.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, apply.JobID.String(), job.JobId)
		require.Equal(t, f.files, job.TemplateSourceArchive)
		want := &proto.AcquiredJob_FoundationBuild{
			FoundationBuildId: apply.ID.String(),
			Action:            proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:             state,
			Metadata: &sdkproto.Metadata{
				CoderUrl:       foundationCoderURL,
				FoundationId:   f.foundation.ID.String(),
				FoundationName: f.foundation.Name,
			},
			PlanFile:          planFile,
			PlanModuleFilesId: moduleFiles.ID.String(),
		}
		require.True(t, protobuf.Equal(want, job.GetFoundationBuild()), "got %v", job.GetFoundationBuild())
		require.Equal(t, nullID(first.ID), inputState(ctx, t, f, apply))
	})

	// Another build holds the current state than the one the Plan read.
	t.Run("ApplyAfterTheStateChanged", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := applied(t, f, f.version, state)
		plan := f.build(t, f.version, database.FoundationBuildTable{
			InputStateBuildID: nullID(first.ID),
			PlanFile:          planFile,
		}, succeededFoundationJob())
		pushed := uuid.New()
		f.build(t, f.version, database.FoundationBuildTable{
			ID:                pushed,
			InputStateBuildID: nullID(pushed),
			ProvisionerState:  otherState,
		}, succeededFoundationJob())
		apply := f.build(t, f.version, database.FoundationBuildTable{
			Action:      database.FoundationBuildActionApply,
			PlanBuildID: nullID(plan.ID),
		}, database.ProvisionerJob{})

		job := f.refused(ctx, t, apply.JobID)
		require.Equal(t, "The foundation's state changed after the Plan read it. Run a new Plan.", job.Error.String)
		// The build counts: a provisioner picked it up, and it failed.
		require.Equal(t, nullID(f.daemon.ID), job.WorkerID)
		summary, err := foundations.SummaryByID(ctx, f.db, f.foundation.ID)
		require.NoError(t, err)
		require.Equal(t, codersdk.FoundationStatusFailed, summary.Status())
		require.False(t, inputState(ctx, t, f, apply).Valid)
	})

	t.Run("DeletedFoundation", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, database.ProvisionerJob{})
		require.NoError(t, f.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        f.foundation.ID,
		}))

		job := f.refused(ctx, t, plan.JobID)
		require.Equal(t, "The foundation was deleted.", job.Error.String)
	})

	// The job's input names a build that has a job of its own.
	t.Run("JobOfAnotherBuild", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		applied(t, f, f.version, state)
		plan := f.build(t, f.version, database.FoundationBuildTable{}, succeededFoundationJob())
		input, err := json.Marshal(provisionerdserver.FoundationBuildJob{FoundationBuildID: plan.ID})
		require.NoError(t, err)
		other := dbgen.ProvisionerJob(t, f.db, f.ps, database.ProvisionerJob{
			OrganizationID: f.daemon.OrganizationID,
			InitiatorID:    f.user.ID,
			Provisioner:    database.ProvisionerTypeEcho,
			StorageMethod:  database.ProvisionerStorageMethodFile,
			FileID:         f.version.FileID,
			Type:           database.ProvisionerJobTypeFoundationBuild,
			Input:          input,
			Tags:           f.daemon.Tags,
		})

		job := f.refused(ctx, t, other.ID)
		require.Equal(t, foundationHandOverFailed, job.Error.String)
	})

	// The version's files alone are as large as the connection carries.
	t.Run("TooLarge", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitLong)

		_, version := f.newFoundation(t, f.daemon.OrganizationID, make([]byte, drpcsdk.MaxProvisionerMessageSize))
		plan := f.build(t, version, database.FoundationBuildTable{}, database.ProvisionerJob{})

		job := f.refused(ctx, t, plan.JobID)
		require.Regexp(t, fmt.Sprintf(`^payload was too big: \d+ > %d$`, drpcsdk.MaxProvisionerMessageSize), job.Error.String)
	})

	// The state cannot be read, as when its key is not loaded. The read's
	// error wraps sql.ErrNoRows, as the error of the lock on a deleted
	// foundation does.
	t.Run("StateThatCannotBeRead", func(t *testing.T) {
		t.Parallel()
		readErr := xerrors.Errorf("decrypt failed: %w", sql.ErrNoRows)
		f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
			return stateReadFails{Store: store, err: readErr}
		}})
		ctx := testutil.Context(t, testutil.WaitShort)

		applied(t, f, f.version, state)
		plan := f.build(t, f.version, database.FoundationBuildTable{}, database.ProvisionerJob{})

		job := f.refused(ctx, t, plan.JobID)
		require.Equal(t, foundationHandOverFailed, job.Error.String)
		require.False(t, inputState(ctx, t, f, plan).Valid)
	})
}

// stateReadFails is a store whose read of a build's state fails, in and out
// of a transaction.
type stateReadFails struct {
	database.Store
	err error
}

func (s stateReadFails) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(stateReadFails{Store: tx, err: s.err})
	}, opts)
}

func (s stateReadFails) GetFoundationBuildProvisionerStateByID(context.Context, uuid.UUID) (database.GetFoundationBuildProvisionerStateByIDRow, error) {
	return database.GetFoundationBuildProvisionerStateByIDRow{}, s.err
}

func TestDownloadFile_FoundationPlanModuleFiles(t *testing.T) {
	t.Parallel()

	f := newFoundationFixture(t, nil)
	ctx := testutil.Context(t, testutil.WaitMedium)
	client := serveProvisionerDaemon(t, f.srv)

	// moduleFilesOfAPlan inserts a module archive and a Plan of the version
	// that names it.
	moduleFilesOfAPlan := func(version database.FoundationVersion, data []byte) database.File {
		file, err := f.db.InsertFile(ctx, database.InsertFileParams{
			ID:        uuid.New(),
			Hash:      uuid.NewString(),
			CreatedAt: dbtime.Now(),
			CreatedBy: uuid.Nil,
			Mimetype:  "application/x-tar",
			Data:      data,
		})
		require.NoError(t, err)
		f.build(t, version, database.FoundationBuildTable{
			PlanFile:      []byte("the plan file"),
			ModuleFilesID: nullID(file.ID),
		}, succeededFoundationJob())
		return file
	}
	download := func(file database.File) ([]byte, error) {
		stream, err := client.DownloadFile(ctx, &proto.FileRequest{
			FileId:     file.ID.String(),
			UploadType: sdkproto.DataUploadType_UPLOAD_TYPE_MODULE_FILES,
		})
		require.NoError(t, err)
		builder, err := provisionersdk.HandleReceivingDataUpload(stream)
		if err != nil {
			return nil, err
		}
		return builder.Complete()
	}

	// A Plan of a foundation of the daemon's organization.
	data := []byte("the module archive of a plan")
	got, err := download(moduleFilesOfAPlan(f.version, data))
	require.NoError(t, err)
	require.Equal(t, data, got)

	// A Plan of a foundation of another organization answers as a file that
	// is no module archive.
	otherOrg := dbgen.Organization(t, f.db, database.Organization{})
	_, otherVersion := f.newFoundation(t, otherOrg.ID, []byte("other files"))
	_, err = download(moduleFilesOfAPlan(otherVersion, []byte("the module archive of another organization")))
	require.ErrorContains(t, err, "is not a modules file")
}

// completedMeanwhile is the error of a job that completesJobMeanwhile
// completed.
const completedMeanwhile = "completed meanwhile"

// completesJobMeanwhile is a store that, while it is armed, completes the
// job of a foundation build once when the job's build is read. A result for
// the job then finds the job completed after it read the job as running.
type completesJobMeanwhile struct {
	database.Store
	armed *atomic.Bool
}

func (s completesJobMeanwhile) GetFoundationBuildByJobID(ctx context.Context, jobID uuid.UUID) (database.FoundationBuild, error) {
	if s.armed.CompareAndSwap(true, false) {
		now := dbtime.Now()
		err := s.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          jobID,
			UpdatedAt:   now,
			CompletedAt: sql.NullTime{Time: now, Valid: true},
			Error:       sql.NullString{String: completedMeanwhile, Valid: true},
			ErrorCode:   sql.NullString{},
		})
		if err != nil {
			return database.FoundationBuild{}, err
		}
	}
	return s.Store.GetFoundationBuildByJobID(ctx, jobID)
}

func TestCompleteJob_FoundationPlan(t *testing.T) {
	t.Parallel()

	var (
		state    = []byte(`{"version": 4, "serial": 1, "lineage": "a", "resources": []}`)
		planFile = []byte("the plan file")
		diff     = "  # null_resource.a will be created\n"
	)
	summary := &sdkproto.FoundationPlanSummary{
		ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
			{Address: "null_resource.a", Actions: []string{"create"}},
			{Address: "null_resource.b", Actions: []string{"delete", "create"}},
		},
		OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
			{Name: "token", Actions: []string{"update"}, AfterUnknown: true, Sensitive: true},
		},
	}
	wantSummary := &foundations.PlanSummary{
		ResourceChanges: []foundations.PlanResourceChange{
			{Address: "null_resource.a", Actions: []string{"create"}},
			{Address: "null_resource.b", Actions: []string{"delete", "create"}},
		},
		OutputChanges: []foundations.PlanOutputChange{
			{Name: "token", Actions: []string{"update"}, AfterUnknown: true, Sensitive: true},
		},
	}
	// runningPlan inserts a Plan that the fixture's daemon picked up.
	runningPlan := func(t *testing.T, f foundationFixture) database.FoundationBuild {
		return f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
	}
	complete := func(ctx context.Context, f foundationFixture, plan database.FoundationBuild, result *proto.CompletedJob_FoundationBuild) error {
		_, err := f.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: plan.JobID.String(),
			Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: result},
		})
		return err
	}

	// The foundation has an Apply that succeeded, with state and outputs.
	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		apply := f.build(t, f.version, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionApply,
			ProvisionerState: state,
			Outputs:          []byte(`{"region": {"type": "string", "sensitive": false, "value": "eu"}}`),
		}, succeededFoundationJob())
		plan := f.build(t, f.version, database.FoundationBuildTable{InputStateBuildID: nullID(apply.ID)}, runningFoundationJob())
		before, err := foundations.SummaryByID(ctx, f.db, f.foundation.ID)
		require.NoError(t, err)
		endOfLogs := f.endOfLogs(t, plan.JobID)

		moduleFiles := []byte("the module archive")
		started := dbtime.Now().Add(-time.Second)
		// A Plan stores neither the state nor the outputs in its result.
		err = complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{
			State:       []byte(`{"version": 4, "serial": 2, "lineage": "a", "resources": []}`),
			Outputs:     []*sdkproto.FoundationOutput{{Name: "region", Type: []byte(`"string"`), Value: []byte(`"us"`)}},
			PlanFile:    planFile,
			PlanSummary: summary,
			PlanDiff:    diff,
			Timings: []*sdkproto.Timing{{
				Start:    timestamppb.New(started),
				End:      timestamppb.New(started.Add(time.Second)),
				Action:   "create",
				Source:   "null",
				Resource: "null_resource.a",
				Stage:    "plan",
				State:    sdkproto.TimingState_COMPLETED,
			}},
			ModuleFiles: moduleFiles,
		})
		require.NoError(t, err)
		testutil.TryReceive(ctx, t, endOfLogs)

		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, planFile, stored.planFile)
		require.Equal(t, diff, stored.diff)
		require.Equal(t, wantSummary, stored.summary)
		require.True(t, stored.build.ModuleFilesID.Valid)
		file, err := f.db.GetFileByID(ctx, stored.build.ModuleFilesID.UUID)
		require.NoError(t, err)
		require.Equal(t, moduleFiles, file.Data)
		require.False(t, stored.build.HasState)
		require.False(t, stored.build.HasOutputs)
		timings, err := f.db.GetProvisionerJobTimingsByJobID(ctx, plan.JobID)
		require.NoError(t, err)
		require.Len(t, timings, 1)
		require.Equal(t, "null_resource.a", timings[0].Resource)

		// The foundation's status, state build and applied build are what
		// they were, and the Plan can be applied.
		after, err := foundations.SummaryByID(ctx, f.db, f.foundation.ID)
		require.NoError(t, err)
		require.Equal(t, before, after)
		require.NoError(t, after.ReviewPlan(f.foundation, stored.build, stored.job, nil))
	})

	// A large module archive is uploaded first, and the result names it by
	// its hash.
	t.Run("ModuleFilesByHash", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		moduleFiles := []byte("an uploaded module archive " + uuid.NewString())
		hash := sha256.Sum256(moduleFiles)
		uploaded, err := f.db.InsertFile(ctx, database.InsertFileParams{
			ID:        uuid.New(),
			Hash:      hex.EncodeToString(hash[:]),
			CreatedAt: dbtime.Now(),
			CreatedBy: uuid.Nil,
			Mimetype:  "application/x-tar",
			Data:      moduleFiles,
		})
		require.NoError(t, err)
		plan := runningPlan(t, f)

		err = complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{PlanFile: planFile, PlanSummary: &sdkproto.FoundationPlanSummary{}, ModuleFilesHash: hash[:]})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, nullID(uploaded.ID), stored.build.ModuleFilesID)
	})

	t.Run("ModuleFilesNotUploaded", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := runningPlan(t, f)
		hash := sha256.Sum256([]byte("never uploaded " + uuid.NewString()))
		err := complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{PlanFile: planFile, PlanSummary: &sdkproto.FoundationPlanSummary{}, PlanDiff: diff, ModuleFilesHash: hash[:]})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "The provisioner returned a module archive that is not stored.", stored.job.Error.String)
		require.False(t, stored.build.HasPlanFile)
		require.False(t, stored.build.ModuleFilesID.Valid)
		require.Equal(t, diff, stored.diff)
	})

	// A Plan that succeeded with no plan file is stored as failed.
	t.Run("NoPlanFile", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := runningPlan(t, f)
		err := complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{
			PlanSummary: summary,
			PlanDiff:    diff,
			ModuleFiles: []byte("the module archive"),
		})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "The provisioner returned no plan file.", stored.job.Error.String)
		require.False(t, stored.build.HasPlanFile)
		require.False(t, stored.build.ModuleFilesID.Valid)
		require.Equal(t, diff, stored.diff)
		require.Equal(t, wantSummary, stored.summary)
	})

	// A Plan that succeeded with a plan file and no summary is stored as
	// failed.
	t.Run("NoSummary", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := runningPlan(t, f)
		err := complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{
			PlanFile:    planFile,
			PlanDiff:    diff,
			ModuleFiles: []byte("the module archive"),
		})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "The provisioner returned no summary of the plan.", stored.job.Error.String)
		require.False(t, stored.build.HasPlanFile)
		require.False(t, stored.build.ModuleFilesID.Valid)
		require.Equal(t, diff, stored.diff)
		require.Nil(t, stored.summary)
	})

	// A cancel was requested before the provisioner completed the Plan.
	t.Run("AfterACancelRequest", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		job := runningFoundationJob()
		job.CanceledAt = sql.NullTime{Time: dbtime.Now(), Valid: true}
		plan := f.build(t, f.version, database.FoundationBuildTable{}, job)
		err := complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{
			PlanFile:    planFile,
			PlanSummary: summary,
			PlanDiff:    diff,
			ModuleFiles: []byte("the module archive"),
		})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusCanceled, stored.job.JobStatus)
		require.False(t, stored.build.HasPlanFile)
		require.False(t, stored.build.ModuleFilesID.Valid)
		require.Equal(t, diff, stored.diff)
		require.Equal(t, wantSummary, stored.summary)
	})

	// The diff holds NUL characters and is longer than a build stores.
	t.Run("DiffIsCleanedAndCut", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := runningPlan(t, f)
		long := "a\x00b\n" + strings.Repeat("0123456789abcde\n", foundations.MaxPlanDiffBytes/16)
		err := complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{PlanFile: planFile, PlanSummary: &sdkproto.FoundationPlanSummary{}, PlanDiff: long})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, foundations.CleanPlanDiff(long), stored.diff)
		require.True(t, strings.HasPrefix(stored.diff, "ab\n"), "the NUL character is removed")
		require.LessOrEqual(t, len(stored.diff), foundations.MaxPlanDiffBytes)
	})

	// The texts of the result hold NUL characters and bytes that are not
	// UTF-8. They are stored without them.
	t.Run("TextsWithNULCharacters", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := runningPlan(t, f)
		started := dbtime.Now().Add(-time.Second)
		err := complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{
			PlanFile: planFile,
			PlanSummary: &sdkproto.FoundationPlanSummary{
				ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
					{Address: "null_resource.\x00a\xff", Actions: []string{"cre\x00ate\xff"}},
				},
				OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
					{Name: "vpc\x00_id\xff", Actions: []string{"\x00update\xff"}},
				},
			},
			PlanDiff: "  + a\x00 = 1\xff\n",
			Timings: []*sdkproto.Timing{{
				Start:    timestamppb.New(started),
				End:      timestamppb.New(started.Add(time.Second)),
				Action:   "cre\x00ate\xff",
				Source:   "nu\x00ll\xff",
				Resource: "null_resource.\x00a\xff",
				Stage:    "plan",
				State:    sdkproto.TimingState_COMPLETED,
			}},
		})
		require.NoError(t, err)

		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, planFile, stored.planFile)
		require.Equal(t, &foundations.PlanSummary{
			ResourceChanges: []foundations.PlanResourceChange{{Address: "null_resource.a", Actions: []string{"create"}}},
			OutputChanges:   []foundations.PlanOutputChange{{Name: "vpc_id", Actions: []string{"update"}}},
		}, stored.summary)
		require.Equal(t, "  + a = 1\n", stored.diff)
		timings, err := f.db.GetProvisionerJobTimingsByJobID(ctx, plan.JobID)
		require.NoError(t, err)
		require.Len(t, timings, 1)
		require.Equal(t, "create", timings[0].Action)
		require.Equal(t, "null", timings[0].Source)
		require.Equal(t, "null_resource.a", timings[0].Resource)
	})

	// A result that arrives again is answered as the first was, and the
	// first stays as it is stored.
	t.Run("Twice", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := runningPlan(t, f)
		result := &proto.CompletedJob_FoundationBuild{PlanFile: planFile, PlanSummary: &sdkproto.FoundationPlanSummary{}, PlanDiff: diff, ModuleFiles: []byte("the module archive")}
		require.NoError(t, complete(ctx, f, plan, result))
		first := f.storedPlan(ctx, t, plan.ID)

		endOfLogs := f.endOfLogs(t, plan.JobID)
		require.NoError(t, complete(ctx, f, plan, result))
		require.Equal(t, first, f.storedPlan(ctx, t, plan.ID))
		testutil.TryReceive(ctx, t, endOfLogs)

		// Another result for the Plan, and a failure of it.
		otherModuleFiles := []byte("another module archive " + uuid.NewString())
		require.NoError(t, complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{
			PlanFile:    []byte("another plan file"),
			PlanDiff:    "another diff",
			ModuleFiles: otherModuleFiles,
		}))
		hash := sha256.Sum256(otherModuleFiles)
		_, err := f.db.GetFileByHashAndCreator(ctx, database.GetFileByHashAndCreatorParams{Hash: hex.EncodeToString(hash[:]), CreatedBy: uuid.Nil})
		require.ErrorIs(t, err, sql.ErrNoRows)
		_, err = f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: plan.JobID.String(),
			Error: "terraform plan: exit status 1",
			Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{PlanDiff: "another diff"}},
		})
		require.NoError(t, err)
		require.Equal(t, first, f.storedPlan(ctx, t, plan.ID))
	})

	// The job is completed while the result is on its way to the store, as
	// by the same result sent a second time.
	t.Run("CompletedMeanwhile", func(t *testing.T) {
		t.Parallel()
		armed := &atomic.Bool{}
		f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
			return completesJobMeanwhile{Store: store, armed: armed}
		}})
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := runningPlan(t, f)
		armed.Store(true)
		require.NoError(t, complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{PlanFile: planFile, PlanSummary: &sdkproto.FoundationPlanSummary{}, PlanDiff: diff}))
		require.False(t, armed.Load())
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, completedMeanwhile, stored.job.Error.String)
		require.False(t, stored.build.HasPlanFile)
		require.Empty(t, stored.diff)
	})

	// A foundation build is completed with the result of a foundation build
	// and no other, and no other job with that result.
	t.Run("ResultOfAnotherJobType", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := runningPlan(t, f)
		_, err := f.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: plan.JobID.String(),
			Type:  &proto.CompletedJob_TemplateDryRun_{TemplateDryRun: &proto.CompletedJob_TemplateDryRun{}},
		})
		require.ErrorContains(t, err, "is completed with the result of a foundation build")
		stored := f.storedPlan(ctx, t, plan.ID)
		require.False(t, stored.job.CompletedAt.Valid)

		templateImport := f.runningTemplateImport(t)
		_, err = f.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: templateImport.ID.String(),
			Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{PlanFile: planFile}},
		})
		require.ErrorContains(t, err, "not a foundation build")
		templateImport, err = f.db.GetProvisionerJobByID(ctx, templateImport.ID)
		require.NoError(t, err)
		require.False(t, templateImport.CompletedAt.Valid)
	})
}

// databaseAway is a store whose read of a job and whose store of a Plan's
// result fail with err while they are switched on, in and out of a
// transaction.
type databaseAway struct {
	database.Store
	jobRead   *atomic.Bool
	planStore *atomic.Bool
	err       error
}

func (s databaseAway) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(databaseAway{Store: tx, jobRead: s.jobRead, planStore: s.planStore, err: s.err})
	}, opts)
}

func (s databaseAway) GetProvisionerJobByID(ctx context.Context, id uuid.UUID) (database.ProvisionerJob, error) {
	if s.jobRead.Load() {
		return database.ProvisionerJob{}, s.err
	}
	return s.Store.GetProvisionerJobByID(ctx, id)
}

func (s databaseAway) UpdateFoundationBuildPlanResultByID(ctx context.Context, arg database.UpdateFoundationBuildPlanResultByIDParams) (int64, error) {
	if s.planStore.Load() {
		return 0, s.err
	}
	return s.Store.UpdateFoundationBuildPlanResultByID(ctx, arg)
}

// TestFoundationBuildResult_Refused checks which error answers to a result
// carry proto.ErrCodeResultRefused, as a daemon reads them from its
// connection.
func TestFoundationBuildResult_Refused(t *testing.T) {
	t.Parallel()

	planResult := &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
		PlanFile:    []byte("the plan file"),
		PlanSummary: &sdkproto.FoundationPlanSummary{},
	}}
	planFailure := &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{}}
	// send sends a result that completes the job and one that fails it. A
	// result with no kind is not sent.
	type results struct {
		completed *proto.CompletedJob
		failed    *proto.FailedJob
	}
	send := func(ctx context.Context, client proto.DRPCProvisionerDaemonClient, r results) []error {
		var errs []error
		if r.completed != nil {
			_, err := client.CompleteJob(ctx, r.completed)
			errs = append(errs, err)
		}
		if r.failed != nil {
			_, err := client.FailJob(ctx, r.failed)
			errs = append(errs, err)
		}
		return errs
	}

	// The same result gets the same answer however often it is sent.
	for name, tc := range map[string]struct {
		results func(t *testing.T, f foundationFixture) results
		want    string
	}{
		"JobIDIsNoUUID": {
			results: func(*testing.T, foundationFixture) results {
				return results{
					completed: &proto.CompletedJob{JobId: "hello", Type: planResult},
					failed:    &proto.FailedJob{JobId: "hello", Error: "failed", Type: planFailure},
				}
			},
			want: "parse job id",
		},
		"NoSuchJob": {
			results: func(*testing.T, foundationFixture) results {
				id := uuid.NewString()
				return results{
					completed: &proto.CompletedJob{JobId: id, Type: planResult},
					failed:    &proto.FailedJob{JobId: id, Error: "failed", Type: planFailure},
				}
			},
			want: "no rows in result set",
		},
		"JobOfAnotherDaemon": {
			results: func(t *testing.T, f foundationFixture) results {
				job := runningFoundationJob()
				job.WorkerID = nullID(uuid.New())
				id := f.build(t, f.version, database.FoundationBuildTable{}, job).JobID.String()
				return results{
					completed: &proto.CompletedJob{JobId: id, Type: planResult},
					failed:    &proto.FailedJob{JobId: id, Error: "failed", Type: planFailure},
				}
			},
			want: "you don't own this job",
		},
		"ResultOfAnotherJobType": {
			results: func(t *testing.T, f foundationFixture) results {
				id := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob()).JobID.String()
				return results{
					completed: &proto.CompletedJob{JobId: id, Type: &proto.CompletedJob_TemplateDryRun_{TemplateDryRun: &proto.CompletedJob_TemplateDryRun{}}},
					failed:    &proto.FailedJob{JobId: id, Error: "failed", Type: &proto.FailedJob_TemplateImport_{TemplateImport: &proto.FailedJob_TemplateImport{}}},
				}
			},
			want: "with the result of a foundation build",
		},
		"JobOfAnotherType": {
			results: func(t *testing.T, f foundationFixture) results {
				id := f.runningTemplateImport(t).ID.String()
				return results{
					completed: &proto.CompletedJob{JobId: id, Type: planResult},
					failed:    &proto.FailedJob{JobId: id, Error: "failed", Type: planFailure},
				}
			},
			want: "not a foundation build",
		},
		"CompletedWithNoType": {
			results: func(t *testing.T, f foundationFixture) results {
				return results{completed: &proto.CompletedJob{JobId: f.runningTemplateImport(t).ID.String()}}
			},
			want: "type payload must be provided",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFoundationFixture(t, nil)
			client := serveProvisionerDaemon(t, f.srv)
			ctx := testutil.Context(t, testutil.WaitShort)

			for _, err := range send(ctx, client, tc.results(t, f)) {
				require.ErrorContains(t, err, tc.want)
				require.Equal(t, proto.ErrCodeResultRefused, drpcerr.Code(err), err.Error())
			}
		})
	}

	// An answer that can be another when the result is sent again.
	for name, switchOn := range map[string]func(jobRead, planStore *atomic.Bool) *atomic.Bool{
		"JobReadFails":   func(jobRead, _ *atomic.Bool) *atomic.Bool { return jobRead },
		"PlanStoreFails": func(_, planStore *atomic.Bool) *atomic.Bool { return planStore },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			away := xerrors.New("the database is away")
			jobRead, planStore := &atomic.Bool{}, &atomic.Bool{}
			f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
				return databaseAway{Store: store, jobRead: jobRead, planStore: planStore, err: away}
			}})
			client := serveProvisionerDaemon(t, f.srv)
			ctx := testutil.Context(t, testutil.WaitShort)

			plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
			r := results{
				completed: &proto.CompletedJob{JobId: plan.JobID.String(), Type: planResult},
				failed:    &proto.FailedJob{JobId: plan.JobID.String(), Error: "failed", Type: planFailure},
			}
			failing := switchOn(jobRead, planStore)
			failing.Store(true)
			for _, err := range send(ctx, client, r) {
				require.ErrorContains(t, err, away.Error())
				require.Zero(t, drpcerr.Code(err), err.Error())
			}
			require.False(t, f.storedPlan(ctx, t, plan.ID).job.CompletedAt.Valid)

			// The result is stored when it is sent again.
			failing.Store(false)
			_, err := client.CompleteJob(ctx, r.completed)
			require.NoError(t, err)
			require.Equal(t, database.ProvisionerJobStatusSucceeded, f.storedPlan(ctx, t, plan.ID).job.JobStatus)
		})
	}
}

func TestFailJob_FoundationPlan(t *testing.T) {
	t.Parallel()

	diff := "  # null_resource.a will be created\n"
	summary := &sdkproto.FoundationPlanSummary{
		ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
			{Address: "null_resource.a", Actions: []string{"create"}},
		},
	}
	wantSummary := &foundations.PlanSummary{
		ResourceChanges: []foundations.PlanResourceChange{
			{Address: "null_resource.a", Actions: []string{"create"}},
		},
		OutputChanges: []foundations.PlanOutputChange{},
	}

	// The Plan failed after Terraform wrote its plan file.
	t.Run("WithDiffAndSummary", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		endOfLogs := f.endOfLogs(t, plan.JobID)
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     plan.JobID.String(),
			Error:     "terraform plan: exit status 1",
			ErrorCode: "SOME_CODE",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				PlanDiff:    "a\x00" + diff,
				PlanSummary: summary,
			}},
		})
		require.NoError(t, err)
		testutil.TryReceive(ctx, t, endOfLogs)

		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "terraform plan: exit status 1", stored.job.Error.String)
		require.Equal(t, "SOME_CODE", stored.job.ErrorCode.String)
		require.False(t, stored.build.HasPlanFile)
		require.Equal(t, "a"+diff, stored.diff)
		require.Equal(t, wantSummary, stored.summary)

		// The Plan cannot be applied.
		foundationSummary, err := foundations.SummaryByID(ctx, f.db, f.foundation.ID)
		require.NoError(t, err)
		require.ErrorIs(t, foundationSummary.ReviewPlan(f.foundation, stored.build, stored.job, nil), foundations.ErrNotSucceededPlan)
	})

	t.Run("WithNothing", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: plan.JobID.String(),
			Error: "terraform init: exit status 1",
			Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{}},
		})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Empty(t, stored.diff)
		require.Nil(t, stored.summary)
	})

	// A build that its provisioner failed ends failed, whatever the error
	// in the message.
	t.Run("WithNoError", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: plan.JobID.String(),
			Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{}},
		})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "The provisioner failed the build and gave no error.", stored.job.Error.String)
	})

	// The error, its code and the summary hold NUL characters and bytes
	// that are not UTF-8. They are stored without them.
	t.Run("TextsWithNULCharacters", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     plan.JobID.String(),
			Error:     "terraform plan:\x00 exit status 1\xff",
			ErrorCode: "SOME\x00_CODE\xff",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				PlanSummary: &sdkproto.FoundationPlanSummary{
					ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
						{Address: "null_resource.\x00a", Actions: []string{"create"}},
					},
				},
				PlanDiff: "\x00" + diff,
			}},
		})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "terraform plan: exit status 1", stored.job.Error.String)
		require.Equal(t, "SOME_CODE", stored.job.ErrorCode.String)
		require.Equal(t, wantSummary, stored.summary)
		require.Equal(t, diff, stored.diff)
	})

	// An error that holds nothing else is no error text.
	t.Run("ErrorOfNULCharacters", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     plan.JobID.String(),
			Error:     "\x00\xff",
			ErrorCode: "\x00\xff",
			Type:      &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{}},
		})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "The provisioner failed the build and gave no error.", stored.job.Error.String)
		require.False(t, stored.job.ErrorCode.Valid)
	})

	// A result that arrives again is answered as the first was, and the
	// first stays as it is stored.
	t.Run("Twice", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		failed := &proto.FailedJob{
			JobId: plan.JobID.String(),
			Error: "terraform plan: exit status 1",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				PlanDiff:    diff,
				PlanSummary: summary,
			}},
		}
		_, err := f.srv.FailJob(ctx, failed)
		require.NoError(t, err)
		first := f.storedPlan(ctx, t, plan.ID)

		endOfLogs := f.endOfLogs(t, plan.JobID)
		_, err = f.srv.FailJob(ctx, failed)
		require.NoError(t, err)
		require.Equal(t, first, f.storedPlan(ctx, t, plan.ID))
		testutil.TryReceive(ctx, t, endOfLogs)

		// A result that completes the Plan, and a failure with no type.
		_, err = f.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: plan.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				PlanFile: []byte("the plan file"),
				PlanDiff: "another diff",
			}},
		})
		require.NoError(t, err)
		_, err = f.srv.FailJob(ctx, &proto.FailedJob{JobId: plan.JobID.String(), Error: "another error"})
		require.NoError(t, err)
		require.Equal(t, first, f.storedPlan(ctx, t, plan.ID))
	})

	// The job is completed while the result is on its way to the store, as
	// by the same result sent a second time.
	t.Run("CompletedMeanwhile", func(t *testing.T) {
		t.Parallel()
		armed := &atomic.Bool{}
		f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
			return completesJobMeanwhile{Store: store, armed: armed}
		}})
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		armed.Store(true)
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: plan.JobID.String(),
			Error: "terraform plan: exit status 1",
			Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{PlanDiff: diff}},
		})
		require.NoError(t, err)
		require.False(t, armed.Load())
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, completedMeanwhile, stored.job.Error.String)
		require.Empty(t, stored.diff)
	})

	// A foundation build is failed with the result of a foundation build,
	// or with a failure that has no type.
	t.Run("ResultOfAnotherJobType", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: plan.JobID.String(),
			Error: "failed",
			Type:  &proto.FailedJob_TemplateImport_{TemplateImport: &proto.FailedJob_TemplateImport{}},
		})
		require.ErrorContains(t, err, "is failed with the result of a foundation build")
		require.False(t, f.storedPlan(ctx, t, plan.ID).job.CompletedAt.Valid)

		_, err = f.srv.FailJob(ctx, &proto.FailedJob{JobId: plan.JobID.String(), Error: "failed"})
		require.NoError(t, err)
		stored := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "failed", stored.job.Error.String)
	})

	// The result of a foundation build fails no other job.
	t.Run("JobOfAnotherType", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		templateImport := f.runningTemplateImport(t)
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: templateImport.ID.String(),
			Error: "failed",
			Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{}},
		})
		require.ErrorContains(t, err, "not a foundation build")
		templateImport, err = f.db.GetProvisionerJobByID(ctx, templateImport.ID)
		require.NoError(t, err)
		require.False(t, templateImport.CompletedAt.Valid)
	})
}
