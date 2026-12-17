---
title: Web terminal
description: Choose the renderer that the web terminal uses for every user in your deployment.
---

The [web terminal](../../workspaces/access/web-terminal.md) uses [xterm.js](https://xtermjs.org/) to draw the terminal in the browser.
You can choose which xterm.js renderer it uses for every user in the deployment.

## Set the renderer

Set the renderer with an environment variable, a CLI flag, or the YAML configuration file:

<div class="tabs">

### Environment variable

```sh
CODER_WEB_TERMINAL_RENDERER=canvas
```

### CLI flag

```sh
coder server --web-terminal-renderer=canvas
```

### YAML

```yaml
client:
  webTerminalRenderer: "canvas"
```

</div>

The valid values are:

- `canvas` (default): The best compatibility, with good performance on most systems.
- `webgl`: Hardware-accelerated rendering, for high-refresh terminals and complex output.
- `dom`: A fallback for accessibility tools or older browsers.

The setting applies to the whole deployment, and takes effect after you restart the Coder server.
For the full option reference, refer to [`--web-terminal-renderer`](../../reference/cli/server/index.md#--web-terminal-renderer).
