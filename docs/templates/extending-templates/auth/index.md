---
title: Authentication and secrets
description: Give your template the credentials it needs to provision infrastructure and to reach other services from the workspace.
---

A template needs credentials in two places: Terraform needs them to create infrastructure, and the workspace needs them to reach other services, such as a Git provider.
The pages in this section cover both, and how to keep secrets out of the template itself.

<div class="cards">

- [Provider authentication](./provider-authentication.md): Authenticate the Coder control plane to cloud provider APIs so it can provision workspaces.

</div>
