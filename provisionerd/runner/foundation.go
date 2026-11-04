package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// maxListedPlanChanges bounds how many plan changes a guard error lists, so a
// large plan cannot produce an unreadable job error.
const maxListedPlanChanges = 10

// runFoundationBuild runs a Plan, Apply, or Destroy of a foundation.
//
// Every failure reports how far the build got, so coderd knows which state
// to trust (see proto.StateDisposition):
//   - UNCHANGED: Terraform never started applying, so the input state is
//     still current. Every failed Plan, and anything else that fails
//     before Terraform applies, reports this.
//   - CHECKPOINT: Terraform exited normally, including a failed or gracefully
//     canceled apply, and the provisioner verified the state it returned.
//   - UNKNOWN: anything else, such as a lost provisioner or a forced kill.
//     coderd keeps the stored state and requires reconciliation.
//
// The runner never force-stops a foundation build, so that Terraform always
// gets to exit and its state is reported. See foundationHeartbeatRoutine,
// Fail, and ForceStop.
func (r *Runner) runFoundationBuild(ctx context.Context) (*proto.CompletedJob, *proto.FailedJob) {
	ctx, span := r.startTrace(ctx, tracing.FuncName())
	defer span.End()

	build := r.job.GetFoundationBuild()
	// The Terraform provisioner recognizes a foundation build by the shape
	// of its metadata, so the metadata goes to the provisioner exactly as
	// coderd sent it. Unlike dry runs, no defaults are filled in.
	metadata := build.GetMetadata()

	var applyStage string
	switch build.GetAction() {
	case proto.FoundationBuildAction_FOUNDATION_PLAN:
	case proto.FoundationBuildAction_FOUNDATION_APPLY:
		applyStage = "Applying foundation"
	case proto.FoundationBuildAction_FOUNDATION_DESTROY:
		applyStage = "Destroying foundation"
	default:
		return nil, r.unchangedFoundationBuild(nil, "unknown foundation build action %q; ensure your provisioner daemon is up-to-date", build.GetAction())
	}

	if failed := r.configure(&sdkproto.Config{}); failed != nil {
		return nil, r.unchangedFoundationBuild(nil, "%s", failed.Error)
	}

	// timings collects all timings from each phase of the build.
	timings := make([]*sdkproto.Timing, 0)

	initComplete, failed := r.init(ctx, true, r.job.GetTemplateSourceArchive(), nil)
	if failed != nil {
		return nil, r.unchangedFoundationBuild(timings, "%s", failed.Error)
	}
	if initComplete == nil {
		return nil, r.unchangedFoundationBuild(timings, "invalid message type received from provisioner during init")
	}
	timings = append(timings, initComplete.Timings...)
	if initComplete.Error != "" {
		r.logger.Warn(context.Background(), "init request failed", slog.F("error", initComplete.Error))
		return nil, r.unchangedFoundationBuild(timings, "%s", initComplete.Error)
	}

	// A plan never writes state, so every plan failure leaves the input
	// state current, including for an Apply or Destroy.
	planComplete, failed := r.plan(ctx, "Planning Infrastructure", &sdkproto.PlanRequest{
		Metadata: metadata,
		State:    build.GetState(),
	})
	if failed != nil {
		return nil, r.unchangedFoundationBuild(timings, "%s", failed.Error)
	}
	if planComplete == nil {
		return nil, r.unchangedFoundationBuild(timings, "invalid message type received from provisioner during plan")
	}
	timings = append(timings, planComplete.Timings...)
	if planComplete.Error != "" {
		r.logger.Warn(context.Background(), "plan request failed", slog.F("error", planComplete.Error))
		return nil, r.unchangedFoundationBuild(timings, "%s", planComplete.Error)
	}
	summary := planComplete.GetFoundationPlanSummary()
	if summary == nil {
		// Without a summary there is nothing to review or to guard an
		// Apply with. The provisioner also leaves it out when it does not
		// treat the job as a foundation build.
		return nil, r.unchangedFoundationBuild(timings, "the provisioner did not return a foundation plan summary; ensure your provisioner daemon is up-to-date")
	}
	r.logger.Info(context.Background(), "plan request successful",
		slog.F("resource_changes", len(summary.GetResourceChanges())),
		slog.F("output_changes", len(summary.GetOutputChanges())),
	)

	if build.GetAction() == proto.FoundationBuildAction_FOUNDATION_PLAN {
		r.flushQueuedLogs(ctx)
		return &proto.CompletedJob{
			JobId: r.job.JobId,
			Type: &proto.CompletedJob_FoundationBuild_{
				FoundationBuild: &proto.CompletedJob_FoundationBuild{
					PlanSummary: summary,
					Timings:     timings,
				},
			},
		}, nil
	}

	if problem := foundationApplyGuard(build, summary); problem != "" {
		r.queueLog(ctx, &proto.Log{
			Source:    proto.LogSource_PROVISIONER_DAEMON,
			Level:     sdkproto.LogLevel_ERROR,
			Stage:     applyStage,
			CreatedAt: time.Now().UnixMilli(),
			Output:    problem,
		})
		return nil, r.unchangedFoundationBuild(timings, "%s", problem)
	}
	if r.notCanceled.Err() != nil {
		return nil, r.unchangedFoundationBuild(timings, "the build was canceled before Terraform started to apply changes")
	}

	r.flushQueuedLogs(ctx)
	r.queueLog(ctx, &proto.Log{
		Source:    proto.LogSource_PROVISIONER_DAEMON,
		Level:     sdkproto.LogLevel_INFO,
		Stage:     applyStage,
		CreatedAt: time.Now().UnixMilli(),
	})
	applyComplete, failed := r.apply(ctx, applyStage, &sdkproto.ApplyRequest{
		Metadata: metadata,
	})
	if failed != nil {
		// The provisioner went away while Terraform may have been
		// changing infrastructure, and its state is lost.
		return nil, r.failedFoundationBuild(proto.StateDisposition_UNKNOWN, nil, timings, "%s", failed.Error)
	}
	if applyComplete == nil {
		return nil, r.failedFoundationBuild(proto.StateDisposition_UNKNOWN, nil, timings, "invalid message type received from provisioner during apply")
	}
	timings = append(timings, applyComplete.Timings...)
	if applyComplete.Error != "" {
		disposition := proto.StateDisposition_UNKNOWN
		if applyComplete.StateIsAuthoritative {
			disposition = proto.StateDisposition_CHECKPOINT
		}
		r.logger.Warn(context.Background(), "apply failed; reporting state",
			slog.F("error", applyComplete.Error),
			slog.F("state_len", len(applyComplete.State)),
			slog.F("state_disposition", disposition.String()),
		)
		return nil, r.failedFoundationBuild(disposition, applyComplete.State, timings, "%s", applyComplete.Error)
	}
	if !applyComplete.StateIsAuthoritative {
		r.logger.Warn(context.Background(), "apply succeeded without authoritative state",
			slog.F("state_len", len(applyComplete.State)),
		)
		return nil, r.failedFoundationBuild(proto.StateDisposition_UNKNOWN, applyComplete.State, timings,
			"Terraform finished, but the provisioner could not verify the state it returned")
	}

	r.logger.Info(context.Background(), "apply successful",
		slog.F("state_len", len(applyComplete.State)),
		slog.F("outputs", len(applyComplete.FoundationOutputs)),
	)
	r.flushQueuedLogs(ctx)

	result := &proto.CompletedJob_FoundationBuild{
		State:       applyComplete.State,
		PlanSummary: summary,
		Timings:     timings,
	}
	// Outputs are only published by an Apply.
	if build.GetAction() == proto.FoundationBuildAction_FOUNDATION_APPLY {
		result.Outputs = applyComplete.FoundationOutputs
	}
	return &proto.CompletedJob{
		JobId: r.job.JobId,
		Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: result},
	}, nil
}

// failedFoundationBuild returns a failed foundation build that reports state
// with the given disposition. If the build was interrupted, for example
// because heartbeats failed, the reason prefixes the error.
func (r *Runner) failedFoundationBuild(
	disposition proto.StateDisposition,
	state []byte,
	timings []*sdkproto.Timing,
	format string,
	args ...any,
) *proto.FailedJob {
	message := fmt.Sprintf(format, args...)
	if reason := r.interruptReason.Load(); reason != nil {
		message = fmt.Sprintf("%s: %s", *reason, message)
	}
	return &proto.FailedJob{
		JobId: r.job.JobId,
		Error: message,
		Type: &proto.FailedJob_FoundationBuild_{
			FoundationBuild: &proto.FailedJob_FoundationBuild{
				State:            state,
				StateDisposition: disposition,
				Timings:          timings,
			},
		},
	}
}

// unchangedFoundationBuild returns a failed foundation build that never
// started applying changes, so it returns the input state as it was.
func (r *Runner) unchangedFoundationBuild(timings []*sdkproto.Timing, format string, args ...any) *proto.FailedJob {
	return r.failedFoundationBuild(proto.StateDisposition_UNCHANGED, r.job.GetFoundationBuild().GetState(), timings, format, args...)
}

// failedJobForCompleteError returns the FailedJob to send when coderd did not
// record the CompletedJob. A foundation build keeps its state: Terraform
// finished normally, so a successful Apply or Destroy reports its state as a
// checkpoint instead of leaving the outcome unknown.
func (r *Runner) failedJobForCompleteError(completed *proto.CompletedJob, err error) *proto.FailedJob {
	failed := r.failedJobf("internal provisionerserver error: %s", err)
	result := completed.GetFoundationBuild()
	if result == nil {
		return failed
	}
	payload := &proto.FailedJob_FoundationBuild{
		State:            result.GetState(),
		StateDisposition: proto.StateDisposition_CHECKPOINT,
		Timings:          result.GetTimings(),
	}
	if r.job.GetFoundationBuild().GetAction() == proto.FoundationBuildAction_FOUNDATION_PLAN {
		payload.State = r.job.GetFoundationBuild().GetState()
		payload.StateDisposition = proto.StateDisposition_UNCHANGED
	}
	failed.Type = &proto.FailedJob_FoundationBuild_{FoundationBuild: payload}
	return failed
}

// interrupt records why a foundation build is being stopped early and
// interrupts Terraform gracefully. The first reason is kept.
func (r *Runner) interrupt(reason string) {
	r.interruptReason.CompareAndSwap(nil, &reason)
	r.Cancel()
}

// foundationHeartbeatRoutine keeps a foundation build alive in coderd until
// the runner has sent its result.
//
// Unlike other jobs, a foundation build is never failed or force-stopped from
// here. When coderd cancels the job or a heartbeat fails, Terraform is
// interrupted gracefully and the runner waits for it to exit, so the result
// still carries Terraform's state. There is no ForceCancelInterval.
// Heartbeats continue meanwhile, so the job reaper does not reap a build
// whose Terraform is still exiting, and coderd learns the job is alive again
// once it can be reached.
//
// The result is then sent like any other: the daemon retries while it cannot
// reach coderd and reconnects, so the result is delivered once coderd is
// back, unless the daemon process exits first. If the job was reaped in the
// meantime, coderd keeps the reported state as a candidate for
// reconciliation.
func (r *Runner) foundationHeartbeatRoutine(ctx context.Context) {
	ctx, span := r.startTrace(ctx, tracing.FuncName())
	defer span.End()

	ticker := time.NewTicker(r.updateInterval)
	defer ticker.Stop()

	heartbeatFailed := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.done:
			return
		case <-ticker.C:
		}

		resp, err := r.sendHeartbeat(ctx)
		if errors.Is(err, errUpdateSkipped) {
			// The result was sent.
			return
		}
		if err != nil {
			if !heartbeatFailed {
				heartbeatFailed = true
				r.logger.Warn(ctx, "send periodic update failed; interrupting Terraform and waiting for it to exit", slog.Error(err))
			} else {
				r.logger.Debug(ctx, "send periodic update failed", slog.Error(err))
			}
			r.interrupt(fmt.Sprintf("send periodic update: %s", err))
			continue
		}
		if resp.Canceled && r.notCanceled.Err() == nil {
			r.logger.Info(ctx, "attempting graceful cancellation; waiting for Terraform to exit")
			r.Cancel()
		}
	}
}

// foundationApplyGuard returns why an Apply or Destroy must not start with
// the given fresh plan, or an empty string if it may.
//
// With an expected (reviewed) plan, the fresh plan must make the same
// resource changes and the same output changes. Resource changes are
// compared by address and actions. Output changes are compared by name and
// actions only: after_unknown can differ between two plans with the same
// resource actions, for example when a data source read is deferred to apply
// in only one of them, and sensitivity comes from the configuration of the
// version both plans ran. A changed output value still shows up as a changed
// action.
func foundationApplyGuard(build *proto.AcquiredJob_FoundationBuild, plan *sdkproto.FoundationPlanSummary) string {
	if expected := build.GetExpectedPlan(); expected != nil {
		if differences := foundationPlanDifferences(expected, plan); len(differences) > 0 {
			return fmt.Sprintf(
				"The plan differs from the reviewed Plan, so nothing was applied. Run and review a new Plan, then apply it.\n%s",
				formatPlanList(differences),
			)
		}
	}
	if build.GetDenyDestructive() {
		if destructive := destructiveResourceChanges(plan); len(destructive) > 0 {
			return fmt.Sprintf(
				"The plan deletes or replaces %d resources, so nothing was applied. Re-run with a reviewed Plan or with allow_destructive.\n%s",
				len(destructive), formatPlanList(destructive),
			)
		}
	}
	return ""
}

// foundationPlanDifferences describes how two plan summaries differ, sorted
// by resource address and output name.
func foundationPlanDifferences(reviewed, fresh *sdkproto.FoundationPlanSummary) []string {
	reviewedChanges := foundationPlanChanges(reviewed)
	freshChanges := foundationPlanChanges(fresh)

	keys := make([]string, 0, len(reviewedChanges)+len(freshChanges))
	for key := range reviewedChanges {
		keys = append(keys, key)
	}
	for key := range freshChanges {
		if _, ok := reviewedChanges[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)

	differences := make([]string, 0)
	for _, key := range keys {
		before, inReviewed := reviewedChanges[key]
		after, inFresh := freshChanges[key]
		switch {
		case !inFresh:
			differences = append(differences, fmt.Sprintf("%s: reviewed %s, no longer planned", key, formatActions(before)))
		case !inReviewed:
			differences = append(differences, fmt.Sprintf("%s: now %s, not in the reviewed Plan", key, formatActions(after)))
		case !slices.Equal(before, after):
			differences = append(differences, fmt.Sprintf("%s: reviewed %s, now %s", key, formatActions(before), formatActions(after)))
		}
	}
	return differences
}

// foundationPlanChanges returns the actions of every resource and output
// change in a plan summary, keyed by a description of what changes. Action
// order matters: a replacement deletes first or creates first.
func foundationPlanChanges(summary *sdkproto.FoundationPlanSummary) map[string][]string {
	changes := make(map[string][]string, len(summary.GetResourceChanges())+len(summary.GetOutputChanges()))
	for _, change := range summary.GetResourceChanges() {
		changes["resource "+change.GetAddress()] = change.GetActions()
	}
	for _, change := range summary.GetOutputChanges() {
		changes["output "+change.GetName()] = change.GetActions()
	}
	return changes
}

// destructiveResourceChanges describes the resource changes in a plan
// summary that delete a resource, including replacements.
func destructiveResourceChanges(summary *sdkproto.FoundationPlanSummary) []string {
	destructive := make([]string, 0)
	for _, change := range summary.GetResourceChanges() {
		if slices.Contains(change.GetActions(), "delete") {
			destructive = append(destructive, fmt.Sprintf("resource %s: %s", change.GetAddress(), formatActions(change.GetActions())))
		}
	}
	slices.Sort(destructive)
	return destructive
}

func formatActions(actions []string) string {
	return "[" + strings.Join(actions, ", ") + "]"
}

// formatPlanList formats plan changes one per line, listing at most
// maxListedPlanChanges of them.
func formatPlanList(items []string) string {
	listed := items
	if len(listed) > maxListedPlanChanges {
		listed = listed[:maxListedPlanChanges]
	}
	var sb strings.Builder
	for i, item := range listed {
		if i > 0 {
			_, _ = sb.WriteString("\n")
		}
		_, _ = sb.WriteString("  ")
		_, _ = sb.WriteString(item)
	}
	if more := len(items) - len(listed); more > 0 {
		_, _ = fmt.Fprintf(&sb, "\n  and %d more", more)
	}
	return sb.String()
}
