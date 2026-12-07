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
A user with the User Admin role or above connects the provider for it through the API:

- For a provider that uses the device flow, get a code from `GET /api/v2/external-auth/{externalauth}/device`, enter its `user_code` at its `verification_uri`, then send its `device_code` to `POST /api/v2/users/{user}/external-auth/{externalauth}/device`.
- For any other provider, `POST /api/v2/users/{user}/external-auth/{externalauth}/connect` returns a URL that starts the provider's flow.
  Open the URL in the browser session that sent the request, because the callback needs the cookie that the response set.

To remove the connection, send `DELETE /api/v2/users/{user}/external-auth/{externalauth}`.
