---
display_name: Docker (Nodecode)
description: Provision a Docker container with the Nodecode CLI installed as a Coder workspace
icon: ../../../site/static/icon/nodecode.svg
maintainer_github: coder
verified: true
tags: [container, docker]
---

# Docker (Nodecode)

Provision a Docker container as a [Coder workspace](https://coder.com/docs/workspaces) with [Nodecode](https://nodecode.ai/) installed.
Nodecode is a terminal coding agent that runs as one Steel Bank Common Lisp (SBCL) process and evaluates Lisp in the running image, so what it defines persists across sessions.

## Prerequisites

Coder must have access to a running Docker socket, and the `coder` user must be a member of the `docker` group:

```sh
# Add coder user to Docker group
sudo usermod -aG docker coder

# Restart Coder server
sudo systemctl restart coder

# Test Docker
sudo -u coder docker ps
```

## Architecture

This template provisions the following resources:

- Docker container (ephemeral) from `codercom/example-base:ubuntu`
- Docker volume (persistent on `/home/coder`)
- `coder_script` (runs `https://nodecode.ai/install.sh` on workspace start)
- `coder_env` (adds `~/.local/bin` to `PATH` for every command the agent runs)
- `coder_app` (a Nodecode button that opens a terminal running `nodecode`)
- `coder_agent` (init script)

Nodecode installs into `~/.local` and keeps its config, credentials and layers in `~/.nodecode`, both on the persistent home volume.
The `coder_script` runs the installer only when `~/.local/bin/nodecode` is missing.

## Connect a model

Nodecode runs on Nodecode's own models, including Cyber v1, or on any OpenAI- or Anthropic-compatible provider.
Sign in with your Nodecode account inside a workspace terminal:

```sh
nodecode login
```

Approve the machine at the printed URL, or set `NODECODE_API_KEY` from a [Coder user secret](https://coder.com/docs/workspaces/user-secrets) so no browser is needed.
See the [Nodecode guide](https://coder.com/docs/workspaces/workspace-access/nodecode) for the config file and provider options.

> **Note**
> This template is designed to be a starting point! Edit the Terraform to extend the template to support your use case.
