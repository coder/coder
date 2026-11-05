---
title: Use foundations in templates
---

> [!NOTE]
> Foundations are an experimental feature.
> They require the `foundations` experiment, and the API, the `coder exp foundations` commands, and the `coder_foundation` data source can change or be removed in any release without a compatibility guarantee.

This guide is for template authors and administrators whose templates read a foundation's outputs.
It covers the `coder_foundation` data source, attaching, switching, and detaching templates, passing sensitive outputs safely, and recovering a stop or delete after the outputs change.
To create a foundation, refer to [Get started with foundations](./get-started.md).

## Read outputs with the `coder_foundation` data source

Declare the data source once in the template:

```tf
data "coder_foundation" "current" {}
```

The data source requires [terraform-provider-coder](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/foundation) v2.21.0 or later, and has the following attributes:

| Attribute           | Type               | Value                                                                                                     |
|---------------------|--------------------|-----------------------------------------------------------------------------------------------------------|
| `id`                | `string`           | The foundation's ID                                                                                       |
| `name`              | `string`           | The foundation's name                                                                                     |
| `template_ids`      | `list(string)`     | The templates that the Apply which published these outputs included                                       |
| `snapshot_id`       | `string`           | The ID of the published outputs that the build received, for reference only. Do not use it as a selector. |
| `outputs`           | dynamic            | The foundation's non-sensitive root outputs, keyed by output name                                         |
| `sensitive_outputs` | dynamic, sensitive | The foundation's sensitive root outputs, keyed by output name                                             |

Each output keeps its Terraform type.
A `map(string)` or `set(string)` output in `outputs` works in `for_each` without `nonsensitive()`.
Terraform marks `sensitive_outputs` as sensitive even when it's empty.

Every attribute is empty when the template has no foundation, or when the foundation has no published outputs because it has never been applied or was destroyed.
Referencing an output that doesn't exist is a Terraform error.
Use [`try()`](https://developer.hashicorp.com/terraform/language/functions/try) for outputs that can be missing:

```tf
resource "coder_env" "log_level" {
  agent_id = coder_agent.main.id
  name     = "LOG_LEVEL"
  value    = try(data.coder_foundation.current.outputs.log_level, "info")
}
```

Reference an output directly when the template can't work without it, so that the build fails with an error that names the missing output.

### When builds receive outputs

Each workspace build receives the outputs that match its transition:

- A start receives the outputs that the template's foundation publishes when the build is created.
- A stop or delete receives the outputs that the workspace's current resources were built with.
- A template version import receives the outputs that were current when the version was created.

If an import fails because the foundation didn't publish an output yet, apply the foundation, then build the template version again.
When an import of a template that reads foundation outputs fails, the template editor shows a hint about the foundation below the build error.

## Attach a template

Attaching runs no Terraform, starts no builds, and doesn't change running workspaces.
You need permission to update the template and to use the foundation.

<div class="tabs">

### Dashboard

1. Open the template, open the template's menu, and select **Settings**.
1. Select **Foundation** in the settings sidebar.
1. In **Foundation**, select the foundation.
1. Select **Attach**.

### CLI

1. Attach the template:

   ```sh
   coder exp foundations attach <foundation> <template>
   ```

</div>

When you create a template in the dashboard, you can also attach it by selecting a foundation in its **Foundation** field.
Coder imports the template's first version with that foundation's outputs.

To import a version with a foundation's outputs without attaching the template, pass `--foundation <foundation>` to `coder templates push`.

### Cover a newly attached template

New workspace builds of an attached template receive the foundation's outputs right away.
The foundation's own resources include the template only after the foundation's next Apply, because the foundation reads its attached templates when a build is created.
Until then, the template shows **Pending Apply** in its foundation settings, and **Attached, pending Apply** on the foundation's **Overview** tab.

Plan and apply the foundation to cover the template.
For a template that must not start until its foundation covers it, refer to [Fail closed until the foundation covers the template](./network-egress.md#fail-closed-until-the-foundation-covers-the-template).

## Switch to another foundation

Switching runs no Terraform.

<div class="tabs">

### Dashboard

1. Open the template's **Foundation** settings.
1. In **Foundation**, select the new foundation.
1. Select **Switch**.
1. In the dialog, compare the outputs of both foundations.

   The dialog lists outputs that are removed, change type, or change sensitivity in the new foundation.
   It also lists the template's versions in use that read those outputs, from the same scan that the Apply dialog uses.
   Those versions can fail to build.

1. Select **Switch foundation**.

### CLI

1. Attach the template to the new foundation:

   ```sh
   coder exp foundations attach <new-foundation> <template>
   ```

</div>

After a switch:

- Running workspaces keep the outputs they started with until they restart.
- The old foundation's infrastructure, such as network policies that select the template, keeps applying to the template's workspaces until the old foundation's next Apply.
- The new foundation covers the template after its next Apply.
- Workspaces on older template versions also start with the new foundation's outputs.

While you switch, turn on **Require workspaces automatically update when started** in the template's general settings, so that older template versions don't build against outputs they don't expect.
This setting needs a Premium license, and doesn't apply to template administrators.

To switch, you need permission to update the template and to use both foundations.

## Detach a template

Detaching runs no Terraform.

<div class="tabs">

### Dashboard

1. Open the template's **Foundation** settings.
1. Select **Detach**.
1. In the dialog, select **Detach**.

### CLI

1. Detach the template:

   ```sh
   coder exp foundations detach <template>
   ```

</div>

After you detach a template, workspace starts receive no foundation outputs.
Stops and deletes keep using the outputs that each workspace's resources were built with.
The foundation's resources keep covering the template's workspaces until the foundation's next Apply.

To detach a template, you need permission to update the template and to use its current foundation.

## Pass sensitive outputs to workspaces

A template can read any value that a foundation supplies to it, so attaching a template to a foundation lets the template's authors read its sensitive outputs.
Pick how the value reaches the workspace based on who is allowed to read it.

### Pass a reference instead of the value

Have the foundation store the secret where workspaces can mount it, and output only its name.
The value never passes through Coder's outputs, the workspace's Terraform state, or the workspace agent's environment.

In the foundation, store the database credential in a Kubernetes Secret in the workspace namespace:

```tf
resource "random_password" "db" {
  length  = 32
  special = false
}

# Create the database role with your database's Terraform provider,
# using random_password.db.result as its password.

resource "kubernetes_secret_v1" "db" {
  metadata {
    name      = "shared-db"
    namespace = "coder-workspaces"
  }
  data = {
    DATABASE_URL = "postgres://workspaces:${random_password.db.result}@db.example.internal:5432/app"
  }
}

output "database_secret_name" {
  value = kubernetes_secret_v1.db.metadata[0].name
}
```

In the template, add an `env` block to the workspace container that reads the Secret by name:

```tf
env {
  name = "DATABASE_URL"
  value_from {
    secret_key_ref {
      name = data.coder_foundation.current.outputs.database_secret_name
      key  = "DATABASE_URL"
    }
  }
}
```

### Pass the value

If the foundation publishes the credential as a sensitive output named `database_url`, read it from `sensitive_outputs`:

```tf
resource "coder_env" "database_url" {
  agent_id = coder_agent.main.id
  name     = "DATABASE_URL"
  value    = data.coder_foundation.current.sensitive_outputs.database_url
}
```

> [!WARNING]
> Coder returns a workspace agent's environment variables, including values from `coder_env` and `coder_agent.env`, in clear text to every user who can read the workspace.
> The value is also in the workspace's Terraform state, which users who can update the template can download.
> Use a reference instead when other users can read the workspace.

## Retry a failed stop or delete with current outputs

A stop or delete uses the outputs that the workspace's resources were built with.
If the foundation rotated or removed something that those outputs point to, such as a cluster endpoint or a token in the template's provider configuration, the stop or delete fails.
It keeps failing on every retry, because each retry uses the same outputs.

Retry the build with the template's current outputs instead:

<div class="tabs">

### Dashboard

1. Open the workspace.
1. Open the workspace's menu and select **Retry with current foundation outputs**.
1. Select **Retry**.

### CLI

1. Run the stop or delete again with `--use-current-foundation-snapshot`:

   ```sh
   coder stop <workspace> --use-current-foundation-snapshot
   ```

   ```sh
   coder delete <workspace> --use-current-foundation-snapshot
   ```

</div>

The menu item appears when the workspace's latest stop or delete failed and that build used foundation outputs.
The retry needs permission to update the template.
If the template switched or detached, the retry uses the new foundation's outputs or no outputs.

Avoid the problem in the first place: do not feed credentials that the foundation rotates, or endpoints that it replaces, into a template's provider configuration.

## Learn more

- [Manage foundations](./manage.md)
- [Foundation limitations](./limitations.md)
- [Foundation permissions and security](./security.md)
