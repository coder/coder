#!/usr/bin/env bash

# Plans which branches the terraform-version-bump workflow should bump.
#
# Usage: ./scripts/terraform_bump_plan.sh
#
# Run from the root of a coder/coder checkout that has every origin branch
# fetched. Prints one line per branch to stderr and writes a matrix=<json>
# line to $GITHUB_OUTPUT (or stdout when it is unset), where <json> is a list
# of {branch, current, target} objects for the branches that are behind.
#
# Environment:
#   INPUT_VERSION        Terraform version to bump to. Default: newest stable.
#   INPUT_BRANCHES       Space-separated branches to bump. Default: main plus
#                        the branch set .github/workflows/backport.yaml targets.
#   RELEASE_MINOR_BUMPS  "true" lets release branches move to a newer minor.
#   ESR_VERSIONS_FILE    Path to the ESR versions list. Default:
#                        scripts/release_channels/esr_versions.txt
#
# It doesn't source lib.sh, so CI can run main's copy against any checkout.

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

# supported_branches prints the branches to bump: main plus the set
# .github/workflows/backport.yaml targets, which is the latest 3 release/2.X
# branches (mainline, stable, security) plus the active ESR branches.
supported_branches() {
	local top3 esr=""
	top3="$(
		git branch -r |
			grep -E '^\s*origin/release/2\.[0-9]+$' |
			sed 's|.*origin/||' |
			sort -t. -k2 -n -r |
			head -3
	)"
	if [[ -f "$ESR_VERSIONS_FILE" ]]; then
		esr="$(grep -vE '^\s*(#|$)' "$ESR_VERSIONS_FILE" | sed 's|^|release/|')"
	fi
	printf 'main\n%s\n%s\n' "$top3" "$esr" | sed '/^$/d' | sort -u
}

# current_version prints the Terraform version a branch ships, or nothing if
# it can't be read.
current_version() {
	local branch="$1"
	git show "origin/${branch}:${INSTALL_GO}" |
		sed -nE 's/^[[:space:]]*TerraformVersion[[:space:]]*=[[:space:]]*version\.Must\(version\.NewVersion\("([0-9.]+)"\)\).*/\1/p'
}

# pick_target prints the version a branch should move to. Release branches stay
# on the minor they already ship unless RELEASE_MINOR_BUMPS is true.
pick_target() {
	local branch="$1" current="$2" releases="$3" latest="$4"
	local target="$latest" minor_re
	if [[ "$branch" != main && "$RELEASE_MINOR_BUMPS" != true && "${target%.*}" != "${current%.*}" ]]; then
		minor_re="^${current%.*}"
		minor_re="${minor_re//./\\.}\.[0-9]+$"
		target="$(grep -E "$minor_re" <<<"$releases" | tail -n 1 || true)"
	fi
	echo "$target"
}

main() {
	local input_version="${INPUT_VERSION:-}"
	local input_branches="${INPUT_BRANCHES:-}"
	RELEASE_MINOR_BUMPS="${RELEASE_MINOR_BUMPS:-}"
	ESR_VERSIONS_FILE="${ESR_VERSIONS_FILE:-scripts/release_channels/esr_versions.txt}"

	local releases latest branches
	releases="$(list_stable_releases)"
	latest="$(tail -n 1 <<<"$releases")"
	if [[ -n "$input_version" ]]; then
		latest="${input_version#v}"
		if ! grep -qxF "$latest" <<<"$releases"; then
			error "Terraform $latest is not a stable release."
		fi
	fi
	log "Newest Terraform release: $latest"

	if [[ -n "$input_branches" ]]; then
		branches="$(tr -s '[:space:]' '\n' <<<"$input_branches" | sed '/^$/d')"
	else
		branches="$(supported_branches)"
	fi

	local matrix='[]' branch current target
	while read -r branch; do
		if ! git show-ref --verify --quiet "refs/remotes/origin/${branch}"; then
			log "::warning::Branch ${branch} not found, skipping."
			continue
		fi
		current="$(current_version "$branch")"
		if [[ -z "$current" ]]; then
			log "::warning::Could not read TerraformVersion on ${branch}, skipping."
			continue
		fi

		target="$(pick_target "$branch" "$current" "$releases" "$latest")"
		if [[ -z "$target" ]] || ! version_gt "$target" "$current"; then
			log "${branch}: Terraform ${current} is up to date."
			continue
		fi

		log "${branch}: Terraform ${current} -> ${target}"
		matrix="$(jq -c --arg b "$branch" --arg c "$current" --arg t "$target" \
			'. + [{branch: $b, current: $c, target: $t}]' <<<"$matrix")"
	done <<<"$branches"

	if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
		echo "matrix=${matrix}" >>"$GITHUB_OUTPUT"
	else
		echo "matrix=${matrix}"
	fi
}

main "$@"
