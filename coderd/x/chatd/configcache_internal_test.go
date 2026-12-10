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

	userPromptCalls    atomic.Int32
	advisorConfigCalls atomic.Int32
}

func (s *stubChatConfigStore) GetUserChatCustomPrompt(ctx context.Context, userID uuid.UUID) (string, error) {
	s.userPromptCalls.Add(1)
	if s.getUserChatCustomPrompt == nil {
		panic("unexpected GetUserChatCustomPrompt call")
	}
	return s.getUserChatCustomPrompt(ctx, userID)
}

func (s *stubChatConfigStore) GetChatAdvisorConfig(ctx context.Context) (string, error) {
	s.advisorConfigCalls.Add(1)
	if s.getChatAdvisorConfig == nil {
		panic("unexpected GetChatAdvisorConfig call")
	}
	return s.getChatAdvisorConfig(ctx)
}

func newTestConfigCache(t *testing.T, wait time.Duration) (context.Context, *quartz.Mock, *stubChatConfigStore, *chatConfigCache) {
	t.Helper()
	ctx := testutil.Context(t, wait)
	clock := quartz.NewMock(t)
	store := &stubChatConfigStore{}
	return ctx, clock, store, newChatConfigCache(ctx, store, clock)
}

func waitForSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()

	select {
	case <-ch:
	case <-time.After(testutil.WaitShort):
		t.Fatal("timed out waiting for signal")
	}
}

func waitForErr(t *testing.T, ch <-chan error, msg string) error {
	t.Helper()

	select {
	case err := <-ch:
		return err
	case <-time.After(testutil.WaitShort):
		t.Fatal(msg)
		return nil
	}
}

func TestConfigCache_UserPrompt(t *testing.T) {
	t.Parallel()

	t.Run("NegativeCaching", func(t *testing.T) {
		t.Parallel()
		ctx, _, store, cache := newTestConfigCache(t, testutil.WaitShort)
		userID := uuid.New()
		store.getUserChatCustomPrompt = func(context.Context, uuid.UUID) (string, error) {
			return "", sql.ErrNoRows
		}

		first, err := cache.UserPrompt(ctx, userID)
		require.NoError(t, err)
		second, err := cache.UserPrompt(ctx, userID)
		require.NoError(t, err)

		require.Empty(t, first)
		require.Empty(t, second)
		require.Equal(t, int32(1), store.userPromptCalls.Load())
	})

	t.Run("ExpiredEntryRefetches", func(t *testing.T) {
		t.Parallel()
		ctx, _, store, cache := newTestConfigCache(t, testutil.WaitShort)
		userID := uuid.New()
		store.getUserChatCustomPrompt = func(context.Context, uuid.UUID) (string, error) {
			return fmt.Sprintf("prompt-%d", store.userPromptCalls.Load()), nil
		}
		cache.userPrompts.Set(userID, "stale", -time.Second)

		first, err := cache.UserPrompt(ctx, userID)
		require.NoError(t, err)
		second, err := cache.UserPrompt(ctx, userID)
		require.NoError(t, err)

		require.Equal(t, "prompt-1", first)
		require.Equal(t, first, second)
		require.Equal(t, int32(1), store.userPromptCalls.Load())
	})

	t.Run("Invalidate", func(t *testing.T) {
		t.Parallel()
		ctx, _, store, cache := newTestConfigCache(t, testutil.WaitShort)
		userID := uuid.New()
		store.getUserChatCustomPrompt = func(context.Context, uuid.UUID) (string, error) {
			return fmt.Sprintf("prompt-%d", store.userPromptCalls.Load()), nil
		}

		first, err := cache.UserPrompt(ctx, userID)
		require.NoError(t, err)
		cache.InvalidateUserPrompt(userID)
		second, err := cache.UserPrompt(ctx, userID)
		require.NoError(t, err)

		require.NotEqual(t, first, second)
		require.Equal(t, int32(2), store.userPromptCalls.Load())
	})

	t.Run("Singleflight", func(t *testing.T) {
		t.Parallel()
		ctx, _, store, cache := newTestConfigCache(t, testutil.WaitMedium)
		userID := uuid.New()
		const prompt = "custom prompt"
		fetchStarted := make(chan struct{})
		releaseFetch := make(chan struct{})
		var startedOnce sync.Once
		store.getUserChatCustomPrompt = func(context.Context, uuid.UUID) (string, error) {
			startedOnce.Do(func() { close(fetchStarted) })
			<-releaseFetch
			return prompt, nil
		}

		const callers = 8
		results := make([]string, callers)
		errs := make([]error, callers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range callers {
			wg.Go(func() {
				<-start
				results[i], errs[i] = cache.UserPrompt(ctx, userID)
			})
		}

		close(start)
		waitForSignal(t, fetchStarted)
		close(releaseFetch)
		wg.Wait()

		for i := range callers {
			require.NoError(t, errs[i])
			require.Equal(t, prompt, results[i])
		}
		require.Equal(t, int32(1), store.userPromptCalls.Load())
	})
}

// TestConfigCache_InvalidateBlocksStaleInFlight guards against the
// invalidation-during-singleflight race for both user prompts and advisor
// config: a stale in-flight fill started before invalidation must not re-cache
// its pre-update value.
func TestConfigCache_InvalidateBlocksStaleInFlight(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		wireStore    func(store *stubChatConfigStore, firstStarted, secondStarted, releaseFirst, releaseSecond chan struct{})
		fetch        func(ctx context.Context, cache *chatConfigCache) (any, error)
		invalidate   func(cache *chatConfigCache)
		assertUncach func(t *testing.T, cache *chatConfigCache)
		storeCalls   func(store *stubChatConfigStore) int32
		wantFirst    any
		wantSecond   any
	}{
		{
			name: "UserPrompt",
			wireStore: func(store *stubChatConfigStore, firstStarted, secondStarted, releaseFirst, releaseSecond chan struct{}) {
				store.getUserChatCustomPrompt = func(context.Context, uuid.UUID) (string, error) {
					switch call := store.userPromptCalls.Load(); call {
					case 1:
						close(firstStarted)
						<-releaseFirst
						return "stale prompt", nil
					case 2:
						close(secondStarted)
						<-releaseSecond
						return "fresh prompt", nil
					default:
						return "", xerrors.Errorf("unexpected user prompt call %d", call)
					}
				}
			},
			fetch: func(ctx context.Context, cache *chatConfigCache) (any, error) {
				return cache.UserPrompt(ctx, uuid.Nil)
			},
			invalidate: func(cache *chatConfigCache) {
				cache.InvalidateUserPrompt(uuid.Nil)
			},
			assertUncach: func(t *testing.T, cache *chatConfigCache) {
				_, _, ok := cache.userPrompts.Get(uuid.Nil)
				require.False(t, ok)
			},
			storeCalls: func(store *stubChatConfigStore) int32 {
				return store.userPromptCalls.Load()
			},
			wantFirst:  "stale prompt",
			wantSecond: "fresh prompt",
		},
		{
			name: "AdvisorConfig",
			wireStore: func(store *stubChatConfigStore, firstStarted, secondStarted, releaseFirst, releaseSecond chan struct{}) {
				store.getChatAdvisorConfig = func(context.Context) (string, error) {
					switch call := store.advisorConfigCalls.Load(); call {
					case 1:
						close(firstStarted)
						<-releaseFirst
						return `{"max_uses_per_run":1}`, nil
					case 2:
						close(secondStarted)
						<-releaseSecond
						return `{"max_uses_per_run":2}`, nil
					default:
						return "", xerrors.Errorf("unexpected advisor config call %d", call)
					}
				}
			},
			fetch: func(ctx context.Context, cache *chatConfigCache) (any, error) {
				cfg, err := cache.AdvisorConfig(ctx)
				return cfg.MaxUsesPerRun, err
			},
			invalidate: func(cache *chatConfigCache) {
				cache.InvalidateAdvisorConfig()
			},
			assertUncach: func(t *testing.T, cache *chatConfigCache) {
				require.Nil(t, cache.advisorConfig,
					"stale fill must not re-cache after invalidation")
			},
			storeCalls: func(store *stubChatConfigStore) int32 {
				return store.advisorConfigCalls.Load()
			},
			wantFirst:  1,
			wantSecond: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, _, store, cache := newTestConfigCache(t, testutil.WaitMedium)
			firstStarted := make(chan struct{})
			secondStarted := make(chan struct{})
			releaseFirst := make(chan struct{})
			releaseSecond := make(chan struct{})
			tc.wireStore(store, firstStarted, secondStarted, releaseFirst, releaseSecond)

			type result struct {
				val any
				err error
			}
			startFetch := func() <-chan result {
				ch := make(chan result, 1)
				go func() {
					v, err := tc.fetch(ctx, cache)
					ch <- result{val: v, err: err}
				}()
				return ch
			}

			firstResult := startFetch()
			waitForSignal(t, firstStarted)
			tc.invalidate(cache)

			secondResult := startFetch()
			waitForSignal(t, secondStarted)

			close(releaseFirst)
			first := <-firstResult
			require.NoError(t, first.err)
			require.Equal(t, tc.wantFirst, first.val)
			tc.assertUncach(t, cache)

			close(releaseSecond)
			second := <-secondResult
			require.NoError(t, second.err)
			require.Equal(t, tc.wantSecond, second.val)
			require.Equal(t, int32(2), tc.storeCalls(store))

			third, err := tc.fetch(ctx, cache)
			require.NoError(t, err)
			require.Equal(t, tc.wantSecond, third)
			require.Equal(t, int32(2), tc.storeCalls(store))
		})
	}
}

// TestConfigCache_CallerCancellation verifies the DoChan-based cancellation semantics:
//   - A canceled caller returns immediately without waiting for the
//     shared fill to complete.
//   - One canceled waiter does not poison other coalesced waiters.
//   - Server context cancellation propagates through the fill.
func TestConfigCache_CallerCancellation(t *testing.T) {
	t.Parallel()

	userID := uuid.New()
	setupBlocked := func(store *stubChatConfigStore, started, release chan struct{}) {
		var once sync.Once
		store.getUserChatCustomPrompt = func(ctx context.Context, _ uuid.UUID) (string, error) {
			once.Do(func() { close(started) })
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-release:
				return "custom prompt", nil
			}
		}
	}

	// Test A: A canceled caller stops waiting immediately; the
	// shared fill still completes and populates the cache.
	t.Run("CanceledCallerStopsWaiting/UserPrompt", func(t *testing.T) {
		t.Parallel()
		ctx, _, store, cache := newTestConfigCache(t, testutil.WaitMedium)
		started := make(chan struct{})
		release := make(chan struct{})
		setupBlocked(store, started, release)

		callerCtx, callerCancel := context.WithCancel(ctx)
		errCh := make(chan error, 1)
		go func() {
			_, err := cache.UserPrompt(callerCtx, userID)
			errCh <- err
		}()

		// Wait for the fill to enter the store, then cancel the caller's context.
		waitForSignal(t, started)
		callerCancel()
		require.ErrorIs(t, waitForErr(t, errCh, "canceled caller did not return promptly"), context.Canceled)

		// Release the store so the fill can complete.
		close(release)

		// A fresh call must succeed — either a cache hit or by joining the
		// still-in-flight fill. Only one store call should have occurred.
		_, err := cache.UserPrompt(ctx, userID)
		require.NoError(t, err)
		require.Equal(t, int32(1), store.userPromptCalls.Load())
	})

	// Test B: One canceled waiter does not poison other coalesced
	// waiters sharing the same singleflight entry.
	t.Run("CanceledWaiterDoesNotPoisonOthers/UserPrompt", func(t *testing.T) {
		t.Parallel()
		ctx, _, store, cache := newTestConfigCache(t, testutil.WaitMedium)
		started := make(chan struct{})
		release := make(chan struct{})
		setupBlocked(store, started, release)

		cancelCtx, cancel := context.WithCancel(ctx)
		cancelErrCh := make(chan error, 1)
		survivorErrCh := make(chan error, 1)
		go func() {
			_, err := cache.UserPrompt(cancelCtx, userID)
			cancelErrCh <- err
		}()
		go func() {
			_, err := cache.UserPrompt(ctx, userID)
			survivorErrCh <- err
		}()

		waitForSignal(t, started)
		cancel()
		require.ErrorIs(t, waitForErr(t, cancelErrCh, "canceled caller did not return promptly"), context.Canceled)

		// Release the store; the surviving waiter must receive the successful result.
		close(release)
		require.NoError(t, waitForErr(t, survivorErrCh, "survivor caller did not return"))
		require.Equal(t, int32(1), store.userPromptCalls.Load())
	})

	// Test C: Server context cancellation propagates through the
	// fill, ensuring graceful shutdown behavior is preserved.
	t.Run("ServerCancellation/UserPrompt", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t)
		store := &stubChatConfigStore{}
		started := make(chan struct{})
		var once sync.Once
		store.getUserChatCustomPrompt = func(ctx context.Context, _ uuid.UUID) (string, error) {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return "", ctx.Err()
		}

		serverCtx, serverCancel := context.WithCancel(context.Background())
		defer serverCancel()
		cache := newChatConfigCache(serverCtx, store, clock)

		callerCtx := testutil.Context(t, testutil.WaitMedium)
		errCh := make(chan error, 1)
		go func() {
			_, err := cache.UserPrompt(callerCtx, userID)
			errCh <- err
		}()

		waitForSignal(t, started)
		serverCancel()
		require.ErrorIs(t, waitForErr(t, errCh, "caller did not return after server cancel"), context.Canceled)
	})
}

func TestConfigCache_AdvisorConfig(t *testing.T) {
	t.Parallel()

	t.Run("CacheHit", func(t *testing.T) {
		t.Parallel()
		ctx, _, store, cache := newTestConfigCache(t, testutil.WaitShort)
		store.getChatAdvisorConfig = func(context.Context) (string, error) {
			return `{"enabled":true,"max_uses_per_run":3,"max_output_tokens":16384}`, nil
		}

		first, err := cache.AdvisorConfig(ctx)
		require.NoError(t, err)
		second, err := cache.AdvisorConfig(ctx)
		require.NoError(t, err)

		require.Equal(t, 3, first.MaxUsesPerRun)
		require.Equal(t, int64(16384), first.MaxOutputTokens)
		require.Equal(t, first, second)
		require.Equal(t, int32(1), store.advisorConfigCalls.Load(),
			"second lookup must be served from cache")
	})

	// GetChatAdvisorConfig returns "{}" when the site-config row is
	// absent. That must unmarshal to a zero-value AdvisorConfig rather
	// than a parse error.
	t.Run("EmptyJSONYieldsZeroValue", func(t *testing.T) {
		t.Parallel()
		ctx, _, store, cache := newTestConfigCache(t, testutil.WaitShort)
		store.getChatAdvisorConfig = func(context.Context) (string, error) {
			return "{}", nil
		}

		cfg, err := cache.AdvisorConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, advisorRuntimeConfig{}, cfg)
	})

	// Refetch scenarios: TTL expiry and pubsub-driven invalidation.
	// Without invalidation, an admin writing PUT /api/v2/chats/config/advisor
	// could keep every replica serving stale limits for up to
	// chatConfigAdvisorConfigTTL, which defeats the subscriber in chatd.go.
	for _, tc := range []struct {
		name    string
		trigger func(ctx context.Context, clock *quartz.Mock, cache *chatConfigCache)
		msg     string
	}{
		{
			name: "TTLExpiry",
			trigger: func(ctx context.Context, clock *quartz.Mock, _ *chatConfigCache) {
				clock.Advance(chatConfigAdvisorConfigTTL).MustWait(ctx)
			},
			msg: "TTL expiry must trigger a refetch",
		},
		{
			name: "Invalidate",
			trigger: func(_ context.Context, _ *quartz.Mock, cache *chatConfigCache) {
				cache.InvalidateAdvisorConfig()
			},
			msg: "invalidation must force a refetch without waiting for TTL expiry",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, clock, store, cache := newTestConfigCache(t, testutil.WaitShort)
			store.getChatAdvisorConfig = func(context.Context) (string, error) {
				return fmt.Sprintf(`{"max_uses_per_run":%d}`, store.advisorConfigCalls.Load()), nil
			}

			first, err := cache.AdvisorConfig(ctx)
			require.NoError(t, err)
			tc.trigger(ctx, clock, cache)
			second, err := cache.AdvisorConfig(ctx)
			require.NoError(t, err)

			require.NotEqual(t, first.MaxUsesPerRun, second.MaxUsesPerRun, tc.msg)
			require.Equal(t, int32(2), store.advisorConfigCalls.Load())
		})
	}

	// Error cases must not populate the cache; every call retries.
	dbErr := xerrors.New("boom")
	for _, tc := range []struct {
		name    string
		raw     string
		err     error
		wantErr error
		msg     string
	}{
		{
			name:    "DBErrorNotCached",
			err:     dbErr,
			wantErr: dbErr,
			msg:     "errors must not populate the cache; every call retries",
		},
		{
			name: "InvalidJSONNotCached",
			raw:  "not valid json",
			msg:  "parse errors must not populate the cache; every call retries",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, _, store, cache := newTestConfigCache(t, testutil.WaitShort)
			store.getChatAdvisorConfig = func(context.Context) (string, error) {
				return tc.raw, tc.err
			}

			for range 2 {
				_, err := cache.AdvisorConfig(ctx)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.Error(t, err, "malformed JSON must surface as an error")
				}
			}
			require.Equal(t, int32(2), store.advisorConfigCalls.Load(), tc.msg)
		})
	}
}
