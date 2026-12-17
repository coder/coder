---
title: ChatGPT desktop app (Codex)
description: Run Codex from the ChatGPT desktop app in your Coder workspace over SSH.
---

The [ChatGPT desktop app](https://chatgpt.com/download/) can run Codex on another machine over SSH.
According to [OpenAI's remote connections docs](https://learn.chatgpt.com/docs/remote-connections), the app starts the Codex app server on the remote machine with SSH.
With a Coder workspace as the remote machine, Codex edits files and runs commands in the workspace.

The app doesn't install Codex in the workspace or sign it in for you.
You do both once, and your home directory keeps them.

## Prerequisites

- The ChatGPT desktop app on your computer.
- A ChatGPT account or an OpenAI API key for Codex.
- The Coder CLI, signed in, and a running workspace.
  For details, refer to [Before you set up an agent app](./index.md#before-you-set-up-an-agent-app).

## List your workspaces in your SSH configuration

OpenAI's docs say that the app reads concrete host aliases from `~/.ssh/config` and ignores pattern-only hosts.
The default `coder config-ssh` configuration has only a wildcard block, so write one entry for each workspace instead:

```sh
coder config-ssh --no-wildcard
```

Run the command again after you create a workspace.

## Install and sign in to Codex in the workspace

1. Open a terminal in the workspace, for example with `ssh my-workspace.coder`.

1. Install Codex with OpenAI's installer:

   ```sh
   curl -fsSL https://chatgpt.com/codex/install.sh | sh
   ```

   The installer puts `codex` in `~/.local/bin` and adds that directory to your `PATH` in `~/.profile`.

1. Open a new terminal so that the `PATH` change applies, then sign in:

   ```sh
   codex login --device-auth
   ```

   Follow the link and enter the code that Codex shows.
   For other ways to sign in, such as an API key, refer to [OpenAI's authentication docs](https://learn.chatgpt.com/docs/auth).

1. From your computer, check that the app can find Codex and that it's signed in:

   ```sh
   ssh my-workspace.coder 'bash -lc "codex login status"'
   ```

   The app runs Codex in a login shell, so check it in one too.
   For why, refer to [Tools in `~/.local/bin`](./index.md#tools-in-localbin).

## Connect from the app

1. In the ChatGPT desktop app, open **Settings** > **Connections** > **SSH**.

1. Find `my-workspace.coder` in the list and turn it on.

   For a workspace with more than one agent, use the `main.my-workspace.owner.coder` form.
   For hostname forms, refer to [Hostnames](../ssh.md#hostnames).

1. Choose a folder in the workspace for your project.

1. Start a chat and ask Codex to run `hostname`.
   The output is your workspace's name.

## Troubleshooting

### The workspace isn't in the SSH list

Run `coder config-ssh --no-wildcard`, then check that `~/.ssh/config` has a `Host` line for the workspace.
The list doesn't show workspaces that you created after you last ran the command.

### Codex isn't found

Check Codex in a login shell:

```sh
ssh my-workspace.coder 'bash -lc "command -v codex"'
```

If the command prints nothing, install Codex again, or add the directory that holds `codex` to your `PATH` in `~/.profile`.

### Commands fail with `bwrap: No permissions to create a new namespace`

Codex runs commands in a sandbox that needs Linux user namespaces.
Some container-based templates don't allow them, so Codex can't start its sandbox there.
Ask your template administrator for a template that allows user namespaces, such as a virtual machine template.
For Codex's sandbox options, refer to [OpenAI's sandboxing docs](https://learn.chatgpt.com/docs/sandboxing).

### The connection times out

Start the workspace before you connect.
The app can time out while a stopped workspace starts.

### Codex can't reach OpenAI

The workspace needs access to `chatgpt.com`, `auth.openai.com`, and `api.openai.com`.
If your deployment restricts outbound traffic, ask your administrator to allow these hosts.

## Next steps

- [Codex with AI Gateway](../../../ai-governance/connect/clients/codex.md): route Codex requests through AI Gateway.
