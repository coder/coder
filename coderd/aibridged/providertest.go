package aibridged

import (
	"context"
	"time"

	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/retry"
)

// ProviderTester checks that an AI provider configuration reaches its
// upstream. A failed test is a result, not an error.
type ProviderTester interface {
	Test(ctx context.Context, provider *proto.AIProvider) *proto.AIProviderTestResult
}

// WatchProviderTests opens a coderd WatchAIProviderTests stream via clientFn,
// runs each delivered test through tester, one at a time, and reports its
// result. The stream is re-established with exponential backoff whenever it
// drops.
//
// It runs until ctx is canceled, then returns ctx.Err().
func WatchProviderTests(
	ctx context.Context,
	clientFn ClientFunc,
	tester ProviderTester,
	logger slog.Logger,
) error {
	if clientFn == nil {
		return xerrors.New("client is required")
	}
	if tester == nil {
		return xerrors.New("tester is required")
	}

	r := retry.New(50*time.Millisecond, 10*time.Second)
	for {
		received, err := watchProviderTestsOnce(ctx, clientFn, tester, logger)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		logger.Warn(ctx, "ai provider test stream ended; reconnecting", slog.Error(err))
		// Only reset the backoff once a test was received, so a stream that
		// opens but fails immediately does not reconnect in a tight loop.
		if received {
			r.Reset()
		}
		if !r.Wait(ctx) {
			return ctx.Err()
		}
	}
}

// watchProviderTestsOnce opens a single WatchAIProviderTests stream and runs
// tests until the stream fails. received reports whether at least one test
// was received before the error.
func watchProviderTestsOnce(ctx context.Context, clientFn ClientFunc, tester ProviderTester, logger slog.Logger) (received bool, err error) {
	// clientFn blocks until the daemon connects to coderd or ctx is canceled.
	c, err := clientFn(ctx)
	if err != nil {
		return false, xerrors.Errorf("get ai-gateway client: %w", err)
	}
	stream, err := c.WatchAIProviderTests(ctx, &proto.WatchAIProviderTestsRequest{})
	if err != nil {
		return false, xerrors.Errorf("open ai provider test stream: %w", err)
	}
	defer func() {
		_ = stream.Close()
	}()

	for {
		test, err := stream.Recv()
		if err != nil {
			return received, xerrors.Errorf("receive ai provider test: %w", err)
		}
		received = true
		result := tester.Test(ctx, test.GetProvider())
		if _, err := c.ReportAIProviderTestResult(ctx, &proto.ReportAIProviderTestResultRequest{
			Id:     test.GetId(),
			Result: result,
		}); err != nil {
			logger.Warn(ctx, "failed to report ai provider test result", slog.Error(err))
		}
	}
}
