---
title: Visual Studio Code
description: Develop in your Coder workspace remotely with VS Code, using the desktop app or the browser.
---

You can develop in your Coder workspace remotely with [VS Code](https://code.visualstudio.com/download) on your computer.
VS Code Desktop connects to the workspace with the Coder extension, which the [VS Code-based editors](../vscode-based.md) page shows how to install and use.
To use VS Code in the browser instead, refer to [code-server](../web-ides/code-server.md), which also compares code-server with VS Code Web.

To route VS Code's AI model requests through AI Governance, refer to the [VS Code client setup](../../../../ai-governance/connect/clients/vscode.md).

## VS Code Desktop

VS Code Desktop is a default app for workspaces.

Select **VS Code Desktop** on the workspace page to open the workspace in VS Code.
This installs the [Coder extension](https://github.com/coder/vscode-coder) if you don't have it, signs in to Coder, and connects to the workspace.

![Demo](https://github.com/coder/vscode-coder/raw/main/media/demo.gif?raw=true)

> [!NOTE]
> The **VS Code Desktop** button is hidden when your administrator turns on [browser-only connections](../../../../admin/networking/index.md#browser-only-connections).

<a id="manual-installation"></a>

### Install the extension manually

To install the Coder extension from inside VS Code:

1. Open Quick Open (<kbd>Ctrl</kbd>+<kbd>P</kbd> or <kbd>Cmd</kbd>+<kbd>P</kbd>).

1. Paste the following command and press <kbd>Enter</kbd>:

   ```txt
   ext install coder.coder-remote
   ```

You can also install the `.vsix` file from the [latest release](https://github.com/coder/vscode-coder/releases/latest).

## Local telemetry

The Coder extension records local telemetry to help diagnose extension and workspace connection issues.
Telemetry is stored on your machine.
It is not sent to Coder unless you export it or include it in a support bundle and share that file.

Local telemetry is controlled by the VS Code setting `coder.telemetry.level`:

| Value   | Behavior                                                      |
|---------|---------------------------------------------------------------|
| `off`   | Disable extension telemetry collection.                       |
| `local` | Record telemetry events on this machine. This is the default. |

### Stored data

Telemetry can include diagnostic details such as extension version, VS Code version, operating system, machine and session identifiers, deployment URL, workspace and agent names, command outcomes, connection state, request routes, timing, and error details.
It does not intentionally collect source code, terminal contents, tokens, or credentials.

### Tracked activity

The exact events vary by extension version.
For a comprehensive list of current events, properties, and attributes, refer to the [extension event reference](https://github.com/coder/vscode-coder/blob/main/src/instrumentation/EVENTS.md).
The following categories summarize the diagnostic signals the extension might record:

| Area                           | Examples                                                                                     |
|--------------------------------|----------------------------------------------------------------------------------------------|
| Extension lifecycle            | Activation, deployment initialization, and configuration loading.                            |
| Authentication and credentials | Sign-in state, token refresh, logout, credential storage, and deployment recovery.           |
| Commands and diagnostics       | Command outcomes, telemetry exports, support bundle creation, ping, and speed tests.         |
| Workspace workflows            | Workspace selection, open attempts, dev container handoff, start, and update prompts.        |
| CLI and remote setup           | CLI binary resolution, download, verification, configuration, and setup through SSH handoff. |
| Connection health              | Workspace and agent state transitions, reconnects, SSH process health, and network samples.  |
| HTTP diagnostics               | Normalized routes, status classes, and latency rollups.                                      |

### Storage and retention

The extension stores telemetry as JSON Lines files in its VS Code global storage under a `telemetry` directory.
Files rotate at 5&nbsp;MiB, are kept for up to 30&nbsp;days, and are capped at 100&nbsp;MiB total by default.

You can tune local retention with the advanced `coder.telemetry.local` setting.
Most users should keep the default values.

### Diagnostics and support bundles

The extension includes commands for collecting diagnostics from VS Code:

- **Coder: Export Telemetry** exports only local telemetry.
  Choose a date range and JSON or OpenTelemetry Protocol (OTLP) JSON zip format, then review the file before sharing it.
- **Coder: Create Support Bundle** runs `coder support bundle` and adds local extension logs, proxy and Remote-SSH logs, selected settings, and telemetry under `vscode-logs/`.
  Only configured values for `coder.globalFlags`, `coder.headerCommand`, and `coder.tlsCertRefreshCommand` are masked.
  Review other settings before sharing.
  With Coder CLI version 2.36.0 or later and a reachable workspace agent that supports file collection, it also collects remote editor server logs under `agent/workspace_files/`.
  Bundles created with the CLI alone don't include local VS Code diagnostics.
  Follow the [VS Code support bundle procedure](../../../../support/support-bundle.md#vs-code) to select a workspace, confirm collection, and save the archive.
- **Coder: View Logs** opens SSH proxy logs in VS Code.

Support bundles can contain sensitive diagnostic data.
Review the generated bundle before sharing it.
Learn more about [support bundles](../../../../support/support-bundle.md).

## Connection timeouts and reconnects

The Coder extension sets SSH keepalive and Remote - SSH reconnection defaults for Coder workspaces.
If your connection drops while the workspace is under heavy load, such as memory pressure, you can relax these settings.

### SSH keepalives

The extension writes these keepalive options to the SSH configuration it generates for Coder workspaces:

| Option                | Default | Behavior                                   |
|-----------------------|---------|--------------------------------------------|
| `ServerAliveInterval` | `10`    | Sends a keepalive every 10&nbsp;seconds.   |
| `ServerAliveCountMax` | `3`     | Disconnects after 3 unanswered keepalives. |

With these defaults, the SSH client disconnects after about 30&nbsp;seconds without a response from the workspace.
To tolerate longer stalls, override the options in the `coder.sshConfig` VS Code setting:

```json
{
  "coder.sshConfig": ["ServerAliveCountMax=30"]
}
```

This example disconnects after about 5&nbsp;minutes without a response.
To remove a default option, set it to an empty value, such as `"ServerAliveCountMax="`.
The new values apply the next time you connect to the workspace.
If you're already connected, reload the window.

The extension merges SSH options from these sources, from highest to lowest precedence:

1. The `coder.sshConfig` VS Code setting.
1. Options passed to `coder config-ssh --ssh-option`.
1. Deployment-wide options that an administrator sets with [`CODER_SSH_CONFIG_OPTIONS`](../../../../reference/cli/server/index.md#--ssh-config-options).

### Reconnection settings

When you connect to a workspace, the extension writes these `remote.SSH.*` settings, in seconds, to your user settings.
They apply to all SSH hosts, not only Coder workspaces.

| Purpose                          | Setting                                                                                  | Set on connect                   | Recommended              |
|----------------------------------|------------------------------------------------------------------------------------------|----------------------------------|--------------------------|
| Connection timeout               | `connectTimeout`                                                                         | Raised to at least `1800`        | `1800` (30&nbsp;minutes) |
| Server lifetime after disconnect | `reconnectionGraceTime` (VS Code, Devin Desktop) or `serverShutdownTimeout` (Grok Build) | `28800` (8&nbsp;hours), if unset | `86400` (24&nbsp;hours)  |
| Reconnection attempts            | `maxReconnectionAttempts` (VS Code, Devin Desktop)                                       | `null` (8 attempts), if unset    | `null` (8 attempts)      |

To apply the recommended values, run **Coder: Apply Recommended SSH Settings** from the Command Palette.
This command overwrites any values you set for these settings.
If you're connected to a workspace, reload the window to apply them.

On Devin Desktop, the extension writes the same values to the matching `remote.devinSSH.*` settings.
Antigravity has no equivalent settings.
`reconnectionGraceTime` only applies to Linux workspaces, and only after the remote server restarts.

These settings control how long your editor waits to connect, how long the remote server waits for you to reconnect, and how many times your editor retries.
They don't change when the SSH connection itself times out.
To adjust the SSH connection timeout, use `coder.sshConfig`.

## VS Code extensions

You can add extensions to VS Code in your workspace in several ways:

1. Use the [public extension marketplaces](#use-the-public-extensions-marketplaces) with Code Web (code-server).
1. Install an extension [from its `vsix` file at the command line](#install-extensions-using-a-vsix-file-at-the-command-line).
1. Install an extension [from a marketplace at the command line](#install-from-a-marketplace-at-the-command-line).
1. Ask your template administrator to [add extensions to the workspace image](../../../../templates/extending-templates/web-ides.md#add-vs-code-extensions-to-custom-images).

<a id="using-the-public-extensions-marketplaces"></a>

### Use the public extensions marketplaces

You can manually add an extension while you're working in the Code Web IDE.
The extensions can be from Coder's public marketplace, Eclipse Open VSX's public marketplace, or the Eclipse Open VSX _local_ marketplace.

![Code Web Extensions](../../../../images/ides/code-web-extensions.png)

> [!NOTE]
> Microsoft does not allow any unofficial VS Code IDE to connect to the extension marketplace.

<a id="adding-extensions-to-custom-images"></a>

<a id="adding-extensions-to-custom-images"></a>

### Add extensions to custom images

A template administrator can build extensions into your workspace image so that they're installed when the workspace starts.
For the steps, refer to [Add VS Code extensions to custom images](../../../../templates/extending-templates/web-ides.md#add-vs-code-extensions-to-custom-images).

<a id="installing-extensions-using-its-vsix-file-at-the-command-line"></a>

### Install extensions using a `vsix` file at the command line

In the workspace terminal or the terminal inside code-server, install an extension from a `.vsix` file that you downloaded from a marketplace:

```console
/path/to/code-server --install-extension /vsix/GitHub.copilot.vsix
```

<a id="installing-from-a-marketplace-at-the-command-line"></a>

### Install from a marketplace at the command line

In the workspace terminal or the terminal inside code-server, run the following command.
Replace `GitHub.copilot` with the ID of the extension you want to install.

```console
SERVICE_URL=https://extensions.coder.com/api ITEM_URL=https://extensions.coder.com/item /path/to/code-server --install-extension GitHub.copilot
```

To install from the Open VSX public marketplace instead, run:

```console
SERVICE_URL=https://open-vsx.org/vscode/gallery ITEM_URL=https://open-vsx.org/vscode/item /path/to/code-server --install-extension GitHub.copilot
```

<a id="using-vs-code-desktop"></a>

### Use VS Code Desktop

For your local VS Code to pick up extension files in your Coder workspace, run this command in your workspace terminal:

```console
code --extensions-dir ~/.vscode-server/extensions --install-extension "$extension"
```

To run it every time the workspace starts, ask your template administrator to add it to the template's `startup_script`.
