---
title: Manage workspaces
description: Create, start, stop, update, and delete your Coder workspaces from the dashboard or CLI.
icon_path: ./images/icons/generic.svg
---

A workspace is the environment where a developer or a coding agent works.
Developers and agents in a team each work from their own workspace and can use [multiple IDEs](./workspace-access/index.md).

A developer creates a workspace from a [shared template](../templates/index.md).
This lets an entire team work in environments that are identically configured and provisioned with the same resources.

<a id="creating-workspaces"></a>

## Create workspaces

You can create a workspace in the UI.
Log in to your Coder instance, go to the **Templates** tab, find the template you need, and select **Create workspace**.

![Creating a workspace in the UI](../images/creating-workspace-ui.png)

When you create a workspace, you will be prompted to give it a name.
You might also be prompted to set some parameters that the template provides.

You can manage your existing workspaces in the **Workspaces** tab.

You can also create a workspace from the command line:

Each Coder user has their own workspaces created from [templates](../templates/index.md):

```sh
# create a workspace from the template; specify any variables
coder create --template="<templateName>" <workspaceName>

# show the resources behind the workspace and how to connect
coder show <workspace-name>
```

### Workspace name rules and restrictions

| Constraint       | Rule                                       |
|------------------|--------------------------------------------|
| Start/end with   | Must start and end with a letter or number |
| Character types  | Letters, numbers, and hyphens only         |
| Hyphens          | No consecutive hyphens                     |
| Length           | 1-32 characters                            |
| Case sensitivity | Case-insensitive (lowercase recommended)   |
| Reserved names   | Cannot use `new` or `create`               |
| Uniqueness       | Must be unique within your workspaces      |

Renaming a workspace after you create it is off by default.
A template admin can allow it per template.
Refer to [Workspace renaming](../templates/managing-templates/index.md#workspace-renaming).

## Workspace filtering

In the Coder UI, you can filter your workspaces using pre-defined filters or Coder's filter query.
Filters follow the pattern `[filter name]:[filter text]` and multiple filters can be specified separated by a space, that is, `owner:me status:running`.
Text without a filter name matches the workspace name, and `owner/name` matches a workspace name for one owner, for example, `alice/dev`.
A workspace must match every filter.
A filter with multiple values matches any of them.

The following filters are supported:

- `owner` - Represents the `username` of the owner.
  You can also use `me` as a convenient alias for the logged-in user, for example, `owner:me`.
  Accepts multiple values and matches any of them, for example, `owner:me owner:alice` or `owner:me,alice`.
- `user` - Workspaces a user owns, plus workspaces shared with them directly or through a group they belong to.
  Accepts a `username`, user ID, or `me`, for example, `user:me`
- `name` - Name of the workspace.
- `template` - Name of the template.
  Accepts multiple values and matches any of them, for example, `template:docker template:kubernetes` or `template:docker,kubernetes`.
- `status` - Indicates the status of the workspace, for example, `status:failed`.
  Accepts multiple values and matches any of them, for example, `status:running status:stopped` or `status:running,stopped`.
  For a list of supported statuses, visit the [WorkspaceStatus documentation](https://pkg.go.dev/github.com/coder/coder/v2/codersdk#WorkspaceStatus).
- `outdated` - Filters workspaces using an outdated template version, for example, `outdated:true`
- `dormant` - Filters workspaces based on the dormant state, for example, `dormant:true`
- `has-agent` - Only applicable for workspaces in "start" transition.
  Stopped and deleted workspaces don't have agents.
  List of supported values `connecting|connected|timeout|disconnected`, for example, `has-agent:connecting`
- `id` - Workspace universally unique identifier (UUID)
- `organization` - Name or ID of the organization that the workspace belongs to, for example, `organization:engineering`.
- `last_used_after` and `last_used_before` - Workspaces last used after or before a time in RFC 3339 format, for example, `last_used_before:2026-01-01T00:00:00Z`.
- `shared` - Workspaces that are or aren't shared with other users or groups, for example, `shared:true`.
- `shared_with_user` - Workspaces shared with a user.
  Accepts a `username`, user ID, or `me`, for example, `shared_with_user:me`.
- `shared_with_group` - Workspaces shared with a group.
  Accepts a group name in the default organization, `organization/group`, or a group ID, for example, `shared_with_group:engineering/backend`.
- `param` - Workspaces with a template parameter, optionally with a value, in the form `param:<name>[=<value>]`, for example, `param:region=us-east`.
- `has_external_agent` - Workspaces whose latest build has an external agent, for example, `has_external_agent:true`.
- `healthy` - Only applicable for workspaces in "start" transition.
  `healthy:false` is an alias for `has-agent:timeout,disconnected`, `healthy:true` is an alias for `has-agent:connected`.
- `include_agent_metadata` - Not a filter: expands each agent in the API response with the named agent metadata keys, for example, `include_agent_metadata:cpu_usage`.
  Repeat the key to request multiple metadata items.
  Keys match case-insensitively.

<a id="updating-workspaces"></a>

## Update workspaces

After updating the default version of the template that a workspace was created from, you can update the workspace.

![Updating a workspace](../images/workspace-update.png)

If the workspace is running, Coder stops it, updates it, then starts the workspace again.

<a id="updating-via-the-cli"></a>

### Update with the CLI

Update a workspace through the command line:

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

### Automatic updates

You can opt in to automatic updates, so the workspace updates to the active template version whenever it starts.

If a template update requires new parameter values from you, autostart is disabled for the workspace until you update it manually.

![Automatic updates](../images/workspace-automatic-updates.png)

## Bulk operations

You can apply bulk operations (update, delete, start, stop) to the workspaces you can manage in the **Workspaces** tab.
Select the workspaces you'd like to modify with the checkboxes on the left, then use the **Bulk actions** menu to apply the operation.

The start and stop operations can be applied even when the selected workspaces are not all in the same state.
Bulk start will only apply to selected workspaces that are currently stopped, and bulk stop will only apply to selected workspaces that are currently running.
For update, delete, and stop, the user who applies the operation is prompted for confirmation before any action is taken.
The owners of the selected workspaces are not prompted.

![Bulk workspace actions](../images/user-guides/workspace-bulk-actions.png)

To use bulk update to roll out a patched image to every workspace of a template, refer to [Roll out a security update to every workspace](../templates/managing-templates/roll-out-security-updates.md).

<a id="starting-and-stopping-workspaces"></a>

## Start and stop workspaces

By default, you manually start and stop workspaces as you need.
You can also schedule a workspace to start and stop automatically.

To set a workspace's schedule, go to the workspace, then **Settings** > **Schedule**.

![Scheduling UI](../images/schedule.png)

Coder might also stop a workspace automatically if there is a [template update](../templates/managing-templates/index.md#update-templates) available.

Learn more about [workspace lifecycle](./workspace-lifecycle.md) and [scheduling](./workspace-management/workspace-scheduling.md).

## Workspace resources

Workspaces in Coder are started and stopped, often based on whether there was any activity or if there was a [template update](../templates/index.md) available.

Resources are often destroyed and re-created when a workspace is restarted, though the exact behavior depends on the template.
For more information, see [Resource Persistence](../templates/extending-templates/resource-persistence.md).

<a id="repairing-workspaces"></a>

## Repair workspaces

When a workspace fails to build because its parameters are out of sync with the template, re-enter the parameters.
In the dashboard, open the workspace, then select **Settings** > **Parameters**.

![Re-entering template variables](../images/templates/template-variables.png)

To re-enter the parameters from the CLI, run:

```sh
coder update <your workspace name> --always-prompt
```

If that does not work, a Coder admin can manually push and pull the Terraform state for a given workspace.
This can lead to state corruption or deleted resources if you do not know what you are doing.

```sh
coder state pull <username>/<workspace name>
# Make changes
coder state push <username>/<workspace name>
```

## Logging

The Coder agent writes its logs to the operating system's temporary directory, `/tmp` on most Linux images.
The template can change the directory with the agent's `--log-dir` flag or the `CODER_AGENT_LOG_DIR` environment variable.

| Service                                      | File in the log directory          |
|----------------------------------------------|------------------------------------|
| Agent                                        | `coder-agent.log`                  |
| `startup_script` on the agent                | `coder-startup-script.log`         |
| `shutdown_script` on the agent               | `coder-shutdown-script.log`        |
| Each `coder_script` without its own log path | `coder-script-<log_source_id>.log` |

> [!NOTE]
> The agent log rotates when it reaches 5&nbsp;MB in size, and Coder keeps up to 19 rotated files.
> The startup and shutdown script log files in the workspace have no size limit.
