#!/usr/bin/env bash
set -euo pipefail
trap 'echo "::error::Fastclone installer failed at line $LINENO (exit $?)"' ERR
version=v0.1.0-rc.2
case "$RUNNER_OS/${1:?expected PostgreSQL major}" in
Linux/13) target=13.23-linux ;;
Linux/17) target=17.12-linux ;;
macOS/16) target=16.9-macos ;;
Windows/16) target=16.9-windows ;;
*) exit 1 ;;
esac
case "$RUNNER_ARCH" in
X64) arch=amd64 ;;
ARM64) arch=arm64 ;;
*) exit 1 ;;
esac
asset="postgres-$target-$arch.tar.xz"
# Trust only the checksums reviewed alongside this script, not a second download.
sha=$(awk -v file="$asset" '$2 == file {print $1}' "$(dirname "$0")/fastclone.sha256")
[[ $sha =~ ^[a-f0-9]{64}$ ]] || {
	echo "::error::Missing or invalid checksum for $asset" >&2
	exit 1
}
archive=$(mktemp)
trap 'rm -f "$archive"' EXIT
curl --proto '=https' --proto-redir '=https' --fail --silent --show-error --location --retry 3 \
	"https://github.com/coder/pg-fastclone/releases/download/$version/$asset" -o "$archive"
if [[ $RUNNER_OS == macOS ]]; then
	actual=$(shasum -a 256 <"$archive")
else
	actual=$(sha256sum -b "$archive")
fi
[[ ${actual%% *} == "$sha" ]] || {
	echo "::error::Checksum mismatch for $asset" >&2
	exit 1
}
mkdir "$RUNNER_TEMP/fastclone"
if [[ $RUNNER_OS == Windows ]]; then
	# Git Bash tar cannot reliably unpack xz on the Windows runners.
	python -I -m tarfile -e "$archive" "$RUNNER_TEMP/fastclone"
else
	tar -xJ -C "$RUNNER_TEMP/fastclone" <"$archive"
fi
