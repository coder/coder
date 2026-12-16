package cli

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// foundationBuildRow is a build as the table of builds shows it.
type foundationBuildRow struct {
	Number    int32                         `json:"-" table:"number,nosort"`
	Action    string                        `json:"-" table:"action"`
	Version   string                        `json:"-" table:"version"`
	Status    codersdk.ProvisionerJobStatus `json:"-" table:"status"`
	Initiator string                        `json:"-" table:"initiator"`
	CreatedAt time.Time                     `json:"-" table:"created at"`
	ID        uuid.UUID                     `json:"-" table:"id"`
	Error     string                        `json:"-" table:"error"`
}

func (r *RootCmd) foundationsBuilds() *serpent.Command {
	orgContext := NewOrganizationContext()
	formatter := cliui.NewOutputFormatter(
		cliui.ChangeFormatterData(
			cliui.TableFormat([]foundationBuildRow{}, []string{"number", "action", "version", "status", "initiator", "created at"}),
			func(data any) (any, error) {
				builds, ok := data.([]codersdk.FoundationBuild)
				if !ok {
					return nil, xerrors.Errorf("expected []codersdk.FoundationBuild, got %T", data)
				}
				rows := make([]foundationBuildRow, 0, len(builds))
				for _, build := range builds {
					rows = append(rows, foundationBuildRow{
						Number:    build.BuildNumber,
						Action:    foundationBuildActionName(build),
						Version:   build.FoundationVersionName,
						Status:    build.Job.Status,
						Initiator: build.InitiatorName,
						CreatedAt: build.CreatedAt,
						ID:        build.ID,
						Error:     build.Job.Error,
					})
				}
				return rows, nil
			},
		),
		cliui.JSONFormat(),
	)
	cmd := &serpent.Command{
		Use:        "builds <name>",
		Short:      "List the builds of a foundation, newest first",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			foundation, err := readFoundation(inv, client, org, inv.Args[0])
			if err != nil {
				return err
			}
			builds, err := client.FoundationBuilds(inv.Context(), org.ID, foundation.ID.String(), codersdk.Pagination{})
			if err != nil {
				return xerrors.Errorf("list the builds of foundation %q: %w", foundation.Name, err)
			}
			out, err := formatter.Format(inv.Context(), builds)
			if err != nil {
				return xerrors.Errorf("format output: %w", err)
			}
			if out == "" {
				_, _ = fmt.Fprintf(inv.Stderr, "Foundation %q has no builds. Plan one with:\n\n  %s\n", foundation.Name, foundationHint(org, "plan", foundation.Name))
				return nil
			}
			_, _ = fmt.Fprintln(inv.Stdout, out)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	formatter.AttachOptions(&cmd.Options)
	return cmd
}

// foundationBuildSilentAfter is how long the provisioner that holds an Apply
// or a Destroy may go without updating the build's job before the build is
// silent.
const foundationBuildSilentAfter = 5 * time.Minute

// foundationBuildSilence returns how long the provisioner that holds the
// build has not updated its job, and whether the build is silent: an Apply or
// a Destroy that a provisioner holds, that is not completed, and whose job
// was last updated more than foundationBuildSilentAfter ago.
func foundationBuildSilence(build codersdk.FoundationBuild, now time.Time) (time.Duration, bool) {
	if build.Action == codersdk.FoundationBuildActionPlan || build.LastHeartbeatAt == nil || build.Job.CompletedAt != nil {
		return 0, false
	}
	silence := now.Sub(*build.LastHeartbeatAt)
	return silence, silence > foundationBuildSilentAfter
}

func (r *RootCmd) foundationsCancel() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		force      bool
	)
	cmd := &serpent.Command{
		Use:   "cancel <name> <build>",
		Short: "Cancel a build of a foundation",
		Long: "The build is named by its number or ID. Without --force, a build that a provisioner holds ends when the provisioner returns. " +
			"Canceling a Plan needs the update permission on the foundation; an Apply or a Destroy needs apply.",
		Middleware: serpent.RequireNArgs(2),
		Options: serpent.OptionSet{
			{
				Flag:        "force",
				Description: "End the build at once, and have its provisioner kill Terraform.",
				Value:       serpent.BoolOf(&force),
			},
			cliui.SkipPromptOption(),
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
			build, err := readFoundationBuild(inv, client, org, foundation, inv.Args[1])
			if err != nil {
				return err
			}
			if silence, silent := foundationBuildSilence(build, time.Now()); silent {
				line := "A cancel waits for the provisioner. --force ends the build at once."
				if force {
					line = "Terraform may still be running on it."
				}
				cliui.Warn(inv.Stderr, fmt.Sprintf("The provisioner of build %d was last heard from %s ago, at %s.",
					build.BuildNumber, silence.Round(time.Second), build.LastHeartbeatAt.Format(time.RFC3339)), line)
			}
			if force {
				if err := confirmFoundation(inv, fmt.Sprintf("End build %d of foundation %q at once?", build.BuildNumber, foundation.Name)); err != nil {
					return err
				}
			}
			resp, err := client.CancelFoundationBuild(inv.Context(), org.ID, foundation.ID.String(), build.ID.String(), codersdk.CancelFoundationBuildOptions{Force: force})
			if err != nil {
				return xerrors.Errorf("cancel build %d of foundation %q: %w", build.BuildNumber, foundation.Name, err)
			}
			_, _ = fmt.Fprintln(inv.Stdout, resp.Message)
			if resp.Detail != "" {
				_, _ = fmt.Fprintln(inv.Stdout, resp.Detail)
			}
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
