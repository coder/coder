package dbtestutil_test

import (
	"database/sql"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/testutil"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.GoleakOptions...)
}

func TestOpen(t *testing.T) {
	t.Parallel()

	// Register first so we check the drop the broker requests when the test
	// ends, before the cleaner's sweep at exit can mask a missed drop.
	var connect string
	t.Cleanup(func() {
		if connect == "" {
			return
		}
		u, err := url.Parse(connect)
		require.NoError(t, err)
		name := strings.TrimPrefix(u.Path, "/")
		u.Path = "/" + dbtestutil.CoderTestingDBName
		admin, err := sql.Open("postgres", u.String())
		require.NoError(t, err)
		defer func() {
			require.NoError(t, admin.Close())
		}()
		// The cleaner process drops the database in the background.
		require.Eventually(t, func() bool {
			var dropped, recorded bool
			err := admin.QueryRow(`SELECT NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1),
				dropped_at IS NOT NULL FROM test_databases WHERE name = $1`, name).Scan(&dropped, &recorded)
			return assert.NoError(t, err) && dropped && recorded
		}, testutil.WaitShort, testutil.IntervalFast)
	})

	connect, err := dbtestutil.Open(t)
	require.NoError(t, err)

	db, err := sql.Open("postgres", connect)
	require.NoError(t, err)
	err = db.Ping()
	require.NoError(t, err)
	err = db.Close()
	require.NoError(t, err)
}

// TestOpen_Pool checks that once tests keep asking for databases, Open
// returns copies of the migrated template that the cleaner made ahead of time.
func TestOpen_Pool(t *testing.T) {
	t.Parallel()
	if n, err := strconv.Atoi(os.Getenv("CODER_TEST_DB_POOL_MAX")); err == nil && n == 0 {
		t.Skip("the pool is disabled")
	}
	if os.Getenv("DB_FROM") != "" {
		t.Skip("only copies of the default template are pooled")
	}

	connect, err := dbtestutil.Open(t)
	require.NoError(t, err)
	u, err := url.Parse(connect)
	require.NoError(t, err)
	u.Path = "/" + dbtestutil.CoderTestingDBName
	admin, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, admin.Close())
	})

	// A database the test creates itself is recorded during Open, and a
	// pooled one before it. Each attempt makes the cleaner grow the pool.
	require.Eventually(t, func() bool {
		var start time.Time
		if !assert.NoError(t, admin.QueryRow("SELECT clock_timestamp()").Scan(&start)) {
			return false
		}
		connect, err := dbtestutil.Open(t)
		if !assert.NoError(t, err) {
			return false
		}
		db, err := sql.Open("postgres", connect)
		if !assert.NoError(t, err) {
			return false
		}
		// Every copy has the migrated schema.
		var name string
		var version int
		err = db.QueryRow("SELECT current_database(), (SELECT version FROM schema_migrations)").Scan(&name, &version)
		assert.NoError(t, db.Close())
		if !assert.NoError(t, err) || !assert.NotZero(t, version) {
			return false
		}

		var createdAt time.Time
		var testName string
		err = admin.QueryRow("SELECT created_at, test_name FROM test_databases WHERE name = $1", name).Scan(&createdAt, &testName)
		if !assert.NoError(t, err) || !assert.Equal(t, t.Name(), testName) {
			return false
		}
		return createdAt.Before(start)
	}, testutil.WaitShort, testutil.IntervalMedium)
}

func TestOpen_InvalidDBFrom(t *testing.T) {
	t.Parallel()

	_, err := dbtestutil.Open(t, dbtestutil.WithDBFrom("__invalid__"))
	require.Error(t, err)
	require.ErrorContains(t, err, "template database")
	require.ErrorContains(t, err, "does not exist")
}

func TestOpen_ValidDBFrom(t *testing.T) {
	t.Parallel()

	// first check if we can create a new template db
	dsn, err := dbtestutil.Open(t, dbtestutil.WithDBFrom(""))
	require.NoError(t, err)

	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.Close())
	})

	err = db.Ping()
	require.NoError(t, err)

	templateDBName := "tpl_" + migrations.GetMigrationsHash()[:32]
	tplDBExistsRes, err := db.Query("SELECT 1 FROM pg_database WHERE datname = $1", templateDBName)
	if err != nil {
		require.NoError(t, err)
	}
	require.True(t, tplDBExistsRes.Next())
	require.NoError(t, tplDBExistsRes.Close())

	// now populate the db with some data and use it as a new template db
	// to verify that dbtestutil.Open respects WithDBFrom
	_, err = db.Exec("CREATE TABLE my_wonderful_table (id serial PRIMARY KEY, name text)")
	require.NoError(t, err)
	_, err = db.Exec("INSERT INTO my_wonderful_table (name) VALUES ('test')")
	require.NoError(t, err)

	rows, err := db.Query("SELECT current_database()")
	require.NoError(t, err)
	require.True(t, rows.Next())
	var freshTemplateDBName string
	require.NoError(t, rows.Scan(&freshTemplateDBName))
	require.NoError(t, rows.Close())
	require.NoError(t, db.Close())

	for i := 0; i < 10; i++ {
		db, err := sql.Open("postgres", dsn)
		require.NoError(t, err)
		require.NoError(t, db.Ping())
		require.NoError(t, db.Close())
	}

	// now create a new db from the template db
	newDsn, err := dbtestutil.Open(t, dbtestutil.WithDBFrom(freshTemplateDBName))
	require.NoError(t, err)

	newDB, err := sql.Open("postgres", newDsn)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, newDB.Close())
	})

	rows, err = newDB.Query("SELECT 1 FROM my_wonderful_table WHERE name = 'test'")
	require.NoError(t, err)
	require.True(t, rows.Next())
	require.NoError(t, rows.Close())
}

func TestOpen_Panic(t *testing.T) {
	t.Skip("unskip this to manually test that we don't leak a database into postgres")
	t.Parallel()

	_, err := dbtestutil.Open(t)
	require.NoError(t, err)
	panic("now check SELECT datname FROM pg_database;")
}

func TestOpen_Timeout(t *testing.T) {
	t.Skip("unskip this and set a short timeout to manually test that we don't leak a database into postgres")
	t.Parallel()

	_, err := dbtestutil.Open(t)
	require.NoError(t, err)
	time.Sleep(11 * time.Minute)
}
