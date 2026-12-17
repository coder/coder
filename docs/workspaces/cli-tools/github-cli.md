---
title: GitHub CLI
description: Use the GitHub CLI in a Coder workspace with the GitHub token from Coder external authentication.
---

Use the [GitHub CLI](https://cli.github.com/) (`gh`) in a Coder workspace without a separate `gh auth login`.
If your deployment connects to GitHub through external authentication, `gh` can use the token that Coder already holds for you.

## Prerequisites

- Your deployment has a GitHub external authentication provider.
  If it doesn't, ask your Coder administrator to [configure one](../../admin/external-auth.md#github), or sign in with `gh auth login` instead.
- `gh` installed in your workspace.
  To keep a tool you install yourself after a restart, refer to [Find out which directories survive a restart](../cli-tools.md#find-out-which-directories-survive-a-restart).

## Link your GitHub account

Link your GitHub account to Coder once, and every workspace you own can use the token.
Refer to [Link your Git account](../personalize/git.md#link-your-git-account).

## Find the provider ID

The provider ID is the ID that your Coder administrator gave the GitHub provider, such as `primary-github` or `github`.
The dashboard shows each provider's display name, not its ID.
To find the ID, use one of these methods:

- In a workspace terminal, run `coder external-auth access-token` with any ID that doesn't exist.
  The error detail lists each Git provider ID next to the URL pattern it matches.
- Ask your Coder administrator.

## Give `gh` the token

1. In a workspace terminal, set `GH_TOKEN` from Coder:

   ```sh
   export GH_TOKEN="$(coder external-auth access-token <provider-id>)"
   ```

1. Confirm that `gh` is signed in:

   ```sh
   gh auth status
   ```

`GH_TOKEN` lasts for the current shell only.
To set it in every new shell, add these lines to your shell startup file, such as `~/.bashrc`, from your [dotfiles](../personalize/workspace-dotfiles.md):

```sh
if token="$(coder external-auth access-token <provider-id> 2>/dev/null)"; then
  export GH_TOKEN="$token"
fi
```

The `if` check matters because, when you haven't linked your account, `coder external-auth access-token` prints a sign-in URL instead of a token and exits with code `1`.
Reading the token in each new shell also picks up a refreshed token when the old one expires.

To save the token in the GitHub CLI's own configuration instead, pipe it to `gh auth login`:

```sh
coder external-auth access-token <provider-id> | gh auth login --with-token
```

The GitHub CLI saves this token in your home directory, and it doesn't refresh when the token expires.

Git commands don't need `GH_TOKEN`.
Coder authenticates Git over HTTPS on its own, as described in [Git authentication and repositories](../personalize/git.md#use-git-over-https).

### GitHub Enterprise Server

For a GitHub Enterprise Server host, set `GH_HOST` to the host name and pass the token in `GH_ENTERPRISE_TOKEN` instead of `GH_TOKEN`:

```sh
export GH_HOST=github.example.com
export GH_ENTERPRISE_TOKEN="$(coder external-auth access-token <provider-id>)"
```

Refer to the GitHub CLI's [environment variables](https://cli.github.com/manual/gh_help_environment) for details.

## Troubleshooting

### `gh` says you're not signed in

Run the command without `export` to check what it returns:

```sh
coder external-auth access-token <provider-id>
```

- If it prints a URL, open the URL in your browser to link your GitHub account, then set `GH_TOKEN` again.
- If it prints `No matching external auth provider found in Coder`, the ID is wrong.
  Refer to [Find the provider ID](#find-the-provider-id).
- If it says `coder: command not found` or can't create an agent client, run it from a terminal that the Coder agent started, such as `coder ssh`, the web terminal, or your IDE's terminal.

## Learn more

- [Use CLI tools in your workspace](../cli-tools.md)
- [`coder external-auth access-token`](../../reference/cli/external-auth/access-token.md)
- [GitHub CLI manual](https://cli.github.com/manual/)
