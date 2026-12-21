package xio_test

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/util/xio"
)

func TestHeadTailBuffer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		head, tail int
		writes     []string
		wantHead   string
		wantTail   string
		dropped    int64
	}{
		{"ExactFit", 2, 3, []string{"a", "bcde"}, "ab", "cde", 0},
		{"Wrap", 2, 3, []string{"abc", "de", "fg"}, "ab", "efg", 2},
		{"ReplaceAfterWrap", 2, 3, []string{"abcde", "f", "ghijkl", "m"}, "ab", "klm", 8},
		{"HeadOnly", 2, 0, []string{"abc", "d"}, "ab", "", 2},
		{"TailOnly", 0, 2, []string{"abc", "d"}, "", "cd", 2},
		{"DiscardAll", 0, 0, []string{"", "abc"}, "", "", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			buf := xio.NewHeadTailBuffer(tc.head, tc.tail)
			for _, s := range tc.writes {
				n, err := io.WriteString(buf, s)
				require.NoError(t, err)
				require.Equal(t, len(s), n)
			}
			head, tail, dropped := buf.Snapshot()
			require.Equal(t, tc.wantHead, head)
			require.Equal(t, tc.wantTail, tail)
			require.Equal(t, tc.dropped, dropped)
			require.Equal(t, tc.wantHead+tc.wantTail, string(buf.Bytes()))
		})
	}
}
