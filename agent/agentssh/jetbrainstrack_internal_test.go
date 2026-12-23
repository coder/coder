package agentssh

import (
	"testing"

	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"

	"github.com/coder/coder/v2/testutil"
)

// blockingWriteChannel is a gossh.Channel whose Write reports entering, then
// returns only once released, as if the bytes were sent but the caller had
// not yet resumed.
type blockingWriteChannel struct {
	gossh.Channel
	writing chan struct{}
	release chan struct{}
}

func (c *blockingWriteChannel) Write(p []byte) (int, error) {
	close(c.writing)
	<-c.release
	return len(p), nil
}

func (*blockingWriteChannel) Close() error { return nil }

func TestChannelTracker_CloseCountsInFlightWrite(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	ch := &blockingWriteChannel{
		writing: make(chan struct{}),
		release: make(chan struct{}),
	}
	type report struct{ rx, tx int64 }
	reports := make(chan report, 2)
	tracker := &ChannelTracker{
		Channel: ch,
		done: func(rx, tx int64) {
			reports <- report{rx: rx, tx: tx}
		},
	}

	payload := []byte("echo")
	writeErr := make(chan error, 1)
	go func() {
		_, err := tracker.Write(payload)
		writeErr <- err
	}()
	testutil.TryReceive(ctx, t, ch.writing)

	require.NoError(t, tracker.Close())
	require.NoError(t, tracker.Close())
	select {
	case r := <-reports:
		t.Fatalf("reported %+v before the in-flight write finished", r)
	default:
	}

	close(ch.release)
	require.NoError(t, testutil.TryReceive(ctx, t, writeErr))
	r := testutil.TryReceive(ctx, t, reports)
	require.Equal(t, report{rx: 0, tx: int64(len(payload))}, r)
	select {
	case r := <-reports:
		t.Fatalf("reported twice, second report %+v", r)
	default:
	}
}
