#!/usr/bin/env bash
# Reports whether a merged Dependabot PR fixed a Dependabot alert, so
# backport.yaml can label it for backport.
#
# A PR fixes an alert when, for one of its updated dependencies:
#   - the alert is for the same package,
#   - the alert's manifest is one of the files the PR changed, and
#   - the update crossed the alert's first patched version: the old version is
#     below it and the new version is at or above it.
#
# Open alerts count too, because GitHub may not have closed the alert yet when
# the PR merges. Comparing against the first patched version avoids parsing
# vulnerable version ranges. Requiring the old version to be below it skips
# alerts that were already fixed before the PR.
#
# GitHub closes the alerts a few seconds after the merge, which is when this
# script runs. Right after that change, a state-filtered alert list can leave
# the alerts out: on #33032 the run returned matched=false, and a re-run of
# the same run a day later returned matched=true. So the query has no state
# filter (state is filtered here instead), and the check is retried before it
# reports no match.
#
# Inputs (environment):
#   PR_NUMBER          the merged pull request
#   REPO               owner/name, defaults to GITHUB_REPOSITORY
#   GH_TOKEN           token that can read pull requests and Dependabot alerts
#   MATCH_ATTEMPTS     how many times to check before reporting no match
#                      (default 3)
#   MATCH_RETRY_DELAY  seconds to wait between checks (default 30)
#
# Writes matched=true|false and alerts=<comma-separated alert numbers> to
# GITHUB_OUTPUT when it is set. Outside Actions it also prints the matched
# alerts. Tests: dependabot-alert-match.test.sh.
#
# To see which alerts a PR matched, run it locally. The Actions log is public
# and intentionally doesn't say. You need a gh token that can read Dependabot
# alerts:
#   PR_NUMBER=<n> REPO=coder/coder bash .github/scripts/dependabot-alert-match.sh

set -euo pipefail

: "${PR_NUMBER:?PR_NUMBER is required}"
REPO="${REPO:-${GITHUB_REPOSITORY:?REPO or GITHUB_REPOSITORY is required}}"
MATCH_ATTEMPTS="${MATCH_ATTEMPTS:-3}"
MATCH_RETRY_DELAY="${MATCH_RETRY_DELAY:-30}"

# log_local_only MESSAGE: prints only outside Actions. Actions logs are public,
# and these lines say which bump fixed which alert before release branches are
# patched, so in Actions the result goes to GITHUB_OUTPUT alone.
log_local_only() {
	if [[ -z "${GITHUB_ACTIONS:-}" ]]; then
		echo "$1"
	fi
}

# version_le A B: succeeds when version A <= version B. A leading "v" is
# ignored, because Go alerts and Dependabot commit messages disagree on it.
version_le() {
	local a="${1#v}" b="${2#v}"
	printf '%s\n%s\n' "${a}" "${b}" | sort -V -C
}

# version_lt A B: succeeds when version A < B.
version_lt() {
	[[ "${1#v}" != "${2#v}" ]] && version_le "$1" "$2"
}

# Dependabot's commit lists every updated dependency in a YAML trailer with
# the new version:
#   - dependency-name: dompurify
#     dependency-version: 3.4.17
# The old version is only in the body, as "Bumps [name](url) from A to B." or,
# in grouped PRs, "Updates `name` from A to B".
message=$(gh api "repos/${REPO}/pulls/${PR_NUMBER}/commits" --jq '.[0].commit.message')
deps=$(awk '
	{ gsub(/["\047]/, "") }
	/^- dependency-name: / { name = $3 }
	/^  dependency-version: / && name != "" { print name "\t" $2; name = "" }
' <<<"${message}")

olds=$(awk '
	/^Bumps \[/ {
		name = $0; sub(/^Bumps \[/, "", name); sub(/\].*/, "", name)
		if (match($0, /\) from [^ ]+ to /)) { split(substr($0, RSTART + 7), v, " "); print name "\t" v[1] }
	}
	/^Updates `/ {
		name = $0; sub(/^Updates `/, "", name); sub(/`.*/, "", name)
		if (match($0, /` from [^ ]+ to /)) { split(substr($0, RSTART + 7), v, " "); print name "\t" v[1] }
	}
' <<<"${message}")

# An empty result below means the input was incomplete, not that nothing
# matched. Fail so the job is visibly red instead of reporting matched=false
# and skipping a backport.
if [[ -z "${deps}" ]]; then
	echo "::error::No updated-dependencies metadata in the first commit of PR #${PR_NUMBER}."
	exit 1
fi

files=$(gh api --paginate "repos/${REPO}/pulls/${PR_NUMBER}/files" --jq '.[].filename')
if [[ -z "${files}" ]]; then
	echo "::error::PR #${PR_NUMBER} lists no changed files."
	exit 1
fi

while IFS=$'\t' read -r name _; do
	[[ -z "${name}" ]] && continue
	if ! awk -F'\t' -v n="${name}" '$1 == n { found = 1 } END { exit !found }' <<<"${olds}"; then
		echo "::warning::No old version for ${name} in PR #${PR_NUMBER}; matching on the new version only."
	fi
done <<<"${deps}"

# find_matches: sets matched to the numbers of the open or fixed alerts that
# the PR fixed.
find_matches() {
	matched=()
	local name version old alert_rows number manifest patched
	while IFS=$'\t' read -r name version; do
		[[ -z "${name}" ]] && continue
		old=$(awk -F'\t' -v n="${name}" '$1 == n { print $2; exit }' <<<"${olds}")
		# Assigned first, not read through < <(...): set -e ignores a failure in a
		# process substitution, and a 403 or rate limit would look like no alerts.
		alert_rows=$(
			gh api --paginate -X GET "repos/${REPO}/dependabot/alerts" \
				-f package="${name}" -f per_page=100 \
				--jq '.[] | select(.state == "open" or .state == "fixed") | [.number, .dependency.manifest_path, (.security_vulnerability.first_patched_version.identifier // "")] | @tsv'
		)
		while IFS=$'\t' read -r number manifest patched; do
			[[ -z "${number}" || -z "${patched}" ]] && continue
			grep -qxF -- "${manifest}" <<<"${files}" || continue
			version_le "${patched}" "${version}" || continue
			if [[ -n "${old}" ]] && ! version_lt "${old}" "${patched}"; then
				continue
			fi
			log_local_only "Alert #${number}: ${name} ${old:-?} to ${version} fixes ${manifest} (patched in ${patched})."
			matched+=("${number}")
		done <<<"${alert_rows}"
	done <<<"${deps}"
}

# Most Dependabot PRs fix no alert, so a run without a match takes
# (MATCH_ATTEMPTS - 1) * MATCH_RETRY_DELAY seconds longer. The retry message
# says nothing about alerts or packages, so it's safe in the public log.
for ((attempt = 1; ; attempt++)); do
	find_matches
	if ((${#matched[@]} > 0 || attempt >= MATCH_ATTEMPTS)); then
		break
	fi
	echo "No match on attempt ${attempt} of ${MATCH_ATTEMPTS}; retrying in ${MATCH_RETRY_DELAY}s." >&2
	sleep "${MATCH_RETRY_DELAY}"
done

result=false
if ((${#matched[@]} > 0)); then
	result=true
fi
alerts=$(
	IFS=,
	echo "${matched[*]:-}"
)
log_local_only "matched=${result} alerts=${alerts}"

if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
	{
		echo "matched=${result}"
		echo "alerts=${alerts}"
	} >>"${GITHUB_OUTPUT}"
fi
