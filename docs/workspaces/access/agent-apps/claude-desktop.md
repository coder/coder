---
title: Claude Desktop
description: Run Claude Code sessions from Claude Desktop in your Coder workspace over SSH.
---

[Claude Desktop](https://claude.com/download) is Anthropic's desktop app for Claude.
Its [SSH sessions](https://code.claude.com/docs/en/desktop-ssh) run Claude Code on another machine, so with a Coder workspace, Claude Code edits files and runs commands in the workspace.

According to Anthropic's docs, Claude Desktop installs Claude Code in the workspace the first time that it connects and signs it in for you.
You don't install or sign in to Claude Code in the workspace yourself.

## Prerequisites

- Claude Desktop on your computer, with a Claude plan that includes SSH sessions.
  For plans, refer to [Anthropic's SSH sessions docs](https://code.claude.com/docs/en/desktop-ssh).
- The Coder CLI, signed in, and a running workspace.
  For details, refer to [Before you set up an agent app](./index.md#before-you-set-up-an-agent-app).
- About 1 GB of free space in your home directory in the workspace.

## Connect to a workspace

1. Configure SSH for your workspaces:

   ```sh
   coder config-ssh
   ```

1. Check that SSH reaches the workspace:

   ```sh
   ssh my-workspace.coder echo ok
   ```

1. In Claude Desktop, open the **Code** tab, open the environment selector, and select **Add SSH connection**.
   If you don't see it, look under **Other machines**.

1. For **SSH host**, enter `my-workspace.coder`, and give the connection a name.
   Leave the key empty: the Coder CLI handles authentication.

   For a workspace with more than one agent, use the `main.my-workspace.owner.coder` form.
   For hostname forms, refer to [Hostnames](../ssh.md#hostnames).

1. Test the connection, then choose a folder in the workspace for your project.

Claude Desktop installs Claude Code and its helper in `~/.claude/remote/` in the workspace.
That copy of `claude` isn't on your `PATH` in the workspace terminal.

## Workspaces that Claude Desktop lists for you

When the Coder CLI is signed in, Claude Desktop can also list your running workspaces without an SSH connection that you add.
Anthropic doesn't document this behavior, and it can change between Claude Desktop versions.
If your workspaces don't appear, add a connection as described in [Connect to a workspace](#connect-to-a-workspace).

<a id="show-workspace-status-in-claude-code"></a>
To show your workspace's status above the Claude Code prompt, refer to [Show workspace status in Claude Code](../../cli-tools/claude-code.md#show-workspace-status-in-claude-code).

## Use Git and ports

- **Git:** Claude Desktop turns off SSH agent forwarding.
  To push and pull, [link your Git account](../../personalize/git.md#link-your-git-account) so that Git in the workspace uses Coder's credentials.
- **Ports:** Claude Desktop doesn't forward ports from its SSH connection.
  To open a dev server that runs in the workspace, [forward the port with the CLI](../port-forwarding.md#forward-ports-with-the-cli), for example `coder port-forward my-workspace --tcp 3000:3000`.

## Troubleshooting

For errors that Claude Desktop shows, refer to [Anthropic's SSH troubleshooting docs](https://code.claude.com/docs/en/desktop-ssh-troubleshooting).

### The connection times out

Start the workspace before you connect.
Claude Desktop can time out while a stopped workspace starts.

### Setup fails with `File transfer has been disabled.`

Claude Desktop copies files to the workspace during setup.
Your template blocks file transfer, so ask your template administrator about it.
For details, refer to [`File transfer has been disabled.`](../ssh.md#file-transfer-has-been-disabled).

### Claude Code can't reach Anthropic

The workspace needs access to `api.anthropic.com`, `claude.ai`, `platform.claude.com`, and `downloads.claude.ai`.
If your deployment restricts outbound traffic, ask your administrator to allow these hosts.

## Next steps

Claude Desktop connects to workspaces you already have.
To explore other ways to use Claude with Coder:

- [Agent Relay for Claude Code](../../../agent-relay/claude-code.md): run Claude Code's cloud sessions inside self-hosted Coder workspaces.
  Unlike Claude Desktop, Agent Relay orchestrates the workspaces itself.
  It creates a workspace from a template for each session and deletes it when the session ends, instead of using your existing workspaces.
  Visit the [Agent Relay overview](../../../agent-relay/index.md) for how it works.
- [Claude Code with AI Gateway](../../../ai-governance/connect/clients/claude-code.md): route Claude Code running in a workspace through AI Gateway.
- [Claude Code](../../cli-tools/claude-code.md): sign in to Claude Code in a workspace with your Claude subscription, and show workspace status in Claude Code.
