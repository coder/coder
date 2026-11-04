---
title: Foundations
---

> [!NOTE]
> Foundations are an experimental feature.
> They require the `foundations` experiment, and the API, the `coder exp foundations` commands, and the `coder_foundation` data source can change or be removed in any release without a compatibility guarantee.

This page is for template administrators who manage infrastructure that many workspaces share, such as Kubernetes namespaces, network policies, package caches, and databases.
It explains what a foundation is, when to use one, and how foundations interact with templates and workspaces.
To create your first foundation, follow [Get started with foundations](./get-started.md).

## What a foundation is

A foundation is a Terraform deployment of shared infrastructure that belongs to an organization.
Coder stores the foundation's Terraform files and its Terraform state, and runs its builds on provisioners, the same way it runs workspace builds.

- **Versions**: each time you save the foundation's Terraform files, Coder creates an immutable version.
- **Builds**: a Plan previews what a version changes, an Apply makes the changes, and a Destroy deletes the foundation's infrastructure.
- **Outputs**: each successful Apply publishes the root module outputs of the foundation.

Templates attach to a foundation and read its outputs with the `coder_foundation` Terraform data source.
A foundation can serve many templates, and each template attaches to at most one foundation.

## When to use a foundation

Put a resource in a template when each workspace owns its own copy of it.
Put a resource in a foundation when many workspaces share it, so that no single workspace's lifecycle creates or deletes it.

| Resource                                    | Where it belongs |
|---------------------------------------------|------------------|
| Workspace pod, virtual machine, or volume   | Template         |
| Namespace that holds workspaces             | Foundation       |
| Network policy that limits workspace egress | Foundation       |
| Package cache or registry mirror            | Foundation       |
| Shared database and its credentials         | Foundation       |

A foundation replaces two common workarounds:

- Shared resources inside a template, where deleting one workspace can delete a resource that other workspaces use.
- Terraform that runs outside Coder, where each changed value needs a new template version before workspaces receive it.

The most common use is a network egress policy that people and AI agents inside a workspace can't bypass.
Refer to [Control workspace network egress](./network-egress.md).

## How foundations work with templates and workspaces

A foundation and its templates change independently.
Coder never runs a template's Terraform when its foundation changes, and a foundation's builds never start, stop, or rebuild workspaces.

- **Attach a template**: attaching, switching, or detaching a template runs no Terraform.
  New workspace builds of the template receive the foundation's outputs right away.
- **Cover a template**: the foundation's own Terraform reads the IDs of its attached templates, for example to select their workspace pods in a network policy.
  It reads the templates that are attached when a build is created, so a newly attached template is *pending Apply* until the foundation's next Apply covers it.
- **Apply changes**: a successful Apply publishes new outputs.
  A failed Apply keeps the previous outputs, so workspaces keep starting.
  Infrastructure changes, such as a new network policy, reach running workspaces as soon as the infrastructure applies them.
- **Start a workspace**: the build pins the outputs that are current when the build is created.
  A running workspace keeps those values until it restarts.
- **Stop or delete a workspace**: the build uses the outputs that the workspace's current resources were built with, not the current outputs.
  Cleanup keeps working after the foundation's outputs change.

Each kind of build receives the following outputs:

| Build                           | Outputs the build receives                                 |
|---------------------------------|------------------------------------------------------------|
| Workspace start                 | The current outputs of the template's foundation           |
| Workspace stop or delete        | The outputs that the workspace's resources were built with |
| Template version import         | The outputs that were current when the version was created |
| Foundation Plan, Apply, Destroy | No outputs, only the IDs of the attached templates         |

A foundation runs one Apply or Destroy at a time.
Plans can run at any time.

## Enable foundations

Foundations are off by default.
Add `foundations` to the experiments of your Coder deployment, then restart the control plane:

```sh
CODER_EXPERIMENTS=foundations
```

Name the experiment explicitly.
The `*` value of `CODER_EXPERIMENTS` doesn't turn on foundations.

After the restart, users who can read foundations see **Foundations** in the dashboard navigation, and the [`coder exp foundations`](./get-started.md#create-the-foundation) commands work.

If you turn the experiment off again, Coder hides the foundation pages and rejects the management API.
Templates stay attached, and their workspace builds keep receiving foundation outputs, so workspaces can still stop and be deleted.

Foundations have the following requirements:

- Templates and foundations that read the `coder_foundation` data source need [terraform-provider-coder](https://registry.terraform.io/providers/coder/coder/latest) v2.21.0 or later.
- External provisioners must run a Coder release that supports foundations, such as the control plane's release.
  Older provisioners can't run foundation builds or the builds of templates that are attached to a foundation.

## Learn more

- [Get started with foundations](./get-started.md)
- [Use foundations in templates](./templates.md)
- [Manage foundations](./manage.md)
- [Control workspace network egress](./network-egress.md)
- [Foundation permissions and security](./security.md)
- [Foundation limitations](./limitations.md)
