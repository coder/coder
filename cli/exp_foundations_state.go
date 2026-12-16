package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) foundationsState() *serpent.Command {
	return &serpent.Command{
		Use:   "state",
		Short: "Pull or push the Terraform state of a foundation",
		Handler: func(inv *serpent.Invocation) error {
			return inv.Command.HelpHandler(inv)
		},
		Children: []*serpent.Command{
			r.foundationsStatePull(),
			r.foundationsStatePush(),
		},
	}
}

// warnFoundationStateIncomplete writes a warning to stderr while the current
// state of the foundation may lack resources that Terraform created.
func warnFoundationStateIncomplete(inv *serpent.Invocation, foundation codersdk.Foundation) {
	if foundation.StateMayBeIncomplete {
		cliui.Warn(inv.Stderr, fmt.Sprintf("The state of foundation %q may be incomplete: it may lack resources that Terraform created.", foundation.Name))
	}
}

func (r *RootCmd) foundationsStatePull() *serpent.Command {
	orgContext := NewOrganizationContext()
	cmd := &serpent.Command{
		Use:   "pull <name> [file]",
		Short: "Pull the current Terraform state of a foundation",
		Long: "Without a file, or with -, the state goes to stdout. A new file is written with mode 0600. " +
			"Needs the apply permission on the foundation.",
		Middleware: serpent.RequireRangeArgs(1, 2),
		Handler: func(inv *serpent.Invocation) error {
			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			foundation, err := readFoundation(inv, client, org, inv.Args[0])
			if err != nil {
				return err
			}
			warnFoundationStateIncomplete(inv, foundation)
			state, buildID, err := client.FoundationState(inv.Context(), org.ID, foundation.ID.String())
			if err != nil {
				return xerrors.Errorf("pull the state of foundation %q: %w", foundation.Name, err)
			}
			build, err := readFoundationBuild(inv, client, org, foundation, buildID.String())
			if err != nil {
				return err
			}
			if len(inv.Args) > 1 && inv.Args[1] != "-" {
				if err := os.WriteFile(inv.Args[1], state, 0o600); err != nil {
					return xerrors.Errorf("write the state: %w", err)
				}
			} else if _, err := inv.Stdout.Write(state); err != nil {
				return xerrors.Errorf("write the state: %w", err)
			}
			_, _ = fmt.Fprintf(inv.Stderr, "State of build %d (%s). Pass --from-build %d to state push.\n", build.BuildNumber, build.ID, build.BuildNumber)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsStatePush() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		fromBuild  string
		version    string
		force      bool
	)
	cmd := &serpent.Command{
		Use:   "push <name> [file]",
		Short: "Push a Terraform state to a foundation, and plan with it",
		Long: "The state comes from the file, or from stdin with -, or with no file when stdin is not a terminal. " +
			"The push replaces the current state at once and creates a plan that reads it. " +
			"Needs the apply permission on the foundation.",
		Middleware: serpent.RequireRangeArgs(1, 2),
		Options: serpent.OptionSet{
			{
				Flag:        "from-build",
				Description: "The number or ID of the build whose state the pushed state was made from, as state pull names it. Needed when the foundation has state.",
				Value:       serpent.StringOf(&fromBuild),
			},
			{
				Flag:        "version",
				Description: "The name or ID of the version that the plan runs. Without it, the plan runs the version of the build that holds the current state. Needed when the foundation has no state.",
				Value:       serpent.StringOf(&version),
			},
			{
				Flag:        "force",
				Description: "Push a state of another lineage, or with a lower serial, than the current state.",
				Value:       serpent.BoolOf(&force),
			},
		},
		Handler: func(inv *serpent.Invocation) error {
			var (
				state []byte
				err   error
			)
			switch {
			case len(inv.Args) > 1 && inv.Args[1] != "-":
				state, err = os.ReadFile(inv.Args[1])
			case len(inv.Args) > 1 || !isTTYIn(inv):
				state, err = io.ReadAll(inv.Stdin)
			default:
				return xerrors.New("give a state file, or - to read the state from stdin")
			}
			if err != nil {
				return xerrors.Errorf("read the state: %w", err)
			}

			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			foundation, err := readFoundation(inv, client, org, inv.Args[0])
			if err != nil {
				return err
			}
			warnFoundationStateIncomplete(inv, foundation)

			var expected *uuid.UUID
			switch {
			case fromBuild != "":
				from, err := readFoundationBuild(inv, client, org, foundation, fromBuild)
				if err != nil {
					return err
				}
				if foundation.StateBuildID == nil {
					return xerrors.Errorf("foundation %q has no state; push without --from-build", foundation.Name)
				}
				if from.ID != *foundation.StateBuildID {
					current, err := readFoundationBuild(inv, client, org, foundation, foundation.StateBuildID.String())
					if err != nil {
						return err
					}
					return xerrors.Errorf("the state of foundation %q is on build %d, not build %d. Pull it again with state pull", foundation.Name, current.BuildNumber, from.BuildNumber)
				}
				expected = &from.ID
			case foundation.StateBuildID != nil:
				return xerrors.Errorf("foundation %q has state: pass --from-build with the build that state pull named", foundation.Name)
			}
			versionID, err := readFoundationVersionID(inv, client, org, foundation, version)
			if err != nil {
				return err
			}

			req := codersdk.SetFoundationStateRequest{
				State:                state,
				ExpectedStateBuildID: expected,
				Force:                force,
			}
			if versionID.Valid {
				req.VersionID = &versionID.UUID
			}
			plan, err := client.SetFoundationState(inv.Context(), org.ID, foundation.ID.String(), req)
			if err != nil {
				return xerrors.Errorf("push the state of foundation %q: %w", foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stderr, "State of foundation %q replaced; build %d holds it.\n", foundation.Name, plan.BuildNumber)
			// The state is replaced already, so an interrupt leaves the Plan.
			plan, err = followFoundationBuild(inv, client, org, foundation, plan, interruptLeaves)
			if err != nil {
				return xerrors.Errorf("the pushed state stays the current state of foundation %q: %w", foundation.Name, err)
			}
			if err := printFoundationPlan(inv, plan); err != nil {
				return err
			}
			printFoundationApplyHint(inv, org, foundation, plan)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
