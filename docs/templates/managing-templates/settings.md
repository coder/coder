---
title: Template settings
description: Reference for every template setting in the Coder dashboard, with its CLI flag, default, Premium status, and effect on existing workspaces.
---

This reference is for template authors and template admins who change a template's settings in the Coder dashboard, the CLI, or the API.
For each setting, it lists the dashboard label, the `coder templates edit` flag, the default, whether the change reaches existing workspaces, and whether it needs a Premium license.

To open a template's settings, open the template, open the more-options menu (the vertical ellipsis), then select **Settings**.
The settings pages are **General**, **Permissions**, **Variables**, **Parameters**, and **Schedule**.
You need permission to update the template to change settings, which the [Template Admin](../../admin/users/groups-roles.md#roles) role and above have.

The **Default** column shows the value of a template that you create with `coder templates push` or the API.
A template that you create in the dashboard from a starter template or an upload starts with different schedule values:

- **Default autostop** starts at 24&nbsp;hours.
- With a Premium license, **Days with required stop** starts at **Sunday**.
- With a Premium license, **Allow users to customize autostop duration for workspaces.** and **Allow users to automatically start workspaces on a schedule.** start off.

## General

| Setting                                                         | What it does                                                                                                                     | CLI flag                             | Default                          | Effect on existing workspaces                                      | Premium |
|-----------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------------------|--------------------------------------|----------------------------------|--------------------------------------------------------------------|---------|
| **Name**                                                        | Identifies the template in URLs, the CLI, and the API.                                                                           | `--name`                             | Set when you create the template | Changes the template's URLs and the name that CLI commands use.    | No      |
| **Display name**                                                | Shows a friendly name in the dashboard.                                                                                          | `--display-name`                     | Empty                            | None                                                               | No      |
| **Description**                                                 | Describes the template, up to 128 characters.                                                                                    | `--description`                      | Empty                            | None                                                               | No      |
| **Icon**                                                        | Shows an icon for the template.                                                                                                  | `--icon`                             | Empty                            | None                                                               | No      |
| **Allow Coder Agents to create workspaces using this template** | While this is off, Coder Agents can't read the template or create workspaces from it.                                            | `--agents-allowed`                   | On                               | Applies to what agents can read and create.                        | No      |
| **Allow users to cancel in-progress workspace jobs.**           | Lets users cancel a workspace build that is running.                                                                             | `--allow-user-cancel-workspace-jobs` | Off                              | Applies right away to builds in progress.                          | No      |
| **Require workspaces automatically update when started.**       | Makes manual starts and autostarts use the active template version.                                                              | `--require-active-version`           | Off                              | Applies at each workspace's next start.                            | Yes     |
| **Disable Terraform module caching**                            | Re-downloads Terraform modules on every workspace build, and builds stop reusing the provider lock file.                         | API and dashboard only               | Off                              | Applies to the next build of each workspace.                       | No      |
| **Allow users to rename their workspaces.**                     | Lets users rename workspaces built from this template.                                                                           | API and dashboard only               | Off                              | Existing workspaces can be renamed while it's on.                  | No      |
| **Deprecation message**                                         | Marks the template as deprecated and shows the message to users.                                                                 | `--deprecated`                       | Empty                            | Existing workspaces keep working, and Coder notifies their owners. | Yes     |
| **Maximum port sharing level**                                  | Limits how widely users can share workspace ports: **Owner**, **Organization**, **Authenticated**, or **Public**.                | API and dashboard only               | **Owner**                        | Lowering it removes or narrows existing port shares.               | Yes     |
| **CORS behavior**                                               | Sets how Coder handles Cross-Origin Resource Sharing (CORS) for apps and shared ports: **Simple (recommended)** or **Passthru**. | API and dashboard only               | **Simple**                       | Applies to every app and port in the template's workspaces.        | No      |

More about these settings:

- **Allow Coder Agents to create workspaces using this template**:
  Refer to [Template routing](../../coder-agents/platform-controls/index.md#template-routing).
- **Allow users to cancel in-progress workspace jobs.**:
  The dashboard warns that canceling a build can leave a workspace in an unhealthy state.
  Users can always cancel a build that is still pending, and users with the Owner role can always cancel a running build.
- **Require workspaces automatically update when started.**:
  The policy doesn't apply to users who can edit the template.
  Refer to [Template update policies](./index.md#template-update-policies) and [Roll out a security update](./roll-out-security-updates.md).
- **Disable Terraform module caching**:
  While a deployment sets `CODER_PROVISIONER_DISABLE_MODULE_CACHE`, this checkbox is locked on for every template.
  Refer to [Module caching](../extending-templates/modules.md#module-caching).
- **Allow users to rename their workspaces.**:
  If the template uses the workspace name in an attribute that Terraform can't change in place, a rename makes Terraform replace that resource on the next build.
  Refer to [Workspace renaming](./index.md#workspace-renaming) and [Resource persistence](../extending-templates/resources/resource-persistence.md).
- **Deprecation message**:
  Users can't create new workspaces from a deprecated template.
  Without a Premium license, you can remove an existing message, but you can't set one.
  Refer to [Deprecate a template](./versions.md#deprecate-a-template).
- **Maximum port sharing level**:
  If you lower it to **Owner**, Coder deletes every existing port share on the template's workspaces.
  If you lower it to **Authenticated**, Coder changes existing public port shares to authenticated.
  Without a Premium license, the field is locked and users can share ports at every level.
  Refer to [Apps and ports](../extending-templates/apps/index.md).
- **CORS behavior**:
  **Passthru** turns off Coder's built-in CORS protection and passes the application's own CORS headers to the browser.
  Refer to [Apps and ports](../extending-templates/apps/index.md).

## Permissions

> [!NOTE]
> Template permissions are a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

The **Permissions** page controls which users and groups can use or administer the template.
By default, the organization's `Everyone` group can use the template.
From the CLI, `coder templates edit --private` removes the `Everyone` group from the template.

Refer to [Template permissions](./template-permissions.md).

## Variables

| Setting                                                  | What it does                                | CLI flag                                                | Default                          | Effect on existing workspaces      | Premium |
|----------------------------------------------------------|---------------------------------------------|---------------------------------------------------------|----------------------------------|------------------------------------|---------|
| Each Terraform variable that the active version declares | Sets the variable's value for the template. | `coder templates push --variable` or `--variables-file` | The values of the active version | None until each workspace updates. | No      |

When you save the **Variables** page, Coder builds a new template version with the new values and makes it the active version.
New workspaces use it right away.
Existing workspaces stay on their version until they update.
If the template declares no variables, the page shows **This template does not use managed variables.**

Refer to [Terraform template-wide variables](../extending-templates/variables.md) and [Template versions](./versions.md).

## Parameters

| Setting                                                   | What it does                                                                                            | CLI flag               | Default        | Effect on existing workspaces               | Premium |
|-----------------------------------------------------------|---------------------------------------------------------------------------------------------------------|------------------------|----------------|---------------------------------------------|---------|
| **Use parameter compatibility mode for workspace builds** | Makes workspace builds fall back to the older, deprecated parameter flow instead of dynamic parameters. | API and dashboard only | Off            | Applies to workspace builds after you save. | No      |
| **Refresh template data** (button)                        | Imports the active version's files again and makes the result the active version.                       | Dashboard only         | Not applicable | None until each workspace updates.          | No      |

Refer to [Parameter compatibility mode](../extending-templates/parameters/compatibility-mode.md) and [Refresh template data](./index.md#refresh-template-data).

## Schedule

The **Schedule** page sets when workspaces built from the template start and stop, and when Coder cleans up unused or failed workspaces.
Refer to [Workspace scheduling](./schedule.md) for how each setting works.

| Setting                                                          | What it does                                                                                                                                             | CLI flag                           | Default     | Effect on existing workspaces                                                                                          | Premium |
|------------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------|------------------------------------|-------------|------------------------------------------------------------------------------------------------------------------------|---------|
| **Default autostop (hours)**                                     | Sets how long a workspace runs without user activity before Coder stops it. `0` turns off autostop.                                                      | `--default-ttl`                    | `0` (off)   | New workspaces use the new value. If users can't customize autostop, existing workspaces use it from their next start. | No      |
| **Activity bump (hours)**                                        | Moves a running workspace's stop time later by this many hours when Coder detects activity.                                                              | `--activity-bump`                  | 1&nbsp;hour | Applies at the next activity bump.                                                                                     | No      |
| **Autostop reminder (hours)**                                    | Sends the workspace owner a reminder this many hours before autostop. `0` turns off the reminder.                                                        | `--autostop-reminder`              | `0` (off)   | Applies to upcoming stop times.                                                                                        | No      |
| **Days with required stop**                                      | Stops workspaces at the start of the owner's quiet hours on the chosen days, even while they're in use: **Off**, **Daily**, **Saturday**, or **Sunday**. | `--autostop-requirement-weekdays`  | **Off**     | Recalculates the required stop of running workspaces.                                                                  | Yes     |
| **Weeks between required stops**                                 | Sets how many weeks pass between required stops, from 1 to 16.                                                                                           | `--autostop-requirement-weeks`     | 1           | Recalculates the required stop of running workspaces.                                                                  | Yes     |
| **Allow users to customize autostop duration for workspaces.**   | Lets users set or turn off the autostop of their own workspaces.                                                                                         | `--allow-user-autostop`            | On          | Turning it off replaces each workspace's autostop with **Default autostop**.                                           | Yes     |
| **Allow users to automatically start workspaces on a schedule.** | Lets users set an autostart schedule on their workspaces.                                                                                                | `--allow-user-autostart`           | On          | While it's off, no workspace autostarts.                                                                               | Yes     |
| Day buttons under the autostart checkbox                         | Limits the days on which workspaces can autostart, in the time zone of each workspace's autostart schedule.                                              | `--autostart-requirement-weekdays` | Every day   | Recalculates the next autostart of each workspace.                                                                     | Yes     |
| **Enable dormancy threshold** and **Time until dormant**         | Marks a workspace dormant after it goes unused for this long, and stops it if it's running.                                                              | `--dormancy-threshold`             | `0` (off)   | Applies to existing workspaces, based on when each was last used.                                                      | Yes     |
| **Enable dormancy auto-deletion** and **Time until deletion**    | Deletes a workspace after it has been dormant for this long. Coder can't recover a deleted workspace.                                                    | `--dormancy-auto-deletion`         | `0` (off)   | Recalculates the deletion time of dormant workspaces, and Coder notifies their owners.                                 | Yes     |
| **Enable failure cleanup** and **Time until cleanup**            | Stops a workspace that has been in a failed state for this long.                                                                                         | `--failure-ttl`                    | `0` (off)   | Applies to workspaces that have already failed.                                                                        | Yes     |

More about these settings:

- Without a Premium license, Coder ignores the required stop settings and users can always set their own autostart and autostop.
  The page hides the dormancy, failure cleanup, and autostart day settings, and it locks the user scheduling checkboxes.
- **Activity bump (hours)**:
  If you save with **Default autostop** at `0` while users can't customize autostop, the dashboard sets **Activity bump** to `0`.
- **Days with required stop**:
  From the CLI or the API, you can choose any set of weekdays.
- **Weeks between required stops**:
  In the dashboard, you can change it only when **Days with required stop** is **Saturday** or **Sunday**.
- When you turn on a cleanup checkbox, the dashboard fills in 180&nbsp;days for **Time until dormant**, 30&nbsp;days for **Time until deletion**, or 7&nbsp;days for **Time until cleanup**.
- If a dormancy change would make workspaces dormant or delete them right away or within 7&nbsp;days, the dashboard lists how many and offers to reset their timers before you save.
  The CLI has no flag for this reset.
  In the API, the fields are `update_workspace_last_used_at` and `update_workspace_dormant_at`.

### How schedule changes reach running workspaces

> [!WARNING]
> With a Premium license, saving a change to any setting on the **Schedule** page recalculates the required stop of every running workspace on the template.
> If a workspace's current stop time is later than its new required stop, Coder moves the stop time earlier.
> A workspace can stop as soon as 2&nbsp;hours after you save, if its owner's quiet hours start then on a required day.

For what each schedule setting does to existing workspaces, refer to [When schedule changes take effect](./schedule.md#when-schedule-changes-take-effect).
Before you turn on or change a required stop, check the deployment's default quiet hours and tell users when their workspaces will stop.
Refer to [Quiet hours and time zones for required stops](./schedule.md#quiet-hours-and-time-zones-for-required-stops).

`coder templates edit` sends every schedule setting with each command, but Coder recalculates running workspaces only when a value changes.

## Settings without a dashboard field

| Setting        | What it does                                                                                                                       | How to change it | Default | Effect on existing workspaces                                            | Premium |
|----------------|------------------------------------------------------------------------------------------------------------------------------------|------------------|---------|--------------------------------------------------------------------------|---------|
| `browser_only` | Refuses SSH, port forwarding, and desktop IDE connections to the template's workspaces, so users connect only through the browser. | API only         | `false` | Applies to new connections. Open connections stay open until they close. | Yes     |

Refer to [Scope browser-only connections to a template](../../admin/networking/index.md#scope-browser-only-connections-to-a-template).

## Change a setting that has no CLI flag

To change a setting that `coder templates edit` doesn't cover, send a `PATCH` request to the template.
The request needs the template ID, which the [Get templates by organization and template name](../../reference/api/templates.md#get-templates-by-organization-and-template-name) endpoint returns.
Send only the fields that you want to change, because Coder keeps the current value of every field that you leave out.

```shell
curl -X PATCH "$CODER_URL/api/v2/templates/<template-id>" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"allow_workspace_renames": true, "disable_module_cache": false}'
```

The API field names for settings without a CLI flag are:

| Setting                                                   | API field                                                                      |
|-----------------------------------------------------------|--------------------------------------------------------------------------------|
| **Disable Terraform module caching**                      | `disable_module_cache`                                                         |
| **Allow users to rename their workspaces.**               | `allow_workspace_renames`                                                      |
| **Maximum port sharing level**                            | `max_port_share_level` (`owner`, `organization`, `authenticated`, or `public`) |
| **CORS behavior**                                         | `cors_behavior` (`simple` or `passthru`)                                       |
| **Use parameter compatibility mode for workspace builds** | `use_classic_parameter_flow`                                                   |
| Browser-only connections                                  | `browser_only`                                                                 |

Refer to [Update template settings by ID](../../reference/api/templates.md#update-template-settings-by-id) for every field.

## Template page tour

The template page has these tabs:

| Tab             | What it shows                                                                                                                                                                                                                            | Who can see it                                                             |
|-----------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|----------------------------------------------------------------------------|
| **Docs**        | The `README.md` file of the active version.                                                                                                                                                                                              | Everyone who can use the template                                          |
| **Source code** | The files of the active version.                                                                                                                                                                                                         | Users who can update the template                                          |
| **Resources**   | The infrastructure that the active version creates for each workspace.                                                                                                                                                                   | Everyone who can use the template                                          |
| **Versions**    | Every version that isn't archived. Users who can update the template also get **Promote…** and **Archive…** actions. Refer to [Template versions](./versions.md).                                                                        | Everyone who can use the template                                          |
| **Embed**       | A builder for an **Open in Coder** button that opens the create workspace page for the template. Refer to [Open in Coder](./open-in-coder.md).                                                                                           | Everyone who can use the template                                          |
| **Insights**    | Usage of the template's workspaces, such as active users, connection latency, and app and IDE usage.                                                                                                                                     | Users who can update the template or read insights                         |
| **Prebuilds**   | An **Invalidate now** button that invalidates the active version's presets, so Coder recreates their unclaimed prebuilt workspaces. Refer to [Invalidate prebuilds](../extending-templates/prebuilt-workspaces.md#invalidate-prebuilds). | Users who can update the template, while prebuilt workspaces are turned on |

The page header shows a **Create workspace** button for users who can create workspaces, unless the template is deprecated.

The more-options menu (the vertical ellipsis) in the header has these items:

| Item                                    | What it does                                                                                                                                                                                                             | Who can see it                                         |
|-----------------------------------------|--------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|--------------------------------------------------------|
| **Settings**                            | Opens the template settings that this page describes.                                                                                                                                                                    | Users who can update the template                      |
| **Edit files**                          | Opens the template editor, where you can build and publish a new version.                                                                                                                                                | Users who can update the template                      |
| **Duplicate…**                          | Opens the create template form with the active version's files and a name that ends in `-copy`. Sensitive variable values start empty.                                                                                   | Users who can update the template and create templates |
| **Export as TAR** and **Export as ZIP** | Downloads the active version's files as `<template>-<version>.tar` or `<template>-<version>.zip`.                                                                                                                        | Users who can update the template                      |
| **Delete…**                             | Deletes the template after you type its name. If the template has workspaces, the dialog says **Unable to delete** and offers **See workspaces** instead. Refer to [Delete a template](./versions.md#delete-a-template). | Users who can delete the template                      |
