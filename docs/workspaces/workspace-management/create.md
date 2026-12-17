---
title: Create a workspace
description: Create a workspace from a template in the dashboard, with the CLI, or through the API.
---

You create each workspace from a [template](../../templates/index.md) that a template administrator publishes.
The template defines the infrastructure and tools, and you fill in the choices that it leaves to you, such as a name, a preset, and parameter values.

<a id="creating-workspaces"></a>

## Create a workspace

<div class="tabs">

### Dashboard

1. In the dashboard, open the **Workspaces** page.
1. Select **New workspace**, then select a template.
1. Enter a **Workspace name** that follows the [name rules](#workspace-name-rules-and-restrictions).
   Or select the suggestion next to **Need a suggestion?**.
1. Optional: in **Preset**, select a [preset](#pick-a-preset).
1. Under **Parameters**, fill in the [parameters](#fill-in-parameters).
1. If the form shows **External authentication**, select **Login with** for each provider and sign in.
1. Select **Create workspace**.

You can also start from the **Templates** page: select **Create workspace** next to the template.

![Creating a workspace in the UI](../../images/creating-workspace-ui.png)

### CLI

Run `coder create` with a template and a workspace name:

```sh
coder create --template="<template-name>" <workspace-name>
```

If you leave out the name or the template, `coder create` prompts for it.
It also prompts for a preset and for each parameter that has no value yet.

To show the resources of the new workspace and how to connect to it, run:

```sh
coder show <workspace-name>
```

For the flags that skip the prompts, refer to [`coder create` flags](#coder-create-flags).

### API

Send a `POST` request to `/api/v2/users/{user}/workspaces`, or to `/api/v2/organizations/{organization}/members/{user}/workspaces` to choose the organization.
Use `me` as `{user}` to create a workspace for yourself.
The request body needs a `name` and either a `template_id` or a `template_version_id`.
It can also set `template_version_preset_id`, `rich_parameter_values`, `autostart_schedule`, `ttl_ms`, and `automatic_updates`.

```sh
curl -X POST "$CODER_URL/api/v2/users/me/workspaces" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name": "my-workspace", "template_id": "<template-id>"}'
```

Refer to [Create user workspace](../../reference/api/workspaces.md#create-user-workspace) and [Create user workspace by organization](../../reference/api/workspaces.md#create-user-workspace-by-organization).

</div>

If your deployment has more than one organization, each template belongs to one organization, and the workspace belongs to the same organization.
With the CLI, add `--org <organization>` when templates in different organizations share a name.

## Workspace name rules and restrictions

| Constraint       | Rule                                       |
|------------------|--------------------------------------------|
| Start/end with   | Must start and end with a letter or number |
| Character types  | Letters, numbers, and hyphens only         |
| Hyphens          | No consecutive hyphens                     |
| Length           | 1-32 characters                            |
| Case sensitivity | Case-insensitive (lowercase recommended)   |
| Reserved names   | Cannot use `new` or `create`               |
| Uniqueness       | Must be unique within your workspaces      |

Renaming a workspace later is off by default.
To learn when you can rename a workspace, refer to [Rename or delete a workspace](./rename-or-delete.md#rename-a-workspace).

## Fill in parameters

Parameters are the settings that the template asks you to choose, such as a region, an instance size, or a repository URL.
Templates can update the form as you fill it in: a field can appear, change its options, or show a validation error based on your other choices.

Each parameter is either mutable or immutable:

- You can change a mutable parameter later, from **Settings** > **Parameters** on the workspace page.
  Refer to [Change parameters](./update.md#change-parameters).
- You can't change an immutable parameter after you create the workspace.
  To use another value, create a new workspace.

To learn how template administrators define parameters, refer to [Parameters](../../templates/extending-templates/parameters/index.md).

## Pick a preset

A preset fills in a set of parameter values for you.
If the template has presets, the form shows a **Preset** list, and selects the default preset, marked **(Default)**, when it opens.

The form hides the parameters that the preset sets, and you can't edit them.
To review their values, turn on **Show preset parameters**.
You can still fill in any parameter that the preset doesn't set.

With the CLI, select a preset with `--preset <name>`, or skip presets with `--preset none`.

### Get a prebuilt workspace

Your template administrator can keep a pool of prebuilt workspaces for a preset.
When you create a workspace with that preset, Coder can give you one of those workspaces instead of building a new one.
The workspace gets the name you entered and belongs to you.
It works like any other new workspace, but it's ready sooner.

To set up prebuilt workspaces, ask your template administrator to follow [Prebuilt workspaces](../../templates/extending-templates/prebuilt-workspaces.md).

## Duplicate a workspace

To create a workspace with the same parameter values as an existing one:

1. Open the workspace page.
1. Open the **More actions** menu, then select **Duplicate...**.
1. Review the form, then select **Create workspace**.

The form uses the template's active version, and the name of the original workspace with `-copy` added.
Duplicating copies parameters only: no files, data, or other state from the original workspace.

With the CLI, run `coder create` with `--copy-parameters-from <workspace>`.

## Create a workspace for another user

If you have permission to create workspaces for other members of the organization, such as an Owner or an organization admin, the form shows an **Owner** field.
Select the user who will own the workspace.

The new owner must connect any required external authentication providers themselves.
The form shows their connection status, but you can't sign in for them.

With the CLI, give the workspace name as `<username>/<workspace-name>`:

```sh
coder create --template="<template-name>" <username>/<workspace-name>
```

To learn which roles have this permission, refer to [Groups and roles](../../admin/users/groups-roles.md).

## Connect external authentication

Some templates need access to an external service, such as GitHub, to clone a repository or install packages.
The form then shows an **External authentication** section with a **Login with** button for each provider.
Sign in to every required provider before you select **Create workspace**.
After you sign in to a provider, the form shows **Authenticated** for it.

To learn more about Git providers, refer to [Git authentication and repositories](../personalize/git.md).

## Open a workspace from an Open in Coder link

A README or internal page can include an **Open in Coder** link that opens the create form for a template, with a name, preset, or parameter values filled in.
You can review and change the values before you select **Create workspace**.

When the link includes `mode=auto`, Coder creates the workspace without the form.
First, Coder shows a **Warning: Automatic workspace creation** dialog that lists the preset and parameter values that the link sets.
Select **Confirm and create** only if you trust the link.
If the template needs an external authentication provider that you haven't connected, Coder turns off automatic creation and shows the form instead.

To learn how to build these links, refer to [Open in Coder](../../templates/open-in-coder.md).

## `coder create` flags

These flags help you create workspaces from scripts and skip the prompts:

| Flag                       | What it does                                                                                        |
|----------------------------|-----------------------------------------------------------------------------------------------------|
| `-t`, `--template`         | Template name.                                                                                      |
| `--template-version`       | Template version name or ID, instead of the active version.                                         |
| `--preset`                 | Preset name, or `none` to use no preset.                                                            |
| `--parameter`              | Parameter value as `name=value`. Repeat the flag for each parameter.                                |
| `--rich-parameter-file`    | YAML file of `name: value` pairs for parameters.                                                    |
| `--parameter-default`      | Default value for a parameter as `name=value`.                                                      |
| `--use-parameter-defaults` | Accept the default of each parameter that has no value, without a prompt.                           |
| `--copy-parameters-from`   | Copy parameter values from another workspace.                                                       |
| `--start-at`               | Autostart schedule, in the format of `coder schedule start`.                                        |
| `--stop-after`             | Duration after which the workspace stops, for example `8h`.                                         |
| `--automatic-updates`      | `always` or `never` (default). Refer to [Automatic updates](./update.md#turn-on-automatic-updates). |
| `--no-wait`                | Return right away and let the build run in the background.                                          |
| `-y`, `--yes`              | Skip confirmation prompts.                                                                          |
| `-O`, `--org`              | Organization name or ID.                                                                            |

For example, to create a workspace without any prompts:

```sh
coder create my-workspace \
  --template="docker" \
  --preset="none" \
  --parameter="region=us-east" \
  --use-parameter-defaults \
  --yes
```

If you set `--start-at` or `--stop-after`, the workspace doesn't use your [default workspace schedule](./workspace-scheduling.md#default-workspace-schedule).
For every flag, refer to the [`coder create` reference](../../reference/cli/create.md).

## Learn more

- [Connect to a workspace](../workspace-access/index.md)
- [Workspace schedules](./workspace-scheduling.md)
- [How workspaces work](../workspace-lifecycle.md)
