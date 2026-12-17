---
title: VS Code-based editors
description: Connect VS Code, Grok Build, Devin Desktop, or Antigravity to your Coder workspace with the Coder extension.
---

These steps cover VS Code itself and the desktop editors built on it: Grok Build, Devin Desktop, and Antigravity.
Each editor connects to your workspace with the Coder extension, which signs in to your Coder deployment and opens a remote SSH session to the workspace.
The page for each editor covers how to install the editor and anything that works differently in it.

## Install the Coder extension

The Coder extension is named **Coder**, and its ID is `coder.coder-remote`.
It's published to the Visual Studio Marketplace and to Open VSX, so you can install it from the extension marketplace built in to each of these editors.

<div class="tabs">

### Extension marketplace

1. In your editor, open the **Extensions** view.

1. Search for `Coder`.

1. Select **Install** on the **Coder** extension.

### VSIX file

1. Download the `.vsix` file from the [latest Coder extension release](https://github.com/coder/vscode-coder/releases/latest).

1. Open the Command Palette (<kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd> or <kbd>Cmd</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd>).

1. Run **Extensions: Install from VSIX** and select the file you downloaded.

   You can also drag the `.vsix` file into the **Extensions** view.

</div>

## Open a workspace

You can open a workspace from the Coder dashboard or from inside your editor.

<div class="tabs">

### Dashboard

1. Open your workspace in the Coder dashboard.

1. Select the button for your editor, such as **VS Code Desktop**.

1. If your browser asks to open the editor, allow it.

The editor signs in to Coder and connects to the workspace.
**VS Code Desktop** is a built-in button.
Buttons for other editors appear only when your template includes them, so ask your template administrator to add the editor's module if you don't see one.

### Editor

1. Open the Command Palette (<kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd> or <kbd>Cmd</kbd>+<kbd>Shift</kbd>+<kbd>P</kbd>).

1. Enter `coder` and select **Coder: Login**.

1. Follow the prompts to sign in to your Coder deployment and copy your session token.

1. Paste the session token when the editor asks for it.

1. Run **Coder: Open Workspace** from the Command Palette and select your workspace.

</div>

## Editor guides

The [VS Code](./vscode.md) page documents the Coder extension's telemetry, support bundles, and connection timeouts.
They apply in every editor on this page, except where the VS Code page notes a difference.

<div class="cards">

- [Visual Studio Code](./vscode.md): Develop in your Coder workspace remotely with VS Code, using the desktop app or the browser.
- [Grok Build](./grok-build.md): Access your Coder workspace over SSH with the Grok Build desktop app, formerly Cursor.
- [Devin Desktop](./devin-desktop.md): Access your Coder workspace with Devin Desktop (formerly Windsurf), the AI-powered code editor, over SSH.
- [Antigravity](./antigravity.md): Access your Coder workspace with the Antigravity agentic code editor over SSH.

</div>
