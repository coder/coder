---
title: Connect to a workspace
description: Choose how to connect to your Coder workspace, from SSH and your IDE to a web terminal, remote desktop, and forwarded ports.
icon_path: ./images/icons/access.svg
---

Connect to your workspace from your browser, a terminal, or an app on your local machine.
Your template decides which apps appear on the workspace page, so start with the method that fits your tools.

![Workspace View](../../images/user-guides/workspace-view-connection-annotated.png)

## Choose a method

<a id="agent-apps"></a>
<a id="antigravity"></a>
<a id="claude-desktop"></a>
<a id="code-server"></a>
<a id="coder-desktop"></a>
<a id="configure-ssh"></a>
<a id="devin-desktop"></a>
<a id="emacs-tramp"></a>
<a id="grok-build"></a>
<a id="install-the-cli"></a>
<a id="jetbrains-ides"></a>
<a id="other-web-ides"></a>
<a id="ports"></a>
<a id="ports-and-port-forwarding"></a>
<a id="remote-desktop"></a>
<a id="remote-desktops"></a>
<a id="run-remote-commands-with-quoting"></a>
<a id="running-remote-commands-with-quoting"></a>
<a id="ssh"></a>
<a id="through-the-cli"></a>
<a id="visual-studio-code"></a>
<a id="vs-code-and-vs-code-based-editors"></a>
<a id="web-based-editors"></a>
<a id="web-terminal"></a>
<a id="zed"></a>

<div class="cards">

- [Coder Desktop](./desktop/index.md): Connect from macOS or Windows through a virtual private network (VPN) tunnel, with a hostname for every workspace and file sync. Needs administrator rights on your computer.
- [SSH](./ssh.md): Open a shell with `coder ssh`, or reach every workspace from any SSH client after `coder config-ssh`.
- [Web terminal](./web-terminal.md): Open a shell in your browser from the workspace page, with nothing to install.
- [VS Code-based editors](./ides/vscode-based/index.md): Connect VS Code, Grok Build, Devin Desktop, or Antigravity with the Coder extension.
- [Web-based editors](./ides/web/index.md): Open code-server, VS Code Web, Jupyter, and more in your browser when your template includes them.
- [JetBrains IDEs](./ides/jetbrains/index.md): Connect IntelliJ IDEA, GoLand, PyCharm, and more through JetBrains Toolbox.
- [Zed](./ides/zed.md): Connect Zed on your computer over SSH.
- [Emacs TRAMP](./ides/emacs-tramp.md): Edit files in your workspace over SSH from Emacs on your computer.
- [Agent apps](./agent-apps/index.md): Let apps such as Claude Desktop work in your workspaces through the signed-in `coder` CLI.
- [Remote desktop](./remote-desktops.md): Connect to a graphical desktop with a Remote Desktop Protocol (RDP), Amazon DCV, or Virtual Network Computing (VNC) client, or from your browser.
- [Ports and port forwarding](./port-forwarding.md): Open and share web apps and services that run in your workspace.

</div>

Deployment operators can learn how connection types affect performance in [Plan your deployment](../../install/plan/index.md).
