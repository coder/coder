---
name: pull-requests
description: "Guide for creating, updating, and following up on pull requests in the Coder repository. Use before opening a PR, editing a PR title or body, pushing commits that change PR scope, or following up on CI/check failures."
---

# Pull Requests

`coder/coder` squash-merges every PR with the title and body as the default commit message. Write the body so it stays accurate across follow-up commits and reads cleanly in `git log` a year from now.

## Title

Follow the title and scope rules in [AGENTS.md](../../../AGENTS.md#workflow) and [CONTRIBUTING.md](../../../CONTRIBUTING.md#commit-messages); CI lints them.

## Body

Default to 1 or 2 short prose paragraphs covering why the change exists, what behavior changes, and what the diff cannot show. Include constraints, measurements, breaking or migration notes, stacked UI screenshots (`![description](url)`), and links (`Closes #123`) only when relevant. Use one sentence or an upstream link for chores and dependency bumps.

Mention a decision only when a future reader might otherwise undo it: state what was rejected and why, noting who decided when it was not you. Do not invent reasons or results.

Omit implementation plans, decision logs, per-file or per-function change lists, test plans, verification reports, transient status, and lists of commands you ran. Do not use Markdown headings, tables, or `<details>` blocks in the body.

Write each paragraph on one line so GitHub soft-wraps it. Post a PR comment only for reviewer-needed evidence or actionable concerns that do not belong in `git log` (raw benchmark output, reproduction logs), never to relocate omitted boilerplate.

## Examples

Bug fix:

```markdown
Instead of removing the mappings of unhealthy coordinators entirely, mark them as lost. This prevents peers from disappearing from other peers if a coordinator misses a heartbeat.
```

Non-trivial fix with external constraint and link:

```markdown
Prevents the VPN startup from hanging for 5 minutes due to a startup backoff if `wintun.dll` cannot be loaded.

Because the `wintun` package doesn't expose an easy `Load() error` method for us, the only way for us to force it to load (without unwanted side effects) is through `wintun.Version()` which doesn't return an error message.

So, we call that function so the `wintun` package loads the DLL and configures the logging properly, then we try to load the DLL ourselves. `LoadLibraryEx` will not load the library multiple times and returns a reference to the existing library.

Closes https://github.com/coder/coder-desktop-windows/issues/24
```

## Lifecycle and CI

1. **Check for an existing PR** matching the head branch and base (any author); update it instead of creating another.
2. **Stay off `main`/`master`.** Use a feature branch, and never push to `origin/main` or `origin/master`.
3. **Default to draft.** Pass `--draft` to `gh pr create` unless asked for ready-for-review, and do not merge or mark ready unless explicitly asked.
4. **Match the full diff.** Re-read the diff against the base branch before writing or updating the title and body, and update them when follow-up commits change scope or behavior.
5. **Watch CI** after pushing with `gh pr checks <PR_NUMBER> --watch` (or `gh pr view <PR_NUMBER> --json statusCheckRollup`). On failure, inspect `gh run view <run-id> --log-failed`, fix it, rerun affected checks locally, and push.
