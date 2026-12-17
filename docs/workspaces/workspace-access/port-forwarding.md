---
title: Ports and port forwarding
description: Reach web apps and other services that run in your workspace from your local machine or browser.
---

Port forwarding lets you reach processes in your workspace from your local machine, for example to test a web app in your browser.

<a id="port-forwarding"></a>

## Choose a method

| Method                                              | How it works                                                                                                                                                |
|-----------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------------|
| [Coder Desktop](#coder-desktop)                     | A virtual private network (VPN) tunnel gives every port in your workspace a local address, with no setup per port. Supports peer-to-peer connections.       |
| [`coder port-forward`](#forward-ports-with-the-cli) | Forwards the Transmission Control Protocol (TCP) or User Datagram Protocol (UDP) ports you choose to your local machine. Supports peer-to-peer connections. |
| [Dashboard](#open-ports-from-the-dashboard)         | Opens a port in your browser through the Coder control plane, and lets you share it with others.                                                            |
| [SSH](#ssh)                                         | Forwards ports over an SSH connection with `ssh -L`.                                                                                                        |

Coder Desktop and `coder port-forward` are usually faster than the dashboard, which relays traffic through the control plane, and faster than SSH, which encrypts traffic twice.

## Coder Desktop

> [!TIP]
> Coder Desktop is the recommended way to reach workspace ports.

[Coder Desktop](../desktop/index.md) creates a VPN tunnel that forwards every port in your workspace.
Any service that listens on a port is available at `<workspace-name>.coder:<port>` on your local machine, with no extra commands.

Install Coder Desktop, turn on **Coder Connect**, and open `http://<workspace-name>.coder:<port>` in your browser.
For details, refer to [Coder Connect and file sync](../desktop/desktop-connect-sync.md).

<a id="the-coder-port-forward-command"></a>

## Forward ports with the CLI

`coder port-forward` forwards TCP or UDP ports from your workspace to your local machine.
You can repeat the `--tcp` and `--udp` flags.

Each flag accepts:

- A single port, with an optional workspace port: `local_port[:workspace_port]`
- A comma-separated list: `local_port1,local_port2`
- A range: `start_port-end_port`
- Any combination of these

The command keeps running until you stop it with <kbd>Ctrl</kbd>+<kbd>C</kbd>.
If the workspace is stopped, the command starts it first, unless you add `--disable-autostart`.

### Examples

Forward workspace TCP port `8080` to local port `8000`:

```console
coder port-forward my-workspace --tcp 8000:8080
```

Forward workspace TCP port `3000`, and every port from `9990` to `9999`, to the same local ports:

```console
coder port-forward my-workspace --tcp 3000,9990-9999
```

Forward ports from a specific agent, when your workspace has more than one:

```console
coder port-forward my-workspace.main --tcp 3000
```

Forward UDP port `9000`:

```console
coder port-forward my-workspace --udp 9000
```

For more examples, run `coder port-forward --help` or refer to the [`coder port-forward` reference](../../reference/cli/port-forward.md).

<a id="dashboard"></a>
<a id="accessing-workspace-ports"></a>

## Open ports from the dashboard

The dashboard opens a workspace port in your browser at its own URL.
This needs a [wildcard access URL](../../admin/setup/index.md#wildcard-access-url) on your deployment.
If ports don't open from the dashboard, ask your administrator.

1. On the workspace page, select **Open ports**.
1. Select a port under **Listening ports**, or enter a port number in **Port** and select **Connect**.

The list of listening ports works on Linux and Windows workspaces.

![Open Ports window](../../images/networking/listeningports.png)

Your template can also show a port as an app button on the workspace page.
To add one, ask your template administrator to add a [`coder_app` for the port](../../admin/networking/port-forwarding.md#from-a-coder_app-resource).

Each part of a hostname is limited to 63 characters ([RFC 1035](https://datatracker.ietf.org/doc/html/rfc1035#section-2.3.1)).
If the port, agent name, workspace name, and username together make a longer hostname part, the dashboard can't open the port.

<a id="sharing-ports"></a>

### Share ports

You can share a port as a URL with other Coder users or with anyone.

To share a listening port, select **Open ports**, then select the share icon next to the port.
The port moves to **Shared ports**, where you can change its **Sharing level**.

To share any other port:

1. Select **Open ports**.
1. Under **Shared ports**, enter the port number in **Port**.
1. Choose a **Protocol** and a **Sharing level**.
1. Select **Share port**.

The sharing levels are:

- `owner` (default): Only you can open the port.
- `organization`: Signed-in users in the workspace's organization can open the port.
- `authenticated`: Any signed-in user on the deployment can open the port.
- `public`: Anyone with the URL can open the port.

A shared port stays under **Shared ports** until you remove it, even when nothing listens on it.

![Annotated port controls in the UI](../../images/networking/annotatedports.png)

> [!NOTE]
> In licensed deployments, the template sets the highest sharing level you can choose.
> When the template's maximum sharing level is `owner`, the open ports panel shows no sharing controls and says that the template doesn't allow sharing ports.
> A template administrator can [raise the level](../../admin/networking/port-forwarding.md#configure-maximum-port-sharing-level).

You can also change the sharing level of a template app that points to a port by sharing that port number.
The `share` setting on the app itself isn't limited by the template's maximum sharing level, or by the level of a shared port that points to the app.

<a id="configuring-port-protocol"></a>

### Configure port protocol

Coder can connect to a port over `HTTP` or `HTTPS`.
Under **Listening ports**, the **Protocol** setting applies to every listening port.
Each shared port has its own **Protocol** setting.

You can also set the protocol in the URL: add an `s` after the port number to use `HTTPS`.

```console
# Uses HTTP
https://33295--agent--workspace--user--apps.example.com/
# Uses HTTPS
https://33295s--agent--workspace--user--apps.example.com/
```

## SSH

1. [Configure SSH](./ssh.md#configure-ssh) on your local machine.
1. Forward the port with `ssh -L`:

   ```console
   ssh -L 8080:localhost:8000 my-workspace.coder
   ```

This example forwards workspace port `8000` to local port `8080`.

## Run a dev server

Coder Desktop, `coder port-forward`, and the dashboard connect to the port on `127.0.0.1` inside the workspace, and try `::1` if that fails.
A dev server that listens on `localhost` works, so you don't need to bind it to `0.0.0.0`.
A server that listens only on another network interface isn't reachable.

`coder port-forward` and Coder Desktop forward raw TCP connections, so WebSockets and hot reload work as they do on your local machine.
To keep hot reload simple, forward the dev server to the same port number on your local machine, for example `coder port-forward my-workspace --tcp 5173`.

The dashboard also forwards WebSocket connections, but it serves the port from a different hostname and port number than the dev server expects.
If hot reload, or your dev server's host check, fails at a dashboard URL, use `coder port-forward` or Coder Desktop instead.

If your app sends requests between two forwarded ports, refer to [Cross-origin resource sharing (CORS)](../../admin/networking/port-forwarding.md#cross-origin-resource-sharing-cors).

<a id="forward-a-sign-in-callback-port"></a>

## Forward a sign-in callback port

Some command-line tools sign you in through your browser and then redirect it to a `localhost` address, such as `http://localhost:39437/callback`.
When the tool runs in your workspace, that address points to a port in the workspace, so the page fails to load on your local machine.
Forward the port to finish signing in.

<div class="tabs">

### CLI

1. Start the sign-in in your workspace, and approve access in your browser.
1. When the `localhost` page fails to load, note the port number in its address.
1. On your local machine, forward the port and leave the command running:

   ```sh
   coder port-forward <workspace-name> --tcp <port>:<port>
   ```

1. Reload the `localhost` page in your browser.
1. After the tool confirms the sign-in, stop the command with <kbd>Ctrl</kbd>+<kbd>C</kbd>.

### Coder Desktop

1. Start the sign-in in your workspace, and approve access in your browser.
1. When the `localhost` page fails to load, select the browser's address bar.
1. Replace `localhost` with `<workspace-name>.coder`, and keep the port and the rest of the address.
1. Press <kbd>Enter</kbd>.

</div>

Many tools pick a new port for each sign-in, so check the port each time.
Some IDEs forward the port for you.
You can also forward the port over SSH with `ssh -L <port>:localhost:<port> <workspace-name>.coder`.
