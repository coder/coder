---
title: External authentication
description: Require users to link Git providers and other OAuth 2.0 services in your template, and use their tokens in the workspace.
---

As a template author, you can require users to link an account, such as GitHub or GitLab, before they create a workspace.
The workspace then uses the user's token for Git operations and other tools, so developers don't need to copy credentials into the workspace.

External authentication uses OAuth 2.0 applications that your Coder administrator configures on the deployment.
Each provider has an ID, which the administrator sets with `CODER_EXTERNAL_AUTH_<N>_ID`.
For the deployment setup, refer to [External authentication](../../../admin/external-auth.md).

## Require a provider in a template

To require a provider, add a [`coder_external_auth`](https://registry.terraform.io/providers/coder/coder/latest/docs/data-sources/external_auth) data source whose `id` matches the provider's ID:

```tf
data "coder_external_auth" "github" {
  # Matches CODER_EXTERNAL_AUTH_<N>_ID on the deployment.
  id = "primary-github"
}
```

When a user creates a workspace from the dashboard, Coder shows a **Login with** button for each provider that the user hasn't linked.
The user can't create the workspace until they link every required provider.
With `coder create`, the CLI prints the URL for each required provider and waits until the user links it.

![Git authentication in template](../../../images/admin/git-auth-template.png)

If the template declares an `id` that the deployment doesn't configure, the template import fails with an `external auth provider "<id>" is not configured` error.

### coder_external_auth attributes

| Attribute      | Type   | Required | Description                                                                         |
|----------------|--------|----------|-------------------------------------------------------------------------------------|
| `id`           | string | Yes      | The ID of an external auth provider that the deployment configures.                 |
| `optional`     | bool   | No       | Whether users can skip linking the provider when they create or update a workspace. |
| `access_token` | string | Computed | The user's access token for the provider, which Terraform marks as sensitive.       |

## Make a provider optional

Set `optional = true` when the workspace can start without the provider:

```tf
data "coder_external_auth" "gitlab" {
  id       = "primary-gitlab"
  optional = true
}
```

Users can then create or update the workspace without linking the provider.
If the user hasn't linked it, `access_token` is an empty string, so check for that before you use it.

In a startup script, you can check whether the user is linked with `coder external-auth access-token`:

```shell
#!/usr/bin/env sh

OUTPUT=$(coder external-auth access-token primary-gitlab)
if [ $? -eq 0 ]; then
  echo "Authenticated with GitLab"
else
  echo "Please authenticate with GitLab:"
  echo "$OUTPUT"
fi
```

## Use the token in the workspace

The workspace can get the token in three ways.
They differ in whether the token stays fresh while the workspace runs.

| Method                              | Token refreshes while the workspace runs |
|-------------------------------------|------------------------------------------|
| [Git over HTTPS](#git-over-https)   | Yes                                      |
| [Coder CLI](#coder-cli)             | Yes                                      |
| [Terraform value](#terraform-value) | No                                       |

### Git over HTTPS

You should let Git get the token through Coder, because it needs no extra template code and the token stays fresh.

The workspace agent sets the `GIT_ASKPASS` environment variable to the Coder binary in every workspace.
When a Git operation over HTTPS needs credentials, Coder returns the user's token for that Git host.
If the user hasn't linked the provider, Coder prints a URL for the user to authenticate.

Git operations that use SSH URLs, such as `git@github.com:org/repo.git`, use the user's Coder SSH key instead.
Refer to [SSH authentication](../../../admin/external-auth.md#ssh-authentication).

When the deployment configures at least one Git provider, the agent also updates the machine settings of VS Code-based IDEs in the workspace.
It sets `git.useIntegratedAskPass` and `github.gitAuthentication` to `false`, so these IDEs use Coder's `GIT_ASKPASS` helper instead of their own Git sign-in.
The agent only adds these settings when they aren't already set, so a template or module can override them.
The agent writes them for code-server, VS Code Server, VS Code Insiders, Cursor, Windsurf, and VSCodium.

### Coder CLI

Run [`coder external-auth access-token`](../../../reference/cli/external-auth/access-token.md) inside the workspace to print a fresh token for a provider:

```shell
coder external-auth access-token primary-github
```

The command exits with code 0 and prints the token when the user is linked.
Otherwise, it exits with code 1 and prints the URL to authenticate.
Use `--extra <field>` to print a field from the token's extra properties, or `--output json` to print the full token response.

### Terraform value

Use `access_token` when a tool needs the token in an environment variable or a file:

```tf
data "coder_external_auth" "github" {
  id = "primary-github"
}

resource "coder_env" "github_token" {
  agent_id = coder_agent.main.id
  name     = "GITHUB_TOKEN"
  value    = data.coder_external_auth.github.access_token
}
```

Coder refreshes the token when the workspace builds and passes it to Terraform.
The value doesn't change until the next build, so it can expire while the workspace runs.
For long-running workspaces, call `coder external-auth access-token` when the tool needs the token.

## Use multiple providers

> [!NOTE]
> Configuring more than one external authentication provider on a deployment is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Declare one `coder_external_auth` data source for each provider that the template needs:

```tf
data "coder_external_auth" "github" {
  id = "primary-github"
}

data "coder_external_auth" "github_enterprise" {
  id       = "secondary-github"
  optional = true
}
```

Each provider gets its own button when the user creates a workspace.

### Token selection for Git

`GIT_ASKPASS` tells Coder which Git host an operation is for, but not which provider to use.
The providers that your template declares decide which token Git receives:

1. Coder looks for the declared provider whose host pattern matches the Git host.
1. If none of the declared providers match, and all of them are configured on the deployment, Coder matches the host against every provider on the deployment.

The second step also applies when the template declares no providers.
It keeps hosts that the template never declares reachable from the workspace.

Coder refuses the request instead of guessing in two cases:

- Two or more declared providers match the same host.
- None of the declared providers match the host, and one of them is missing from the deployment configuration.

In both cases, Git falls back to its own credential behavior, so it prompts for credentials or fails.
To pick a provider explicitly, call `coder external-auth access-token <id>` in your startup script.
For the full rules and the administrator's fixes, refer to [When Coder can't resolve a single provider](../../../admin/external-auth.md#when-coder-cant-resolve-a-single-provider).

## Learn more

- [External authentication](../../../admin/external-auth.md) for provider configuration on the deployment.
- [Provider authentication](./provider-authentication.md) for the credentials that Terraform uses to create workspace resources.
- [Share workspaces](../../../workspaces/share.md#git-identity-and-credentials) for how Git uses the owner's tokens when a workspace is shared.
