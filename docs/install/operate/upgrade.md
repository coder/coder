---
title: Upgrade
description: Learn how to upgrade your Coder deployment to a newer version, with steps for each install method.
icon_path: ./images/icons/upgrade.svg
---

This article describes how to upgrade your Coder deployment.

> [!CAUTION]
> Prior to upgrading a production Coder deployment, take a database snapshot since Coder does not support rollbacks.

For upgrade recommendations and troubleshooting, see [Upgrading Best Practices](./upgrade/best-practices.md).
For database migration progress and outcomes in the `coderd` logs, refer to [Monitor database migrations in the `coderd` logs](./upgrade/best-practices.md#monitor-database-migrations-in-the-coderd-logs).

## Reinstall Coder to upgrade

To upgrade your Coder deployment, reinstall Coder using your original method of [install](../index.md).

### Coder install script

1. If you installed Coder using the `install.sh` script, re-run the below command on the host:

   ```sh
   curl -fsSL https://coder.com/install.sh | sh
   ```

1. If you're running Coder as a system service, you can restart it with `systemctl`:

   ```sh
   systemctl daemon-reload
   systemctl restart coder
   ```

> [!NOTE]
> In Coder v2.34.0 and later, an option set to an empty value in `/etc/coder.d/coder.env` no longer keeps its default.
> The deb, RPM, and apk packages for Coder v2.39 and earlier shipped a `CODER_HTTP_ADDRESS=` line with no value, and an upgrade keeps your existing file.
> If the service fails to start with `TLS is disabled. Enable with --tls-enable or specify a HTTP address`, add a `#` at the start of that line, and then restart the service.

### Other upgrade methods

<div class="tabs">

### docker-compose

If you installed using `docker-compose`, run the below command to upgrade the Coder container:

```sh
docker-compose pull coder && docker-compose up -d coder
```

### Kubernetes

See [Upgrade Coder via Helm](../server/kubernetes/index.md#upgrade-coder-via-helm).

### Coder AMI on AWS

1. Run the Coder installation script on the host:

   ```sh
   curl -fsSL https://coder.com/install.sh | sh
   ```

   The script will unpack the new `coder` binary version over the one currently installed.

1. Restart the Coder system process with `systemctl`:

   ```sh
   systemctl daemon-reload
   systemctl restart coder
   ```

### Windows

Download the latest Windows installer or binary from the [Coder downloads page](https://coder.com/downloads), or upgrade from Winget.

To check which package you installed, run `winget list --name Coder` and check the `Id` column.

If you installed `Coder.Coder` with `--version` to stay on a stable release, do not run the following `Coder.Coder` command, because it installs the latest mainline release.
[Switch to `Coder.Coder.Stable`](../../reference/releases.md#install-stable) instead.

If you installed Coder with the `Coder.Coder` package, upgrade to the latest mainline release:

```ps1
winget install --id Coder.Coder --exact --source winget
```

If you installed Coder with the `Coder.Coder.Stable` package, upgrade to the latest stable release:

```ps1
winget install --id Coder.Coder.Stable --exact --source winget
```

- To switch from `Coder.Coder` to `Coder.Coder.Stable`, follow [Install stable](../../reference/releases.md#install-stable).
- To switch from `Coder.Coder.Stable` to `Coder.Coder`, first find any Windows service, scheduled task, or script that runs `coder.exe` by its full path or as another user, because the switch installs `coder.exe` in a different folder.
  Then run `winget uninstall --id Coder.Coder.Stable --exact` and the `Coder.Coder` command, and update each service, task, or script you found to the new path.

</div>
