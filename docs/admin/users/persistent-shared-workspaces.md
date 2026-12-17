---
title: Persistent shared workspaces with service accounts
description: Set up long-lived shared workspaces with service accounts and workspace sharing.
state: [premium]
---

> [!NOTE]
> This guide requires a [Premium license](https://coder.com/pricing#compare-plans) because service accounts are a Premium feature.
> For more details, [contact your account team](https://coder.com/contact).

This guide explains how to set up a long-lived workspace that is owned by a service account and shared with a rotating set of users.
Because no single person owns the workspace, it persists across team changes and every user authenticates as themselves.

This pattern is useful for any scenario where a workspace outlives the people who use it:

- **On-call rotations**:
  Engineers share a workspace pre-loaded with runbooks, dashboards, and monitoring tools.
  Access rotates with the shift schedule.
- **Shared staging or QA**:
  A team workspace hosts a persistent staging environment.
  Quality assurance (QA) testers and reviewers are added and removed as sprints change.
- **Pair programming**:
  A service-account-owned workspace gives two or more developers a shared environment without either one owning (and accidentally deleting) it.
- **Contractor onboarding**:
  An external team gets scoped access to a workspace for the duration of an engagement, then access is revoked.

The steps below use an on-call site reliability engineering (SRE) workspace as a running example, but the same commands apply to any of the scenarios above.
Substitute the usernames, group names, and template to match your use case.

## Prerequisites

- A running Coder deployment with workspace sharing enabled.
  Sharing is on by default for open source software (OSS).
  Premium deployments might require [admin configuration](../../workspaces/share.md#policies).
- The [Coder CLI](../../install/index.md) installed and authenticated.
- An account with the `Owner` or `User Admin` role.
- [OpenID Connect (OIDC) authentication](./oidc-auth/index.md) configured so shared users log in with their corporate single sign-on (SSO) identity.
  Configure [refresh tokens](./oidc-auth/refresh-tokens.md) to prevent session timeouts during long work sessions.
- A [wildcard access URL](../networking/wildcard-access-url.md) configured (for example, `*.coder.example.com`) so that shared users can access workspace apps without a 404.
- (Recommended) [IdP Group Sync](./idp-sync.md#group-sync) configured if your identity provider manages group membership for the teams that will share the workspace.

## 1. Create a service account

Create a dedicated service account that will own the shared workspace.
Service accounts are non-human accounts intended for automation and shared ownership.
Because no individual user owns the workspace, there are no personal credentials to expose and the shared environment is not affected when any user leaves the team or the organization.

```sh
# On-call example — substitute a name that fits your use case
coder users create \
  --username oncall-sre \
  --service-account
```

Service accounts have no email address and can't sign in to the Coder dashboard.
If the template sets the commit identity from the workspace owner, commits show the service account's name with an empty email address.
To give the workspace access to repositories, run `coder publickey` as the service account, then add the key to a dedicated machine account on your Git provider.
Grant that account only the repository access that the shared work needs.

Git in the workspace uses the service account's identity and credentials for every shared user.
To set up repository access and let users commit as themselves, refer to [Git identity and credentials](../../workspaces/share.md#git-identity-and-credentials).

## 2. Generate an API token for the service account

Generate a long-lived API token so you can create and manage workspaces on behalf of the service account:

```sh
coder tokens create \
  --user oncall-sre \
  --name oncall-automation \
  --lifetime 8760h
```

Store this token securely (for example, in a secrets manager like Vault or AWS Secrets Manager).

> [!IMPORTANT]
> Never distribute this token to end users.
> The token is for workspace administration only.
> Shared users authenticate as themselves and reach the workspace through sharing.

## 3. Create the workspace

Authenticate as the service account and create the workspace:

```sh
export CODER_SESSION_TOKEN="<token-from-step-2>"

coder create oncall-sre/oncall-workspace \
  --template your-oncall-template \
  --use-parameter-defaults \
  --yes
```

> [!TIP]
> Design a dedicated template for the workspace with the tools your team needs pre-installed (for example, monitoring dashboards for on-call, test runners for QA).
> Set `subdomain = true` on workspace apps so that shared users can access web-based tools without a 404.
> Refer to [Access workspace apps in shared workspaces](../../workspaces/share.md#access-workspace-apps-in-shared-workspaces).

## 4. Share the workspace

Use `coder sharing add` to grant access to users who need the workspace:

```sh
coder sharing add oncall-sre/oncall-workspace --user alice
```

This gives `alice` the default `use` role, which allows connection via SSH and workspace apps, starting and stopping the workspace, and viewing logs and stats.

To grant `admin` permissions (which includes all `use` permissions as well as renaming, updating, and inviting others to join with the `use` role):

```sh
coder sharing add oncall-sre/oncall-workspace --user alice:admin
```

To share with multiple users at once:

```sh
coder sharing add oncall-sre/oncall-workspace --user alice:admin,bob
```

To share with an entire Coder group:

```sh
coder sharing add oncall-sre/oncall-workspace --group sre-oncall
```

> [!NOTE]
> Groups can be synced from your identity provider using [IdP Sync](./idp-sync.md#group-sync).
> If your IdP already manages team membership, sharing with a group is the simplest approach.

## 5. Rotate access

When team membership changes, remove outgoing users and add incoming ones:

```sh
# Remove outgoing user
coder sharing remove oncall-sre/oncall-workspace --user alice

# Add incoming user
coder sharing add oncall-sre/oncall-workspace --user carol
```

> [!IMPORTANT]
> The workspace must be restarted for user removal to take effect.

Verify current sharing status at any time:

```sh
coder sharing status oncall-sre/oncall-workspace
```

For every subcommand and flag, see the [`coder sharing` reference](../../reference/cli/sharing/index.md).

## 6. Automate access changes (optional)

For use cases with frequent rotation (such as on-call shifts), you can integrate the share/remove commands into external tooling like PagerDuty, Opsgenie, or a cron job.

### Rotation script

```sh
#!/bin/bash
# rotate-access.sh
# Usage: ./rotate-access.sh <outgoing-user> <incoming-user>

WORKSPACE="oncall-sre/oncall-workspace"
OUTGOING="$1"
INCOMING="$2"

if [ -n "$OUTGOING" ]; then
  echo "Removing access for $OUTGOING..."
  coder sharing remove "$WORKSPACE" --user "$OUTGOING"
fi

echo "Granting access to $INCOMING..."
coder sharing add "$WORKSPACE" --user "$INCOMING"

echo "Restarting workspace to apply changes..."
coder restart "$WORKSPACE" --yes

echo "Current sharing status:"
coder sharing status "$WORKSPACE"
```

### Group-based rotation with IdP Sync

If your identity provider manages group membership (for example, an `sre-oncall` group in Okta or Azure Active Directory (AD)), you can skip manual share/remove commands entirely:

1. Configure [Group Sync](./idp-sync.md#group-sync) to synchronize the group from your IdP to Coder.

1. Share the workspace with the group once:

   ```sh
   coder sharing add oncall-sre/oncall-workspace --group sre-oncall
   ```

1. When your IdP rotates group membership, Coder group membership updates on next login.

   All current members have access.
   Removed members lose access after a workspace restart.

## Find shared workspaces

Shared users find the workspace on their **Workspaces** page or with `coder list`.
Refer to [Find shared workspaces](../../workspaces/share.md#find-shared-workspaces).

## Troubleshooting

### Shared user sees 404 on workspace apps

Workspace apps using path-based routing block non-owners by default.
Configure a [wildcard access URL](../networking/wildcard-access-url.md) and set `subdomain = true` on the workspace app in your template.

### Removed user still has access

Access removal requires a workspace restart.
Run `coder restart <workspace>` after removing a user or group.

### Group sync not updating membership

Group membership changes in your IdP are not reflected until the user logs out and back in.
Group sync runs at login time, not on a polling schedule.
Check the logs from `coderd`, the process that runs the control plane, with `CODER_LOG_FILTER=".*userauth.*|.*groups returned.*"` for details.
Refer to [Troubleshooting group sync](./idp-sync.md#troubleshooting-grouproleorganization-sync) for more information.

## Learn more

- [Shared Workspaces](../../workspaces/share.md): full reference for workspace sharing features and UI
- [IdP Sync](./idp-sync.md): group, role, and organization sync configuration
- [Configuring Okta](./oidc-auth/configuring-okta.md): Okta-specific OIDC setup with custom claims and scopes
- [Security Best Practices](../security/security-best-practices.md): deployment-wide security hardening
- [Sessions and Tokens](./sessions-tokens.md): API token management and scoping
