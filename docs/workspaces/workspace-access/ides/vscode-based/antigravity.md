---
title: Antigravity
description: Access your Coder workspace with the Antigravity agentic code editor over SSH.
---

[Antigravity](https://antigravity.google/) is Google's desktop IDE.
It's built on VS Code, so it connects to your workspace with the Coder extension.

<a id="template-configuration"></a>

If your team uses Antigravity regularly, ask your template administrator to add the [Antigravity module](https://registry.coder.com/modules/coder/antigravity) to your template, as shown in [Desktop IDE buttons](../../../../templates/extending-templates/web-ides.md#desktop-ide-buttons).

## Install Antigravity

1. [Install Antigravity](https://antigravity.google/) on your local machine.

1. Open Antigravity and sign in with your Google account.

## Connect to a workspace

1. [Install the Coder extension](../vscode-based.md#install-the-coder-extension).

1. [Open a workspace](../vscode-based.md#open-a-workspace) from the dashboard or with **Coder: Open Workspace**.

   After you sign in, Antigravity prompts you to open a workspace.

Antigravity has no equivalent of the Remote - SSH reconnection settings that the Coder extension sets in VS Code.
For details, refer to [Reconnection settings](./vscode.md#reconnection-settings).
