#!/usr/bin/env bash

# Shell functions for the steps of the release promotion workflow
# (.github/workflows/release-promotion.yaml).
#
# This script is meant to be sourced by the workflow's steps from the root of
# the repository:
#     source scripts/release/promotion_lib.sh
#
# The functions read GH_TOKEN, GITHUB_API_URL, GITHUB_REPOSITORY and
# RUNNER_TEMP from the environment.

set -euo pipefail

MANIFEST_TYPES="application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json"

# sha256_of prints the SHA-256 of a file.
#
# Usage: sha256_of path/to/file
sha256_of() {
	sha256sum <"$1" | cut -d' ' -f1
}

# tag_commit prints the commit a tag points at, or nothing if the tag does not
# exist.
#
# Usage: tag_commit v2.41.0
tag_commit() {
	local object
	object="$(gh api "repos/${GITHUB_REPOSITORY}/git/matching-refs/tags/${1}" |
		jq -r --arg ref "refs/tags/${1}" '.[] | select(.ref == $ref) | .object | "\(.type) \(.sha)"')" || return 1
	case "${object}" in
	"tag "*) gh api "repos/${GITHUB_REPOSITORY}/git/tags/${object#* }" --jq .object.sha ;;
	"commit "*) echo "${object#* }" ;;
	esac
}

# release_assets prints the assets of a published GitHub release as sorted
# "name digest" lines, or "absent" if the release does not exist.
#
# Usage: release_assets v2.41.0
release_assets() {
	local file status
	file="$(mktemp)"
	status="$(curl -sS --retry 3 -o "${file}" -w '%{http_code}' \
		-H "Authorization: Bearer ${GH_TOKEN}" -H "Accept: application/vnd.github+json" \
		"${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}/releases/tags/${1}")" || return 1
	case "${status}" in
	200) ;;
	404)
		echo absent
		return 0
		;;
	*)
		echo "::error::release ${1}: GitHub returned HTTP ${status}" >&2
		return 1
		;;
	esac
	if [[ "$(jq -r '"\(.tag_name) \(.draft) \(.prerelease)"' "${file}")" != "${1} false false" ]]; then
		echo "::error::release ${1} exists as a draft or prerelease" >&2
		return 1
	fi
	jq -r '.assets[] | "\(.name) \(.digest)"' "${file}" | LC_ALL=C sort
}

# fetch_manifest saves the manifest of a public ghcr.io tag or digest to a file
# and prints the HTTP status.
#
# Usage: fetch_manifest coder/coder v2.41.0 path/to/file
fetch_manifest() {
	local token
	token="$(curl -fsS --retry 3 "https://ghcr.io/token?scope=repository:${1}:pull" | jq -r .token)" || return 1
	curl -sS --retry 3 -o "$3" -w '%{http_code}' \
		-H "Authorization: Bearer ${token}" -H "Accept: ${MANIFEST_TYPES}" \
		"https://ghcr.io/v2/${1}/manifests/${2}"
}

# published_digest prints what a public ghcr.io tag holds: the manifest digest
# of an image or the content digest of a chart. It prints nothing if the tag
# does not exist.
#
# Usage: published_digest coder/coder v2.41.0
published_digest() {
	local file status
	file="$(mktemp)"
	status="$(fetch_manifest "$1" "$2" "${file}")" || return 1
	case "${status}" in
	200) ;;
	404) return 0 ;;
	*)
		echo "::error::ghcr.io/${1}:${2} returned HTTP ${status}" >&2
		return 1
		;;
	esac
	if [[ "$1" == coder/chart/* ]]; then
		jq -r '.layers[] | select(.mediaType == "application/vnd.cncf.helm.chart.content.v1.tar+gzip") | .digest' "${file}"
	else
		echo "sha256:$(sha256_of "${file}")"
	fi
}

# missing_public_tags compares the tags listed in $RUNNER_TEMP/public-tags.txt
# with their expected digests and prints the tags that do not exist. It returns
# 2 if a tag holds another digest.
#
# Usage: missing_public_tags
missing_public_tags() {
	local repository tag want got
	while read -r repository tag want; do
		got="$(published_digest "${repository}" "${tag}")" || return 1
		if [[ -z "${got}" ]]; then
			echo "ghcr.io/${repository}:${tag}"
		elif [[ "${got}" != "${want}" ]]; then
			echo "::error::ghcr.io/${repository}:${tag} holds ${got}, expected ${want}" >&2
			return 2
		fi
	done <"${RUNNER_TEMP}/public-tags.txt"
}

# missing_helm_charts compares the charts on helm.coder.com with the charts in
# $RUNNER_TEMP/assets and prints the charts that do not exist.
#
# Usage: missing_helm_charts 2.41.0
missing_helm_charts() {
	local file remote status
	for file in "coder_helm_${1}.tgz" "provisioner_helm_${1}.tgz" "ai-gateway_helm_${1}.tgz"; do
		remote="$(mktemp)"
		status="$(curl -sS --retry 3 -o "${remote}" -w '%{http_code}' "https://helm.coder.com/v2/${file}")" || return 1
		case "${status}" in
		200)
			if [[ "$(sha256_of "${remote}")" != "$(sha256_of "${RUNNER_TEMP}/assets/${file}")" ]]; then
				echo "::error::https://helm.coder.com/v2/${file} differs from the candidate's chart" >&2
				return 1
			fi
			;;
		404) echo "${file}" ;;
		*)
			echo "::error::https://helm.coder.com/v2/${file} returned HTTP ${status}" >&2
			return 1
			;;
		esac
	done
}

# list_objects prints the objects under a Cloud Storage prefix as sorted
# "name size crc32c" lines.
#
# Usage: list_objects gs://bucket/prefix/
list_objects() {
	local out err
	out="$(mktemp)"
	err="$(mktemp)"
	if ! gcloud storage ls --json "${1}*" >"${out}" 2>"${err}"; then
		if grep -q 'matched no objects' "${err}"; then
			return 0
		fi
		cat "${err}" >&2
		return 1
	fi
	jq -r '.[] | select(.type == "cloud_object") | .metadata | "\(.name | sub(".*/"; "")) \(.size) \(.crc32c)"' "${out}" | LC_ALL=C sort
}
