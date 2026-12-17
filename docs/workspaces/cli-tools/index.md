---
title: Use CLI tools in your workspace
description: Install, sign in to, and keep command-line tools working in a Coder workspace.
icon_path: ./images/icons/terminal.svg
---

Command-line tools run in a Coder workspace the same way they run on any remote Linux machine.
A workspace differs from a machine you keep in five ways: what survives a restart, browser sign-in, stored tokens, Git host access, and network access.
This page covers each difference once, and the pages in this section cover specific tools.

## Find out which directories survive a restart

Your template decides which parts of the workspace filesystem persist.
In most templates, your home directory is a persistent volume and everything else is rebuilt from the image on each start.
Coder doesn't show a persistence indicator, so check your workspace:

- Read the template description, which often says what persists.
- On the workspace page, open the **Resources** panel and select a resource.
  Templates can label volumes with [resource metadata](../../templates/extending-templates/resources/resource-metadata.md), such as the directory that a volume holds.
- In the workspace, list the mounted volumes:

<div class="tabs">

### Linux

```sh
findmnt
```

You can also run `df -h`.
A separately mounted volume, such as `/home/coder`, survives a restart.
Files on the root filesystem, often an `overlay` mount, don't.

### Windows

```ps1
Get-Volume
```

A drive that your template attaches as a separate disk survives a restart.
Whether the system drive, usually `C:`, survives depends on your template.

### macOS

```sh
df -h
```

A separately mounted volume survives a restart.
Whether the startup disk survives depends on your template.

</div>

When you restart from the dashboard, the confirmation dialog warns that restarting stops all running processes and will **delete non-persistent data**.

To keep a tool after a restart, install it in one of these places:

- Under your home directory, for example in `~/.local/bin`.
- From your dotfiles install script, or from the `~/personalize` script if your template runs it, so it reinstalls on every start.
  Refer to [Dotfiles](../personalize/dotfiles.md).
- In the workspace image.
  Ask your template administrator to add it, as described in [Resource persistence](../../templates/extending-templates/resources/resource-persistence.md).

Tools that you install with `apt` or into `/usr/local` disappear on restart unless the image includes them.

## Forward a localhost sign-in port

Tools sign you in with either a device code or a browser callback.

- **Device code:** the tool prints a URL and a code.
  Open the URL on your local machine and enter the code.
  This works in a workspace without extra steps.
- **Browser callback:** after you approve access, the browser redirects to `http://localhost:<port>/...`.
  That port is in the workspace, not on your local machine, so the page fails to load until you forward it.

To complete a browser callback sign-in:

1. Note the port number in the `localhost` address.
1. On your local machine, forward the port from the workspace and leave the command running:

   ```sh
   coder port-forward <workspace-name> --tcp <port>
   ```

1. Reload the `localhost` page in your browser.

Some IDEs forward the port for you.
For other ways to forward a port, refer to [Ports and port forwarding](../access/port-forwarding.md#forward-a-sign-in-callback-port).

## Store tokens as user secrets

A tool that saves its sign-in outside your home directory loses it on every rebuild.
Instead of signing in again, store the tool's token as a [user secret](../personalize/user-secrets.md).
Coder injects each secret into every workspace you own as an environment variable, a file, or both.

For an example, refer to [Claude Code](./claude-code.md#use-a-long-lived-token).

## Use your Git host account

If your deployment connects to your Git host through external authentication, Git and other tools can use the token that Coder holds for you.
Git over HTTPS uses it automatically.
Other tools can read it with `coder external-auth access-token`:

```sh
coder external-auth access-token <provider-id>
```

The command prints the token and exits with code `0`.
If you haven't linked your account yet, it prints the URL to link it and exits with code `1`.

For details, refer to [Git authentication and repositories](../personalize/git.md) and [GitHub CLI](./github-cli.md).

## Install packages on a restricted network

Some deployments proxy package registries, such as npm, PyPI, or Docker Hub, or have no internet access at all.
If an install command can't reach a registry, ask your template administrator or platform team which mirror to use.

## Tool guides

<div class="cards">

- [Claude Code](./claude-code.md): Sign in to Claude Code in your Coder workspace with your Claude subscription, and show workspace status in Claude Code.
- [GitHub CLI](./github-cli.md): Use the GitHub CLI in a Coder workspace with the GitHub token from Coder external authentication.

</div>
