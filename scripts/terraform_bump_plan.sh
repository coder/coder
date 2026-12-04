#!/usr/bin/env bash

# Decides whether main's bundled Terraform needs a bump, and to which version.
#
# Usage: ./scripts/terraform_bump_plan.sh
#
# Run from the root of a checkout of main. Prints a summary to stderr and
# writes these lines to $GITHUB_OUTPUT (or stdout when it is unset):
#
#   needed=true|false   Whether main is behind the target version.
#   current=<version>   The version main ships today.
#   target=<version>    The version to bump to.
#   minor=true|false    Whether the bump moves to a newer minor version.
#
# Environment:
#   INPUT_VERSION  Terraform version to bump to. Default: newest stable release.
#
# It doesn't source lib.sh, so CI can run it against any checkout.

set -euo pipefail

RELEASES_INDEX_URL="https://releases.hashicorp.com/terraform/index.json"
INSTALL_GO="provisioner/terraform/install.go"

semver_re='^[0-9]+\.[0-9]+\.[0-9]+$'

log() {
	echo "$*" >&2
}

error() {
	log "::error::$*"
	exit 1
}

# version_gt returns success if $1 is a strictly newer version than $2.
version_gt() {
	[[ "$1" != "$2" && "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -n 1)" == "$1" ]]
}

# list_stable_releases prints every stable Terraform release, oldest first.
# Alpha, beta and rc builds are skipped.
list_stable_releases() {
	curl -fsSL --retry 3 "$RELEASES_INDEX_URL" |
		jq -r '.versions | keys[]' |
		grep -E "$semver_re" |
		sort -V
}

# current_version prints the Terraform version this checkout ships.
current_version() {
	sed -nE 's/^[[:space:]]*TerraformVersion[[:space:]]*=[[:space:]]*version\.Must\(version\.NewVersion\("([0-9.]+)"\)\).*/\1/p' "$INSTALL_GO"
}

emit() {
	if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
		printf '%s\n' "$@" >>"$GITHUB_OUTPUT"
	else
		printf '%s\n' "$@"
	fi
}

main() {
	local input_version="${INPUT_VERSION:-}"
	local releases target current minor=false

	releases="$(list_stable_releases)"
	target="$(tail -n 1 <<<"$releases")"
	if [[ -n "$input_version" ]]; then
		target="${input_version#v}"
		if ! grep -qxF "$target" <<<"$releases"; then
			error "Terraform $target is not a stable release."
		fi
	fi

	current="$(current_version)"
	if [[ -z "$current" ]]; then
		error "Could not read TerraformVersion from ${INSTALL_GO}."
	fi

	if ! version_gt "$target" "$current"; then
		log "Terraform ${current} is up to date (target ${target})."
		emit "needed=false" "current=${current}" "target=${target}" "minor=false"
		return 0
	fi

	if [[ "${target%.*}" != "${current%.*}" ]]; then
		minor=true
	fi
	log "Terraform ${current} -> ${target} (minor bump: ${minor})."
	emit "needed=true" "current=${current}" "target=${target}" "minor=${minor}"
}

main "$@"
