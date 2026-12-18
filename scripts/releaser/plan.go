package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/xerrors"

	"github.com/coder/serpent"
)

// fullSHARe matches a full commit SHA.
var fullSHARe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// shortSHALen is the length of the commit SHAs shown in summaries.
const shortSHALen = 7

// candidateRequest is a request to cut a candidate of Version at
// Commit.
type candidateRequest struct {
	Version version
	Commit  string
}

// promotionRequest is a request to promote Candidate to the release
// of Version on Channel.
type promotionRequest struct {
	Version   version
	Candidate version
	Channel   string
}

// parseReleaseVersion parses a version without a prerelease suffix.
func parseReleaseVersion(s string) (version, error) {
	v, ok := parseVersion(s)
	if !ok || v.Pre != "" || v.String() != s {
		return version{}, xerrors.Errorf("version %q must be in the format vMAJOR.MINOR.PATCH (e.g. v2.41.0)", s)
	}
	return v, nil
}

func parseCandidateRequest(versionArg, commitArg string) (candidateRequest, error) {
	v, err := parseReleaseVersion(versionArg)
	if err != nil {
		return candidateRequest{}, err
	}
	if !fullSHARe.MatchString(commitArg) {
		return candidateRequest{}, xerrors.Errorf("commit %q must be a full 40-character SHA", commitArg)
	}
	return candidateRequest{Version: v, Commit: commitArg}, nil
}

func parsePromotionRequest(versionArg, candidateArg, channelArg string) (promotionRequest, error) {
	v, err := parseReleaseVersion(versionArg)
	if err != nil {
		return promotionRequest{}, err
	}
	candidate, ok := parseVersion(candidateArg)
	if !ok || candidate.rcNumber() < 0 || candidateTag(candidate, candidate.rcNumber()).String() != candidateArg {
		return promotionRequest{}, xerrors.Errorf("candidate %q must be in the format vMAJOR.MINOR.PATCH-rc.N (e.g. v2.41.0-rc.1)", candidateArg)
	}
	if !candidate.Equal(candidateTag(v, candidate.rcNumber())) {
		return promotionRequest{}, xerrors.Errorf("%s is not a candidate of %s", candidate, v)
	}
	if channelArg != channelMainline && channelArg != channelStable {
		return promotionRequest{}, xerrors.Errorf("channel %q must be %s or %s", channelArg, channelMainline, channelStable)
	}
	return promotionRequest{Version: v, Candidate: candidate, Channel: channelArg}, nil
}

// candidateTag returns the tag of candidate n of release v.
func candidateTag(v version, n int) version {
	return version{Major: v.Major, Minor: v.Minor, Patch: v.Patch, Pre: fmt.Sprintf("rc.%d", n)}
}

// highestCandidate returns the number of the highest candidate of
// release v among tags, or -1 when v has no candidate.
func highestCandidate(v version, tags []version) int {
	highest := -1
	for _, t := range tags {
		n := t.rcNumber()
		if n > highest && t.Equal(candidateTag(v, n)) {
			highest = n
		}
	}
	return highest
}

// nextCandidate returns the tag of the next candidate of release v.
func nextCandidate(v version, tags []version) (version, error) {
	if slices.ContainsFunc(tags, v.Equal) {
		return version{}, xerrors.Errorf("%s is already released, no more candidates can be cut for it", v)
	}
	return candidateTag(v, highestCandidate(v, tags)+1), nil
}

// checkPromotable returns an error unless candidate exists and is the
// highest candidate of release v.
func checkPromotable(v, candidate version, tags []version) error {
	if !slices.ContainsFunc(tags, candidate.Equal) {
		return xerrors.Errorf("candidate %s does not exist", candidate)
	}
	if highest := candidateTag(v, highestCandidate(v, tags)); !candidate.Equal(highest) {
		return xerrors.Errorf("candidate %s is not the highest candidate of %s, %s is", candidate, v, highest)
	}
	return nil
}

// checkReleaseTag reports whether the tag of release v already exists
// at the commit of candidate. releaseCommit is "" when the tag does
// not exist.
func checkReleaseTag(v, candidate version, candidateCommit, releaseCommit string) (alreadyTagged bool, err error) {
	if releaseCommit == "" {
		return false, nil
	}
	if releaseCommit != candidateCommit {
		return false, xerrors.Errorf("tag %s exists at %s, not at the commit of %s (%s)",
			v, shortSHA(releaseCommit), candidate, shortSHA(candidateCommit))
	}
	return true, nil
}

// summarizeChecks reduces the check runs on a commit to one word.
func summarizeChecks(runs []ghCheckRun) string {
	if len(runs) == 0 {
		return "none"
	}
	pending := false
	for _, run := range runs {
		if run.Status != "completed" {
			pending = true
			continue
		}
		switch run.Conclusion {
		case "success", "skipped", "neutral":
		default:
			return "failed"
		}
	}
	if pending {
		return "pending"
	}
	return "passed"
}

// describeCandidateCommit places the commit of a candidate relative to
// the previous candidate of the same release, if there is one.
func describeCandidateCommit(v version, previous *version, ahead, behind int) string {
	switch {
	case previous == nil:
		return fmt.Sprintf("first candidate of %s", v)
	case ahead == 0 && behind == 0:
		return fmt.Sprintf("same commit as %s", previous)
	case behind == 0:
		return fmt.Sprintf("%s after %s", countOf(ahead, "commit"), previous)
	case ahead == 0:
		return fmt.Sprintf("%s before %s", countOf(behind, "commit"), previous)
	default:
		return fmt.Sprintf("%s ahead of and %d behind %s", countOf(ahead, "commit"), behind, previous)
	}
}

func describeOpenPRs(prs []ghPR, branch string) string {
	if len(prs) == 0 {
		return "none against " + branch
	}
	numbers := make([]string, 0, len(prs))
	for _, pr := range prs {
		numbers = append(numbers, fmt.Sprintf("#%d", pr.Number))
	}
	return fmt.Sprintf("%d against %s (%s)", len(prs), branch, strings.Join(numbers, ", "))
}

// changelogBaseLabel names the point a changelog starts from.
func changelogBaseLabel(prevVersion *version, changelogBaseRef string) string {
	switch {
	case prevVersion != nil:
		return prevVersion.String()
	case changelogBaseRef != "":
		return shortSHA(changelogBaseRef)
	default:
		return "the beginning of time"
	}
}

// countOf formats n with a noun, adding the plural "s" when needed.
func countOf(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// shortSHA abbreviates a full commit SHA and leaves other refs alone.
func shortSHA(ref string) string {
	if fullSHARe.MatchString(ref) {
		return ref[:shortSHALen]
	}
	return ref
}

// planRow is one labeled line of a plan summary.
type planRow struct {
	Label string
	Value string
}

func printPlan(w io.Writer, rows []planRow) {
	for _, row := range rows {
		_, _ = fmt.Fprintf(w, "%-11s%s\n", row.Label, row.Value)
	}
}

// writePlanFiles writes the release notes and the step outputs of a
// plan. An empty path skips that file.
func writePlanFiles(notesFile, notes, githubOutput string, outputs []planRow) error {
	if notesFile != "" {
		if err := os.WriteFile(notesFile, []byte(notes), 0o600); err != nil {
			return xerrors.Errorf("write release notes: %w", err)
		}
	}
	if githubOutput == "" {
		return nil
	}
	var lines strings.Builder
	for _, output := range outputs {
		_, _ = fmt.Fprintf(&lines, "%s=%s\n", output.Label, output.Value)
	}
	f, err := os.OpenFile(githubOutput, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return xerrors.Errorf("open GitHub output file: %w", err)
	}
	if _, err := f.WriteString(lines.String()); err != nil {
		_ = f.Close()
		return xerrors.Errorf("write GitHub output file: %w", err)
	}
	if err := f.Close(); err != nil {
		return xerrors.Errorf("close GitHub output file: %w", err)
	}
	return nil
}

// requireOnBranch returns an error unless commit is reachable from
// origin/branch.
func requireOnBranch(commit, branch string) error {
	remoteBranch := "origin/" + branch
	if err := gitRun("rev-parse", "--verify", "--quiet", remoteBranch+"^{commit}"); err != nil {
		return xerrors.Errorf("branch %s not found", remoteBranch)
	}
	if err := gitRun("cat-file", "-e", commit+"^{commit}"); err != nil {
		return xerrors.Errorf("commit %s not found", commit)
	}
	if err := gitRun("merge-base", "--is-ancestor", commit, remoteBranch); err != nil {
		return xerrors.Errorf("commit %s is not on %s", shortSHA(commit), remoteBranch)
	}
	return nil
}

func notesFileOption(notesFile *string) serpent.Option {
	return serpent.Option{
		Name:        "notes-file",
		Flag:        "notes-file",
		Description: "Write the release notes to this file.",
		Value:       serpent.StringOf(notesFile),
	}
}

func githubOutputOption(githubOutput *string) serpent.Option {
	return serpent.Option{
		Name:        "github-output",
		Flag:        "github-output",
		Env:         "GITHUB_OUTPUT",
		Description: "Append the plan as key=value lines to this file.",
		Value:       serpent.StringOf(githubOutput),
	}
}

func planCandidateCmd() *serpent.Command {
	var versionArg, commitArg, notesFile, githubOutput string
	return &serpent.Command{
		Use:   "plan-candidate --version <version> --commit <sha>",
		Short: "Check a request to cut a release candidate and print the plan.",
		Long: "Reads local git and GitHub without changing either. Needs every\n" +
			"tag and the release branches of origin in the local clone.",
		Options: serpent.OptionSet{
			{
				Name:        "version",
				Flag:        "version",
				Description: "Version to cut a candidate of, as vMAJOR.MINOR.PATCH.",
				Required:    true,
				Value:       serpent.StringOf(&versionArg),
			},
			{
				Name:        "commit",
				Flag:        "commit",
				Description: "Full SHA of the commit to cut the candidate at.",
				Required:    true,
				Value:       serpent.StringOf(&commitArg),
			},
			notesFileOption(&notesFile),
			githubOutputOption(&githubOutput),
		},
		Handler: func(inv *serpent.Invocation) error {
			req, err := parseCandidateRequest(versionArg, commitArg)
			if err != nil {
				return err
			}
			return planCandidate(inv, req, notesFile, githubOutput)
		},
	}
}

func planCandidate(inv *serpent.Invocation, req candidateRequest, notesFile, githubOutput string) error {
	v, commit := req.Version, req.Commit
	branch := releaseBranch(v.Major, v.Minor)

	allTags, err := allSemverTags()
	if err != nil {
		return xerrors.Errorf("list tags: %w", err)
	}
	candidate, err := nextCandidate(v, allTags)
	if err != nil {
		return err
	}
	if err := requireOnBranch(commit, branch); err != nil {
		return err
	}

	var previous *version
	var ahead, behind int
	if n := candidate.rcNumber(); n > 0 {
		previousTag := candidateTag(v, n-1)
		previous = &previousTag
		ahead, behind, err = aheadBehind(previous.String(), commit)
		if err != nil {
			return xerrors.Errorf("compare %s with %s: %s", shortSHA(commit), previous, commandErrorDetail(err))
		}
	}

	mergedTags, err := mergedSemverTags(commit)
	if err != nil {
		return xerrors.Errorf("list merged tags: %w", err)
	}
	prevVersion := changelogBaseVersion(v, mergedTags, allTags)
	var changelogBaseRef string
	if prevVersion == nil {
		changelogBaseRef, _ = untaggedChangelogBase(commit, mergedTags, v.Major, v.Minor)
	}
	commits, err := commitLog(changelogRange(prevVersion, changelogBaseRef, commit))
	if err != nil {
		return xerrors.Errorf("read commit log: %s", commandErrorDetail(err))
	}
	prMeta, err := ghBuildPRMetadataMap(commits)
	if err != nil {
		return xerrors.Errorf("fetch PR metadata: %s", commandErrorDetail(err))
	}
	entries := changelogEntries(commits, prMeta)
	changes := 0
	for _, section := range entries {
		changes += len(section)
	}
	notes := candidateReleaseNotes(candidate, prevVersion, changelogBaseRef, entries)

	ci := "unknown"
	if runs, err := ghListCheckRuns(commit); err != nil {
		warnf(inv.Stderr, "Failed to list check runs: %s", commandErrorDetail(err))
	} else {
		ci = summarizeChecks(runs)
	}
	openPRs := "unknown"
	if prs, err := ghListOpenPRs(branch); err != nil {
		warnf(inv.Stderr, "Failed to list open PRs: %s", commandErrorDetail(err))
	} else {
		openPRs = describeOpenPRs(prs, branch)
	}

	printPlan(inv.Stdout, []planRow{
		{"Candidate", candidate.String()},
		{"Commit", fmt.Sprintf("%s on %s, %s", shortSHA(commit), branch, describeCandidateCommit(v, previous, ahead, behind))},
		{"CI", ci},
		{"Open PRs", openPRs},
		{"Notes", fmt.Sprintf("%s since %s", countOf(changes, "change"), changelogBaseLabel(prevVersion, changelogBaseRef))},
	})

	return writePlanFiles(notesFile, notes, githubOutput, []planRow{
		{"candidate", candidate.String()},
		{"version", strings.TrimPrefix(v.String(), "v")},
		{"branch", branch},
		{"commit", commit},
	})
}

func planPromotionCmd() *serpent.Command {
	var versionArg, candidateArg, channelArg, notesFile, githubOutput string
	return &serpent.Command{
		Use:   "plan-promotion --version <version> --candidate <candidate> --channel <channel>",
		Short: "Check a request to promote a release candidate and print the plan.",
		Long: "Reads local git and GitHub without changing either. Needs every\n" +
			"tag in the local clone.",
		Options: serpent.OptionSet{
			{
				Name:        "version",
				Flag:        "version",
				Description: "Version to release, as vMAJOR.MINOR.PATCH.",
				Required:    true,
				Value:       serpent.StringOf(&versionArg),
			},
			{
				Name:        "candidate",
				Flag:        "candidate",
				Description: "Candidate to promote, as vMAJOR.MINOR.PATCH-rc.N.",
				Required:    true,
				Value:       serpent.StringOf(&candidateArg),
			},
			{
				Name:        "channel",
				Flag:        "channel",
				Description: "Channel to release on: " + channelMainline + " or " + channelStable + ".",
				Required:    true,
				Value:       serpent.StringOf(&channelArg),
			},
			notesFileOption(&notesFile),
			githubOutputOption(&githubOutput),
		},
		Handler: func(inv *serpent.Invocation) error {
			req, err := parsePromotionRequest(versionArg, candidateArg, channelArg)
			if err != nil {
				return err
			}
			return planPromotion(inv, req, notesFile, githubOutput)
		},
	}
}

func planPromotion(inv *serpent.Invocation, req promotionRequest, notesFile, githubOutput string) error {
	v, candidate := req.Version, req.Candidate

	allTags, err := allSemverTags()
	if err != nil {
		return xerrors.Errorf("list tags: %w", err)
	}
	if err := checkPromotable(v, candidate, allTags); err != nil {
		return err
	}
	release, found, err := ghReleaseByTag(candidate.String())
	if err != nil {
		return xerrors.Errorf("look up the release of %s: %s", candidate, commandErrorDetail(err))
	}
	if !found || release.Draft {
		return xerrors.Errorf("candidate %s has no published GitHub release", candidate)
	}

	candidateCommit, err := tagCommit(candidate.String())
	if err != nil {
		return xerrors.Errorf("resolve tag %s: %s", candidate, commandErrorDetail(err))
	}
	var releaseCommit string
	if slices.ContainsFunc(allTags, v.Equal) {
		releaseCommit, err = tagCommit(v.String())
		if err != nil {
			return xerrors.Errorf("resolve tag %s: %s", v, commandErrorDetail(err))
		}
	}
	alreadyTagged, err := checkReleaseTag(v, candidate, candidateCommit, releaseCommit)
	if err != nil {
		return err
	}

	notes, err := promotionNotes(release.Body, req, mainlineOnceReleased(v, allTags), time.Now())
	if err != nil {
		return err
	}

	tagState := "not created yet"
	if alreadyTagged {
		tagState = "already exists at this commit, resuming"
	}
	printPlan(inv.Stdout, []planRow{
		{"Release", v.String()},
		{"Candidate", candidate.String()},
		{"Commit", shortSHA(candidateCommit)},
		{"Channel", req.Channel},
		{"Tag", tagState},
	})

	return writePlanFiles(notesFile, notes, githubOutput, []planRow{
		{"tag", v.String()},
		{"version", strings.TrimPrefix(v.String(), "v")},
		{"candidate", candidate.String()},
		{"commit", candidateCommit},
		{"branch", releaseBranch(v.Major, v.Minor)},
		{"already_tagged", fmt.Sprintf("%t", alreadyTagged)},
	})
}
