---
title: Troubleshoot workspaces
description: Fix common problems when a Coder workspace won't start, won't connect, or stops unexpectedly.
icon_path: ./images/icons/wrench.svg
---

This page covers the most common workspace problems and how to fix them.
If a fix here doesn't help, [create a support bundle](#create-a-support-bundle) and contact your platform team.

## The workspace won't start

When a build fails, the workspace status is `failed` and the workspace page shows the build log.

1. Read the last lines of the build log on the workspace page.

   Errors from the template, such as a missing image or a cloud quota, appear there.
1. Select **Retry** to run the build again.

   To change parameter values before you retry, open the menu next to **Retry** and select **Retry with build parameters**.
1. If the build fails again, open **More actions** and select **Download logs...** to save the logs for your platform team.

If your deployment has Terraform debug mode enabled, a **Debug** button runs the build again with debug-level Terraform logs.

Other common causes:

- **The template changed and needs new parameter values.**
  Update the workspace and enter the values.
  Refer to [Update a workspace](./workspace-management/update.md).
- **Your organization's quota doesn't cover the workspace.**
  Stop or delete another workspace, or ask your administrator about your quota.
- **The workspace is dormant.**
  Select **Activate** on the workspace page before you start it.
  Refer to [Workspace schedules](./workspace-management/workspace-scheduling.md).

## The workspace is running, but the agent isn't connected

The workspace status is `running` when its resources exist.
You can connect only after the Coder agent inside the workspace connects to Coder and finishes its startup scripts.
The workspace page shows the agent's state in the **Resources** panel, with a warning icon when the agent timed out or a startup script failed.

1. Wait for the startup scripts to finish.

   The agent's startup logs stream on the workspace page while the scripts run.
1. If a startup script failed, read its log on the workspace page or in the [log files](#find-the-workspace-logs).

   A failed script usually means the template or your [dotfiles](./personalize/workspace-dotfiles.md) ran a command that failed.
1. If the agent never connects, restart the workspace.

   Refer to [Start, stop, and restart](./workspace-management/start-stop-restart.md).

To list your workspaces whose agents aren't healthy, use the `healthy:false` filter on the **Workspaces** page or run `coder list --search healthy:false`.

## You can't connect, or the connection is slow or drops

Check the connection between your machine and the workspace with the Coder CLI:

1. Run `coder ping <workspace>`.

   The output shows whether the connection is direct (peer-to-peer) or relayed through a Designated Encrypted Relay for Packets (DERP) server, and the round-trip latency.
   A relayed connection works, but it's slower than a direct one.
1. Run `coder netcheck` to print a report on your machine's network, including which DERP servers it can reach.
1. Run `coder speedtest <workspace>` to measure throughput to the workspace.

Share the output with your platform team if the connection stays relayed or slow.
For how connections work, refer to [Networking](../admin/networking/index.md).

Editor-specific fixes live on each editor's page:

- [VS Code connection timeouts and reconnects](./workspace-access/ides/vscode-based/vscode.md)
- [JetBrains IDEs](./workspace-access/ides/jetbrains/index.md)
- [Coder Desktop](./workspace-access/desktop/index.md)
- [Web terminal](./workspace-access/web-terminal.md)
- [Dev containers](./devcontainers/troubleshooting-dev-containers.md)

## The workspace stopped when you didn't expect it to

Coder stops a workspace automatically for these reasons:

- The autostop timer ran out because Coder detected no activity.
- The template's autostop requirement stopped it during your quiet hours.
- The workspace became dormant after a long time without use.

To see which settings apply and what counts as activity, refer to [Workspace schedules](./workspace-management/workspace-scheduling.md).

Files outside the persistent parts of the workspace don't survive a stop.
To check which directories persist, refer to [Use CLI tools in your workspace](./cli-tools.md).

## Find the workspace logs

The Coder agent writes its logs to the operating system's temporary directory in the workspace, `/tmp` on most Linux images.
The template can change the directory with the `CODER_AGENT_LOG_DIR` environment variable.

| Log                                          | File in the log directory          |
|----------------------------------------------|------------------------------------|
| Agent                                        | `coder-agent.log`                  |
| `startup_script` on the agent                | `coder-startup-script.log`         |
| `shutdown_script` on the agent               | `coder-shutdown-script.log`        |
| Each `coder_script` without its own log path | `coder-script-<log_source_id>.log` |

To save the build and agent logs from the dashboard, open **More actions** on the workspace page and select **Download logs...**.

## Create a support bundle

A support bundle collects logs and diagnostic information about your deployment and one workspace.
Run:

```sh
coder support bundle <workspace>
```

The bundle can contain sensitive information.
Review it before you share it.
For what it contains, refer to [Generate a support bundle](../support/support-bundle.md).

## Learn more

- [How workspaces work](./workspace-lifecycle.md)
- [Troubleshooting dev containers](./devcontainers/troubleshooting-dev-containers.md)
