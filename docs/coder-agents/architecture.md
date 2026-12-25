---
title: Architecture
description: Learn how the Coder Agents control-plane agent communicates with your workspaces.
---

Coder's AI agent interacts with workspaces over the same connection path as a developer's IDE, web terminal, and SSH session already use.
There is no sidecar process and no new network paths.
If your developers can already connect to their workspaces, the agent can too.

## Architecture at a glance

Three components are involved in every agent interaction:

1. **The control plane** runs the agent loop.

   It receives prompts, streams them to the large language model (LLM) provider, interprets tool calls, and dispatches them to workspaces.
1. **The LLM provider** (Anthropic, OpenAI, Google, Azure, AWS Bedrock, or any OpenAI-compatible endpoint) performs model inference.

   It never communicates with the workspace directly.
1. **The workspace** is standard compute infrastructure.

   It runs shell commands, reads and writes files, and executes processes (exactly what occurs when a developer connects via their IDE).

<img src="../images/guides/ai-agents/agent-loop-detailed.png" alt="Architecture diagram">

## The same connection your IDE uses

This is the key architectural insight: the agent reaches into a workspace over the same Tailnet tunnel that a developer's tools already use.

When a developer opens a web terminal in the Coder dashboard, connects via VS Code Remote, or runs `coder ssh`, the traffic follows this path:

1. The client connects to the control plane.
1. The control plane routes the connection through its internal Tailnet node.
1. The connection reaches the workspace daemon over a Designated Encrypted Relay for Packets (DERP) relay or direct peer-to-peer link.
1. The workspace daemon handles the request (spawning a shell, forwarding a port, or serving a file).

When the agent executes a tool call (reading a file, running a command, writing code), it follows the same tunnel:

1. The agent loop in the control plane issues a tool call.
1. The control plane routes the call through its internal Tailnet node.
1. The call reaches the workspace daemon over the same DERP relay or peer-to-peer link.
1. The workspace daemon handles the request via its HTTP API (reading a file, starting a process, or writing content).

The underlying tunnel is identical.
IDE connections use SSH, web terminals use a WebSocket protocol, and the agent uses the workspace daemon's HTTP API, but all three traverse the same Tailnet connection and rely on the same security boundary.
No additional ports or network paths are introduced.

### No inbound ports

The workspace daemon always dials _out_ to the control plane, never the reverse.
The control plane then uses that established tunnel to reach back in.
This means:

- The workspace needs no inbound ports or exposed services.
- You can block all inbound traffic to the workspace.
- The only required outbound connection from the workspace is to the control plane itself.

This is unchanged from how workspaces already operate in Coder.
Enabling Coder Agents does not change your workspace network requirements.

## The agent loop

When a user submits a prompt, the control plane processes it as a background job:

1. The prompt is saved to the database and the chat is marked `running`.
1. A chat worker in the control plane claims the chat and starts a turn.
1. The control plane streams the conversation to the configured LLM provider.
1. The model responds with text, reasoning, or tool calls.
1. If the response includes tool calls, the control plane executes them and returns the results to the model.

   The control plane connects to the workspace as needed.
1. Steps 3 through 5 repeat until the model produces a final response with no further tool calls.
1. The chat is marked `waiting` for the next user message.

This loop runs inside the control plane process.
There is no separate service to deploy.
It is part of the same binary that serves the dashboard and API.

### Context compaction

As conversations grow, the agent automatically summarizes older context to stay within the model's context window.
When token usage exceeds a threshold, the agent generates a compressed summary and inserts it as a new message.
Earlier messages remain in the database and are still visible to users, but are excluded from the model's context window.
This happens transparently and keeps long-running sessions productive.

If the model provider rejects a request as too large with HTTP 413, Coder can run automatic compaction before usage reaches the threshold.
Either the chat model's settings or an organization override must allow automatic compaction.
Coder also needs at least one agent reply to summarize.
Replies before the last compaction or `/clear` don't count.
Coder skips compaction when it estimates that your pending messages are at least as large as the history that compaction can summarize.
In that case, Coder shows an error.

If Coder can't recover from HTTP 413, sending a shorter follow-up still includes any unanswered messages and their attachments.
Edit the rejected message to shorten it or remove attachments.
Editing deletes later messages.
To keep the transcript and start with fresh context, send `/clear` instead.

If automatic compaction is off and you have earlier agent replies, try `/compact` to summarize them.
If the summary request is too large and the model uses the OpenAI Responses API, Coder can retry without encrypted reasoning.
If the request still exceeds the limit, Coder can omit large earlier attachments and tool results such as screenshots.
That content stays in the conversation, and Coder doesn't delete it.

In **Agents** > **Settings** > **Compaction**, you can set a personal threshold for each enabled chat model.
Use the slider or enter a whole-number percentage from 0 to 100 for the model's context window.

Coder starts saving slider changes separately for each model as soon as you finish dragging or change the value with the keyboard.
If you leave mid-drag, Coder doesn't save that slider change.
If you type a valid percentage, Coder starts saving it when you pause, press Enter, or move focus outside that model's row.
Coder also saves a pending valid percentage if the row disappears when you switch list pages, change filters, or leave **Compaction**.
You can open another dashboard page without waiting for saves to finish.

If a change fails to save while you're on **Compaction**, select **Retry** or **Discard** for the affected model.
If a save fails after you leave, Coder notifies you, and you must return to **Compaction** to make the change again.

Select **Reset** or set the threshold to the model's current default to remove your personal override.
Your threshold then follows any changes to the model's default.
**Reset** and **Retry** start saving immediately.
Setting the threshold to 100% turns off the model's trigger, but an organization override can still trigger automatic compaction.
Your personal threshold doesn't change which model your administrator configures to summarize conversations.

The list shows up to 10 models per page.
Use **Search and filter models…** to search by model name or filter by provider.
If more than one organization has enabled models, you can also filter by organization.
If the default organization filter is applied, remove it to search across organizations.

You can also trigger a compaction on demand by sending `/compact` while the agent is idle or in an error state, which clears the error.
Manual compaction runs the same summarization regardless of current token usage and is labeled as manual in the conversation.
You can also select **Compact now** in the context usage popover without sending or clearing your draft or attachments.

To start over without a summary, send `/clear` while the agent is idle or in an error state.
The transcript stays visible, but the next message runs with a fresh context, as if the conversation were new.
A "Context cleared" marker shows where the reset happened.

### Message queuing

Users can send follow-up messages while the agent is actively working.
Messages are held in the database and delivered before the agent's next model call.
API and Model Context Protocol (MCP) clients can set `busy_behavior` to `queue` to deliver a message when the current turn ends (the full sequence of steps until the model stops calling tools).
Interrupt the agent only to stop it, not to send it a message.
There is no need to wait for a response before providing additional context or redirecting the agent.

## Tool execution

Tools are how the agent takes action.
Each tool call from the LLM translates to a concrete operation, either inside a workspace or within the control plane itself.

The agent is restricted to the built-in tool set defined in this section, plus any additional tools from workspace skills and Model Context Protocol (MCP) servers.
Skills provide structured instructions the agent loads on demand (see [Extending Agents](./extending-agents.md)).
MCP tools come from admin-configured external servers (see [MCP Servers](./platform-controls/mcp-servers.md)) and from workspace `.mcp.json` files.
The agent has no direct access to the Coder API beyond what these tools expose and cannot execute arbitrary operations against the control plane.

### Workspace connection lifecycle

The connection to a workspace is **lazy**.
It is not established when a chat starts, only when something needs to reach the workspace.
This is typically triggered by the first tool call that requires workspace access.
Once established, the connection is cached and reused for the duration of that chat session.

Chats that don't need workspace access (answering questions, planning an approach, discussing architecture) never provision or connect to a workspace.

### Workspace tools

These tools execute inside the workspace via the workspace daemon's HTTP API.
They traverse the same Tailnet tunnel used by web terminals and IDE connections.

| Tool             | What it does                                                                                                                                                                                                                                                                       |
|------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `read_file`      | Reads file contents with line-number pagination.                                                                                                                                                                                                                                   |
| `write_file`     | Writes content to a file.                                                                                                                                                                                                                                                          |
| `edit_files`     | Performs atomic, per-file edits across one or more files, replacing `old_text` with `new_text`.                                                                                                                                                                                    |
| `execute`        | Runs a shell command, waiting for completion up to a timeout.                                                                                                                                                                                                                      |
| `process_output` | Retrieves output from a tracked process.                                                                                                                                                                                                                                           |
| `process_list`   | Lists all tracked processes in the workspace.                                                                                                                                                                                                                                      |
| `process_signal` | Sends a signal (SIGTERM or SIGKILL) to a tracked process.                                                                                                                                                                                                                          |
| `attach_file`    | Attach a workspace file to the current chat so the user can download it directly from the conversation. Use this when the user should receive an artifact such as a screenshot, log, patch, or document. Pass an absolute file path. The file must already exist in the workspace. |

#### Windows workspace shell requirement

Coder Agents run workspace commands through a Portable Operating System Interface (POSIX)-compatible shell (`sh`).
Windows workspaces must provide `sh` on `PATH`, for example from [Git for Windows](https://gitforwindows.org/) (Git Bash), MSYS2, or Windows Subsystem for Linux (WSL).
PowerShell alone cannot run the `execute` tool.
After installing a shell, restart the workspace to pick up the updated `PATH`.

### Platform tools

These tools run entirely within the control plane.
They do not require a workspace connection.
Platform and orchestration tools are only available to root chats.
Sub-agents spawned by `spawn_agent` do not have access to them and cannot create workspaces or spawn further sub-agents.

| Tool                | What it does                                                                                                                                                                                               |
|---------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `list_templates`    | Browses workspace templates, ordered by your recent use and organization-wide popularity. With a query, returns only matching templates, ranked by match first. For details, refer to [Tools](./tools.md). |
| `read_template`     | Gets template details and configurable parameters.                                                                                                                                                         |
| `create_workspace`  | Creates a workspace from a template and waits for it to be ready.                                                                                                                                          |
| `start_workspace`   | Starts the chat's workspace if it is currently stopped. Idempotent if already running.                                                                                                                     |
| `stop_workspace`    | Stops the chat's workspace and waits for the stop build to finish. Idempotent if already stopped.                                                                                                          |
| `propose_plan`      | Presents a Markdown plan file from the workspace for user review before implementation.                                                                                                                    |
| `ask_user_question` | Asks the user structured clarification questions during plan mode.                                                                                                                                         |

`propose_plan` and `ask_user_question` are only exposed while plan mode is active.
In that mode, `write_file` and `edit_files` are restricted to the chat-specific plan file, while `execute` and `process_output` remain available for exploration such as cloning repositories, searching code, and running inspection commands.
Root plan-mode chats can also receive administrator-approved external MCP tools.
Workspace MCP tools remain unavailable in plan mode, and plan-mode sub-agents still do not receive any MCP tools.
Dynamic, provider-native, and computer-use tools are not available.

### Orchestration tools

These tools manage sub-agents (child chats that work on independent tasks in parallel).

| Tool                                        | What it does                                                                                                                                                                                                                                                                                                                                                                                                                       |
|---------------------------------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `spawn_agent` (`type=general` or `explore`) | Delegates a task to a sub-agent with its own context window. Optionally accepts `model_config_id` and `reasoning_effort` to run the child on a specific enabled model instead of the configured default.                                                                                                                                                                                                                           |
| `list_subagent_models`                      | Lists the enabled model configurations the agent can pass to `spawn_agent` as `model_config_id`.                                                                                                                                                                                                                                                                                                                                   |
| `wait_agent`                                | Waits for a sub-agent to finish and collects its result.                                                                                                                                                                                                                                                                                                                                                                           |
| `message_agent`                             | Sends a follow-up message to a sub-agent. An idle sub-agent starts a new turn. A busy sub-agent receives the message before its next model call.                                                                                                                                                                                                                                                                                   |
| `interrupt_agent`                           | Halts a sub-agent's current turn; it transitions to waiting, to running if there are queued messages, or to paused if the next queued message, or any queued `steer` message, is being edited.                                                                                                                                                                                                                                     |
| `spawn_agent` (`type=computer_use`)         | Spawns a sub-agent with desktop interaction capabilities (screenshot, mouse, keyboard). Runs on the organization's computer use model, or on its default model when no usable computer use model is set. The model must come from an Anthropic, OpenAI, or OpenAI-compatible AI provider, or be a Claude model from an AWS Bedrock AI provider. Requires the [virtual desktop experiment](./platform-controls/virtual-desktop.md). |
| `list_agents`                               | Lists spawned child agents, most recently active first.                                                                                                                                                                                                                                                                                                                                                                            |

### Provider tools

These tools are executed server-side by the LLM provider, not by the control plane or workspace.
They are conditionally available based on the model configuration set by an administrator.

| Tool         | What it does                                                                                                                                     |
|--------------|--------------------------------------------------------------------------------------------------------------------------------------------------|
| `web_search` | Searches the internet for up-to-date information. Available when web search is enabled for the configured Anthropic, OpenAI, or Google provider. |

### Workspace extension tools

These tools are conditionally available based on the workspace contents.

| Tool              | What it does                                                                                                           |
|-------------------|------------------------------------------------------------------------------------------------------------------------|
| `read_skill`      | Reads the instructions for a skill by name. Available when personal, organization, project, or workspace skills exist. |
| `read_skill_file` | Reads a supporting file from a skill's directory. Available when the workspace has skills.                             |

### MCP tool search

This tool runs in the control plane and replaces the full MCP tool schemas with a searchable catalog, so a large MCP surface does not consume the context window.

| Tool         | What it does                                                                                                                                           |
|--------------|--------------------------------------------------------------------------------------------------------------------------------------------------------|
| `find_tools` | Searches the deferred MCP tool catalog by keyword or exact name and activates the matching tools. Available only when the turn has MCP tools to defer. |

## What runs where

Understanding the split between the control plane and the workspace is central to the security model.

| Responsibility      | Where it runs | Details                                                                   |
|---------------------|---------------|---------------------------------------------------------------------------|
| Agent loop          | Control plane | Prompt processing, tool dispatch, step iteration.                         |
| LLM inference       | LLM provider  | The control plane streams requests to the external provider.              |
| Chat state          | Control plane | All messages, token usage, and status stored in the database.             |
| Git authentication  | Control plane | Uses existing Coder external auth (GitHub, GitLab, Bitbucket).            |
| User identity       | Control plane | Every action is tied to the user who submitted the prompt.                |
| Model/prompt config | Control plane | Administrators configure providers, models, and system prompts centrally. |
| File read/write     | Workspace     | The workspace file system is the source of truth for code.                |
| Shell execution     | Workspace     | Commands run in the workspace's environment with its packages and tools.  |
| Git operations      | Workspace     | Commits, pushes, and branch management happen inside the workspace.       |
| Build and test      | Workspace     | Compilation, test suites, and dev servers run on workspace compute.       |

The workspace has **zero AI awareness**.
There are no LLM API keys, no agent processes, and no AI-specific software installed.
If you inspect a workspace created by the agent, it looks identical to one a developer created manually.

## Chat state and persistence

All chat data is stored in the control plane database, not in the workspace.

- **Chat metadata**:
  status, owner, associated workspace, timestamps, and parent/child relationships for sub-agents.
- **Messages**:
  every message (user, assistant, tool calls, tool results) is stored as a separate record with role, content, and token usage.
- **Compressed context**:
  when the agent compacts the conversation, summaries are stored with a compression flag so the original context budget is preserved.
- **Queued messages**:
  follow-up messages sent while the agent is working are held until a delivery point: `steer` messages go in before the next model call, and `queue` messages go in after the turn ends.

Because state lives in the database:

- Chat history survives workspace stops, rebuilds, and deletions.
- An administrator can inspect any chat for audit or debugging.
- The agent can resume work by targeting a new workspace and continuing from the last git branch or checkpoint.

## Security posture

The control plane architecture provides built-in security properties for AI coding workflows.
These are structural guarantees, not configuration options.
They hold by default for every agent session.

### No API keys in workspaces

LLM provider credentials exist only in the control plane.
The workspace never sees them.
There is nothing for a developer, a compromised dependency, or a rogue process to exfiltrate.

### Workspaces can be fully network-isolated

Because the workspace does not need to reach any LLM provider, you can restrict its network access to only:

- The control plane (required for the workspace daemon to function).
- Your git provider (for push/pull operations).

Everything else can be blocked.
The AI functionality comes from the control plane, not from the workspace's network.

> [!TIP]
> For sensitive environments, create dedicated templates for agent workloads with stricter egress rules than your standard developer templates.
> Because the AI comes from the control plane, these templates do not need any outbound access to LLM providers.

### Centralized enforcement

Administrators control which models are available, the system prompt, and tool configuration from the control plane.
The deployment system prompt and the tool configuration are deployment-wide.
Organization administrators can add organization instructions, which Coder adds after the deployment system prompt in the chats of their organization.
The model list belongs to an organization, so a chat can only use the models of its own organization.
Developers can select from the set of admin-enabled models when starting or continuing a chat, but cannot add their own providers or override system prompts or tool permissions.
When an administrator removes a model, the change applies to all affected agent sessions immediately.
Coder stores the system prompt and the organization instructions when it creates a chat, so a change to either applies to chats created afterward.
Refer to [Organization scope](./platform-controls/organizations.md) for the settings that belong to each scope.

### User identity on every action

Every action the agent takes (PRs opened, code committed, commands executed) is tied to the user who submitted the prompt.
There is no shared bot account or anonymous identity.
If a developer submits a prompt that results in a pull request, that pull request is attributed to them via the git authentication already configured in your Coder deployment.

### Permission boundaries

The agent operates with the exact same permissions as the user who submitted the prompt.
If a user cannot access a template, workspace, or API endpoint through the Coder dashboard or CLI, the agent cannot access it either.
There is no privilege escalation.

This extends to workspace isolation: the agent can only interact with workspaces owned by the user who started the chat.
It cannot read files, execute commands, or connect to workspaces belonging to other users.

Template visibility follows the same rule.
When the agent lists available templates, it sees only the templates the user is authorized to access.
The agent cannot provision a workspace from a template the user does not have permission to use.

## Chats that share a workspace are not isolated

Chats attached to the same workspace share its files, including the home directory, `/tmp`, git checkouts, and credentials.
No chat knows the others exist, and Coder can't isolate them without restricting shell commands.
If two chats write to the same path, one overwrites the other's file, and the agent might still report success.

> [!WARNING]
> Do not share a workspace between chats that work in repositories with different visibility.
> Content from a private repository can end up in commits, pushes, or pull requests in another repository, including a public one.

Use a separate workspace for each unrelated chat.
If chats must share a workspace, give each chat its own git worktree.
In your personal instructions or [`AGENTS.md`](./getting-started.md#add-workspace-context-with-agentsmd), tell the agent to create temporary files with `mktemp` instead of fixed paths.

## Scaling and resource impact

The control plane overhead for Coder Agents is minimal.
The heavy computation happens elsewhere:

- **LLM inference** runs on the external provider's infrastructure.
- **File I/O, builds, and tests** run on workspace compute.
- **The control plane** primarily proxies streaming responses and dispatches tool calls over existing network connections.
