---
title: Web Terminal
description: Use the browser-based web terminal to run commands in your workspace without any local setup.
---

The Web Terminal is a browser-based terminal interface that provides instant access to your workspace's shell environment directly from the Coder dashboard.
It's automatically enabled for all workspaces and requires no additional configuration.

![Terminal Access](../../images/user-guides/terminal-access.png)

## What the Web Terminal provides

The Web Terminal leverages [xterm.js](https://xtermjs.org/), an industry-standard terminal emulator, combined with WebSocket technology to provide a responsive and feature-rich terminal experience in your browser.

### Key Features

- **Instant Access**:
  Select the terminal icon in your workspace to open a shell session
- **Persistent Sessions**:
  Sessions are maintained using reconnection tokens, allowing you to resume your terminal even after page refreshes or network interruptions
- **Full Unicode Support**:
  Displays international characters and emojis correctly
- **Clickable Links**:
  Automatically detects and makes URLs clickable
- **Copy/Paste Support**:
  Select text to automatically copy it to your clipboard
- **Multiple Rendering Options**:
  Choose between different rendering engines for optimal performance

<a id="accessing-the-terminal"></a>

## Access the terminal

### From the Dashboard

1. Navigate to your workspace in the Coder dashboard
2. Select the **Terminal** button or icon
3. The terminal will open in a new browser tab or window

The terminal automatically connects to your workspace agent using an optimized WebSocket connection.

### Direct URL Access

You can also bookmark or share direct terminal URLs:

```txt
https://coder.example.com/@username/workspace-name/terminal
```

To access a specific agent in a multi-agent workspace:

```txt
https://coder.example.com/@username/workspace-name.agent-name/terminal
```

## Architecture

### How It Works

The Web Terminal creates a persistent connection between your browser and the workspace:

1. **Browser**:
   Renders the terminal using xterm.js
2. **WebSocket**:
   Maintains a persistent, low-latency connection
3. **Control plane**:
   Routes traffic between browser and workspace
4. **Workspace Agent**:
   Manages the pseudo-terminal (PTY) session
5. **Shell Process**:
   Your actual bash/zsh/fish shell

The connection flow is: Browser ↔ WebSocket ↔ Control plane ↔ Workspace Agent ↔ Shell Process

### Reconnection & Persistence

The terminal uses reconnection tokens to maintain session state:

- Each terminal session has a unique universally unique identifier (UUID)
- If the connection drops, the same token is used to reconnect
- The workspace agent buffers output during disconnections
- Your shell session keeps running while the browser is connected and for about 5&nbsp;minutes after it disconnects, then it ends.

## Customization

### Font selection

You can customize the terminal font through your user settings:

1. Select your avatar in the top-right corner
2. Select **Account** > **Appearance**
3. Choose from available fonts:
   - **Geist Mono** (default)
   - **IBM Plex Mono**
   - **Fira Code** (with ligatures)
   - **JetBrains Mono**
   - **Source Code Pro**

The font change applies immediately to all open terminal sessions.

### Font size

You can customize the terminal font size through your user settings:

1. Select your avatar in the top-right corner
2. Select **Account** > **Appearance**
3. Choose your preferred font size

### Tab title

By default, the browser tab title is `Terminal - <owner>/<workspace> - Coder`.
If the workspace has more than one agent, the title includes the agent name, such as `Terminal (main) - <owner>/<workspace> - Coder`.
If you connect to a container, the title includes the container name, such as `Terminal (my-container) - <owner>/<workspace> - Coder`.
With both, the title shows the agent name and then the container name, such as `Terminal (main/my-container)`.

A program in the terminal can set the title with an Operating System Command (OSC) 0 or OSC 2 escape sequence.
The title it sets replaces `Terminal`, and the tab title keeps the workspace name.
For example, this command sets the tab title to `backend - <owner>/<workspace> - Coder`:

```sh
printf '\033]0;%s\007' "backend"
```

Many shell configurations set the title at each prompt, which replaces a title that you set with a command.
For example, the default `~/.bashrc` on Ubuntu and Debian sets the title to the user, host, and current directory.
To keep your own title, set it in your shell configuration, such as in `PS1` or `PROMPT_COMMAND`.

An empty title restores the default title.
When you restart the session, the default title also comes back.

### Rendering Engine

Administrators can configure the terminal renderer for performance optimization:

```yaml
# In your Coder deployment configuration
client:
  webTerminalRenderer: "canvas" # Options: canvas, webgl, dom
```

Or via environment variable:

```sh
CODER_WEB_TERMINAL_RENDERER=canvas
```

**Renderer Options:**

- **`canvas`** (default): Best compatibility, good performance on most systems
- **`webgl`**:
  Hardware-accelerated, ideal for high-refresh terminals and complex rendering
- **`dom`**:
  Fallback option, useful for accessibility tools or older browsers

> **Note:**
> The renderer setting is deployment-wide and requires a control plane restart to take effect.

## Keyboard Shortcuts

The Web Terminal supports standard terminal keybindings:

| Shortcut                            | Action                              |
|-------------------------------------|-------------------------------------|
| `Ctrl+Shift+C` (Mac: `Cmd+Shift+C`) | Copy selected text                  |
| `Ctrl+Shift+V` (Mac: `Cmd+Shift+V`) | Paste from clipboard                |
| `Shift+Enter`                       | Insert literal newline              |
| `Ctrl+C`                            | Send interrupt (SIGINT)             |
| `Ctrl+D`                            | Send end of file (EOF) / exit shell |
| `Ctrl+Z`                            | Suspend process (SIGTSTP)           |

### Copy/Paste Behavior

- **Auto-copy**:
  Selecting text automatically copies it to your clipboard
- **Paste**:
  Use the standard paste shortcut or middle-click (on Linux/X11)
- **Browser permissions**:
  First paste might prompt for clipboard access

## URL Handling

The terminal automatically detects URLs and makes them clickable.
When you select a URL:

- **External URLs** (for example, `https://example.com`) open in a new tab
- **Localhost URLs** (for example, `http://localhost:3000`) are automatically port-forwarded through Coder's [port forwarding](./port-forwarding.md) system
- **Port-forwarded URLs** use your configured workspace proxy

This makes it seamless to open development servers running in your workspace.

## Advanced Usage

### Custom Commands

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

### Container Selection

For workspaces with multiple Docker containers, specify which container to connect to:

```txt
https://coder.example.com/@user/workspace/terminal?container=sidecar
```

You can also specify the container user:

```txt
https://coder.example.com/@user/workspace/terminal?container=app&container_user=node
```

> **Note:**
> This feature only works with Docker containers.

### Debug Mode

Enable debug information to monitor connection latency:

```txt
https://coder.example.com/@user/workspace/terminal?debug
```

This displays the current latency to your selected workspace proxy in the bottom-right corner.

## Configuration File Support

The Web Terminal uses xterm.js under the hood, which is configured programmatically rather than through a configuration file.
However, you can customize various aspects:

### User-Side Customization

End-users can customize:

- **Font family** via Settings → Appearance
- **Shell environment** via dotfiles or shell rc files
- **TERM variable** is automatically set to `xterm-256color`

### Shell Configuration

The terminal respects your shell's configuration files:

```sh
# ~/.bashrc or ~/.zshrc
export PS1="\u@\h:\w\$ "  # Custom prompt
alias ll="ls -lah"         # Custom aliases

# Set terminal colors
export CTERM=xterm-256color
```

## Troubleshooting

### Connection Issues

If the terminal fails to connect:

1. **Check workspace status**:
   Make sure your workspace is running
2. **Verify agent health**:
   Look for agent connection warnings
3. **Network issues**:
   Check if WebSockets are blocked by your firewall/proxy
4. **Browser console**:
   Open DevTools to see WebSocket error messages

### Display Issues

If characters or colors appear incorrect:

1. **Unicode support**:
   Make sure your shell locale is set correctly (`locale -a`)
2. **Terminal type**:
   The terminal sets `TERM=xterm-256color` automatically
3. **Color schemes**:
   Some applications might not render correctly in dark mode
4. **Font rendering**:
   Try switching terminal fonts in your appearance settings
