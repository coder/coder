---
title: Extend templates
description: Extend your Coder templates with agents, parameters, apps, resources, credentials, containers, and more.
---

Most features that you add to a template are resources and data sources of the [Coder Terraform provider](https://registry.terraform.io/providers/coder/coder/latest/docs).
The provider docs list every attribute, with examples.
To learn how the provider's resources fit together, refer to [How templates work](../how-templates-work.md).
For complete templates to start from, refer to [Starter templates](../starter-templates.md).

<div class="cards">

- [Agents and startup](./agents/index.md): Configure the workspace agent, its environment, its startup and shutdown scripts, and what it reports to the dashboard.
- [Parameters](./parameters/index.md): Let users choose options, such as a region or a machine size, when they create a workspace.
- [Terraform template-wide variables](./variables.md): Set values that apply to every workspace that a template creates.
- [Apps and ports](./apps/index.md): Add IDEs and web apps to the workspace page, and set how widely users can share ports.
- [Resources](./resources/index.md): Control how resources appear in the dashboard and which ones persist across restarts.
- [Authentication and secrets](./auth/index.md): Give the template the credentials it needs to create infrastructure and to reach other services.
- [Containers](./containers/index.md): Run Docker and dev containers inside your workspaces.
- [Workspace tags](./workspace-tags.md): Route workspace builds to provisioners with matching tags.
- [Reuse template code](./modules.md): Share Terraform code across templates with Coder Registry modules and your own modules.
- [Prebuilt workspaces](./prebuilt-workspaces.md): Keep workspaces ready to claim so users don't wait for a full build.

</div>

## Workspace agents

For users to connect to a workspace, the template must include a [`coder_agent`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent).
The agent handles [workspace connections](../../workspaces/access/index.md) over SSH, port forwarding, and IDEs.
The agent can also display real-time [workspace metadata](./agents/agent-metadata.md) like resource usage.

```tf
resource "coder_agent" "dev" {
  os   = "linux"
  arch = "amd64"
  dir  = "/workspace"
  display_apps {
    vscode = true
  }
}
```

You can also use [resource metadata](./resources/resource-metadata.md) to display static resource information from your template.

Templates must include some computational resource to start the agent.
All processes in the workspace start from the agent.
It also provides the information that the dashboard shows on the workspace page.

![A healthy workspace agent](../../images/templates/healthy-workspace-agent.png)

You can use multiple agents in a single template or even a single resource.
Each agent can have its own apps, startup script, and metadata.
Use this to associate multiple containers or virtual machines (VMs) with a workspace.

To configure the agent's environment and scripts, refer to [Agents and startup](./agents/index.md).
To add app buttons, such as IDEs, refer to [Apps and ports](./apps/index.md).
To choose which resources survive when a workspace stops, refer to [Resource persistence](./resources/resource-persistence.md).
