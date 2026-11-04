package cli

import (
	"fmt"
	"io"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// foundationUploadOptions are the flags that select and package a
// foundation's Terraform files. They reuse templateUploadFlags so that
// foundations are packaged exactly like `coder templates push`.
func foundationUploadOptions(flags *templateUploadFlags) serpent.OptionSet {
	return serpent.OptionSet{
		{
			Flag:          "directory",
			FlagShorthand: "d",
			Description:   "Specify the directory with the foundation's Terraform files, use '-' to read tar from stdin.",
			Default:       ".",
			Value:         serpent.StringOf(&flags.directory),
		},
		{
			Flag:        "ignore-lockfile",
			Description: "Ignore warnings about not having a .terraform.lock.hcl file present in the directory.",
			Default:     "false",
			Value:       serpent.BoolOf(&flags.ignoreLockfile),
		},
		cliui.SkipPromptOption(),
	}
}

// uploadFoundationFiles packages and uploads a foundation's files. Like
// `coder templates push`, it keeps .terraform.lock.hcl and local modules and
// skips hidden files and directories such as .terraform.
func uploadFoundationFiles(inv *serpent.Invocation, client *codersdk.Client, flags *templateUploadFlags) (uuid.UUID, error) {
	if err := flags.checkForLockfile(inv); err != nil {
		return uuid.Nil, xerrors.Errorf("check for lockfile: %w", err)
	}
	resp, err := flags.upload(inv, client)
	if err != nil {
		return uuid.Nil, err
	}
	return resp.ID, nil
}

func (r *RootCmd) foundationsCreate() *serpent.Command {
	var (
		orgContext      = NewOrganizationContext()
		uploadFlags     templateUploadFlags
		noFiles         bool
		provisionerTags []string
		displayName     string
		description     string
		icon            string
		preventDestroy  bool
	)
	cmd := &serpent.Command{
		Use:   "create <name>",
		Short: "Create a foundation from a directory of Terraform files",
		Long: "Packages the directory like `coder templates push` and saves it as the foundation's " +
			"first version. No build is started: plan and apply the foundation to create its " +
			"infrastructure.",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			name := inv.Args[0]
			if err := codersdk.NameValid(name); err != nil {
				return xerrors.Errorf("foundation name %q is invalid: %w", name, err)
			}
			if noFiles && userSetOption(inv, "directory") {
				return xerrors.New("--no-files and --directory cannot be used together")
			}
			tags, err := ParseProvisionerTags(provisionerTags)
			if err != nil {
				return err
			}

			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			organization, err := orgContext.Selected(inv, client)
			if err != nil {
				return err
			}

			req := codersdk.CreateFoundationRequest{
				Name:                         name,
				DisplayName:                  displayName,
				Description:                  description,
				Icon:                         icon,
				ProvisionerTags:              tags,
				PreventDestroyWithWorkspaces: &preventDestroy,
			}
			if !noFiles {
				req.FileID, err = uploadFoundationFiles(inv, client, &uploadFlags)
				if err != nil {
					return err
				}
			}
			exp := codersdk.NewExperimentalClient(client)
			foundation, err := exp.CreateFoundation(ctx, organization.ID, req)
			if err != nil {
				return xerrors.Errorf("create foundation %q: %w", name, err)
			}

			_, _ = fmt.Fprintln(inv.Stdout)
			if foundation.LatestVersionID == nil {
				_, _ = fmt.Fprintf(inv.Stdout, "Foundation %s was created in organization %s with no version.\n",
					cliui.Keyword(foundation.Name), cliui.Keyword(organization.Name))
			} else {
				version, err := exp.FoundationVersion(ctx, foundation.ID, *foundation.LatestVersionID)
				if err != nil {
					return xerrors.Errorf("get version of foundation %q: %w", foundation.Name, err)
				}
				_, _ = fmt.Fprintf(inv.Stdout, "Foundation %s was created in organization %s with version %s. No build was started.\n",
					cliui.Keyword(foundation.Name), cliui.Keyword(organization.Name), cliui.Keyword(version.Name))
			}
			_, _ = fmt.Fprintf(inv.Stdout, "Provisioner tags: %s\n", foundationTagsDisplay(foundation.ProvisionerTags))

			var steps [][2]string
			if foundation.LatestVersionID == nil {
				steps = append(steps, [2]string{"Upload its Terraform files", foundationCommand(orgContext, organization, "push", foundation.Name, "--directory", "<dir>")})
			}
			steps = append(steps,
				[2]string{"Preview the changes", foundationCommand(orgContext, organization, "plan", foundation.Name)},
				[2]string{"Create the infrastructure", foundationCommand(orgContext, organization, "apply", foundation.Name)},
				[2]string{"Attach a template", foundationCommand(orgContext, organization, "attach", foundation.Name, "<template>")},
			)
			writeFoundationNextSteps(inv.Stdout, steps)
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{
		{
			Flag:        "no-files",
			Description: "Create the foundation without a version. Upload its files later with push.",
			Value:       serpent.BoolOf(&noFiles),
		},
		{
			Flag:        "provisioner-tag",
			Description: "Specify a set of tags to target provisioner daemons for the foundation's builds.",
			Value:       serpent.StringArrayOf(&provisionerTags),
		},
		{
			Flag:        "display-name",
			Description: "Specify a display name for the foundation.",
			Value:       serpent.StringOf(&displayName),
		},
		{
			Flag:        "description",
			Description: "Specify a description for the foundation.",
			Value:       serpent.StringOf(&description),
		},
		{
			Flag:        "icon",
			Description: "Specify an icon path or external URL for the foundation.",
			Value:       serpent.StringOf(&icon),
		},
		{
			Flag:        "prevent-destroy-with-workspaces",
			Description: "Block Destroy while workspaces depend on the foundation. Turning this off requires permission to apply the foundation.",
			Default:     "true",
			Value:       serpent.BoolOf(&preventDestroy),
		},
	}
	cmd.Options = append(cmd.Options, foundationUploadOptions(&uploadFlags)...)
	orgContext.AttachOptions(cmd)
	return cmd
}

func (r *RootCmd) foundationsPush() *serpent.Command {
	var (
		orgContext  = NewOrganizationContext()
		uploadFlags templateUploadFlags
		versionName string
	)
	cmd := &serpent.Command{
		Use:   "push <foundation>",
		Short: "Upload a new version of a foundation's Terraform files",
		Long: "Packages the directory like `coder templates push` and saves it as the foundation's " +
			"latest version. No build is started: plan and apply the foundation to roll out the " +
			"version.",
		Middleware: serpent.RequireNArgs(1),
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			if versionName != "" {
				if err := codersdk.TemplateVersionNameValid(versionName); err != nil {
					return xerrors.Errorf("version name %q is invalid: %w", versionName, err)
				}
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

			fileID, err := uploadFoundationFiles(inv, client, &uploadFlags)
			if err != nil {
				return err
			}
			version, err := exp.CreateFoundationVersion(ctx, foundation.ID, codersdk.CreateFoundationVersionRequest{
				Name:    versionName,
				Message: uploadFlags.message,
				FileID:  fileID,
			})
			if err != nil {
				return xerrors.Errorf("create version of foundation %q: %w", foundation.Name, err)
			}

			_, _ = fmt.Fprintln(inv.Stdout)
			_, _ = fmt.Fprintf(inv.Stdout, "Version %s of foundation %s was created. No build was started.\n",
				cliui.Keyword(version.Name), cliui.Keyword(foundation.Name))
			writeFoundationNextSteps(inv.Stdout, [][2]string{
				{"Preview the changes", foundationCommand(orgContext, organization, "plan", foundation.Name)},
				{"Apply the version", foundationCommand(orgContext, organization, "apply", foundation.Name)},
			})
			return nil
		},
	}
	cmd.Options = serpent.OptionSet{
		{
			Flag:          "message",
			FlagShorthand: "m",
			Description:   "Specify a message describing the changes in this version of the foundation.",
			Value:         serpent.StringOf(&uploadFlags.message),
		},
		{
			Flag:        "name",
			Description: "Specify a name for the new version. It will be automatically generated if not provided.",
			Value:       serpent.StringOf(&versionName),
		},
	}
	cmd.Options = append(cmd.Options, foundationUploadOptions(&uploadFlags)...)
	orgContext.AttachOptions(cmd)
	return cmd
}

// writeFoundationNextSteps prints suggested follow-up commands as aligned
// description and command pairs.
func writeFoundationNextSteps(w io.Writer, steps [][2]string) {
	width := 0
	for _, step := range steps {
		width = max(width, len(step[0]))
	}
	_, _ = fmt.Fprintln(w, "\nNext steps:")
	for _, step := range steps {
		_, _ = fmt.Fprintf(w, "  %-*s  %s\n", width+1, step[0]+":", step[1])
	}
}
