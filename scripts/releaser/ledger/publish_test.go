package ledger_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/scripts/releaser/ledger"
)

// backfill is the order in which the current releases are added when the
// ledgers are created. A release is only added to mainline while its line is
// the newest, so 2.39.5 comes before 2.40.0 and its stable mark after it.
func backfill() []ledger.Addition {
	return []ledger.Addition{
		{Version: "2.39.5", SHA256: hashes(1)},
		{Version: "2.38.11", Stable: true, SHA256: hashes(2)},
		{Version: "2.40.0", SHA256: hashes(3)},
		{Version: "2.39.5", Stable: true, SHA256: hashes(1)},
		{Version: "2.34.21", SHA256: hashes(4)},
	}
}

func publish(t *testing.T, store ledger.Store, additions []ledger.Addition, mutate func(*ledger.PublishOptions)) (string, error) {
	t.Helper()

	var out bytes.Buffer
	o := ledger.PublishOptions{
		Store:     store,
		Additions: additions,
		ESRLines:  []string{"2.34", "2.40"},
		Now:       baseTime,
		Out:       &out,
	}
	if mutate != nil {
		mutate(&o)
	}
	err := ledger.Publish(context.Background(), o)
	return out.String(), err
}

func readDir(t *testing.T, dir string) map[string]string {
	t.Helper()

	out := map[string]string{}
	for _, ch := range ledger.Channels {
		data, err := os.ReadFile(filepath.Join(dir, ledger.FileName(ch)))
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		out[ledger.FileName(ch)] = string(data)
	}
	return out
}

func parseDir(t *testing.T, dir string) ledger.Ledgers {
	t.Helper()

	l := ledger.Ledgers{}
	for _, ch := range ledger.Channels {
		data, err := os.ReadFile(filepath.Join(dir, ledger.FileName(ch)))
		require.NoError(t, err)
		f, err := ledger.Parse(ch, data)
		require.NoError(t, err)
		l[ch] = f
	}
	return l
}

func newDirStore(t *testing.T) (ledger.Store, string) {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "channels", "v1")
	store, err := ledger.NewStore(dir)
	require.NoError(t, err)
	return store, dir
}

func TestParseAddition(t *testing.T) {
	t.Parallel()

	tests := []struct {
		spec    string
		want    ledger.Addition
		wantErr string
	}{
		{spec: "2.40.0", want: ledger.Addition{Version: "2.40.0"}},
		{spec: "v2.39.5:stable", want: ledger.Addition{Version: "2.39.5", Stable: true}},
		{spec: "2.39.5:mainline", wantErr: "the only mark is :stable"},
		{spec: "2.40.0-rc.0", wantErr: "invalid version"},
		{spec: "", wantErr: "invalid version"},
	}
	for _, tt := range tests {
		t.Run(tt.spec, func(t *testing.T) {
			t.Parallel()

			got, err := ledger.ParseAddition(tt.spec)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestPublish_Create(t *testing.T) {
	t.Parallel()

	store, dir := newDirStore(t)
	_, err := publish(t, store, backfill(), func(o *ledger.PublishOptions) { o.Create = true })
	require.NoError(t, err)

	got := parseDir(t, dir)
	require.Equal(t, map[ledger.Channel]view{
		ledger.Mainline: {Latest: "2.40.0", Lines: []string{"2.40"}},
		ledger.Stable:   {Latest: "2.39.5", Lines: []string{"2.39", "2.38"}},
		ledger.ESR:      {Latest: "2.40.0", Lines: []string{"2.40", "2.34"}},
	}, views(got))

	// The next release updates the files. Repeating it changes nothing.
	next := []ledger.Addition{{Version: "2.41.0", SHA256: hashes(5)}}
	out, err := publish(t, store, next, nil)
	require.NoError(t, err)
	require.Contains(t, out, "mainline: updated, latest 2.41.0")
	require.Contains(t, out, "stable: unchanged")
	require.Contains(t, out, "esr: unchanged")
	updated := readDir(t, dir)
	require.Equal(t, view{Latest: "2.41.0", Lines: []string{"2.41"}}, views(parseDir(t, dir))[ledger.Mainline])

	out, err = publish(t, store, next, nil)
	require.NoError(t, err)
	require.NotContains(t, out, "updated")
	require.Equal(t, updated, readDir(t, dir))
}

func TestPublish_MissingLedgers(t *testing.T) {
	t.Parallel()

	// A release must not create ledgers by itself. They would show that
	// release as the latest of its channel.
	store, dir := newDirStore(t)
	_, err := publish(t, store, backfill()[:1], nil)
	require.ErrorContains(t, err, "mainline.json does not exist, the ledgers must be created first")
	require.NoDirExists(t, dir)
}

func TestPublish_DryRun(t *testing.T) {
	t.Parallel()

	store, dir := newDirStore(t)
	out, err := publish(t, store, backfill(), func(o *ledger.PublishOptions) {
		o.Create = true
		o.DryRun = true
	})
	require.NoError(t, err)
	require.Contains(t, out, "mainline: would change, latest 2.40.0")
	require.NoDirExists(t, dir)
}

func TestPublish_FailedReleaseWritesNothing(t *testing.T) {
	t.Parallel()

	store, dir := newDirStore(t)
	_, err := publish(t, store, backfill(), func(o *ledger.PublishOptions) { o.Create = true })
	require.NoError(t, err)
	before := readDir(t, dir)

	// 2.41.0 is valid, but 2.41.1 is marked stable on the newest line. The
	// valid release must not be written either.
	_, err = publish(t, store, []ledger.Addition{
		{Version: "2.41.0", SHA256: hashes(5)},
		{Version: "2.41.1", Stable: true, SHA256: hashes(6)},
	}, nil)
	require.ErrorContains(t, err, "not a stable line")
	require.Equal(t, before, readDir(t, dir))
}

// racyStore runs a function after a file was read, to modify it like a second
// release would.
type racyStore struct {
	ledger.Store
	afterRead map[string]func()
}

func (s racyStore) Read(ctx context.Context, name string) ([]byte, string, error) {
	data, token, err := s.Store.Read(ctx, name)
	if f := s.afterRead[name]; f != nil {
		f()
	}
	return data, token, err
}

func TestPublish_ConcurrentWriter(t *testing.T) {
	t.Parallel()

	store, dir := newDirStore(t)
	_, err := publish(t, store, backfill(), func(o *ledger.PublishOptions) { o.Create = true })
	require.NoError(t, err)

	// 2.40.1 goes to mainline and esr. Another writer changes mainline.json
	// after it was read.
	path := filepath.Join(dir, ledger.FileName(ledger.Mainline))
	other, err := os.ReadFile(path)
	require.NoError(t, err)
	other = append(other, '\n')
	racy := racyStore{Store: store, afterRead: map[string]func(){
		ledger.FileName(ledger.Mainline): func() { require.NoError(t, os.WriteFile(path, other, 0o600)) },
	}}
	next := []ledger.Addition{{Version: "2.40.1", SHA256: hashes(5)}}

	_, err = publish(t, racy, next, nil)
	require.ErrorIs(t, err, ledger.ErrConflict)

	// The other writer's file is not overwritten. The files without a
	// conflict are written.
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, other, data)
	require.Equal(t, "2.40.1", parseDir(t, dir)[ledger.ESR].Latest)

	// Repeating the update completes it.
	_, err = publish(t, store, next, nil)
	require.NoError(t, err)
	require.Equal(t, "2.40.1", parseDir(t, dir)[ledger.Mainline].Latest)
}
