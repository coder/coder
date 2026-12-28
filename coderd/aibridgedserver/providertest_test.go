package aibridgedserver_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"storj.io/drpc"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/coder/v2/coderd/aibridgedserver"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestProviderTests(t *testing.T) {
	t.Parallel()

	// watch connects a gateway to the dispatcher. The returned function
	// disconnects it and waits for the stream handler to return.
	watch := func(ctx context.Context, t *testing.T, dispatcher *aibridgedserver.ProviderTestDispatcher) (*aibridgedserver.Server, *fakeProviderTestsStream, func()) {
		t.Helper()
		srv, err := aibridgedserver.NewServer(ctx, aibridgedserver.Options{
			Logger:        slogtest.Make(t, nil),
			Clock:         quartz.NewReal(),
			ProviderTests: dispatcher,
		})
		require.NoError(t, err)

		streamCtx, cancel := context.WithCancel(ctx)
		t.Cleanup(cancel)
		stream := &fakeProviderTestsStream{ctx: streamCtx, sent: make(chan *proto.AIProviderTest, 1)}
		watchErr := make(chan error, 1)
		go func() {
			watchErr <- srv.WatchAIProviderTests(&proto.WatchAIProviderTestsRequest{}, stream)
		}()
		return srv, stream, func() {
			cancel()
			require.NoError(t, testutil.TryReceive(ctx, t, watchErr))
		}
	}

	t.Run("ReportsResult", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		dispatcher := aibridgedserver.NewProviderTestDispatcher()
		srv, stream, _ := watch(ctx, t, dispatcher)

		type dispatched struct {
			result *proto.AIProviderTestResult
			err    error
		}
		done := make(chan dispatched, 1)
		go func() {
			// The gateway starts watching asynchronously, so retry until it
			// can take the test.
			ticker := time.NewTicker(testutil.IntervalFast)
			defer ticker.Stop()
			for {
				result, err := dispatcher.Dispatch(ctx, &proto.AIProvider{Keys: []string{"key"}})
				if !errors.Is(err, aibridgedserver.ErrNoGatewayAvailable) {
					done <- dispatched{result, err}
					return
				}
				select {
				case <-ctx.Done():
					done <- dispatched{nil, ctx.Err()}
					return
				case <-ticker.C:
				}
			}
		}()

		test := testutil.TryReceive(ctx, t, stream.sent)
		require.Equal(t, []string{"key"}, test.GetProvider().GetKeys())

		report := func() {
			_, err := srv.ReportAIProviderTestResult(ctx, &proto.ReportAIProviderTestResultRequest{
				Id:     test.GetId(),
				Result: &proto.AIProviderTestResult{Ok: true, Message: "reached upstream"},
			})
			require.NoError(t, err)
		}
		report()
		res := testutil.TryReceive(ctx, t, done)
		require.NoError(t, res.err)
		require.True(t, res.result.GetOk())
		require.Equal(t, "reached upstream", res.result.GetMessage())

		// Reporting after the test completed is a no-op.
		report()
	})

	t.Run("NoGatewayAvailable", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		dispatcher := aibridgedserver.NewProviderTestDispatcher()

		_, err := dispatcher.Dispatch(ctx, &proto.AIProvider{})
		require.ErrorIs(t, err, aibridgedserver.ErrNoGatewayAvailable)

		// A disconnected gateway no longer counts.
		_, _, disconnect := watch(ctx, t, dispatcher)
		disconnect()
		_, err = dispatcher.Dispatch(ctx, &proto.AIProvider{})
		require.ErrorIs(t, err, aibridgedserver.ErrNoGatewayAvailable)
	})
}

// fakeProviderTestsStream records the tests sent to a gateway.
type fakeProviderTestsStream struct {
	ctx  context.Context
	sent chan *proto.AIProviderTest
}

func (s *fakeProviderTestsStream) Send(test *proto.AIProviderTest) error {
	select {
	case s.sent <- test:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func (s *fakeProviderTestsStream) Context() context.Context                { return s.ctx }
func (*fakeProviderTestsStream) MsgSend(drpc.Message, drpc.Encoding) error { return nil }
func (*fakeProviderTestsStream) MsgRecv(drpc.Message, drpc.Encoding) error { return nil }
func (*fakeProviderTestsStream) CloseSend() error                          { return nil }
func (*fakeProviderTestsStream) Close() error                              { return nil }
