---
title: Emacs TRAMP
description: Use Emacs TRAMP to edit files and run commands in your Coder workspace over SSH.
---

With [TRAMP](https://www.gnu.org/software/tramp/) (Transparent Remote Access, Multiple Protocols), you edit files in your workspace from Emacs on your computer.
TRAMP connects to your workspace over SSH, using the SSH configuration that the Coder CLI writes.

<a id="connecting-to-a-workspace"></a>

## Connect to a workspace

1. Configure SSH for your workspaces:

   ```sh
   coder config-ssh
   ```

   Each workspace is now reachable by the host name `coder.<WORKSPACE NAME>`.
   For more about `coder config-ssh`, refer to [SSH](../ssh.md).

1. In Emacs, press `C-x d`, enter `/-:coder.<WORKSPACE NAME>:`, and press <kbd>Enter</kbd>.

Emacs opens Dired in the home directory of the workspace.

<a id="using-ssh"></a>

### Use SSH

By default, Emacs TRAMP uses Secure Copy Protocol (SCP) to access files in the workspace.
If you connect through a jump box or another complex network setup, use SSH instead.

To do so, add the following to your Emacs `init.el` file:

```lisp
(setq tramp-default-method "ssh")
```

Emacs then uses SSH when you open `/-:coder.<WORKSPACE NAME>:`.
This setting also tells `ansi-term` how to reach the workspace when it tracks directories.

## Directory tracking

### ansi-term

If you run a terminal in Emacs with `ansi-term` and connect to a workspace over SSH, Emacs might not update its `default-directory` to match the directory your shell is in.

To fix this:

1. Add the following to the shell profile file in the workspace, such as `~/.bashrc` for Bash or `~/.zshrc` for Zsh:

   ```sh
   ansi_term_announce_host() {
       printf '\033AnSiTh %s\n' "coder.$CODER_WORKSPACE_NAME"
   }

   ansi_term_announce_user() {
       printf '\033AnSiTu %s\n' "$USER"
   }

   ansi_term_announce_pwd() {
       printf '\033AnSiTc %s\n' "$PWD"
   }

   ansi_term_announce() {
       ansi_term_announce_host
       ansi_term_announce_user
       ansi_term_announce_pwd
   }

   cd()    { command cd    "$@"; ansi_term_announce_pwd; }
   pushd() { command pushd "$@"; ansi_term_announce_pwd; }
   popd()  { command popd  "$@"; ansi_term_announce_pwd; }

   ansi_term_announce
   ```

   Ansi Term expects the terminal running inside of it to send escape codes to inform Emacs of the hostname, user, and working directory.
   This code sends these escape codes and associated data whenever the terminal logs in and whenever the directory changes.

### eshell

The `eshell` mode tracks directories by default, so it needs no extra configuration.

## Language servers (code completion)

If you use [`lsp-mode`](https://emacs-lsp.github.io/lsp-mode) for code intelligence and completion, it needs extra configuration.

In your Emacs `init.el` file, register a Language Server Protocol (LSP) client with the `lsp-register-client` function, and tell `lsp-mode` how to find it on the remote machine.
For each LSP server you want to use in your workspace, add the following:

```lisp
(lsp-register-client (make-lsp-client :new-connection (lsp-tramp-connection "<LSP SERVER BINARY>")
              :major-modes '(<LANGUAGE MODE>)
              :remote? t
              :server-id '<LANGUAGE SERVER ID>))
```

This tells `lsp-mode` to look for a language server binary named `<LSP SERVER BINARY>` for use in `<LANGUAGE MODE>` on a machine named `coder.<WORKSPACE NAME>`.
Replace the values between angle brackets:

- `<LSP SERVER BINARY>` : The name of the language server binary, without any path components.
  For example, to use the Deno JavaScript language server, use the value `deno`.
- `<LANGUAGE MODE>`: The name of the Emacs major mode for which the language server should be used.
  For example, to turn on the language server for JavaScript development, use the value `web-mode`.
- `<LANGUAGE SERVER ID>`: The name that `lsp-mode` uses to refer to this language server.
  Output buffers and files might include this name.

Calling the `lsp-register-client` function tells `lsp-mode` the name of the LSP server binary.
The binary must also be on the path.
If the language server binary isn't on the path, modify `tramp-remote-path` so that `lsp-mode` knows in what directories to look for the LSP server.
To do this, use TRAMP connection profiles.
Connection profiles let you set variables based on the machine you're connected to.
Add the following to your `init.el`:

```lisp
(connection-local-set-profile-variables 'remote-path-lsp-servers
                                 '((tramp-remote-path . ("<PATH TO ADD>" tramp-default-remote-path))))
(connection-local-set-profiles '(:machine "coder.<WORKSPACE NAME>") 'remote-path-lsp-servers)
```

The `connection-local-set-profile-variables` function creates a new connection profile by the name `remote-path-lsp-servers`.
The `connection-local-set-profiles` function then specifies that this `remote-path-lsp-servers` connection profile should be used when connecting to a server named `coder.<WORKSPACE NAME>`.
Replace `<PATH TO ADD>` with the directory that contains the LSP server.

TRAMP and `lsp-mode` don't always work well together.
If language servers hang in the `starting` state, [set the `lsp-log-io` variable to `t`](https://github.com/emacs-lsp/lsp-mode/issues/2709#issuecomment-800868919) to log their input and output.

For more on configuring `lsp-mode` for TRAMP, refer to the [`lsp-mode` remote documentation](https://emacs-lsp.github.io/lsp-mode/page/remote/).
The [TRAMP `tramp-remote-path` documentation](https://www.gnu.org/software/emacs/manual/html_node/tramp/Remote-programs.html#Remote-programs) contains more examples and details of connection profiles.
