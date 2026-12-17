---
title: Web terminal
description: Use the browser-based web terminal to run commands in your workspace without any local setup.
---

The web terminal is a browser-based terminal that opens a shell in your workspace from the Coder dashboard.
It's available in every workspace and needs no setup.

![Terminal Access](../../images/user-guides/terminal-access.png)

## What the web terminal provides

The web terminal uses [xterm.js](https://xtermjs.org/), a widely used terminal emulator, over a WebSocket connection to your workspace.

### Key features

- **Instant access**:
  Select the terminal icon in your workspace to open a shell session
- **Persistent sessions**:
  You can resume your terminal after a page refresh or a network interruption
- **Full Unicode support**:
  Displays international characters and emojis correctly
- **Clickable links**:
  Detects URLs and makes them clickable
- **Copy and paste**:
  Select text to copy it to your clipboard

<a id="accessing-the-terminal"></a>

## Access the terminal

### From the dashboard

1. Go to your workspace in the Coder dashboard.
1. Select the **Terminal** button or icon.

The terminal opens in a new browser tab or window and connects to your workspace agent.

### Direct URL access

You can bookmark or share direct terminal URLs:

```txt
https://coder.example.com/@username/workspace-name/terminal
```

To open a specific agent in a workspace with more than one agent:

```txt
https://coder.example.com/@username/workspace-name.agent-name/terminal
```

<a id="architecture"></a>
<a id="how-it-works"></a>
<a id="reconnection--persistence"></a>

## Reconnection and persistence

Your browser connects to the workspace agent through the Coder control plane over a WebSocket.
The agent runs your shell, for example `bash`, `zsh`, or `fish`, in a pseudo-terminal.

If the connection drops, the terminal reconnects to the same session:

- The workspace agent buffers output while you're disconnected.
- Your shell session keeps running while the browser is connected and for about 5&nbsp;minutes after it disconnects, then it ends.

## Customization

### Font selection

You can change the terminal font in your user settings:

1. Select your avatar in the top-right corner.
1. Select **Account** > **Appearance**.
1. Choose a font:
   - **Geist Mono** (default)
   - **IBM Plex Mono**
   - **Fira Code** (with ligatures)
   - **JetBrains Mono**
   - **Source Code Pro**

The font change applies immediately to all open terminal sessions.

### Font size

You can change the terminal font size in your user settings:

1. Select your avatar in the top-right corner.
1. Select **Account** > **Appearance**.
1. Choose your preferred **Font size**.

<a id="rendering-engine"></a>

### Rendering engine

Your administrator can change the renderer that the web terminal uses for the whole deployment, as described in [Web terminal administration](../../admin/setup/web-terminal.md).

## Keyboard shortcuts

The Web Terminal supports standard terminal keybindings:

| Shortcut                            | Action                              |
|-------------------------------------|-------------------------------------|
| `Ctrl+Shift+C` (Mac: `Cmd+Shift+C`) | Copy selected text                  |
| `Ctrl+Shift+V` (Mac: `Cmd+Shift+V`) | Paste from clipboard                |
| `Shift+Enter`                       | Insert literal newline              |
| `Ctrl+C`                            | Send interrupt (SIGINT)             |
| `Ctrl+D`                            | Send end of file (EOF) / exit shell |
| `Ctrl+Z`                            | Suspend process (SIGTSTP)           |

<a id="copypaste-behavior"></a>

### Copy and paste behavior

- **Auto-copy**:
  Selecting text automatically copies it to your clipboard
- **Paste**:
  Use the standard paste shortcut or middle-click (on Linux/X11)
- **Browser permissions**:
  First paste might prompt for clipboard access

## URL handling

The terminal automatically detects URLs and makes them clickable.
When you select a URL:

- **External URLs** (for example, `https://example.com`) open in a new tab
- **Localhost URLs** (for example, `http://localhost:3000`) are automatically port-forwarded through Coder's [port forwarding](./port-forwarding.md) system
- **Port-forwarded URLs** use your configured workspace proxy

This lets you open development servers that run in your workspace.

## Advanced usage

### Custom commands

You can open a terminal with a specific command by adding a query parameter:

```txt
https://coder.example.com/@user/workspace/terminal?command=htop
```

When a `?command=` parameter is present, a confirmation dialog is shown before the command executes.
The user must select **Run command** to proceed or **Cancel** to close the terminal window.
This prevents external links from silently executing arbitrary commands in a workspace.

A terminal shown inside a frame, such as an `<iframe>` on another page, ignores the `?command=` parameter.
No dialog is shown and a plain shell opens instead.
To run a command from a link, open the link in its own browser tab or window.

Template-configured apps that use the `command` attribute in [`coder_app`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) are trusted and bypass the confirmation dialog.
These apps use the `?app=` parameter internally, which resolves the command from the agent's app list.

### Container selection

For workspaces with multiple Docker containers, specify which container to connect to:

```txt
https://coder.example.com/@user/workspace/terminal?container=sidecar
```

You can also specify the container user:

```txt
https://coder.example.com/@user/workspace/terminal?container=app&container_user=node
```

> [!NOTE]
> This feature only works with Docker containers.

### Debug mode

Enable debug information to monitor connection latency:

```txt
https://coder.example.com/@user/workspace/terminal?debug
```

This displays the current latency to your selected workspace proxy in the bottom-right corner.

## Configuration file support

The Web Terminal uses xterm.js under the hood, which is configured programmatically rather than through a configuration file.
However, you can customize various aspects:

### User-side customization

End-users can customize:

- **Font family** in **Account** > **Appearance**
- **Shell environment** via dotfiles or shell rc files
- **TERM variable** is automatically set to `xterm-256color`

### Shell configuration

The terminal respects your shell's configuration files:

```sh
# ~/.bashrc or ~/.zshrc
export PS1="\u@\h:\w\$ "  # Custom prompt
alias ll="ls -lah"         # Custom aliases

# Set terminal colors
export CTERM=xterm-256color
```

## Troubleshooting

### Connection issues

If the terminal fails to connect:

1. **Check workspace status**:
   Make sure your workspace is running
2. **Verify agent health**:
   Look for agent connection warnings
3. **Network issues**:
   Check if WebSockets are blocked by your firewall/proxy
4. **Browser console**:
   Open DevTools to see WebSocket error messages

### Display issues

If characters or colors appear incorrect:

1. **Unicode support**:
   Make sure your shell locale is set correctly (`locale -a`)
2. **Terminal type**:
   The terminal sets `TERM=xterm-256color` automatically
3. **Color schemes**:
   Some applications might not render correctly in dark mode
4. **Font rendering**:
   Try switching terminal fonts in your appearance settings
