---
title: Networking
description: Understand Coder's networking model, including how workspaces, servers, and clients connect.
icon_path: ./images/icons/networking.svg
---

Coder's network topology has three types of nodes: workspaces, the control plane, and users.

The control plane must have an inbound address reachable by users and workspaces, but otherwise, all topologies _just work_ with Coder.

When possible, we establish direct connections between users and workspaces.
Direct connections are as fast as connecting to the workspace outside of Coder.
When Network Address Translation (NAT) traversal fails, connections are relayed through the control plane.
All user-workspace connections are end-to-end encrypted.

Connections between users and workspaces run on [Coder's fork](https://github.com/coder/tailscale) of the open-source [Tailscale](https://github.com/tailscale/tailscale) networking stack, which encrypts them with WireGuard and relays them over HTTPS and WebSockets when a direct connection isn't possible.

## Requirements

In order for clients and workspaces to be able to connect:

> [!NOTE]
> We strongly recommend that clients connect to Coder and their workspaces over a good quality, broadband network connection.
> The following are minimum requirements:
>
> - better than 400&nbsp;ms round-trip latency to the control plane and to their workspace
> - better than 0.5% random packet loss

- All clients and agents must be able to establish a connection to the control plane (`CODER_ACCESS_URL`) over HTTP/HTTPS.
- Any reverse proxy or ingress between the Coder control plane and clients/agents must support WebSockets.

In order for clients to be able to establish direct connections:

> [!NOTE]
> Direct connections via the web browser are not supported.
> To improve latency for browser-based applications running inside Coder workspaces in regions far from the Coder control plane, consider deploying one or more [workspace proxies](./workspace-proxies.md).

- The client is connecting using the CLI (for example, `coder ssh` or `coder port-forward`).
  Note that the [VSCode extension](https://marketplace.visualstudio.com/items?itemName=coder.coder-remote) and [JetBrains Plugin](https://plugins.jetbrains.com/plugin/19620-coder/), and [`ssh <workspace>.coder`](../../reference/cli/config-ssh.md) all utilize the CLI to establish a workspace connection.
- Either the client or workspace agent are able to discover a reachable `ip:port` of their counterpart.
  If the agent and client are able to communicate with each other using their locally assigned IP addresses, then a direct connection can be established immediately.
  Otherwise, the client and agent will contact [the configured STUN servers](../../reference/cli/server/index.md#--derp-server-stun-addresses) to try and determine which `ip:port` can be used to communicate with their counterpart.
  See [Session Traversal Utilities for Network Address Translation (STUN) and NAT](./stun.md) for more details on how this process works.
- All outbound UDP traffic must be allowed for both the client and the agent on **all ports** to each others' respective networks.
  - To establish a direct connection, both agent and client use STUN.
    This involves sending UDP packets outbound to the port of each configured [STUN server](../../reference/cli/server/index.md#--derp-server-stun-addresses).
    The default servers are Google's, which listen on `udp/19302`.
    If either the agent or the client are unable to send and receive User Datagram Protocol (UDP) packets to a STUN server, then direct connections will not be possible.
  - Both agents and clients will then establish a [WireGuard](https://www.wireguard.com/)️ tunnel and send UDP traffic on ephemeral (high) ports.
    If a firewall between the client and the agent blocks this UDP traffic, direct connections will not be possible.
  - To limit the agent to one UDP port, refer to [Static UDP port for workspace agents](#static-udp-port-for-workspace-agents).

### Static UDP port for workspace agents

By default, the workspace agent uses a random UDP port for direct connections.
To write narrower firewall rules for your workspace network, set `CODER_AGENT_TAILNET_LISTEN_PORT` to a fixed port.

Set the variable on the container or virtual machine that runs the agent, alongside `CODER_AGENT_TOKEN`.
The agent reads the variable when it starts, so setting it in the `env` argument of the `coder_agent` resource has no effect.

This example uses port 41641 with a Docker container:

```tf
resource "docker_container" "workspace" {
  # ...
  env = [
    "CODER_AGENT_TOKEN=${coder_agent.main.token}",
    "CODER_AGENT_TAILNET_LISTEN_PORT=41641",
  ]
}
```

`CODER_AGENT_TAILNET_LISTEN_PORT` is specific to Coder.
It sets the same WireGuard listen port as the `--port` flag of Tailscale's `tailscaled` daemon, but the agent doesn't run `tailscaled` or read its configuration.
If Tailscale also runs on the same host, choose a port other than 41641, which is Tailscale's default.
For information on Tailscale's default port numbers, refer to [Tailscale's firewall ports documentation](https://tailscale.com/docs/reference/faq/firewall-ports).

With this configuration, allow the following traffic through the workspace firewall for direct connections:

| Direction                | Protocol | Source                    | Destination                         | Purpose                         |
|--------------------------|----------|---------------------------|-------------------------------------|---------------------------------|
| Inbound (only if needed) | UDP      | Client networks, any port | Workspaces, port 41641              | Direct connections from clients |
| Outbound                 | UDP      | Workspaces, port 41641    | Client networks, any port           | Direct connections to clients   |
| Outbound                 | UDP      | Workspaces, any port      | STUN servers, port 19302 by default | Address discovery through NAT   |

With a stateful firewall, you usually don't need the inbound rule, as long as both the client and the workspace can send UDP to each other.
Add it if your firewall is stateless (for example, AWS network access control lists (ACLs)), if workspaces can't start outbound UDP connections to clients, or if clients are behind a [hard NAT](./stun.md#hard-nat).

The variable applies only to the agent.
Clients still use a random UDP port, so the rules can't limit the client port.

If a NAT device translates the agent's source port before traffic reaches the firewall, the outbound rule for port 41641 doesn't match.

If another process already uses the port, the agent uses a random port instead and doesn't fail to start.
When multiple agents share a host's network, give each agent a different port.
If the firewall blocks the port that the agent uses, connections [relay through the control plane](#relayed-connections) instead.

## Control plane

Workspaces connect to the control plane via its external address, set by [`ACCESS_URL`](../../admin/setup/index.md#access-url).
They may be behind a NAT, as long as they can reach `ACCESS_URL`.

Users connect to the control plane's dashboard and API through its `ACCESS_URL` as well.
They may be behind a NAT, as long as they can reach `ACCESS_URL`.

Template admins can overwrite the site-wide access URL at the template level by leveraging the `url` argument when [defining the Coder provider](https://registry.terraform.io/providers/coder/coder/latest/docs#url-1):

```tf
provider "coder" {
  url = "https://coder.namespace.svc.cluster.local"
}
```

This is useful when debugging connectivity issues between the workspace agent and the control plane.

## Web Apps

The control plane relays dashboard-initiated connections between the user and the workspace.

In general, [port forwarded](./port-forwarding.md) web apps are faster than dashboard-accessed web apps.

## 🌎 Geo-distribution

### Direct connections

Direct connections are a straight line between the user and workspace, so there is no special geo-distribution configuration.
To speed up direct connections, move the user and workspace closer together.

Establishing a direct connection can be an involved process because both the client and workspace agent will likely be behind at least one level of NAT, meaning that we need to use STUN to learn the IP address and port under which the client and agent can both contact each other.
See [STUN and NAT](./stun.md) for more information on how this process works.

If a direct connection is not available (for example, client or server is behind NAT), Coder will use a relayed connection.
By default, [Coder uses Google's public STUN server](../../reference/cli/server/index.md#--derp-server-stun-addresses), but this can be disabled or changed for [Air-gapped deployments](../../install/prepare/airgap.md).
To run your own STUN server, refer to [Self-host a STUN server](./self-hosted-stun.md).

### Relayed connections

By default, your control plane also runs a built-in Designated Encrypted Relay for Packets (DERP) relay which can be used for both public and [Air-gapped deployments](../../install/prepare/airgap.md).

However, Tailscale maintains a global fleet of [DERP relays](https://tailscale.com/kb/1118/custom-derp-servers/#what-are-derp-servers) intended for their product, and has allowed Coder to access and use them.
You can launch `coder server` with Tailscale's DERPs like so:

```sh
coder server --derp-config-url https://controlplane.tailscale.com/derpmap/default
```

#### Custom Relays

If you want lower latency than what Tailscale offers or want additional DERP relays for air-gapped deployments, you can run custom DERP servers.
Refer to [Tailscale's documentation](https://tailscale.com/kb/1118/custom-derp-servers/#why-run-your-own-derp-server) to learn how to set them up.

After you have custom DERP servers, you can launch Coder with them like so:

```json
# derpmap.json
{
  "Regions": {
    "1": {
      "RegionID": 1,
      "RegionCode": "myderp",
      "RegionName": "My DERP",
      "Nodes": [
        {
          "Name": "1",
          "RegionID": 1,
          "HostName": "your-hostname.com"
        }
      ]
    },
    "2": {
      "RegionID": 2,
      "RegionCode": "mystun",
      "RegionName": "My STUN",
      "Nodes": [
        {
          "Name": "2",
          "RegionID": 2,
          "HostName": "stun.example.com",
          "STUNOnly": true,
          "STUNPort": 3478
        }
      ]
    }
  }
}
```

```sh
coder server --derp-config-path derpmap.json
```

A node with `"STUNOnly": true` serves STUN requests only and doesn't relay traffic.

### Dashboard connections

The dashboard (and web apps opened through the dashboard) are served from the control plane, so they can only be geo-distributed with High Availability mode in our Premium Edition.
[Reach out to Sales](https://coder.com/contact) to learn more.

## Browser-only connections

> [!NOTE]
> Browser-only connections is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Some Coder deployments require that all access is through the browser to comply with security policies.
In these cases, pass the `--browser-only` flag to `coder server` or set `CODER_BROWSER_ONLY=true`.

With browser-only connections, developers can only connect to their workspaces via the web terminal and [web IDEs](../../workspaces/workspace-access/web-ides.md).

### Scope browser-only connections to a template

When only some workspaces handle data that requires it, enable browser-only on those templates instead of the whole deployment.
Set `browser_only` on the template with [`PATCH /api/v2/templates/{template}`](../../reference/api/templates.md#update-template-settings-by-id).
Coder then refuses SSH, port forwarding and desktop IDE connections to workspaces built from that template, and leaves the other templates in the deployment alone.
Coder Desktop does not list workspaces built from a browser-only template.

Coder checks the setting when a connection starts.
Connections that were open before you turned it on stay open until they close.

Coder Desktop users keep access for longer.
Coder Desktop keeps its tunnel to every workspace it already lists, and SSH and desktop IDE sessions on that machine use the tunnel.
New sessions through Coder Desktop still reach the workspace until the workspace is stopped or restarted, or until Coder Desktop reconnects.

To end open connections and Coder Desktop access right away, stop or restart the workspaces built from the template.

After you turn it off, Coder Desktop lists the workspace again on the next update to that user's workspaces, such as a workspace start or stop.

The deployment-wide setting still applies on top.
While `CODER_BROWSER_ONLY` is set, every template refuses those connections regardless of its own setting.

### Workspace Proxies

> [!NOTE]
> Workspace proxies are a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Workspace proxies are a Coder Premium feature that allows you to provide low-latency browser experiences for geo-distributed teams.

To learn more, see [Workspace Proxies](./workspace-proxies.md).

## Latency

Coder measures and reports several types of latency, providing insights into the performance of your deployment.
Understanding these metrics can help you diagnose issues and optimize the user experience.

There are three main types of latency metrics for your Coder deployment:

- Dashboard-to-server latency:

  The Coder UI measures round-trip time to the control plane or workspace proxy using built-in browser timing capabilities.

  This appears in the user interface next to your username, showing how responsive the dashboard is.

- Workspace connection latency:

  The latency shown on the workspace dashboard measures the round-trip time between the workspace agent and its DERP relay server.

  This metric is displayed in milliseconds on the workspace dashboard and specifically shows the agent-to-relay latency, not direct peer-to-peer (P2P) connections.

  To estimate the total end-to-end latency experienced by a user, add the dashboard-to-server latency to this agent-to-relay latency.

- Database latency:

  For administrators, Coder monitors and reports database query performance in the health dashboard.

### How latency is classified

Latency measurements are color-coded in the dashboard:

- **Green** (<150&nbsp;ms): Good performance.
- **Yellow** (150-300&nbsp;ms): Moderate latency that might affect user experience.
- **Red** (>300&nbsp;ms): High latency that will noticeably affect user experience.

### View latency information

- **Dashboard**:
  The global latency indicator appears in the top navigation bar.
- **Workspace list**:
  Each workspace shows its connection latency.
- **Health dashboard**:
  Administrators can view advanced metrics including database latency.
- **CLI**:
  Use `coder ping <workspace>` to measure and analyze latency from the command line.

### Factors that affect latency

- **Geographic distance**:
  Physical distance between users, the control plane, and workspaces.
- **Network connectivity**:
  Quality of internet connections and routing.
- **Infrastructure**:
  Cloud provider regions and network optimization.
- **P2P connectivity**:
  Whether direct connections can be established or relays are needed.

### How to optimize latency

To improve latency and user experience:

- **Deploy workspace proxies**:
  Place [proxies](./workspace-proxies.md) in regions closer to users, connecting back to your single control plane deployment.
- **Use P2P connections**:
  Make sure network configurations permit direct connections.
- **Strategic placement**:
  Deploy your control plane in a region where most users work.
- **Network configuration**:
  Optimize routing between users and workspaces.
- **Check firewall rules**:
  Make sure they don't block necessary Coder connections.

For help troubleshooting connection issues, including latency problems, refer to the [networking troubleshooting guide](./troubleshooting.md).

## External Network Access

By default, Coder will access some external network endpoints in order to download dependencies and send usage data.
However, all of these features can be disabled.
Learn how to configure Coder for [air-gapped environments](../../install/prepare/airgap.md).

## Up next

- Learn about [Port Forwarding](./port-forwarding.md)
- Troubleshoot [Networking Issues](./troubleshooting.md)
