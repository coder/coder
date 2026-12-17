---
title: Dotfiles
description: Personalize your Coder workspaces by applying your dotfiles repository with the coder dotfiles command.
icon_path: ./images/icons/art-pad.svg
---

<!-- markdown-link-check-disable -->

The `coder dotfiles <repo>` command applies your dotfiles repository to a workspace.
It behaves like GitHub Codespaces, so the [Codespaces dotfiles documentation](https://docs.github.com/en/codespaces/customizing-your-codespace/personalizing-codespaces-for-your-account#dotfiles) explains how it loads your repo.

<!-- markdown-link-check-enable -->

For dotfiles best practices, refer to [dotfiles.github.io](https://dotfiles.github.io).

## From templates

Templates can prompt you for your dotfiles repo URL when you create a workspace, and then apply it automatically.

![Dotfiles in workspace creation](../../images/user-guides/dotfiles-module.png)

If your template doesn't prompt for a dotfiles repo, ask your template administrator to [add the dotfiles module](../../templates/extending-templates/modules.md#personalize-workspaces-with-dotfiles).

## Personalize script

Templates can run a `~/personalize` script on startup, which you can fill with commands that customize your workspace.
Use it to reinstall tools that don't [survive a restart](../cli-tools/index.md#find-out-which-directories-survive-a-restart).

The script can run `coder dotfiles <repo>`, or you can inline commands like these:

```sh
#!/bin/bash
sudo apt update
# Install some of my favorite tools every time my workspace boots
sudo apt install -y neovim fish cargo
```

The script can read the [environment variables the agent sets](../../templates/extending-templates/agents/environment-variables.md#variables-the-agent-sets) to adapt to the workspace it runs in.
For example, this script installs the Go language server only in workspaces created from the `go` template, which provides the Go toolchain:

```sh
#!/bin/bash
if [ "$CODER_WORKSPACE_TEMPLATE_NAME" = "go" ]; then
  go install golang.org/x/tools/gopls@latest
fi
```

If your template doesn't run `~/personalize`, ask your template administrator to [add the personalize module](../../templates/extending-templates/modules.md#personalize-workspaces-with-dotfiles).

## Setup script support

Users set up their dotfiles by creating one of the following script files in their dotfiles repo.
The files Coder looks for depend on the operating system of the workspace.

On non-Windows workspaces:

- `install.sh`
- `install`
- `bootstrap.sh`
- `bootstrap`
- `setup.sh`
- `setup`
- `script/install.sh`
- `script/install`
- `script/bootstrap.sh`
- `script/bootstrap`
- `script/setup.sh`
- `script/setup`

On Windows workspaces:

- `install.ps1`
- `bootstrap.ps1`
- `setup.ps1`
- `script/install.ps1`
- `script/bootstrap.ps1`
- `script/setup.ps1`

If any of the above files are found (in the specified order), Coder will try to execute the first match.
After the first match is found, other files will be ignored.

On Windows workspaces, Coder runs the script with PowerShell and does not check for executable permissions.

On non-Windows workspaces, the setup script must be executable, otherwise the dotfiles setup will fail.
If you encounter this issue, you can fix it by making the script executable using the following commands:

```sh
cd <path_to_dotfiles_repo>
chmod +x <script_name>
git commit -m "Make <script_name> executable" <script_name>
git push
```

If your dotfiles repo has none of the setup scripts in this section, Coder symlinks files from the repo into your home directory instead.
Coder symlinks each file and directory at the root of the repo with a name that starts with `.`, except `.git*` entries other than `.gitconfig`.
To symlink into a different directory, use the [`--symlink-dir`](../../reference/cli/dotfiles.md#--symlink-dir) flag.

If your home directory already has a non-empty directory with one of those names, such as `~/.config`, the dotfiles setup fails before it creates any symlinks or backs up any files.
Coder doesn't symlink anything when it finds a setup script, so use a setup script that installs all of your dotfiles, including directories like `.config`.
