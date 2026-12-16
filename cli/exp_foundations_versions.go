package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/pretty"
	"github.com/coder/serpent"
)

func (r *RootCmd) foundationsPush() *serpent.Command {
	var (
		orgContext  = NewOrganizationContext()
		uploadFlags templateUploadFlags
		versionName string
	)
	cmd := &serpent.Command{
		Use:        "push <name>",
		Short:      "Push a directory as a new version of a foundation",
		Long:       "Needs the update permission on the foundation.",
		Middleware: serpent.RequireNArgs(1),
		Options: serpent.OptionSet{
			{
				Flag:          "directory",
				FlagShorthand: "d",
				Description:   "The directory to push. With -, or without this flag while stdin is not a terminal, a tar is read from stdin.",
				Default:       ".",
				Value:         serpent.StringOf(&uploadFlags.directory),
			},
			{
				Flag:        "name",
				Description: "The name of the version. Without it, the server generates one.",
				Value:       serpent.StringOf(&versionName),
			},
			{
				Flag:          "message",
				FlagShorthand: "m",
				Description:   "A message that describes the version.",
				Value:         serpent.StringOf(&uploadFlags.message),
			},
			{
				Flag:        "ignore-lockfile",
				Description: "Leave out the warning when the directory has no .terraform.lock.hcl file.",
				Value:       serpent.BoolOf(&uploadFlags.ignoreLockfile),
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
			if !uploadFlags.stdin(inv) && !uploadFlags.ignoreLockfile {
				hasLockfile, err := provisionersdk.DirHasLockfile(uploadFlags.directory)
				if err != nil {
					return xerrors.Errorf("look for a lock file: %w", err)
				}
				if !hasLockfile {
					cliui.Warn(inv.Stderr, "No .terraform.lock.hcl file found.",
						"Provider versions may change between the builds of the foundation.",
						"Run "+pretty.Sprint(cliui.DefaultStyles.Code, "terraform init")+" in the directory to write one.")
				}
			}
			upload, err := uploadFlags.upload(inv, client.Client)
			if err != nil {
				return err
			}
			version, err := client.CreateFoundationVersion(inv.Context(), org.ID, foundation.ID.String(), codersdk.CreateFoundationVersionRequest{
				Name:    versionName,
				Message: uploadFlags.message,
				FileID:  upload.ID,
			})
			if err != nil {
				return xerrors.Errorf("create a version of foundation %q: %w", foundation.Name, err)
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Version %q of foundation %q pushed. Plan it with:\n\n  %s\n",
				version.Name, foundation.Name, foundationHint(org, "plan", foundation.Name))
			return nil
		},
	}
	orgContext.AttachOptions(cmd)
	return cmd
}

// foundationVersionRow is a version as the table of versions shows it.
type foundationVersionRow struct {
	Name      string    `json:"-" table:"name,nosort"`
	Number    int32     `json:"-" table:"number"`
	CreatedAt time.Time `json:"-" table:"created at"`
	Message   string    `json:"-" table:"message"`
	ID        uuid.UUID `json:"-" table:"id"`
	CreatedBy uuid.UUID `json:"-" table:"created by"`
}

// foundationVersionRows returns the versions as the table of versions shows
// them.
func foundationVersionRows(versions []codersdk.FoundationVersion) []foundationVersionRow {
	rows := make([]foundationVersionRow, 0, len(versions))
	for _, version := range versions {
		rows = append(rows, foundationVersionRow{
			Name:      version.Name,
			Number:    version.VersionNumber,
			CreatedAt: version.CreatedAt,
			Message:   strings.SplitN(version.Message, "\n", 2)[0],
			ID:        version.ID,
			CreatedBy: version.CreatedByID,
		})
	}
	return rows
}

func (r *RootCmd) foundationsVersions() *serpent.Command {
	orgContext := NewOrganizationContext()
	formatter := cliui.NewOutputFormatter(
		cliui.ChangeFormatterData(
			cliui.TableFormat([]foundationVersionRow{}, []string{"name", "number", "created at", "message"}),
			func(data any) (any, error) {
				versions, ok := data.([]codersdk.FoundationVersion)
				if !ok {
					return nil, xerrors.Errorf("expected []codersdk.FoundationVersion, got %T", data)
				}
				return foundationVersionRows(versions), nil
			},
		),
		cliui.JSONFormat(),
	)
	cmd := &serpent.Command{
		Use:        "versions <name>",
		Short:      "List the versions of a foundation, newest first",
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
			versions, err := client.FoundationVersions(inv.Context(), org.ID, foundation.ID.String(), codersdk.Pagination{})
			if err != nil {
				return xerrors.Errorf("list the versions of foundation %q: %w", foundation.Name, err)
			}
			out, err := formatter.Format(inv.Context(), versions)
			if err != nil {
				return xerrors.Errorf("format output: %w", err)
			}
			if out == "" {
				_, _ = fmt.Fprintf(inv.Stderr, "Foundation %q has no versions. Push one with:\n\n  %s\n", foundation.Name, foundationHint(org, "push", foundation.Name, "-d", "<directory>"))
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
