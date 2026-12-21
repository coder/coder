---
title: Workspace ports
description: Securely access ports and processes running inside your Coder workspace from your local machine.
---

## Port forwarding

Port forwarding lets developers securely access processes on their Coder workspace from a local machine.
A common use case is testing web applications in a browser.

There are multiple ways to forward ports in Coder:

| Method                                                          | Details                                                                                                                                                                                                                          |
|:----------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| [Coder Desktop](#coder-desktop)                                 | Uses a virtual private network (VPN) tunnel to your workspaces and provides access to all running ports. Supports peer-to-peer connections for the best performance.                                                             |
| [`coder port-forward` command](#the-coder-port-forward-command) | Can be used to forward specific Transmission Control Protocol (TCP) or User Datagram Protocol (UDP) ports from the remote workspace so they can be accessed locally. Supports peer-to-peer connections for the best performance. |
| [Dashboard](#dashboard)                                         | Proxies traffic through the Coder control plane.                                                                                                                                                                                 |
| [SSH](#ssh)                                                     | Forwards ports over an SSH connection.                                                                                                                                                                                           |

## Coder Desktop

> [!TIP]
> Coder Desktop is the recommended way to access workspace ports.
> It provides automatic port forwarding with no manual setup.

[Coder Desktop](../desktop/index.md) creates a VPN tunnel that automatically forwards every port in your workspace.
Any service listening on a port is instantly accessible at `<workspace-name>.coder:PORT` from your local machine, with no additional commands or configuration.

This is the simplest option for most developers: install Coder Desktop, enable Coder Connect, and all ports just work.
Connections are peer-to-peer for the best performance.

## The `coder port-forward` command

This command can be used to forward TCP or UDP ports from the remote workspace so they can be accessed locally.
Both the TCP and UDP command line flags (`--tcp` and `--udp`) can be given once or multiple times.

The supported syntax variations for the `--tcp` and `--udp` flag are:

- Single port with optional remote port: `local_port[:remote_port]`
- Comma separation `local_port1,local_port2`
- Port ranges `start_port-end_port`
- Any combination of the above

### Examples

Forward the remote TCP port `8080` to local port `8000`:

```console
coder port-forward myworkspace --tcp 8000:8080
```

Forward the remote TCP port `3000` and all ports from `9990` to `9999` to their respective local ports.

```console
coder port-forward myworkspace --tcp 3000,9990-9999
```

For more examples, see `coder port-forward --help`.

## Dashboard

To enable port forwarding via the dashboard, Coder must be configured with a [wildcard access URL](../../admin/setup/index.md#wildcard-access-url).
If an access URL is not specified, Coder will create [a publicly accessible URL](../../admin/setup/index.md#tunnel) to reverse proxy the deployment, and port forwarding will work.

There is a [DNS limitation](https://datatracker.ietf.org/doc/html/rfc1035#section-2.3.1) where each segment of hostnames must not exceed 63 characters.
If your app name, agent name, workspace name and username exceed 63 characters in the hostname, port forwarding via the dashboard will not work.

### From a coder_app resource

One way to port forward is to configure a `coder_app` resource in the workspace's template.
This approach shows a visual application icon in the dashboard.
See the following `coder_app` example for a Node React app and note the `subdomain` and `share` settings:

```tf
# node app
resource "coder_app" "node-react-app" {
  agent_id  = coder_agent.dev.id
  slug      = "node-react-app"
  icon      = "https://upload.wikimedia.org/wikipedia/commons/a/a7/React-icon.svg"
  url       = "http://localhost:3000"
  subdomain = true
  share     = "authenticated"

  healthcheck {
    url       = "http://localhost:3000/healthz"
    interval  = 10
    threshold = 30
  }

}
```

Valid `share` values include `owner` - private to the user, `authenticated` - accessible by any user authenticated to the Coder deployment, and `public` - accessible by users outside of the Coder deployment.

![Port forwarding from an app in the UI](../../images/networking/portforwarddashboard.png)

<a id="accessing-workspace-ports"></a>

## Access workspace ports

Another way to port forward in the dashboard is to use the "Open Ports" button to specify an arbitrary port.
Coder will also detect if apps inside the workspace are listening on ports, and list them below the port input (this is only supported on Windows and Linux workspace agents).

![Port forwarding in the UI](../../images/networking/listeningports.png)

<a id="sharing-ports"></a>

### Share ports

You can share ports as URLs, either with other authenticated coder users or publicly.
Using the open ports interface, you can assign a sharing level to a port.

- `owner` (Default): The implicit sharing level for all listening ports, accessible by the workspace owner, users the workspace is shared with, and users with the Owner role unless the deployment sets `CODER_DISABLE_OWNER_WORKSPACE_ACCESS`.
- `organization`: Accessible by authenticated users in the same organization as the workspace.
- `authenticated`: Accessible by other authenticated Coder users on the same deployment.
- `public`: Accessible by any user with the associated URL.

Once a port is shared at either `authenticated` or `public` levels, it will stay pinned in the open ports UI for better visibility regardless of whether or not it is still accessible.

Apps and ports shared at the `organization`, `authenticated`, or `public` level can't register a service worker for visitors who reach them only through that sharing level.
A service worker stays installed in each visitor's browser and keeps handling that visitor's requests to the app's URL, even after the app or port is no longer shared.
Coder answers those visitors' requests for the service worker script with `403 Forbidden`.
You, users and groups you share the workspace with, and users with the Owner role (unless your deployment disables owner workspace access) can still register service workers at any sharing level.
On a `public` subdomain app or port, Coder knows who you are only after your browser signs in to workspace apps on that domain, for example when you open an `owner`-level app.
Until then, Coder treats you as an anonymous visitor, so you can't register a service worker there.
Someone you share your workspace with can change what its apps serve, including a service worker in your browser that stays after you remove them.
After you remove someone from your workspace, clear the site data for the workspace's app URLs in your browser.
Your browser keeps service workers that apps registered before your Coder deployment was upgraded.
To remove one, clear the site data for the app's URL in your browser.

![Annotated port controls in the UI](../../images/networking/annotatedports.png)

> [!NOTE]
> The sharing level is limited by the maximum level enforced in the template settings in licensed deployments, and not restricted in open source software (OSS) deployments.

This can also be used to change the sharing level of port-based `coder_app`s by entering their port number in the sharable ports UI.
The `share` attribute on `coder_app` resource uses a different method of authentication and **is not impacted by the template's maximum sharing level**, nor the level of a shared port that points to the app.

<a id="configuring-port-protocol"></a>

### Configure port protocol

Both listening and shared ports can be configured to use either `HTTP` or `HTTPS` to connect to the port.
For listening ports the protocol selector applies to any port you input or select from the menu.
Shared ports have protocol configuration for each shared port individually.

You can also access any port on the workspace and can configure the port protocol manually by appending a `s` to the port in the URL.

```console
# Uses HTTP
https://33295--agent--workspace--user--apps.example.com/
# Uses HTTPS
https://33295s--agent--workspace--user--apps.example.com/
```

## SSH

First, [configure SSH](./index.md#configure-ssh) on your local machine.
Then, use `ssh` to forward like so:

```console
ssh -L 8080:localhost:8000 coder.myworkspace
```

You can read more on SSH port forwarding [here](https://www.ssh.com/academy/ssh/tunneling/example).
