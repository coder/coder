---
title: Quotas
description: Control resource usage by implementing workspace budgets and credit-based cost management.
state: [premium]
---

Quotas are a mechanism for controlling spend by associating costs with workspace templates and assigning budgets to users.
Users that exceed their budget will be blocked from launching more workspaces until they either delete their other workspaces or get their budget extended.

For example: A template is configured with a cost of 5 credits per day, and the user is granted 15 credits, which can be consumed by both started and stopped workspaces.
This budget limits the user to 3 concurrent workspaces.

Quotas are a Premium feature.
You grant quota allowances to [groups](./groups-roles.md), and Coder calculates each user's budget separately in each [organization](./organizations.md).

## Definitions

- **Credits** is the fundamental unit representing cost in the quota system.
  This integer can be arbitrary, or it can map to your preferred currency.
- **Budget** is the per-user, enforced, upper limit to credit spend.
- **Allowance** is a grant of credits to the budget.

<a id="establishing-costs"></a>

## Establish costs

Templates describe their cost through the `daily_cost` attribute in [`resource_metadata`](https://registry.terraform.io/providers/coder/coder/latest/docs/resources/metadata).
Since costs are associated with resources, an offline workspace might consume less quota than an online workspace.

A common use case is separating costs for a persistent volume and ephemeral compute:

```tf
resource "docker_volume" "home_volume" {
  name = "coder-${data.coder_workspace_owner.me.name}-${data.coder_workspace.me.name}-root"
}

resource "coder_metadata" "home_volume" {
    resource_id = docker_volume.home_volume.id
    daily_cost  = 10
}

resource "docker_container" "workspace" {
  count = data.coder_workspace.me.start_count
  image = "codercom/code-server:latest"
  ...
  volumes {
    container_path = "/home/coder/"
    volume_name    = docker_volume.home_volume.name
    read_only      = false
  }
}

resource "coder_metadata" "workspace" {
    count       = data.coder_workspace.me.start_count
    resource_id = docker_container.workspace.id
    daily_cost  = 20
}
```

When the workspace above is shut down, the `docker_container` and `coder_metadata` both get deleted.
This reduces the cost from 30 credits to 10 credits.

Resources without a `daily_cost` value are considered to cost 0. If the cost was removed on the `docker_volume` above, the template would consume 0 credits when it's offline.
This technique is good for incentivizing users to shut down their unused workspaces and freeing up compute in the cluster.

<a id="establishing-budgets"></a>

## Establish budgets

Each group has a configurable Quota Allowance.
A user's budget is calculated as the sum of their allowances.

![group-settings](../../images/admin/users/quotas/quota-groups.png)

For example:

| Group Name | Quota Allowance |
|------------|-----------------|
| Frontend   | 10              |
| Backend    | 20              |
| Data       | 30              |

<br/>

| Username | Groups            | Effective Budget |
|----------|-------------------|------------------|
| jill     | Frontend, Backend | 30               |
| jack     | Backend, Data     | 50               |
| sam      | Data              | 30               |
| alex     | Frontend          | 10               |

By default, groups are assumed to have a default allowance of 0.

## Quota Enforcement

Coder enforces Quota on workspace start and stop operations.
The workspace build process dynamically calculates costs, so quota violation fails builds as opposed to failing the build-triggering operation.
For example, the Workspace Create Form will never get held up by quota enforcement.

![build-log](../../images/admin/quota-buildlog.png)

## Concurrent builds

When many builds for one user start at once, for example when a schedule autostarts dozens of their workspaces, Coder checks quota for one of those builds at a time.
This holds across all replicas, for each user in each organization.
Builds for different users don't wait for each other.

A build waits up to 2&nbsp;minutes for the quota checks ahead of it.
If it waits longer, the build fails with `timed out waiting for the workspace quota lock`.
The same error appears if the wait is longer than a `statement_timeout` you set for the Coder database user.

To keep a burst for many users from taking every database connection, each replica lets half of its database connections, and at least one, wait for a quota check.
The connection limit is [`--postgres-conn-max-open`](../../reference/cli/server/index.md#--postgres-conn-max-open), 10 by default.
Other builds wait without holding a connection.

### Monitor quota checks

Each replica exports these [Prometheus metrics](../integrations/prometheus.md):

| Metric                                            | Description                                                                                                                                                                                           |
|---------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `coderd_workspace_quota_lock_wait_seconds`        | How long builds waited for the quota checks ahead of them. The `isolation` label is `read_committed`, or `serializable` when you [force serializable quota checks](#force-serializable-quota-checks). |
| `coderd_workspace_quota_lock_wait_timeouts_total` | Builds that failed because they waited too long.                                                                                                                                                      |
| `coderd_workspace_quota_lock_waiters`             | Builds that are waiting now. The `wait` label is `database` for builds that hold a database connection while they wait, and `polling` for builds that don't.                                          |

### Upgrades

If replicas of an earlier version and this version run at the same time, for example during a rolling update, both versions can check quota.
The database makes the quota checks of the earlier version retry instead of admitting builds over a user's budget.
Those retries can still fail builds when many start at once, so avoid running both versions while your schedules autostart workspaces.
Before you upgrade a deployment with more than one replica, refer to [Upgrade best practices](../../install/operate/upgrade/best-practices.md#pre-upgrade-strategy-for-kubernetes-ha-deployments).

### Force serializable quota checks

If quota checks misbehave after an upgrade, you can make a replica check quota the way earlier versions did.
Set `CODER_WORKSPACE_QUOTA_SERIALIZABLE_COMMITS=true`, or pass `--workspace-quota-serializable-commits`, and restart the replica.
Replicas with and without the option can run together.
With the option, concurrent builds for one user retry when they conflict instead of waiting, which costs more database work during large bursts.
The option doesn't appear in `coder server --help`.

## Up next

- [Group Sync](./idp-sync.md)
- [Control plane configuration](../setup/index.md)
