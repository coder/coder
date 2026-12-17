---
title: Quiet hours
description: Set the default quiet hours for every user, and control whether users can set their own.
state: [premium]
---

> [!NOTE]
> User quiet hours are a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Quiet hours set when Coder can stop a workspace for its template's [autostop requirement](../../templates/managing-templates/schedule.md#autostop-requirement).
Coder stops the workspace at the start of its owner's quiet hours, so that it doesn't stop while they work.
Users set their own quiet hours in **Account** > **Quiet hours**, as described in [User quiet hours](../../workspaces/manage/schedule.md#user-quiet-hours).

## Set the default quiet hours

To set the default quiet hours for users who haven't set their own, use an environment variable, a CLI flag, or the YAML configuration file:

<div class="tabs">

### Environment variable

```sh
CODER_QUIET_HOURS_DEFAULT_SCHEDULE="CRON_TZ=America/Chicago 30 2 * * *"
```

### CLI flag

```sh
coder server --default-quiet-hours-schedule="CRON_TZ=America/Chicago 30 2 * * *"
```

### YAML

```yaml
userQuietHoursSchedule:
  defaultQuietHoursSchedule: "CRON_TZ=America/Chicago 30 2 * * *"
```

</div>

The value is a cron expression with only a minute and an hour.
This example starts quiet hours at 2:30 AM in the America/Chicago timezone.
The day-of-month, month, and day-of-week fields must be `*`.
The default is 00:00 Coordinated Universal Time (UTC).

Set the default to a time when most users aren't using Coder.
For the full option reference, refer to [`--default-quiet-hours-schedule`](../../reference/cli/server/index.md#--default-quiet-hours-schedule).

## Require the default quiet hours

To stop users from setting their own quiet hours, set the option to `false`:

<div class="tabs">

### Environment variable

```sh
CODER_ALLOW_CUSTOM_QUIET_HOURS=false
```

### CLI flag

```sh
coder server --allow-custom-quiet-hours=false
```

### YAML

```yaml
userQuietHoursSchedule:
  allowCustomQuietHours: false
```

</div>

Users can still see the **Quiet hours** page, but can't set a custom time or timezone.
If a user already set custom quiet hours, Coder ignores them and uses the default.
For the full option reference, refer to [`--allow-custom-quiet-hours`](../../reference/cli/server/index.md#--allow-custom-quiet-hours).
