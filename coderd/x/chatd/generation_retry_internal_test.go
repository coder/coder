package chatd //nolint:testpackage // Exercises unexported generation retry helpers.

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestTerminalGeneration(t *testing.T) {
	t.Parallel()

	require.Nil(t, terminalGeneration(nil))

	cause := xerrors.New("boom")
	wrapped := terminalGeneration(cause)
	require.True(t, isTerminalGeneration(wrapped))
	require.ErrorIs(t, wrapped, cause)
	require.ErrorIs(t, wrapped, errTerminalGeneration)
	require.Equal(t, cause.Error(), wrapped.Error())

	require.False(t, isTerminalGeneration(cause))
	require.False(t, isTerminalGeneration(nil))
}

func TestGenerationPhaseBackoff(t *testing.T) {
	t.Parallel()

	require.Equal(t, generationPhaseBaseBackoff, generationPhaseBackoff(0))
	require.Equal(t, 2*generationPhaseBaseBackoff, generationPhaseBackoff(1))
	require.Equal(t, 4*generationPhaseBaseBackoff, generationPhaseBackoff(2))
}

func TestRetryGenerationPhase(t *testing.T) {
	t.Parallel()

	t.Run("SuccessFirstTry", func(t *testing.T) {
		t.Parallel()
		starter, _, _ := newGenerationPhaseTestStarter(t)
		calls := 0
		got, err := retryGenerationPhase(context.Background(), starter, "prepare", func() (int, error) {
			calls++
			return 42, nil
		})
		require.NoError(t, err)
		require.Equal(t, 42, got)
		require.Equal(t, 1, calls)
	})

	t.Run("TerminalShortCircuits", func(t *testing.T) {
		t.Parallel()
		starter, _, _ := newGenerationPhaseTestStarter(t)
		calls := 0
		cause := xerrors.New("deterministic")
		_, err := retryGenerationPhase(context.Background(), starter, "prepare", func() (int, error) {
			calls++
			return 0, terminalGeneration(cause)
		})
		require.ErrorIs(t, err, cause)
		require.True(t, isTerminalGeneration(err))
		require.Equal(t, 1, calls)
	})

	t.Run("ContextCanceledExitsCleanly", func(t *testing.T) {
		t.Parallel()
		starter, _, _ := newGenerationPhaseTestStarter(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		_, err := retryGenerationPhase(ctx, starter, "prepare", func() (int, error) {
			calls++
			return 0, xerrors.New("transient")
		})
		require.ErrorIs(t, err, errTaskExpectedExit)
		require.Equal(t, 1, calls)
	})

	startAsyncRetry := func(t *testing.T, ctx context.Context, starter *taskStarter, clock *quartz.Mock, fn func(call int) (string, error)) (*quartz.Trap, chan phaseRetryResult[string], *int) {
		t.Helper()
		timerTrap := clock.Trap().NewTimer("chatworker", "generation-phase-retry")
		t.Cleanup(timerTrap.Close)
		calls := 0
		done := make(chan phaseRetryResult[string], 1)
		go func() {
			got, err := retryGenerationPhase(ctx, starter, "prepare", func() (string, error) {
				calls++
				return fn(calls)
			})
			done <- phaseRetryResult[string]{value: got, err: err}
		}()
		return timerTrap, done, &calls
	}

	t.Run("RetryThenSuccess", func(t *testing.T) {
		t.Parallel()
		starter, clock, sink := newGenerationPhaseTestStarter(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		timerTrap, done, calls := startAsyncRetry(t, ctx, starter, clock, func(call int) (string, error) {
			if call < 2 {
				return "", xerrors.New("transient")
			}
			return "ok", nil
		})

		timerTrap.MustWait(ctx).MustRelease(ctx)
		clock.Advance(generationPhaseBackoff(0)).MustWait(ctx)
		result := <-done
		require.NoError(t, result.err)
		require.Equal(t, "ok", result.value)
		require.Equal(t, 2, *calls)
		entries := entriesWithMessage(sink, "chat generation phase retrying")
		require.Len(t, entries, 1)
		require.Equal(t, "prepare", sinkFieldValue(t, entries[0].Fields, "phase"))
		require.Equal(t, "1", sinkFieldValue(t, entries[0].Fields, "attempt"))
		require.Equal(t, generationPhaseBackoff(0).String(), sinkFieldValue(t, entries[0].Fields, "delay"))
	})

	t.Run("ExhaustsAndReturnsLastError", func(t *testing.T) {
		t.Parallel()
		starter, clock, _ := newGenerationPhaseTestStarter(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		timerTrap, done, calls := startAsyncRetry(t, ctx, starter, clock, func(call int) (string, error) {
			return "", xerrors.Errorf("attempt %d", call)
		})

		for attempt := range generationPhaseMaxAttempts - 1 {
			timerTrap.MustWait(ctx).MustRelease(ctx)
			clock.Advance(generationPhaseBackoff(attempt)).MustWait(ctx)
		}
		require.EqualError(t, (<-done).err, "attempt 3")
		require.Equal(t, generationPhaseMaxAttempts, *calls)
	})

	t.Run("WaitCancellationExitsCleanly", func(t *testing.T) {
		t.Parallel()
		starter, clock, _ := newGenerationPhaseTestStarter(t)
		ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitLong))
		timerTrap, done, calls := startAsyncRetry(t, ctx, starter, clock, func(int) (string, error) {
			return "", xerrors.New("transient")
		})

		timerTrap.MustWait(ctx).MustRelease(ctx)
		cancel()
		require.ErrorIs(t, (<-done).err, errTaskExpectedExit)
		require.Equal(t, 1, *calls)
	})
}

type phaseRetryResult[T any] struct {
	value T
	err   error
}

func newGenerationPhaseTestStarter(t *testing.T) (*taskStarter, *quartz.Mock, *testutil.FakeSink) {
	t.Helper()
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	sink := testutil.NewFakeSink(t)
	return &taskStarter{opts: chatWorkerOptions{
		Clock:                   clock,
		Logger:                  sink.Logger(),
		TaskRetryInitialBackoff: time.Millisecond,
		TaskRetryMaxBackoff:     time.Millisecond,
	}}, clock, sink
}
