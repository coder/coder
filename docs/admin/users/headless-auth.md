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
`POST /api/v2/users/{user}/external-auth/{externalauth}/connect` returns a URL to open and sets a cookie that the callback needs.
The flow completes only in the browser that sent the request.
If you send the request with a tool such as `curl` and then open the URL in a browser, the callback fails.

Before you open the URL, log in to the provider in that browser as the account that the service account must use.
Otherwise, Coder might connect your own provider account to the service account.

To remove the connection, send `DELETE /api/v2/users/{user}/external-auth/{externalauth}`.
