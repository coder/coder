package migrations_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
)

// TestMigration000651FoundationsConcurrentTraffic runs migration 000651 in
// both directions while another connection uses the tables it locks. Each
// case blocks the migration on an open application transaction that has read
// templates, waits until pg_blocking_pids shows the migration waiting on it,
// then lets the application continue on another of those tables.
func TestMigration000651FoundationsConcurrentTraffic(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// from is the version the database is at before the migration runs.
		from uint
		file string
		// next is what the application does after it has read templates.
		next func(ctx context.Context, tx *sql.Tx, orgID uuid.UUID) error
	}{
		{
			// A workspace build reads its template and then queues a job.
			name: "UpReadTemplatesThenQueueJob",
			from: 650,
			file: "000651_foundations.up.sql",
			next: func(ctx context.Context, tx *sql.Tx, orgID uuid.UUID) error {
				_, err := tx.ExecContext(ctx, `
					INSERT INTO provisioner_jobs (id, created_at, updated_at, organization_id, initiator_id, provisioner, storage_method, type, input, file_id)
					VALUES ($1, now(), now(), $2, $3, 'echo', 'file', 'workspace_build', '{}', $4)`,
					uuid.New(), orgID, uuid.New(), uuid.New())
				return err
			},
		},
		{
			name: "DownReadTemplatesThenReadBuilds",
			from: 651,
			file: "000651_foundations.down.sql",
			next: func(ctx context.Context, tx *sql.Tx, _ uuid.UUID) error {
				_, err := tx.ExecContext(ctx, `SELECT count(*) FROM workspace_builds`)
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sqlDB := testSQLDB(t)
			stepTo(t, sqlDB, tc.from)
			migrationSQL, err := os.ReadFile(tc.file)
			require.NoError(t, err)

			ctx := testutil.Context(t, testutil.WaitLong)
			orgID := uuid.New()
			_, err = sqlDB.ExecContext(ctx, `
				INSERT INTO organizations (id, name, display_name, description, created_at, updated_at, default_org_member_roles)
				VALUES ($1, 'org-651', 'org-651', '', now(), now(), '{}')`, orgID)
			require.NoError(t, err)

			conn, appPID := dedicatedConn(ctx, t, sqlDB)
			tx, err := conn.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, `SELECT count(*) FROM templates`)
			require.NoError(t, err)

			pid, migrated := startRolledBackMigration(ctx, t, sqlDB, migrationSQL)
			requireWaitsFor(ctx, t, sqlDB, pid, appPID)

			// A new reader of a table the migration locks does not wait
			// behind the migration while it waits for the application.
			requireReaderGetsThrough(ctx, t, sqlDB)

			requireNoDeadlockVictim(ctx, t, "application", async(func() error {
				if err := tc.next(ctx, tx, orgID); err != nil {
					return err
				}
				return tx.Commit()
			}))
			requireNoDeadlockVictim(ctx, t, "migration", migrated)
		})
	}
}

// TestMigration000651TakesItsLocksFirst runs the lock block of migration
// 000651 and then the rest of the file, in both directions. The rest must
// not take a lock that blocks reads or writes on a relation that existed
// before it, unless the block already holds one at least as strong. The
// relations that the block drops or locks are the ones that its test for
// waiting sessions lists, and the ones that it locks in SHARE ROW EXCLUSIVE
// mode are the ones that the test lists as such.
func TestMigration000651TakesItsLocksFirst(t *testing.T) {
	t.Parallel()

	quoted := regexp.MustCompile(`'([a-z_]+)'`)
	relations := func(ctx context.Context, t *testing.T, tx *sql.Tx) map[string]bool {
		t.Helper()
		rows, err := tx.QueryContext(ctx, `SELECT relname FROM pg_class WHERE relkind IN ('r', 'v') AND relnamespace = 'public'::regnamespace`)
		require.NoError(t, err)
		defer rows.Close()
		existing := map[string]bool{}
		for rows.Next() {
			var name string
			require.NoError(t, rows.Scan(&name))
			existing[name] = true
		}
		require.NoError(t, rows.Err())
		return existing
	}
	// The lock modes that block reads or writes, weakest first.
	strength := map[string]int{
		"ShareLock":             1,
		"ShareRowExclusiveLock": 2,
		"ExclusiveLock":         3,
		"AccessExclusiveLock":   4,
	}
	heldLocks := func(ctx context.Context, t *testing.T, tx *sql.Tx) map[string]int {
		t.Helper()
		rows, err := tx.QueryContext(ctx, `
			SELECT c.relname, l.mode
			FROM pg_locks l
			JOIN pg_class c ON c.oid = l.relation
			WHERE l.pid = pg_backend_pid() AND l.locktype = 'relation' AND l.granted
				AND c.relkind IN ('r', 'v') AND c.relnamespace = 'public'::regnamespace`)
		require.NoError(t, err)
		defer rows.Close()
		held := map[string]int{}
		for rows.Next() {
			var name, mode string
			require.NoError(t, rows.Scan(&name, &mode))
			held[name] = max(held[name], strength[mode])
		}
		require.NoError(t, rows.Err())
		return held
	}

	for _, tc := range []struct {
		name string
		from uint
		file string
	}{
		{name: "Up", from: 650, file: "000651_foundations.up.sql"},
		{name: "Down", from: 651, file: "000651_foundations.down.sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sqlDB := testSQLDB(t)
			stepTo(t, sqlDB, tc.from)
			migrationSQL, err := os.ReadFile(tc.file)
			require.NoError(t, err)
			// The lock block is the first DO block of the file.
			block, rest, found := strings.Cut(string(migrationSQL), "\n$$;\n")
			require.True(t, found, "lock block")
			block += "\n$$;\n"
			// The relations that the block's test for waiting sessions
			// lists: first all of them, then, if the block has such a
			// list, the ones that it locks in a mode that a reader does
			// not conflict with.
			var lists [][]string
			for _, list := range strings.Split(block, "held.relation = ANY(ARRAY[")[1:] {
				list, _, found = strings.Cut(list, "] :: regclass[])")
				require.True(t, found, "end of a relation list of the lock block")
				var names []string
				for _, match := range quoted.FindAllStringSubmatch(list, -1) {
					names = append(names, match[1])
				}
				lists = append(lists, names)
			}
			require.NotEmpty(t, lists, "relation list of the lock block")
			require.LessOrEqual(t, len(lists), 2, "relation lists of the lock block")
			listed := lists[0]
			var listedShareRowExclusive []string
			if len(lists) == 2 {
				listedShareRowExclusive = lists[1]
			}

			ctx := testutil.Context(t, testutil.WaitLong)
			tx, err := sqlDB.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()

			before := relations(ctx, t, tx)
			_, err = tx.ExecContext(ctx, block)
			require.NoError(t, err)
			afterBlock := heldLocks(ctx, t, tx)
			existing := relations(ctx, t, tx)
			var taken, takenShareRowExclusive []string
			for name := range before {
				if !existing[name] || afterBlock[name] > 0 {
					taken = append(taken, name)
				}
				if afterBlock[name] == strength["ShareRowExclusiveLock"] {
					takenShareRowExclusive = append(takenShareRowExclusive, name)
				}
			}
			require.ElementsMatch(t, taken, listed, "the relations the lock block drops or locks, and the relations it lists")
			require.ElementsMatch(t, takenShareRowExclusive, listedShareRowExclusive, "the relations the lock block locks in SHARE ROW EXCLUSIVE mode, and the relations it lists as such")

			_, err = tx.ExecContext(ctx, rest)
			require.NoError(t, err)

			var late []string
			for name, got := range heldLocks(ctx, t, tx) {
				if existing[name] && got > afterBlock[name] {
					late = append(late, fmt.Sprintf("%s (strength %d, block took %d)", name, got, afterBlock[name]))
				}
			}
			require.Empty(t, late, "locks taken after the lock block")
		})
	}
}

// TestMigration000651EarlierLocks runs migration 000651 in a transaction that
// holds a lock from before the file, as it does when it is not the first
// migration of a run. No retry of the lock block releases such a lock.
func TestMigration000651EarlierLocks(t *testing.T) {
	t.Parallel()

	for _, d := range []struct {
		name string
		from uint
		file string
		// Whether a reader of users goes on while the file holds its
		// lock on users.
		readersOfUsersGoOn bool
	}{
		{name: "Up", from: 650, file: "000651_foundations.up.sql", readersOfUsersGoOn: true},
		{name: "Down", from: 651, file: "000651_foundations.down.sql", readersOfUsersGoOn: false},
	} {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			sqlDB := testSQLDB(t)
			stepTo(t, sqlDB, d.from)
			migrationSQL, err := os.ReadFile(d.file)
			require.NoError(t, err)
			// begin opens a transaction on its own connection and returns
			// it with the backend PID. Every case rolls the migration
			// back, so the cases run one after another on the same
			// database.
			begin := func(ctx context.Context, t *testing.T) (*sql.Tx, int) {
				t.Helper()
				conn, pid := dedicatedConn(ctx, t, sqlDB)
				tx, err := conn.BeginTx(ctx, nil)
				require.NoError(t, err)
				t.Cleanup(func() { _ = tx.Rollback() })
				return tx, pid
			}

			// An earlier migration altered templates, and a session that
			// has read provisioner_daemons waits for templates. The two are
			// deadlocked, and PostgreSQL has to end one side, as it does
			// for a plain ALTER.
			t.Run("SessionWaitsForATable", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `LOCK TABLE templates IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)

				appTx, appPID := begin(ctx, t)
				_, err = appTx.ExecContext(ctx, `SELECT count(*) FROM provisioner_daemons`)
				require.NoError(t, err)
				read := async(func() error {
					_, err := appTx.ExecContext(ctx, `SELECT count(*) FROM templates`)
					return err
				})
				requireWaitsFor(ctx, t, sqlDB, appPID, migrationPID)

				migrated := async(func() error {
					_, err := migrationTx.ExecContext(ctx, string(migrationSQL))
					return err
				})

				// Which side PostgreSQL ends depends on which one has
				// waited longer. The other side goes on.
				var victims []string
				for who, done := range map[string]<-chan error{"migration": migrated, "application": read} {
					err := testutil.TryReceive(ctx, t, done)
					if pqErrorCode(err) == deadlockDetected {
						victims = append(victims, who)
						continue
					}
					require.NoError(t, err, who)
				}
				require.Len(t, victims, 1, "deadlock victims")
			})

			// The same deadlock in the other order: the session has
			// waited for longer than PostgreSQL takes to check it, so the
			// migration is the side that is ended. It ends at once, and
			// the session goes on.
			t.Run("SessionHasWaitedLonger", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `LOCK TABLE templates IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)

				appTx, appPID := begin(ctx, t)
				_, err = appTx.ExecContext(ctx, `SELECT count(*) FROM provisioner_daemons`)
				require.NoError(t, err)
				read := async(func() error {
					if _, err := appTx.ExecContext(ctx, `SELECT count(*) FROM templates`); err != nil {
						return err
					}
					return appTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, appPID, migrationPID)
				requirePastDeadlockCheck(ctx, t, sqlDB, appPID)

				requireDeadlockAtOnce(ctx, t, migrationTx, string(migrationSQL))
				require.NoError(t, migrationTx.Rollback())
				requireNoDeadlockVictim(ctx, t, "application", read)
			})

			// An earlier migration locked a table that this one does not
			// need, and a session that holds none of this migration's
			// relations waits for it. That is no reason to give up the
			// short waits either.
			t.Run("WaiterHoldsNoneOfTheRelations", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `LOCK TABLE groups IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)
				waiterTx, waiterPID := begin(ctx, t)
				waiter := async(func() error {
					if _, err := waiterTx.ExecContext(ctx, `SELECT count(*) FROM groups`); err != nil {
						return err
					}
					return waiterTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, waiterPID, migrationPID)

				appTx, appPID := begin(ctx, t)
				_, err = appTx.ExecContext(ctx, `SELECT count(*) FROM templates`)
				require.NoError(t, err)
				migrated := async(func() error {
					_, err := migrationTx.ExecContext(ctx, string(migrationSQL))
					if err != nil {
						return err
					}
					return migrationTx.Rollback()
				})
				requireWaitsFor(ctx, t, sqlDB, migrationPID, appPID)
				requireReaderGetsThrough(ctx, t, sqlDB)

				require.NoError(t, appTx.Commit())
				requireNoDeadlockVictim(ctx, t, "migration", migrated)
				require.NoError(t, testutil.TryReceive(ctx, t, waiter), "waiter")
			})

			// The session that waits for the earlier lock holds none of
			// this migration's relations, and a session that has read
			// provisioner_daemons waits for that session. The second session
			// counts: the three are deadlocked, the migration is the side
			// that is ended, and it ends at once.
			t.Run("SessionWaitsBehindAWaiter", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `LOCK TABLE groups IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)

				firstTx, firstPID := begin(ctx, t)
				_, err = firstTx.ExecContext(ctx, `LOCK TABLE organization_members IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)
				first := async(func() error {
					if _, err := firstTx.ExecContext(ctx, `SELECT count(*) FROM groups`); err != nil {
						return err
					}
					return firstTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, firstPID, migrationPID)

				secondTx, secondPID := begin(ctx, t)
				_, err = secondTx.ExecContext(ctx, `SELECT count(*) FROM provisioner_daemons`)
				require.NoError(t, err)
				second := async(func() error {
					if _, err := secondTx.ExecContext(ctx, `SELECT count(*) FROM organization_members`); err != nil {
						return err
					}
					return secondTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, secondPID, firstPID)
				requirePastDeadlockCheck(ctx, t, sqlDB, firstPID)
				requirePastDeadlockCheck(ctx, t, sqlDB, secondPID)

				requireDeadlockAtOnce(ctx, t, migrationTx, string(migrationSQL))
				require.NoError(t, migrationTx.Rollback())
				requireNoDeadlockVictim(ctx, t, "first session", first)
				requireNoDeadlockVictim(ctx, t, "second session", second)
			})

			// An earlier migration locked users against writes, and a
			// session that has read users waits to write it.
			t.Run("WaiterOnlyReadUsers", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE`)
				require.NoError(t, err)
				waiterTx, waiterPID := begin(ctx, t)
				_, err = waiterTx.ExecContext(ctx, `SELECT count(*) FROM users`)
				require.NoError(t, err)
				waiter := async(func() error {
					if _, err := waiterTx.ExecContext(ctx, `UPDATE users SET updated_at = updated_at WHERE false`); err != nil {
						return err
					}
					return waiterTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, waiterPID, migrationPID)

				if !d.readersOfUsersGoOn {
					// This file locks users against readers, so the two
					// are deadlocked. The session is past its check, so
					// the migration is the side that is ended, at once.
					requirePastDeadlockCheck(ctx, t, sqlDB, waiterPID)
					requireDeadlockAtOnce(ctx, t, migrationTx, string(migrationSQL))
					require.NoError(t, migrationTx.Rollback())
					requireNoDeadlockVictim(ctx, t, "waiter", waiter)
					return
				}

				// This file locks users in a mode that a reader does not
				// conflict with. That is no reason to give up the short
				// waits.
				appTx, appPID := begin(ctx, t)
				_, err = appTx.ExecContext(ctx, `SELECT count(*) FROM templates`)
				require.NoError(t, err)
				migrated := async(func() error {
					_, err := migrationTx.ExecContext(ctx, string(migrationSQL))
					if err != nil {
						return err
					}
					return migrationTx.Rollback()
				})
				requireWaitsFor(ctx, t, sqlDB, migrationPID, appPID)
				requireReaderGetsThrough(ctx, t, sqlDB)

				require.NoError(t, appTx.Commit())
				requireNoDeadlockVictim(ctx, t, "migration", migrated)
				require.NoError(t, testutil.TryReceive(ctx, t, waiter), "waiter")
			})

			// A session that holds none of this migration's relations
			// waits for the earlier lock. A session that has read
			// templates waits too, for a third session and not behind
			// the migration. That is no reason to give up the short
			// waits.
			t.Run("SessionWaitsForAnotherSession", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `LOCK TABLE groups IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)
				waiterTx, waiterPID := begin(ctx, t)
				waiter := async(func() error {
					if _, err := waiterTx.ExecContext(ctx, `SELECT count(*) FROM groups`); err != nil {
						return err
					}
					return waiterTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, waiterPID, migrationPID)

				holderTx, holderPID := begin(ctx, t)
				_, err = holderTx.ExecContext(ctx, `LOCK TABLE organization_members IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)
				appTx, appPID := begin(ctx, t)
				_, err = appTx.ExecContext(ctx, `SELECT count(*) FROM templates`)
				require.NoError(t, err)
				app := async(func() error {
					if _, err := appTx.ExecContext(ctx, `SELECT count(*) FROM organization_members`); err != nil {
						return err
					}
					return appTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, appPID, holderPID)

				migrated := async(func() error {
					_, err := migrationTx.ExecContext(ctx, string(migrationSQL))
					if err != nil {
						return err
					}
					return migrationTx.Rollback()
				})
				requireWaitsFor(ctx, t, sqlDB, migrationPID, appPID)
				requireReaderGetsThrough(ctx, t, sqlDB)

				require.NoError(t, holderTx.Commit())
				requireNoDeadlockVictim(ctx, t, "application", app)
				requireNoDeadlockVictim(ctx, t, "migration", migrated)
				require.NoError(t, testutil.TryReceive(ctx, t, waiter), "waiter")
			})

			// An earlier migration locked a table that this one does not
			// need, and a session that has written users waits for it.
			// Both files lock users in a mode that a writer conflicts
			// with, so the two are deadlocked, and the migration ends at
			// once.
			t.Run("WaiterWroteUsers", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `LOCK TABLE groups IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)
				waiterTx, waiterPID := begin(ctx, t)
				_, err = waiterTx.ExecContext(ctx, `UPDATE users SET updated_at = updated_at WHERE false`)
				require.NoError(t, err)
				waiter := async(func() error {
					if _, err := waiterTx.ExecContext(ctx, `SELECT count(*) FROM groups`); err != nil {
						return err
					}
					return waiterTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, waiterPID, migrationPID)
				requirePastDeadlockCheck(ctx, t, sqlDB, waiterPID)

				requireDeadlockAtOnce(ctx, t, migrationTx, string(migrationSQL))
				require.NoError(t, migrationTx.Rollback())
				requireNoDeadlockVictim(ctx, t, "waiter", waiter)
			})

			// A session that has read templates waits for an advisory
			// lock that the migration's transaction holds. The two are
			// deadlocked, and the migration ends at once.
			t.Run("SessionWaitsForAnAdvisoryLock", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				const advisoryLock = 651000652
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLock)
				require.NoError(t, err)
				sessionTx, sessionPID := begin(ctx, t)
				_, err = sessionTx.ExecContext(ctx, `SELECT count(*) FROM templates`)
				require.NoError(t, err)
				session := async(func() error {
					if _, err := sessionTx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLock); err != nil {
						return err
					}
					return sessionTx.Commit()
				})
				requireWaitsFor(ctx, t, sqlDB, sessionPID, migrationPID)
				requirePastDeadlockCheck(ctx, t, sqlDB, sessionPID)

				requireDeadlockAtOnce(ctx, t, migrationTx, string(migrationSQL))
				require.NoError(t, migrationTx.Rollback())
				requireNoDeadlockVictim(ctx, t, "session", session)
			})

			// The migration runner of another replica waits for the
			// advisory lock of this run. That is no reason to give up the
			// short waits: a new reader still gets through while the
			// migration waits for an application transaction.
			t.Run("OtherRunWaits", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				const runLock = 651000651
				migrationTx, migrationPID := begin(ctx, t)
				_, err := migrationTx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, runLock)
				require.NoError(t, err)
				otherRunTx, otherRunPID := begin(ctx, t)
				otherRun := async(func() error {
					_, err := otherRunTx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, runLock)
					return err
				})
				requireWaitsFor(ctx, t, sqlDB, otherRunPID, migrationPID)

				appTx, appPID := begin(ctx, t)
				_, err = appTx.ExecContext(ctx, `SELECT count(*) FROM templates`)
				require.NoError(t, err)
				migrated := async(func() error {
					_, err := migrationTx.ExecContext(ctx, string(migrationSQL))
					if err != nil {
						return err
					}
					return migrationTx.Rollback()
				})
				requireWaitsFor(ctx, t, sqlDB, migrationPID, appPID)

				requireReaderGetsThrough(ctx, t, sqlDB)

				require.NoError(t, appTx.Commit())
				requireNoDeadlockVictim(ctx, t, "migration", migrated)
				require.NoError(t, testutil.TryReceive(ctx, t, otherRun), "other run")
			})
		})
	}
}

// TestMigration000651AfterShortWaits runs migration 000651 in both
// directions with the 15 seconds of its short waits set to zero, so that
// each case starts where the lock block waits without its own lock_timeout.
func TestMigration000651AfterShortWaits(t *testing.T) {
	t.Parallel()

	const (
		shortWaits = "interval '15 seconds'"
		retries    = "interval '2 minutes'"
		none       = "interval '0 seconds'"
	)
	// holding opens a transaction that has read table and returns it with
	// its backend PID.
	holding := func(ctx context.Context, t *testing.T, sqlDB *sql.DB, table string) (*sql.Tx, int) {
		t.Helper()
		conn, pid := dedicatedConn(ctx, t, sqlDB)
		tx, err := conn.BeginTx(ctx, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = tx.Rollback() })
		//nolint:gosec // The table name is a constant of this test.
		_, err = tx.ExecContext(ctx, `SELECT count(*) FROM `+table)
		require.NoError(t, err)
		return tx, pid
	}

	for _, d := range []struct {
		name string
		from uint
		file string
		// The lock block drops or locks held, then blocker, then later,
		// each in a mode that a reader conflicts with.
		held, blocker, later string
	}{
		{name: "Up", from: 650, file: "000651_foundations.up.sql", held: "template_with_names", blocker: "provisioner_daemons", later: "templates"},
		{name: "Down", from: 651, file: "000651_foundations.down.sql", held: "provisioner_daemons", blocker: "workspace_builds", later: "templates"},
	} {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			sqlDB := testSQLDB(t)
			stepTo(t, sqlDB, d.from)
			content, err := os.ReadFile(d.file)
			require.NoError(t, err)
			// migration returns the file with each of the given intervals
			// set to zero, and a transaction to run it in with its backend
			// PID. Every case rolls the transaction back, so the cases run
			// one after another on the same database.
			migration := func(ctx context.Context, t *testing.T, intervals ...string) (string, *sql.Tx, int) {
				t.Helper()
				migrationSQL := string(content)
				for _, interval := range intervals {
					require.Equal(t, 1, strings.Count(migrationSQL, interval), interval)
					migrationSQL = strings.Replace(migrationSQL, interval, none, 1)
				}
				conn, pid := dedicatedConn(ctx, t, sqlDB)
				tx, err := conn.BeginTx(ctx, nil)
				require.NoError(t, err)
				t.Cleanup(func() { _ = tx.Rollback() })
				return migrationSQL, tx, pid
			}

			// The caller's lock_timeout ends the wait, as it ends the wait
			// of a plain ALTER.
			t.Run("CallerLockTimeout", func(t *testing.T) {
				ctx := testutil.Context(t, testutil.WaitLong)
				migrationSQL, migrationTx, _ := migration(ctx, t, shortWaits)
				appTx, _ := holding(ctx, t, sqlDB, "provisioner_daemons")

				_, err := migrationTx.ExecContext(ctx, `SET LOCAL lock_timeout = '250ms'`)
				require.NoError(t, err)
				_, err = migrationTx.ExecContext(ctx, migrationSQL)
				require.Equal(t, lockNotAvailable, pqErrorCode(err), "migration: %v", err)
				require.NoError(t, appTx.Commit())
			})

			for _, tc := range []struct {
				name      string
				intervals []string
				// Whether the deadlock that PostgreSQL resolves against
				// the migration ends it.
				wantDeadlock bool
			}{
				{name: "RetriesADeadlock", intervals: []string{shortWaits}},
				{name: "EndsAfterTheRetries", intervals: []string{shortWaits, retries}, wantDeadlock: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					ctx := testutil.Context(t, testutil.WaitLong)
					migrationSQL, migrationTx, migrationPID := migration(ctx, t, tc.intervals...)

					// The migration waits for the blocker while it holds
					// d.held. The application, which holds d.later, then
					// waits for d.held.
					blockerTx, blockerPID := holding(ctx, t, sqlDB, d.blocker)
					appTx, appPID := holding(ctx, t, sqlDB, d.later)
					migrated := async(func() error {
						_, err := migrationTx.ExecContext(ctx, migrationSQL)
						return err
					})
					requireWaitsFor(ctx, t, sqlDB, migrationPID, blockerPID)
					appDone := async(func() error {
						//nolint:gosec // The table name is a constant of this test.
						if _, err := appTx.ExecContext(ctx, `SELECT count(*) FROM `+d.held); err != nil {
							return err
						}
						return appTx.Commit()
					})
					requireWaitsFor(ctx, t, sqlDB, appPID, migrationPID)

					// Let PostgreSQL check the application for a deadlock
					// before the deadlock exists, so that the migration is
					// the one to find it.
					requirePastDeadlockCheck(ctx, t, sqlDB, appPID)

					// With the blocker gone the migration goes on to
					// d.later and is deadlocked with the application.
					require.NoError(t, blockerTx.Commit())
					err := testutil.TryReceive(ctx, t, migrated)
					if tc.wantDeadlock {
						require.Equal(t, deadlockDetected, pqErrorCode(err), "migration: %v", err)
					} else {
						require.NoError(t, err, "migration")
					}
					requireNoDeadlockVictim(ctx, t, "application", appDone)
				})
			}
		})
	}
}

// requireReaderGetsThrough reads provisioner_daemons, which the lock block of
// migration 000651 locks, on a connection of its own. The read has to finish
// while the migration waits for another table.
func requireReaderGetsThrough(ctx context.Context, t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	reader, _ := dedicatedConn(ctx, t, sqlDB)
	read := async(func() error {
		var n int
		return reader.QueryRowContext(ctx, `SELECT count(*) FROM provisioner_daemons`).Scan(&n)
	})
	readCtx, cancel := context.WithTimeout(ctx, testutil.IntervalSlow)
	defer cancel()
	select {
	case err := <-read:
		require.NoError(t, err, "reader")
	case <-readCtx.Done():
		t.Fatalf("reader of provisioner_daemons did not finish within %s while the application transaction was open", testutil.IntervalSlow)
	}
}

// requirePastDeadlockCheck waits until the session has waited for twice
// deadlock_timeout. PostgreSQL checks a waiting session for a deadlock once,
// after deadlock_timeout, so a deadlock that forms later is found by the
// other side.
func requirePastDeadlockCheck(ctx context.Context, t *testing.T, sqlDB *sql.DB, pid int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var checked bool
		err := sqlDB.QueryRowContext(ctx, `
			SELECT clock_timestamp() - query_start > 2 * current_setting('deadlock_timeout')::interval
			FROM pg_stat_activity
			WHERE pid = $1`, pid).Scan(&checked)
		return err == nil && checked
	}, testutil.WaitShort, testutil.IntervalFast)
}

// requireDeadlockAtOnce runs the migration in tx and requires that it ends
// with a deadlock error in less than testutil.WaitShort, which is less than
// the time for which the lock block retries with short waits.
func requireDeadlockAtOnce(ctx context.Context, t *testing.T, tx *sql.Tx, migrationSQL string) {
	t.Helper()
	started := time.Now()
	_, err := tx.ExecContext(ctx, migrationSQL)
	require.Equal(t, deadlockDetected, pqErrorCode(err), "migration: %v", err)
	require.Less(t, time.Since(started), testutil.WaitShort, "the migration did not end at once")
}

// PostgreSQL error codes that the lock block of migration 000651 handles.
const (
	deadlockDetected = pq.ErrorCode("40P01")
	lockNotAvailable = pq.ErrorCode("55P03")
)

// pqErrorCode returns the PostgreSQL error code of err, or "" if err is not
// a PostgreSQL error.
func pqErrorCode(err error) pq.ErrorCode {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return pqErr.Code
	}
	return ""
}
