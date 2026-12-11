---
title: External provisioners
description: Run external provisioner daemons to isolate builds and scale workspace provisioning.
icon_path: ./images/icons/key.svg
state: [premium]
---

By default, the control plane runs [built-in provisioner daemons](../../../reference/cli/server/index.md#--provisioner-daemons), which execute `terraform` during workspace and template builds.
However, there are often benefits to running external provisioner daemons:

- **Secure build environments:**
  Run build jobs in isolated containers, preventing malicious templates from gaining sh access to the Coder host.

- **Isolate APIs:**
  Deploy provisioners in isolated environments (on-prem, AWS, Azure) instead of exposing APIs (Docker, Kubernetes, VMware) to the control plane.
  See [Provider Authentication](../../../templates/extending-templates/provider-authentication.md) for more details.

- **Isolate secrets**:
  Keep Coder unaware of cloud secrets, manage/rotate secrets on provisioner servers.

- **Reduce control plane load**:
  External provisioners reduce load and build queue times from the control plane.
  See [Scaling Coder](../../validate/scale-testing.md) for more details.

Each provisioner runs a single [concurrent workspace build](../../validate/scale-testing.md#control-plane-provisionerd).
For example, running 30 provisioner containers will allow 30 users to start workspaces at the same time.

Provisioners are started with the [`coder provisioner start`](../../../reference/cli/provisioner/start.md) command in the [full Coder binary](https://coder.com/downloads).
Keep reading to learn how to start provisioners via Docker, Kubernetes, Systemd, and so on.

You can use the dashboard, CLI, or API to [manage provisioners](./manage-provisioner-jobs.md).

## Authentication

The provisioner daemon must authenticate with your Coder deployment.

<div class="tabs">

## Scoped Key (Recommended)

We recommend creating finely-scoped keys for provisioners.
Keys are scoped to an organization, and optionally to a specific set of tags.

1. Use `coder provisioner` to create the key:

   - To create a key for an organization that will match untagged jobs:

     ```sh
     coder provisioner keys create my-key \
       --org default

     Successfully created provisioner key   my-key! Save this authentication token, it   will not be shown    again.

     <key omitted>
     ```

   - To restrict the provisioner to jobs with specific tags:

     ```sh
     coder provisioner keys create kubernetes-key \
       --org default \
       --tag environment=kubernetes

     Successfully created provisioner key kubernetes-key! Save this    authentication token, it will not be    shown again.

     <key omitted>
     ```

1. Start the provisioner with the specified key:

   ```sh
   export CODER_URL=https://<your-coder-url>
   export CODER_PROVISIONER_DAEMON_KEY=<key>
   coder provisioner start
   ```

Keep reading to see instructions for running provisioners on Kubernetes, Docker, and so on.

## User Tokens

A user account with the role `Template Admin` or `Owner` can start provisioners using their user account.
This can be beneficial if you are running provisioners via [automation](../../../reference/index.md).

```sh
coder login https://<your-coder-url>
coder provisioner start
```

To start a provisioner with specific tags:

```sh
coder login https://<your-coder-url>
coder provisioner start \
  --tag environment=kubernetes
```

Note: Any user can start [user-scoped provisioners](#user-scoped-provisioners), but this will also require a template on your deployment with the corresponding tags.

## Global PSK (Not Recommended)

We do not recommend using global pre-shared key (PSK).

Global pre-shared keys (PSK) make it difficult to rotate keys or isolate provisioners.

A deployment-wide PSK can be used to authenticate any provisioner.
To use a global PSK, set a [provisioner daemon pre-shared key (PSK)](../../../reference/cli/server/index.md#--provisioner-daemon-psk) on the control plane.

Next, start the provisioner:

```sh
coder provisioner start --psk <your-psk>
```

</div>

## Provisioner Tags

You can use **provisioner tags** to control which provisioners can pick up build jobs from templates (and corresponding workspaces) with matching explicit tags.

Provisioners have two implicit tags: `scope` and `owner`.
Coder sets these tags automatically.

- Organization-scoped provisioners always have the implicit tags `scope=organization owner=""`
- User-scoped provisioners always have the implicit tags `scope=user owner=<uuid>`

For example:

```sh
# Start a provisioner with the explicit tags
# environment=on_prem and datacenter=chicago
coder provisioner start \
  --tag environment=on_prem \
  --tag datacenter=chicago

# In another terminal, create/push
# a template that requires the explicit
# tag environment=on_prem
coder templates push on-prem \
  --provisioner-tag environment=on_prem

# Or, match the provisioner's explicit tags exactly
coder templates push on-prem-chicago \
  --provisioner-tag environment=on_prem \
  --provisioner-tag datacenter=chicago
```

This can also be done in the UI when building a template:

![template tags](../../../images/admin/provisioner-tags.png)

Alternatively, a template can target a provisioner via [workspace tags](../../../../examples/workspace-tags) inside the Terraform.
See the [workspace tags documentation](../../../templates/extending-templates/workspace-tags.md) for more information.

> [!NOTE]
> Workspace tags defined with the `coder_workspace_tags` data source template **do not** automatically apply to the template import job!
> You might need to specify the desired tags when importing the template.

A provisioner can run a build job when the provisioner accepts the [job type](#provisioner-job-types) and one of the following is true:

1. A job with no explicit tags can only be run on a provisioner with no explicit tags.

   This way you can introduce tagging into your deployment without disrupting existing provisioners and jobs.
1. If a job has any explicit tags, it can only run on a provisioner with those explicit tags.

   The provisioner could have additional tags.

The external provisioner in the above example can run build jobs in the same organization with tags:

- `environment=on_prem`
- `datacenter=chicago`
- `environment=on_prem datacenter=chicago`

However, it will not pick up any build jobs that do not have either of the `environment` or `datacenter` tags set.
It will also not pick up any build jobs from templates with the tag `scope=user` set, or build jobs from templates in different organizations.

> [!NOTE]
> If you only run tagged provisioners, you will need to specify a set of tags that matches at least one provisioner for _all_ template import jobs and workspace build jobs.
>
> You might wish to run at least one additional provisioner with no additional tags so that provisioner jobs with no additional tags defined will be picked up instead of potentially remaining in the Pending state indefinitely.

This is illustrated in the below table:

| Provisioner Tags                                                  | Job Tags                                                         | Same Org | Can Run Job? |
|-------------------------------------------------------------------|------------------------------------------------------------------|----------|--------------|
| scope=organization owner=                                         | scope=organization owner=                                        | ✅        | ✅            |
| scope=organization owner= environment=on-prem                     | scope=organization owner= environment=on-prem                    | ✅        | ✅            |
| scope=organization owner= environment=on-prem datacenter=chicago  | scope=organization owner= environment=on-prem                    | ✅        | ✅            |
| scope=organization owner= environment=on-prem datacenter=chicago  | scope=organization owner= environment=on-prem datacenter=chicago | ✅        | ✅            |
| scope=user owner=aaa                                              | scope=user owner=aaa                                             | ✅        | ✅            |
| scope=user owner=aaa environment=on-prem                          | scope=user owner=aaa                                             | ✅        | ✅            |
| scope=user owner=aaa environment=on-prem                          | scope=user owner=aaa environment=on-prem                         | ✅        | ✅            |
| scope=user owner=aaa environment=on-prem datacenter=chicago       | scope=user owner=aaa environment=on-prem                         | ✅        | ✅            |
| scope=user owner=aaa environment=on-prem datacenter=chicago       | scope=user owner=aaa environment=on-prem datacenter=chicago      | ✅        | ✅            |
| scope=organization owner=                                         | scope=organization owner= environment=on-prem                    | ✅        | ❌            |
| scope=organization owner= environment=on-prem                     | scope=organization owner=                                        | ✅        | ❌            |
| scope=organization owner= environment=on-prem                     | scope=organization owner= environment=on-prem datacenter=chicago | ✅        | ❌            |
| scope=organization owner= environment=on-prem datacenter=new_york | scope=organization owner= environment=on-prem datacenter=chicago | ✅        | ❌            |
| scope=user owner=aaa                                              | scope=organization owner=                                        | ✅        | ❌            |
| scope=user owner=aaa                                              | scope=user owner=bbb                                             | ✅        | ❌            |
| scope=organization owner=                                         | scope=user owner=aaa                                             | ✅        | ❌            |
| scope=organization owner=                                         | scope=user owner=aaa environment=on-prem                         | ✅        | ❌            |
| scope=user owner=aaa                                              | scope=user owner=aaa environment=on-prem                         | ✅        | ❌            |
| scope=user owner=aaa environment=on-prem                          | scope=user owner=aaa environment=on-prem datacenter=chicago      | ✅        | ❌            |
| scope=user owner=aaa environment=on-prem datacenter=chicago       | scope=user owner=aaa environment=on-prem datacenter=new_york     | ✅        | ❌            |
| scope=organization owner= environment=on-prem                     | scope=organization owner= environment=on-prem                    | ❌        | ❌            |

> [!TIP]
> To generate this table, run the following command and copy the output:
>
> ```go
> go test -v -count=1 ./coderd/provisionerdserver/ -test.run='^TestAcquirer_MatchTags/GenTable$'
> ```

## Provisioner job types

A provisioner daemon picks up only jobs that match its tags and have a type that it accepts.
By default, a provisioner daemon accepts `template_version_import`, `workspace_build`, and `template_version_dry_run` jobs.

Coder creates a job of the listed type for each of these actions:

- `template_version_import`: creating a template version (for example, with `coder templates push`).
- `workspace_build`: starting, stopping, or deleting a workspace.
- `template_version_dry_run`: checking a workspace's parameters before `coder create` or `coder update` builds the workspace.

When you limit job types, keep at least one provisioner daemon that has matching tags for each type of job that your deployment creates.

To limit the job types that an external provisioner daemon accepts, set `CODER_PROVISIONER_DAEMON_JOB_TYPES` to a comma-separated list or pass [`--job-type`](../../../reference/cli/provisioner/start.md#--job-type) once for each type.
For example, this provisioner daemon picks up workspace builds and no other jobs:

```sh
coder provisioner start --job-type workspace_build
```

The provisioner daemon logs `starting provisioner daemon` and keeps running.

To limit the job types that the built-in provisioner daemons accept, set [`CODER_PROVISIONER_JOB_TYPES`](../../../reference/cli/server/index.md#--provisioner-job-types) on the control plane to a comma-separated list.

When no matching provisioner daemon accepts a job's type, the job stays **Pending**, and Coder fails the job after 30&nbsp;minutes.

## Types of provisioners

Provisioners can broadly be categorized by scope: `organization` or `user`.
The scope of a provisioner can be specified with [`-tag=scope=<scope>`](../../../reference/cli/provisioner/start.md#-t---tag) when starting the provisioner daemon.
Only users with at least the [Template Admin](../../../admin/users/index.md#roles) role or higher can create organization-scoped provisioner daemons.

There are two exceptions:

- [Built-in provisioners](../../../reference/cli/server/index.md#--provisioner-daemons) are always organization-scoped.
- External provisioners started using a [pre-shared key (PSK)](../../../reference/cli/provisioner/start.md#--psk) are always organization-scoped.

### Organization-Scoped Provisioners

**Organization-scoped Provisioners** can pick up build jobs created by any user.
These provisioners always have the implicit tags `scope=organization owner=""`.

```sh
coder provisioner start --org <organization_name>
```

If you omit the `--org` argument, the provisioner will be assigned to the default organization.

```sh
coder provisioner start
```

### User-scoped Provisioners

**User-scoped Provisioners** can only pick up build jobs created from user-tagged templates.
Unlike the other provisioner types, any Coder user can run user provisioners, but they have no impact unless there exists at least one template with the `scope=user` provisioner tag.

```sh
coder provisioner start \
  --tag scope=user

# In another terminal, create/push
# a template that requires user provisioners
coder templates push on-prem \
  --provisioner-tag scope=user
```

## Example: Running an external provisioner with Helm

Coder provides a Helm chart for running external provisioner daemons, which you will use in concert with the Helm chart for deploying the control plane.

1. Create a provisioner key:

   ```sh
   coder provisioner keys create my-cool-key --org default
   # Optionally, you can specify tags for the provisioner key:
   # coder provisioner keys create my-cool-key --org default --tag location=auh --tag kind=k8s

   Successfully created provisioner key kubernetes-key! Save this authentication
   token, it will not be shown again.

   <key omitted>
   ```

1. Store the key in a kubernetes secret:

   ```sh
   kubectl create secret generic coder-provisioner-keys --from-literal=my-cool-key=`<key omitted>`
   ```

1. Create a `provisioner-values.yaml` file for the provisioner daemons Helm chart.
   For example:

   ```yaml
   coder:
     env:
       - name: CODER_URL
         value: "https://coder.example.com"
     replicaCount: 10
   provisionerDaemon:
     # NOTE: in older versions of the Helm chart (2.17.0 and below), it is required to set this to an empty string.
     pskSecretName: ""
     keySecretName: "coder-provisioner-keys"
     keySecretKey: "my-cool-key"
   ```

   This example creates a deployment of 10 provisioner daemons (for 10 concurrent builds) authenticating using the above key.
   The daemons will authenticate using the provisioner key created in the previous step and acquire jobs matching the tags specified when the provisioner key was created.
   The set of tags is inferred automatically from the provisioner key.

   > Refer to the [values.yaml](../../../../helm/provisioner/values.yaml) file for the coder-provisioner chart for information on what values can be specified.

1. Install the provisioner daemon chart

   ```sh
   helm install coder-provisioner coder-v2/coder-provisioner \
       --namespace coder \
       --version <your version> \
       --values provisioner-values.yaml
   ```

   You can verify that your provisioner daemons have successfully connected to `coderd` by looking for a debug log message that says `provisioner: successfully connected to coderd` from each Pod.

## Example: Running an external provisioner on a VM

Replace `<your-provisioner-key>` with a [scoped key](#scoped-key-recommended) from `coder provisioner keys create`.
To authenticate with a [user token](#user-tokens) instead, set `CODER_SESSION_TOKEN` in place of `CODER_PROVISIONER_DAEMON_KEY`.

```sh
curl -fsSL https://coder.com/install.sh | sh
export CODER_URL=https://coder.example.com
export CODER_PROVISIONER_DAEMON_KEY=<your-provisioner-key>
coder provisioner start
```

## Example: Running an external provisioner via Docker

Replace `<your-provisioner-key>` with a [scoped key](#scoped-key-recommended) from `coder provisioner keys create`.
To authenticate with a [user token](#user-tokens) instead, set `CODER_SESSION_TOKEN` in place of `CODER_PROVISIONER_DAEMON_KEY`.

```sh
docker run --rm -it \
  -e CODER_URL=https://coder.example.com/ \
  -e CODER_PROVISIONER_DAEMON_KEY=<your-provisioner-key> \
  --entrypoint /opt/coder \
  ghcr.io/coder/coder:latest \
  provisioner start
```

## Disable built-in provisioners

As mentioned above, the control plane will run built-in provisioners by default.
This can be disabled with a server-wide [flag or environment variable](../../../reference/cli/server/index.md#--provisioner-daemons).

```sh
coder server --provisioner-daemons=0
```

## Prometheus metrics

Provisioner metrics come from two places:

- Each provisioner daemon reports on the jobs it runs.
  An external provisioner daemon serves these metrics on its own Prometheus endpoint, and the control plane reports them only for its built-in provisioners.
- The control plane reports on the job queue for every provisioner, built-in or external.

To monitor external provisioners, scrape each provisioner daemon and the control plane.

### Metrics from each provisioner daemon

| Metric                                                | Purpose                                                                            |
|-------------------------------------------------------|------------------------------------------------------------------------------------|
| `coderd_provisionerd_jobs_current`                    | Provisioner jobs running now.                                                      |
| `coderd_provisionerd_num_daemons`                     | Provisioner daemons in the process. Always `1` for an external provisioner daemon. |
| `coderd_provisionerd_job_timings_seconds`             | Duration of each provisioner job.                                                  |
| `coderd_provisionerd_workspace_build_timings_seconds` | Duration of each workspace build.                                                  |
| `coderd_workspace_builds_total`                       | Workspaces started, updated, or deleted.                                           |

An external provisioner daemon also exports the standard `go_*`, `process_*`, and `promhttp_*` metrics for its own process.

### Metrics from the control plane

| Metric                                      | Purpose                                                        |
|---------------------------------------------|----------------------------------------------------------------|
| `coderd_provisioner_job_queue_wait_seconds` | Time from job creation until a provisioner daemon acquires it. |
| `coderd_workspace_builds_enqueued_total`    | Attempts to add a workspace build to the job queue.            |

The control plane records the queue wait time when a provisioner daemon acquires a job.
A rising queue wait time means that jobs wait longer before a provisioner daemon acquires them (for example, because every matching provisioner daemon is busy).
A provisioner daemon can acquire a job only when the provisioner daemon has matching [tags](#provisioner-tags) and accepts the [job type](#provisioner-job-types).
A job that no provisioner daemon can acquire isn't in this metric.
To find these jobs, refer to [Troubleshoot provisioner jobs](./manage-provisioner-jobs.md#troubleshoot-provisioner-jobs).

For each metric's type and labels, and for the full list of Coder metrics, refer to [Available metrics](../../../admin/integrations/prometheus.md#available-metrics).

### Enable metrics on a provisioner daemon

An external provisioner daemon doesn't serve metrics by default.
To turn on its Prometheus endpoint, set `CODER_PROMETHEUS_ENABLE=true` or pass [`--prometheus-enable`](../../../reference/cli/provisioner/start.md#--prometheus-enable) to `coder provisioner start`.

The endpoint listens on `127.0.0.1:2112` by default.
To listen on another address, set `CODER_PROMETHEUS_ADDRESS` or pass [`--prometheus-address`](../../../reference/cli/provisioner/start.md#--prometheus-address) (for example, `0.0.0.0:2112`).
The endpoint does not require authentication, so expose it only to your monitoring network.

If you install provisioners with the `coder-provisioner` Helm chart, the chart sets `CODER_PROMETHEUS_ADDRESS` to `0.0.0.0:2112`, and you can't change it.
To turn on the endpoint, add `CODER_PROMETHEUS_ENABLE` with the value `"true"` to `coder.env` in your values file:

```yaml
coder:
  env:
    - name: CODER_PROMETHEUS_ENABLE
      value: "true"
```

The chart then exposes container port `2112` with the name `prometheus-http`.
It doesn't create a Service.
For Prometheus Pod-based discovery, add scrape annotations to each provisioner Pod with `coder.podAnnotations`:

```yaml
coder:
  podAnnotations:
    prometheus.io/scrape: "true"
    prometheus.io/port: "2112"
```

To use a `PodMonitor` instead, select the chart's `app.kubernetes.io/name` and `app.kubernetes.io/instance` Pod labels and the `prometheus-http` port.

The control plane exports its metrics on a separate endpoint.
To turn it on and configure Prometheus to scrape it, refer to [Enable Prometheus metrics](../../../admin/integrations/prometheus.md#enable-prometheus-metrics) and [Prometheus configuration](../../../admin/integrations/prometheus.md#prometheus-configuration).

## Next

- [Manage Provisioners](./manage-provisioner-jobs.md)
