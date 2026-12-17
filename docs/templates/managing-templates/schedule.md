---
title: Workspace scheduling
description: Configure template settings that control how workspaces autostart, autostop, and stay available.
---

You can configure a template to control how workspaces are started and stopped.
You can also manage the lifecycle of failed or inactive workspaces.

![Schedule screen](../../images/admin/templates/schedule/template-schedule-settings.png)

## Schedule

[Template Admins](../../admin/users/groups-roles.md#roles) can define these default values:

- [**Default autostop**](../../workspaces/manage/schedule.md#autostop): How long a workspace runs without user activity before Coder automatically stops it.
- [**Autostop requirement**](#autostop-requirement): Enforce mandatory workspace restarts to apply template updates regardless of user activity.
- **Activity bump**:
  The duration by which to extend a workspace's deadline when activity is detected (default: 1&nbsp;hour).
  The workspace will be considered inactive when no sessions are detected (VSCode, JetBrains, Terminal, or SSH).
  For details on what counts as activity, refer to [Activity detection](../../workspaces/manage/schedule.md#activity-detection).
- **Dormancy**:
  Move inactive workspaces into a dormant state with a [dormancy threshold](#dormancy-threshold), and optionally delete dormant workspaces with [dormancy auto-deletion](#dormancy-auto-deletion).
  These are two separate settings.

## Autostop reminder

An autostop reminder notifies workspace owners before Coder stops their workspace automatically.

To set a reminder, enter the number of hours before the stop time in **Autostop reminder (hours)** in the template's schedule settings.
To set it from the CLI, use the [`--autostop-reminder`](../../reference/cli/templates/edit.md#--autostop-reminder) flag:

```shell
coder templates edit my-template --autostop-reminder 1h
```

The default is `0`, which turns off reminders.
Any other value must be at least one minute.

Reminders apply only to workspaces that have a stop time.
A workspace gets a stop time from **Default autostop**, an [autostop requirement](#autostop-requirement), or the owner's own autostop setting.

When the stop time is within the reminder window, Coder sends the owner a **Workspace autostop reminder** [notification](../../admin/monitoring/notifications/index.md#workspace-events).
Coder sends one reminder for each stop time.
If the stop time changes, for example because activity extended it, Coder can send another reminder when the new stop time enters the window.

If **Activity bump** is set and the owner used the workspace in the last 15&nbsp;minutes, Coder holds the reminder, because activity can still move the stop time.
Coder sends the reminder anyway when a required stop from the autostop requirement falls within the window, because activity can't move a required stop.

## Allow users scheduling

> [!NOTE]
> Changing the user scheduling settings is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

For templates where a uniform autostop duration is not appropriate, admins can allow users to define their own autostart and autostop schedules.
To help manage infrastructure costs, admins can restrict which days of the week workspaces start automatically.

## Failure cleanup

> [!NOTE]
> Failure cleanup is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Failure cleanup defines how long a workspace is permitted to remain in the failed state prior to being automatically stopped.
Failure cleanup is only available for licensed customers.

## Dormancy threshold

> [!NOTE]
> Dormancy threshold is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Dormancy Threshold defines how long Coder allows a workspace to remain inactive before being moved into a dormant state.
Coder measures inactivity from the last time a user accessed the workspace.
A workspace in the dormant state is not eligible for autostart and must be manually activated by the user before being accessible.
Coder stops workspaces during their transition to the dormant state if they are detected to be running.
Dormancy Threshold is only available for licensed customers.

## Dormancy auto-deletion

> [!NOTE]
> Dormancy auto-deletion is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Dormancy Auto-Deletion allows a template admin to dictate how long a workspace is permitted to remain dormant before it is automatically deleted.
Dormancy Auto-Deletion is only available for licensed customers.

## Autostop requirement

> [!NOTE]
> Autostop requirement is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Autostop requirement is a template setting that determines how often workspaces using the template must automatically stop.
Autostop requirement ignores any active connections, and guarantees that workspaces do not run in perpetuity when connections are left open inadvertently.

Workspaces will apply the template autostop requirement on the given day in the user's timezone and specified quiet hours (see below).
This makes sure that workspaces will not be stopped during work hours.

The available options are "Days", which can be set to "Off", "Daily", "Saturday" or "Sunday", and "Weeks", which can be set to any number from 1 to 16.
"Off" means the template has no autostop requirement.

"Days" governs which days of the week workspaces must stop.
If you select "daily", workspaces must be automatically stopped every day at the start of the user's defined quiet hours.
When using "Saturday" or "Sunday", workspaces will be automatically stopped on Saturday or Sunday in the user's timezone and quiet hours.

"Weeks" determines how many weeks between required stops.
It cannot be changed from the default of 1 if you have selected "Daily" for "Days".
When using a value greater than 1, workspaces will be automatically stopped every N weeks on the day specified by "Days" and the user's quiet hours.
The autostop week is synchronized for all workspaces on the same template.

Saving a change to a template's schedule can change the required stop for running workspaces.
When Coder schedules a new required stop, it selects the first eligible start of the workspace owner's quiet hours at least two hours after the save.

If a clock change skips the start of quiet hours on a required day, Coder can use the next quiet-hours start.
That start can fall on a weekday or in a week outside the template's schedule.

### Quiet hours and time zones for required stops

Coder stops each workspace at the start of its owner's quiet hours, in the time zone of the owner's quiet-hours schedule.
If an owner hasn't set quiet hours, or your deployment doesn't allow custom quiet hours, Coder uses the deployment's default quiet hours.
The default is 00:00 UTC, which can fall during working hours for users in other time zones.
Before you turn on an autostop requirement, set the default quiet hours to a time outside working hours for most of your users.
Refer to [User quiet hours](#user-quiet-hours).

### First required stop after a change

Coder counts the weeks between required stops from a fixed starting week, the week of Monday, January 2, 2023, not from the day you save the setting or the day a workspace starts.
The first required stop after you turn on the requirement or change **Weeks between required stops** can come in the current week.
Tell your users about the change before you save it.

### Plan for many required stops at once

Coder doesn't spread required stops over time.
Every workspace whose owner has the same quiet hours reaches its required stop at the same time, and each stop runs a workspace build on a provisioner.
On a template with many workspaces, these builds can queue on your provisioners all at once.

To spread the load:

- Let users set their own quiet hours, which Coder allows by default.
- Give your [provisioners](../../install/operate/provisioners/index.md) enough capacity for the stop builds and for the start builds that follow when users return.

## User quiet hours

> [!NOTE]
> User quiet hours are a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Users set their own quiet hours in **Account** > **Quiet hours**.
Refer to [User quiet hours](../../workspaces/manage/schedule.md#user-quiet-hours).
Workspaces on templates with an autostop requirement will only be forcibly stopped due to the policy at the start of the user's quiet hours.

Admins can define the default quiet hours for all users with the [CODER_QUIET_HOURS_DEFAULT_SCHEDULE](../../reference/cli/server/index.md#--default-quiet-hours-schedule) environment variable.
The value must be a cron expression such as `CRON_TZ=America/Chicago 30 2 * * *`, which sets the default quiet hours to 2:30 AM in the America/Chicago timezone.
The cron schedule can only have a minute and hour component.
The default schedule is Coordinated Universal Time (UTC) 00:00.
It is recommended to set the default quiet hours to a time when most users are not expected to be using Coder.

Admins can force users to use the default quiet hours with the [CODER_ALLOW_CUSTOM_QUIET_HOURS](../../reference/cli/server/index.md#--allow-custom-quiet-hours) environment variable.
Users will still be able to see the page, but will be unable to set a custom time or timezone.
If users have already set a custom quiet hours schedule, it will be ignored and the default will be used instead.

## When schedule changes take effect

Some schedule settings change existing workspaces as soon as you save them.
Others apply only to new workspaces or the next time a workspace starts.
Without a Premium license, only **Default autostop**, **Activity bump**, and **Autostop reminder** apply.
For the CLI flag and default of each setting, refer to the [Schedule section of the template settings reference](./settings.md#schedule).

- **Default autostop**:
  If users can customize autostop, existing workspaces keep their own autostop duration, and the new default applies to workspaces created after the change.
  If users can't customize autostop, Coder sets every workspace on the template to the new default, and the new duration applies the next time each workspace starts.
  Running workspaces keep their current stop time.
  If you set the default to `0` and users can't customize autostop, running workspaces stop only at a required stop, if the template has an [autostop requirement](#autostop-requirement).
- **Activity bump**:
  Applies to running workspaces the next time Coder detects activity.
- **Autostop reminder**:
  Applies to running workspaces right away.
- **Autostop requirement**:
  When you save any change to the schedule, Coder recalculates the required stop of every running workspace on the template.
  Coder skips prebuilt workspaces, and workspaces whose current required stop is less than two hours away.
- **Allow users to customize autostop duration for workspaces**:
  When you turn it off, Coder sets every workspace on the template to the template's **Default autostop**.
  Running workspaces keep their current stop time.
- **Allow users to automatically start workspaces on a schedule**:
  When you turn it off, workspaces stop autostarting.
  Coder keeps each workspace's autostart schedule, so autostart resumes when you turn the setting back on.
- **Autostart days**:
  Coder recalculates the next autostart of every workspace on the template.
  If a workspace's autostart schedule falls on a day that you removed, the workspace doesn't autostart that day.
  Coder uses the time zone of the workspace's autostart schedule to decide which day it is.
- **Failure cleanup**:
  Applies right away.
  Coder runs a stop build for every workspace whose last start or stop build failed longer ago than the new value.
- **Dormancy threshold**:
  Applies right away.
  Coder makes every workspace that no one has used for longer than the new value dormant, and stops it if it's running.
- **Dormancy auto-deletion**:
  Coder recalculates the deletion date of every dormant workspace from the time it became dormant, and deletes any workspace whose new deletion date has passed.
  If auto-deletion stays on, Coder also sends each owner of a dormant workspace a **Workspace marked for deletion** notification.
  If you turn off auto-deletion, Coder clears the deletion date of every dormant workspace.

### Reset inactivity and dormancy periods

> [!NOTE]
> Dormancy threshold and dormancy auto-deletion are Premium features.
> [Learn more](https://coder.com/pricing#compare-plans).

When you shorten **Time until dormant** or **Time until deletion**, workspaces can become dormant or be deleted as soon as you save.
If the change affects any workspaces now or in the next 7&nbsp;days, the dashboard opens a **Workspace scheduling** dialog that shows how many workspaces it affects.

The dialog shows an option for each kind of change.
Select the options you want, then select **Submit**:

- **Prevent dormancy - Reset all workspace inactivity periods** restarts the inactivity period of every workspace on the template from now.
- **Prevent deletion - Reset all workspace dormancy periods** restarts the dormancy period of every dormant workspace on the template from now.

The `coder templates edit` command doesn't show this dialog or reset these periods.
To reset them from a script, set `update_workspace_last_used_at` or `update_workspace_dormant_at` to `true` in an [Update template settings by ID](../../reference/api/templates.md#update-template-settings-by-id) request.

## Keep workspaces running while coding agents work

You can make a workspace stay running while a coding agent works, with no user action.
The examples in this section do this for Claude Code and Herdr with the [Claude Code](https://registry.coder.com/modules/coder/claude-code) and [Herdr](https://registry.coder.com/modules/gojnimer6553/herdr) registry modules.

Both examples use a startup script that creates a [scoped token](../../admin/users/sessions-tokens.md#api-key-scopes) for the workspace.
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
If your deployment sets a [maximum token lifetime](../../admin/users/sessions-tokens.md#set-max-token-length) shorter than 7&nbsp;days, the startup script fails.
Set `--lifetime` to a value that your deployment allows.

To extend the deadline while Claude Code works, add hooks that run the helper with the module's `managed_settings`:

```tf
module "claude-code" {
  source            = "registry.coder.com/coder/claude-code/coder"
  version           = "5.5.2"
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
  version  = "1.0.0"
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
