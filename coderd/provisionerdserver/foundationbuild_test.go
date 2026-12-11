package provisionerdserver_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"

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

// build inserts a build of the version's foundation with its job. A job
// with no start waits for a daemon of the fixture.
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
	if job.StartedAt.Valid {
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
