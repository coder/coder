---
title: Xum
description: Run Xum agents in Coder workspaces that Xum creates or that you already have.
---

[Xum](https://github.com/coder/xum) runs parallel coding agents, each in its own workspace.
With its Coder runtime, Xum runs your agents in Coder workspaces: it can create a workspace for each agent or use one that you already have.

Xum works through the Coder CLI on your computer.
It doesn't install anything in the workspace, and you don't run `coder config-ssh`.

## Prerequisites

- Xum on your computer.
- The Coder CLI v2.25.0 or later on your `PATH`, signed in to your deployment:

  ```sh
  coder login <deployment-url>
  ```

- A template whose image has `git` and `bash`.

## Run an agent in a Coder workspace

1. In Xum, create a workspace.

1. Choose **SSH** as the runtime, then select **Use Coder Workspace**.

   If you don't see **Use Coder Workspace**, Xum can't use your Coder CLI.
   For the reason, refer to [Troubleshooting](#troubleshooting).

1. Choose one of these:

   - **New:** choose an organization, a template, and a preset.
     Xum creates a Coder workspace named `mux-<name>` and shows its build logs.
   - **Existing:** choose a workspace.
     If the workspace is stopped, Xum starts it.

1. Start the agent.
   Xum copies your project to `~/mux/` in the workspace, and the agent runs its commands there.

Xum adds a `Host *.mux--coder` block to `~/.ssh/config` on your computer and connects through `coder ssh`.
To open a terminal in the same workspace yourself, run `ssh <workspace-name>.mux--coder`.

## What happens when you archive or delete

- **Archive:** if Xum created the Coder workspace, archiving the Xum workspace stops the Coder workspace, and unarchiving starts it again.
  To turn this off, set `"stopCoderWorkspaceOnArchive": false` in `~/.xum/config.json`.
- **Delete:** Xum deletes only Coder workspaces that it created, whose names start with `mux-`.
  It leaves workspaces that you chose with **Existing** alone.

## Use Git

Xum doesn't forward your SSH keys to the workspace.
To push and pull from the workspace, [link your Git account](../../personalize/git.md#link-your-git-account).

## Troubleshooting

| Message in Xum                                          | What to do                                                                                      |
|---------------------------------------------------------|-------------------------------------------------------------------------------------------------|
| `Coder CLI not found. Install to enable.`               | [Install the Coder CLI](../ssh.md#install-the-cli) and make sure that it's on your `PATH`.      |
| `... is below minimum v2.25.0.`                         | Update the Coder CLI.                                                                           |
| ``CLI not logged in. Run `coder login <url>` first.``   | Run `coder login <deployment-url>`.                                                             |
| `Coder workspace start timed out`                       | Xum waits 2 minutes for a workspace to start. Start it in Coder, then try again.                |
| `Required template parameters missing values: <names>.` | Choose a preset that sets those parameters, or ask your template administrator to add defaults. |

## Next steps

- [Xum with AI Gateway](../../../ai-governance/connect/clients/xum.md): route Xum's requests through AI Gateway.
- [Xum module](https://registry.coder.com/modules/coder/xum): run Xum's web interface inside a workspace instead.
