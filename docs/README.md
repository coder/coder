---
title: Home
markdown_url: /docs.md
description: Coder is a self-hosted platform for running AI coding agents and cloud development environments on the infrastructure you control.
icon_path: ./images/icons/home.svg
---

These docs are for the platform teams who run Coder and for the developers who work in Coder workspaces.
Start with one of the following pages, or browse every section from the navigation.

## Get started

<div class="cards">

- [Quickstart](./get-started/index.md): Run Coder on one machine and launch your first workspace in under 10&nbsp;minutes.
- [Install Coder](./install/index.md): Install the control plane in your own infrastructure, including networks with no internet access.
- [Templates](./templates/index.md): Define the infrastructure for your workspaces with Terraform, then publish and maintain it.
- [Coder Agents](./coder-agents/index.md): Delegate development work to coding agents that run in your own deployment.

</div>

## Common tasks

<div class="cards">

- [Connect to a workspace](./workspaces/workspace-access/index.md): Connect over SSH, from VS Code or a JetBrains IDE, in code-server or a web terminal, or through forwarded ports.
- [Docker in workspaces](./templates/extending-templates/docker-in-workspaces.md): Run Docker or Podman inside container-based workspaces with Sysbox, Envbox, rootless Podman, or a privileged sidecar.
- [Manage users and sign-in](./admin/users/index.md): Set up single sign-on, reset passwords, and organize users into groups and roles.
- [Configure the control plane](./admin/setup/index.md): Set the access URL, the wildcard domain for workspace apps, TLS certificates, and a reverse proxy.
- [Git authentication](./admin/external-auth.md): Connect GitHub, GitLab, Bitbucket, and other OAuth providers so workspaces can clone and push.
- [MCP server](./mcp-server.md): Give AI assistants tools and context for your deployment through the built-in Model Context Protocol (MCP) server.

</div>

![Coder platform showing templates and a running workspace](./images/hero-image.png)

## Coder Workspaces

[Coder Workspaces](./workspaces/index.md) are cloud development environments defined with Terraform, connected through a secure Wireguard tunnel, and automatically shut down when not in use.
Agents and developers share the same workspace infrastructure.

- **Defined in Terraform**:
  Templates describe the infrastructure for each workspace, from Amazon Elastic Compute Cloud (EC2) VMs and Kubernetes Pods to Docker containers.
- **Any architecture and OS**:
  Support ARM and x86-64 across Windows, Linux, and macOS from a single deployment.
- **Managed by admins**:
  Platform teams create and maintain templates that enforce approved images, resource limits, and security policies.
- **Accessed from any IDE**:
  Connect through VS Code, JetBrains, Grok Build, a web terminal, remote desktop, or SSH.
- **Automatic shutdown**:
  Idle workspaces stop automatically to reduce cloud spend, and restart in seconds when needed.

## Coder Agents

[Coder Agents](./coder-agents/index.md) is a native AI coding agent built into Coder.
The agent loop runs in the Coder control plane on your infrastructure, not in the workspace and not in a vendor's cloud.
Developers interact with agents through the web UI or the Representational State Transfer (REST) API for programmatic and continuous integration (CI)-driven workflows.

- **Self-hosted agent loop**:
  The control plane handles planning, model calls, and tool dispatch.
  Workspaces have zero AI awareness.
- **No API keys in workspaces**:
  large language model (LLM) credentials stay in the control plane.
- **Any model**:
  Anthropic, OpenAI, Google, Bedrock, or self-hosted endpoints.
  Switching is a configuration change.
- **Governance and cost controls**:
  Centralized model approval, per-user spend limits, and audit logging.
- **Open source and inspectable**:
  The full platform is available to audit and extend.

![Coder Agents chat interface with git diff sidebar](./images/agents-hero-image.png)

## IDE support

![IDE icons](./images/ide-icons.svg)

You can use:

- Any Web IDE, such as

  - [code-server](https://github.com/coder/code-server)
  - [JetBrains Projector](https://github.com/JetBrains/projector-server)
  - [Jupyter](https://jupyter.org/)
  - And others

- Your existing remote development environment:

  - [JetBrains Gateway](https://www.jetbrains.com/remote-development/gateway/)
  - [VS Code Remote](https://code.visualstudio.com/docs/remote/ssh-tutorial)
  - [Emacs](./workspaces/workspace-access/ides/emacs-tramp.md)

- A file sync such as [Mutagen](https://mutagen.io/)

## Why remote development

Provisioning consistent development environments for a large engineering team is difficult.
Each developer has preferences for operating systems, editors, and toolchains, and providing a reliable build environment across all of them is a maintenance burden.
A missed step during onboarding or an unsupported local configuration can cost hours of debugging.

Remote development solves this by moving the environment off the developer's machine and into managed infrastructure.
The developer's laptop becomes a portal into the actual compute where work happens.
If a device is lost or replaced, access is simply revoked.
No source code or credentials are stored locally.

This approach provides:

- **Speed**:
  Server-grade hardware accelerates builds, tests, and large workloads without requiring expensive local machines.
- **Consistency**:
  Infrastructure tools such as Terraform, nix, Docker, and Dev Containers produce identical environments for every developer.
- **Security**:
  Source code stays on private servers.
  Users and groups are managed through [single sign-on (SSO)](./admin/users/oidc-auth/index.md) and [role-based access control (RBAC)](./admin/users/groups-roles.md#roles).
- **Compatibility**:
  Workspaces share infrastructure configurations with staging and production, reducing configuration drift.
- **Accessibility**:
  Browser-based IDEs and remote IDE extensions let developers work from any device, including lightweight laptops, Chromebooks, and tablets.

Read more on the [Coder blog](https://coder.com/blog), the [Slack engineering blog](https://slack.engineering/development-environments-at-slack), or from [Alex Ellis at OpenFaaS](https://blog.alexellis.io/the-internet-is-my-computer/).

## Why Coder

The key difference between Coder and other platforms is that the entire system, agent loop, control plane, model routing, and workspace provisioning, runs on infrastructure you control.

For agents, this means platform teams can:

- Run the entire agent loop on their infrastructure, with no SaaS dependency for orchestration.
- Define Model Context Protocol (MCP) servers, skills, and system prompts centrally so every agent session starts with the same tools, policies, and context.
- Keep LLM credentials out of workspaces entirely.
- Tie every agent action to an authenticated user identity.
- Support air-gapped and restricted-network deployments with self-hosted models.

For workspaces, this means admins can:

- Support any architecture (ARM, x86-64) and operating system (Windows, Linux, macOS).
- Modify pod/container specs, such as adding disks, managing network policies, or setting/updating environment variables.
- Use VM or dedicated workspaces, developing with Kernel features (no container knowledge required).
- Enable persistent workspaces, which are like local machines, but faster and hosted by a cloud service.

## Pricing

Coder is free and open source under the [GNU Affero General Public License v3.0](../LICENSE).
All developer productivity features are included in the open source version.
A [Premium license](https://coder.com/pricing#compare-plans) is available for enhanced support and custom deployments.

## How Coder works

Coder workspaces are represented with Terraform, but you do not need to know Terraform to get started.
The [Coder Registry](https://registry.coder.com/templates) provides production-ready templates for AWS EC2, Azure, Google Cloud, Kubernetes, and other providers.

![Logos of infrastructure providers (Google Cloud, Azure, Kubernetes, AWS, Hetzner, Docker, OVHcloud, VMware) connected to compute environments (Intel, ARM, AMD, Linux, macOS, Windows)](./images/providers-compute.png)_Providers and compute environments_

Workspaces can include more than just compute.
Terraform can add storage buckets, secrets, sidecars, and [other resources](https://developer.hashicorp.com/terraform/tutorials).

See the [templates documentation](./templates/index.md) for details.

## What Coder is not

- Coder is not an infrastructure as code (IaC) platform.

  Terraform is the first IaC _provisioner_ in Coder, allowing Coder admins to define Terraform resources as Coder workspaces.

- Coder is not a DevOps/CI platform.

  Coder workspaces can be configured to follow best practices for cloud-service-based workloads, but Coder is not responsible for how you define or deploy the software you write.

- Coder is not an online IDE.

  Coder supports common editors, such as VS Code, vim, and JetBrains, all over HTTPS or SSH.

- Coder is not a collaboration platform.

  You can use Git with your favorite Git platform and dedicated IDE extensions for pull requests, code reviews, and pair programming.

- Coder is not a SaaS/fully-managed offering.

  Coder is a [self-hosted](<https://en.wikipedia.org/wiki/Self-hosting_(web_services)>) solution.
  You must host Coder in a private data center or on a cloud service, such as AWS, Azure, or GCP.
