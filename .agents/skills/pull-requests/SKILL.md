---
name: pull-requests
description: "Guide for creating, updating, and following up on pull requests in the Coder repository. Use before opening a PR, editing a PR title or body, pushing commits that change PR scope, or following up on CI/check failures."
---

# Pull Requests

`coder/coder` squash-merges every PR using the title and body as the default commit message. Write for two readers: the reviewer checking the diff today and someone reading `git log` a year from now.

## Title

Follow the title and scope rules in [AGENTS.md](../../../AGENTS.md#workflow) and [CONTRIBUTING.md](../../../CONTRIBUTING.md#commit-messages); CI lints them.

## Body

Focus on what the diff and CI cannot show: why the change exists, what behavior changes, and non-obvious constraints, tradeoffs, or rejected alternatives. Surface design choices a reviewer should scrutinize or a future reader might otherwise undo, making clear what came from the operator or prior review versus choices you made yourself. Include evidence beyond CI when it helps the reviewer, such as UI screenshots (`![description](url)`), verification against a dev server or live environment, or benchmarks and measurements.

Leave diff narration to `git diff`, routine checks to CI, and working artifacts (implementation plans, process logs, raw tool output) out of the history. Do not invent reasons or results, and keep the body accurate if follow-up commits change scope or behavior.

Let form follow content: match length and structure to the change rather than filling out a fixed template. Use prose for narrative, bullet lists for distinct points, and small Markdown tables when comparing metrics or dimensions side by side; distill benchmarks into key numbers and methodology so a reviewer can question them rather than pasting raw output or burying numbers in prose. When reviewers need bulky backing evidence that does not belong in `git log` (such as verbatim before/after samples, raw reproduction logs, or profiler dumps), keep the distilled signal in the body and post the raw proof in a PR comment rather than dumping it into the body or using a comment as a summary.

Soft-wrap paragraphs and bullets on one line so GitHub wraps naturally. Put issue or ticket references (`Closes CODAGT-123`, `Refs #123`, `Part of ...`) on their own line at the bottom after a blank line, with no trailing period. Put any AI attribution on the last line after a blank line; if no other attribution format is specified in your context, use `> 🤖 Generated with <tool>.` (for example, `> 🤖 Generated with Coder Agents.`).

## Examples

Small bug fix:

```markdown
Instead of removing the mappings of unhealthy coordinators entirely, mark them as lost. This prevents peers from disappearing from other peers if a coordinator misses a heartbeat.
```

Fix with an external constraint:

```markdown
Prevents the VPN startup from hanging for 5 minutes due to a startup backoff if `wintun.dll` cannot be loaded.

Because the `wintun` package doesn't expose an easy `Load() error` method for us, the only way for us to force it to load (without unwanted side effects) is through `wintun.Version()` which doesn't return an error message.

So, we call that function so the `wintun` package loads the DLL and configures the logging properly, then we try to load the DLL ourselves. `LoadLibraryEx` will not load the library multiple times and returns a reference to the existing library.

Closes https://github.com/coder/coder-desktop-windows/issues/24
```

Larger feature with decisions and manual verification:

```markdown
Coder decides whether a chat model reasons from its name, so unrecognized Gemini models show no thoughts and custom Azure deployments like `my-prod` fail with a 400. This adds a `capabilities.reasoning` setting (`off`, `on`, or `auto`) to every chat model across all provider types.

- Legacy `openai_config.reasoning_model` stays accepted on input and maps to `capabilities.reasoning` on provider types that honored it so no database migration is required; API responses return only the new field.
- Setting Reasoning to `off` suppresses effort and thinking parameters while keeping saved values intact, chosen over clearing stored config so toggling back preserves previous settings.
- `on` only overrides models unknown to the name rules; per-model effort levels are left for a follow-up.
- Verified on a local build against a live AI Gateway: an unknown Gemini model returned thoughts only with `on`, a custom-named Azure deployment answered only with `on`, and `off` stopped effort and pinned Google thinking options from being sent.

Part of CODAGT-123
```

## Lifecycle and CI

1. **Check for an existing PR** matching the same repository's head branch and base (any author, excluding fork PRs since `gh pr list --head <branch>` also matches cross-repository branches, e.g. filter with `select(.isCrossRepository | not)`); update it instead of creating another.
2. **Stay off `main`/`master`.** Use a feature branch, and never push to `origin/main` or `origin/master`.
3. **Default to draft.** Pass `--draft` to `gh pr create` unless asked for ready-for-review, and do not merge or mark ready unless explicitly asked.
4. **Match the full diff.** Re-read the diff against the base branch before writing or updating the title and body, and update them when follow-up commits change scope or behavior.
5. **Watch CI** after pushing with `gh pr checks <PR_NUMBER> --watch` (or `gh pr view <PR_NUMBER> --json statusCheckRollup`). On failure, inspect `gh run view <run-id> --log-failed`, fix it, rerun affected checks locally, and push.
