---
title: Manage foundations
---

> [!NOTE]
> Foundations are an experimental feature.
> They require the `foundations` experiment, and the API, the `coder exp foundations` commands, and the `coder_foundation` data source can change or be removed in any release without a compatibility guarantee.

This guide is for template administrators who operate foundations after they create them.
It covers changing and rolling back a foundation, reviewing its builds, destroying and deleting it, and recovering from an interrupted build.
For the first Plan and Apply, refer to [Get started with foundations](./get-started.md).

## Change a foundation's files

Saving a foundation's files creates an immutable version.
It changes no infrastructure until you plan and apply the version.

<div class="tabs">

### Dashboard

1. Open the foundation's **Files** tab.
1. Edit the files.
1. Select **Save**.
1. In **Message (optional)**, describe the change, then select **Save**.

### CLI

1. Push the directory that holds the foundation's files:

   ```sh
   coder exp foundations push <foundation> --directory . --message "Allow the new package mirror"
   ```

</div>

Coder manages each foundation's Terraform state, so it rejects a version whose files include any of the following:

- A `.terraform` directory.
- A Terraform state file, such as `terraform.tfstate`, at the root of the files.
- A `backend` or `cloud` block in the root module.

Coder sets no input variable values for foundation builds.
Give each variable in a foundation's Terraform a default value.

## Edit a foundation's settings

A foundation's settings are its name, display name, description, icon, provisioner tags, and destroy protection.
Changing them runs no Terraform.

<div class="tabs">

### Dashboard

1. Open the foundation's **Settings** tab.
1. Change the settings.
1. Select **Save**.

### CLI

1. Run `coder exp foundations edit` with the settings to change:

   ```sh
   coder exp foundations edit <foundation> --display-name "Shared services" --provisioner-tag pool=foundations
   ```

</div>

Provisioner tags choose which provisioners run the foundation's builds.
Refer to [Run a dedicated provisioner pool](./network-egress.md#run-a-dedicated-provisioner-pool).
Changing destroy protection needs permission to apply the foundation.

## Plan and apply a version

A Plan previews what an Apply of a version would change, without changing anything.
An Apply makes the changes and publishes the foundation's outputs.

<div class="tabs">

### Dashboard

1. Start a Plan in one of these places:
   - **Plan** in the foundation's header, for the latest version.
   - **Plan this version** on the **Files** tab or in a version's menu on the **Versions** tab.
1. Review the **Plan** section of the build page.

   It lists each resource change and each output change, without output values.

1. Select **Apply this Plan**.
1. In the dialog, select **Apply**.

### CLI

1. Run a Plan, optionally of a specific version:

   ```sh
   coder exp foundations plan <foundation> --version <version>
   ```

1. Apply the Plan you reviewed, using the build number from the Plan's output:

   ```sh
   coder exp foundations apply <foundation> --plan <build-number>
   ```

1. Confirm the Apply when the CLI prompts you.

</div>

**Apply** in the foundation's header, and `coder exp foundations apply` without `--plan`, use the latest Plan of the version that still matches the foundation.
If no such Plan exists, the Apply dialog shows **Changes are unknown**, and offers **Run Plan first**.

Before you confirm, the Apply dialog and the CLI show the following:

- The dependent workspaces of each template, by status.
- Templates that lose coverage because they were detached after the last Apply.
- Template versions in use that read outputs that the Apply changes or removes, or whose type or sensitivity it changes.
  Coder can't trace outputs that a template reads through modules, so it lists those templates separately.

The Plan's output changes mark outputs that are removed, change type, or change sensitivity, because template versions that read them can fail to build.

### The Apply guard

An Apply makes the changes of the Plan you reviewed, or nothing.
A reviewed Plan is valid while all of the following are still true:

- The Apply uses the same version as the Plan.
- No Apply or Destroy changed the foundation's state after the Plan ran.
- No template was attached or detached after the Plan ran.

Otherwise, Coder rejects the Apply and asks you to run a new Plan.

When the Apply runs, Terraform plans again.
If Terraform now plans different resource actions or output changes than the reviewed Plan, the Apply stops before it changes anything.
A data source that returns new data, or drift in the infrastructure, can cause this.

An Apply without a reviewed Plan stops before it changes anything if it would delete or replace resources while workspaces depend on the foundation.
To allow deletes and replacements, select **Allow deletes and replacements** in the Apply dialog, or pass `--allow-destructive` to `coder exp foundations apply`.

### Output changes

Templates read outputs by name, so change outputs carefully:

- Add a new output name instead of changing the type or sensitivity of an existing output.
  A template version that reads a removed or changed output can fail to build.
- Treat outputs that identify infrastructure, such as a namespace name or a cluster endpoint, as fixed.
  When such an output changes, a workspace whose resources read it replaces those resources on its next start.
  For example, when a namespace output changes, each workspace's persistent volume claim is deleted and created again in the new namespace.
- Test changes that affect every workspace on a second foundation, attached to a test template, before you apply them to the foundation that production templates use.

An Apply reaches every attached template at once.

## Roll back to an earlier version

A rollback applies an earlier version's files to the current infrastructure.
It doesn't restore earlier Terraform state.
Resources that a later Apply deleted, and their data, don't come back, and Terraform generates new values for resources such as `random_password` that it creates again.

<div class="tabs">

### Dashboard

1. Open the foundation's **Versions** tab.
1. Open the menu of the version.
1. Select **Restore as a new version**.

   Coder copies the version's files into a new version and opens the Apply dialog for it.

1. Select **Run Plan first**.
1. Review the Plan on its build page.
1. Select **Apply this Plan**.
1. In the dialog, select **Apply**.

### CLI

1. Plan the earlier version:

   ```sh
   coder exp foundations plan <foundation> --version <earlier-version>
   ```

1. Apply the Plan:

   ```sh
   coder exp foundations apply <foundation> --plan <build-number>
   ```

   The CLI applies the earlier version itself, without copying it into a new version.

</div>

## Review builds and logs

The **Builds** tab lists each Plan, Apply, and Destroy of the foundation.
Select a build to open its logs and, for a Plan, its changes.
To list builds in the CLI, run `coder exp foundations builds <foundation>`.

The **State** column shows what an Apply or Destroy did to the foundation's stored Terraform state:

| State in the dashboard | `DISPOSITION` in the CLI | Meaning                                                                                                                                                                          |
|------------------------|--------------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| **Saved**              | `checkpoint`             | Terraform exited normally, even if the build failed, and its state replaced the stored state.                                                                                    |
| **Unchanged**          | `unchanged`              | Terraform never started applying, so the stored state was kept.                                                                                                                  |
| **Unknown**            | `unknown`                | The build was interrupted before Coder received Terraform's final state. Refer to [Recover from an interrupted Apply or Destroy](#recover-from-an-interrupted-apply-or-destroy). |

Plans never change the stored state.

The `coderd_foundation_builds_total` [Prometheus metric](../../integrations/prometheus.md) counts finished foundation builds by action and result.

If an Apply fails, the foundation's status changes to **Failed**, and the outputs of the last successful Apply stay published, so workspaces keep starting with them.
Fix the files, then plan and apply again.

To stop a build, select **Cancel build** on its build page.
A queued Apply or Destroy stops without changing anything.
A running Apply or Destroy stops gracefully.
If Terraform already started to change the infrastructure, its state replaces the stored state.

## Destroy a foundation

A Destroy deletes every resource in the foundation's Terraform state and clears its outputs.
It uses the version that produced the current state, because that version holds the provider configuration.

While a Destroy is queued or running, Coder rejects workspace starts of attached templates and rejects new template attachments.
Workspace stops and deletes keep running.

<div class="tabs">

### Dashboard

1. Select **Destroy** in the foundation's header.
1. Review the dependent workspaces in the dialog.
1. Enter the foundation's name.
1. Select **Destroy**.

### CLI

1. Destroy the foundation:

   ```sh
   coder exp foundations destroy <foundation>
   ```

1. Review the dependent workspaces that the CLI prints.
1. Confirm the Destroy when the CLI prompts you.

</div>

### Destroy protection

Destroy protection is on by default.
While it's on, Coder rejects a Destroy, including the Destroy that deleting the foundation starts, while any workspace depends on the foundation.
Coder checks when you start the Destroy, and again when a provisioner picks it up.

A workspace depends on a foundation when the workspace isn't deleted and either of the following is true:

- Its template is attached to the foundation.
- Its current resources were built with the foundation's outputs, for example because its template switched or detached after the workspace started.

Stopped workspaces and prebuilt workspaces count.
To clear the dependents, delete the workspaces, or detach their templates and restart the workspaces so that their resources no longer use the foundation's outputs.

To turn off destroy protection, turn off **Prevent Destroy while workspaces depend on it** on the foundation's **Settings** tab, or run the following command:

```sh
coder exp foundations edit <foundation> --prevent-destroy-with-workspaces=false
```

Destroy protection doesn't stop an Apply from deleting resources.
It also doesn't replace protection in your Terraform, such as `prevent_destroy`.

## Delete a foundation

Deleting a foundation detaches its templates.

- If the foundation has no infrastructure, because it has never been applied or was destroyed, Coder deletes it right away.
- Otherwise, Coder starts a Destroy and deletes the foundation when the Destroy succeeds.
  If the Destroy fails, the foundation stays.

Destroy protection applies in both cases.
While it's on, Coder refuses to delete a foundation that has dependent workspaces, even one without infrastructure, because deleting it detaches templates from under those workspaces.

<div class="tabs">

### Dashboard

1. Open the foundation's **Settings** tab.
1. Select **Delete foundation**.
1. Enter the foundation's name.
1. Select **Delete**.

### CLI

1. Delete the foundation:

   ```sh
   coder exp foundations delete <foundation>
   ```

1. Confirm the deletion when the CLI prompts you.

</div>

## Recover from an interrupted Apply or Destroy

Each build outcome leaves the foundation in a known state:

| Outcome                                                 | Stored state                  | Published outputs  | Status                   |
|---------------------------------------------------------|-------------------------------|--------------------|--------------------------|
| A Plan fails                                            | Unchanged                     | Unchanged          | Unchanged                |
| An Apply stops before applying                          | Unchanged                     | Unchanged          | Unchanged                |
| An Apply or Destroy fails, and Terraform exits normally | Replaced by Terraform's state | Previous ones kept | **Failed**               |
| An Apply or Destroy is interrupted                      | Last known state kept         | Previous ones kept | **Needs reconciliation** |
| A Destroy succeeds                                      | Empty                         | Cleared            | **Destroyed**            |

An Apply or Destroy is interrupted when Coder doesn't receive Terraform's final state, for example because the provisioner stopped responding.
Coder can't tell what Terraform changed, so it blocks Apply, Destroy, and deletion of the foundation until you reconcile it.
Plans and workspace builds keep running.

> [!WARNING]
> Terraform state holds every resource attribute and output in clear text, including passwords and keys.
> Store downloaded state files securely, and delete them when you're done.

Reconcile the foundation with the CLI:

1. Inspect the infrastructure with your infrastructure provider's tools.
1. Download the last known state:

   ```sh
   coder exp foundations state pull <foundation> state.json
   ```

   ```txt
   Wrote the state of build #5 to state.json. It contains the foundation's secrets in clear text.
   ```

   To download the state that the interrupted build returned, if any, add `--build <build-number>`.

1. Reconcile the foundation in one of the following ways:
   - To keep the last known state, run `coder exp foundations reconcile <foundation>`.
   - To replace the state with a state file that matches the infrastructure, run `coder exp foundations reconcile <foundation> --state <file>`.

   A replacement state must continue the lineage of the foundation's state.

1. Run a Plan to compare the infrastructure with the stored state.
1. Apply the Plan.

After you reconcile, the foundation's status is **Failed** until the next successful Apply.

## Learn more

- [Use foundations in templates](./templates.md)
- [Foundation permissions and security](./security.md)
- [Foundation limitations](./limitations.md)
