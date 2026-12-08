package main

import (
	"strings"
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

func TestChangelogBaseVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		release string
		merged  []string
		all     []string
		want    string // "" when no tag of the series is reachable.
	}{
		{
			name:    "patch starts from the previous release",
			release: "v2.41.1",
			merged:  []string{"v2.41.0", "v2.41.0-rc.1", "v2.41.0-rc.0"},
			all:     []string{"v2.41.0", "v2.41.0-rc.1", "v2.41.0-rc.0", "v2.40.3"},
			want:    "v2.41.0",
		},
		{
			name:    "patch skips its own earlier candidate",
			release: "v2.41.1",
			merged:  []string{"v2.41.1-rc.0", "v2.41.0", "v2.41.0-rc.1"},
			all:     []string{"v2.41.1-rc.0", "v2.41.0", "v2.41.0-rc.1", "v2.40.3"},
			want:    "v2.41.0",
		},
		{
			// The last release of the earlier series is on another
			// branch, so it is not among the merged tags.
			name:    "first release starts from the last release of the earlier series",
			release: "v2.41.0",
			merged:  []string{"v2.41.0-rc.1", "v2.41.0-rc.0", "v2.40.0-rc.0"},
			all:     []string{"v2.41.0-rc.1", "v2.41.0-rc.0", "v2.40.3", "v2.40.2", "v2.40.0-rc.0", "v2.39.9"},
			want:    "v2.40.3",
		},
		{
			name:    "no tag of the series is reachable",
			release: "v2.41.0",
			merged:  []string{"v2.40.0-rc.0", "v2.39.0"},
			all:     []string{"v2.40.3", "v2.40.0-rc.0", "v2.39.0"},
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			release := parseTags(t, tt.release)[0]
			got := changelogBaseVersion(release, parseTags(t, tt.merged...), parseTags(t, tt.all...))
			gotStr := ""
			if got != nil {
				gotStr = got.String()
			}
			if gotStr != tt.want {
				t.Fatalf("changelogBaseVersion(%s) = %q, want %q", tt.release, gotStr, tt.want)
			}
		})
	}
}

func TestMainlineOnceReleased(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		release string
		tags    []string
		want    bool
	}{
		{name: "first release of a new series", release: "v2.41.0", tags: []string{"v2.41.0-rc.0", "v2.40.3", "v2.39.9"}, want: true},
		{name: "first release of a new series, already tagged", release: "v2.41.0", tags: []string{"v2.41.0", "v2.41.0-rc.0", "v2.40.3"}, want: true},
		{name: "patch of the latest series", release: "v2.41.1", tags: []string{"v2.41.1-rc.0", "v2.41.0", "v2.40.3"}, want: true},
		{name: "patch of an older series", release: "v2.40.4", tags: []string{"v2.41.0", "v2.40.4-rc.0", "v2.40.3"}, want: false},
		{name: "no release yet", release: "v2.41.0", tags: []string{"v2.41.0-rc.0"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			release := parseTags(t, tt.release)[0]
			if got := mainlineOnceReleased(release, parseTags(t, tt.tags...)); got != tt.want {
				t.Fatalf("mainlineOnceReleased(%s) = %v, want %v", tt.release, got, tt.want)
			}
		})
	}
}

func TestPromotionNotes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 8, 0, 0, 0, 0, time.UTC)
	request := func(channel string) promotionRequest {
		return promotionRequest{
			Version:   version{2, 41, 0, ""},
			Candidate: version{2, 41, 0, "rc.1"},
			Channel:   channel,
		}
	}
	published := notesFixture(rcAdvisoryBlock, "v2.40.3", "v2.41.0-rc.1")
	// A note added by hand under the advisory. It names the candidate.
	const handNote = "\n> [!NOTE]\n> Tested as v2.41.0-rc.1 on our own deployment.\n"
	withHandNote := func(notes string) string {
		return strings.Replace(notes, "\n### BREAKING CHANGES\n", handNote+"\n### BREAKING CHANGES\n", 1)
	}

	tests := []struct {
		name           string
		published      string
		channel        string
		mainlineSeries bool
		want           string
	}{
		{
			name:           "mainline",
			published:      published,
			channel:        "mainline",
			mainlineSeries: true,
			want:           notesFixture(mainlineNoteBlock, "v2.40.3", "v2.41.0"),
		},
		{
			name:      "mainline channel on an older series",
			published: published,
			channel:   "mainline",
			want:      notesFixture("", "v2.40.3", "v2.41.0"),
		},
		{
			name:           "stable",
			published:      published,
			channel:        "stable",
			mainlineSeries: true,
			want:           stableHeaderBlock + notesFixture("", "v2.40.3", "v2.41.0"),
		},
		{
			name:           "notes edited on GitHub",
			published:      strings.ReplaceAll(withHandNote(published), "\n", "\r\n"),
			channel:        "mainline",
			mainlineSeries: true,
			want:           withHandNote(notesFixture(mainlineNoteBlock, "v2.40.3", "v2.41.0")),
		},
		{
			name:           "advisory already removed by hand",
			published:      withHandNote(notesFixture("", "v2.40.3", "v2.41.0-rc.1")),
			channel:        "mainline",
			mainlineSeries: true,
			want:           withHandNote(notesFixture(mainlineNoteBlock, "v2.40.3", "v2.41.0")),
		},
		{
			name:           "image named without the leading v",
			published:      strings.Replace(published, "coder:v2.41.0-rc.1", "coder:2.41.0-rc.1", 1),
			channel:        "mainline",
			mainlineSeries: true,
			want:           notesFixture(mainlineNoteBlock, "v2.40.3", "v2.41.0"),
		},
		{
			name:           "notes without the changelog heading",
			published:      "### Features\n\n- Add a page (#10, aaa1111)\n",
			channel:        "mainline",
			mainlineSeries: true,
			want:           strings.TrimPrefix(mainlineNoteBlock, "\n") + "\n### Features\n\n- Add a page (#10, aaa1111)\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := promotionNotes(tt.published, request(tt.channel), tt.mainlineSeries, now)
			if err != nil {
				t.Fatalf("promotionNotes() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("promotionNotes() mismatch\n--- got\n%s\n--- want\n%s", got, tt.want)
			}
		})
	}
}
