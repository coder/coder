//go:build !slim

package cli

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/aibridge"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/coderd/aibridged"
	"github.com/coder/coder/v2/coderd/aibridged/aibridgedmock"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestProviderRPCReloaderPublication(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		name := "Success"
		if fail {
			name = "Failure"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := aibridgedmock.NewMockDRPCClient(gomock.NewController(t))
			client.EXPECT().GetAIProviders(gomock.Any(), gomock.Any()).Return(&proto.GetAIProvidersResponse{}, nil)
			metrics := aibridged.NewMetrics(prometheus.NewRegistry())
			publishErr := xerrors.New("publish failed")
			called := false
			reloader := NewProviderRPCReloader(func(ctx context.Context, providers []aibridge.Provider) error {
				called = true
				require.Equal(t, t.Context(), ctx)
				require.Empty(t, providers)
				if fail {
					return publishErr
				}
				return nil
			}, func(context.Context) (aibridged.DRPCClient, error) {
				return client, nil
			}, codersdk.AIBridgeConfig{}, slogtest.Make(t, nil), nil, metrics)

			err := reloader.Reload(t.Context())
			require.True(t, called)
			require.Positive(t, promtest.ToFloat64(metrics.ProvidersLastReloadTimestampSeconds))
			if fail {
				require.ErrorIs(t, err, publishErr)
				require.Zero(t, promtest.ToFloat64(metrics.ProvidersLastReloadSuccessTimestampSeconds))
			} else {
				require.NoError(t, err)
				require.Positive(t, promtest.ToFloat64(metrics.ProvidersLastReloadSuccessTimestampSeconds))
			}
		})
	}
}

func TestProviderRPCReloaderPreservesCooldown(t *testing.T) {
	t.Parallel()

	for _, partial := range []bool{false, true} {
		name := "Healthy"
		if partial {
			name = "AnotherProviderFailedToBuild"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			client := aibridgedmock.NewMockDRPCClient(gomock.NewController(t))
			key := "original"
			client.EXPECT().GetAIProviders(gomock.Any(), gomock.Any()).Times(4).DoAndReturn(
				func(context.Context, *proto.GetAIProvidersRequest) (*proto.GetAIProvidersResponse, error) {
					providers := []*proto.AIProvider{{
						Name: "primary", Type: "openai", Enabled: true, Keys: []string{key},
					}}
					if partial {
						providers = append(providers, &proto.AIProvider{
							Name: "broken", Type: "openai", Enabled: true, Keys: []string{"duplicate", "duplicate"},
						})
					}
					return &proto.GetAIProvidersResponse{Providers: providers}, nil
				})
			var active *keypool.Pool
			var publishErr error
			reloader := makeProviderRPCReloader(func(_ context.Context, providers []aibridge.Provider) error {
				if publishErr != nil {
					return publishErr
				}
				require.Len(t, providers, 1)
				active = providers[0].KeyPool()
				return nil
			}, func(context.Context) (aibridged.DRPCClient, error) {
				return client, nil
			}, codersdk.AIBridgeConfig{}, slogtest.Make(t, &slogtest.Options{IgnoreErrors: partial}), nil, nil)

			outcomes, err := reloader.ReloadProviders(t.Context())
			require.NoError(t, err)
			outcomes[0].Name = "caller edit"
			first, poolErr := active.Walker().Next()
			require.Nil(t, poolErr)
			first.MarkTemporary(time.Minute)

			outcomes, err = reloader.ReloadProviders(t.Context())
			require.NoError(t, err)
			require.Equal(t, []keypool.KeyState{keypool.KeyStateTemporary}, active.PoolState())
			require.Equal(t, "primary", outcomes[0].Name)
			if partial {
				require.Equal(t, aibridged.ProviderStatusError, outcomes[1].Status)
				require.Error(t, outcomes[1].Err)
			}

			// A failed publication must not make the rotated key look current.
			key = "rotated"
			publishErr = xerrors.New("publish failed")
			require.ErrorIs(t, reloader.Reload(t.Context()), publishErr)
			publishErr = nil
			require.NoError(t, reloader.Reload(t.Context()))
			rotated, poolErr := active.Walker().Next()
			require.Nil(t, poolErr)
			require.Equal(t, key, rotated.Value())
		})
	}
}

func TestProviderRPCReloaderReloadsDoNotOverlap(t *testing.T) {
	t.Parallel()

	const reloads = 20
	var inReload atomic.Int32
	var overlapped atomic.Bool
	client := aibridgedmock.NewMockDRPCClient(gomock.NewController(t))
	client.EXPECT().GetAIProviders(gomock.Any(), gomock.Any()).Times(reloads).DoAndReturn(
		func(context.Context, *proto.GetAIProvidersRequest) (*proto.GetAIProvidersResponse, error) {
			if inReload.Add(1) > 1 {
				overlapped.Store(true)
			}
			runtime.Gosched()
			// Vary the snapshot so every reload reaches publication.
			return &proto.GetAIProvidersResponse{Providers: []*proto.AIProvider{{Name: uuid.NewString()}}}, nil
		})
	reloader := NewProviderRPCReloader(func(context.Context, []aibridge.Provider) error {
		runtime.Gosched()
		inReload.Add(-1)
		return nil
	}, func(context.Context) (aibridged.DRPCClient, error) {
		return client, nil
	}, codersdk.AIBridgeConfig{}, slogtest.Make(t, nil), nil, nil)

	var wg sync.WaitGroup
	for range reloads {
		wg.Go(func() {
			assert.NoError(t, reloader.Reload(t.Context()))
		})
	}
	wg.Wait()
	require.False(t, overlapped.Load(), "reloads must run one at a time")
}

func TestProviderRPCReloaderWaitHonorsContext(t *testing.T) {
	t.Parallel()

	fetchStarted := make(chan struct{})
	releaseFetch := make(chan struct{})
	client := aibridgedmock.NewMockDRPCClient(gomock.NewController(t))
	client.EXPECT().GetAIProviders(gomock.Any(), gomock.Any()).Times(1).DoAndReturn(
		func(context.Context, *proto.GetAIProvidersRequest) (*proto.GetAIProvidersResponse, error) {
			close(fetchStarted)
			<-releaseFetch
			return &proto.GetAIProvidersResponse{}, nil
		})
	reloader := makeProviderRPCReloader(func(context.Context, []aibridge.Provider) error {
		return nil
	}, func(context.Context) (aibridged.DRPCClient, error) {
		return client, nil
	}, codersdk.AIBridgeConfig{}, slogtest.Make(t, nil), nil, nil)

	runningReloadErr := make(chan error, 1)
	go func() {
		runningReloadErr <- reloader.Reload(t.Context())
	}()
	testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, fetchStarted)

	waitCtx, cancelWait := context.WithCancel(t.Context())
	cancelWait()
	_, err := reloader.ReloadProviders(waitCtx)
	require.ErrorIs(t, err, context.Canceled)

	close(releaseFetch)
	require.NoError(t, testutil.RequireReceive(testutil.Context(t, testutil.WaitShort), t, runningReloadErr))
}
