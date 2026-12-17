---
title: Grok Build
description: Access your Coder workspace over SSH with the Grok Build desktop app, formerly Cursor.
---

[Grok Build](https://grok.com/product/build) (formerly Cursor) is an AI coding app.
Its desktop app includes an IDE built on top of VS Code, so it connects to your workspace with the Coder extension.

If your team uses Grok Build regularly, ask your template administrator to add the [Cursor module](https://registry.coder.com/modules/cursor) to your template.
The module keeps its original name.

To run Grok Build Cloud Agents in your Coder workspaces, refer to [Agent Relay for Grok Build](../../../../agent-relay/cursor.md).

## Install Grok Build

1. [Install Grok Build](https://docs.grok.com/build/agents-window/help/getting-started/install) on your local machine.

1. Open Grok Build and sign in, or create an account if you don't have one.

## Connect to a workspace

Complete these steps in the IDE window of the Grok Build desktop app, not in the Agents Window.
To open the IDE, select **IDE** in the top right of the Agents Window, or run **Open IDE** from the Command Palette.

1. [Install the Coder extension](../vscode-based.md#install-the-coder-extension).

   The Coder extension uses the **Remote - SSH** extension to connect.
   You can find it in the **Extension Pack** tab of the Coder extension.

1. [Open a workspace](../vscode-based.md#open-a-workspace) from the dashboard or with **Coder: Open Workspace**.

In Grok Build, the remote server lifetime setting is `remote.SSH.serverShutdownTimeout`.
For how the Coder extension sets it, refer to [Reconnection settings](./vscode.md#reconnection-settings).
