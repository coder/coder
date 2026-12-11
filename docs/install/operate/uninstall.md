---
title: Uninstall
description: Learn how to uninstall your Coder deployment and remove its associated resources.
icon_path: ./images/icons/trash.svg
---

<!-- markdownlint-disable MD024 -->
This article walks you through how to uninstall Coder.

To uninstall Coder, delete the following directories.

## The Coder binary and CLI

<div class="tabs">

## Linux

<div class="tabs">

## Debian, Ubuntu

```sh
sudo apt remove coder
```

## Fedora, CentOS, RHEL, SUSE

```sh
sudo yum remove coder
```

## Alpine

```sh
sudo apk del coder
```

</div>

If you installed Coder manually or used the install script on an unsupported operating system, you can remove the binary directly:

```sh
sudo rm /usr/local/bin/coder
```

## macOS

```sh
brew uninstall coder
```

If you installed Coder manually, you can remove the binary directly:

```sh
sudo rm /usr/local/bin/coder
```

## Windows

To check which package you installed, run `winget list --name Coder` and check the `Id` column.

If you installed Coder with the `Coder.Coder` package:

```ps1
winget uninstall --id Coder.Coder --exact
```

If you installed Coder with the `Coder.Coder.Stable` package:

```ps1
winget uninstall --id Coder.Coder.Stable --exact
```

</div>

## Coder as a system service configuration

```sh
sudo rm /etc/coder.d/coder.env
```

## Coder settings, cache, and the optional built-in PostgreSQL database

There is a `postgres` directory within the `coderv2` directory that has the database engine and database.
If you want to reuse the database, consider not performing the following step or copying the directory to another location.

<div class="tabs">

## Linux

```sh
rm -rf ~/.config/coderv2
rm -rf ~/.cache/coder
```

## macOS

```sh
rm -rf ~/Library/Application\ Support/coderv2
```

## Windows

```ps1
rmdir %AppData%\coderv2
```

</div>
