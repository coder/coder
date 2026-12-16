---
title: MCP servers
description: Configure external MCP servers that provide additional tools for agent chat sessions.
---

Organization admins can register external Model Context Protocol (MCP) servers that provide additional tools for agent chat sessions.
Each organization has its own set of MCP servers, and chats only offer servers from the chat's organization.
Configured servers are injected into or offered to users during chat depending on the availability policy.

This feature is accessible at **Admin settings** > **AI** > **Coder Agents** > **MCP servers** (`/ai/settings/mcp-servers`).
In multi-organization deployments, use the organization picker to choose which organization's servers to manage.
The server list shows the picker when you can access more than one organization's servers.
The add and update views always show the target organization, as a read-only field when only one organization is available.

## Add an MCP server

1. Navigate to **Admin settings** > **AI** > **Coder Agents** > **MCP servers**.
1. Select **Add server**.
1. Fill in the configuration fields described below.
1. Select **Save**.

### Identity

| Field          | Required | Description                                                                                       |
|----------------|----------|---------------------------------------------------------------------------------------------------|
| `display_name` | Yes      | Human-readable name shown to users in chat.                                                       |
| `slug`         | Yes      | URL-safe identifier, auto-generated from display name. It must be unique within the organization. |
| `description`  | No       | Brief summary of what the server provides.                                                        |
| `icon_url`     | No       | Emoji or image URL displayed alongside the server name.                                           |

### Connection

| Field       | Required | Description                                     |
|-------------|----------|-------------------------------------------------|
| `url`       | Yes      | The MCP server endpoint URL.                    |
| `transport` | Yes      | Transport protocol. `streamable_http` or `sse`. |

### Availability

| Field                   | Required | Description                                                                                                                         |
|-------------------------|----------|-------------------------------------------------------------------------------------------------------------------------------------|
| `enabled`               | No       | Master toggle. Disabled servers are hidden from non-admin users.                                                                    |
| `availability`          | Yes      | Controls how the server appears in chat sessions. See [Availability policies](#availability-policies).                              |
| `model_intent`          | No       | When enabled, requires the model to describe each tool call's purpose in natural language, shown as a status label in the UI.       |
| `forward_coder_headers` | No       | When enabled, forwards Coder identity headers on every outgoing MCP request. See [Coder identity headers](#coder-identity-headers). |

#### Availability policies

| Policy        | Behavior                                                                                                                |
|---------------|-------------------------------------------------------------------------------------------------------------------------|
| `force_on`    | Injected into every chat whose owner has access control list (ACL) access to the server. No opting out.                 |
| `default_on`  | Pre-selected in new chats. Users can opt out.                                                                           |
| `default_off` | Available in the chat's **MCP servers** list but users must opt in. An OAuth2 server is listed after the user connects. |

## Authentication

Each MCP server uses one of five authentication modes.
When you create a server or change its auth type, Coder clears the fields that the selected type doesn't use.

OAuth2 client secrets, API keys, and custom headers are never returned in API responses.
Boolean flags indicate whether each value is set.

### None

No credentials are sent.
Use this for servers that do not require authentication.

### OAuth2

Per-user authorization.
The administrator configures the OAuth2 client, and each user independently completes the authorization flow.

The `oauth2_client_registration` field sets how Coder gets the OAuth2 client:

| Value               | Description                                                                                                                                                                                                                                                                                                      |
|---------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `dynamic`           | Coder discovers the provider and registers a client for the MCP server URL with Dynamic Client Registration, or uses a Client ID Metadata Document when the provider offers no registration. Coder sets the client ID, the client secret when the provider issues one, the authorization URL, and the token URL. |
| `metadata_document` | Coder discovers the provider and identifies itself with an OAuth Client ID Metadata Document, also when the provider offers Dynamic Client Registration. The client ID is the URL of the document, and the client has no secret.                                                                                 |
| `manual`            | You register a client with the provider and enter its details.                                                                                                                                                                                                                                                   |

`dynamic` and `metadata_document` are the automatic methods.
The stored value is the method you chose, so a later registration, such as after a server URL change, uses the same method.
When a request sets the server URL or an authentication field but omits `oauth2_client_registration`, an automatic configuration keeps its method.
Otherwise, Coder uses `dynamic` if `oauth2_client_id`, `oauth2_auth_url`, and `oauth2_token_url` are all empty, and keeps the current value, or uses `manual` for a new server.

**Manual registration**: provide all three fields together:

| Field              | Description                 |
|--------------------|-----------------------------|
| `oauth2_client_id` | OAuth2 client ID.           |
| `oauth2_auth_url`  | Authorization endpoint URL. |
| `oauth2_token_url` | Token endpoint URL.         |

Optional fields:

| Field                   | Description                                                                   |
|-------------------------|-------------------------------------------------------------------------------|
| `oauth2_client_secret`  | OAuth2 client secret.                                                         |
| `oauth2_scopes`         | Space-separated list of scopes.                                               |
| `oauth2_revocation_url` | Token revocation endpoint URL, as defined in Request for Comments (RFC) 7009. |
| `oauth2_resource`       | Resource indicator Uniform Resource Identifier (URI), as defined in RFC 8707. |

The revocation endpoint must use HTTPS.
Loopback URLs can use HTTP for local development and tests.

When `oauth2_resource` is set, Coder sends it as the RFC 8707 `resource` parameter on authorization, token, and refresh requests.
The value must be an absolute URI without a fragment or user information.
A manual configuration sends no `resource` parameter unless you set this field.
Leave it empty for providers that reject the parameter, such as Microsoft Entra ID.

**Automatic registration**:
Coder discovers the provider and gets a client in this order:

1. RFC 9728: Protected Resource Metadata
1. RFC 8414: Authorization Server Metadata
1. RFC 7591: Dynamic Client Registration, or a Client ID Metadata Document

With `dynamic`, Coder uses Dynamic Client Registration when the authorization server metadata has a `registration_endpoint`.
Otherwise, Coder uses a Client ID Metadata Document when the metadata sets `client_id_metadata_document_supported` and the Coder access URL is a public HTTPS URL, which means its host is not `localhost` or an IP address in a private, loopback, link-local, or other special-use range.
With `metadata_document`, Coder uses the document whenever the metadata sets `client_id_metadata_document_supported`, even if the metadata also has a `registration_endpoint`.
If the metadata doesn't set it, or the access URL isn't a public HTTPS URL, the request fails with `400 Bad Request` and Coder doesn't fall back to Dynamic Client Registration.
Coder doesn't resolve the access URL host name.
If the authorization server can't reach that host, for example on a private network, users can't connect, so use `dynamic` with a provider that offers Dynamic Client Registration, or register a client manually.
Coder serves the document without authentication at `<access URL>/api/experimental/mcp/servers/<server ID>/oauth2/client-metadata.json`, which is also the client ID.
It serves the document as long as the client ID of the configuration is that URL, also after you change the configuration to `manual`.
An authorization server that supports only Client ID Metadata Documents fails registration when the access URL is not a public HTTPS URL.
If you change the host of the access URL, save the server again with a new registration, as described below, so that the client ID points to the new host.

Discovery sets `oauth2_scopes` to the `scopes_supported` of the RFC 8414 metadata, and records its `revocation_endpoint` when the metadata advertises one.
It sets `oauth2_resource` to the Protected Resource Metadata `resource` that matches the MCP server URL.
When none matches, it uses the server URL with the scheme and host lowercased and any user information or fragment removed.
When a request registers a client, a new, non-empty value for `oauth2_scopes`, `oauth2_revocation_url`, or `oauth2_resource` in the same request overrides the discovered value.
A value that the request repeats unchanged doesn't override it.

Coder registers a new client when you save an automatic configuration that has no client for its server URL and method.
Registration happens when you:

- Create the server.
- Change the auth type to OAuth2.
- Change `oauth2_client_registration` to `dynamic` or `metadata_document` from another value.
  A change from `dynamic` to `metadata_document` drops the registered client ID and client secret.
- Change the server URL.

If discovery or registration fails, the request fails and the server doesn't change.
If the server changes while Coder registers the client, the request fails with `409 Conflict`.
Send the request again.
To register a new client for the same server URL, set `oauth2_client_registration` to `manual`, then set it to `dynamic` in a second request.

Coder owns the client ID, client secret, authorization URL, and token URL of an automatic configuration.
A request can leave these fields empty or repeat their stored values, and Coder ignores them.
A request that sets one of them to another value fails unless it also sets `oauth2_client_registration` to `manual`.
When you change a configuration to `manual`, Coder keeps the registered client.

Servers whose client Coder registered automatically before the `oauth2_client_registration` field existed have the field set to `manual`.
A change to their server URL keeps their client.
To register a new client, set `oauth2_client_registration` to `dynamic`.

Users connect their own accounts in **Agents** > **Settings** > **MCP connections**, through a popup that redirects through the OAuth2 provider.
Refer to [Connect to MCP servers](../extending-agents.md#connect-to-mcp-servers) for the steps users follow.
Tokens are stored per-user and refreshed automatically.
Changing the server URL, authentication type, `oauth2_client_id`, `oauth2_token_url`, `oauth2_revocation_url`, or `oauth2_resource` deletes every user's stored token, so users must connect again.
A new automatic registration replaces `oauth2_client_id`, so it also deletes every user's stored token.
Users can disconnect in **MCP connections** or through the API to remove stored tokens.
When a revocation endpoint is configured, disconnecting also asks the provider to revoke the token (RFC 7009).
Provider revocation is best-effort: the stored token is always deleted from Coder, and the disconnect response reports whether provider revocation succeeded via `token_revoked` and `token_revocation_error`.

### API key

A static key sent as a header on every request.

| Field            | Required | Description                          |
|------------------|----------|--------------------------------------|
| `api_key_header` | Yes      | Header name (e.g., `Authorization`). |
| `api_key_value`  | Yes      | Secret value sent in the header.     |

### Custom headers

Arbitrary key-value header pairs sent on every request.
At least one header is required when this mode is selected.

### User OIDC Identity

Forwards the calling user's OpenID Connect (OIDC) access token (stored in `user_links.oauth_access_token`) to the MCP server as an `Authorization: Bearer <token>` header.
The token is refreshed transparently before each request if it has expired or is close to expiring.

No admin-configurable fields.
No per-user connect step.

**Limitation**:
this auth mode only works for users who authenticated to Coder via OIDC.
Users who logged in with password or GitHub will see requests sent without an authorization header, and the upstream MCP server is expected to respond with 401.

## Tool governance

Control which tools from a server are available in chat:

| Field             | Description                                                                           |
|-------------------|---------------------------------------------------------------------------------------|
| `tool_allow_list` | If non-empty, only the listed tool names are exposed. An empty list allows all tools. |
| `tool_deny_list`  | Listed tool names are always blocked, even if they appear in the allow list.          |

## Tool results

A tool result can include an image or a PDF, and the model receives it as a file.
The model receives at most one image or PDF from each tool result.
Models from the Azure OpenAI and Google providers don't receive PDFs.
If the model can't accept a file's type or size, the model receives a short note in place of the file.

## Coder identity headers

MCP servers configured with `forward_coder_headers = true` receive Coder identity headers on every outgoing request.
When the server config has a signing secret, Coder also signs the request body and the effective identity header values.

| Header                        | Description                                                                               |
|-------------------------------|-------------------------------------------------------------------------------------------|
| `X-Coder-Owner-Id`            | Coder user who owns the chat that issued the tool call.                                   |
| `X-Coder-Chat-Id`             | Top-level parent chat ID. For root chats, this is the chat's own ID.                      |
| `X-Coder-Subchat-Id`          | Subchat ID. This header is absent for root chats.                                         |
| `X-Coder-Workspace-Id`        | Workspace associated with the chat. This header is absent when the chat has no workspace. |
| `X-Coder-Signature-Timestamp` | Unix timestamp in seconds used to limit replay.                                           |
| `X-Coder-Signature`           | Request signature in the form `v1=<lowercase hexadecimal HMAC-SHA256>`.                   |

Coder sends the same identity headers to large language model (LLM) providers, so a first-party MCP server can correlate a tool call with the originating chat.

### Configure request signing

Enable **Forward Coder identity headers** and enter a **Signing secret** under **Behavior**.
Generate a strong random secret, for example with `openssl rand -hex 32`, and configure the same secret on the MCP server.
Use the hexadecimal text as the HMAC key, not the decoded bytes.
Without a secret, forwarding remains unsigned.

The existing create and update APIs accept `signing_secret`.
Coder never returns it.
Responses expose only `has_signing_secret`.
Omitting it in an update preserves the stored value.
An explicit empty string clears it.
In the UI, leaving the secret field unchanged or blank preserves the existing secret.

> [!WARNING]
> Coordinate secret changes with the MCP server.
> Requests fail verification when Coder and the MCP server use different secrets.

### Signature format

Coder builds this canonical string from the outgoing request.
The lines use `\n` separators with no trailing newline:

```txt
v1
<timestamp from X-Coder-Signature-Timestamp>
<HTTP method, uppercase>
<request path including query, for example /api/mcp?x=1>
<lowercase hexadecimal SHA-256 of the exact request body bytes>
owner=<value of X-Coder-Owner-Id>
chat=<value of X-Coder-Chat-Id>
subchat=<value of X-Coder-Subchat-Id>
workspace=<value of X-Coder-Workspace-Id>
```

An absent identity header contributes an empty value after the equals sign.
A request without a body uses the SHA-256 hash of the empty byte string.
Coder sets `X-Coder-Signature` to `v1=` followed by the lowercase hexadecimal HMAC-SHA256 of the canonical string, keyed with the server's signing secret.
The `v1=` prefix identifies the signing algorithm version.

If an auth header for the configured `auth_type` collides with an identity header, the auth header wins.
Coder signs the effective header value that the request sends.

### Verify signatures

The receiver must hash the raw request body before JSON parsing or other transformations.
Use the raw request target, including its leading slash and query string, in the canonical string.
Receivers MUST use constant-time comparison for the signature.
Receivers MUST treat the identity headers as trustworthy only after signature verification succeeds.
Reject requests when the timestamp differs from the receiver's current time by more than 300&nbsp;seconds.
This timestamp window is the `v1` replay bound because `v1` has no nonce or replay cache.

Because the identity headers disclose chat identity, **Forward Coder identity headers** is off by default.
Enable it only for first-party or trusted internal MCP servers.

## Permissions

| Action                               | Required role                     |
|--------------------------------------|-----------------------------------|
| Create, update, or delete            | Organization admin                |
| View enabled servers                 | Member granted through ACL        |
| OAuth2 connect                       | Member granted through ACL        |
| OAuth2 connect for a service account | Owner or User Admin               |
| OAuth2 disconnect                    | Token owner, Owner, or User Admin |
| Manage ACLs                          | Organization admin                |

An Owner, or a User Admin who can view the server, can connect a server for a [service account](../../admin/users/headless-auth.md) through the API: `POST /api/v2/organizations/{organization}/members/{user}/mcp-servers/{id}/oauth2/connect`, where `{user}` is the service account.
The service account must be able to view the server, which [access control](#access-control) decides.
Otherwise, the request returns a 400 status code.
Open the `url` from the response in a browser that is logged in to Coder as the user who sent the request.
The browser goes to the OAuth2 provider, and the service account gets the access of the provider account that logs in there.
Finish the flow within 10&nbsp;minutes of the request.
If the flow takes longer, send the request again.

Disconnect only needs a valid session: users removed from the ACL or the organization can still delete their stored token and revoke the provider grant.
An Owner, or a User Admin who can view the server, can remove an organization member's stored token through the API: `DELETE /api/v2/organizations/{organization}/members/{user}/mcp-servers/{id}/oauth2/disconnect`.

Members only see enabled servers in their own organizations.
Sensitive fields such as API keys and client secrets are redacted in API responses.

Users with access to an organization's MCP servers can open the **MCP servers** settings page.
Coder enables the edit controls for the users who can manage the selected organization's servers.
Only deployment administrators can add or update a server that uses **User OIDC Identity** authentication.

Refer to [Organization scope](./organizations.md) for the organization scope of MCP servers and the upgrade behavior.

### Access control

Each server has a group and user ACL that controls which members can see and use it.
New servers grant read access to the organization's **Everyone** group, so all members have access by default.
Members with MCP server share permission can open **Server actions** > **Manage permissions** to remove the Everyone entry and grant specific groups or users instead.
They can also manage the ACL through the API (`GET`/`PATCH /api/v2/organizations/{organization}/mcp-servers/{id}/acl`).
ACL management is available in all editions and does not require a Premium license.
ACL changes are recorded in the audit log.

Revoking access stops a member from newly selecting the server in any chat, but chats that already have the server selected keep using it, the same way existing workspaces keep running after template access is revoked.
To cut off existing chats as well, disable or delete the server.

## Inline MCP servers (experimental)

> [!NOTE]
> This feature is experimental.
> Pin a release before broad rollout and review the release notes before upgrading.

### Enable the experiment

```sh
coder server --experiments=chat-inline-mcp-servers
```

Or set the environment variable:

```sh
CODER_EXPERIMENTS=chat-inline-mcp-servers
```

### What it does

A chat owner can declare up to five MCP servers inline on a chat through the API, by URL and headers, with no administrator registration.
Inline servers sit next to the organization-registered servers selected with `mcp_server_ids`.
On every turn, chatd connects to each declared server over streamable HTTP, calls `tools/list`, and offers the discovered tools to the model next to the built-in and organization-registered tools.

Declare servers on `POST /api/v2/chats`:

```json
{
  "organization_id": "...",
  "content": [{ "type": "text", "text": "Look up the order." }],
  "inline_mcp_servers": [
    {
      "slug": "orders",
      "url": "https://mcp.example.com/orders",
      "headers": { "Authorization": "Bearer ..." },
      "tool_allow_list": ["lookup_order"],
      "allow_in_subagents": false,
      "forward_coder_headers": false
    }
  ]
}
```

`POST /api/v2/chats/{chat}/messages` accepts the same field and replaces the chat's set before the turn runs.
Omit `inline_mcp_servers` to keep the current set.
Send `[]` to remove every server.
A server whose `slug` already exists keeps its `id`.
Only root chats accept `inline_mcp_servers`.
At the start of each turn, a subagent chat loads the root chat's current servers that have `allow_in_subagents` set to `true`.
A change to the root chat's set also applies to existing subagents on their next turn.
Plan mode does not limit the root chat's servers.
A subagent chat in plan mode gets none of them.

### Fields

| Field                   | Description                                                                                                                                                                           |
|-------------------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `slug`                  | 1 to 32 American Standard Code for Information Interchange (ASCII) letters, numbers, `_`, or `-`, starting with a letter or number. Unique within the chat. Prefixes every tool name. |
| `url`                   | Streamable HTTP MCP endpoint. Refer to [URL and header requirements](#url-and-header-requirements).                                                                                   |
| `headers`               | Up to 16 HTTP headers sent on every request. This is the only credential mechanism.                                                                                                   |
| `tool_allow_list`       | Same semantics as [Tool governance](#tool-governance). Up to 64 names. Cannot be combined with `tool_deny_list`.                                                                      |
| `tool_deny_list`        | Same semantics as [Tool governance](#tool-governance). Up to 64 names. Cannot be combined with `tool_allow_list`.                                                                     |
| `allow_in_subagents`    | Offer the server's tools to subagent chats spawned from this chat. Defaults to `false`.                                                                                               |
| `forward_coder_headers` | Send the [Coder identity headers](#coder-identity-headers). Defaults to `false`.                                                                                                      |

### Limits

| Limit                         | Value        |
|-------------------------------|--------------|
| Servers per chat              | 5            |
| Total size of one declaration | 24&nbsp;KiB  |
| Slug                          | 32&nbsp;B    |
| URL                           | 2&nbsp;KiB   |
| Headers per server            | 16           |
| Header name                   | 128&nbsp;B   |
| Header value                  | 8&nbsp;KiB   |
| Tool names per filter list    | 64           |
| Tool name                     | 128&nbsp;B   |
| Tools per server              | 64           |
| HTTP response body            | 1&nbsp;MiB   |
| Tool result                   | 256&nbsp;KiB |
| Time per tool call            | 60&nbsp;s    |

The tool result limit counts images and PDFs at their base64-encoded size.
A tool result over the limit reaches the model as an error.

### URL and header requirements

The URL must use `https://`, or `http://` to an IP literal inside `CODER_MCP_ALLOWED_PRIVATE_CIDRS`.
The URL must not contain userinfo, a query string, or a fragment.
Private and reserved IP literals are rejected at declaration time.
Hostnames that resolve to a blocked range fail when chatd connects.

Header names that Coder or the MCP transport control are reserved and rejected: names starting with `Proxy-` or `X-Coder-`, and `Host`, `Content-Length`, `Connection`, `Transfer-Encoding`, `Trailer`, `Upgrade`, `TE`, `Keep-Alive`, `Accept`, `Accept-Encoding`, `Content-Type`, `Last-Event-ID`, `MCP-Protocol-Version`, and `MCP-Session-ID`.

Header names are case-insensitive.
A declaration that repeats a name with different casing is rejected.

### Security

Header values are encrypted at rest when [database encryption](../../admin/security/database-encryption.md) is configured.
The URL, each of its path segments, and header values are redacted from every string the model sees, including tool descriptions and tool results.
Each part of a header value separated by whitespace, `;`, or `,`, such as the token in `Bearer <token>`, is also redacted.
In a `name=value` part, such as `session=<token>` in a `Cookie` header, the value is also redacted on its own, but the name is not.
Parts and values shorter than 8&nbsp;bytes are not redacted.

Inline servers have no signing secret, so Coder does not sign the [Coder identity headers](#coder-identity-headers) it sends to them.
Use these headers to link requests to chats, not to authenticate the user.

Tool calls are at-least-once.
Every `tools/call` request carries `_meta["com.coder/tool_call_id"]`, which stays the same across chatd retries of one model tool call.
A server can use it to deduplicate side effects.

### Kill switch

`--disable-chat-caller-supplied-tools` (`CODER_DISABLE_CHAT_CALLER_SUPPLIED_TOOLS`) rejects chat requests that include `unsafe_dynamic_tools` or `inline_mcp_servers` with `403`, and runs existing chats without either.
The flag takes effect on `coder server` restart.
Turning off the `chat-inline-mcp-servers` experiment has the same effect on existing chats: declared servers stay stored and are not connected.
`GET /api/v2/chats/{chat}` still returns declared servers while the flag is set, and a message with `"inline_mcp_servers": []` still removes them.

### Read back

`GET /api/v2/chats/{chat}` returns the declared servers in `inline_mcp_servers` to every user who can read the chat.
The `url` field is empty unless the chat owner makes the request.
Chat list responses do not include them.
Each server includes `has_custom_headers` but never header names or values.
