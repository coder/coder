---
title: Start, stop, and restart
description: Start, stop, and restart a workspace from the dashboard, the CLI, or the API.
---

Stop a workspace when you aren't using it to save resources, start it when you need it again, and restart it to get a fresh environment.
You can also have Coder do this for you on a schedule: refer to [Workspace schedules](./workspace-scheduling.md).

## What a restart does

A restart stops the workspace and then starts it again.
The stop ends every running process, closes your sessions, and destroys the workspace's ephemeral resources.
Files stored on ephemeral resources are lost, while files on persistent resources, such as a home volume, stay.
The template decides which resources persist, so ask your template administrator which directories survive a restart.

To learn more, refer to [How workspaces work](../how-workspaces-work.md#workspace-ephemerality) and [Use CLI tools in your workspace](../cli-tools/index.md).

<a id="starting-and-stopping-workspaces"></a>

## Start a workspace

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. In the workspace topbar, select **Start**.

On the **Workspaces** page, you can also select the **Start workspace** button in the workspace's row.

If an update is available, the topbar also shows **Update and start...**, which starts the workspace on the template's active version.
If the template requires the active version, **Update and start...** replaces **Start**.
Refer to [Update a workspace](./update.md).

### CLI

```sh
coder start <workspace>
```

Useful flags:

- `--no-wait` returns right away and lets the build run in the background.
- `--template-version <version>` starts the workspace on a specific template version.
- `--parameter name=value` sets a parameter value for this build.
- `-y` skips confirmation prompts.

Refer to the [`coder start` reference](../../reference/cli/start.md).

### API

Send `POST /api/v2/workspaces/{workspace}/builds` with `"transition": "start"`:

```sh
curl -X POST "$CODER_URL/api/v2/workspaces/<workspace-id>/builds" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"transition": "start"}'
```

Refer to [Create workspace build](../../reference/api/builds.md#create-workspace-build).

</div>

Starting a dormant workspace from the CLI also activates it.
In the dashboard, select **Activate** first.
Refer to [Dormancy](./workspace-scheduling.md#dormancy).

<a id="stopping-workspaces"></a>

## Stop a workspace

Stopping a workspace ends every running process, disconnects your sessions, and destroys its ephemeral resources.

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. In the workspace topbar, select **Stop**.

On the **Workspaces** page, you can also open the **More actions** menu in the workspace's row, select **Stop...**, and then select **Stop** to confirm.

### CLI

```sh
coder stop <workspace>
```

Add `-y` to skip the confirmation prompt.
Refer to the [`coder stop` reference](../../reference/cli/stop.md).

### API

Send `POST /api/v2/workspaces/{workspace}/builds` with `"transition": "stop"`.
Refer to [Create workspace build](../../reference/api/builds.md#create-workspace-build).

</div>

Coder can also stop a workspace for you, after a period of inactivity or when the template requires a stop.
Once stopped, the workspace stays stopped until you start it, or until its [autostart](./workspace-scheduling.md#autostart) time.

## Restart a workspace

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. In the workspace topbar, select **Restart...**.
1. In the **Restart your workspace?** dialog, select **Restart**.

The dialog warns that restarting stops all running processes and deletes non-persistent data.

On the **Workspaces** page, you can also open the **More actions** menu in the workspace's row and select **Restart...**.

### CLI

```sh
coder restart <workspace>
```

Add `-y` to skip the confirmation prompt.
Refer to the [`coder restart` reference](../../reference/cli/restart.md).

### API

Send `POST /api/v2/workspaces/{workspace}/builds` with `"transition": "stop"` and an `on_success` build with `"transition": "start"`.
Coder starts the workspace after the stop build succeeds.

```sh
curl -X POST "$CODER_URL/api/v2/workspaces/<workspace-id>/builds" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"transition": "stop", "on_success": {"transition": "start"}}'
```

Without a `template_version_id` in `on_success`, the start build uses the template's active version.
Refer to [Create workspace build](../../reference/api/builds.md#create-workspace-build).

</div>

## Set build options for one start

Some templates define build options, also called ephemeral parameters, that apply to a single build, such as a flag that rebuilds a cache.
To review them in the dashboard, select the arrow next to **Start** or **Restart...** in the workspace topbar.

With the CLI, set them with `--build-option name=value`, or add `--build-options` to be prompted for each one:

```sh
coder restart <workspace> --build-options
```

To learn how templates define build options, refer to [Ephemeral parameters](../../templates/extending-templates/parameters/index.md#ephemeral-parameters).
