---
title: Claude Code
description: Sign in to Claude Code in your Coder workspace with your Claude subscription, and show workspace status in Claude Code.
---

Use your Claude subscription to authenticate [Claude Code](https://code.claude.com/docs/en/overview) in a Coder workspace, instead of an Anthropic API key.
This page is for developers who run the Claude Code CLI in a workspace terminal.

Claude Code in a workspace is the same CLI that you run on your local machine.
When no other credential is set, Claude Code uses your subscription sign-in.
Anthropic's [authentication precedence](https://code.claude.com/docs/en/authentication#authentication-precedence) lists the order in which Claude Code picks a credential.

You can authenticate in one of two ways:

- [Use a long-lived token](#use-a-long-lived-token) (recommended): store a token as a user secret, and every workspace you own starts with Claude Code signed in.
- [Sign in interactively](#sign-in-interactively): Claude Code saves your sign-in in the workspace, so you sign in again whenever your home directory is reset.

## Prerequisites

- A Claude account with a plan that includes Claude Code.
  Refer to Anthropic's [authentication documentation](https://code.claude.com/docs/en/authentication#log-in-to-claude-code) for the account types.
- Claude Code installed in your workspace.
  Your template can install it with the [Claude Code module](https://registry.coder.com/modules/coder/claude-code), or you can [install it yourself](https://code.claude.com/docs/en/setup).
  To keep a tool you install yourself after a restart, refer to [Find out which directories survive a restart](./index.md#find-out-which-directories-survive-a-restart).
- A terminal in your workspace, such as [`coder ssh`](../access/ssh.md), the [web terminal](../access/web-terminal.md), or your IDE's terminal.

## Use a long-lived token

A long-lived token lets Claude Code authenticate without a browser.
Store it as a [user secret](../personalize/user-secrets.md) that sets the `CLAUDE_CODE_OAUTH_TOKEN` environment variable, and Coder injects it into every workspace you own.
This needs no change to your template.

1. Generate a token with Claude Code, on your local machine or in a workspace:

   ```sh
   claude setup-token
   ```

   The command opens the same sign-in flow as `claude auth login` and prints a token when you approve access.
   Claude Code doesn't save the token.
   The token lasts one year, and it can't start Remote Control sessions or load claude.ai connectors.
   It belongs to your Claude account, so don't share it: Anthropic's [terms](https://code.claude.com/docs/en/legal-and-compliance) don't allow sharing account credentials.
   Refer to Anthropic's [long-lived token documentation](https://code.claude.com/docs/en/authentication#generate-a-long-lived-token) for its requirements and limits.

1. Copy the token.

Store the token as a user secret that sets `CLAUDE_CODE_OAUTH_TOKEN`:

<div class="tabs">

### Dashboard

1. Select your avatar, then select **Account** > **Secrets**.
1. Select **Add secret**.
1. Enter a **Name**, such as `claude-code-oauth-token`.
1. Enter `CLAUDE_CODE_OAUTH_TOKEN` in **Environment variable**.
1. Paste the token into **Value**.
1. Select **Save**.

### CLI

1. Read the token into a shell variable without echoing it:

   ```sh
   read -rs CLAUDE_TOKEN
   ```

1. Paste the token and press <kbd>Enter</kbd>.
1. Create the secret from standard input:

   ```sh
   printf '%s' "$CLAUDE_TOKEN" | coder secret create claude-code-oauth-token --env CLAUDE_CODE_OAUTH_TOKEN
   ```

### REST API

1. Set `CODER_URL` to your deployment URL and `CODER_SESSION_TOKEN` to an [API token](../../admin/users/sessions-tokens.md#generate-a-long-lived-api-token-on-behalf-of-yourself).
1. Read the Claude Code token into a shell variable without echoing it:

   ```sh
   read -rs CLAUDE_TOKEN
   ```

1. Paste the token and press <kbd>Enter</kbd>.
1. Create the secret:

   ```sh
   jq -n --arg value "$CLAUDE_TOKEN" \
     '{name: "claude-code-oauth-token", env_name: "CLAUDE_CODE_OAUTH_TOKEN", value: $value}' |
     curl -fsS -X POST "$CODER_URL/api/v2/users/me/secrets" \
       -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
       -H "Content-Type: application/json" \
       --data-binary @-
   ```

   Refer to [Create a new user secret](../../reference/api/secrets.md#create-a-new-user-secret) for the full request schema.

</div>

Then check that Claude Code uses the token:

1. Restart your workspace.
   Coder injects secrets when a workspace starts.
1. Confirm that Claude Code reads the token:

   ```sh
   claude auth status --text
   ```

   ```text
   Auth token: CLAUDE_CODE_OAUTH_TOKEN
   ```

A user secret overrides an environment variable with the same name that the template sets.

<a id="set-the-token-in-a-template"></a>
To give every user of a template access without personal subscriptions, ask your template administrator to [set up organization credentials](../../templates/extending-templates/modules.md#authenticate-claude-code-for-every-user).

## Sign in interactively

1. Open a terminal in your workspace:

   ```sh
   coder ssh <workspace-name>
   ```

1. Start the sign-in:

   ```sh
   claude auth login
   ```

   Claude Code prints a sign-in URL and waits for a code:

   ```text
   Opening browser to sign in…
   If the browser didn't open, visit: https://claude.com/cai/oauth/authorize?...
   Paste code here if prompted >
   ```

   You can also run `claude` and then type `/login` at the Claude Code prompt.

1. Open the sign-in URL in the browser on your local machine.
1. Sign in with your Claude account and approve access.
1. Copy the code that the browser shows.
1. Paste the code at the `Paste code here if prompted` prompt in the workspace terminal.
1. Confirm the sign-in:

   ```sh
   claude auth status
   ```

   The output shows `"loggedIn": true` and `"authMethod": "claude.ai"`.

Claude Code saves your sign-in to `~/.claude/.credentials.json` in the workspace.
If your template doesn't keep your home directory between workspace restarts, sign in again after each restart, or [use a long-lived token](#use-a-long-lived-token).

### Forward the sign-in port

When Claude Code can open a browser on your local machine, for example from your IDE's terminal, the sign-in redirects to a `localhost` address instead of showing a code.
That address points to a port in the workspace, such as `http://localhost:39437/callback`.
Claude Code picks a new port for each sign-in.

If the `localhost` page fails to load after you approve access, forward that port to your local machine and reload the page.
Refer to [Forward a localhost sign-in port](./index.md#forward-a-localhost-sign-in-port).

## Show workspace status in Claude Code

The `coder-workspace-status` plugin shows the status of the workspace Claude Code runs in, right above the prompt.
The status covers health, startup scripts, autostop, repositories, and ports opened during the session.
Run `/coder-workspace-status` for a card with links to the dashboard, a browser terminal, and the workspace's apps.

![Coder workspace status line and the /coder-workspace-status card in Claude Desktop](../../images/user-guides/claude-desktop-coder-workspace-status.png)

<small>The status line above the prompt, and the card that `/coder-workspace-status` draws.</small>

The plugin works with Claude Code only, version 2.1.287 or later.

1. In the workspace, where Claude Code runs, add the Coder plugin marketplace:

   ```sh
   claude plugin marketplace add coder/skills
   ```

1. Install the plugin:

   ```sh
   claude plugin install coder-workspace-status@coder-skills
   ```

1. Start a new Claude Code session, or run `/reload-plugins` in the current one.

Visit the [plugin's README](https://github.com/coder/skills/tree/main/plugins/coder-workspace-status) for everything it shows and the data it reads.
To install the plugin in every workspace a template creates, ask your template administrator to [install it from a script](../../templates/extending-templates/modules.md#install-the-claude-code-workspace-status-plugin).

## Troubleshooting

### Claude Code uses an API key instead of your subscription

When `ANTHROPIC_API_KEY` is set, it takes precedence over your subscription sign-in and your token.
In an interactive session, Claude Code asks once whether to use the key.
If the key belongs to a disabled or expired organization, requests fail with authentication errors.

1. Check which credential Claude Code uses:

   ```sh
   claude auth status --text
   ```

   This output shows that the API key overrides the token:

   ```text
   Auth token: CLAUDE_CODE_OAUTH_TOKEN · not in use
   API key: ANTHROPIC_API_KEY
   ```

1. Remove the API key from your shell:

   ```sh
   unset ANTHROPIC_API_KEY
   ```

1. Start Claude Code and type `/status` to confirm that it uses your subscription.

`unset` affects only the current shell.
If `ANTHROPIC_API_KEY` returns in new shells, remove it where it's set, such as a [user secret](../personalize/user-secrets.md), your [dotfiles](../personalize/dotfiles.md), or the template.
If your template sets it, ask your template administrator to remove the `anthropic_api_key` input from the Claude Code module.

`ANTHROPIC_AUTH_TOKEN` also overrides your subscription.
When a template enables [AI Gateway](../../ai-governance/connect/clients/claude-code.md) for Claude Code, Claude Code authenticates with AI Gateway through this variable.

## Learn more

- [Authentication](https://code.claude.com/docs/en/authentication) in the Claude Code documentation
- [Agent Relay for Claude Code](../../agent-relay/claude-code.md): run Claude Code's cloud sessions in Coder workspaces
- [Claude Code with AI Gateway](../../ai-governance/connect/clients/claude-code.md)
- [Claude Desktop](../access/agent-apps/claude-desktop.md): connect to your workspaces from the Claude Desktop app
- [User secrets](../personalize/user-secrets.md)
