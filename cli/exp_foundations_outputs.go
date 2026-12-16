package cli

import (
	"fmt"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// foundationOutputRow is an output as the table of outputs shows it. Type
// and Value are JSON.
type foundationOutputRow struct {
	Name      string `json:"-" table:"name,default_sort"`
	Type      string `json:"-" table:"type"`
	Value     string `json:"-" table:"value"`
	Sensitive bool   `json:"-" table:"sensitive"`
}

func (r *RootCmd) foundationsOutputs() *serpent.Command {
	orgContext := NewOrganizationContext()
	formatter := cliui.NewOutputFormatter(
		cliui.ChangeFormatterData(
			cliui.TableFormat([]foundationOutputRow{}, []string{"name", "type", "value"}),
			func(data any) (any, error) {
				outputs, ok := data.([]codersdk.FoundationOutput)
				if !ok {
					return nil, xerrors.Errorf("expected []codersdk.FoundationOutput, got %T", data)
				}
				rows := make([]foundationOutputRow, 0, len(outputs))
				for _, output := range outputs {
					value := string(output.Value)
					if output.Sensitive {
						value = "(sensitive)"
					}
					rows = append(rows, foundationOutputRow{
						Name:      output.Name,
						Type:      string(output.Type),
						Value:     value,
						Sensitive: output.Sensitive,
					})
				}
				return rows, nil
			},
		),
		cliui.JSONFormat(),
	)
	cmd := &serpent.Command{
		Use:        "outputs <name>",
		Short:      "Show the outputs of the applied build of a foundation",
		Long:       "The value of a sensitive output is not shown.",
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
			outputs := foundation.Outputs
			if outputs == nil {
				outputs = []codersdk.FoundationOutput{}
			}
			out, err := formatter.Format(inv.Context(), outputs)
			if err != nil {
				return xerrors.Errorf("format output: %w", err)
			}
			if out == "" {
				_, _ = fmt.Fprintf(inv.Stderr, "Foundation %q has no outputs.\n", foundation.Name)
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
