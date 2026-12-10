package chatd

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type stubChatConfigStore struct {
	database.Store
	getUserChatCustomPrompt func(context.Context, uuid.UUID) (string, error)
	getChatAdvisorConfig    func(context.Context) (string, error)
	userPromptCalls         atomic.Int32
	advisorConfigCalls      atomic.Int32
}

func (s *stubChatConfigStore) GetUserChatCustomPrompt(ctx context.Context, userID uuid.UUID) (string, error) {
	s.userPromptCalls.Add(1)
	return s.getUserChatCustomPrompt(ctx, userID)
}

func (s *stubChatConfigStore) GetChatAdvisorConfig(ctx context.Context) (string, error) {
	s.advisorConfigCalls.Add(1)
	return s.getChatAdvisorConfig(ctx)
}

func waitForSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for signal")
	}
}

func TestConfigCache_UserPrompt(t *testing.T) {
	t.Parallel()

	t.Run("NegativeCachingExpiredRefetchAndInvalidate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		clock := quartz.NewMock(t)
		u1, u2 := uuid.New(), uuid.New()
		store := &stubChatConfigStore{}
		store.getUserChatCustomPrompt = func(_ context.Context, id uuid.UUID) (string, error) {
			if id == u1 {
				return "", sql.ErrNoRows
			}
			return fmt.Sprintf("prompt-%d", store.userPromptCalls.Load()), nil
		}
		cache := newChatConfigCache(ctx, store, clock)

		p1, err := cache.UserPrompt(ctx, u1)
		require.NoError(t, err)
		p2, err := cache.UserPrompt(ctx, u1)
		require.NoError(t, err)
		require.Empty(t, p1)
		require.Empty(t, p2)
		require.EqualValues(t, 1, store.userPromptCalls.Load())

		cache.userPrompts.Set(u2, "stale", -time.Second)
		v1, err := cache.UserPrompt(ctx, u2)
		require.NoError(t, err)
		v2, err := cache.UserPrompt(ctx, u2)
		require.NoError(t, err)
		require.Equal(t, "prompt-2", v1)
		require.Equal(t, v1, v2)
		require.EqualValues(t, 2, store.userPromptCalls.Load())

		cache.InvalidateUserPrompt(u2)
		v3, err := cache.UserPrompt(ctx, u2)
		require.NoError(t, err)
		require.NotEqual(t, v1, v3)
		require.EqualValues(t, 3, store.userPromptCalls.Load())
	})

	t.Run("SingleflightCoalescesAndBlocksStaleInFlight", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		userID := uuid.New()
		started, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		store := &stubChatConfigStore{
			getUserChatCustomPrompt: func(context.Context, uuid.UUID) (string, error) {
				once.Do(func() { close(started) })
				<-release
				return "custom prompt", nil
			},
		}
		cache := newChatConfigCache(ctx, store, quartz.NewMock(t))
		const callers = 8
		results, errs := make([]string, callers), make([]error, callers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range callers {
			wg.Go(func() { <-start; results[i], errs[i] = cache.UserPrompt(ctx, userID) })
		}
		close(start)
		waitForSignal(t, started)
		close(release)
		wg.Wait()
		for i := range callers {
			require.NoError(t, errs[i])
			require.Equal(t, "custom prompt", results[i])
		}
		require.EqualValues(t, 1, store.userPromptCalls.Load())

		// Invalidation during in-flight fill blocks stale caching.
		s1, s2, r1, r2 := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
		store2 := &stubChatConfigStore{}
		store2.getUserChatCustomPrompt = func(context.Context, uuid.UUID) (string, error) {
			if store2.userPromptCalls.Load() == 1 {
				close(s1)
				<-r1
				return "stale", nil
			}
			close(s2)
			<-r2
			return "fresh", nil
		}
		cache2 := newChatConfigCache(ctx, store2, quartz.NewMock(t))
		type res struct {
			p   string
			err error
		}
		ch1, ch2 := make(chan res, 1), make(chan res, 1)
		go func() { p, err := cache2.UserPrompt(ctx, userID); ch1 <- res{p, err} }()
		waitForSignal(t, s1)
		cache2.InvalidateUserPrompt(userID)
		go func() { p, err := cache2.UserPrompt(ctx, userID); ch2 <- res{p, err} }()
		waitForSignal(t, s2)
		close(r1)
		first := <-ch1
		require.NoError(t, first.err)
		require.Equal(t, "stale", first.p)
		_, _, ok := cache2.userPrompts.Get(userID)
		require.False(t, ok)
		close(r2)
		second := <-ch2
		require.NoError(t, second.err)
		require.Equal(t, "fresh", second.p)
		third, err := cache2.UserPrompt(ctx, userID)
		require.NoError(t, err)
		require.Equal(t, "fresh", third)
		require.EqualValues(t, 2, store2.userPromptCalls.Load())
	})

	t.Run("CallerAndServerCancellation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		userID := uuid.New()

		// Canceled waiter returns promptly; surviving waiter and subsequent call share the single fill.
		started, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		store := &stubChatConfigStore{
			getUserChatCustomPrompt: func(ctx context.Context, _ uuid.UUID) (string, error) {
				once.Do(func() { close(started) })
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-release:
					return "custom prompt", nil
				}
			},
		}
		cache := newChatConfigCache(ctx, store, quartz.NewMock(t))
		cancelCtx, cancel := context.WithCancel(ctx)
		cancelErrCh, survivorErrCh := make(chan error, 1), make(chan error, 1)
		go func() { _, err := cache.UserPrompt(cancelCtx, userID); cancelErrCh <- err }()
		go func() { _, err := cache.UserPrompt(ctx, userID); survivorErrCh <- err }()
		waitForSignal(t, started)
		cancel()
		require.ErrorIs(t, testutil.RequireReceive(ctx, t, cancelErrCh), context.Canceled)
		close(release)
		require.NoError(t, testutil.RequireReceive(ctx, t, survivorErrCh))
		_, err := cache.UserPrompt(ctx, userID)
		require.NoError(t, err)
		require.EqualValues(t, 1, store.userPromptCalls.Load())

		// Server context cancellation propagates to callers.
		srvStarted := make(chan struct{})
		store2 := &stubChatConfigStore{
			getUserChatCustomPrompt: func(ctx context.Context, _ uuid.UUID) (string, error) {
				close(srvStarted)
				<-ctx.Done()
				return "", ctx.Err()
			},
		}
		srvCtx, srvCancel := context.WithCancel(context.Background())
		defer srvCancel()
		cache2 := newChatConfigCache(srvCtx, store2, quartz.NewMock(t))
		errCh := make(chan error, 1)
		go func() { _, err := cache2.UserPrompt(ctx, userID); errCh <- err }()
		waitForSignal(t, srvStarted)
		srvCancel()
		require.ErrorIs(t, testutil.RequireReceive(ctx, t, errCh), context.Canceled)
	})
}

func TestConfigCache_AdvisorConfig(t *testing.T) {
	t.Parallel()

	t.Run("HitTTLExpiryAndInvalidate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		clock := quartz.NewMock(t)
		store := &stubChatConfigStore{}
		store.getChatAdvisorConfig = func(context.Context) (string, error) {
			return fmt.Sprintf(`{"enabled":true,"max_uses_per_run":%d,"max_output_tokens":16384}`, store.advisorConfigCalls.Load()), nil
		}
		cache := newChatConfigCache(ctx, store, clock)

		c1, err := cache.AdvisorConfig(ctx)
		require.NoError(t, err)
		c2, err := cache.AdvisorConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, c1, c2)
		require.Equal(t, 1, c1.MaxUsesPerRun)
		require.EqualValues(t, 16384, c1.MaxOutputTokens)
		require.EqualValues(t, 1, store.advisorConfigCalls.Load())

		clock.Advance(chatConfigAdvisorConfigTTL).MustWait(ctx)
		c3, err := cache.AdvisorConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, 2, c3.MaxUsesPerRun)

		cache.InvalidateAdvisorConfig()
		c4, err := cache.AdvisorConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, 3, c4.MaxUsesPerRun)
	})

	t.Run("ErrorsNotCachedAndEmptyJSON", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		dbErr := xerrors.New("boom")
		for _, tc := range []struct {
			name    string
			raw     string
			err     error
			wantErr bool
		}{
			{"DBError", "", dbErr, true},
			{"InvalidJSON", "not valid json", nil, true},
			{"EmptyJSON", "{}", nil, false},
		} {
			store := &stubChatConfigStore{getChatAdvisorConfig: func(context.Context) (string, error) { return tc.raw, tc.err }}
			cache := newChatConfigCache(ctx, store, quartz.NewMock(t))
			cfg, err := cache.AdvisorConfig(ctx)
			if tc.wantErr {
				require.Error(t, err, tc.name)
				_, err = cache.AdvisorConfig(ctx)
				require.Error(t, err, tc.name)
				require.EqualValues(t, 2, store.advisorConfigCalls.Load(), tc.name)
			} else {
				require.NoError(t, err, tc.name)
				require.Equal(t, advisorRuntimeConfig{}, cfg, tc.name)
			}
		}
	})

	t.Run("InvalidateBlocksStaleInFlight", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		s1, s2, r1, r2 := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
		store := &stubChatConfigStore{}
		store.getChatAdvisorConfig = func(context.Context) (string, error) {
			if store.advisorConfigCalls.Load() == 1 {
				close(s1)
				<-r1
				return `{"max_uses_per_run":1}`, nil
			}
			close(s2)
			<-r2
			return `{"max_uses_per_run":2}`, nil
		}
		cache := newChatConfigCache(ctx, store, quartz.NewMock(t))
		type res struct {
			cfg advisorRuntimeConfig
			err error
		}
		ch1, ch2 := make(chan res, 1), make(chan res, 1)
		go func() { c, err := cache.AdvisorConfig(ctx); ch1 <- res{c, err} }()
		waitForSignal(t, s1)
		cache.InvalidateAdvisorConfig()
		go func() { c, err := cache.AdvisorConfig(ctx); ch2 <- res{c, err} }()
		waitForSignal(t, s2)
		close(r1)
		first := <-ch1
		require.NoError(t, first.err)
		require.Equal(t, 1, first.cfg.MaxUsesPerRun)
		require.Nil(t, cache.advisorConfig)
		close(r2)
		second := <-ch2
		require.NoError(t, second.err)
		require.Equal(t, 2, second.cfg.MaxUsesPerRun)
		third, err := cache.AdvisorConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, 2, third.MaxUsesPerRun)
		require.EqualValues(t, 2, store.advisorConfigCalls.Load())
	})
}
