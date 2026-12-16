package provisionerdserver_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// pickUpFixture is a foundation fixture with a template of the daemon's
// organization that is attached to no foundation.
type pickUpFixture struct {
	foundationFixture
	template        database.Template
	templateVersion database.TemplateVersion
	jobFile         database.File
}

func newPickUpFixture(t *testing.T, ov *overrides) pickUpFixture {
	t.Helper()

	f := pickUpFixture{foundationFixture: newFoundationFixture(t, ov)}
	f.template = dbgen.Template(t, f.db, database.Template{
		OrganizationID: f.daemon.OrganizationID,
		Provisioner:    database.ProvisionerTypeEcho,
		CreatedBy:      f.user.ID,
	})
	f.templateVersion = dbgen.TemplateVersion(t, f.db, database.TemplateVersion{
		OrganizationID: f.daemon.OrganizationID,
		TemplateID:     nullID(f.template.ID),
		CreatedBy:      f.user.ID,
	})
	f.jobFile = dbgen.File(t, f.db, database.File{Hash: uuid.NewString(), CreatedBy: f.user.ID})
	return f
}

// setTemplateFoundation attaches the template to next, or detaches it when
// next is not valid. current is the foundation it is attached to.
func (f pickUpFixture) setTemplateFoundation(ctx context.Context, t *testing.T, current, next uuid.NullUUID) {
	t.Helper()

	written, err := f.db.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
		FoundationID:        next,
		UpdatedAt:           dbtime.Now(),
		ID:                  f.template.ID,
		CurrentFoundationID: current,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, written)
}

// workspace inserts a workspace of the template.
func (f pickUpFixture) workspace(t *testing.T) database.WorkspaceTable {
	t.Helper()

	return dbgen.Workspace(t, f.db, database.WorkspaceTable{
		TemplateID:     f.template.ID,
		OwnerID:        f.user.ID,
		OrganizationID: f.daemon.OrganizationID,
	})
}

// workspaceBuild inserts a build of the workspace with its job. A job with
// no start waits for the fixture's daemon.
func (f pickUpFixture) workspaceBuild(t *testing.T, workspace database.WorkspaceTable, number int32, transition database.WorkspaceTransition, job database.ProvisionerJob) database.WorkspaceBuild {
	t.Helper()

	buildID := uuid.New()
	input, err := json.Marshal(provisionerdserver.WorkspaceProvisionJob{WorkspaceBuildID: buildID})
	require.NoError(t, err)
	job.OrganizationID = f.daemon.OrganizationID
	job.InitiatorID = f.user.ID
	job.Provisioner = database.ProvisionerTypeEcho
	job.StorageMethod = database.ProvisionerStorageMethodFile
	job.FileID = f.jobFile.ID
	job.Type = database.ProvisionerJobTypeWorkspaceBuild
	job.Input = input
	job.Tags = f.daemon.Tags
	return dbgen.WorkspaceBuild(t, f.db, database.WorkspaceBuild{
		ID:                buildID,
		WorkspaceID:       workspace.ID,
		BuildNumber:       number,
		JobID:             dbgen.ProvisionerJob(t, f.db, f.ps, job).ID,
		TemplateVersionID: f.templateVersion.ID,
		Transition:        transition,
		Reason:            database.BuildReasonInitiator,
		InitiatorID:       f.user.ID,
	})
}

// pinnedStart inserts a start of a new workspace that pins the build, with
// the template attached to the build's foundation.
func (f pickUpFixture) pinnedStart(ctx context.Context, t *testing.T, foundationBuild database.FoundationBuild) database.WorkspaceBuild {
	t.Helper()

	f.setTemplateFoundation(ctx, t, uuid.NullUUID{}, nullID(foundationBuild.FoundationID))
	build := f.workspaceBuild(t, f.workspace(t), 1, database.WorkspaceTransitionStart, database.ProvisionerJob{})
	dbgen.WorkspaceBuildFoundationBuild(t, f.db, build.ID, foundationBuild)
	return build
}

// acquire hands the waiting job to the fixture's daemon, and returns what
// the daemon is sent.
func (f pickUpFixture) acquire(ctx context.Context, t *testing.T) *proto.AcquiredJob {
	t.Helper()

	stream := newFakeStream(ctx)
	t.Cleanup(func() { _ = stream.Close() })
	require.NoError(t, f.srv.AcquireJobWithCancel(stream))
	job, err := stream.waitForJob()
	require.NoError(t, err)
	return job
}

// pickUp hands the waiting job of a workspace build to the fixture's daemon,
// and returns what the daemon is sent.
func (f pickUpFixture) pickUp(ctx context.Context, t *testing.T) *proto.AcquiredJob_WorkspaceBuild {
	t.Helper()

	return f.acquire(ctx, t).GetWorkspaceBuild()
}

// requireFoundationLine requires that the job's log holds the one line, at
// the daemon's first stage, and that a follower of the log was told of it.
// published is what jobLogNotifications returned before the pick-up.
func (f pickUpFixture) requireFoundationLine(ctx context.Context, t *testing.T, jobID uuid.UUID, published <-chan provisionersdk.ProvisionerJobLogsNotifyMessage, line string) {
	t.Helper()

	logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: jobID, CreatedAfter: 0})
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Equal(t, line, logs[0].Output)
	require.Equal(t, "Setting up", logs[0].Stage)
	require.Equal(t, database.LogLevelInfo, logs[0].Level)
	require.Equal(t, database.LogSourceProvisionerDaemon, logs[0].Source)

	written := testutil.RequireReceive(ctx, t, published)
	require.False(t, written.EndOfLogs)
	require.Equal(t, logs[0].ID-1, written.CreatedAfter)
}

// requireRefused requires that the daemon is handed no job, and that the job
// is completed with the error and has no line in its log.
func (f pickUpFixture) requireRefused(ctx context.Context, t *testing.T, jobID uuid.UUID, jobError string) {
	t.Helper()

	acquired, err := f.srv.AcquireJob(ctx, nil)
	require.ErrorContains(t, err, "request job was invalidated")
	require.Nil(t, acquired)
	job, err := f.db.GetProvisionerJobByID(ctx, jobID)
	require.NoError(t, err)
	require.True(t, job.CompletedAt.Valid, "the job is completed")
	require.Equal(t, jobError, job.Error.String)
	logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: jobID, CreatedAfter: 0})
	require.NoError(t, err)
	require.Empty(t, logs)
}

func requireOutputs(t *testing.T, want, got []*sdkproto.FoundationOutput) {
	t.Helper()

	require.Len(t, got, len(want))
	for i := range want {
		require.True(t, protobuf.Equal(want[i], got[i]), "output %d: got %v", i, got[i])
	}
}

// requireLoggedError requires that the server's log holds an entry with the
// message at the level, whose error contains text.
func requireLoggedError(t *testing.T, sink *recordingSlogSink, level slog.Level, message, text string) {
	t.Helper()

	for _, entry := range sink.Entries() {
		if entry.Message != message {
			continue
		}
		require.Equal(t, level, entry.Level)
		require.Contains(t, fmt.Sprint(slogFieldsByName(entry.Fields)["error"]), text)
		return
	}
	require.Failf(t, "no log entry", "message %q", message)
}

// foundationsOfOtherOrganization is a store that returns every foundation
// as one of the organization.
type foundationsOfOtherOrganization struct {
	database.Store
	organizationID uuid.UUID
}

func (s foundationsOfOtherOrganization) GetFoundationByID(ctx context.Context, id uuid.UUID) (database.Foundation, error) {
	foundation, err := s.Store.GetFoundationByID(ctx, id)
	foundation.OrganizationID = s.organizationID
	return foundation, err
}

// outputsReadFails is a store whose read of a build's outputs fails.
type outputsReadFails struct {
	database.Store
	err error
}

func (s outputsReadFails) GetFoundationBuildOutputsByID(context.Context, uuid.UUID) (database.GetFoundationBuildOutputsByIDRow, error) {
	return database.GetFoundationBuildOutputsByIDRow{}, s.err
}

// pinsReadFails is a store whose read of a build's pins fails.
type pinsReadFails struct {
	database.Store
	err error
}

func (s pinsReadFails) GetWorkspaceBuildFoundationBuildsByWorkspaceBuildIDs(context.Context, []uuid.UUID) ([]database.WorkspaceBuildFoundationBuild, error) {
	return nil, s.err
}

// foundationReadFails is a store whose read of a foundation fails.
type foundationReadFails struct {
	database.Store
	err error
}

func (s foundationReadFails) GetFoundationByID(context.Context, uuid.UUID) (database.Foundation, error) {
	return database.Foundation{}, s.err
}

// foundationBuildReadFails is a store whose read of a foundation build fails.
type foundationBuildReadFails struct {
	database.Store
	err error
}

func (s foundationBuildReadFails) GetFoundationBuildByID(context.Context, uuid.UUID) (database.FoundationBuild, error) {
	return database.FoundationBuild{}, s.err
}

// jobLogsWriteFails is a store whose write of a job's logs fails.
type jobLogsWriteFails struct {
	database.Store
	err error
}

func (s jobLogsWriteFails) InsertProvisionerJobLogs(context.Context, database.InsertProvisionerJobLogsParams) ([]database.ProvisionerJobLog, error) {
	return nil, s.err
}

// TestAcquireJob_WorkspaceBuildFoundation covers what the job of a
// workspace build carries of a foundation when a daemon picks it up, and
// the line that its log gets.
func TestAcquireJob_WorkspaceBuildFoundation(t *testing.T) {
	t.Parallel()

	outputs := []*sdkproto.FoundationOutput{
		{Name: "region", Type: []byte(`"string"`), Value: []byte(`"us-east-1"`)},
		{Name: "token", Type: []byte(`"string"`), Sensitive: true, Value: []byte(`"the token"`)},
	}
	encoded, err := foundations.EncodeOutputs(outputs)
	require.NoError(t, err)
	usingOutputs := func(foundation database.Foundation, build database.FoundationBuild) string {
		return fmt.Sprintf("Foundation %q: using the outputs of build %d.", foundation.Name, build.BuildNumber)
	}

	t.Run("Pin", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		applied := f.applied(t, foundationStateFile("a", 1), encoded)
		build := f.pinnedStart(ctx, t, applied)
		published := jobLogNotifications(t, f.ps, build.JobID)

		job := f.pickUp(ctx, t)
		require.Equal(t, f.foundation.ID.String(), job.GetMetadata().GetFoundationId())
		require.Equal(t, f.foundation.Name, job.GetMetadata().GetFoundationName())
		requireOutputs(t, outputs, job.GetFoundationOutputs())
		f.requireFoundationLine(ctx, t, build.JobID, published, usingOutputs(f.foundation, applied))
	})

	t.Run("PinOfBuildWithNoOutputs", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		applied := f.applied(t, foundationStateFile("a", 1), nil)
		build := f.pinnedStart(ctx, t, applied)
		published := jobLogNotifications(t, f.ps, build.JobID)

		job := f.pickUp(ctx, t)
		require.Equal(t, f.foundation.ID.String(), job.GetMetadata().GetFoundationId())
		require.Equal(t, f.foundation.Name, job.GetMetadata().GetFoundationName())
		require.Empty(t, job.GetFoundationOutputs())
		f.requireFoundationLine(ctx, t, build.JobID, published,
			fmt.Sprintf("Foundation %q: build %d stores no outputs.", f.foundation.Name, applied.BuildNumber))
	})

	// A start that pins no build gets no outputs, also when the foundation
	// has an Apply whose outputs a Destroy withdrew.
	t.Run("NoPinAttached", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		f.applied(t, nil, encoded)
		f.destroyed(t)
		f.setTemplateFoundation(ctx, t, uuid.NullUUID{}, nullID(f.foundation.ID))
		build := f.workspaceBuild(t, f.workspace(t), 1, database.WorkspaceTransitionStart, database.ProvisionerJob{})
		published := jobLogNotifications(t, f.ps, build.JobID)

		job := f.pickUp(ctx, t)
		require.Equal(t, f.foundation.ID.String(), job.GetMetadata().GetFoundationId())
		require.Equal(t, f.foundation.Name, job.GetMetadata().GetFoundationName())
		require.Empty(t, job.GetFoundationOutputs())
		f.requireFoundationLine(ctx, t, build.JobID, published,
			fmt.Sprintf("Foundation %q: this build gets no outputs.", f.foundation.Name))
	})

	t.Run("NoPinNotAttached", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		build := f.workspaceBuild(t, f.workspace(t), 1, database.WorkspaceTransitionStart, database.ProvisionerJob{})

		job := f.pickUp(ctx, t)
		require.Empty(t, job.GetMetadata().GetFoundationId())
		require.Empty(t, job.GetMetadata().GetFoundationName())
		require.Empty(t, job.GetFoundationOutputs())
		logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: build.JobID, CreatedAfter: 0})
		require.NoError(t, err)
		require.Empty(t, logs)
	})

	// The pin decides, not the template.
	t.Run("StopAfterDetach", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		applied := f.applied(t, foundationStateFile("a", 1), encoded)
		f.setTemplateFoundation(ctx, t, uuid.NullUUID{}, nullID(f.foundation.ID))
		workspace := f.workspace(t)
		at := sql.NullTime{Time: dbtime.Now().Add(-time.Minute), Valid: true}
		start := f.workspaceBuild(t, workspace, 1, database.WorkspaceTransitionStart, database.ProvisionerJob{StartedAt: at, CompletedAt: at})
		dbgen.WorkspaceBuildFoundationBuild(t, f.db, start.ID, applied)
		stop := f.workspaceBuild(t, workspace, 2, database.WorkspaceTransitionStop, database.ProvisionerJob{})
		dbgen.WorkspaceBuildFoundationBuild(t, f.db, stop.ID, applied)
		f.setTemplateFoundation(ctx, t, nullID(f.foundation.ID), uuid.NullUUID{})
		published := jobLogNotifications(t, f.ps, stop.JobID)

		job := f.pickUp(ctx, t)
		require.Equal(t, stop.ID.String(), job.GetWorkspaceBuildId())
		require.Equal(t, f.foundation.ID.String(), job.GetMetadata().GetFoundationId())
		require.Equal(t, f.foundation.Name, job.GetMetadata().GetFoundationName())
		requireOutputs(t, outputs, job.GetFoundationOutputs())
		f.requireFoundationLine(ctx, t, stop.JobID, published, usingOutputs(f.foundation, applied))
	})

	t.Run("PinOfDeletedFoundation", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		applied := f.applied(t, foundationStateFile("a", 1), encoded)
		build := f.pinnedStart(ctx, t, applied)
		f.setTemplateFoundation(ctx, t, nullID(f.foundation.ID), uuid.NullUUID{})
		require.NoError(t, f.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			ID:        f.foundation.ID,
			UpdatedAt: dbtime.Now(),
		}))
		published := jobLogNotifications(t, f.ps, build.JobID)

		job := f.pickUp(ctx, t)
		require.Equal(t, f.foundation.ID.String(), job.GetMetadata().GetFoundationId())
		require.Equal(t, f.foundation.Name, job.GetMetadata().GetFoundationName())
		requireOutputs(t, outputs, job.GetFoundationOutputs())
		f.requireFoundationLine(ctx, t, build.JobID, published, usingOutputs(f.foundation, applied))
	})

	// A daemon below the version that added foundations is sent no outputs,
	// and the foundation build and its outputs are not read. The store fails
	// both reads.
	t.Run("DaemonWithoutFoundations", func(t *testing.T) {
		t.Parallel()
		notRead := xerrors.New("not read for this daemon")
		f := newPickUpFixture(t, &overrides{
			apiVersion: "1.20",
			wrapStore: func(store database.Store) database.Store {
				return foundationBuildReadFails{Store: outputsReadFails{Store: store, err: notRead}, err: notRead}
			},
		})
		ctx := testutil.Context(t, testutil.WaitShort)

		applied := f.applied(t, foundationStateFile("a", 1), encoded)
		build := f.pinnedStart(ctx, t, applied)
		published := jobLogNotifications(t, f.ps, build.JobID)

		job := f.pickUp(ctx, t)
		require.Equal(t, f.foundation.ID.String(), job.GetMetadata().GetFoundationId())
		require.Equal(t, f.foundation.Name, job.GetMetadata().GetFoundationName())
		require.Empty(t, job.GetFoundationOutputs())
		f.requireFoundationLine(ctx, t, build.JobID, published,
			fmt.Sprintf("Foundation %q: the provisioner daemon does not support foundations. This build gets no outputs.", f.foundation.Name))
	})

	// A pin of a foundation of another organization ends the job, for a
	// daemon of any version.
	for name, apiVersion := range map[string]string{
		"PinOfOtherOrganization":                         "",
		"PinOfOtherOrganizationDaemonWithoutFoundations": "1.20",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			logSink := &recordingSlogSink{}
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
			f := newPickUpFixture(t, &overrides{
				apiVersion:         apiVersion,
				provisionerdLogger: &logger,
				wrapStore: func(store database.Store) database.Store {
					return foundationsOfOtherOrganization{Store: store, organizationID: uuid.New()}
				},
			})
			ctx := testutil.Context(t, testutil.WaitShort)

			build := f.pinnedStart(ctx, t, f.applied(t, foundationStateFile("a", 1), encoded))

			f.requireRefused(ctx, t, build.JobID, "the workspace build pins a build of a foundation of another organization")
			requireLoggedError(t, logSink, slog.LevelError, "read the foundation of a workspace build", "of organization")
		})
	}

	// The job's error names the read. The store's error goes to the log.
	t.Run("OutputsReadFails", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		f := newPickUpFixture(t, &overrides{
			provisionerdLogger: &logger,
			wrapStore: func(store database.Store) database.Store {
				return outputsReadFails{Store: store, err: xerrors.New("the outputs cannot be read")}
			},
		})
		ctx := testutil.Context(t, testutil.WaitShort)

		build := f.pinnedStart(ctx, t, f.applied(t, foundationStateFile("a", 1), encoded))

		f.requireRefused(ctx, t, build.JobID, "get the outputs of the foundation build that the workspace build pins")
		requireLoggedError(t, logSink, slog.LevelError, "read the foundation of a workspace build", "the outputs cannot be read")
	})

	// Each other read that fails ends the job with its own text.
	readErr := xerrors.New("the row cannot be read")
	for _, tc := range []struct {
		name     string
		wrap     func(database.Store) database.Store
		pinned   bool
		jobError string
	}{
		{
			name:     "PinsReadFails",
			wrap:     func(store database.Store) database.Store { return pinsReadFails{Store: store, err: readErr} },
			pinned:   true,
			jobError: "get the foundation builds that the workspace build pins",
		},
		{
			name:     "FoundationReadFails",
			wrap:     func(store database.Store) database.Store { return foundationReadFails{Store: store, err: readErr} },
			pinned:   true,
			jobError: "get the foundation of the workspace build",
		},
		{
			name:     "FoundationReadFailsWithNoPin",
			wrap:     func(store database.Store) database.Store { return foundationReadFails{Store: store, err: readErr} },
			jobError: "get the foundation of the workspace build",
		},
		{
			name:     "FoundationBuildReadFails",
			wrap:     func(store database.Store) database.Store { return foundationBuildReadFails{Store: store, err: readErr} },
			pinned:   true,
			jobError: "get the foundation build that the workspace build pins",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logSink := &recordingSlogSink{}
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
			f := newPickUpFixture(t, &overrides{provisionerdLogger: &logger, wrapStore: tc.wrap})
			ctx := testutil.Context(t, testutil.WaitShort)

			var build database.WorkspaceBuild
			if tc.pinned {
				build = f.pinnedStart(ctx, t, f.applied(t, foundationStateFile("a", 1), encoded))
			} else {
				f.setTemplateFoundation(ctx, t, uuid.NullUUID{}, nullID(f.foundation.ID))
				build = f.workspaceBuild(t, f.workspace(t), 1, database.WorkspaceTransitionStart, database.ProvisionerJob{})
			}

			f.requireRefused(ctx, t, build.JobID, tc.jobError)
			requireLoggedError(t, logSink, slog.LevelError, "read the foundation of a workspace build", "the row cannot be read")
		})
	}

	// A line that cannot be written is logged, and the job is handed over.
	t.Run("LineWriteFails", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		f := newPickUpFixture(t, &overrides{
			provisionerdLogger: &logger,
			wrapStore: func(store database.Store) database.Store {
				return jobLogsWriteFails{Store: store, err: xerrors.New("the log cannot be written")}
			},
		})
		ctx := testutil.Context(t, testutil.WaitShort)

		build := f.pinnedStart(ctx, t, f.applied(t, foundationStateFile("a", 1), encoded))

		job := f.pickUp(ctx, t)
		require.Equal(t, build.ID.String(), job.GetWorkspaceBuildId())
		requireOutputs(t, outputs, job.GetFoundationOutputs())
		requireLoggedError(t, logSink, slog.LevelWarn, "write the foundation line into the log of a job", "the log cannot be written")
	})

	// A refusal that comes after the read of the foundation leaves no line:
	// the job is larger than drpcsdk.MaxMessageSize by its files alone.
	t.Run("RefusedAfterTheRead", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		f.jobFile = dbgen.File(t, f.db, database.File{
			Hash:      uuid.NewString(),
			CreatedBy: f.user.ID,
			Data:      make([]byte, drpcsdk.MaxMessageSize),
		})
		build := f.pinnedStart(ctx, t, f.applied(t, foundationStateFile("a", 1), encoded))

		acquired, err := f.srv.AcquireJob(ctx, nil)
		require.ErrorContains(t, err, "payload was too big")
		require.Nil(t, acquired)
		logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: build.JobID, CreatedAfter: 0})
		require.NoError(t, err)
		require.Empty(t, logs)
	})

	// The line is written before the send. After a send that fails, the
	// log holds the line, and the job has the hand-over's error.
	t.Run("SendFails", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		applied := f.applied(t, foundationStateFile("a", 1), encoded)
		build := f.pinnedStart(ctx, t, applied)
		published := jobLogNotifications(t, f.ps, build.JobID)

		sendErr := xerrors.New("the connection broke")
		stream := sendFails{fakeStream: newFakeStream(ctx), err: sendErr}
		t.Cleanup(func() { _ = stream.Close() })
		require.ErrorIs(t, f.srv.AcquireJobWithCancel(stream), sendErr)

		stored, err := f.db.GetProvisionerJobByID(ctx, build.JobID)
		require.NoError(t, err)
		require.True(t, stored.CompletedAt.Valid)
		require.Equal(t, "connection to provisioner daemon broken", stored.Error.String)
		f.requireFoundationLine(ctx, t, build.JobID, published, usingOutputs(f.foundation, applied))
	})
}

// startAfterStart is a start of a workspace whose previous build, a start
// that succeeded, pins an Apply of the fixture's foundation, while the start
// pins a later Apply. The two builds have the same template version and no
// state.
type startAfterStart struct {
	start         database.WorkspaceBuild
	previousApply database.FoundationBuild
	startApply    database.FoundationBuild
}

// newStartAfterStart inserts the two builds. job is the start's job.
func (f pickUpFixture) newStartAfterStart(ctx context.Context, t *testing.T, job database.ProvisionerJob) startAfterStart {
	t.Helper()

	builds := startAfterStart{
		previousApply: f.applied(t, foundationStateFile("a", 1), nil),
		startApply:    f.applied(t, foundationStateFile("a", 2), nil),
	}
	f.setTemplateFoundation(ctx, t, uuid.NullUUID{}, nullID(f.foundation.ID))
	workspace := f.workspace(t)
	at := sql.NullTime{Time: dbtime.Now().Add(-time.Minute), Valid: true}
	previous := f.workspaceBuild(t, workspace, 1, database.WorkspaceTransitionStart, database.ProvisionerJob{StartedAt: at, CompletedAt: at})
	dbgen.WorkspaceBuildFoundationBuild(t, f.db, previous.ID, builds.previousApply)
	builds.start = f.workspaceBuild(t, workspace, 2, database.WorkspaceTransitionStart, job)
	dbgen.WorkspaceBuildFoundationBuild(t, f.db, builds.start.ID, builds.startApply)
	return builds
}

// runningJob is the job of a workspace build that the fixture's daemon
// picked up.
func (f pickUpFixture) runningJob() database.ProvisionerJob {
	return database.ProvisionerJob{
		StartedAt: sql.NullTime{Time: dbtime.Now(), Valid: true},
		WorkerID:  nullID(f.daemon.ID),
	}
}

// requirePinned requires that the workspace build pins the foundation build.
func (f pickUpFixture) requirePinned(ctx context.Context, t *testing.T, build database.WorkspaceBuild, foundationBuild database.FoundationBuild) {
	t.Helper()

	pins, err := f.db.GetWorkspaceBuildFoundationBuildsByWorkspaceBuildIDs(ctx, []uuid.UUID{build.ID})
	require.NoError(t, err)
	require.Len(t, pins, 1)
	require.Equal(t, foundationBuild.ID, pins[0].FoundationBuildID)
}

// TestWorkspaceBuildFoundationPinsSetBack covers the paths of the
// provisioner daemon's server that end the job of a start without success,
// and set the start's pins back to the previous build's.
func TestWorkspaceBuildFoundationPinsSetBack(t *testing.T) {
	t.Parallel()

	failedBuild := func(state []byte) *proto.FailedJob_WorkspaceBuild_ {
		return &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{State: state}}
	}

	// The failure has the type of a workspace build and no state, as a
	// failure at plan.
	t.Run("FailJobWithNoState", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)
		builds := f.newStartAfterStart(ctx, t, f.runningJob())

		_, err := f.srv.FailJob(ctx, &proto.FailedJob{JobId: builds.start.JobID.String(), Error: "plan failed", Type: failedBuild(nil)})
		require.NoError(t, err)
		f.requirePinned(ctx, t, builds.start, builds.previousApply)
	})

	t.Run("FailJobWithNoType", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)
		builds := f.newStartAfterStart(ctx, t, f.runningJob())

		_, err := f.srv.FailJob(ctx, &proto.FailedJob{JobId: builds.start.JobID.String(), Error: "the runner failed"})
		require.NoError(t, err)
		f.requirePinned(ctx, t, builds.start, builds.previousApply)
	})

	// A failure in apply returns another state, and keeps the start's pin.
	t.Run("FailJobWithOtherState", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)
		builds := f.newStartAfterStart(ctx, t, f.runningJob())

		_, err := f.srv.FailJob(ctx, &proto.FailedJob{JobId: builds.start.JobID.String(), Error: "apply failed", Type: failedBuild([]byte("the state of the apply"))})
		require.NoError(t, err)
		f.requirePinned(ctx, t, builds.start, builds.startApply)
	})

	t.Run("FailJobOfFirstBuild", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)
		applied := f.applied(t, foundationStateFile("a", 1), nil)
		f.setTemplateFoundation(ctx, t, uuid.NullUUID{}, nullID(f.foundation.ID))
		start := f.workspaceBuild(t, f.workspace(t), 1, database.WorkspaceTransitionStart, f.runningJob())
		dbgen.WorkspaceBuildFoundationBuild(t, f.db, start.ID, applied)

		_, err := f.srv.FailJob(ctx, &proto.FailedJob{JobId: start.JobID.String(), Error: "plan failed", Type: failedBuild(nil)})
		require.NoError(t, err)
		f.requirePinned(ctx, t, start, applied)
	})

	t.Run("RefusedAtPickUp", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, &overrides{
			wrapStore: func(store database.Store) database.Store {
				return outputsReadFails{Store: store, err: xerrors.New("the outputs cannot be read")}
			},
		})
		ctx := testutil.Context(t, testutil.WaitShort)
		builds := f.newStartAfterStart(ctx, t, database.ProvisionerJob{})

		f.requireRefused(ctx, t, builds.start.JobID, "get the outputs of the foundation build that the workspace build pins")
		f.requirePinned(ctx, t, builds.start, builds.previousApply)
	})

	t.Run("HandOverBreaks", func(t *testing.T) {
		t.Parallel()
		f := newPickUpFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)
		builds := f.newStartAfterStart(ctx, t, database.ProvisionerJob{})

		sendErr := xerrors.New("the connection broke")
		stream := sendFails{fakeStream: newFakeStream(ctx), err: sendErr}
		t.Cleanup(func() { _ = stream.Close() })
		require.ErrorIs(t, f.srv.AcquireJobWithCancel(stream), sendErr)
		f.requirePinned(ctx, t, builds.start, builds.previousApply)
	})

	// The job ended as failed or as canceled, and the pins were set back.
	// The daemon's result that arrives afterwards leaves them as they are.
	for name, end := range map[string]func(ctx context.Context, f pickUpFixture, jobID uuid.UUID) error{
		"ResultAfterJobEnded": func(ctx context.Context, f pickUpFixture, jobID uuid.UUID) error {
			now := dbtime.Now()
			return f.db.UpdateProvisionerJobWithCompleteWithStartedAtByID(ctx, database.UpdateProvisionerJobWithCompleteWithStartedAtByIDParams{
				ID:          jobID,
				UpdatedAt:   now,
				CompletedAt: sql.NullTime{Time: now, Valid: true},
				Error:       sql.NullString{String: "terminated by the reaper", Valid: true},
				ErrorCode:   sql.NullString{},
				StartedAt:   sql.NullTime{Time: now, Valid: true},
			})
		},
		"ResultAfterJobCanceled": func(ctx context.Context, f pickUpFixture, jobID uuid.UUID) error {
			now := sql.NullTime{Time: dbtime.Now(), Valid: true}
			return f.db.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
				ID:          jobID,
				CanceledAt:  now,
				CompletedAt: now,
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			logSink := &recordingSlogSink{}
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
			f := newPickUpFixture(t, &overrides{provisionerdLogger: &logger})
			ctx := testutil.Context(t, testutil.WaitShort)
			builds := f.newStartAfterStart(ctx, t, f.runningJob())
			require.NoError(t, end(ctx, f, builds.start.JobID))
			require.NoError(t, foundations.SetBackPins(ctx, f.db, builds.start.JobID))
			f.requirePinned(ctx, t, builds.start, builds.previousApply)

			_, err := f.srv.CompleteJob(ctx, &proto.CompletedJob{
				JobId: builds.start.JobID.String(),
				Type: &proto.CompletedJob_WorkspaceBuild_{WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
					State: []byte("the state of the apply"),
				}},
			})
			require.NoError(t, err)
			f.requirePinned(ctx, t, builds.start, builds.previousApply)
			requireLogged(t, logSink, slog.LevelWarn, "result of a workspace start whose job had ended leaves its foundation pins as they are", map[string]any{
				"job_id":             builds.start.JobID,
				"workspace_build_id": builds.start.ID,
			})
		})
	}

	// A result that the daemon sends again after its first was taken is
	// not logged.
	t.Run("ResultSentAgain", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		f := newPickUpFixture(t, &overrides{provisionerdLogger: &logger})
		ctx := testutil.Context(t, testutil.WaitShort)
		builds := f.newStartAfterStart(ctx, t, f.runningJob())

		result := &proto.CompletedJob{
			JobId: builds.start.JobID.String(),
			Type: &proto.CompletedJob_WorkspaceBuild_{WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
				State: []byte("the state of the apply"),
			}},
		}
		for range 2 {
			_, err := f.srv.CompleteJob(ctx, result)
			require.NoError(t, err)
		}
		f.requirePinned(ctx, t, builds.start, builds.startApply)
		requireLoggedEach(t, logSink, slog.LevelWarn, "result of a workspace start whose job had ended leaves its foundation pins as they are", nil)
	})
}
