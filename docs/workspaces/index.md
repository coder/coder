---
title: Workspaces
description: Create, connect to, and personalize your Coder workspaces.
icon_path: ./images/icons/users.svg
---

A workspace is a development environment that runs on your organization's infrastructure.
Your platform team builds it from a template, so everyone on a team starts with the same tools and resources.
You connect to it from your own editor, a terminal, or the browser.
To learn how workspaces start, stop, and keep your files, refer to [How workspaces work](./workspace-lifecycle.md).

Setting up templates or a deployment?
Refer to [Templates](../templates/index.md) or [Administration](../admin/index.md).

## Start here

1. [Create a workspace](./workspace-management/create.md) from a template your platform team provides.
1. [Connect your editor](./workspace-access/index.md), terminal, or browser to the workspace.
1. [Bring your settings](./personalize.md): dotfiles, secrets, and access to your Git host.

## Choose how to connect

| Tool                                    | Runs where                      | Needs                                     | Page                                                             |
|-----------------------------------------|---------------------------------|-------------------------------------------|------------------------------------------------------------------|
| VS Code and VS Code-based editors       | Desktop app                     | The Coder extension                       | [VS Code-based editors](./workspace-access/ides/vscode-based.md) |
| JetBrains IDEs                          | Desktop app                     | JetBrains Toolbox with the Coder provider | [JetBrains IDEs](./workspace-access/ides/jetbrains/index.md)     |
| SSH clients and terminal editors        | Your terminal                   | The Coder CLI                             | [SSH](./workspace-access/ssh.md)                                 |
| Web terminal                            | Browser                         | Nothing to install                        | [Web terminal](./workspace-access/web-terminal.md)               |
| code-server and other web-based editors | Browser                         | An app that your template adds            | [Web-based editors](./workspace-access/ides/web-ides.md)         |
| Remote desktop                          | Desktop client or browser       | A desktop that your template adds         | [Remote desktops](./workspace-access/remote-desktops.md)         |
| Coder Desktop                           | Desktop app (macOS and Windows) | Coder Desktop                             | [Coder Desktop](./desktop/index.md)                              |

For every option, including Zed, Emacs, and agent apps such as Claude Desktop, refer to [Connect to a workspace](./workspace-access/index.md).

## Common tasks

- [Change your workspace schedule](./workspace-management/workspace-scheduling.md)
- [Update to a new template version](./workspace-management/update.md)
- [Forward a port](./workspace-access/port-forwarding.md)
- [Use CLI tools such as Claude Code and the GitHub CLI](./cli-tools.md)
- [Share a workspace](./shared-workspaces.md)
- [Use dev containers](./devcontainers/index.md)

## Something's wrong?

[Troubleshoot workspaces](./troubleshooting.md) covers the common problems:

- The workspace won't start.
- You can't connect, or the connection drops.
- The workspace stopped when you didn't expect it to.

<children></children>
