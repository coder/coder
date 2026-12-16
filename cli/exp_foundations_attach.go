package cli

import (
	"fmt"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// readTemplate reads the template of the organization that a command names.
func readTemplate(inv *serpent.Invocation, client *codersdk.ExperimentalClient, org codersdk.Organization, name string) (codersdk.Template, error) {
	template, err := client.TemplateByName(inv.Context(), org.ID, name)
	if err != nil {
		return codersdk.Template{}, xerrors.Errorf("read template %q: %w", name, err)
	}
	return template, nil
}

func (r *RootCmd) foundationsAttach() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		force      bool
	)
	cmd := &serpent.Command{
		Use:   "attach <foundation> <template>",
		Short: "Attach a template to a foundation, or switch it to the foundation",
		Long: "The workspaces of an attached template read the outputs of the foundation. " +
			"Needs the update permission on the template and attach on the foundation. A switch also needs attach on the template's current foundation.",
		Middleware: serpent.RequireNArgs(2),
		Options: serpent.OptionSet{
			{
				Flag:        "force",
				Description: "Switch the template while the switch drops outputs that its current foundation publishes.",
				Value:       serpent.BoolOf(&force),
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
			template, err := readTemplate(inv, client, org, inv.Args[1])
			if err != nil {
				return err
			}
			_, err = client.UpdateTemplateFoundation(inv.Context(), template.ID, codersdk.UpdateTemplateFoundationRequest{
				FoundationID: foundation.ID,
				Force:        force,
			})
			if err != nil {
				return xerrors.Errorf("attach template %q to foundation %q: %w", template.Name, foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Template %q attached to foundation %q.\n", template.Name, foundation.Name)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsDetach() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		force      bool
	)
	cmd := &serpent.Command{
		Use:        "detach <template>",
		Short:      "Detach a template from its foundation",
		Long:       "Needs the update permission on the template and attach on its foundation.",
		Middleware: serpent.RequireNArgs(1),
		Options: serpent.OptionSet{
			{
				Flag:        "force",
				Description: "Detach the template while its foundation publishes outputs.",
				Value:       serpent.BoolOf(&force),
			},
		},
		Handler: func(inv *serpent.Invocation) error {
			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			template, err := readTemplate(inv, client, org, inv.Args[0])
			if err != nil {
				return err
			}
			if template.FoundationID == nil {
				_, _ = fmt.Fprintf(inv.Stdout, "Template %q is not attached to a foundation.\n", template.Name)
				return nil
			}
			_, err = client.DeleteTemplateFoundation(inv.Context(), template.ID, codersdk.DeleteTemplateFoundationOptions{Force: force})
			if err != nil {
				return xerrors.Errorf("detach template %q: %w", template.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Template %q detached from its foundation.\n", template.Name)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
