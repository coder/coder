package runner

import (
	"context"
	"errors"
	"runtime"
	"time"

	"storj.io/drpc/drpcerr"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/retry"
)

// A foundation build outlasts lost contact with coderd. An update that
// fails does not fail the job: Terraform runs to its end, the log lines and
// the result are held, and both are sent once coderd answers again. An
// error answer from coderd counts as lost contact, but for the answer
// proto.ErrCodeResultRefused to a result: that result is dropped. What is
// held is in memory and ends with the runner.

// maxHeldLogBytes is the size of the output of the log lines that a
// foundation build holds for coderd, which is what coderd stores for one
// job. Lines beyond it are dropped.
const maxHeldLogBytes = 1 << 20

// forwardCancel asks the provisioner to cancel the request that is running
// once the job is canceled. In a foundation build it also asks it to kill
// what the request runs once coderd has ended the build. It returns when
// done is closed. Once its request has ended, it sets nothing and sends
// nothing.
func (r *Runner) forwardCancel(done <-chan struct{}) {
	// requestEnded reports whether done is closed. A select takes any case
	// that is ready, so the cancel and the kill look at it first.
	requestEnded := func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	canceled := r.notCanceled.Done()
	for {
		select {
		case <-done:
			return
		case <-r.notStopped.Done():
			return
		case <-canceled:
			if requestEnded() {
				return
			}
			// Once is enough.
			canceled = nil
			r.cancelSent.Store(true)
			r.sendCancel(&sdkproto.CancelRequest{})
		case <-r.killed:
			if requestEnded() {
				return
			}
			r.killSent.Store(true)
			r.sendCancel(&sdkproto.CancelRequest{Kill: true})
			return
		}
	}
}

// sendCancel sends the cancel to the provisioner. The request that runs
// ends by itself or with the session when the cancel does not arrive.
func (r *Runner) sendCancel(cancel *sdkproto.CancelRequest) {
	err := r.session.Send(&sdkproto.Request{Type: &sdkproto.Request_Cancel{Cancel: cancel}})
	if err != nil {
		r.logger.Debug(r.notStopped, "send cancel to the provisioner", slog.F("kill", cancel.GetKill()), slog.Error(err))
	}
}

// terraformKilled reports whether the provisioner was asked for something
// that kills Terraform: a kill, or on Windows, which has no interrupt, a
// cancel.
func (r *Runner) terraformKilled() bool {
	return r.killSent.Load() || (r.cancelSent.Load() && runtime.GOOS == "windows")
}

// foundationHeartbeat is heartbeatRoutine for a foundation build. It goes on
// after an update that failed and after a cancel, until the result is sent.
// Each beat is an update with the log lines that are held. When coderd
// answers the lines with an error, the beat sends a second update without
// them, so that a cancel and the end of the build are read.
func (r *Runner) foundationHeartbeat(ctx context.Context) {
	ctx, span := r.startTrace(ctx, tracing.FuncName())
	defer span.End()

	ticker := time.NewTicker(r.updateInterval)
	defer ticker.Stop()

	inContact := true
	for {
		select {
		case <-r.Done():
			return
		case <-r.notStopped.Done():
			return
		case <-ticker.C:
		}

		r.contactMutex.Lock()
		logs := r.takeQueuedLogs()
		err := r.sendFoundationLogsLocked(ctx, logs)
		var linesErr error
		warnLines := false
		if len(logs) > 0 && err != nil && !lostContact(err) && !errors.Is(err, errUpdateSkipped) {
			// The lines are held again and go with the next beat.
			linesErr = err
			warnLines = !r.linesRefused
			r.linesRefused = true
			err = r.sendFoundationLogsLocked(ctx, nil)
		}
		r.contactMutex.Unlock()

		if r.notStopped.Err() != nil {
			// The runner is stopped: nothing goes on.
			return
		}
		if warnLines {
			r.logger.Warn(ctx, "coderd answered the log lines of the foundation build with an error, sending them again", slog.Error(linesErr))
		}
		select {
		case <-r.resultSet:
			// The delivery of the result writes the lines on contact.
			continue
		default:
		}

		switch {
		case errors.Is(err, errUpdateSkipped):
		case err != nil && inContact:
			inContact = false
			r.logger.Warn(ctx, "coderd does not answer, the foundation build goes on", slog.Error(err))
		case err == nil && !inContact:
			inContact = true
			r.logger.Info(ctx, "coderd answers again")
		}
	}
}

// updateFoundationLocked asks coderd for an update of a foundation build.
// The caller holds r.contactMutex. r.mutex is not held while coderd is
// asked, so the log lines of the build are taken in meanwhile. Every answer
// is read for a cancel and for the end of the build.
func (r *Runner) updateFoundationLocked(ctx context.Context, u *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
	r.mutex.Lock()
	okToSend := r.okToSend
	r.mutex.Unlock()
	if !okToSend {
		return nil, errUpdateSkipped
	}

	resp, err := r.sender.UpdateJob(ctx, u)
	if err != nil {
		return nil, err
	}
	switch {
	case resp.GetStop():
		// coderd has ended the build. The provisioner kills what it runs,
		// and the runner sends what comes back.
		r.killOnce.Do(func() {
			r.logger.Info(ctx, "coderd ended the build, asking the provisioner to kill what it runs")
			close(r.killed)
		})
	case resp.GetCanceled():
		// The provisioner is asked to cancel once, and is waited for:
		// nothing fails the job on a timer.
		if r.notCanceled.Err() == nil {
			r.logger.Info(ctx, "attempting graceful cancellation")
		}
		r.Cancel()
	}
	return resp, nil
}

// holdLogLineLocked counts a log line of a foundation build among those
// held for coderd, and reports whether there is room for it. The caller
// holds r.mutex.
func (r *Runner) holdLogLineLocked(ctx context.Context, log *proto.Log) bool {
	if r.heldLogBytes+len(log.GetOutput()) > maxHeldLogBytes {
		if !r.logLinesDropped {
			r.logLinesDropped = true
			r.logger.Warn(ctx, "dropping log lines of the foundation build, too many wait for coderd")
		}
		return false
	}
	r.heldLogBytes += len(log.GetOutput())
	return true
}

// tryFlushFoundationLogs sends the log lines that are held, unless coderd is
// being sent something already. The heartbeat and the delivery of the result
// send what it leaves. It returns when coderd has answered, so the build
// itself does not call it.
func (r *Runner) tryFlushFoundationLogs(ctx context.Context) {
	if !r.contactMutex.TryLock() {
		return
	}
	defer r.contactMutex.Unlock()
	err := r.flushFoundationLogsLocked(ctx)
	if err != nil {
		r.logger.Debug(ctx, "flush queued logs", slog.Error(err))
	}
}

// flushFoundationLogsLocked sends the log lines that are held, if there are
// any. The caller holds r.contactMutex.
func (r *Runner) flushFoundationLogsLocked(ctx context.Context) error {
	logs := r.takeQueuedLogs()
	if len(logs) == 0 {
		return nil
	}
	return r.sendFoundationLogsLocked(ctx, logs)
}

// takeQueuedLogs empties the queue of log lines and returns what it held.
func (r *Runner) takeQueuedLogs() []*proto.Log {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.flushLogsTimer != nil {
		r.flushLogsTimer.Stop()
	}
	logs := r.queuedLogs
	r.queuedLogs = make([]*proto.Log, 0)
	return logs
}

// sendFoundationLogsLocked sends an update with the log lines, which may be
// none. Lines that could not be sent are held again, before those that came
// since. Every path that sends lines goes through here, so this is where
// r.linesRefused ends. The caller holds r.contactMutex.
func (r *Runner) sendFoundationLogsLocked(ctx context.Context, logs []*proto.Log) error {
	_, err := r.update(ctx, &proto.UpdateJobRequest{
		JobId: r.job.JobId,
		Logs:  logs,
	})
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if err != nil {
		r.queuedLogs = append(logs, r.queuedLogs...)
		return err
	}
	if len(logs) > 0 {
		r.linesRefused = false
	}
	for _, log := range logs {
		r.heldLogBytes -= len(log.GetOutput())
	}
	return nil
}

// resultResendWarnInterval is the time between two warnings about a result
// that is being sent again.
const resultResendWarnInterval = time.Minute

// resultResend counts the tries of a result that coderd did not take.
type resultResend struct {
	tries      int
	lastWarned time.Time
}

// failed counts a try that failed at the time now. It reports whether the
// try is logged as a warning: the first one is, and after it one in every
// resultResendWarnInterval.
func (s *resultResend) failed(now time.Time) bool {
	s.tries++
	if s.tries > 1 && now.Sub(s.lastWarned) < resultResendWarnInterval {
		return false
	}
	s.lastWarned = now
	return true
}

// deliverFoundationResult sends the result of a foundation build, after the
// log lines that are held, until coderd has it or the runner is stopped. A
// result that coderd does not take is sent again and is never replaced by a
// failure. One that coderd answers with proto.ErrCodeResultRefused is
// dropped.
func (r *Runner) deliverFoundationResult(ctx context.Context, completedJob *proto.CompletedJob, failedJob *proto.FailedJob) {
	var resend resultResend
	for retrier := retry.New(25*time.Millisecond, 5*time.Second); retrier.Wait(ctx); {
		err := r.tryDeliverFoundationResult(ctx, completedJob, failedJob)
		if err == nil || ctx.Err() != nil {
			// With the runner stopped, the result is not sent again.
			return
		}
		warn := resend.failed(time.Now())
		if resultRefused(err) {
			r.logger.Error(ctx, "coderd refused the result of the foundation build, dropping it",
				slog.Error(err), slog.F("tries", resend.tries))
			return
		}
		logResult := r.logger.Debug
		if warn {
			logResult = r.logger.Warn
		}
		logResult(ctx, "coderd did not take the result of the foundation build, sending it again",
			slog.Error(err), slog.F("tries", resend.tries))
	}
}

// lostContact reports whether the error of a call to coderd says that no
// answer came. Any other error is an answer of coderd.
func lostContact(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// resultRefused reports whether coderd answered a result with
// proto.ErrCodeResultRefused.
func resultRefused(err error) bool {
	return drpcerr.Code(err) == proto.ErrCodeResultRefused
}

// tryDeliverFoundationResult sends the log lines that are held and then the
// result, once. It returns nil once coderd has the result. The build is done
// then, and also when coderd refused the result with
// proto.ErrCodeResultRefused.
func (r *Runner) tryDeliverFoundationResult(ctx context.Context, completedJob *proto.CompletedJob, failedJob *proto.FailedJob) error {
	r.contactMutex.Lock()
	defer r.contactMutex.Unlock()

	// The log lines come before the result. With no contact neither is
	// sent, and with an error answer to the lines the result still is.
	err := r.flushFoundationLogsLocked(ctx)
	if lostContact(err) {
		return err
	}

	if failedJob != nil {
		err = r.sender.FailJob(ctx, failedJob)
	} else {
		err = r.sender.CompleteJob(ctx, completedJob)
	}
	if err != nil && !resultRefused(err) {
		return err
	}

	// Set before r.contactMutex is released, so no update follows the
	// result.
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.okToSend {
		r.okToSend = false
		close(r.done)
	}
	return err
}
