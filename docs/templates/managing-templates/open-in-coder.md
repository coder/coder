---
title: Open in Coder
description: Add an Open in Coder button to your repositories and wikis so users can create workspaces fast.
---

You can embed an "Open in Coder" button into your git repos or internal wikis to let developers quickly launch a new workspace.

<video autoplay controls muted playsinline loop>
  <source src="../../images/templates/open-in-coder.mp4?raw=true" type="video/mp4">
Your browser does not support the video tag.
</video>

This screencast shows a developer selecting an "Open in Coder" button and launching a new workspace.

## How it works

To support any infrastructure and software stack, Coder provides a generic approach for "Open in Coder" flows.

### 1. Set up git authentication

To set up Git authentication in your Coder deployment, refer to [External authentication](../../admin/external-auth.md).

### 2. Modify your template to auto-clone repos

The id in the template's `coder_external_auth` data source must match the `CODER_EXTERNAL_AUTH_X_ID` in the Coder deployment configuration.

If you want the template to clone a specific git repo:

```tf
# Require external authentication to use this template
data "coder_external_auth" "github" {
    id = "primary-github"
}

resource "coder_agent" "dev" {
    # ...
    dir = "~/coder"
    startup_script =<<EOF

    # Clone repo from GitHub
    if [ ! -d "coder" ]
    then
        git clone https://github.com/coder/coder
    fi

    EOF
}
```

> [!NOTE]
> The `dir` attribute can be set in multiple ways, for example:
>
> - `~/coder`
> - `/home/coder/coder`
> - `coder` (relative to the home directory)

If you want the template to support any repository via [parameters](../extending-templates/parameters/index.md)

```tf
# Require external authentication to use this template
data "coder_external_auth" "github" {
    id = "primary-github"
}

# Prompt the user for the git repo URL
data "coder_parameter" "git_repo" {
    name          = "git_repo"
    display_name  = "Git repository"
    default       = "https://github.com/coder/coder"
}

locals {
    folder_name = try(element(split("/", data.coder_parameter.git_repo.value), length(split("/", data.coder_parameter.git_repo.value)) - 1), "")
}

resource "coder_agent" "dev" {
    # ...
    dir = "~/${local.folder_name}"
    startup_script =<<EOF

    # Clone repo from GitHub
    if [ ! -d "${local.folder_name}" ]
    then
        git clone ${data.coder_parameter.git_repo.value}
    fi

    EOF
}
```

### 3. Embed the "Open in Coder" button with Markdown

```md
[![Open in Coder](https://YOUR_ACCESS_URL/open-in-coder.svg)](https://YOUR_ACCESS_URL/templates/YOUR_TEMPLATE/workspace)
```

Be sure to replace `YOUR_ACCESS_URL` with your Coder access url (for example, <https://coder.example.com>) and `YOUR_TEMPLATE` with the name of your template.

### 4. Optional: pre-fill parameter values in the "Create workspace" page

This can be used to pre-fill the git repo URL, disk size, image, and so on.

```md
[![Open in Coder](https://YOUR_ACCESS_URL/open-in-coder.svg)](https://YOUR_ACCESS_URL/templates/YOUR_TEMPLATE/workspace?param.git_repo=https://github.com/coder/slog&param.home_disk_size%20%28GB%29=20)
```

![Pre-filled parameters](../../images/templates/pre-filled-parameters.png)

### 5. Optional: disable specific parameter fields

To stop users from changing a parameter, list the parameter names from your template in the `disable_params` search parameter:

```md
[![Open in Coder](https://YOUR_ACCESS_URL/open-in-coder.svg)](https://YOUR_ACCESS_URL/templates/YOUR_TEMPLATE/workspace?disable_params=first_parameter,second_parameter)
```

### URL parameters

The workspace creation URL accepts these search parameters:

| Parameter        | What it does                                                                                                                                                                                                                                                                                               |
|------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `mode`           | `form` (default) shows the creation form. `auto` creates the workspace without the form, as described in [Security: consent dialog for automatic creation](#security-consent-dialog-for-automatic-creation). `duplicate` is the mode the dashboard uses to duplicate a workspace, and it ignores `preset`. |
| `name`           | Pre-fills the workspace name.                                                                                                                                                                                                                                                                              |
| `preset`         | Selects a [workspace preset](../extending-templates/parameters/workspace-presets.md) by name.                                                                                                                                                                                                              |
| `version`        | Uses a specific template version ID instead of the active version.                                                                                                                                                                                                                                         |
| `param.<name>`   | Pre-fills the value of the parameter `<name>`.                                                                                                                                                                                                                                                             |
| `disable_params` | A comma-separated list of parameter names that users can't change.                                                                                                                                                                                                                                         |

If the template requires an external authentication provider that the user hasn't connected, `mode=auto` falls back to the form and shows an error.

### Security: consent dialog for automatic creation

When using `mode=auto` with prefilled `param.*` values, Coder displays a security consent dialog before creating the workspace.
This protects users from malicious links that could provision workspaces with untrusted configurations, such as dotfiles or startup scripts from unknown sources.

The dialog shows:

- A warning that a workspace is about to be created automatically from a link
- All prefilled `param.*` values from the URL
- **Confirm and create** and **Cancel** buttons

The workspace is only created if the user explicitly selects **Confirm and create**.
Selecting **Cancel** falls back to the standard creation form where all parameters can be reviewed manually.

![Consent dialog for automatic workspace creation](../../images/templates/auto-create-consent-dialog.png)
