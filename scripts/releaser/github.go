package main

import (
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/xerrors"
)

// ghOutput runs a gh CLI command and returns trimmed stdout.
func ghOutput(args ...string) (string, error) {
	cmd := exec.Command("gh", args...)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", exitErr
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// commandErrorDetail returns what a failed command wrote to stderr, or
// the error text when it wrote nothing.
func commandErrorDetail(err error) string {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if detail := strings.TrimSpace(string(exitErr.Stderr)); detail != "" {
			return detail
		}
	}
	return err.Error()
}

// checkGHAuth verifies that the gh CLI is installed and
// authenticated. Returns true if gh is available.
func checkGHAuth() bool {
	cmd := exec.Command("gh", "auth", "status")
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run() == nil
}

// ghPR is a minimal pull request representation parsed from gh CLI
// JSON output.
type ghPR struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Author string `json:"author"`
	Labels []string
}

// ghListOpenPRs returns open PRs targeting the given branch via
// the gh CLI.
func ghListOpenPRs(branch string) ([]ghPR, error) {
	out, err := ghOutput("pr", "list",
		"--repo", owner+"/"+repo,
		"--base", branch,
		"--state", "open",
		"--json", "number,title,author",
		"--jq", `.[] | "\(.number)\t\(.title)\t\(.author.login)"`,
	)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var prs []ghPR
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		num, _ := strconv.Atoi(parts[0])
		prs = append(prs, ghPR{
			Number: num,
			Title:  parts[1],
			Author: parts[2],
		})
	}
	return prs, nil
}

// ghCheckRun is the state of one check run on a commit.
type ghCheckRun struct {
	Status     string
	Conclusion string
}

// ghListCheckRuns returns the latest check runs on commit.
func ghListCheckRuns(commit string) ([]ghCheckRun, error) {
	out, err := ghOutput("api", "--paginate",
		"repos/"+owner+"/"+repo+"/commits/"+commit+"/check-runs?per_page=100",
		"--jq", `.check_runs[] | "\(.status)\t\(.conclusion // "")"`,
	)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var runs []ghCheckRun
	for _, line := range strings.Split(out, "\n") {
		status, conclusion, _ := strings.Cut(line, "\t")
		runs = append(runs, ghCheckRun{Status: status, Conclusion: conclusion})
	}
	return runs, nil
}

// ghRelease is a GitHub release.
type ghRelease struct {
	Draft bool   `json:"isDraft"`
	Body  string `json:"description"`
}

// releaseByTagQuery selects the release of a tag.
const releaseByTagQuery = `query($owner: String!, $name: String!, $tag: String!) {
  repository(owner: $owner, name: $name) {
    release(tagName: $tag) { isDraft description }
  }
}`

// ghReleaseByTag returns the release of tag. found is false when
// there is none.
func ghReleaseByTag(tag string) (release ghRelease, found bool, err error) {
	out, err := ghOutput("api", "graphql",
		"-f", "query="+releaseByTagQuery,
		"-f", "owner="+owner,
		"-f", "name="+repo,
		"-f", "tag="+tag,
		"--jq", ".data.repository.release // empty",
	)
	if err != nil {
		return ghRelease{}, false, err
	}
	if out == "" {
		return ghRelease{}, false, nil
	}
	if err := json.Unmarshal([]byte(out), &release); err != nil {
		return ghRelease{}, false, xerrors.Errorf("parse release %s: %w", tag, err)
	}
	return release, true, nil
}

// prMetadata holds labels and author for a merged PR.
type prMetadata struct {
	Labels []string
	Author string
}

// prMetadataMaps holds PR metadata indexed by both merge-commit SHA
// and PR number. On release branches, commits are cherry-picked so
// their SHA differs from the original merge commit on main. The PR
// number (preserved in the commit title) provides a fallback lookup.
type prMetadataMaps struct {
	bySHA    map[string]prMetadata
	byNumber map[int]prMetadata
}

// lookupCommit returns PR metadata for a commit, trying the full SHA
// first and falling back to PR number for cherry-picked commits.
func (m *prMetadataMaps) lookupCommit(fullSHA string, prNumber int) prMetadata {
	if meta, ok := m.bySHA[fullSHA]; ok {
		return meta
	}
	if prNumber > 0 {
		return m.byNumber[prNumber]
	}
	return prMetadata{}
}

// loadPRMetadata fetches PR metadata for the given commits via the gh
// CLI. It never fails: when the query errors, a warning is written and
// empty maps are returned so callers degrade to title-only
// categorization.
func loadPRMetadata(w io.Writer, commits []commitEntry) *prMetadataMaps {
	prMeta, err := ghBuildPRMetadataMap(commits)
	if err != nil {
		warnf(w, "Failed to fetch PR metadata: %v", err)
	} else if prMeta != nil {
		return prMeta
	}
	return emptyPRMetadata()
}

func emptyPRMetadata() *prMetadataMaps {
	return &prMetadataMaps{
		bySHA:    make(map[string]prMetadata),
		byNumber: make(map[int]prMetadata),
	}
}

// ghBuildPRMetadataMap returns PR metadata indexed by both
// merge-commit SHA and PR number for merged PRs targeting main.
// This matches the bash script's approach of querying --base main
// with a date filter based on the oldest commit in the range.
func ghBuildPRMetadataMap(commits []commitEntry) (*prMetadataMaps, error) {
	empty := &prMetadataMaps{
		bySHA:    make(map[string]prMetadata),
		byNumber: make(map[int]prMetadata),
	}
	if len(commits) == 0 {
		return empty, nil
	}
	// Find the earliest commit timestamp to scope the PR query.
	earliest := commits[0].Timestamp
	for _, c := range commits[1:] {
		if c.Timestamp < earliest {
			earliest = c.Timestamp
		}
	}
	lookbackDate := time.Unix(earliest, 0).Format("2006-01-02")

	out, err := ghOutput("pr", "list",
		"--repo", owner+"/"+repo,
		"--base", "main",
		"--state", "merged",
		"--limit", "10000",
		"--search", "merged:>="+lookbackDate,
		"--json", "number,mergeCommit,labels,author",
		"--jq", `.[] | "\(.number)\t\(.mergeCommit.oid)\t\(.author.login)\t\([.labels[].name] | join(","))"`,
	)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return empty, nil
	}
	result := &prMetadataMaps{
		bySHA:    make(map[string]prMetadata),
		byNumber: make(map[int]prMetadata),
	}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 4 {
			continue
		}
		num, _ := strconv.Atoi(parts[0])
		sha := parts[1]
		author := parts[2]
		var labels []string
		if parts[3] != "" {
			labels = strings.Split(parts[3], ",")
			slices.Sort(labels)
		}
		meta := prMetadata{
			Labels: labels,
			Author: author,
		}
		result.bySHA[sha] = meta
		if num > 0 {
			result.byNumber[num] = meta
		}
	}
	return result, nil
}

// ghFindDispatchedRun returns the URL of the release.yaml run that
// the current gh user dispatched on branch at or after since. A
// workflow dispatch doesn't return the run it creates, so this polls
// for a short while; it returns "" if the run doesn't show up.
func ghFindDispatchedRun(branch string, since time.Time) string {
	user, err := ghOutput("api", "user", "--jq", ".login")
	if err != nil || user == "" {
		return ""
	}
	query := `[.[] | select(.createdAt >= "` + since.UTC().Add(-time.Minute).Format(time.RFC3339) + `")] | first | .url // ""`
	for range 10 {
		url, err := ghOutput("run", "list",
			"--repo", owner+"/"+repo,
			"--workflow", "release.yaml",
			"--branch", branch,
			"--event", "workflow_dispatch",
			"--user", user,
			"--limit", "5",
			"--json", "url,createdAt",
			"--jq", query,
		)
		if err == nil && url != "" {
			return url
		}
		time.Sleep(3 * time.Second)
	}
	return ""
}
