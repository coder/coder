---
title: SSH
description: Connect to your workspace over SSH with the Coder CLI or any SSH client.
---

Connect to your workspace from a terminal on your local machine, copy files with `scp` or `rsync`, and run remote commands.
You can use `coder ssh` directly, or run `coder config-ssh` once so that any SSH client, such as OpenSSH, can reach your workspaces.

<a id="install-the-cli"></a>

## Install the CLI

Both methods need the `coder` CLI on your local machine.

Download the `coder` CLI for your platform from the [Coder downloads page](https://coder.com/downloads).

On macOS and Linux, you can also install the CLI from your Coder deployment.
The install script downloads the CLI from your deployment, so it works in air-gapped deployments and installs the same version as your control plane.

1. In the dashboard, open your user menu.
1. Select **Install CLI**.
1. Copy the command on the page.

   ![Install Coder binary from your deployment](../../images/install/install_from_deployment.png)

1. Run the command in your terminal.

After you install the CLI, sign in to your deployment:

```sh
coder login https://coder.example.com
```

## Connect with `coder ssh`

`coder ssh` opens a shell in your workspace.
It picks the best network path for your deployment and doesn't need any SSH configuration:

```sh
coder ssh my-workspace
```

If the workspace is stopped, `coder ssh` starts it and waits for it before it connects.
Add `--disable-autostart` to get an error instead.

To run one command instead of opening a shell, put it after `--`:

```sh
coder ssh my-workspace -- ls -la
```

These flags cover most needs:

| Flag                     | What it does                                                                                                                        |
|--------------------------|-------------------------------------------------------------------------------------------------------------------------------------|
| `-A`, `--forward-agent`  | Forwards the SSH agent from `$SSH_AUTH_SOCK`, so the workspace can use your local SSH keys.                                         |
| `-G`, `--forward-gpg`    | Forwards your local GNU Privacy Guard (GPG) agent. Needs `gpg` and `gpgconf` on both machines. Not supported on Windows workspaces. |
| `-R`, `--remote-forward` | Forwards a workspace port back to your local machine, in the form `remote_port:local_address:local_port`.                           |
| `-e`, `--env`            | Sets environment variables for the session, for example `-e KEY1=value1,KEY2=value2`.                                               |
| `-t`, `--tty`            | Requests a pseudo-terminal for a command session. Interactive shells get one by default.                                            |
| `--wait`, `--no-wait`    | Waits, or doesn't wait, for the startup script to finish before connecting.                                                         |
| `--disable-autostart`    | Doesn't start a stopped workspace.                                                                                                  |

For every flag, refer to the [`coder ssh` reference](../../reference/cli/ssh.md).

> [!NOTE]
> `coder ssh` doesn't have full parity with the standard `ssh` command.
> For full SSH features, such as `ssh -L` or `scp`, [configure SSH](#configure-ssh) and use your own SSH client.

## Address a workspace or agent

The `coder` CLI accepts a workspace in the form `[owner/]workspace[.agent]`:

| You want to reach                        | Use                        |
|------------------------------------------|----------------------------|
| Your own workspace with one agent        | `my-workspace`             |
| A specific agent in your own workspace   | `my-workspace.main`        |
| A workspace that someone shared with you | `alice/her-workspace`      |
| A specific agent in a shared workspace   | `alice/her-workspace.main` |

A name without an owner only matches your own workspaces.
To connect to a workspace that someone shared with you, include the owner.
For more about sharing, refer to [Shared workspaces](../shared-workspaces.md).

`coder ssh` also accepts the `agent.workspace.owner` order that Coder Desktop hostnames use, for example `coder ssh main.her-workspace.alice`.

<a id="configure-ssh"></a>

## Configure SSH for any client

`coder config-ssh` adds a block to your SSH configuration file, `~/.ssh/config` by default, so that `ssh`, `scp`, `rsync`, and IDEs that use SSH can reach your workspaces.

1. Preview the changes:

   ```sh
   coder config-ssh --dry-run
   ```

1. Write the configuration:

   ```sh
   coder config-ssh
   ```

1. When the CLI lists the changes and asks **Continue?**, enter `yes`.

1. Connect with your SSH client:

   ```sh
   ssh my-workspace.coder
   ```

By default, `coder config-ssh` writes one wildcard block that matches every host that ends in `.coder`.
New workspaces work right away, so you only need to run the command again when you change its options or move the `coder` binary.
The block runs `coder ssh` as a proxy, and skips the proxy when [Coder Desktop](./desktop/index.md) already connects you to the workspace.

### Hostnames

| You want to reach                                           | Hostname                        |
|-------------------------------------------------------------|---------------------------------|
| Your own workspace with one agent                           | `my-workspace.coder`            |
| A workspace with more than one agent, or a shared workspace | `main.my-workspace.owner.coder` |

The **Connect via SSH** button on the workspace page shows the exact commands for each agent.

`coder` is the default hostname suffix.
Your administrator can change it with [`CODER_WORKSPACE_HOSTNAME_SUFFIX`](../../reference/cli/server/index.md#--workspace-hostname-suffix).

### Options

| Flag                  | What it does                                                                                                     |
|-----------------------|------------------------------------------------------------------------------------------------------------------|
| `-n`, `--dry-run`     | Shows the changes as a diff without writing them.                                                                |
| `-y`, `--yes`         | Skips the confirmation prompts, for example in a setup script.                                                   |
| `-o`, `--ssh-option`  | Adds an SSH option to every workspace host, for example `-o ForwardAgent=yes`. Repeat the flag for more options. |
| `--disable-autostart` | Stops SSH connections from starting a stopped workspace.                                                         |
| `--no-wildcard`       | Writes one `Host` entry for each workspace and agent instead of the wildcard block.                              |
| `--wait`              | Sets whether connections wait for the startup script: `yes`, `no`, or `auto`.                                    |
| `--ssh-config-file`   | Writes to a different SSH configuration file.                                                                    |

When you run the command again with different options, it asks whether to use the new options.
To keep the options from your last run, add `--use-previous-options`.
For every flag, refer to the [`coder config-ssh` reference](../../reference/cli/config-ssh.md).

### List workspaces in tools that read `~/.ssh/config`

Some tools discover hosts by reading `~/.ssh/config`, such as the VS Code Remote-SSH sidebar or scripts that list known hosts.
These tools can't expand a wildcard block, so run `coder config-ssh --no-wildcard` instead.

With `--no-wildcard`, the configuration only lists the workspaces and agents that exist when you run the command.
Run it again after you create a workspace.

For a stopped workspace, Coder uses the agent names from its most recent successful start.
If that start is unavailable, or used a different template version from the workspace's current one, Coder writes only the workspace entry.
To add the missing agent entries:

1. Start the workspace.
1. Run `coder config-ssh --no-wildcard` again.

## Forward your SSH agent

Agent forwarding lets the workspace use the SSH keys on your local machine, for example to push to a Git server, without copying the keys.
Your keys stay on your local machine.

<div class="tabs">

### CLI

Add `-A` to `coder ssh`:

```sh
coder ssh -A my-workspace
```

### SSH client

Add `-A` to `ssh`:

```sh
ssh -A my-workspace.coder
```

To forward your agent on every connection, add the option to your Coder SSH configuration:

```sh
coder config-ssh -o ForwardAgent=yes
```

</div>

If your administrator sets `ForwardAgent yes` for the deployment, `coder config-ssh` asks before it writes it, and the default answer is no.

## Copy files with `scp` and `rsync`

After you [configure SSH](#configure-ssh), use the workspace hostname with `scp`, `rsync`, or `sftp`:

```sh
# Copy a file to your home directory in the workspace
scp ./notes.txt my-workspace.coder:~/

# Copy a file from the workspace
scp my-workspace.coder:~/project/output.log .

# Sync a directory to the workspace
rsync -av ./project/ my-workspace.coder:~/project/
```

`rsync` must also be installed in the workspace.

To forward a port over SSH with `ssh -L`, refer to [Ports and port forwarding](./port-forwarding.md#ssh).

<a id="running-remote-commands-with-quoting"></a>

## Run remote commands with quoting

Arguments after `--` are joined with spaces into a single command string before they reach the workspace agent.
[RFC 4254 section 6.5](https://www.rfc-editor.org/rfc/rfc4254#section-6.5) defines the SSH exec request as a single string.
Your local shell removes the outer quotes before the CLI receives the arguments, so inner quoting doesn't survive.

This means a common pattern from interactive shells doesn't behave as you might expect:

```console
# Surprising: prints an empty line, NOT "ready"
coder ssh my-workspace -- bash -c 'echo ready'
```

The local shell strips the single quotes, the CLI receives the arguments `[bash, -c, echo, ready]`, and the agent runs `bash -c echo ready`.
`echo` gets no arguments, and `ready` becomes `$0`.
Plain `ssh my-workspace.coder -- bash -c '...'` behaves the same way.
This is how the SSH protocol works, not a limitation of `coder ssh`.

For commands that need their quoting preserved, use one of these patterns:

**A heredoc on stdin**, recommended for multi-line scripts:

```console
coder ssh my-workspace -- bash <<'EOF'
echo ready
EOF
```

**A script with a single argument**:

```console
coder ssh my-workspace -- /path/to/script.sh
```

**An exit-code-only probe**, when you only need to know whether the command succeeded:

```console
coder ssh my-workspace -- true && echo "agent is reachable"
```

## How SSH sessions count as activity

An open SSH session, from `coder ssh` or from an SSH client that uses your Coder SSH configuration, counts as workspace activity.
While the session is open, Coder extends your workspace's stop time, even if the session is idle.
Close SSH sessions when you finish, so that the workspace can stop on schedule.

A process that you leave running after you disconnect, for example in a detached `tmux` session, doesn't count as activity.
For details, refer to [Activity detection](../workspace-management/workspace-scheduling.md#activity-detection).

## Troubleshooting

### `ssh` can't resolve `my-workspace.coder`

Run `coder config-ssh` to add the Coder block to your SSH configuration.
If you used `--no-wildcard`, run it again after you create or rename a workspace.

### The connection fails after you move the CLI

The SSH configuration runs the `coder` binary from the absolute path it had when you ran `coder config-ssh`.
Run `coder config-ssh` again with the binary at its new location.

### `workspace must be started`

The workspace is stopped, and autostart is turned off for this connection.
Start the workspace, or connect without `--disable-autostart`.

### `File transfer has been disabled.`

Your administrator blocked file transfer tools, such as `scp`, `rsync`, and `sftp`, for this workspace.
Contact your administrator.

### The connection is slow

Check whether you have a direct connection to your workspace, or one that relays through a Coder server:

```sh
coder ping my-workspace
```

To check your local network, run `coder netcheck`.
For more checks, refer to [Troubleshoot workspaces](../troubleshooting.md).

## Learn more

- [`coder ssh` reference](../../reference/cli/ssh.md)
- [`coder config-ssh` reference](../../reference/cli/config-ssh.md)
- [Coder Desktop](./desktop/index.md), which gives every workspace a hostname without SSH configuration
- [Ports and port forwarding](./port-forwarding.md)
