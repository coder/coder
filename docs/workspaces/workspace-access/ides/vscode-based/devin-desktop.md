---
title: Devin Desktop
description: Access your Coder workspace with Devin Desktop (formerly Windsurf), the AI-powered code editor, over SSH.
---

[Devin Desktop](https://devin.ai/desktop) is Cognition's AI-powered code editor designed for AI-assisted development.
Cognition, the maker of the Devin autonomous coding agent, rebranded the Windsurf Editor (formerly Codeium) as Devin Desktop on June 2, 2026.
If you installed Windsurf before that date, it updated to Devin Desktop automatically, and your plan, extensions, and settings were carried over.

Devin Desktop is built on VS Code, so it connects to your workspace with the Coder extension.
If your team uses Devin Desktop regularly, ask your template administrator to add the [devin-desktop module](https://registry.coder.com/modules/coder/devin-desktop) to your template.

## Install Devin Desktop

1. [Install Devin Desktop](https://docs.devin.ai/desktop/install) on your local machine.

1. Open Devin Desktop and select **Get started**.

1. Import your settings from another IDE, or select **Start fresh**.

1. Complete the setup flow and [log in to Devin](https://app.devin.ai/auth/login), or [create a Devin account](https://app.devin.ai/auth/signup) if you don't have one.

## Connect to a workspace

1. [Install the Coder extension](../vscode-based.md#install-the-coder-extension).

   ![Coder extension in Devin Desktop](../../../../images/user-guides/ides/windsurf-coder-extension.png)

1. [Open a workspace](../vscode-based.md#open-a-workspace) from the dashboard or with **Coder: Open Workspace**.

   After you sign in, Devin Desktop prompts you to open a workspace.

Devin Desktop keeps its SSH settings under `remote.devinSSH.*` instead of `remote.SSH.*`.
For how the Coder extension sets them, refer to [Reconnection settings](./vscode.md#reconnection-settings).
