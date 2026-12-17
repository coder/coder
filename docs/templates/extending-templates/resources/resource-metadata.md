---
title: Resource metadata
description: Expose key workspace resource information to your users in the Coder dashboard with metadata.
---

Expose key workspace information to your users with [`coder_metadata`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/metadata) resources in your template code.

You can use `coder_metadata` to show Terraform resource attributes like these:

- Compute resources
- IP addresses
- [Secrets](../auth/secrets.md#display-secrets)
- Important file paths

![ui](../../../images/admin/templates/coder-metadata-ui.png)

> [!NOTE]
> Coder automatically generates the <code>type</code> metadata.

You can also present automatically updating, dynamic values with [agent metadata](../agents/agent-metadata.md).

## Example

Expose the disk size, deployment name, and persistent directory in a Kubernetes template with:

```tf
resource "kubernetes_persistent_volume_claim" "root" {
    ...
}

resource "kubernetes_deployment" "coder" {
  # My deployment is ephemeral
  count = data.coder_workspace.me.start_count
  ...
}

resource "coder_metadata" "pvc" {
  resource_id = kubernetes_persistent_volume_claim.root.id
  item {
    key = "size"
    value = kubernetes_persistent_volume_claim.root.spec[0].resources[0].requests.storage
  }
  item {
    key = "dir"
    value = "/home/coder"
  }
}

resource "coder_metadata" "deployment" {
  count = data.coder_workspace.me.start_count
  resource_id = kubernetes_deployment.coder[0].id
  item {
    key = "name"
    value = kubernetes_deployment.coder[0].metadata[0].name
  }
}
```

<a id="hiding-resources-in-the-dashboard"></a>

## Hide resources in the dashboard

Some resources don't need to be exposed in the dashboard's UI.
This helps keep the workspace view clean for developers.
To hide a resource, use the `hide` attribute:

```tf
resource "coder_metadata" "hide_serviceaccount" {
  count = data.coder_workspace.me.start_count
  resource_id = kubernetes_service_account.user_data.id
  hide = true
  item {
    key = "name"
    value = kubernetes_deployment.coder[0].metadata[0].name
  }
}
```

<a id="using-a-custom-resource-icon"></a>

## Use a custom resource icon

To use custom icons for your resource metadata, use the `icon` attribute.
It must be a valid path or URL.

```tf
resource "coder_metadata" "resource_with_icon" {
  count = data.coder_workspace.me.start_count
  resource_id = kubernetes_service_account.user_data.id
  icon = "/icon/database.svg"
  item {
    key = "name"
    value = kubernetes_deployment.coder[0].metadata[0].name
  }
}
```

To make it easier for you to customize your resource we added some built-in icons:

- Folder `/icon/folder.svg`
- Memory `/icon/memory.svg`
- Image `/icon/image.svg`
- Widgets `/icon/widgets.svg`
- Database `/icon/database.svg`

We also have other icons related to the IDEs.
You can see more information on how to use the builtin icons [here](./icons.md).

## Set a daily cost

To count a workspace against [quotas](../../../admin/users/quotas.md), set the `daily_cost` attribute of [`coder_metadata`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/metadata).
Costs belong to resources, so a stopped workspace can cost less than a running one.

A common use case is separating costs for a persistent volume and ephemeral compute:

```tf
resource "docker_volume" "home_volume" {
  name = "coder-${data.coder_workspace_owner.me.name}-${data.coder_workspace.me.name}-root"
}

resource "coder_metadata" "home_volume" {
  resource_id = docker_volume.home_volume.id
  daily_cost  = 10
}

resource "docker_container" "workspace" {
  count = data.coder_workspace.me.start_count
  image = "codercom/code-server:latest"
  ...
  volumes {
    container_path = "/home/coder/"
    volume_name    = docker_volume.home_volume.name
    read_only      = false
  }
}

resource "coder_metadata" "workspace" {
  count       = data.coder_workspace.me.start_count
  resource_id = docker_container.workspace.id
  daily_cost  = 20
}
```

When the workspace above stops, Coder deletes the `docker_container` and its `coder_metadata`.
This reduces the cost from 30 credits to 10 credits.

Resources without a `daily_cost` value cost 0.
If you removed the cost from the `docker_volume` above, the workspace would cost 0 credits while it is stopped.
This encourages users to stop unused workspaces, which frees up compute in the cluster.
To set how many credits each user can spend, refer to [Quotas](../../../admin/users/quotas.md#establish-budgets).

## Up next

- [Secrets](../auth/secrets.md)
- [Agent metadata](../agents/agent-metadata.md)
