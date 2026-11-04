package cli

import (
	"fmt"
	"os"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) foundationsPlan() *serpent.Command {
	var (
		orgContext  = NewOrganizationContext()
		versionName string
	)
	cmd := &serpent.Command{
		Use:   "plan <foundation>",
		Short: "Preview the changes an Apply of a foundation would make",
		Long: "Runs terraform plan against the foundation's current state and prints the resource " +
			"and output changes. Pass the Plan's build number to apply to make sure the Apply " +
			"runs exactly what was reviewed. Plans run the foundation's provider code with the " +
			"foundation provisioner's credentials.",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			organization, err := orgContext.Selected(inv, client)
			if err != nil {
				return err
			}
			exp := codersdk.NewExperimentalClient(client)
			foundation, err := foundationByName(ctx, exp, organization, inv.Args[0])
			if err != nil {
				return err
			}
			req := codersdk.CreateFoundationBuildRequest{Action: codersdk.FoundationBuildActionPlan}
			if versionName != "" {
				version, err := foundationVersionByRef(ctx, exp, foundation, versionName)
				if err != nil {
					return err
				}
				req.VersionID = version.ID
			}

			build, err := exp.CreateFoundationBuild(ctx, foundation.ID, req)
			if err != nil {
				return xerrors.Errorf("plan foundation %q: %w", foundation.Name, err)
			}
			version := foundationVersionName(ctx, exp, build)
			_, _ = fmt.Fprintf(inv.Stdout, "Planning version %s of foundation %s in build #%d.\n",
				cliui.Keyword(version), cliui.Keyword(foundation.Name), build.BuildNumber)

			finished, err := watchFoundationBuild(inv, exp, build)
			if err != nil {
				return xerrors.Errorf("plan build #%d of foundation %q did not succeed: %w", build.BuildNumber, foundation.Name, err)
			}

			_, _ = fmt.Fprintf(inv.Stdout, "\nPlan build #%d of version %s succeeded.\n", finished.BuildNumber, cliui.Keyword(version))
			_, _ = fmt.Fprintf(inv.Stdout, "Build ID: %s\n\n", finished.ID)
			summary := codersdk.FoundationPlanSummary{}
			if finished.PlanSummary != nil {
				summary = *finished.PlanSummary
			}
			writeFoundationPlanSummary(inv.Stdout, summary)
			writeFoundationNextSteps(inv.Stdout, [][2]string{
				{"Apply exactly these changes", foundationCommand(orgContext, organization, "apply", foundation.Name, "--plan", fmt.Sprint(finished.BuildNumber))},
			})
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{
		{
			Flag:        "version",
			Description: "Specify the name or ID of the foundation version to plan. Defaults to the latest version.",
			Value:       serpent.StringOf(&versionName),
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsApply() *serpent.Command {
	var (
		orgContext       = NewOrganizationContext()
		versionName      string
		planRef          string
		allowDestructive bool
	)
	cmd := &serpent.Command{
		Use:   "apply <foundation>",
		Short: "Apply a version of a foundation to its infrastructure",
		Long: "Prints what the Apply affects and asks for confirmation. A successful Apply publishes " +
			"the foundation's outputs to new workspace builds of attached templates and covers the " +
			"templates attached when it started. Apply runs what was reviewed: with a Plan, from " +
			"--plan or the newest Plan of the version that still matches the current state, it " +
			"stops before changing anything if Terraform now plans different resource actions. " +
			"Without a Plan, it refuses to delete or replace resources while workspaces depend on " +
			"the foundation, unless --allow-destructive is set.",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			organization, err := orgContext.Selected(inv, client)
			if err != nil {
				return err
			}
			exp := codersdk.NewExperimentalClient(client)
			foundation, err := foundationByName(ctx, exp, organization, inv.Args[0])
			if err != nil {
				return err
			}
			if err := requireFoundationReconciled(orgContext, organization, foundation); err != nil {
				return err
			}

			req := codersdk.CreateFoundationBuildRequest{
				Action:           codersdk.FoundationBuildActionApply,
				AllowDestructive: allowDestructive,
			}
			if versionName != "" {
				version, err := foundationVersionByRef(ctx, exp, foundation, versionName)
				if err != nil {
					return err
				}
				req.VersionID = version.ID
			}
			var plan *codersdk.FoundationBuild
			if planRef != "" {
				build, err := foundationBuildByRef(ctx, exp, foundation, planRef)
				if err != nil {
					return err
				}
				if build.Action != codersdk.FoundationBuildActionPlan {
					return xerrors.Errorf("build #%d of foundation %q is not a Plan: its action is %s", build.BuildNumber, foundation.Name, build.Action)
				}
				if build.Job.Status != codersdk.ProvisionerJobSucceeded {
					return xerrors.Errorf("plan build #%d of foundation %q has not succeeded: its job is %s", build.BuildNumber, foundation.Name, build.Job.Status)
				}
				if req.VersionID != uuid.Nil && req.VersionID != build.FoundationVersionID {
					return xerrors.Errorf("plan build #%d is of a different version than --version %q", build.BuildNumber, versionName)
				}
				// The API rejects a stale Plan too, but only after the
				// operator has confirmed.
				if !sameFoundationBuildID(build.InputStateBuildID, foundation.StateBuildID) {
					return xerrors.Errorf("plan build #%d is stale: the foundation's state changed after it ran. Review a new Plan with %s",
						build.BuildNumber, foundationCommand(orgContext, organization, "plan", foundation.Name))
				}
				plan = &build
			}

			impactVersionID := req.VersionID
			if impactVersionID == uuid.Nil && plan != nil {
				impactVersionID = plan.FoundationVersionID
			}
			impact, err := exp.FoundationImpact(ctx, foundation.ID, codersdk.FoundationBuildActionApply, impactVersionID)
			if err != nil {
				return xerrors.Errorf("assess the impact of applying foundation %q: %w", foundation.Name, err)
			}
			// Without --plan, the newest Plan of the version against the
			// current state is the one the operator reviews below, so the
			// Apply is held to it.
			if plan == nil && impact.PlanBuildID != nil {
				build, err := exp.FoundationBuild(ctx, foundation.ID, *impact.PlanBuildID)
				if err != nil {
					return xerrors.Errorf("get plan build %s of foundation %q: %w", *impact.PlanBuildID, foundation.Name, err)
				}
				if build.FoundationVersionID == impact.VersionID {
					plan = &build
				}
			}
			if plan != nil {
				req.PlanBuildID = plan.ID
			}

			version, err := exp.FoundationVersion(ctx, foundation.ID, impact.VersionID)
			if err != nil {
				return xerrors.Errorf("get version %s of foundation %q: %w", impact.VersionID, foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Applying version %s of foundation %s.\n\n", cliui.Keyword(version.Name), cliui.Keyword(foundation.Name))
			writeFoundationApplyImpact(inv, client, foundationApplyImpact{
				impact:           impact,
				plan:             plan,
				allowDestructive: allowDestructive,
				planCommand:      foundationCommand(orgContext, organization, "plan", foundation.Name, "--version", version.Name),
			})

			_, err = cliui.Prompt(inv, cliui.PromptOptions{
				Text:      fmt.Sprintf("Apply version %s of foundation %s?", cliui.Keyword(version.Name), cliui.Keyword(foundation.Name)),
				IsConfirm: true,
			})
			if err != nil {
				return err
			}

			build, err := exp.CreateFoundationBuild(ctx, foundation.ID, req)
			if err != nil {
				return xerrors.Errorf("apply foundation %q: %w", foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Applying in build #%d.\n", build.BuildNumber)
			finished, err := watchFoundationBuild(inv, exp, build)
			if err != nil {
				writeFoundationBuildFailure(inv, exp, orgContext, organization, foundation, finished)
				return xerrors.Errorf("apply build #%d of foundation %q did not succeed: %w", build.BuildNumber, foundation.Name, err)
			}

			applied, err := exp.Foundation(ctx, foundation.ID)
			if err != nil {
				return xerrors.Errorf("get foundation %q: %w", foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "\nFoundation %s was applied with version %s in build #%d. Status: %s.\n",
				cliui.Keyword(applied.Name), cliui.Keyword(version.Name), finished.BuildNumber, applied.Status)
			_, _ = fmt.Fprintf(inv.Stdout, "New workspace builds of attached templates receive its %d outputs.\n", len(applied.Outputs))
			writeFoundationNextSteps(inv.Stdout, [][2]string{
				{"Show the outputs", foundationCommand(orgContext, organization, "outputs", applied.Name)},
			})
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{
		{
			Flag:        "version",
			Description: "Specify the name or ID of the foundation version to apply. Defaults to the version of --plan, else the latest version.",
			Value:       serpent.StringOf(&versionName),
		},
		{
			Flag:        "plan",
			Description: "Specify the build number or ID of the reviewed Plan. The Apply stops before changing anything if Terraform now plans different resource actions.",
			Value:       serpent.StringOf(&planRef),
		},
		{
			Flag:        "allow-destructive",
			Description: "Allow an Apply without a reviewed Plan to delete or replace resources while workspaces depend on the foundation.",
			Value:       serpent.BoolOf(&allowDestructive),
		},
		cliui.SkipPromptOption(),
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsDestroy() *serpent.Command {
	orgContext := NewOrganizationContext()
	cmd := &serpent.Command{
		Use:   "destroy <foundation>",
		Short: "Destroy the infrastructure of a foundation",
		Long: "Runs terraform destroy with the version that produced the current state, and clears " +
			"the foundation's outputs. The foundation and its versions are kept. While destroy " +
			"protection is on, Destroy is refused as long as workspaces depend on the foundation.",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			organization, err := orgContext.Selected(inv, client)
			if err != nil {
				return err
			}
			exp := codersdk.NewExperimentalClient(client)
			foundation, err := foundationByName(ctx, exp, organization, inv.Args[0])
			if err != nil {
				return err
			}
			if err := requireFoundationReconciled(orgContext, organization, foundation); err != nil {
				return err
			}

			impact, err := exp.FoundationImpact(ctx, foundation.ID, codersdk.FoundationBuildActionDestroy, uuid.Nil)
			if err != nil {
				return xerrors.Errorf("assess the impact of destroying foundation %q: %w", foundation.Name, err)
			}
			if impact.DestroyBlocked {
				_, _ = fmt.Fprintln(inv.Stdout, "Workspaces that depend on the foundation:")
				writeFoundationDependents(inv.Stdout, impact.Templates)
				return xerrors.Errorf("destroy protection is on and workspaces depend on foundation %q (%d): "+
					"delete those workspaces, or detach their templates and restart the workspaces, or turn destroy protection off with %s",
					foundation.Name, foundationDependentCount(impact.Templates),
					foundationCommand(orgContext, organization, "edit", foundation.Name, "--prevent-destroy-with-workspaces=false"))
			}

			_, _ = fmt.Fprintf(inv.Stdout, "Destroying foundation %s removes its infrastructure and clears its outputs.\n\n", cliui.Keyword(foundation.Name))
			_, _ = fmt.Fprintln(inv.Stdout, "Workspaces that depend on the foundation:")
			writeFoundationDependents(inv.Stdout, impact.Templates)
			_, _ = fmt.Fprintln(inv.Stdout)

			_, err = cliui.Prompt(inv, cliui.PromptOptions{
				Text:      fmt.Sprintf("Destroy foundation %s?", cliui.Keyword(foundation.Name)),
				IsConfirm: true,
				Default:   cliui.ConfirmNo,
			})
			if err != nil {
				return err
			}

			build, err := exp.CreateFoundationBuild(ctx, foundation.ID, codersdk.CreateFoundationBuildRequest{
				Action: codersdk.FoundationBuildActionDestroy,
			})
			if err != nil {
				return xerrors.Errorf("destroy foundation %q: %w", foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Destroying in build #%d.\n", build.BuildNumber)
			finished, err := watchFoundationBuild(inv, exp, build)
			if err != nil {
				writeFoundationBuildFailure(inv, exp, orgContext, organization, foundation, finished)
				return xerrors.Errorf("destroy build #%d of foundation %q did not succeed: %w", build.BuildNumber, foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "\nFoundation %s was destroyed in build #%d.\n", cliui.Keyword(foundation.Name), finished.BuildNumber)
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{cliui.SkipPromptOption()}
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsDelete() *serpent.Command {
	orgContext := NewOrganizationContext()
	cmd := &serpent.Command{
		Use:   "delete <foundation>",
		Short: "Delete a foundation",
		Long: "A foundation whose state still holds infrastructure is destroyed first, and deleted " +
			"once the Destroy succeeds. Attached templates are detached.",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			organization, err := orgContext.Selected(inv, client)
			if err != nil {
				return err
			}
			exp := codersdk.NewExperimentalClient(client)
			foundation, err := foundationByName(ctx, exp, organization, inv.Args[0])
			if err != nil {
				return err
			}

			if foundation.StateBuildID != nil && foundation.Status != codersdk.FoundationStatusDestroyed {
				_, _ = fmt.Fprintf(inv.Stdout, "Foundation %s still has infrastructure. Deleting it destroys the infrastructure first, "+
					"and deletes the foundation once the Destroy succeeds.\n", cliui.Keyword(foundation.Name))
			}
			_, err = cliui.Prompt(inv, cliui.PromptOptions{
				Text:      fmt.Sprintf("Delete foundation %s?", cliui.Keyword(foundation.Name)),
				IsConfirm: true,
				Default:   cliui.ConfirmNo,
			})
			if err != nil {
				return err
			}

			build, err := exp.DeleteFoundation(ctx, foundation.ID)
			if err != nil {
				return xerrors.Errorf("delete foundation %q: %w", foundation.Name, err)
			}
			if build == nil {
				_, _ = fmt.Fprintf(inv.Stdout, "Foundation %s was deleted.\n", cliui.Keyword(foundation.Name))
				return nil
			}

			_, _ = fmt.Fprintf(inv.Stdout, "\nDestroying in build #%d. The foundation is deleted once the Destroy succeeds.\n", build.BuildNumber)
			finished, err := watchFoundationBuild(inv, exp, *build)
			if err != nil {
				writeFoundationBuildFailure(inv, exp, orgContext, organization, foundation, finished)
				return xerrors.Errorf("destroy build #%d of foundation %q did not succeed, so the foundation was not deleted: %w", build.BuildNumber, foundation.Name, err)
			}
			// Completing the Destroy deletes the foundation in the same
			// transaction.
			_, _ = fmt.Fprintf(inv.Stdout, "\nFoundation %s was destroyed in build #%d and deleted.\n", cliui.Keyword(foundation.Name), build.BuildNumber)
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{cliui.SkipPromptOption()}
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsBuilds() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		limit      int64
		// versionNames is filled in by the handler before formatting a
		// table, since builds reference versions only by ID.
		versionNames map[uuid.UUID]string
		formatter    = cliui.NewOutputFormatter(
			cliui.ChangeFormatterData(
				cliui.TableFormat([]foundationBuildRow{}, []string{
					"build", "action", "status", "disposition", "version", "initiator", "created at",
				}),
				func(data any) (any, error) {
					builds, ok := data.([]codersdk.FoundationBuild)
					if !ok {
						return nil, xerrors.Errorf("expected []codersdk.FoundationBuild, got %T", data)
					}
					return foundationBuildRows(builds, versionNames), nil
				},
			),
			cliui.JSONFormat(),
		)
	)
	cmd := &serpent.Command{
		Use:        "builds <foundation>",
		Short:      "List the Plans, Applies, and Destroys of a foundation, newest first",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			if limit < 0 {
				return xerrors.New("--limit must not be negative")
			}
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			organization, err := orgContext.Selected(inv, client)
			if err != nil {
				return err
			}
			exp := codersdk.NewExperimentalClient(client)
			foundation, err := foundationByName(ctx, exp, organization, inv.Args[0])
			if err != nil {
				return err
			}
			builds, err := exp.FoundationBuilds(ctx, foundation.ID, codersdk.Pagination{Limit: int(limit)})
			if err != nil {
				return xerrors.Errorf("list builds of foundation %q: %w", foundation.Name, err)
			}
			if builds == nil {
				builds = []codersdk.FoundationBuild{}
			}
			if formatter.FormatID() == "table" {
				versions, err := exp.FoundationVersions(ctx, foundation.ID)
				if err != nil {
					return xerrors.Errorf("list versions of foundation %q: %w", foundation.Name, err)
				}
				versionNames = make(map[uuid.UUID]string, len(versions))
				for _, version := range versions {
					versionNames[version.ID] = version.Name
				}
			}

			out, err := formatter.Format(ctx, builds)
			if err != nil {
				return xerrors.Errorf("format output: %w", err)
			}
			if out == "" {
				_, _ = fmt.Fprintf(inv.Stderr, "Foundation %q has no builds. Preview its changes:\n\n", foundation.Name)
				_, _ = fmt.Fprintln(inv.Stderr, "  "+foundationCommand(orgContext, organization, "plan", foundation.Name))
				return nil
			}
			_, _ = fmt.Fprintln(inv.Stdout, out)
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{
		{
			Flag:          "limit",
			FlagShorthand: "l",
			Description:   "Limit the number of builds returned. Use 0 to list every build.",
			Default:       "50",
			Value:         serpent.Int64Of(&limit),
		},
	}
	formatter.AttachOptions(&cmd.Options)
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsState() *serpent.Command {
	return &serpent.Command{
		Use:   "state",
		Short: "Read the Terraform state of a foundation",
		Handler: func(inv *serpent.Invocation) error {
			return inv.Command.HelpHandler(inv)
		},
		Children: []*serpent.Command{
			r.foundationsStatePull(),
		},
	}
}

func (r *RootCmd) foundationsStatePull() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		buildRef   string
	)
	cmd := &serpent.Command{
		Use:   "pull <foundation> [file]",
		Short: "Write the Terraform state of a foundation to a file or stdout",
		Long: "Terraform state holds the foundation's secrets in clear text, so reading it requires " +
			"permission to apply the foundation. Store the file accordingly.",
		Middleware: serpent.RequireRangeArgs(1, 2),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			organization, err := orgContext.Selected(inv, client)
			if err != nil {
				return err
			}
			exp := codersdk.NewExperimentalClient(client)
			foundation, err := foundationByName(ctx, exp, organization, inv.Args[0])
			if err != nil {
				return err
			}

			var build codersdk.FoundationBuild
			if buildRef != "" {
				build, err = foundationBuildByRef(ctx, exp, foundation, buildRef)
				if err != nil {
					return err
				}
			} else {
				if foundation.StateBuildID == nil {
					return xerrors.Errorf("foundation %q has no Terraform state: it has never been applied", foundation.Name)
				}
				build, err = exp.FoundationBuild(ctx, foundation.ID, *foundation.StateBuildID)
				if err != nil {
					return xerrors.Errorf("get state build of foundation %q: %w", foundation.Name, err)
				}
			}
			state, err := exp.FoundationBuildState(ctx, foundation.ID, build.ID)
			if err != nil {
				return xerrors.Errorf("get the state of build #%d of foundation %q: %w", build.BuildNumber, foundation.Name, err)
			}

			if len(inv.Args) < 2 {
				if isTTYOut(inv) {
					cliui.Warn(inv.Stderr, "Terraform state contains the foundation's secrets in clear text.")
				}
				_, _ = fmt.Fprintln(inv.Stdout, string(state))
				return nil
			}
			if err := os.WriteFile(inv.Args[1], state, 0o600); err != nil {
				return xerrors.Errorf("write state: %w", err)
			}
			_, _ = fmt.Fprintf(inv.Stderr, "Wrote the state of build #%d to %s. It contains the foundation's secrets in clear text.\n", build.BuildNumber, inv.Args[1])
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{
		{
			Flag:          "build",
			FlagShorthand: "b",
			Description:   "Specify the build number or ID to read the state of. Defaults to the build holding the foundation's authoritative state.",
			Value:         serpent.StringOf(&buildRef),
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsReconcile() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		stateFile  string
	)
	cmd := &serpent.Command{
		Use:   "reconcile <foundation>",
		Short: "Accept the state of a foundation after an interrupted Apply or Destroy",
		Long: "When an Apply or Destroy ends without authoritative state, for example because its " +
			"provisioner was lost, Coder cannot tell what Terraform changed, and " +
			"blocks Apply and Destroy until an operator reconciles the foundation. Inspect the " +
			"infrastructure first. Reconciling keeps the last authoritative state, or replaces it " +
			"with --state, and sets the foundation's status to failed. The next Plan shows how the " +
			"infrastructure differs from that state.",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			organization, err := orgContext.Selected(inv, client)
			if err != nil {
				return err
			}
			exp := codersdk.NewExperimentalClient(client)
			foundation, err := foundationByName(ctx, exp, organization, inv.Args[0])
			if err != nil {
				return err
			}
			if foundation.Status != codersdk.FoundationStatusNeedsReconciliation {
				return xerrors.Errorf("foundation %q does not need reconciliation: its status is %s", foundation.Name, foundation.Status)
			}
			var req codersdk.ReconcileFoundationRequest
			if stateFile != "" {
				req.State, err = os.ReadFile(stateFile)
				if err != nil {
					return xerrors.Errorf("read state: %w", err)
				}
				if len(req.State) == 0 {
					return xerrors.Errorf("state file %q is empty", stateFile)
				}
			}

			_, _ = fmt.Fprintf(inv.Stdout, "An Apply or Destroy of foundation %s ended without authoritative state, so Coder cannot tell what Terraform changed. "+
				"Apply and Destroy are blocked until the foundation is reconciled.\n", cliui.Keyword(foundation.Name))
			switch {
			case stateFile != "":
				_, _ = fmt.Fprintf(inv.Stdout, "Reconciling replaces the foundation's state with the state in %s.\n", stateFile)
			case foundation.StateBuildID != nil:
				_, _ = fmt.Fprintf(inv.Stdout, "Reconciling keeps the last authoritative state, from build %s.\n", foundationBuildDisplay(ctx, exp, foundation.ID, *foundation.StateBuildID))
			default:
				_, _ = fmt.Fprintln(inv.Stdout, "Reconciling keeps the foundation without state, as before the interrupted build.")
			}
			_, _ = fmt.Fprintln(inv.Stdout, "Inspect the infrastructure first: the next Plan compares it against this state.")
			_, _ = fmt.Fprintln(inv.Stdout)

			_, err = cliui.Prompt(inv, cliui.PromptOptions{
				Text:      fmt.Sprintf("Reconcile foundation %s?", cliui.Keyword(foundation.Name)),
				IsConfirm: true,
				Default:   cliui.ConfirmNo,
			})
			if err != nil {
				return err
			}
			reconciled, err := exp.ReconcileFoundation(ctx, foundation.ID, req)
			if err != nil {
				return xerrors.Errorf("reconcile foundation %q: %w", foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Foundation %s was reconciled. Status: %s.\n", cliui.Keyword(reconciled.Name), reconciled.Status)
			writeFoundationNextSteps(inv.Stdout, [][2]string{
				{"Compare the infrastructure with the state", foundationCommand(orgContext, organization, "plan", reconciled.Name)},
			})
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{
		{
			Flag:        "state",
			Description: "Specify a Terraform state file that replaces the foundation's state. It must continue the lineage of the current state.",
			Value:       serpent.StringOf(&stateFile),
		},
		cliui.SkipPromptOption(),
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

func sameFoundationBuildID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// requireFoundationReconciled refuses an Apply or Destroy before prompting
// when an interrupted build left the foundation needing reconciliation,
// since the API would reject it.
func requireFoundationReconciled(orgContext *OrganizationContext, organization codersdk.Organization, foundation codersdk.Foundation) error {
	if foundation.Status != codersdk.FoundationStatusNeedsReconciliation {
		return nil
	}
	return xerrors.Errorf("foundation %q needs reconciliation after an interrupted Apply or Destroy: inspect the infrastructure, then run %s",
		foundation.Name, foundationCommand(orgContext, organization, "reconcile", foundation.Name))
}
