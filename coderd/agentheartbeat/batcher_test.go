package agentheartbeat_test

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/agentheartbeat"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/testutil"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.GoleakOptions...)
}

func TestBatcher_Heartbeat(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	newAgent := func(orig database.WorkspaceAgent) database.WorkspaceAgent {
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{OrganizationID: org.ID})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{JobID: job.ID})
		orig.ResourceID = resource.ID
		agent := dbgen.WorkspaceAgent(t, db, orig)
		// dbgen returns the inserted row, before it applies the connection
		// fields, so return what the test seeded.
		orig.ID = agent.ID
		return orig
	}

	replicaID := uuid.New()
	oldReplica := uuid.NullUUID{UUID: uuid.New(), Valid: true}
	t0 := dbtime.Now().Add(-time.Minute)
	t1 := t0.Add(15 * time.Second)
	at := func(ts time.Time) sql.NullTime { return sql.NullTime{Time: ts, Valid: true} }

	connected := newAgent(database.WorkspaceAgent{
		FirstConnectedAt:       at(t0),
		LastConnectedAt:        at(t0),
		DisconnectedAt:         at(t0.Add(-time.Hour)),
		LastConnectedReplicaID: oldReplica,
	})
	// Another replica accepted a newer connection after this heartbeat
	// was taken.
	reconnected := newAgent(database.WorkspaceAgent{
		FirstConnectedAt:       at(t0),
		LastConnectedAt:        at(t1.Add(time.Second)),
		LastConnectedReplicaID: oldReplica,
	})
	// The monitor wrote its final disconnect with the same
	// last_connected_at as the heartbeat that is still in flight.
	disconnected := newAgent(database.WorkspaceAgent{
		FirstConnectedAt:       at(t0),
		LastConnectedAt:        at(t1),
		DisconnectedAt:         at(t1.Add(time.Second)),
		LastConnectedReplicaID: oldReplica,
	})

	b := agentheartbeat.New(ctx, db, replicaID,
		agentheartbeat.WithInterval(testutil.IntervalFast),
		agentheartbeat.WithLogger(testutil.Logger(t)),
	)
	t.Cleanup(b.Close)

	agents := []database.WorkspaceAgent{connected, reconnected, disconnected}
	errs := make(chan error, len(agents))
	for _, agent := range agents {
		go func() {
			errs <- b.Heartbeat(ctx, agent.ID, t1)
		}()
	}
	for range agents {
		require.NoError(t, testutil.RequireReceive(ctx, t, errs))
	}

	// Heartbeat returns only after the write, so the rows are current.
	got, err := db.GetWorkspaceAgentByID(ctx, connected.ID)
	require.NoError(t, err)
	require.Equal(t, t1, got.LastConnectedAt.Time.UTC())
	require.Equal(t, uuid.NullUUID{UUID: replicaID, Valid: true}, got.LastConnectedReplicaID)
	require.Equal(t, connected.FirstConnectedAt.Time.UTC(), got.FirstConnectedAt.Time.UTC())
	require.Equal(t, connected.DisconnectedAt.Time.UTC(), got.DisconnectedAt.Time.UTC())

	for _, want := range []database.WorkspaceAgent{reconnected, disconnected} {
		got, err := db.GetWorkspaceAgentByID(ctx, want.ID)
		require.NoError(t, err)
		require.Equal(t, want.LastConnectedAt.Time.UTC(), got.LastConnectedAt.Time.UTC())
		require.Equal(t, oldReplica, got.LastConnectedReplicaID)
		require.Equal(t, want.DisconnectedAt.Valid, got.DisconnectedAt.Valid)
		require.Equal(t, want.DisconnectedAt.Time.UTC(), got.DisconnectedAt.Time.UTC())
	}
}

// batchOf matches a heartbeat write for exactly n agents.
func batchOf(n int) gomock.Matcher {
	return gomock.Cond(func(arg database.BatchUpdateWorkspaceAgentHeartbeatsParams) bool {
		return len(arg.ID) == n
	})
}

// heartbeatAll sends one heartbeat per agent concurrently and returns each
// agent's result.
func heartbeatAll(ctx context.Context, t *testing.T, b *agentheartbeat.Batcher, agents []uuid.UUID) map[uuid.UUID]error {
	type result struct {
		id  uuid.UUID
		err error
	}
	results := make(chan result, len(agents))
	for _, id := range agents {
		go func() {
			results <- result{id: id, err: b.Heartbeat(ctx, id, dbtime.Now())}
		}()
	}
	got := make(map[uuid.UUID]error, len(agents))
	for range agents {
		r := testutil.RequireReceive(ctx, t, results)
		got[r.id] = r.err
	}
	return got
}

func TestBatcher_FallbackIsolatesFailure(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	store := dbmock.NewMockStore(gomock.NewController(t))
	replicaID := uuid.New()
	agents := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	bad := agents[1]
	badErr := xerrors.New("row is broken")
	const flushTimeout = testutil.IntervalMedium

	// The batch blocks on a held row lock until the flush timeout fires.
	var batchDeadline time.Duration
	store.EXPECT().BatchUpdateWorkspaceAgentHeartbeats(gomock.Any(), batchOf(len(agents))).
		DoAndReturn(func(ctx context.Context, _ database.BatchUpdateWorkspaceAgentHeartbeatsParams) error {
			if deadline, ok := ctx.Deadline(); ok {
				batchDeadline = time.Until(deadline)
			}
			<-ctx.Done()
			return ctx.Err()
		}).Times(1)
	// Each caller then retries only its own agent through the same guarded
	// query, and only the broken row fails.
	store.EXPECT().BatchUpdateWorkspaceAgentHeartbeats(gomock.Any(), batchOf(1)).
		DoAndReturn(func(_ context.Context, arg database.BatchUpdateWorkspaceAgentHeartbeatsParams) error {
			if arg.LastConnectedReplicaID != replicaID {
				return xerrors.New("fallback lost the replica ID")
			}
			if arg.ID[0] == bad {
				return badErr
			}
			return nil
		}).Times(len(agents))

	b := agentheartbeat.New(ctx, store, replicaID,
		agentheartbeat.WithInterval(time.Hour),
		agentheartbeat.WithBatchSize(len(agents)),
		agentheartbeat.WithFlushTimeout(flushTimeout),
		agentheartbeat.WithLogger(testutil.Logger(t)),
	)
	t.Cleanup(b.Close)

	for id, err := range heartbeatAll(ctx, t, b, agents) {
		if id == bad {
			require.ErrorIs(t, err, badErr)
		} else {
			require.NoError(t, err)
		}
	}
	// Every caller has a result, so the batch write has returned.
	require.Positive(t, batchDeadline, "batch write must have a deadline")
	require.LessOrEqual(t, batchDeadline, flushTimeout)
}

func TestBatcher_FallbackConcurrencyBound(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	store := dbmock.NewMockStore(gomock.NewController(t))
	agents := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	release := make(chan struct{})

	store.EXPECT().BatchUpdateWorkspaceAgentHeartbeats(gomock.Any(), batchOf(len(agents))).
		Return(xerrors.New("deadlock detected")).Times(1)
	// The only fallback slot stays busy, so the other callers must give up
	// at the fallback timeout without reaching the database.
	store.EXPECT().BatchUpdateWorkspaceAgentHeartbeats(gomock.Any(), batchOf(1)).
		DoAndReturn(func(context.Context, database.BatchUpdateWorkspaceAgentHeartbeatsParams) error {
			<-release
			return nil
		}).Times(1)

	b := agentheartbeat.New(ctx, store, uuid.New(),
		agentheartbeat.WithInterval(time.Hour),
		agentheartbeat.WithBatchSize(len(agents)),
		agentheartbeat.WithFallback(1, testutil.IntervalMedium),
		agentheartbeat.WithLogger(testutil.Logger(t)),
	)
	t.Cleanup(b.Close)

	errs := make(chan error, len(agents))
	for _, id := range agents {
		go func() {
			errs <- b.Heartbeat(ctx, id, dbtime.Now())
		}()
	}
	for range len(agents) - 1 {
		err := testutil.RequireReceive(ctx, t, errs)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, "fallback slot")
	}
	close(release)
	require.NoError(t, testutil.RequireReceive(ctx, t, errs))
}

func TestBatcher_FallbackLimitedWhileBatchesFail(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	store := dbmock.NewMockStore(gomock.NewController(t))
	agents := []uuid.UUID{uuid.New(), uuid.New()}

	var batchFails atomic.Bool
	store.EXPECT().BatchUpdateWorkspaceAgentHeartbeats(gomock.Any(), batchOf(len(agents))).
		DoAndReturn(func(context.Context, database.BatchUpdateWorkspaceAgentHeartbeatsParams) error {
			if batchFails.Load() {
				return xerrors.New("database overloaded")
			}
			return nil
		}).Times(5)
	type writeFunc func(context.Context) error
	var fallbackWrite atomic.Pointer[writeFunc]
	setFallback := func(f writeFunc) { fallbackWrite.Store(&f) }
	store.EXPECT().BatchUpdateWorkspaceAgentHeartbeats(gomock.Any(), batchOf(1)).
		DoAndReturn(func(ctx context.Context, _ database.BatchUpdateWorkspaceAgentHeartbeatsParams) error {
			return (*fallbackWrite.Load())(ctx)
		}).AnyTimes()

	b := agentheartbeat.New(ctx, store, uuid.New(),
		agentheartbeat.WithInterval(time.Hour),
		agentheartbeat.WithBatchSize(len(agents)),
		agentheartbeat.WithFallback(len(agents), testutil.IntervalMedium),
		agentheartbeat.WithLogger(testutil.Logger(t)),
	)
	t.Cleanup(b.Close)

	// The first failed batches still retry every agent, as one bad row
	// would.
	batchFails.Store(true)
	setFallback(func(context.Context) error { return nil })
	for range 2 {
		for _, err := range heartbeatAll(ctx, t, b, agents) {
			require.NoError(t, err)
		}
	}

	// Batches keep failing, so the retries run one at a time even though
	// two fallback slots are free. The caller that holds the only slot
	// blocks, and the other gives up waiting.
	release := make(chan struct{})
	setFallback(func(context.Context) error {
		<-release
		return nil
	})
	errs := make(chan error, len(agents))
	for _, id := range agents {
		go func() {
			errs <- b.Heartbeat(ctx, id, dbtime.Now())
		}()
	}
	err := testutil.RequireReceive(ctx, t, errs)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "fallback slot")
	close(release)
	require.NoError(t, testutil.RequireReceive(ctx, t, errs))

	// A successful batch restores concurrent retries for the next failure.
	batchFails.Store(false)
	for _, err := range heartbeatAll(ctx, t, b, agents) {
		require.NoError(t, err)
	}
	batchFails.Store(true)
	started := make(chan struct{}, len(agents))
	allStarted := make(chan struct{})
	setFallback(func(ctx context.Context) error {
		started <- struct{}{}
		select {
		case <-allStarted:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	for _, id := range agents {
		go func() {
			errs <- b.Heartbeat(ctx, id, dbtime.Now())
		}()
	}
	for range agents {
		_ = testutil.RequireReceive(ctx, t, started)
	}
	close(allStarted)
	for range agents {
		require.NoError(t, testutil.RequireReceive(ctx, t, errs))
	}
}

func TestBatcher_NoFallbackOnShutdown(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	store := dbmock.NewMockStore(gomock.NewController(t))
	agents := []uuid.UUID{uuid.New(), uuid.New()}
	started := make(chan struct{}, 1)

	// The batch is in flight when shutdown begins. No per-agent writes
	// may follow, so batchOf(1) has no expectation.
	store.EXPECT().BatchUpdateWorkspaceAgentHeartbeats(gomock.Any(), batchOf(len(agents))).
		DoAndReturn(func(ctx context.Context, _ database.BatchUpdateWorkspaceAgentHeartbeatsParams) error {
			started <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}).Times(1)

	b := agentheartbeat.New(ctx, store, uuid.New(),
		agentheartbeat.WithInterval(time.Hour),
		agentheartbeat.WithBatchSize(len(agents)),
		agentheartbeat.WithFlushTimeout(testutil.WaitShort),
		agentheartbeat.WithLogger(testutil.Logger(t)),
	)

	errs := make(chan error, len(agents))
	for _, id := range agents {
		go func() {
			errs <- b.Heartbeat(ctx, id, dbtime.Now())
		}()
	}
	_ = testutil.RequireReceive(ctx, t, started)
	b.Close()
	for range agents {
		err := testutil.RequireReceive(ctx, t, errs)
		require.ErrorIs(t, err, agentheartbeat.ErrClosed)
		require.ErrorIs(t, err, context.Canceled)
	}

	// The monitor treats this as shutdown rather than a write failure.
	err := b.Heartbeat(ctx, uuid.New(), dbtime.Now())
	require.ErrorIs(t, err, agentheartbeat.ErrClosed)
}
