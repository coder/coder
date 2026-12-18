# docsclicheck

`docsclicheck` fails when the docs use a `coder` command, subcommand, or flag that the CLI doesn't have, a deprecated one, or an alias in place of the name that the docs use.
It builds the full command tree from `enterprise/cli`, including hidden commands and aliases, and checks:

- Inline code that starts with `coder `.
- Command lines in `sh`, `shell`, `bash`, `zsh`, `ps1`, and unlabeled code blocks, including `\` continuation lines.
- Lines after a `$ ` prompt in `console` code blocks.

It skips `docs/reference/cli` (generated), `docs/changelogs`, and `docs/.style`.

Run it with `make lint/docs-cli`.

## Names

- A command is deprecated when it sets `Deprecated`. A flag is deprecated when it sets `UseInstead`. The message says what to use instead.
- The docs write every command by its canonical name (the first word of `Use`), not an alias.
- To prefer an alias, or to mark a command deprecated that doesn't set `Deprecated`, add it to `defaultOverrides` in `check.go`. Pick an alias by meaning first, then length.

## Intentional mentions

To keep an intentional mention of a command that no longer exists or is deprecated, such as in an upgrade guide:

- Add `<!-- docsclicheck: ignore -->` to the end of the line.
- For a table or list, put `<!-- docsclicheck: off -->` before it and `<!-- docsclicheck: on -->` after it, each on its own line.
