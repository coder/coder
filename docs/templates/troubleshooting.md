---
title: Troubleshoot templates
description: Troubleshoot common Coder template problems, from failed builds to misconfigured workspaces.
---

Occasionally, you might run into scenarios where a workspace is created, but the agent is either not connected or the [startup script](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script-1) has failed or timed out.

## Agent connection issues

If the agent is not connected, it means the agent or [init script](../../provisionersdk/scripts) has failed on the resource.

```console
$ coder ssh myworkspace
⢄⡱ Waiting for connection from [agent]...
```

While troubleshooting steps vary by resource, here are some general best practices:

- Make sure the resource has `curl` installed (alternatively, `wget` or `busybox`)
- Make sure the resource can `curl` your Coder [access URL](../admin/setup/index.md#access-url)
- Manually connect to the resource and check the agent logs (for example, `kubectl exec`, `docker exec` or AWS console)
  - The Coder agent logs are typically stored in `/tmp/coder-agent.log`
  - The Coder agent startup script logs are typically stored in `/tmp/coder-startup-script.log`
  - The Coder agent shutdown script logs are typically stored in `/tmp/coder-shutdown-script.log`
  - Logs for each `coder_script` resource are typically stored in `/tmp/coder-script-<log_source_id>.log`
- This can also happen if the websockets are not being forwarded correctly when running Coder behind a reverse proxy.
  To configure the proxy, refer to [TLS and reverse proxy](../admin/setup/index.md#tls--reverse-proxy).

## Startup script issues

Depending on the contents of the [startup script](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script-1), and whether or not the [startup script behavior](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script_behavior-1) is set to blocking or non-blocking, you might notice issues related to the startup script.
This section covers common scenarios and how to resolve them.

### Unable to access workspace, startup script is still running

If you're trying to access your workspace and are unable to because the [startup script](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script-1) is still running, it means the [startup script behavior](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script_behavior-1) option is set to blocking or you have enabled the `--wait=yes` option (for example, `coder ssh` or `coder config-ssh`).
In such an event, you can always access the workspace by using the web terminal, or via SSH using the `--wait=no` option.
If the startup script is running longer than it should, or never completing, you can try to [debug the startup script](#debug-the-startup-script) to resolve the issue.
Alternatively, you can try to force the startup script to exit by terminating processes started by it or terminating the startup script itself (on Linux, `ps` and `kill` are useful tools).

For tips on how to write a startup script that doesn't run forever, refer to the [`startup_script`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script-1) section.
For more ways to override the startup script behavior, refer to the [`startup_script_behavior`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script_behavior-1) section.

Template authors can also set the [startup script behavior](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script_behavior-1) option to non-blocking, which will allow users to access the workspace while the startup script is still running.
Note that the workspace must be updated after changing this option.

### Your workspace may be incomplete

If you see a warning that your workspace may be incomplete, it means you should be aware that programs, files, or settings might be missing from your workspace.
This can happen if the [startup script](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script-1) is still running or has exited with a non-zero status (refer to [startup script error](#startup-script-exited-with-an-error)).
No action is necessary, but you might want to [start a new shell session](#session-was-started-before-the-startup-script-finished) after it has completed or check the [startup script logs](#debug-the-startup-script) to see if there are any issues.

### Session was started before the startup script finished

The web terminal might show this message if it was started before the [startup script](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script-1) finished, but the startup script has since finished.
This message can safely be dismissed, however, be aware that your preferred shell or dotfiles might not yet be activated for this shell session.
You can either start a new session or source your dotfiles manually.
Note that starting a new session means that commands running in the terminal will be terminated and you might lose unsaved work.

Examples for activating your preferred shell or sourcing your dotfiles:

- `exec zsh -l`
- `source ~/.bashrc`

### Startup script exited with an error

When the [startup script](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script-1) exits with an error, it means the last command run by the script failed.
When `set -e` is used, this means that any failing command will immediately exit the script and the remaining commands will not be executed.
This also means that [your workspace may be incomplete](#your-workspace-may-be-incomplete).
If you see this error, you can check the [startup script logs](#debug-the-startup-script) to figure out what the issue is.

Common causes for startup script errors:

- A missing command or file
- A command that fails due to missing permissions
- Network issues (for example, unable to reach a server)

<a id="debugging-the-startup-script"></a>

### Debug the startup script

The quickest way to debug the [startup script](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/agent#startup_script-1) is to open the workspace in the Coder dashboard and select **Logs** on the agent (if the logs aren't already visible).
This will show all the output from the script.
Another option is to view the log file inside the workspace (usually `/tmp/coder-startup-script.log`).
If the logs don't indicate what's going on or going wrong, you can increase verbosity by adding `set -x` to the top of the startup script (note that this will show all commands run and might output sensitive information).
Alternatively, you can add `echo` statements to show what's going on.

Here's a short example of an informative startup script:

```sh
echo "Running startup script..."
echo "Run: long-running-command"
/path/to/long-running-command
status=$?
echo "Done: long-running-command, exit status: ${status}"
if [ $status -ne 0 ]; then
  echo "Startup script failed, exiting..."
  exit $status
fi
```

> [!NOTE]
> This script doesn't use `set -x` because it echoes the commands manually.
> This protects against sensitive information being shown in the log.

This script logs each command that it runs and the command's exit status.
If the exit status is non-zero, the command failed and the script exits.
Because the script checks the exit status itself, it doesn't need `set -e` at the top to exit on error.

> [!NOTE]
> If you aren't seeing any logs, check that the `dir` directive points to a valid directory in the file system.

## Slow workspace startup times

If your workspaces are taking longer to start than expected, or longer than desired, you can diagnose which steps have the highest impact in the workspace build timings UI (available in v2.17 and beyond).
Admins can programmatically pull startup times for individual workspace builds using the [build timings API endpoint](../reference/api/builds.md#get-workspace-build-timings-by-id).

Refer to the [guide on optimizing workspace build times](./managing-templates/speed-up-templates.md) to optimize your templates based on this data.

![Workspace build timings UI](../images/admin/templates/troubleshooting/workspace-build-timings-ui.png)

## A workspace fails to start after a template update

A template update can remove an option that existing workspaces use, such as a container image, an IDE version, or a VS Code extension.
Those workspaces can then fail to start, because their saved parameter values no longer match the template.

To choose new parameter values, update the workspace with `--always-prompt`:

```shell
coder update --always-prompt <workspace-name>
```

With `--always-prompt`, `coder update` prompts for every parameter instead of reusing the workspace's saved values.

## Cannot connect to the Docker daemon

If a Docker-based template fails to provision with an error like `Cannot connect to the Docker daemon at unix:///var/run/docker.sock`, the Coder host cannot reach the Docker socket.
Confirm that Docker is installed and running on the host.
If you run Docker through rootless Docker, [Colima](https://colima.run), Podman, or a similar tool, the daemon might expose its socket at a non-default path, so set `DOCKER_HOST` to point at it.
Refer to [Cannot connect to the Docker daemon](../install/server/docker.md#cannot-connect-to-the-docker-daemon) for the full steps.

## Template build errors

Every workspace build and template import runs `terraform init`, `terraform plan`, and, for builds, `terraform apply` on a provisioner.
If a build fails before the agent starts, the cause is in the build log, not in the workspace.

To find the log:

- For a workspace build, open the workspace in the dashboard and view the logs of the failed build.
- For a template version, read the output of `coder templates push`, which streams the import log.
- If you're an admin, list recent jobs with [`coder provisioner jobs list`](../reference/cli/provisioner/jobs/list.md) or open [Provisioner jobs](../install/operate/provisioners/manage-provisioner-jobs.md) in the dashboard.

### Build waits for a provisioner

If no provisioner can run the job, the build stays pending and Coder shows this message:

```text
Your build has been enqueued, but there are no provisioners that accept the required tags. Once a compatible provisioner becomes available, your build will continue. Please contact your administrator.
```

A provisioner runs a job only when it belongs to the same organization and its tags match the job's tags.
To fix a tag mismatch:

1. Compare the requested tags in the message with the tags that [`coder provisioner list`](../reference/cli/provisioner/list.md) shows.
1. Push the template again with tags that a running provisioner accepts, for example `coder templates push --provisioner-tag environment=on_prem`.

`coder templates push` reuses the provisioner tags of the active template version when you don't pass `--provisioner-tag`.
To clear inherited tags, pass `--provisioner-tag="-"`.
Tags that you set with the [`coder_workspace_tags`](./extending-templates/workspace-tags.md) data source don't apply to the template import job, so set the import job's tags with `--provisioner-tag`.

If the message says that provisioners that accept the required tags have not responded for longer than expected, matching provisioners exist but aren't responding.
Ask your administrator to check them.

Coder fails a pending job after 30 minutes when no provisioner that can run it is online and making progress.
Refer to [Automatic job timeouts](../install/operate/provisioners/manage-provisioner-jobs.md#automatic-job-timeouts) and [Provisioner tags](../install/operate/provisioners/index.md#provisioner-tags).

### Terraform init fails

When `terraform init` fails, the build error starts with `initialize terraform:`.
Terraform's own error message is in the build log above it.
Common causes:

- The provisioner can't reach a registry.
  Messages such as `no such host`, `connection refused`, or `i/o timeout` mean the provisioner can't reach the Terraform Registry, the Coder Registry, or your mirror.
  Allow the provisioner to reach them, or configure a mirror as described in [Air-gapped deployments](../install/prepare/airgap.md) and [Mirror the Coder Registry](../install/prepare/registry-mirror.md).
- No provider version is available that matches the template.
  Commit a `.terraform.lock.hcl` file to pin provider versions, and make sure your mirror offers those versions.
  Refer to [Template lock file](./managing-templates/speed-up-templates.md#template-lock-file).
- A module comes from a private Git repository.
  The provisioner needs Git credentials for it.
  Refer to [Private git repository](./extending-templates/modules.md#private-git-repository).

Coder reuses the provider versions that it selected when you imported the template version.
If `terraform init` fails with those versions, the build retries without them and logs this warning:

```text
Retrying terraform init without the provider versions selected when this template version was imported.
```

If the warning appears on every build, push a new template version and update workspaces to it.

If the provisioner log (the Coder server log, for built-in provisioners) warns that `.terraform.lock.hcl was modified during init`, your lock file is missing provider hashes for the provisioner's platform.
Add them with `terraform providers lock` for every platform that your provisioners run on, then push the template again:

```shell
terraform providers lock -platform=linux_amd64 -platform=linux_arm64
```

### Provider credentials are missing

Terraform providers authenticate with the environment of the provisioner that runs the build, not with your local machine or the workspace.
Built-in provisioners run inside the Coder server, so they use the server's environment.
Each external provisioner needs its own credentials.

If the build log shows an authentication or permission error from a cloud provider, check that:

- The credentials exist where the provisioner runs, for example as environment variables or files in the provisioner's container.
- The credentials aren't in environment variables that start with `CODER_`.
  Coder removes `CODER_` variables from the environment before it runs Terraform.
- Every tool that the template runs during the build is installed in the provisioner's image.
  The official Coder image includes Terraform, `bash`, `curl`, `wget`, `git`, `openssl`, and an SSH client, and no cloud command-line tools.

Refer to [Provider authentication](./extending-templates/auth/provider-authentication.md) for how to authenticate the provisioner with each cloud.

### Build is terminated as hung

If a running job sends no updates for 5 minutes, Coder fails it and writes this message to the build log:

```text
Coder: Build has been detected as hung for 5 minutes and will be terminated.
```

One cause is that the provisioner process stopped during the build, for example because its container ran out of memory.
Each provisioner daemon runs one job at a time, and built-in provisioners share the memory of the Coder server.
To fix it:

1. Check whether the provisioner restarted or was terminated during the build.
1. If it ran out of memory, raise its memory limit.
   Refer to [Adjust provisioner CPU/memory](./managing-templates/speed-up-templates.md#adjust-provisioner-cpumemory).
1. If you run several built-in provisioners on each Coder server, lower [`CODER_PROVISIONER_DAEMONS`](../reference/cli/server/index.md#--provisioner-daemons) or move builds to [external provisioners](../install/operate/provisioners/index.md).

For problems with the workspace's own Kubernetes pod, such as a pod that stays pending, is evicted, or is OOMKilled, install [Kubernetes event logs](../admin/integrations/kubernetes-logs.md).
It streams Kubernetes events for the pod into the workspace startup logs.

For more provisioner job states and how to cancel stuck jobs, refer to [Manage provisioner jobs](../install/operate/provisioners/manage-provisioner-jobs.md).

## Azure VM names collide

An Azure Windows virtual machine (VM) can have a computer name of at most 15 characters, and the name can't be only numbers.
A template that shortens workspace and owner names to fit can give two VMs the same computer name, which causes duplicate name errors.

To make collisions unlikely, build `computer_name` from a hash of the owner and workspace names, after a letter prefix so that the name is never only numbers:

```tf
locals {
  name_hash = md5("${data.coder_workspace_owner.me.name}/${data.coder_workspace.me.name}")
  # 2-character prefix + 13 characters of the hash = 15 characters
  computer_name = "ws${substr(local.name_hash, 0, 13)}"
}

resource "azurerm_windows_virtual_machine" "main" {
  # ...
  computer_name = local.computer_name
}
```

## Docker Workspaces on Raspberry Pi OS

### Unable to query ContainerMemory

When you query `ContainerMemory` and encounter the error:

```sh
open /sys/fs/cgroup/memory.max: no such file or directory
```

This error mostly affects Raspberry Pi OS, but might also affect older Debian-based systems as well.

<details><summary>Add cgroup_memory and cgroup_enable to cmdline.txt:</summary>

1. Confirm the list of existing cgroup controllers doesn't include `memory`:

   ```console
   $ cat /sys/fs/cgroup/cgroup.controllers
   cpuset cpu io pids

   $ cat /sys/fs/cgroup/cgroup.subtree_control
   cpuset cpu io pids
   ```

1. Add cgroup entries to `cmdline.txt` in `/boot/firmware` (or `/boot/` on older Pi OS releases):

   ```txt
   cgroup_memory=1 cgroup_enable=memory
   ```

   You can use `sed` to add it to the file for you:

   ```sh
   sudo sed -i '$s/$/ cgroup_memory=1 cgroup_enable=memory/' /boot/firmware/cmdline.txt
   ```

1. Reboot:

   ```sh
   sudo reboot
   ```

1. Confirm that the list of cgroup controllers now includes `memory`:

   ```console
   $ cat /sys/fs/cgroup/cgroup.controllers
   cpuset cpu io memory pids

   $ cat /sys/fs/cgroup/cgroup.subtree_control
   cpuset cpu io memory pids
   ```

Read more about cgroup controllers in [The Linux Kernel](https://docs.kernel.org/admin-guide/cgroup-v2.html#controlling-controllers) documentation.

</details>
