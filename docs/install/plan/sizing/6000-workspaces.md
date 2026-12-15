---
title: "Reference architecture: up to 6,000 concurrent workspaces"
description: Hardware specifications for Coder deployments that run up to 6,000 concurrent workspaces.
---

This architecture supports up to 6,000 concurrent running workspaces.
It targets enterprises with a large global workforce of technical professionals, or applications that run many workspaces at the same time, such as AI agents.

The recommendations on this page apply to deployments with up to the following limits.
If your needs exceed any of these limits, consider increasing deployment resources or moving to the [next-higher architectural tier](./10000-workspaces.md).
To learn what each limit measures, refer to [Node sizing](./index.md#node-sizing).

| Concurrent running workspaces | Concurrent workspace builds |
|------------------------------:|----------------------------:|
|                         6,000 |                         600 |

**Observability**:
Deploy monitoring solutions to gather Prometheus metrics and visualize them with Grafana to gain detailed insights into infrastructure and application behavior.
This allows operators to respond quickly to incidents and continuously improve the reliability and performance of the platform.

## Hardware recommendations

These recommendations assume a deployment across three regions: `coderd` in the primary region, a workspace proxy in each of the other two regions, and workspaces and provisioners split evenly across all three.
The provisioner replica count is the total across all regions, and the workspace proxy replica count applies to each proxy region.

### Coderd

| vCPU | Memory     | Replicas |
|------|------------|----------|
| 4    | 12&nbsp;GB | 10       |

**Notes**:

- "General purpose" virtual machines, such as N4-series in GCP or M8-series in AWS work well.
- If deploying on Kubernetes:
  - Set CPU request and limit to `4000m`
  - Set Memory request and limit to `12Gi`
- `coderd` does not typically benefit from high performance disks like solid-state drives (SSDs), unless you are co-locating provisioners.
- `coderd` instances should be deployed in the same region as the database.
- Set `CODER_PG_CONN_MAX_OPEN` to `60` and `CODER_PG_CONN_MAX_IDLE` to `30`.
  To learn how to tune these values, refer to [Connection pool tuning](../../validate/scale-coder.md#connection-pool-tuning).

### Workspace Proxies

If you choose to deploy workspaces in multiple geographic regions, provision [Workspace Proxies](../../../admin/networking/workspace-proxies.md) in each region.

| vCPU | Memory     | Replicas |
|------|------------|----------|
| 4    | 12&nbsp;GB | 10       |

**Notes**:

- "General purpose" virtual machines, such as N4-series in GCP or M8-series in AWS work well.
- If deploying on Kubernetes:
  - Set CPU request and limit to `4000m`
  - Set Memory request and limit to `12Gi`
- Workspace Proxies do not typically benefit from high performance disks like SSDs.

### Provisioners

| vCPU | Memory    | Replicas |
|------|-----------|----------|
| 1    | 1&nbsp;GB | 600      |

**Notes**:

- "General purpose" virtual machines, such as N4-series in GCP or M8-series in AWS work well.
- If deploying on Kubernetes:
  - Set CPU request and limit to `1000m`
  - Set Memory request and limit to `1Gi`
- If deploying on virtual machines, stack up to 30 provisioners per machine with a commensurate amount of memory and CPU.
- Provisioners benefit from high performance disks like SSDs.
- [Do not run provisioners on `coderd` nodes](../../operate/provisioners/index.md#disable-built-in-provisioners) at this scale.
- If deploying workspaces to multiple clouds or multiple Kubernetes clusters, divide the provisioner replicas among the clouds or clusters according to expected usage.

### Database

| vCPU | Memory      | Replicas |
|------|-------------|----------|
| 64   | 240&nbsp;GB | 1        |

**Notes**:

- "General purpose" virtual machines, such as the M8-series in AWS work well.
- Deploy in the same region as `coderd`.
- Set `max_connections` to at least 1,200.

### Workspaces

The following resource requirements are for the Coder Workspace Agent, which runs alongside your end users' work, and as such should be interpreted as the _bare minimum_ requirements for a Coder workspace.
Size your workspaces to fit the use case your users will be undertaking.
If in doubt, choose sizes based on the development environments your users are migrating from onto Coder.

| vCPU | Memory      |
|------|-------------|
| 0.1  | 128&nbsp;MB |

## Footnotes for AWS instance types

- For production deployments, we recommend using non-burstable instance types, such as `m5` or `c5`, instead of burstable instances, such as `t3`.
  Burstable instances can experience significant performance degradation once CPU credits are exhausted, leading to poor user experience under sustained load.
