---
title: Environment variables
description: Inject environment variables into Coder workspaces using the coder_env Terraform resource.
---

Use the [`coder_env`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/env) resource to inject environment variables into your workspace agents.
This is useful for configuring tools, setting paths, and passing configuration to development environments.

## Basic usage

```tf
resource "coder_agent" "dev" {
  os   = "linux"
  arch = "amd64"
}

resource "coder_env" "go_path" {
  agent_id = coder_agent.dev.id
  name     = "GOPATH"
  value    = "/home/coder/go"
}
```

Each `coder_env` resource sets a single environment variable on the specified agent.
You can define multiple `coder_env` resources targeting the same agent.

## Merge strategies

When multiple `coder_env` resources define the same variable name, use the `merge_strategy` attribute to control how values are combined:

| Strategy              | Behavior                                                                                                     |
|-----------------------|--------------------------------------------------------------------------------------------------------------|
| `replace` _(default)_ | Last value wins. Backward compatible.                                                                        |
| `append`              | Appends to the existing value with `:` separator.                                                            |
| `prepend`             | Prepends to the existing value with `:` separator.                                                           |
| `error`               | Fails the build if an earlier `coder_env` resource already set the variable. Refer to [Ordering](#ordering). |

The `append` and `prepend` strategies use `:` as a separator, which matches the convention for `PATH`-style variables on Unix systems.

### Merges and the host environment

`merge_strategy` only combines values across `coder_env` resources in the same template.
It does not know about the value already set by the workspace's image or host, such as the base `PATH`.
An `append` or `prepend` builds its value from `coder_env` resources alone, and that value replaces whatever the host had set for that variable.

To extend a variable that the host already sets, reference it directly in one of the values (for example, `$PATH`), so the agent expands it against the real environment at startup.
Only one resource in the chain needs the reference.
The rest can use plain values.
The next example covers this.

### Example: Appending to PATH

Multiple `coder_env` resources can each add directories to `PATH`.
Reference `$PATH` in one of them to keep the host's original directories:

```tf
resource "coder_agent" "dev" {
  os   = "linux"
  arch = "amd64"
}

resource "coder_env" "path_cuda" {
  agent_id       = coder_agent.dev.id
  name           = "PATH"
  value          = "$PATH:/usr/local/cuda/bin"
  merge_strategy = "append"
}

resource "coder_env" "path_go" {
  agent_id       = coder_agent.dev.id
  name           = "PATH"
  value          = "/usr/local/go/bin"
  merge_strategy = "append"
}

resource "coder_env" "path_rust_cargo" {
  agent_id       = coder_agent.dev.id
  name           = "PATH"
  value          = "/usr/local/cargo/bin"
  merge_strategy = "append"
}
```

This produces `PATH` with the host's original value, followed by `/usr/local/cuda/bin:/usr/local/go/bin:/usr/local/cargo/bin`.

### Example: Preventing duplicates

Use `error` to catch accidental duplicate definitions:

```tf
resource "coder_env" "editor" {
  agent_id       = coder_agent.dev.id
  name           = "EDITOR"
  value          = "vim"
  merge_strategy = "error"
}
```

If a `coder_env` resource that is processed earlier also sets `EDITOR`, the build fails with a `duplicate env var` error.
The check runs only when Coder processes the resource that has `merge_strategy = "error"`.
If another `coder_env` resource for `EDITOR` is processed later, its own merge strategy applies and the build does not fail.
To catch every duplicate, set `merge_strategy = "error"` on each `coder_env` resource for that variable.

## Ordering

When multiple `coder_env` resources set the same variable, they are processed in alphabetical order by their [Terraform resource address](https://developer.hashicorp.com/terraform/cli/state/resource-addressing).
In the previous `PATH` example, `coder_env.path_cuda` is processed first, then `coder_env.path_go`, then `coder_env.path_rust_cargo`, because that is their alphabetical order.
This is why only one resource in the chain needs the `$PATH` reference: the merged value is built as one string before it's expanded, so the reference works no matter where in the chain it appears.

## Agent env override

The `env` block inside a `coder_agent` resource always takes final precedence over any `coder_env` resources.
If both define the same variable, the `coder_agent` value wins regardless of `merge_strategy`.
This override happens after `coder_env` resources are merged, so `merge_strategy = "error"` does not trigger when the conflict is with the agent's `env` block (it only triggers when two `coder_env` resources define the same key):

```tf
resource "coder_agent" "dev" {
  os   = "linux"
  arch = "amd64"
  env = {
    PATH = "/usr/local/bin:/usr/bin:/bin"
  }
}

# This value is ignored because coder_agent.dev.env sets PATH directly.
resource "coder_env" "extra_path" {
  agent_id       = coder_agent.dev.id
  name           = "PATH"
  value          = "/home/coder/bin"
  merge_strategy = "append"
}
```

For the complete `coder_env` reference, refer to the [Coder Terraform provider documentation](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/env).

## Set the Git identity

To attribute commits to the workspace owner, set the Git identity variables from the [`coder_workspace_owner`](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/workspace_owner) data source.
The Coder starter templates set them in the agent's `env` block:

```tf
data "coder_workspace_owner" "me" {}

resource "coder_agent" "main" {
  arch = "amd64"
  os   = "linux"
  env = {
    GIT_AUTHOR_NAME     = coalesce(data.coder_workspace_owner.me.full_name, data.coder_workspace_owner.me.name)
    GIT_AUTHOR_EMAIL    = data.coder_workspace_owner.me.email
    GIT_COMMITTER_NAME  = coalesce(data.coder_workspace_owner.me.full_name, data.coder_workspace_owner.me.name)
    GIT_COMMITTER_EMAIL = data.coder_workspace_owner.me.email
  }
}
```

Git gives these variables precedence over Git configuration, so `git config user.name` doesn't change the identity while the template sets them.
In a shared workspace, every user commits as the owner.
For details, refer to [Git identity and credentials](../../../workspaces/share.md#git-identity-and-credentials).

To let users manage their own Git configuration, for example with [dotfiles](../../../workspaces/personalize/dotfiles.md), leave these variables out.

## Variables the agent sets

The Coder agent sets these environment variables for every command it runs, including scripts and SSH sessions:

| Variable                        | Value                                            |
|---------------------------------|--------------------------------------------------|
| `CODER`                         | `true`                                           |
| `CODER_WORKSPACE_NAME`          | Name of the workspace                            |
| `CODER_WORKSPACE_OWNER_NAME`    | Username of the workspace owner                  |
| `CODER_WORKSPACE_AGENT_NAME`    | Name of the agent                                |
| `CODER_WORKSPACE_ID`            | ID of the workspace                              |
| `CODER_WORKSPACE_BUILD_ID`      | ID of the workspace build that created the agent |
| `CODER_WORKSPACE_TEMPLATE_ID`   | ID of the workspace's template                   |
| `CODER_WORKSPACE_TEMPLATE_NAME` | Name of the workspace's template                 |

Template names are unique only within an organization, and a template can be renamed.
To identify a template reliably, use `CODER_WORKSPACE_TEMPLATE_ID`.

After a template, workspace, or user is renamed, commands that are already running keep the old name until the workspace restarts.
New commands get the new name once the agent reconnects to Coder (for example, after a workspace restart).

A `coder_env` resource or the agent's `env` block that sets one of these variables overrides its value.
