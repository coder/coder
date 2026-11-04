package cli

import (
	"fmt"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) foundationsEdit() *serpent.Command {
	var (
		orgContext      = NewOrganizationContext()
		name            string
		displayName     string
		description     string
		icon            string
		provisionerTags []string
		preventDestroy  bool
	)
	cmd := &serpent.Command{
		Use:   "edit <foundation>",
		Short: "Edit the settings of a foundation",
		Long: "Only the settings whose flags are set change. Changing destroy protection requires " +
			"permission to apply the foundation. New provisioner tags take effect on the next build.",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			var req codersdk.UpdateFoundationRequest
			if userSetOption(inv, "name") {
				if err := codersdk.NameValid(name); err != nil {
					return xerrors.Errorf("foundation name %q is invalid: %w", name, err)
				}
				req.Name = &name
			}
			if userSetOption(inv, "display-name") {
				req.DisplayName = &displayName
			}
			if userSetOption(inv, "description") {
				req.Description = &description
			}
			if userSetOption(inv, "icon") {
				req.Icon = &icon
			}
			if userSetOption(inv, "provisioner-tag") {
				tags := map[string]string{}
				// Passing --provisioner-tag="-" clears the tags, as it does
				// for `coder templates push`.
				if len(provisionerTags) != 1 || strings.TrimSpace(provisionerTags[0]) != "-" {
					var err error
					tags, err = ParseProvisionerTags(provisionerTags)
					if err != nil {
						return err
					}
				}
				req.ProvisionerTags = &tags
			}
			if userSetOption(inv, "prevent-destroy-with-workspaces") {
				req.PreventDestroyWithWorkspaces = &preventDestroy
			}
			if req == (codersdk.UpdateFoundationRequest{}) {
				return xerrors.New("no changes requested: set at least one flag to change")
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
			updated, err := exp.UpdateFoundation(ctx, foundation.ID, req)
			if err != nil {
				return xerrors.Errorf("update foundation %q: %w", foundation.Name, err)
			}

			_, _ = fmt.Fprintf(inv.Stdout, "Foundation %s was updated.\n", cliui.Keyword(updated.Name))
			_, _ = fmt.Fprintf(inv.Stdout, "Provisioner tags: %s\n", foundationTagsDisplay(updated.ProvisionerTags))
			_, _ = fmt.Fprintf(inv.Stdout, "Prevent destroy with workspaces: %t\n", updated.PreventDestroyWithWorkspaces)
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{
		{
			Flag:        "name",
			Description: "Rename the foundation.",
			Value:       serpent.StringOf(&name),
		},
		{
			Flag:        "display-name",
			Description: "Edit the display name of the foundation.",
			Value:       serpent.StringOf(&displayName),
		},
		{
			Flag:        "description",
			Description: "Edit the description of the foundation.",
			Value:       serpent.StringOf(&description),
		},
		{
			Flag:        "icon",
			Description: "Edit the icon path or external URL of the foundation.",
			Value:       serpent.StringOf(&icon),
		},
		{
			Flag:        "provisioner-tag",
			Description: "Replace the tags that target provisioner daemons for the foundation's builds. To remove all tags, use --provisioner-tag=\"-\".",
			Value:       serpent.StringArrayOf(&provisionerTags),
		},
		{
			Flag:        "prevent-destroy-with-workspaces",
			Description: "Block Destroy while workspaces depend on the foundation. Changing this requires permission to apply the foundation.",
			Value:       serpent.BoolOf(&preventDestroy),
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
