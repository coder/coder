---
title: Authentication and secrets
description: Give your template the credentials it needs to provision infrastructure and to reach other services from the workspace.
---

A template needs credentials in two places: Terraform needs them to create infrastructure, and the workspace needs them to reach other services, such as a Git provider.
The pages in this section cover both, and how to keep secrets out of the template itself.

<div class="cards">

- [Provider authentication](./provider-authentication.md): Authenticate the Coder control plane to cloud provider APIs so it can provision workspaces.
- [External authentication](./external-auth.md): Require users to link Git providers and other OAuth 2.0 services, and use their tokens in the workspace.
- [Secrets](./secrets.md): Get secrets into workspaces with SSH keys, user and workspace secrets, and dynamic secrets from Terraform.

</div>
