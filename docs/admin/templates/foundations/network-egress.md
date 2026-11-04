---
title: Control workspace network egress with foundations
---

> [!NOTE]
> Foundations are an experimental feature.
> They require the `foundations` experiment, and the API, the `coder exp foundations` commands, and the `coder_foundation` data source can change or be removed in any release without a compatibility guarantee.

This guide is for platform and security engineers who run Coder workspaces on Kubernetes.
It shows how to manage workspace egress with Kubernetes network policies in a foundation, so that people and AI agents inside a workspace can't widen what the workspace can reach.
For an introduction to foundations, refer to [Foundations](./index.md).

Coder doesn't enforce the policies.
Your cluster's network plugin enforces them, and Coder can't tell whether it does.
A successful Apply only means that Kubernetes accepted the policies.

## Prerequisites

- A Kubernetes cluster whose network plugin enforces `NetworkPolicy`, such as Calico or Cilium.
- A Premium license, to run [external provisioners](../../../install/operate/provisioners/index.md).
- Permission to create Kubernetes role-based access control (RBAC) objects in the cluster.
- A namespace for workspaces that a cluster administrator manages outside Coder.
  This guide uses `coder-workspaces`.
- The Owner, Organization Admin, Template Admin, or Organization Template Admin role in Coder.

## How the controls fit together

No single control makes a policy impossible to bypass.
This guide layers the following controls:

- **A dedicated provisioner pool** holds the only Coder credentials that can change network policies.
- **A baseline policy** limits the egress of every pod in the workspace namespace, whatever its labels.
- **Allow policies** add egress for the pods of the templates that the foundation covers.
- **Cluster policy** keeps workspace pods inside the network plugin's control.

The foundation's Terraform reads the IDs of its attached templates and selects their pods by a label.

## Run a dedicated provisioner pool

A provisioner picks up any job whose tags are a subset of its own tags, and anyone who can push a template version chooses the version's tags.
If a provisioner that runs foundation builds also accepted template jobs, a template author could copy the foundation's tags and run the template's Terraform with the foundation's credentials.
A provisioner that accepts only the `foundation_build` job type never runs template imports or workspace builds.

1. Create a provisioner key with a tag that no other provisioner has:

   ```sh
   coder provisioner keys create foundations --org <organization> --tag pool=foundations
   ```

1. Store the key in a Kubernetes Secret in the namespace where the pool runs:

   ```sh
   kubectl create secret generic coder-foundation-provisioner-key --namespace coder --from-literal=key=<key>
   ```

1. Deploy the pool with the [coder-provisioner Helm chart](../../../install/operate/provisioners/index.md#example-running-an-external-provisioner-with-helm), limited to foundation builds:

   ```yaml
   coder:
     env:
       - name: CODER_URL
         value: "https://coder.example.com"
       - name: CODER_PROVISIONER_DAEMON_JOB_TYPES
         value: "foundation_build"
     serviceAccount:
       name: coder-foundation-provisioner
       # The pool needs no permission to manage workspace pods.
       workspacePerms: false
   provisionerDaemon:
     pskSecretName: ""
     keySecretName: "coder-foundation-provisioner-key"
     keySecretKey: "key"
   ```

   Outside Kubernetes, pass `--job-types=foundation_build` to [`coder provisioner start`](../../../reference/cli/provisioner/start.md#--job-types).

1. Allow the pool's service account to manage network policies in the workspace namespace:

   ```yaml
   apiVersion: rbac.authorization.k8s.io/v1
   kind: Role
   metadata:
     name: coder-foundation-network-policies
     namespace: coder-workspaces
   rules:
     - apiGroups: ["networking.k8s.io"]
       resources: ["networkpolicies"]
       verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
   ---
   apiVersion: rbac.authorization.k8s.io/v1
   kind: RoleBinding
   metadata:
     name: coder-foundation-network-policies
     namespace: coder-workspaces
   subjects:
     - kind: ServiceAccount
       name: coder-foundation-provisioner
       namespace: coder
   roleRef:
     apiGroup: rbac.authorization.k8s.io
     kind: Role
     name: coder-foundation-network-policies
   ```

   Replace `coder` with the namespace where the pool runs.

1. Give the foundation the pool's tag, `pool=foundations`.

   In the dashboard, add the tag in the **Provisioning** section when you create the foundation, or on its **Settings** tab.
   In the CLI, pass `--provisioner-tag pool=foundations` to `coder exp foundations create` or `coder exp foundations edit`.

The foundation's **Overview** tab shows **Foundation builds share provisioners with templates** when a provisioner that matches the foundation's tags also accepts template or workspace jobs.
It shows **No compatible provisioner is connected** when no matching provisioner runs a Coder release that supports foundations.

### Keep the credentials apart

A network policy can only add allowed traffic, so anything that can write a network policy in the namespace can widen egress.
Give each identity only the following access:

| Identity                                     | Needs                                                                      | Must not have                                                                                               |
|----------------------------------------------|----------------------------------------------------------------------------|-------------------------------------------------------------------------------------------------------------|
| The foundation provisioner pool              | Manage network policies in the workspace namespace                         | Any job type other than `foundation_build`                                                                  |
| Workspace provisioners and the control plane | Manage workspace pods, deployments, and volumes in the workspace namespace | Write access to network policies, to your network plugin's own policy resources, or to the namespace object |
| Workspace pods                               | No Kubernetes API access                                                   | A service account token with any of these permissions                                                       |

The Coder Helm charts don't grant network policy permissions to workspace provisioners by default.
Do not add them in `extraRules`.

## Write the foundation

The following foundation adds a baseline policy for the whole namespace, and an allow policy for the templates that the foundation covers.
It also publishes the namespace and the address of an npm cache that runs in the `npm-cache` namespace.

```tf
terraform {
  required_providers {
    coder = {
      source  = "coder/coder"
      version = ">= 2.21.0"
    }
    kubernetes = {
      source = "hashicorp/kubernetes"
    }
  }
}

# The provisioner pod's service account supplies the credentials.
provider "kubernetes" {}

data "coder_foundation" "self" {}

locals {
  # Replace these with your values.
  namespace          = "coder-workspaces"
  control_plane_cidr = "203.0.113.10/32"
  npm_cache_url      = "http://npm-cache.npm-cache.svc.cluster.local:4873/"
}

# Every pod in the namespace, whatever its labels, can only resolve names
# and reach the Coder control plane.
resource "kubernetes_network_policy_v1" "baseline" {
  metadata {
    name      = "coder-baseline"
    namespace = local.namespace
  }

  spec {
    pod_selector {}
    policy_types = ["Egress"]

    egress {
      to {
        namespace_selector {
          match_labels = {
            "kubernetes.io/metadata.name" = "kube-system"
          }
        }
        pod_selector {
          match_labels = {
            "k8s-app" = "kube-dns"
          }
        }
      }
      ports {
        port     = "53"
        protocol = "UDP"
      }
      ports {
        port     = "53"
        protocol = "TCP"
      }
    }

    egress {
      to {
        ip_block {
          cidr = local.control_plane_cidr
        }
      }
      ports {
        port     = "443"
        protocol = "TCP"
      }
    }
  }
}

# Pods of the templates that the foundation covers can also reach the npm
# cache. Kubernetes rejects an empty value list, so the policy only exists
# while at least one template is attached.
resource "kubernetes_network_policy_v1" "npm_cache" {
  count = length(data.coder_foundation.self.template_ids) > 0 ? 1 : 0

  metadata {
    name      = "coder-allow-npm-cache"
    namespace = local.namespace
  }

  spec {
    pod_selector {
      match_expressions {
        key      = "com.coder.template.id"
        operator = "In"
        values   = data.coder_foundation.self.template_ids
      }
    }
    policy_types = ["Egress"]

    egress {
      to {
        namespace_selector {
          match_labels = {
            "kubernetes.io/metadata.name" = "npm-cache"
          }
        }
      }
      ports {
        port     = "4873"
        protocol = "TCP"
      }
    }
  }
}

output "namespace" {
  value = local.namespace
}

output "npm_registry_url" {
  value = local.npm_cache_url
}
```

Set `control_plane_cidr` and the port of its rule to the addresses and port that workspaces use to reach your Coder access URL.
Adjust the DNS rule to match your cluster's DNS pods.
Workspace agents must reach the control plane, or workspaces can't connect.
For direct connections, also allow outbound User Datagram Protocol (UDP) traffic to the [Session Traversal Utilities for Network Address Translation (STUN) servers](../../networking/stun.md) that your deployment uses.
Without them, connections to workspaces use a relay instead.
Refer to [Networking](../../networking/index.md).

Keep the baseline in a policy that rarely changes, apart from the allowlists that you edit often.
A mistake in the control plane rule disconnects every workspace in the namespace at once.

Create the foundation, then plan and apply it.
Refer to [Get started with foundations](./get-started.md).

## Update the template

Change the workspace template to run in the foundation's namespace, label its pods with the template ID, and read the npm cache address.
The following changes apply to the [Kubernetes starter template](https://github.com/coder/coder/tree/main/examples/templates/kubernetes):

1. Add the data source and a local value for the foundation's namespace:

   ```tf
   data "coder_foundation" "current" {}

   locals {
     namespace = data.coder_foundation.current.outputs.namespace
   }
   ```

1. Change each `namespace = var.namespace` to `namespace = local.namespace`.
1. Remove the `namespace` variable.

1. Add the template ID label to the labels in the pod template of `kubernetes_deployment_v1.main`:

   ```tf
   template {
     metadata {
       labels = {
         "com.coder.template.id" = data.coder_workspace.me.template_id
         # Keep the existing labels.
       }
     }
   }
   ```

1. Set the npm registry in the `env` argument of `coder_agent.main`:

   ```tf
   env = {
     npm_config_registry = data.coder_foundation.current.outputs.npm_registry_url
   }
   ```

1. Attach the template to the foundation.
1. Plan and apply the foundation.

   Until this Apply, the template's pods match only the baseline policy.

1. Push the template.

### Fail closed until the foundation covers the template

A newly attached template is pending Apply until the foundation's next Apply includes it.
The baseline policy already limits its workspaces in that time.
To keep its workspaces from starting at all until the foundation covers the template, add a precondition to `kubernetes_deployment_v1.main`:

```tf
lifecycle {
  precondition {
    # Template version imports have no template ID.
    condition = (
      data.coder_workspace.me.template_id == "" ||
      contains(data.coder_foundation.current.template_ids, data.coder_workspace.me.template_id)
    )
    error_message = "The foundation's network policies don't cover this template yet. Ask a template administrator to apply the foundation, then start the workspace again."
  }
}
```

`template_ids` lists the templates that the Apply which published the outputs included.
Workspace starts fail with the error message until the foundation's next Apply after you attach the template.
If you detach the template, workspace starts fail again, because they receive no foundation outputs.

## Keep pods inside the policy

A network policy applies only to pods that the network plugin controls, and that it selects by their labels.
Coder can't enforce either, so enforce both in the cluster:

- **Privileged and host network pods**: these pods can bypass the network plugin.
  Label the workspace namespace with `pod-security.kubernetes.io/enforce: baseline` or `restricted` to reject them.
  Refer to [Pod Security Standards](https://kubernetes.io/docs/concepts/security/pod-security-standards/).
- **The template ID label**: the template sets the label, so a template author decides which allow policy its pods match.
  A pod without the label matches only the baseline policy.
  A pod with another template's ID gets that template's allowlist.
  Require the label on workspace pods and reject changes to it with an admission policy, such as a [`ValidatingAdmissionPolicy`](https://kubernetes.io/docs/reference/access-authn-authz/validating-admission-policy/).
  Only let people you trust with the allowlists push template versions.
- **Other policies in the namespace**: policies add to each other, so a policy that another tool creates can widen egress.
  If your network plugin supports cluster-wide policies that can deny traffic, use them for rules that no namespace policy can override.
  Examples are the Kubernetes Network Policy API's [`ClusterNetworkPolicy`](https://network-policy-api.sigs.k8s.io/api-overview/) in the `Admin` tier, which replaced `AdminNetworkPolicy`, and Cilium's `CiliumClusterwideNetworkPolicy`.

## Change the policies

Change the allowlists the same way as any other foundation change: save a version, run a Plan, review it, and apply it.
Refer to [Manage foundations](./manage.md).

Changed policies reach running workspaces as soon as the network plugin applies them, without restarts.
An Apply reaches the workspaces of every attached template at once, so test risky changes on a second foundation that a test template attaches to.

When a template switches between foundations, the policies of both foundations apply to its pods until the old foundation's next Apply removes the template.
When a template is detached, the foundation's policies keep selecting its pods until the foundation's next Apply.

## Test the enforcement

After each Apply that changes the policies, check the result from a workspace of a covered template.
A request to an address that the policies don't allow must fail:

```sh
coder ssh my-workspace -- curl --max-time 5 https://example.com
```

A request to the npm cache must succeed:

```sh
coder ssh my-workspace -- npm ping
```

## Learn more

- [Foundation permissions and security](./security.md)
- [Use foundations in templates](./templates.md)
- [Network policies](https://kubernetes.io/docs/concepts/services-networking/network-policies/) in the Kubernetes documentation
