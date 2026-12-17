---
title: Troubleshoot parameters
description: Diagnose and resolve common problems with parameter forms.
---

## Parameters look the same after you turn off compatibility mode

Confirm that the template uses version [2.5.3](https://github.com/coder/terraform-provider-coder/releases/tag/v2.5.3) or later of `coder/terraform-provider-coder`.

Turning off [compatibility mode](./compatibility-mode.md) on an existing template requires administrators to publish a new template version.
This will resolve the necessary template metadata to render the form.
To publish one without editing the template's Terraform, [refresh the template data](../../managing-templates/index.md#refresh-template-data).

## Template variables not showing up

Parameter forms support template variables.
If a template variable doesn't work as expected in the form, [file an issue](https://github.com/coder/coder/issues/new?labels=parameters) in the Coder GitHub repository with the `parameters` label.

## Registry modules

Registry modules are supported in parameter forms.
Unless explicitly mentioned, no registry module requires the features in this section, so you can safely build new parameters on top of the functionality provided in the registry.

## Module not loaded errors

The parameter form requires Terraform modules to be archived and stored in the database.
Coder limits module archives to **20&nbsp;MB total** to prevent database bloat.
If your template uses modules that exceed this limit, some modules will be unavailable for parameter declarations.

**Symptoms:**

Warnings might exist in the provisioner logs:

```txt
[API] 2026-01-29 22:00:22.691 [warn]  provisionerd-nixos-0.executor: some (or all) terraform modules were not archived, template will have reduced function  skipped_modules=large:git::https://github.com/coder/large-module.git
```

In this case, reduce the size of the module by removing unnecessary files.

You can get the same error for a different reason.
If the active template version has no cached module archive at all, the workspace creation form shows a warning for every module in the template, for example:

```txt
Module not loaded. Did you run `terraform init`?
Module 'jetbrains' in file "main.tf:149,1-19" cannot be resolved. This module will be ignored.
```

This happens for template versions published before Coder started archiving modules for parameter evaluation.
**Workspace builds still succeed**, since without a cached archive Terraform fetches modules from their original sources during the build.
Only the form's ability to evaluate module-backed parameter values is affected.
To fix it, [publish a new template version](../../managing-templates/index.md#refresh-template-data), which re-runs `terraform init` and populates the archive for that version.

This archive is the same one Coder reuses across workspace builds to avoid re-downloading modules.
Refer to [module caching](../modules.md#module-caching) for how to disable that behavior for a template.

## List values are JSON strings

The `value` of a `coder_parameter` is always a string.
For a parameter with `type = "list(string)"`, such as a `multi-select` or `tag-select` parameter, the value is a JSON-encoded list, for example `["vscode","jetbrains"]`.

Decode the value with [`jsondecode`](https://developer.hashicorp.com/terraform/language/functions/jsondecode) before you use it, and write the `default` as a JSON-encoded list:

```tf
data "coder_parameter" "ides" {
  name         = "ides"
  display_name = "IDEs"
  type         = "list(string)"
  form_type    = "multi-select"
  default      = jsonencode(["vscode"])
  mutable      = true

  option {
    name  = "VS Code"
    value = "vscode"
  }
  option {
    name  = "JetBrains"
    value = "jetbrains"
  }
}

locals {
  ides = jsondecode(data.coder_parameter.ides.value)
}

module "code-server" {
  count    = contains(local.ides, "vscode") ? data.coder_workspace.me.start_count : 0
  source   = "registry.coder.com/coder/code-server/coder"
  version  = "1.6.0"
  agent_id = coder_agent.main.id
}
```

If the `default` of a `multi-select` parameter isn't a JSON-encoded list of strings, the parameter fails validation with `When using list(string) type, value must be a json encoded list of strings`.

## Removed options strand workspaces with immutable parameters

After a workspace's first build, Coder rejects any change to a parameter with `mutable = false`.
If a new template version removes the option that an existing workspace uses for an immutable parameter, that workspace can't update to the new version.
Its stored value is no longer a valid option, and Coder rejects a new value with `Parameter "<name>" is not mutable, so it can't be updated after creating a workspace.`

The prompt to pick a new value that [Option changes across template versions](./index.md#option-changes-across-template-versions) describes only works for mutable parameters.

To avoid this, keep every option that existing workspaces use when you publish a new version.
To unblock workspaces that are already affected, publish a template version that does one of these:

- Keeps the old option, so affected workspaces can update with their current value.
- Sets `mutable = true` on the parameter, so affected users can choose a new value when they update.
  After they update, you can set `mutable = false` again in a later version.

## Values from data sources are stale or placeholders

Coder reads Terraform `data` sources when it imports a template version, and the parameter form uses those stored results.
If options that come from a `data` source are out of date, [refresh the template data](../../managing-templates/index.md#refresh-template-data) to import them again.

A template import has no workspace and no workspace owner.
During the import, `data.coder_workspace_owner` returns placeholder values, such as `default` for `name`, and its `groups` list contains only `Everyone`.
If a `data` source's arguments depend on the owner, it runs with these placeholder values at import, and the form shows what it returned.
The parameter form itself substitutes the real user for `coder_workspace_owner`, as [How Coder evaluates parameters](./index.md#how-coder-evaluates-parameters) describes, but it can't run the `data` source again.

## Parameter value is unknown

If the form shows `Parameter value is unknown, it likely includes a reference without a value`, the parameter's `default` refers to something that has no value when Coder renders the form.
A common cause is a reference to another parameter that has no `default` and that the user hasn't filled in yet.

Give the referenced parameter a `default`, or remove the reference from the dependent parameter's `default`.
