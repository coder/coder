package aibridgedserver_test

import (
	"context"
	"strconv"
	"testing"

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

	t.Run("FirstResultWins", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		dispatcher := aibridgedserver.NewProviderTestDispatcher()
		first, firstStream, _ := watch(ctx, t, dispatcher)
		second, secondStream, _ := watch(ctx, t, dispatcher)

		type dispatched struct {
			result *proto.AIProviderTestResult
			err    error
		}
		var (
			test *proto.AIProviderTest
			done chan dispatched
		)
		// Gateways start watching asynchronously, so retry until one test
		// reaches both of them. Each attempt is named, to skip tests left over
		// from an earlier one.
		attempt := 0
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			attempt++
			provider := &proto.AIProvider{Name: strconv.Itoa(attempt), Keys: []string{"key"}}
			attemptCtx, cancel := context.WithCancel(ctx)
			done = make(chan dispatched, 1)
			go func() {
				result, err := dispatcher.Dispatch(attemptCtx, provider)
				done <- dispatched{result, err}
			}()

			recvCtx, recvCancel := context.WithTimeout(ctx, testutil.IntervalMedium)
			defer recvCancel()
			test = firstStream.receive(recvCtx, provider.GetName())
			other := secondStream.receive(recvCtx, provider.GetName())
			if test != nil && other != nil {
				t.Cleanup(cancel)
				require.Equal(t, test.GetId(), other.GetId())
				return true
			}
			cancel()
			<-done
			return false
		}, testutil.IntervalFast)
		require.Equal(t, []string{"key"}, test.GetProvider().GetKeys())

		report := func(srv *aibridgedserver.Server, status proto.AIProviderTestResult_Status) {
			_, err := srv.ReportAIProviderTestResult(ctx, &proto.ReportAIProviderTestResultRequest{
				Id:     test.GetId(),
				Result: &proto.AIProviderTestResult{Status: status},
			})
			require.NoError(t, err)
		}
		report(second, proto.AIProviderTestResult_CREDENTIALS_REJECTED)
		res := testutil.TryReceive(ctx, t, done)
		require.NoError(t, res.err)
		require.Equal(t, proto.AIProviderTestResult_CREDENTIALS_REJECTED, res.result.GetStatus())

		// A later result for the same test is dropped.
		report(first, proto.AIProviderTestResult_OK)
	})

	t.Run("NoGatewayConnected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		dispatcher := aibridgedserver.NewProviderTestDispatcher()

		_, err := dispatcher.Dispatch(ctx, &proto.AIProvider{})
		require.ErrorIs(t, err, aibridgedserver.ErrNoGatewayConnected)

		// A disconnected gateway no longer counts.
		_, _, disconnect := watch(ctx, t, dispatcher)
		disconnect()
		_, err = dispatcher.Dispatch(ctx, &proto.AIProvider{})
		require.ErrorIs(t, err, aibridgedserver.ErrNoGatewayConnected)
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

// receive returns the test for the named provider, or nil when ctx ends first.
func (s *fakeProviderTestsStream) receive(ctx context.Context, name string) *proto.AIProviderTest {
	for {
		select {
		case test := <-s.sent:
			if test.GetProvider().GetName() == name {
				return test
			}
		case <-ctx.Done():
			return nil
		}
	}
}

func (s *fakeProviderTestsStream) Context() context.Context                { return s.ctx }
func (*fakeProviderTestsStream) MsgSend(drpc.Message, drpc.Encoding) error { return nil }
func (*fakeProviderTestsStream) MsgRecv(drpc.Message, drpc.Encoding) error { return nil }
func (*fakeProviderTestsStream) CloseSend() error                          { return nil }
func (*fakeProviderTestsStream) Close() error                              { return nil }
