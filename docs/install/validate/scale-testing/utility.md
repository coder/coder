---
title: Scale tests and utilities
description: Use Coder's built-in scale-testing utility to benchmark and load-test your deployment.
---

We scale-test Coder with a built-in utility that can be used in your environment for insights into how Coder scales with your infrastructure.
For scale-testing Kubernetes clusters we recommend that you install and use the dedicated Coder template, [scaletest-runner](../../../../scaletest/templates/scaletest-runner).

Learn more about [Coder’s architecture](../../plan/architecture.md) and our [scale-testing methodology](../scale-testing.md).

For more information about scaling, see our [Coder scaling best practices](../scale-coder.md).

## Recent scale tests

The information in this doc is for reference purposes only, and is not intended to be used as guidelines for infrastructure sizing.

Review the [Reference Architectures](../../plan/sizing/index.md#node-sizing) for hardware sizing recommendations.

| Environment      | Coder CPU    | Coder RAM  | Coder Replicas | Database          | Users | Concurrent builds | Concurrent connections (Terminal/SSH) | Coder Version | Last tested  |
|------------------|--------------|------------|----------------|-------------------|-------|-------------------|---------------------------------------|---------------|--------------|
| Kubernetes (GKE) | 3&nbsp;cores | 12&nbsp;GB | 1              | db-f1-micro       | 200   | 3                 | 200 simulated                         | `v0.24.1`     | Jun 26, 2023 |
| Kubernetes (GKE) | 4&nbsp;cores | 8&nbsp;GB  | 1              | db-custom-1-3840  | 1500  | 20                | 1,500 simulated                       | `v0.24.1`     | Jun 27, 2023 |
| Kubernetes (GKE) | 2&nbsp;cores | 4&nbsp;GB  | 1              | db-custom-1-3840  | 500   | 20                | 500 simulated                         | `v0.27.2`     | Jul 27, 2023 |
| Kubernetes (GKE) | 2&nbsp;cores | 8&nbsp;GB  | 2              | db-custom-2-7680  | 1000  | 20                | 1000 simulated                        | `v2.2.1`      | Oct 9, 2023  |
| Kubernetes (GKE) | 4&nbsp;cores | 16&nbsp;GB | 2              | db-custom-8-30720 | 2000  | 50                | 2000 simulated                        | `v2.8.4`      | Feb 28, 2024 |
| Kubernetes (GKE) | 2&nbsp;cores | 4&nbsp;GB  | 2              | db-custom-2-7680  | 1000  | 50                | 1000 simulated                        | `v2.10.2`     | Apr 26, 2024 |

> [!NOTE]
> A simulated connection reads and writes random data at 40&nbsp;KB/s per connection.

## Scale testing utility

Since Coder's performance is highly dependent on the templates and workflows you support, you might want to use our internal scale testing utility against your own environments.

> [!IMPORTANT]
> This utility is experimental.
>
> It is not subject to any compatibility guarantees and might cause interruptions for your users.
> To avoid potential outages and orphaned resources, we recommend that you run scale tests on a secondary "staging" environment or a dedicated Kubernetes playground cluster.
>
> Run it against a production environment at your own risk.

### Create workspaces

The following command will provision a number of Coder workspaces using the specified template and extra parameters:

```sh
coder exp scaletest create-workspaces \
        --retry 5 \
        --count "${SCALETEST_PARAM_NUM_WORKSPACES}" \
        --template "${SCALETEST_PARAM_TEMPLATE}" \
        --concurrency "${SCALETEST_PARAM_CREATE_CONCURRENCY}" \
        --timeout 5h \
        --job-timeout 5h \
        --no-cleanup \
        --output json:"${SCALETEST_RESULTS_DIR}/create-workspaces.json"
```

The command does the following:

1. Create `${SCALETEST_PARAM_NUM_WORKSPACES}` workspaces concurrently (concurrency level: `${SCALETEST_PARAM_CREATE_CONCURRENCY}`) using the template `${SCALETEST_PARAM_TEMPLATE}`.
1. Leave workspaces running to use in next steps (`--no-cleanup` option).
1. Store provisioning results in JSON format.
1. If you don't want the creation process to be interrupted by any errors, use the `--retry 5` flag.

For more built-in `scaletest` options, use the `--help` flag:

```sh
coder exp scaletest create-workspaces --help
```

### Traffic Generation

Given an existing set of workspaces created previously with `create-workspaces`, the following command will generate traffic similar to that of Coder's Web Terminal against those workspaces.

```sh
# Produce load at about 1000MB/s (25MB/40ms).
coder exp scaletest workspace-traffic \
    --template "${SCALETEST_PARAM_GREEDY_AGENT_TEMPLATE}" \
    --bytes-per-tick $((1024 * 1024 * 25)) \
    --tick-interval 40ms \
    --timeout "$((delay))s" \
    --job-timeout "$((delay))s" \
    --scaletest-prometheus-address 0.0.0.0:21113 \
    --target-workspaces "0:100" \
    --trace=false \
  --output json:"${SCALETEST_RESULTS_DIR}/traffic-${type}-greedy-agent.json"
```

Traffic generation can be parametrized:

1. Send `bytes-per-tick` every `tick-interval`.
1. Enable tracing for performance debugging.
1. Target a range of workspaces with `--target-workspaces 0:100`.
1. For dashboard traffic: Target a range of users with `--target-users 0:100`.
1. Store provisioning results in JSON format.
1. Expose a dedicated Prometheus address (`--scaletest-prometheus-address`) for scaletest-specific metrics.

The `workspace-traffic` supports also other modes - SSH traffic, workspace app:

1. For SSH traffic: Use `--ssh` flag to generate SSH traffic instead of Web Terminal.
1. For workspace app traffic: Use `--app [wsdi|wsec|wsra]` flag to select app behavior.

   - `wsdi`: WebSocket discard
   - `wsec`: WebSocket echo
   - `wsra`: WebSocket read

#### Ramp up connections

With `--concurrency 0`, `workspace-traffic` connects to every target workspace at the same time.
To spread the connection starts over a period, add `--ramp-up` with a duration:

```sh
coder exp scaletest workspace-traffic \
    --template "${SCALETEST_PARAM_TEMPLATE}" \
    --target-workspaces "0:100" \
    --concurrency 0 \
    --ramp-up 5m \
    --timeout 30m \
    --job-timeout 30m
```

`--ramp-up` delays each connection by an equal share of the duration.
In this example, the 100 connections start 3&nbsp;seconds apart, and the last one starts 4&nbsp;minutes and 57&nbsp;seconds into the test.

The ramp-up counts against the test window.
Every connection stops when `--timeout` ends, or earlier if its `--job-timeout` ends first, so a connection that starts later sends traffic for less time.

The command rejects `--ramp-up` unless you also set `--concurrency 0`.
The ramp-up must be shorter than `--timeout`, and shorter than `--job-timeout` unless you set `--job-timeout 0`.

#### Traffic generator diagnostics

The generator serves its metrics on the `--scaletest-prometheus-address` address, `0.0.0.0:21112` by default.
By default, `workspace-traffic` aggregates its byte, error, and latency metrics, such as `coderd_scaletest_bytes_read_total` and `coderd_scaletest_read_latency_seconds`, across all workspaces.
For small runs, add `--per-workspace-metrics` to label those metrics by `username`, `workspace_name`, and `agent_name`.

The generator also reports connection metrics, aggregated across all workspaces and labeled by connection `method` (`web_terminal`, `ssh`, or `app`):

| Metric                                                                    | Description                                                            |
|---------------------------------------------------------------------------|------------------------------------------------------------------------|
| `coderd_scaletest_workspace_traffic_connection_attempts_total`            | Connection attempts.                                                   |
| `coderd_scaletest_workspace_traffic_connections_established_total`        | Connections established.                                               |
| `coderd_scaletest_workspace_traffic_connections_active`                   | Established connections that are still open.                           |
| `coderd_scaletest_workspace_traffic_connection_failures_total`            | Failed connection attempts, also labeled by failure `reason`.          |
| `coderd_scaletest_workspace_traffic_connection_handshake_latency_seconds` | Time to establish a connection, in histogram buckets up to 120&nbsp;s. |

The `reason` label is one of `canceled`, `timeout`, `auth`, `http_4xx`, `http_5xx`, `http_other`, `network`, or `other`.
`auth` counts HTTP 401 and 403 responses, and `http_4xx` counts the other 4xx responses.

To monitor the generator process itself, the same address serves Go runtime and process metrics, and these metrics:

- `coderd_scaletest_log_buffer_bytes`: test log bytes the generator holds in memory.
- `coderd_scaletest_log_discarded_bytes_total`: test log bytes the generator dropped because a run exceeded its log limit.
- `coderd_scaletest_scrape_duration_seconds`: time to serve each scrape, reported on the next scrape.

To profile a generator, add `--pprof-port 6060`.
Profiling is off by default.
The generator listens only on `127.0.0.1` and serves CPU profiles at `/debug/pprof/profile` and heap profiles at `/debug/pprof/heap`.

When you run several generators, confirm in Prometheus that `up` is `1` for each generator's `--scaletest-prometheus-address` target before you interpret traffic totals.
A target that Prometheus can't scrape is missing from the totals.

### Progress and results

While a scale test runs, commands that run test jobs, such as `create-workspaces`, `workspace-traffic`, and `cleanup`, write progress to stderr:

- Every 10&nbsp;seconds, a progress line reports how many runs are done, passed, failed, and still running, and how many log bytes the command retained and dropped.
- Each failed run gets a line with the first line of its error, up to 5 failure lines every 10&nbsp;seconds.
  The next progress line reports how many failure lines the command suppressed.
- When the runs finish, a final line reports the totals.

The text results, written by the default `--output text`, group failed runs of the same test whose errors differ only by UUIDs or numbers.
HTTP status codes still separate groups.
The text results print up to 10 groups, largest first, each with an example error and its logs.
For every run's result and full error, add `--output json:<path>`.

Each run keeps the first 4&nbsp;KiB and the last 28&nbsp;KiB of its logs.
When a run logs more, a marker in its logs reports how many bytes the command truncated, and the JSON results report the same count in `logs_dropped_bytes`.

### Cleanup

The scaletest utility will attempt to clean up all workspaces it creates.
If you wish to clean up all workspaces, you can run the following command:

```sh
coder exp scaletest cleanup \
    --cleanup-job-timeout 2h \
    --cleanup-timeout 15m
```

This will delete all workspaces and users with the prefix `scaletest-`.

## Scale testing template

Consider using a dedicated [scaletest-runner](../../../../scaletest/templates/scaletest-runner) template alongside the CLI utility for testing large-scale Kubernetes clusters.

The template deploys a main workspace with scripts used to orchestrate Coder, creating workspaces, generating workspace traffic, or load-testing workspace apps.

### Parameters

The _scaletest-runner_ offers the following configuration options:

- Workspace size selection: minimal/small/medium/large (_default_: minimal, which contains just enough resources for a Coder agent to run without additional workloads)
- Number of workspaces
- Wait duration between scenarios or staggered approach

The template exposes parameters to control the traffic dimensions for SSH connections, workspace apps, and dashboard tests:

- Traffic duration of the load test scenario
- Traffic percentage of targeted workspaces
- Bytes per tick and tick interval
- _For workspace apps_: modes (echo, read random data, or write and discard)

Scale testing concurrency can be controlled with the following parameters:

- Enable parallel scenarios - interleave different traffic patterns (SSH, workspace apps, dashboard traffic, and so on)
- Workspace creation concurrency level (_default_: 10)
- Job concurrency level - generate workspace traffic using multiple jobs (_default_: 0)
- Cleanup concurrency level

### Kubernetes cluster

It is recommended to learn how to operate the _scaletest-runner_ before running it against the staging cluster (or production at your own risk).
Coder provides different [workspace configurations](../../../../scaletest/templates) that operators can deploy depending on the traffic projections.

There are a few cluster options available:

| Workspace size | vCPU | Memory | Persisted storage | Details                                               |
|----------------|------|--------|-------------------|-------------------------------------------------------|
| minimal        | 1    | 2 Gi   | None              |                                                       |
| small          | 1    | 1 Gi   | None              |                                                       |
| medium         | 2    | 2 Gi   | None              | Medium-sized cluster offers the greedy agent variant. |
| large          | 4    | 4 Gi   | None              |                                                       |

Note: Review the selected cluster template and edit the node affinity to match your setup.

#### Greedy agent

The greedy agent variant is a template modification that makes the Coder agent transmit large metadata (size: 4K) while reporting stats.
The transmission of large chunks puts extra overhead on `coderd` instances and agents when handling and storing the data.

Use this template variant to verify limits of the cluster performance.

### Observability

During scale tests, operators can monitor progress using a Grafana dashboard.
Coder offers a comprehensive overview [dashboard](../../../../scaletest/scaletest_dashboard.json) that can seamlessly integrate into the internal Grafana deployment.

This dashboard provides insights into various aspects, including:

- Utilization of resources within the Coder control plane (CPU, memory, pods)
- Database performance metrics (CPU, memory, I/O, connections, queries)
- `coderd` API performance (requests, latency, error rate)
- Resource consumption within Coder workspaces (CPU, memory, network usage)
- Internal metrics related to provisioner jobs

Note: Database metrics are disabled by default and can be enabled by setting the environment variable `CODER_PROMETHEUS_COLLECT_DB_METRICS` to `true`.

It is highly recommended to deploy a solution for centralized log collection and aggregation.
The presence of error logs might indicate an underscaled deployment of Coder, necessitating action from operators.

## Autoscaling

We generally do not recommend using an autoscaler that modifies the number of `coderd` replicas.
In particular, scale down events can cause interruptions for a large number of users.

`coderd` is different from a simple request-response HTTP service in that it services long-lived connections whenever it proxies HTTP applications like IDEs or terminals that rely on websockets, or when it relays tunneled connections to workspaces.
Loss of a `coderd` replica will drop these long-lived connections and interrupt users.
For example, if you have 4 `coderd` replicas behind a load balancer, and an autoscaler decides to reduce it to 3, roughly 25% of the connections will drop.
An even larger proportion of users could be affected if they use applications that use more than one websocket.

The severity of the interruption varies by application.
Coder's web terminal, for example, will reconnect to the same session and continue.
So, this should not be interpreted as saying `coderd` replicas should never be taken down for any reason.

We recommend you plan to run enough `coderd` replicas to comfortably meet your weekly high-water-mark load, and monitor `coderd` peak CPU & memory utilization over the long term, reevaluating periodically.
When scaling down (or performing upgrades), schedule these outside normal working hours to minimize user interruptions.

### A note for Kubernetes users

When running on Kubernetes on cloud infrastructure (that is, not bare metal), many operators choose to employ a _cluster_ autoscaler that adds and removes Kubernetes _nodes_ according to load.
Coder can coexist with such cluster autoscalers, but we recommend you take steps to prevent the autoscaler from evicting `coderd` pods, as an eviction will cause the same interruptions as described above.
For example, if you are using the [Kubernetes cluster autoscaler](https://kubernetes.io/docs/reference/labels-annotations-taints/#cluster-autoscaler-kubernetes-io-safe-to-evict), you might want to set `cluster-autoscaler.kubernetes.io/safe-to-evict: "false"` as an annotation on the `coderd` deployment.

## Troubleshooting

If a load test fails or if you are experiencing performance issues during day-to-day use, you can leverage Coder's [Prometheus metrics](../../../admin/integrations/prometheus.md) to identify bottlenecks during scale tests.
Additionally, you can use your existing cloud monitoring stack to measure load, view server logs, and so on.
