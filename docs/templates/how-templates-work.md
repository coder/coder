---
title: How templates work
description: Understand how Coder runs template Terraform, when it evaluates each part of a template, and how the workspace agent starts and authenticates.
---

This page explains what Coder does with your template, for template authors who want to know what runs, when it runs, and why.
Use it to reason about build behavior before you write or debug a template.

## A template is Terraform that a provisioner runs

A template is a set of Terraform files.
Each time you publish a change, Coder stores the files as a new [template version](./managing-templates/versions.md).
A [provisioner](../install/operate/provisioners/index.md) picks up each job, runs `terraform init` and `terraform plan` against the template version, runs `terraform apply` for workspace builds, and reports the result to the Coder server.

A template uses two kinds of Terraform providers:

- The [Coder Terraform provider](https://registry.terraform.io/providers/coder/coder/latest/docs) (`coder/coder`) describes Coder concepts: the workspace agent, apps, scripts, parameters, and information about the workspace and its owner.
- Infrastructure providers, such as Docker, Kubernetes, or a cloud provider, create the compute, storage, and networking that the workspace runs on.

The Coder provider connects the two.
For example, the `coder_agent` resource produces a startup script that your compute resource runs, and the `coder_workspace` data source tells your infrastructure resources whether the workspace is starting or stopping.

## Workspace build transitions

Every workspace build has one of three transitions:

| Transition | When it runs                                                           | What the provisioner does                                                                                                       |
|------------|------------------------------------------------------------------------|---------------------------------------------------------------------------------------------------------------------------------|
| Start      | A user creates or starts a workspace, or Coder starts it on a schedule | Plans and applies the template with the workspace's parameter values and the Terraform state from the previous build            |
| Stop       | A user stops the workspace, or Coder stops it on a schedule            | Plans and applies the template with the `stop` transition, which removes the resources that only exist while the workspace runs |
| Delete     | A user deletes the workspace, or Coder deletes it automatically        | Plans with `-destroy` and applies the plan, which removes every resource in the workspace's Terraform state                     |

Coder passes the transition to Terraform, and the [`coder_workspace`](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace) data source exposes it:

- `transition` is `start` during a start build, `stop` during a stop build, and `destroy` during a delete build.
- `start_count` is `1` when `transition` is `start` and `0` otherwise.

Assign `start_count` to the Terraform [`count`](https://developer.hashicorp.com/terraform/language/meta-arguments/count) meta-argument of a resource to create the resource on start and remove it on stop:

```tf
data "coder_workspace" "me" {}

# Persistent: no count, so it stays in place while the workspace is stopped.
resource "docker_volume" "home" {
  name = "coder-${data.coder_workspace.me.id}-home"
}

# Ephemeral: created on start, removed on stop.
resource "docker_container" "workspace" {
  count = data.coder_workspace.me.start_count
  # ...
}
```

A resource that uses `count` is a list in Terraform, so refer to it by index, for example `coder_agent.main[0].init_script`.
The AWS starter templates wrap such references in the Terraform [`try`](https://developer.hashicorp.com/terraform/language/functions/try) function, for example `try(coder_agent.dev[0].init_script, "")`.

### Persistent and ephemeral resources

A resource without `count = data.coder_workspace.me.start_count` is persistent: it stays in place while the workspace is stopped, and only a delete build removes it.
A resource with it is ephemeral: Coder creates it on every start and removes it on every stop.
Most templates keep the home directory volume or disk persistent and make the container or virtual machine (VM) ephemeral.

If an argument of a persistent resource changes between builds, Terraform can replace the resource, and its data with it.
To avoid this, build names from immutable IDs and follow the practices in [Resource persistence](./extending-templates/resources/resource-persistence.md).

## When Coder evaluates your template

Coder evaluates your template's Terraform at several points, and each one has different inputs.

### Template import

When you create a template or push a new version, a provisioner imports it.
The build log shows each stage:

1. **Parsing template parameters**: the provisioner reads the files without planning them and records the template variables, workspace tags, and README.
1. **Detecting persistent resources**: the provisioner runs `terraform plan` with the `start` transition.
   Coder records the resources from this plan, and the parameters, presets, and external authentication providers that the template declares.
1. **Detecting ephemeral resources**: the provisioner runs `terraform plan` again with the `stop` transition and records the resources that remain while a workspace is stopped.

Import only plans, so it never creates infrastructure.
Import plans don't belong to a workspace, so Coder doesn't pass workspace or owner details, such as the workspace name or owner name, to them.
Your template must plan successfully for both the `start` and the `stop` transition, or the import fails.

### Parameter evaluation

When a user fills in the form to create a workspace, the Coder server evaluates the template's parameters again each time a value changes.
It evaluates them against the user's input, the identity of the workspace owner, and the plan that Coder recorded when it imported the template version.
The server doesn't run a provisioner for this step.
Learn more in [How Coder evaluates parameters](./extending-templates/parameters/index.md#how-coder-evaluates-parameters).

### Workspace builds

A start, stop, or delete build runs these steps on a provisioner:

1. `terraform init`, using the template version's cached modules when Coder has them.
1. `terraform plan`, with the build's transition, the workspace and owner details, the parameter values, external authentication tokens, and the Terraform state from the previous build.
1. `terraform apply` of that plan.

Workspace builds are the only phase that changes infrastructure.

## How the agent starts

The workspace agent is the process inside the workspace that gives users terminals, apps, SSH, and port forwarding, and that runs your startup scripts.
The [`coder_agent`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent) resource declares the agent, but it doesn't start anything by itself.
Your template must run the agent's `init_script` on the compute resource that the workspace runs on.

When Terraform creates a `coder_agent` resource, the provider sets these attributes:

- `id`: a new ID for the agent.
- `token`: a new token for the agent.
- `init_script`: a startup script for the agent's `os` and `arch`, with your deployment's access URL and the agent's `auth` type filled in.

The provisioner supplies the scripts to the provider during each plan and apply.
If you run the template with Terraform outside Coder, `init_script` is empty.

How you run `init_script` depends on the platform.
The starter templates use these patterns:

| Platform         | Where the starter templates run `init_script`                        |
|------------------|----------------------------------------------------------------------|
| Docker container | The container `entrypoint`                                           |
| Kubernetes pod   | The container `command`                                              |
| Linux VM         | Cloud-init `user_data`, or a startup script in the instance metadata |
| Windows VM       | A PowerShell startup script                                          |

For example, the Docker starter template runs the script as the container's entrypoint and passes the agent token as an environment variable:

```tf
resource "docker_container" "workspace" {
  count = data.coder_workspace.me.start_count
  image = "codercom/example-base:ubuntu"
  # Use the Docker gateway if the access URL is 127.0.0.1
  entrypoint = ["sh", "-c", replace(coder_agent.main.init_script, "/localhost|127\\.0\\.0\\.1/", "host.docker.internal")]
  env        = ["CODER_AGENT_TOKEN=${coder_agent.main.token}"]
  # ...
}
```

On Linux, the init script does the following:

1. Downloads the `coder` binary from your deployment's access URL, and tries again every 30 seconds until the download succeeds.
1. Sets `CODER_AGENT_URL` to the access URL and `CODER_AGENT_AUTH` to the agent's `auth` type.
1. Runs `coder agent`, which connects back to the Coder server at the access URL.

The compute resource needs network access to your deployment's [access URL](../admin/setup/index.md#access-url), and `curl`, `wget`, or BusyBox to download the binary.
The Docker example rewrites `localhost` in the script so that a container can reach a Coder server that runs on the same host.

If the agent doesn't connect, refer to [Troubleshoot templates](./troubleshooting.md).

## Agent authentication

The agent must prove to the Coder server which workspace it belongs to.
The `auth` attribute of `coder_agent` selects how:

| `auth` value               | How the agent authenticates                                                  |
|----------------------------|------------------------------------------------------------------------------|
| `token` (default)          | With the agent token that your template passes to the compute resource       |
| `google-instance-identity` | With the instance identity of a Google Compute Engine instance               |
| `aws-instance-identity`    | With the instance identity of an Amazon Elastic Compute Cloud (EC2) instance |
| `azure-instance-identity`  | With the instance identity of an Azure virtual machine                       |

### Token authentication

Coder doesn't inject the agent token into your compute resource.
Your template must pass `coder_agent.<name>.token` to the agent, usually as the `CODER_AGENT_TOKEN` environment variable, as in the Docker example.
The agent can also read the token from a file that the `CODER_AGENT_TOKEN_FILE` environment variable points to.
If neither variable is set, the agent exits with an error.

Token authentication works on any platform.

### Instance identity authentication

With instance identity, you don't pass a token to the compute resource.
The agent sends the cloud's signed instance identity to the Coder server, and the server exchanges it for a session token.
The server accepts the exchange only if the instance belongs to an agent in the workspace's latest build.
Each cloud vendor documents its instance identity: [Google Cloud](https://cloud.google.com/compute/docs/instances/verifying-instance-identity), [AWS](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instance-identity-documents.html), and [Azure](https://learn.microsoft.com/en-us/azure/virtual-machines/instance-metadata-service).

Coder associates the instance with the agent automatically when the template contains one of these resource types:

| Resource type                     | Attribute that Coder reads as the instance ID |
|-----------------------------------|-----------------------------------------------|
| `google_compute_instance`         | `instance_id`                                 |
| `aws_instance`                    | `id`                                          |
| `aws_spot_instance_request`       | `spot_instance_id`                            |
| `azurerm_linux_virtual_machine`   | `virtual_machine_id`                          |
| `azurerm_windows_virtual_machine` | `virtual_machine_id`                          |

For any other resource type, use `coder_agent_instance`.

If more than one agent uses the same instance, set the `CODER_AGENT_NAME` environment variable for each agent to that agent's name, so the server can tell the agents apart.

### The coder_agent_instance resource

The [`coder_agent_instance`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent_instance) resource associates an instance ID with an agent for instance identity authentication.
It has two required arguments:

| Argument      | Description                                                 |
|---------------|-------------------------------------------------------------|
| `agent_id`    | The `id` of the `coder_agent` resource                      |
| `instance_id` | The instance identifier of the provisioned compute resource |

A change to either argument replaces the resource.
Coder applies the association only when the agent's `auth` is an instance identity type, and ignores it when `auth` is `token`.
An ID that you set with `coder_agent_instance` takes precedence over the automatic association.

```tf
resource "coder_agent" "main" {
  os   = "linux"
  arch = "amd64"
  auth = "google-instance-identity"
}

resource "coder_agent_instance" "main" {
  agent_id    = coder_agent.main.id
  instance_id = "<instance ID of the compute resource>"
}
```

## Coder provider resources and data sources

This table maps each resource and data source in the Coder Terraform provider to the feature it drives.
For every attribute, refer to the provider's documentation on the Terraform Registry.

### Resources

| Resource               | What it drives                                                                                                      | Learn more                                                                     | Provider docs                                                                                                    |
|------------------------|---------------------------------------------------------------------------------------------------------------------|--------------------------------------------------------------------------------|------------------------------------------------------------------------------------------------------------------|
| `coder_agent`          | The workspace agent: its connection, built-in apps, startup and shutdown scripts, metadata, and resource monitoring | [Agents and startup](./extending-templates/agents/index.md)                    | [coder_agent](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent)                   |
| `coder_agent_instance` | The instance ID for instance identity authentication                                                                | [The coder_agent_instance resource](#the-coder_agent_instance-resource)        | [coder_agent_instance](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent_instance) |
| `coder_app`            | Apps that users open from the workspace                                                                             | [Apps and ports](./extending-templates/apps/index.md)                          | [coder_app](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app)                       |
| `coder_script`         | Scripts that the agent runs on start, on stop, or on a schedule                                                     | [Agents and startup](./extending-templates/agents/index.md)                    | [coder_script](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/script)                 |
| `coder_env`            | Environment variables in the workspace                                                                              | [Environment variables](./extending-templates/agents/environment-variables.md) | [coder_env](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/env)                       |
| `coder_metadata`       | Details that the dashboard shows for a resource                                                                     | [Resource metadata](./extending-templates/resources/resource-metadata.md)      | [coder_metadata](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/metadata)             |
| `coder_devcontainer`   | Dev Containers that the agent knows about and tries to start                                                        | [Dev Containers](./extending-templates/devcontainers.md)                       | [coder_devcontainer](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/devcontainer)     |
| `coder_external_agent` | An agent that you run on infrastructure that Coder doesn't provision (Premium)                                      | [External workspaces](./managing-templates/external-workspaces.md)             | [coder_external_agent](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/external_agent) |
| `coder_ai_task`        | Coder Tasks (deprecated)                                                                                            | [Templates for AI agents](./ai-agents.md)                                      | [coder_ai_task](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/ai_task)               |

### Data sources

| Data source              | What it drives                                                                     | Learn more                                                                                 | Provider docs                                                                                                           |
|--------------------------|------------------------------------------------------------------------------------|--------------------------------------------------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------|
| `coder_workspace`        | The build transition, `start_count`, and details about the workspace and prebuilds | [Resource persistence](./extending-templates/resources/resource-persistence.md)            | [coder_workspace](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace)               |
| `coder_workspace_owner`  | The owner's name, email, groups, roles, and other identity details                 | [Identity-aware parameters](./extending-templates/parameters/identity-aware-parameters.md) | [coder_workspace_owner](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace_owner)   |
| `coder_parameter`        | Options that users set for a workspace                                             | [Parameters](./extending-templates/parameters/index.md)                                    | [coder_parameter](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/parameter)               |
| `coder_workspace_preset` | Predefined sets of parameter values, and prebuilt workspaces                       | [Workspace presets](./extending-templates/parameters/workspace-presets.md)                 | [coder_workspace_preset](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace_preset) |
| `coder_external_auth`    | External services that users authenticate with before they create a workspace      | [External authentication](./extending-templates/auth/external-auth.md)                     | [coder_external_auth](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/external_auth)       |
| `coder_workspace_tags`   | Tags that select the provisioners for a workspace's builds                         | [Workspace tags](./extending-templates/workspace-tags.md)                                  | [coder_workspace_tags](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace_tags)     |
| `coder_script_order`     | Ordering constraints between `coder_script` resources                              | [Script ordering](./extending-templates/agents/script-ordering.md)                         | [coder_script_order](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/script_order)         |
| `coder_provisioner`      | The operating system and architecture of the provisioner that runs the build       | [Write a template from scratch](./template-from-scratch.md)                                | [coder_provisioner](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/provisioner)           |
| `coder_task`             | Coder Tasks (deprecated)                                                           | [Templates for AI agents](./ai-agents.md)                                                  | [coder_task](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/task)                         |

## Learn more

- [Create a template](./creating-templates.md)
- [Write a template from scratch](./template-from-scratch.md)
- [Starter templates](./starter-templates.md)
- [Extend templates](./extending-templates/index.md)
