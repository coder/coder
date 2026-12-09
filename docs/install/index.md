---
title: Install Coder in your infrastructure
description: Plan, prepare, install, validate, and operate a Coder deployment in your own infrastructure.
icon_path: ./images/icons/download.svg
---

This section is for a Coder deployment administrator who installs and runs the Coder control plane on infrastructure they control, including networks with no internet access.

## Install the control plane

<div class="cards">

- [Installation requirements](./server/requirements.md): Check the CPU, memory, database, platform versions, and network access the control plane needs.
- [Single-machine quickstart](../get-started/index.md): Install Coder on a single machine or virtual machine, then create a template and launch your first workspace.
- [Install on Kubernetes](./server/kubernetes/index.md): The recommended platform for production, installed with the Helm chart on a managed cloud cluster, an on-premises cluster, or K3s.
- [Air-gapped K3s quickstart](./server/kubernetes/k3s-air-gapped.md): Install Coder on one K3s node with no internet access, from staging the artifacts to a running workspace.
- [Cloud providers](./server/cloud/index.md): Deploy on a cloud provider from the marketplace, with one-click listings on AWS and Google Cloud and a virtual machine guide for Azure.
- [All installation methods](./server/index.md): Compare every supported platform, from Kubernetes, Rancher, and OpenShift to Docker, Linux hosts, and cloud virtual machines.

</div>

## Run Coder in production

<div class="cards">

- [Reference architectures](./plan/sizing/index.md): Size the control plane, database, and workspace nodes for 600 to 20,000 concurrent workspaces.
- [Air-gapped deployments](./prepare/airgap.md): Find what Coder and your templates download from the internet, and how to provide each download in a network with no internet access.
- [Use an external database](./server/external-database.md): Create a PostgreSQL role and database for the control plane, connect Coder to it, and use a custom schema if you need one.
- [TLS and reverse proxies](../admin/setup/index.md#tls--reverse-proxy): Serve Coder over HTTPS with its own TLS certificates, or behind Apache, Caddy, or NGINX.
- [High availability](../admin/networking/high-availability.md): Run more than one control plane replica for horizontal scale and failover.
- [Security best practices](../admin/security/security-best-practices.md): Harden the control plane, database, provisioners, and workspaces, and audit the settings that weaken defaults.

</div>

<children></children>
