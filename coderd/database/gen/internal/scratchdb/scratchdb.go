// Package scratchdb starts a throwaway Postgres for the code generators in
// coderd/database/gen.
package scratchdb

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/gofrs/flock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database/dbtestutil"
)

type mockTB struct {
	cleanup []func()
}

func (*mockTB) Name() string {
	return "mockTB"
}

func (t *mockTB) Cleanup(f func()) {
	t.cleanup = append(t.cleanup, f)
}

func (*mockTB) Helper() {
	// noop
}

func (*mockTB) Logf(format string, args ...any) {
	_, _ = fmt.Printf(format, args...)
}

func (*mockTB) TempDir() string {
	panic("not implemented")
}

// Open starts Postgres in a container, or embedded Postgres when no container
// is available, and returns the URL of its postgres database. In the
// container, that database already has the migrations applied. stop shuts
// Postgres down.
func Open() (connection string, stop func(), err error) {
	t := &mockTB{}

	// Ensure cleanups run on both normal exit and SIGINT/SIGTERM.
	// Go's default signal handlers call os.Exit, which skips deferred
	// funcs and would leave an embedded-postgres daemon orphaned.
	var once sync.Once
	stop = func() {
		once.Do(func() {
			for _, f := range t.cleanup {
				f()
			}
		})
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		stop()
		os.Exit(130) //nolint:revive // The generator stops on a signal, after Postgres does.
	}()

	connection, cleanup, err := dbtestutil.OpenContainerized(t, dbtestutil.DBContainerOptions{})
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "containerized postgres unavailable (%s); falling back to embedded postgres\n", err)
		connection, cleanup, err = openEmbeddedPostgres()
		if err != nil {
			stop()
			return "", nil, err
		}
	}
	t.Cleanup(cleanup)
	return connection, stop, nil
}

func openEmbeddedPostgres() (string, func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, xerrors.Errorf("find ephemeral port: %w", err)
	}
	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		return "", nil, xerrors.New("listener returned non-TCP addr")
	}
	port := tcpAddr.Port
	_ = listener.Close()

	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		cacheRoot = os.TempDir()
	}
	cacheDir := filepath.Join(cacheRoot, "coder", "dbdump-postgres")

	runtimeDir, err := os.MkdirTemp("", "coder-dbdump-postgres-")
	if err != nil {
		return "", nil, xerrors.Errorf("create runtime dir: %w", err)
	}

	const password = "postgres"
	ep := embeddedpostgres.NewDatabase(
		embeddedpostgres.DefaultConfig().
			Version(embeddedpostgres.V13).
			// repo1.maven.org is flaky; matches cli/server.go and scripts/embedded-pg/main.go.
			BinaryRepositoryURL("https://repo.maven.apache.org/maven2").
			BinariesPath(filepath.Join(cacheDir, "bin")).
			CachePath(filepath.Join(cacheDir, "cache")).
			DataPath(filepath.Join(runtimeDir, "data")).
			RuntimePath(filepath.Join(runtimeDir, "runtime")).
			Port(uint32(port)). //nolint:gosec // port from listener, fits uint32.
			Username("postgres").
			Password(password).
			Database("postgres").
			// Postgres canonicalizes timestamptz DEFAULT expressions at
			// parse time using the server timezone GUC, then stores the
			// canonical form in pg_attrdef. Without UTC, the host's TZ
			// leaks into dump.sql as values like '0001-12-31 23:06:32+00 BC'.
			StartParameters(map[string]string{"timezone": "UTC"}).
			Logger(nil),
	)

	// The generators run in parallel under make -j and share the binaries
	// cache, so only one of them downloads and extracts the binaries.
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		_ = os.RemoveAll(runtimeDir)
		return "", nil, xerrors.Errorf("create cache dir: %w", err)
	}
	lock := flock.New(filepath.Join(cacheDir, ".lock"))
	if err := lock.Lock(); err != nil {
		_ = os.RemoveAll(runtimeDir)
		return "", nil, xerrors.Errorf("lock cache dir: %w", err)
	}
	_, _ = fmt.Fprintln(os.Stderr, "starting embedded postgres (first run may download binaries)...")
	err = ep.Start()
	if unlockErr := lock.Unlock(); unlockErr != nil {
		_, _ = fmt.Fprintf(os.Stderr, "failed to unlock %s: %s\n", lock.Path(), unlockErr)
	}
	if err != nil {
		_ = os.RemoveAll(runtimeDir)
		return "", nil, xerrors.Errorf("start embedded postgres: %w", err)
	}

	dsn := dbtestutil.ConnectionParams{
		Username: "postgres",
		Password: password,
		Host:     "127.0.0.1",
		Port:     strconv.Itoa(port),
		DBName:   "postgres",
	}.DSN()

	cleanup := func() {
		if stopErr := ep.Stop(); stopErr != nil {
			_, _ = fmt.Fprintf(os.Stderr, "failed to stop embedded postgres: %s\n", stopErr)
		}
		_ = os.RemoveAll(runtimeDir)
	}
	return dsn, cleanup, nil
}
