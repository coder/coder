# Review changes to agent files

`make lint/agents` runs the agent documentation structure check and prints
advisory notices for changes to repository instructions, skills, included files,
and hook settings or scripts. The structure check retains its existing exit
status. Reviewers can inspect the named files in the Git diff. The notice
includes escaped paths and link targets, and reports selected invisible
characters by line and Unicode code point.

By default, the checker compares staged and working-tree files to `HEAD` and
includes untracked files that Git does not ignore. To review committed changes,
use `make lint/agents AGENTFILECHECK_BASE=origin/main` or run
`go run ./scripts/agentfilecheck -base origin/main` from the repository root.
Both commands compare the supplied revision to `HEAD`. CI compares the pull
request merge commit to its first parent.

The checker follows literal local includes up to 16 levels and recognizes
literal repository-relative script paths in Claude hook settings. It reports
unsupported references without resolving them. It reads symlinks as link text
and skips files larger than 256 KiB. If the base is unavailable, fetch it and
rerun the check. Findings are advisory and call for reviewer judgment.

To roll back the advisory check, remove the Go command from `lint/agents`.
