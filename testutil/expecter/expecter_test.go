package expecter_test

import (
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
	"github.com/coder/coder/v2/testutil/expecter"
)

//nolint:paralleltest // Reads the allocation counter of the whole process.
func TestExpectMatch_DoesNotCopyOutputPerCharacter(t *testing.T) {
	ctx := testutil.Context(t, testutil.WaitLong)
	e, w := expecter.NewPiped(t)

	// About what `coder -v port-forward` logs before it prints "Ready!".
	output := strings.Repeat("0123456789abcde\n", 2048)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := io.WriteString(w, output+"Ready!\n")
	require.NoError(t, err)
	got := e.ExpectMatch(ctx, "Ready!")
	runtime.ReadMemStats(&after)

	require.Equal(t, output+"Ready!", got)
	// Copying the output for every character allocates about 512 MiB here.
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20))
}
