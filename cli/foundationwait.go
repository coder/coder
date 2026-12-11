package cli

import (
	"context"
	"fmt"
	"sync"
	"time"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/provisionerd"
	"github.com/coder/coder/v2/provisionerd/runner"
	"github.com/coder/serpent"
)

// FoundationWaitRecheckInterval is how long after its stop a command asks
// its provisioner daemons again which job they wait for: a daemon may have
// picked a job up as the stop came.
const FoundationWaitRecheckInterval = 5 * time.Second

// secondSignalEndsFoundationWait reports whether a further stop signal ends
// the wait of a command for a foundation Apply or Destroy that one of its
// provisioner daemons runs. It is the one place that decides it:
// NotifyFoundationWaitEnd and FoundationWait follow it.
func secondSignalEndsFoundationWait() bool {
	return true
}

// FirstStopSignal returns a channel that is closed when the command has got
// a stop signal: when one of the two contexts that its stop signals end is
// done.
func FirstStopSignal(stopCtx, interruptCtx context.Context) <-chan struct{} {
	first := make(chan struct{})
	if stopCtx.Err() != nil || interruptCtx.Err() != nil {
		close(first)
		return first
	}
	go func() {
		defer close(first)
		select {
		case <-stopCtx.Done():
		case <-interruptCtx.Done():
		}
	}()
	return first
}

// NotifyFoundationWaitEnd is for a command that is stopping. The context it
// returns is done when the wait for a foundation Apply or Destroy is to
// end: at the next stop signal after the first one, if such a signal ends
// the wait, and with ctx. firstSignal is closed when the command has got
// its first stop signal. A command that something else stopped gets it
// later, and onFirstSignal is called then.
func NotifyFoundationWaitEnd(ctx context.Context, inv *serpent.Invocation, firstSignal <-chan struct{}, onFirstSignal func()) (context.Context, context.CancelFunc) {
	select {
	case <-firstSignal:
		if !secondSignalEndsFoundationWait() {
			return context.WithCancel(ctx)
		}
		return signalNotifyContext(ctx, inv, StopSignals...)
	default:
	}

	end, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-firstSignal:
		case <-end.Done():
			return
		}
		if end.Err() != nil {
			return
		}
		onFirstSignal()
		if !secondSignalEndsFoundationWait() {
			return
		}
		further, stop := signalNotifyContext(end, inv, StopSignals...)
		defer stop()
		<-further.Done()
		cancel()
	}()
	return end, cancel
}

// foundationWaitState is what holds for a foundation Apply or Destroy that
// a command waits for, when the command announces the wait.
type foundationWaitState struct {
	job runner.ShutdownJob
	// resultHeld is set when the build has ended, and its result is on its
	// way to coderd.
	resultHeld bool
	// signaled is set once the command has got a stop signal.
	signaled bool
}

// further reports whether a further stop signal ends the wait.
func (s foundationWaitState) further() bool {
	return s.signaled && secondSignalEndsFoundationWait()
}

// build names the build.
func (s foundationWaitState) build() string {
	return fmt.Sprintf("the %s of foundation %q (build %s)", s.job.Action, s.job.FoundationName, s.job.FoundationBuildID)
}

// line says which foundation Apply or Destroy the command waits for, and
// what a further stop signal does.
func (s foundationWaitState) line() string {
	switch {
	case s.resultHeld && s.further():
		return "Delivering the result of " + s.build() + " to coderd. " +
			"A further stop signal ends the wait: the delivery then has " + provisionerd.DefaultResultDeliveryTimeout.String() +
			", and one more stop signal drops the result with the state in it, but not before the delivery has had " +
			provisionerd.DefaultResultDeliveryMinimum.String() + "."
	case s.resultHeld:
		return "Delivering the result of " + s.build() + " to coderd."
	case s.further():
		return "Waiting for " + s.build() + " to finish. " +
			"A further stop signal ends the wait and kills Terraform: " +
			"the state that Terraform wrote is then saved only if coderd takes the result."
	default:
		return "Waiting for " + s.build() + " to finish."
	}
}

// logMessage is the message of the log line of the announcement.
func (s foundationWaitState) logMessage() string {
	msg := "waiting for a foundation build to finish"
	if s.resultHeld {
		msg = "delivering the result of a foundation build to coderd"
	}
	if s.further() {
		msg += ", a further stop signal ends the wait"
	}
	return msg
}

// endLine says that the wait for the job ends, and what follows: the kill
// of Terraform, unless the build has ended, and the delivery of the result
// to coderd.
func (s foundationWaitState) endLine() string {
	delivery := "A stop signal during the delivery drops the result with the state in it, but not before the delivery has had " +
		provisionerd.DefaultResultDeliveryMinimum.String() + "."
	within := provisionerd.DefaultResultDeliveryTimeout.String()
	if s.resultHeld {
		return "Ending the wait for " + s.build() + ": its result is delivered to coderd within " + within + ". " + delivery
	}
	return "Ending the wait for " + s.build() + ": Terraform is killed, and its result is then delivered to coderd within " + within + ". " + delivery
}

// endLogMessage is the message of the log line of the end of the wait.
func (s foundationWaitState) endLogMessage() string {
	if s.resultHeld {
		return "ending the wait for a foundation build, its result is delivered"
	}
	return "ending the wait for a foundation build, terraform is killed and its result delivered"
}

// logFields are the fields of the log lines of the announcements.
func (s foundationWaitState) logFields() []slog.Field {
	return []slog.Field{
		slog.F("foundation", s.job.FoundationName),
		slog.F("foundation_build_id", s.job.FoundationBuildID),
		slog.F("action", s.job.Action),
		slog.F("job_id", s.job.JobID),
		slog.F("result_held", s.resultHeld),
	}
}

// FoundationWait announces, on the output of a stopping command and in its
// log, each foundation Apply or Destroy that the command waits for: once
// before the command's first stop signal, when a stop that no signal began
// comes first, and once from that signal on.
type FoundationWait struct {
	inv         *serpent.Invocation
	logger      slog.Logger
	firstSignal <-chan struct{}
	// announced holds a foundationWaitKey for each announcement made.
	announced sync.Map
}

// foundationWaitKey is a job, and whether its wait was announced before or
// from the first stop signal.
type foundationWaitKey struct {
	jobID    string
	signaled bool
}

// NewFoundationWait returns a FoundationWait for a command whose first stop
// signal closes firstSignal.
func NewFoundationWait(inv *serpent.Invocation, logger slog.Logger, firstSignal <-chan struct{}) *FoundationWait {
	return &FoundationWait{inv: inv, logger: logger, firstSignal: firstSignal}
}

// WaitsForJob reports whether the daemon runs a job that its shutdown does
// not cancel, and announces the wait for it.
func (w *FoundationWait) WaitsForJob(ctx context.Context, daemon *provisionerd.Server) bool {
	job, waits := daemon.ShutdownJob()
	if waits {
		w.Announce(ctx, job, daemon.ResultHeld())
	}
	return waits
}

// Announce announces the wait for the job, unless it was announced in the
// form that holds now. resultHeld is what provisionerd.Server.ResultHeld
// reports.
func (w *FoundationWait) Announce(ctx context.Context, job runner.ShutdownJob, resultHeld bool) {
	state := foundationWaitState{job: job, resultHeld: resultHeld}
	select {
	case <-w.firstSignal:
		state.signaled = true
	default:
	}
	key := foundationWaitKey{jobID: job.JobID, signaled: state.signaled}
	if _, announced := w.announced.LoadOrStore(key, struct{}{}); announced {
		return
	}
	_, _ = fmt.Fprintln(w.inv.Stdout, cliui.Bold(state.line()))
	w.logger.Warn(ctx, state.logMessage(), state.logFields()...)
}

// WaitEnded reports whether the daemon runs a job that its shutdown does
// not cancel, and announces that the wait for the job ends.
func (w *FoundationWait) WaitEnded(ctx context.Context, daemon *provisionerd.Server) bool {
	job, waits := daemon.ShutdownJob()
	if waits {
		w.AnnounceEnd(ctx, job, daemon.ResultHeld())
	}
	return waits
}

// AnnounceEnd announces that the wait for the job ends, and what follows.
// resultHeld is what provisionerd.Server.ResultHeld reports.
func (w *FoundationWait) AnnounceEnd(ctx context.Context, job runner.ShutdownJob, resultHeld bool) {
	state := foundationWaitState{job: job, resultHeld: resultHeld}
	_, _ = fmt.Fprintln(w.inv.Stdout, cliui.Bold(state.endLine()))
	w.logger.Warn(ctx, state.endLogMessage(), append(state.logFields(),
		slog.F("delivery_minimum", provisionerd.DefaultResultDeliveryMinimum),
		slog.F("delivery_timeout", provisionerd.DefaultResultDeliveryTimeout))...)
}

// CloseProvisionerDaemon closes a provisioner daemon of a command that is
// stopping. While the daemon delivers the result of a foundation Apply or
// Destroy to coderd, a stop signal ends the delivery, but not within its
// first provisionerd.DefaultResultDeliveryMinimum: one that comes within
// that time ends the delivery when it has passed. A daemon that closed with
// such a result that coderd does not have returns a
// provisionerd.ResultNotDeliveredError.
func CloseProvisionerDaemon(inv *serpent.Invocation, daemon *provisionerd.Server) error {
	if !daemon.ShutdownWaitsForJob() {
		return daemon.Close()
	}
	return daemon.CloseWithDeliveryEnd(stopSignalEndsDelivery{inv: inv})
}

// stopSignalEndsDelivery ends the delivery of a closing daemon at a stop
// signal that comes once the delivery has begun. The daemon takes the
// signal once the delivery has had its minimum.
type stopSignalEndsDelivery struct {
	inv *serpent.Invocation
}

// DeliveryBegins implements runner.DeliveryEnd. The delivery outlasts the
// context of the command.
func (s stopSignalEndsDelivery) DeliveryBegins() (context.Context, context.CancelFunc) {
	return signalNotifyContext(context.WithoutCancel(s.inv.Context()), s.inv, StopSignals...)
}
