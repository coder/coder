---
title: Headless authentication
description: Create and manage headless service accounts for automated systems and API integrations.
state: [premium]
---

> [!NOTE]
> Creating service accounts requires a [Premium license](https://coder.com/pricing).

Service accounts are headless user accounts that cannot use the web UI to log in to Coder.
This is useful for creating accounts for automated systems, such as continuous integration and continuous delivery (CI/CD) pipelines or for users who only consume Coder via another client/API.
Service accounts do not have passwords or associated email addresses.

You must have the User Admin role or above to create service accounts.

## Create a service account

<div class="tabs">

## CLI

Use the `--service-account` flag to create a dedicated service account:

```sh
coder users create \
  --username="coder-bot" \
  --service-account
```

## UI

Navigate to **Deployment** > **Users** > **New user**, then select **Service account** as the login type.

![Create a user via the UI](../../images/admin/users/headless-user.png)

</div>

## Authenticate as a service account

To make API or CLI requests on behalf of the headless user, learn how to [generate API tokens on behalf of a user](./sessions-tokens.md#generate-a-long-lived-api-token-on-behalf-of-another-user).

## Connect external authentication for a service account

A service account cannot log in to the web UI, so it cannot connect an [external authentication](../external-auth.md) provider itself.
A user with the User Admin role or above connects the provider for it through the API.

To connect a provider that uses the device flow:

1. Log in to the provider as the account that the service account must use, not as your own account.

   Coder connects whichever provider account approves the code.
2. Get a code from `GET /api/v2/external-auth/{externalauth}/device`.
3. Enter the response's `user_code` at its `verification_uri`.
4. Send the `device_code` from the response to `POST /api/v2/users/{user}/external-auth/{externalauth}/device`.

A provider that doesn't use the device flow needs a browser.
`POST /api/v2/users/{user}/external-auth/{externalauth}/connect` returns a URL.
Open the URL in a browser where you are logged in to Coder as the user who sent the request.
Finish the flow within 10&nbsp;minutes of the request.
If the flow takes longer, send the request again.

Before you open the URL, log in to the provider in that browser as the account that the service account must use.
Otherwise, Coder might connect your own provider account to the service account.

Coder saves the connection as soon as the provider approves it.
Coder doesn't ask you to confirm the provider account first.
After you connect, check which provider account the service account uses.

Unless the request body set `redirect`, the browser flow ends on a page that says that the service account is connected.
You can open that page later, also after a device flow, at `/external-auth/<PROVIDER ID>/users/<USERNAME>` on your deployment.
`GET /api/v2/users/{user}/external-auth/{externalauth}` returns the same information.

For a GitHub provider, the page names the connected GitHub account when GitHub reports it.
The API response then has the account in `user.login`.
The audit log entry for the connection has the account in the `provider_login` field of its `additional_fields`.
To read that entry, send `GET /api/v2/audit` as a user with the Auditor or Owner role.
For any other provider type, Coder can't name the account.
If the page doesn't name the account, check at the provider which account authorized Coder.

GitHub keeps at most 10 tokens for each combination of user, application, and scopes.
If you connect one GitHub account to more than 10 service accounts, GitHub revokes an earlier token for each new connection.
The service account that held the revoked token loses access until you connect it again.
Refer to [Token expiration and revocation](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/token-expiration-and-revocation#token-revoked-due-to-excess-of-tokens-for-an-oauth-app-with-the-same-scope) in the GitHub documentation.

To remove the connection, select **Unlink** on the page that shows the connection or send `DELETE /api/v2/users/{user}/external-auth/{externalauth}`.

For a GitHub provider, the default revoke URL ends in `/grant`.
With that URL, removing the connection revokes every token that GitHub issued to the application for the connected GitHub account.
Every other Coder user connected to the same GitHub account through this provider loses access until you connect that user again.
Those users can include other service accounts and your own user.
To revoke only the token of the connection that you remove, set the revoke URL of the provider to the GitHub endpoint that deletes one token:

```dotenv
CODER_EXTERNAL_AUTH_0_REVOKE_URL=https://api.github.com/applications/<CLIENT ID>/token
```

Refer to [Delete an app token](https://docs.github.com/en/rest/apps/oauth-applications#delete-an-app-token) in the GitHub documentation.

If the service account uses the wrong provider account, remove the connection, log in to the provider as the right account, and connect the service account again.

To connect a Model Context Protocol (MCP) server for a service account, refer to [MCP server permissions](../../coder-agents/platform-controls/mcp-servers.md#permissions).
