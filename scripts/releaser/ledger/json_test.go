package ledger_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/scripts/releaser/ledger"
)

// TestMarshal_Format pins the file format that external clients read. A
// change to a key or to the layout is a change to the public contract.
func TestMarshal_Format(t *testing.T) {
	t.Parallel()

	in := ledger.Input{
		Version:  "2.40.0",
		ESRLines: []string{"2.40"},
		Now:      time.Date(2026, 12, 1, 12, 30, 15, 0, time.UTC),
	}
	in.SHA256 = map[string]string{}
	for i, p := range ledger.Platforms {
		in.SHA256[p] = strings.Repeat(string(rune('1'+i)), 64)
	}
	got, err := ledger.Update(ledger.Ledgers{}, in)
	require.NoError(t, err)

	b, err := ledger.Marshal(got[ledger.ESR])
	require.NoError(t, err)

	const want = `{
  "schema": 1,
  "channel": "esr",
  "updated_at": "2026-12-01T12:30:15Z",
  "latest": "2.40.0",
  "line_order": [
    "2.40"
  ],
  "lines": {
    "2.40": "2.40.0"
  },
  "retired_lines": {},
  "releases": {
    "2.40.0": {
      "line": "2.40",
      "added_at": "2026-12-01T12:30:15Z",
      "sha256": {
        "darwin_amd64": "1111111111111111111111111111111111111111111111111111111111111111",
        "darwin_arm64": "2222222222222222222222222222222222222222222222222222222222222222",
        "linux_amd64": "3333333333333333333333333333333333333333333333333333333333333333",
        "linux_arm64": "4444444444444444444444444444444444444444444444444444444444444444",
        "linux_armv7": "5555555555555555555555555555555555555555555555555555555555555555",
        "windows_amd64": "6666666666666666666666666666666666666666666666666666666666666666",
        "windows_arm64": "7777777777777777777777777777777777777777777777777777777777777777"
      }
    }
  }
}
`
	require.Equal(t, want, string(b))
}

func TestParse(t *testing.T) {
	t.Parallel()

	cur := replay(t, len(timeline))
	stable, err := ledger.Marshal(cur[ledger.Stable])
	require.NoError(t, err)

	// A file that was written can be read back and written again unchanged.
	f, err := ledger.Parse(ledger.Stable, stable)
	require.NoError(t, err)
	again, err := ledger.Marshal(f)
	require.NoError(t, err)
	require.Equal(t, string(stable), string(again))

	tests := []struct {
		name    string
		channel ledger.Channel
		data    string
		wantErr string
	}{
		{
			name:    "OtherChannel",
			channel: ledger.Mainline,
			data:    string(stable),
			wantErr: `file is for channel "stable"`,
		},
		{
			name:    "NewerSchema",
			channel: ledger.Stable,
			data:    strings.Replace(string(stable), `"schema": 1`, `"schema": 2`, 1),
			wantErr: "unsupported schema 2",
		},
		{
			// A field of a newer schema must not be dropped silently when the
			// file is written again.
			name:    "UnknownField",
			channel: ledger.Stable,
			data:    strings.Replace(string(stable), `"schema": 1,`, `"schema": 1, "signature": "x",`, 1),
			wantErr: "unknown field",
		},
		{
			name:    "TrailingData",
			channel: ledger.Stable,
			data:    string(stable) + "{}",
			wantErr: "unexpected data",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := ledger.Parse(tt.channel, []byte(tt.data))
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestParseESRLines(t *testing.T) {
	t.Parallel()

	content := "# Active ESR versions.\n#\n2.34\n\n  2.40  \n"
	require.Equal(t, []string{"2.34", "2.40"}, ledger.ParseESRLines(content))
}
