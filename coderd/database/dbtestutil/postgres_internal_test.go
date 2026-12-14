package dbtestutil

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

func TestNextPostgresSocket(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const workers = 3
	workerSockets := []string{
		filepath.Join(root, "0"),
		filepath.Join(root, "1"),
		filepath.Join(root, "2"),
	}
	for _, want := range append(workerSockets, workerSockets[0]) {
		socket, err := nextPostgresSocket(root, workers)
		require.NoError(t, err)
		require.Equal(t, want, socket)
	}

	var assignments errgroup.Group
	start := make(chan struct{})
	sockets := make([]string, 4*workers)
	for i := range sockets {
		assignments.Go(func() error {
			<-start
			socket, err := nextPostgresSocket(root, workers)
			sockets[i] = socket
			return err
		})
	}
	close(start)
	require.NoError(t, assignments.Wait())
	want := make([]string, 0, len(sockets))
	for range 4 {
		want = append(want, workerSockets...)
	}
	require.ElementsMatch(t, want, sockets)
}

func TestCopyStrategyClauseForVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		versionNum int
		want       string
	}{
		{name: "PostgreSQL13HasNoStrategyOption", versionNum: 130022, want: ""},
		{name: "PostgreSQL14HasNoStrategyOption", versionNum: 140019, want: ""},
		{name: "PostgreSQL15UsesFileCopy", versionNum: 150000, want: " STRATEGY FILE_COPY"},
		{name: "PostgreSQL17UsesFileCopy", versionNum: 170006, want: " STRATEGY FILE_COPY"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, copyStrategyClauseForVersion(tc.versionNum))
		})
	}
}
