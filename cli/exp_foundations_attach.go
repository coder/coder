package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) foundationsAttach() *serpent.Command {
	orgContext := NewOrganizationContext()
	cmd := &serpent.Command{
		Use:   "attach <foundation> <template>",
		Short: "Attach a template to a foundation, or switch it from its current one",
		Long: "No Terraform runs. New workspace builds of the template receive the foundation's " +
			"current outputs right away, but the foundation's resources cover the template only " +
			"after its next Apply. Until then, the template is pending Apply.",
		Middleware: serpent.RequireNArgs(2),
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
			template, err := client.TemplateByName(ctx, organization.ID, inv.Args[1])
			if err != nil {
				return xerrors.Errorf("get template %q: %w", inv.Args[1], err)
			}

			updated, err := exp.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{
				FoundationID: foundation.ID,
			})
			if err != nil {
				return xerrors.Errorf("attach template %q to foundation %q: %w", template.Name, foundation.Name, err)
			}

			_, _ = fmt.Fprintf(inv.Stdout, "Template %s is attached to foundation %s.\n",
				cliui.Keyword(updated.Name), cliui.Keyword(foundation.Name))
			warnNoFoundationCapableDaemon(inv, client, updated)

			// Reattaching a template that was detached since the last Apply
			// leaves it covered, so check before reporting it as pending.
			foundation, err = exp.Foundation(ctx, foundation.ID)
			if err != nil {
				return xerrors.Errorf("get foundation %q: %w", inv.Args[0], err)
			}
			for _, covered := range foundation.Templates {
				if covered.ID == template.ID && covered.InLastApply {
					_, _ = fmt.Fprintln(inv.Stdout, "The foundation's last Apply already covers the template.")
					return nil
				}
			}
			_, _ = fmt.Fprintf(inv.Stdout, "The template is pending Apply: the foundation covers it only after its next Apply. Run %s to include it.\n",
				foundationCommand(orgContext, organization, "apply", foundation.Name))
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

// foundationRequiredAPIMinor is the provisioner API minor version that every
// build of a template attached to a foundation requires. Keep in sync with
// RequiredAPIMinor in coderd/foundation.
const foundationRequiredAPIMinor = 21

// warnNoFoundationCapableDaemon warns when no provisioner daemon that matches
// the template's active version tags and acquires workspace builds reports
// the API version that builds of a foundation consumer require. Those
// builds, including autostop, would stay pending.
func warnNoFoundationCapableDaemon(inv *serpent.Invocation, client *codersdk.Client, template codersdk.Template) {
	ctx := inv.Context()
	version, err := client.TemplateVersion(ctx, template.ActiveVersionID)
	if err != nil {
		cliui.Warnf(inv.Stderr, "Could not check provisioner versions for template %s: %v", template.Name, err)
		return
	}
	daemons, err := client.OrganizationProvisionerDaemons(ctx, template.OrganizationID, &codersdk.OrganizationProvisionerDaemonsOptions{
		Tags: version.Job.Tags,
	})
	if err != nil {
		cliui.Warnf(inv.Stderr, "Could not check provisioner versions for template %s: %v", template.Name, err)
		return
	}
	for _, daemon := range daemons {
		if !slices.Contains(daemon.Provisioners, template.Provisioner) {
			continue
		}
		if len(daemon.JobTypes) > 0 && !slices.Contains(daemon.JobTypes, codersdk.ProvisionerJobTypeWorkspaceBuild) {
			continue
		}
		if provisionerAPIMinor(daemon.APIVersion) >= foundationRequiredAPIMinor {
			return
		}
	}
	cliui.Warnf(inv.Stderr, "No provisioner daemon that matches template %s reports API version 1.%d or later. "+
		"Its workspace builds, including autostop, stay pending until one does.",
		template.Name, foundationRequiredAPIMinor)
}

// provisionerAPIMinor returns the minor version of a provisioner API version
// such as "1.21". A version that does not parse counts as 0, as it does when
// coderd routes jobs.
func provisionerAPIMinor(apiVersion string) int {
	_, minor, ok := strings.Cut(apiVersion, ".")
	if !ok {
		return 0
	}
	value, err := strconv.Atoi(minor)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func (r *RootCmd) foundationsDetach() *serpent.Command {
	orgContext := NewOrganizationContext()
	cmd := &serpent.Command{
		Use:   "detach <template>",
		Short: "Detach a template from its foundation",
		Long: "New workspace builds of the template stop receiving the foundation's outputs. The " +
			"foundation's resources keep covering the template until its next Apply. Detaching " +
			"requires permission to use the foundation.",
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
			template, err := client.TemplateByName(ctx, organization.ID, inv.Args[0])
			if err != nil {
				return xerrors.Errorf("get template %q: %w", inv.Args[0], err)
			}

			exp := codersdk.NewExperimentalClient(client)
			if _, err := exp.DeleteTemplateFoundation(ctx, template.ID); err != nil {
				return xerrors.Errorf("detach template %q: %w", template.Name, err)
			}
			if template.FoundationID == nil {
				_, _ = fmt.Fprintf(inv.Stdout, "Template %s is not attached to a foundation.\n", cliui.Keyword(template.Name))
				return nil
			}

			// The name is only for the message, so fall back to the ID if
			// the foundation cannot be read.
			previous := template.FoundationID.String()
			if foundation, err := exp.Foundation(ctx, *template.FoundationID); err == nil {
				previous = foundation.Name
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Template %s was detached from foundation %s.\n",
				cliui.Keyword(template.Name), cliui.Keyword(previous))
			_, _ = fmt.Fprintln(inv.Stdout, "The foundation's resources keep covering the template until its next Apply.")
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
