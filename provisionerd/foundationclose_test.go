package provisionerd_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/provisionerd"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionerd/runner"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// signalEnd ends the delivery of a closing daemon at a signal that comes
// once the delivery has begun, as a stop signal does in the commands.
type signalEnd struct {
	// began is closed when the delivery begins.
	began chan struct{}
	// beganAt is when the delivery began. It is set before began is
	// closed.
	beganAt time.Time

	mu     sync.Mutex // Protects following.
	cancel context.CancelFunc
}

func newSignalEnd() *signalEnd {
	return &signalEnd{began: make(chan struct{})}
}

func (s *signalEnd) DeliveryBegins() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	s.beganAt = time.Now()
	close(s.began)
	return ctx, cancel
}

// signal ends the delivery if it has begun.
func (s *signalEnd) signal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

// endAtBegin ends the delivery as it begins, as a stop signal that comes
// then does.
type endAtBegin struct {
	// began is closed when the delivery begins.
	began chan struct{}
}

func (e endAtBegin) DeliveryBegins() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	close(e.began)
	return ctx, cancel
}

// A daemon that closes delivers the result of a foundation Apply that it
// holds: the one that the provisioner returns for the kill, and one that
// was on its way before. The provisioner's answer and the delivery each
// have a time of their own, which these tests set. None of them waits for
// such a time but where it says so.
func TestFoundationBuild_CloseDelivery(t *testing.T) {
	t.Parallel()

	const (
		dropped         = "coderd does not have the result of the foundation build, dropping it with the state that Terraform wrote"
		goesOn          = "coderd does not answer, the foundation build goes on"
		sentAgain       = "coderd did not take the result of the foundation build, sending it again"
		killNotAnswered = "the provisioner did not answer the kill in time, the daemon fails the foundation build without the state that Terraform wrote"
		closing         = "closing provisionerd"
	)
	// closeAsync closes the daemon and returns where the error of the
	// close arrives. end may be nil.
	closeAsync := func(end runner.DeliveryEnd, daemon *provisionerd.Server) <-chan error {
		closed := make(chan error, 1)
		go func() {
			closed <- daemon.CloseWithDeliveryEnd(end)
		}()
		return closed
	}
	// killedApply answers the kill of the daemon with the state.
	killedApply := func(ctx context.Context, t *testing.T, provisioner *contactProvisioner) {
		t.Helper()
		testutil.TryReceive(ctx, t, provisioner.killed)
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{Error: "killed", State: []byte("partial state")})
	}
	notDelivered := provisionerd.ResultNotDeliveredError{Job: runner.ShutdownJob{
		JobID:             "job",
		FoundationName:    "network",
		FoundationBuildID: "build",
		Action:            "apply",
	}}

	// coderd takes its time over the result of the killed Apply, and gets
	// that time.
	t.Run("ResultAnsweredLate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			options.ResultDeliveryTimeout = testutil.WaitSuperLong
		})

		coderd.holdResults()
		closed := closeAsync(nil, daemon)
		killedApply(ctx, t, provisioner)
		testutil.TryReceive(ctx, t, coderd.resultArrived)
		coderd.releaseResults()

		require.NoError(t, testutil.TryReceive(ctx, t, closed))
		requireProto(t, failedApply("killed", "partial state", true), testutil.TryReceive(ctx, t, coderd.taken))
	})

	// coderd does not answer the result. After the time for the delivery
	// the result is dropped: the close has an error that names the build,
	// and no line says that the build goes on or that the result is sent
	// again.
	t.Run("ResultNotAnswered", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		drops, goingOn, resends := newLogRecorder(dropped), newLogRecorder(goesOn), newLogRecorder(sentAgain)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			// The test waits for this time.
			options.ResultDeliveryTimeout = testutil.IntervalSlow
		}, drops, goingOn, resends)

		coderd.holdResults()
		closed := closeAsync(nil, daemon)
		killedApply(ctx, t, provisioner)

		require.Equal(t, notDelivered, testutil.TryReceive(ctx, t, closed))
		// The text of the error names the build.
		require.EqualError(t, notDelivered, `coderd does not have the result of the apply of foundation "network" (build build): `+
			"the state that Terraform wrote is dropped with it")
		require.Empty(t, coderd.sentResults())
		entries := drops.recorded()
		require.Len(t, entries, 1)
		require.Equal(t, slog.LevelWarn, entries[0].Level)
		require.Empty(t, goingOn.recorded())
		require.Empty(t, resends.recorded())
	})

	// A signal during the delivery ends it once the delivery has had its
	// minimum, before its whole time.
	t.Run("DeliveryEnded", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			// The test waits for this time.
			options.ResultDeliveryMinimum = testutil.IntervalSlow
			options.ResultDeliveryTimeout = testutil.WaitSuperLong
		})

		coderd.holdResults()
		end := newSignalEnd()
		closed := closeAsync(end, daemon)
		killedApply(ctx, t, provisioner)
		testutil.TryReceive(ctx, t, end.began)
		end.signal()

		require.Equal(t, notDelivered, testutil.TryReceive(ctx, t, closed))
		require.GreaterOrEqual(t, time.Since(end.beganAt), testutil.IntervalSlow)
		require.Empty(t, coderd.sentResults())
	})

	// A signal that comes when the delivery has had its minimum ends it at
	// once.
	t.Run("DeliveryEndedAfterMinimum", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			// The minimum has passed when the result reaches coderd.
			options.ResultDeliveryMinimum = time.Nanosecond
			options.ResultDeliveryTimeout = testutil.WaitSuperLong
		})

		coderd.holdResults()
		end := newSignalEnd()
		closed := closeAsync(end, daemon)
		killedApply(ctx, t, provisioner)
		testutil.TryReceive(ctx, t, end.began)
		testutil.TryReceive(ctx, t, coderd.resultArrived)
		end.signal()

		require.Equal(t, notDelivered, testutil.TryReceive(ctx, t, closed))
		require.Empty(t, coderd.sentResults())
	})

	// A signal that comes as the delivery begins does not end it within its
	// minimum: coderd takes the result then, and the close has no error.
	t.Run("EndWithinMinimum", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			options.ResultDeliveryMinimum = testutil.WaitSuperLong
			options.ResultDeliveryTimeout = testutil.WaitSuperLong
		})

		coderd.holdResults()
		end := endAtBegin{began: make(chan struct{})}
		closed := closeAsync(end, daemon)
		killedApply(ctx, t, provisioner)
		testutil.TryReceive(ctx, t, end.began)
		testutil.TryReceive(ctx, t, coderd.resultArrived)
		coderd.releaseResults()

		require.NoError(t, testutil.TryReceive(ctx, t, closed))
		requireProto(t, failedApply("killed", "partial state", true), testutil.TryReceive(ctx, t, coderd.taken))
	})

	// A signal during the kill's wait, before the delivery began, ends
	// nothing: the result is delivered with its state.
	t.Run("SignalBeforeDelivery", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			options.KillOnCloseTimeout = testutil.WaitSuperLong
			// A signal that counted would end the delivery as it begins.
			options.ResultDeliveryMinimum = time.Nanosecond
			options.ResultDeliveryTimeout = testutil.WaitSuperLong
		})

		end := newSignalEnd()
		closed := closeAsync(end, daemon)
		testutil.TryReceive(ctx, t, provisioner.killed)
		end.signal()
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{Error: "killed", State: []byte("partial state")})

		require.NoError(t, testutil.TryReceive(ctx, t, closed))
		requireProto(t, failedApply("killed", "partial state", true), testutil.TryReceive(ctx, t, coderd.taken))
	})

	// The Apply had finished and its result was on its way when the daemon
	// closed. Nothing is killed, and coderd gets the result.
	t.Run("FinishedApplyOnItsWay", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		closes := newLogRecorder(closing)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			options.ResultDeliveryTimeout = testutil.WaitSuperLong
		}, closes)

		coderd.holdResults()
		require.False(t, daemon.ResultHeld())
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})
		testutil.TryReceive(ctx, t, coderd.resultArrived)
		require.True(t, daemon.ResultHeld())
		closed := closeAsync(nil, daemon)
		// The daemon closes while coderd has not answered.
		testutil.Eventually(ctx, t, func(context.Context) bool {
			return len(closes.recorded()) == 1
		}, testutil.IntervalFast)
		coderd.releaseResults()

		require.NoError(t, testutil.TryReceive(ctx, t, closed))
		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.Empty(t, provisioner.kills())
	})

	// The provisioner answers the kill when the daemon has waited for it,
	// within the time for the answer. The result is delivered with the
	// state.
	t.Run("KillAnsweredLate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			options.KillOnCloseTimeout = testutil.WaitSuperLong
		})

		closed := closeAsync(nil, daemon)
		testutil.TryReceive(ctx, t, provisioner.killed)
		// The daemon is waiting: its beats go on while the provisioner
		// has not answered.
		coderd.awaitUpdates(ctx, 3, anyUpdate)
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{Error: "killed", State: []byte("partial state")})

		require.NoError(t, testutil.TryReceive(ctx, t, closed))
		requireProto(t, failedApply("killed", "partial state", true), testutil.TryReceive(ctx, t, coderd.taken))
		require.Equal(t, []bool{true}, provisioner.kills())
	})

	// The provisioner does not answer the kill within its time. The daemon
	// fails the build itself, with the mark and no state, and warns once.
	// A beat that coderd had not answered then writes no line that the
	// build goes on.
	t.Run("KillNotAnswered", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		goingOn, notAnswered := newLogRecorder(goesOn), newLogRecorder(killNotAnswered)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			// The test waits for this time.
			options.KillOnCloseTimeout = testutil.IntervalSlow
		}, goingOn, notAnswered)

		held := coderd.expectUpdates(1, anyUpdate)
		coderd.hold(anyUpdate)
		testutil.TryReceive(ctx, t, held.arrived)
		require.NoError(t, daemon.Close())
		require.Empty(t, goingOn.recorded())
		entries := notAnswered.recorded()
		require.Len(t, entries, 1)
		require.Equal(t, slog.LevelWarn, entries[0].Level)
		fields := logFields(entries[0])
		require.Equal(t, "network", fields["foundation"])
		require.Equal(t, "apply", fields["action"])
		require.Equal(t, testutil.IntervalSlow.String(), fields["timeout"])
		requireProto(t, &proto.FailedJob{
			JobId: "job",
			Error: "provisioner daemon was shutdown gracefully",
			Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
				TerraformKilled: true,
			}},
		}, testutil.TryReceive(ctx, t, coderd.taken))
		require.Contains(t, provisioner.kills(), true)
	})
}
