#!/usr/bin/env bash

# This file checks all codersdk imports to be sure it doesn't import any packages
# from a module that is being replaced in go.mod. A module that imports
# codersdk does not get our replace directives, and its `go mod tidy` also
# resolves the imports of the codersdk tests.

set -euo pipefail
# shellcheck source=scripts/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cdroot

conflicts=$(go list -deps -test -f '{{if .Module}}{{if .Module.Replace}}{{.ImportPath}}{{end}}{{end}}' ./codersdk | sort -u)

if [ -n "${conflicts}" ]; then
	error "$(printf 'codersdk cannot import the following packages being replaced in go.mod:\n%s' "${conflicts}")"
fi
log "codersdk imports OK"
