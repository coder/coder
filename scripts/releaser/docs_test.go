package main //nolint:testpackage // Tests unexported release helpers.

import (
	"fmt"
	"strings"
	"testing"
)

// TestUpdateCalendarLatestReleaseVersionPrefix checks the formatting of the
// "Latest Release" cell produced by updateCalendar. version.String() already
// includes a leading "v", so the link label must not add a second one, while
// the release tag URL keeps the "v" because tags are prefixed with it.
func TestUpdateCalendarLatestReleaseVersionPrefix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		newVer  version
		channel string
		want    string
	}{
		{
			name:    "patch release",
			newVer:  version{Major: 2, Minor: 35, Patch: 1},
			channel: "mainline",
			want:    "[v2.35.1](https://github.com/coder/coder/releases/tag/v2.35.1)",
		},
		{
			name:    "minor release",
			newVer:  version{Major: 2, Minor: 35, Patch: 0},
			channel: "mainline",
			want:    "[v2.35.0](https://github.com/coder/coder/releases/tag/v2.35.0)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rows := []calendarRow{{
				ReleaseName:   "2.35",
				Major:         2,
				Minor:         35,
				ReleaseDate:   "February 03, 2026",
				Status:        "Mainline",
				LatestRelease: "N/A",
			}}

			got := updateCalendar(rows, tt.newVer, tt.channel, nil)

			var cell string
			for _, r := range got {
				if r.Major == tt.newVer.Major && r.Minor == tt.newVer.Minor {
					cell = r.LatestRelease
					break
				}
			}

			if cell != tt.want {
				t.Fatalf("LatestRelease = %q, want %q", cell, tt.want)
			}
		})
	}
}

// TestUpdateCalendarNotReleasedRowName checks that a "Not Released" row is
// promoted to "Mainline" with a major.minor "Release name" link (patch
// omitted) once its minor version is released.
func TestUpdateCalendarNotReleasedRowName(t *testing.T) {
	t.Parallel()

	rows := []calendarRow{{
		ReleaseName:   "2.36",
		Major:         2,
		Minor:         36,
		Status:        "Not Released",
		LatestRelease: "N/A",
	}}

	got := updateCalendar(rows, version{Major: 2, Minor: 36, Patch: 0}, "mainline", nil)

	if got[0].Status != "Mainline" {
		t.Errorf("Status = %q, want %q", got[0].Status, "Mainline")
	}
	const want = "[2.36](https://coder.com/changelog/coder-2-36)"
	if got[0].ReleaseName != want {
		t.Fatalf("ReleaseName = %q, want %q", got[0].ReleaseName, want)
	}
}

// TestRenderCalendarTableSeparatorWidth ensures every separator segment is as
// wide as its header segment, matching what markdown-table-formatter enforces
// in CI. The first column was previously rendered one dash short, which made
// `make fmt` fail on wizard-generated docs PRs.
func TestRenderCalendarTableSeparatorWidth(t *testing.T) {
	t.Parallel()

	rows := []calendarRow{
		{
			ReleaseName:   "[2.39](https://coder.com/changelog/coder-2-39)",
			Major:         2,
			Minor:         39,
			ReleaseDate:   "November 03, 2026",
			Status:        "Mainline",
			LatestRelease: "[v2.39.2](https://github.com/coder/coder/releases/tag/v2.39.2)",
		},
		{
			ReleaseName:   "2.40",
			Major:         2,
			Minor:         40,
			Status:        "Not Released",
			LatestRelease: "N/A",
		},
	}

	lines := strings.Split(strings.TrimSuffix(renderCalendarTable(rows), "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least header and separator lines, got %d", len(lines))
	}
	header := strings.Split(lines[0], "|")
	sep := strings.Split(lines[1], "|")
	if len(header) != len(sep) {
		t.Fatalf("header has %d columns, separator has %d", len(header), len(sep))
	}
	for i := range header {
		if len(header[i]) != len(sep[i]) {
			t.Errorf("column %d: header width %d, separator width %d", i, len(header[i]), len(sep[i]))
		}
	}
}

// TestUpdateCalendarESRStatuses checks that ESR statuses follow the active
// ESR set: a retired ESR loses its ESR status and is trimmed like other
// unsupported rows, an active ESR outside the standard channels is kept, and
// a newly designated ESR in a channel gets the "(ESR)" suffix.
func TestUpdateCalendarESRStatuses(t *testing.T) {
	t.Parallel()

	row := func(minor int, status string) calendarRow {
		return calendarRow{
			ReleaseName: fmt.Sprintf("2.%d", minor),
			Major:       2,
			Minor:       minor,
			Status:      status,
		}
	}
	rows := []calendarRow{
		row(29, "Extended Support Release"),
		row(34, "Extended Support Release"),
		row(35, "Not Supported"),
		row(36, "Not Supported"),
		row(37, "Security Support"),
		row(38, "Stable"),
		row(39, "Mainline"),
		row(40, "Not Released"),
	}
	esr := map[string]bool{"2.34": true, "2.40": true}

	got := updateCalendar(rows, version{Major: 2, Minor: 40, Patch: 0}, "mainline", esr)

	want := map[int]string{
		34: "Extended Support Release",
		35: "Not Supported",
		36: "Not Supported",
		37: "Not Supported",
		38: "Security Support",
		39: "Stable",
		40: "Mainline (ESR)",
		41: "Not Released",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(got), len(want), got)
	}
	for _, r := range got {
		if r.Status != want[r.Minor] {
			t.Errorf("2.%d Status = %q, want %q", r.Minor, r.Status, want[r.Minor])
		}
	}
}
