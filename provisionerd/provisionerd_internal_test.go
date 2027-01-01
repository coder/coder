package provisionerd

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/testutil"
)

// Job RPCs must get the connected client on the first attempt during
// graceful shutdown. Otherwise each miss costs a retry backoff, and a few
// misses in a row delay reporting the job result by seconds.
func TestJobClientDuringShutdown(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	p := &Server{
		closeContext:   ctx,
		shuttingDownCh: make(chan struct{}),
		clientCh:       make(chan proto.DRPCProvisionerDaemonClient),
	}
	close(p.shuttingDownCh)

	client := proto.NewDRPCProvisionerDaemonClient(nil)
	stop := make(chan struct{})
	served := make(chan struct{})
	go func() {
		defer close(served)
		for {
			select {
			case <-stop:
				return
			case p.clientCh <- client:
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-served
	})

	for range 50 {
		got, ok := p.jobClient(ctx)
		require.True(t, ok)
		require.Equal(t, client, got)
	}
}
