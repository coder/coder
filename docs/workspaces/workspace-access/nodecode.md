---
title: Nodecode
description: Install the Nodecode CLI in your Coder workspace, connect it to a model provider, and open it from the dashboard.
---

[Nodecode](https://nodecode.ai/) is a terminal coding agent that runs as one process in Steel Bank Common Lisp (SBCL) and evaluates Lisp in the running image, so what it defines persists across sessions.
Run it in your workspace from a workspace terminal, or open it from the dashboard.

## Install Nodecode

The Nodecode installer downloads the release for your workspace architecture and links the `nodecode` binary into `~/.local/bin`.
Add a `coder_env` resource so every command the workspace agent starts finds `~/.local/bin` on its `PATH`, and a `coder_script` resource to run the installer at workspace start:

```tf
resource "coder_env" "nodecode_path" {
  agent_id = coder_agent.main.id
  name     = "PATH"
  value    = "$PATH:/home/coder/.local/bin"
}

resource "coder_script" "nodecode" {
  agent_id           = coder_agent.main.id
  display_name       = "Install Nodecode"
  icon               = "/icon/nodecode.svg"
  run_on_start       = true
  start_blocks_login = true
  script             = <<-EOT
    #!/bin/sh
    set -e
    if [ ! -x "$HOME/.local/bin/nodecode" ]; then
      curl -fsSL https://nodecode.ai/install.sh | sh
    fi
  EOT
}
```

To install Nodecode in an existing workspace instead, run the installer in a terminal:

```sh
curl -fsSL https://nodecode.ai/install.sh | sh
```

The installer prints the release it installed and reports that the executable runs:

```text
nodecode: reading https://nodecode.ai/dl/stable-x86_64-linux
nodecode: release 4512b74b2
nodecode: downloading https://nodecode.ai/dl/nodecode-4512b74b2-x86_64-linux.tar.gz
nodecode: sha256 verified
nodecode: laid out 4512b74b2 at /home/coder/.local/share/nodecode/4512b74b2
nodecode: current is 4512b74b2
nodecode: linked /home/coder/.local/bin/nodecode
nodecode: the executable runs
```

## Connect a model

Nodecode runs on Nodecode's own models, including Cyber v1, or on any OpenAI- or Anthropic-compatible provider you configure in `~/.nodecode/config.jsonc`.
For Cyber v1, authenticate with your Nodecode account or an API key.

### Sign in with a Nodecode account

1. Open a terminal in your workspace.
1. Start the sign-in:

   ```sh
   nodecode login
   ```

   Nodecode prints a URL and a code and waits for you to approve the machine:

   ```text
   Open this page in a browser, on this machine or any other:
     https://nodecode.ai/cli?code=BCZM-8VAV&mode=api
     Code: BCZM-8VAV (the page shows the same code)
   ```

1. Open the URL in the browser on your local machine.
1. Sign in with your Nodecode account and approve the machine.

The key is saved to `~/.nodecode/auth.json` in the workspace.
A sign-in does not pick a model: start `nodecode`, run `/models`, and pick a `nodecode` model such as Cyber v1.
If your template does not keep your home directory between workspace restarts, sign in again after each restart, or [use an API key](#use-an-api-key).

### Use an API key

An API key in a [user secret](../user-secrets.md) signs Nodecode in on every workspace you own, without a browser.

1. Create a key at [nodecode.ai/account/keys](https://nodecode.ai/account/keys).
1. Store the key as a user secret with the environment variable `NODECODE_API_KEY`:

   ```sh
   echo -n "$NODECODE_KEY" | coder secret create nodecode-api-key --env NODECODE_API_KEY
   ```

1. Add the `nodecode` provider and Cyber v1 to `~/.nodecode/config.jsonc` in your workspace:

   ```jsonc
   {
     "general": { "default_model": { "provider": "nodecode", "model": "nodecode-cyber-v1" } },
     "providers": {
       "nodecode": { "sdk": "openai-completions", "base_url": "https://api.nodecode.ai/v1" }
     }
   }
   ```

1. Restart the workspace so Coder injects the secret.
1. Start Nodecode:

   ```sh
   nodecode
   ```

## Open Nodecode from the dashboard

A `coder_app` resource with a `command` adds a Nodecode button to the workspace that opens a terminal tab running Nodecode, without the command confirmation prompt:

```tf
resource "coder_app" "nodecode" {
  agent_id     = coder_agent.main.id
  slug         = "nodecode"
  display_name = "Nodecode"
  icon         = "/icon/nodecode.svg"
  command      = "nodecode"
}
```

## Learn more

- [Nodecode documentation](https://nodecode.ai/docs)
- [User secrets](../user-secrets.md)
- [Environment variables](../../templates/extending-templates/environment-variables.md)
