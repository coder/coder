---
title: Git providers
description: Configure Git providers so Coder Agents can show pull request diffs in the in-chat viewer.
---

Coder Agents leverages your existing [external authentication](../../admin/external-auth.md) configuration to power the in-chat diff viewer.
Self-hosted GitHub Enterprise deployments require one additional setting (`API_BASE_URL`) for this feature to work.
The diff viewer supports GitHub, GitLab, Gitea, and Forgejo.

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

## Gitea and Forgejo configuration

Forgejo uses the `gitea` external auth type.
Register an OAuth application on your Git server with the [Gitea callback URL](../../admin/external-auth.md#gitea) for your Coder deployment.
For a self-hosted instance, set `AUTH_URL` to your instance’s OAuth authorization URL.
Coder derives the default token, validation, and API URLs from its scheme and host.
For Forgejo, set `DISPLAY_NAME` to show Forgejo on the link button.

```dotenv
CODER_EXTERNAL_AUTH_0_ID="gitea"
CODER_EXTERNAL_AUTH_0_TYPE=gitea
CODER_EXTERNAL_AUTH_0_CLIENT_ID=xxxxxx
CODER_EXTERNAL_AUTH_0_CLIENT_SECRET=xxxxxxx
CODER_EXTERNAL_AUTH_0_AUTH_URL="https://git.example.com/login/oauth/authorize"
CODER_EXTERNAL_AUTH_0_DISPLAY_NAME="Forgejo"
```

The default scopes (`read:repository write:repository read:user`) cover clone, push, and the pull request data the diff viewer reads.

If you serve the instance under a subpath, set `TOKEN_URL`, `VALIDATE_URL`, and `API_BASE_URL` to their full URLs.
For example, use `https://example.com/git/login/oauth/access_token`, `https://example.com/git/login/oauth/userinfo`, and `https://example.com/git/api/v1`.
Coder uses `API_BASE_URL` to build the pull request and repository links.

## Known limitations

### GitLab

The GitLab provider has some semantic differences compared to the GitHub provider:

- **Approved** uses GitLab's threshold-based approval (for example, "all required approvals met") rather than GitHub's "at least one approval and no changes requested" model.
- **Changes requested** has no GitLab equivalent.
  This field is always reported as `false`.
- **Reviewer count** only counts users who have approved, not all assigned reviewers.

These gaps are tracked internally and might be refined in future releases.

### Gitea and Forgejo

- **Branch diffs** before a pull request exists require Gitea 1.27 or later.
  Forgejo and earlier Gitea releases can't return a branch diff through the API.
  On those servers, the diff viewer shows an error until you open a pull request.
- **Branch to pull request lookup** uses a server-side branch filter on Forgejo.
  Gitea ignores that filter, so Coder checks up to 10 pages of open pull requests and requests 50 entries per page.
  If your server caps pages below 50 entries, Coder checks fewer than 500 pull requests.
  Coder can miss a matching pull request beyond the first 10 pages.
- **Approved** and **Changes requested** use each reviewer's latest decisive review from the first page of reviews.
  Approvals that Gitea marks as stale after new commits still count unless the review was dismissed.
- **Refresh cost** depends on whether Coder has found a pull request.
  Before that, each refresh makes up to 10 requests to search the open pull requests on Gitea.
  Afterward, each refresh makes three API requests (pull request, commit count, and reviews).
  Unlike the GitHub provider, responses aren't cached with conditional requests.
- **Token revocation** requires revoking the token on the Git server after unlinking the external auth account in Coder.
  Revoke it from the user's **Settings** > **Applications** page on the Gitea or Forgejo instance.

## Troubleshooting

### Diffs not appearing on GHE

Add `API_BASE_URL` to your GHE external auth config and restart Coder.
Diffs should appear within a couple of minutes.

### Users not seeing diffs

The chat owner must have linked their account through the relevant external auth provider.

<a id="checking-logs"></a>

### Check logs

Look for gitsync warnings such as `no provider for origin` or `resolve token` errors.
