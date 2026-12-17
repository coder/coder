---
title: Templates for AI agents
description: Find the template steps for running AI coding agents in Coder workspaces, from Coder Agents and Agent Relay to sandboxing and AI Gateway.
---

AI coding agents run in workspaces that your templates define.
The template steps for each agent product live with that product's docs.
This page links them in one place.

## Coder Agents

[Coder Agents](../coder-agents/index.md) runs the agent loop in the Coder control plane and creates a workspace from one of your templates when a chat needs one.

- [Template optimization](../coder-agents/platform-controls/template-optimization.md): Write template names and descriptions that the agent can choose from, restrict which templates it can use, and design parameters for automation.
- [Network isolation](../coder-agents/platform-controls/agent-isolation.md): Run the agent's tools in a separate Pod from the user's development environment, with its own network policy.
  This feature is in early access.

## Agents that run in the workspace

- [AI agent modules](./extending-templates/modules.md#ai-agent-modules): Install Claude Code, Codex, or another terminal-based coding agent in every workspace with a Coder Registry module.
- [Share a Claude subscription token](./extending-templates/modules.md#share-a-claude-subscription-token): Give every user of a template the same Claude subscription.
- [Keep workspaces running while coding agents work](./managing-templates/schedule.md#keep-workspaces-running-while-coding-agents-work): Stop autostop from interrupting an agent that's still working.

## Sandbox agents

[Sandbox agents](../ai-governance/control/sandbox-agents.md) shows how to build templates that give agents kernel, network, and secrets isolation, and that start fast.
For network isolation, it compares workspace network policies, such as a Kubernetes NetworkPolicy or an egress proxy, that you set in the template.

## Route model requests through AI Gateway

[AI Gateway](../ai-governance/connect/ai-gateway.md), part of [AI Governance](../ai-governance/index.md), can receive every model request that agents in your workspaces send.

- [Configure in-workspace tools](../ai-governance/connect/clients/index.md#configure-in-workspace-tools): Inject the user's session token and the AI Gateway base URL into the workspace from the template.
- [Client configuration](../ai-governance/connect/clients/index.md#all-supported-clients): Find the template configuration for each tool, such as [Claude Code](../ai-governance/connect/clients/claude-code.md).

## Agent Relay

[Agent Relay](../agent-relay/index.md) connects supported cloud-hosted AI agents to self-hosted Coder workspaces.
Agent Relay is a Premium feature.

- [Prepare a workspace template](../agent-relay/setup.md#step-3-prepare-a-workspace-template): Add the module, metadata, and settings that every Agent Relay template needs.
- [Keep attached workspaces running](../agent-relay/setup.md#keep-attached-workspaces-running): Stop autostop from stopping a workspace in the middle of a session.

## Start workspaces faster

[Prebuilt workspaces](./extending-templates/prebuilt-workspaces.md) keep workspaces ready to claim, so an agent doesn't wait for a full build.
Prebuilt workspaces are a Premium feature.
For other ways to shorten builds, refer to [Speed up template builds](./managing-templates/speed-up-templates.md).
