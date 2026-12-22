#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
# The fixture sets hook flags explicitly for each case; ignore caller overrides.
unset CODERDEV_HOOK_RUN_ALL CODER_HOOK_RUN_ALL CODERDEV_HOOK_SKIP_PACKAGE_TESTS
unset TEST_TIMEOUT TEST_NUM_PARALLEL_PACKAGES TEST_NUM_PARALLEL_TESTS
# Hooks can pass Git's repository-local environment to this script.
while IFS= read -r var; do
	unset "$var"
done < <(git rev-parse --local-env-vars)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
repo="$tmp/repo"
mkdir -p "$repo/scripts/githooks" "$repo/scripts" "$repo/coderd" "$repo/site/src" "$tmp/bin"
cp "$root/scripts/githooks/pre-commit" "$repo/scripts/githooks/pre-commit"
cp "$root/scripts/githooks/pre-push" "$repo/scripts/githooks/pre-push"
cp "$root/scripts/format_files.sh" "$repo/scripts/format_files.sh"

for tool in make pnpm shfmt shellcheck terraform go; do
	cat >"$tmp/bin/$tool" <<'SH'
#!/bin/sh
printf '%s:%s\n' "$(basename "$0")" "$*" >> "$CHECK_LOG"
SH
	chmod +x "$tmp/bin/$tool"
done
cat >"$repo/scripts/format_go_file.sh" <<'SH'
#!/bin/sh
printf 'format-go:%s\n' "$*" >> "$CHECK_LOG"
SH
chmod +x "$repo/scripts/format_go_file.sh"

git -C "$repo" init -q
git -C "$repo" config user.name 'Hook Test'
git -C "$repo" config user.email hook-test@example.invalid
git -C "$repo" config coder.pre-commit true
git -C "$repo" config coder.pre-push true
git -C "$repo" add .
git -C "$repo" -c core.hooksPath=/dev/null commit -qm initial
git -C "$repo" update-ref refs/remotes/origin/main "$(git -C "$repo" rev-parse HEAD)"

export CHECK_LOG="$tmp/calls"
export PATH="$tmp/bin:$PATH"
run_hook() {
	(cd "$repo" && bash scripts/githooks/pre-commit)
}
run_push_hook() {
	local base=$1
	local head=$2
	printf 'refs/heads/fast %s refs/heads/fast %s\n' "$head" "$base" |
		(cd "$repo" && bash scripts/githooks/pre-push)
}
commit_fixture() {
	git -C "$repo" -c core.hooksPath=/dev/null commit -qm fixture
}
assert_calls() {
	if ! diff -u "$tmp/expected" "$CHECK_LOG"; then
		echo 'Unexpected hook commands' >&2
		exit 1
	fi
}

printf 'package coderd\n' >"$repo/coderd/example.go"
git -C "$repo" add coderd/example.go
: >"$CHECK_LOG"
touch "$repo/notes.txt"
run_hook >"$tmp/output" 2>&1 || {
	cat "$tmp/output"
	exit 1
}
grep -Fq 'notes.txt' "$tmp/output"
printf 'format-go:coderd/example.go\nmake:lint/emdash\n' >"$tmp/expected"
assert_calls
commit_fixture

printf 'SELECT 1;\n' >"$repo/coderd/example.sql"
git -C "$repo" add coderd/example.sql
: >"$CHECK_LOG"
run_hook
printf 'make:gen\nmake:lint/emdash\n' >"$tmp/expected"
assert_calls
commit_fixture

printf 'export const value = 1;\n' >"$repo/site/src/example.ts"
git -C "$repo" add site/src/example.ts
: >"$CHECK_LOG"
run_hook
printf 'make:-s site/node_modules/.installed\npnpm:exec biome format --no-errors-on-unmatched --write ../site/src/example.ts\nmake:lint/emdash\n' >"$tmp/expected"
assert_calls
commit_fixture

# A mixed staged batch keeps distinct path arguments intact and runs each tool once.
go_name="coderd/with 'quote' and "'$'".go"
ts_name="site/src/with 'quote' and "'$'".tsx"
printf 'package coderd\n' >"$repo/$go_name"
printf 'package coderd\n' >"$repo/coderd/other.go"
printf 'export const value = 2;\n' >"$repo/$ts_name"
printf 'export const value = 3;\n' >"$repo/site/src/other.ts"
printf '#!/bin/sh\ntrue\n' >"$repo/scripts/check.sh"
printf 'locals {}\n' >"$repo/example.tf"
printf '| A |\n' >"$repo/notes.md"
git -C "$repo" add "$go_name" coderd/other.go "$ts_name" site/src/other.ts scripts/check.sh example.tf notes.md
: >"$CHECK_LOG"
run_hook
printf 'format-go:coderd/other.go %s\nmake:-s site/node_modules/.installed\npnpm:exec biome format --no-errors-on-unmatched --write ../site/src/other.ts ../%s\nshfmt:-w scripts/check.sh\nshellcheck:--external-sources scripts/check.sh\nterraform:fmt example.tf\nmake:-s node_modules/.installed\npnpm:exec markdown-table-formatter notes.md\nmake:lint/emdash\n' "$go_name" "$ts_name" >"$tmp/expected"
assert_calls
commit_fixture

printf '# changed\n' >"$repo/README.md"
git -C "$repo" add README.md
: >"$CHECK_LOG"
(cd "$repo" && CODERDEV_HOOK_RUN_ALL=1 bash scripts/githooks/pre-commit)
printf 'make:pre-commit\n' >"$tmp/expected"
assert_calls
: >"$CHECK_LOG"
(cd "$repo" && CODER_HOOK_RUN_ALL=1 bash scripts/githooks/pre-commit)
assert_calls
commit_fixture

base=$(git -C "$repo" rev-parse HEAD)
printf 'package coderd\n// changed\n' >"$repo/coderd/example.go"
printf 'package coderd\n' >"$repo/coderd/other.go"
printf 'export const value = 2;\n' >"$repo/site/src/example.ts"
git -C "$repo" add coderd/example.go coderd/other.go site/src/example.ts
commit_fixture
head=$(git -C "$repo" rev-parse HEAD)
: >"$CHECK_LOG"
run_push_hook "$base" "$head"
printf 'make:test TEST_PACKAGES=./coderd\ngo:vet -tags=testsmallbatch ./coderd\n' >"$tmp/expected"
assert_calls

: >"$CHECK_LOG"
CODERDEV_HOOK_SKIP_PACKAGE_TESTS=1 run_push_hook "$base" "$head"
printf 'make:test TEST_PACKAGES=./coderd RUN=^$\ngo:vet -tags=testsmallbatch ./coderd\n' >"$tmp/expected"
assert_calls

: >"$CHECK_LOG"
git -C "$repo" checkout -q --detach "$base"
run_push_hook 0000000000000000000000000000000000000000 "$head" 2>"$tmp/push-warning"
grep -Fq 'not checked out' "$tmp/push-warning"
git -C "$repo" checkout -q --detach "$head"
printf 'make:test TEST_PACKAGES=./coderd\ngo:vet -tags=testsmallbatch ./coderd\n' >"$tmp/expected"
assert_calls

: >"$CHECK_LOG"
CODERDEV_HOOK_RUN_ALL=1 CODERDEV_HOOK_SKIP_PACKAGE_TESTS=1 run_push_hook "$base" "$head"
printf 'make:pre-push\n' >"$tmp/expected"
assert_calls
: >"$CHECK_LOG"
CODER_HOOK_RUN_ALL=1 CODERDEV_HOOK_SKIP_PACKAGE_TESTS=1 run_push_hook "$base" "$head"
assert_calls

base=$head
mkdir "$repo/moved"
git -C "$repo" mv coderd/example.go moved/example.go
commit_fixture
head=$(git -C "$repo" rev-parse HEAD)
: >"$CHECK_LOG"
run_push_hook "$base" "$head"
printf 'make:test TEST_PACKAGES=./coderd ./moved\ngo:vet -tags=testsmallbatch ./coderd ./moved\n' >"$tmp/expected"
assert_calls

base=$head
printf 'more docs\n' >>"$repo/README.md"
git -C "$repo" add README.md
commit_fixture
head=$(git -C "$repo" rev-parse HEAD)
: >"$CHECK_LOG"
run_push_hook "$base" "$head"
: >"$tmp/expected"
assert_calls

base=$head
printf 'module example.invalid/test\n' >"$repo/go.mod"
git -C "$repo" add go.mod
commit_fixture
head=$(git -C "$repo" rev-parse HEAD)
: >"$CHECK_LOG"
run_push_hook "$base" "$head"
printf 'make:pre-push\n' >"$tmp/expected"
assert_calls

echo 'Hook classification checks passed.'
