package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// foundationLatestVersion names the version that a Plan runs when the
// request names none.
const foundationLatestVersion = "the latest version"

// foundationPlanRequest returns the request that creates a Plan for an Apply
// or for a Destroy, of the version, or of the version the API picks when
// version is not valid. A Plan for a Destroy plans the destroy of every
// resource.
func foundationPlanRequest(version uuid.NullUUID, planFor codersdk.FoundationBuildAction) codersdk.CreateFoundationPlanRequest {
	var req codersdk.CreateFoundationPlanRequest
	if version.Valid {
		req.VersionID = &version.UUID
	}
	if planFor == codersdk.FoundationBuildActionDestroy {
		req.PlanMode = codersdk.FoundationPlanModeDestroy
	}
	return req
}

// foundationPlanFor returns the action that a Plan is for: an Apply, or a
// Destroy for a destroy Plan. A build that is not a Plan gives none.
func foundationPlanFor(build codersdk.FoundationBuild) codersdk.FoundationBuildAction {
	switch {
	case build.Action != codersdk.FoundationBuildActionPlan:
		return ""
	case build.PlanMode == codersdk.FoundationPlanModeDestroy:
		return codersdk.FoundationBuildActionDestroy
	default:
		return codersdk.FoundationBuildActionApply
	}
}

// foundationBuildActionName names what a build does: plan, destroy plan,
// apply or destroy.
func foundationBuildActionName(build codersdk.FoundationBuild) string {
	if foundationPlanFor(build) == codersdk.FoundationBuildActionDestroy {
		return "destroy plan"
	}
	return string(build.Action)
}

// readFoundationVersionID returns the ID of the version that a version
// argument names. An empty argument gives an ID that is not valid.
func readFoundationVersionID(inv *serpent.Invocation, client *codersdk.ExperimentalClient, org codersdk.Organization, foundation codersdk.Foundation, version string) (uuid.NullUUID, error) {
	if version == "" {
		return uuid.NullUUID{}, nil
	}
	read, err := client.FoundationVersion(inv.Context(), org.ID, foundation.ID.String(), version)
	if err != nil {
		return uuid.NullUUID{}, xerrors.Errorf("read version %q of foundation %q: %w", version, foundation.Name, err)
	}
	return uuid.NullUUID{UUID: read.ID, Valid: true}, nil
}

// interruptAction is what an interrupt does to a followed build.
type interruptAction int

const (
	// interruptCancels cancels the build.
	interruptCancels interruptAction = iota
	// interruptLeaves stops following and leaves the build running.
	interruptLeaves
)

// followFoundationBuild shows the stages and logs of the build until its job
// ends, and returns the build as it reads then. onInterrupt says what an
// interrupt does.
func followFoundationBuild(inv *serpent.Invocation, client *codersdk.ExperimentalClient, org codersdk.Organization, foundation codersdk.Foundation, build codersdk.FoundationBuild, onInterrupt interruptAction) (codersdk.FoundationBuild, error) {
	var (
		ctx               = inv.Context()
		followCtx         = ctx
		stopFollow        = func() {}
		foundationID      = foundation.ID.String()
		buildID           = build.ID.String()
		warnNoProvisioner sync.Once
	)
	if onInterrupt == interruptLeaves {
		followCtx, stopFollow = inv.SignalNotifyContext(ctx, os.Interrupt)
	}
	defer stopFollow()

	opts := cliui.ProvisionerJobOptions{
		Fetch: func() (codersdk.ProvisionerJob, error) {
			read, err := client.FoundationBuild(followCtx, org.ID, foundationID, buildID)
			if err != nil {
				return codersdk.ProvisionerJob{}, err
			}
			if read.Job.Status == codersdk.ProvisionerJobPending && read.Job.QueueSize == 0 {
				warnNoProvisioner.Do(func() {
					start := "coder provisioner start --job-type foundation_build --org " + org.Name
					for _, key := range slices.Sorted(maps.Keys(foundation.ProvisionerTags)) {
						start += fmt.Sprintf(" --tag %q", key+"="+foundation.ProvisionerTags[key])
					}
					cliui.Warn(inv.Stderr, fmt.Sprintf("No provisioner that runs foundation builds matches build %d.", build.BuildNumber),
						"Start an external one, which needs a Premium license, with: "+start,
						"Built-in provisioners take the builds of foundations in the default organization that have no provisioner tags, when the server's --provisioner-job-types includes foundation_build.")
				})
			}
			return read.Job, nil
		},
		Logs: func() (<-chan codersdk.ProvisionerJobLog, io.Closer, error) {
			return client.FoundationBuildLogsAfter(followCtx, org.ID, foundationID, buildID, 0)
		},
	}
	if onInterrupt == interruptCancels {
		opts.Cancel = func() error {
			_, err := client.CancelFoundationBuild(ctx, org.ID, foundationID, buildID, codersdk.CancelFoundationBuildOptions{})
			var sdkErr *codersdk.Error
			if errors.As(err, &sdkErr) && sdkErr.StatusCode() == http.StatusConflict {
				// The build has ended, or its cancel is requested already.
				return nil
			}
			return err
		}
	}
	followErr := cliui.ProvisionerJob(followCtx, inv.Stdout, opts)

	// One more read decides how the build ended, whatever ended the follow.
	read, err := client.FoundationBuild(ctx, org.ID, foundationID, buildID)
	if err != nil {
		if followErr != nil {
			return codersdk.FoundationBuild{}, xerrors.Errorf("follow build %d: %w", build.BuildNumber, followErr)
		}
		return codersdk.FoundationBuild{}, xerrors.Errorf("read build %d: %w", build.BuildNumber, err)
	}
	switch read.Job.Status {
	case codersdk.ProvisionerJobSucceeded:
		return read, nil
	case codersdk.ProvisionerJobFailed:
		return read, xerrors.Errorf("build %d failed: %s", read.BuildNumber, read.Job.Error)
	case codersdk.ProvisionerJobCanceled:
		if read.Job.ErrorCode == codersdk.TerraformKilled {
			return read, xerrors.Errorf("build %d was canceled. Terraform was killed; the state may be incomplete", read.BuildNumber)
		}
		return read, xerrors.Errorf("build %d was canceled", read.BuildNumber)
	}
	if followCtx.Err() != nil && ctx.Err() == nil {
		return read, xerrors.Errorf("interrupted; build %d goes on. Cancel it with: %s",
			read.BuildNumber, foundationHint(org, "cancel", foundation.Name, fmt.Sprint(read.BuildNumber)))
	}
	reason := "the log stream ended"
	if followErr != nil && followErr.Error() != "" {
		reason = followErr.Error()
	}
	return read, xerrors.Errorf("stopped following build %d (%s); it is %s and goes on. See it with: %s",
		read.BuildNumber, reason, read.Job.Status, foundationHint(org, "builds", foundation.Name))
}

// foundationPlanTemplateRow is a template whose workspaces a Plan may
// affect, as the table of a Plan shows it.
type foundationPlanTemplateRow struct {
	Template     string `table:"template,default_sort"`
	Attached     string `table:"attached"`
	Workspaces   int64  `table:"workspaces"`
	Running      int64  `table:"running"`
	Stopped      int64  `table:"stopped"`
	ActiveBuilds int64  `table:"active builds"`
}

// foundationPlanCounts counts the changes of a Plan as Terraform counts
// them: a replace is one resource to add and one to destroy.
func foundationPlanCounts(summary codersdk.FoundationPlanSummary) string {
	var add, change, destroy, outputs int
	for _, resource := range summary.ResourceChanges {
		for _, action := range resource.Actions {
			switch action {
			case "create":
				add++
			case "update":
				change++
			case "delete":
				destroy++
			}
		}
	}
	for _, output := range summary.OutputChanges {
		for _, action := range output.Actions {
			if action == "create" || action == "update" || action == "delete" {
				outputs++
				break
			}
		}
	}
	return fmt.Sprintf("%d to add, %d to change, %d to destroy. %d outputs change.", add, change, destroy, outputs)
}

// foundationPlanBlockedText says why a Plan cannot be applied.
func foundationPlanBlockedText(reason codersdk.FoundationPlanBlockedReason) string {
	switch reason {
	case codersdk.FoundationPlanBlockedReasonStale:
		return "the foundation's state changed or an Apply or a Destroy ran after it, or its plan file or the current state is not stored"
	case codersdk.FoundationPlanBlockedReasonBuildInProgress:
		return "an Apply or a Destroy of the foundation has not finished"
	case codersdk.FoundationPlanBlockedReasonDestroyProtection:
		return "destroy protection is on, workspaces depend on the foundation, and the plan destroys every resource"
	case codersdk.FoundationPlanBlockedReasonTooLarge:
		return "its files, the state and the plan file are too large for a provisioner"
	default:
		return string(reason)
	}
}

// foundationApplyHint returns the command that applies the Plan.
func foundationApplyHint(org codersdk.Organization, foundation codersdk.Foundation, plan codersdk.FoundationBuild) string {
	return foundationHint(org, string(foundationPlanFor(plan)), foundation.Name, "--plan", fmt.Sprint(plan.BuildNumber))
}

// printFoundationPlan shows a Plan that succeeded: its version, its diff,
// its counts, the workspaces it may affect, and whether it can be applied.
func printFoundationPlan(inv *serpent.Invocation, plan codersdk.FoundationBuild) error {
	out := inv.Stdout
	title := foundationBuildActionName(plan)
	title = strings.ToUpper(title[:1]) + title[1:]
	_, _ = fmt.Fprintf(out, "\n%s %d of version %q.\n\n", title, plan.BuildNumber, plan.FoundationVersionName)
	if plan.PlanDiff == "" {
		_, _ = fmt.Fprintln(out, "The plan has no diff.")
	} else {
		_, _ = fmt.Fprintln(out, strings.TrimRight(plan.PlanDiff, "\n"))
	}
	if plan.PlanSummary != nil {
		_, _ = fmt.Fprintf(out, "\n%s\n", foundationPlanCounts(*plan.PlanSummary))
	}
	if plan.PlanReview == nil {
		return nil
	}
	review := plan.PlanReview
	if len(review.Templates) == 0 {
		_, _ = fmt.Fprintln(out, "\nNo template is attached to this foundation and no workspace depends on it.")
	} else {
		rows := make([]foundationPlanTemplateRow, 0, len(review.Templates))
		for _, template := range review.Templates {
			attached := "no"
			if template.Attached {
				attached = "yes"
			}
			rows = append(rows, foundationPlanTemplateRow{
				Template:     template.Name,
				Attached:     attached,
				Workspaces:   template.DependentWorkspaces,
				Running:      template.RunningWorkspaces,
				Stopped:      template.StoppedWorkspaces,
				ActiveBuilds: template.ActiveBuilds,
			})
		}
		table, err := cliui.DisplayTable(rows, "template", nil)
		if err != nil {
			return xerrors.Errorf("format the templates of the plan: %w", err)
		}
		_, _ = fmt.Fprintf(out, "\nWorkspaces this plan may affect:\n\n%s\n", table)
	}
	if !review.CanApply {
		_, _ = fmt.Fprintf(out, "\nThis plan cannot be applied: %s.\n", foundationPlanBlockedText(review.BlockedReason))
	}
	return nil
}

// printFoundationApplyHint names the command that applies a Plan that can be
// applied.
func printFoundationApplyHint(inv *serpent.Invocation, org codersdk.Organization, foundation codersdk.Foundation, plan codersdk.FoundationBuild) {
	if plan.PlanReview != nil && plan.PlanReview.CanApply {
		_, _ = fmt.Fprintf(inv.Stdout, "\nApply it with:\n\n  %s\n", foundationApplyHint(org, foundation, plan))
	}
}

// runFoundationPlan creates a Plan, follows it, and shows it. An interrupt
// while it runs cancels it.
func runFoundationPlan(inv *serpent.Invocation, client *codersdk.ExperimentalClient, org codersdk.Organization, foundation codersdk.Foundation, req codersdk.CreateFoundationPlanRequest) (codersdk.FoundationBuild, error) {
	plan, err := client.CreateFoundationPlan(inv.Context(), org.ID, foundation.ID.String(), req)
	if err != nil {
		return codersdk.FoundationBuild{}, xerrors.Errorf("create a plan of foundation %q: %w", foundation.Name, err)
	}
	plan, err = followFoundationBuild(inv, client, org, foundation, plan, interruptCancels)
	if err != nil {
		return plan, err
	}
	return plan, printFoundationPlan(inv, plan)
}

func (r *RootCmd) foundationsPlan() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		version    string
		destroy    bool
	)
	cmd := &serpent.Command{
		Use:   "plan <name>",
		Short: "Plan a version of a foundation and show what it changes",
		Long: "A plan runs " + foundationLatestVersion + ", or the one --version names. A destroy plan runs the version of the build that holds the state, or the one --version names. " +
			"Needs the update permission on the foundation.",
		Middleware: serpent.RequireNArgs(1),
		Options: serpent.OptionSet{
			{
				Flag:        "version",
				Description: "The name or ID of the version to plan.",
				Value:       serpent.StringOf(&version),
			},
			{
				Flag:        "destroy",
				Description: "Plan the destroy of every resource of the foundation.",
				Value:       serpent.BoolOf(&destroy),
			},
		},
		Handler: func(inv *serpent.Invocation) error {
			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			foundation, err := readFoundation(inv, client, org, inv.Args[0])
			if err != nil {
				return err
			}
			warnDestroyProtectionOff(inv, foundation)
			versionID, err := readFoundationVersionID(inv, client, org, foundation, version)
			if err != nil {
				return err
			}
			planFor := codersdk.FoundationBuildActionApply
			if destroy {
				planFor = codersdk.FoundationBuildActionDestroy
			}
			plan, err := runFoundationPlan(inv, client, org, foundation, foundationPlanRequest(versionID, planFor))
			if err != nil {
				return err
			}
			printFoundationApplyHint(inv, org, foundation, plan)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
