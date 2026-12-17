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
