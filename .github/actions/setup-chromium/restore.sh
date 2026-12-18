#!/usr/bin/env bash
set -euo pipefail

version=$(node -p "require('./package.json').devDependencies['@playwright/test']")
name=$(bash "$GITHUB_ACTION_PATH/bundle-name.sh" "$version")
api="repos/$GITHUB_REPOSITORY/actions"
work=$(mktemp -d "$RUNNER_TEMP/chromium.XXXXXXXX")

restore() {
	local runs match id sha
	# Only the warmer dispatched on main may supply executables, never PR artifacts.
	runs=$(gh api -X GET "$api/workflows/warm-chromium.yaml/runs" -f event=workflow_dispatch \
		-f branch=main -f status=success -F per_page=100 --jq '[.workflow_runs[].id]') || return 1
	match=$(gh api -X GET "$api/artifacts" -f name="$name" -F per_page=100 | jq -r --argjson runs "$runs" \
		'first(.artifacts[] | select(.expired == false and (.workflow_run.id | IN($runs[]))) | [.id, .workflow_run.head_sha] | @tsv) // empty') || return 1
	[[ -n $match ]] || return 1
	read -r id sha <<<"$match"
	# The runs API returns a short ref name, not a fully qualified branch ref.
	gh api "repos/$GITHUB_REPOSITORY/compare/main...$sha" --jq '.ahead_by' | grep -qx 0 || return 1
	gh api "$api/artifacts/$id/zip" >"$work/bundle.zip" || return 1
	mkdir "$work/browsers" || return 1
	unzip -p "$work/bundle.zip" chromium.tar.zst | tar --zstd -xf - -C "$work/browsers" || return 1
	echo "PLAYWRIGHT_BROWSERS_PATH=$work/browsers" >>"$GITHUB_ENV"
	echo "Restored $name (artifact $id)."
}

if ! restore; then
	echo "No usable $name bundle; using the standard Playwright install."
fi
