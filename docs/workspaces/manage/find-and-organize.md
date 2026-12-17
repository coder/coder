---
title: Find and organize workspaces
description: Filter the workspaces list, mark favorites, and apply actions to several workspaces at once.
---

The **Workspaces** page lists the workspaces that you own and the workspaces that you can access.
Use filters to find workspaces, favorites to keep the ones you use most at the top, and bulk actions to change several workspaces at once.

![Workspaces list](../../images/screenshots/workspaces-listing.png)

<a id="workspace-filtering"></a>

## Filter workspaces

In the dashboard, you can filter your workspaces with predefined filters or with Coder's filter query.
Filters follow the pattern `[filter name]:[filter text]`, and you can combine filters with a space, for example, `owner:me status:running`.
Text without a filter name matches the workspace name, and `owner/name` matches a workspace name for one owner, for example, `alice/dev`.
A workspace must match every filter.
A filter with multiple values matches any of them.

Coder supports these filters:

- `owner` - The `username` of the owner.
  Use `me` for yourself, for example, `owner:me`.
  Accepts multiple values and matches any of them, for example, `owner:me owner:alice` or `owner:me,alice`.
- `user` - Workspaces that a user owns, plus workspaces shared with them directly or through a group they belong to.
  Accepts a `username`, user ID, or `me`, for example, `user:me`.
- `name` - Name of the workspace.
- `template` - Name of the template.
  Accepts multiple values and matches any of them, for example, `template:docker template:kubernetes` or `template:docker,kubernetes`.
- `status` - Status of the workspace, for example, `status:failed`.
  Accepts multiple values and matches any of them, for example, `status:running status:stopped` or `status:running,stopped`.
  For the list of statuses, refer to [Workspace statuses](../how-workspaces-work.md#workspace-statuses).
- `outdated` - Workspaces on an outdated template version, for example, `outdated:true`.
- `dormant` - Workspaces in the dormant state, for example, `dormant:true`.
- `has-agent` - Only applies to workspaces in the start transition.
  Stopped and deleted workspaces don't have agents.
  Supported values are `connecting`, `connected`, `timeout`, and `disconnected`, for example, `has-agent:connecting`.
- `id` - Workspace universally unique identifier (UUID).
- `organization` - Name or ID of the organization that the workspace belongs to, for example, `organization:engineering`.
- `last_used_after` and `last_used_before` - Workspaces last used after or before a time in RFC 3339 format, for example, `last_used_before:2026-01-01T00:00:00Z`.
- `shared` - Workspaces that are or aren't shared with other users or groups, for example, `shared:true`.
- `shared_with_user` - Workspaces shared with a user.
  Accepts a `username`, user ID, or `me`, for example, `shared_with_user:me`.
- `shared_with_group` - Workspaces shared with a group.
  Accepts a group name in the default organization, `organization/group`, or a group ID, for example, `shared_with_group:engineering/backend`.
- `param` - Workspaces with a template parameter, optionally with a value, in the form `param:<name>[=<value>]`, for example, `param:region=us-east`.
- `has_external_agent` - Workspaces whose latest build has an external agent, for example, `has_external_agent:true`.
- `healthy` - Only applies to workspaces in the start transition.
  `healthy:false` is an alias for `has-agent:timeout,disconnected`, and `healthy:true` is an alias for `has-agent:connected`.
- `include_agent_metadata` - Not a filter: expands each agent in the API response with the named agent metadata keys, for example, `include_agent_metadata:cpu_usage`.
  Repeat the key to request multiple metadata items.
  Keys match case-insensitively.

## List workspaces with the CLI

`coder list` shows your workspaces, the same as the `user:me` filter.
These flags are the most useful:

| Flag             | What it does                                                                                  |
|------------------|-----------------------------------------------------------------------------------------------|
| `--search`       | Filter with the same query syntax as the dashboard, for example, `--search "status:running"`. |
| `-a`, `--all`    | List all the workspaces that you can access.                                                  |
| `-c`, `--column` | Choose the columns, for example, `-c workspace,status,outdated,stops next`.                   |
| `-o`, `--output` | Print `table` (default) or `json`.                                                            |

```sh
coder list --search "template:docker outdated:true"
```

Refer to the [`coder list` reference](../../reference/cli/list.md).

## Mark a workspace as a favorite

Favorite workspaces appear at the top of your **Workspaces** list, with a star next to their name.
Only the owner of a workspace can mark it as a favorite.

<div class="tabs">

### Dashboard

1. Open the workspace page.
1. In the workspace topbar, select **Favorite**.

To remove the workspace from your favorites, select **Unfavorite**.

### CLI

```sh
coder favorite <workspace>
coder unfavorite <workspace>
```

### REST API

Send `PUT /api/v2/workspaces/{workspace}/favorite` to add a favorite, or `DELETE` to the same path to remove it.
Refer to [Favorite workspace by ID](../../reference/api/workspaces.md#favorite-workspace-by-id).

</div>

<a id="bulk-operations"></a>

## Apply bulk actions

You can start, stop, update, or delete several workspaces at once, if you can manage them.

1. On the **Workspaces** page, select the checkbox of each workspace.
   The header checkbox selects the whole page.
1. Open the **Bulk actions** menu.
1. Select **Start**, **Stop**, **Update...**, or **Delete...**.
1. For stop, update, and delete, confirm the action in the dialog.

You can select workspaces in different states.
Bulk start applies only to the selected workspaces that are stopped, and bulk stop applies only to the ones that are running.
Coder prompts the user who applies the action for confirmation, not the owners of the selected workspaces.

![Bulk workspace actions](../../images/user-guides/workspace-bulk-actions.png)

To use bulk update to roll out a patched image to every workspace of a template, refer to [Roll out a security update to every workspace](../../templates/managing-templates/roll-out-security-updates.md).
