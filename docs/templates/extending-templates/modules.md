---
title: Reuse template code
description: Reuse Terraform code across your Coder templates with shared, versioned modules.
---

To reuse code across different Coder templates, such as common scripts or resource definitions, we suggest using [Terraform Modules](https://developer.hashicorp.com/terraform/language/modules).

You can store these modules externally from your Coder deployment, like in a git repository or a Terraform registry.
This example shows how to reference a module from your template:

```tf
data "coder_workspace" "me" {}

module "coder-base" {
  source = "github.com/my-organization/coder-base"

  # Modules take in variables and can provision infrastructure
  vpc_name            = "devex-3"
  subnet_tags         = { "name": data.coder_workspace.me.name }
  code_server_version = "4.14.1"
}

resource "coder_agent" "dev" {
  # Modules can provide outputs, such as helper scripts
  startup_script=<<EOF
  #!/bin/sh
  ${module.coder-base.code_server_install_command}
  EOF
}
```

Learn more about [creating modules](https://developer.hashicorp.com/terraform/language/modules) and [module sources](https://developer.hashicorp.com/terraform/language/modules/sources) in the Terraform documentation.

## Coder modules

Coder publishes plenty of modules that can be used to simplify some common tasks across templates.
Some of the modules we publish are,

1. [`code-server`](https://registry.coder.com/modules/coder/code-server) and [`vscode-web`](https://registry.coder.com/modules/coder/vscode-web)
2. [`git-clone`](https://registry.coder.com/modules/coder/git-clone)
3. [`dotfiles`](https://registry.coder.com/modules/coder/dotfiles)
4. [`jetbrains`](https://registry.coder.com/modules/coder/jetbrains)
5. [`jfrog-oauth`](https://registry.coder.com/modules/coder/jfrog-oauth) and [`jfrog-token`](https://registry.coder.com/modules/coder/jfrog-token)
6. [`vault-github`](https://registry.coder.com/modules/coder/vault-github)

For a full list of available modules, check [Coder module registry](https://registry.coder.com/modules).

### Clone a Git repository

The [Git Clone module](https://registry.coder.com/modules/coder/git-clone) clones a repository into each workspace when it starts.
To clone private repositories, first configure [external authentication](../../admin/external-auth.md) for your Git provider, such as [GitHub](../../admin/external-auth.md#github), [GitLab self-managed](../../admin/external-auth.md#gitlab-self-managed), or another [self-managed Git provider](../../admin/external-auth.md#self-managed-git-providers).

Add the module to your template's Terraform configuration:

```tf
module "git-clone" {
  count    = data.coder_workspace.me.start_count
  source   = "registry.coder.com/coder/git-clone/coder"
  version  = "2.0.6"
  agent_id = coder_agent.example.id
  url      = "https://github.com/coder/coder"
}
```

You can edit the template in your own editor or in the [template editor UI](../creating-templates.md#web-ui).

To let developers pick the repository when they create a workspace, set the URL from a [template parameter](./parameters/index.md):

```tf
data "coder_parameter" "git_repo" {
  name         = "git_repo"
  display_name = "Git repository"
  default      = "https://github.com/coder/coder"
}

module "git-clone" {
  count    = data.coder_workspace.me.start_count
  source   = "registry.coder.com/coder/git-clone/coder"
  version  = "2.0.6"
  agent_id = coder_agent.example.id
  url      = data.coder_parameter.git_repo.value
}
```

For more options, refer to the [Git Clone module](https://registry.coder.com/modules/coder/git-clone) documentation.
Publish the template changes, then create a workspace and list the directories in its terminal to check that the repository is cloned.

For how developers authenticate Git and clone repositories themselves, refer to [Git authentication and repositories](../../workspaces/personalize/git.md).

### Personalize workspaces with dotfiles

Two modules let developers personalize the workspaces your template creates:

- The [dotfiles module](https://registry.coder.com/modules/coder/dotfiles) prompts for a dotfiles repository URL when a developer creates a workspace, and applies it with `coder dotfiles`.
- The [personalize module](https://registry.coder.com/modules/coder/personalize) runs the developer's `~/personalize` script when the workspace starts.

For what developers do with these modules, refer to [Dotfiles](../../workspaces/personalize/dotfiles.md).

## AI agent modules

A template can install a terminal-based coding agent, such as Claude Code or Codex, in every workspace it creates.
In the [template builder](../creating-templates.md#template-builder), filter the **Select modules** step by the **AI Agent** category and select the agent.
To add an agent to a template you edit by hand, add the agent's module to the template's Terraform:

```tf
module "claude-code" {
  source   = "registry.coder.com/coder/claude-code/coder"
  version  = "~> 5.2"
  agent_id = coder_agent.main.id
}
```

Each agent module accepts its own authentication and configuration variables.
Visit the module's page in the [Coder Registry](https://registry.coder.com/modules) for the full list.
To let developers use a Claude subscription with Claude Code, refer to [Claude Code](../../workspaces/cli-tools/claude-code.md).
Each developer can store their own token as a user secret, with no template change.

To delegate work to an agent that runs in the Coder control plane instead of in the workspace, use [Coder Agents](../../coder-agents/index.md).

<a id="share-a-claude-subscription-token"></a>

### Authenticate Claude Code for every user

A Claude subscription token belongs to one person.
Anthropic's [terms](https://code.claude.com/docs/en/legal-and-compliance) don't allow sharing account credentials, so don't set one subscription token for every user of a template.
Each developer can store their own token as a [user secret](../../workspaces/cli-tools/claude-code.md#use-a-long-lived-token).

To give every user access with your organization's credentials, set one of these inputs on the [Claude Code module](https://registry.coder.com/modules/coder/claude-code):

- `enable_ai_gateway`: Route Claude Code through [AI Gateway](../../ai-governance/connect/clients/claude-code.md).
- `anthropic_api_key` or `api_key_helper`: Use an API key from your organization's Claude Console account.
- `use_bedrock`, `use_vertex`, or `use_foundry`: Use your cloud provider's credentials.

For the options that Anthropic supports for teams, refer to [Set up team authentication](https://code.claude.com/docs/en/authentication#set-up-team-authentication).

### Install the Claude Code workspace status plugin

The `coder-workspace-status` plugin shows the workspace's status in Claude Code.
To install it in every workspace a template creates, run these commands from a [`coder_script`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/script) that runs after Claude Code is installed:

```sh
claude plugin marketplace add coder/skills
claude plugin install coder-workspace-status@coder-skills
```

To control the order in which scripts run, refer to [Script ordering](./agents/script-ordering.md).
For what the plugin shows, refer to [Show workspace status in Claude Code](../../workspaces/cli-tools/claude-code.md#show-workspace-status-in-claude-code).

## Pin module versions

Pin every module to a version so that a module release can't change your workspaces without a template change.

For modules from the Coder Registry or another Terraform registry, set `version`:

```tf
module "code-server" {
  count    = data.coder_workspace.me.start_count
  source   = "registry.coder.com/coder/code-server/coder"
  version  = "1.6.0"
  agent_id = coder_agent.main.id
}
```

An exact version, such as `"1.6.0"`, is the most predictable choice for production templates.
A constraint, such as `"~> 1.6"`, accepts newer matching releases, as described in Terraform's [Version constraints](https://developer.hashicorp.com/terraform/language/expressions/version-constraints) documentation.

With [module caching](#module-caching), a template version keeps the module versions that Terraform selected when you published it.
A constraint picks up a newer release only when you publish a new template version.
Before you raise a pin, review what changed in the module between the two versions.

According to Terraform's [Module sources](https://developer.hashicorp.com/terraform/language/modules/sources) documentation, the `version` argument applies only to registry modules.
For a module from a Git repository, the same documentation describes a `ref` argument in the source address that selects the revision:

```tf
module "base" {
  source = "git::https://github.com/example-org/coder-modules.git//base?ref=v1.2.0"
}
```

To pin a Git module to exact content, set `ref` to a commit SHA instead of a branch or tag.
According to HashiCorp's [dependency lock file documentation](https://developer.hashicorp.com/terraform/language/files/dependency-lock), the `.terraform.lock.hcl` file records provider versions and checksums, but not module versions.

## Share modules across templates

Use one of these patterns to reuse your own Terraform code in more than one template:

- **A Git repository of modules.**
  Reference each module with a `git::` source and a pinned `ref`, as in the previous example.
  The provisioner clones the repository during `terraform init`, so it needs network access to the Git host and, for a private repository, [Git credentials](#private-git-repository).
  The official Coder image includes `git`.
- **A private Terraform registry.**
  Publish your modules to a registry such as Artifactory and reference them by registry address and `version`.
  Refer to [Artifactory Local Repository](#artifactory-local-repository).
- **A local module inside the template directory.**
  Reference it with a relative path, such as `source = "./modules/base"`.
  `coder templates push` uploads the template directory with its subdirectories, so the module travels with each template version.
  The upload skips hidden files and directories, and it can't include paths outside the template directory, such as `../shared`.

A Git repository or a registry lets several templates share one copy of the code.
A local module is simpler, but each template carries its own copy.

To share a local module between templates without copying it, link it into each template directory, then push the template as a tar archive that follows the link:

```shell
ln -s ../modules template_1/modules
tar -cvh -C ./template_1 . | coder templates push -d - <template-name>
```

With `-d -`, `coder templates push` reads the template as a tar archive from standard input.

## Module caching

Module caching is enabled by default for all templates.
When you publish a new template version, Coder runs `terraform init` to resolve every module the template references, then archives the resulting `.terraform/modules` directory and stores it alongside that template version.
On every subsequent workspace build, Coder provisioners reuse this cached archive instead of re-fetching modules from their original sources (a git repository, the Coder registry, or another Terraform registry).
This avoids redundant network and disk I/O on each build and prevents build failures caused by a module source being slow or temporarily unavailable.

Coder limits cached module archives to 20&nbsp;MB per template version.
If your modules exceed this limit, some are skipped and unavailable for [parameter](./parameters/troubleshooting.md#module-not-loaded-errors) evaluation, though builds still fetch the skipped modules directly.
Template versions published before Coder started archiving modules have no cache at all, which produces the same ["Module not loaded"](./parameters/troubleshooting.md#module-not-loaded-errors) warnings for every module in the workspace creation form.
Publishing a new template version fixes this.

To force Coder to re-download modules on every workspace build instead of using the cached archive, select **Disable Terraform module caching** in a template's **Settings** > **General** page, or set `disable_module_cache` to `true` with the [templates API](../../reference/api/templates.md#update-template-settings-by-id).

> [!WARNING]
> Disabling module caching makes workspace builds slower and less predictable, since Terraform re-resolves and downloads every module on each build.
> Builds also stop reusing the [provider lock file](../managing-templates/speed-up-templates.md#template-lock-file) that Coder keeps when you publish the template version.
> This isn't recommended for production templates.

### Module versions in the cache

The module archive that Coder stores with each template version also includes modules that other modules call.
Each workspace build unpacks that archive into its working directory before it runs `terraform init`.
Coder doesn't pass `-upgrade` to `terraform init`, and Terraform's [`terraform init` documentation](https://developer.hashicorp.com/terraform/cli/commands/init) describes how `-upgrade` controls whether it updates modules that are already installed.

As a result, while module caching is on, every build of a template version uses the module code that existed when you published that version:

- A new module release that matches your version constraint doesn't reach existing template versions.
- A Git module that points at a branch stays at the commit that Coder fetched at import.
- A template import still downloads every module, so the provisioner needs to reach your module sources when you publish a template version.

To pick up new module code, publish a new template version.
To publish one without editing the template, [refresh the template data](../managing-templates/index.md#refresh-template-data).

To turn off module caching for every template in the deployment, set [`CODER_PROVISIONER_DISABLE_MODULE_CACHE`](../../reference/cli/server/index.md#--provisioner-disable-module-cache) to `true`.
Individual templates can't opt back in.

## Offline installations

In offline and restricted deployments, there are three ways to fetch modules.

1. Artifactory Remote Terraform Repository (Recommended)
2. Artifactory Local Repository (manual publishing)
3. Private git repository

### Artifactory Remote Terraform Repository (Recommended)

Configure Artifactory as a **Remote Terraform Repository** that proxies and caches the Coder registry.
This approach provides automatic updates and requires no manual synchronization.

See [Mirror the Coder Registry with JFrog Artifactory](../../install/prepare/registry-mirror.md) for complete setup instructions.

### Modules that call other modules

Some Coder Registry modules call other Registry modules with a hardcoded `registry.coder.com` source.
For example, the [Claude Code module](https://registry.coder.com/modules/coder/claude-code) calls the `coder-utils` module.
When you change the `source` of a module in your template to point at your mirror, the modules it calls still use `registry.coder.com`, so `terraform init` fails without access to the public registry.

To send those requests to your mirror too, alias `registry.coder.com` to the mirror in the Terraform CLI configuration on your control plane or provisioners.
HashiCorp documents the [`host` block](https://developer.hashicorp.com/terraform/cli/config/config-file#host), which overrides service discovery for a hostname:

```tf
host "registry.coder.com" {
  services = {
    "modules.v1" = "https://<your-artifactory-host>/artifactory/api/terraform/coder-registry/v1/modules/"
  }
}
```

If your mirror needs a token, configure Terraform [credentials](https://developer.hashicorp.com/terraform/cli/config/config-file#credentials) for it, then confirm that `terraform init` succeeds with a template that uses a module like Claude Code.
If your mirror caches modules on first request, include modules that call other modules when you pre-warm it, as described in [Caching Behavior](../../install/prepare/registry-mirror.md#caching-behavior).

For the rest of the mirror setup, refer to [Mirror the Coder Registry with JFrog Artifactory](../../install/prepare/registry-mirror.md).

### Artifactory Local Repository

Air-gapped users can clone the [coder/registry](https://github.com/coder/registry/) repo and publish a [local terraform module repository](https://jfrog.com/help/r/jfrog-artifactory-documentation/terraform-opentofu-and-terraform-backend-repositories) to resolve modules via [Artifactory](https://jfrog.com/artifactory/).

1. Create a local-terraform-repository with name `coder-modules-local`
1. Create a virtual repository with name `tf`
1. Follow the below instructions to publish coder modules to Artifactory

   ```sh
   git clone https://github.com/coder/registry
   cd registry/registry/coder/modules
   jf tfc
   jf tf p --namespace="coder" --provider="coder" --tag="1.0.0"
   ```

1. Generate a token with access to the `tf` repo and set an `ENV` variable `TF_TOKEN_example.jfrog.io="XXXXXXXXXXXXXXX"` on the Coder provisioner.
1. Create a file `.terraformrc` with following content and mount at `/home/coder/.terraformrc` within the Coder provisioner.

   ```tf
   provider_installation {
     direct {
         exclude = ["registry.terraform.io/*/*"]
     }
     network_mirror {
         url = "https://example.jfrog.io/artifactory/api/terraform/tf/providers/"
     }
   }
   ```

1. Update module source as:

   ```tf
   module "module-name" {
     source = "example.jfrog.io/tf__coder/module-name/coder"
     version = "1.0.0"
     agent_id = coder_agent.example.id
     ...
   }
   ```

   Replace `example.jfrog.io` with your Artifactory URL

Based on the instructions [here](https://jfrog.com/blog/tour-terraform-registries-in-artifactory/).

#### Example template

We have an example template [here](../../../examples/jfrog/remote/main.tf) that uses our [JFrog Docker](../../../examples/jfrog/docker/main.tf) template as the underlying module.

### Private git repository

If you are importing a module from a private git repository, the control plane or [provisioner](../../install/operate/provisioners/index.md) needs git credentials.
Since this token will only be used for cloning your repositories with modules, it is best to create a token with access limited to the repository and no extra permissions.
In GitHub, you can generate a [fine-grained token](https://docs.github.com/en/rest/overview/permissions-required-for-fine-grained-personal-access-tokens?apiVersion=2022-11-28) with read only access to the necessary repos.

If you are running Coder on a VM, make sure that you have `git` installed and the `coder` user has access to the following files:

```sh
# /home/coder/.gitconfig
[credential]
  helper = store
```

```sh
# /home/coder/.git-credentials

# GitHub example:
https://your-github-username:your-github-pat@github.com
```

If you are running Coder on Docker or Kubernetes, `git` is pre-installed in the Coder image.
However, you still need to mount credentials.
This can be done via a Docker volume mount or Kubernetes secrets.

#### Pass git credentials in Kubernetes

First, create a `.gitconfig` and `.git-credentials` file on your local machine.
You might want to do this in a temporary directory to avoid conflicting with your own git credentials.

Next, create the secret in Kubernetes.
Be sure to do this in the same namespace that Coder is installed in.

```sh
export NAMESPACE=coder
kubectl apply -f - <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: git-secrets
  namespace: $NAMESPACE
type: Opaque
data:
  .gitconfig: $(cat .gitconfig | base64 | tr -d '\n')
  .git-credentials: $(cat .git-credentials | base64 | tr -d '\n')
EOF
```

Then, modify Coder's Helm values to mount the secret.

```yaml
coder:
  volumes:
    - name: git-secrets
      secret:
        secretName: git-secrets
  volumeMounts:
    - name: git-secrets
      mountPath: "/home/coder/.gitconfig"
      subPath: .gitconfig
      readOnly: true
    - name: git-secrets
      mountPath: "/home/coder/.git-credentials"
      subPath: .git-credentials
      readOnly: true
```

### Next steps

- JFrog's [Terraform Registry support](https://jfrog.com/help/r/jfrog-artifactory-documentation/terraform-opentofu-and-terraform-backend-repositories)
- [Configuring the JFrog toolchain inside a workspace](../../admin/integrations/jfrog-artifactory.md)
- [Coder Module Registry](https://registry.coder.com/modules)
