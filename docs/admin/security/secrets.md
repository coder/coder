---
title: Secrets
description: Learn the recommended ways to get secrets into your Coder workspaces securely.
---

Coder is open-minded about how you get your secrets into your workspaces.
For more information about how to use secrets and other security tips, visit our guide to [security best practices](security-best-practices.md#secrets).

Use this guide to configure how templates make secrets available to Coder workspaces.
To authenticate workspace provisioners with Coder, see the <a href="../../install/operate/provisioners/index.md#authentication">provisioners documentation</a>.
For secret values that developers manage themselves, see [User secrets](../../workspaces/user-secrets.md).

## Before you begin

Your first attempt to use secrets with Coder should be your local method.
You can do everything you can locally and more with your Coder workspace, so whatever workflow and tools you already use to manage secrets can be brought over.

Often, this workflow is simply:

1. Give your users their secrets in advance
1. Your users write them to a persistent file after they've built their workspace

> [!WARNING]
> [Template parameters](../../templates/extending-templates/parameters/index.md) are a dangerous way to accept secrets.
> Coder shows parameter values in cleartext throughout the product.
> Assume anyone with view access to a workspace can also see its parameters.

## SSH Keys

Coder generates SSH key pairs for each user.
This can be used as an authentication mechanism for git providers or other tools.
Within workspaces, git will attempt to use this key within workspaces via the `$GIT_SSH_COMMAND` environment variable.
To choose the key type that Coder generates, refer to [Change the SSH key algorithm](../external-auth.md#change-the-ssh-key-algorithm).

Users can view their public key in their account settings:

![SSH keys in account settings](../../images/ssh-keys.png)

> [!NOTE]
> SSH keys are fetched only when SSH is invoked.
> For the duration of the SSH connection, the key is written to a temporary file, which is removed after SSH exits.
> On Linux and macOS, the file is created with owner-only permissions (0600) in the operating system's temporary directory.
> The key is not stored persistently.

## User secrets

User secrets are developer-managed values that Coder injects at workspace start.
If a user secret targets the same environment variable name or file path as a template-provided variable or file, Coder injects the user secret into that workspace.
A secret can be disabled, in which case it is stored but not injected until it is re-enabled.
User secret values are covered by [Database Encryption](./database-encryption.md) when it is enabled.
See the [User secrets guide](../../workspaces/user-secrets.md).

## Workspace secrets

Workspace secrets are per-workspace values supplied on the workspace create or workspace build API request instead of as template parameters.
They are meant for automation that provisions workspaces on a user's behalf and needs to hand the workspace a credential without exposing it as a parameter.

Unlike parameters, workspace secrets are never sent to the provisioner, so they do not appear in build parameters, Terraform state, template insights, or metrics.
Coder delivers them only through the workspace agent, the same way as user secrets, and they cannot be read back through the API.

## Dynamic Secrets

Dynamic secrets are attached to the workspace lifecycle and automatically injected into the workspace.
With a little bit of up front template work, they make life simpler for both the end user and the security team.

This method is limited to [services with Terraform providers](https://registry.terraform.io/browse/providers), which excludes obscure API providers.

Dynamic secrets can be implemented in your template code like so:

```tf
resource "twilio_iam_api_key" "api_key" {
  account_sid   = "ACXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX"
  friendly_name = "Test API Key"
}

resource "coder_agent" "main" {
  # ...
  env = {
    # Let users access the secret via $TWILIO_API_SECRET
    TWILIO_API_SECRET = "${twilio_iam_api_key.api_key.secret}"
  }
}
```

A catch-all variation of this approach is dynamically provisioning a cloud service account (for example, [GCP](https://registry.terraform.io/providers/hashicorp/google/latest/docs/resources/google_service_account_key#private_key)) for each workspace and then making the relevant secrets available via the cloud's secret management system.

<a id="displaying-secrets"></a>

## Display secrets

While you can inject secrets into the workspace via environment variables, you can also show them in the Workspace UI with [`coder_metadata`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/metadata).

![Secrets UI](../../images/admin/secret-metadata.PNG)

Can be produced with

```tf
resource "twilio_iam_api_key" "api_key" {
  account_sid   = "ACXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX"
  friendly_name = "Test API Key"
}


resource "coder_metadata" "twilio_key" {
  resource_id = twilio_iam_api_key.api_key.id
  item {
    key   = "Username"
    value = "Administrator"
  }
  item {
    key       = "Password"
    value     = twilio_iam_api_key.api_key.secret
    sensitive = true
  }
}
```

## Secrets Management

For more advanced secrets management, you can use a secrets management tool to store and retrieve secrets in your workspace.
For example, you can use [HashiCorp Vault](https://www.vaultproject.io/) to inject secrets into your workspace.

Refer to our [HashiCorp Vault Integration](../integrations/vault.md) guide for more information on how to integrate HashiCorp Vault with Coder.

## Next steps

- [Security - best practices](security-best-practices.md)
