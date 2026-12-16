package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) foundationsCommand() *serpent.Command {
	return &serpent.Command{
		Use:   "foundations",
		Short: "Manage foundations",
		Long:  "A foundation is Terraform that Coder applies once and whose outputs the workspaces of its templates read.",
		Handler: func(inv *serpent.Invocation) error {
			return inv.Command.HelpHandler(inv)
		},
		Children: []*serpent.Command{
			r.foundationsList(),
			r.foundationsCreate(),
			r.foundationsEdit(),
			r.foundationsDelete(),
			r.foundationsPush(),
			r.foundationsVersions(),
			r.foundationsPlan(),
			r.foundationsApply(),
			r.foundationsDestroy(),
			r.foundationsBuilds(),
			r.foundationsCancel(),
			r.foundationsOutputs(),
			r.foundationsState(),
			r.foundationsAttach(),
			r.foundationsDetach(),
		},
	}
}

// foundationsClient returns the experimental client and the organization a
// foundations command runs in.
func (r *RootCmd) foundationsClient(inv *serpent.Invocation, orgContext *OrganizationContext) (*codersdk.ExperimentalClient, codersdk.Organization, error) {
	client, err := r.InitClient(inv)
	if err != nil {
		return nil, codersdk.Organization{}, err
	}
	org, err := orgContext.Selected(inv, client)
	if err != nil {
		return nil, codersdk.Organization{}, xerrors.Errorf("current organization: %w", err)
	}
	return codersdk.NewExperimentalClient(client), org, nil
}

// foundationHint returns a foundations command, run in the organization, for
// a hint.
func foundationHint(org codersdk.Organization, args ...string) string {
	return fmt.Sprintf("coder exp foundations %s --org %s", strings.Join(args, " "), org.Name)
}

// foundationRow is a foundation as the table of list shows it.
type foundationRow struct {
	Name              string                    `json:"-" table:"name,default_sort"`
	DisplayName       string                    `json:"-" table:"display name"`
	Status            codersdk.FoundationStatus `json:"-" table:"status"`
	DestroyProtection string                    `json:"-" table:"destroy protection"`
	ProvisionerTags   string                    `json:"-" table:"provisioner tags"`
	LastUpdated       time.Time                 `json:"-" table:"last updated"`
	CreatedAt         time.Time                 `json:"-" table:"created at"`
	ID                uuid.UUID                 `json:"-" table:"id"`
}

func foundationRows(foundations []codersdk.Foundation) []foundationRow {
	rows := make([]foundationRow, 0, len(foundations))
	for _, foundation := range foundations {
		rows = append(rows, foundationRow{
			Name:              foundation.Name,
			DisplayName:       foundation.DisplayName,
			Status:            foundation.Status,
			DestroyProtection: destroyProtectionText(foundation),
			ProvisionerTags:   formatProvisionerTags(foundation.ProvisionerTags),
			LastUpdated:       foundation.UpdatedAt,
			CreatedAt:         foundation.CreatedAt,
			ID:                foundation.ID,
		})
	}
	return rows
}

// destroyProtectionText is "on" or "off".
func destroyProtectionText(foundation codersdk.Foundation) string {
	if foundation.PreventDestroyWithWorkspaces {
		return "on"
	}
	return "off"
}

// formatProvisionerTags returns the tags as key=value pairs in the order of
// their keys.
func formatProvisionerTags(tags map[string]string) string {
	pairs := make([]string, 0, len(tags))
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		pairs = append(pairs, key+"="+tags[key])
	}
	return strings.Join(pairs, " ")
}

func (r *RootCmd) foundationsList() *serpent.Command {
	orgContext := NewOrganizationContext()
	formatter := cliui.NewOutputFormatter(
		cliui.ChangeFormatterData(
			cliui.TableFormat([]foundationRow{}, []string{"name", "status", "destroy protection", "last updated"}),
			func(data any) (any, error) {
				foundations, ok := data.([]codersdk.Foundation)
				if !ok {
					return nil, xerrors.Errorf("expected []codersdk.Foundation, got %T", data)
				}
				return foundationRows(foundations), nil
			},
		),
		cliui.JSONFormat(),
	)
	cmd := &serpent.Command{
		Use:        "list",
		Short:      "List the foundations of the organization",
		Aliases:    []string{"ls"},
		Middleware: serpent.RequireNArgs(0),
		Handler: func(inv *serpent.Invocation) error {
			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			foundations, err := client.Foundations(inv.Context(), org.ID)
			if err != nil {
				return xerrors.Errorf("list foundations: %w", err)
			}
			out, err := formatter.Format(inv.Context(), foundations)
			if err != nil {
				return xerrors.Errorf("format output: %w", err)
			}
			if out == "" {
				_, _ = fmt.Fprintf(inv.Stderr, "No foundations found. Create one with:\n\n  %s\n", foundationHint(org, "create", "<name>"))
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

func (r *RootCmd) foundationsCreate() *serpent.Command {
	var (
		orgContext      = NewOrganizationContext()
		displayName     string
		description     string
		icon            string
		provisionerTags []string
	)
	cmd := &serpent.Command{
		Use:        "create <name>",
		Short:      "Create a foundation",
		Long:       "A new foundation has destroy protection on. Push its first version with push. Needs the create permission on foundations in the organization.",
		Middleware: serpent.RequireNArgs(1),
		Options: serpent.OptionSet{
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
				Description: "A tag, as key=value, that a provisioner must have to run the builds of the foundation. Repeat it for each tag.",
				Value:       serpent.StringArrayOf(&provisionerTags),
			},
		},
		Handler: func(inv *serpent.Invocation) error {
			tags, err := ParseProvisionerTags(provisionerTags)
			if err != nil {
				return err
			}
			client, org, err := r.foundationsClient(inv, orgContext)
			if err != nil {
				return err
			}
			foundation, err := client.CreateFoundation(inv.Context(), org.ID, codersdk.CreateFoundationRequest{
				Name:            inv.Args[0],
				DisplayName:     displayName,
				Description:     description,
				Icon:            icon,
				ProvisionerTags: tags,
			})
			if err != nil {
				return xerrors.Errorf("create foundation: %w", err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Foundation %q created.\n", foundation.Name)
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}
