---
name: pull-requests
description: "Guide for creating, updating, and following up on pull requests in the Coder repository. Use before opening a PR, editing a PR title or body, pushing commits that change PR scope, or following up on CI/check failures."
---

# Pull Requests

`coder/coder` squash-merges every PR with the title and body as the default commit message. Write the body so it stays accurate across follow-up commits and reads cleanly in `git log` a year from now.

## Title

Follow the title and scope rules in [AGENTS.md](../../../AGENTS.md#workflow) and [CONTRIBUTING.md](../../../CONTRIBUTING.md#commit-messages); CI lints them.

## Body

Default to 1 or 2 short prose paragraphs covering why the change exists, what behavior changes, and what the diff cannot show. For larger changes with multiple non-obvious decisions, tradeoffs, or known limitations, a short flat bullet list after the opening paragraph(s) is fine. Use one sentence or an upstream link for chores and dependency bumps.

Mention a decision only when a future reader might otherwise undo it or a reviewer needs to scrutinize it: state what was chosen or rejected and why. Distinguish operator or review constraints from choices you made when not specified, without adding a mandatory decisions or caveats slot to every PR. Do not invent reasons or results.

Include constraints, breaking or migration notes, stacked UI screenshots (`![description](url)`), concise benchmarks or measurements (before/after numbers or short `benchstat` output in a fenced block), and brief notes on verification beyond CI (such as E2E or UAT checks against a local dev server or live service) only when relevant. Omit routine CI-covered test, lint, or build commands and reports, implementation plans, decision logs, per-file or per-function change lists, test plans, and transient status. Do not use Markdown headings, tables, or `<details>` blocks in the body.

Write each paragraph and bullet on one line so GitHub soft-wraps it. Put issue or ticket references (`Closes CODAGT-123`, `Refs #123`, `Part of ...`) on their own line at the bottom after a blank line, with no trailing period. Keep everything that belongs with the PR in the body; post a PR comment only for raw dumps that cannot live cleanly in `git log` (long reproduction logs, profiler dumps), never as a companion summary or to relocate omitted boilerplate.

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

Larger change with decisions and manual verification:

```markdown
Coder decides whether a chat model reasons from its name, so unrecognized Gemini models show no thoughts and custom Azure deployments like `my-prod` fail with a 400. This adds a `capabilities.reasoning` setting (`off`, `on`, or `auto`) to every chat model across all provider types.

- Legacy `openai_config.reasoning_model` stays accepted on input and maps to `capabilities.reasoning` on provider types that honored it so no database migration is required; API responses return only the new field.
- Setting Reasoning to `off` suppresses effort and thinking parameters while keeping saved values intact (not specified; chosen over clearing stored config so toggling back preserves previous settings).
- `on` only overrides models unknown to the name rules; per-model effort levels are left for a follow-up.
- Verified manually on a local build against a live AI Gateway: an unknown Gemini model returned thoughts only with `on`, a custom-named Azure deployment answered only with `on`, and `off` stopped effort and pinned Google thinking options from being sent.

Part of CODAGT-123
```

## Lifecycle and CI

1. **Check for an existing PR** matching the head branch and base (any author); update it instead of creating another.
2. **Stay off `main`/`master`.** Use a feature branch, and never push to `origin/main` or `origin/master`.
3. **Default to draft.** Pass `--draft` to `gh pr create` unless asked for ready-for-review, and do not merge or mark ready unless explicitly asked.
4. **Match the full diff.** Re-read the diff against the base branch before writing or updating the title and body, and update them when follow-up commits change scope or behavior.
5. **Watch CI** after pushing with `gh pr checks <PR_NUMBER> --watch` (or `gh pr view <PR_NUMBER> --json statusCheckRollup`). On failure, inspect `gh run view <run-id> --log-failed`, fix it, rerun affected checks locally, and push.
