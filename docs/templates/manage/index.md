---
title: Manage templates
description: Edit, version, and roll out Coder templates, and control who can use them.
---

After you create a template, you edit it, publish new versions, and decide who can use it.
The [Template Admin](../../admin/users/groups-roles.md#roles) role and above can create and manage templates.
Developers create workspaces from them.

<div class="cards">

- [Template settings](./settings.md): Find every template setting, its CLI flag, its default, and whether changing it affects existing workspaces.
- [Template versions](./versions.md): Publish, promote, archive, and deprecate template versions, and delete templates.
- [Permissions](./permissions.md): Control which users and groups can use, edit, and administer each Coder template.
- [Workspace scheduling](./schedule.md): Configure template settings that control how workspaces autostart, autostop, and stay available.
- [Manage templates as code](./change-management.md): Keep templates in source control, and test and publish them from continuous integration and continuous delivery (CI/CD) pipelines.
- [Image management](./image-management.md): Build and manage the container images that back your Coder templates.
- [Speed up template builds](./speed-up-templates.md): Speed up Coder template builds and workspace startup with practical optimizations.
- [Security updates](./roll-out-security-updates.md): Roll out a patched image to every new and existing workspace.
- [Template dependencies](./dependencies.md): Manage provider and module dependencies in your Coder templates to keep builds reproducible.
- [Open in Coder](./open-in-coder.md): Add an Open in Coder button to your repositories and wikis so users can create workspaces fast.
- [External workspaces](./external-workspaces.md): Connect externally managed servers and machines to Coder as external workspaces.

</div>

<a id="creating-templates"></a>

## Create templates

To create a template, use the [template builder](../create.md#template-builder) or start from a [starter template](../starter-templates.md).
Templates can also be [managed with Git](./change-management.md), so any developer can propose changes to a template.

<a id="editing-templates"></a>

## Edit templates

Templates are meant to be modified for your use cases.
You can edit any template's files directly in the Coder dashboard.

![Editing a template](../../images/templates/choosing-edit-template.gif)

To use the CLI instead, run `coder templates pull`, edit the template files, then `coder templates push`.

> [!TIP]
> Even if you are a Terraform expert, read [Write a template from scratch](../template-from-scratch.md) for a guided tour of a template.

<a id="updating-templates"></a>

## Update templates

Coder tracks every version of a template, so developer workspaces can stay up to date.
When you publish a new version, developers are notified to get the latest infrastructure, software, or security patches.
To publish, promote, and archive versions, refer to [Template versions](./versions.md).

![Updating a template](../../images/templates/update.png)

### Template update policies

> [!NOTE]
> Template update policies are a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Licensed template admins might want workspaces to always remain on the latest version of their parent template.
To do so, open the template's **Settings** > **General** page and, under **Operations**, select **Require workspaces automatically update when started.**
All non-admin users of the template will be forced to update their workspaces before starting them once the setting is applied.
Workspaces which leverage autostart or start-on-connect will be automatically updated on the next startup.

![Template update policies](../../images/templates/update-policies.png)

## Refresh template data

Coder reads Terraform `data` sources once, when it imports a template version.
Every workspace built from that version reuses those stored results.

Refreshing imports the active version's source files again and publishes the result as the new active version.
Use it to pick up changes to a `data` source, or to give an older version the metadata that the [parameter form](../extend/parameters/index.md#how-coder-evaluates-parameters) needs.

To refresh a template's data:

1. Navigate to the template, then select **Settings** > **Parameters**.
1. Select **Refresh template data**, then confirm.

The **Template data** section on that page shows which version is active and when Coder last imported it.

New workspaces use the refreshed version as soon as the import finishes.
Workspaces that are already running stay on their current version until you update them.

Refreshing a template's data requires permission to update the template, which the [Template Admin](../../admin/users/groups-roles.md#roles) role and above have.

## Workspace renaming

Workspace renaming is disabled by default on every template.
Enable it per template, once you have confirmed that a rename won't destroy anything.

Terraform exposes the workspace name as `data.coder_workspace.me.name`.
If a template uses that value in an attribute Terraform can't change in place, renaming the workspace makes Terraform destroy the resource and create a new one on the next build.
When that resource is the home volume, the developer loses their data.

Other uses of the name are harmless.
A Kubernetes label or an environment variable changes without replacing anything.
Coder can't tell the two cases apart, so the decision stays with the template admin.

### Check whether your template is safe to rename

Search the template for uses of the workspace name:

```sh
grep -rn 'coder_workspace\.[a-z_]*\.name' .
```

For each result, ask whether Terraform would replace the resource if that value changed.
Attributes such as a volume name, a disk name, or an instance name usually force replacement.
Labels, tags, and environment variables usually don't.

If a resource would be replaced, reference an immutable identifier instead, such as `data.coder_workspace.me.id`.
Refer to [Resource persistence](../extend/resources/resource-persistence.md) for the full set of practices.

### Enable renaming for a template

1. Go to the template, then select **Settings**.
1. On the **General** page, under **Operations**, select **Allow users to rename their workspaces**.
1. Select **Save**.

Developers can then rename a workspace from the workspace's **Settings** page, or with `coder rename`.
For the developer steps, refer to [Rename a workspace](../../workspaces/manage/rename-or-delete.md#rename-a-workspace).

While the setting is off, the workspace name field is disabled and the API rejects renames.

> [!WARNING]
> The deployment-wide `CODER_ALLOW_WORKSPACE_RENAMES` option is deprecated.
> While it is set, renaming is enabled for every template in the deployment, and the per-template setting can't turn it off.
> Unset it, then enable renaming on the templates that need it.

## Delete templates

To delete a template, and for what blocks deletion, refer to [Delete a template](./versions.md#delete-a-template).
