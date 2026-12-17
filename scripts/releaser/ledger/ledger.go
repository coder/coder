// Package ledger maintains the per-channel release ledgers that are published
// for external clients. There is one ledger per channel (mainline, stable and
// esr). All of them share one schema, so a client follows a channel by reading
// one file and finds the latest release with the same query on every channel.
//
// The package follows the existing release policy and does not redefine it:
//
//   - A release line (for example 2.40) is active from its first non-RC
//     release. This does not have to be the .0 release.
//   - Mainline lists the newest active line.
//   - Stable lists the two newest lines older than the newest line that have a
//     release published with release_channel=stable (N-1 and N-2).
//   - ESR lists the active lines named in scripts/release_channels/
//     esr_versions.txt.
//
// A release can be in more than one ledger. Releases are only ever added to a
// ledger. A line that leaves a channel moves to the retired lines of that
// ledger.
package ledger

import (
	"bytes"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/xerrors"
)

// SchemaVersion is the version of the ledger file format.
const SchemaVersion = 1

// stableLineCount is the number of lines listed by the stable channel.
const stableLineCount = 2

// Channel is a release channel with its own ledger.
type Channel string

const (
	// Mainline is the newest release line.
	Mainline Channel = "mainline"
	// Stable is the two release lines before the newest one.
	Stable Channel = "stable"
	// ESR is the set of Extended Support Release lines.
	ESR Channel = "esr"
)

// Channels lists every channel in a stable order.
var Channels = []Channel{Mainline, Stable, ESR}

// Platforms are the keys of the binary hashes of a release. They match the
// <os>_<arch> part of the release archive names.
var Platforms = []string{
	"darwin_amd64",
	"darwin_arm64",
	"linux_amd64",
	"linux_arm64",
	"linux_armv7",
	"windows_amd64",
	"windows_arm64",
}

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Release is one entry of a ledger.
type Release struct {
	// Line is the release line of the version, for example "2.40".
	Line string `json:"line"`
	// AddedAt is when the release was recorded in the ledger.
	AddedAt time.Time `json:"added_at"`
	// SHA256 maps a platform to the SHA-256 of the coder binary that is
	// packed in the release archive of that platform.
	SHA256 map[string]string `json:"sha256,omitempty"`
}

// File is the content of one ledger file.
type File struct {
	Schema  int     `json:"schema"`
	Channel Channel `json:"channel"`
	// UpdatedAt is when the file last changed.
	UpdatedAt time.Time `json:"updated_at"`
	// Latest is the newest release of the first line in LineOrder. It is
	// empty when the channel lists no line.
	Latest string `json:"latest"`
	// LineOrder lists the lines of the channel, newest first.
	LineOrder []string `json:"line_order"`
	// Lines maps each line in LineOrder to its newest release.
	Lines map[string]string `json:"lines"`
	// RetiredLines maps a line that left the channel to when it left.
	RetiredLines map[string]time.Time `json:"retired_lines"`
	// Releases holds every release ever added, keyed by version without a
	// leading "v".
	Releases map[string]Release `json:"releases"`
}

// Ledgers holds the ledger file of every channel.
type Ledgers map[Channel]File

// Input describes the release that is added to the ledgers.
type Input struct {
	// Version is the released version without a leading "v", for example
	// "2.40.0". Pre-releases are not recorded.
	Version string
	// Stable is set when the release was published with
	// release_channel=stable.
	Stable bool
	// SHA256 maps every platform in Platforms to the SHA-256 of its binary.
	SHA256 map[string]string
	// ESRLines lists the ESR lines from esr_versions.txt, for example
	// ["2.34", "2.40"].
	ESRLines []string
	// Now is the time that is recorded for changes.
	Now time.Time
}

// Update adds a release to the ledgers and recomputes the lines of every
// channel. It returns new ledgers and never modifies the given ones.
//
// Adding a version that is already in a ledger leaves that ledger unchanged,
// so the update can be repeated safely. It fails when the release is marked
// stable but is not on a line that the stable channel lists, because the
// stable channel would then not describe the release that clients receive.
func Update(current Ledgers, in Input) (Ledgers, error) {
	ver, err := parseVersion(in.Version)
	if err != nil {
		return nil, err
	}
	if err := validateSHA256(in.SHA256); err != nil {
		return nil, err
	}
	esr, err := parseLineSet(in.ESRLines)
	if err != nil {
		return nil, xerrors.Errorf("ESR lines: %w", err)
	}
	now := in.Now.UTC().Truncate(time.Second)

	next := make(Ledgers, len(Channels))
	for _, ch := range Channels {
		next[ch] = current[ch].clone()
	}

	// The newest line is the highest line of any release, including this one.
	newest := ver.line
	for _, ch := range Channels {
		for version, r := range next[ch].Releases {
			l, err := parseLine(r.Line)
			if err != nil {
				return nil, xerrors.Errorf("%s ledger, release %s: %w", ch, version, err)
			}
			if l.newerThan(newest) {
				newest = l
			}
		}
	}

	member := map[Channel]bool{
		Mainline: ver.line == newest,
		Stable:   in.Stable,
		ESR:      esr[ver.line],
	}
	for _, ch := range Channels {
		f := next[ch]
		f.Schema = SchemaVersion
		f.Channel = ch
		if member[ch] {
			if err := f.add(in.Version, ver.line, in.SHA256, now); err != nil {
				return nil, xerrors.Errorf("%s ledger: %w", ch, err)
			}
		}
		if err := f.refresh(newest, esr, now); err != nil {
			return nil, xerrors.Errorf("%s ledger: %w", ch, err)
		}
		next[ch] = f
	}

	if in.Stable && !slices.Contains(next[Stable].LineOrder, ver.line.String()) {
		return nil, xerrors.Errorf(
			"release %s is marked stable but line %s is not a stable line (stable lines: %s, newest line: %s)",
			in.Version, ver.line, strings.Join(next[Stable].LineOrder, ", "), newest,
		)
	}

	// Only touch updated_at when a file really changed, so repeating an
	// update does not produce a new file.
	for _, ch := range Channels {
		f := next[ch]
		before := current[ch]
		if before.Schema == 0 || !sameContent(before.normalized(ch), f) {
			f.UpdatedAt = now
		} else {
			f.UpdatedAt = before.UpdatedAt
		}
		next[ch] = f
	}
	return next, nil
}

// add records a release. Adding an existing version is a no-op unless the
// hashes differ, which would mean that two different binaries claim to be the
// same release.
func (f *File) add(version string, l line, hashes map[string]string, now time.Time) error {
	if existing, ok := f.Releases[version]; ok {
		if !maps.Equal(existing.SHA256, hashes) {
			return xerrors.Errorf("release %s is already recorded with different SHA-256 hashes", version)
		}
		return nil
	}
	f.Releases[version] = Release{
		Line:    l.String(),
		AddedAt: now,
		SHA256:  maps.Clone(hashes),
	}
	return nil
}

// refresh recomputes the lines of the channel from its releases.
func (f *File) refresh(newest line, esr map[line]bool, now time.Time) error {
	// Find the newest release of every line.
	latest := make(map[line]version)
	for v, r := range f.Releases {
		l, err := parseLine(r.Line)
		if err != nil {
			return xerrors.Errorf("release %s: %w", v, err)
		}
		ver, err := parseVersion(v)
		if err != nil {
			return xerrors.Errorf("release %s: %w", v, err)
		}
		if ver.line != l {
			return xerrors.Errorf("release %s is recorded under line %s", v, l)
		}
		if cur, ok := latest[l]; !ok || ver.patch > cur.patch {
			latest[l] = ver
		}
	}

	var eligible []line
	for l := range latest {
		switch f.Channel {
		case Mainline:
			if l == newest {
				eligible = append(eligible, l)
			}
		case Stable:
			// The newest line is mainline. It is not stable until a newer
			// line exists.
			if newest.newerThan(l) {
				eligible = append(eligible, l)
			}
		case ESR:
			if esr[l] {
				eligible = append(eligible, l)
			}
		}
	}
	slices.SortFunc(eligible, func(a, b line) int {
		if a.newerThan(b) {
			return -1
		}
		if b.newerThan(a) {
			return 1
		}
		return 0
	})
	if f.Channel == Stable && len(eligible) > stableLineCount {
		eligible = eligible[:stableLineCount]
	}

	previous := f.Lines
	f.LineOrder = make([]string, 0, len(eligible))
	f.Lines = make(map[string]string, len(eligible))
	for _, l := range eligible {
		f.LineOrder = append(f.LineOrder, l.String())
		f.Lines[l.String()] = latest[l].String()
	}
	f.Latest = ""
	if len(f.LineOrder) > 0 {
		f.Latest = f.Lines[f.LineOrder[0]]
	}

	for l := range previous {
		if _, ok := f.Lines[l]; !ok {
			if _, retired := f.RetiredLines[l]; !retired {
				f.RetiredLines[l] = now
			}
		}
	}
	for l := range f.Lines {
		delete(f.RetiredLines, l)
	}
	return nil
}

// sameContent reports whether two files serialize to the same bytes.
func sameContent(a, b File) bool {
	x, err := Marshal(a)
	if err != nil {
		return false
	}
	y, err := Marshal(b)
	if err != nil {
		return false
	}
	return bytes.Equal(x, y)
}

// normalized returns the file with all maps and slices set, so that it is
// serialized the same way no matter how it was built.
func (f File) normalized(ch Channel) File {
	f = f.clone()
	f.Schema = SchemaVersion
	f.Channel = ch
	return f
}

// clone returns a deep copy of the file with all maps and slices set.
func (f File) clone() File {
	c := f
	c.LineOrder = slices.Clone(f.LineOrder)
	if c.LineOrder == nil {
		c.LineOrder = []string{}
	}
	c.Lines = maps.Clone(f.Lines)
	if c.Lines == nil {
		c.Lines = map[string]string{}
	}
	c.RetiredLines = maps.Clone(f.RetiredLines)
	if c.RetiredLines == nil {
		c.RetiredLines = map[string]time.Time{}
	}
	c.Releases = make(map[string]Release, len(f.Releases))
	for v, r := range f.Releases {
		r.SHA256 = maps.Clone(r.SHA256)
		c.Releases[v] = r
	}
	return c
}

// validateSHA256 checks that there is exactly one valid hash for every
// platform.
func validateSHA256(hashes map[string]string) error {
	for _, p := range Platforms {
		h, ok := hashes[p]
		if !ok {
			return xerrors.Errorf("missing SHA-256 for platform %s", p)
		}
		if !sha256Re.MatchString(h) {
			return xerrors.Errorf("SHA-256 for platform %s is not 64 lowercase hex characters: %q", p, h)
		}
	}
	for p := range hashes {
		if !slices.Contains(Platforms, p) {
			return xerrors.Errorf("unknown platform %q", p)
		}
	}
	return nil
}

// ParseESRLines returns the lines listed in the content of
// scripts/release_channels/esr_versions.txt. Blank lines and comments are
// skipped.
func ParseESRLines(content string) []string {
	var lines []string
	for _, l := range strings.Split(content, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		lines = append(lines, l)
	}
	return lines
}

// line is a release line, which is the major and minor part of a version.
type line struct {
	major, minor int
}

func (l line) String() string {
	return strconv.Itoa(l.major) + "." + strconv.Itoa(l.minor)
}

func (l line) newerThan(o line) bool {
	if l.major != o.major {
		return l.major > o.major
	}
	return l.minor > o.minor
}

// version is a released version without a pre-release part.
type version struct {
	line
	patch int
}

func (v version) String() string {
	return v.line.String() + "." + strconv.Itoa(v.patch)
}

// parseLine parses a line such as "2.40".
func parseLine(s string) (line, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 2 {
		return line{}, xerrors.Errorf("invalid release line %q, want MAJOR.MINOR", s)
	}
	nums, err := parseNumbers(parts)
	if err != nil {
		return line{}, xerrors.Errorf("invalid release line %q: %w", s, err)
	}
	return line{major: nums[0], minor: nums[1]}, nil
}

// parseVersion parses a version such as "2.40.1". A leading "v" and a
// pre-release part are not accepted.
func parseVersion(s string) (version, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return version{}, xerrors.Errorf("invalid version %q, want MAJOR.MINOR.PATCH without a leading v or a pre-release part", s)
	}
	nums, err := parseNumbers(parts)
	if err != nil {
		return version{}, xerrors.Errorf("invalid version %q: %w", s, err)
	}
	return version{line: line{major: nums[0], minor: nums[1]}, patch: nums[2]}, nil
}

func parseNumbers(parts []string) ([]int, error) {
	nums := make([]int, len(parts))
	for i, p := range parts {
		// Atoi accepts signs, so check for digits only.
		if p == "" || strings.Trim(p, "0123456789") != "" {
			return nil, xerrors.Errorf("%q is not a number", p)
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, xerrors.Errorf("%q is not a number: %w", p, err)
		}
		nums[i] = n
	}
	return nums, nil
}

func parseLineSet(lines []string) (map[line]bool, error) {
	set := make(map[line]bool, len(lines))
	for _, s := range lines {
		l, err := parseLine(s)
		if err != nil {
			return nil, err
		}
		set[l] = true
	}
	return set, nil
}
