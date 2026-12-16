package provisionerdserver_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

const (
	// foundationHandOverLogStage is the stage of the line that the server
	// writes into the log of a build that it ends at the hand-over.
	foundationHandOverLogStage = "Handing the build to a provisioner"
	// foundationHandOverFailed is the error of the job of a build whose
	// hand-over failed for a cause that is no named refusal.
	foundationHandOverFailed = "The build could not be handed to a provisioner. The Coder server's log holds the cause."
)

// deletesFoundationAfterRead is a store that, while it is armed, deletes a
// foundation once, right after it read it. A hand-over then locks the row of
// a foundation that it read as not deleted.
type deletesFoundationAfterRead struct {
	database.Store
	armed *atomic.Bool
}

func (s deletesFoundationAfterRead) GetFoundationByID(ctx context.Context, id uuid.UUID) (database.Foundation, error) {
	foundation, err := s.Store.GetFoundationByID(ctx, id)
	if err != nil {
		return database.Foundation{}, err
	}
	if s.armed.CompareAndSwap(true, false) {
		err = s.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			UpdatedAt: foundation.UpdatedAt,
			ID:        id,
		})
		if err != nil {
			return database.Foundation{}, err
		}
	}
	return foundation, nil
}

func TestAcquireJob_FoundationDeletedAtTheLock(t *testing.T) {
	t.Parallel()

	armed := &atomic.Bool{}
	f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
		return deletesFoundationAfterRead{Store: store, armed: armed}
	}})
	ctx := testutil.Context(t, testutil.WaitShort)

	plan := f.build(t, f.version, database.FoundationBuildTable{}, database.ProvisionerJob{})
	armed.Store(true)
	job := f.refused(ctx, t, plan.JobID)
	require.Equal(t, "The foundation was deleted.", job.Error.String)
}

// jobLogNotifications returns what is published about the job's logs, in
// the order it is published.
func jobLogNotifications(t *testing.T, ps pubsub.Pubsub, jobID uuid.UUID) <-chan provisionersdk.ProvisionerJobLogsNotifyMessage {
	t.Helper()

	published := make(chan provisionersdk.ProvisionerJobLogsNotifyMessage, 8)
	cancel, err := ps.Subscribe(provisionersdk.ProvisionerJobLogsNotifyChannel(jobID), func(ctx context.Context, raw []byte) {
		var message provisionersdk.ProvisionerJobLogsNotifyMessage
		if !assert.NoError(t, json.Unmarshal(raw, &message)) {
			return
		}
		select {
		case published <- message:
		case <-ctx.Done():
		}
	})
	require.NoError(t, err)
	t.Cleanup(cancel)
	return published
}

// requireHandOverLog requires that the job's log holds the one line, and
// that a follower of the log was told of the line and then that the log
// ended. published is what jobLogNotifications returned before the hand-over.
func (f foundationFixture) requireHandOverLog(ctx context.Context, t *testing.T, jobID uuid.UUID, published <-chan provisionersdk.ProvisionerJobLogsNotifyMessage, line string) {
	t.Helper()

	logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: jobID, CreatedAfter: 0})
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Equal(t, line, logs[0].Output)
	require.Equal(t, foundationHandOverLogStage, logs[0].Stage)
	require.Equal(t, database.LogLevelError, logs[0].Level)
	require.Equal(t, database.LogSourceProvisionerDaemon, logs[0].Source)

	written := testutil.RequireReceive(ctx, t, published)
	require.False(t, written.EndOfLogs)
	require.Equal(t, logs[0].ID-1, written.CreatedAfter)
	require.True(t, testutil.RequireReceive(ctx, t, published).EndOfLogs)
}

// handOverHooks are run by a store of atHandOver.
type handOverHooks struct {
	// beforePickUp runs once, when the hand-over reads the job's build.
	// That is after a daemon claimed the job and before the pick-up.
	beforePickUp func()
	// afterPickUp runs once, when the hand-over reads the version's files.
	// That is after the pick-up. The read then fails with errFilesRead.
	afterPickUp func()
}

// errFilesRead is the error of the read of a version's files that
// handOverHooks.afterPickUp ran at.
var errFilesRead = xerrors.New("the files cannot be read")

// atHandOver is a store that runs its hooks at the reads of a hand-over.
type atHandOver struct {
	database.Store
	hooks *handOverHooks
}

func (s atHandOver) GetFoundationBuildByID(ctx context.Context, id uuid.UUID) (database.FoundationBuild, error) {
	if hook := s.hooks.beforePickUp; hook != nil {
		s.hooks.beforePickUp = nil
		hook()
	}
	return s.Store.GetFoundationBuildByID(ctx, id)
}

func (s atHandOver) GetFileByID(ctx context.Context, id uuid.UUID) (database.File, error) {
	if hook := s.hooks.afterPickUp; hook != nil {
		s.hooks.afterPickUp = nil
		hook()
		return database.File{}, errFilesRead
	}
	return s.Store.GetFileByID(ctx, id)
}

// A forced cancel ends a build after a daemon claimed its job and before the
// daemon is handed the build.
func TestAcquireJob_FoundationBuildForceCanceled(t *testing.T) {
	t.Parallel()

	const (
		actionPlan  = database.FoundationBuildActionPlan
		actionApply = database.FoundationBuildActionApply
		killed      = string(codersdk.TerraformKilled)
	)
	for _, tc := range []struct {
		name   string
		action database.FoundationBuildAction
		// stateChanged is true when another build holds the current state
		// than the one the Apply's Plan read, which refuses the pick-up.
		stateChanged bool
		// afterPickUp is true when the cancel comes after the pick-up, and
		// the hand-over then fails before the build is sent.
		afterPickUp bool
	}{
		{name: "Plan", action: actionPlan},
		// No daemon has the Apply, so its job does not await a result.
		{name: "Apply", action: actionApply},
		{name: "ApplyThatThePickUpRefuses", action: actionApply, stateChanged: true},
		{name: "ApplyAfterThePickUp", action: actionApply, afterPickUp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hooks := &handOverHooks{}
			f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
				return atHandOver{Store: store, hooks: hooks}
			}})
			ctx := testutil.Context(t, testutil.WaitShort)

			first := f.applied(t, foundationStateFile("a", 1), nil)
			var build database.FoundationBuild
			switch {
			case tc.action == actionPlan:
				build = f.build(t, f.version, database.FoundationBuildTable{}, database.ProvisionerJob{})
			case tc.stateChanged:
				plan := f.build(t, f.version, database.FoundationBuildTable{
					InputStateBuildID: nullID(first.ID),
					PlanFile:          []byte("the plan file"),
				}, succeededFoundationJob())
				pushed := uuid.New()
				f.build(t, f.version, database.FoundationBuildTable{
					ID:                pushed,
					InputStateBuildID: nullID(pushed),
					ProvisionerState:  foundationStateFile("b", 7),
				}, succeededFoundationJob())
				build = f.build(t, f.version, database.FoundationBuildTable{
					Action:      actionApply,
					PlanBuildID: nullID(plan.ID),
				}, database.ProvisionerJob{})
			default:
				build = f.run(t, tc.action, nullID(first.ID), database.ProvisionerJob{})
			}

			var canceled database.ProvisionerJob
			cancel := func() {
				f.forceCancel(ctx, t, build)
				var err error
				canceled, err = f.db.GetProvisionerJobByID(ctx, build.JobID)
				require.NoError(t, err)
			}
			if tc.afterPickUp {
				hooks.afterPickUp = cancel
			} else {
				hooks.beforePickUp = cancel
			}
			acquired, err := f.srv.AcquireJob(ctx, nil)
			require.ErrorContains(t, err, "request job was invalidated")
			require.Nil(t, acquired)

			require.Equal(t, database.ProvisionerJobStatusCanceled, canceled.JobStatus)
			require.Equal(t, nullID(f.daemon.ID), canceled.WorkerID)
			if tc.action == actionApply {
				require.Equal(t, killed, canceled.ErrorCode.String)
			}
			job, err := f.db.GetProvisionerJobByID(ctx, build.JobID)
			require.NoError(t, err)
			require.False(t, job.ErrorCode.Valid)
			canceled.ErrorCode = sql.NullString{}
			require.Equal(t, canceled, job)
			logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: build.JobID, CreatedAfter: 0})
			require.NoError(t, err)
			require.Empty(t, logs)
		})
	}
}

// sendFails is the stream of a daemon that acquires a job, whose send of the
// job fails. before runs before the send fails, when it is set.
type sendFails struct {
	*fakeStream
	err    error
	before func()
}

func (s sendFails) Send(*proto.AcquiredJob) error {
	if s.before != nil {
		s.before()
	}
	return s.err
}

func TestAcquireJobWithCancel_FoundationBuildNotSent(t *testing.T) {
	t.Parallel()

	sendErr := xerrors.New("the connection broke")

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, database.ProvisionerJob{})
		published := jobLogNotifications(t, f.ps, plan.JobID)
		err := f.srv.AcquireJobWithCancel(sendFails{fakeStream: newFakeStream(ctx), err: sendErr})
		require.ErrorIs(t, err, sendErr)

		job, err := f.db.GetProvisionerJobByID(ctx, plan.JobID)
		require.NoError(t, err)
		require.Equal(t, database.ProvisionerJobStatusFailed, job.JobStatus)
		require.Equal(t, "connection to provisioner daemon broken", job.Error.String)
		f.requireHandOverLog(ctx, t, plan.JobID, published, "connection to provisioner daemon broken")
	})

	// The daemon may hold an Apply or a Destroy all the same. The build is
	// ended as a forced cancel ends it, and what the daemon returns is saved.
	for _, tc := range []struct {
		name   string
		action database.FoundationBuildAction
		// result sends the daemon's result for the job with the state.
		result func(ctx context.Context, f foundationFixture, jobID string, state []byte) error
	}{
		{
			name:   "ApplyThatCompletes",
			action: database.FoundationBuildActionApply,
			result: func(ctx context.Context, f foundationFixture, jobID string, state []byte) error {
				_, err := f.srv.CompleteJob(ctx, &proto.CompletedJob{
					JobId: jobID,
					Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{State: state}},
				})
				return err
			},
		},
		{
			name:   "DestroyThatFails",
			action: database.FoundationBuildActionDestroy,
			result: func(ctx context.Context, f foundationFixture, jobID string, state []byte) error {
				_, err := f.srv.FailJob(ctx, &proto.FailedJob{
					JobId: jobID,
					Error: "terraform destroy: signal: killed",
					Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{State: state, TerraformKilled: true}},
				})
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFoundationFixture(t, nil)
			ctx := testutil.Context(t, testutil.WaitShort)

			first := f.applied(t, foundationStateFile("a", 1), nil)
			run := f.run(t, tc.action, nullID(first.ID), database.ProvisionerJob{})
			published := jobLogNotifications(t, f.ps, run.JobID)
			err := f.srv.AcquireJobWithCancel(sendFails{fakeStream: newFakeStream(ctx), err: sendErr})
			require.ErrorIs(t, err, sendErr)

			ended := f.storedRun(ctx, t, run.ID)
			require.Equal(t, database.ProvisionerJobStatusCanceled, ended.job.JobStatus)
			require.True(t, ended.job.CompletedAt.Valid)
			require.False(t, ended.job.Error.Valid)
			require.Equal(t, string(codersdk.TerraformKilled), ended.job.ErrorCode.String)
			require.Empty(t, ended.state)
			f.requireHandOverLog(ctx, t, run.JobID, published,
				"The connection to the provisioner daemon broke while the build was handed to it. The build was ended.")
			response := f.heartbeat(ctx, t, run)
			require.True(t, response.Canceled)
			require.True(t, response.Stop)

			state := foundationStateFile("a", 2)
			require.NoError(t, tc.result(ctx, f, run.JobID.String(), state))
			require.Equal(t, state, f.storedRun(ctx, t, run.ID).state)
		})
	}

	// A forced cancel ends the Apply after the hand-over is built and before
	// its send fails. The daemon may hold the Apply, so the job goes on
	// awaiting its result.
	t.Run("ApplyForceCanceledBeforeTheSend", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), nil)
		apply := f.run(t, database.FoundationBuildActionApply, nullID(first.ID), database.ProvisionerJob{})
		var canceled database.ProvisionerJob
		err := f.srv.AcquireJobWithCancel(sendFails{fakeStream: newFakeStream(ctx), err: sendErr, before: func() {
			f.forceCancel(ctx, t, apply)
			canceled = f.storedRun(ctx, t, apply.ID).job
		}})
		require.ErrorIs(t, err, sendErr)
		require.Equal(t, string(codersdk.TerraformKilled), canceled.ErrorCode.String)
		require.Equal(t, canceled, f.storedRun(ctx, t, apply.ID).job)

		state := foundationStateFile("a", 2)
		_, err = f.srv.FailJob(ctx, &proto.FailedJob{
			JobId: apply.JobID.String(),
			Error: "terraform apply: signal: killed",
			Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{State: state, TerraformKilled: true}},
		})
		require.NoError(t, err)
		require.Equal(t, state, f.storedRun(ctx, t, apply.ID).state)
	})

	// A job of another type fails as it did.
	t.Run("TemplateImport", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		ctx := testutil.Context(t, testutil.WaitShort)

		pending := dbgen.ProvisionerJob(t, f.db, f.ps, database.ProvisionerJob{
			OrganizationID: f.daemon.OrganizationID,
			InitiatorID:    f.user.ID,
			FileID:         f.version.FileID,
			Provisioner:    database.ProvisionerTypeEcho,
			StorageMethod:  database.ProvisionerStorageMethodFile,
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
			Tags:           f.daemon.Tags,
		})
		err := f.srv.AcquireJobWithCancel(sendFails{fakeStream: newFakeStream(ctx), err: sendErr})
		require.ErrorIs(t, err, sendErr)

		job, err := f.db.GetProvisionerJobByID(ctx, pending.ID)
		require.NoError(t, err)
		require.Equal(t, database.ProvisionerJobStatusFailed, job.JobStatus)
		require.Equal(t, "connection to provisioner daemon broken", job.Error.String)
		logs, err := f.db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: pending.ID, CreatedAfter: 0})
		require.NoError(t, err)
		require.Empty(t, logs)
	})
}

// TestFoundationHandOver_Notified holds which hand-overs that fail tell the
// recipients of an Apply or a Destroy that the build failed.
func TestFoundationHandOver_Notified(t *testing.T) {
	t.Parallel()

	sendErr := xerrors.New("the connection broke")
	// stateChangedApply inserts an Apply whose Plan read another state than
	// the current one, which refuses its pick-up.
	stateChangedApply := func(t *testing.T, f foundationFixture) database.FoundationBuild {
		t.Helper()
		first := f.applied(t, foundationStateFile("a", 1), nil)
		plan := f.build(t, f.version, database.FoundationBuildTable{
			InputStateBuildID: nullID(first.ID),
			PlanFile:          []byte("the plan file"),
		}, succeededFoundationJob())
		pushed := uuid.New()
		f.build(t, f.version, database.FoundationBuildTable{
			ID:                pushed,
			InputStateBuildID: nullID(pushed),
			ProvisionerState:  foundationStateFile("b", 7),
		}, succeededFoundationJob())
		return f.build(t, f.version, database.FoundationBuildTable{
			Action:      database.FoundationBuildActionApply,
			PlanBuildID: nullID(plan.ID),
		}, database.ProvisionerJob{})
	}
	// requestCancel requests the cancel of the build's job, which the
	// fixture's daemon claimed.
	requestCancel := func(ctx context.Context, t *testing.T, f foundationFixture, build database.FoundationBuild) {
		t.Helper()
		err := f.db.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
			ID:          build.JobID,
			CanceledAt:  sql.NullTime{Time: dbtime.Now(), Valid: true},
			CompletedAt: sql.NullTime{},
		})
		require.NoError(t, err)
	}

	t.Run("PickUpRefused", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		recipients := f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		apply := stateChangedApply(t, f)
		job := f.refused(ctx, t, apply.JobID)
		require.Equal(t, database.ProvisionerJobStatusFailed, job.JobStatus)
		f.requireBuildFailedNotified(t, apply, "failed", recipients)
	})

	t.Run("PickUpRefusedAfterACancelRequest", func(t *testing.T) {
		t.Parallel()
		hooks := &handOverHooks{}
		f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
			return atHandOver{Store: store, hooks: hooks}
		}})
		recipients := f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		apply := stateChangedApply(t, f)
		hooks.beforePickUp = func() { requestCancel(ctx, t, f, apply) }
		f.refused(ctx, t, apply.JobID)
		f.requireBuildFailedNotified(t, apply, "canceled", recipients)
	})

	// The pick-up succeeded and the hand-over failed before the build was
	// sent.
	t.Run("FailedAfterThePickUp", func(t *testing.T) {
		t.Parallel()
		hooks := &handOverHooks{afterPickUp: func() {}}
		f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
			return atHandOver{Store: store, hooks: hooks}
		}})
		recipients := f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), nil)
		destroy := f.run(t, database.FoundationBuildActionDestroy, nullID(first.ID), database.ProvisionerJob{})
		job := f.refused(ctx, t, destroy.JobID)
		require.Equal(t, database.ProvisionerJobStatusFailed, job.JobStatus)
		f.requireBuildFailedNotified(t, destroy, "failed", recipients)
	})

	t.Run("PlanFailedAfterThePickUp", func(t *testing.T) {
		t.Parallel()
		hooks := &handOverHooks{afterPickUp: func() {}}
		f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
			return atHandOver{Store: store, hooks: hooks}
		}})
		f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, database.ProvisionerJob{})
		f.refused(ctx, t, plan.JobID)
		require.Empty(t, f.notifications.Sent())
	})

	// A forced cancel ended the Apply before the pick-up refused it.
	t.Run("ForceCanceledBeforeThePickUp", func(t *testing.T) {
		t.Parallel()
		hooks := &handOverHooks{}
		f := newFoundationFixture(t, &overrides{wrapStore: func(store database.Store) database.Store {
			return atHandOver{Store: store, hooks: hooks}
		}})
		f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		apply := stateChangedApply(t, f)
		hooks.beforePickUp = func() { f.forceCancel(ctx, t, apply) }
		_, err := f.srv.AcquireJob(ctx, nil)
		require.ErrorContains(t, err, "request job was invalidated")
		require.Empty(t, f.notifications.Sent())
	})

	t.Run("NotSent", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		recipients := f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), nil)
		apply := f.run(t, database.FoundationBuildActionApply, nullID(first.ID), database.ProvisionerJob{})
		err := f.srv.AcquireJobWithCancel(sendFails{fakeStream: newFakeStream(ctx), err: sendErr})
		require.ErrorIs(t, err, sendErr)
		require.Equal(t, database.ProvisionerJobStatusCanceled, f.storedRun(ctx, t, apply.ID).job.JobStatus)
		f.requireBuildFailedNotified(t, apply, "canceled", recipients)
	})

	t.Run("PlanNotSent", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		plan := f.build(t, f.version, database.FoundationBuildTable{}, database.ProvisionerJob{})
		err := f.srv.AcquireJobWithCancel(sendFails{fakeStream: newFakeStream(ctx), err: sendErr})
		require.ErrorIs(t, err, sendErr)
		require.Equal(t, database.ProvisionerJobStatusFailed, f.storedPlan(ctx, t, plan.ID).job.JobStatus)
		require.Empty(t, f.notifications.Sent())
	})

	// A forced cancel ended the Apply before its send failed.
	t.Run("ForceCanceledBeforeTheSend", func(t *testing.T) {
		t.Parallel()
		f := newFoundationFixture(t, nil)
		f.withRecipients(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		first := f.applied(t, foundationStateFile("a", 1), nil)
		apply := f.run(t, database.FoundationBuildActionApply, nullID(first.ID), database.ProvisionerJob{})
		err := f.srv.AcquireJobWithCancel(sendFails{fakeStream: newFakeStream(ctx), err: sendErr, before: func() {
			f.forceCancel(ctx, t, apply)
		}})
		require.ErrorIs(t, err, sendErr)
		require.Empty(t, f.notifications.Sent())
	})
}
