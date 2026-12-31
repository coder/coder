---
title: Manage workspace schedules
description: Control cloud costs by scheduling when your Coder workspaces automatically start and stop.
icon_path: ./images/icons/stopwatch.svg
---

Scheduling helps minimize cloud costs without sacrificing the availability of your workspaces.

You can configure each workspace to automatically start in the morning, and automatically stop once you log off.
Coder also features an inactivity timeout, configured by your template admin, which will stop a workspace when a user's absence is detected.

To learn more workspace states and schedule, read the [workspace lifecycle](workspace-lifecycle.md) documentation.

## Where to find the schedule settings

Select any workspace the **Workspaces** tab of the dashboard, then go to **Workspace settings** in the top right.

![Workspace settings location](../images/user-guides/workspace-settings-location.png)

Then open the **Schedule** tab to see your workspace scheduling options.

![Workspace schedule settings](../images/user-guides/schedule-settings-workspace.png)

## Default workspace schedule

A default schedule gives your new workspaces the same autostart and autostop settings, so you don't set them one workspace at a time.
Template rules still apply: if a template doesn't let users change autostart or autostop, its workspaces keep the template's setting.

To set your default schedule:

1. In the Coder dashboard, select your avatar, then select **Account** > **Workspace schedule**.
1. Turn on **Auto-start**.
1. Select a **Start time**.
1. Select a **Timezone**.
1. Under **Days of week**, select the days your workspaces start.
1. Turn on **Auto-stop**.
1. In **Stop after**, select how many hours a workspace runs after it starts.

Coder saves your changes about a second after your last edit and confirms the save with a message.
It doesn't save while no day is selected, or while **Apply to my existing workspaces** is selected and every workspace is [excluded](#apply-your-default-to-existing-workspaces).
If you close the tab right after an edit, that edit can be lost.

If you leave **Auto-stop** off, your workspaces use their template's default autostop time.

Workspaces you create from the dashboard get your default schedule.
If you set a start or stop time when you create a workspace, for example with `coder create --start-at` or `--stop-after`, Coder doesn't use any part of your default.
This includes `--stop-after 0s`, which uses the template's default autostop time.
Workspaces that [Coder Agents](../coder-agents/index.md) creates don't get your default either.
Once a workspace exists, it keeps its own copy: changing your default later doesn't change it, unless you [apply your default to existing workspaces](#apply-your-default-to-existing-workspaces).

### Apply your default to existing workspaces

You can also keep the workspaces you already have on your default schedule.
The **Scope** section of the **Workspace schedule** page appears once you own at least one workspace.

1. Optional: to keep some workspaces on their own schedule, add them under **Exclude workspaces**.
1. Select **Apply to my existing workspaces**.

Add exclusions before you select the option, because selecting it copies your default to every workspace that isn't excluded.

While the option is selected, every change to your default is copied to your existing workspaces, except the excluded ones.
This also replaces a schedule that you set on one of those workspaces after your last change to the default.
Clear the option to stop copying. Workspaces keep the schedule they have.

Each workspace gets both parts of your default.
If **Auto-start** is off in your default, autostart turns off on those workspaces.
If **Auto-stop** is off, those workspaces use their template's default autostop time, which replaces any stop time you set on them.
A new autostop time takes effect the next time each workspace starts.

## Autostart

Autostart must be enabled in the template settings by your administrator.

Use autostart to start a workspace at a specified time and which days of the week.
Also, you can choose your preferred timezone.
Admins can restrict which days of the week your workspace is allowed to autostart.

![Autostart UI](../images/workspaces/autostart.png)

## Autostop

Use autostop to set how long your workspace runs after it starts.
Coder calls the scheduled stop time the *autostop deadline*.

> [!NOTE]
> Autostop must be enabled on the template prior to workspace creation, it is not applied to existing running workspaces.

![Autostop UI](../images/workspaces/autostop.png)

## Activity detection

When Coder detects activity, it can extend your workspace's autostop deadline.
Your template admin sets the *activity bump* duration (1&nbsp;hour by default).
Activity can't extend the deadline past a required stop.

### What counts as workspace activity

Coder counts the following as activity:

- Open sessions in VS Code, code-server, JetBrains IDEs, the web terminal, or SSH
- Traffic through other Coder connections, such as a forwarded port or a workspace app in your browser
- Reports from a workspace app that it's working or has stopped working
- Coder Agents chats that run tools in your workspace or upload files to it

Viewing workspace details, changing workspace settings, and reading build or audit logs don't count as activity.
Periodic statistics reports from the workspace agent don't count on their own.

When you finish work, close your IDE windows, SSH sessions, and other connections to avoid unexpected cloud costs.

### Find out why the deadline changed

The workspace header can show you when and why the autostop deadline last changed.
Coder records only the most recent change for each build.

1. Open a running workspace that has an autostop deadline.
1. If the header shows only the **Schedule** icon, select it to show the stop time.
1. Hover over or focus **Stop in** or **Required to stop soon**.

The tooltip can tell you who started the build, changed the deadline, turned off autostop, or changed the template schedule.
If Coder knows when the deadline changed but not why, the tooltip shows only the time of the change.
If an automatic build set the deadline or Coder has no record of the change, the tooltip doesn't show an explanation.

If activity extended the deadline, the tooltip lists up to three distinct activity names and counts any others.
For example, the tooltip might say, "VS Code, Cursor, SSH, and 2 more extended this deadline 2&nbsp;minutes ago."
The list shows what activity last bumped the deadline, not necessarily all open connections.
Several connections can share one name, such as **SSH**.

- **Open connection** means Coder detected a connection without a named session.
- **Coder Agents** identifies chat activity in your workspace.
- **Coder Agents file upload** identifies a file upload from a chat.
- For app status reports, Coder shows the app's display name or, if it has none, its slug.

In the API, the workspace build's [`deadline_change` field](../reference/api/schemas.md#codersdkworkspacebuilddeadlinechange) describes the last change.

### Keep a workspace running without a connection

A process that runs in the background doesn't open a session, so Coder doesn't count it as activity.
This includes long-running jobs and coding agents such as Claude Code that run in a detached `tmux` session, in a terminal multiplexer like Herdr, or under `nohup`.
If the workspace has autostop enabled, it stops at its deadline even while the process works.

To keep the workspace running, use one of these options.

#### Extend the deadline from the CLI

Run `coder schedule extend` to set the stop time to a duration from now:

```sh
coder schedule extend my-workspace 90m
```

The duration must be at least 30&nbsp;minutes, and the template's maximum workspace runtime still applies.
Refer to [`coder schedule extend`](../reference/cli/schedule/extend.md).

#### Extend the deadline from a script

Call the [extend workspace deadline](../reference/api/workspaces.md#extend-workspace-deadline-by-id) endpoint with a user [session token or API token](../admin/users/sessions-tokens.md).
The workspace agent token, `CODER_AGENT_TOKEN`, can't call this endpoint.

For a script that keeps extending the deadline while a job runs, refer to [Manually send workspace activity](../reference/index.md#workspace-agents).

#### Keep coding agents running

A template admin can make a workspace stay running while a coding agent works, with no user action.
The examples in this section do this for Claude Code and Herdr with the [Claude Code](https://registry.coder.com/modules/coder/claude-code) and [Herdr](https://registry.coder.com/modules/gojnimer6553/herdr) registry modules.
Each module's README has the same example: [Keep the workspace running while Claude works](https://registry.coder.com/modules/coder/claude-code#keep-the-workspace-running-while-claude-works) and [Keep the workspace running while agents work](https://registry.coder.com/modules/gojnimer6553/herdr#keep-the-workspace-running-while-agents-work).

Both examples use a startup script that creates a [scoped token](../admin/users/sessions-tokens.md#api-key-scopes) for the workspace.
The script uses the owner's session token from the workspace build once, to create a token that can read and update only this workspace.
The token can't stop or delete the workspace.
It also installs a `coder-keepalive` helper that moves the deadline to one hour from now when the deadline is closer than 50&nbsp;minutes.
The helper never shortens the deadline, and it never moves the deadline past the template's maximum workspace runtime.

Add this script to the template:

```tf
data "coder_workspace" "me" {}
data "coder_workspace_owner" "me" {}

resource "coder_script" "keepalive" {
  agent_id     = coder_agent.main.id
  display_name = "Keep-alive token"
  run_on_start = true
  script       = <<-EOT
    #!/usr/bin/env bash
    set -euo pipefail

    export CODER_URL='${data.coder_workspace.me.access_url}'
    export CODER_SESSION_TOKEN='${data.coder_workspace_owner.me.session_token}'
    name='keepalive-${data.coder_workspace.me.id}'
    dir="$HOME/.config/coder-keepalive"
    mkdir -p "$dir" "$HOME/.local/bin"
    chmod 700 "$dir"
    coder tokens remove "$name" > /dev/null 2>&1 || true
    echo "$${CODER_URL%/}/api/v2/workspaces/${data.coder_workspace.me.id}" > "$dir/url"
    (umask 077 && coder tokens create --name "$name" --lifetime 168h \
      --scope workspace:read --scope workspace:update \
      --allow 'workspace:${data.coder_workspace.me.id}' > "$dir/token")

    cat > "$HOME/.local/bin/coder-keepalive" << 'HELPER'
    #!/usr/bin/env bash
    # Moves the workspace deadline to KEEPALIVE_WINDOW minutes from now when it
    # is less than KEEPALIVE_WINDOW - 10 minutes away. Never shortens the deadline.
    # Runs at most once a minute.
    set -u
    dir="$HOME/.config/coder-keepalive"
    token=$(cat "$dir/token" 2> /dev/null) || exit 0
    now=$(date +%s)
    last=$(cat "$dir/last" 2> /dev/null || echo 0)
    [ $((now - last)) -lt 60 ] && exit 0
    echo "$now" > "$dir/last"

    url=$(cat "$dir/url")
    ws=$(curl -fsS --max-time 5 -H "Coder-Session-Token: $token" "$url?include_related=latest_build") || exit 0
    deadline=$(jq -r '.latest_build.deadline // empty' <<< "$ws")
    max=$(jq -r '.latest_build.max_deadline // empty' <<< "$ws")
    [ -n "$deadline" ] || exit 0 # Autostop is off.

    target=$((now + $${KEEPALIVE_WINDOW:-60} * 60))
    [ -n "$max" ] && [ "$(date -d "$max" +%s)" -lt "$target" ] && target=$(date -d "$max" +%s)
    # The API rejects deadlines less than 30 minutes away.
    [ $((target - now)) -ge 1800 ] || exit 0
    [ "$(date -d "$deadline" +%s)" -lt $((target - 600)) ] || exit 0

    curl -fsS --max-time 5 -o /dev/null -X PUT "$url/extend" \
      -H "Coder-Session-Token: $token" \
      -d "{\"deadline\": \"$(date -u -d "@$target" +%Y-%m-%dT%H:%M:%SZ)\"}"
    HELPER
    chmod 755 "$HOME/.local/bin/coder-keepalive"
  EOT
}
```

The helper needs `curl`, `jq`, and GNU `date` in the workspace image.
The startup script needs the `coder` CLI on the `PATH`, and the Herdr example also needs `flock`.
If a tool is missing, the helper exits without an error and the workspace still stops at its deadline.

The owner's session token is part of the script.
Coder stores it in the Terraform state of the workspace build and sends it to the workspace agent with the script, so the agent can read it.
Only the scoped token is saved in the workspace, and the script replaces it each time the workspace starts.
Deleting the workspace doesn't delete the token, but the token can't reach any other workspace and expires after 7&nbsp;days.

If the workspace runs for longer than 7&nbsp;days, the token expires and the helper stops extending the deadline.
Restart the workspace to create a new token.
If your deployment sets a [maximum token lifetime](../admin/users/sessions-tokens.md#set-max-token-length) shorter than 7&nbsp;days, the startup script fails.
Set `--lifetime` to a value that your deployment allows.

To extend the deadline while Claude Code works, add hooks that run the helper with the module's `managed_settings`:

```tf
module "claude-code" {
  source            = "registry.coder.com/coder/claude-code/coder"
  version           = "5.5.3"
  agent_id          = coder_agent.main.id
  anthropic_api_key = "xxxx-xxxxx-xxxx"

  managed_settings = {
    hooks = {
      for event in ["UserPromptSubmit", "PreToolUse", "PostToolUse"] : event => [{
        hooks = [{ type = "command", command = "cat > /dev/null; $HOME/.local/bin/coder-keepalive" }]
      }]
    }
  }
}
```

Claude Code runs the hooks when you send a prompt and before and after each tool call.
A single tool call that runs for longer than 50&nbsp;minutes can still reach the deadline.

To extend the deadline while any agent in Herdr works, start a loop that checks `herdr agent list` with the module's `post_start_script`:

```tf
module "herdr" {
  count    = data.coder_workspace.me.start_count
  source   = "registry.coder.com/gojnimer6553/herdr/coder"
  version  = "1.0.1"
  agent_id = coder_agent.main.id

  post_start_script = <<-EOT
    #!/usr/bin/env bash
    # While any agent in Herdr is working, keep the workspace running.
    nohup flock -n "$HOME/.config/coder-keepalive.lock" bash -c '
      while true; do
        if herdr agent list 2> /dev/null | jq -e "any(..; .agent_status? == \"working\")" > /dev/null; then
          "$HOME/.local/bin/coder-keepalive"
        fi
        sleep 60
      done' > /dev/null 2>&1 &
  EOT
}
```

When the agents stop working, the helper stops extending the deadline, and the workspace stops at its deadline.
The loop reads the `agent_status` field from the JSON output of `herdr agent list` in Herdr 0.9.5.

## Autostop requirement

> [!NOTE]
> Autostop requirement is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Licensed template admins can enforce a required stop for workspaces to apply updates or undergo maintenance.
These stops ignore any active connections or inactivity bumps.
Rather than being specified with a CRON, admins set a frequency for updates, either in **days** or **weeks**.
Workspaces will apply the template autostop requirement on the given day **in the user's timezone** and specified quiet hours (see below).

Admins: See the template schedule settings for more information on configuring Autostop Requirement.

### User quiet hours

> [!NOTE]
> User quiet hours are a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

To set your quiet hours, select your avatar, then select **Account** > **Quiet hours**.
Workspaces on templates with an autostop requirement will only be forcibly stopped due to the policy at the **start** of the user's quiet hours.

![Quiet hours settings](../images/admin/templates/schedule/user-quiet-hours.png)

## Scheduling configuration examples

The combination of autostart, autostop, and the activity bump create a powerful system for scheduling your workspace.
However, synchronizing all of them simultaneously can be somewhat challenging, here are a few example configurations to better understand how they interact.

> [!NOTE]
> The activity bump must be configured by your template admin.

<a id="working-hours"></a>

### Work schedule

The intended configuration for autostop is to combine it with autostart, and set a "working schedule" for your workspace.
It's pretty intuitive:

If I want to use my workspace from 9 to 5 on weekdays, I would set my autostart to 9:00 AM every day with an autostop of 9&nbsp;hours.
My workspace will always be available during these hours, regardless of how long I spend away from my laptop.
If I end up working overtime and log off at 6:00 PM, the activity bump will kick in, postponing the shutdown until 7:00 PM.

<a id="basing-solely-on-activity-detection"></a>

#### Rely solely on activity detection

If you'd like to ignore the time to live (TTL) from autostop and have your workspace solely function on activity detection, you can set your autostop equal to activity bump duration.

Let's say that both are set to 5&nbsp;hours.
When either your workspace autostarts or you sign in, you will have confidence that the only condition for shutdown is 5&nbsp;hours of inactivity.

## Dormancy

> [!NOTE]
> Dormancy is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Dormancy automatically deletes workspaces that remain unused for long durations.
Template admins configure a dormancy threshold that determines how long a workspace can be inactive before it is marked as `dormant`.
A separate setting determines how long workspaces will remain in the dormant state before automatic deletion.

Licensed admins can also configure failure cleanup, which stops workspaces that remain in a `failed` state for too long.
Failure cleanup does not delete workspaces.
Refer to [failure cleanup](../templates/managing-templates/schedule.md#failure-cleanup) for details.
