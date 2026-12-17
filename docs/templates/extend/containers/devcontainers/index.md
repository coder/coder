---
title: Dev Containers
description: Configure your templates to run dev containers with the Dev Containers integration.
---

Dev containers allow developers to define their development environment as code using the [Dev Container specification](https://containers.dev/).
Configuration lives in a `devcontainer.json` file alongside source code, enabling consistent, reproducible environments.

By adopting dev containers, organizations can:

- **Standardize environments**:
  Eliminate "works on my machine" issues while still allowing developers to customize their tools within approved boundaries.
- **Scale efficiently**:
  Let developers maintain their own environment definitions, reducing the burden on platform teams.
- **Improve security**:
  Use hardened base images and controlled package registries to enforce security policies while enabling developer self-service.

To run dev containers in workspaces, configure your template for the Dev Containers Integration.

> [!TIP]
> Nix flakes are an alternate way to handle dependency management.
> With Nix flakes, developers and template administrators define environments and manage dependencies at a much deeper level, without requiring a container runtime.
>
> To learn how to use them in Coder with or without NixOS, visit the [Nix(OS)](../../../../admin/integrations/nix.md) page.

## Dev Containers Integration

The Dev Containers Integration uses the standard `@devcontainers/cli` and Docker to run containers inside your workspace.
It needs Docker in the workspace, either Docker-in-Docker or a mounted socket.
With it, developers can:

- Manage dev containers in the Coder dashboard, including discovery, status, and rebuilds.
- Run multiple dev containers in one workspace.

[Configure Dev Containers Integration](./integration.md)

For user documentation, refer to the [Dev Containers user guide](../../../../workspaces/devcontainers/index.md).

## Envbuilder

> [!WARNING]
> Envbuilder is in **maintenance mode** with no new features planned.
> Use the [Dev Containers Integration](./integration.md) for new templates.

Envbuilder builds the workspace image itself from a `devcontainer.json`, rather than running containers inside the workspace.
If your templates already use it, refer to [Envbuilder](./envbuilder/index.md).
