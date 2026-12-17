---
title: Workspace schedules
description: Control cloud costs by scheduling when your Coder workspaces automatically start and stop.
icon_path: ./images/icons/stopwatch.svg
---

Scheduling helps minimize cloud costs without sacrificing the availability of your workspaces.

You can configure each workspace to automatically start in the morning, and automatically stop once you log off.
Coder also stops a workspace after a period of inactivity, which your template administrator configures.

To learn more about workspace statuses, refer to [How workspaces work](../how-workspaces-work.md).

## Where to find the schedule settings

Open a workspace from the **Workspaces** page, then open the **More actions** menu and select **Settings**.
You can also select the schedule text next to the clock icon in the workspace topbar.

![Workspace settings location](../../images/user-guides/workspace-settings-location.png)

Then open the **Schedule** tab to see your workspace scheduling options.

![Workspace schedule settings](../../images/user-guides/schedule-settings-workspace.png)

## Default workspace schedule

A default schedule gives your new workspaces the same autostart and autostop settings, so you don't set them one workspace at a time.
You set it on your account, not on a template.
Template rules still apply: if a template doesn't let users change autostart or autostop, its workspaces keep the template's setting.

<div class="tabs">

### Dashboard

1. Select your avatar, then select **Account** > **Workspace schedule**.
1. Turn on **Auto-start**.
1. Select a **Start time**.
1. Select a **Timezone**.
1. Under **Days of week**, select the days your workspaces start.
1. Turn on **Auto-stop**.
1. In **Stop after**, select how many hours a workspace runs after it starts.

Coder saves your changes about a second after your last edit and confirms the save with a message.
It doesn't save while no day is selected, or while **Apply to my existing workspaces** is selected and every workspace is [excluded](#apply-your-default-to-existing-workspaces).
If you close the tab right after an edit, that edit can be lost.

### REST API

Send `PUT /api/v2/users/me/workspace-schedule` with an autostart cron schedule in `autostart_schedule` and the autostop duration in milliseconds in `ttl_ms`:

```sh
curl -X PUT "$CODER_URL/api/v2/users/me/workspace-schedule" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"autostart_schedule": "CRON_TZ=Europe/Dublin 30 9 * * 1-5", "ttl_ms": 28800000}'
```

The request replaces your whole default, so include every field that you want to keep.
An empty or omitted `autostart_schedule` turns autostart off.
An omitted or `0` `ttl_ms` turns autostop off in your default.
To read your default, send `GET /api/v2/users/me/workspace-schedule`.
Refer to [Update user default workspace schedule](../../reference/api/users.md#update-user-default-workspace-schedule).

</div>

If you leave **Auto-stop** off, your workspaces use their template's default autostop time.

Workspaces you create from the dashboard get your default schedule.
If you set a start or stop time when you create a workspace, for example with `coder create --start-at` or `--stop-after`, Coder doesn't use any part of your default.
This includes `--stop-after 0s`, which uses the template's default autostop time.
Workspaces that [Coder Agents](../../coder-agents/index.md) creates don't get your default either.
Once a workspace exists, it keeps its own copy: changing your default later doesn't change it, unless you [apply your default to existing workspaces](#apply-your-default-to-existing-workspaces).

### Apply your default to existing workspaces

You can also keep the workspaces you already have on your default schedule.

<div class="tabs">

#### Dashboard

The **Scope** section of the **Workspace schedule** page appears once you own at least one workspace.

1. Optional: to keep some workspaces on their own schedule, add them under **Exclude workspaces**.
1. Select **Apply to my existing workspaces**.

Add exclusions before you select the option, because selecting it copies your default to every workspace that isn't excluded.
Clear the option to stop copying.

#### REST API

Send your full default to `PUT /api/v2/users/me/workspace-schedule` with `"apply_to_existing_workspaces": true`.
To keep some workspaces on their own schedule, list their IDs in `excluded_workspace_ids`:

```sh
curl -X PUT "$CODER_URL/api/v2/users/me/workspace-schedule" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"autostart_schedule": "CRON_TZ=Europe/Dublin 30 9 * * 1-5", "ttl_ms": 28800000, "apply_to_existing_workspaces": true, "excluded_workspace_ids": ["<workspace-id>"]}'
```

To stop copying, send your default with `"apply_to_existing_workspaces": false`.
Only you can apply your default to your own workspaces.
Refer to [Update user default workspace schedule](../../reference/api/users.md#update-user-default-workspace-schedule).

</div>

While the option is selected, every change to your default is copied to your existing workspaces, except the excluded ones.
This also replaces a schedule that you set on one of those workspaces after your last change to the default.
When you stop copying, workspaces keep the schedule they have.

Each workspace gets both parts of your default.
If **Auto-start** is off in your default, autostart turns off on those workspaces.
If **Auto-stop** is off, those workspaces use their template's default autostop time, which replaces any stop time you set on them.
A new autostop time takes effect the next time each workspace starts.

## Autostart

Use autostart to start a workspace at a set time on the days of the week that you choose, in your timezone.
Your template administrator must allow autostart on the template, and can restrict the days of the week on which workspaces autostart.
If the template doesn't allow it, the **Schedule** tab says **The template for this workspace does not allow modification of autostart.**

![Autostart UI](../../images/workspaces/autostart.png)

<div class="tabs">

### Dashboard

1. Open the workspace's **Schedule** settings.
1. Under **Autostart**, turn on **Enable autostart**.
1. Set the **Start time** and the **Timezone**.
1. Under **Days of week**, select the days.
1. Select **Save**.

### CLI

Run `coder schedule start` with a start time, and optionally the days of the week and a timezone name such as `Europe/Dublin`:

```sh
coder schedule start my-workspace 9:30AM Mon-Fri Europe/Dublin
```

To turn autostart off, run `coder schedule start my-workspace manual`.
To review the schedule, run `coder schedule show my-workspace`.
Refer to the [`coder schedule start` reference](../../reference/cli/schedule/start.md).

### REST API

Send `PUT /api/v2/workspaces/{workspace}/autostart` with a cron schedule in `schedule`:

```sh
curl -X PUT "$CODER_URL/api/v2/workspaces/<workspace-id>/autostart" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"schedule": "CRON_TZ=Europe/Dublin 30 9 * * 1-5"}'
```

To turn autostart off, send an empty body, `{}`.
Refer to [Update workspace autostart schedule by ID](../../reference/api/workspaces.md#update-workspace-autostart-schedule-by-id).

</div>

## Autostop

Use autostop to stop a workspace a number of hours after it starts.
Autostop won't stop a workspace that you're still using.
Each time Coder detects activity, it moves the stop time to the activity bump duration from now, 1&nbsp;hour by default.
Template admins can change this duration with the **activity bump** template setting.

A change to autostop takes effect the next time the workspace starts, not on a running workspace.

![Autostop UI](../../images/workspaces/autostop.png)

<div class="tabs">

### Dashboard

1. Open the workspace's **Schedule** settings.
1. Under **Autostop**, turn on **Enable autostop**.
1. In **Time until shutdown (hours)**, enter the number of hours.
1. Select **Save**.

### CLI

Run `coder schedule stop` with a duration:

```sh
coder schedule stop my-workspace 8h
```

To turn autostop off, run `coder schedule stop my-workspace manual`.
Refer to the [`coder schedule stop` reference](../../reference/cli/schedule/stop.md).

### REST API

Send `PUT /api/v2/workspaces/{workspace}/ttl` with the duration in milliseconds in `ttl_ms`, for example `28800000` for 8&nbsp;hours:

```sh
curl -X PUT "$CODER_URL/api/v2/workspaces/<workspace-id>/ttl" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"ttl_ms": 28800000}'
```

To turn autostop off, send `{"ttl_ms": null}`.
Refer to [Update workspace TTL by ID](../../reference/api/workspaces.md#update-workspace-ttl-by-id).

</div>

If the template doesn't let you change autostop, the **Schedule** tab says **The template for this workspace does not allow modification of autostop.**

## Activity detection

Workspaces automatically shut down after a period of inactivity.
The **activity bump** duration can be configured at the template level and is visible in the autostop description for your workspace.

### What counts as workspace activity?

A workspace is considered "active" when Coder detects one or more active sessions with your workspace.
Coder specifically tracks these session types:

- **VSCode sessions**:
  Using code-server or VS Code with a remote extension
- **JetBrains IDE sessions**:
  Using JetBrains Gateway or remote IDE plugins
- **Terminal sessions**:
  Using the web terminal (including reconnecting to the web terminal)
- **SSH sessions**:
  Connecting via `coder ssh` or SSH config integration
- **AI agent task status**:
  When a coding agent reports "working" status, the workspace deadline is extended

Activity is only detected when there is at least one active session.
An open session will keep your workspace marked as active and prevent automatic shutdown.

The following actions do **not** count as workspace activity:

- Viewing workspace details in the dashboard
- Viewing or editing workspace settings
- Viewing build logs or audit logs
- Accessing ports through direct URLs without an active session
- Background agent statistics reporting, which is different from AI agent task status reporting

To avoid unexpected cloud costs, close your connections, such as IDE windows and SSH sessions, when you finish using your workspace.

### Keep a workspace running without a connection

A process that runs in the background doesn't open a session, so Coder doesn't count it as activity.
This includes long-running jobs and coding agents such as Claude Code that run in a detached `tmux` session, in a terminal multiplexer like Herdr, or under `nohup`.
If the workspace has autostop enabled, it stops at its deadline even while the process works.

To keep the workspace running, extend its deadline.
You can extend the deadline of a running workspace that has a stop time.
The new deadline must be at least 30&nbsp;minutes from now, and the template's maximum workspace runtime still applies.

<div class="tabs">

#### Dashboard

In the workspace topbar, select **Add 1&nbsp;hour to deadline** (+) next to the stop time.
To stop earlier, select **Subtract 1&nbsp;hour from deadline** (-).
While you're connected to the workspace, select the clock icon first to show these controls.

#### CLI

Run `coder schedule extend` to set the stop time to a duration from now:

```sh
coder schedule extend my-workspace 90m
```

Refer to the [`coder schedule extend` reference](../../reference/cli/schedule/extend.md).

#### REST API

Send `PUT /api/v2/workspaces/{workspace}/extend` with the new stop time in `deadline`, as an RFC 3339 timestamp:

```sh
curl -X PUT "$CODER_URL/api/v2/workspaces/<workspace-id>/extend" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"deadline": "2026-12-17T18:30:00Z"}'
```

Use a user [session token or API token](../../admin/users/sessions-tokens.md).
The workspace agent token, `CODER_AGENT_TOKEN`, can't call this endpoint.
For a script that keeps extending the deadline while a job runs, refer to [Manually send workspace activity](../../reference/index.md#workspace-agents).
Refer to [Extend workspace deadline by ID](../../reference/api/workspaces.md#extend-workspace-deadline-by-id).

</div>

<a id="keep-coding-agents-running"></a>

A template administrator can also add a script to the template that keeps the workspace running while a coding agent such as Claude Code works, with no action from you.
To set it up, ask your template administrator to follow [Keep workspaces running while coding agents work](../../templates/managing-templates/schedule.md#keep-workspaces-running-while-coding-agents-work).

## Autostop requirement

> [!NOTE]
> Autostop requirement is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Your template administrator can require workspaces to stop on a regular schedule, for example every day or every week, so that they pick up template updates and maintenance.
A required stop ignores active connections and activity bumps.
It happens on the required day, in your timezone, at the start of your [quiet hours](#user-quiet-hours).

To learn how administrators configure it, refer to [Autostop requirement](../../templates/managing-templates/schedule.md#autostop-requirement).

### User quiet hours

> [!NOTE]
> User quiet hours are a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Quiet hours set when a required stop can happen, so that Coder doesn't stop your workspaces while you work.
Workspaces on templates with an autostop requirement only stop for the requirement at the **start** of your quiet hours.

To set your quiet hours, select your avatar, then select **Account** > **Quiet hours**.

![Quiet hours settings](../../images/admin/templates/schedule/user-quiet-hours.png)

Your Coder administrator sets the default quiet hours, and can stop users from setting their own.
Refer to the `--default-quiet-hours-schedule` and `--allow-custom-quiet-hours` options in the [`coder server` reference](../../reference/cli/server/index.md#--default-quiet-hours-schedule).

## Scheduling configuration examples

Autostart, autostop, and the activity bump work together.
These examples show how they interact.

> [!NOTE]
> Your template administrator configures the activity bump.

<a id="working-hours"></a>

### Work schedule

Combine autostop with autostart to set a working schedule for your workspace.

To use your workspace from 9 to 5 on weekdays, set autostart to 9:00 AM, Monday to Friday, with an autostop of 9&nbsp;hours.
Your workspace is available during these hours, no matter how long you spend away from your laptop.
If you work overtime and log off at 6:00 PM, the activity bump postpones the shutdown until 7:00 PM.

<a id="basing-solely-on-activity-detection"></a>

#### Rely solely on activity detection

To ignore the time to live (TTL) from autostop and have your workspace stop only after inactivity, set autostop to the same duration as the activity bump.

For example, if both are 5&nbsp;hours, the only condition for shutdown after your workspace autostarts or you sign in is 5&nbsp;hours of inactivity.

## Dormancy

> [!NOTE]
> Dormancy is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Dormancy automatically deletes workspaces that remain unused for long durations.
Template admins configure a dormancy threshold that determines how long a workspace can be inactive before it is marked as `dormant`.
A separate setting determines how long workspaces will remain in the dormant state before automatic deletion.

Coder stops a running workspace when it becomes dormant.
A dormant workspace doesn't autostart.
The workspace page shows **Workspace is dormant**, with the date when Coder deletes the workspace if auto-deletion is on.
To find your dormant workspaces, use the `dormant:true` filter on the **Workspaces** page.

## Activate a dormant workspace

To keep a dormant workspace, activate it before its deletion date.

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. Select **Activate** in the **Workspace is dormant** banner or in the workspace topbar.
1. Select **Start** to start the workspace.

### CLI

Run `coder start`, which activates the workspace and then starts it:

```sh
coder start <workspace>
```

### REST API

Send `PUT /api/v2/workspaces/{workspace}/dormant` with `{"dormant": false}`.
A `start` build also clears the dormant status.
Refer to [Update workspace dormancy status by id](../../reference/api/workspaces.md#update-workspace-dormancy-status-by-id).

</div>

Licensed admins can also configure failure cleanup, which stops workspaces that remain in a `failed` state for too long.
Failure cleanup does not delete workspaces.
Refer to [failure cleanup](../../templates/managing-templates/schedule.md#failure-cleanup) for details.
