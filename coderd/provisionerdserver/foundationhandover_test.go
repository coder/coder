package provisionerdserver_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/pubsub"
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

// sendFails is the stream of a daemon that acquires a job, whose send of the
// job fails.
type sendFails struct {
	*fakeStream
	err error
}

func (s sendFails) Send(*proto.AcquiredJob) error {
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
}
