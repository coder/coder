---
title: Coder Validated Architecture
---

Many customers operate Coder in complex organizational environments, consisting of multiple business units, agencies, and/or subsidiaries.
This can lead to numerous Coder deployments, due to discrepancies in regulatory compliance, data sovereignty, and level of funding across groups.
The Coder Validated Architecture (CVA) prescribes a Kubernetes-based deployment approach, enabling your organization to deploy a stable Coder instance that is easier to maintain and troubleshoot.

The following sections will detail the components of the Coder Validated Architecture, provide guidance on how to configure and deploy these components, and offer insights into how to maintain and troubleshoot your Coder environment.

- [General concepts](#general-concepts)
- [Kubernetes Infrastructure](#kubernetes-infrastructure)
- [PostgreSQL Database](#postgresql-database)
- [Operational readiness](#operational-readiness)

## Who is this document for?

This guide targets the following personas.
It assumes a basic understanding of cloud/on-premise computing, containerization, and the Coder platform.

| Role                      | Description                                                                    |
|---------------------------|--------------------------------------------------------------------------------|
| Platform Engineers        | Responsible for deploying, operating the Coder deployment and infrastructure   |
| Enterprise Architects     | Responsible for architecting Coder deployments to meet enterprise requirements |
| Managed Service Providers | Entities that deploy and run Coder software as a service for customers         |

## CVA Guidance

| CVA provides:                                                  | CVA does not provide:                                                                    |
|----------------------------------------------------------------|------------------------------------------------------------------------------------------|
| Single and multi-region K8s deployment options                 | Prescribing OS, or cloud vs. on-premise                                                  |
| Reference architectures for up to 20,000 concurrent workspaces | An approval of your architecture; the CVA solely provides recommendations and guidelines |
| Best practices for building a Coder deployment                 | Recommendations for every possible deployment scenario                                   |

For higher level design principles and architectural best practices, see Coder's [Well-Architected Framework](https://coder.com/blog/coder-well-architected-framework).

## General concepts

This section outlines core concepts and terminology essential for understanding Coder's architecture and deployment strategies.

### Administrator

An administrator is a user role within the Coder platform with elevated privileges.
Admins have access to administrative functions such as user management, template definitions, insights, and deployment configuration.

### Coder control plane

Coder's control plane, run by the `coderd` process, is the main component recommended for deployment with multiple replicas to provide high availability.
It provides an API for managing workspaces and templates, and serves the dashboard UI.
In addition, each `coderd` replica hosts 3 Terraform [provisioners](#provisioner) by default.

### User

A [user](../../../admin/users/index.md) is an individual who utilizes the Coder platform to develop, test, and deploy applications using workspaces.
Users can select available templates to provision workspaces.
They interact with Coder using the web interface, the CLI tool, or directly calling API methods.

### Workspace

A [workspace](../../../workspaces/workspace-management.md) refers to an isolated development environment where users can write, build, and run code.
Workspaces are fully configurable and can be tailored to specific project requirements, providing developers with a consistent and efficient development environment.
Workspaces can be autostarted and autostopped, enabling efficient resource management.

Users can connect to workspaces using SSH or via workspace applications like `code-server`, facilitating collaboration and remote access.
Additionally, workspaces can be parameterized, allowing users to customize settings and configurations based on their unique needs.
Workspaces are instantiated using Coder templates and deployed on resources created by provisioners.

### Template

A [template](../../../templates/index.md) in Coder is a predefined configuration for creating workspaces.
Templates streamline the process of workspace creation by providing pre-configured settings, tooling, and dependencies.
They are built by template administrators on top of Terraform, allowing for efficient management of infrastructure resources.
Additionally, templates can utilize Coder modules to leverage existing features shared with other templates, enhancing flexibility and consistency across deployments.
Templates describe provisioning rules for infrastructure resources offered by Terraform providers.

### Workspace Proxy

A [workspace proxy](../../../admin/networking/workspace-proxies.md) serves as a relay connection option for developers connecting to their workspace over SSH, a workspace app, or through port forwarding.
It helps reduce network latency for geo-distributed teams by minimizing the distance network traffic needs to travel.
Notably, workspace proxies do not handle dashboard connections or API calls.

### Provisioner

Provisioners in Coder execute Terraform during workspace and template builds.
While the platform includes built-in provisioner daemons by default, there are advantages to employing external provisioners.
These external daemons provide secure build environments and reduce server load, improving performance and scalability.
Each provisioner can handle a single concurrent workspace build, allowing for efficient resource allocation and workload management.

### Registry

The [Coder Registry](https://registry.coder.com) is a platform where you can find starter templates and _Modules_ for various cloud services and platforms.

Templates help create self-service development environments using Terraform-defined infrastructure, while _Modules_ simplify template creation by providing common features like workspace applications, third-party integrations, or helper scripts.

Note that the Registry is a hosted service and isn't available for offline use.

### AI Gateway

[AI Gateway](../../../ai-governance/ai-gateway/index.md) proxies AI provider traffic and records each AI session.
It runs inside `coderd` by default and can also run as a [standalone deployment](../../../ai-governance/ai-gateway/standalone.md) that scales independently of the control plane.
Size replicas based on your AI request volume and `CODER_AI_GATEWAY_MAX_CONCURRENCY`.
For the chart's resource requests and autoscaling defaults, refer to the [AI Gateway Helm chart README](../../../../helm/ai-gateway/README.md).

## Kubernetes Infrastructure

Kubernetes is the recommended, and supported platform for deploying Coder in the enterprise.
It is the hosting platform of choice for a large majority of Coder's Fortune 500 customers, and it is the platform in which we build and test against here at Coder.

### General recommendations

In general, it is recommended to deploy Coder into its own respective cluster, separate from production applications.
Keep in mind that Coder runs development workloads, so the cluster should be deployed as such, without production-level configurations.

### Compute

Deploy your Kubernetes cluster with two node groups, one for Coder's control plane, and another for user workspaces (if you intend on leveraging K8s for end-user compute).

#### Control plane nodes

The Coder control plane node group must be static, to prevent scale down events from dropping pods, and thus dropping user connections to the dashboard UI and their workspaces.

Coder's Helm Chart supports [defining nodeSelectors, affinities, and tolerations](https://github.com/coder/coder/blob/e96652ebbcdd7554977594286b32015115c3f5b6/helm/coder/values.yaml#L221-L249) to schedule the control plane pods on the appropriate node group.

#### Workspace nodes

Coder workspaces can be deployed either as Pods or Deployments in Kubernetes.
See our [example Kubernetes workspace template](../../../../examples/templates/kubernetes).
Configure the workspace node group to be auto-scaling, to dynamically allocate compute as users start/stop workspaces at the beginning and end of their day.
Set nodeSelectors, affinities, and tolerations in Coder templates to assign workspaces to the given node group:

```tf
resource "kubernetes_deployment" "coder" {
  spec {
    template {
      metadata {
        labels = {
          app = "coder-workspace"
        }
      }

      spec {
        affinity {
          pod_anti_affinity {
            preferred_during_scheduling_ignored_during_execution {
              weight = 1
              pod_affinity_term {
                label_selector {
                  match_expressions {
                    key      = "app.kubernetes.io/instance"
                    operator = "In"
                    values   = ["coder-workspace"]
                  }
                }
                topology_key = # add your node group label here
              }
            }
          }
        }

        tolerations {
          # Add your tolerations here
        }

        node_selector {
          # Add your node selectors here
        }

        container {
          image = "coder-workspace:latest"
          name  = "dev"
        }
      }
    }
  }
}
```

#### Node sizing

Each reference architecture states 2 limits.
Choose the smallest architecture where your deployment stays within both:

- **Concurrent running workspaces**: the number of workspaces running at the same time, including workspaces that AI agents use.
  Coder sizes each architecture by this limit.
- **Concurrent workspace builds**: the number of workspace builds that can run at the same time.
  Each external provisioner runs one build at a time, so this limit matches the number of provisioners in the architecture.

##### Estimate concurrent workspaces from your users

Your number of users doesn't determine the size of your deployment.
The number of workspaces running at the same time does, and that number depends on how much your users rely on AI agents:

- Without AI agents, most users have fewer than one running workspace at a time.
  Not everyone works at the same time, and workspaces can stop automatically when idle.
- With AI agents, each agent that runs code or edits files needs a running workspace.
  A [Coder Agents chat](../../../ai-coder/agents/architecture.md#workspace-connection-lifecycle) creates or starts a workspace when it first needs one.
  Several chats that run at the same time can each keep a workspace running.
  A user who relies heavily on agents can account for five or more running workspaces.

Plan for the agent adoption you expect, not only for your current usage.
For example, 1,000 developers who don't use agents run fewer than 1,000 concurrent workspaces, which fits the [1,200 workspace architecture](./1200-workspaces.md).
If half of those developers each run 4 agents at the same time, the agents add 2,000 running workspaces.
The deployment then needs the [6,000 workspace architecture](./6000-workspaces.md).

Coder derives these architectures from [scale tests](../../validate/scale-testing.md) that run each load scenario with a safety margin.
Your actual load depends on how your users work, for example whether they rely on prebuilds or create workspaces from automated systems.
Monitor CPU and memory usage of the control plane and the database, and adjust resources to match.

For sizing recommendations, refer to the following reference architectures:

- [Up to 600 concurrent workspaces](./600-workspaces.md)
- [Up to 1,200 concurrent workspaces](./1200-workspaces.md)
- [Up to 1,800 concurrent workspaces](./1800-workspaces.md)
- [Up to 6,000 concurrent workspaces](./6000-workspaces.md)
- [Up to 10,000 concurrent workspaces](./10000-workspaces.md)
- [Up to 20,000 concurrent workspaces](./20000-workspaces.md)

### AWS Instance Types

For production AWS deployments, we recommend using non-burstable instance types, such as `m5` or `c5`, instead of burstable instances, such as `t3`.
Burstable instances can experience significant performance degradation once CPU credits are exhausted, leading to poor user experience under sustained load.

| Component         | Recommended Instance Type | Reason                                                   |
|-------------------|---------------------------|----------------------------------------------------------|
| coderd nodes      | `m5`                      | Balanced compute and memory for API and UI serving.      |
| Provisioner nodes | `c5`                      | Compute-optimized performance for faster builds.         |
| Workspace nodes   | `m5`                      | Balanced performance for general development workloads.  |
| Database nodes    | `db.m5`                   | Consistent database performance for reliable operations. |

### Networking

It is likely your enterprise deploys Kubernetes clusters with various networking restrictions.
With this in mind, Coder requires the following connectivity:

- Egress from workspace compute to the Coder control plane pods
- Egress from control plane pods to Coder's PostgreSQL database
- Egress from control plane pods to git and package repositories
- Ingress from user devices to the control plane Load Balancer or Ingress controller

We recommend configuring your network policies in accordance with the above.
Note that Coder workspaces do not require any ports to be open.

### Storage

If running Coder workspaces as Kubernetes Pods or Deployments, you will need to assign persistent storage.
We recommend leveraging a [supported Container Storage Interface (CSI) driver](https://kubernetes-csi.github.io/docs/drivers.html) in your cluster, with Dynamic Provisioning and read/write, to provide on-demand storage to end-user workspaces.

The following Kubernetes volume types have been validated by Coder internally, and/or by our customers:

- [PersistentVolumeClaim](https://kubernetes.io/docs/concepts/storage/volumes/#persistentvolumeclaim)
- [Network File System (NFS)](https://kubernetes.io/docs/concepts/storage/volumes/#nfs)
- [subPath](https://kubernetes.io/docs/concepts/storage/volumes/#using-subpath)
- [cephfs](https://kubernetes.io/docs/concepts/storage/volumes/#cephfs)

Our [example Kubernetes workspace template](https://github.com/coder/coder/blob/5b9a65e5c137232351381fc337d9784bc9aeecfc/examples/templates/kubernetes/main.tf#L191-L219) provisions a PersistentVolumeClaim block storage device, attached to the Deployment.

It is not recommended to mount volumes from the host node(s) into workspaces, for security and reliability purposes.
The below volume types are _not_ recommended for use with Coder:

- [Local](https://kubernetes.io/docs/concepts/storage/volumes/#local)
- [hostPath](https://kubernetes.io/docs/concepts/storage/volumes/#hostpath)

Not that Coder's control plane filesystem is ephemeral, so no persistent storage is required.

## PostgreSQL database

Coder requires access to an external PostgreSQL database to store user data, workspace state, template files, and more.
Depending on the scale of the user-base, workspace activity, and High Availability requirements, the amount of CPU and memory resources required by Coder's database can differ.

### Disaster recovery

Prepare internal scripts for dumping and restoring your database.
We recommend scheduling regular database backups, especially before upgrading Coder to a new release.
Coder does not support downgrades without initially restoring the database to the prior version.
For backup, restore, and outage planning, refer to [Disaster recovery](../../operate/disaster-recovery.md).

### Performance efficiency

We highly recommend deploying the PostgreSQL instance in the same region (and if possible, same availability zone) as the control plane to optimize for low latency connections.
We recommend keeping latency under 10&nbsp;ms between the control plane and database.

When determining scaling requirements, take into account the following considerations:

- `2 vCPU x 8 GB RAM x 512 GB storage`: A baseline for database requirements for Coder deployment with less than 1000 users, and low activity level (30% active users).
  This capacity should be sufficient to support 100 external provisioners.
- Storage size depends on user activity, workspace builds, log verbosity, overhead on database encryption, and so on.
- Allocate two additional CPU core to the database instance for every 1000 active users.
- Enable High Availability mode for database engine for large scale deployments.

#### Recommended instance types by cloud provider

For production deployments, we recommend using dedicated compute instances rather than burstable instances (like AWS t-family) which provide inconsistent CPU performance.
Below are recommended instance types for each major cloud provider:

##### AWS (RDS/Aurora PostgreSQL)

- **Small deployments (<1000 users)**:
  `db.m6i.large` (2&nbsp;vCPU, 8&nbsp;GB RAM) or `db.r6i.large` (2&nbsp;vCPU, 16&nbsp;GB RAM)
- **Medium deployments (1000-2000 users)**:
  `db.m6i.xlarge` (4&nbsp;vCPU, 16&nbsp;GB RAM) or `db.r6i.xlarge` (4&nbsp;vCPU, 32&nbsp;GB RAM)
- **Large deployments (2000+ users)**:
  `db.m6i.2xlarge` (8&nbsp;vCPU, 32&nbsp;GB RAM) or `db.r6i.2xlarge` (8&nbsp;vCPU, 64&nbsp;GB RAM)

[Comparison](https://instances.vantage.sh/rds?memory_expr=%3E%3D0&vcpus_expr=%3E%3D0&memory_per_vcpu_expr=%3E%3D0&gpu_memory_expr=%3E%3D0&gpus_expr=%3E%3D0&maxips_expr=%3E%3D0&storage_expr=%3E%3D0&filter=db.r6i.large%7Cdb.m6i.large%7Cdb.m6i.xlarge%7Cdb.r6i.xlarge%7Cdb.r6i.2xlarge%7Cdb.m6i.2xlarge&region=us-east-1&pricing_unit=instance&cost_duration=hourly&reserved_term=yrTerm1Standard.noUpfront&compare_on=true)

##### Azure (Azure Database for PostgreSQL)

- **Small deployments (<1000 users)**:
  `Standard_D2s_v5` (2&nbsp;vCPU, 8&nbsp;GB RAM) or `Standard_E2s_v5` (2&nbsp;vCPU, 16&nbsp;GB RAM)
- **Medium deployments (1000-2000 users)**:
  `Standard_D4s_v5` (4&nbsp;vCPU, 16&nbsp;GB RAM) or `Standard_E4s_v5` (4&nbsp;vCPU, 32&nbsp;GB RAM)
- **Large deployments (2000+ users)**:
  `Standard_D8s_v5` (8&nbsp;vCPU, 32&nbsp;GB RAM) or `Standard_E8s_v5` (8&nbsp;vCPU, 64&nbsp;GB RAM)

[Comparison](https://instances.vantage.sh/azure?memory_expr=%3E%3D0&vcpus_expr=%3E%3D0&memory_per_vcpu_expr=%3E%3D0&gpu_memory_expr=%3E%3D0&gpus_expr=%3E%3D0&maxips_expr=%3E%3D0&storage_expr=%3E%3D0&filter=d2s-v5%7Ce2s-v5%7Cd4s-v5%7Ce4s-v5%7Ce8s-v5%7Cd8s-v5&region=us-east&pricing_unit=instance&cost_duration=hourly&reserved_term=yrTerm1Standard.allUpfront&compare_on=true)

##### Google Cloud (Cloud SQL for PostgreSQL)

- **Small deployments (<1000 users)**:
  `db-perf-optimized-N-2` (2&nbsp;vCPU, 16&nbsp;GB RAM)
- **Medium deployments (1000-2000 users)**:
  `db-perf-optimized-N-4` (4&nbsp;vCPU, 32&nbsp;GB RAM)
- **Large deployments (2000+ users)**:
  `db-perf-optimized-N-8` (8&nbsp;vCPU, 64&nbsp;GB RAM)

[Comparison](https://cloud.google.com/sql/docs/postgres/machine-series-overview#n2)

##### Storage recommendations

For optimal database performance, use the following storage types:

- **AWS RDS/Aurora**:
  For Amazon Relational Database Service (RDS), use `gp3` volumes, the General Purpose solid-state drive (SSD) type, with at least 3,000 IOPS for production workloads.
  For high-performance requirements, consider `io1` or `io2` volumes with provisioned input/output operations per second (IOPS).

- **Azure Database for PostgreSQL**:
  Use Premium SSD (P-series) with appropriate IOPS and throughput provisioning.
  Standard SSD can be used for development/test environments.

- **Google Cloud SQL**:
  Use SSD persistent disks for production workloads.
  Standard (HDD) persistent disks are suitable only for development or low-performance requirements.

If you enable [database encryption](../../../admin/security/database-encryption.md) in Coder, consider allocating an additional CPU core to every `coderd` replica.

#### Resource utilization guidelines

Below are general recommendations for sizing your PostgreSQL instance:

- Increase number of vCPU if CPU utilization or database latency is high.
- Allocate extra memory if database performance is poor, CPU utilization is low, and memory utilization is high.
- Utilize faster disk options (higher IOPS) such as SSDs or NVMe drives for optimal performance enhancement and possibly reduce database load.

## Operational readiness

Operational readiness in Coder is about making sure that everything is set up correctly before launching a platform into production.
It involves making sure that the service is reliable, secure, and easily scales accordingly to user-base needs.
Operational readiness is crucial because it helps prevent issues that could affect workspace users experience once the platform is live.

### Helm Chart Configuration

1. Reference our [Helm chart values file](../../../../helm/coder/values.yaml) and identify the required values for deployment.
1. Create a `values.yaml` and add it to your version control system.
1. Determine the necessary environment variables.
   Here is the [full list of supported server environment variables](../../../reference/cli/server/index.md).
1. Follow our documented [steps for installing Coder via Helm](../../server/kubernetes/index.md).

### Template configuration

1. Establish dedicated accounts for users with the _Template Administrator_ role.
1. Maintain Coder templates using [version control](../../../templates/managing-templates/change-management.md).
1. Consider implementing a GitOps workflow to automatically push new template versions into Coder from git.

   For example, on GitHub, you can use the [Setup Coder](https://github.com/marketplace/actions/setup-coder) action.
1. Evaluate enabling [automatic template updates](../../../templates/managing-templates/index.md#template-update-policies) upon workspace startup.

### Observability

1. Enable the Prometheus endpoint (environment variable: `CODER_PROMETHEUS_ENABLE`).
1. Deploy the [Coder Observability bundle](https://github.com/coder/observability) to leverage pre-configured dashboards, alerts, and runbooks for monitoring Coder.

   This includes integrations between Prometheus, Grafana, Loki, and Alertmanager.
1. Review the [Prometheus response](../../../admin/integrations/prometheus.md) and set up alarms on selected metrics.

### User support

1. Incorporate [support links](../../../admin/setup/appearance.md#support-links) into internal documentation accessible from the user context menu.

   Make sure that hyperlinks are valid and lead to up-to-date materials.
1. Encourage the use of `coder support bundle` to allow workspace users to generate and provide network-related diagnostic data.
