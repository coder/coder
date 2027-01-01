package dbtestutil

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/cryptorand"
	"github.com/coder/coder/v2/testutil"
)

const CoderTestingDBName = "coder_testing"

//go:embed coder_testing.sql
var coderTestingSQLInit string

type Broker struct {
	sync.Mutex
	uuid           uuid.UUID
	coderTestingDB *sql.DB
	refCount       int
	// cleaner is the stdin of the cleaner process. Besides holding it open
	// until the process exits, the broker sends it the requests described in
	// cleaner.go.
	cleaner io.WriteCloser
	// cleanerAcks receives a byte from the cleaner for every drop it handled.
	cleanerAcks io.Reader
	// dropMu guards pendingDrops, the drop requests not yet acknowledged.
	dropMu       sync.Mutex
	pendingDrops int
	// maxPendingDrops bounds pendingDrops, so that the databases tests no
	// longer use cannot pile up when PostgreSQL drops them slower than tests
	// create them, and few are left to drop if the process is killed.
	maxPendingDrops int
	// poolSize is the most databases the cleaner keeps cloned ahead of
	// demand.
	poolSize int
}

func (b *Broker) Create(t TBSubset, opts ...OpenOption) (ConnectionParams, error) {
	if err := b.init(t); err != nil {
		return ConnectionParams{}, err
	}
	openOptions := OpenOptions{}
	for _, opt := range opts {
		opt(&openOptions)
	}

	packageName := getTestPackageName(t)
	testName := t.Name()

	pooled := usesDefaultTemplate(openOptions)
	if pooled {
		dbName, ok := b.claimPooledDatabase(t, packageName, testName)
		if ok {
			return b.prepareDatabase(t, openOptions, dbName, cleanerReqTake)
		}
	}

	dbName, err := newTestDatabaseName()
	if err != nil {
		return ConnectionParams{}, err
	}

	_, err = b.coderTestingDB.Exec(
		"INSERT INTO test_databases (name, process_uuid, test_package, test_name) VALUES ($1, $2, $3, $4)",
		dbName, b.uuid, packageName, testName)
	if err != nil {
		return ConnectionParams{}, xerrors.Errorf("insert test_database row: %w", err)
	}

	// if empty createDatabaseFromTemplate will create a new template db
	templateDBName := os.Getenv("DB_FROM")
	if openOptions.DBFrom != nil {
		templateDBName = *openOptions.DBFrom
	}
	if err = createDatabaseFromTemplate(t, defaultConnectionParams, b.coderTestingDB, dbName, templateDBName); err != nil {
		return ConnectionParams{}, xerrors.Errorf("create database: %w", err)
	}

	poolReq := ""
	if pooled {
		poolReq = cleanerReqMiss
	}
	return b.prepareDatabase(t, openOptions, dbName, poolReq)
}

// prepareDatabase finishes setting up a database the test now owns. If
// poolReq is set, the cleaner is told whether the database came from the pool
// so that it can top the pool up.
func (b *Broker) prepareDatabase(t TBSubset, openOptions OpenOptions, dbName string, poolReq string) (ConnectionParams, error) {
	testDBParams := ConnectionParams{
		Username: defaultConnectionParams.Username,
		Password: defaultConnectionParams.Password,
		Host:     defaultConnectionParams.Host,
		Port:     defaultConnectionParams.Port,
		DBName:   dbName,
	}

	// Optionally log the DSN to help connect to the test database.
	if openOptions.LogDSN {
		_, _ = fmt.Fprintf(os.Stderr, "Connect to the database for %s using: psql '%s'\n", t.Name(), testDBParams.DSN())
	}
	testutil.Cleanup(t, b.clean(t, dbName))
	if openOptions.timezone != "" {
		if err := applyDBSettings(b.coderTestingDB, dbName, openOptions.timezone); err != nil {
			return ConnectionParams{}, xerrors.Errorf("apply database settings: %w", err)
		}
	}
	if poolReq != "" && b.poolSize > 0 {
		templateDBName := defaultTemplateName()
		if err := b.sendCleaner(poolReq, templateDBName); err != nil {
			// A failed request only leaves the pool short.
			t.Logf("failed to ask the cleaner to top up the test database pool: %s", err.Error())
		}
	}
	return testDBParams, nil
}

// usesDefaultTemplate reports whether the database is a copy of the fully
// migrated template, which is the only one the cleaner clones ahead of demand.
func usesDefaultTemplate(openOptions OpenOptions) bool {
	return openOptions.DBFrom == nil && os.Getenv("DB_FROM") == ""
}

// defaultTemplateName is the name of the template database with all
// migrations applied.
func defaultTemplateName() string {
	return fmt.Sprintf("tpl_%s", migrations.GetMigrationsHash()[:32])
}

// newTestDatabaseName returns a unique name for a test database.
func newTestDatabaseName() (string, error) {
	// Use a time-based prefix to make it easier to find the database
	// when debugging.
	now := time.Now().Format("test_2006_01_02_15_04_05")
	dbSuffix, err := cryptorand.StringCharset(cryptorand.Lower, 10)
	if err != nil {
		return "", xerrors.Errorf("generate db suffix: %w", err)
	}
	return now + "_" + dbSuffix, nil
}

// claimPooledDatabase takes a database the cleaner cloned from the default
// template ahead of demand, if one is ready. A failed claim is logged and
// treated as an empty pool.
func (b *Broker) claimPooledDatabase(t TBSubset, packageName, testName string) (string, bool) {
	if b.cleaner == nil || b.poolSize == 0 {
		return "", false
	}
	var dbName string
	err := b.coderTestingDB.QueryRow(`
		UPDATE test_databases SET pool_template = NULL, test_package = $3, test_name = $4
		WHERE name = (
			SELECT name FROM test_databases
			WHERE process_uuid = $1 AND pool_template = $2 AND dropped_at IS NULL
			LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		RETURNING name`,
		b.uuid, defaultTemplateName(), packageName, testName).Scan(&dbName)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			t.Logf("failed to claim a pre-cloned test database: %s", err.Error())
		}
		return "", false
	}
	return dbName, true
}

// testParallelism is the -test.parallel value, the most tests that can be
// using a database at once, capped to bound the disk the cleaner's pool uses
// and the copies it wastes at exit.
func testParallelism() int {
	n := runtime.GOMAXPROCS(0)
	if f := flag.Lookup("test.parallel"); f != nil {
		if p, err := strconv.Atoi(f.Value.String()); err == nil {
			n = p
		}
	}
	return min(max(n, 1), 16)
}

// poolMax is the most databases the cleaner keeps cloned ahead of demand. It
// defaults to the test parallelism. CODER_TEST_DB_POOL_MAX overrides it, and
// 0 disables the pool.
func poolMax(parallel int) int {
	if v, ok := os.LookupEnv(envPoolMax); ok {
		n, err := strconv.Atoi(v)
		if err == nil && n >= 0 {
			return n
		}
	}
	return parallel
}

// sendCleaner sends a request line to the cleaner process.
func (b *Broker) sendCleaner(req, arg string) error {
	if b.cleaner == nil {
		return xerrors.New("cleaner not running")
	}
	// Writes to the pipe are serialized by os.File, and each request is a
	// single write, so concurrent requests do not interleave.
	_, err := io.WriteString(b.cleaner, req+" "+arg+"\n")
	return err
}

// requestDrop asks the cleaner to drop dbName. If maxPendingDrops requests
// are outstanding, it first waits for the cleaner to finish one. It returns
// false if the cleaner is gone.
func (b *Broker) requestDrop(dbName string) bool {
	b.dropMu.Lock()
	defer b.dropMu.Unlock()
	if b.cleaner == nil {
		return false
	}
	for b.pendingDrops >= b.maxPendingDrops {
		// At most pendingDrops acknowledgements are unread, so this never
		// consumes one that a later request is owed.
		buf := make([]byte, b.pendingDrops)
		n, err := b.cleanerAcks.Read(buf)
		b.pendingDrops -= n
		if err != nil {
			return false
		}
	}
	if err := b.sendCleaner(cleanerReqDrop, dbName); err != nil {
		return false
	}
	b.pendingDrops++
	return true
}

func (b *Broker) clean(t TBSubset, dbName string) func() {
	return func() {
		// The cleaner process drops the database in the background, so the
		// test does not wait for it. It also tracks the database in
		// test_databases and drops it on exit if the request is lost.
		if b.requestDrop(dbName) {
			return
		}
		// Close can return before PostgreSQL finishes disconnecting. If DROP
		// sees a backend still exiting, CountOtherDBBackends waits 100ms
		// before checking again. Give it a few round trips to exit, but
		// always let DROP report any remaining connections.
		for range 5 {
			var backends int
			err := b.coderTestingDB.QueryRow("SELECT pg_stat_get_db_numbackends(oid) FROM pg_database WHERE datname = $1", dbName).Scan(&backends)
			if err != nil {
				t.Logf("failed to check connections to database %q: %v", dbName, err)
				break
			}
			if backends == 0 {
				break
			}
		}
		_, err := b.coderTestingDB.Exec("DROP DATABASE " + dbName + ";")
		if err != nil {
			t.Logf("failed to clean up database %q: %s\n", dbName, err.Error())
			return
		}
		_, err = b.coderTestingDB.Exec("UPDATE test_databases SET dropped_at = CURRENT_TIMESTAMP WHERE name = $1", dbName)
		if err != nil {
			t.Logf("failed to mark test database '%s' dropped: %s\n", dbName, err.Error())
		}
	}
}

func (b *Broker) init(t TBSubset) error {
	b.Lock()
	defer b.Unlock()
	if b.coderTestingDB != nil {
		// already initialized
		b.refCount++
		testutil.Cleanup(t, b.decRef)
		return nil
	}

	connectionParamsInitOnce.Do(func() {
		errDefaultConnectionParamsInit = initDefaultConnection(t)
	})
	if errDefaultConnectionParamsInit != nil {
		return xerrors.Errorf("init default connection params: %w", errDefaultConnectionParamsInit)
	}
	coderTestingParams := defaultConnectionParams
	coderTestingParams.DBName = CoderTestingDBName
	coderTestingDB, err := sql.Open("postgres", coderTestingParams.DSN())
	if err != nil {
		return xerrors.Errorf("open postgres connection: %w", err)
	}

	// coderTestingSQLInit is idempotent, so we can run it every time.
	_, err = coderTestingDB.Exec(coderTestingSQLInit)
	var pqErr *pq.Error
	if xerrors.As(err, &pqErr) && pqErr.Code == "3D000" {
		// database does not exist.
		if closeErr := coderTestingDB.Close(); closeErr != nil {
			return xerrors.Errorf("close postgres connection: %w", closeErr)
		}
		err = createCoderTestingDB(t)
		if err != nil {
			return xerrors.Errorf("create coder testing db: %w", err)
		}
		coderTestingDB, err = sql.Open("postgres", coderTestingParams.DSN())
		if err != nil {
			return xerrors.Errorf("open postgres connection: %w", err)
		}
	} else if err != nil {
		_ = coderTestingDB.Close()
		return xerrors.Errorf("ping '%s' database: %w", CoderTestingDBName, err)
	}
	b.coderTestingDB = coderTestingDB
	b.refCount++
	testutil.Cleanup(t, b.decRef)

	if b.uuid == uuid.Nil {
		b.uuid = uuid.New()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		parallel := testParallelism()
		b.cleaner, b.cleanerAcks, err = startCleaner(ctx, t, b.uuid, coderTestingParams.DSN(), parallel)
		b.poolSize = poolMax(parallel)
		b.maxPendingDrops = 8 * parallel
		if err != nil {
			return xerrors.Errorf("start test db cleaner: %w", err)
		}
	}
	return nil
}

func createCoderTestingDB(t TBSubset) error {
	db, err := sql.Open("postgres", defaultConnectionParams.DSN())
	if err != nil {
		return xerrors.Errorf("open postgres connection: %w", err)
	}
	defer func() {
		_ = db.Close()
	}()
	err = createAndInitDatabase(t, defaultConnectionParams, db, CoderTestingDBName, func(testDB *sql.DB) error {
		_, err := testDB.Exec(coderTestingSQLInit)
		return err
	})
	if err != nil {
		return xerrors.Errorf("create coder testing db: %w", err)
	}
	return nil
}

func (b *Broker) decRef() {
	b.Lock()
	defer b.Unlock()
	b.refCount--
	if b.refCount == 0 {
		// ensures we don't leave go routines around for GoLeak to find.
		_ = b.coderTestingDB.Close()
		b.coderTestingDB = nil
	}
}

// getTestPackageName returns the package name of the test that called it.
func getTestPackageName(t TBSubset) string {
	packageName := "unknown"
	// Ask runtime.Callers for up to 100 program counters, including runtime.Callers itself.
	pc := make([]uintptr, 100)
	n := runtime.Callers(0, pc)
	if n == 0 {
		// No PCs available. This can happen if the first argument to
		// runtime.Callers is large.
		//
		// Return now to avoid processing the zero Frame that would
		// otherwise be returned by frames.Next below.
		t.Logf("could not determine test package name: no PCs available")
		return packageName
	}

	pc = pc[:n] // pass only valid pcs to runtime.CallersFrames
	frames := runtime.CallersFrames(pc)

	// Loop to get frames.
	// A fixed number of PCs can expand to an indefinite number of Frames.
	for {
		frame, more := frames.Next()

		if strings.HasPrefix(frame.Function, "github.com/coder/coder/v2/") {
			packageName = strings.SplitN(strings.TrimPrefix(frame.Function, "github.com/coder/coder/v2/"), ".", 2)[0]
		}
		if strings.HasPrefix(frame.Function, "testing") {
			break
		}

		// Check whether there are more frames to process after this one.
		if !more {
			break
		}
	}
	return packageName
}
