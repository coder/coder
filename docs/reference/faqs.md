---
title: FAQs
description: Answers to frequently asked questions about Coder OSS and licensed deployments.
---

Frequently asked questions on Coder open source software (OSS) and licensed deployments.
These frequently asked questions (FAQs) come from our community and customers, feel free to [contribute to this page](https://github.com/coder/coder/edit/main/docs/reference/faqs.md).

For other community resources, see our [GitHub discussions](https://github.com/coder/coder/discussions), or join our [Discord server](https://discord.gg/coder).

## How do I add a Premium trial license?

Visit <https://coder.com/trial> or contact [sales@coder.com](mailto:sales@coder.com?subject=License) to get a trial key.

<details>

<summary>You can add a license through the UI or CLI</summary>

<!-- copied from docs/install/prepare/licensing.md -->

<div class="tabs">

### Coder UI

1. With an `Owner` account, go to **Admin settings** > **Deployment**.

1. Select **Licenses** from the sidebar, then **Add a license**:

   ![Add a license from the licenses screen](../images/admin/licenses/licenses-nolicense.png)

1. On the **Add a license** screen, drag your `.jwt` file into **Upload Your License** or paste it into **Paste Your License**, then select **Upload License**:

   ![Add a license screen](../images/admin/licenses/add-license-ui.png)

### Coder CLI

1. Make sure you have the [Coder CLI](https://coder.com/downloads) installed.
1. Save your license key to disk and make note of the path.
1. Open a terminal.
1. Log in to your Coder deployment:

   ```sh
   coder login <access url>
   ```

1. Run `coder licenses add`:

   - For a `.jwt` license file:

     ```sh
     coder licenses add -f <path to your license key>
     ```

   - For a text string:

     ```sh
     coder licenses add -l 1f5...765
     ```

</div>

</details>

Visit the [licensing documentation](../install/prepare/licensing.md) for more information about licenses.

## I'm experiencing networking issues, so want to disable Tailscale, STUN, Direct connections and force use of websocket

The primary developer use case is a local IDE connecting over SSH to a Coder workspace.

Coder's networking stack has intelligence to attempt a peer-to-peer or [Direct connection](../admin/networking/index.md#direct-connections) between the local IDE and the workspace.
However, this requires some additional protocols like User Datagram Protocol (UDP) and being able to reach a Session Traversal Utilities for Network Address Translation (STUN) server to echo the IP addresses of the local IDE machine and workspace, for sharing using a Wireguard Coordination Server.
By default, Coder assumes Internet and attempts to reach Google's STUN servers to perform this IP echo.

Operators experimenting with Coder might run into networking issues if UDP (which STUN requires) or the STUN servers are unavailable, potentially resulting in lengthy local IDE and SSH connection times as the Coder control plane attempts to establish these direct connections.

Setting the following flags as shown disables this logic to simplify troubleshooting.

| Flag                                                                                   | Value       | Meaning                                                                        |
|----------------------------------------------------------------------------------------|-------------|--------------------------------------------------------------------------------|
| [`CODER_BLOCK_DIRECT`](cli/server/index.md#--block-direct-connections)                 | `true`      | Blocks direct connections                                                      |
| [`CODER_DERP_SERVER_STUN_ADDRESSES`](cli/server/index.md#--derp-server-stun-addresses) | `"disable"` | Disables STUN                                                                  |
| [`CODER_DERP_FORCE_WEBSOCKETS`](cli/server/index.md#--derp-force-websockets)           | `true`      | Forces websockets over Tailscale Designated Encrypted Relay for Packets (DERP) |

## How do I configure NGINX as the reverse proxy in front of Coder?

[This tutorial](../admin/networking/reverse-proxy-nginx.md) in our docs explains in detail how to configure NGINX with Coder so that our Tailscale Wireguard networking functions properly.

## How do I hide some of the default icons in a workspace like VS Code Desktop, Terminal, SSH, Ports?

Add a `display_apps` block to the template's `coder_agent`.
Refer to [Hide built-in apps with display_apps](../templates/extending-templates/apps/index.md#hide-built-in-apps-with-display_apps).

## I want to allow code-server to be accessible by other users in my deployment

We don't recommend that you share a web IDE, but if you need to, the following deployment environment variable settings are required.

Set deployment (Kubernetes) to allow path app sharing:

```yaml
# allow authenticated users to access path-based workspace apps
- name: CODER_DANGEROUS_ALLOW_PATH_APP_SHARING
  value: "true"
# allow Coder owner roles to access path-based workspace apps
- name: CODER_DANGEROUS_ALLOW_PATH_APP_SITE_OWNER_ACCESS
  value: "true"
```

In the template, set [`coder_app`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app) [`share`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/app#share) option to `authenticated` and when a workspace is built with this template, the pretty globe shows up next to path-based `code-server`:

```tf
resource "coder_app" "code-server" {
  ...
  share        = "authenticated"
  ...
}
```

## I installed Coder and created a workspace but the icons do not load

An important concept to understand is that Coder creates workspaces which have an agent that must be able to reach the control plane.

If the [`CODER_ACCESS_URL`](../admin/setup/index.md#access-url) is not accessible from a workspace, the workspace might build, but the agent cannot reach Coder, and thus the missing icons. For example, Terminal, IDEs, Apps.

By default, `coder server` automatically creates an Internet-accessible reverse proxy so that workspaces you create can reach the control plane.

If you are doing a standalone install, for example, on a MacBook and want to build workspaces in Docker Desktop, everything is self-contained and workspaces (containers in Docker Desktop) can reach the control plane.

```sh
coder server --access-url http://localhost:3000 --address 0.0.0.0:3000
```

Even `coder server` which creates a reverse proxy, will let you use <http://localhost> to access Coder from a browser.

## I updated a template, and an existing workspace based on that template fails to start

Refer to [A workspace fails to start after a template update](../templates/troubleshooting.md#a-workspace-fails-to-start-after-a-template-update).

## I'm running coder on a VM with systemd but latest release installed isn't showing up

Take, for example, a Coder deployment on a VM with a 2 shared vCPU systemd service.
In this scenario, it's necessary to reload the daemon and then restart the Coder service.
This prevents the `systemd` daemon from trying to reference the previous Coder release service since the unit file has changed.

The following commands can be used to update Coder and refresh the service:

```sh
curl -fsSL https://coder.com/install.sh | sh
sudo systemctl daemon-reload
sudo systemctl restart coder.service
```

## I'm using the built-in Postgres database and forgot admin email I set up

1. Run the `coder server` command below to retrieve the `psql` connection URL which includes the database user and password.
2. `psql` into Postgres, and do a select query on the `users` table.
3. Restart the control plane, pull up the Coder UI and log in (you will still need your password)

```sh
coder server postgres-builtin-url
psql "postgres://coder@localhost:53737/coder?sslmode=disable&password=I2S...pTk"
```

## How to find out Coder's latest Terraform provider version?

The latest version is on the [Coder provider page](https://registry.terraform.io/providers/coder/coder/latest) of the Terraform Registry.
To update a template to it, refer to [Update the Coder provider](../templates/managing-templates/dependencies.md#update-the-coder-provider).

## How can I set up TLS for my deployment and not create a signed certificate?

Caddy is an easy-to-configure reverse proxy that also automatically creates certificates from Let's Encrypt.
[Install docs here](https://caddyserver.com/docs/quick-starts/reverse-proxy) You can start Caddy as a `systemd` service.

The Caddyfile configuration will appear like this where `127.0.0.1:3000` is your `CODER_ACCESS_URL`:

```txt
coder.example.com {

  reverse_proxy 127.0.0.1:3000

  tls {

    issuer acme {
      email user@example.com
    }

  }
}
```

## I'm using Caddy as my reverse proxy in front of Coder. How do I set up a wildcard domain for port forwarding?

Caddy requires your DNS provider's credentials to create wildcard certificates.
This involves building the Caddy binary [from source](https://github.com/caddyserver/caddy) with the DNS provider plugin added. For example, [Google Cloud DNS provider here](https://github.com/caddy-dns/googleclouddns)

To compile Caddy, the host running Coder requires Go.
Once installed, replace the existing Caddy binary in `usr/bin` and restart the Caddy service.

The updated Caddyfile configuration will look like this:

```txt
*.coder.example.com, coder.example.com {

  reverse_proxy 127.0.0.1:3000

  tls {
    issuer acme {
      email user@example.com
      dns googleclouddns {
        gcp_project my-gcp-project
      }
    }
  }

}
```

## Can I use local or remote Terraform Modules in Coder templates?

Yes.
Refer to [Share modules across templates](../templates/extending-templates/modules.md#share-modules-across-templates).

## Can I run Coder in an air-gapped or offline mode? (no Internet)?

Yes, Coder can be deployed in [air-gapped or offline mode](../install/prepare/airgap.md).

Our product bundles with the Terraform binary so assume access to terraform.io during installation.
The docs outline rebuilding the Coder container with Terraform built-in as well as any required Terraform providers.

Direct networking from local SSH to a Coder workspace needs a STUN server.
Coder defaults to Google's STUN servers, so you can either create your STUN server in your network or disable and force all traffic through the control plane's DERP proxy.

## Create a randomized computer_name for an Azure VM

Refer to [Azure VM names collide](../templates/troubleshooting.md#azure-vm-names-collide).

## Do you have example JetBrains Gateway templates?

For how developers connect JetBrains IDEs to workspaces, refer to [JetBrains IDEs](../workspaces/access/ides/jetbrains/index.md).
To install IDE backends in a template ahead of time, refer to [Pre-install JetBrains IDEs](../templates/extending-templates/apps/jetbrains-preinstall.md).

## What options do I have for adding VS Code extensions into code-server, VS Code Desktop or Microsoft's Code Server?

To build extensions into a workspace image, refer to [Add VS Code extensions to custom images](../templates/extending-templates/apps/web-ides.md#add-vs-code-extensions-to-custom-images).
To host a private extension marketplace, use [code-marketplace](https://github.com/coder/code-marketplace), an open source project from Coder.

## I want to run Docker for my workspaces but not install Docker Desktop

[Colima](https://github.com/abiosoft/colima) is a Docker Desktop alternative.

This example is meant for a users who want to try out Coder on a macOS device.

Install Colima and docker with:

```sh
brew install colima
brew install docker
```

Start Colima:

```sh
colima start
```

Start Colima with specific compute options:

```sh
colima start --cpu 4 --memory 8
```

Starting Colima on a M3 MacBook Pro:

```sh
colima start --arch x86_64  --cpu 4 --memory 8 --disk 10
```

Colima will show the path to the docker socket so we have a [community template](https://github.com/sharkymark/v2-templates/tree/main/src/templates/docker/docker-code-server) that prompts the Coder admin to enter the Docker socket as a Terraform variable.

## How to make a `coder_app` optional?

Pair a `bool` parameter with the Terraform `count` meta-argument.
Refer to [Make an app optional](../templates/extending-templates/apps/index.md#make-an-app-optional).

## Why am I getting this "remote host doesn't meet VS Code Server's prerequisites" error when opening up VSCode remote in a Linux environment?

![VS Code Server prerequisite](https://github.com/coder/coder/assets/10648092/150c5996-18b1-4fae-afd0-be2b386a3239)

It is because, more than likely, the supported OS of either the container image or VM/virtual private server (VPS) doesn't have the proper C libraries to run the VS Code Server.
For instance, Alpine is not supported at all.
If so, you need to find a container image or supported OS for the VS Code Server.
For more information on OS prerequisites for Linux, look at the VSCode docs. <https://code.visualstudio.com/docs/remote/linux#_local-linux-prerequisites>

## How can I resolve disconnects when connected to Coder via JetBrains Gateway?

If your JetBrains IDE is disconnected for a long period of time due to a network change (for example turning off a virtual private network (VPN)), you might find that the IDE will not reconnect once the network is re-established (for example turning a VPN back on).
When this happens a persistent message will appear similar to the below:

```console
No internet connection. Changes in the document might be lost. Trying to reconnect…
```

To resolve this, add this entry to your SSH config file on your local machine:

```console
Host coder-jetbrains--*
  ServerAliveInterval 5
```

This will make SSH check that it can contact the server every five seconds.
If it fails to do so `ServerAliveCountMax` times (3 by default for a total of 15&nbsp;seconds) then it will close the connection which forces JetBrains to recreate the hung session.
You can tweak `ServerAliveInterval` and `ServerAliveCountMax` to increase or decrease the total timeout.

Note that the JetBrains Gateway configuration blocks for each host in your SSH config file will be overwritten by the JetBrains Gateway client when it re-authenticates to your Coder deployment so you must add the above config as a separate block and not add it to any existing ones.

## How can I restrict inbound/outbound file transfers from Coder workspaces?

In certain environments, it is essential to keep confidential files within workspaces and prevent users from uploading or downloading resources using tools like `scp` or `rsync`.

To achieve this, template admins can use the environment variable `CODER_AGENT_BLOCK_FILE_TRANSFER` to enable additional SSH command controls.
This variable allows the system to check if the executed application is on the block list, which includes `nc`, `rsync`, `scp`, and `sftp`.

```tf
resource "docker_container" "workspace" {
  ...
  env = [
    "CODER_AGENT_TOKEN=${coder_agent.main.token}",
    "CODER_AGENT_BLOCK_FILE_TRANSFER=true",
    ...
  ]
}
```

### Important Notice

This control operates at the `ssh-exec` level or during `sftp` sessions.
While it can help prevent automated file transfers using the specified tools, users can still SSH into the workspace and manually initiate file transfers.
The primary purpose of this feature is to warn and discourage users from downloading confidential resources to their local machines.

Agent API capabilities, such as file operations performed by AI agents in Coder Agents chat (including chat file uploads into the workspace), are not affected by this setting because they do not go through the SSH transfer path.

The `sftp` subsystem is blocked in full, not just the `sftp` command, so any workflow that moves files over SSH File Transfer Protocol (SFTP) stops working.
This includes IDE remote file browsers that rely on it.

[Coder Desktop file sync](../workspaces/access/desktop/connect-sync.md) also stops working, though for a different reason.
File sync runs Mutagen over SSH, and Mutagen installs its remote agent binary with `scp`, which is on the block list.

Confirm which workflows your developers depend on before you enable this setting.

For more advanced security needs, consider adopting an endpoint security solution.

## How do I change the access URL for my control plane?

You might want to change the default domain that's used to access coder, that is, `yourcompany.coder.com` and find yourself unfamiliar with the process.

To change the access URL associated with your control plane, you can edit any of the following variables:

- CLI using the `--access-url` flag
- YAML using the `accessURL` option
- or the `CODER_ACCESS_URL` environment variable.

For example, if you're using an environment file to configure your control plane, you'll want to edit the file located at `/etc/coder.d/coder.env` and edit the following:

`CODER_ACCESS_URL=https://yourcompany.coder.com` to your new desired URL.

Then save your changes, and reload daemon-ctl using the following command:

`systemctl daemon-reload`

and restart the service using:

`systemctl restart coder`

After coder restarts, your changes should be applied and should reflect in the admin settings.
