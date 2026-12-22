---
title: Upgrade best practices
description: Follow best practices and troubleshooting tips to plan and carry out Coder upgrades.
---

This guide provides best practices for upgrading Coder, along with troubleshooting steps for common issues encountered during upgrades, particularly with database migrations in high availability (HA) deployments.

> [!WARNING]
> Coder does not support zero-downtime upgrades between minor versions.
> An upgrade that crosses a minor version, such as v2.38.x to v2.39.x, runs database migrations.
> Stop every coderd replica running the old version before you start the new version, and plan for downtime while the migrations run.
>
> Patch releases of the same minor version don't include database migrations, so you can apply them with a rolling update.
> Expect clients to reconnect briefly as replicas are replaced.
> For details, refer to [Patch releases](../../../reference/releases.md#patch-releases).

## Before you upgrade

> [!TIP]
> To check your current Coder version, use `coder version` from the CLI, check the bottom-right of the Coder dashboard, or query the `/api/v2/buildinfo` endpoint.
> See the [version command](../../../reference/cli/version.md) for details.

- **Schedule upgrades during off-peak hours.**
  Upgrades can cause a noticeable disruption to the developer experience.
  Plan your maintenance window when the fewest developers are actively using their workspaces.
- **The larger the version jump, the more migrations will run.**
  If you are upgrading across multiple minor versions, expect longer migration times.
- **Upgrade time depends on your deployment.**
  Database size, hardware, and the migrations in each release all affect how long an upgrade takes.
  Most finish in a few minutes, but a migration that rewrites a large table can take much longer.
  To size your maintenance window, time the upgrade against a copy of your production database.
- **Check for known issues affecting your upgrade path.**
  Some version upgrades have known issues that might require a larger maintenance window or additional steps.
  For example, upgrades from v2.26.0 to v2.27.8 might encounter issues with the `api_keys` table.
  Upgrading to v2.26.6 first can help mitigate this.
  Contact [Coder support](../../../support/index.md) for guidance on your specific upgrade path.

### Preview the pending migrations

Run [`coder server migration-preflight-check`](../../../reference/cli/server/migration-preflight-check.md) with the binary of the version you're upgrading to.
The command needs an external PostgreSQL database and doesn't support the built-in one.
Use the same `--postgres-url` and `--postgres-auth` values as `coder server`:

```sh
coder server migration-preflight-check --postgres-url "$CODER_PG_CONNECTION_URL"
```

The command lists each table change of the migrations that version would apply, with the current size and estimated row count of the table:

```txt
Schema: 546 -> 548
Pending migrations: 2

VERSION  MIGRATION                         TABLE                 COLUMN      CHANGE       TABLE SIZE  TABLE ROWS
547      mcp_server_oauth2_revocation_url  mcp_server_configs    -           ALTER TABLE  40 KiB      ~10
548      drop_chat_gateway_key_columns     chat_messages         api_key_id  DROP COLUMN  88 KiB      ~100
548      drop_chat_gateway_key_columns     chat_messages         -           ALTER TABLE  88 KiB      ~100
548      drop_chat_gateway_key_columns     chat_queued_messages  api_key_id  DROP COLUMN  24 KiB      ~20
548      drop_chat_gateway_key_columns     chat_queued_messages  -           ALTER TABLE  24 KiB      ~20

Migration lock: not held
Connected versions: no mismatch
```

`TABLE SIZE` and `TABLE ROWS` show `-` for a table that doesn't exist before the upgrade.
If the command can't read the size of an existing table, it also shows `-` and prints a warning with the reason.

The last two lines report whether another migration holds the migration lock and whether running replicas report different Coder versions.
If another migration holds the lock, the command reports only that:

```txt
Migration lock: held. Another migration may be in progress.
```

The command doesn't change the database or take the migration lock, so you can run it while Coder is running.
When the deployment has [telemetry](../../../admin/setup/telemetry.md) turned on, the command sends a short summary to Coder, including whether the check succeeded and the migration version numbers.

On large tables, the `REWRITE` and `SCAN` changes and data changes such as `UPDATE` take the most time.
When a migration adds a foreign key, PostgreSQL can also read the referenced table to check the key.
The output doesn't show that read.

## Pre-upgrade strategy for Kubernetes HA deployments

Standard Kubernetes rolling updates might fail when exclusive database locks are required because old replicas keep connections open.
For production deployments running multiple replicas (HA), active connections from existing pods can prevent the new pod from acquiring necessary locks.

<a id="recommended-strategy-for-major-upgrades"></a>

### Upgrade to a new minor version

1. **Scale down before upgrading:**
   Before running `helm upgrade`, scale your Coder deployment to zero so that no old pods are connected to the database.

   This causes full downtime until the upgrade completes, but running workspaces keep running.
   In exchange, the upgrade finishes faster and is less likely to fail, because the migrations don't wait for locks held by old pods.

   ```sh
   kubectl scale deployment coder -n <namespace> --replicas=0
   ```

1. **Perform upgrade:**
   Run your standard Helm upgrade command.

   This will bring up a fresh pod that can run migrations without competing for database locks.

1. **Scale back:**
   Once the upgrade is healthy, scale back to your desired replica count.

## Monitor database migrations in the `coderd` logs

Starting with Coder v2.40.0, `coderd` logs database migration progress and outcomes during startup.
You can collect these logs with your existing logging configuration and tools.
For details, refer to [Logs](../../../admin/monitoring/logs.md).

After the upgraded pods start, filter the logs by the `migrations` logger:

```sh
kubectl logs -l app.kubernetes.io/name=coder -n <namespace> --prefix --tail=-1 -f | grep 'migrations:'
```

If you write JSON logs to `/dev/stderr` with [`CODER_LOGGING_JSON`](../../../reference/cli/server/index.md#--log-json), filter on the logger name:

```sh
kubectl logs -l app.kubernetes.io/name=coder -n <namespace> --tail=-1 -f | jq -R 'fromjson? | select(.logger_names == ["migrations"])'
```

### Migration progress

The following table lists the migration progress messages and their meaning:

| Message                                      | Description                                                                |
|----------------------------------------------|----------------------------------------------------------------------------|
| `database migration required`                | Migrations are pending.                                                    |
| `applying database migration`                | A migration has started.                                                   |
| `database migration applied, pending commit` | A migration has finished but hasn't committed.                             |
| `still applying database migration`          | A migration is still in progress.                                          |
| `still waiting for database migration lock`  | Coder is waiting for another Coder instance to release the migration lock. |

Coder logs `still applying database migration` and `still waiting for database migration lock` every 10&nbsp;seconds until the migration or the lock wait ends.
Each message has a `state` field with one of three values:

- `running`: The migration is running.
- `waiting_on_lock`: A database lock is delaying the migration.
  The `blocked_by` field lists the PostgreSQL process IDs of the sessions blocking it.
- `unknown`: Coder couldn't read the migration's state from PostgreSQL.

To clear locks held by old pods, refer to [Workaround steps](#workaround-steps).

### Migration outcomes

Look for log messages with `status=success` or `status=failure`.
In JSON logs, `status` is in the `fields` object.

| Message                                                       | Description                                                                  |
|---------------------------------------------------------------|------------------------------------------------------------------------------|
| `committed database migrations`                               | All pending migrations committed successfully.                               |
| `database migration outcome: no change`                       | The database schema is up to date. Logged only at the debug level.           |
| `migration failed, transaction rolled back, no changes saved` | The migrations rolled back.                                                  |
| `gave up waiting for database migration lock`                 | Coder timed out waiting for the migration lock.                              |
| `database migration commit outcome unknown`                   | Coder couldn't determine whether the migrations committed.                   |
| `committed database migrations before failure`                | The migrations committed and the schema is upgraded, but Coder got an error. |
| `database schema is dirty`                                    | A migration is recorded as incomplete.                                       |
| `database migration failed before it started`                 | The migration run failed before applying any migrations.                     |

If the outcome line shows `status=failure`, read its `error` field.
To recover, refer to [Recover from failed database migrations](#recover-from-failed-database-migrations).

## Kubernetes liveness probes and long-running migrations

Liveness probes can cause pods to be killed during long-running database migrations, because `coderd` doesn't respond to `/healthz` until the migrations finish.
Starting with Coder v2.30.0, liveness probes are *disabled by default* in the Helm chart.

This change was made because:

- Liveness probes can kill pods during legitimate long-running migrations
- If a Coder pod becomes unresponsive (due to a deadlock, and so on), it's better to investigate the issue rather than have Kubernetes silently restart the pod

If you have enabled liveness probes in your deployment and observe pods restarting with `CrashLoopBackOff` during an upgrade, the liveness probe might be killing the pod prematurely.

<a id="diagnosing-liveness-probe-issues"></a>

### Diagnose liveness probe issues

To confirm whether Kubernetes is killing pods due to liveness probe failures, check the Kubernetes events and pod logs:

```sh
# Check events for the Coder deployment
kubectl get events --field-selector involvedObject.name=coder -n <namespace>

# Check pod logs for migration progress
kubectl logs -l app.kubernetes.io/name=coder -n <namespace> --previous
```

Look for events indicating `Liveness probe failed` or `Container coder failed liveness probe, will be restarted`.

### Recommended approach

If you have liveness probes enabled and experience issues during upgrades, disable them before upgrading:

```sh
kubectl edit deployment coder -n <namespace>
```

Remove the `livenessProbe` section entirely, then proceed with the upgrade.

> [!NOTE]
> For versions prior to v2.30.0, liveness probes were enabled by default.
> You can disable them by editing the Deployment directly with `kubectl edit deployment coder -n <namespace>` or by using a ConfigMap override.
> See the [Helm chart values](https://artifacthub.io/packages/helm/coder-v2/coder?modal=values&path=coder.livenessProbe) for configuration options available in v2.30.0+.

### Workaround steps

1. **Remove or adjust liveness probes:**
   Temporarily remove the `livenessProbe` from your Deployment configuration to prevent Kubernetes from restarting the pod during migrations.

1. **Find the sessions blocking the migration:**
   In PostgreSQL, look up the process IDs from the `blocked_by` field, separated by commas:

   ```sql
   SELECT pid, application_name, client_addr
   FROM pg_stat_activity
   WHERE pid IN (<blocked_by process IDs>);
   ```

   If `client_addr` is the IP address of an old pod, that pod is blocking the migration.

1. **Isolate the migration:**
   If an old pod is blocking the migration, scale the deployment to zero to stop every old pod:

   ```sh
   kubectl scale deployment coder -n <namespace> --replicas=0
   ```

   After the old pods stop, scale it to one replica, so a single new pod runs the migrations:

   ```sh
   kubectl scale deployment coder -n <namespace> --replicas=1
   ```

   Do not run `helm upgrade` again.
   The Deployment already uses the new version, and `helm upgrade` restores the liveness probe if your Helm values enable it.
   Once the pod is healthy, scale back to your desired replica count.

1. **Clear database locks:**
   Monitor database activity.

   If the migration remains blocked by locks despite scaling down, you might need to manually terminate existing connections.
   See [Recover from failed database migrations](#recover-from-failed-database-migrations) below for instructions.

<a id="recovering-from-failed-database-migrations"></a>

## Recover from failed database migrations

If an upgrade gets stuck in a restart loop due to database locks:

1. **Scale to zero:**
   Scale the Coder deployment to 0 to stop all application activity.

   ```sh
   kubectl scale deployment coder -n <namespace> --replicas=0
   ```

1. **Clear connections:**
   Terminate existing connections to the Coder database to release any lingering locks.

   This PostgreSQL command drops all active connections to the database:

   > [!CAUTION]
   > This command is intrusive and should be used as a last resort.
   > Contact [Coder support](../../../support/index.md) before running destructive database commands in production.
   > SQL commands might vary depending on your PostgreSQL version and configuration.

   ```sql
   SELECT pg_terminate_backend(pid)
   FROM pg_stat_activity
   WHERE datname = 'coder'
   AND pid <> pg_backend_pid();
   ```

1. **Check schema migrations:**
   Verify the level of upgrade and check if `dirty` is true.

   If this has progressed, this now indicates your current Coder installation state.

   > [!NOTE]
   > The SQL commands below are for informational purposes.
   > If you are unsure about querying your database directly, contact [Coder support](../../../support/index.md) for assistance.

   ```sql
   SELECT * FROM schema_migrations;
   ```

1. **Make sure the image version matches:**
   Confirm the Deployment image version (old or new) matches the database migration state found in step 3.

   Match your tag in the [migrations directory](../../../../coderd/database/migrations) to the value in the `schema_migrations` output.

1. **Resume the upgrade:**
   Follow the [pre-upgrade strategy](#upgrade-to-a-new-minor-version) to scale back up and continue the upgrade process.

## When to contact support

If you encounter any of the following issues, contact [Coder support](../../../support/index.md):

- The [migration outcome](#migration-outcomes) is a failure
- [Migration progress](#migration-progress) still shows a lock wait after you follow the [workaround steps](#workaround-steps)
- [Migration progress](#migration-progress) shows a migration running without a lock wait while PostgreSQL is near its CPU, memory, or disk I/O limits
- Resource consumption issues (excessive memory, CPU, or out-of-memory (OOM) kills) during upgrades
- Any other upgrade problems not covered by this documentation

When contacting support, collect and provide:

- `coderd` logs with details on the stages where the upgrade stalled
- PostgreSQL logs if available
- The Coder versions involved (source and target)
- Your deployment configuration (number of replicas, resource limits)
