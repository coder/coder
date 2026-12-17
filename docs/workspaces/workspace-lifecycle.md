---
title: How workspaces work
description: How Coder builds a workspace from a template, what each workspace status means, and what persists when a workspace stops.
icon_path: ./images/icons/circle-dot.svg
---

Workspaces are flexible, reproducible, and isolated units of compute.
Coder creates them with Terraform, manages them through the Coder control plane, and connects you to them through the Coder agent.
When you stop or delete a workspace, Terraform stops or deletes its resources again.

This page explains how workspaces move through this lifecycle.
To automate when workspaces start and stop, refer to [Workspace schedules](./workspace-management/workspace-scheduling.md).

## Workspace ephemerality

Workspaces are composed of resources which can be _ephemeral_ or _persistent_.
Persistent resources stay provisioned when the workspace is stopped, whereas ephemeral resources are destroyed and recreated on restart.
All resources are destroyed when a workspace is deleted.

The template decides which resources persist.
Files that you keep on a persistent resource, such as a home volume, survive a restart, and files elsewhere don't.
To find out which directories persist in your workspace, refer to [Use CLI tools in your workspace](./cli-tools.md).

Template administrators can learn more about resource configuration in [Resource persistence](../templates/extending-templates/resource-persistence.md).

<a id="workspace-states"></a>

## Workspace statuses

A workspace's status comes from its latest build.
A workspace has one of these statuses:

| Status      | Meaning                                                                                   |
|-------------|-------------------------------------------------------------------------------------------|
| `pending`   | The build is queued and waits for a provisioner.                                          |
| `starting`  | A start build is running.                                                                 |
| `running`   | The start build succeeded, and the workspace accepts connections once its agent connects. |
| `stopping`  | A stop build is running.                                                                  |
| `stopped`   | Ephemeral resources are destroyed, and persistent resources are idle.                     |
| `failed`    | The latest build failed.                                                                  |
| `canceling` | A build is being canceled.                                                                |
| `canceled`  | A build was canceled before it finished.                                                  |
| `deleting`  | A delete build is running.                                                                |
| `deleted`   | All resources are destroyed, and Coder keeps the workspace record and build history.      |

Agent logs of a deleted workspace are subject to the [workspace agent logs retention](../admin/setup/data-retention.md#workspace-agent-logs-behavior) setting.

Healthy and unhealthy aren't statuses.
They describe the workspace's agents: a running workspace is unhealthy when one of its agents isn't connected or reports a problem.
To find workspaces with unhealthy agents, use the `healthy:false` filter on the **Workspaces** page.

## Workspace creation

Workspaces are created from [templates](../templates/index.md) via the CLI, API, or dashboard.
To create one, refer to [Create a workspace](./workspace-management/create.md).

By default, there is no limit on the number of workspaces a user can create, regardless of the template's resource demands.
On Premium deployments, administrators can use [quotas](../admin/users/quotas.md) to limit each user's workspace spend in each organization, which prevents over provisioning and controls costs.

When you create a workspace, you send a build request to the control plane.
Coder uses [Terraform](https://www.terraform.io/) to provision the workspace that your template defines.
Generally, templates define the resources and environment of a workspace.

The resources that run the agent are described as _computational resources_, while those that don't are called _peripheral resources_.
A workspace must contain some computational resource to run the Coder agent process.

The workspace's computational resources start the agent process, which opens connections to your workspace through SSH, the terminal, and IDEs such as [JetBrains](./workspace-access/ides/jetbrains/index.md) or [VS Code](./workspace-access/ides/vscode-based/vscode.md).

Once started, the Coder agent runs your workspace startup scripts.
These can configure tools, service connections, or personalization with [dotfiles](./personalize/workspace-dotfiles.md).
For complex initialization with multiple dependent scripts, refer to [Workspace startup coordination](../templates/startup-coordination/index.md).

Once these steps complete, your workspace is in the `running` status.
You can [connect to it](./workspace-access/index.md), [stop it](./workspace-management/start-stop-restart.md) when you're away, or [delete it](./workspace-management/rename-or-delete.md) once it's no longer in use.

<a id="stopping-workspaces"></a>

## Stop workspaces

To stop a workspace, or to learn when Coder stops one for you, refer to [Stop a workspace](./workspace-management/start-stop-restart.md#stop-a-workspace).

<a id="deleting-workspaces"></a>

## Delete workspaces

To delete a workspace, refer to [Delete a workspace](./workspace-management/rename-or-delete.md#delete-a-workspace).

### Orphan resources

To delete a broken workspace without destroying its resources, refer to [Delete a workspace without its resources](./workspace-management/rename-or-delete.md#delete-a-workspace-without-its-resources).

## Broken workspace states

To fix a workspace whose build failed or whose agent is unhealthy, refer to [Troubleshoot workspaces](./troubleshooting.md).

## Workspace build times

After a successful build, the workspace page shows a **Build timeline**, a timing breakdown of the workspace startup process.
The breakdown covers the time taken to provision the workspace's compute and the agent startup steps.
These include any [`coder_script`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/script)s, such as [dotfiles](./personalize/workspace-dotfiles.md), and [`coder_app`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) startups.

![Workspace build timings UI](../images/admin/templates/troubleshooting/workspace-build-timings-ui.png)

If your workspace takes a long time to start, share the timeline with your template administrator.
To learn how administrators shorten build times, refer to [Speed up your workspaces](../templates/managing-templates/speed-up-templates.md).

## Learn more

- [Create a workspace](./workspace-management/create.md)
- [Connect to a workspace](./workspace-access/index.md)
- [Workspace schedules](./workspace-management/workspace-scheduling.md)
