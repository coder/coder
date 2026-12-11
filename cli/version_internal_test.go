package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
)

func Test_RootCmd_version(t *testing.T) {
	t.Parallel()

	// TestVersion covers a build with no release candidate.
	info := &versionInfo{
		Version:          "v2.41.0+4f1c2ab",
		ReleaseCandidate: "v2.41.0-rc.1",
		BuildTime:        time.Date(2027, time.January, 5, 17, 2, 11, 0, time.UTC),
		ExternalURL:      "https://github.com/coder/coder/commit/4f1c2ab",
	}

	for _, tt := range []struct {
		name     string
		args     []string
		expected string
	}{
		{
			name: "ReleaseCandidateText",
			args: []string{"--output=text"},
			expected: `Coder v2.41.0+4f1c2ab (v2.41.0-rc.1) Tue Jan  5 17:02:11 UTC 2027
https://github.com/coder/coder/commit/4f1c2ab

Full build of Coder, supports the server subcommand.
`,
		},
		{
			name: "ReleaseCandidateJSON",
			args: []string{"--output=json"},
			expected: `{
  "version": "v2.41.0+4f1c2ab",
  "release_candidate": "v2.41.0-rc.1",
  "build_time": "2027-01-05T17:02:11Z",
  "external_url": "https://github.com/coder/coder/commit/4f1c2ab",
  "slim": false,
  "agpl": false,
  "boring_crypto": false
}
`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cmd := (&RootCmd{}).version(func() *versionInfo { return info })
			inv := cmd.Invoke(tt.args...)
			stdout := new(bytes.Buffer)
			inv.Stdout = stdout

			ctx := testutil.Context(t, testutil.WaitShort)
			err := inv.WithContext(ctx).Run()
			require.NoError(t, err)
			require.Equal(t, tt.expected, strings.ReplaceAll(stdout.String(), "\r\n", "\n"))
		})
	}
}
