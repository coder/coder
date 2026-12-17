---
title: Update a workspace
description: Move a workspace to the template's active version, turn on automatic updates, and change or repair its parameters.
---

When a template administrator publishes a new active version of a template, the workspaces built from an older version become outdated.
Update a workspace to rebuild it on the active version and get the new tools and settings.

On the **Workspaces** page, an outdated workspace has an icon next to its name.
On the workspace page, a banner says **An update is available for your workspace** and shows the template administrator's message for the new version.

<a id="updating-workspaces"></a>

## Update to the active version

If the workspace is running, Coder stops it, updates it, and then starts it again.
If it's stopped, Coder starts it on the active version.
An update can delete non-persistent data, the same as a [restart](./start-stop-restart.md#what-a-restart-does).

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. Select **Update** in the banner, or **Update and restart...** (**Update and start...** for a stopped workspace) in the workspace topbar.
1. In the **Update workspace?** dialog, select **Update**.

![Updating a workspace](../../images/workspace-update.png)

If the new version needs a parameter value that you haven't set, Coder shows **Update workspace parameters**.
Select **Go to workspace parameters**, fill in the values, and then select **Update and restart** or **Update and start**.

<a id="updating-via-the-cli"></a>

### CLI

```sh
coder update <workspace-name>
```

If the workspace is running, `coder update` asks for confirmation before it stops and updates the workspace.
To skip the prompt in scripts and other non-interactive use, add `-y`:

```sh
coder update -y <workspace-name>
```

By default, `coder update` stops the workspace with its current template version and starts it on the active version.
To start on a specific version instead, use `--template-version` with the version name or ID.
To stop with a different version than the workspace's current one, use `--stop-template-version`:

```sh
coder update <workspace-name> --template-version <version-name>
coder update <workspace-name> --stop-template-version <version-name> --template-version <version-name>
```

`--stop-template-version` only applies when `coder update` stops a started workspace.
To stop a workspace with a specific version on its own, use `coder stop --template-version`.

`coder start` and `coder stop` also accept `--template-version`.
Template permissions still apply, so if a template requires the active version, only template admins can start a workspace on another version.

Refer to the [`coder update` reference](../../reference/cli/update.md).

### REST API

1. Get the template's active version from the `template_active_version_id` field of `GET /api/v2/workspaces/{workspace}`.
1. Send `POST /api/v2/workspaces/{workspace}/builds` with `"transition": "start"` and that version as `template_version_id`.

Refer to [Create workspace build](../../reference/api/builds.md#create-workspace-build).

</div>

Template administrators also see **Change version...** in the **More actions** menu, which moves the workspace to any version of the template.

## Update policy of the template

A template administrator can require every workspace to use the active version.
On such a template:

- **Update and start...** and **Update and restart...** replace **Start** and **Restart...** for an outdated workspace.
- Starting the workspace, from the dashboard, the CLI, or a schedule, updates it to the active version.
- The **Update policy** setting of the workspace is locked to **Always**, with the message **The template for this workspace requires automatic updates.**

To learn how administrators set this policy, refer to [Template update policies](../../templates/managing-templates/index.md#template-update-policies).

<a id="automatic-updates"></a>

## Turn on automatic updates

With automatic updates, the workspace updates to the active template version every time it starts, including when it [autostarts](./schedule.md#autostart).

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. Open the **More actions** menu, then select **Settings**.
1. On the **General** tab, under **Automatic updates**, set **Update policy** to **Always**.
1. Select **Save**.

![Automatic updates](../../images/workspace-automatic-updates.png)

### CLI

```sh
coder autoupdate <workspace> always
```

To turn automatic updates off, run `coder autoupdate <workspace> never`.
To turn them on when you create a workspace, use `coder create --automatic-updates always`.

### REST API

Send `PUT /api/v2/workspaces/{workspace}/autoupdates` with `{"automatic_updates": "always"}` or `{"automatic_updates": "never"}`.
Refer to [Update workspace automatic updates by ID](../../reference/api/workspaces.md#update-workspace-automatic-updates-by-id).

</div>

If a template update requires new parameter values from you, autostart is disabled for the workspace until you update it manually.
The workspace page then shows **Autostart has been disabled for your workspace.**

## Change parameters

You can change the mutable parameters of a workspace after you create it.
Coder applies the new values with a new build, which restarts a running workspace.

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. Open the **More actions** menu, then select **Settings**.
1. Select the **Parameters** tab.
1. Change the values.
1. Select **Update and restart**, or **Update and start** for a stopped workspace.

If the template requires the active version and the workspace is outdated, update the workspace before you edit its parameters.

### CLI

Run `coder update` with `--always-prompt` to be prompted for every parameter, including the ones that already have a value:

```sh
coder update <workspace-name> --always-prompt
```

To set a value without prompts, restart with `--parameter`:

```sh
coder restart <workspace-name> --parameter "region=us-east"
```

### REST API

Send `POST /api/v2/workspaces/{workspace}/builds` with `"transition": "start"` and the new values in `rich_parameter_values`:

```sh
curl -X POST "$CODER_URL/api/v2/workspaces/<workspace-id>/builds" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"transition": "start", "rich_parameter_values": [{"name": "region", "value": "us-east"}]}'
```

Parameters that you leave out keep their current values.
Omit `template_version_id` to keep the workspace on its current template version.
If the template requires the active version and the workspace is outdated, set `template_version_id` to the `template_active_version_id` field of `GET /api/v2/workspaces/{workspace}`.

If the workspace is running, stop it first.
To stop and start in one request, send a `stop` build with an `on_success` start build that holds the new values:

```sh
curl -X POST "$CODER_URL/api/v2/workspaces/<workspace-id>/builds" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"transition": "stop", "on_success": {"transition": "start", "rich_parameter_values": [{"name": "region", "value": "us-east"}]}}'
```

Without a `template_version_id` in `on_success`, the start build uses the template's active version, so it also updates an outdated workspace.
Only users who can update the template can set `template_version_id` in `on_success`.
Refer to [Create workspace build](../../reference/api/builds.md#create-workspace-build).

</div>

You can't change immutable parameters.
To use different values, create a new workspace.

<a id="repairing-workspaces"></a>

## Repair a workspace

When a workspace fails to build because its parameters are out of sync with the template, re-enter the parameters.

1. Open the workspace page.
1. Open the **More actions** menu, then select **Settings**.
1. Select the **Parameters** tab, review the values, and then select **Update and restart** or **Update and start**.

![Re-entering template variables](../../images/templates/template-variables.png)

To re-enter the parameters from the CLI, run:

```sh
coder update <workspace-name> --always-prompt
```

If the parameters page shows **Workspace update blocked**, the new template version changed parameters in a way that doesn't fit your workspace's values.
Ask your template administrator to review the change.

If re-entering the parameters doesn't fix the build, a Coder administrator can pull and push the workspace's Terraform state with [`coder state`](../../reference/cli/state/index.md).

## Why a workspace stays on an old version

- **Updates are manual by default.**
  Starting or restarting a workspace keeps its current version, unless automatic updates are on or the template requires the active version.
- **The update needs new parameter values.**
  The update waits until you fill them in on the **Parameters** tab.
  If the workspace updates automatically, autostart also stays off until then.
- **The workspace was started on a specific version.**
  A workspace that you start with `--template-version`, or that a template administrator moves with **Change version...**, stays on that version until you update it.
