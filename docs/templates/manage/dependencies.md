---
title: Template dependencies
description: Manage provider and module dependencies in your Coder templates to keep builds reproducible.
---

When creating Coder templates, it is unlikely that you will just be using built-in providers.
Part of Terraform's flexibility stems from its rich plugin ecosystem, and it makes sense to take advantage of this.

That having been said, here are some recommendations to follow, based on the [Terraform documentation](https://developer.hashicorp.com/terraform/tutorials/configuration-language/provider-versioning).

Following these recommendations will:

- **Prevent unexpected changes:**
  Your templates will use the same versions of Terraform providers each build.
  This will prevent issues related to changes in providers.
- **Improve build performance:**
  Coder caches provider versions on each build.
  If the same provider version can be re-used on subsequent builds, Coder will simply re-use the cached version if it is available.
- **Improve build reliability:**
  As some providers are hundreds of megabytes in size, interruptions in connectivity to the Terraform registry during a workspace build can result in a failed build.
  If Coder is able to re-use a cached provider version, the likelihood of this is greatly reduced.

## Lock your provider and module versions

If you add a Terraform provider to `required_providers` without specifying a version requirement, Terraform selects the latest version whenever it resolves providers:

```tf
terraform {
  required_providers {
    coder = {
      source = "coder/coder"
    }
    frobnicate = {
      source = "acme/frobnicate"
    }
  }
}
```

New releases of the `coder` or `frobnicate` providers are picked up the next time you push a template version, because workspace builds reuse the [provider versions that Coder selected](./speed-up-templates.md#template-lock-file) when it imported the template version.
Builds on a provisioner with a different operating system or architecture, or with module caching disabled, pick up new releases on every build.
Builds that can't install the versions selected at import also pick up new releases, except for providers pinned by a lock file you commit with the template.
New releases can include breaking changes.

To prevent this, add a [version constraint](https://developer.hashicorp.com/terraform/language/expressions/version-constraints) to each provider in the `required_providers` block:

```tf
terraform {
  required_providers {
    coder = {
      source = "coder/coder"
      version = ">= 0.2, < 0.3"
    }
    frobnicate = {
      source = "acme/frobnicate"
      version = "~> 1.0.0"
    }
  }
}
```

In the above example, the `coder/coder` provider will be limited to all versions above or equal to `0.2.0` and below `0.3.0`, while the `acme/frobnicate` provider will be limited to all versions matching `1.0.x`.

The above also applies to Terraform modules.
In the below example, the module `razzledazzle` is locked to version `1.2.3`.

```tf
module "razzledazzle" {
  source  = "registry.example.com/modules/razzle/dazzle"
  version = "1.2.3"
  foo     = "bar"
}
```

## Use a Dependency Lock File

Terraform allows creating a [dependency lock file](https://developer.hashicorp.com/terraform/language/files/dependency-lock) to track which provider versions were selected previously.
This allows you to make sure that the next workspace build uses the same provider versions as with the last build.

To create a new Terraform lock file, run the [`terraform init` command](https://developer.hashicorp.com/terraform/cli/commands/init) inside a folder containing the Terraform source code for a given template.

This will create a new file named `.terraform.lock.hcl` in the current directory.
When you next run [`coder templates push`](../../reference/cli/templates/push.md), the lock file will be stored alongside with the other template source code.

> [!NOTE]
> Terraform best practices also recommend checking in your `.terraform.lock.hcl` into Git or other version control system (VCS).

The next time a workspace is built from that template, Coder will make sure to use the same versions of those providers as specified in the lock file.

If, at some point in future, you need to update the providers and versions you specified within the version constraints of the template, run

```console
terraform init -upgrade
```

This will check each provider, check the newest satisfiable version based on the version constraints you specified, and update the `.terraform.lock.hcl` with those new versions.
When you next run `coder templates push`, again, the updated lock file will be stored and used to determine the provider versions to use for subsequent workspace builds.

## Update the Coder provider

The latest version of the Coder provider is on its [Terraform Registry page](https://registry.terraform.io/providers/coder/coder/latest).
New provider versions add resources and attributes, and can deprecate existing ones, so Terraform can print warnings or errors when you push a template after an update.

To update the provider in a template:

1. If the version constraint for `coder/coder` in the template's `required_providers` block excludes the new version, raise the constraint.
1. Run `terraform init -upgrade` in the template directory to update the `.terraform.lock.hcl` file.
1. Push the template with [`coder templates push`](../../reference/cli/templates/push.md).

Some provider features need a newer Coder server.
Check the provider's [release notes](https://github.com/coder/terraform-provider-coder/releases) before you upgrade.
