---
title: Git authentication and repositories
description: Link your Git account, authenticate Git over HTTPS or SSH, set your commit identity, and clone repositories in a Coder workspace.
---

Git in a Coder workspace can authenticate to your Git host without you copying keys or tokens into the workspace.
This page shows how to link your Git account, choose between HTTPS and SSH, check your commit identity, and clone a repository.

Coder authenticates Git in two ways:

| Remote URL                                       | How Coder authenticates                                             | What you set up                                              |
|--------------------------------------------------|---------------------------------------------------------------------|--------------------------------------------------------------|
| HTTPS, such as `https://github.com/org/repo.git` | The token from your linked Git account, through Git's `GIT_ASKPASS` | [Link your Git account](#link-your-git-account)              |
| SSH, such as `git@github.com:org/repo.git`       | Your Coder SSH key, through `GIT_SSH_COMMAND`                       | [Add your Coder SSH key](#use-git-over-ssh) to your Git host |

## Link your Git account

Linking your Git account uses external authentication, which your Coder administrator sets up for each Git host.
If no provider is listed, ask your administrator to [configure external authentication](../../admin/external-auth.md).

You can link your account in two places:

- **When you create a workspace:** if the template uses a Git provider, the create form shows an **External authentication** section.
  Select **Login with** and the provider name, such as **Login with GitHub**, and approve access.
  The button changes to **Authenticated**.
- **In your account settings:** select your avatar, then select **Account** > **External authentication**.
  Select **Click to login** next to the provider, and approve access.

You link each provider once, and every workspace you own uses the link.
To remove a link, open the menu next to the provider on the **External authentication** page and select **Unlink**.

## Use Git over HTTPS

When Git needs credentials for an HTTPS remote, Coder answers through `GIT_ASKPASS`, which the workspace agent sets in every session.
Coder picks the provider that matches the remote's host and supplies your token.

If you haven't linked that provider yet, Git prints a sign-in URL and waits:

```text
Open the following URL to authenticate with Git:
https://coder.example.com/external-auth/primary-github
```

Open the URL, approve access, and Git continues.

Other tools can read the same token with [`coder external-auth access-token`](../../reference/cli/external-auth/access-token.md).
For an example, refer to [GitHub CLI](../cli-tools/github-cli.md).

## Use Git over SSH

Coder creates an SSH key pair for your account.
The workspace agent sets `GIT_SSH_COMMAND` so that Git over SSH offers this key.
Keys that you add to `~/.ssh` in the workspace take precedence over the Coder key.

### Add your public key to your Git host

To use the Coder key, copy its public key:

<div class="tabs">

#### Dashboard

1. Select your avatar, then select **Account** > **SSH keys**.
1. Copy the public key.

#### CLI

On a machine where you are signed in to the Coder CLI with `coder login`, run:

```sh
coder publickey
```

#### REST API

Send `GET /api/v2/users/me/gitsshkey`.
The `public_key` field holds the key:

```sh
curl "$CODER_URL/api/v2/users/me/gitsshkey" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN"
```

Refer to [Get user Git SSH key](../../reference/api/users.md#get-user-git-ssh-key).

</div>

Then add the key to your Git host account, for example in [GitHub](https://docs.github.com/en/authentication/connecting-to-github-with-ssh/adding-a-new-ssh-key-to-your-github-account) or [GitLab](https://docs.gitlab.com/user/ssh/#add-an-ssh-key-to-your-gitlab-account).

If an SSH Git command fails to authenticate, Coder prints your public key and the GitHub and GitLab pages where you can add it.

### Regenerate your SSH key

To replace the key, regenerate it:

<div class="tabs">

#### Dashboard

1. Select your avatar, then select **Account** > **SSH keys**.
1. Select **Regenerate...**.
1. In the **Regenerate SSH key?** dialog, select **Confirm**.

#### CLI

```sh
coder publickey --reset
```

Add `-y` to skip the confirmation prompt.

#### REST API

Send `PUT /api/v2/users/me/gitsshkey`.
The response holds the new public key in `public_key`:

```sh
curl -X PUT "$CODER_URL/api/v2/users/me/gitsshkey" \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN"
```

Refer to [Regenerate user SSH key](../../reference/api/users.md#regenerate-user-ssh-key).

</div>

After you regenerate the key, replace the old key on each Git host where you added it.
You don't need to rebuild your workspaces: Git over SSH fetches the current key from Coder each time it connects.

## Use Git in tmux, scripts, and coding agents

The workspace agent sets `GIT_ASKPASS`, `GIT_SSH_COMMAND`, and the variables that the `coder` command needs in each session it starts.
These sessions include SSH sessions, terminals, apps, and startup scripts, and the processes they start, such as tmux or a coding agent.
A process that the agent didn't start, such as a system service, doesn't have these variables, so Git can't authenticate through Coder.

To check a shell, run:

```sh
env | grep -E '^GIT_(ASKPASS|SSH_COMMAND)='
```

If the output is empty, start the tool from a Coder session instead, such as `coder ssh`, the web terminal, or your IDE's terminal.

## Check your commit identity

Coder doesn't set your Git name and email on its own.
Many templates set `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL`, `GIT_COMMITTER_NAME`, and `GIT_COMMITTER_EMAIL` from your Coder account's name and email.

1. Check the identity that Git uses:

   ```sh
   git var GIT_AUTHOR_IDENT
   ```

1. If it's wrong or empty, set it in your Git configuration:

   ```sh
   git config --global user.name "Dave Developer"
   git config --global user.email "dave@example.com"
   ```

Environment variables that the template sets take precedence over `git config`.
To keep your Git configuration across rebuilds, store it in your [dotfiles](./dotfiles.md).

In a shared workspace, Git uses the owner's identity and credentials.
Refer to [Shared workspaces](../share.md#git-identity-and-credentials).

<a id="cloning-git-repositories"></a>

## Clone a repository

Your template might clone repositories for you when the workspace starts.
If it doesn't, clone with Git in a workspace terminal:

```sh
git clone https://github.com/org/repo.git
```

Clone into your home directory so that the repository survives a restart.
To find out which directories persist, refer to [Use CLI tools in your workspace](../cli-tools/index.md#find-out-which-directories-survive-a-restart).

To have every new workspace clone a repository, ask your template administrator to [add the Git Clone module](../../templates/extending-templates/modules.md#clone-a-git-repository).

## Learn more

- [External authentication](../../admin/external-auth.md) for administrators
- [User secrets](./user-secrets.md)
- [GitHub CLI](../cli-tools/github-cli.md)
