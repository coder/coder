---
title: Agent Relay for Grok Build
---

> [!NOTE]
> Agent Relay for Grok Build is in [early access](../../reference/feature-stages.md#early-access-features) and is currently in closed preview with select customers.

[Agent Relay](./index.md) connects [Grok Build Cloud Agents](https://cursor.com/cloud) to self-hosted Coder workspaces.
Grok Build was formerly called Cursor.
Grok Build also refers to this self-hosted worker model as [self-hosted machines](https://docs.grok.com/build/agents-window/cloud-agent/self-hosted).
Developers keep using the Grok Build client and cloud agent workflow they already know.
The agent's tool calls run inside a Coder workspace on infrastructure you control instead of a Grok Build-managed environment.

Grok Build's agent orchestration and AI inference remain cloud-hosted.
Coder doesn't proxy or observe model inference.
Coder provides the workspace where the agent executes, and logs that correlate the Grok Build session and user to that workspace.

## How it works

1. A developer selects a Grok Build worker pool mapped to a Coder organization and workspace template, then starts a Grok Build agent session.
1. Agent Relay claims the pending Grok Build request and asks the Coder control plane to provision a workspace from the mapped template for that user.
1. A Grok Build worker process inside the workspace connects to the corresponding Grok Build cloud session and executes the agent's tool calls.
1. When the session ends, Agent Relay manages workspace teardown.

Each Grok Build agent session gets its own ephemeral workspace.

## Requirements

- A licensed Coder deployment
- A Grok Build Enterprise plan

## Get started

Talk to your [Coder account team](https://coder.com/contact) or email [sales@coder.com](mailto:sales@coder.com) to get access to Agent Relay for Grok Build.

## Learn more

- [Agent Relay](./index.md)
- [Architecture](../../install/plan/architecture.md)
