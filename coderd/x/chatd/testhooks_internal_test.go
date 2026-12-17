package chatd

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWaitUntilIdleForTestLastCleanup(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		first, last := runnerKey{}, runnerKey{RunnerID: uuid.New()}
		manager := &runnerManager{cleaning: map[runnerKey]*runnerRecord{first: nil, last: nil}}
		server := &Server{chatWorker: &chatWorker{manager: manager}}
		results := make(chan error, 2)
		for range cap(results) {
			go func() { results <- WaitUntilIdleForTest(t.Context(), server) }()
		}
		synctest.Wait()
		manager.handleCleanupDone(first)
		synctest.Wait()
		require.Empty(t, results)

		// Both waiters must return without advancing to the fallback tick.
		manager.handleCleanupDone(last)
		synctest.Wait()
		require.Len(t, results, 2)
		require.NoError(t, <-results)
		require.NoError(t, <-results)
	})
}

func TestWaitUntilIdleForTestTimeout(t *testing.T) {
	t.Parallel()

	t.Run("RunnerOpen", func(t *testing.T) {
		t.Parallel()
		server := &Server{chatWorker: &chatWorker{manager: &runnerManager{
			runners: map[runnerKey]*runnerRecord{{}: nil},
		}}}

		ctx, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
		defer cancel()
		require.ErrorIs(t, WaitUntilIdleForTest(ctx, server), context.DeadlineExceeded)
	})

	t.Run("InflightWork", func(t *testing.T) {
		t.Parallel()
		server := &Server{}
		release := make(chan struct{})
		t.Cleanup(func() {
			close(release)
			server.drainInflight()
		})
		require.NoError(t, server.goInflight(func() { <-release }))

		ctx, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
		defer cancel()
		require.ErrorIs(t, WaitUntilIdleForTest(ctx, server), context.DeadlineExceeded)
	})
}
