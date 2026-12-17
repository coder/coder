---
title: Agent apps
description: Use desktop AI agent apps with your Coder workspaces.
---

Agent apps run on your computer and send their coding agent to work in a Coder workspace.
The agent reads files, runs commands, and uses Git in the workspace, with the workspace's tools and network access.

| App                                   | How it reaches your workspace                     | What it installs in your workspace             |
|---------------------------------------|---------------------------------------------------|------------------------------------------------|
| [Claude Desktop](./claude-desktop.md) | An SSH connection that you add in the app         | Claude Code, which the app installs            |
| [ChatGPT desktop app](./codex.md)     | A host from your SSH configuration                | The Codex CLI, which you install               |
| [Antigravity App](./antigravity.md)   | A host that you type or pick from your SSH config | The Antigravity server, which the app installs |
| [Xum](./xum.md)                       | The Coder CLI on your computer                    | Nothing                                        |

## Before you set up an agent app

1. [Install the Coder CLI](../ssh.md#install-the-cli) and sign in:

   ```sh
   coder login <deployment-url>
   ```

1. Start the workspace that you want the app to use.
   Most apps time out if they have to wait for a stopped workspace to start.

1. [Link your Git account](../../personalize/git.md#link-your-git-account).
   Agent apps turn off SSH agent forwarding, so Git in the workspace uses the credentials that Coder provides instead of the keys on your computer.

## How apps find your workspaces

Claude Desktop, the ChatGPT desktop app, and the Antigravity App connect with the `ssh` command on your computer, so they need the configuration that [`coder config-ssh`](../ssh.md#configure-ssh-for-any-client) writes.

By default, `coder config-ssh` writes a wildcard block.
You can type a hostname such as `my-workspace.coder` in any of these apps, but apps that list hosts from `~/.ssh/config` can't show your workspaces.
To list them, run `coder config-ssh --no-wildcard`, as described in [List workspaces in tools that read `~/.ssh/config`](../ssh.md#list-workspaces-in-tools-that-read-sshconfig).

Xum doesn't use your `coder config-ssh` configuration.
It adds its own block to `~/.ssh/config`.

## Keep app data across workspace restarts

Each app keeps its server, its sign-in, and its conversation history in your home directory in the workspace.
If your template doesn't keep the home directory when the workspace restarts, the app installs itself again and asks you to sign in after every restart.
Ask your template administrator which templates keep your home directory.

## Tools in `~/.local/bin`

Installers such as the Codex installer put their command in `~/.local/bin`.
On many images, only a login shell adds that directory to your `PATH`, so `ssh my-workspace.coder codex` reports `command not found` even when the app can find Codex.
To check a tool the way the apps do, run it in a login shell:

```sh
ssh my-workspace.coder 'bash -lc "command -v codex"'
```

To run an AI coding agent from a terminal inside the workspace instead, refer to [Use CLI tools in your workspace](../../cli-tools/index.md).
