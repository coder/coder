package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/serpent"
)

// foundationSensitiveMask replaces the value of a sensitive output. The API
// never returns sensitive values, so the mask only signals that one exists.
const foundationSensitiveMask = "********"

func (r *RootCmd) foundationsCommand() *serpent.Command {
	return &serpent.Command{
		Use:     "foundations",
		Aliases: []string{"foundation"},
		Short:   "Manage foundations, the shared infrastructure that templates attach to",
		Long: "Foundations are organization-scoped Terraform deployments of shared infrastructure, " +
			"such as networks, namespaces, and clusters. Templates attach to a foundation and read " +
			"its outputs. The API and these commands are experimental and require the " +
			"\"foundations\" experiment.\n" +
			FormatExamples(
				Example{
					Description: "Create a foundation from the Terraform files in the current directory",
					Command:     "coder exp foundations create network",
				},
				Example{
					Description: "Upload a new version of a foundation's files",
					Command:     "coder exp foundations push network --directory ./network",
				},
				Example{
					Description: "Attach a template to a foundation",
					Command:     "coder exp foundations attach network my-template",
				},
				Example{
					Description: "Preview the changes of the latest version",
					Command:     "coder exp foundations plan network",
				},
				Example{
					Description: "Apply exactly the changes that Plan build 3 showed",
					Command:     "coder exp foundations apply network --plan 3",
				},
			),
		Handler: func(inv *serpent.Invocation) error {
			return inv.Command.HelpHandler(inv)
		},
		Children: []*serpent.Command{
			r.foundationsList(),
			r.foundationsCreate(),
			r.foundationsEdit(),
			r.foundationsPush(),
			r.foundationsOutputs(),
			r.foundationsAttach(),
			r.foundationsDetach(),
			r.foundationsPlan(),
			r.foundationsApply(),
			r.foundationsDestroy(),
			r.foundationsDelete(),
			r.foundationsBuilds(),
			r.foundationsState(),
			r.foundationsReconcile(),
		},
	}
}

type foundationTableRow struct {
	Name              string                    `table:"name,default_sort"`
	DisplayName       string                    `table:"display name"`
	Status            codersdk.FoundationStatus `table:"status"`
	LatestVersion     string                    `table:"latest version"`
	AppliedVersion    string                    `table:"applied version"`
	AttachedTemplates int                       `table:"attached templates"`
	Outputs           int                       `table:"outputs"`
	ID                uuid.UUID                 `table:"id"`
	PreventDestroy    bool                      `table:"prevent destroy with workspaces"`
}

func foundationTableRows(foundations []codersdk.Foundation, versionNames map[uuid.UUID]string) []foundationTableRow {
	versionName := func(id *uuid.UUID) string {
		if id == nil {
			return ""
		}
		return versionNames[*id]
	}
	rows := make([]foundationTableRow, 0, len(foundations))
	for _, f := range foundations {
		attached := 0
		for _, template := range f.Templates {
			if template.Associated {
				attached++
			}
		}
		rows = append(rows, foundationTableRow{
			Name:              f.Name,
			DisplayName:       f.DisplayName,
			Status:            f.Status,
			LatestVersion:     versionName(f.LatestVersionID),
			AppliedVersion:    versionName(f.AppliedVersionID),
			AttachedTemplates: attached,
			Outputs:           len(f.Outputs),
			ID:                f.ID,
			PreventDestroy:    f.PreventDestroyWithWorkspaces,
		})
	}
	return rows
}

func (r *RootCmd) foundationsList() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		// versionNames is filled in by the handler before formatting a
		// table, since foundations reference versions only by ID.
		versionNames map[uuid.UUID]string
		formatter    = cliui.NewOutputFormatter(
			cliui.ChangeFormatterData(
				cliui.TableFormat([]foundationTableRow{}, []string{
					"name", "display name", "status", "latest version",
					"applied version", "attached templates", "outputs",
				}),
				func(data any) (any, error) {
					foundations, ok := data.([]codersdk.Foundation)
					if !ok {
						return nil, xerrors.Errorf("expected []codersdk.Foundation, got %T", data)
					}
					return foundationTableRows(foundations, versionNames), nil
				},
			),
			cliui.JSONFormat(),
		)
	)
	cmd := &serpent.Command{
		Use:        "list",
		Aliases:    []string{"ls"},
		Short:      "List the foundations in an organization",
		Middleware: serpent.RequireNArgs(0),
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
			foundations, err := exp.Foundations(ctx, organization.ID)
			if err != nil {
				return xerrors.Errorf("list foundations: %w", err)
			}
			if foundations == nil {
				foundations = []codersdk.Foundation{}
			}
			if formatter.FormatID() == "table" {
				versionNames, err = foundationVersionNames(ctx, exp, foundations)
				if err != nil {
					return err
				}
			}

			out, err := formatter.Format(ctx, foundations)
			if err != nil {
				return xerrors.Errorf("format output: %w", err)
			}
			if out == "" {
				_, _ = fmt.Fprintf(inv.Stderr, "No foundations found in organization %q. Create one:\n\n", organization.Name)
				_, _ = fmt.Fprintln(inv.Stderr, "  "+cliui.Code("coder exp foundations create <name> --directory <dir>"))
				return nil
			}
			_, _ = fmt.Fprintln(inv.Stdout, out)
			return nil
		},
	}
	formatter.AttachOptions(&cmd.Options)
	orgContext.AttachOptions(cmd)
	return cmd
}

// foundationVersionNames maps the latest and applied version IDs of the
// given foundations to the versions' names.
func foundationVersionNames(ctx context.Context, client *codersdk.ExperimentalClient, foundations []codersdk.Foundation) (map[uuid.UUID]string, error) {
	names := map[uuid.UUID]string{}
	for _, f := range foundations {
		for _, id := range []*uuid.UUID{f.LatestVersionID, f.AppliedVersionID} {
			if id == nil {
				continue
			}
			if _, ok := names[*id]; ok {
				continue
			}
			version, err := client.FoundationVersion(ctx, f.ID, *id)
			if err != nil {
				return nil, xerrors.Errorf("get version %s of foundation %q: %w", *id, f.Name, err)
			}
			names[*id] = version.Name
		}
	}
	return names, nil
}

type foundationOutputRow struct {
	Name      string `table:"name,default_sort"`
	Type      string `table:"type"`
	Sensitive bool   `table:"sensitive"`
	Value     string `table:"value"`
}

func foundationOutputRows(outputs []codersdk.FoundationOutput) []foundationOutputRow {
	rows := make([]foundationOutputRow, 0, len(outputs))
	for _, output := range outputs {
		value := foundationSensitiveMask
		if !output.Sensitive {
			value = foundationJSONDisplay(output.Value)
		}
		rows = append(rows, foundationOutputRow{
			Name:      output.Name,
			Type:      foundationJSONDisplay(output.Type),
			Sensitive: output.Sensitive,
			Value:     value,
		})
	}
	return rows
}

// foundationJSONDisplay renders a JSON encoded output type or value for a
// table. Strings are shown without quotes and everything else as compact
// JSON.
func foundationJSONDisplay(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return string(raw)
	}
	return compact.String()
}

func (r *RootCmd) foundationsOutputs() *serpent.Command {
	var (
		orgContext = NewOrganizationContext()
		formatter  = cliui.NewOutputFormatter(
			cliui.ChangeFormatterData(
				cliui.TableFormat([]foundationOutputRow{}, []string{"name", "type", "sensitive", "value"}),
				func(data any) (any, error) {
					outputs, ok := data.([]codersdk.FoundationOutput)
					if !ok {
						return nil, xerrors.Errorf("expected []codersdk.FoundationOutput, got %T", data)
					}
					return foundationOutputRows(outputs), nil
				},
			),
			cliui.JSONFormat(),
		)
	)
	cmd := &serpent.Command{
		Use:   "outputs <foundation>",
		Short: "Show the current outputs of a foundation",
		Long: "Outputs come from the foundation's last successful Apply and are what new workspace " +
			"builds of attached templates receive. Destroy clears them. Sensitive values are never shown.",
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
			foundation, err := foundationByName(ctx, codersdk.NewExperimentalClient(client), organization, inv.Args[0])
			if err != nil {
				return err
			}
			outputs := foundation.Outputs
			if outputs == nil {
				outputs = []codersdk.FoundationOutput{}
			}

			out, err := formatter.Format(ctx, outputs)
			if err != nil {
				return xerrors.Errorf("format output: %w", err)
			}
			if out == "" {
				_, _ = fmt.Fprintf(inv.Stderr, "Foundation %q has no outputs. Outputs are published by a successful Apply.\n", foundation.Name)
				return nil
			}
			_, _ = fmt.Fprintln(inv.Stdout, out)
			return nil
		},
	}
	formatter.AttachOptions(&cmd.Options)
	orgContext.AttachOptions(cmd)
	return cmd
}

// foundationByName returns the foundation with the given name in the
// organization. Names are unique per organization regardless of case.
func foundationByName(ctx context.Context, client *codersdk.ExperimentalClient, organization codersdk.Organization, name string) (codersdk.Foundation, error) {
	foundations, err := client.Foundations(ctx, organization.ID)
	if err != nil {
		return codersdk.Foundation{}, xerrors.Errorf("list foundations: %w", err)
	}
	for _, f := range foundations {
		if strings.EqualFold(f.Name, name) {
			return f, nil
		}
	}
	return codersdk.Foundation{}, xerrors.Errorf("foundation %q not found in organization %q", name, organization.Name)
}

// foundationTagsDisplay formats provisioner tags for display, leaving out
// the scope and owner tags that every foundation carries.
func foundationTagsDisplay(tags map[string]string) string {
	pairs := make([]string, 0, len(tags))
	for k, v := range tags {
		if k == provisionersdk.TagScope || k == provisionersdk.TagOwner {
			continue
		}
		pairs = append(pairs, fmt.Sprintf("%s=%q", k, v))
	}
	if len(pairs) == 0 {
		return "<none>"
	}
	slices.Sort(pairs)
	return strings.Join(pairs, " ")
}

// foundationCommand formats a foundation subcommand for next-step hints. It
// repeats the organization when the user selected one, since commands in
// other organizations would not find the foundation.
func foundationCommand(orgContext *OrganizationContext, organization codersdk.Organization, args ...string) string {
	command := "coder exp foundations " + strings.Join(args, " ")
	if orgContext.FlagSelect != "" {
		command += " --org " + organization.Name
	}
	return cliui.Code(command)
}
