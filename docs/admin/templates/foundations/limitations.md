---
title: Foundation limitations
---

> [!NOTE]
> Foundations are an experimental feature.
> They require the `foundations` experiment, and the API, the `coder exp foundations` commands, and the `coder_foundation` data source can change or be removed in any release without a compatibility guarantee.

This page lists the limits of foundations that template administrators plan around, and what to do about each.
For how foundations work, refer to [Foundations](./index.md).

## Output size limit

The JSON encoding of all of a foundation's outputs, including sensitive outputs, must fit in 64&nbsp;kibibytes (KiB).
A Plan fails when the outputs whose values are already known exceed the limit, and an Apply's own plan step fails the same way, before it changes anything.
Outputs that are only known after the Apply aren't counted then, so Coder checks the size again when an Apply finishes.
If the outputs are too large at that point, the Apply's infrastructure changes stay, and Terraform's state replaces the stored state, but Coder doesn't publish the new outputs.
The foundation's status changes to **Failed**, and the previous outputs stay published.

Publish identifiers and small values, such as names, addresses, and IDs, instead of large documents.

## One deployment per foundation, without input variables

Each foundation is one Terraform deployment with one state.
Coder sets no input variable values for foundation builds, so each variable needs a default.
To deploy the same Terraform to several environments, create a foundation for each environment.

## One foundation per template

A template attaches to at most one foundation.
If a template needs infrastructure that different teams own, such as a network policy and a package cache, that infrastructure shares one foundation, its permissions, and its Apply.

## Parameter forms show import-time outputs

Workspace parameter forms render from the template version's import, so parameters that read `coder_foundation` show the outputs that were current when the version was created.
They never show sensitive outputs.
Workspace starts still receive the current outputs.

## Workspace tags can't read foundation outputs

Coder rejects a template version whose `coder_workspace_tags` reference `coder_foundation`.
Workspace tags are evaluated once, when the version is imported, so tags that are computed from outputs would route provisioner jobs with outdated values.
Use static values, variables, or parameters for workspace tags.

## Imports receive the outputs from when the version was created

A template version import receives the outputs that its foundation published when the version was created.
If the template references an output that the foundation doesn't publish yet, the import fails.
Apply the foundation first, then create the template version again.

A foundation that has never been applied publishes no outputs, and the `coder_foundation` data source reports no foundation at all.

## Provisioners must support foundations

Foundation builds, and the builds of templates that are attached to a foundation, need provisioners that support provisioner API version 1.21 or later.
Run your external provisioners on the same Coder release as the control plane.
Older provisioners never pick up these jobs, including the autostop builds of attached templates, so the jobs stay queued.
`coder exp foundations attach` and the template's **Foundation** settings warn when no provisioner that matches the template's tags supports foundations.
The foundation's **Overview** tab shows **No compatible provisioner is connected** when no provisioner that matches the foundation's tags supports foundations.

## Stops and deletes use the outputs a workspace was built with

A stop or delete fails if the outputs that the workspace was built with point to infrastructure that the foundation rotated or removed.
Retry the build with the current outputs.
Refer to [Retry a failed stop or delete with current outputs](./templates.md#retry-a-failed-stop-or-delete-with-current-outputs).

## Workspaces keep the outputs they started with

A workspace receives outputs when it starts, for example in the agent's environment variables and startup scripts.
It keeps those values until it restarts, and Coder doesn't mark workspaces whose outputs are outdated.
Keep the infrastructure that old outputs point to until the workspaces that use it restart.
The foundation's **Overview** tab lists every output snapshot that workspaces still use, with the number of workspaces that use it.
When an older snapshot no longer appears, no workspace uses its outputs.

## Prebuilt workspaces

A prebuilt workspace keeps the outputs it was built with until someone claims it.
Claiming it starts a build with the current outputs.
Prebuilt workspaces count as dependent workspaces, so they block a Destroy while destroy protection is on.

If the foundation's infrastructure fails, prebuilds that use it fail too.
After enough consecutive failures, set by `CODER_WORKSPACE_PREBUILDS_FAILURE_HARD_LIMIT`, a preset stops creating prebuilds, and it stays stopped after the foundation recovers, because Coder doesn't reset the limit when outputs change.
To resume prebuilds, promote a new template version, which creates new presets.
See [Prebuilt workspaces](../extending-templates/prebuilt-workspaces.md).

## Adopt existing infrastructure

Coder can't start a new foundation from an existing Terraform state.
To bring infrastructure that you already manage into a foundation, use Terraform [`import` blocks](https://developer.hashicorp.com/terraform/language/import), which need Terraform 1.5 or later.
After the foundation's first Apply, stop managing the resources with your previous tool, or both tools change the same resources.

## Coder doesn't verify enforcement

A successful Apply means that the infrastructure provider accepted the changes.
It doesn't show that, for example, the cluster's network plugin enforces a network policy.
Test the result from a workspace.
Refer to [Test the enforcement](./network-egress.md#test-the-enforcement).

## Experimental interfaces

The foundation commands live under `coder exp foundations`, and the API lives under `/api/experimental`.
The CLI reference doesn't include experimental commands, so run `coder exp foundations --help` to list them.

## Learn more

- [Manage foundations](./manage.md)
- [Use foundations in templates](./templates.md)
- [Foundation permissions and security](./security.md)
