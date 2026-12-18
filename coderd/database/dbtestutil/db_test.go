package dbtestutil_test

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/testutil"
)

func TestPreparedAuthReads(t *testing.T) {
	t.Parallel()

	db, _, pool := dbtestutil.NewDBWithSQLDB(t, dbtestutil.WithLazyPubsub())
	ctx := testutil.Context(t, testutil.WaitLong)
	user := dbgen.User(t, db, database.User{})
	key, _ := dbgen.APIKey(t, db, database.APIKey{UserID: user.ID})

	// PostgreSQL reports statement usage per connection.
	pool.SetMaxIdleConns(0)
	pool.SetMaxIdleConns(1)
	pool.SetMaxOpenConns(1)
	pool.SetConnMaxIdleTime(0)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := db.GetAPIKeyByID(canceled, key.ID)
	require.ErrorIs(t, err, context.Canceled)

	var group errgroup.Group
	for range 8 {
		group.Go(func() error {
			_, err := db.GetAPIKeyByID(ctx, key.ID)
			return err
		})
	}
	require.NoError(t, group.Wait())
	statementName := func() string {
		t.Helper()
		var name string
		err := pool.QueryRowContext(ctx, `SELECT (SELECT name FROM pg_prepared_statements)`).Scan(&name)
		require.NoError(t, err)
		return name
	}
	name := statementName()

	err = db.InTx(func(tx database.Store) error {
		if err := tx.DeleteAPIKeyByID(ctx, key.ID); err != nil {
			return err
		}
		_, err := tx.GetAPIKeyByID(ctx, key.ID)
		require.ErrorIs(t, err, sql.ErrNoRows)
		return nil
	}, nil)
	require.NoError(t, err)
	_, err = db.GetAPIKeyByID(ctx, key.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Equal(t, name, statementName(), "revocation should be visible using the same statement")

	pool.SetMaxIdleConns(0)
	_, err = db.GetAPIKeyByID(ctx, key.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestNewDBTemplateSeed(t *testing.T) {
	t.Parallel()
	if os.Getenv("CODER_PG_CONNECTION_URL") != "" || os.Getenv("DB_FROM") != "" {
		t.Skip("NewDB ignores the seed when the database or its template is given")
	}

	const deploymentID = "seeded-deployment-id"
	seed := func(ctx context.Context, db database.Store) error {
		return db.InsertDeploymentID(ctx, deploymentID)
	}
	ctx := testutil.Context(t, testutil.WaitLong)
	first, _ := dbtestutil.NewDB(t, dbtestutil.WithTemplateSeed("dbtestutil_test", seed))
	second, _ := dbtestutil.NewDB(t, dbtestutil.WithTemplateSeed("dbtestutil_test", seed))
	for _, db := range []database.Store{first, second} {
		got, err := db.GetDeploymentID(ctx)
		require.NoError(t, err)
		require.Equal(t, deploymentID, got)
	}

	// Each test still gets its own copy of the template.
	require.NoError(t, first.UpsertLastUpdateCheck(ctx, "first"))
	_, err := second.GetLastUpdateCheck(ctx)
	require.ErrorIs(t, err, sql.ErrNoRows)
}
