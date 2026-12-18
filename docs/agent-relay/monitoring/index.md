---
title: Monitor Agent Relay
description: Trace sessions and failures with Agent Relay logs and Prometheus metrics.
---

> [!NOTE]
> Agent Relay requires a Premium license.
> To try it, [request a Premium trial](https://coder.com/trial).
> Agent Relay doesn't rename or remove metrics, or change their types, labels, histogram buckets, or meanings, without calling out the change in its release notes.
> Log messages and fields can change between releases, so review your log searches and alerts when you upgrade.

This page is for operators who run Agent Relay and need to answer how many sessions ran, who ran them, and which failed and why.
Use Agent Relay's logs and Prometheus metrics, ingested into your own observability stack:

- **Logs** answer "what happened, in order?"
- **Prometheus metrics** answer "how often, and how long?"

## Logs

Agent Relay writes structured logs to stderr and doesn't write log files.
Your container runtime or log shipper controls retention.

```shell
# Kubernetes
kubectl logs -n coder deploy/coder-agent-relay --since=30m

# Docker
docker logs --since=30m <container>
```

Use JSON logs in production.
The Helm chart defaults to `logFormat: json`.
For Docker, set `logFormat: json` in `config.yaml`.
For a short diagnostic window, set `logLevel: debug`.

A startup failure that occurs before the logger is ready prints as a plain `agent-relay: ...` line, not JSON.
When you parse logs, skip lines that aren't JSON instead of failing on them, as the `jq` example below does.

### Correlation fields

Each JSON log line has `ts`, `level`, `msg`, and a `fields` object.
The correlation fields are inside `fields`, so a log query reads them as `fields.session_id`, for example.

These fields mean the same thing for both providers, so one query works across Claude Code and Grok Build:

| Field            | Meaning                                    | Available                                        |
|------------------|--------------------------------------------|--------------------------------------------------|
| `provider`       | `claude_code` or `cursor`                  | On pool-scoped logs                              |
| `pool`           | The Agent Relay pool name                  | On pool-scoped logs                              |
| `session_id`     | The provider's session or request ID       | Once Agent Relay handles the session             |
| `delivery_id`    | The ID of this delivery or worker attempt  | Once the provider assigns it                     |
| `owner`          | The Coder username of the workspace owner  | After identity resolution                        |
| `owner_id`       | The Coder user UUID of the workspace owner | After identity resolution                        |
| `workspace_id`   | The Coder workspace UUID                   | After Agent Relay creates or finds the workspace |
| `workspace_name` | The Coder workspace name                   | After Agent Relay creates or finds the workspace |

For Claude Code, some log lines carry the session ID only as `session_uuid`, such as the lines that the reaper writes when it fails a session.
To trace a Claude Code session, match both `session_id` and `session_uuid`.

For Claude Code, `client_platform` records where the session started: `web_claude_ai`, `desktop_app`, `ios`, `android`, `claude_code_cli`, `claude_in_slack`, or `unknown`.
Grok Build doesn't report a client platform.

To trace a session, start with `provider`, `pool`, and `session_id`.
After Agent Relay creates the workspace, use `workspace_id` to find the matching build in Coder and the workspace's entry in the [audit log](../../admin/security/audit-logs.md).

For example, to follow one session with `jq`:

```shell
kubectl logs -n coder deploy/coder-agent-relay --since=1h \
  | jq -Rc --arg id '<session-id>' '
      fromjson?
      | select(.fields.session_id == $id or .fields.session_uuid == $id)'
```

The `-R` flag and `fromjson?` skip lines that aren't JSON, such as startup failures.

### What Agent Relay logs don't include

Agent Relay logs its own control plane: queue handling, identity resolution, dispatch, build state, and cleanup.
It doesn't collect conversation transcripts, model output, or the provider CLI's output from inside the workspace.
At the default log level, it doesn't log secrets or work order credentials.

For a failed session, also check:

1. **The `job_error` field** on the log line that starts with `workspace build failed`, for the build's error message.
   Agent Relay deletes a workspace whose build fails, so start here.
1. **Coder workspace build logs** for Terraform, provisioner, image, parameter, and startup failures.
1. **Workspace agent and module logs** for provider runner or worker failures after the workspace starts.
   Agent Relay deletes the workspace, and these logs with it, when the session ends.
   To keep them, ship them from the workspace to an external log service.
1. **The provider's admin views** for queue state that the provider doesn't return to Agent Relay.

### Send logs to a SIEM

To ingest Agent Relay logs into a security information and event management (SIEM) system or another log platform, refer to [Send Agent Relay logs to a SIEM](./siem.md).
It covers the record shape, every field, parsing and scoping rules, and log-based alerts.

## Prometheus metrics

The Helm chart turns metrics on by default on port 2112 and adds the `prometheus.io/scrape`, `prometheus.io/port`, and `prometheus.io/path` pod annotations.
The metrics listener is plain HTTP and also serves `/readyz`, which the Helm chart uses as the readiness probe.
`/readyz` returns `200` once at least one pool has passed verification, and lists any pool that is still verifying or has failed.
For Docker, set `CODER_AGENT_RELAY_PROMETHEUS_ENABLE=true` and `CODER_AGENT_RELAY_PROMETHEUS_ADDRESS=0.0.0.0:2112`.

Metrics are named `agent_relay_<subsystem>_<name>` and labeled by `pool`.
Shared dispatcher, reaper, and pool health metrics also carry a `provider` label.

### Shared metrics

| Metric                                                    | What it tells you                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
|-----------------------------------------------------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `agent_relay_dispatcher_dispatches_total{result}`         | Dispatch outcomes: `created`, `rebuilt`, `skipped_serving`, `skipped_deleting`, `expired`, or `failed`.                                                                                                                                                                                                                                                                                                                                                             |
| `agent_relay_dispatcher_foreign_workspaces_ignored_total` | Workspaces that carry a session's ID but have a different owner, organization, or template, which Agent Relay ignored. Agent Relay's search already filters on all three, so this stays at `0` unless Coder returns a workspace outside the search. The series exists at `0` from startup.                                                                                                                                                                          |
| `agent_relay_dispatcher_claim_to_workspace_built_seconds` | Time from claim to a successful build. Compare it with the pool's build budget or deadline.                                                                                                                                                                                                                                                                                                                                                                         |
| `agent_relay_reaper_workspaces{status}`                   | Workspaces by worker status, updated each sweep. Active sessions are `working` plus `serving`.                                                                                                                                                                                                                                                                                                                                                                      |
| `agent_relay_reaper_verdicts_total{verdict}`              | Reaper decisions: `keep`, `delete`, `failed`, `stuck`, and `delayed`. `stuck` means three delete builds failed in a row and the workspace needs manual cleanup. `delayed` means the reaper decided on `delete` or `failed` and is waiting for the workspace's [reap delay](../configuration.md#--reap-delay) to pass. It counts once per sweep while the reaper waits, not once per workspace. When the delay passes, the workspace counts as `delete` or `failed`. |
| `agent_relay_pool_healthy`                                | `1` if the pool's last verification passed, `0` if it failed or hasn't run yet.                                                                                                                                                                                                                                                                                                                                                                                     |
| `agent_relay_reaper_sweeps_total`                         | Completed reaper sweeps per pool.                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `agent_relay_reaper_sweep_seconds`                        | Histogram of how long one pool's sweep takes.                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `agent_relay_reaper_claim_to_runner_up_seconds`           | Histogram of the time from the workspace build starting to the first sweep that sees a live runner. Quantized to the sweep interval.                                                                                                                                                                                                                                                                                                                                |
| `agent_relay_reaper_claim_to_agent_ready_seconds`         | Histogram of the time from the workspace build starting to the first sweep that sees the workspace agent ready, after its startup scripts finish. Quantized to the sweep interval. A runner that's up before the agent is ready started while startup scripts were still running.                                                                                                                                                                                   |

### Claude Code metrics

| Metric                                                                             | What it tells you                                                                                                                                                                                                     |
|------------------------------------------------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `agent_relay_claude_code_work_orders_claimed_total{client_platform, spawn_reason}` | Work orders Agent Relay claimed from Anthropic, by origin and by why Anthropic offered them: `session_created` or `runner_lost`. If it stays flat while developers start sessions, sessions aren't reaching the pool. |
| `agent_relay_claude_code_work_orders_rejected_total{reason, client_platform}`      | Work orders Agent Relay rejected, by reason and origin.                                                                                                                                                               |
| `agent_relay_claude_code_polls_total{outcome}`                                     | Polls to Anthropic for new sessions, by outcome: `ok` or `error`. An empty poll counts as `ok`.                                                                                                                       |
| `agent_relay_claude_code_last_poll_timestamp_seconds`                              | Unix time of the pool's most recent poll. A value that stops advancing means the pool stopped polling.                                                                                                                |
| `agent_relay_claude_code_nacks_total{retryable, applied}`                          | Sessions Agent Relay handed back to Anthropic. `applied` is `true` or `false` for whether Anthropic accepted the nack, or `error` when the call itself failed.                                                        |
| `agent_relay_claude_code_pool_sessions{state}`                                     | Anthropic's count of the pool's `active` and `pending` sessions, from the latest poll.                                                                                                                                |
| `agent_relay_claude_code_issued_to_claimed_seconds`                                | Histogram of the time from Anthropic issuing a work order to Agent Relay claiming it.                                                                                                                                 |
| `agent_relay_claude_code_queue_wait_seconds{client_platform}`                      | Histogram of the time from Anthropic queueing a session for a runner to Agent Relay claiming it.                                                                                                                      |

### Grok Build metrics

| Metric                                                     | What it tells you                                                                                                                                     |
|------------------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------|
| `agent_relay_cursor_pending_requests`                      | Requests waiting in the pool's queue. A sustained rise means requests aren't being claimed.                                                           |
| `agent_relay_cursor_claims_total`                          | Requests Agent Relay claimed from Grok Build.                                                                                                         |
| `agent_relay_cursor_skips_total{reason}`                   | Requests left unclaimed: `throttle`, or `degraded` when the pool's template failed validation.                                                        |
| `agent_relay_cursor_claim_fails_total{retryable, applied}` | Claims that Agent Relay failed in Grok Build. `applied="error"` means the call itself failed, so the chat waits until Grok Build expires the request. |
| `agent_relay_cursor_requests_rejected_total{reason}`       | Requests that no active Coder user can own: `no_email`, `no_match`, `inactive`, or `dormant`.                                                         |
| `agent_relay_cursor_stream_reconnects_total`               | Reconnects of the event stream to Grok Build. A steady climb usually points to a proxy or network problem.                                            |

Agent Relay doesn't expose a metric for successful Grok Build polls yet.
Use `agent_relay_cursor_pending_requests` and `agent_relay_cursor_stream_reconnects_total` to confirm that a Grok Build pool is live.

### Suggested alerts

- `agent_relay_pool_healthy` at `0` for more than a few minutes.
  A Claude Code pool that stops because Anthropic rejected its environment key stays down until Agent Relay restarts.
- Any increase in `agent_relay_dispatcher_dispatches_total{result="failed"}`.
- Any increase in `agent_relay_reaper_verdicts_total{verdict="stuck"}`, which leaves a workspace for you to clean up.
- Any increase in `agent_relay_dispatcher_foreign_workspaces_ignored_total`, such as `increase(agent_relay_dispatcher_foreign_workspaces_ignored_total[5m]) > 0`.
  It means Coder returned a workspace outside Agent Relay's search, not that someone copied a session's ID, which this alert doesn't detect.
- Any increase in `agent_relay_cursor_claim_fails_total{applied="error"}`, which leaves chats waiting.
- A sustained rise in rejected requests, which usually means developer emails don't match Coder accounts.
- `agent_relay_cursor_pending_requests` above zero for longer than the pool's `dispatch_deadline`.
- `agent_relay_dispatcher_claim_to_workspace_built_seconds` approaching the pool's build budget or deadline.

## Troubleshoot by symptom

To find where a failure happened and how to fix it, refer to [Troubleshoot Agent Relay](../troubleshooting.md).

## Learn more

- [Set up Agent Relay](../setup.md)
- [Send Agent Relay logs to a SIEM](./siem.md)
- [Agent Relay configuration reference](../configuration.md)
- [Audit logs](../../admin/security/audit-logs.md)
- [Coder Prometheus metrics](../../admin/integrations/prometheus.md)
