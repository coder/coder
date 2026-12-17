---
title: Template versions
description: Push and promote template versions, roll back, archive versions you no longer need, deprecate a template, and delete a template safely.
---

This guide is for template authors and template admins who publish template changes and retire old versions or templates.
It covers how to push and promote a version, roll back, archive versions, deprecate a template, and delete a template without breaking workspaces.

## How template versions work

Coder creates a new template version each time you:

- Push the template with `coder templates push`.
- Publish from the template editor in the dashboard.
- Save the template's **Variables** settings page.
- Select **Refresh template data** on the template's **Parameters** settings page.

Coder builds each version before workspaces can use it.
On the **Versions** tab, a version that hasn't built successfully shows **Pending…**, **Building…**, **Canceled**, or **Failed**.
The **Active** badge marks the active version, and the **Newest** badge marks the most recent version.

By default, new workspaces start on the active version.
Existing workspaces stay on their version until they update.
Refer to [Update a workspace](../../workspaces/manage/update.md).

## Push a new version

<div class="tabs">

### Dashboard

1. Open the template.
1. From the template's more-options menu (the vertical ellipsis), select **Edit files**.
1. Make your changes.
1. Select **Build**.
1. When the build succeeds, select **Publish**.
1. In the **Publish new version** dialog, choose whether to keep **Promote to active version** selected.
1. Select **Publish**.

### CLI

From the template directory, push the new version:

```shell
coder templates push <template-name> --directory . --name <version-name> --message "<what changed>"
```

`coder templates push` creates the template if it doesn't exist yet.
It makes the new version active by default.
To publish a version without making it active, add `--activate=false`.
If the build fails, the command exits with an error and the active version doesn't change.

</div>

To set Terraform variable values for the version, refer to [Terraform template-wide variables](../extending-templates/variables.md).
For pipelines that push template versions, refer to [Change management](./change-management.md).

## Promote a version

Promote a version to make it the active version.
You can promote only a version that built successfully and isn't archived.

<div class="tabs">

### Dashboard

1. Open the template's **Versions** tab.
1. On the version, select **Promote…**.
1. Select **Promote**.

The **Promote…** action appears only for users who can update the template.

### CLI

```shell
coder templates versions promote --template=<template-name> --template-version=<version-name>
```

To find version names, run `coder templates versions list <template-name>`.

</div>

Promotion doesn't change existing workspaces.
If you want workspaces to move to the active version on their next start, turn on **Require workspaces automatically update when started.** in the [template settings](./settings.md#general).
To move every workspace to a new version, follow [Roll out a security update](./roll-out-security-updates.md).

### Roll back to an earlier version

To roll back, promote the earlier version.
If you archived the earlier version, unarchive it first.
Workspaces that already updated stay on the newer version until they update again.

## Archive and unarchive versions

Archive a version to hide it once you no longer need it.
Archiving is reversible.

An archived version:

- Doesn't appear on the **Versions** tab or in `coder templates versions list`.
- Can't be used to create a workspace.
- Can't be promoted.

Coder archives a version only when all of these are true:

- It isn't the active version.
- No workspace's latest build uses it.
  Builds that delete a workspace don't count.
- Its build isn't pending or running.

Otherwise, Coder returns the error `Unable to archive specified version, the version is likely in use by a workspace or currently set to the active version`.

### Archive a version from the dashboard

The dashboard can archive only versions whose build failed.

1. Open the template's **Versions** tab.
1. On the failed version, select **Archive…**.
1. Select **Archive**.

### Archive versions from the CLI

To archive specific versions, including versions that built successfully, run:

```shell
coder templates versions archive <template-name> <version-name> [<version-name>...]
```

To archive every failed version that no workspace uses, run:

```shell
coder templates archive <template-name>
```

To archive every version that no workspace uses, whatever its build status, add `--all`:

```shell
coder templates archive <template-name> --all
```

`coder templates archive` asks you to confirm.
To skip the prompt, add `--yes`.
If you leave out the template name, the command asks you to select a template.

### Unarchive a version

The dashboard doesn't show archived versions, so you unarchive them from the CLI or the API.

To list every version, including archived versions, run:

```shell
coder templates versions list <template-name> --include-archived
```

To unarchive versions, run:

```shell
coder templates versions unarchive <template-name> <version-name> [<version-name>...]
```

For the API endpoints, refer to [Archive template version](../../reference/api/templates.md#archive-template-version) and [Unarchive template version](../../reference/api/templates.md#unarchive-template-version).

## Deprecate a template

> [!NOTE]
> Template deprecation is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Deprecate a template to stop users from creating new workspaces from it, while existing workspaces keep working.

<div class="tabs">

### Dashboard

1. Open the template.
1. From the template's more-options menu (the vertical ellipsis), select **Settings**.
1. On the **General** page, under **Deprecate**, enter a **Deprecation message** that tells users which template to use instead.
1. Select **Save**.

### CLI

```shell
coder templates edit <template-name> --deprecated "<message>"
```

</div>

When you deprecate a template:

- Coder rejects requests to create a workspace from it, with an error that includes your message.
- The template page shows a **Deprecated** badge and your message, and it hides the **Create workspace** button.
- The **Templates** page, `coder templates list`, and the API's template lists leave the template out by default.
  To find it on the **Templates** page, filter by **Attributes** > **Deprecated**, or search for `deprecated:true`.
- Existing workspaces keep working.
- Coder sends a notification with your message to the owner of each workspace built from the template.

To undo the deprecation, clear the **Deprecation message** and select **Save**, or run `coder templates edit <template-name> --deprecated ""`.
Without a Premium license, you can clear an existing message, but you can't set a new one.

## Delete a template

You can delete a template only after every workspace built from it is deleted, in any state.
Prebuilt workspaces don't block deletion.
Template admins and Owners can delete templates.
Refer to [Roles](../../admin/users/groups-roles.md#roles).

<div class="tabs">

### Dashboard

1. Open the template.
1. From the template's more-options menu (the vertical ellipsis), select **Delete…**.
1. Type the template name to confirm.
1. Select **Delete**.

If workspaces still use the template, the dialog says **Unable to delete** and offers **See workspaces** instead.

### CLI

```shell
coder templates delete <template-name>
```

If workspaces still use the template, Coder returns the error `All workspaces must be deleted before a template can be removed.`

</div>

After you delete a template, Coder notifies the other users who have the Template Admin or Owner role.

### Retire a template safely

To retire a template without surprising its users, follow this order:

1. Deprecate the template with a message that names the replacement template.
1. Ask users to move their work and delete their workspaces.
1. Optional: If you want Coder to clean up unused workspaces, set [Dormancy threshold](./schedule.md#dormancy-threshold) and [Dormancy auto-deletion](./schedule.md#dormancy-auto-deletion) on the template.
1. Confirm that no workspaces remain:

   ```shell
   coder list --search "template:<template-name>"
   ```

1. Delete the template.
