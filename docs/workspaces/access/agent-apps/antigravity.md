---
title: Antigravity App
description: Connect the Antigravity App to your Coder workspace over SSH.
---

The [Antigravity App](https://antigravity.google/download) is Google's desktop agent app.
Its [Connect over SSH](https://antigravity.google/docs/ssh) feature runs Antigravity's agents on another machine, so with a Coder workspace, the agents edit files and run commands in the workspace.

The Antigravity App is a different app from the Antigravity IDE.
To use the IDE with Coder, refer to [Antigravity](../ides/vscode-based/antigravity.md).

According to Google's docs, the app installs its server in `~/.antigravity-hub-server/` in the workspace and keeps agent data in `~/.gemini/`.

## Prerequisites

- The Antigravity App on your computer, in a version with Connect over SSH.
- A Google account for Antigravity.
- The Coder CLI, signed in, and a running workspace.
  For details, refer to [Before you set up an agent app](./index.md#before-you-set-up-an-agent-app).
- A 64-bit Linux workspace image based on glibc.
  Google's docs say the app doesn't support musl-based images, such as Alpine.

## Connect to a workspace

1. Configure SSH for your workspaces:

   ```sh
   coder config-ssh
   ```

   To pick workspaces from the app's **SSH Config** list instead of typing their names, run `coder config-ssh --no-wildcard`.

1. In the Antigravity App, open the command palette and select **Connect to SSH Host...**.

1. Type `my-workspace.coder`, or select it under **SSH Config**.

   For a workspace with more than one agent, use the `main.my-workspace.owner.coder` form.
   For hostname forms, refer to [Hostnames](../ssh.md#hostnames).

1. In the new window, whose title ends with `(SSH: my-workspace.coder)`, sign in with your Google account.
   The app saves this sign-in in the workspace.

Agents keep running in the workspace when you close the window.
They stop when the workspace stops, for example when it reaches its [autostop time](../../manage/schedule.md).

## Remove the server from a workspace

1. In the Antigravity App, select **Stop SSH Server...** for the workspace.

1. Delete the server and agent data in the workspace, as Google's docs describe:

   ```sh
   rm -rf ~/.antigravity-hub-server ~/.gemini
   ```

## Troubleshooting

The app reports errors as codes, such as `UNSUPPORTED_HOST` or `INSTALL_FAILED`.
For what each code means, refer to [Google's Connect over SSH docs](https://antigravity.google/docs/ssh).

### The connection times out

Start the workspace before you connect.
The app can time out while a stopped workspace starts.

### The app can't read your environment

Google's docs say that the app reads your environment from a login shell and stops waiting after 10 seconds.
Keep `~/.bashrc` and `~/.profile` fast, and don't print output from them in non-interactive shells.

### The server can't download or sign in

The workspace needs access to the hosts in [Google's network requirements for Antigravity](https://antigravity.google/docs/business/networking).
If your deployment restricts outbound traffic, ask your administrator to allow these hosts.
