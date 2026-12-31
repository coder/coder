---
title: API & session tokens
description: Manage authentication tokens for API access and configure session duration policies.
---

Users can generate tokens to make API requests on behalf of themselves.

## Short-Lived Tokens (Sessions)

The [Coder CLI](../../reference/cli/index.md) and [Backstage Plugin](https://github.com/coder/backstage-plugins) use short-lived token to authenticate.
To generate a short-lived session token on behalf of your account, visit the following URL: `https://coder.example.com/cli-auth`

### Retrieve the current session token

If you're already logged in with the CLI, you can retrieve your current session token for use in scripts and automation:

```sh
coder login token
```

This is useful for passing your session token to other tools:

```sh
export CODER_SESSION_TOKEN=$(coder login token)
```

### Session Durations

By default, sessions last 24&nbsp;hours and are automatically refreshed.
You can configure [`CODER_SESSION_DURATION`](../../reference/cli/server/index.md#--session-duration) to change the duration and [`CODER_DISABLE_SESSION_EXPIRY_REFRESH`](../../reference/cli/server/index.md#--disable-session-expiry-refresh) to configure this behavior.

## Long-Lived Tokens (API Tokens)

Users can create long lived tokens.
We refer to these as "API tokens" in the product.

### Generate a long-lived API token on behalf of yourself

Use a unique name for each token.

<div class="tabs">

#### UI

Visit your account settings in the top right of the dashboard or by navigating to `https://coder.example.com/settings/account`

Navigate to the tokens page in the sidebar and create a new token:

![Create an API token](../../images/admin/users/create-token.png)

#### CLI

Use the following command:

```sh
coder tokens create --name=my-token --lifetime=720h
```

See the help docs for [`coder tokens create`](../../reference/cli/tokens/create.md) for more info.

</div>

### Generate a long-lived API token on behalf of another user

You must have the `Owner` role to generate a token for another user.

As of Coder v2.17+, you can use the CLI or API to create long-lived tokens on behalf of other users.
Use the API for earlier versions of Coder.

<div class="tabs">

#### CLI

```sh
coder tokens create --name my-token --user <username>
```

See the full CLI reference for [`coder tokens create`](../../reference/cli/tokens/create.md)

#### API

Use our API reference for more information on how to [create token API key](../../reference/api/users.md#create-token-api-key)

</div>

### Set max token length

You can use the [`CODER_MAX_TOKEN_LIFETIME`](../../reference/cli/server/index.md#--max-token-lifetime) server flag to set the maximum duration for long-lived tokens in your deployment.

### Remove or expire a token

You can remove a token using the CLI or the API.
By default, `coder tokens remove` expires the token, (soft-delete):

```console
coder tokens remove <name|id>
```

Expired tokens can no longer be used for authentication and are hidden from token listings by default.
To include expired tokens, use the `--include-expired` flag:

```console
coder tokens list --include-expired
```

To hard-delete a token, use the `--delete` flag:

```console
coder tokens remove --delete <name|id>
```

Deleting the user that owns a token revokes every token that user holds at the same time.

## API Key Scopes

API key scopes allow you to limit the permissions of a token to specific operations.
By default, a token gets the scopes of the credential that creates it, which is `coder:all`, full access to all actions the user can perform, for a browser or `coder login` session.
For improved security, you can create tokens with limited scopes that restrict access to only the operations needed.

A token's scopes and allow list never exceed those of the token that creates it.
A token created with a scoped token inherits that token's scopes and allow list unless you name narrower ones, requesting more is rejected with a `403` response, and it expires no later than that token.

Scopes follow the format `resource:action`, where `resource` is the type of object (like `workspace`, `template`, or `user`) and `action` is the operation (like `read`, `create`, `update`, or `delete`).
You can also use wildcards like `workspace:*` to grant all permissions for a specific resource type.

<a id="creating-tokens-with-scopes"></a>

### Create tokens with scopes

You can specify scopes when creating a token using the `--scope` flag:

```sh
# Create a token that can only read workspaces
coder tokens create --name "readonly-token" --scope "workspace:read"

# Create a token with multiple scopes
coder tokens create --name "limited-token" --scope "workspace:read" --scope "template:read"
```

Common scope examples include:

- `workspace:read` - View workspace information
- `workspace:*` - Full workspace access (create, read, update, delete)
- `template:read` - View template information
- `api_key:read` - View API keys (useful for automation)
- `coder:application_connect` - Connect to workspace applications

AI Gateway accepts only tokens with the `coder:all`, `user:*`, or `user:read_personal` scope.
Refer to [AI Gateway token scopes](../../ai-governance/connect/auth.md#token-scopes).

For every scope a token can request, including the composite `coder:` scopes and the permissions each one grants, refer to the [API key scopes reference](../../reference/api-key-scopes.md).
Coder rejects any other scope name with a `400` response.

Coder accepts deprecated scope names for backward compatibility.
Refer to the [Deprecated scope names](../../reference/api-key-scopes.md#deprecated-scope-names) section of the API key scopes reference.

### Allow lists (advanced)

For additional security, you can combine scopes with allow lists to restrict tokens to specific resources.
Allow lists let you limit a token to only interact with particular workspaces, templates, or other resources by their universally unique identifier (UUID):

```sh
# Create a token limited to a specific workspace
coder tokens create --name "workspace-token" \
  --scope "workspace:read" \
  --allow "workspace:a1b2c3d4-5678-90ab-cdef-1234567890ab"
```

**Important:**
Allow lists are exclusive - the token can **only** perform actions on resources explicitly listed.
In the example above, the token can only read the specified workspace and cannot access any other resources (templates, organizations, other workspaces, and so on).
To maintain access to other resources, you must explicitly add them to the allow list:

```sh
# Token that can read one workspace AND access templates and user info
coder tokens create --name "limited-token" \
  --scope "workspace:read" --scope "template:*" --scope "user:read" \
  --allow "workspace:a1b2c3d4-5678-90ab-cdef-1234567890ab" \
  --allow "template:*" \
  --allow "user:*" \
  ... etc
```
