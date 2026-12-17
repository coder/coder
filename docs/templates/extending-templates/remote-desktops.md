---
title: Remote desktops
description: Add RDP, Amazon DCV, and VNC desktop access to your templates with Coder Registry modules.
---

Add graphical desktop access to the workspaces your template creates.
Developers connect with the steps in [Remote desktop](../../workspaces/workspace-access/remote-desktops.md).

## Windows RDP in the browser

The [Windows RDP](https://registry.coder.com/modules/windows-rdp) module adds a button that opens a Remote Desktop Protocol (RDP) session in the browser.
It also turns off RDP over User Datagram Protocol (UDP), which some versions of Windows don't handle correctly through Coder Connect.
For setup, refer to the module's page in the Coder Registry.

The module uses the username `Administrator` and the password `coderRDP!` by default.

## RDP through Coder Desktop

The [RDP Desktop](https://registry.coder.com/modules/coder/local-windows-rdp) module adds a button that opens an RDP session in the developer's local RDP client through [Coder Desktop](../../workspaces/workspace-access/desktop/index.md).

To add the button yourself, add a `coder_app` resource with a `coder://` URL to the template:

```tf
locals {
  server_name = regex("https?:\\/\\/([^\\/]+)", data.coder_workspace.me.access_url)[0]
}

resource "coder_app" "rdp-coder-desktop" {
  agent_id     = resource.coder_agent.main.id
  slug         = "rdp-desktop"
  display_name = "RDP Desktop"
  url          = "coder://${local.server_name}/v0/open/ws/${data.coder_workspace.me.name}/agent/main/rdp?username=Administrator&password=coderRDP!"
  icon         = "/icon/desktop.svg"
  external     = true
}
```

## Amazon DCV

The [Amazon DCV Windows](https://registry.coder.com/modules/amazon-dcv-windows) module installs and configures the Amazon DCV server, and adds a button that opens a DCV session in the browser.
Developers can also connect with the Amazon DCV desktop client on port `8443`.
For setup, refer to the module's page in the Coder Registry.

## VNC

A Virtual Network Computing (VNC) connection needs a VNC server in the workspace.
Installation steps depend on your workspace's operating system, platform, and build system.

The [enterprise-desktop](https://github.com/coder/images/tree/main/images/desktop) image is a starting point for a Docker-based workspace with:

- Ubuntu 24.04
- XFCE Desktop
- KasmVNC Server and Web Client

The [KasmVNC module](https://registry.coder.com/modules/coder/kasmvnc) installs and configures the [KasmVNC](https://github.com/kasmtech/KasmVNC) server and web client, and adds a button that opens the desktop in the browser.
