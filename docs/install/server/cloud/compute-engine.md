---
title: Install Coder on Google Cloud
description: Deploy the Coder control plane on a Google Cloud Compute Engine virtual machine.
---

In this guide, you will learn how to deploy the Coder control plane instance and your first template.
To install Coder on a Google Kubernetes Engine (GKE) cluster instead, follow [Install Coder on Kubernetes](../kubernetes/index.md).

## Requirements

This guide assumes you have `roles/compute.instanceAdmin.v1` access to your Google Cloud Platform project.

## Launch a Coder instance from the Google Cloud Marketplace

We publish an Ubuntu 22.04 VM image with Coder and Docker pre-installed.

Two stock keeping units (SKUs) are available via the Google Cloud Marketplace:

1. [License purchase via Google Cloud Marketplace](https://console.cloud.google.com/marketplace/product/coder-enterprise-market-public/coder-gcmp?inv=1&invt=Ab45rg&project=secret-beacon-468405-p5)
2. [A solution to deploy VM's on GCP (Bring Your Own License)](https://console.cloud.google.com/marketplace/product/workspan-public-422119/coder?inv=1&invt=Ab45rg&project=secret-beacon-468405-p5)

![Coder on GCP Marketplace](../../../images/platforms/gcp/marketplace.png)

Be sure to keep the default firewall options checked so you can connect over HTTP, HTTPS, and SSH.

We recommend keeping the default instance type (`e2-standard-4`, 4&nbsp;cores and 16&nbsp;GB memory) if you plan on provisioning Docker containers as workspaces on this VM instance.
Keep in mind this platforms is intended for proof-of-concept deployments and you should adjust your infrastructure when preparing for production use.
See: [Scaling Coder](../../plan/index.md)

<video autoplay controls muted playsinline loop>
  <source src="../../../images/platforms/gcp/launch.mp4?raw=true" type="video/mp4">
Your browser does not support the video tag.
</video>

This screencast shows launching a Coder VM from the Google Cloud Marketplace.

Be sure to add a keypair so that you can connect over SSH to further [configure Coder](../../../admin/setup/index.md).

After launching the instance, wait 30&nbsp;seconds and navigate to the public IPv4 address.
You should be redirected to a public tunnel URL.

![Coder on GCP Marketplace start](../../../images/platforms/gcp/start.png)

The setup page asks for a setup token before it creates the first user.
To find it, connect to the instance over SSH and read the Coder service logs:

```sh
journalctl -u coder.service -b
```

Copy the token from the `Setup token:` line.

That's all!
Use the UI to create your first user, template, and workspace.
We recommend starting with a Docker template since the instance has Docker pre-installed.

![Coder Workspace and IDE in GCP VM](../../../images/platforms/aws/workspace.png)

<a id="configuring-the-control-plane"></a>

## Configure the control plane

Coder is primarily configured by server-side flags and environment variables.
Given you created or added key-pairs when launching the instance, you can [configure your Coder deployment](../../../admin/setup/index.md) by logging in via SSH or using the console:

```sh
ssh ubuntu@<gcp-public-IPv4>
sudo vim /etc/coder.d/coder.env # edit config
sudo systemctl daemon-reload
sudo systemctl restart coder # restart Coder
```

## Give developers VM workspaces (optional)

Instead of running containers on the Coder instance, you can offer developers full VM instances with the [gcp-linux](../../../../examples/templates/gcp-linux/README.md) template.

Before you can use this template, you must authorize Coder to create VM instances in your GCP project.
Follow the instructions in the [gcp-linux template README](../../../../examples/templates/gcp-linux/README.md#authentication) to set up authentication.

### Next Steps

- [Use your IDE with Coder](../../../workspaces/workspace-access/index.md)
- [Writing custom templates for Coder](../../../templates/index.md)
- [Configure the control plane](../../../admin/setup/index.md)
- [Use your own domain + TLS](../../../admin/setup/index.md#tls--reverse-proxy)
