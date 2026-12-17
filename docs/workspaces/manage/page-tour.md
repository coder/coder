---
title: Workspace page tour
description: Reference for the controls, banners, settings, and panels on a workspace page in the Coder dashboard.
---

The workspace page shows a workspace's status and lets you control it.
To open it, select a workspace on the **Workspaces** page.
This page describes each part of the workspace page.

![A running workspace with its topbar](../../images/screenshots/workspace-running-with-topbar.png)

## Topbar

The topbar runs across the top of the workspace page.
From left to right, it shows:

| Item                    | What it shows or does                                                                                                                                                                     |
|-------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| Breadcrumb              | The owner, the organization when the deployment has more than one, and the workspace name. Select the workspace name to see its template and template version.                            |
| **Copy workspace name** | Copies the workspace name, for example to use with `coder ssh`.                                                                                                                           |
| Daily usage             | The workspace's daily cost and your quota budget, as *cost* **credits of** *budget*. It appears only when your organization sets a quota. Refer to [Quotas](../../admin/users/quotas.md). |
| Deletion date           | For a dormant workspace, **Deletion on** and the date when Coder deletes it, or **Deletion soon**.                                                                                        |
| Schedule                | A clock icon and the next scheduled event, such as the autostop time or **Starts at** and the autostart time. Select the text to open the **Schedule** settings.                          |
| Deadline controls       | **Subtract 1&nbsp;hour from deadline** (-) and **Add 1&nbsp;hour to deadline** (+) move the autostop time of a running workspace.                                                         |
| Banners                 | Notifications about the workspace. Refer to [Banners](#banners).                                                                                                                          |
| Status                  | The workspace status. Refer to [Workspace statuses](../how-workspaces-work.md#workspace-statuses).                                                                                        |
| Actions                 | Buttons for the actions that fit the workspace's status. Refer to [Actions](#actions).                                                                                                    |

While you're connected to the workspace, the topbar hides the schedule text and the deadline controls.
Select the clock icon to show them.
The deadline controls appear only if you can change the workspace's schedule.

## Actions

The topbar shows the buttons that fit the workspace's status:

| Button                                             | When it appears                                                          | Refer to                                                                                |
|----------------------------------------------------|--------------------------------------------------------------------------|-----------------------------------------------------------------------------------------|
| **Start**                                          | The workspace is stopped.                                                | [Start a workspace](./start-stop-restart.md#start-a-workspace)                          |
| **Stop**                                           | The workspace is running.                                                | [Stop a workspace](./start-stop-restart.md#stop-a-workspace)                            |
| **Restart...**                                     | The workspace is running.                                                | [Restart a workspace](./start-stop-restart.md#restart-a-workspace)                      |
| **Update and start...**, **Update and restart...** | The workspace is outdated.                                               | [Update a workspace](./update.md)                                                       |
| **Activate**                                       | The workspace is dormant.                                                | [Dormancy](./schedule.md#dormancy)                                                      |
| **Retry**                                          | The latest build failed.                                                 | [Troubleshoot workspaces](../troubleshoot.md)                                           |
| **Debug**                                          | The latest build failed, and the deployment allows Terraform debug logs. | [Troubleshoot workspaces](../troubleshoot.md)                                           |
| **Cancel**                                         | A build is running and you can cancel it.                                |                                                                                         |
| **Favorite**, **Unfavorite**                       | You own the workspace.                                                   | [Mark a workspace as a favorite](./find-and-organize.md#mark-a-workspace-as-a-favorite) |
| **Share**                                          | You can share the workspace.                                             | [Shared workspaces](../share.md)                                                        |

The arrow next to **Start**, **Restart...**, **Retry**, or **Debug** can open **Build options**, which lists the template's ephemeral parameters.
Refer to [Set build options for one start](./start-stop-restart.md#set-build-options-for-one-start).

## More actions menu

The **More actions** menu, the vertical ellipsis at the end of the topbar, holds these items:

| Item                  | What it does                                                                                                                                |
|-----------------------|---------------------------------------------------------------------------------------------------------------------------------------------|
| **Settings**          | Opens the workspace settings. Refer to [Settings](#settings).                                                                               |
| **Change version...** | Moves the workspace to another template version. Only users who can update the template see it. Refer to [Update a workspace](./update.md). |
| **Duplicate...**      | Opens the create form with this workspace's parameters. Refer to [Duplicate a workspace](./create.md#duplicate-a-workspace).                |
| **Download logs...**  | Downloads a `.zip` file with the build logs and the logs of each agent. Refer to [Troubleshoot workspaces](../troubleshoot.md).             |
| **Delete...**         | Deletes the workspace. Refer to [Delete a workspace](./rename-or-delete.md#delete-a-workspace).                                             |

In the workspace's row on the **Workspaces** page, the same menu also shows **Stop...** and **Restart...** when the workspace is running.

## Banners

Banners appear in the topbar when the workspace needs your attention:

| Banner                                              | When it appears                                                                                                   | What to do                                                                                                                             |
|-----------------------------------------------------|-------------------------------------------------------------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------------------------|
| **An update is available for your workspace**       | The template has a newer active version. The banner shows the version's message.                                  | Select **Update**. Refer to [Update a workspace](./update.md).                                                                         |
| **Autostart has been disabled for your workspace.** | The workspace updates automatically, but the new version needs parameter values from you.                         | Select **Update** and fill in the parameters. Refer to [Change parameters](./update.md#change-parameters).                             |
| **A startup script has failed**                     | The agent is running, but a startup script exited with an error.                                                  | Select **Troubleshooting** if the template provides a link, or ask your template administrator. A restart doesn't fix a broken script. |
| **One or more workspace agents need attention**     | The workspace is running, but an agent isn't healthy.                                                             | Expand the agent's logs, then select **Restart** or **Troubleshooting**. Refer to [Troubleshoot workspaces](../troubleshoot.md).       |
| **Workspace is dormant**                            | The workspace wasn't used for the template's dormancy period. The banner shows when Coder deletes it, if it does. | Select **Activate**. Refer to [Dormancy](./schedule.md#dormancy).                                                                      |
| **Workspace build is pending**                      | The build waits for a provisioner. The banner shows the build's position in the queue.                            | Wait, or ask your Coder administrator if the build stays pending.                                                                      |
| **This workspace uses a deprecated template**       | A template administrator deprecated the template. The banner shows their message.                                 | Follow the message, or ask your template administrator which template to use.                                                          |

When a build fails, the page also shows **Workspace build failed** with the error from the build.

## Settings

To open the workspace settings, open the **More actions** menu and select **Settings**.
The settings have these tabs:

| Tab            | What you can change                                                                                                                                                                                                                  |
|----------------|--------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| **General**    | The workspace name, if the template allows renames, and the automatic update policy. Refer to [Rename a workspace](./rename-or-delete.md#rename-a-workspace) and [Turn on automatic updates](./update.md#turn-on-automatic-updates). |
| **Parameters** | The mutable parameters of the workspace. Refer to [Change parameters](./update.md#change-parameters).                                                                                                                                |
| **Schedule**   | Autostart and autostop. Refer to [Workspace schedules](./schedule.md).                                                                                                                                                               |
| **Sharing**    | Who else can use the workspace. It appears only if you can share the workspace. Refer to [Shared workspaces](../share.md).                                                                                                           |

<a id="workspace-resources"></a>

## Resources panel

The **Resources** panel lists the infrastructure resources of the workspace, such as containers, virtual machines, and volumes, and the agents that run in them.
For each agent, it shows the apps you can open, the agent's logs, and any metadata that the template defines.

The template decides what each resource keeps when the workspace stops.
Resources are often destroyed and created again on a restart, while persistent resources, such as a home volume, stay.
A template can label resources with metadata, for example to show which volume persists.

![Resource metadata in the Resources panel](../../images/admin/templates/coder-metadata-ui.png)

Agent metadata shows live values from inside the workspace, such as CPU and memory use.
To print the same kind of values from a terminal in the workspace, run [`coder stat`](../../reference/cli/stat/index.md):

```sh
coder stat
```

![Agent metadata in the dashboard](../../images/admin/templates/agent-metadata-ui.png)

To learn how templates define metadata, refer to [Agent metadata](../../templates/extending-templates/agents/agent-metadata.md) and [Resource persistence](../../templates/extending-templates/resources/resource-persistence.md).

## Build history

The **History** panel lists the workspace's builds.
Select a build to open its build page, with the full build log.

After a successful build, the workspace page shows a **Build timeline**.
It breaks down how long each step took, from provisioning the infrastructure to the agent's startup scripts.
Refer to [Workspace build times](../how-workspaces-work.md#workspace-build-times).

![Workspace build timings UI](../../images/admin/templates/troubleshooting/workspace-build-timings-ui.png)
