---
title: Configure Slack for Agent Relay
description: Configure Claude Code and Grok Build Slack integrations to run sessions on Agent Relay pools, and choose who owns their workspaces.
---

> [!NOTE]
> Agent Relay is in [beta](../reference/feature-stages.md#beta) and requires a Premium license.
> To try it, [request a Premium trial](https://coder.com/trial).

This page is for Coder administrators who configure the Claude Code and Grok Build Slack integrations to run agent sessions on Agent Relay pools.
Developers don't need to know that Agent Relay serves their Slack sessions.
Claude Code and Grok Build handle Slack differently, and the difference decides who owns the workspace.

| Provider    | Slack surface                                       | Workspace owner                                      |
|-------------|-----------------------------------------------------|------------------------------------------------------|
| Claude Code | DM with Claude                                      | The person's matched Coder user (individual)         |
| Claude Code | `@claude` in a channel (Claude Tag channel session) | The pool's `claude_tag_channel_user` (shared)        |
| Grok Build  | `@Build` in a channel or DM                         | The tagging person's matched Coder user (individual) |

Before you start, deploy Agent Relay with a pool for the provider.
Refer to [Set up Agent Relay](./setup.md).

## Claude Tag channel sessions

A [Claude Tag](https://claude.com/docs/claude-tag/overview) channel session starts when someone tags `@claude` in a Slack channel.
The session runs under your Anthropic organization's agent identity, not a person's account.
Anyone in the channel can steer the thread, so Agent Relay doesn't attribute the session to whoever tagged Claude.
Instead, the workspace belongs to the pool's `claude_tag_channel_user`.

A Slack DM with Claude isn't a channel session.
It runs on the person's own Claude account, and Agent Relay builds the workspace as that person's matched Coder user.

> [!WARNING]
> Anyone who can tag `@claude` in a channel that routes to the Tag environment acts with the credentials and access of the `claude_tag_channel_user`.
> This includes Slack users without a Claude account, unless you restrict who can invoke `@claude`.
> Give the `claude_tag_channel_user` only the access that the channel's work needs.

How channel sessions behave:

- Each channel where Claude works gets a channel session for top-level mentions.
  Larger tasks get their own thread session.
  Each active session has its own workspace, so two threads in one channel can run three workspaces at once.
- Claude Tag connections and Access bundles aren't available in self-hosted sessions yet.
  Credentials must come from the workspace template.
- Without a `claude_tag_channel_user`, Agent Relay rejects channel sessions and doesn't retry them.

### Set up Claude Tag channel sessions

> [!IMPORTANT]
> You need the Coder `owner` role and an Owner of your Anthropic organization.
> Claude Tag must already be connected to your Slack workspace.

1. Create a service account for channel sessions:

   ```shell
   coder users create --service-account --username <tag-user> --org <org>
   ```

1. Record the service account's UUID:

   ```shell
   coder users show <tag-user> -c id
   ```

1. On the claude.ai [Cloud environments](https://claude.ai/admin-settings/cloud-environments) page, create a self-hosted environment for channel sessions and copy its key.
   Give it an obvious name, such as `Slack Tag Channels`.

1. Store the key the same way as your other [environment keys](./claude-code.md#step-3-store-the-environment-key).

1. Create a template for channel sessions based on your Agent Relay template.

1. In the template, inject channel credentials only when the owner is the `claude_tag_channel_user`:

   ```tf
   locals {
     is_tag_session = data.coder_workspace_owner.me.id == "<tag-user-uuid>"
   }

   resource "coder_agent" "main" {
     # ...
     env = local.is_tag_session ? tomap({ GITHUB_TOKEN = var.tag_github_token }) : tomap({})
   }
   ```

   The Tag environment appears in every Claude environment picker, so people can select it for their own sessions.
   This check keeps their workspaces from receiving the channel credentials.

1. Plan [workspace quota](../admin/users/quotas.md) for the `claude_tag_channel_user`.
   Every channel session's workspace belongs to this one user, so all channel sessions draw on a single quota budget.
   When the budget runs out, builds fail and Agent Relay deletes the workspaces.
   Add the `claude_tag_channel_user` to a group whose quota allowance covers your expected concurrent channel sessions.

1. Add a pool for the Tag environment, with the service account's UUID as its `claude_tag_channel_user`:

   ```yaml
   pools:
     claudeCode:
       - name: slack-tag
         secret_env: SLACK_TAG_ENV_SECRET
         organization: <org>
         template: <tag-template>
         claude_tag_channel_user: "<tag-user-uuid>"
   ```

   For Docker, add the same entry under `claudeCodeRunnerPools` in `config.yaml`.

1. Upgrade the Helm release, or restart the container.

1. In claude.ai, open [Claude Tag admin settings](https://claude.ai/admin-settings/claude-tag) and select **Claude's access** > **Channels**.

1. Open the scope to pin: a channel, a Slack workspace, or **Slack** for your whole organization.

1. On the **Advanced** tab, under **Sessions**, select the Tag environment in **Environment**.

1. In a new thread in a pinned channel, tag `@claude` with a task that needs a workspace, such as creating a file.

1. In Coder, confirm that a workspace whose name starts with `cc-` is owned by the `claude_tag_channel_user`.

Claude uses the first environment it finds: the channel's, then the Slack workspace's, then the **Slack** page's, then your organization's default cloud environment.
Threads that are already underway keep their original environment, so test in a new thread.

Do not set the Tag environment as your organization's default cloud environment.
If you do, every channel without a pinned environment lands on it.

### Restrict who can invoke `@claude`

By default, anyone in the connected Slack workspace can tag `@claude`.
An Owner of your Anthropic organization can restrict this in [Claude Tag admin settings](https://claude.ai/admin-settings/claude-tag) under **Claude's access** > **Channels** > **Slack** > **Advanced** > **Access**:

| Plan       | Setting                                      | Who can use `@claude`                                            |
|------------|----------------------------------------------|------------------------------------------------------------------|
| Team       | **Restrict to your organization**            | Slack users with a Claude account in your organization           |
| Enterprise | **Restrict to roles with Claude Tag access** | Members whose role grants the **Claude Tag in Slack** capability |

The setting covers every channel and DM in the Slack workspace.
Restricting who can invoke `@claude` doesn't change workspace ownership.
Refer to [Anthropic's documentation on restricting Claude Tag](https://claude.com/docs/claude-tag/admins/restrict-access) for every related control.

In channels pinned to the Tag environment, keep the guest setting at **Restrict**.
Guests can read everything Claude posts, including output it produced with the Tag user's credentials.

### Channel session lifecycle

- Workspace names start with `cc-`, followed by the session's UUID.
- The pool's `idle_release_timeout`, 1&nbsp;hour by default, releases a session that goes that long without a user message, and Agent Relay deletes the workspace.
  The next message resumes the session in a new workspace.
- Claude replaces a channel's session after about an hour without activity, when the channel's configuration changes, or when the session is about a day old.
  Each replacement gets a new workspace.
- Tagging `@claude !restart` replaces the thread's or channel's session with a new one in a new workspace.
- Deleting a thread's first message closes the session, and Agent Relay deletes its workspace.

To change how long a session can sit idle before release, set `idle_release_timeout` on the pool, as described in [Fields for every pool](./configuration.md#fields-for-every-pool).
Agent Relay sets the value on every build, so the pool setting overrides the module's `release_idle_session_min` input, which is only a fallback.

To change how long sessions run, set these inputs on the template's `agent-relay-claude-code` module:

| Input                                                         | Default | Effect                                                                                                              |
|---------------------------------------------------------------|---------|---------------------------------------------------------------------------------------------------------------------|
| `additional_args = ["--kill-session-after-min", "<minutes>"]` | Off     | Ends each session after this many minutes. Pair it with idle release, because some sessions never register as idle. |
| `additional_args = ["--push-outcome-on-release"]`             | Off     | Pushes the session's outcome branches before release, so commits survive.                                           |

After an idle release, the next message rebuilds the workspace with the same name on a fresh disk, so unpushed work is lost.

## Grok Build in Slack

Tagging `@Build` in a Slack channel or DM starts a cloud agent in a new thread.
Agent Relay builds the workspace as the tagging person's matched Coder user, the same as an agent started from the Grok Build client.

- Each agent gets its own workspace.
  Follow-ups in a thread reuse it while the worker is live.
- `@Build agent` in a thread starts a new agent with a new workspace.
- If a second person starts an agent in the same thread, that agent's workspace belongs to the second person.
- Workspace names start with `cur-`.
  Slack workspaces look the same in Coder as workspaces started from the Grok Build client.

### Set up Grok Build in Slack

> [!IMPORTANT]
> The Grok Build Slack integration must already be connected to your Slack workspace, and **Enable self-hosted machines** must be on.

1. To route mentions to Agent Relay by default for the whole team, have a Grok Build team admin run `@Build pool set <cursor_pool_name>` in Slack.

1. To route one public channel instead, run `@Build pool set <cursor_pool_name> channel` in that channel.

1. In the Grok Build Cloud Agents dashboard's security settings, set **Team follow-ups** to **Disabled**.

1. In a channel that routes to your pool, tag `@Build` with a task that needs a workspace.

1. In Coder, confirm that a workspace whose name starts with `cur-` is owned by your matched Coder user.

Grok Build picks a pool in this order:

1. Options in the message: `pool=<name>`, `worker=` or `machine=`, or `sh=0` for Grok Build's managed infrastructure.
1. The person's own default worker for the repository.
1. The channel's default pool.
1. The team's default pool.

Grok Build applies channel defaults only in public channels.
Private channels and DMs need the team default or `pool=` in the message.
Any member of the Grok Build team can change a public channel's default pool.

> [!WARNING]
> A follow-up runs in the original person's workspace, with their credentials and source control access.
> With **Team follow-ups** set to **All**, a teammate with less access can direct an agent that holds someone else's credentials.
> Refer to [Grok Build's cloud agent settings](https://docs.grok.com/build/agents-window/cloud-agent/settings).

Unless **Require self-hosted and personal machines** is on, people can send a mention to Grok Build's managed infrastructure with `sh=0`.

### Grok Build in Slack lifecycle

After each turn, the worker waits for a follow-up for the pool's `idle_release_timeout`, `1h` by default.
Then Agent Relay deletes the workspace.
A later follow-up rebuilds the workspace on a clean disk, so unpushed work is lost.

## Troubleshoot

Refer to the [Slack section of Troubleshoot Agent Relay](./troubleshooting.md#slack).

## Learn more

- [Agent Relay for Claude Code](./claude-code.md)
- [Agent Relay for Grok Build](./cursor.md)
- [Monitor Agent Relay](./monitoring/index.md)
- [Troubleshoot Agent Relay](./troubleshooting.md)
