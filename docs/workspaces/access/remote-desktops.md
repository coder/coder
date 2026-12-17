---
title: Remote desktop
description: Connect to a graphical desktop in your Coder workspace with RDP, Amazon DCV, or VNC.
---

Connect to a graphical desktop in your workspace from a desktop client or from your browser.
Which methods you can use depends on your template.
If you need a method that your workspace doesn't offer, ask your template administrator to add it, as described in [Remote desktops in templates](../../templates/extending-templates/apps/remote-desktops.md).

To give a Coder Agents chat a virtual desktop, refer to [Virtual desktop](../../coder-agents/platform-controls/virtual-desktop.md).

## RDP

Remote Desktop Protocol (RDP) is the most common way to get a graphical connection to a Windows workspace.

<div class="tabs">

### Desktop client

Install an [RDP client](https://docs.microsoft.com/en-us/windows-server/remote/remote-desktop-services/clients/remote-desktop-clients) on your local machine.
Your workspace must have RDP turned on.

<div class="tabs">

#### Coder Desktop

1. In [Coder Desktop](./desktop/index.md), turn on **Coder Connect**.
1. In your RDP client, connect to `<workspace-name>.coder`.

If your template includes the RDP Desktop button, select it on the workspace page to open an RDP session in one click.

![RDP Desktop Button](../../images/user-guides/remote-desktops/rdp-button.gif)

You can also launch an RDP session through Coder Desktop with a Uniform Resource Identifier (URI):

```txt
coder://<your Coder server name>/v0/open/ws/<workspace name>/agent/<agent name>/rdp?username=<username>&password=<password>
```

For example:

```txt
coder://coder.example.com/v0/open/ws/myworkspace/agent/main/rdp?username=Administrator&password=coderRDP!
```

#### CLI

1. Forward the RDP port to your local machine:

   ```console
   coder port-forward <workspace-name> --tcp 3399:3389
   ```

1. In your RDP client, connect to `localhost:3399`.

   ![windows-rdp](../../images/user-guides/remote-desktops/windows_rdp_client.png)

</div>

> [!NOTE]
> Some versions of Windows, including Windows Server 2022, don't handle RDP over User Datagram Protocol (UDP) correctly through Coder Connect, because they ignore the maximum transmission unit (MTU) of the link.
> The RDP client appears to connect, but shows a blank screen.
> The [Windows RDP](https://registry.coder.com/modules/windows-rdp) module turns off RDP over UDP for you.
> To turn it off yourself, run the following in PowerShell as an administrator in the workspace:
>
> ```powershell
> New-ItemProperty -Path 'HKLM:\SOFTWARE\Policies\Microsoft\Windows NT\Terminal Services' -Name "SelectTransport" -Value 1 -PropertyType DWORD -Force
> Restart-Service -Name "TermService" -Force
> ```

### Browser

If your template includes the [RDP Web](https://registry.coder.com/modules/windows-rdp) module, select its button on the workspace page to open an RDP session in your browser.

![Windows RDP Web](../../images/user-guides/remote-desktops/web-rdp-demo.png)

</div>

> [!NOTE]
> The Windows RDP modules use the username `Administrator` and the password `coderRDP!` by default.

## Amazon DCV

The [Amazon DCV Windows](https://registry.coder.com/modules/amazon-dcv-windows) module installs and configures the Amazon DCV server.
You can connect with the [Amazon DCV desktop client](https://docs.aws.amazon.com/dcv/latest/userguide/using-connecting.html) or a [web browser](https://docs.aws.amazon.com/dcv/latest/userguide/using-connecting-browser-connect.html).

<div class="tabs">

### Desktop client

<div class="tabs">

#### Coder Desktop

1. In [Coder Desktop](./desktop/index.md), turn on **Coder Connect**.
1. In the DCV client, connect to `<workspace-name>.coder:8443`.

#### CLI

1. Forward the DCV port to your local machine:

   ```console
   coder port-forward <workspace-name> --tcp 8443:8443
   ```

1. In the DCV client, connect to `localhost:8443`.

</div>

### Browser

Select the Amazon DCV button on the workspace page to open a session in your browser.

</div>

![Amazon DCV](../../images/user-guides/remote-desktops/amazon-dcv-windows-demo.png)

## VNC

Virtual Network Computing (VNC) is the common way to connect to a desktop session in a Linux workspace.
Your workspace needs a VNC server, which your template provides.

<div class="tabs">

### Desktop client

Install a VNC client on your local machine, for example [TigerVNC](https://tigervnc.org/).

<div class="tabs">

#### Coder Desktop

1. In [Coder Desktop](./desktop/index.md), turn on **Coder Connect**.
1. In your VNC client, connect to `<workspace-name>.coder:5900`.

#### CLI

1. Forward the VNC port to your local machine:

   ```sh
   coder port-forward <workspace-name> --tcp 5900:5900
   ```

1. In your VNC client, connect to `localhost:5900`.

</div>

### Browser

If your template includes the [KasmVNC module](https://registry.coder.com/modules/coder/kasmvnc), select its button on the workspace page to open the desktop in your browser.

</div>

![VNC Desktop in Coder](../../images/user-guides/remote-desktops/vnc-desktop.png)
