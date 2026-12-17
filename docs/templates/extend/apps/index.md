---
title: Apps and ports
description: Add app buttons to workspaces with coder_app, hide built-in apps, and set the port sharing and CORS behavior for a template.
---

As a template author, you decide which apps appear on the workspace page and who can open them.
This page shows how to add apps with the `coder_app` resource, hide the built-in apps, and set the template's port sharing and cross-origin resource sharing (CORS) behavior.

Developers open apps and forward ports with the steps in [Ports and port forwarding](../../../workspaces/access/port-forwarding.md).
Deployment-wide settings, such as the wildcard access URL, stay with your administrator in [Port forwarding](../../../admin/networking/port-forwarding.md).

## Expose an app with coder_app

A [`coder_app`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) resource adds a button to the workspace page that opens a web app, a command, or a link.
The following example exposes a React app that listens on port 3000 inside the workspace:

```tf
resource "coder_app" "node-react-app" {
  agent_id     = coder_agent.main.id
  slug         = "node-react-app"
  display_name = "React app"
  icon         = "/icon/nodejs.svg"
  url          = "http://localhost:3000"
  subdomain    = true
  share        = "authenticated"

  healthcheck {
    url       = "http://localhost:3000/healthz"
    interval  = 10
    threshold = 30
  }
}
```

The app runs on the agent that `agent_id` names, and Coder proxies `url` from inside the workspace to the user's browser.

![Port forwarding from an app in the UI](../../../images/networking/portforwarddashboard.png)

### Choose path-based or subdomain routing

By default, Coder serves an app on a path of the Coder access URL.
Path-based apps share an origin with the Coder dashboard, so Coder only lets the workspace owner open them unless your administrator changes that.

Set `subdomain = true` to serve the app on its own subdomain instead.
Subdomain apps run in their own browser security context, so they can be shared with other users.
Subdomain apps need a [wildcard access URL](../../../admin/networking/wildcard-access-url.md) on the deployment.
Without one, apps with `subdomain = true` aren't reachable.

Each label of a hostname can be at most 63 characters, under a Domain Name System (DNS) limit.
If the app slug, agent name, workspace name, and username together exceed 63 characters, the subdomain app doesn't work.

### Share an app

The `share` attribute sets who can open the app:

- `owner` (default): Users who already have access to the workspace, such as its owner.
- `authenticated`: Any user signed in to the Coder deployment.
- `public`: Anyone with the URL, including users who aren't signed in.

Coder applies `authenticated` and `public` only to subdomain apps.
For a path-based app, Coder uses `owner` unless your administrator turns on path-based app sharing for the deployment.

The template's [maximum port sharing level](#set-the-maximum-port-sharing-level) doesn't limit the `share` attribute.

### Add a health check

Add a `healthcheck` block so the workspace page shows whether the app is ready.
The workspace agent requests the health check URL every `interval` seconds.
A response with a status code below 500 counts as healthy.
After `threshold` failures in a row, Coder marks the app unhealthy.

### Run a command in a terminal

Set `command` instead of `url` to open a terminal that runs the command.
In the dashboard, the app opens in a new tab.
In the CLI, Coder connects over SSH and runs the command.
A command app can't set `url`, `subdomain`, or `healthcheck`.

```tf
resource "coder_app" "htop" {
  agent_id     = coder_agent.main.id
  slug         = "htop"
  display_name = "htop"
  icon         = "/icon/terminal.svg"
  command      = "htop"
}
```

### Open a link on the user's machine

Set `external = true` to open `url` on the user's machine instead of proxying it through the workspace.
The URL must include a scheme and a host.
An external app can't set `healthcheck`, `command`, `subdomain`, or `share`.
The following example opens the workspace in Zed:

```tf
resource "coder_app" "zed" {
  agent_id     = coder_agent.main.id
  slug         = "zed"
  display_name = "Zed"
  external     = true
  url          = "zed://ssh/coder.${data.coder_workspace.me.name}"
  icon         = "/icon/zed.svg"
}
```

#### Session tokens in external app links

An external app's `url` can include the `$SESSION_TOKEN` placeholder so a desktop IDE can sign in to Coder.
The dashboard and `coder open app` replace the placeholder with the user's session token only when all of these are true:

- The link opens a Coder IDE extension, such as `vscode://coder.coder-remote/open` or `jetbrains://gateway/com.coder.toolbox`.
- The link's `url` parameter is this deployment's URL, with no path.
- The placeholder is the whole value of the link's `token` parameter.

When a link with the placeholder doesn't meet these conditions, Coder doesn't add a token.
`coder open app` prints the link with a warning instead of opening it.
The dashboard shows the app as unavailable, except for `http` and `https` links, which open with the placeholder left in place.
Links without the placeholder open as written.
Dev container apps never receive a session token.
For dev container apps, refer to [Customizing dev containers](../../../workspaces/devcontainers/customize.md).

### Make an app optional

To let users choose whether a workspace gets an app, pair a `bool` [parameter](../parameters/index.md) with the Terraform [`count`](https://developer.hashicorp.com/terraform/language/meta-arguments/count) meta-argument:

```tf
data "coder_parameter" "code_server" {
  name         = "code_server"
  display_name = "Add code-server"
  description  = "Use VS Code in a browser."
  type         = "bool"
  default      = false
  mutable      = true
}

resource "coder_app" "code-server" {
  count        = data.coder_parameter.code_server.value ? 1 : 0
  agent_id     = coder_agent.main.id
  slug         = "code-server"
  display_name = "code-server"
  icon         = "/icon/code.svg"
  url          = "http://localhost:13337?folder=/home/coder"
}
```

The app only creates the button.
Install and start the app in the workspace with the same condition, for example in a `coder_script`.
For ready-made web IDE apps, refer to [Web IDEs](./web-ides.md).

## coder_app attribute reference

The following table lists every `coder_app` attribute in the [Coder Terraform provider](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app).

| Attribute      | Type   | Required | Default         | Description                                                                                                            |
|----------------|--------|----------|-----------------|------------------------------------------------------------------------------------------------------------------------|
| `agent_id`     | string | Yes      | None            | The `id` of the `coder_agent` that runs the app.                                                                       |
| `slug`         | string | Yes      | None            | A hostname-friendly name for the app's URL that uses lowercase letters, digits, and hyphens.                           |
| `display_name` | string | No       | The `slug`      | The name on the app button, up to 64 characters.                                                                       |
| `url`          | string | No       | None            | The address that Coder proxies, such as `http://localhost:PORT[/SUBPATH]`, or the link to open when `external = true`. |
| `command`      | string | No       | None            | A command that runs in a terminal when the user opens the app.                                                         |
| `icon`         | string | No       | None            | A URL or built-in path, such as `/icon/code.svg`, for the icon on the app button.                                      |
| `subdomain`    | bool   | No       | `false`         | Whether Coder serves the app on its own subdomain instead of a path.                                                   |
| `share`        | string | No       | `"owner"`       | Who can open the app: `"owner"`, `"authenticated"`, or `"public"`.                                                     |
| `external`     | bool   | No       | `false`         | Whether the user's machine opens `url` directly instead of Coder proxying it.                                          |
| `healthcheck`  | block  | No       | None            | A readiness check with the required `url`, `interval` (seconds), and `threshold` (failures) attributes.                |
| `open_in`      | string | No       | `"slim-window"` | Where the app opens: `"slim-window"` (a window without navigation controls) or `"tab"` (a new tab).                    |
| `group`        | string | No       | None            | A group name, up to 64 characters, that puts the app in a dropdown button with the group's other apps.                 |
| `order`        | number | No       | None            | The app's position on the workspace page, where lower values come first and ties sort by name.                         |
| `hidden`       | bool   | No       | `false`         | Whether to hide the app from the workspace page, which needs Coder v2.16 or later.                                     |
| `tooltip`      | string | No       | None            | Markdown text, up to 2048 characters, that appears when the user hovers over the app.                                  |

Some attributes have extra rules:

- A `slug` can't start or end with a hyphen or contain two hyphens in a row.
- `command` conflicts with `url`, `subdomain`, and `healthcheck`.
- `external` conflicts with `healthcheck`, `command`, `subdomain`, and `share`.
- An external `url` must include a scheme and a host.
- A hidden app that also sets `display_name`, `icon`, or `order` produces a Terraform warning.

For icon paths, refer to [Icons](../resources/icons.md).
For `order`, refer to [UI resource ordering](../resources/resource-ordering.md).

## Hide built-in apps with display_apps

Each agent shows a set of built-in apps on the workspace page.
To choose which ones appear, add a `display_apps` block to the [`coder_agent`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#nested-schema-for-display_apps).
Attributes that you leave out keep their defaults.

| Attribute                | Default | Built-in app                  |
|--------------------------|---------|-------------------------------|
| `vscode`                 | `true`  | VS Code Desktop               |
| `vscode_insiders`        | `false` | VS Code Insiders              |
| `web_terminal`           | `true`  | Web terminal                  |
| `ssh_helper`             | `true`  | SSH helper button             |
| `port_forwarding_helper` | `true`  | Port forwarding helper button |

The following example hides every built-in app except the web terminal:

```tf
resource "coder_agent" "main" {
  os   = "linux"
  arch = "amd64"

  display_apps {
    vscode                 = false
    vscode_insiders        = false
    ssh_helper             = false
    port_forwarding_helper = false
    web_terminal           = true
  }
}
```

## Set the maximum port sharing level

> [!NOTE]
> Configuring the maximum port sharing level is a Premium feature.
> [Learn more](https://coder.com/pricing#compare-plans).

Developers can share ports that they open from the dashboard.
The template's maximum port sharing level caps how widely they can share them.
The levels, from widest to narrowest, are:

1. **Public**: Anyone with the URL.
1. **Authenticated**: Any user signed in to the deployment.
1. **Organization**: Users in the workspace's organization.
1. **Owner**: Only the workspace owner, which turns off port sharing.

New templates default to **Owner**, so developers can't share ports until you raise the level.
Deployments without a Premium license allow sharing at every level.

To change the level:

1. Open the template and select **Settings**.
1. Under **Port sharing**, choose a **Maximum port sharing level**.
1. Select **Save**.

`coder templates edit` has no flag for this setting.
To set it from automation, use the `max_port_share_level` field of the template API.

When you lower the level to **Owner**, Coder removes the shared ports of the template's workspaces.
When you lower it to **Authenticated**, Coder changes public shared ports to authenticated.

The maximum level applies to shared ports only.
It doesn't limit the `share` attribute of a `coder_app`.

![Max port sharing level in the UI](../../../images/networking/portsharingmax.png)

## Set the CORS behavior

The template's **CORS behavior** setting controls how Coder handles CORS headers for every app and port in the template's workspaces.
It has two values:

- **Simple (recommended)**: Coder applies its built-in CORS handling, and new templates use it by default.
- **Passthru**: Coder skips its built-in CORS handling and passes the app's own CORS headers to the browser.

Passthru reduces Coder's protection against cross-origin requests, so use it only for apps that handle CORS themselves.

To change the setting:

1. Open the template and select **Settings**.
1. Under **CORS behavior**, choose **Simple (recommended)** or **Passthru**.
1. Select **Save**.

`coder templates edit` has no flag for this setting.
To set it from automation, use the `cors_behavior` field of the template API.
For the headers that Simple mode sets, refer to [Cross-origin resource sharing (CORS)](../../../admin/networking/port-forwarding.md#cross-origin-resource-sharing-cors).

## Apps in shared workspaces

When a workspace owner [shares a workspace](../../../workspaces/share.md), the other users get SSH and terminal access.
They can only open the workspace's apps if the apps use subdomain routing.

By default, Coder blocks every user except the workspace owner from path-based apps, even users the workspace is shared with.
This prevents cross-site scripting, because a path-based app shares an origin with the Coder dashboard.
For the security background, refer to [Disable path-based apps](../../../admin/security/security-best-practices.md#disable-path-based-apps).

To make an app work in shared workspaces, set `subdomain = true` on the `coder_app`.
The deployment also needs a [wildcard access URL](../../../admin/networking/wildcard-access-url.md).

## Server-side configuration

Your Coder administrator owns the deployment settings that apps depend on:

- [Wildcard access URL](../../../admin/networking/wildcard-access-url.md) for subdomain apps.
- [Port forwarding](../../../admin/networking/port-forwarding.md) methods and CORS headers.
- [Disable path-based apps](../../../admin/security/security-best-practices.md#disable-path-based-apps) and path-based app sharing.

## In this section

<div class="cards">

- [Web IDEs in templates](./web-ides.md): Add and configure web IDEs in your Coder templates as coder_app resources.
- [Pre-install JetBrains IDEs](./jetbrains-preinstall.md): Pre-install JetBrains IDE backends in your template for faster first-time connections.
- [Remote desktops in templates](./remote-desktops.md): Add Remote Desktop Protocol (RDP), Amazon DCV, and Virtual Network Computing (VNC) desktop access to your templates with Coder Registry modules.

</div>
