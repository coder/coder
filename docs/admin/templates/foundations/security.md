---
title: Foundation permissions and security
---

> [!NOTE]
> Foundations are an experimental feature.
> They require the `foundations` experiment, and the API, the `coder exp foundations` commands, and the `coder_foundation` data source can change or be removed in any release without a compatibility guarantee.

This page is for Coder administrators and security reviewers who decide who can change shared infrastructure through foundations.
It lists the permissions that foundations use, the trust boundaries between them, and how Coder handles sensitive outputs.

## Permissions

Foundations use the organization-scoped `foundation` resource in role-based access control (RBAC).
It has the following actions:

| Action              | Allows                                                                                                             |
|---------------------|--------------------------------------------------------------------------------------------------------------------|
| `foundation:read`   | Viewing foundations, their versions, files, builds, logs, and non-sensitive outputs                                |
| `foundation:create` | Creating a foundation                                                                                              |
| `foundation:update` | Editing a foundation's settings, saving versions, and running Plans                                                |
| `foundation:apply`  | Running Apply and Destroy, downloading and replacing Terraform state, reconciling, and changing destroy protection |
| `foundation:delete` | Deleting a foundation                                                                                              |
| `foundation:use`    | Attaching a template to the foundation, and importing template versions with its outputs                           |

Each operation needs the following permissions:

| Operation                                                               | Required permissions                                                                                                 |
|-------------------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------|
| View a foundation                                                       | `foundation:read`                                                                                                    |
| Create a foundation                                                     | `foundation:create`, plus `foundation:update` to include files and `foundation:apply` to turn off destroy protection |
| Edit settings, save a version, or run or cancel a Plan                  | `foundation:update`                                                                                                  |
| Apply, Destroy, download state, reconcile, or change destroy protection | `foundation:apply`                                                                                                   |
| Delete a foundation                                                     | `foundation:delete`, plus `foundation:apply` if it still has infrastructure                                          |
| Attach a template                                                       | `template:update` and `foundation:use`                                                                               |
| Switch a template to another foundation                                 | `template:update`, and `foundation:use` on both foundations                                                          |
| Detach a template                                                       | `template:update` and `foundation:use` on the current foundation                                                     |
| Import a template version with another foundation's outputs             | `foundation:use`                                                                                                     |
| Retry a workspace stop or delete with current outputs                   | `template:update`                                                                                                    |

The Owner, Organization Admin, Template Admin, and Organization Template Admin roles have every foundation action, because they already control provisioner credentials through templates.
Members and auditors have none.
To let someone edit and plan a foundation without applying it, grant `foundation:update` without `foundation:apply` in a [custom role](../../users/groups-roles.md#custom-roles).

Users see **Foundations** in the dashboard navigation when they can read foundations in at least one organization.

## Trust boundaries

### Plans run code with the foundation's credentials

A Plan runs the providers and data sources in the foundation's Terraform on the foundation's provisioners, with their credentials, the same way a template import runs a template's Terraform.
Anyone with `foundation:update` can save a version that, for example, reads secrets through a data source during the Plan.
`foundation:update` guards against accidental changes to infrastructure, not against a malicious editor.
Grant it only to people you would trust with `foundation:apply`.

### The use action grants access to sensitive outputs

A template receives every output of its foundation, including sensitive outputs, and the template's Terraform can copy any of them somewhere readable.
For example, it can pass a value to `nonsensitive()`, or to a command in a `local-exec` provisioner.
Every provider plugin in a template's build can also read the outputs.
Grant `foundation:use` only to people who are allowed to read the foundation's sensitive outputs, and treat each attachment as a decision to share them with the template's authors.

### Credentials in workspaces

If a template passes its owner's session token into the workspace, for example from `data.coder_workspace_owner.me.session_token`, anything in the workspace acts with the owner's permissions.
In a workspace of a template administrator, an AI agent could detach a template or apply a foundation through the Coder API.
Do not pass session tokens into workspaces whose owners hold foundation or template administration permissions.

The audit log records foundation and template changes, so you can trace them.

## Sensitive outputs

A foundation output is sensitive when its Terraform `output` block sets `sensitive = true`.
Coder protects sensitive outputs in the following ways:

- The dashboard and the CLI show `********` instead of the value, and the API never returns it.
- Plan summaries contain the names and actions of outputs, never their values.
- Provisioners remove sensitive values, and the values that Terraform derives from them, from the plans that they send to the control plane.
  Parameter forms never show sensitive outputs.
- When you configure [database encryption](../../security/database-encryption.md), Coder encrypts sensitive outputs in the database.

Sensitive values are still readable in the following places:

- **Inside the workspace**: the workspace receives the values that its template passes to it.
- **Workspace agent environment variables**: Coder returns the values in `coder_agent.env` and `coder_env` in clear text to every user who can read the workspace.
- **Workspace Terraform state**: the state of a workspace build contains every value that its resources hold.
  Users who can update the template can download it.
- **Foundation Terraform state**: the state contains every output and resource attribute of the foundation.
  Downloading it requires `foundation:apply`, and database encryption doesn't cover it.

To keep a credential out of workspace builds, have the foundation store it where workspaces can mount it, and output only its name.
Refer to [Pass a reference instead of the value](./templates.md#pass-a-reference-instead-of-the-value).

If you run `coder server dbcrypt delete`, Coder deletes the encrypted values of sensitive outputs, and later builds that use those outputs receive every sensitive output as null.
If the database encryption key that protects a foundation's outputs is no longer configured, builds receive null values in the same way, and the build log says so.

## Audit logs

The [audit log](../../security/audit-logs.md) records the following foundation events:

- Creating, editing, and deleting a foundation, saving a version, and reconciling, as `foundation` events.
- Starting a Plan, Apply, or Destroy, including the Destroy that deleting a foundation starts, as `foundation_build` events.
- Attaching, switching, and detaching a template, as changes to the template's `foundation_id`.

Canceling a build isn't recorded.
Retrying a stop or delete with current outputs appears as a workspace build, and `coderd`, the process that runs the control plane, logs that the build used current outputs.

## Learn more

- [Control workspace network egress](./network-egress.md)
- [Manage foundations](./manage.md)
- [Groups and roles](../../users/groups-roles.md)
