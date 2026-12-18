#!/usr/bin/env bash
set -euo pipefail

GITHUB_ACTION_PATH=$(cd "$(dirname "$0")" && pwd)
RUNNER_TEMP=$(mktemp -d)
trap 'rm -rf "$RUNNER_TEMP"' EXIT
export GITHUB_ACTION_PATH RUNNER_TEMP GITHUB_REPOSITORY=coder/coder RUNNER_ARCH=X64
export GITHUB_ENV="$RUNNER_TEMP/env"

# Storybook restores before pnpm installs site dependencies.
cd "$RUNNER_TEMP"
cp "$GITHUB_ACTION_PATH/../../../site/package.json" .
mkdir "$RUNNER_TEMP/fixture"
(
	cd "$RUNNER_TEMP/fixture"
	touch browser
	chmod +x browser
	tar --zstd -cf chromium.tar.zst browser
	zip -q -0 ../artifact.zip chromium.tar.zst
)

gh() {
	case "$*" in
	*/workflows/warm-chromium.yaml/runs*'event=workflow_dispatch'*'branch=main'*'status=success'*) echo '[42]' ;;
	*/actions/artifacts\ *) jq -n --argjson run "$SOURCE_RUN" '{artifacts:[{id:7, expired:false, workflow_run:{id:$run,head_sha:"abc"}}]}' ;;
	*/compare/main...abc*) echo 0 ;;
	*/artifacts/7/zip) cat "$RUNNER_TEMP/artifact.zip" ;;
	*) return 1 ;;
	esac
}
export -f gh

# A same-name artifact from another workflow must not supply the browser.
SOURCE_RUN=41 bash "$GITHUB_ACTION_PATH/restore.sh"
[[ ! -s $GITHUB_ENV ]]

SOURCE_RUN=42 bash "$GITHUB_ACTION_PATH/restore.sh"
IFS='=' read -r variable path <"$GITHUB_ENV"
[[ $variable == PLAYWRIGHT_BROWSERS_PATH && -x $path/browser ]]
