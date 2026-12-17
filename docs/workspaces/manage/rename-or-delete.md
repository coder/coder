---
title: Rename or delete a workspace
description: Rename a workspace when its template allows it, delete a workspace you no longer need, and orphan the resources of a broken workspace.
---

Rename a workspace to give it a clearer name, or delete it when you no longer need it.

## Rename a workspace

Renaming is off by default.
A template administrator turns it on per template after checking that a rename won't destroy any resources.
If the template doesn't allow renames, the **Name** field in the workspace settings is disabled.
To ask for it, point your template administrator to [Workspace renaming](../../templates/managing-templates/index.md#workspace-renaming).

The new name must follow the [workspace name rules](./create.md#workspace-name-rules-and-restrictions).

> [!WARNING]
> Depending on the template, a rename can delete data.
> If a resource such as a home volume uses the workspace name, the next build replaces that resource.
> Back up your data before you rename a workspace.

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. Open the **More actions** menu, then select **Settings**.
1. On the **General** tab, under **Workspace name**, enter the new name in **Name**.
1. Select **Save**.

### CLI

```sh
coder rename <workspace> <new-name>
```

The command asks you to type the current name to confirm.
To skip the prompt, add `--yes`.
Refer to the [`coder rename` reference](../../reference/cli/rename.md).

### REST API

Send `PATCH /api/v2/workspaces/{workspace}` with `{"name": "<new-name>"}`.
Refer to [Update workspace metadata by ID](../../reference/api/workspaces.md#update-workspace-metadata-by-id).

</div>

<a id="deleting-workspaces"></a>

## Delete a workspace

Deleting a workspace runs a delete build that destroys all of its resources, both ephemeral and persistent, including any home volume.
You can't undo a delete.
Coder keeps the workspace's record and build history.

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. Open the **More actions** menu, then select **Delete...**.
1. In the **Delete workspace** dialog, type the workspace name in **Workspace name**.
1. Select **Delete**.

You can also delete several workspaces at once with [bulk actions](./find-and-organize.md#apply-bulk-actions).

### CLI

```sh
coder delete <workspace>
```

Add `-y` to skip the confirmation prompt.
To delete another user's workspace, if you have permission, use `coder delete <username>/<workspace>`.
Refer to the [`coder delete` reference](../../reference/cli/delete.md).

### REST API

Send `POST /api/v2/workspaces/{workspace}/builds` with `"transition": "delete"`.
Refer to [Create workspace build](../../reference/api/builds.md#create-workspace-build).

</div>

On Premium deployments, Coder can also delete a workspace that stays dormant for too long.
Refer to [Dormancy](./schedule.md#dormancy).

<a id="orphan-resources"></a>

## Delete a workspace without its resources

A delete build can fail, for example when the workspace is in a broken state or Terraform can't reach the infrastructure.
A template administrator, or anyone else with permission to update the template, can then delete the workspace without destroying its resources.
This is called orphaning the resources.

> [!WARNING]
> Orphaned resources, such as volumes and virtual machines, keep running and costing money until someone removes them from the infrastructure.

<div class="tabs">

### Dashboard

When the workspace's latest build failed or was canceled, the **Delete workspace** dialog shows an **Orphan resources** checkbox to users who can update the template.
Select it before you select **Delete**.

### CLI

```sh
coder delete <workspace> --orphan
```

### REST API

Send `POST /api/v2/workspaces/{workspace}/builds` with `"transition": "delete"` and `"orphan": true`.

</div>

If you can't update the template, ask your template administrator to delete the workspace.
