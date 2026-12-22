---
title: Capture
description: Capture the AI activity that passes through AI Gateway, review it as sessions, and export it to your observability tools.
state: [premium]
---

Capture is how AI Governance records what AI did in your deployment.
These are reactive controls: they don't prevent an action, but they give you the record you need to investigate, report on, and attribute AI activity after the fact.

AI Gateway captures the last user prompt, token usage, tool calls, and model reasoning for each request that passes through it, and ties each request to the Coder user who made it.
It doesn't store the model's generated text or the results of tool calls.
For the full list, refer to [What we store](./ai-sessions.md#what-we-store).

AI Gateway only captures traffic that it intercepts, so [connect your AI tools](../connect/index.md) first.

<children></children>
