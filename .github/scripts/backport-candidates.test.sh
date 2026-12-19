#!/usr/bin/env bash
# Tests for backport-candidates.sh. No CI job runs this file. Needs jq.
#
# Run: bash .github/scripts/backport-candidates.test.sh

set -euo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/backport-candidates.sh"
WORK=$(mktemp -d)
trap 'rm -rf "${WORK}"' EXIT

# A gh stub that serves fixtures from ${FIXTURES} and applies the script's own
# --jq filter to them, so the filters are tested too:
#   issues                  JSON array for the closed, labeled issue list
#   pr.<n>                  JSON object for GET pulls/<n>
#   events.<n>              JSON array for GET issues/<n>/events
#   refs                    branch names, one per line
#   existing.<pr>-to-<ver>  number of the PR that already exists for that head
#   compare.<ver>           compare status of the merge commit against
#                           release/<ver>, default diverged
#   fail.<kind>             when present, that call fails like a 403; kinds:
#                           issues, pr, events, refs, existing, compare
# Every call is appended to ${FIXTURES}/calls.
mkdir -p "${WORK}/bin"
cat >"${WORK}/bin/gh" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >>"${FIXTURES}/calls"
path=""
filter="."
head=""
while (($#)); do
	case "$1" in
	--jq)
		filter="$2"
		shift
		;;
	-f)
		if [[ "$2" == head=* ]]; then
			head="${2#head=}"
		fi
		shift
		;;
	-X) shift ;;
	api | --paginate) ;;
	*) path="$1" ;;
	esac
	shift
done
fail() {
	if [[ -f "${FIXTURES}/fail.$1" ]]; then
		echo "gh: HTTP 403" >&2
		exit 1
	fi
}
case "${path}" in
repos/*/git/matching-refs/*)
	fail refs
	jq -R -s '[split("\n")[] | select(length > 0) | {ref: ("refs/heads/" + .)}]' "${FIXTURES}/refs" | jq -r "${filter}"
	;;
repos/*/issues/*/events*)
	fail events
	n="${path#repos/*/issues/}"
	n="${n%%/*}"
	f="${FIXTURES}/events.${n}"
	[[ -f "${f}" ]] || f=/dev/null
	jq -s 'first // []' "${f}" | jq -r "${filter}"
	;;
repos/*/issues)
	fail issues
	jq -r "${filter}" "${FIXTURES}/issues"
	;;
repos/*/pulls/*)
	fail pr
	jq -r "${filter}" "${FIXTURES}/pr.${path##*/}"
	;;
repos/*/pulls)
	fail existing
	f="${FIXTURES}/existing.${head#*:backport/}"
	if [[ -f "${f}" ]]; then
		jq -n --argjson n "$(cat "${f}")" '[{number: $n}]' | jq -r "${filter}"
	else
		echo '[]' | jq -r "${filter}"
	fi
	;;
repos/*/compare/*)
	fail compare
	base="${path#repos/*/compare/release/}"
	f="${FIXTURES}/compare.${base%%...*}"
	status=diverged
	[[ -f "${f}" ]] && status=$(cat "${f}")
	jq -n --arg s "${status}" '{status: $s}' | jq -r "${filter}"
	;;
*)
	echo "unexpected gh call: ${path}" >&2
	exit 1
	;;
esac
STUB
chmod +x "${WORK}/bin/gh"

failures=0
case_name=""
STATUS=0

# ago <hours>: an ISO timestamp that many hours in the past.
ago() {
	date -u -d "-$1 hours" +%Y-%m-%dT%H:%M:%SZ
}

# sha <n>: a 40-character commit SHA made of the digit n.
sha() {
	printf "%040d" 0 | tr 0 "$1"
}

# begin <name>: starts a case with release/2.38 to 2.40 and no PRs.
begin() {
	case_name="$1"
	rm -rf "${WORK}/fixtures"
	mkdir -p "${WORK}/fixtures"
	echo '[]' >"${WORK}/fixtures/issues"
	printf 'release/2.38\nrelease/2.39\nrelease/2.40\n' >"${WORK}/fixtures/refs"
	: >"${WORK}/esr"
}

# pr <n> <merged hours ago> [jq overrides]: adds a merged PR into main with
# the cherry-pick label, merged by the user "merger", to the issue list.
pr() {
	local n="$1" hours="$2" overrides="${3:-.}"
	jq -n --argjson n "${n}" --arg at "$(ago "${hours}")" --arg sha "$(sha "$((n % 10))")" '{
		number: $n, title: "fix: thing \($n)", html_url: "https://example.com/pull/\($n)",
		merged: true, merged_at: $at, merge_commit_sha: $sha,
		base: {ref: "main"}, merged_by: {login: "merger", type: "User"},
		labels: [{name: "cherry-pick"}, {name: "other"}]
	} | '"${overrides}" >"${WORK}/fixtures/pr.${n}"
	jq --argjson n "${n}" '. + [{number: $n, pull_request: {}}]' "${WORK}/fixtures/issues" >"${WORK}/fixtures/issues.new"
	mv "${WORK}/fixtures/issues.new" "${WORK}/fixtures/issues"
}

# labeled <n> <hours ago> <login> [type]: records that the cherry-pick label
# was added to PR n.
labeled() {
	local f="${WORK}/fixtures/events.$1"
	[[ -f "${f}" ]] || echo '[]' >"${f}"
	jq --arg at "$(ago "$2")" --arg login "$3" --arg type "${4:-User}" \
		'. + [{event: "labeled", created_at: $at, label: {name: "cherry-pick"}, actor: {login: $login, type: $type}}]' \
		"${f}" >"${f}.new"
	mv "${f}.new" "${f}"
}

# run: runs the script and stores its pairs in ${WORK}/pairs and its exit
# status in STATUS. Set LABEL, TARGETS, PR_NUMBER or LOOKBACK_HOURS before
# the call to override the defaults.
run() {
	: >"${WORK}/pairs"
	: >"${WORK}/output"
	STATUS=0
	env -u GITHUB_STEP_SUMMARY \
		PATH="${WORK}/bin:${PATH}" FIXTURES="${WORK}/fixtures" \
		GITHUB_OUTPUT="${WORK}/output" REPO=coder/coder GH_TOKEN=unused \
		LABEL="${LABEL:-cherry-pick}" TARGETS="${TARGETS:-latest}" \
		PR_NUMBER="${PR_NUMBER:-}" LOOKBACK_HOURS="${LOOKBACK_HOURS:-6}" \
		ESR_VERSIONS_FILE="${WORK}/esr" \
		bash "${SCRIPT}" >"${WORK}/stdout" 2>"${WORK}/stderr" || STATUS=$?
	sed -n 's/^pairs=//p' "${WORK}/output" >"${WORK}/pairs"
}

fail_case() {
	failures=$((failures + 1))
	echo "FAIL: ${case_name}: $1"
	sed 's/^/    stderr: /' "${WORK}/stderr"
}

# expect <pairs>: the run succeeded and reported exactly these pairs, written
# as space-separated <pr>:<version>:<owner>.
expect() {
	local got
	if ((STATUS != 0)); then
		fail_case "exit status ${STATUS}"
		return
	fi
	got=$(jq -r '[.[] | "\(.number):\(.version):\(.owner)"] | join(" ")' "${WORK}/pairs")
	if [[ "${got}" != "$1" ]]; then
		fail_case "pairs: got \"${got}\", want \"$1\""
	fi
}

# expect_failure <text>: the run failed, wrote no pairs, and said why.
expect_failure() {
	if ((STATUS == 0)); then
		fail_case "expected a failure, got pairs $(cat "${WORK}/pairs")"
	elif [[ -s "${WORK}/pairs" ]]; then
		fail_case "a failed run wrote pairs $(cat "${WORK}/pairs")"
	elif ! grep -qF -- "$1" "${WORK}/stderr"; then
		fail_case "stderr doesn't mention \"$1\""
	fi
}

begin "sweep: a PR merged in the window is cherry-picked to the latest branch"
pr 101 1
labeled 101 2 alice
run
expect "101:2.40:alice"
want=$(jq -cn --arg sha "$(sha 1)" '[{number: 101, title: "fix: thing 101", url: "https://example.com/pull/101",
	merge_sha: $sha, owner: "alice", branch: "release/2.40", version: "2.40"}]')
if [[ "$(jq -cS . "${WORK}/pairs")" != "$(jq -cS . <<<"${want}")" ]]; then
	fail_case "pair fields: got $(cat "${WORK}/pairs")"
fi

begin "sweep: a label added in the window to a PR merged long ago counts"
pr 102 500
labeled 102 3 alice
run
expect "102:2.40:alice"

begin "sweep: other activity on an old PR doesn't count"
pr 103 500
labeled 103 400 alice
run
expect ""

begin "sweep: the window follows LOOKBACK_HOURS"
pr 104 30
labeled 104 40 alice
run
expect ""
LOOKBACK_HOURS=48 run
expect "104:2.40:alice"

begin "sweep: a label added again in the window counts, for whoever added it last"
pr 105 500
labeled 105 300 bob
labeled 105 2 alice
run
expect "105:2.40:alice"

begin "sweep: unmerged PRs, PRs into other branches, and issues are ignored"
pr 106 1 '.merged = false | .merged_at = null | .merge_commit_sha = null'
pr 107 1 '.base.ref = "release/2.39"'
jq '. + [{number: 108}]' "${WORK}/fixtures/issues" >"${WORK}/fixtures/issues.new"
mv "${WORK}/fixtures/issues.new" "${WORK}/fixtures/issues"
run
expect ""

begin "the title reaches the output unchanged"
# shellcheck disable=SC2016 # The title is literal text, not a command.
title='fix: "Quote" \back $(touch pwned) `id` ${{ x }}'
pr 109 1 ".title = $(jq -Rn --arg t "${title}" '$t')"
labeled 109 1 alice
run
expect "109:2.40:alice"
if [[ "$(jq -r '.[0].title' "${WORK}/pairs")" != "${title}" ]]; then
	fail_case "title: got $(jq -r '.[0].title' "${WORK}/pairs")"
fi
if [[ "$(wc -l <"${WORK}/output")" != 1 ]]; then
	fail_case "GITHUB_OUTPUT has more than the pairs line"
fi

begin "owner: the merger, when a bot added the label"
pr 110 1
labeled 110 1 "backporter[bot]" Bot
run
expect "110:2.40:merger"

begin "owner: empty, when a bot added the label and a bot merged"
pr 111 1 '.merged_by = {login: "merge-bot[bot]", type: "Bot"}'
labeled 111 1 "backporter[bot]" Bot
run
expect "111:2.40:"

begin "a target whose PR already exists is skipped"
pr 112 1
labeled 112 1 alice
echo 9001 >"${WORK}/fixtures/existing.112-to-2.40"
run
expect ""

begin "a target that already contains the merge commit is skipped"
pr 113 1
labeled 113 1 alice
for status in behind identical; do
	echo "${status}" >"${WORK}/fixtures/compare.2.40"
	run
	expect ""
done

begin "latest: the highest release/2.X by number, exact names only"
printf 'release/2.9\nrelease/2.10\nrelease/2.40\nrelease/2.41_hotfix\nrelease/2.42.0-rc\nrelease/3.0\n' >"${WORK}/fixtures/refs"
pr 114 1
labeled 114 1 alice
run
expect "114:2.40:alice"

begin "supported: the latest three branches plus the ESR branches, once each"
printf 'release/2.34\nrelease/2.37\nrelease/2.38\nrelease/2.39\nrelease/2.40\n' >"${WORK}/fixtures/refs"
printf '# Active ESR versions.\n\n2.34\n2.40\n2.20\n' >"${WORK}/esr"
pr 115 1 '.labels = [{name: "backport"}]'
jq '.[0].label.name = "backport"' <<<'[{"event": "labeled", "created_at": "'"$(ago 1)"'", "label": {}, "actor": {"login": "alice", "type": "User"}}]' >"${WORK}/fixtures/events.115"
echo 9002 >"${WORK}/fixtures/existing.115-to-2.39"
LABEL=backport TARGETS=supported run
expect "115:2.34:alice 115:2.38:alice 115:2.40:alice"
if ! grep -qF "ESR branch release/2.20 not found" "${WORK}/stderr"; then
	fail_case "no warning for the missing ESR branch"
fi

begin "PR_NUMBER: processes a PR outside the window, and only that PR"
pr 116 500
labeled 116 400 alice
pr 117 1
labeled 117 1 alice
PR_NUMBER=116 run
expect "116:2.40:alice"

begin "PR_NUMBER: fails for a PR without the label"
pr 118 1 '.labels = [{name: "other"}]'
PR_NUMBER=118 run
expect_failure "has no cherry-pick label"

begin "PR_NUMBER: fails for a PR that isn't merged"
pr 119 1 '.merged = false | .merged_at = null | .merge_commit_sha = null'
PR_NUMBER=119 run
expect_failure "isn't merged"

begin "invalid inputs are rejected before any API call"
PR_NUMBER='1; echo x' run
expect_failure "PR_NUMBER must be a number"
LOOKBACK_HOURS=abc run
expect_failure "LOOKBACK_HOURS must be a whole number"
LOOKBACK_HOURS=721 run
expect_failure "LOOKBACK_HOURS must be a whole number"
TARGETS=all run
expect_failure "TARGETS must be latest or supported"
LABEL='x" or true or "' run
expect_failure "LABEL must be a lowercase label name"
if [[ -e "${WORK}/fixtures/calls" ]]; then
	fail_case "the API was called with invalid inputs"
fi

# An API error must fail the run. Reporting no pairs would silently skip a
# cherry-pick.
for kind in issues pr events refs existing compare; do
	begin "an error from the ${kind} call fails the run"
	pr 120 1
	labeled 120 1 alice
	: >"${WORK}/fixtures/fail.${kind}"
	run
	expect_failure "HTTP 403"
done

if ((failures > 0)); then
	echo "${failures} failure(s)"
	exit 1
fi
echo "ok"
