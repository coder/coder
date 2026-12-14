#!/usr/bin/env bash

# Opens, refreshes or closes the pull request that bumps Terraform on main.
#
# Usage: ./scripts/terraform_bump_pr.sh [open|close]
#
# open (default) commits the working tree changes made by
# scripts/update_terraform_version.sh and opens or refreshes the PR. Run it
# from the root of a checkout of main, after the bump script has modified it.
# The bump goes on bot/terraform-bump, which is force-pushed only when its
# contents change, so there is at most one open bump PR. If a hand-made PR
# already bumps main to the same version, it closes the bot's PR instead.
#
# close closes the bot's open PR and deletes its branch, because main already
# ships the target version. It needs no checkout.
#
# A patch bump gets the "backport" label, so merging it opens cherry-pick PRs
# for the supported release branches (see .github/workflows/backport.yaml). A
# minor bump doesn't: it raises maxTerraformVersion, which customers on a
# release branch must not get from a routine bump.
#
# Environment:
#   CURRENT_VERSION    Terraform version main ships today.
#   TARGET_VERSION     Terraform version main moves to, or the newest release
#                      when close finds main already at or past it.
#   MINOR_BUMP         open only. "true" if TARGET_VERSION is a newer minor than
#                      CURRENT_VERSION.
#   GH_TOKEN           Token that pushes, opens and closes the PR. The workflow
#                      passes a GitHub App token: PRs opened with GITHUB_TOKEN
#                      don't trigger CI. It needs contents and pull requests
#                      write.
#   GITHUB_REPOSITORY  owner/repo to push to.
#   GITHUB_SERVER_URL  GitHub URL. Default: https://github.com
#   RUN_URL            Workflow run URL linked from the PR.
#   RUNNER_TEMP        Scratch directory. Default: /tmp
#
# It doesn't source lib.sh, so CI can run it against any checkout.

set -euo pipefail

BASE_BRANCH="main"
HEAD_BRANCH="bot/terraform-bump"
BACKPORT_LABEL="backport"

log() {
	echo "$*" >&2
}

# find_duplicate_pr prints the URL of an open PR against main, other than the
# bot's own, whose title already bumps Terraform to $TARGET_VERSION. Only PRs
# from this repository count: anyone can open a fork PR with a matching title.
# It uses REST, not `gh pr`, so it doesn't depend on the token's GraphQL scopes.
find_duplicate_pr() {
	local version_re="${TARGET_VERSION//./\\.}"
	gh api --paginate "repos/${GITHUB_REPOSITORY}/pulls?state=open&base=${BASE_BRANCH}&per_page=100" |
		jq -r --arg head "$HEAD_BRANCH" --arg repo "$GITHUB_REPOSITORY" --arg re "terraform to ${version_re}([^0-9.]|$)" \
			'.[] | select(.head.repo.full_name == $repo) | select(.head.ref != $head) | select(.title | ascii_downcase | test($re)) | .html_url' |
		head -n 1
}

# find_bump_pr prints the number of the bot's open PR, if there is one.
find_bump_pr() {
	gh api --paginate "repos/${GITHUB_REPOSITORY}/pulls?state=open&base=${BASE_BRANCH}&per_page=100" |
		jq -r --arg head "$HEAD_BRANCH" --arg repo "$GITHUB_REPOSITORY" \
			'.[] | select(.head.repo.full_name == $repo and .head.ref == $head) | .number' |
		head -n 1
}

# use_git_token authenticates git for this process and its children without
# writing the token to .git/config. persist-credentials is disabled on
# checkout, so nothing else does it. The header has the same shape as the one
# actions/checkout sets.
use_git_token() {
	local server="${GITHUB_SERVER_URL:-https://github.com}" auth
	auth="$(printf 'x-access-token:%s' "$GH_TOKEN" | base64 | tr -d '\n')"
	# The encoded form isn't masked by default, only the raw token is.
	echo "::add-mask::${auth}"
	export GIT_CONFIG_COUNT=1
	export GIT_CONFIG_KEY_0="http.${server}/.extraheader"
	export GIT_CONFIG_VALUE_0="AUTHORIZATION: basic ${auth}"
}

# push_bump_branch commits the changes and force-pushes them to $HEAD_BRANCH
# unless it already holds the same tree, so an unchanged PR doesn't rerun CI
# every week.
push_bump_branch() {
	local title="$1"

	git config user.name "github-actions[bot]"
	git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
	git checkout -b "$HEAD_BRANCH"
	git add -A
	git commit -m "$title"

	use_git_token

	if git fetch --quiet origin "refs/heads/${HEAD_BRANCH}" 2>/dev/null &&
		[[ "$(git rev-parse 'FETCH_HEAD^{tree}')" == "$(git rev-parse 'HEAD^{tree}')" ]]; then
		log "${HEAD_BRANCH} is already up to date."
	else
		# Force-push: the branch is rebuilt from the tip of main for the newest
		# release, so previous contents are always stale.
		git push --force origin "HEAD:refs/heads/${HEAD_BRANCH}"
	fi
}

# write_body writes the PR description to $1.
write_body() {
	local file="$1"
	{
		echo "Bumps the bundled Terraform from ${CURRENT_VERSION} to [${TARGET_VERSION}](https://github.com/hashicorp/terraform/releases/tag/v${TARGET_VERSION})."
		echo
		if [[ "$MINOR_BUMP" == true ]]; then
			echo "> [!IMPORTANT]"
			echo "> This is a minor Terraform upgrade, so \`maxTerraformVersion\` moves to ${TARGET_VERSION%.*}.9. Check the [Terraform changelog](https://github.com/hashicorp/terraform/blob/v${TARGET_VERSION}/CHANGELOG.md) for behavior changes before merging."
			echo ">"
			echo "> It is not labeled \`${BACKPORT_LABEL}\`, so it stays on main. Release branches keep their current minor."
			echo
		else
			echo "This is a patch bump, so it is labeled \`${BACKPORT_LABEL}\`: merging it opens cherry-pick PRs for the supported release branches."
			echo
		fi
		echo "Generated by \`scripts/update_terraform_version.sh\`. Checksums come from HashiCorp's \`terraform_${TARGET_VERSION}_SHA256SUMS\`, verified against HashiCorp's release signing key, and the Terraform fixture fingerprint was regenerated with the new binary."
		echo
		echo '```'
		git diff --stat HEAD~1 HEAD
		echo '```'
		echo
		echo "Opened automatically by the [terraform-version-bump workflow](${RUN_URL}). It is never merged automatically."
	} >"$file"
}

# upsert_pr opens a PR for $HEAD_BRANCH, or updates the one already open, and
# prints its number.
upsert_pr() {
	local title="$1" body_file="$2" pr_number
	pr_number="$(find_bump_pr)"
	if [[ -n "$pr_number" ]]; then
		gh api --method PATCH "repos/${GITHUB_REPOSITORY}/pulls/${pr_number}" \
			-f title="$title" \
			-f body="$(cat "$body_file")" \
			--silent
		log "Updated existing PR #${pr_number}."
	else
		pr_number="$(gh api --method POST "repos/${GITHUB_REPOSITORY}/pulls" \
			-f title="$title" \
			-f head="$HEAD_BRANCH" \
			-f base="$BASE_BRANCH" \
			-f body="$(cat "$body_file")" \
			--jq '.number')"
		log "Opened PR #${pr_number}."
	fi
	echo "$pr_number"
}

# sync_backport_label makes PR $1 carry the backport label for a patch bump and
# not for a minor bump. A refreshed PR can change kind when a newer minor
# release appears.
sync_backport_label() {
	local pr_number="$1"
	if [[ "$MINOR_BUMP" == true ]]; then
		# Removing a label the PR doesn't have returns 404, which is fine.
		gh api --method DELETE "repos/${GITHUB_REPOSITORY}/issues/${pr_number}/labels/${BACKPORT_LABEL}" --silent 2>/dev/null || true
	else
		gh api --method POST "repos/${GITHUB_REPOSITORY}/issues/${pr_number}/labels" \
			-f "labels[]=${BACKPORT_LABEL}" --silent
	fi
}

# close_stale_pr closes the bot's open PR with the reason $1 and deletes its
# branch. Someone may have bumped main by hand, which leaves the PR with
# nothing to do.
close_stale_pr() {
	local reason="$1" pr_number
	pr_number="$(find_bump_pr)"
	if [[ -z "$pr_number" ]]; then
		log "No open ${HEAD_BRANCH} PR to close."
		return 0
	fi

	gh api --method POST "repos/${GITHUB_REPOSITORY}/issues/${pr_number}/comments" \
		-f body="Closing: ${reason} ([workflow run](${RUN_URL}))" --silent
	gh api --method PATCH "repos/${GITHUB_REPOSITORY}/pulls/${pr_number}" -f state=closed --silent
	log "Closed stale PR #${pr_number}."

	# The branch is recreated from main the next time a bump is needed.
	gh api --method DELETE "repos/${GITHUB_REPOSITORY}/git/refs/heads/${HEAD_BRANCH}" --silent ||
		log "::warning::Could not delete ${HEAD_BRANCH}."
}

open_bump_pr() {
	: "${CURRENT_VERSION:?}" "${TARGET_VERSION:?}" "${MINOR_BUMP:?}"

	if git diff --quiet; then
		log "::warning::The bump script made no changes on ${BASE_BRANCH}."
		return 0
	fi

	local title="chore: bump bundled terraform to ${TARGET_VERSION}"

	# Leave hand-made PRs alone, and don't keep a bot PR that duplicates one.
	local duplicate
	duplicate="$(find_duplicate_pr)"
	if [[ -n "$duplicate" ]]; then
		log "${duplicate} already bumps ${BASE_BRANCH} to Terraform ${TARGET_VERSION}; nothing to do."
		close_stale_pr "${duplicate} already bumps ${BASE_BRANCH} to Terraform ${TARGET_VERSION}."
		return 0
	fi

	push_bump_branch "$title"

	local body_file="${RUNNER_TEMP:-/tmp}/body.md" pr_number
	write_body "$body_file"
	pr_number="$(upsert_pr "$title" "$body_file")"
	sync_backport_label "$pr_number"
}

main() {
	local mode="${1:-open}"
	: "${GH_TOKEN:?}" "${GITHUB_REPOSITORY:?}" "${RUN_URL:?}"

	case "$mode" in
	open)
		open_bump_pr
		;;
	close)
		: "${CURRENT_VERSION:?}" "${TARGET_VERSION:?}"
		close_stale_pr "${BASE_BRANCH} already ships Terraform ${CURRENT_VERSION}, so a bump to ${TARGET_VERSION} is no longer needed."
		;;
	*)
		log "Usage: $0 [open|close]"
		exit 64
		;;
	esac
}

main "$@"
