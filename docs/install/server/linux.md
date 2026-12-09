---
title: Install Coder on Linux
description: Install the Coder control plane as a systemd service on Ubuntu, Debian, Red Hat Enterprise Linux, and other Linux distributions.
icon_path: ./images/icons/system.svg
---

This guide is for a Coder deployment administrator who runs the Coder control plane as a `systemd` service on one Linux machine, such as an Ubuntu server or a virtual machine in any cloud.
Coder publishes deb, RPM, and apk packages with every release, and each package installs a `systemd` unit that manages the server like any other service.
For a multi-replica deployment, refer to [Kubernetes](./kubernetes/index.md) or [OpenShift](./kubernetes/openshift.md) instead.
To install the CLI on a client machine that connects to an existing deployment, visit the [Coder downloads page](https://coder.com/downloads).

## Supported distributions

Each release publishes a deb, an RPM, an apk, and a standalone `tar.gz` archive for `amd64`, `arm64`, and `armv7`.
The install script reads `/etc/os-release` and selects the package format from `ID_LIKE`, or from `ID` when `ID_LIKE` names no family it knows.

| Distribution family | Examples                                                                               | Package    | Matched `ID` or `ID_LIKE` |
|---------------------|----------------------------------------------------------------------------------------|------------|---------------------------|
| Debian              | Ubuntu, Debian, Linux Mint                                                             | deb        | `debian`                  |
| Red Hat             | Red Hat Enterprise Linux (RHEL) 8 to 10, Rocky Linux, AlmaLinux, CentOS Stream, Fedora | RPM        | `fedora`                  |
| Amazon Linux        | Amazon Linux 2, Amazon Linux 2023                                                      | RPM        | `fedora`                  |
| SUSE                | openSUSE Leap, openSUSE Tumbleweed                                                     | RPM        | `opensuse`                |
| Alpine              | Alpine Linux                                                                           | apk        | `alpine`                  |
| Other               | Any other distribution                                                                 | Standalone | Anything else             |

A standalone install copies the `coder` binary to `/usr/local/bin` and installs no `systemd` units, configuration file, or `coder` user.
To run Coder as a service from a standalone install, write your own unit, or run `coder server` under the process manager your distribution uses.

## Requirements

- A Linux host or virtual machine running a distribution above.
- 2&nbsp;CPU cores and 4&nbsp;GB of memory to evaluate Coder.
  For production sizing, refer to the [Coder Validated Architecture](../plan/sizing/index.md).
- `root` or `sudo` access.
- An external PostgreSQL database for anything beyond a proof of concept.
  Refer to [Using an external database](external-database.md).

## Install the package

The install script detects the distribution and installs the matching package.
Install the package yourself when the host can't run a piped shell script, or when you stage packages yourself.

<div class="tabs">

### Install script

```sh
curl -fsSL https://coder.com/install.sh | sh
```

The script installs the latest mainline release.
Pass `--stable` for the latest stable release, or `--version X.Y.Z` for a specific version.
Pass `--dry-run` to print the commands without running them.

### Ubuntu and Debian

1. Download the deb for your architecture from [GitHub releases](https://github.com/coder/coder/releases).
2. Install the package.

   ```sh
   sudo apt install ./coder_<version>_linux_amd64.deb
   ```

### Red Hat and SUSE

1. Download the RPM for your architecture from [GitHub releases](https://github.com/coder/coder/releases).
2. Install the package.

   ```sh
   sudo dnf install ./coder_<version>_linux_amd64.rpm
   ```

On hosts that use `yum` or `zypper`, run `sudo yum install` or `sudo zypper install` instead.

### Alpine

1. Download the apk for your architecture from [GitHub releases](https://github.com/coder/coder/releases).
2. Install the package.

   ```sh
   sudo apk add --allow-untrusted ./coder_<version>_linux_amd64.apk
   ```

### Standalone binary

1. Download the `tar.gz` archive for your architecture from [GitHub releases](https://github.com/coder/coder/releases).
2. Extract the `coder` binary to a directory on your `PATH`.

   ```sh
   sudo tar -C /usr/local/bin -xzf coder_<version>_linux_amd64.tar.gz coder
   ```

</div>

The deb, RPM, and apk packages install the `coder` binary to `/usr/bin/coder`, the configuration file to `/etc/coder.d/coder.env`, and two `systemd` units: `coder.service` for the control plane and `coder-workspace-proxy.service` for an optional [workspace proxy](../../admin/networking/workspace-proxies.md).
It also creates the unprivileged `coder` user that the service runs as.

To stage the package on a host with no internet access, refer to [Air-gapped deployments](../prepare/airgap.md).

## Configure the server

Set your configuration in `/etc/coder.d/coder.env` before you start the service.
For a standalone install, set the same variables in the environment that runs `coder server`.
If `CODER_ACCESS_URL` is empty, Coder opens a public tunnel to the deployment.
Coder then prints a setup token in its logs, and the setup page asks for the token before it creates the first account.
If `CODER_PG_CONNECTION_URL` is empty, Coder uses a built-in PostgreSQL database.

1. Open the configuration file.

   ```sh
   sudo vi /etc/coder.d/coder.env
   ```

2. Set `CODER_ACCESS_URL` to the external URL that users and workspaces connect to.
3. Set `CODER_PG_CONNECTION_URL` to your PostgreSQL connection string.
4. Save the file.

For every server option, refer to the [configuration reference](../../admin/setup/configuration-reference.md).

> [!NOTE]
> If the file has a `CODER_HTTP_ADDRESS=` line with no value, add a `#` at the start of the line.
> Otherwise the service does not start, unless TLS is enabled. For the cause, refer to the note in [Reinstall Coder to upgrade](../operate/upgrade.md#reinstall-coder-to-upgrade).
> With the line commented out, Coder listens on `127.0.0.1:3000`.
> To accept direct connections from other hosts, set `CODER_HTTP_ADDRESS` to an address such as `0.0.0.0:3000`, or put a reverse proxy in front of Coder.

## Start the service

1. Start Coder now and on every boot.

   ```sh
   sudo systemctl enable --now coder
   ```

2. Confirm that the service is running.

   ```console
   $ systemctl is-active coder
   active
   ```

3. Read the startup logs.

   ```sh
   journalctl -u coder.service -b
   ```

To test a configuration change without the service manager, run `coder server` in the foreground.

## Red Hat Enterprise Linux notes

### SELinux and container runtimes in workspaces

SELinux affects workspaces that run their own container runtime.
If your templates run Docker or Podman inside a workspace on a RHEL-family node, refer to [Docker in workspaces](../../templates/extending-templates/docker-in-workspaces.md) for the runtime requirements.

### Hardened base images

Coder publishes a container image built on Red Hat's Universal Base Image 9 (UBI9)-minimal base through [Iron Bank](https://ironbank.dso.mil/), the Department of Defense hardened container registry.
Choose that image when your security policy requires hardened, vulnerability-scanned base images from Iron Bank.
The Iron Bank image is a container image, so deploy it with [Kubernetes](./kubernetes/index.md) or [OpenShift](./kubernetes/openshift.md) rather than through the RPM.

## Learn more

- [Validate your deployment](../validate/index.md)
- [Set up your control plane](../../admin/setup/index.md)
- [Create your first template](../../templates/template-from-scratch.md)
- [Upgrade Coder](../operate/upgrade.md)
- [Uninstall Coder](../operate/uninstall.md)
