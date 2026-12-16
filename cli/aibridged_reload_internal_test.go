//go:build !slim

package cli

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/aibridge"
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

// TestProviderRPCReloaderReloadsDoNotOverlap pins that each reload publishes
// before the next one fetches, so a reload that fetched an older provider set
// can never replace a newer snapshot.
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
			return &proto.GetAIProvidersResponse{}, nil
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

// TestProviderRPCReloaderWaitHonorsContext pins that a caller waiting behind a
// running reload returns when its own context ends, rather than waiting for a
// reload it does not control.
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
