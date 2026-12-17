---
title: Workspace presets
description: Bundle commonly used parameter values into a single option in the workspace creation form.
---

Workspace presets bundle commonly used combinations of parameter values into a single option, so developers can pick the one that fits their needs.

![Template with options in the preset dropdown](../../../images/admin/templates/extend-templates/template-preset-dropdown.png)

Use the [`coder_workspace_preset`](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace_preset) data source to define the preset parameters.
After you save the template file, the presets will be available for all new workspace deployments.

## Optional preset fields

Only the `name` field is required.
The other fields you can set are optional, including `parameters`, so a preset can have zero parameters and only define prebuilds.
You can also set these fields:

- **description**:
  A helpful text description that provides additional context about the preset.
  This helps users understand what the preset is for and when to use it.
- **icon**:
  A visual icon displayed alongside the preset name in the UI.
  Use emoji icons with the format `/emojis/{code}.png` (for example, `/emojis/1f1fa-1f1f8.png` for the flag emoji of the United States (US) 🇺🇸).

For a complete list of all available fields, visit the [Terraform provider documentation](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace_preset#schema).

<details><summary>Expand for an example</summary>

```tf
data "coder_workspace_preset" "goland-gpu" {
  name        = "GoLand with GPU"
  description = "Development workspace with GPU acceleration for GoLand IDE"
  icon        = "/emojis/1f680.png"
  parameters = {
    "machine_type"  = "n1-standard-1"
    "attach_gpu"    = "true"
    "gcp_region"    = "europe-west4-c"
    "jetbrains_ide" = "GO"
  }
}

data "coder_workspace_preset" "pittsburgh" {
  name        = "Pittsburgh"
  description = "Development workspace hosted in United States"
  icon        = "/emojis/1f1fa-1f1f8.png"
  parameters = {
    "region"       = "us-pittsburgh"
    "machine_type" = "n1-standard-2"
  }
}

data "coder_parameter" "machine_type" {
  name          = "machine_type"
  display_name  = "Machine Type"
  type          = "string"
  default       = "n1-standard-2"
}

data "coder_parameter" "attach_gpu" {
  name          = "attach_gpu"
  display_name  = "Attach GPU?"
  type          = "bool"
  default       = "false"
}

data "coder_parameter" "gcp_region" {
  name          = "gcp_region"
  display_name  = "GCP Region"
  type          = "string"
  default       = "us-central1-a"
}

data "coder_parameter" "jetbrains_ide" {
  name          = "jetbrains_ide"
  display_name  = "JetBrains IDE"
  type          = "string"
  default       = "IU"
}

data "coder_parameter" "region" {
  name          = "region"
  display_name  = "Region"
  type          = "string"
  default       = "us-east-1"
}
```

</details>

## Select a preset by default

Set `default = true` on a preset to select it when a user creates a workspace from the template:

```tf
data "coder_workspace_preset" "standard" {
  name    = "Standard"
  default = true
  parameters = {
    "machine_type" = "n1-standard-2"
  }
}
```

Only one preset in a template version can be the default.
If more than one preset sets `default = true`, the template version fails to import with this error:

```text
a maximum of 1 coder_workspace_preset can be marked as default, but 2 are set
```

`coder create` applies the default preset when you don't pass `--preset`.
If the template has presets and none is the default, `coder create` asks you to choose one.
To create a workspace without a preset, pass `--preset none`.

## How Coder evaluates presets

Coder reads presets once, when it imports a template version, and stores each preset's name and parameter values with that version.
This has some consequences:

- A preset's values can't change based on what a user selects in the form or on who the user is.
  Any expression in a preset resolves at import time, when no workspace or workspace owner exists.
- To change a preset, publish a new template version.
- Preset names must be unique within a template version.
  A template version that defines two presets with the same `name` fails to import.

When a build uses a preset, the preset's values replace any values that are supplied for the same parameters.
Parameters that the preset doesn't set stay editable.

## List a template's presets

To check which presets a template version defines, and which one is the default, run [`coder templates presets list`](../../../reference/cli/templates/presets/list.md):

```shell
coder templates presets list my-template
```

The command lists the presets of the active version.
To list the presets of another version, pass `--template-version <version-name>`.
The output includes each preset's parameters, whether it's the default, and its number of desired prebuilt workspaces.

## Learn more

[Prebuilt workspaces](../prebuilt-workspaces.md) use presets to define the configuration of each pool of ready-to-claim workspaces.
