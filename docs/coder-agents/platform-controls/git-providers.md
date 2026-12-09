---
title: Git providers
description: Configure Git providers so Coder Agents can show pull request diffs in the in-chat viewer.
---

Coder Agents leverages your existing [external authentication](../../admin/external-auth.md) configuration to power the in-chat diff viewer.
Self-hosted GitHub Enterprise deployments require one additional setting (`API_BASE_URL`) for this feature to work.

## GitHub Enterprise configuration

For public `github.com`, no additional configuration is needed.

For self-hosted GitHub Enterprise, add `API_BASE_URL` to your [existing configuration](../../admin/external-auth.md#github-enterprise):

```dotenv
CODER_EXTERNAL_AUTH_0_ID="primary-github"
CODER_EXTERNAL_AUTH_0_TYPE=github
CODER_EXTERNAL_AUTH_0_CLIENT_ID=xxxxxx
CODER_EXTERNAL_AUTH_0_CLIENT_SECRET=xxxxxxx
CODER_EXTERNAL_AUTH_0_AUTH_URL="https://github.example.com/login/oauth/authorize"
CODER_EXTERNAL_AUTH_0_TOKEN_URL="https://github.example.com/login/oauth/access_token"
CODER_EXTERNAL_AUTH_0_VALIDATE_URL="https://github.example.com/api/v3/user"
CODER_EXTERNAL_AUTH_0_API_BASE_URL="https://github.example.com/api/v3"
CODER_EXTERNAL_AUTH_0_REGEX=github\.example\.com
```

Without `API_BASE_URL`, Coder defaults to `https://api.github.com`.
Clone and push still work (they use `AUTH_URL` and `TOKEN_URL` directly), but the diff viewer silently fails because Coder builds its URL-matching patterns from the API base URL.

> [!NOTE]
> If you have both a `github.com` and a GitHub Enterprise (GHE) external auth config, only the GHE config needs `API_BASE_URL`.

## GitLab configuration

For `gitlab.com`, no additional `API_BASE_URL` is needed.
Coder automatically derives it from your `AUTH_URL` for self-hosted instances.

### Required scopes

The default GitLab scopes (`read_user`) are sufficient for basic authentication.
To use merge request features (diffs, status checks) with Coder Agents, configure:

```dotenv
CODER_EXTERNAL_AUTH_0_ID="primary-gitlab"
CODER_EXTERNAL_AUTH_0_TYPE=gitlab
CODER_EXTERNAL_AUTH_0_CLIENT_ID=xxxxxx
CODER_EXTERNAL_AUTH_0_CLIENT_SECRET=xxxxxxx
CODER_EXTERNAL_AUTH_0_SCOPES="write_repository read_api"
```

The `read_api` scope grants read access to the API (needed for fetching merge request metadata and diffs).
The `write_repository` scope allows pushing commits and creating merge requests.

### Self-hosted GitLab

For self-hosted GitLab, set `AUTH_URL` and `TOKEN_URL` to your instance.
Coder derives `API_BASE_URL` automatically from `AUTH_URL`:

```dotenv
CODER_EXTERNAL_AUTH_0_ID="primary-gitlab"
CODER_EXTERNAL_AUTH_0_TYPE=gitlab
CODER_EXTERNAL_AUTH_0_CLIENT_ID=xxxxxx
CODER_EXTERNAL_AUTH_0_CLIENT_SECRET=xxxxxxx
CODER_EXTERNAL_AUTH_0_AUTH_URL="https://gitlab.example.com/oauth/authorize"
CODER_EXTERNAL_AUTH_0_TOKEN_URL="https://gitlab.example.com/oauth/token"
CODER_EXTERNAL_AUTH_0_SCOPES="write_repository read_api"
CODER_EXTERNAL_AUTH_0_REGEX=gitlab\.example\.com
```

> [!NOTE]
> You can also set `API_BASE_URL` explicitly if needed (for example, `https://gitlab.example.com/api/v4`), but this is usually unnecessary.

## Known limitations

### Multiple providers matching a repository

For chat diffs, status checks, and file expansion, Coder uses the first matching configuration that can resolve the repository and supply a token.
Chat diffs and status checks use the chat owner's linked account.
Expanding a file in a diff uses the viewer's own linked account, so viewers can see a shared diff without being able to expand its files.

Coder checks explicitly configured providers in this order:

1. Configuration file entries in the order they appear.
1. `CODER_EXTERNAL_AUTH_<n>` entries in ascending numeric index order.
1. Legacy `CODER_GITAUTH_<n>` entries in ascending numeric index order.

To prefer one configuration over another under the same environment variable prefix, give it a lower index.
For each prefix, keep provider indices consecutive starting at `0`.
To avoid relying on order, use nonoverlapping `_REGEX` patterns (`regex` in the configuration file).
If the Git provider denies access with the selected token, Coder does not retry with another configuration.
Workspace Git authentication can use a different configuration because it considers providers declared by the workspace template.

### GitLab

The GitLab provider has some semantic differences compared to the GitHub provider:

- **Approved** uses GitLab's threshold-based approval (for example, "all required approvals met") rather than GitHub's "at least one approval and no changes requested" model.
- **Changes requested** has no GitLab equivalent.
  This field is always reported as `false`.
- **Reviewer count** only counts users who have approved, not all assigned reviewers.

These gaps are tracked internally and might be refined in future releases.

### Diff context expansion

You can expand unchanged lines in GitHub and GitHub Enterprise pull request and branch diffs.
GitLab merge request and remote branch diffs don't support context expansion.

In a shared chat, Coder loads the diff with the chat owner's token and reads unchanged lines at the diff's head commit with the viewer's token.
To expand context, link your own account to the repository's external authentication provider.

Context expansion requires files encoded in 8-bit Unicode Transformation Format (`UTF-8`).
It doesn't support files larger than 1&nbsp;MiB, Git Large File Storage (LFS) files, or submodules.

## Troubleshooting

### Diffs not appearing on GHE

Add `API_BASE_URL` to your GHE external auth config and restart Coder.
Diffs should appear within a couple of minutes.

### Users not seeing diffs

The chat owner must have linked their account through the relevant external auth provider.

<a id="checking-logs"></a>

### Check logs

Enable [server debug logging](../../admin/monitoring/logs.md#coderd-logs).
Look for `refresh chat diff status` entries with `resolve git access` errors, such as `no provider for origin`.
