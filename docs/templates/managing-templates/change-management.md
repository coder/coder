---
title: Manage templates as code
description: Keep Coder templates in source control, and test and publish them from CI/CD pipelines.
---

Keep your templates in source control as you would any other code, and automate the creation of new versions in continuous integration and continuous delivery (CI/CD) pipelines.

These pipelines will require tokens for your deployment.
To cap token lifetime on creation, [configure the control plane to set a shorter max token lifetime](../../reference/cli/server/index.md#--max-token-lifetime).

## coderd Terraform Provider

The [coderd Terraform provider](https://registry.terraform.io/providers/coder/coderd/latest) can be used to push new template versions, either manually, or in CI/CD pipelines.
To run the provider in a CI/CD pipeline, and to prevent drift, you'll need to store the Terraform state [remotely](https://developer.hashicorp.com/terraform/language/backend).

```tf
terraform {
  required_providers {
    coderd = {
      source = "coder/coderd"
    }
  }
  backend "gcs" {
    bucket = "example-bucket"
    prefix = "terraform/state"
  }
}

provider "coderd" {
  // Can be populated from environment variables
  url   = "https://coder.example.com"
  token = "****"
}

// Get the commit SHA of the configuration's git repository
variable "TFC_CONFIGURATION_VERSION_GIT_COMMIT_SHA" {
  type = string
}

resource "coderd_template" "kubernetes" {
  name = "kubernetes"
  description = "Develop in Kubernetes!"
  versions = [{
    directory = ".coder/templates/kubernetes"
    active    = true
    # Version name is optional
    name = var.TFC_CONFIGURATION_VERSION_GIT_COMMIT_SHA
    tf_vars = [{
      name  = "namespace"
      value = "default4"
    }]
  }]
  /* ... Additional template configuration */
}
```

For an example, refer to the [GitHub Actions workflow](../../../.github/workflows/dogfood.yaml) that pushes Coder's development image.

## Coder CLI

You can [install Coder](https://coder.com/downloads) CLI to automate pushing new template versions in CI/CD pipelines.
For GitHub Actions, use the [setup-coder](https://github.com/coder/setup-coder) action.

```console
# Install the Coder CLI
curl -fsSL https://coder.com/install.sh | sh
# To install a specific version: curl -fsSL https://coder.com/install.sh | sh -s -- --version=<version>

# To create API tokens, use `coder tokens create`.
# Without `--lifetime`, the token gets the maximum token lifetime for your role.
# By default, that is about 100 years for most users and 7 days for Owners.
# Always pass `--lifetime` for CI tokens, for example `--lifetime 7d`.
# These variables are consumed by Coder
export CODER_URL=https://coder.example.com
export CODER_SESSION_TOKEN=*****

# Template details
export CODER_TEMPLATE_NAME=kubernetes
export CODER_TEMPLATE_DIR=.coder/templates/kubernetes
export CODER_TEMPLATE_VERSION=$(git rev-parse --short HEAD)

# Push the new template version to Coder
coder templates push --yes $CODER_TEMPLATE_NAME \
    --directory $CODER_TEMPLATE_DIR \
    --name=$CODER_TEMPLATE_VERSION # Version name is optional
```

### Template settings in pipelines

`coder templates push` publishes new template versions, but it doesn't change template settings.
To change settings from a pipeline, use [`coder templates edit`](../../reference/cli/templates/edit.md).
A few settings have no CLI flag.
To change those, refer to [Change a setting that has no CLI flag](./settings.md#change-a-setting-that-has-no-cli-flag).

<a id="testing-and-publishing-coder-templates-in-cicd"></a>
<a id="test-and-publish-coder-templates-in-cicd"></a>

## Test templates in CI

You can test every template change in a continuous integration (CI) pipeline before your users get it.
The pipeline in this section pushes a new template version without activating it, creates a workspace from that version, and runs commands in the workspace.
It promotes the version to active only if every step succeeds.

### Create a CI user

The pipeline needs its own Coder user and an API token.

> [!NOTE]
> Service accounts are a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

On a Premium deployment, create a [service account](../../admin/users/headless-auth.md), which can't sign in to the dashboard:

```shell
coder users create --username ci-bot --service-account
```

Without Premium, create a regular user with password login instead.
The pipeline authenticates with a token, so it doesn't need the password that the command prints.

```shell
coder users create --username ci-bot --email ci-bot@example.com --login-type password
```

Give the user permission to manage templates:

- To manage every template in the deployment, assign the **Template Admin** role.
  The `--roles` flag replaces the user's site roles.

  ```shell
  coder users edit-roles ci-bot --roles template-admin
  ```

- To manage templates in one organization only, assign the **Organization Template Admin** role in **Admin settings** > **Organizations** > **Members**.

By default, every organization member can create and use their own workspaces, so the CI user can create its test workspace.
If you removed **Organization Workspace Access** from your organization's [default member roles](../../admin/users/organizations.md#default-member-roles), assign that role to the CI user.

### Create a token for the pipeline

As a user with the Owner role, create a token for the CI user:

```shell
coder tokens create --user ci-bot --name ci --lifetime 720h
```

Store the token as a secret in your CI system, for example as `CODER_SESSION_TOKEN`.
Set `--lifetime` to a value that your deployment's [maximum token lifetime](../../admin/users/sessions-tokens.md#set-max-token-length) allows, and replace the token before it expires.

If you restrict the token with [API key scopes](../../admin/users/sessions-tokens.md#api-key-scopes), test the whole pipeline with it.
`coder templates push` uploads files as well as creating a template version, and the test steps need permission to create, connect to, and delete a workspace.

### Example GitHub Actions workflow

This example tests and publishes a template on every push to `main`.
Save it as `.github/workflows/publish-template.yaml`, then set `TEMPLATE_NAME`, `TEMPLATE_DIR`, and `access_url` for your deployment:

```yaml
name: Test and publish Coder template

on:
  push:
    branches:
      - main
  workflow_dispatch:

jobs:
  test-and-publish:
    runs-on: ubuntu-latest
    timeout-minutes: 30
    env:
      TEMPLATE_NAME: my-template
      TEMPLATE_DIR: templates/my-template
    steps:
      - name: Check out the repository
        uses: actions/checkout@v7

      - name: Set up Terraform
        uses: hashicorp/setup-terraform@v4

      - name: Set up the Coder CLI
        uses: coder/setup-action@v1
        with:
          access_url: https://coder.example.com
          coder_session_token: ${{ secrets.CODER_SESSION_TOKEN }}

      - name: Validate the template
        working-directory: ${{ env.TEMPLATE_DIR }}
        run: terraform init -backend=false && terraform validate

      - name: Name the template version and the test workspace
        run: |
          version="$(git rev-parse --short HEAD)-${GITHUB_RUN_ATTEMPT}"
          echo "VERSION_NAME=${version}" >> "$GITHUB_ENV"
          echo "WORKSPACE_NAME=test-${version}" >> "$GITHUB_ENV"

      - name: Push the template version without activating it
        run: |
          coder templates push "$TEMPLATE_NAME" \
            --directory "$TEMPLATE_DIR" \
            --name "$VERSION_NAME" \
            --message "$(git log --format=%s -n 1)" \
            --activate=false \
            --yes

      - name: Create a test workspace
        run: |
          coder create "$WORKSPACE_NAME" \
            --template "$TEMPLATE_NAME" \
            --template-version "$VERSION_NAME" \
            --use-parameter-defaults \
            --yes

      - name: Run checks in the workspace
        run: coder ssh --wait=yes "$WORKSPACE_NAME" -- make test

      - name: Promote the template version
        run: |
          coder templates versions promote \
            --template "$TEMPLATE_NAME" \
            --template-version "$VERSION_NAME"

      - name: Delete the test workspace
        if: always()
        run: coder delete "$WORKSPACE_NAME" --yes
```

The workflow:

1. Installs the Coder CLI from your deployment with the [coder/setup-action](https://github.com/coder/setup-action) action and signs in with the token.
1. Validates the template with Terraform.
1. Pushes a new template version with `--activate=false`, so users keep getting the current active version.
1. Creates a workspace from the new version and accepts the default value of each parameter.
1. Runs `make test` in the workspace over SSH after the startup scripts finish.
1. Promotes the new version to active.
1. Deletes the test workspace, even if an earlier step failed.

Replace `make test` with the commands that check your workspace.
The coder/setup-action action downloads the Linux build of the CLI from your deployment, so the job needs a Linux runner that can reach your deployment's access URL.

Template version names must be unique within a template.
The example adds the run attempt number, which GitHub Actions provides as a [default environment variable](https://docs.github.com/en/actions/learn-github-actions/variables#default-environment-variables), so that you can re-run the workflow for the same commit.

Each `coder` command exits with a non-zero status when it fails, which stops the job before the promote step:

- `coder templates push` fails when Coder can't import the template version, for example because of a Terraform error.
- `coder create` fails when the workspace build fails.
- `coder ssh` exits with the exit status of the command that it runs in the workspace, or with `255` if the connection ends unexpectedly.

### Run the pipeline without prompts

A CI job has no one to answer prompts, so give each command everything it needs:

- **Template variables**:
  `coder templates push` reads `terraform.tfvars`, `terraform.tfvars.json`, `*.auto.tfvars`, and `*.auto.tfvars.json` files in the template directory.
  To set other values, pass a YAML file with `--variables-file` or single values with `--var name=value`.
  A value from `--var` overrides the same variable in `--variables-file`, which overrides the same variable in a `.tfvars` file.
  If a variable without a default has no value, the command prompts for it.
- **Parameters**:
  `--use-parameter-defaults` accepts the default of each parameter.
  For a parameter without a default, pass a value with `--parameter name=value` or a YAML file with `--rich-parameter-file`.
- **Presets**:
  If the template version has [presets](../extending-templates/parameters/workspace-presets.md) and none of them is the default, `coder create` prompts you to choose one.
  Pass `--preset <name>`, or `--preset none` to skip presets.
- **External authentication**:
  If the template requires [external authentication](../extending-templates/auth/external-auth.md), `coder create` prints a link and keeps waiting until the CI user authenticates with the provider.
  A service account can't sign in to the dashboard to authenticate, so make the `coder_external_auth` data source optional with `optional = true`, or test with a template that doesn't require it.
- **Organizations**:
  If your deployment has more than one organization, set `CODER_ORGANIZATION` or pass `--org` to each command.
- **Provisioner tags**:
  Without `--provisioner-tag`, `coder templates push` reuses the provisioner tags of the active template version.
  If the template must run on specific [provisioners](../../install/operate/provisioners/index.md), pass the tags on every push.

Set a timeout on the job, as the example does with `timeout-minutes`.
A push or build that waits for a provisioner, or a `coder create` that waits for external authentication, keeps the job running until the timeout.

Commit the template's `.terraform.lock.hcl` file with the template.
Without it, provider versions can change between pushes, and `coder templates push` prints a warning.
`coder templates push` uploads the template directory without hidden files, other than `.terraform.lock.hcl`, and without Terraform state files.
The push fails if the archive is larger than 1 MiB.

## Next steps

- [Coder CLI Reference](../../reference/cli/templates/index.md)
- [Coderd Terraform Provider Reference](https://registry.terraform.io/providers/coder/coderd/latest/docs)
- [Coderd API Reference](../../reference/index.md)
