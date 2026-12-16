package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// readFoundation reads the foundation that a command names by its name or
// ID. The command names it by the returned ID in every later request.
func readFoundation(inv *serpent.Invocation, client *codersdk.ExperimentalClient, org codersdk.Organization, name string) (codersdk.Foundation, error) {
	foundation, err := client.Foundation(inv.Context(), org.ID, name)
	if err != nil {
		return codersdk.Foundation{}, xerrors.Errorf("read foundation %q: %w", name, err)
	}
	return foundation, nil
}

// warnDestroyProtectionOff writes a warning to stderr while the destroy
// protection of the foundation is off.
func warnDestroyProtectionOff(inv *serpent.Invocation, foundation codersdk.Foundation) {
	if !foundation.PreventDestroyWithWorkspaces {
		cliui.Warn(inv.Stderr, fmt.Sprintf("Destroy protection is off for foundation %q.", foundation.Name))
	}
}

// parseFoundationProvisionerTags returns the tags of a --provisioner-tag flag
// that replaces every tag. A single "-" gives no tags.
func parseFoundationProvisionerTags(raw []string) (map[string]string, error) {
	if len(raw) == 1 && strings.TrimSpace(raw[0]) == "-" {
		return map[string]string{}, nil
	}
	if len(raw) == 0 {
		return nil, xerrors.New("give tags as key=value, or --provisioner-tag=- to remove them all")
	}
	return ParseProvisionerTags(raw)
}

// confirmFoundation asks the question, whose default answer is no. A closed
// stdin gives an error that names --yes.
func confirmFoundation(inv *serpent.Invocation, question string) error {
	_, err := cliui.Prompt(inv, cliui.PromptOptions{
		Text:      question,
		IsConfirm: true,
		Default:   cliui.ConfirmNo,
	})
	if errors.Is(err, io.EOF) {
		return xerrors.New("no answer on stdin; pass --yes")
	}
	return err
}

func (r *RootCmd) foundationsEdit() *serpent.Command {
	var (
		orgContext        = NewOrganizationContext()
		name              string
		displayName       string
		description       string
		icon              string
		provisionerTags   []string
		destroyProtection bool
	)
	cmd := &serpent.Command{
		Use:        "edit <name>",
		Short:      "Edit the settings of a foundation",
		Long:       "Only the settings of the flags given change. Needs the update permission on the foundation.",
		Middleware: serpent.RequireNArgs(1),
		Options: serpent.OptionSet{
			{
				Flag:        "name",
				Description: "The new name of the foundation.",
				Value:       serpent.StringOf(&name),
			},
			{
				Flag:        "display-name",
				Description: "The display name of the foundation.",
				Value:       serpent.StringOf(&displayName),
			},
			{
				Flag:        "description",
				Description: "The description of the foundation.",
				Value:       serpent.StringOf(&description),
			},
			{
				Flag:        "icon",
				Description: "The icon of the foundation.",
				Value:       serpent.StringOf(&icon),
			},
			{
				Flag:        "provisioner-tag",
				Description: "A tag, as key=value, that a provisioner must have to run the builds of the foundation. Repeat it for each tag. The tags given replace every tag; --provisioner-tag=- removes them all.",
				Value:       serpent.StringArrayOf(&provisionerTags),
			},
			{
				Flag:        "destroy-protection",
				Description: "Sets prevent_destroy_with_workspaces: whether a Destroy, an Apply that removes every resource, or a delete of the foundation is refused while workspaces depend on it. Changing it needs the apply permission.",
				Value:       serpent.BoolOf(&destroyProtection),
			},
		},
		Handler: func(inv *serpent.Invocation) error {
			flags := inv.ParsedFlags()
			var req codersdk.UpdateFoundationRequest
			if flags.Changed("name") {
				req.Name = &name
			}
			if flags.Changed("display-name") {
				req.DisplayName = &displayName
			}
			if flags.Changed("description") {
				req.Description = &description
			}
			if flags.Changed("icon") {
				req.Icon = &icon
			}
			if flags.Changed("provisioner-tag") {
				tags, err := parseFoundationProvisionerTags(provisionerTags)
				if err != nil {
					return err
				}
				req.ProvisionerTags = &tags
			}
			if flags.Changed("destroy-protection") {
				req.PreventDestroyWithWorkspaces = &destroyProtection
			}
			if req == (codersdk.UpdateFoundationRequest{}) {
				return xerrors.New("give at least one flag of a setting to change")
			}

			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			foundation, err := readFoundation(inv, client, org, inv.Args[0])
			if err != nil {
				return err
			}
			updated, err := client.UpdateFoundation(inv.Context(), org.ID, foundation.ID.String(), req)
			if err != nil {
				return xerrors.Errorf("update foundation %q: %w", foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Foundation %q updated.\n", updated.Name)
			warnDestroyProtectionOff(inv, updated)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsDelete() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		orphan     bool
		force      bool
	)
	cmd := &serpent.Command{
		Use:     "delete <name>",
		Aliases: []string{"rm"},
		Short:   "Delete a foundation",
		Long: "A foundation whose state holds resources is deleted with --orphan, which leaves them in place. " +
			"Needs the delete permission on the foundation. Also apply when the foundation has state or with --orphan, and attach with --force.",
		Middleware: serpent.RequireNArgs(1),
		Options: serpent.OptionSet{
			{
				Flag:        "orphan",
				Description: "Delete the foundation while its state holds resources, and leave the resources in place.",
				Value:       serpent.BoolOf(&orphan),
			},
			{
				Flag:        "force",
				Description: "Delete the foundation while templates are attached to it, and detach them.",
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
			var attached []string
			for _, template := range foundation.Templates {
				if template.Attached {
					attached = append(attached, fmt.Sprintf("%q", template.Name))
				}
			}
			if len(attached) > 0 && !force {
				return xerrors.Errorf("templates are attached to foundation %q: %s. --force detaches them and deletes the foundation", foundation.Name, strings.Join(attached, ", "))
			}
			if orphan && foundation.StateBuildID != nil {
				cliui.Warn(inv.Stderr, "The resources in the state of the foundation stay in place.",
					"After the delete, no command reads its state. Run state pull first to keep it.")
			}
			if len(attached) > 0 {
				cliui.Warn(inv.Stderr, "The delete detaches the templates "+strings.Join(attached, ", ")+".")
			}
			if err := confirmFoundation(inv, fmt.Sprintf("Delete foundation %q?", foundation.Name)); err != nil {
				return err
			}
			err = client.DeleteFoundation(inv.Context(), org.ID, foundation.ID.String(), codersdk.DeleteFoundationOptions{
				Orphan: orphan,
				Force:  force,
			})
			if err != nil {
				return xerrors.Errorf("delete foundation %q: %w", foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Foundation %q deleted.\n", foundation.Name)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
