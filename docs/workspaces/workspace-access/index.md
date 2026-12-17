---
title: Connect to a workspace
description: Choose how to connect to your Coder workspace, from SSH and your IDE to a web terminal, remote desktop, and forwarded ports.
icon_path: ./images/icons/access.svg
---

Connect to your workspace from your browser, a terminal, or an app on your local machine.
Your template decides which apps appear on the workspace page, so start with the method that fits your tools.

![Workspace View](../../images/user-guides/workspace-view-connection-annotated.png)

## Choose a method

| Tool                                                                       | Runs where                                                                                              | Needs                                                           | Page                                                  |
|----------------------------------------------------------------------------|---------------------------------------------------------------------------------------------------------|-----------------------------------------------------------------|-------------------------------------------------------|
| Coder Desktop                                                              | Your computer (macOS or Windows)                                                                        | The Coder Desktop app and administrator rights on your computer | [Coder Desktop](./desktop/index.md)                   |
| SSH                                                                        | Your terminal                                                                                           | The `coder` CLI                                                 | [SSH](./ssh.md)                                       |
| Web terminal                                                               | Your browser                                                                                            | Nothing                                                         | [Web terminal](./web-terminal.md)                     |
| VS Code and VS Code-based editors (Grok Build, Devin Desktop, Antigravity) | Your computer                                                                                           | The editor and the Coder extension                              | [VS Code-based editors](./ides/vscode-based/index.md) |
| Web-based editors (code-server, VS Code Web, Jupyter, and more)            | Your browser                                                                                            | An app for the editor in your template                          | [Web-based editors](./ides/web/index.md)              |
| JetBrains IDEs                                                             | Your computer                                                                                           | JetBrains Toolbox and the Coder provider                        | [JetBrains IDEs](./ides/jetbrains/index.md)           |
| Zed                                                                        | Your computer                                                                                           | Zed and the `coder` CLI                                         | [Zed](./ides/zed.md)                                  |
| Emacs TRAMP                                                                | Your computer                                                                                           | Emacs and SSH configured with `coder config-ssh`                | [Emacs TRAMP](./ides/emacs-tramp.md)                  |
| Agent apps (Claude Desktop)                                                | Your computer                                                                                           | The agent app and the `coder` CLI, signed in                    | [Agent apps](./agent-apps/index.md)                   |
| Remote desktop                                                             | A Remote Desktop Protocol (RDP), Amazon DCV, or Virtual Network Computing (VNC) client, or your browser | Remote desktop support in your template                         | [Remote desktop](./remote-desktops.md)                |
| Ports                                                                      | Your browser or local tools                                                                             | Coder Desktop, the `coder` CLI, or the dashboard                | [Ports and port forwarding](./port-forwarding.md)     |

Deployment operators can learn how connection types affect performance in [Plan your deployment](../../install/plan/index.md).

<a id="coder-desktop"></a>

## Coder Desktop

[Coder Desktop](./desktop/index.md) is a native app that connects your computer to your workspaces through a virtual private network (VPN) tunnel.
Every workspace gets a hostname, such as `my-workspace.coder`, that works with any SSH client, browser, or IDE, and every port in the workspace is forwarded for you.
It also syncs files between a local directory and your workspace.

<a id="install-the-cli"></a>
<a id="through-the-cli"></a>
<a id="configure-ssh"></a>
<a id="run-remote-commands-with-quoting"></a>
<a id="running-remote-commands-with-quoting"></a>

## SSH

Use `coder ssh` to open a shell from your terminal, or run `coder config-ssh` once to reach every workspace from any SSH client with `ssh my-workspace.coder`.
SSH also lets you copy files with `scp` and `rsync`.
To install the CLI and set up SSH, refer to [SSH](./ssh.md).

## Web terminal

The [web terminal](./web-terminal.md) opens a shell in your workspace from the dashboard, with no local setup.
Select **Terminal** on the workspace page.

<a id="visual-studio-code"></a>
<a id="grok-build"></a>
<a id="devin-desktop"></a>
<a id="antigravity"></a>

## VS Code and VS Code-based editors

VS Code and editors built on it, such as Grok Build, Devin Desktop, and Antigravity, connect to your workspace with the Coder extension.
Refer to [VS Code-based editors](./ides/vscode-based/index.md).

<a id="code-server"></a>
<a id="other-web-ides"></a>

## Web-based editors

Web-based editors, such as code-server, VS Code Web, and JupyterLab, run in your workspace and open in your browser.
They appear as apps on the workspace page when your template includes them.
Refer to [Web-based editors](./ides/web/index.md).

## JetBrains IDEs

JetBrains IDEs, such as IntelliJ IDEA, GoLand, and PyCharm, connect through JetBrains Toolbox.
Refer to [JetBrains IDEs](./ides/jetbrains/index.md).

## Zed

[Zed](./ides/zed.md) connects to your workspace over SSH.

## Emacs TRAMP

[Emacs TRAMP](./ides/emacs-tramp.md) edits files in your workspace over SSH from Emacs on your computer.

<a id="claude-desktop"></a>

## Agent apps

Some apps on your computer, such as [Claude Desktop](./agent-apps/claude-desktop.md), can work in your workspaces when the `coder` CLI is installed and signed in.
Refer to [Agent apps](./agent-apps/index.md).

<a id="remote-desktops"></a>

## Remote desktop

Connect to a graphical desktop in your workspace with RDP, Amazon DCV, or VNC, from a desktop client or your browser.
Refer to [Remote desktop](./remote-desktops.md).

<a id="ports-and-port-forwarding"></a>

## Ports

Open web apps and other services that run in your workspace, and share them with others.
Use Coder Desktop, `coder port-forward`, the **Open ports** button on the workspace page, or SSH.
Refer to [Ports and port forwarding](./port-forwarding.md).
