---
title: Install the control plane
description: Choose a platform and install the Coder control plane on it.
icon_path: ./images/icons/download.svg
---

The pages in this section are alternatives, not sequential steps.
Choose the one that matches the platform your team already operates, or intends to operate, then follow it through to the end.
Each guide finishes with a deployment you can sign in to.
Before you start, check the [installation requirements](./requirements.md) for the platform you choose.

## Choose a platform

To choose a guide, answer three questions:

1. Can the deployment reach the internet?
   If it can't, also read [Deployments without internet access](#deployments-without-internet-access).
1. Does Coder run on Kubernetes, in a container, or on a Linux host or virtual machine?
1. Does Coder run in the cloud or on premises?

### Kubernetes

Kubernetes is the recommended platform for deployments that others depend on, and the [Coder Validated Architecture](../plan/sizing/index.md) reference designs assume it.

| Guide                                  | Use it when                                                                                                                                                               |
|----------------------------------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| [Kubernetes](./kubernetes/index.md)    | You run Amazon Elastic Kubernetes Service (EKS), Azure Kubernetes Service (AKS), Google Kubernetes Engine (GKE), an on-premises cluster, or a lightweight one such as K3s |
| [Rancher](./kubernetes/rancher.md)     | Your team manages its clusters through SUSE Rancher Manager                                                                                                               |
| [OpenShift](./kubernetes/openshift.md) | You run Red Hat OpenShift, which needs specific security context settings                                                                                                 |

### A single host or virtual machine

These guides run one control plane on one machine, on premises or in any cloud.
They suit a proof of concept or a small team.

| Guide                                              | Use it when                                                                                                                  |
|----------------------------------------------------|------------------------------------------------------------------------------------------------------------------------------|
| [Linux](./linux.md)                                | You run Coder as a service on Ubuntu, Debian, openSUSE, SUSE Linux Enterprise Server (SLES), Alpine, or another distribution |
| [Red Hat Enterprise Linux (RHEL) family](./rpm.md) | You run Coder from the RPM on RHEL, Rocky Linux, AlmaLinux, or Amazon Linux                                                  |
| [Docker](./docker.md)                              | You already run containers with Docker or Docker Compose                                                                     |
| [Cloud providers](./cloud/index.md)                | You want a marketplace listing or a guide for AWS, Google Cloud, or Azure                                                    |

### Other platforms

| Guide                                       | Use it when                                                                    |
|---------------------------------------------|--------------------------------------------------------------------------------|
| [Community install methods](./community.md) | Coder doesn't package your platform, and a community-contributed method exists |

To install on a cluster you already run in the cloud, use the Kubernetes guide rather than [Cloud providers](./cloud/index.md).
If you need to size the deployment before you choose a platform, refer to [Plan your deployment](../plan/index.md).

## Deployments without internet access

Coder runs in a network with no internet access.
Features that call a service outside your network, such as a hosted AI provider, work only if your network can reach that service.
If the deployment has no internet access, read [Air-gapped deployments](../prepare/airgap.md) before you install, and use it alongside the guide for your platform.
An air-gapped deployment needs an external PostgreSQL database and a way to install the Terraform providers that your templates use without the public Terraform registry.
To try an air-gapped deployment from start to finish on one machine, follow [Install Coder on K3s in an air-gapped environment](./kubernetes/k3s-air-gapped.md).

## Before you move on

At the end of this phase you should be able to reach the Coder access URL, sign in as the first administrator, and see the deployment reported as healthy.
If you prepared a license and an identity provider application in [Prepare prerequisites](../prepare/index.md), apply them now so that the deployment you validate is the one you intend to run.
Then [create your first template](../../templates/creating-templates.md#from-a-starter-template) and build a workspace from it to confirm the deployment works end to end.

In a deployment without internet access, make the providers, modules, and tools your template downloads available inside your network before that first workspace build.
For example, the Kubernetes starter template installs code-server from the internet when a workspace starts.
Refer to [Air-gapped deployments](../prepare/airgap.md).

Next: [Validate your deployment](../validate/index.md).

<children></children>
