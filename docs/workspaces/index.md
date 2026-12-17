---
title: Workspaces
description: Create, connect to, and personalize your Coder workspaces.
icon_path: ./images/icons/users.svg
---

A workspace is a development environment that runs on your organization's infrastructure.
Your platform team builds it from a template, so everyone on a team starts with the same tools and resources.
You connect to it from your own editor, a terminal, or the browser.
To learn how workspaces start, stop, and keep your files, refer to [How workspaces work](./how-workspaces-work.md).

Setting up templates or a deployment?
Refer to [Templates](../templates/index.md) or [Administration](../admin/index.md).

## Start here

1. [Create a workspace](./manage/create.md) from a template your platform team provides.
1. [Connect your editor](./access/index.md), terminal, or browser to the workspace.
1. [Bring your settings](./personalize/index.md): dotfiles, secrets, and access to your Git host.

## Choose how to connect

<div class="cards">

- [VS Code-based editors](./access/ides/vscode-based/index.md): Connect VS Code and editors built on it with the Coder extension.
- [JetBrains IDEs](./access/ides/jetbrains/index.md): Connect IntelliJ IDEA, GoLand, PyCharm, and more through JetBrains Toolbox.
- [SSH](./access/ssh.md): Open a shell from your terminal or any SSH client with the Coder CLI.
- [Web terminal](./access/web-terminal.md): Open a shell in your browser, with nothing to install.
- [Web-based editors](./access/ides/web/index.md): Open code-server and other editors that your template adds in your browser.
- [Remote desktop](./access/remote-desktops.md): Open a graphical desktop that your template adds, from a desktop client or your browser.
- [Coder Desktop](./access/desktop/index.md): Give every workspace a hostname on your macOS or Windows computer.

</div>

For every option, including Zed, Emacs, and agent apps such as Claude Desktop, refer to [Connect to a workspace](./access/index.md).

## Common tasks

<div class="cards">

- [Change your workspace schedule](./manage/schedule.md): Set when your workspace starts and stops.
- [Update to a new template version](./manage/update.md): Pick up the changes your template administrator publishes.
- [Forward a port](./access/port-forwarding.md): Open web apps and services that run in your workspace.
- [Use CLI tools](./cli-tools/index.md): Set up Claude Code, the GitHub CLI, and other tools in your workspace.
- [Share a workspace](./share.md): Give teammates access to your workspace.
- [Use dev containers](./devcontainers/index.md): Run dev containers inside your workspace.

</div>

## Something's wrong?

[Troubleshoot workspaces](./troubleshoot.md) covers the common problems:

- The workspace won't start.
- You can't connect, or the connection drops.
- The workspace stopped when you didn't expect it to.
