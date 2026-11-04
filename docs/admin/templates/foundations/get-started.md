---
title: Get started with foundations
---

> [!NOTE]
> Foundations are an experimental feature.
> They require the `foundations` experiment, and the API, the `coder exp foundations` commands, and the `coder_foundation` data source can change or be removed in any release without a compatibility guarantee.

This tutorial is for template administrators who want to try foundations end to end.
You create a foundation that publishes a package registry URL and a generated token, apply it, attach a template, and start a workspace that reads both values.
For what foundations are and when to use them, refer to [Foundations](./index.md).

Each step shows the dashboard and the `coder` CLI.
Use either one.

## Prerequisites

- The `foundations` experiment is on.
  Refer to [Enable foundations](./index.md#enable-foundations).
- You have the Owner, Organization Admin, Template Admin, or Organization Template Admin role.
- You have a template whose workspaces you can start.
  This tutorial calls it `my-template`.
- Your provisioners can install [terraform-provider-coder](https://registry.terraform.io/providers/coder/coder/latest) v2.21.0 or later.
  External provisioners run the same Coder release as the control plane.
- For the CLI path, the `coder` CLI is logged in to your deployment.

## Write the foundation's Terraform

The foundation in this tutorial generates a token and publishes two outputs.
It needs no cloud credentials, so it runs on any provisioner.

Create a directory named `shared-services` with the following `main.tf` file:

```tf
terraform {
  required_providers {
    random = {
      source = "hashicorp/random"
    }
  }
}

resource "random_password" "cache_token" {
  length  = 32
  special = false
}

output "npm_registry_url" {
  value = "https://npm.example.com/repository/npm/"
}

output "cache_token" {
  value     = random_password.cache_token.result
  sensitive = true
}
```

The `sensitive = true` argument marks `cache_token` as sensitive, so Coder never shows its value in the dashboard, the CLI, or the API.

## Create the foundation

Creating a foundation runs no Terraform.
The foundation's files become its first version.

<div class="tabs">

### Dashboard

1. Select **Foundations** in the navigation bar.
1. Select **Create foundation**.
1. In **Name**, enter `shared-services`.
1. Select **Create foundation**.

   The foundation's **Overview** tab opens with the status **Never applied**.

1. Open the **Files** tab.
1. Select **Create File** in the **Files** list.
1. In **File Path**, enter `main.tf`, then select **Create**.
1. Paste the contents of `main.tf` into the editor.
1. Select **Save**.
1. In the **Save new version** dialog, select **Save**.

### CLI

1. Run `coder exp foundations create` from the parent of the `shared-services` directory:

   ```sh
   coder exp foundations create shared-services --directory ./shared-services
   ```

1. Confirm the upload when the CLI prompts you.

   The CLI prints the generated version name:

   ```txt
   Foundation shared-services was created in organization coder with version fancy_fields46. No build was started.
   Provisioner tags: <none>
   ```

</div>

The CLI packages the directory the same way `coder templates push` does.
It leaves out hidden files other than `.terraform.lock.hcl`, Terraform state files, and the variable files that Terraform loads automatically, such as `terraform.tfvars`.

## Plan the version

A Plan shows what an Apply of the version would change.
It changes no infrastructure.

<div class="tabs">

### Dashboard

1. Select **Plan** in the foundation's header.

   Coder starts a Plan of the latest version and opens its build page.

1. Wait for the Plan to finish.

   The **Plan** section lists `random_password.cache_token` with the **Create** action and lists both outputs without their values.

### CLI

1. Run the Plan:

   ```sh
   coder exp foundations plan shared-services
   ```

   The CLI streams the build logs, then prints a summary of the changes:

   ```txt
   Plan build #1 of version fancy_fields46 succeeded.

   Resources: 1 to create.
     create:
       +   random_password.cache_token

   Outputs: 2 changed, 0 unchanged.
     +   cache_token (create, sensitive, known after apply)
     +   npm_registry_url (create)
   ```

</div>

## Apply the reviewed Plan

Apply the Plan you reviewed.
The Apply stops before it changes anything if Terraform now plans different resource or output changes than that Plan.

<div class="tabs">

### Dashboard

1. On the Plan's build page, select **Apply this Plan**.
1. In the dialog, select **Apply**.
1. Open the **Overview** tab when the Apply finishes.

   The status is **Applied**.
   **Outputs** shows the value of `npm_registry_url`, and shows `cache_token` as `********` with a **Sensitive** badge.

### CLI

1. Apply build 1, the Plan you reviewed:

   ```sh
   coder exp foundations apply shared-services --plan 1
   ```

1. Confirm the Apply when the CLI prompts you.

   The CLI prints the result:

   ```txt
   Foundation shared-services was applied with version fancy_fields46 in build #2. Status: applied.
   New workspace builds of attached templates receive its 2 outputs.
   ```

1. List the outputs:

   ```sh
   coder exp foundations outputs shared-services
   ```

   The CLI masks the sensitive output:

   ```txt
   NAME              TYPE    SENSITIVE  VALUE
   cache_token       string  true       ********
   npm_registry_url  string  false      https://npm.example.com/repository/npm/
   ```

</div>

## Attach a template

Attaching a template runs no Terraform and doesn't change running workspaces.

<div class="tabs">

### Dashboard

1. Open `my-template`, open the template's menu, and select **Settings**.
1. Select **Foundation** in the settings sidebar.
1. In **Foundation**, select `shared-services`.
1. Select **Attach**.

   **Current foundation** shows `shared-services` with a **Pending Apply** badge.

### CLI

1. Attach the template:

   ```sh
   coder exp foundations attach shared-services my-template
   ```

   ```txt
   Template my-template is attached to foundation shared-services.
   ```

</div>

The template is *pending Apply* until the foundation's next Apply includes it.
Workspaces of the template already receive the foundation's outputs, but the foundation's resources don't cover them yet.
In this tutorial, no resource depends on which templates are attached.
In a foundation that selects workspaces by template, such as the one in [Control workspace network egress](./network-egress.md), coverage matters.

## Cover the template

Plan and apply the foundation again so that its next Apply includes the template.

<div class="tabs">

### Dashboard

1. Select **Plan** in the foundation's header.
1. When the Plan finishes, select **Apply this Plan**.
1. In the dialog, select **Apply**.

   On the **Overview** tab, the **Templates** table shows `my-template` as **Attached and in last Apply**.

### CLI

1. Run a Plan:

   ```sh
   coder exp foundations plan shared-services
   ```

   The Plan reports `Resources: no changes.`, because no resource reads the attached templates.

1. Apply the Plan, using the build number from the Plan's output:

   ```sh
   coder exp foundations apply shared-services --plan 3
   ```

</div>

## Read the outputs in the template

Add the `coder_foundation` data source to the template's `main.tf`, and pass both outputs to the workspace:

```tf
terraform {
  required_providers {
    coder = {
      source  = "coder/coder"
      version = ">= 2.21.0"
    }
  }
}

data "coder_foundation" "current" {}

resource "coder_agent" "main" {
  # Keep your existing agent arguments.
  env = {
    npm_config_registry = data.coder_foundation.current.outputs.npm_registry_url
  }
}

resource "coder_env" "cache_token" {
  agent_id = coder_agent.main.id
  name     = "CACHE_TOKEN"
  value    = data.coder_foundation.current.sensitive_outputs.cache_token
}
```

Non-sensitive outputs are attributes of `outputs`, and sensitive outputs are attributes of `sensitive_outputs`.

> [!WARNING]
> Coder returns a workspace agent's environment variables, including `CACHE_TOKEN`, in clear text to every user who can read the workspace.
> Pass sensitive outputs to workspaces this way only when every such user is allowed to read the value.
> Refer to [Sensitive outputs](./security.md#sensitive-outputs) for alternatives.

Publish the new template version:

<div class="tabs">

### Dashboard

1. Open `my-template`, open the template's menu, and select **Edit files**.
1. Make the changes to `main.tf`.
1. Select **Build**.
1. When the build succeeds, select **Publish**.

### CLI

1. Push the template from its directory:

   ```sh
   coder templates push my-template
   ```

</div>

Coder imports the version with the foundation's current outputs, so a reference to an output that doesn't exist fails the import.

## Start a workspace

Create a workspace from the template, and check that it received the registry URL.

<div class="tabs">

### Dashboard

1. Create a workspace from `my-template`.
1. When the workspace is running, open its terminal.
1. Print the registry URL:

   ```sh
   printenv npm_config_registry
   ```

   ```txt
   https://npm.example.com/repository/npm/
   ```

### CLI

1. Create a workspace from the template:

   ```sh
   coder create my-workspace --template my-template
   ```

1. When the workspace is running, print the registry URL inside it:

   ```sh
   coder ssh my-workspace -- printenv npm_config_registry
   ```

   ```txt
   https://npm.example.com/repository/npm/
   ```

</div>

The workspace's build page shows **Foundation** with `shared-services` and the snapshot ID of the outputs that the build used.
The workspace keeps these values until it restarts, even if the foundation publishes new outputs.

## What's next?

Now that a template reads a foundation's outputs, learn how to [use foundations in templates](./templates.md), including how to tolerate missing outputs and switch foundations.

## Learn more

- [Manage foundations](./manage.md)
- [Control workspace network egress](./network-egress.md)
- [Foundation permissions and security](./security.md)
