package ledger_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/scripts/releaser/ledger"
)

var baseTime = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// hashes returns a valid hash for every platform. Different seeds give
// different hashes.
func hashes(seed int) map[string]string {
	m := make(map[string]string, len(ledger.Platforms))
	for i, p := range ledger.Platforms {
		m[p] = fmt.Sprintf("%064x", seed*100+i+1)
	}
	return m
}

// view is the part of a ledger that clients read.
type view struct {
	Latest string
	Lines  []string
}

func views(l ledger.Ledgers) map[ledger.Channel]view {
	out := make(map[ledger.Channel]view, len(l))
	for ch, f := range l {
		out[ch] = view{Latest: f.Latest, Lines: f.LineOrder}
	}
	return out
}

func marshalAll(t *testing.T, l ledger.Ledgers) map[ledger.Channel]string {
	t.Helper()
	out := make(map[ledger.Channel]string, len(l))
	for ch, f := range l {
		b, err := ledger.Marshal(f)
		require.NoError(t, err)
		out[ch] = string(b)
	}
	return out
}

type step struct {
	version string
	stable  bool
	want    map[ledger.Channel]view
}

var esrLines = []string{"2.37", "2.40"}

// timeline is a release history where 2.37 and 2.40 are ESR lines. After every
// release it lists what each channel must show.
var timeline = []step{
	{
		version: "2.37.0",
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.37.0", Lines: []string{"2.37"}},
			ledger.Stable:   {Latest: "", Lines: []string{}},
			ledger.ESR:      {Latest: "2.37.0", Lines: []string{"2.37"}},
		},
	},
	{
		version: "2.38.0",
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.38.0", Lines: []string{"2.38"}},
			ledger.Stable:   {Latest: "", Lines: []string{}},
			ledger.ESR:      {Latest: "2.37.0", Lines: []string{"2.37"}},
		},
	},
	{
		// The first stable release of an older line. It is in stable and esr.
		version: "2.37.1",
		stable:  true,
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.38.0", Lines: []string{"2.38"}},
			ledger.Stable:   {Latest: "2.37.1", Lines: []string{"2.37"}},
			ledger.ESR:      {Latest: "2.37.1", Lines: []string{"2.37"}},
		},
	},
	{
		version: "2.39.0",
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.39.0", Lines: []string{"2.39"}},
			ledger.Stable:   {Latest: "2.37.1", Lines: []string{"2.37"}},
			ledger.ESR:      {Latest: "2.37.1", Lines: []string{"2.37"}},
		},
	},
	{
		version: "2.38.1",
		stable:  true,
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.39.0", Lines: []string{"2.39"}},
			ledger.Stable:   {Latest: "2.38.1", Lines: []string{"2.38", "2.37"}},
			ledger.ESR:      {Latest: "2.37.1", Lines: []string{"2.37"}},
		},
	},
	{
		// 2.40.0 is mainline and an ESR. Stable does not change until a
		// release of 2.39 is marked stable.
		version: "2.40.0",
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.40.0", Lines: []string{"2.40"}},
			ledger.Stable:   {Latest: "2.38.1", Lines: []string{"2.38", "2.37"}},
			ledger.ESR:      {Latest: "2.40.0", Lines: []string{"2.40", "2.37"}},
		},
	},
	{
		// 2.37 leaves stable.
		version: "2.39.1",
		stable:  true,
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.40.0", Lines: []string{"2.40"}},
			ledger.Stable:   {Latest: "2.39.1", Lines: []string{"2.39", "2.38"}},
			ledger.ESR:      {Latest: "2.40.0", Lines: []string{"2.40", "2.37"}},
		},
	},
	{
		// 2.40 is stable material, but no release of it is marked stable
		// yet. Stable keeps its two lines.
		version: "2.41.0",
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.41.0", Lines: []string{"2.41"}},
			ledger.Stable:   {Latest: "2.39.1", Lines: []string{"2.39", "2.38"}},
			ledger.ESR:      {Latest: "2.40.0", Lines: []string{"2.40", "2.37"}},
		},
	},
	{
		version: "2.40.1",
		stable:  true,
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.41.0", Lines: []string{"2.41"}},
			ledger.Stable:   {Latest: "2.40.1", Lines: []string{"2.40", "2.39"}},
			ledger.ESR:      {Latest: "2.40.1", Lines: []string{"2.40", "2.37"}},
		},
	},
	{
		// A patch of an older ESR line is only in esr, and does not become
		// the latest ESR.
		version: "2.37.2",
		want: map[ledger.Channel]view{
			ledger.Mainline: {Latest: "2.41.0", Lines: []string{"2.41"}},
			ledger.Stable:   {Latest: "2.40.1", Lines: []string{"2.40", "2.39"}},
			ledger.ESR:      {Latest: "2.40.1", Lines: []string{"2.40", "2.37"}},
		},
	},
}

// replay adds the first n releases of the timeline and returns the ledgers.
// It checks every step on the way.
func replay(t *testing.T, n int) ledger.Ledgers {
	t.Helper()

	cur := ledger.Ledgers{}
	for i, s := range timeline[:n] {
		before := marshalAll(t, cur)
		next, err := ledger.Update(cur, ledger.Input{
			Version:  s.version,
			Stable:   s.stable,
			SHA256:   hashes(i),
			ESRLines: esrLines,
			Now:      baseTime.Add(time.Duration(i) * time.Hour),
		})
		require.NoError(t, err, "release %s", s.version)
		require.Equal(t, s.want, views(next), "after release %s", s.version)
		require.Equal(t, before, marshalAll(t, cur), "Update modified its input at release %s", s.version)
		cur = next
	}
	return cur
}

func TestUpdate_ReleaseHistory(t *testing.T) {
	t.Parallel()

	got := replay(t, len(timeline))

	// Each channel records the releases that belong to it: mainline the
	// releases of the newest line, stable the releases that were marked stable
	// and esr the releases of ESR lines. 2.40.0 is in two channels with the
	// same hashes.
	require.ElementsMatch(t,
		[]string{"2.37.0", "2.38.0", "2.39.0", "2.40.0", "2.41.0"},
		keys(got[ledger.Mainline].Releases))
	require.ElementsMatch(t,
		[]string{"2.37.1", "2.38.1", "2.39.1", "2.40.1"},
		keys(got[ledger.Stable].Releases))
	require.ElementsMatch(t,
		[]string{"2.37.0", "2.37.1", "2.37.2", "2.40.0", "2.40.1"},
		keys(got[ledger.ESR].Releases))
	require.Equal(t, hashes(5), got[ledger.Mainline].Releases["2.40.0"].SHA256)
	require.Equal(t, hashes(5), got[ledger.ESR].Releases["2.40.0"].SHA256)

	// Lines that left a channel are listed as retired, and their releases
	// are kept.
	require.ElementsMatch(t, []string{"2.37", "2.38"}, keys(got[ledger.Stable].RetiredLines))
	require.ElementsMatch(t, []string{"2.37", "2.38", "2.39", "2.40"}, keys(got[ledger.Mainline].RetiredLines))
	require.Empty(t, got[ledger.ESR].RetiredLines)
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestUpdate_Repeat(t *testing.T) {
	t.Parallel()

	// Repeating the last update of the timeline later must not change a file,
	// not even its updated_at.
	cur := replay(t, len(timeline))
	last := timeline[len(timeline)-1]
	again, err := ledger.Update(cur, ledger.Input{
		Version:  last.version,
		Stable:   last.stable,
		SHA256:   hashes(len(timeline) - 1),
		ESRLines: esrLines,
		Now:      baseTime.Add(100 * time.Hour),
	})
	require.NoError(t, err)
	require.Equal(t, marshalAll(t, cur), marshalAll(t, again))
}

func TestUpdate_ESRLineRemoved(t *testing.T) {
	t.Parallel()

	// 2.34 is dropped from esr_versions.txt before the next release.
	cur := ledger.Ledgers{}
	for i, s := range []struct {
		version string
		esr     []string
	}{
		{"2.34.21", []string{"2.34"}},
		{"2.40.0", []string{"2.34", "2.40"}},
		{"2.40.1", []string{"2.40"}},
	} {
		var err error
		cur, err = ledger.Update(cur, ledger.Input{
			Version:  s.version,
			SHA256:   hashes(i),
			ESRLines: s.esr,
			Now:      baseTime.Add(time.Duration(i) * time.Hour),
		})
		require.NoError(t, err)
	}

	esr := cur[ledger.ESR]
	require.Equal(t, []string{"2.40"}, esr.LineOrder)
	require.Equal(t, "2.40.1", esr.Latest)
	require.Equal(t, []string{"2.34"}, keys(esr.RetiredLines))
	require.Contains(t, esr.Releases, "2.34.21")
}

func TestUpdate_SkippedDotZero(t *testing.T) {
	t.Parallel()

	// 2.41.0 was never released, so 2.41 starts with 2.41.1.
	cur := ledger.Ledgers{}
	for i, v := range []string{"2.40.0", "2.41.1"} {
		var err error
		cur, err = ledger.Update(cur, ledger.Input{
			Version: v,
			SHA256:  hashes(i),
			Now:     baseTime.Add(time.Duration(i) * time.Hour),
		})
		require.NoError(t, err)
	}
	require.Equal(t, view{Latest: "2.41.1", Lines: []string{"2.41"}}, views(cur)[ledger.Mainline])
	require.Equal(t, []string{"2.40"}, keys(cur[ledger.Mainline].RetiredLines))
}

func TestUpdate_Errors(t *testing.T) {
	t.Parallel()

	valid := func() ledger.Input {
		return ledger.Input{
			Version:  "2.40.2",
			SHA256:   hashes(1),
			ESRLines: esrLines,
			Now:      baseTime,
		}
	}

	tests := []struct {
		name    string
		mutate  func(in *ledger.Input)
		wantErr string
	}{
		{
			name:    "StableOnNewestLine",
			mutate:  func(in *ledger.Input) { in.Stable = true },
			wantErr: "not a stable line",
		},
		{
			name: "StableOutsideWindow",
			mutate: func(in *ledger.Input) {
				in.Version = "2.37.5"
				in.Stable = true
			},
			wantErr: "not a stable line",
		},
		{
			name:    "VersionWithPrefix",
			mutate:  func(in *ledger.Input) { in.Version = "v2.40.2" },
			wantErr: "invalid version",
		},
		{
			name:    "PreRelease",
			mutate:  func(in *ledger.Input) { in.Version = "2.40.2-rc.0" },
			wantErr: "invalid version",
		},
		{
			name:    "MissingPlatform",
			mutate:  func(in *ledger.Input) { delete(in.SHA256, "linux_armv7") },
			wantErr: "missing SHA-256 for platform linux_armv7",
		},
		{
			name:    "UnknownPlatform",
			mutate:  func(in *ledger.Input) { in.SHA256["plan9_amd64"] = hashes(1)["linux_amd64"] },
			wantErr: "unknown platform",
		},
		{
			name:    "ShortHash",
			mutate:  func(in *ledger.Input) { in.SHA256["linux_amd64"] = "abc" },
			wantErr: "not 64 lowercase hex characters",
		},
		{
			name:    "UppercaseHash",
			mutate:  func(in *ledger.Input) { in.SHA256["linux_amd64"] = fmt.Sprintf("%064X", 0xABCDEF) },
			wantErr: "not 64 lowercase hex characters",
		},
		{
			name:    "InvalidESRLine",
			mutate:  func(in *ledger.Input) { in.ESRLines = []string{"2.x"} },
			wantErr: "ESR lines",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// 2.40 is the newest line, and stable lists 2.39 and 2.38.
			cur := replay(t, 7)
			in := valid()
			tt.mutate(&in)
			_, err := ledger.Update(cur, in)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}

	t.Run("SameVersionWithDifferentHashes", func(t *testing.T) {
		t.Parallel()

		cur := replay(t, 7)
		in := valid()
		next, err := ledger.Update(cur, in)
		require.NoError(t, err)

		in.SHA256 = hashes(2)
		_, err = ledger.Update(next, in)
		require.ErrorContains(t, err, "already recorded with different SHA-256 hashes")
	})
}
