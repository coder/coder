package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/xerrors"
)

// Release channels.
const (
	channelRC       = "rc"
	channelMainline = "mainline"
	channelStable   = "stable"
)

const (
	// rcAdvisory is the note shown on release candidates.
	rcAdvisory = "> [!NOTE]\n" +
		"> This is a **release candidate** (RC) for testing purposes. It is not recommended for production use. Please report any issues you encounter. Learn more about our [Release Schedule](https://coder.com/docs/reference/releases)."
	// mainlineNote is the note shown on releases of the mainline series.
	mainlineNote = "> [!NOTE]\n" +
		"> This is a mainline Coder release. We advise enterprise customers without a staging environment to install our [latest stable release](https://github.com/coder/coder/releases/latest) while we refine this version. Learn more about our [Release Schedule](https://coder.com/docs/reference/releases)."

	changelogHeading = "## Changelog"

	// imageRepo is the repository of the Coder container image.
	imageRepo = "ghcr.io/coder/coder"
)

// noteSections lists the release note sections in display order.
var noteSections = []struct {
	Key   string
	Title string
}{
	{"breaking", "BREAKING CHANGES"},
	{"security", "SECURITY"},
	{"feat", "Features"},
	{"fix", "Bug fixes"},
	{"docs", "Documentation"},
	{"refactor", "Code refactoring"},
	{"perf", "Performance improvements"},
	{"test", "Tests"},
	{"build", "Builds"},
	{"ci", "Continuous integration"},
	{"chore", "Chores"},
	{"revert", "Reverts"},
	{"other", "Other changes"},
	{"experimental", "Experimental changes"},
}

// releaseNotesParams holds the inputs of renderReleaseNotes.
type releaseNotesParams struct {
	Version version
	Channel string
	// MainlineSeries reports whether Version is in the mainline series.
	MainlineSeries bool
	// PrevVersion is the tag the changelog starts from, if any.
	PrevVersion *version
	// ChangelogBaseRef is the ref the changelog starts from when
	// PrevVersion is nil.
	ChangelogBaseRef string
	// Entries holds the changelog lines keyed by section.
	Entries map[string][]string
	Now     time.Time
}

// stableHeader returns the header that opens the notes of a stable
// release.
func stableHeader(now time.Time) string {
	return fmt.Sprintf("> ## Stable (since %s)\n\n", now.Format("January 02, 2006"))
}

// channelNote returns the note shown under the changelog heading, or
// "" when the channel has none. Patches on older branches (e.g. ESR)
// are neither mainline nor stable, so they get no note.
func channelNote(channel string, mainlineSeries bool) string {
	switch {
	case channel == channelRC:
		return rcAdvisory
	case channel == channelMainline && mainlineSeries:
		return mainlineNote
	default:
		return ""
	}
}

// isMainlineSeries reports whether v is in the same minor series as
// the latest release.
func isMainlineSeries(latest *version, v version) bool {
	return latest != nil && v.Minor == latest.Minor
}

// mainlineOnceReleased reports whether v is in the mainline series
// once it is released. Counting v among the releases gives the same
// answer before and after its tag exists.
func mainlineOnceReleased(v version, allTags []version) bool {
	latest := latestRelease(allTags)
	if latest == nil || v.GreaterThan(*latest) {
		latest = &v
	}
	return isMainlineSeries(latest, v)
}

// untaggedChangelogBase returns the ref the changelog starts from when
// head reaches no tag of the major.minor series: the merge-base with
// the previous release branch (isMergeBase is true), or else the
// latest reachable tag of an earlier minor. It returns "" when there
// is neither.
func untaggedChangelogBase(head string, mergedTags []version, major, minor int) (ref string, isMergeBase bool) {
	prevReleaseBranch := releaseBranch(major, minor-1)
	if mb, err := gitOutput("merge-base", head, "origin/"+prevReleaseBranch); err == nil && mb != "" {
		return mb, true
	}
	if t := latestBeforeSeries(mergedTags, major, minor); t != nil {
		return t.String(), false
	}
	return "", false
}

// changelogBaseVersion returns the tag the changelog of release v
// starts from, or nil when the release commit reaches no tag of the
// series. mergedTags holds the tags reachable from the release commit
// and allTags every tag, both sorted descending.
//
// Candidates are skipped: the first release of a series starts from
// the last release of an earlier series, and a patch from the last
// release of its own series.
func changelogBaseVersion(v version, mergedTags, allTags []version) *version {
	prev := latestInSeries(mergedTags, v.Major, v.Minor)
	if prev == nil || !prev.IsRC() {
		return prev
	}
	if v.Patch > 0 {
		return latestInSeries(releaseTags(mergedTags), v.Major, v.Minor)
	}
	if lastStable := latestBeforeSeries(releaseTags(allTags), v.Major, v.Minor); lastStable != nil {
		return lastStable
	}
	return prev
}

// changelogRange returns the git range that holds the changes of a
// release at head.
func changelogRange(prevVersion *version, changelogBaseRef, head string) string {
	switch {
	case prevVersion != nil:
		return prevVersion.String() + ".." + head
	case changelogBaseRef != "":
		return changelogBaseRef + ".." + head
	default:
		return head
	}
}

// changelogEntries turns commits into changelog lines keyed by
// section.
func changelogEntries(commits []commitEntry, prMeta *prMetadataMaps) map[string][]string {
	entries := make(map[string][]string)
	for _, c := range commits {
		meta := prMeta.lookupCommit(c.FullSHA, c.PRCount)
		// Skip dependabot commits.
		if meta.Author == "dependabot" || meta.Author == "app/dependabot" {
			continue
		}
		cat := categorizeCommit(c.Title, meta.Labels)
		humanTitle := humanizeTitle(c.Title)
		// Strip trailing PR ref from humanized title if present,
		// so we can rebuild it with the SHA appended.
		humanTitle = prNumRe.ReplaceAllString(humanTitle, "")
		humanTitle = strings.TrimSpace(humanTitle)
		// Build entry: - Title (#PR, SHA) (@author)
		var entry string
		if c.PRCount > 0 {
			entry = fmt.Sprintf("- %s (#%d, %s)", humanTitle, c.PRCount, c.SHA)
		} else {
			entry = fmt.Sprintf("- %s (%s)", humanTitle, c.SHA)
		}
		if meta.Author != "" {
			entry += fmt.Sprintf(" (@%s)", meta.Author)
		}
		entries[cat] = append(entries[cat], entry)
	}
	return entries
}

// renderReleaseNotes builds release notes markdown matching the format
// from scripts/release/generate_release_notes.sh.
func renderReleaseNotes(p releaseNotesParams) string {
	var notes strings.Builder

	// Stable since header, mainline blurb, or RC advisory.
	if p.Channel == channelStable {
		_, _ = notes.WriteString(stableHeader(p.Now))
	}
	_, _ = fmt.Fprintln(&notes, changelogHeading)
	if note := channelNote(p.Channel, p.MainlineSeries); note != "" {
		_, _ = fmt.Fprintf(&notes, "\n%s\n", note)
	}

	hasContent := false
	for _, s := range noteSections {
		if entries, ok := p.Entries[s.Key]; ok && len(entries) > 0 {
			_, _ = fmt.Fprintf(&notes, "\n### %s\n\n", s.Title)
			if s.Key == "experimental" {
				_, _ = fmt.Fprintln(&notes, "These changes are feature-flagged and can be enabled with the `--experiments` server flag. They may change or be removed in future releases.")
				_, _ = fmt.Fprintln(&notes)
			}
			for _, e := range entries {
				_, _ = fmt.Fprintln(&notes, e)
			}
			hasContent = true
		}
	}
	if !hasContent {
		prevStr := "the beginning of time"
		if p.PrevVersion != nil {
			prevStr = p.PrevVersion.String()
		}
		_, _ = fmt.Fprintf(&notes, "\n_No changes since %s._\n", prevStr)
	}

	// Compare link.
	compareBase := p.ChangelogBaseRef
	if p.PrevVersion != nil {
		compareBase = p.PrevVersion.String()
	}
	if compareBase != "" {
		_, _ = fmt.Fprintf(&notes, "\nCompare: [`%s...%s`](https://github.com/%s/%s/compare/%s...%s)\n",
			compareBase, p.Version, owner, repo, compareBase, p.Version)
	}

	// Container image.
	// The release workflow tags the image via scripts/image_tag.sh, which
	// always prefixes the version with "v" (ghcr.io/coder/coder:v2.37.5).
	imageTag := fmt.Sprintf("%s:%s", imageRepo, p.Version.String())
	_, _ = fmt.Fprintf(&notes, "\n## Container image\n\n- `docker pull %s`\n", imageTag)

	// Install/upgrade links.
	_, _ = fmt.Fprintln(&notes, "\n## Install/upgrade")
	_, _ = fmt.Fprintln(&notes, "\nRefer to our docs to [install](https://coder.com/docs/install) or [upgrade](https://coder.com/docs/install/operate/upgrade) Coder, or use a release asset below.")

	return notes.String()
}

// candidateReleaseNotes renders the notes published on a candidate:
// the notes of its release, with the release candidate advisory and
// with the compare link and the container image at the candidate tag.
func candidateReleaseNotes(candidate version, prevVersion *version, changelogBaseRef string, entries map[string][]string) string {
	return renderReleaseNotes(releaseNotesParams{
		Version:          candidate,
		Channel:          channelRC,
		PrevVersion:      prevVersion,
		ChangelogBaseRef: changelogBaseRef,
		Entries:          entries,
	})
}

// promotionNotes turns the notes published on a candidate into the
// notes of its release: the release candidate advisory is removed, the
// text of the channel takes its place, and the compare link and the
// container image move to the release tag.
func promotionNotes(published string, req promotionRequest, mainlineSeries bool, now time.Time) (string, error) {
	if req.Channel != channelMainline && req.Channel != channelStable {
		return "", xerrors.Errorf("unhandled channel %q", req.Channel)
	}
	// Notes edited on GitHub come back with CRLF line endings.
	lines := strings.Split(strings.ReplaceAll(published, "\r\n", "\n"), "\n")
	lines = removeRCAdvisory(lines)
	if note := channelNote(req.Channel, mainlineSeries); note != "" {
		lines = insertChannelNote(lines, note)
	}
	lines = retagNotes(lines, req.Candidate, req.Version)
	notes := strings.Join(lines, "\n")
	if req.Channel == channelStable {
		notes = stableHeader(now) + notes
	}
	return notes, nil
}

// retagNotes moves the compare link and the container image from the
// candidate tag to the release tag. Other lines are kept as they are.
func retagNotes(lines []string, candidate, release version) []string {
	image := imageRepo + ":" + release.String()
	retagged := make([]string, 0, len(lines))
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "Compare: "):
			line = strings.ReplaceAll(line, "..."+candidate.String(), "..."+release.String())
		case strings.HasPrefix(line, "- `docker pull "):
			line = strings.ReplaceAll(line, imageRepo+":"+candidate.String(), image)
			// Older notes name the image without the leading "v".
			line = strings.ReplaceAll(line, imageRepo+":"+strings.TrimPrefix(candidate.String(), "v"), image)
		}
		retagged = append(retagged, line)
	}
	return retagged
}

// removeRCAdvisory drops the release candidate advisory and the blank
// line before it. Other notes are kept.
func removeRCAdvisory(lines []string) []string {
	for start, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "> [!NOTE]") {
			continue
		}
		end := start + 1
		for end < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[end]), ">") {
			end++
		}
		note := strings.ToLower(strings.Join(lines[start:end], "\n"))
		if !strings.Contains(note, "release candidate") {
			continue
		}
		if start > 0 && strings.TrimSpace(lines[start-1]) == "" {
			start--
		}
		return slices.Concat(lines[:start], lines[end:])
	}
	return lines
}

// insertChannelNote places note under the changelog heading, or at the
// top when the heading is missing.
func insertChannelNote(lines []string, note string) []string {
	noteLines := append([]string{""}, strings.Split(note, "\n")...)
	for i, line := range lines {
		if strings.TrimSpace(line) == changelogHeading {
			return slices.Concat(lines[:i+1], noteLines, lines[i+1:])
		}
	}
	return slices.Concat(noteLines[1:], []string{""}, lines)
}
