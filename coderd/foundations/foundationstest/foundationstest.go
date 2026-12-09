// Package foundationstest has helpers for tests of code that locks the row
// of a foundation.
package foundationstest

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
)

// RequireWaitsForLock waits until a connection to the database behind sqlDB
// waits for the row lock of a foundation, and fails the test when none does
// in time. Call it after a first request holds the lock and a second was
// sent, to show that the second waits and does not go ahead.
func RequireWaitsForLock(ctx context.Context, t testing.TB, sqlDB *sql.DB) {
	t.Helper()
	RequireWaitsForRowLock(ctx, t, sqlDB, "foundations")
}

// RequireWaitsForRowLock is RequireWaitsForLock for a row of the given
// table.
func RequireWaitsForRowLock(ctx context.Context, t testing.TB, sqlDB *sql.DB, table string) {
	t.Helper()
	RequireRowLockWaiters(ctx, t, sqlDB, table, 1)
}

// RequireRowLockWaiters waits until n connections to the database behind
// sqlDB wait for the lock of a row of the given table, and fails the test
// when fewer do in time.
//
// The first backend that waits for a row lock holds a tuple lock on the
// table and waits for the transaction ID of the holder. Each later one waits
// for the tuple lock. pg_locks lists the locks of every database of the
// server, and the databases of other tests have tables of the same names, so
// the locks are matched to this database.
func RequireRowLockWaiters(ctx context.Context, t testing.TB, sqlDB *sql.DB, table string, n int) {
	t.Helper()

	const query = `
SELECT
	count(DISTINCT waiting.pid)
FROM
	pg_locks AS waiting
WHERE
	NOT waiting.granted
	AND (
		(
			waiting.locktype = 'tuple'
			AND waiting.database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND waiting.relation = $1 :: regclass
		)
		OR (
			waiting.locktype = 'transactionid'
			AND EXISTS (
				SELECT
					1
				FROM
					pg_locks AS at_row
				WHERE
					at_row.pid = waiting.pid
					AND at_row.locktype = 'tuple'
					AND at_row.database = (SELECT oid FROM pg_database WHERE datname = current_database())
					AND at_row.relation = $1 :: regclass
			)
		)
	)`
	require.Eventually(t, func() bool {
		var waiters int
		if err := sqlDB.QueryRowContext(ctx, query, table).Scan(&waiters); err != nil {
			return false
		}
		return waiters >= n
	}, testutil.WaitShort, testutil.IntervalFast, "fewer than %d requests wait for the lock of a row of %s", n, table)
}
