package main

import (
	"fmt"
	"strings"
	"time"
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
	imageTag := fmt.Sprintf("ghcr.io/coder/coder:%s", p.Version.String())
	_, _ = fmt.Fprintf(&notes, "\n## Container image\n\n- `docker pull %s`\n", imageTag)

	// Install/upgrade links.
	_, _ = fmt.Fprintln(&notes, "\n## Install/upgrade")
	_, _ = fmt.Fprintln(&notes, "\nRefer to our docs to [install](https://coder.com/docs/install) or [upgrade](https://coder.com/docs/install/operate/upgrade) Coder, or use a release asset below.")

	return notes.String()
}
