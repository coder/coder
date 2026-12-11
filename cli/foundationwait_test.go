package cli_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli"
	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/provisionerd/runner"
	"github.com/coder/coder/v2/testutil"
)

// The wait for a job is announced once before the command's first stop
// signal, without what a further signal does, and once from that signal on,
// with it.
func TestFoundationWait_Announce(t *testing.T) {
	t.Parallel()

	job := runner.ShutdownJob{
		JobID:             "job",
		FoundationName:    "network",
		FoundationBuildID: "build",
		Action:            "apply",
	}
	for _, tc := range []struct {
		name       string
		resultHeld bool
		// before and after are the lines before and from the first stop
		// signal.
		before, after string
	}{
		{
			name:   "TerraformRuns",
			before: `Waiting for the apply of foundation "network" (build build) to finish.`,
			after: `Waiting for the apply of foundation "network" (build build) to finish. ` +
				"A further stop signal ends the wait and kills Terraform: the state that Terraform wrote is then saved only if coderd takes the result.",
		},
		{
			name:       "ResultHeld",
			resultHeld: true,
			before:     `Delivering the result of the apply of foundation "network" (build build) to coderd.`,
			after: `Delivering the result of the apply of foundation "network" (build build) to coderd. ` +
				"A further stop signal ends the wait: the delivery then has 30s, and one more stop signal drops the result with the state in it, " +
				"but not before the delivery has had 5s.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
			inv, _ := clitest.New(t)
			var stdout bytes.Buffer
			inv.Stdout = &stdout
			firstSignal := make(chan struct{})
			wait := cli.NewFoundationWait(inv, testutil.Logger(t), firstSignal)
			lines := func() []string {
				return strings.Split(strings.TrimSpace(stdout.String()), "\n")
			}

			// A stop that no signal began.
			wait.Announce(ctx, job, tc.resultHeld)
			wait.Announce(ctx, job, tc.resultHeld)
			require.Len(t, lines(), 1)
			require.Contains(t, lines()[0], tc.before)
			require.NotContains(t, lines()[0], "stop signal")

			// The first stop signal.
			close(firstSignal)
			wait.Announce(ctx, job, tc.resultHeld)
			wait.Announce(ctx, job, tc.resultHeld)
			require.Len(t, lines(), 2)
			require.Contains(t, lines()[1], tc.after)
		})
	}
}

// The signal that ends the wait says what follows, by what is so then.
func TestFoundationWait_AnnounceEnd(t *testing.T) {
	t.Parallel()

	job := runner.ShutdownJob{
		JobID:             "job",
		FoundationName:    "network",
		FoundationBuildID: "build",
		Action:            "apply",
	}
	for _, tc := range []struct {
		name       string
		resultHeld bool
		want       string
	}{
		{
			name: "TerraformRuns",
			want: `Ending the wait for the apply of foundation "network" (build build): ` +
				"Terraform is killed, and its result is then delivered to coderd within 30s. " +
				"A stop signal during the delivery drops the result with the state in it, but not before the delivery has had 5s.",
		},
		{
			name:       "ResultHeld",
			resultHeld: true,
			want: `Ending the wait for the apply of foundation "network" (build build): ` +
				"its result is delivered to coderd within 30s. " +
				"A stop signal during the delivery drops the result with the state in it, but not before the delivery has had 5s.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
			inv, _ := clitest.New(t)
			var stdout bytes.Buffer
			inv.Stdout = &stdout
			firstSignal := make(chan struct{})
			close(firstSignal)

			cli.NewFoundationWait(inv, testutil.Logger(t), firstSignal).AnnounceEnd(ctx, job, tc.resultHeld)

			require.Contains(t, stdout.String(), tc.want)
		})
	}
}

// A stop signal ends the wait for a foundation Apply or Destroy only after
// a first one. After a stop that no signal began, the next stop signal is
// the first: the command says what it waits for, and the wait goes on.
func TestNotifyFoundationWaitEnd(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// stoppedBySignal is whether a stop signal began the stop of the
		// command.
		stoppedBySignal bool
	}{
		{name: "StopBySignal", stoppedBySignal: true},
		{name: "StopWithoutSignal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
			// furtherSignal gets what a stop signal does, each time the
			// stop signals are registered.
			furtherSignal := make(chan context.CancelFunc, 1)
			inv, _ := clitest.New(t)
			inv = inv.WithTestSignalNotifyContext(t, func(parent context.Context, _ ...os.Signal) (context.Context, context.CancelFunc) {
				signalCtx, signal := context.WithCancel(parent)
				furtherSignal <- signal
				return signalCtx, signal
			})
			// The stop signals of a command end one of these two.
			stopCtx, stop := context.WithCancel(ctx)
			defer stop()
			interruptCtx, interrupt := context.WithCancel(ctx)
			defer interrupt()
			if tc.stoppedBySignal {
				interrupt()
			}

			saidWhatItWaitsFor := make(chan struct{}, 1)
			endWaitCtx, cancel := cli.NotifyFoundationWaitEnd(ctx, inv, cli.FirstStopSignal(stopCtx, interruptCtx), func() {
				saidWhatItWaitsFor <- struct{}{}
			})
			defer cancel()

			if !tc.stoppedBySignal {
				// No stop signal can end the wait yet.
				require.Empty(t, furtherSignal)
				stop()
				testutil.TryReceive(ctx, t, saidWhatItWaitsFor)
			}
			endWait := testutil.TryReceive(ctx, t, furtherSignal)
			require.NoError(t, endWaitCtx.Err())
			endWait()
			_ = testutil.TryReceive(ctx, t, endWaitCtx.Done())
			require.Empty(t, saidWhatItWaitsFor)
		})
	}
}
