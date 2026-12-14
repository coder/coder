---
title: Monitor Coder
description: Monitor your Coder deployment with logs, metrics, health checks, and alerting best practices.
icon_path: ./images/icons/speed.svg
---

Coder exposes logs, metrics, health checks, connection logs, and notifications so you can monitor the control plane, provisioners, and workspaces with the tools you already use.
Start with the page that matches what you need to watch:

- [Logs](./logs.md): how Coder services write logs to standard error and how to collect them.
- [Deployment metrics](./metrics.md): the Prometheus metrics Coder exposes and how to use them to monitor health.
- [Deployment health](./health-check.md): the health page for your control plane and its dependencies.
- [Connection logs](./connection-logs.md): SSH, app, and agent connections to your workspaces (Premium).
- [Trace workspace connections](./trace-connections.md): correlate client, `coderd`, and agent logs by session ID.
- [Notifications](./notifications/index.md): how Coder sends notifications for deployment events over email and webhooks, including Slack and Microsoft Teams.

## Observability Helm chart

If you run Coder on Kubernetes, the Observability Helm chart deploys Prometheus, Grafana, Alertmanager, and pre-built dashboards that monitor the control plane, provisioners, and workspaces.

![Grafana Dashboard](../../images/admin/monitoring/grafana-dashboard.png)

To install the chart and run its dashboards, visit the [Observability Helm chart repository](https://github.com/coder/observability) on GitHub.
