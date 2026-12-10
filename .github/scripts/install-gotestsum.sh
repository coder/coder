#!/usr/bin/env bash
# Use the released test reporter when its version matches the repository pin.
set -euo pipefail

version=$(mise ls --current --json go:gotest.tools/gotestsum | jq -er '.[0].version')
case "$version/$(uname -m)" in
1.9.0/x86_64)
	arch=amd64
	sha=0a0a310d6331447559b836407bcb4b98e758b9d4d3d829f3505f55ec74b26cae
	;;
1.9.0/aarch64)
	arch=arm64
	sha=9c8da1d4f4118da436705f2365cfd99c4f516cd1c91b19acc03a1cd47efb382f
	;;
*)
	exec "$(dirname "$0")/retry.sh" -- mise install --locked go:gotest.tools/gotestsum
	;;
esac

archive="$RUNNER_TEMP/gotestsum.tar.gz"
bin="$RUNNER_TEMP/test-tools"
curl -fsSL --retry 3 --max-time 120 \
	"https://github.com/gotestyourself/gotestsum/releases/download/v$version/gotestsum_${version}_linux_$arch.tar.gz" -o "$archive"
echo "$sha  $archive" | sha256sum --check
mkdir -p "$bin"
tar -xzf "$archive" -C "$bin" gotestsum
echo "$bin" >> "$GITHUB_PATH"
