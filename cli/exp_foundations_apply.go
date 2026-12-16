package cli

import (
	"fmt"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// readFoundationBuild reads the build that a build argument names.
func readFoundationBuild(inv *serpent.Invocation, client *codersdk.ExperimentalClient, org codersdk.Organization, foundation codersdk.Foundation, build string) (codersdk.FoundationBuild, error) {
	read, err := client.FoundationBuild(inv.Context(), org.ID, foundation.ID.String(), build)
	if err != nil {
		return codersdk.FoundationBuild{}, xerrors.Errorf("read build %s of foundation %q: %w", build, foundation.Name, err)
	}
	return read, nil
}

func (r *RootCmd) foundationsApply() *serpent.Command {
	return r.foundationsApplyOrDestroy(codersdk.FoundationBuildActionApply)
}

func (r *RootCmd) foundationsDestroy() *serpent.Command {
	return r.foundationsApplyOrDestroy(codersdk.FoundationBuildActionDestroy)
}

// foundationsApplyOrDestroy is the apply command, or for the Destroy action
// the destroy command. Both run a reviewed Plan, or plan first, show the
// Plan and ask.
func (r *RootCmd) foundationsApplyOrDestroy(action codersdk.FoundationBuildAction) *serpent.Command {
	destroy := action == codersdk.FoundationBuildActionDestroy
	var (
		orgContext = NewOrganizationContext()
		planArg    string
		version    string
	)
	cmd := &serpent.Command{
		Use:   "apply <name>",
		Short: "Apply a plan of a foundation",
		Long: "With --plan, it applies that plan. Without it, it plans " + foundationLatestVersion + ", shows the plan and asks before it applies it. " +
			"Needs the apply permission on the foundation. Without --plan it also needs update.",
		Middleware: serpent.RequireNArgs(1),
		Options: serpent.OptionSet{
			{
				Flag:        "plan",
				Description: "The number or ID of the plan of the foundation to apply.",
				Value:       serpent.StringOf(&planArg),
			},
			cliui.SkipPromptOption(),
		},
		Handler: func(inv *serpent.Invocation) error {
			if planArg != "" && version != "" {
				return xerrors.New("--plan and --version cannot be used together")
			}
			ctx := inv.Context()
			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			foundation, err := readFoundation(inv, client, org, inv.Args[0])
			if err != nil {
				return err
			}
			warnDestroyProtectionOff(inv, foundation)

			var plan codersdk.FoundationBuild
			if planArg != "" {
				plan, err = readFoundationBuild(inv, client, org, foundation, planArg)
				if err != nil {
					return err
				}
				if foundationPlanFor(plan) != action {
					return xerrors.Errorf("build %d of foundation %q (%s) is not a plan to %s", plan.BuildNumber, foundation.Name, foundationBuildActionName(plan), action)
				}
				if plan.Job.Status != codersdk.ProvisionerJobSucceeded {
					return xerrors.Errorf("plan %d of foundation %q is %s, not succeeded", plan.BuildNumber, foundation.Name, plan.Job.Status)
				}
				running := "Applying plan"
				if destroy {
					running = "Destroying with plan"
				}
				_, _ = fmt.Fprintf(inv.Stderr, "%s %d of version %q, created by %s.\n", running, plan.BuildNumber, plan.FoundationVersionName, plan.InitiatorName)
			} else {
				versionID, err := readFoundationVersionID(inv, client, org, foundation, version)
				if err != nil {
					return err
				}
				plan, err = runFoundationPlan(inv, client, org, foundation, foundationPlanRequest(versionID, action))
				if err != nil {
					return err
				}
				if plan.PlanReview != nil && !plan.PlanReview.CanApply {
					return xerrors.Errorf("plan %d cannot be applied", plan.BuildNumber)
				}
				question := fmt.Sprintf("Apply plan %d to foundation %q?", plan.BuildNumber, foundation.Name)
				if destroy {
					question = fmt.Sprintf("Destroy the resources of foundation %q with plan %d?", foundation.Name, plan.BuildNumber)
				}
				if err := confirmFoundation(inv, question); err != nil {
					_, _ = fmt.Fprintf(inv.Stderr, "Plan %d is kept. Run it with: %s\n", plan.BuildNumber, foundationApplyHint(org, foundation, plan))
					return err
				}
			}

			var build codersdk.FoundationBuild
			if destroy {
				build, err = client.CreateFoundationDestroy(ctx, org.ID, foundation.ID.String(), codersdk.CreateFoundationDestroyRequest{PlanBuildID: plan.ID})
			} else {
				build, err = client.CreateFoundationApply(ctx, org.ID, foundation.ID.String(), codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
			}
			if err != nil {
				return xerrors.Errorf("run plan %d of foundation %q: %w", plan.BuildNumber, foundation.Name, err)
			}
			build, err = followFoundationBuild(inv, client, org, foundation, build, interruptLeaves)
			if err != nil {
				return err
			}
			done := "applied"
			if destroy {
				done = "destroyed"
			}
			_, _ = fmt.Fprintf(inv.Stdout, "\nFoundation %q %s in build %d.\n", foundation.Name, done, build.BuildNumber)
			return nil
		},
	}
	if destroy {
		cmd.Use = "destroy <name>"
		cmd.Short = "Destroy the resources of a foundation"
		cmd.Long = "With --plan, it runs that destroy plan. Without it, it plans the destroy with the version of the build that holds the state, or the one --version names, shows the plan and asks before it runs it. " +
			"Needs the apply permission on the foundation. Without --plan it also needs update."
		cmd.Options[0].Description = "The number or ID of the destroy plan of the foundation to run."
		cmd.Options = append(cmd.Options, serpent.Option{
			Flag:        "version",
			Description: "The name or ID of the version that the destroy plan runs. Not with --plan.",
			Value:       serpent.StringOf(&version),
		})
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
