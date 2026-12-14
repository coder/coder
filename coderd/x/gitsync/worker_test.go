package gitsync_test

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/externalauth/gitprovider"
	"github.com/coder/coder/v2/coderd/x/gitsync"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

// testRefresherCfg configures newTestRefresher.
type testRefresherCfg struct {
	resolveBranchPR func(context.Context, string, gitprovider.BranchRef) (*gitprovider.PRRef, error)
	fetchPRStatus   func(context.Context, string, gitprovider.PRRef) (*gitprovider.PRStatus, error)
}

type testRefresherOpt func(*testRefresherCfg)

func withResolveBranchPR(f func(context.Context, string, gitprovider.BranchRef) (*gitprovider.PRRef, error)) testRefresherOpt {
	return func(c *testRefresherCfg) { c.resolveBranchPR = f }
}

// newTestRefresher creates a Refresher backed by mock
// provider/token resolvers. The provider recognizes any origin,
// resolves branches to a canned PR, and returns a canned PRStatus.
func newTestRefresher(t *testing.T, clk quartz.Clock, opts ...testRefresherOpt) *gitsync.Refresher {
	t.Helper()

	cfg := testRefresherCfg{
		resolveBranchPR: func(context.Context, string, gitprovider.BranchRef) (*gitprovider.PRRef, error) {
			return &gitprovider.PRRef{Owner: "o", Repo: "r", Number: 1}, nil
		},
		fetchPRStatus: func(context.Context, string, gitprovider.PRRef) (*gitprovider.PRStatus, error) {
			return &gitprovider.PRStatus{
				State: gitprovider.PRStateOpen,
				DiffStats: gitprovider.DiffStats{
					Additions:    10,
					Deletions:    3,
					ChangedFiles: 2,
				},
			}, nil
		},
	}
	for _, o := range opts {
		o(&cfg)
	}

	prov := &mockProvider{
		parseRepositoryOrigin: func(string) (string, string, string, bool) {
			return "owner", "repo", "https://github.com/owner/repo", true
		},
		parsePullRequestURL: func(raw string) (gitprovider.PRRef, bool) {
			return gitprovider.PRRef{Owner: "owner", Repo: "repo", Number: 1}, raw != ""
		},
		resolveBranchPR:        cfg.resolveBranchPR,
		fetchPullRequestStatus: cfg.fetchPRStatus,
		buildPullRequestURL: func(ref gitprovider.PRRef) string {
			return fmt.Sprintf("https://github.com/%s/%s/pull/%d", ref.Owner, ref.Repo, ref.Number)
		},
	}

	providers := func(context.Context, string) gitprovider.Provider { return prov }
	tokens := func(context.Context, uuid.UUID, string) (*string, error) {
		return new("tok"), nil
	}

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	return gitsync.NewRefresher(providers, tokens, logger, clk)
}

// makeAcquiredRowWithBranch returns an AcquireStaleChatDiffStatusesRow with
// the given branch and a non-empty origin so the Refresher goes through the
// branch-resolution path.
func makeAcquiredRowWithBranch(chatID, ownerID uuid.UUID, branch string) database.AcquireStaleChatDiffStatusesRow {
	return database.AcquireStaleChatDiffStatusesRow{
		ChatID:          chatID,
		GitBranch:       branch,
		GitRemoteOrigin: "https://github.com/owner/repo",
		StaleAt:         time.Now().Add(-time.Minute),
		OwnerID:         ownerID,
	}
}

// tickOnce traps the worker's NewTicker call, starts the worker,
// fires one tick, waits for it to finish by observing the given
// tickDone channel, then shuts the worker down. The tickDone
// channel must be closed when the last expected operation in the
// tick completes. For tests where the tick does nothing (e.g. 0
// stale rows or store error), tickDone should be closed inside
// acquireStaleChatDiffStatuses.
func tickOnce(
	ctx context.Context,
	t *testing.T,
	mClock *quartz.Mock,
	worker *gitsync.Worker,
	tickDone <-chan struct{},
) {
	t.Helper()

	trap := mClock.Trap().NewTicker("gitsync", "worker")
	defer trap.Close()

	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go worker.Start(workerCtx)

	// Wait for the worker to create its ticker.
	trap.MustWait(ctx).MustRelease(ctx)

	// Fire one tick. The waiter resolves when the channel receive
	// completes, not when w.tick() returns, so we use tickDone to
	// know when to proceed.
	_, w := mClock.AdvanceNext()
	w.MustWait(ctx)

	// Wait for the tick's business logic to finish.
	select {
	case <-tickDone:
	case <-ctx.Done():
		t.Fatal("timed out waiting for tick to complete")
	}

	cancel()
	<-worker.Done()
}

func TestWorker_SkipsFreshRows(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	tickDone := make(chan struct{})

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, int32) ([]database.AcquireStaleChatDiffStatusesRow, error) {
			// No stale rows — tick returns immediately.
			close(tickDone)
			return nil, nil
		})

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)
}

func TestWorker_LimitsToNRows(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	var capturedLimit atomic.Int32
	var upsertCount atomic.Int32
	ownerID := uuid.New()
	const numRows = 5
	tickDone := make(chan struct{})

	rows := make([]database.AcquireStaleChatDiffStatusesRow, numRows)
	for i := range rows {
		rows[i] = makeAcquiredRowWithBranch(uuid.New(), ownerID, "feature")
	}

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, limitVal int32) ([]database.AcquireStaleChatDiffStatusesRow, error) {
			capturedLimit.Store(limitVal)
			return rows, nil
		})
	store.EXPECT().UpsertChatDiffStatus(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg database.UpsertChatDiffStatusParams) (database.ChatDiffStatus, error) {
			upsertCount.Add(1)
			return database.ChatDiffStatus{ChatID: arg.ChatID}, nil
		}).Times(numRows)

	pub := func(_ context.Context, _ uuid.UUID, _ codersdk.DiffStatusRef) error {
		if upsertCount.Load() == numRows {
			close(tickDone)
		}
		return nil
	}

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, pub, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)

	// The default batch size is 50.
	assert.Equal(t, int32(50), capturedLimit.Load())
	assert.Equal(t, int32(numRows), upsertCount.Load())
}

func TestWorker_NoPR_RecentMarkStale_BacksOffShort(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	chatID := uuid.New()
	ownerID := uuid.New()

	// When the Refresher returns (nil, nil) AND the row was
	// recently marked stale (updated_at within NoPRRetryWindow),
	// the worker should call BackoffChatDiffStatus with NoPRBackoff
	// so the row is retried quickly.
	tickDone := make(chan struct{})

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	mClock := quartz.NewMock(t)

	row := makeAcquiredRowWithBranch(chatID, ownerID, "feature")
	row.UpdatedAt = mClock.Now() // recently marked stale

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		Return([]database.AcquireStaleChatDiffStatusesRow{row}, nil)
	store.EXPECT().BackoffChatDiffStatus(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg database.BackoffChatDiffStatusParams) error {
			assert.Equal(t, chatID, arg.ChatID)
			expected := mClock.Now().UTC().Add(gitsync.NoPRBackoff)
			assert.WithinDuration(t, expected, arg.StaleAt, time.Second,
				"stale_at should be NoPRBackoff from now")
			close(tickDone)
			return nil
		})

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// ResolveBranchPullRequest returns nil → Refresher returns
	// (nil, nil).
	refresher := newTestRefresher(t, mClock, withResolveBranchPR(
		func(context.Context, string, gitprovider.BranchRef) (*gitprovider.PRRef, error) {
			return nil, nil //nolint:nilnil // Provider contract: nil, nil means no open PR.
		},
	))

	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)
}

func TestWorker_NoPR_OldRow_Skips(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	chatID := uuid.New()
	ownerID := uuid.New()

	// When the Refresher returns (nil, nil) but the row's
	// updated_at is outside the NoPRRetryWindow, the worker should
	// skip the row entirely (no backoff call) and let the 5-minute
	// acquisition lock serve as the natural retry interval.
	tickDone := make(chan struct{})

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	mClock := quartz.NewMock(t)

	row := makeAcquiredRowWithBranch(chatID, ownerID, "feature")
	row.UpdatedAt = mClock.Now().Add(-5 * time.Minute) // old row

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		Return([]database.AcquireStaleChatDiffStatusesRow{row}, nil)
	// BackoffChatDiffStatus should NOT be called.

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	refresher := newTestRefresher(t, mClock, withResolveBranchPR(
		func(context.Context, string, gitprovider.BranchRef) (*gitprovider.PRRef, error) {
			close(tickDone)
			return nil, nil //nolint:nilnil // Provider contract: nil, nil means no open PR.
		},
	))

	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)
}

func TestWorker_NoPR_BoundaryExactWindow_Skips(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	chatID := uuid.New()
	ownerID := uuid.New()

	// When updated_at is exactly NoPRRetryWindow ago, the strict
	// "<" comparison means the row should be skipped (no backoff).
	// This pins the boundary so an accidental change to "<=" is
	// caught.
	tickDone := make(chan struct{})

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	mClock := quartz.NewMock(t)

	row := makeAcquiredRowWithBranch(chatID, ownerID, "feature")
	row.UpdatedAt = mClock.Now().Add(-gitsync.NoPRRetryWindow) // exactly at boundary

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		Return([]database.AcquireStaleChatDiffStatusesRow{row}, nil)
	// BackoffChatDiffStatus should NOT be called.

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	refresher := newTestRefresher(t, mClock, withResolveBranchPR(
		func(context.Context, string, gitprovider.BranchRef) (*gitprovider.PRRef, error) {
			close(tickDone)
			return nil, nil //nolint:nilnil // Provider contract: nil, nil means no open PR.
		},
	))

	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)
}

func TestWorker_NoPR_BackoffError_ContinuesNextRow(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	chat1 := uuid.New()
	chat2 := uuid.New()
	ownerID := uuid.New()

	// Two recent rows, both with no PR. BackoffChatDiffStatus
	// fails for the first row but the second row should still
	// be processed (backoff succeeds).
	var backoffCount atomic.Int32
	tickDone := make(chan struct{})
	var closeOnce sync.Once

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	mClock := quartz.NewMock(t)

	row1 := makeAcquiredRowWithBranch(chat1, ownerID, "no-pr-1")
	row1.UpdatedAt = mClock.Now()
	row2 := makeAcquiredRowWithBranch(chat2, ownerID, "no-pr-2")
	row2.UpdatedAt = mClock.Now()

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		Return([]database.AcquireStaleChatDiffStatusesRow{row1, row2}, nil)
	store.EXPECT().BackoffChatDiffStatus(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg database.BackoffChatDiffStatusParams) error {
			n := backoffCount.Add(1)
			if arg.ChatID == chat1 {
				return xerrors.New("simulated backoff error")
			}
			// Second call succeeds; both rows processed.
			if n >= 2 {
				closeOnce.Do(func() { close(tickDone) })
			}
			return nil
		}).Times(2)

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	refresher := newTestRefresher(t, mClock, withResolveBranchPR(
		func(context.Context, string, gitprovider.BranchRef) (*gitprovider.PRRef, error) {
			return nil, nil //nolint:nilnil // Provider contract: nil, nil means no open PR.
		},
	))

	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)

	assert.Equal(t, int32(2), backoffCount.Load(),
		"both rows should have attempted backoff")
}

func TestWorker_RefresherError_BacksOffRow(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	chat1 := uuid.New()
	chat2 := uuid.New()
	ownerID := uuid.New()

	var upsertCount atomic.Int32
	var publishCount atomic.Int32
	var backoffCount atomic.Int32
	var mu sync.Mutex
	var backoffArgs []database.BackoffChatDiffStatusParams
	tickDone := make(chan struct{})
	var closeOnce sync.Once

	// Two rows processed: one fails (backoff), one succeeds
	// (upsert+publish). Both must finish before we close tickDone.
	var terminalOps atomic.Int32
	signalIfDone := func() {
		if terminalOps.Add(1) == 2 {
			closeOnce.Do(func() { close(tickDone) })
		}
	}

	mClock := quartz.NewMock(t)

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		Return([]database.AcquireStaleChatDiffStatusesRow{
			makeAcquiredRowWithBranch(chat1, ownerID, "fail-branch"),
			makeAcquiredRowWithBranch(chat2, ownerID, "success-branch"),
		}, nil)
	store.EXPECT().BackoffChatDiffStatus(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg database.BackoffChatDiffStatusParams) error {
			backoffCount.Add(1)
			mu.Lock()
			backoffArgs = append(backoffArgs, arg)
			mu.Unlock()
			signalIfDone()
			return nil
		})
	store.EXPECT().UpsertChatDiffStatus(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg database.UpsertChatDiffStatusParams) (database.ChatDiffStatus, error) {
			upsertCount.Add(1)
			return database.ChatDiffStatus{ChatID: arg.ChatID}, nil
		})

	pub := func(_ context.Context, _ uuid.UUID, _ codersdk.DiffStatusRef) error {
		// Only the successful row publishes.
		publishCount.Add(1)
		signalIfDone()
		return nil
	}

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// Fail ResolveBranchPullRequest based on the branch name
	// so the behavior is deterministic regardless of execution
	// order.
	refresher := newTestRefresher(t, mClock, withResolveBranchPR(
		func(_ context.Context, _ string, ref gitprovider.BranchRef) (*gitprovider.PRRef, error) {
			if ref.Branch == "fail-branch" {
				return nil, xerrors.New("simulated provider error")
			}
			return &gitprovider.PRRef{Owner: "o", Repo: "r", Number: 1}, nil
		},
	))

	worker := gitsync.NewWorker(store, refresher, pub, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)

	// BackoffChatDiffStatus was called for the failed row.
	assert.Equal(t, int32(1), backoffCount.Load())
	mu.Lock()
	require.Len(t, backoffArgs, 1)
	assert.Equal(t, chat1, backoffArgs[0].ChatID)
	// stale_at should be approximately clock.Now() + DiffStatusTTL (120s).
	expectedStaleAt := mClock.Now().UTC().Add(gitsync.DiffStatusTTL)
	assert.WithinDuration(t, expectedStaleAt, backoffArgs[0].StaleAt, time.Second)
	mu.Unlock()

	// UpsertChatDiffStatus was called for the successful row.
	assert.Equal(t, int32(1), upsertCount.Load())
	// PublishDiffStatusChange was called only for the successful row.
	assert.Equal(t, int32(1), publishCount.Load())
}

// TestWorker_RateLimitAndRejectedBackoff proves that both a directly
// rate-limited row and a row skipped in the same batch wait for the provider's
// RetryAfter (clamped to [0, one hour]) with distinct per-row jitter, while a
// RejectedError keeps the shorter DiffStatusTTL without jitter.
func TestWorker_RateLimitAndRejectedBackoff(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		retryDelay time.Duration
		minBackoff time.Duration
		rejected   bool
	}{
		{name: "RetryAfter", retryDelay: 30 * time.Minute, minBackoff: 30 * time.Minute},
		{name: "AtOneHourCap", retryDelay: time.Hour, minBackoff: time.Hour},
		{name: "CappedAtOneHour", retryDelay: 24 * time.Hour, minBackoff: time.Hour},
		{name: "MaxDurationCapped", retryDelay: math.MaxInt64, minBackoff: time.Hour},
		{name: "PastRetryAfter", retryDelay: -5 * time.Minute, minBackoff: 0},
		{name: "Rejected", rejected: true, minBackoff: gitsync.DiffStatusTTL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			clock := quartz.NewMock(t)
			ownerID := uuid.New()

			// Same owner and origin with concurrency 1 guarantees the second
			// row takes the in-batch skip path so both error paths are verified.
			// Distinct branches ensure the skip cannot be explained by
			// branch-level deduplication.
			rows := []database.AcquireStaleChatDiffStatusesRow{
				makeAcquiredRowWithBranch(uuid.New(), ownerID, "feature-a"),
				makeAcquiredRowWithBranch(uuid.New(), ownerID, "feature-b"),
			}

			store := dbmock.NewMockStore(gomock.NewController(t))
			store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).Return(rows, nil)
			var backoffs []database.BackoffChatDiffStatusParams
			tickDone := make(chan struct{})
			store.EXPECT().BackoffChatDiffStatus(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, arg database.BackoffChatDiffStatusParams) error {
					backoffs = append(backoffs, arg)
					if len(backoffs) == len(rows) {
						close(tickDone)
					}
					return nil
				},
			).Times(len(rows))

			var calls atomic.Int32
			provider := &mockProvider{
				parseRepositoryOrigin: func(string) (string, string, string, bool) {
					return "owner", "repo", rows[0].GitRemoteOrigin, true
				},
				resolveBranchPR: func(context.Context, string, gitprovider.BranchRef) (*gitprovider.PRRef, error) {
					calls.Add(1)
					if tc.rejected {
						return nil, gitprovider.RejectedError("permission denied")
					}
					return nil, &gitprovider.RateLimitError{RetryAfter: clock.Now().Add(tc.retryDelay)}
				},
			}

			providers := func(context.Context, string) gitprovider.Provider {
				return provider
			}
			tokens := func(context.Context, uuid.UUID, string) (*string, error) {
				return new("test-token"), nil
			}

			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
			refresher := gitsync.NewRefresher(
				providers,
				tokens,
				logger,
				clock,
				gitsync.WithConcurrency(1),
			)
			worker := gitsync.NewWorker(store, refresher, nil, clock, logger)

			tickOnce(ctx, t, clock, worker, tickDone)

			require.Equal(t, int32(1), calls.Load(), "the other row must be skipped within its group")
			require.Len(t, backoffs, len(rows))
			earliest := clock.Now().UTC().Add(tc.minBackoff)
			for i, backoff := range backoffs {
				require.Equal(t, rows[i].ChatID, backoff.ChatID)
				if tc.rejected {
					require.Equal(t, earliest, backoff.StaleAt)
					continue
				}

				require.WithinRange(t, backoff.StaleAt, earliest,
					earliest.Add(gitsync.DiffStatusTTL-time.Nanosecond))
			}
			if !tc.rejected {
				require.NotEqual(t, backoffs[0].StaleAt, backoffs[1].StaleAt,
					"each rate-limited row must get its own jitter")
			}
		})
	}
}

func TestWorker_UpsertError_ContinuesNextRow(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	chat1 := uuid.New()
	chat2 := uuid.New()
	ownerID := uuid.New()

	var publishCount atomic.Int32
	tickDone := make(chan struct{})
	var closeOnce sync.Once
	var mu sync.Mutex
	upsertedChatIDs := make(map[uuid.UUID]struct{})

	// We have 2 rows. The upsert for chat1 fails; the upsert
	// for chat2 succeeds and publishes. Because goroutines run
	// concurrently we don't know which finishes last, so we
	// track the total number of "terminal" events (upsert error
	// + publish success) and close tickDone when both have
	// occurred.
	var terminalOps atomic.Int32
	signalIfDone := func() {
		if terminalOps.Add(1) == 2 {
			closeOnce.Do(func() { close(tickDone) })
		}
	}

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		Return([]database.AcquireStaleChatDiffStatusesRow{
			makeAcquiredRowWithBranch(chat1, ownerID, "feature"),
			makeAcquiredRowWithBranch(chat2, ownerID, "feature"),
		}, nil)
	store.EXPECT().UpsertChatDiffStatus(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg database.UpsertChatDiffStatusParams) (database.ChatDiffStatus, error) {
			if arg.ChatID == chat1 {
				// Terminal event for the failing row.
				signalIfDone()
				return database.ChatDiffStatus{}, xerrors.New("db write error")
			}
			mu.Lock()
			upsertedChatIDs[arg.ChatID] = struct{}{}
			mu.Unlock()
			return database.ChatDiffStatus{ChatID: arg.ChatID}, nil
		}).Times(2)

	pub := func(_ context.Context, _ uuid.UUID, _ codersdk.DiffStatusRef) error {
		publishCount.Add(1)
		// Terminal event for the successful row.
		signalIfDone()
		return nil
	}

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, pub, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)

	mu.Lock()
	_, gotChat2 := upsertedChatIDs[chat2]
	mu.Unlock()
	assert.True(t, gotChat2, "chat2 should have been upserted")
	assert.Equal(t, int32(1), publishCount.Load())
}

func TestWorker_RespectsShutdown(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		Return(nil, nil).AnyTimes()

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	trap := mClock.Trap().NewTicker("gitsync", "worker")
	defer trap.Close()

	workerCtx, cancel := context.WithCancel(ctx)
	go worker.Start(workerCtx)

	// Wait for ticker creation so the worker is running.
	trap.MustWait(ctx).MustRelease(ctx)

	// Cancel immediately.
	cancel()

	select {
	case <-worker.Done():
		// Success — worker shut down.
	case <-ctx.Done():
		t.Fatal("timed out waiting for worker to shut down")
	}
}

func TestWorker_MarkStale_UpsertAndPublish(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	workspaceID := uuid.New()
	ownerID := uuid.New()
	chat1 := uuid.New()
	chat2 := uuid.New()

	var mu sync.Mutex
	var upsertRefCalls []database.UpsertChatDiffStatusReferenceParams
	var publishedIDs []uuid.UUID

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().GetChatsByWorkspaceIDs(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, ids []uuid.UUID) ([]database.Chat, error) {
			require.Equal(t, []uuid.UUID{workspaceID}, ids)
			return []database.Chat{
				{ID: chat1, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}},
				{ID: chat2, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}},
			}, nil
		})
	store.EXPECT().GetChatDiffStatusesByChatIDs(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, ids []uuid.UUID) ([]database.ChatDiffStatus, error) {
			require.ElementsMatch(t, []uuid.UUID{chat1, chat2}, ids)
			return []database.ChatDiffStatus{
				{ChatID: chat1, GitRemoteOrigin: "https://github.com/owner/repo", GitBranch: "feature"},
				{ChatID: chat2, GitRemoteOrigin: "https://github.com/owner/repo", GitBranch: "feature"},
			}, nil
		})
	store.EXPECT().UpsertChatDiffStatusReference(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, arg database.UpsertChatDiffStatusReferenceParams) (database.ChatDiffStatus, error) {
		mu.Lock()
		upsertRefCalls = append(upsertRefCalls, arg)
		mu.Unlock()
		return database.ChatDiffStatus{ChatID: arg.ChatID}, nil
	}).Times(2)

	pub := func(_ context.Context, chatID uuid.UUID, _ codersdk.DiffStatusRef) error {
		mu.Lock()
		publishedIDs = append(publishedIDs, chatID)
		mu.Unlock()
		return nil
	}

	mClock := quartz.NewMock(t)
	now := mClock.Now()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, pub, mClock, logger)

	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: workspaceID,
		Branch:      "feature",
		Origin:      "https://github.com/owner/repo",
	})

	mu.Lock()
	defer mu.Unlock()

	require.Len(t, upsertRefCalls, 2)
	for _, call := range upsertRefCalls {
		assert.Equal(t, "feature", call.GitBranch)
		assert.Equal(t, "https://github.com/owner/repo", call.GitRemoteOrigin)
		assert.True(t, call.StaleAt.Before(now),
			"stale_at should be in the past, got %v vs now %v", call.StaleAt, now)
		assert.Equal(t, sql.NullString{}, call.Url)
	}

	require.Len(t, publishedIDs, 2)
	assert.ElementsMatch(t, []uuid.UUID{chat1, chat2}, publishedIDs)
}

func TestWorker_MarkStale_NoMatchingChats(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	workspaceID := uuid.New()

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().GetChatsByWorkspaceIDs(gomock.Any(), gomock.Any()).
		Return(nil, nil)

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: workspaceID,
		Branch:      "main",
		Origin:      "https://github.com/x/y",
	})
}

func TestWorker_MarkStale_UpsertFails_ContinuesNext(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	workspaceID := uuid.New()
	ownerID := uuid.New()
	chat1 := uuid.New()
	chat2 := uuid.New()

	var publishCount atomic.Int32

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().GetChatsByWorkspaceIDs(gomock.Any(), gomock.Any()).
		Return([]database.Chat{
			{ID: chat1, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}},
			{ID: chat2, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}},
		}, nil)
	store.EXPECT().GetChatDiffStatusesByChatIDs(gomock.Any(), gomock.Any()).
		Return([]database.ChatDiffStatus{
			{ChatID: chat1, GitRemoteOrigin: "https://github.com/a/b", GitBranch: "dev"},
			{ChatID: chat2, GitRemoteOrigin: "https://github.com/a/b", GitBranch: "dev"},
		}, nil)
	store.EXPECT().UpsertChatDiffStatusReference(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg database.UpsertChatDiffStatusReferenceParams) (database.ChatDiffStatus, error) {
			if arg.ChatID == chat1 {
				return database.ChatDiffStatus{}, xerrors.New("upsert ref error")
			}
			return database.ChatDiffStatus{ChatID: arg.ChatID}, nil
		}).Times(2)

	pub := func(_ context.Context, _ uuid.UUID, _ codersdk.DiffStatusRef) error {
		publishCount.Add(1)
		return nil
	}

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, pub, mClock, logger)

	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: workspaceID,
		Branch:      "dev",
		Origin:      "https://github.com/a/b",
	})

	assert.Equal(t, int32(1), publishCount.Load())
}

func TestWorker_MarkStale_GetChatsByWorkspaceIDsFails(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().GetChatsByWorkspaceIDs(gomock.Any(), gomock.Any()).
		Return(nil, xerrors.New("db error"))

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: uuid.New(),
		Branch:      "main",
		Origin:      "https://github.com/x/y",
	})
}

func TestWorker_TickStoreError(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	tickDone := make(chan struct{})

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, int32) ([]database.AcquireStaleChatDiffStatusesRow, error) {
			close(tickDone)
			return nil, xerrors.New("database unavailable")
		})

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)
}

func TestWorker_MarkStale_EmptyBranchOrOrigin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		branch string
		origin string
	}{
		{"both empty", "", ""},
		{"branch empty", "", "https://github.com/x/y"},
		{"origin empty", "main", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			ctrl := gomock.NewController(t)
			store := dbmock.NewMockStore(ctrl)

			mClock := quartz.NewMock(t)
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
			refresher := newTestRefresher(t, mClock)
			worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

			worker.MarkStale(ctx, gitsync.MarkStaleParams{
				WorkspaceID: uuid.New(),
				Branch:      tc.branch,
				Origin:      tc.origin,
			})
		})
	}
}

func TestWorker_MarkStale_StripsOriginCredentials(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		origin string
		want   string
	}{
		{"token as user", "https://ghp_abc@github.com/o/r.git", "https://github.com/o/r.git"},
		{"user and password", "http://oauth2:tok@git.example.com:8080/o/r.git", "http://git.example.com:8080/o/r.git"},
		{"no credentials", "https://github.com/o/r.git", "https://github.com/o/r.git"},
		{"at sign in path", "https://github.com/o/r@v1", "https://github.com/o/r@v1"},
		{"ssh URL keeps user", "ssh://git@github.com/o/r.git", "ssh://git@github.com/o/r.git"},
		{"scp-style ssh", "git@github.com:o/r.git", "git@github.com:o/r.git"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			ctrl := gomock.NewController(t)
			store := dbmock.NewMockStore(ctrl)

			chatID := uuid.New()
			workspaceID := uuid.New()
			store.EXPECT().GetChatByID(gomock.Any(), chatID).Return(database.Chat{ID: chatID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}}, nil)
			var stored string
			store.EXPECT().UpsertChatDiffStatusReference(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, arg database.UpsertChatDiffStatusReferenceParams) (database.ChatDiffStatus, error) {
				stored = arg.GitRemoteOrigin
				return database.ChatDiffStatus{ChatID: arg.ChatID}, nil
			})

			mClock := quartz.NewMock(t)
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
			worker := gitsync.NewWorker(store, newTestRefresher(t, mClock), nil, mClock, logger)

			worker.MarkStale(ctx, gitsync.MarkStaleParams{
				WorkspaceID: workspaceID,
				Branch:      "main",
				Origin:      tc.origin,
				ChatID:      chatID,
			})

			require.Equal(t, tc.want, stored)
		})
	}
}

func TestWorker_MarkStale_WithChatID(t *testing.T) {
	t.Parallel()

	callerWorkspace := uuid.New()

	tests := []struct {
		name       string
		chat       func(id uuid.UUID) (database.Chat, error)
		wantUpdate bool
	}{
		{
			name: "SameWorkspace",
			chat: func(id uuid.UUID) (database.Chat, error) {
				return database.Chat{ID: id, WorkspaceID: uuid.NullUUID{UUID: callerWorkspace, Valid: true}}, nil
			},
			wantUpdate: true,
		},
		{
			name: "OtherWorkspace",
			chat: func(id uuid.UUID) (database.Chat, error) {
				return database.Chat{ID: id, WorkspaceID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}, nil
			},
		},
		{
			name: "NoWorkspace",
			chat: func(id uuid.UUID) (database.Chat, error) {
				return database.Chat{ID: id}, nil
			},
		},
		{
			name: "ChatNotFound",
			chat: func(uuid.UUID) (database.Chat, error) {
				return database.Chat{}, sql.ErrNoRows
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			targetChat := uuid.New()

			var mu sync.Mutex
			var upsertRefCalls []database.UpsertChatDiffStatusReferenceParams
			var publishedIDs []uuid.UUID

			ctrl := gomock.NewController(t)
			store := dbmock.NewMockStore(ctrl)

			// GetChatsByWorkspaceIDs should NOT be called when a specific chat ID is provided.
			store.EXPECT().GetChatsByWorkspaceIDs(gomock.Any(), gomock.Any()).Times(0)
			store.EXPECT().GetChatByID(gomock.Any(), targetChat).Return(tt.chat(targetChat))
			store.EXPECT().UpsertChatDiffStatusReference(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, arg database.UpsertChatDiffStatusReferenceParams) (database.ChatDiffStatus, error) {
				mu.Lock()
				upsertRefCalls = append(upsertRefCalls, arg)
				mu.Unlock()
				return database.ChatDiffStatus{ChatID: arg.ChatID}, nil
			}).AnyTimes()

			pub := func(_ context.Context, chatID uuid.UUID, _ codersdk.DiffStatusRef) error {
				mu.Lock()
				publishedIDs = append(publishedIDs, chatID)
				mu.Unlock()
				return nil
			}

			mClock := quartz.NewMock(t)
			now := mClock.Now()
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
			refresher := newTestRefresher(t, mClock)
			worker := gitsync.NewWorker(store, refresher, pub, mClock, logger)

			worker.MarkStale(ctx, gitsync.MarkStaleParams{
				WorkspaceID: callerWorkspace,
				Branch:      "my-branch",
				Origin:      "https://github.com/org/repo",
				ChatID:      targetChat,
			})

			mu.Lock()
			defer mu.Unlock()

			if !tt.wantUpdate {
				assert.Empty(t, upsertRefCalls)
				assert.Empty(t, publishedIDs)
				return
			}

			require.Len(t, upsertRefCalls, 1)
			assert.Equal(t, targetChat, upsertRefCalls[0].ChatID)
			assert.Equal(t, "my-branch", upsertRefCalls[0].GitBranch)
			assert.Equal(t, "https://github.com/org/repo", upsertRefCalls[0].GitRemoteOrigin)
			assert.True(t, upsertRefCalls[0].StaleAt.Before(now),
				"stale_at should be in the past, got %v vs now %v", upsertRefCalls[0].StaleAt, now)

			require.Len(t, publishedIDs, 1)
			assert.Equal(t, targetChat, publishedIDs[0])
		})
	}
}

func TestWorker_MarkStale_SubagentChatID_UsesRootChat(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	db, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	_ = dbgen.ChatProvider(t, db, database.ChatProvider{})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:        "test-model",
		ContextLimit: 100000,
	})
	newWorkspace := func() uuid.UUID {
		tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		tpl := dbgen.Template(t, db, database.Template{
			CreatedBy:       user.ID,
			OrganizationID:  org.ID,
			ActiveVersionID: tv.ID,
		})
		return dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
			TemplateID:     tpl.ID,
		}).ID
	}
	workspaceID := newWorkspace()
	otherWorkspaceID := newWorkspace()
	boundTo := func(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: true} }

	root := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		WorkspaceID:       boundTo(workspaceID),
		LastModelConfigID: modelCfg.ID,
		Title:             "root",
	})
	child := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		WorkspaceID:       boundTo(workspaceID),
		LastModelConfigID: modelCfg.ID,
		Title:             "child",
		ParentChatID:      uuid.NullUUID{UUID: root.ID, Valid: true},
		RootChatID:        uuid.NullUUID{UUID: root.ID, Valid: true},
	})
	grandchild := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		WorkspaceID:       boundTo(workspaceID),
		LastModelConfigID: modelCfg.ID,
		Title:             "grandchild",
		ParentChatID:      uuid.NullUUID{UUID: child.ID, Valid: true},
		RootChatID:        uuid.NullUUID{UUID: root.ID, Valid: true},
	})

	var publishedIDs []uuid.UUID
	pub := func(_ context.Context, chatID uuid.UUID, _ codersdk.DiffStatusRef) error {
		publishedIDs = append(publishedIDs, chatID)
		return nil
	}

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	worker := gitsync.NewWorker(db, newTestRefresher(t, mClock), pub, mClock, logger)

	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: workspaceID,
		Branch:      "child-branch",
		Origin:      "https://github.com/o/r",
		ChatID:      child.ID,
	})
	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: workspaceID,
		Branch:      "grandchild-branch",
		Origin:      "https://github.com/o/r",
		ChatID:      grandchild.ID,
	})
	// An agent on another workspace must not reach the root through a
	// subagent chat it does not own.
	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: otherWorkspaceID,
		Branch:      "other-workspace-branch",
		Origin:      "https://github.com/o/r",
		ChatID:      child.ID,
	})
	// Rebinding the root leaves the child on the old workspace. The
	// old workspace must not reach the rebound root through the child.
	_, err := db.UpdateChatWorkspaceBinding(ctx, database.UpdateChatWorkspaceBindingParams{
		ID:          root.ID,
		WorkspaceID: boundTo(otherWorkspaceID),
	})
	require.NoError(t, err)
	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: workspaceID,
		Branch:      "stale-binding-branch",
		Origin:      "https://github.com/o/r",
		ChatID:      child.ID,
	})

	statuses, err := db.GetChatDiffStatusesByChatIDs(ctx, []uuid.UUID{root.ID, child.ID, grandchild.ID})
	require.NoError(t, err)
	require.Len(t, statuses, 2)
	branches := make([]string, 0, len(statuses))
	for _, status := range statuses {
		assert.Equal(t, root.ID, status.ChatID)
		branches = append(branches, status.GitBranch)
	}
	assert.ElementsMatch(t, []string{"child-branch", "grandchild-branch"}, branches)
	assert.Equal(t, []uuid.UUID{root.ID, root.ID}, publishedIDs)
}

func TestWorker_MarkStale_NilChatID_Broadcasts(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	workspaceID := uuid.New()
	ownerID := uuid.New()
	chat1 := uuid.New()
	otherBranch := uuid.New()
	otherOrigin := uuid.New()
	noRefs := uuid.New()

	var mu sync.Mutex
	var upsertRefCalls []database.UpsertChatDiffStatusReferenceParams
	var publishedIDs []uuid.UUID

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	// Broadcast path: GetChatsByWorkspaceIDs scopes the query to
	// the workspace directly.
	store.EXPECT().GetChatsByWorkspaceIDs(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, ids []uuid.UUID) ([]database.Chat, error) {
			require.Equal(t, []uuid.UUID{workspaceID}, ids)
			return []database.Chat{
				{ID: chat1, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}},
				{ID: otherBranch, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}},
				{ID: otherOrigin, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}},
				{ID: noRefs, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true}},
			}, nil
		})
	// Only chat1 tracks the reported ref, so only chat1 is upserted.
	store.EXPECT().GetChatDiffStatusesByChatIDs(gomock.Any(), []uuid.UUID{chat1, otherBranch, otherOrigin, noRefs}).
		Return([]database.ChatDiffStatus{
			{ChatID: chat1, GitRemoteOrigin: "https://github.com/org/repo", GitBranch: "main"},
			{ChatID: otherBranch, GitRemoteOrigin: "https://github.com/org/repo", GitBranch: "feature"},
			{ChatID: otherOrigin, GitRemoteOrigin: "https://github.com/org/fork", GitBranch: "main"},
		}, nil)
	store.EXPECT().UpsertChatDiffStatusReference(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, arg database.UpsertChatDiffStatusReferenceParams) (database.ChatDiffStatus, error) {
		mu.Lock()
		upsertRefCalls = append(upsertRefCalls, arg)
		mu.Unlock()
		return database.ChatDiffStatus{ChatID: arg.ChatID}, nil
	}).Times(1)

	pub := func(_ context.Context, chatID uuid.UUID, _ codersdk.DiffStatusRef) error {
		mu.Lock()
		publishedIDs = append(publishedIDs, chatID)
		mu.Unlock()
		return nil
	}

	mClock := quartz.NewMock(t)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := newTestRefresher(t, mClock)
	worker := gitsync.NewWorker(store, refresher, pub, mClock, logger)

	// Zero-value ChatID (uuid.Nil) triggers broadcast.
	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: workspaceID,
		Branch:      "main",
		Origin:      "https://github.com/org/repo",
	})

	mu.Lock()
	defer mu.Unlock()

	require.Len(t, upsertRefCalls, 1)
	assert.Equal(t, chat1, upsertRefCalls[0].ChatID)
	assert.Equal(t, "main", upsertRefCalls[0].GitBranch)

	require.Len(t, publishedIDs, 1)
	assert.Equal(t, chat1, publishedIDs[0])
}

// TestWorker exercises the worker tick against a
// real PostgreSQL database to verify that the SQL queries, foreign key
// constraints, and upsert logic work end-to-end.
func TestWorker(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	// 1. Real database store.
	db, _ := dbtestutil.NewDB(t)

	// 2. Create a user and an organization (FKs for chats).
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})

	// 3. Set up FK chain: ai_providers -> chat_model_configs -> chats.
	_ = dbgen.ChatProvider(t, db, database.ChatProvider{})

	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:        "test-model",
		ContextLimit: 100000,
	})

	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "integration-test",
	})

	// 4. Seed a stale diff status row so the worker picks it up.
	_, err := db.UpsertChatDiffStatusReference(ctx, database.UpsertChatDiffStatusReferenceParams{
		ChatID:          chat.ID,
		GitBranch:       "feature",
		GitRemoteOrigin: "https://github.com/o/r",
		StaleAt:         time.Now().Add(-time.Minute),
		Url:             sql.NullString{},
	})
	require.NoError(t, err)

	// 5. Mock refresher returns a canned PR status.
	mClock := quartz.NewMock(t)
	refresher := newTestRefresher(t, mClock)

	// 6. Track publish calls.
	var publishCount atomic.Int32
	tickDone := make(chan struct{})
	pub := func(_ context.Context, chatID uuid.UUID, _ codersdk.DiffStatusRef) error {
		assert.Equal(t, chat.ID, chatID)
		if publishCount.Add(1) == 1 {
			close(tickDone)
		}
		return nil
	}

	// 7. Create and run the worker for one tick.
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	worker := gitsync.NewWorker(db, refresher, pub, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)

	// 8. Assert publisher was called.
	require.Equal(t, int32(1), publishCount.Load())

	// 9. Read back and verify persisted fields.
	statuses, err := db.GetChatDiffStatusesByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	status := statuses[0]

	// The mock resolveBranchPR returns PRRef{Owner: "o", Repo: "r", Number: 1}
	// and buildPullRequestURL formats it as https://github.com/o/r/pull/1.
	assert.Equal(t, "https://github.com/o/r/pull/1", status.Url.String)
	assert.True(t, status.Url.Valid)
	assert.Equal(t, string(gitprovider.PRStateOpen), status.PullRequestState.String)
	assert.True(t, status.PullRequestState.Valid)
	assert.Equal(t, int32(10), status.Additions)
	assert.Equal(t, int32(3), status.Deletions)
	assert.Equal(t, int32(2), status.ChangedFiles)
	assert.True(t, status.RefreshedAt.Valid, "refreshed_at should be set")
	// The mock clock's Now() + DiffStatusTTL determines stale_at.
	expectedStaleAt := mClock.Now().Add(gitsync.DiffStatusTTL)
	assert.WithinDuration(t, expectedStaleAt, status.StaleAt, time.Second)
}

func TestWorker_MarkStaleRefreshesMergedPR(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})

	templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	template := dbgen.Template(t, db, database.Template{
		CreatedBy:       user.ID,
		OrganizationID:  org.ID,
		ActiveVersionID: templateVersion.ID,
	})

	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OwnerID:        user.ID,
		OrganizationID: org.ID,
		TemplateID:     template.ID,
	})

	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		WorkspaceID:       uuid.NullUUID{UUID: workspace.ID, Valid: true},
		LastModelConfigID: modelCfg.ID,
	})

	ctx := testutil.Context(t, testutil.WaitLong)

	// PostgreSQL stores timestamps at microsecond precision.
	wallNow := time.Now().UTC().Truncate(time.Microsecond)

	// Keep invalidation behind PostgreSQL NOW() despite small clock skew.
	now := wallNow.Add(-time.Minute)
	mClock := quartz.NewMock(t)
	mClock.Set(now)

	prURL := "https://github.com/o/r/pull/1"
	_, err := db.UpsertChatDiffStatus(ctx, database.UpsertChatDiffStatusParams{
		ChatID:           chat.ID,
		GitRemoteOrigin:  "https://github.com/o/r",
		GitBranch:        "feature",
		Url:              sql.NullString{String: prURL, Valid: true},
		PullRequestState: sql.NullString{String: string(gitprovider.PRStateMerged), Valid: true},
		PullRequestTitle: "Original title",
		RefreshedAt:      now,
		StaleAt:          now.Add(gitsync.MergedDiffStatusTTL),
	})
	require.NoError(t, err)

	acquired, err := db.AcquireStaleChatDiffStatuses(ctx, 1)
	require.NoError(t, err)
	require.Empty(t, acquired, "a fresh merged diff-status row must not be acquired")

	refresher := newTestRefresher(t, mClock, func(cfg *testRefresherCfg) {
		cfg.fetchPRStatus = func(context.Context, string, gitprovider.PRRef) (*gitprovider.PRStatus, error) {
			return &gitprovider.PRStatus{
				State:      gitprovider.PRStateMerged,
				HeadBranch: "feature",
				Title:      "Updated title",
			}, nil
		}
	})

	// MarkStale publishes once; the diff-status refresh publishes again.
	const wantPublishes int32 = 2
	tickDone := make(chan struct{})
	var publishCount atomic.Int32
	pub := func(_ context.Context, chatID uuid.UUID, _ codersdk.DiffStatusRef) error {
		assert.Equal(t, chat.ID, chatID)
		if publishCount.Add(1) == wantPublishes {
			close(tickDone)
		}
		return nil
	}
	logger := slogtest.Make(t, nil)
	worker := gitsync.NewWorker(db, refresher, pub, mClock, logger)

	// MarkStale makes the merged diff-status row eligible immediately.
	worker.MarkStale(ctx, gitsync.MarkStaleParams{
		WorkspaceID: workspace.ID,
		ChatID:      chat.ID,
		Origin:      "https://github.com/o/r",
		Branch:      "feature",
	})

	statuses, err := db.GetChatDiffStatusesByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	require.True(t, statuses[0].StaleAt.Before(mClock.Now()))
	assert.Equal(t, prURL, statuses[0].Url.String)
	assert.Equal(t, string(gitprovider.PRStateMerged), statuses[0].PullRequestState.String)
	require.Equal(t, int32(1), publishCount.Load())

	// The next tick updates metadata and sets stale_at using the hourly TTL.
	tickOnce(ctx, t, mClock, worker, tickDone)

	statuses, err = db.GetChatDiffStatusesByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	assert.Equal(t, "Updated title", statuses[0].PullRequestTitle)
	assert.Equal(t, mClock.Now(), statuses[0].RefreshedAt.Time.UTC())
	assert.Equal(t, mClock.Now().Add(gitsync.MergedDiffStatusTTL), statuses[0].StaleAt.UTC())
	require.Equal(t, wantPublishes, publishCount.Load())
}

func TestWorker_RefreshDoesNotReorderPrimary(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	// A real database, because the ordering contract is SQL.
	db, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	_ = dbgen.ChatProvider(t, db, database.ChatProvider{})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:        "test-model",
		ContextLimit: 100000,
	})
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "primary-order",
	})

	// An old ref with a PR, and a newer ref reported later. The newer
	// report must stay primary even after the old ref refreshes.
	_, err := db.UpsertChatDiffStatusReference(ctx, database.UpsertChatDiffStatusReferenceParams{
		ChatID:          chat.ID,
		GitBranch:       "old",
		GitRemoteOrigin: "https://github.com/o/r",
		StaleAt:         time.Now().Add(-2 * time.Minute),
		Url:             sql.NullString{},
	})
	require.NoError(t, err)
	_, err = db.UpsertChatDiffStatusReference(ctx, database.UpsertChatDiffStatusReferenceParams{
		ChatID:          chat.ID,
		GitBranch:       "new",
		GitRemoteOrigin: "https://github.com/o/r",
		StaleAt:         time.Now().Add(time.Hour),
		Url:             sql.NullString{},
	})
	require.NoError(t, err)

	before, err := db.GetChatDiffStatusesByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, before, 2)
	require.Equal(t, []string{"old", "new"}, gitBranches(before), "list follows first report")
	require.Equal(t, "new", db2sdk.PrimaryChatDiffStatus(before).GitBranch)

	mClock := quartz.NewMock(t)
	tickDone := make(chan struct{})
	pub := func(context.Context, uuid.UUID, codersdk.DiffStatusRef) error {
		close(tickDone)
		return nil
	}
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	worker := gitsync.NewWorker(db, newTestRefresher(t, mClock), pub, mClock, logger)
	tickOnce(ctx, t, mClock, worker, tickDone)

	// The refreshed old ref must not steal the primary from the
	// newer report.
	after, err := db.GetChatDiffStatusesByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"old", "new"}, gitBranches(after))
	require.Equal(t, "new", db2sdk.PrimaryChatDiffStatus(after).GitBranch, "refresh must not change the primary")
	require.True(t, after[0].RefreshedAt.Valid, "the old ref was refreshed")

	// A new git report on the old ref makes it the primary, but the
	// list order stays the same.
	_, err = db.UpsertChatDiffStatusReference(ctx, database.UpsertChatDiffStatusReferenceParams{
		ChatID:          chat.ID,
		GitBranch:       "old",
		GitRemoteOrigin: "https://github.com/o/r",
		StaleAt:         time.Now().Add(-time.Minute),
		Url:             sql.NullString{},
	})
	require.NoError(t, err)

	reported, err := db.GetChatDiffStatusesByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"old", "new"}, gitBranches(reported), "a report must not reorder the list")
	require.Equal(t, "old", db2sdk.PrimaryChatDiffStatus(reported).GitBranch, "the newest report is the primary")
}

func gitBranches(statuses []database.ChatDiffStatus) []string {
	branches := make([]string, 0, len(statuses))
	for _, status := range statuses {
		branches = append(branches, status.GitBranch)
	}
	return branches
}

func TestWorker_NoTokenBackoff(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)

	chatID := uuid.New()
	ownerID := uuid.New()

	var mu sync.Mutex
	var backoffArgs []database.BackoffChatDiffStatusParams
	tickDone := make(chan struct{})

	mClock := quartz.NewMock(t)

	ctrl := gomock.NewController(t)
	store := dbmock.NewMockStore(ctrl)

	store.EXPECT().AcquireStaleChatDiffStatuses(gomock.Any(), gomock.Any()).
		Return([]database.AcquireStaleChatDiffStatusesRow{
			makeAcquiredRowWithBranch(chatID, ownerID, "feature"),
		}, nil)
	store.EXPECT().BackoffChatDiffStatus(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg database.BackoffChatDiffStatusParams) error {
			mu.Lock()
			backoffArgs = append(backoffArgs, arg)
			mu.Unlock()
			close(tickDone)
			return nil
		})

	// Token resolver returns empty token → ErrNoTokenAvailable.
	// Provider methods should never be called.
	prov := &mockProvider{}
	providers := func(context.Context, string) gitprovider.Provider { return prov }
	tokens := func(context.Context, uuid.UUID, string) (*string, error) {
		return new(""), nil
	}

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	refresher := gitsync.NewRefresher(providers, tokens, logger, mClock)
	worker := gitsync.NewWorker(store, refresher, nil, mClock, logger)

	tickOnce(ctx, t, mClock, worker, tickDone)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, backoffArgs, 1)
	assert.Equal(t, chatID, backoffArgs[0].ChatID)

	// The backoff should use NoTokenBackoff (10min), not
	// DiffStatusTTL (2min).
	expectedStaleAt := mClock.Now().UTC().Add(gitsync.NoTokenBackoff)
	assert.WithinDuration(t, expectedStaleAt, backoffArgs[0].StaleAt, time.Second)
}
