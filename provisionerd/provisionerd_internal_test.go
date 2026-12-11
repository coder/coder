package provisionerd

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionerd/runner"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// Once a shutdown began, a call of a foundation Apply gets the client to
// coderd every time one is offered.
//
// The test is in the package of the daemon because client is not exported.
// Through the exported API a call that gets no client is tried again, so the
// rule shows there only in how long a delivery takes.
func TestServer_client_shutdownWithFoundationRun(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := slogtest.Make(t, nil).Leveled(slog.LevelDebug)
	clientPipe, serverPipe := drpcsdk.MemTransportPipe()
	t.Cleanup(func() {
		_ = clientPipe.Close()
		_ = serverPipe.Close()
	})
	// The daemon gets its client when the test lets it dial.
	dial := make(chan struct{})
	daemon := New(func(ctx context.Context) (proto.DRPCProvisionerDaemonClient, error) {
		select {
		case <-dial:
			return proto.NewDRPCProvisionerDaemonClient(clientPipe), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}, &Options{Logger: logger})
	t.Cleanup(func() { _ = daemon.Close() })

	// The daemon shuts down with no job. Its acquire loop ends.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_ = daemon.Shutdown(canceled, false)
	testutil.TryReceive(ctx, t, daemon.acquireDoneCh)
	// From here on it holds the Apply of a foundation, which is not run.
	daemon.mutex.Lock()
	daemon.activeJob = runner.New(ctx, &proto.AcquiredJob{
		JobId: "job",
		Type: &proto.AcquiredJob_FoundationBuild_{FoundationBuild: &proto.AcquiredJob_FoundationBuild{
			Action:   proto.FoundationBuildAction_FOUNDATION_APPLY,
			Metadata: &sdkproto.Metadata{},
		}},
	}, runner.Options{Logger: logger, Metrics: NewMetrics(nil).Runner})
	daemon.mutex.Unlock()
	// The daemon closes without it.
	defer func() {
		daemon.mutex.Lock()
		defer daemon.mutex.Unlock()
		daemon.activeJob = nil
	}()
	close(dial)

	for range 200 {
		client, ok := daemon.client()
		require.True(t, ok)
		require.NotNil(t, client)
	}
}
