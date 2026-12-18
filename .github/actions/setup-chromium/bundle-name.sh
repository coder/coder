#!/usr/bin/env bash
set -euo pipefail

if [[ ! $1 =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	echo 'Expected an exact Playwright version (e.g. 1.63.0).' >&2
	exit 1
fi
source /etc/os-release
printf 'playwright-chromium-v1-%s-%s-%s-%s\n' "$ID" "$VERSION_ID" "$RUNNER_ARCH" "$1"
