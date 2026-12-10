---
title: AI Governance
description: Connect your AI tools to Coder, capture AI activity, and control AI usage and spend.
icon_path: ./images/icons/ai_intelligence.svg
---

Every organization that uses AI coding tools needs some form of AI governance, whether it comes from Coder or from another tool.
AI Governance helps Coder administrators see what AI did in their deployment and set limits on how AI is used.

AI Governance is included with a Premium license.
Community deployments cannot access its Premium features.

## What AI Governance does

AI Governance is organized around three jobs:

- [Connect](./connect/index.md): Route AI traffic from your users' agents and IDEs through [AI Gateway](./connect/ai-gateway.md), so users authenticate with Coder instead of with individual provider API keys.
- [Capture](./capture/index.md): Capture the LLM requests that pass through AI Gateway, attribute each one to a Coder user, review them as sessions, and export metrics, logs, and traces to your observability tools.
- [Control](./control/index.md): Limit AI spend with group and user budgets, and isolate AI agents in sandboxed workspaces.

## Reactive and proactive controls

AI governance needs two kinds of controls, and neither replaces the other:

- **Reactive controls** act after the fact.
  They record what happened so you can investigate, report on, and attribute AI activity.
  The [Capture](./capture/index.md) section covers them.
- **Proactive controls** act before an agent does something.
  They prevent or limit an action, such as stopping requests once a budget runs out or restricting the network access of a workspace.
  The [Control](./control/index.md) section covers them.

## Who should use AI Governance

Any organization that uses AI coding tools should have an AI governance solution in place.
Coder's AI Governance is a good fit if you:

- Run AI coding agents or AI-powered IDEs in Coder workspaces, or want them to authenticate through Coder instead of with individual provider API keys
- Want to attribute AI requests and spend to individual Coder users and groups
- Need to cap AI spend for groups or users

If you already use other AI governance tools, such as third-party LLM gateways or vendor-managed policies, you can continue using them.
Coder workspaces can still serve as the backend for development environments and AI workflows, with or without Coder's AI Governance features.

## GA status and availability

Starting with Coder v2.30 (February 2026), AI Gateway is generally available as part of AI Governance.

To learn more about AI Governance, pricing, or trial options, reach out to your [Coder account team](https://coder.com/contact/sales).

<children></children>
