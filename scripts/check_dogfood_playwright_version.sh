#!/usr/bin/env bash

# This script checks that the Playwright version baked into the dogfood
# images matches @playwright/test in site/package.json. A mismatch makes
# workspaces download a new Chromium build on every start.

set -euo pipefail
# shellcheck source=scripts/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cdroot

expected="$(jq -r '.devDependencies["@playwright/test"] // .dependencies["@playwright/test"] // empty' site/package.json)"
if [[ -z "${expected}" ]]; then
	error "Missing @playwright/test in site/package.json"
fi
log "INFO : site/package.json @playwright/test: ${expected}"

for dockerfile in dogfood/coder/ubuntu-*/Dockerfile.base; do
	actual="$(sed -n 's/^ARG PLAYWRIGHT_VERSION=//p' "${dockerfile}")"
	log "INFO : ${dockerfile} PLAYWRIGHT_VERSION: ${actual}"
	if [[ "${actual}" != "${expected}" ]]; then
		error "Playwright mismatch for ${dockerfile}: expected ${expected}, got ${actual:-<missing>}"
	fi
done
