# docsclicheck

`docsclicheck` fails when the docs use a `coder` command, subcommand, or flag that the CLI doesn't have.
It builds the full command tree from `enterprise/cli`, including hidden commands and aliases, and checks:

- Inline code that starts with `coder `.
- Command lines in `sh`, `shell`, `bash`, `zsh`, `ps1`, and unlabeled code blocks, including `\` continuation lines.
- Lines after a `$ ` prompt in `console` code blocks.

It skips `docs/reference/cli` (generated), `docs/changelogs`, and `docs/.style`.

Run it with `make lint/docs-cli`.

To keep an intentional mention of a command that no longer exists, such as a removed command in an upgrade guide:

- Add `<!-- docsclicheck: ignore -->` to the end of the line.
- For a table or list, put `<!-- docsclicheck: off -->` before it and `<!-- docsclicheck: on -->` after it, each on its own line.
