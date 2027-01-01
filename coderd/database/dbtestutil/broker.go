package dbtestutil

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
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
	// we keep a reference to the stdin of the cleaner so that Go doesn't garbage collect it.
	cleanerFD any
}

func (b *Broker) Create(t TBSubset, opts ...OpenOption) (ConnectionParams, error) {
	if err := b.init(t); err != nil {
		return ConnectionParams{}, err
	}
	openOptions := OpenOptions{}
	for _, opt := range opts {
		opt(&openOptions)
	}

	var (
		username = defaultConnectionParams.Username
		password = defaultConnectionParams.Password
		host     = defaultConnectionParams.Host
		port     = defaultConnectionParams.Port
	)
	packageName := getTestPackageName(t)
	testName := t.Name()

	// Use a time-based prefix to make it easier to find the database
	// when debugging.
	now := time.Now().Format("test_2006_01_02_15_04_05")
	dbSuffix, err := cryptorand.StringCharset(cryptorand.Lower, 10)
	if err != nil {
		return ConnectionParams{}, xerrors.Errorf("generate db suffix: %w", err)
	}
	dbName := now + "_" + dbSuffix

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
	if templateDBName == "" && openOptions.templateSeed != nil {
		err = b.createDatabaseFromSeededTemplate(t, dbName, *openOptions.templateSeed)
	} else {
		err = createDatabaseFromTemplate(t, defaultConnectionParams, b.coderTestingDB, dbName, templateDBName)
	}
	if err != nil {
		return ConnectionParams{}, xerrors.Errorf("create database: %w", err)
	}

	testDBParams := ConnectionParams{
		Username: username,
		Password: password,
		Host:     host,
		Port:     port,
		DBName:   dbName,
	}

	// Optionally log the DSN to help connect to the test database.
	if openOptions.LogDSN {
		_, _ = fmt.Fprintf(os.Stderr, "Connect to the database for %s using: psql '%s'\n", t.Name(), testDBParams.DSN())
	}
	testutil.Cleanup(t, b.clean(t, dbName))
	if openOptions.timezone != "" {
		if err = applyDBSettings(b.coderTestingDB, dbName, openOptions.timezone); err != nil {
			return ConnectionParams{}, xerrors.Errorf("apply database settings: %w", err)
		}
	}
	return testDBParams, nil
}

// seedTemplateTimeout bounds running the seed of a seeded template.
const seedTemplateTimeout = time.Minute

// createDatabaseFromSeededTemplate creates newDBName as a copy of the
// template that seed describes, building the template first if it does not
// exist yet.
func (b *Broker) createDatabaseFromSeededTemplate(t TBSubset, newDBName string, seed templateSeed) error {
	t.Helper()

	templateDBName := fmt.Sprintf("tpl_%s_%s", migrations.GetMigrationsHash()[:32], seed.name)
	err := copyDatabaseFromTemplate(t, b.coderTestingDB, newDBName, templateDBName)
	if err == nil {
		return nil
	}
	if !strings.Contains(err.Error(), "template database") || !strings.Contains(err.Error(), "does not exist") {
		return xerrors.Errorf("create db with seeded template: %w", err)
	}

	// Tests in this process that start together wait for one build instead
	// of each building a copy.
	seedBuildMu.Lock()
	defer seedBuildMu.Unlock()
	if err := copyDatabaseFromTemplate(t, b.coderTestingDB, newDBName, templateDBName); err == nil {
		return nil
	}
	if err := b.buildSeededTemplate(t, templateDBName, seed); err != nil {
		return xerrors.Errorf("build seeded template %q: %w", templateDBName, err)
	}
	if err := copyDatabaseFromTemplate(t, b.coderTestingDB, newDBName, templateDBName); err != nil {
		return xerrors.Errorf("create db with seeded template after seeding: %w", err)
	}
	return nil
}

// seedBuildMu serializes building seeded templates within this process.
var seedBuildMu sync.Mutex

// buildSeededTemplate copies the migrated template, runs the seed on the
// copy and renames it to templateDBName. Processes that build the same
// template at once do not wait for each other: the first rename wins and
// the others drop their copy.
func (b *Broker) buildSeededTemplate(t TBSubset, templateDBName string, seed templateSeed) error {
	suffix, err := cryptorand.StringCharset(cryptorand.Lower, 10)
	if err != nil {
		return xerrors.Errorf("generate db suffix: %w", err)
	}
	buildDBName := "tmp_seed_" + suffix
	// The cleaner drops the copy if this process exits before renaming it.
	_, err = b.coderTestingDB.Exec(
		"INSERT INTO test_databases (name, process_uuid, test_package, test_name) VALUES ($1, $2, $3, $4)",
		buildDBName, b.uuid, "dbtestutil", "seed "+seed.name)
	if err != nil {
		return xerrors.Errorf("insert test_database row: %w", err)
	}
	defer func() {
		// After a successful rename, buildDBName no longer exists.
		if _, err := b.coderTestingDB.Exec("DROP DATABASE IF EXISTS " + buildDBName); err != nil {
			t.Logf("failed to drop seeded template build database %q: %s", buildDBName, err.Error())
			return
		}
		if _, err := b.coderTestingDB.Exec("UPDATE test_databases SET dropped_at = CURRENT_TIMESTAMP WHERE name = $1", buildDBName); err != nil {
			t.Logf("failed to mark database %q dropped: %s", buildDBName, err.Error())
		}
	}()
	if err := createDatabaseFromTemplate(t, defaultConnectionParams, b.coderTestingDB, buildDBName, ""); err != nil {
		return xerrors.Errorf("copy migrated template: %w", err)
	}

	buildParams := defaultConnectionParams
	buildParams.DBName = buildDBName
	buildDB, err := sql.Open("postgres", buildParams.DSN())
	if err != nil {
		return xerrors.Errorf("connect to seeded template db: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), seedTemplateTimeout)
	defer cancel()
	err = seed.seed(ctx, database.New(buildDB))
	if closeErr := buildDB.Close(); err == nil && closeErr != nil {
		err = xerrors.Errorf("close seeded template db: %w", closeErr)
	}
	if err != nil {
		return xerrors.Errorf("seed: %w", err)
	}

	// The backend of the closed connection can still be exiting, which
	// makes the rename fail with object_in_use.
	for {
		_, err = b.coderTestingDB.Exec("ALTER DATABASE " + buildDBName + " RENAME TO " + templateDBName)
		var pqErr *pq.Error
		if err == nil || !xerrors.As(err, &pqErr) {
			return err
		}
		switch pqErr.Code {
		case "42P04", "23505":
			// Another process built it first. PostgreSQL reports
			// duplicate_database, or unique_violation on pg_database if
			// both renames ran at once.
			return nil
		case "55006": // object_in_use
			select {
			case <-ctx.Done():
				return xerrors.Errorf("rename seeded template db: %w", err)
			case <-time.After(10 * time.Millisecond):
			}
		default:
			return xerrors.Errorf("rename seeded template db: %w", err)
		}
	}
}

func (b *Broker) clean(t TBSubset, dbName string) func() {
	return func() {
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
		b.cleanerFD, err = startCleaner(ctx, t, b.uuid, coderTestingParams.DSN())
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
