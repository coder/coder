---
title: Starter templates
description: Learn where Coder starter templates come from, how the example templates, bundled starters, template builder bases, and Coder Registry templates differ, and how to turn one into your own template.
---

Starter templates are complete, working templates that you copy and then change.
This page is for template authors and explains where starter templates come from, which source each Coder tool uses, and how to make a starter template your own.

## Where starter templates come from

Coder has four sources of starter templates.
They overlap, but they aren't the same list:

| Source                                                          | What it contains                                                                  | Where you use it                                                            |
|-----------------------------------------------------------------|-----------------------------------------------------------------------------------|-----------------------------------------------------------------------------|
| [Example templates](#example-templates-in-the-coder-repository) | Every template in the `examples/templates` folder of the `coder/coder` repository | Clone the repository and push a folder                                      |
| [Bundled starter templates](#bundled-starter-templates)         | The subset of example templates that Coder embeds in the `coder` binary           | The **Create a template** page in the dashboard, and `coder templates init` |
| [Template builder bases](#template-builder-bases)               | Base templates that the template builder renders and adds modules to              | The first step of the template builder                                      |
| [Coder Registry templates](#coder-registry-templates)           | Templates that Coder and community contributors publish on the Coder Registry     | [registry.coder.com/templates](https://registry.coder.com/templates)        |

A template that you create from any of these sources is a copy.
Later changes to the starter template don't change your template.

### Example templates in the coder repository

The [`examples/templates`](https://github.com/coder/coder/tree/main/examples/templates) folder of the `coder/coder` repository holds the source of every starter template that Coder ships.
It also holds templates that Coder doesn't bundle:

- Templates in the `x` folder are experimental and can change or be removed without notice.
- Some other templates in the folder are only available from the repository.
- `community-templates.md` lists templates and actions that the community maintains.

To use an example template from the repository, clone it and push the template's folder:

```shell
git clone https://github.com/coder/coder
cd coder/examples/templates/docker
coder templates push my-docker-template
```

### Bundled starter templates

Coder embeds a subset of the example templates in the `coder` binary, together with each template's name, description, icon, and tags.
Each bundled starter template has an ID, which is the name of its folder in `examples/templates`, for example `docker` or `kubernetes`.

Two places offer the bundled starter templates:

- The **Create a template** page in the dashboard lists them, grouped by tag.
  The dashboard reads the list from the Coder server, so it matches your server's version.
- [`coder templates init`](../reference/cli/templates/init.md) copies one to a local folder.
  The CLI uses the list embedded in the CLI binary, so it matches your CLI's version.

To copy a bundled starter template with the CLI, run `coder templates init` and select a template from the list:

```shell
coder templates init
```

To skip the prompt, for example in a script, pass the template's ID with `--id`, and optionally a destination folder:

```shell
coder templates init --id docker my-docker-template
```

If you don't pass a folder, the CLI creates one named after the template ID in the current directory.
The `--id` flag accepts only the IDs of bundled starter templates.
The [`coder templates init` reference](../reference/cli/templates/init.md) lists the IDs for the current release.

After the CLI copies the files, push them to create the template:

```shell
cd my-docker-template
coder templates push
```

If you don't name the template, `coder templates push` uses the folder name.

### Template builder bases

The [template builder](./creating-templates.md#template-builder) doesn't copy a starter template.
It starts from a base template, renders the base's Terraform with the values that you choose, and adds modules from a catalog.
Both the bases and the module catalog are compiled into the Coder server, so you can't add your own bases or modules to the builder.

Each base shares its ID, name, description, and icon with the bundled starter template of the same ID, but not every bundled starter template has a base.
The first step of the builder lists the bases that your deployment offers.

When you select **New template** on the **Templates** page, Coder opens the builder if the builder is available to you.
Otherwise, it opens the **Create a template** page with the bundled starter templates.
On the **Create a template** page, **Use template** opens the builder with that starter template's base already selected.
If the starter template has no base, the builder opens without a base selected.
If the builder is turned off, **Use template** opens a form that creates the template from the bundled starter template's files.

An administrator can turn off the builder.
Learn more in [Turn off the template builder](./creating-templates.md#turn-off-the-template-builder).

### Coder Registry templates

The [Coder Registry](https://registry.coder.com/templates) publishes templates from Coder and from community contributors, alongside the modules that templates use.
The **Create a template** page and the template builder both link to it.

Coder doesn't bundle Registry templates.
To use one, download or copy its files to a local folder, review its README for prerequisites, and push the folder with `coder templates push`.

## Make a starter template your own

A starter template is a starting point, and you're expected to edit it.
To turn one into a template that you maintain:

1. Create a template from a starter template with the builder, the dashboard, or `coder templates init`.
   Learn more in [Create a template](./creating-templates.md).
1. Read the template's README and complete its prerequisites, such as cloud credentials for the provisioner.
1. Change the Terraform to fit your team, for example the image, parameters, and modules.
   Learn more in [Extend templates](./extending-templates/index.md).
1. Commit the template files to source control and publish new versions from there.
   Learn more in [Manage templates as code](./managing-templates/change-management.md).

If no starter template fits your infrastructure, [write a template from scratch](./template-from-scratch.md).
To understand what Coder does with the template's Terraform, read [How templates work](./how-templates-work.md).

## Learn more

- [Create a template](./creating-templates.md)
- [Write a template from scratch](./template-from-scratch.md)
- [Manage templates as code](./managing-templates/change-management.md)
- [Reuse template code with modules](./extending-templates/modules.md)
