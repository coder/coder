---
title: Agents and startup
description: Configure the workspace agent, its environment, its startup and shutdown scripts, and what it reports to the dashboard.
---

The workspace agent runs inside each workspace and connects it to Coder.
The pages in this section cover what you configure on the agent in your template: its environment, the scripts it runs when a workspace starts and stops, and the information it reports to the dashboard.

<div class="cards">

- [Environment variables](./environment-variables.md): Inject environment variables into Coder workspaces using the coder_env Terraform resource.
- [Agent metadata](./agent-metadata.md): Display real-time metrics from the workspace agent, such as CPU, memory, and disk usage.
- [Script ordering](./script-ordering.md): Declare startup and shutdown script dependencies in Terraform, including ordering across modules and required outcomes.
- [Workspace startup coordination](./startup-coordination/index.md): Coordinate units of work within startup scripts using experimental coder exp sync commands.
- [Resource monitoring](./resource-monitoring.md): Monitor workspace resource usage and alert on thresholds from the Coder dashboard.
- [Improve agent resiliency](./process-priority.md): Improve workspace agent resiliency by tuning child process CPU and out-of-memory priority.
- [Workspace process logging](./process-logging.md): Log all system-level process activity inside workspaces for security and auditing.

</div>

<a id="running-scripts-on-workspace-lifecycle"></a>

## Run scripts on workspace lifecycle events

The [`coder_script`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/script) resource runs scripts during workspace lifecycle events like startup, stop, or on a scheduled basis.
It provides more control than the `startup_script` field in `coder_agent`.

### When to use coder_script

- **Initialization tasks**:
  Install dependencies, clone repositories, configure services
- **Cleanup tasks**:
  Stop services gracefully on workspace stop
- **Scheduled maintenance**:
  Run periodic tasks on cron schedules
- **Blocking startup**:
  Wait for critical services before allowing user login

### Basic example

```tf
resource "coder_script" "install_dependencies" {
  agent_id           = coder_agent.main.id
  display_name       = "Install Dependencies"
  icon               = "/icon/terminal.svg"
  script             = <<-EOF
    #!/bin/sh
    set -e
    apt-get update
    apt-get install -y git curl
  EOF
  run_on_start       = true
  start_blocks_login = true
}
```

### Key features

- **Lifecycle control**:
  Run on start (`run_on_start`), stop (`run_on_stop`), or cron schedule (`cron`)
- **Login blocking**:
  Use `start_blocks_login = true` to make sure critical setup completes before user access
- **Timeouts**:
  Configure `timeout` for long-running scripts
- **Custom icons**:
  Display meaningful icons with the `icon` parameter
- **Log capture**:
  Script output is automatically captured and visible in the workspace UI

### Advanced patterns

Many [Coder modules](https://registry.coder.com/modules) use `coder_script` internally.
For example:

- [`git-clone`](https://registry.coder.com/modules/coder/git-clone): Clones repositories on startup
- [`dotfiles`](https://registry.coder.com/modules/coder/dotfiles): Applies user dotfiles
- [`code-server`](https://registry.coder.com/modules/coder/code-server): Installs and configures code-server (VS Code in the browser)

You can also reference external script files:

```tf
resource "coder_script" "init_docker" {
  agent_id     = coder_agent.main.id
  display_name = "Initialize Docker"
  script       = file("${path.module}/scripts/init-docker.sh")
  run_on_start = true
}
```

For the complete reference, refer to the [Coder Terraform provider documentation](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/script).
To control the order in which scripts run, refer to [Script ordering](./script-ordering.md).
