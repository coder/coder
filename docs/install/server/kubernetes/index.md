---
title: Install Coder on Kubernetes
description: Install Coder on a Kubernetes cluster using the official Helm chart for production deployments.
icon_path: ./images/icons/kubernetes.svg
---

You can install Coder on Kubernetes (K8s) using Helm.
Coder runs on most Kubernetes distributions, including Amazon Elastic Kubernetes Service (EKS), Azure Kubernetes Service (AKS), Google Kubernetes Engine (GKE), K3s, and [OpenShift](../openshift.md).
Kubernetes is the recommended platform for deployments that others depend on.

If your cluster is not connected to the internet, follow the [air-gapped installation guide](../../prepare/airgap.md) for the container image and Helm values.
To evaluate an offline installation on a single machine, follow [Install Coder on K3s in an air-gapped environment](./k3s-air-gapped.md).

## Requirements

- Kubernetes cluster running K8s 1.19+
- [Helm](https://helm.sh/docs/intro/install/) 3.5+ installed on your local machine

## 1. Create a namespace

Create a namespace for the Coder control plane.
In this tutorial, we'll call it `coder`.

```sh
kubectl create namespace coder
```

## 2. Create a PostgreSQL instance

Coder does not manage a database server for you.
This is required for storing data about your Coder deployment and resources.

### Managed PostgreSQL (recommended)

If you're in a public cloud such as [Google Cloud](https://cloud.google.com/sql/docs/postgres/), [AWS](https://aws.amazon.com/rds/postgresql/), [Azure](https://docs.microsoft.com/en-us/azure/postgresql/), or [DigitalOcean](https://www.digitalocean.com/products/managed-databases-postgresql), you can use the managed PostgreSQL offerings they provide.
Make sure that the PostgreSQL service is running and accessible from your cluster.
It should be in the same network, same project, and so on.

### In-Cluster PostgreSQL (for proof of concepts)

You can install Postgres manually on your cluster using the [Bitnami PostgreSQL Helm chart](https://github.com/bitnami/charts/tree/master/bitnami/postgresql#readme).
There are some [helpful guides](https://phoenixnap.com/kb/postgresql-kubernetes) on the internet that explain sensible configurations for this chart.
Example:

```console
# Install PostgreSQL
helm repo add bitnami https://charts.bitnami.com/bitnami
helm install postgresql bitnami/postgresql \
    --namespace coder \
    --set image.repository=bitnamilegacy/postgresql \
    --set auth.username=coder \
    --set auth.password=coder \
    --set auth.database=coder \
    --set primary.persistence.size=10Gi
```

The cluster-internal database (DB) URL for the above database is:

```sh
postgres://coder:coder@postgresql.coder.svc.cluster.local:5432/coder?sslmode=disable
```

You can optionally use the [Postgres operator](https://github.com/zalando/postgres-operator) to manage PostgreSQL deployments on your Kubernetes cluster.

## 3. Create the PostgreSQL secret

Create a secret with the PostgreSQL database URL string.
In the case of the self-managed PostgreSQL, the address will be:

```sh
kubectl create secret generic coder-db-url -n coder \
  --from-literal=url="postgres://coder:coder@postgresql.coder.svc.cluster.local:5432/coder?sslmode=disable"
```

## 4. Install Coder with Helm

```sh
helm repo add coder-v2 https://helm.coder.com/v2
```

Create a `values.yaml` with the configuration settings you'd like for your deployment.
For example:

```yaml
coder:
  # You can specify any environment variables you'd like to pass to Coder
  # here. Coder consumes environment variables listed in
  # `coder server --help`, and these environment variables are also passed
  # to the workspace provisioner (so you can consume them in your Terraform
  # templates for auth keys etc.).
  #
  # Please keep in mind that you should not set `CODER_HTTP_ADDRESS`,
  # `CODER_TLS_ENABLE`, `CODER_TLS_CERT_FILE` or `CODER_TLS_KEY_FILE` as
  # they are already set by the Helm chart and will cause conflicts.
  env:
    - name: CODER_PG_CONNECTION_URL
      valueFrom:
        secretKeyRef:
          # You'll need to create a secret called coder-db-url with your
          # Postgres connection URL like:
          # postgres://coder:password@postgres:5432/coder?sslmode=disable
          name: coder-db-url
          key: url
    # For production deployments, we recommend configuring your own GitHub
    # OAuth2 provider and disabling the default one.
    - name: CODER_OAUTH2_GITHUB_DEFAULT_PROVIDER_ENABLE
      value: "false"

    # (Optional) For production deployments the access URL should be set.
    # If you're just trying Coder, access the dashboard via the service IP.
    # - name: CODER_ACCESS_URL
    #   value: "https://coder.example.com"

  #tls:
  #  secretNames:
  #    - my-tls-secret-name
```

You can view our [Helm README](../../../../helm/coder/README.md) for details on the values that are available, or you can view the [values.yaml](../../../../helm/coder/values.yaml) file directly.

We support two release channels: mainline and stable - read the [Releases](../../../reference/releases.md) page to learn more about which best suits your team.

- **Mainline** Coder release:

  - **Chart Registry**
    <!-- autoversion(mainline): "--version [version]" -->

    ```sh
    helm install coder coder-v2/coder \
        --namespace coder \
        --values values.yaml \
        --version 2.39.0
    ```

  - **Open Container Initiative (OCI) Registry**

    <!-- autoversion(mainline): "--version [version]" -->

    ```sh
    helm install coder oci://ghcr.io/coder/chart/coder \
        --namespace coder \
        --values values.yaml \
        --version 2.39.0
    ```

- **Stable** Coder release:

  - **Chart Registry**

    <!-- autoversion(stable): "--version [version]" -->

    ```sh
    helm install coder coder-v2/coder \
        --namespace coder \
        --values values.yaml \
        --version 2.38.6
    ```

  - **OCI Registry**

    <!-- autoversion(stable): "--version [version]" -->

    ```sh
    helm install coder oci://ghcr.io/coder/chart/coder \
        --namespace coder \
        --values values.yaml \
        --version 2.38.6
    ```

You can watch Coder start up by running `kubectl get pods -n coder`.
Once Coder has started, the `coder-*` pods should enter the `Running` state.

## 5. Log in to Coder 🎉

Use `kubectl get svc -n coder` to get the IP address of the LoadBalancer.
Visit this in the browser to set up your first account.

If you do not have a domain, you should set `CODER_ACCESS_URL` to this URL in the Helm chart and upgrade Coder (see below).
This allows workspaces to connect to the proper Coder URL.

## Upgrade Coder via Helm

To upgrade Coder in the future or change values, you can run the following command:

```sh
helm repo update
helm upgrade coder coder-v2/coder \
  --namespace coder \
  -f values.yaml
```

## Standalone AI gateway chart

Coder also publishes a chart, `oci://ghcr.io/coder/chart/coder-ai-gateway`, that runs [AI Gateway](../../../ai-governance/ai-gateway/index.md) as its own Deployment alongside the control plane.
Use it when you want to scale AI traffic independently of `coderd`.
For installation and configuration, refer to [Deploy AI Gateway as a standalone service](../../../ai-governance/ai-gateway/standalone.md) and the [AI Gateway Helm chart README](../../../../helm/ai-gateway/README.md).

## Coder Observability Chart

Use the [Observability Helm chart](https://github.com/coder/observability) for a pre-built set of dashboards to monitor your control plane over time.
It includes Grafana, Prometheus, Loki, and Alert Manager out-of-the-box, and can be deployed on your existing Grafana instance.

We recommend that all administrators deploying on Kubernetes set the observability bundle up with the control plane from the start.
For installation instructions, visit the [observability repository](https://github.com/coder/observability?tab=readme-ov-file#installation).

## Kubernetes Security Reference

Below are common requirements we see from our enterprise customers when deploying an application in Kubernetes.
This is intended to serve as a reference, and some security requirements might not apply to your business.

1. **All container images must be sourced from an internal container registry.**

   - Control plane - To pull the control plane image from the appropriate registry, [update this Helm chart value](https://github.com/coder/coder/blob/f57ce97b5aadd825ddb9a9a129bb823a3725252b/helm/coder/values.yaml#L43-L50).
   - Workspaces - To pull the workspace image from your registry, [update the Terraform template code here](https://github.com/coder/coder/blob/f57ce97b5aadd825ddb9a9a129bb823a3725252b/examples/templates/kubernetes/main.tf#L271).
     This assumes your cluster nodes are authenticated to pull from the internal registry.

2. **All containers must run as non-root user**

   - Control plane - Our control plane pod [runs as non-root by default](https://github.com/coder/coder/blob/f57ce97b5aadd825ddb9a9a129bb823a3725252b/helm/coder/values.yaml#L124-L127).
   - Workspaces - Workspace pod user ID (UID) is [set in the Terraform template here](https://github.com/coder/coder/blob/f57ce97b5aadd825ddb9a9a129bb823a3725252b/examples/templates/kubernetes/main.tf#L274-L276), and are not required to run as `root`.

3. **Containers cannot run privileged**

   - Coder's control plane does not run as privileged.
     [We disable](https://github.com/coder/coder/blob/f57ce97b5aadd825ddb9a9a129bb823a3725252b/helm/coder/values.yaml#L141) `allowPrivilegeEscalation` [by default](https://github.com/coder/coder/blob/f57ce97b5aadd825ddb9a9a129bb823a3725252b/helm/coder/values.yaml#L141).
   - Namespaces that enforce the Pod Security Standards `restricted` profile also require dropping all Linux capabilities, which the chart leaves unset.
     Set `coder.securityContext.capabilities.drop: ["ALL"]` in your Helm values.
   - Workspace pods do not require any elevated privileges, with the exception of our `envbox` workspace template (used for docker-in-docker workspaces, not required).

4. **Containers cannot mount host filesystems**

   - Both the control plane and workspace containers do not require any host filesystem mounts.

5. **Containers cannot attach to host network**

   - Both the control plane and workspaces use the Kubernetes networking layer by default, and do not require host network access.

6. **All Kubernetes objects must define resource requests/limits**

   - Both the control plane and workspaces set resource request/limits by default.

## Load balancing considerations

### AWS

If you are deploying Coder on AWS Elastic Kubernetes Service (EKS) and service is set to `LoadBalancer`, AWS will default to the Classic load balancer.
The load balancer external IP will be stuck in a pending status unless sessionAffinity is set to None.

```yaml
coder:
  service:
    type: LoadBalancer
    sessionAffinity: None
```

AWS recommends a Network load balancer in lieu of the Classic load balancer.
Use the following `values.yaml` settings to request a Network load balancer:

```yaml
coder:
  service:
    externalTrafficPolicy: Local
    sessionAffinity: None
    annotations: { service.beta.kubernetes.io/aws-load-balancer-type: "nlb" }
```

By default, Coder will set the `externalTrafficPolicy` to `Cluster` which will mask client IP addresses in the Audit log.
To preserve the source IP, you can either set this value to `Local`, or pass through the client IP via the X-Forwarded-For header.
To configure the latter, set the following environment variables:

```yaml
coder:
  env:
    - name: CODER_PROXY_TRUSTED_HEADERS
      value: X-Forwarded-For
    - name: CODER_PROXY_TRUSTED_ORIGINS
      value: 10.0.0.1/8 # this will be the CIDR range of your Load Balancer IP address
```

### Azure

Certain enterprise environments require the [Azure Application Gateway](https://learn.microsoft.com/en-us/azure/application-gateway/ingress-controller-overview).
The Application Gateway supports:

- Websocket traffic (required for workspace connections)
- TLS termination

Follow our doc on [how to deploy Coder on Azure with an Application Gateway](./kubernetes-azure-app-gateway.md) for an example.

## Troubleshooting

You can view Coder's logs by getting the pod name from `kubectl get pods` and then running `kubectl logs <pod name>`.
You can also view these logs in your Cloud's log management system if you are using managed Kubernetes.

### Kubernetes-based workspace is stuck in "Connecting..."

Make sure you have an externally-reachable `CODER_ACCESS_URL` set in your helm chart.
If you do not have a domain set up, this should be the IP address of Coder's LoadBalancer (`kubectl get svc -n coder`).

See [troubleshooting templates](../../../templates/troubleshooting.md) for more steps.

## Next steps

- [Create your first template](../../../templates/template-from-scratch.md)
- [Control plane configuration](../../../admin/setup/index.md)
