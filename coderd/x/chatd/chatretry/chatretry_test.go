package chatretry_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatretry"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const testMaxRetries = 10

func TestDelay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		attempt int
		want    time.Duration
	}{
		{0, time.Second}, {1, 2 * time.Second}, {2, 4 * time.Second}, {3, 8 * time.Second},
		{4, 16 * time.Second}, {5, 32 * time.Second}, {6, 60 * time.Second}, {100, 60 * time.Second},
	} {
		require.Equal(t, tc.want, chatretry.Delay(tc.attempt), "attempt=%d", tc.attempt)
	}
}

func TestRetry_TransientAndNonRetryable(t *testing.T) {
	t.Parallel()

	t.Run("TransientRecovery", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			failN  int
			err    error
			checks func(*testing.T, error, chatretry.ClassifiedError)
		}{
			{"FirstTry", 0, nil, nil},
			{"ServiceUnavailable", 1, xerrors.New("service unavailable"), nil},
			{"MultipleOverloaded", 3, xerrors.New("overloaded"), nil},
			{"Status500Canceled", 1, xerrors.Errorf("received status 500 from upstream: %w", context.Canceled), nil},
			{"HTTP2ForceClosed", 1, xerrors.New("http2: client connection force closed via ClientConn.Close"), nil},
			{"HealthyParentAttemptCanceled", 1, context.Canceled, func(t *testing.T, rErr error, c chatretry.ClassifiedError) {
				require.ErrorIs(t, rErr, chaterror.ErrProviderTransportReset)
				require.ErrorIs(t, rErr, context.Canceled)
				require.Equal(t, chaterror.ClassifiedError{
					Message: "The AI provider is temporarily unavailable.", Detail: "provider transport reset context canceled",
					Kind: codersdk.ChatErrorKindTimeout, Retryable: true,
				}, c)
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				calls := 0
				var onRetry func(int, error, chatretry.ClassifiedError, time.Duration)
				var retryErr error
				var retryC chatretry.ClassifiedError
				if tc.checks != nil {
					onRetry = func(_ int, e error, c chatretry.ClassifiedError, _ time.Duration) { retryErr, retryC = e, c }
				}
				err := chatretry.Retry(context.Background(), testMaxRetries, func(context.Context) error {
					calls++
					if calls <= tc.failN {
						return tc.err
					}
					return nil
				}, onRetry)
				require.NoError(t, err)
				require.Equal(t, tc.failN+1, calls)
				if tc.checks != nil {
					tc.checks(t, retryErr, retryC)
				}
			})
		}
	})

	t.Run("NonRetryable", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			err        error
			wantKind   codersdk.ChatErrorKind
			wantStatus int
		}{
			{"InvalidAPIKey", xerrors.New("invalid api key"), codersdk.ChatErrorKindAuth, 0},
			{"Status401Canceled", xerrors.Errorf("received status 401 from upstream: %w", context.Canceled), codersdk.ChatErrorKindAuth, 401},
			{"QuotaCanceled", xerrors.Errorf("insufficient_quota: %w", context.Canceled), codersdk.ChatErrorKindUsageLimit, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				calls := 0
				err := chatretry.Retry(context.Background(), testMaxRetries, func(context.Context) error { calls++; return tc.err }, nil)
				require.Error(t, err)
				require.NotErrorIs(t, err, chaterror.ErrProviderTransportReset)
				require.Equal(t, 1, calls)
				c := chaterror.Classify(err)
				require.Equal(t, tc.wantKind, c.Kind)
				require.False(t, c.Retryable)
				require.Equal(t, tc.wantStatus, c.StatusCode)
			})
		}
	})

	t.Run("MaxRetries", func(t *testing.T) {
		t.Parallel()
		for _, maxR := range []int{-1, 0, 1, 2} {
			t.Run(fmt.Sprintf("Max%d", maxR), func(t *testing.T) {
				t.Parallel()
				calls := 0
				err := chatretry.Retry(testutil.Context(t, testutil.WaitMedium), maxR, func(context.Context) error {
					calls++
					return xerrors.New("overloaded")
				}, nil)
				if maxR < 1 {
					require.ErrorContains(t, err, "max retries must be positive")
					require.Zero(t, calls)
					return
				}
				require.ErrorContains(t, err, fmt.Sprintf("max retries (%d) exceeded", maxR))
				require.Equal(t, maxR+1, calls)
			})
		}
	})
}

func TestRetry_CancellationAndCallbacks(t *testing.T) {
	t.Parallel()

	t.Run("ParentCancelAndCause", func(t *testing.T) {
		t.Parallel()
		cause := xerrors.New("retry parent stopped")
		for _, tc := range []struct {
			name     string
			retErr   error
			cancelFn func(context.CancelCauseFunc)
			wantErr  error
		}{
			{"CancelWithContextCanceled", context.Canceled, func(c context.CancelCauseFunc) { c(nil) }, context.Canceled},
			{"CancelWithCause", context.Canceled, func(c context.CancelCauseFunc) { c(cause) }, cause},
			{"CancelDuringRetryableErr", xerrors.New("overloaded"), func(c context.CancelCauseFunc) { c(nil) }, context.Canceled},
		} {
			ctx, cancel := context.WithCancelCause(context.Background())
			calls := 0
			err := chatretry.Retry(ctx, testMaxRetries, func(context.Context) error {
				calls++
				tc.cancelFn(cancel)
				return tc.retErr
			}, nil)
			require.ErrorIs(t, err, tc.wantErr, tc.name)
			require.NotErrorIs(t, err, chaterror.ErrProviderTransportReset, tc.name)
			require.Equal(t, 1, calls, tc.name)
		}
	})

	t.Run("OnRetryArgs", func(t *testing.T) {
		t.Parallel()
		type rec struct {
			attempt    int
			errMsg     string
			classified chatretry.ClassifiedError
			delay      time.Duration
		}
		var recs []rec
		calls := 0
		err := chatretry.Retry(context.Background(), testMaxRetries, func(context.Context) error {
			calls++
			if calls <= 2 {
				return xerrors.New("received status 429 from upstream")
			}
			return nil
		}, func(a int, e error, c chatretry.ClassifiedError, d time.Duration) {
			recs = append(recs, rec{a, e.Error(), c, d})
		})
		require.NoError(t, err)
		wantC := chaterror.Classify(xerrors.New("received status 429 from upstream"))
		require.Equal(t, []rec{
			{1, "received status 429 from upstream", wantC, chatretry.Delay(0)},
			{2, "received status 429 from upstream", wantC, chatretry.Delay(1)},
		}, recs)
	})

	t.Run("RetryAfterFloor", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name            string
			headers         map[string]string
			wantDelay, want time.Duration
		}{
			{"LongerThanBase", map[string]string{"Retry-After": "3"}, 3 * time.Second, 3 * time.Second},
			{"ShorterThanBase", map[string]string{"Retry-After-Ms": "500"}, chatretry.Delay(0), 500 * time.Millisecond},
		} {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var gotC chatretry.ClassifiedError
			var gotD time.Duration
			err := chatretry.Retry(ctx, testMaxRetries, func(context.Context) error {
				return &fantasy.ProviderError{Message: "upstream failed", StatusCode: 429, ResponseHeaders: tc.headers}
			}, func(_ int, _ error, c chatretry.ClassifiedError, d time.Duration) {
				gotC, gotD = c, d
				cancel()
			})
			require.ErrorIs(t, err, context.Canceled, tc.name)
			require.True(t, gotC.Retryable)
			require.Equal(t, tc.want, gotC.RetryAfter)
			require.Equal(t, tc.wantDelay, gotD)
		}
	})
}
