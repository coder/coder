---
title: How workspaces work
description: A guide to the workspace lifecycle, from creation and status through stopping and deletion.
icon_path: ./images/icons/circle-dot.svg
---

Workspaces are flexible, reproducible, and isolated units of compute.
Workspaces are created via Terraform, managed through the Coder control plane, accessed through the Coder agent, then stopped and deleted again by Terraform.

This page covers how workspaces move through this lifecycle.
To learn about automating workspace schedules for cost control, read the [workspace scheduling docs](./workspace-management/workspace-scheduling.md).

## Workspace ephemerality

Workspaces are composed of resources which can be _ephemeral_ or _persistent_.
Persistent resources stay provisioned when the workspace is stopped, where as ephemeral resources are destroyed and recreated on restart.
All resources are destroyed when a workspace is deleted.

Template administrators can learn more about resource configuration in the [extending templates docs](../templates/extending-templates/resource-persistence.md).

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

By default, there is no limit on the number of workspaces a user can create, regardless of the template's resource demands.
On Premium deployments, administrators can use [quotas](../admin/users/quotas.md) to limit each user's workspace spend in each organization, which prevents over provisioning and controls costs.

When a user creates a workspace, they're sending a build request to the control plane.
Coder takes this and uses [Terraform](https://www.terraform.io/) to provision a workspace defined by your [template](../templates/index.md).
Generally, templates define the resources and environment of a workspace.

The resources that run the agent are described as _computational resources_, while those that don't are called _peripheral resources_.
A workspace must contain some computational resource to run the Coder agent process.

The provisioned workspace's computational resources start the agent process, which opens connections to your workspace via SSH, the terminal, and IDEs such as [JetBrains](./workspace-access/ides/jetbrains/index.md) or [VSCode](./workspace-access/ides/vscode-based/vscode.md).

Once started, the Coder agent is responsible for running your workspace startup scripts.
These can configure tools, service connections, or personalization with [dotfiles](./personalize/workspace-dotfiles.md).
For complex initialization with multiple dependent scripts, see [Workspace Startup Coordination](../templates/startup-coordination/index.md).

Once these steps have completed, your workspace will now be in the `Running` state.
You can access it via any of the [supported methods](./index.md), stop it when you're away, or delete it once it's no longer in use.

<a id="stopping-workspaces"></a>

## Stop workspaces

Workspaces can be stopped manually by users and admins in the dashboard, CLI, or API.
Workspaces can be automatically stopped due to template updates or inactivity by [scheduling configuration](./workspace-management/workspace-scheduling.md).

Once stopped, a workspace can resume running by starting it manually, or via user connection if automatic start is enabled.

<a id="deleting-workspaces"></a>

## Delete workspaces

Similarly to stopping, workspaces can be deleted manually or automatically by Coder through workspace dormancy.

A delete workspace build runs `terraform destroy`, destroying both persistent and ephemeral resources.
This action can not be reverted.

When enabled on Premium deployments, workspaces will become dormant after a specified duration of inactivity.
Then, if left dormant, the workspaces will be queued for deletion.
Learn about configuring workspace dormancy in the template scheduling docs.

### Orphan resources

Typically, when a workspace is deleted, all of the workspace's resources are deleted along with it.
Rarely, you might want to delete a workspace without deleting its resources, for example, a workspace in a broken state.
Users with the Template Admin role have the option to do so both in the UI, and also in the CLI by running the delete command with the `--orphan` flag.
This option should be considered cautiously as orphaning might lead to unaccounted cloud resources.

## Broken workspace states

During a workspace start or stop build, one of two errors can lead to a broken state.
If the call to `terraform apply` fails to correctly provision resources, a workspace build has **failed**.
If the computational resources fail to connect the agent, the workspace's agent becomes **unhealthy**.

A failed workspace is most often caused by misalignment from the definition in your template's Terraform file and the target resources on your infrastructure.
Unhealthy workspaces are usually caused by a misconfiguration in the agent or workspace startup scripts.

## Workspace build times

After a successful build, the dashboard shows a timing breakdown of the workspace startup process.
The breakdown covers the time taken to provision the workspace's compute and the agent startup steps.
These include any [`coder_script`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/script)s such as [dotfiles](./personalize/workspace-dotfiles.md) or [`coder_app`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) startups.

![Workspace build timings UI](../images/admin/templates/troubleshooting/workspace-build-timings-ui.png)

### Next steps

- [Connecting to your workspace](./index.md)
- [Creating templates](../templates/index.md)
- [Workspace scheduling](./workspace-management/workspace-scheduling.md)
