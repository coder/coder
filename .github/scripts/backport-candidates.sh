#!/usr/bin/env bash
# Lists the cherry-picks that cherry-pick.yaml and backport.yaml still have to
# open: one (merged PR, release branch) pair per missing PR.
#
# Those workflows run on push, on a schedule and on demand, not on pull
# request events, so they get no PR from an event payload. This script finds
# the PRs through the API instead.
#
# A merged PR into main is a candidate when it has LABEL and either:
#   - PR_NUMBER names it, or
#   - it was merged, or LABEL was added to it, in the last LOOKBACK_HOURS.
#     The label can be added long after the merge, so both are checked. Other
#     activity on an old PR, like a comment, doesn't count.
#
# A candidate's target branches come from TARGETS:
#   latest     the highest release/2.X branch
#   supported  the highest three release/2.X branches (mainline, stable,
#              security) plus the ESR branches in ESR_VERSIONS_FILE
# Only exact release/2.X names count, not release/2.31_hotfix.
#
# A target is left out when its backport/<pr>-to-<version> PR already exists,
# in any state, or when the branch already contains the merge commit, which
# happens when the branch was cut after the PR merged.
#
# Inputs (environment):
#   LABEL              the label that requests the cherry-pick
#   TARGETS            latest or supported
#   PR_NUMBER          a merged PR to process; empty runs the sweep
#   LOOKBACK_HOURS     sweep window, 1 to 720 (default 6)
#   REPO               owner/name, defaults to GITHUB_REPOSITORY
#   GH_TOKEN           token that can read pull requests and issues
#   ESR_VERSIONS_FILE  defaults to scripts/release_channels/esr_versions.txt
#
# Writes pairs=<JSON array> to GITHUB_OUTPUT when it is set, and prints the
# array otherwise. Each element is
#   {number, title, url, merge_sha, owner, branch, version}
# where owner is who the new PR is assigned to: the person who added the
# label, or the person who merged the PR when a bot added it, or empty when
# both are bots. Tests: backport-candidates.test.sh.

set -euo pipefail

: "${LABEL:?LABEL is required}"
: "${TARGETS:?TARGETS is required}"
REPO="${REPO:-${GITHUB_REPOSITORY:?REPO or GITHUB_REPOSITORY is required}}"
PR_NUMBER="${PR_NUMBER:-}"
LOOKBACK_HOURS="${LOOKBACK_HOURS:-6}"
ESR_VERSIONS_FILE="${ESR_VERSIONS_FILE:-scripts/release_channels/esr_versions.txt}"

die() {
	echo "::error::$1" >&2
	exit 1
}

# The label is interpolated into jq filters below, so it can't contain quotes.
[[ "${LABEL}" =~ ^[a-z][a-z0-9-]*$ ]] || die "LABEL must be a lowercase label name, got \"${LABEL}\"."
[[ "${TARGETS}" == latest || "${TARGETS}" == supported ]] || die "TARGETS must be latest or supported, got \"${TARGETS}\"."
[[ -z "${PR_NUMBER}" || "${PR_NUMBER}" =~ ^[1-9][0-9]*$ ]] || die "PR_NUMBER must be a number, got \"${PR_NUMBER}\"."
if ! [[ "${LOOKBACK_HOURS}" =~ ^[1-9][0-9]{0,2}$ ]] || ((LOOKBACK_HOURS > 720)); then
	die "LOOKBACK_HOURS must be a whole number from 1 to 720, got \"${LOOKBACK_HOURS}\"."
fi

since=$(date -u -d "-${LOOKBACK_HOURS} hours" +%Y-%m-%dT%H:%M:%SZ)

# Command substitutions are assigned first, not read through < <(...): set -e
# ignores a failure in a process substitution, and an API error would look
# like an empty result.
if [[ -n "${PR_NUMBER}" ]]; then
	numbers="${PR_NUMBER}"
else
	# "since" matches any update, so the window is checked again per PR below.
	numbers=$(
		gh api --paginate -X GET "repos/${REPO}/issues" \
			-f state=closed -f labels="${LABEL}" -f since="${since}" -f per_page=100 \
			--jq '.[] | select(.pull_request != null) | .number'
	)
fi

# target_branches: prints the target release branches, one per line.
target_branches() {
	local refs branches top esr release branch
	refs=$(gh api --paginate "repos/${REPO}/git/matching-refs/heads/release/2." --jq '.[].ref')
	branches=$(sed -n 's|^refs/heads/||p' <<<"${refs}" | grep -E '^release/2\.[0-9]+$' | sort -t. -k2 -n -r || true)
	[[ -n "${branches}" ]] || die "No release/2.X branch found."

	if [[ "${TARGETS}" == latest ]]; then
		sed -n 1p <<<"${branches}"
		return
	fi

	top=$(sed -n 1,3p <<<"${branches}")
	esr=""
	if [[ -f "${ESR_VERSIONS_FILE}" ]]; then
		while read -r release; do
			branch="release/${release}"
			if grep -qxF -- "${branch}" <<<"${branches}"; then
				esr+="${branch}"$'\n'
			else
				echo "::warning::ESR branch ${branch} not found, skipping." >&2
			fi
		done < <(grep -vE '^\s*(#|$)' "${ESR_VERSIONS_FILE}")
	else
		echo "::warning::${ESR_VERSIONS_FILE} not found, backporting to the latest 3 only." >&2
	fi
	printf '%s\n%s' "${top}" "${esr}" | sed '/^$/d' | sort -u
}

pairs=()
targets=""
for number in ${numbers}; do
	pr=$(
		gh api "repos/${REPO}/pulls/${number}" --jq '{
			number, title, url: .html_url, merged, base: .base.ref,
			merged_at: (.merged_at // ""),
			merge_sha: (.merge_commit_sha // ""),
			merged_by: (.merged_by.login // ""),
			merged_by_type: (.merged_by.type // ""),
			labels: [.labels[].name]
		}'
	)

	skip=""
	if [[ "$(jq -r .merged <<<"${pr}")" != true ]]; then
		skip="it isn't merged"
	elif [[ "$(jq -r .base <<<"${pr}")" != main ]]; then
		skip="it wasn't merged into main"
	elif [[ "$(jq -r --arg l "${LABEL}" '.labels | index($l) != null' <<<"${pr}")" != true ]]; then
		skip="it has no ${LABEL} label"
	fi
	if [[ -n "${skip}" ]]; then
		# Naming a PR that can't be processed is a mistake worth a red run. In
		# a sweep it only means the PR changed since it was listed.
		[[ -z "${PR_NUMBER}" ]] || die "PR #${number} can't be processed: ${skip}."
		continue
	fi

	merge_sha=$(jq -r .merge_sha <<<"${pr}")
	[[ "${merge_sha}" =~ ^[0-9a-f]{40}$ ]] || die "PR #${number} has no merge commit."

	# The last time the label was added, and by whom.
	labeled=$(
		gh api --paginate "repos/${REPO}/issues/${number}/events?per_page=100" \
			--jq ".[] | select(.event == \"labeled\" and .label.name == \"${LABEL}\") | [.created_at, (.actor.login // \"\"), (.actor.type // \"\")] | @tsv" |
			tail -n 1
	)
	IFS=$'\t' read -r labeled_at labeler labeler_type <<<"${labeled}"

	if [[ -z "${PR_NUMBER}" ]]; then
		merged_at=$(jq -r .merged_at <<<"${pr}")
		if [[ "${merged_at}" < "${since}" && (-z "${labeled_at}" || "${labeled_at}" < "${since}") ]]; then
			continue
		fi
	fi

	owner=""
	if [[ -n "${labeler}" && "${labeler_type}" != Bot ]]; then
		owner="${labeler}"
	elif [[ "$(jq -r .merged_by_type <<<"${pr}")" != Bot ]]; then
		owner=$(jq -r .merged_by <<<"${pr}")
	fi

	if [[ -z "${targets}" ]]; then
		targets=$(target_branches)
	fi

	for branch in ${targets}; do
		version="${branch#release/}"
		head="backport/${number}-to-${version}"

		existing=$(
			gh api -X GET "repos/${REPO}/pulls" \
				-f state=all -f head="${REPO%%/*}:${head}" -f base="${branch}" -f per_page=1 \
				--jq '.[0].number // empty'
		)
		if [[ -n "${existing}" ]]; then
			echo "#${number} to ${branch}: PR #${existing} already exists, skipping." >&2
			continue
		fi

		# "behind" or "identical" means the merge commit is an ancestor of the
		# branch. Cherry-picking it would fail and open a bogus conflict PR.
		status=$(gh api "repos/${REPO}/compare/${branch}...${merge_sha}" --jq .status)
		if [[ "${status}" == behind || "${status}" == identical ]]; then
			echo "#${number} to ${branch}: the branch already contains ${merge_sha}, skipping." >&2
			continue
		fi

		echo "#${number} to ${branch}: needs a cherry-pick." >&2
		pairs+=("$(jq -c --arg owner "${owner}" --arg branch "${branch}" --arg version "${version}" \
			'{number, title, url, merge_sha, owner: $owner, branch: $branch, version: $version}' <<<"${pr}")")
	done
done

json="[]"
if ((${#pairs[@]} > 0)); then
	json=$(printf '%s\n' "${pairs[@]}" | jq -cs .)
fi

if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
	echo "pairs=${json}" >>"${GITHUB_OUTPUT}"
else
	echo "${json}"
fi
if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
	{
		echo "### ${LABEL}: ${#pairs[@]} cherry-pick(s) to open"
		jq -r '.[] | "- #\(.number) to `\(.branch)`"' <<<"${json}"
	} >>"${GITHUB_STEP_SUMMARY}"
fi
