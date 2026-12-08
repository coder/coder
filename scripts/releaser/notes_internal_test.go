package main

import (
	"testing"
	"time"
)

const (
	rcAdvisoryBlock = `
> [!NOTE]
> This is a **release candidate** (RC) for testing purposes. It is not recommended for production use. Please report any issues you encounter. Learn more about our [Release Schedule](https://coder.com/docs/reference/releases).
`
	mainlineNoteBlock = `
> [!NOTE]
> This is a mainline Coder release. We advise enterprise customers without a staging environment to install our [latest stable release](https://github.com/coder/coder/releases/latest) while we refine this version. Learn more about our [Release Schedule](https://coder.com/docs/reference/releases).
`
	stableHeaderBlock = "> ## Stable (since December 08, 2026)\n\n"

	// notesChangelog is the changelog of notesEntries.
	notesChangelog = `
### BREAKING CHANGES

- CLI: Remove the old flag (#30, ccc3333) (@carol)

### Features

- Dashboard: Add a page (#10, aaa1111) (@alice)
- Standalone change (bbb2222)

### Experimental changes

These changes are feature-flagged and can be enabled with the ` + "`--experiments`" + ` server flag. They may change or be removed in future releases.

- Server: Try a new thing (#40, ddd4444) (@dave)
`
)

// notesFooter is what follows the changelog in the notes of tag when
// the changelog starts from base.
func notesFooter(base, tag string) string {
	return `
Compare: [` + "`" + base + "..." + tag + "`" + `](https://github.com/coder/coder/compare/` + base + "..." + tag + `)

## Container image

- ` + "`docker pull ghcr.io/coder/coder:" + tag + "`" + `

## Install/upgrade

Refer to our docs to [install](https://coder.com/docs/install) or [upgrade](https://coder.com/docs/install/operate/upgrade) Coder, or use a release asset below.
`
}

// notesFixture is the notes of tag with the changelog of notesEntries
// since base. note is the block under the changelog heading, if any.
func notesFixture(note, base, tag string) string {
	return "## Changelog\n" + note + notesChangelog + notesFooter(base, tag)
}

// notesEntries returns the changelog entries of a fixed set of commits.
func notesEntries() map[string][]string {
	commits := []commitEntry{
		{SHA: "aaa1111", FullSHA: "aaa1111-full", Title: "feat(site): add a page (#10)", PRCount: 10},
		{SHA: "bbb2222", FullSHA: "bbb2222-full", Title: "feat: standalone change"},
		{SHA: "ccc3333", FullSHA: "ccc3333-full", Title: "fix(cli): remove the old flag (#30)", PRCount: 30},
		{SHA: "ddd4444", FullSHA: "ddd4444-full", Title: "feat(coderd): try a new thing (#40)", PRCount: 40},
		{SHA: "eee5555", FullSHA: "eee5555-full", Title: "chore: bump a dependency (#50)", PRCount: 50},
	}
	prMeta := &prMetadataMaps{
		bySHA: map[string]prMetadata{
			"aaa1111-full": {Author: "alice"},
		},
		byNumber: map[int]prMetadata{
			30: {Author: "carol", Labels: []string{"release/breaking"}},
			40: {Author: "dave", Labels: []string{"release/experimental"}},
			50: {Author: "app/dependabot"},
		},
	}
	return changelogEntries(commits, prMeta)
}

func TestRenderReleaseNotes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 8, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		version version
		channel string
		// latest is the latest release when the notes are rendered.
		latest           *version
		prevVersion      *version
		changelogBaseRef string
		entries          map[string][]string
		want             string
	}{
		{
			name:        "release candidate",
			version:     version{2, 41, 0, "rc.1"},
			channel:     "rc",
			latest:      &version{2, 40, 3, ""},
			prevVersion: &version{2, 40, 3, ""},
			entries:     notesEntries(),
			want:        notesFixture(rcAdvisoryBlock, "v2.40.3", "v2.41.0-rc.1"),
		},
		{
			name:        "mainline in the series of the latest release",
			version:     version{2, 41, 1, ""},
			channel:     "mainline",
			latest:      &version{2, 41, 0, ""},
			prevVersion: &version{2, 41, 0, ""},
			entries:     notesEntries(),
			want:        notesFixture(mainlineNoteBlock, "v2.41.0", "v2.41.1"),
		},
		{
			name:        "mainline in an older series",
			version:     version{2, 40, 4, ""},
			channel:     "mainline",
			latest:      &version{2, 41, 0, ""},
			prevVersion: &version{2, 40, 3, ""},
			entries:     notesEntries(),
			want:        notesFixture("", "v2.40.3", "v2.40.4"),
		},
		{
			name:        "stable",
			version:     version{2, 40, 4, ""},
			channel:     "stable",
			latest:      &version{2, 40, 3, ""},
			prevVersion: &version{2, 40, 3, ""},
			entries:     notesEntries(),
			want:        stableHeaderBlock + notesFixture("", "v2.40.3", "v2.40.4"),
		},
		{
			name:             "no changes and no earlier tag",
			version:          version{2, 41, 0, ""},
			channel:          "mainline",
			changelogBaseRef: "0123abc",
			want:             "## Changelog\n\n_No changes since the beginning of time._\n" + notesFooter("0123abc", "v2.41.0"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := renderReleaseNotes(releaseNotesParams{
				Version:          tt.version,
				Channel:          tt.channel,
				MainlineSeries:   isMainlineSeries(tt.latest, tt.version),
				PrevVersion:      tt.prevVersion,
				ChangelogBaseRef: tt.changelogBaseRef,
				Entries:          tt.entries,
				Now:              now,
			})
			if got != tt.want {
				t.Fatalf("renderReleaseNotes() mismatch\n--- got\n%s\n--- want\n%s", got, tt.want)
			}
		})
	}
}

func TestChangelogRange(t *testing.T) {
	t.Parallel()

	prev := &version{2, 40, 3, ""}

	tests := []struct {
		name             string
		prevVersion      *version
		changelogBaseRef string
		want             string
	}{
		{name: "from the previous version", prevVersion: prev, want: "v2.40.3..HEAD"},
		{name: "from a base ref", changelogBaseRef: "0123abc", want: "0123abc..HEAD"},
		{name: "previous version wins over the base ref", prevVersion: prev, changelogBaseRef: "0123abc", want: "v2.40.3..HEAD"},
		{name: "no base", want: "HEAD"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := changelogRange(tt.prevVersion, tt.changelogBaseRef, "HEAD"); got != tt.want {
				t.Fatalf("changelogRange() = %q, want %q", got, tt.want)
			}
		})
	}
}
