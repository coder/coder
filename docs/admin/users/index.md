---
title: Users
description: Learn how to create, manage, and audit users and their access in your Coder deployment.
icon_path: ./images/icons/users.svg
---

By default, Coder is accessible via password authentication.
For production deployments, we recommend using a single sign-on (SSO) authentication provider with multi-factor authentication (MFA).
It is your responsibility to make sure the auth provider enforces MFA correctly.

<a id="configuring-sso"></a>

## Configure SSO

- [OpenID Connect](./oidc-auth/index.md) (for example, Okta, KeyCloak, PingFederate, Azure Active Directory (AD))
- [GitHub](./github-auth.md) (or GitHub Enterprise)

## Groups

Multiple users can be organized into logical groups to control which templates they can use.
While groups can be manually created in Coder, we recommend syncing them from your identity provider.

- [Learn more about Groups](./groups-roles.md)
- [Group & Role Sync](./idp-sync.md)

## Roles

Roles determine which actions users can take within the platform.
Typically, most developers in your organization have the `Member` role, allowing them to create workspaces.
Other roles have administrative capabilities such as auditing, managing users, and managing templates.

- [Learn more about Roles](./groups-roles.md)
- [Group & Role Sync](./idp-sync.md)

## User status

Coder user accounts can have different status types: active, dormant, and suspended.

### Active user

An _active_ user account in Coder is the default and desired state for all users.
When a user's account is marked as _active_, they have complete access to the Coder platform and can utilize all of its features and functionalities without any limitations.
Active users can access workspaces, templates, and interact with Coder using CLI.

### Dormant user

A user account is set to _dormant_ status when they have not yet logged in, or have not logged into the Coder platform for the past 90&nbsp;days.
Once the user logs in to the platform, the account status will switch to _active_.
Workspace agents in a dormant user's workspaces can still connect to Coder.

[Service accounts](./headless-auth.md) are an exception.
They don't log in, so Coder creates them as _active_ by default and never marks them _dormant_.

Dormant accounts do not count towards the total number of licensed seats in a Coder subscription, allowing organizations to optimize their license usage.

### Suspended user

When a user's account is marked as _suspended_ in Coder, it means that the account has been temporarily deactivated, and the user is unable to access the platform.
Workspace agents in a suspended user's workspaces can't connect to Coder.

Only user administrators or owners have the necessary permissions to manage suspended accounts and decide whether to lift the suspension and allow the user back into the Coder environment.
This level of control makes sure that administrators can enforce security measures and handle any compliance-related issues promptly.

Similar to dormant users, suspended users do not count towards the total number of licensed seats.

## Create a user

To create a user with the web UI:

1. Log in as a user admin.
2. Go to **Users** > **New user**.
3. Enter the **Username**, **Email**, and **Password**.
4. Select **Save**.

The new user appears in the **Users** list.
You can assign roles on this page before you save, or later from the user's actions menu.

To create a user via the Coder CLI, run:

```sh
coder users create
```

When prompted, provide the **username** and **email** for the new user.

You'll receive a response that includes the following.
Share the instructions with the user so that they can log into Coder:

```console
Download the Coder command line for your operating system:
https://github.com/coder/coder/releases/latest

Run  coder login https://<accessURL>.coder.app  to authenticate.

Your email is:  email@exampleCo.com
Your password is:  <redacted>

Create a workspace   coder create !
```

## Suspend a user

User admins can suspend a user, removing the user's access to Coder.

To suspend a user via the web UI:

1. Go to **Users**.
2. Find the user you want to suspend, select the vertical ellipsis to the right, and select **Suspend**.
3. In the confirmation dialog, select **Suspend**.

To suspend a user via the CLI, run:

```sh
coder users suspend <username|user_id>
```

Confirm the user suspension by typing **yes** and pressing **enter**.

## Activate a suspended user

User admins can activate a suspended user, restoring their access to Coder.

To activate a user via the web UI:

1. Go to **Users**.
2. Find the user you want to activate, select the vertical ellipsis to the right, and select **Activate**.
3. In the confirmation dialog, select **Activate**.

To activate a user via the CLI, run:

```sh
coder users activate <username|user_id>
```

Confirm the user activation by typing **yes** and pressing **enter**.

## Reset a password

As of 2.17.0, users can reset their password independently on the login screen by selecting "Forgot Password."
This feature requires [email notifications](../monitoring/notifications/index.md#smtp-email) to be configured on the deployment.

To reset a user's password as an administrator via the web UI:

1. Go to **Users**.
2. Find the user whose password you want to reset, select the vertical ellipsis to the right, and select **Reset password**.
3. Coder displays a temporary password that you can send to the user.
   Copy the password and select **Reset password**.

Coder will prompt the user to change their temporary password immediately after logging in.

You can also reset a password via the CLI:

```sh
# run `coder reset-password <username> --help` for usage instructions
coder reset-password <username>
```

> [!NOTE]
> Resetting a user's password, for example, the initial `owner` role-based user, only works when run on the host running the Coder control plane.

<a id="resetting-a-password-on-kubernetes"></a>

### Reset a password on Kubernetes

```sh
kubectl exec -it deployment/coder -n coder -- /bin/bash

coder reset-password <username>
```

## User filtering

In the Coder UI, you can filter your users using pre-defined filters or by utilizing the Coder's filter query.
The examples provided below demonstrate how to use the Coder's filter query:

- To find active users, use the filter `status:active`.
- To find users with the Owner role, use the filter `role:owner`.
- To find users who have not been active since July 2023: `status:active last_seen_before:"2023-07-01T00:00:00Z"`
- To find users who were created between January 1 and January 18, 2023: `created_before:"2023-01-18T00:00:00Z" created_after:"2023-01-01T23:59:59Z"`
- To find users who login using Github: `login_type:github`
- To find service accounts: `service_account:true`.

Any text that is not part of a `key:value` filter is treated as a free-text search and matches against a user's username, email, and display name.
For example, entering `jane` returns users whose username, email, or display name contains `jane`.

The following filters are supported:

- `username` - Matches the exact username of the user.
  The match ignores letter case.
- `email` - Matches the exact email address of the user.
  The match ignores letter case.
- `name` - Matches part of the display name of the user.
  The match ignores letter case.
- `status` - Indicates the status of the user.
  It can be either `active`, `dormant` or `suspended`.
- `role` - Represents the role of the user.
  For a list of supported user roles, refer to the [Roles](groups-roles.md#roles) section.
- `last_seen_before` and `last_seen_after` - The last time a user has used the platform (for example, logging in, any API requests, connecting to workspaces).
  Uses the RFC3339Nano format.
- `created_before` and `created_after` - The time a user was created.
  Uses the RFC3339Nano format.
- `login_type` - Represents the login type of the user.
  Refer to the [LoginType documentation](https://pkg.go.dev/github.com/coder/coder/v2/codersdk#LoginType) for a list of supported values
- `service_account` - Can be either `true` to only include service accounts or `false` to filter them out.
  If omitted, both service and regular accounts and are returned.

## Edit a user's profile

To edit a user's display name or username with the web UI:

1. Log in as a user admin.
2. Go to **Users**.
3. Open the actions menu for the user and select **Edit**.
4. Make any desired changes.
5. Select **Save**.

## Retrieve your list of Coder users

<div class="tabs">

You can use the Coder CLI or API to retrieve your list of users.

### CLI

Use `users list` with `jq` to export the list of users to a CSV file:

```sh
coder users list --output json | \
  jq -r '["username","email","created_at","status"], (.[] | [.username, .email, .created_at, .status]) | @csv' > users.csv
```

Visit the [users list](../../reference/cli/users/list.md) documentation for more options.

### API

Use [get users](../../reference/api/users.md#get-users):

```sh
curl -X GET http://coder-server:8080/api/v2/users \
  -H 'Accept: application/json' \
  -H 'Coder-Session-Token: API_KEY'
```

To export the results to a CSV file, you can use [`jq`](https://jqlang.org/) to process the JSON response:

```sh
curl -X GET http://coder-server:8080/api/v2/users \
  -H 'Accept: application/json' \
  -H 'Coder-Session-Token: API_KEY' | \
  jq -r '.users | (map(keys) | add | unique) as $cols | $cols, (.[] | [.[$cols[]]] | @csv)' > users.csv
```

Visit the [get users](../../reference/api/users.md#get-users) documentation for more options.

</div>
