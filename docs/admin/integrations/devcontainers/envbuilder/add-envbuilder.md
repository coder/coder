---
title: Add an Envbuilder template
description: Add an Envbuilder-compatible template so users can build dev containers from a repository.
---

> [!WARNING]
> Envbuilder is in **maintenance mode** with no new features planned.
>
> The recommended way to use dev containers in Coder is the built-in [Dev Containers Integration](../integration.md).
> To find the best approach for your deployment, ask in the [Coder Discord server](https://discord.gg/coder).

A Coder administrator adds an Envbuilder-compatible template to Coder.
This allows the template to prompt the developer for their dev container repository's URL as a [parameter](../../../../templates/extending-templates/parameters/index.md) when they create their workspace.
Envbuilder clones the repo and builds a container from the `devcontainer.json` specified in the repo.

You can create template files through the Coder dashboard, CLI, or you can choose a template from the [Coder registry](https://registry.coder.com/templates):

<div class="tabs">

## Dashboard

1. In the Coder dashboard, select **Templates** > **New Template**.
   The template builder opens.
1. Select **Upload an existing template** at the bottom of the page to upload your Terraform files directly.

   The template builder does not currently include dev-container-compatible base templates.
1. Upload your `.zip` or `.tar.gz` file, enter the details, then select **Create template**.
1. Edit the template files to fit your deployment.

## CLI

1. Use the `template init` command to initialize your choice of image:

   ```sh
   coder templates init --id kubernetes-devcontainer
   ```

   A list of available templates is shown in the [templates_init](../../../../reference/cli/templates/index.md) reference.

1. `cd` into the directory and push the template to your Coder deployment:

   ```sh
   cd kubernetes-devcontainer && coder templates push
   ```

   You can also edit the files or make changes to the files before you push them to Coder.

## Registry

1. Go to the [Coder registry](https://registry.coder.com/templates) and select a dev container-compatible template.

1. Copy the files to your local device, then edit them to fit your needs.

1. Upload them to Coder through the CLI or dashboard:

   - CLI:

   ```sh
   coder templates push <template-name> -d <path to folder containing main.tf>
   ```

   - Dashboard:

   1. Create a `.zip` of the template files:

      - On Mac or Windows, highlight the files and then right click.
        A "compress" option is available through the right-click context menu.

      - To zip the files through the command line:

        ```sh
        zip templates.zip Dockerfile main.tf
        ```

   1. Select **Templates**.
   1. Select **Create template**, then **Upload template**:

      ![Upload template](../../../../images/templates/upload-create-your-first-template.png)

   1. Drag the `.zip` file into the **Upload template** section and fill out the details, then select **Create template**.

      ![Upload the template files](../../../../images/templates/upload-create-template-form.png)

</div>

To set variables such as the namespace, go to the template in your Coder dashboard and select **Settings** from the **⋮** (vertical ellipsis) menu:

<img height="255px" src="../../../../images/templates/template-menu-settings.png" alt="Choose Settings from the template's menu" align="center" />

## Envbuilder Terraform provider

When using the [Envbuilder Terraform provider](https://registry.terraform.io/providers/coder/envbuilder/latest/docs), a previously built and cached image can be reused directly, allowing dev containers to start instantaneously.

Developers can edit the `devcontainer.json` in their workspace to customize their development environments:

```json
# …
{
  "features": {
      "ghcr.io/devcontainers/features/common-utils:2": {}
  }
}
# …
```

## Example templates

| Template                                                                                            | Description                                                                                                                                                         |
|-----------------------------------------------------------------------------------------------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| [Docker (Envbuilder)](../../../../../examples/templates/docker-envbuilder)                          | Provisions Envbuilder containers from devcontainer.json in Docker.                                                                                                  |
| [Kubernetes dev containers](../../../../../examples/templates/kubernetes-devcontainer)              | Provisions a development container on the Kubernetes cluster.                                                                                                       |
| [Google Compute Engine dev container](../../../../../examples/templates/gcp-devcontainer)           | Runs a development container inside a single GCP instance. It also mounts the Docker socket from the VM inside the container to enable Docker inside the workspace. |
| [AWS Elastic Compute Cloud (EC2) dev container](../../../../../examples/templates/aws-devcontainer) | Runs a development container inside a single EC2 instance. It also mounts the Docker socket from the VM inside the container to enable Docker inside the workspace. |

Your template can prompt the user for a repo URL with [parameters](../../../../templates/extending-templates/parameters/index.md):

![Dev container parameter screen](../../../../images/templates/devcontainers.png)

## Dev container lifecycle scripts

The `onCreateCommand`, `updateContentCommand`, `postCreateCommand`, and `postStartCommand` lifecycle scripts are run each time the container is started.
This could be used, for example, to fetch or update project dependencies before a user begins using the workspace.

Lifecycle scripts are managed by project developers.

## Next steps

- [Envbuilder security and caching](./envbuilder-security-caching.md)
