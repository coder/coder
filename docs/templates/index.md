---
title: Templates
description: Learn how to author, publish, and maintain the Coder templates that define your workspaces.
icon_path: ./images/icons/picture.svg
---

A template defines the infrastructure that workspaces run on, written in [Terraform](https://developer.hashicorp.com/terraform/intro).
When a developer creates a workspace, a Coder provisioner runs the template to create the workspace's compute, storage, and apps.
Every workspace built from the same template starts with the same tools and resources.
To learn how Coder runs a template, refer to [How templates work](./how-templates-work.md).

Using a workspace or running a deployment?
Refer to [Workspaces](../workspaces/index.md) or [Administration](../admin/index.md).

## Create a template

- [Create a template](./creating-templates.md) with the template builder, which composes a working template from a base template and Coder Registry modules without writing Terraform.
- Start from a [starter template](./starter-templates.md) for your platform, such as Docker, Kubernetes, or AWS.
- [Write a template from scratch](./template-from-scratch.md) to learn the Coder-specific concepts behind every template.

Start with one general-purpose template for basic tasks.
As your deployment grows, add templates for the needs of different teams.
If you're new to Terraform, refer to [HashiCorp's tutorials](https://developer.hashicorp.com/terraform/tutorials).

<a id="extending-templates"></a>

## Extend a template

<div class="cards">

- [Agents and startup](./extending-templates/agents/index.md): Add startup scripts, environment variables, and live agent metadata.
- [Parameters](./extending-templates/parameters/index.md): Let users choose options when they create a workspace.
- [Apps and ports](./extending-templates/apps/index.md): Add IDEs, web apps, and port sharing.
- [Resources](./extending-templates/resources/index.md): Show resource details and icons in the dashboard, and keep home disks.
- [Authentication and secrets](./extending-templates/auth/index.md): Give workspaces cloud credentials, Git provider tokens, and secrets.
- [Containers](./extending-templates/containers/index.md): Run Docker and dev containers in workspaces.
- [Reuse template code](./extending-templates/modules.md): Share Terraform code and use Coder Registry modules.
- [Prebuilt workspaces](./extending-templates/prebuilt-workspaces.md): Have workspaces ready before users ask for them.
- [Workspace tags](./extending-templates/workspace-tags.md): Run builds on specific provisioners.
- [Image management](./managing-templates/image-management.md): Build and maintain your own workspace images.
- [Nix(OS)](../admin/integrations/nix.md): Define environments with Nix flakes.

</div>

For every option, refer to [Extend templates](./extending-templates/index.md).

## Manage and roll out templates

<div class="cards">

- [Template settings](./managing-templates/settings.md): Find every template setting, its CLI flag, and whether changing it affects existing workspaces.
- [Template versions](./managing-templates/versions.md): Promote, archive, and deprecate versions, and delete templates.
- [Manage templates as code](./managing-templates/change-management.md): Keep templates in source control, and test and publish them from continuous integration and continuous delivery (CI/CD) pipelines.
- [Permissions](./managing-templates/template-permissions.md): Control who can use and change a template.
- [Workspace scheduling](./managing-templates/schedule.md): Set autostart, autostop, and dormancy rules for the template's workspaces.
- [Roll out security updates](./managing-templates/roll-out-security-updates.md): Get a fix into every workspace.
- [External workspaces](./managing-templates/external-workspaces.md): Connect infrastructure that Coder doesn't provision to Coder workspaces.

</div>

## Templates for AI agents

To prepare templates for Coder Agents, coding agents that run in the workspace, and Agent Relay, refer to [Templates for AI agents](./ai-agents.md).

## Something's wrong?

[Troubleshoot templates](./troubleshooting.md) covers the common problems:

- The workspace agent doesn't connect.
- The startup script fails or doesn't finish.
- Workspaces are slow to start.
- A template build fails or waits for a provisioner.

## Who does what

| Role                     | Does                                                                                          | Docs                                                                   |
|--------------------------|-----------------------------------------------------------------------------------------------|------------------------------------------------------------------------|
| Template administrator   | Writes, tests, and publishes templates                                                        | This section                                                           |
| Deployment administrator | Installs Coder and configures provisioners, external authentication providers, and networking | [Install](../install/index.md) and [Administration](../admin/index.md) |
| Developer                | Creates workspaces from templates and connects to them                                        | [Workspaces](../workspaces/index.md)                                   |
