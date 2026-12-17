---
title: Grok Build
description: Access your Coder workspace over SSH with the Grok Build desktop app, formerly Cursor.
---

[Grok Build](https://grok.com/product/build) (formerly Cursor) is an AI coding app.
Its desktop app includes an IDE built on top of VS Code.

Follow this guide to use Grok Build to access your Coder workspaces.

If your team uses Grok Build regularly, ask your Coder administrator to add the [Cursor module](https://registry.coder.com/modules/cursor) to your template.
The module keeps its original name.

## Install Grok Build

Grok Build can connect to a Coder workspace using the Coder extension:

1. [Install Grok Build](https://docs.grok.com/build/agents-window/help/getting-started/install) on your local machine.

1. Open Grok Build and sign in, or create an account if you don't have one already.

## Install the Coder extension

Complete these steps in the IDE window of the Grok Build desktop app, not in the Agents Window.
To open the IDE, select **IDE** in the top right of the Agents Window, or run **Open IDE** from the Command Palette.

1. You can install the Coder extension through the Marketplace built in to Grok Build or manually.

   <div class="tabs">

   ## Extension Marketplace

   1. Search for Coder from the Extensions Pane and select **Install**.

   1. Coder Remote uses the **Remote - SSH extension** to connect.

      You can find it in the **Extension Pack** tab of the Coder extension.

   ## Manually

   1. Download the [latest vscode-coder extension](https://github.com/coder/vscode-coder/releases/latest) `.vsix` file.

   1. Drag the `.vsix` file into the extensions pane of Grok Build.

      Alternatively:

      1. Open the Command Palette (<kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd> or <kbd>Cmd</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd>) and search for `vsix`.

      1. Select **Extensions: Install from VSIX** and select the vscode-coder extension you downloaded.

   </div>

1. Coder Remote uses the **Remote - SSH extension** to connect.

   You can find it in the **Extension Pack** tab of the Coder extension.

## Open a workspace in Grok Build

1. From the Grok Build Command Palette (<kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd> or <kbd>Cmd</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd>), enter `coder` and select **Coder: Login**.

1. Follow the prompts to login and copy your session token.

   Paste the session token in the **Paste your API key** box in Grok Build.

1. Select **Open Workspace** or use the Command Palette to run **Coder: Open Workspace**.
