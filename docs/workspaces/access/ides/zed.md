---
title: Zed
description: Access your Coder workspace with the Zed collaborative code editor over SSH.
---

[Zed](https://zed.dev/) is an [open-source](https://github.com/zed-industries/zed) multiplayer code editor from the creators of Atom and Tree-sitter.
It connects to your workspace over SSH, using the SSH configuration that the Coder CLI writes.

To route Zed's language model requests through AI Gateway, refer to the [Zed client setup](../../../ai-governance/connect/clients/zed.md).

<a id="use-zed-to-connect-to-coder-via-ssh"></a>

## Connect to a workspace with Zed

Use the Coder CLI to log in and configure SSH, then connect to your workspace with Zed:

1. [Install Zed](https://zed.dev/docs/).
1. Install the Coder CLI:

   <div class="tabs">

   ### Linux/macOS

   The install script is the fastest way to install Coder on Linux/macOS:

   ```sh
   curl -fsSL https://coder.com/install.sh | sh
   ```

   For standalone binaries, system packages, and other installation methods, visit the [Coder downloads page](https://coder.com/downloads).

   ### Windows

   Download the Windows installer (`.exe`) or standalone binary (`.zip`) from the [Coder downloads page](https://coder.com/downloads).

   ![Windows setup wizard](../../../images/install/windows-installer.png)

   Alternatively, you can use the [`winget`](https://learn.microsoft.com/en-us/windows/package-manager/winget/#use-winget) package manager to install Coder:

   ```ps1
   winget install Coder.Coder
   ```

   </div>

   For more ways to install the CLI, refer to [Install the CLI](../ssh.md#install-the-cli).

   For more ways to install the CLI, refer to [Install Coder](../../../install/index.md).

1. Log in to your Coder deployment and authenticate when prompted:

   ```sh
   coder login coder.example.com
   ```

1. Configure Coder SSH:

   ```sh
   coder config-ssh
   ```

1. Connect to the workspace via SSH:

   ```sh
   zed ssh://coder.workspace-name
   ```

   Or use Zed's [Remote Development](https://zed.dev/docs/remote-development#setup) to connect to the workspace:

   ![Zed open remote project](../../../images/zed/zed-ssh-open-remote.png)

> [!NOTE]
> If you have suggestions or run into issues, [create a GitHub issue](https://github.com/coder/coder/issues) or share in the [Coder Discord](https://discord.gg/coder).
