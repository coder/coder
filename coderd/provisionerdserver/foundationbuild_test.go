package provisionerdserver_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"storj.io/drpc/drpcerr"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/notifications/notificationstest"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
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
	auditor    *audit.MockAuditor
	daemon     database.ProvisionerDaemon
	user       database.User
	files      []byte
	foundation database.Foundation
	version    database.FoundationVersion
	// notifications records what the server enqueues. It is nil when the
	// overrides name an enqueuer.
	notifications *notificationstest.FakeEnqueuer
}

func newFoundationFixture(t *testing.T, ov *overrides) foundationFixture {
	t.Helper()

	if ov == nil {
		ov = &overrides{}
	}
	ov.jobTypes = foundationJobTypes()
	ov.accessURL = &url.URL{Scheme: "https", Host: foundationAccessURLHost}
	auditor := audit.NewMock()
	ov.auditor = auditor
	var enqueuer *notificationstest.FakeEnqueuer
	if ov.notificationEnqueuer == nil {
		enqueuer = notificationstest.NewFakeEnqueuer()
		ov.notificationEnqueuer = enqueuer
	}
	srv, db, ps, daemon := setup(t, true, ov)
	f := foundationFixture{srv: srv, db: db, ps: ps, auditor: auditor, daemon: daemon, files: []byte("the version's files"), notifications: enqueuer}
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

// withRecipients makes the fixture's user, who initiates its builds, a
// member of the foundation's organization, and adds a template admin of the
// organization. It returns the two, who are the recipients of the
// notifications of the fixture's builds.
func (f foundationFixture) withRecipients(t *testing.T) []uuid.UUID {
	t.Helper()

	dbgen.OrganizationMember(t, f.db, database.OrganizationMember{UserID: f.user.ID, OrganizationID: f.foundation.OrganizationID})
	admin := dbgen.User(t, f.db, database.User{})
	dbgen.OrganizationMember(t, f.db, database.OrganizationMember{
		UserID:         admin.ID,
		OrganizationID: f.foundation.OrganizationID,
		Roles:          []string{codersdk.RoleOrganizationTemplateAdmin},
	})
	return []uuid.UUID{f.user.ID, admin.ID}
}

// requireBuildFailedNotified requires that the server enqueued one message
// of the template notifications.TemplateFoundationBuildFailed about the
// build for each recipient, with the given status, and nothing more.
func (f foundationFixture) requireBuildFailedNotified(t *testing.T, build database.FoundationBuild, status string, recipients []uuid.UUID) {
	t.Helper()

	sent := f.notifications.Sent()
	got := make([]uuid.UUID, 0, len(sent))
	for _, notification := range sent {
		got = append(got, notification.UserID)
		require.Equal(t, notifications.TemplateFoundationBuildFailed, notification.TemplateID)
		require.Equal(t, status, notification.Labels["status"])
		require.Equal(t, strconv.Itoa(int(build.BuildNumber)), notification.Labels["build_number"])
		require.Equal(t, f.foundation.Name, notification.Labels["foundation"])
		require.Equal(t, []uuid.UUID{f.foundation.ID, build.ID}, notification.Targets)
	}
	require.ElementsMatch(t, recipients, got)
}

// failingEnqueuer is an enqueuer whose every enqueue fails.
type failingEnqueuer struct{}

var errEnqueue = xerrors.New("the message cannot be enqueued")

func (failingEnqueuer) Enqueue(context.Context, uuid.UUID, uuid.UUID, map[string]string, string, ...uuid.UUID) ([]uuid.UUID, error) {
	return nil, errEnqueue
}

func (failingEnqueuer) EnqueueWithData(context.Context, uuid.UUID, uuid.UUID, map[string]string, map[string]any, string, ...uuid.UUID) ([]uuid.UUID, error) {
	return nil, errEnqueue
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

// logNotifications returns what is published about the job's logs, in the
// order it is published.
func (f foundationFixture) logNotifications(t *testing.T, jobID uuid.UUID) <-chan provisionersdk.ProvisionerJobLogsNotifyMessage {
	t.Helper()

	return jobLogNotifications(t, f.ps, jobID)
}

// foundationStateFile is a Terraform state file with no resources.
func foundationStateFile(lineage string, serial int) []byte {
	return []byte(fmt.Sprintf(`{"version": 4, "serial": %d, "lineage": %q, "resources": []}`, serial, lineage))
}

// applied inserts an Apply of the fixture's foundation that succeeded and
// holds the given state and outputs.
func (f foundationFixture) applied(t *testing.T, state, outputs []byte) database.FoundationBuild {
	t.Helper()

	return f.build(t, f.version, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: state,
		Outputs:          outputs,
	}, succeededFoundationJob())
}

// run inserts an Apply or a Destroy of the fixture's foundation with the
// given job, and the Plan that it runs. Both read the state of the given
// build.
func (f foundationFixture) run(t *testing.T, action database.FoundationBuildAction, input uuid.NullUUID, job database.ProvisionerJob) database.FoundationBuild {
	t.Helper()

	mode := database.FoundationPlanModeNormal
	if action == database.FoundationBuildActionDestroy {
		mode = database.FoundationPlanModeDestroy
	}
	plan := f.build(t, f.version, database.FoundationBuildTable{
		PlanMode:          database.NullFoundationPlanMode{FoundationPlanMode: mode, Valid: true},
		InputStateBuildID: input,
		PlanFile:          []byte("the plan file"),
	}, succeededFoundationJob())
	return f.build(t, f.version, database.FoundationBuildTable{
		Action:            action,
		PlanBuildID:       nullID(plan.ID),
		InputStateBuildID: input,
	}, job)
}

// forceCancel ends the build with a forced cancel, as a template admin of
// the foundation's organization.
func (f foundationFixture) forceCancel(ctx context.Context, t *testing.T, build database.FoundationBuild) {
	t.Helper()

	ctx = dbauthz.As(ctx, rbac.Subject{
		ID:     f.user.ID.String(),
		Roles:  rbac.RoleIdentifiers{rbac.RoleMember(), rbac.ScopedRoleOrgTemplateAdmin(f.foundation.OrganizationID)},
		Groups: []string{},
		Scope:  rbac.ScopeAll,
	})
	auth := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())
	err := foundations.WithLock(ctx, f.db, auth, f.foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
		_, err := locked.ForceCancel(ctx, build, dbtime.Now())
		return err
	})
	require.NoError(t, err)
}

// heartbeat sends an update for the build's job with no logs, as the
// fixture's daemon.
func (f foundationFixture) heartbeat(ctx context.Context, t *testing.T, build database.FoundationBuild) *proto.UpdateJobResponse {
	t.Helper()

	response, err := f.srv.UpdateJob(ctx, &proto.UpdateJobRequest{JobId: build.JobID.String()})
	require.NoError(t, err)
	return response
}

// storedRun is an Apply or a Destroy and its job as they are stored, and
// what the foundation reads with them.
type storedRun struct {
	build database.FoundationBuild
	job   database.ProvisionerJob
	state []byte
	logs  []database.ProvisionerJobLog
	// summary is the foundation's summary, and published the outputs that
	// the foundation publishes.
	summary   foundations.Summary
	published []foundations.Output
}

func (f foundationFixture) storedRun(ctx context.Context, t *testing.T, id uuid.UUID) storedRun {
	t.Helper()

	build, err := f.db.GetFoundationBuildByID(ctx, id)
	require.NoError(t, err)
	job, err := f.db.GetProvisionerJobByID(ctx, build.JobID)
	require.NoError(t, err)
	state, err := f.db.GetFoundationBuildProvisionerStateByID(ctx, id)
	require.NoError(t, err)
	logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: build.JobID, CreatedAfter: 0})
	require.NoError(t, err)
	summary, err := foundations.SummaryByID(ctx, f.db, f.foundation.ID)
	require.NoError(t, err)
	published, err := summary.PublishedOutputs(ctx, f.db)
	require.NoError(t, err)
	return storedRun{build: build, job: job, state: state.ProvisionerState, logs: logs, summary: summary, published: published}
}

// requireAudited requires that the build has the one audit entry there is.
func (f foundationFixture) requireAudited(t *testing.T, build database.FoundationBuild, action database.AuditAction, status int) {
	t.Helper()

	logs := f.auditor.AuditLogs()
	require.Len(t, logs, 1)
	require.Equal(t, action, logs[0].Action)
	require.Equal(t, database.ResourceTypeFoundationBuild, logs[0].ResourceType)
	require.Equal(t, build.ID, logs[0].ResourceID)
	require.Equal(t, build.JobID, logs[0].RequestID)
	require.Equal(t, f.user.ID, logs[0].UserID)
	require.Equal(t, f.foundation.OrganizationID, logs[0].OrganizationID)
	require.EqualValues(t, status, logs[0].StatusCode)
	require.JSONEq(t, fmt.Sprintf(`{"foundation_id": %q, "foundation_name": %q, "build_number": %d}`,
		f.foundation.ID, f.foundation.Name, build.BuildNumber), string(logs[0].AdditionalFields))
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
		logNotifications := f.logNotifications(t, plan.JobID)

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
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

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
		require.NoError(t, after.ReviewPlan(f.foundation, stored.build, stored.job, foundations.JobPayload{}, nil))
		// A Plan gets no audit entry.
		require.Empty(t, f.auditor.AuditLogs())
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

		logNotifications := f.logNotifications(t, plan.JobID)
		require.NoError(t, complete(ctx, f, plan, result))
		require.Equal(t, first, f.storedPlan(ctx, t, plan.ID))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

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
		logNotifications := f.logNotifications(t, plan.JobID)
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
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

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
		require.ErrorIs(t, foundationSummary.ReviewPlan(f.foundation, stored.build, stored.job, foundations.JobPayload{}, nil), foundations.ErrNotSucceededPlan)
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

		logNotifications := f.logNotifications(t, plan.JobID)
		_, err = f.srv.FailJob(ctx, failed)
		require.NoError(t, err)
		require.Equal(t, first, f.storedPlan(ctx, t, plan.ID))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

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

func TestCompleteJob_FoundationRun(t *testing.T) {
	t.Parallel()

	const (
		actionApply   = database.FoundationBuildActionApply
		actionDestroy = database.FoundationBuildActionDestroy
	)
	// earlierOutputs are the outputs of the Apply that ran before the build
	// of each test, and wantEarlier what the foundation publishes of them.
	earlierOutputs := []byte(`{"region": {"type": "string", "sensitive": false, "value": "eu"}}`)
	wantEarlier := []foundations.Output{{Name: "region", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"eu"`)}}
	outputs := []*sdkproto.FoundationOutput{
		{Name: "region", Type: []byte(`"string"`), Value: []byte(`"us"`)},
		{Name: "token", Type: []byte(`"string"`), Value: []byte(`"hunter2"`), Sensitive: true},
	}
	complete := func(ctx context.Context, f foundationFixture, build database.FoundationBuild, result *proto.CompletedJob_FoundationBuild) error {
		_, err := f.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: result},
		})
		return err
	}

	t.Run("Apply", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		logNotifications := f.logNotifications(t, apply.JobID)

		state := foundationStateFile("a", 2)
		started := dbtime.Now().Add(-time.Second)
		// An Apply stores no plan file, summary or diff in its result.
		err := complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{
			State:       state,
			Outputs:     outputs,
			PlanFile:    []byte("another plan file"),
			PlanSummary: &sdkproto.FoundationPlanSummary{},
			PlanDiff:    "a diff",
			Timings: []*sdkproto.Timing{{
				Start:    timestamppb.New(started),
				End:      timestamppb.New(started.Add(time.Second)),
				Action:   "create",
				Source:   "null",
				Resource: "null_resource.a",
				Stage:    "apply",
				State:    sdkproto.TimingState_COMPLETED,
			}},
		})
		require.NoError(t, err)
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, state, stored.state)
		require.Empty(t, stored.logs)
		require.Equal(t, codersdk.FoundationStatusApplied, stored.summary.Status())
		require.Equal(t, nullID(apply.ID), stored.summary.StateBuildID)
		require.Equal(t, nullID(apply.ID), stored.summary.AppliedBuildID)
		require.False(t, stored.summary.StateMayBeIncomplete())
		// The value of a sensitive output is left out.
		require.Equal(t, []foundations.Output{
			{Name: "region", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"us"`)},
			{Name: "token", Type: json.RawMessage(`"string"`), Sensitive: true},
		}, stored.published)

		require.False(t, stored.build.HasPlanFile)
		require.False(t, stored.build.PlanSummary.Valid)
		diff, err := f.db.GetFoundationBuildPlanDiffByID(ctx, apply.ID)
		require.NoError(t, err)
		require.False(t, diff.PlanDiff.Valid)
		timings, err := f.db.GetProvisionerJobTimingsByJobID(ctx, apply.JobID)
		require.NoError(t, err)
		require.Len(t, timings, 1)
		f.requireAudited(t, apply, database.AuditActionWrite, http.StatusOK)
	})

	// A Destroy stores its state and no outputs.
	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		destroy := f.run(t, actionDestroy, nullID(first.ID), runningFoundationJob())
		state := foundationStateFile("a", 2)
		require.NoError(t, complete(ctx, f, destroy, &proto.CompletedJob_FoundationBuild{State: state, Outputs: outputs}))

		stored := f.storedRun(ctx, t, destroy.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, state, stored.state)
		require.False(t, stored.build.HasOutputs)
		require.Equal(t, codersdk.FoundationStatusDestroyed, stored.summary.Status())
		require.Equal(t, nullID(destroy.ID), stored.summary.StateBuildID)
		require.Empty(t, stored.published)
		f.requireAudited(t, destroy, database.AuditActionDelete, http.StatusOK)
	})

	// The first Apply of a foundation read no state, and returns no
	// outputs.
	t.Run("FirstApply", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		apply := f.run(t, actionApply, uuid.NullUUID{}, runningFoundationJob())
		state := foundationStateFile("any", 0)
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{State: state}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, state, stored.state)
		require.False(t, stored.build.HasOutputs)
		require.Equal(t, nullID(apply.ID), stored.summary.AppliedBuildID)
		require.Empty(t, stored.published)
	})

	// A build that its provisioner completed and whose state is not saved
	// ends failed, and stores no outputs.
	for name, tc := range map[string]struct {
		state       []byte
		wantRefusal string
	}{
		"StateOfAnotherLineage": {
			state:       foundationStateFile("b", 2),
			wantRefusal: "The build's state was not saved: it has another lineage than the state that the build read.",
		},
		"NoState": {
			state:       nil,
			wantRefusal: "The build's state was not saved: it is not a Terraform state file, it is empty.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFoundationFixture(t, nil)
			ctx := testutil.Context(t, testutil.WaitShort)

			first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
			apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
			logNotifications := f.logNotifications(t, apply.JobID)
			require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{State: tc.state, Outputs: outputs}))

			stored := f.storedRun(ctx, t, apply.ID)
			require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
			require.Equal(t, tc.wantRefusal, stored.job.Error.String)
			require.False(t, stored.build.HasState)
			require.False(t, stored.build.HasOutputs)
			require.Equal(t, codersdk.FoundationStatusFailed, stored.summary.Status())
			require.Equal(t, nullID(first.ID), stored.summary.StateBuildID)
			require.Equal(t, nullID(first.ID), stored.summary.AppliedBuildID)
			require.True(t, stored.summary.StateMayBeIncomplete())
			require.Equal(t, wantEarlier, stored.published)

			// The refusal is a line of the build's log, and its followers
			// are told of it before the end of the logs.
			require.Len(t, stored.logs, 1)
			require.Equal(t, tc.wantRefusal, stored.logs[0].Output)
			require.Equal(t, database.LogLevelError, stored.logs[0].Level)
			require.Equal(t, "Storing the result", stored.logs[0].Stage)
			require.Equal(t, provisionersdk.ProvisionerJobLogsNotifyMessage{CreatedAfter: stored.logs[0].ID - 1},
				testutil.TryReceive(ctx, t, logNotifications))
			require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)
			f.requireAudited(t, apply, database.AuditActionWrite, http.StatusInternalServerError)
		})
	}

	// An Apply whose outputs are too large ends failed. Its state is saved.
	t.Run("OutputsTooLarge", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		state := foundationStateFile("a", 2)
		large := []*sdkproto.FoundationOutput{{
			Name:  "large",
			Type:  []byte(`"string"`),
			Value: []byte(`"` + strings.Repeat("v", foundations.MaxOutputsBytes) + `"`),
		}}
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{State: state, Outputs: large}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Regexp(t, `^The build's outputs were not stored: they are \d+ bytes, and at most 262144 are stored\.$`, stored.job.Error.String)
		require.Equal(t, state, stored.state)
		require.False(t, stored.build.HasOutputs)
		require.Equal(t, nullID(apply.ID), stored.summary.StateBuildID)
		require.Equal(t, nullID(first.ID), stored.summary.AppliedBuildID)
		require.Equal(t, wantEarlier, stored.published)
		require.Len(t, stored.logs, 1)
		require.Equal(t, stored.job.Error.String, stored.logs[0].Output)
	})

	// The name of an output and the texts of a timing hold NUL characters
	// and bytes that are not UTF-8. They are stored without them.
	t.Run("TextsWithNULCharacters", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		state := foundationStateFile("a", 2)
		started := dbtime.Now().Add(-time.Second)
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{
			State:   state,
			Outputs: []*sdkproto.FoundationOutput{{Name: "reg\x00ion\xff", Type: []byte(`"string"`), Value: []byte(`"us"`)}},
			Timings: []*sdkproto.Timing{{
				Start:    timestamppb.New(started),
				End:      timestamppb.New(started.Add(time.Second)),
				Action:   "cre\x00ate\xff",
				Source:   "nu\x00ll\xff",
				Resource: "null_resource.\x00a\xff",
				Stage:    "apply",
				State:    sdkproto.TimingState_COMPLETED,
			}},
		}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, state, stored.state)
		require.Empty(t, stored.logs)
		require.Equal(t, []foundations.Output{{Name: "region", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"us"`)}}, stored.published)
		timings, err := f.db.GetProvisionerJobTimingsByJobID(ctx, apply.JobID)
		require.NoError(t, err)
		require.Len(t, timings, 1)
		require.Equal(t, "create", timings[0].Action)
		require.Equal(t, "null", timings[0].Source)
		require.Equal(t, "null_resource.a", timings[0].Resource)
	})

	// A cancel was requested before the provisioner completed the Apply.
	t.Run("AfterACancelRequest", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		job := runningFoundationJob()
		job.CanceledAt = sql.NullTime{Time: dbtime.Now(), Valid: true}
		apply := f.run(t, actionApply, nullID(first.ID), job)
		state := foundationStateFile("a", 2)
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{State: state, Outputs: outputs}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusCanceled, stored.job.JobStatus)
		require.Equal(t, state, stored.state)
		require.False(t, stored.build.HasOutputs)
		require.Equal(t, codersdk.FoundationStatusFailed, stored.summary.Status())
		require.Equal(t, nullID(first.ID), stored.summary.AppliedBuildID)
		require.Equal(t, wantEarlier, stored.published)
		f.requireAudited(t, apply, database.AuditActionWrite, http.StatusInternalServerError)
	})

	// A result that arrives again is answered as the first was, and the
	// first stays as it is stored.
	t.Run("Twice", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		apply := f.run(t, actionApply, uuid.NullUUID{}, runningFoundationJob())
		result := &proto.CompletedJob_FoundationBuild{State: foundationStateFile("a", 1), Outputs: outputs}
		require.NoError(t, complete(ctx, f, apply, result))
		first := f.storedRun(ctx, t, apply.ID)

		logNotifications := f.logNotifications(t, apply.JobID)
		require.NoError(t, complete(ctx, f, apply, result))
		require.Equal(t, first, f.storedRun(ctx, t, apply.ID))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

		// Another result for the Apply, and a failure of it.
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{
			State:   foundationStateFile("a", 2),
			Outputs: []*sdkproto.FoundationOutput{{Name: "other", Type: []byte(`"string"`), Value: []byte(`"other"`)}},
		}))
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: apply.JobID.String(),
			Error: "terraform apply: exit status 1",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				State:           foundationStateFile("a", 3),
				TerraformKilled: true,
			}},
		})
		require.NoError(t, err)
		require.Equal(t, first, f.storedRun(ctx, t, apply.ID))
		require.Len(t, f.auditor.AuditLogs(), 1)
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

		apply := f.run(t, actionApply, uuid.NullUUID{}, runningFoundationJob())
		armed.Store(true)
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{State: foundationStateFile("a", 1), Outputs: outputs}))
		require.False(t, armed.Load())
		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, completedMeanwhile, stored.job.Error.String)
		require.False(t, stored.build.HasState)
		require.False(t, stored.build.HasOutputs)
		require.Empty(t, f.auditor.AuditLogs())
	})

	// The database refuses the store of the state once. The job is left as
	// it is, and the same result stores the state when it is sent again.
	t.Run("StoreIsRefused", func(t *testing.T) {
		t.Parallel()
		refused := xerrors.New("the store is refused")
		failures := &atomic.Int32{}
		failures.Store(1)
		f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
			return resultStoreFails{Store: store, failures: failures, err: refused}
		}})
		ctx := testutil.Context(t, testutil.WaitShort)

		apply := f.run(t, actionApply, uuid.NullUUID{}, runningFoundationJob())
		state := foundationStateFile("a", 1)
		result := &proto.CompletedJob_FoundationBuild{State: state, Outputs: outputs}
		err := complete(ctx, f, apply, result)
		require.ErrorContains(t, err, refused.Error())
		stored := f.storedRun(ctx, t, apply.ID)
		require.False(t, stored.job.CompletedAt.Valid)
		require.False(t, stored.build.HasState)
		require.Empty(t, f.auditor.AuditLogs())

		require.NoError(t, complete(ctx, f, apply, result))
		stored = f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusSucceeded, stored.job.JobStatus)
		require.Equal(t, state, stored.state)
		require.True(t, stored.build.HasOutputs)
	})
}

// resultStoreFails is a store whose store of the result of an Apply or a
// Destroy fails as often as failures says, in and out of a transaction.
type resultStoreFails struct {
	database.Store
	failures *atomic.Int32
	err      error
}

func (s resultStoreFails) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(resultStoreFails{Store: tx, failures: s.failures, err: s.err})
	}, opts)
}

func (s resultStoreFails) UpdateFoundationBuildStateAndOutputsByID(ctx context.Context, arg database.UpdateFoundationBuildStateAndOutputsByIDParams) (int64, error) {
	if s.failures.Add(-1) >= 0 {
		return 0, s.err
	}
	return s.Store.UpdateFoundationBuildStateAndOutputsByID(ctx, arg)
}

func TestFailJob_FoundationRun(t *testing.T) {
	t.Parallel()

	const actionApply = database.FoundationBuildActionApply
	earlierOutputs := []byte(`{"region": {"type": "string", "sensitive": false, "value": "eu"}}`)
	wantEarlier := []foundations.Output{{Name: "region", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"eu"`)}}
	const jobError = "terraform apply: exit status 1"
	fail := func(ctx context.Context, f foundationFixture, build database.FoundationBuild, errorCode string, result *proto.FailedJob_FoundationBuild) error {
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     build.JobID.String(),
			Error:     jobError,
			ErrorCode: errorCode,
			Type:      &proto.FailedJob_FoundationBuild_{FoundationBuild: result},
		})
		return err
	}

	// The state of an Apply that failed is saved. The foundation publishes
	// the outputs of the Apply before it.
	t.Run("WithState", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		logNotifications := f.logNotifications(t, apply.JobID)
		state := foundationStateFile("a", 2)
		require.NoError(t, fail(ctx, f, apply, "SOME_CODE", &proto.FailedJob_FoundationBuild{State: state}))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, jobError, stored.job.Error.String)
		require.Equal(t, "SOME_CODE", stored.job.ErrorCode.String)
		require.Equal(t, state, stored.state)
		require.False(t, stored.build.HasOutputs)
		require.Equal(t, codersdk.FoundationStatusFailed, stored.summary.Status())
		require.Equal(t, nullID(apply.ID), stored.summary.StateBuildID)
		require.Equal(t, nullID(first.ID), stored.summary.AppliedBuildID)
		require.False(t, stored.summary.StateMayBeIncomplete())
		require.Equal(t, wantEarlier, stored.published)
		f.requireAudited(t, apply, database.AuditActionWrite, http.StatusInternalServerError)
	})

	// The apply step did not start.
	t.Run("WithNoState", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		require.NoError(t, fail(ctx, f, apply, "", &proto.FailedJob_FoundationBuild{}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, jobError, stored.job.Error.String)
		require.False(t, stored.build.HasState)
		require.Empty(t, stored.logs)
		require.Equal(t, nullID(first.ID), stored.summary.StateBuildID)
		require.True(t, stored.summary.StateMayBeIncomplete())
	})

	// The error and its code hold NUL characters and bytes that are not
	// UTF-8. They are stored without them, with the state.
	t.Run("TextsWithNULCharacters", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		state := foundationStateFile("a", 2)
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     apply.JobID.String(),
			Error:     "terraform apply:\x00 exit status 1\xff",
			ErrorCode: "SOME\x00_CODE\xff",
			Type:      &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{State: state}},
		})
		require.NoError(t, err)

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "terraform apply: exit status 1", stored.job.Error.String)
		require.Equal(t, "SOME_CODE", stored.job.ErrorCode.String)
		require.Equal(t, state, stored.state)
	})

	t.Run("TerraformKilled", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		state := foundationStateFile("a", 2)
		require.NoError(t, fail(ctx, f, apply, "SOME_CODE", &proto.FailedJob_FoundationBuild{State: state, TerraformKilled: true}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, string(codersdk.TerraformKilled), stored.job.ErrorCode.String)
		require.Equal(t, state, stored.state)
		require.True(t, stored.summary.StateMayBeIncomplete())
	})

	// A result that arrives again is answered as the first was, and the
	// first stays as it is stored.
	t.Run("Twice", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		result := &proto.FailedJob_FoundationBuild{State: foundationStateFile("a", 2), TerraformKilled: true}
		require.NoError(t, fail(ctx, f, apply, "", result))
		stored := f.storedRun(ctx, t, apply.ID)

		logNotifications := f.logNotifications(t, apply.JobID)
		require.NoError(t, fail(ctx, f, apply, "", result))
		require.Equal(t, stored, f.storedRun(ctx, t, apply.ID))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

		// Another failure of the Apply that reports no kill, a failure with
		// no type, and a result that completes it.
		require.NoError(t, fail(ctx, f, apply, "", &proto.FailedJob_FoundationBuild{State: foundationStateFile("a", 3)}))
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{JobId: apply.JobID.String(), Error: "another error"})
		require.NoError(t, err)
		_, err = f.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: apply.JobID.String(),
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State:   foundationStateFile("a", 4),
				Outputs: []*sdkproto.FoundationOutput{{Name: "other", Type: []byte(`"string"`), Value: []byte(`"other"`)}},
			}},
		})
		require.NoError(t, err)
		require.Equal(t, stored, f.storedRun(ctx, t, apply.ID))
		require.Len(t, f.auditor.AuditLogs(), 1)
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

		apply := f.run(t, actionApply, uuid.NullUUID{}, runningFoundationJob())
		armed.Store(true)
		require.NoError(t, fail(ctx, f, apply, "", &proto.FailedJob_FoundationBuild{State: foundationStateFile("a", 1), TerraformKilled: true}))
		require.False(t, armed.Load())
		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, completedMeanwhile, stored.job.Error.String)
		require.False(t, stored.job.ErrorCode.Valid)
		require.False(t, stored.build.HasState)
		require.Empty(t, f.auditor.AuditLogs())
	})

	// A failure that has no type holds no result of the build. The Apply
	// ends failed and gets its audit entry.
	t.Run("WithNoType", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{JobId: apply.JobID.String(), Error: jobError, ErrorCode: "SOME_CODE"})
		require.NoError(t, err)

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, jobError, stored.job.Error.String)
		require.Equal(t, "SOME_CODE", stored.job.ErrorCode.String)
		require.False(t, stored.build.HasState)
		require.Equal(t, codersdk.FoundationStatusFailed, stored.summary.Status())
		require.True(t, stored.summary.StateMayBeIncomplete())
		f.requireAudited(t, apply, database.AuditActionWrite, http.StatusInternalServerError)
	})

	// Whether Terraform was killed is read from the result of a foundation
	// build, and not from an error code.
	t.Run("ErrorCodeOfAKill", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		state := foundationStateFile("a", 2)
		require.NoError(t, fail(ctx, f, apply, string(codersdk.TerraformKilled), &proto.FailedJob_FoundationBuild{State: state}))
		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.False(t, stored.job.ErrorCode.Valid)
		require.False(t, stored.summary.StateMayBeIncomplete())

		// A failure that is not the result of a foundation build.
		second := f.run(t, actionApply, nullID(apply.ID), runningFoundationJob())
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     second.JobID.String(),
			Error:     jobError,
			ErrorCode: string(codersdk.TerraformKilled),
		})
		require.NoError(t, err)
		stored = f.storedRun(ctx, t, second.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.False(t, stored.job.ErrorCode.Valid)

		// The code is compared as the job stores it, with no NUL character.
		withNUL := string(codersdk.TerraformKilled) + "\x00"
		third := f.run(t, actionApply, nullID(apply.ID), runningFoundationJob())
		require.NoError(t, fail(ctx, f, third, withNUL, &proto.FailedJob_FoundationBuild{}))
		require.False(t, f.storedRun(ctx, t, third.ID).job.ErrorCode.Valid)
		fourth := f.run(t, actionApply, nullID(apply.ID), runningFoundationJob())
		_, err = f.srv.FailJob(ctx, &proto.FailedJob{
			JobId:     fourth.JobID.String(),
			Error:     jobError,
			ErrorCode: withNUL,
		})
		require.NoError(t, err)
		require.False(t, f.storedRun(ctx, t, fourth.ID).job.ErrorCode.Valid)
	})

	// The job keeps the error of its provisioner, and the refusal of the
	// state is a line of the build's log.
	t.Run("StateOfAnotherLineage", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		require.NoError(t, fail(ctx, f, apply, "", &proto.FailedJob_FoundationBuild{State: foundationStateFile("b", 2)}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, jobError, stored.job.Error.String)
		require.False(t, stored.build.HasState)
		require.Equal(t, nullID(first.ID), stored.summary.StateBuildID)
		require.Len(t, stored.logs, 1)
		require.Equal(t, "The build's state was not saved: it has another lineage than the state that the build read.", stored.logs[0].Output)
	})
}

// requireLogged requires that the server's log holds one entry with the
// message, at the level, whose fields are those of want.
func requireLogged(t *testing.T, sink *recordingSlogSink, level slog.Level, message string, want map[string]any) {
	t.Helper()
	requireLoggedEach(t, sink, level, message, []map[string]any{want})
}

// requireLoggedEach requires that the server's log holds one entry with the
// message for each of want, in that order, at the level and with those
// fields.
func requireLoggedEach(t *testing.T, sink *recordingSlogSink, level slog.Level, message string, want []map[string]any) {
	t.Helper()

	var got []map[string]any
	for _, entry := range sink.Entries() {
		if entry.Message != message {
			continue
		}
		require.Equal(t, level, entry.Level)
		got = append(got, slogFieldsByName(entry.Fields))
	}
	require.Equal(t, want, got, "entries with the message %q", message)
}

// TestFoundationBuild_ForceCanceled covers a build that a forced cancel
// ended while a provisioner daemon held its job: what the daemon's next
// update is answered, and what is stored of the result that it returns
// afterwards.
func TestFoundationBuild_ForceCanceled(t *testing.T) {
	t.Parallel()

	const actionApply = database.FoundationBuildActionApply
	const killed = string(codersdk.TerraformKilled)
	earlierOutputs := []byte(`{"region": {"type": "string", "sensitive": false, "value": "eu"}}`)
	wantEarlier := []foundations.Output{{Name: "region", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"eu"`)}}
	fail := func(ctx context.Context, f foundationFixture, build database.FoundationBuild, result *proto.FailedJob_FoundationBuild) error {
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "terraform apply: signal: killed",
			Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: result},
		})
		return err
	}
	complete := func(ctx context.Context, f foundationFixture, build database.FoundationBuild, result *proto.CompletedJob_FoundationBuild) error {
		_, err := f.srv.CompleteJob(ctx, &proto.CompletedJob{
			JobId: build.JobID.String(),
			Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: result},
		})
		return err
	}
	// canceledApply inserts an Apply that read the state of an earlier
	// Apply, and ends it with a forced cancel while the fixture's daemon
	// holds it.
	canceledApply := func(ctx context.Context, t *testing.T, f foundationFixture) (first, apply database.FoundationBuild) {
		first = f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply = f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		f.forceCancel(ctx, t, apply)
		return first, apply
	}

	// The daemon is told to stop once the job is canceled and completed.
	t.Run("Stop", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		response := f.heartbeat(ctx, t, apply)
		require.False(t, response.Canceled)
		require.False(t, response.Stop)

		// A cancel request leaves the build to its daemon.
		require.NoError(t, f.db.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
			ID:          apply.JobID,
			CanceledAt:  sql.NullTime{Time: dbtime.Now(), Valid: true},
			CompletedAt: sql.NullTime{},
		}))
		response = f.heartbeat(ctx, t, apply)
		require.True(t, response.Canceled)
		require.False(t, response.Stop)

		f.forceCancel(ctx, t, apply)
		response = f.heartbeat(ctx, t, apply)
		require.True(t, response.Canceled)
		require.True(t, response.Stop)

		// A job that ended with no cancel, as one that the reaper ended.
		ended := runningFoundationJob()
		ended.CompletedAt = sql.NullTime{Time: dbtime.Now(), Valid: true}
		ended.Error = sql.NullString{String: "the job went quiet", Valid: true}
		plan := f.build(t, f.version, database.FoundationBuildTable{}, ended)
		response = f.heartbeat(ctx, t, plan)
		require.False(t, response.Canceled)
		require.False(t, response.Stop)

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusCanceled, stored.job.JobStatus)
		require.Equal(t, killed, stored.job.ErrorCode.String)
		require.Nil(t, stored.summary.InProgress)
		require.Equal(t, codersdk.FoundationStatusFailed, stored.summary.Status())
		require.True(t, stored.summary.StateMayBeIncomplete())
		require.Equal(t, nullID(first.ID), stored.summary.StateBuildID)
		require.Equal(t, wantEarlier, stored.published)
	})

	// The daemon killed Terraform and returns the state it was left with.
	t.Run("LateFailure", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		_, apply := canceledApply(ctx, t, f)
		canceled := f.storedRun(ctx, t, apply.ID)

		// A failure with no type does not say whether Terraform was killed.
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{JobId: apply.JobID.String(), Error: "an error"})
		require.NoError(t, err)
		require.Equal(t, canceled, f.storedRun(ctx, t, apply.ID))

		logNotifications := f.logNotifications(t, apply.JobID)
		state := foundationStateFile("a", 2)
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: state, TerraformKilled: true}))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, state, stored.state)
		require.Equal(t, canceled.job, stored.job)
		require.Equal(t, database.ProvisionerJobStatusCanceled, stored.job.JobStatus)
		require.Equal(t, killed, stored.job.ErrorCode.String)
		require.Empty(t, stored.logs)
		require.Equal(t, nullID(apply.ID), stored.summary.StateBuildID)
		require.Equal(t, codersdk.FoundationStatusFailed, stored.summary.Status())
		require.True(t, stored.summary.StateMayBeIncomplete())
		require.Empty(t, f.auditor.AuditLogs())
	})

	// Terraform had failed by itself when the daemon was told to stop.
	t.Run("LateFailureWithNoKill", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		_, apply := canceledApply(ctx, t, f)
		state := foundationStateFile("a", 2)
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: state}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, state, stored.state)
		require.Equal(t, database.ProvisionerJobStatusCanceled, stored.job.JobStatus)
		require.False(t, stored.job.ErrorCode.Valid)
		require.False(t, stored.job.Error.Valid)
		require.False(t, stored.summary.StateMayBeIncomplete())
	})

	// Terraform had finished when the daemon was told to stop.
	t.Run("LateCompletion", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		f := newFoundationFixture(t, &overrides{provisionerdLogger: &logger})
		ctx := testutil.Context(t, testutil.WaitShort)

		first, apply := canceledApply(ctx, t, f)
		canceled := f.storedRun(ctx, t, apply.ID)
		state := foundationStateFile("a", 2)
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{
			State:   state,
			Outputs: []*sdkproto.FoundationOutput{{Name: "region", Type: []byte(`"string"`), Value: []byte(`"us"`)}},
		}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, state, stored.state)
		require.False(t, stored.job.ErrorCode.Valid)
		canceled.job.ErrorCode = sql.NullString{}
		require.Equal(t, canceled.job, stored.job)
		require.False(t, stored.build.HasOutputs)
		require.Equal(t, nullID(first.ID), stored.summary.AppliedBuildID)
		require.Equal(t, wantEarlier, stored.published)
		require.Equal(t, nullID(apply.ID), stored.summary.StateBuildID)
		require.Equal(t, codersdk.FoundationStatusFailed, stored.summary.Status())
		require.False(t, stored.summary.StateMayBeIncomplete())
		require.Empty(t, f.auditor.AuditLogs())

		// Nothing is stored of a further result. The server's log says once
		// that a result was dropped.
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: foundationStateFile("a", 3), TerraformKilled: true}))
		require.Equal(t, stored, f.storedRun(ctx, t, apply.ID))
		requireLogged(t, logSink, slog.LevelInfo, "result for a completed foundation build is dropped",
			map[string]any{"job_id": apply.JobID, "foundation_build_id": apply.ID})
		// No state was refused.
		requireLoggedEach(t, logSink, slog.LevelWarn, "late state of a foundation build is refused", nil)
	})

	// The store of the late state changes no row.
	t.Run("LateStateThatIsNotStored", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		failures := &atomic.Int32{}
		f := newFoundationFixture(t, &overrides{provisionerdLogger: &logger, wrapStore: func(store database.Store) database.Store {
			return resultStoreFails{Store: store, failures: failures, err: nil}
		}})
		ctx := testutil.Context(t, testutil.WaitShort)

		_, apply := canceledApply(ctx, t, f)
		failures.Store(1)
		err := fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: foundationStateFile("a", 2), TerraformKilled: true})
		require.ErrorContains(t, err, "0 rows changed")
		require.Empty(t, f.storedRun(ctx, t, apply.ID).state)
		requireLogged(t, logSink, slog.LevelError, "late result of a foundation build was not stored",
			map[string]any{"job_id": apply.JobID, "foundation_build_id": apply.ID, "rows": int64(0)})
	})

	// The daemon picks up a new Apply after the forced cancel, and then
	// returns the result of the canceled one.
	t.Run("LateCompletionAfterALaterApplyWasPickedUp", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first, apply := canceledApply(ctx, t, f)
		later := f.run(t, actionApply, nullID(first.ID), database.ProvisionerJob{})
		job, err := f.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, later.ID.String(), job.GetFoundationBuild().GetFoundationBuildId())

		state := foundationStateFile("a", 2)
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{State: state}))
		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, state, stored.state)
		require.Equal(t, killed, stored.job.ErrorCode.String)
		require.Equal(t, later.ID, stored.summary.InProgress.ID)
	})

	// The daemon's key is deleted while it holds the Apply. Its session
	// ends once the result of the canceled Apply is in.
	t.Run("SessionEndsAfterTheLateResult", func(t *testing.T) {
		t.Parallel()
		keyID := uuid.New()
		sessionCanceled := make(chan struct{})
		f := newFoundationFixture(t, &overrides{
			keyID:         keyID,
			sessionCancel: sync.OnceFunc(func() { close(sessionCanceled) }),
		})
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		apply := f.run(t, actionApply, nullID(first.ID), database.ProvisionerJob{})
		job, err := f.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, apply.JobID.String(), job.JobId)
		f.forceCancel(ctx, t, apply)

		require.NoError(t, f.db.DeleteProvisionerKey(dbauthz.AsProvisionerd(ctx), keyID))
		_, err = f.srv.AcquireJob(ctx, nil)
		require.ErrorIs(t, err, provisionerdserver.ErrProvisionerKeyDeleted)
		select {
		case <-sessionCanceled:
			require.FailNow(t, "the session ended while the daemon held the job")
		default:
		}

		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: foundationStateFile("a", 2), TerraformKilled: true}))
		testutil.TryReceive(ctx, t, sessionCanceled)
	})

	// A later build holds state, and goes on holding the current state.
	t.Run("LateStateOfAnOlderBuild", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		_, apply := canceledApply(ctx, t, f)
		later := f.applied(t, foundationStateFile("a", 5), nil)
		state := foundationStateFile("a", 2)
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: state, TerraformKilled: true}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, state, stored.state)
		require.Equal(t, nullID(later.ID), stored.summary.StateBuildID)
	})

	// The Plan of a queued Apply read the state from before the canceled
	// Apply. The late state is the current state when the Apply is picked
	// up.
	t.Run("QueuedApplyAfterTheLateState", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first, apply := canceledApply(ctx, t, f)
		queued := f.run(t, actionApply, nullID(first.ID), database.ProvisionerJob{})
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: foundationStateFile("a", 2), TerraformKilled: true}))

		job := f.refused(ctx, t, queued.JobID)
		require.Equal(t, "The foundation's state changed after the Plan read it. Run a new Plan.", job.Error.String)
	})

	// The refusal is a line of the build's log, and the daemon is answered
	// as for a result that was stored. Each refusal is a line of the
	// server's log.
	t.Run("LateStateIsRefused", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		f := newFoundationFixture(t, &overrides{provisionerdLogger: &logger})
		ctx := testutil.Context(t, testutil.WaitShort)

		first, apply := canceledApply(ctx, t, f)
		// The log holds the line of a stage, which the daemon writes, and a
		// line of its provisioner.
		_, err := f.srv.UpdateJob(ctx, &proto.UpdateJobRequest{
			JobId: apply.JobID.String(),
			Logs: []*proto.Log{{
				Source: proto.LogSource_PROVISIONER_DAEMON,
				Level:  sdkproto.LogLevel_INFO,
				Stage:  "Applying foundation",
			}, {
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Stage:  "Applying foundation",
				Output: "a line of Terraform",
			}},
		})
		require.NoError(t, err)
		logNotifications := f.logNotifications(t, apply.JobID)
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: foundationStateFile("b", 2), TerraformKilled: true}))

		stored := f.storedRun(ctx, t, apply.ID)
		require.False(t, stored.build.HasState)
		require.Equal(t, nullID(first.ID), stored.summary.StateBuildID)
		require.Equal(t, database.ProvisionerJobStatusCanceled, stored.job.JobStatus)
		require.Equal(t, killed, stored.job.ErrorCode.String)
		require.Len(t, stored.logs, 3)
		require.Equal(t, "The build's state was not saved: it has another lineage than the state that the build read.", stored.logs[2].Output)
		require.Equal(t, database.LogLevelError, stored.logs[2].Level)
		require.Equal(t, "Storing the result", stored.logs[2].Stage)
		require.Equal(t, provisionersdk.ProvisionerJobLogsNotifyMessage{CreatedAfter: stored.logs[2].ID - 1},
			testutil.TryReceive(ctx, t, logNotifications))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)

		// Further late states that are refused add no line.
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: foundationStateFile("b", 3), TerraformKilled: true}))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: []byte("no state file"), TerraformKilled: true}))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)
		require.Equal(t, stored, f.storedRun(ctx, t, apply.ID))

		logged := func(reason string) map[string]any {
			return map[string]any{"job_id": apply.JobID, "foundation_build_id": apply.ID, "reason": reason}
		}
		requireLoggedEach(t, logSink, slog.LevelWarn, "late state of a foundation build is refused", []map[string]any{
			logged("The build's state was not saved: it has another lineage than the state that the build read."),
			logged("The build's state was not saved: it has another lineage than the state that the build read."),
			logged("The build's state was not saved: it is not a Terraform state file, it is not JSON."),
		})
	})

	// The daemon sent a line that has the stage, the source or the start of
	// the text of the refusal line. With two of the three the refusal is
	// written to the build's log. A line with all three counts as the
	// refusal line. The server's log holds the refusal in each case.
	t.Run("LateStateIsRefusedAfterALineOfTheDaemon", func(t *testing.T) {
		t.Parallel()

		const refusal = "The build's state was not saved: it has another lineage than the state that the build read."
		for _, tc := range []struct {
			name string
			line *proto.Log
			// written is true when the refusal is written to the build's
			// log.
			written bool
		}{
			{name: "OtherText", written: true, line: &proto.Log{
				Source: proto.LogSource_PROVISIONER_DAEMON,
				Level:  sdkproto.LogLevel_INFO,
				Stage:  "Storing the result",
				Output: "a line of the daemon",
			}},
			{name: "OtherStage", written: true, line: &proto.Log{
				Source: proto.LogSource_PROVISIONER_DAEMON,
				Level:  sdkproto.LogLevel_INFO,
				Stage:  "Applying foundation",
				Output: "The build's state was not saved: a line of the daemon",
			}},
			{name: "OtherSource", written: true, line: &proto.Log{
				Source: proto.LogSource_PROVISIONER,
				Level:  sdkproto.LogLevel_INFO,
				Stage:  "Storing the result",
				Output: "The build's state was not saved: a line of the provisioner",
			}},
			// The text is in the line, and the line does not start with it.
			{name: "TextNotAtTheStart", written: true, line: &proto.Log{
				Source: proto.LogSource_PROVISIONER_DAEMON,
				Level:  sdkproto.LogLevel_INFO,
				Stage:  "Storing the result",
				Output: "a line of the daemon. The build's state was not saved: ",
			}},
			{name: "AllThree", written: false, line: &proto.Log{
				Source: proto.LogSource_PROVISIONER_DAEMON,
				Level:  sdkproto.LogLevel_INFO,
				Stage:  "Storing the result",
				Output: "The build's state was not saved: a line of the daemon",
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				logSink := &recordingSlogSink{}
				logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
				f := newFoundationFixture(t, &overrides{provisionerdLogger: &logger})
				ctx := testutil.Context(t, testutil.WaitShort)

				_, apply := canceledApply(ctx, t, f)
				_, err := f.srv.UpdateJob(ctx, &proto.UpdateJobRequest{JobId: apply.JobID.String(), Logs: []*proto.Log{tc.line}})
				require.NoError(t, err)
				require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: foundationStateFile("b", 2), TerraformKilled: true}))

				logs := f.storedRun(ctx, t, apply.ID).logs
				require.Equal(t, tc.line.Output, logs[0].Output)
				if tc.written {
					require.Len(t, logs, 2)
					require.Equal(t, refusal, logs[1].Output)
					require.Equal(t, "Storing the result", logs[1].Stage)
					require.Equal(t, database.LogSourceProvisionerDaemon, logs[1].Source)
				} else {
					require.Len(t, logs, 1)
				}
				requireLogged(t, logSink, slog.LevelWarn, "late state of a foundation build is refused",
					map[string]any{"job_id": apply.JobID, "foundation_build_id": apply.ID, "reason": refusal})
			})
		}
	})

	// The refusal line of one build's job does not count for another build.
	t.Run("LateStateIsRefusedForTwoBuilds", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		for range 2 {
			_, apply := canceledApply(ctx, t, f)
			require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: foundationStateFile("b", 2), TerraformKilled: true}))

			logs := f.storedRun(ctx, t, apply.ID).logs
			require.Len(t, logs, 1)
			require.Equal(t, "The build's state was not saved: it has another lineage than the state that the build read.", logs[0].Output)
		}
	})

	// Another daemon held the job.
	t.Run("ResultOfAnotherDaemon", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), earlierOutputs)
		job := runningFoundationJob()
		job.WorkerID = nullID(uuid.New())
		apply := f.run(t, actionApply, nullID(first.ID), job)
		f.forceCancel(ctx, t, apply)
		canceled := f.storedRun(ctx, t, apply.ID)

		state := foundationStateFile("a", 2)
		for _, err := range []error{
			fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: state}),
			complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{State: state}),
		} {
			require.ErrorContains(t, err, "you don't own this job")
			require.Equal(t, proto.ErrCodeResultRefused, drpcerr.Code(err))
		}
		require.Equal(t, canceled, f.storedRun(ctx, t, apply.ID))
	})

	// The foundation was deleted after the forced cancel. The daemon is
	// answered as for a result that was stored.
	t.Run("DeletedFoundation", func(t *testing.T) {
		t.Parallel()
		logSink := &recordingSlogSink{}
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(logSink)
		f := newFoundationFixture(t, &overrides{provisionerdLogger: &logger})
		ctx := testutil.Context(t, testutil.WaitShort)

		_, apply := canceledApply(ctx, t, f)
		require.NoError(t, f.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        f.foundation.ID,
		}))
		logNotifications := f.logNotifications(t, apply.JobID)
		state := foundationStateFile("a", 2)
		require.NoError(t, fail(ctx, f, apply, &proto.FailedJob_FoundationBuild{State: state, TerraformKilled: true}))
		require.True(t, testutil.TryReceive(ctx, t, logNotifications).EndOfLogs)
		requireLogged(t, logSink, slog.LevelWarn, "late result of a foundation build is dropped: its foundation is deleted",
			map[string]any{"job_id": apply.JobID, "foundation_build_id": apply.ID})
		require.NoError(t, complete(ctx, f, apply, &proto.CompletedJob_FoundationBuild{State: state}))

		build, err := f.db.GetFoundationBuildByID(ctx, apply.ID)
		require.NoError(t, err)
		require.False(t, build.HasState)
		job, err := f.db.GetProvisionerJobByID(ctx, apply.JobID)
		require.NoError(t, err)
		require.Equal(t, killed, job.ErrorCode.String)
	})

	// The daemon of a Plan is told to stop too, and what it returns
	// afterwards is dropped.
	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		f.forceCancel(ctx, t, plan)
		response := f.heartbeat(ctx, t, plan)
		require.True(t, response.Canceled)
		require.True(t, response.Stop)
		canceled := f.storedPlan(ctx, t, plan.ID)
		require.Equal(t, database.ProvisionerJobStatusCanceled, canceled.job.JobStatus)
		require.False(t, canceled.job.ErrorCode.Valid)

		moduleFiles := []byte("a module archive")
		require.NoError(t, complete(ctx, f, plan, &proto.CompletedJob_FoundationBuild{
			PlanFile:    []byte("a plan file"),
			PlanSummary: &sdkproto.FoundationPlanSummary{},
			PlanDiff:    "a diff",
			ModuleFiles: moduleFiles,
		}))
		require.NoError(t, fail(ctx, f, plan, &proto.FailedJob_FoundationBuild{PlanDiff: "a diff", TerraformKilled: true}))
		require.Equal(t, canceled, f.storedPlan(ctx, t, plan.ID))
		hash := sha256.Sum256(moduleFiles)
		_, err := f.db.GetFileByHashAndCreator(ctx, database.GetFileByHashAndCreatorParams{
			Hash:      hex.EncodeToString(hash[:]),
			CreatedBy: uuid.Nil,
		})
		require.ErrorIs(t, err, sql.ErrNoRows, "the module archive is not stored")
	})
}

// TestFoundationRunResult_Notified holds which results of an Apply or a
// Destroy tell the build's recipients that the build failed.
func TestFoundationRunResult_Notified(t *testing.T) {
	t.Parallel()

	const (
		actionApply   = database.FoundationBuildActionApply
		actionDestroy = database.FoundationBuildActionDestroy
	)
	complete := func(state []byte) func(context.Context, foundationFixture, database.FoundationBuild) error {
		return func(ctx context.Context, f foundationFixture, build database.FoundationBuild) error {
			_, err := f.srv.CompleteJob(ctx, &proto.CompletedJob{
				JobId: build.JobID.String(),
				Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{State: state}},
			})
			return err
		}
	}
	fail := func(ctx context.Context, f foundationFixture, build database.FoundationBuild) error {
		_, err := f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: build.JobID.String(),
			Error: "terraform apply: exit status 1",
			Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{State: foundationStateFile("a", 2)}},
		})
		return err
	}
	// canceling is a job that the fixture's daemon picked up and whose
	// cancel was requested.
	canceling := func() database.ProvisionerJob {
		job := runningFoundationJob()
		job.CanceledAt = sql.NullTime{Time: dbtime.Now(), Valid: true}
		return job
	}

	for _, tc := range []struct {
		name   string
		action database.FoundationBuildAction
		job    database.ProvisionerJob
		result func(context.Context, foundationFixture, database.FoundationBuild) error
		// status is the status that the message names. No message is sent
		// when it is empty.
		status string
	}{
		{name: "FailedApply", action: actionApply, job: runningFoundationJob(), result: fail, status: "failed"},
		{name: "FailedDestroyAfterACancelRequest", action: actionDestroy, job: canceling(), result: fail, status: "canceled"},
		{name: "CompletedApplyWithARefusedState", action: actionApply, job: runningFoundationJob(), result: complete(foundationStateFile("b", 2)), status: "failed"},
		{name: "CompletedApplyAfterACancelRequest", action: actionApply, job: canceling(), result: complete(foundationStateFile("a", 2)), status: "canceled"},
		{name: "SucceededApply", action: actionApply, job: runningFoundationJob(), result: complete(foundationStateFile("a", 2))},
		{name: "SucceededDestroy", action: actionDestroy, job: runningFoundationJob(), result: complete(foundationStateFile("a", 2))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFoundationFixture(t, nil)
			recipients := f.withRecipients(t)
			ctx := testutil.Context(t, testutil.WaitShort)

			first := f.applied(t, foundationStateFile("a", 1), nil)
			run := f.run(t, tc.action, nullID(first.ID), tc.job)
			require.NoError(t, tc.result(ctx, f, run))
			if tc.status == "" {
				require.Empty(t, f.notifications.Sent())
				return
			}
			f.requireBuildFailedNotified(t, run, tc.status, recipients)
		})
	}

	t.Run("FailedPlan", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, runningFoundationJob())
		require.NoError(t, fail(ctx, f, plan))
		require.Equal(t, database.ProvisionerJobStatusFailed, f.storedPlan(ctx, t, plan.ID).job.JobStatus)
		require.Empty(t, f.notifications.Sent())
	})

	// A forced cancel ended the Apply before its result arrived. The result
	// is stored as a late result.
	t.Run("LateResult", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), nil)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		f.forceCancel(ctx, t, apply)
		require.NoError(t, fail(ctx, f, apply))
		require.Equal(t, foundationStateFile("a", 2), f.storedRun(ctx, t, apply.ID).state)
		require.Empty(t, f.notifications.Sent())
	})

	// The job ends as it would with no notification.
	t.Run("EnqueueFails", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, &overrides{notificationEnqueuer: failingEnqueuer{}})
		f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), nil)
		apply := f.run(t, actionApply, nullID(first.ID), runningFoundationJob())
		require.NoError(t, fail(ctx, f, apply))

		stored := f.storedRun(ctx, t, apply.ID)
		require.Equal(t, database.ProvisionerJobStatusFailed, stored.job.JobStatus)
		require.Equal(t, "terraform apply: exit status 1", stored.job.Error.String)
		require.Equal(t, foundationStateFile("a", 2), stored.state)
		f.requireAudited(t, apply, database.AuditActionWrite, http.StatusInternalServerError)
	})
}
