package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/dustin/go-humanize"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
)

// PreflightCheck is what Up would apply to a database.
type PreflightCheck struct {
	Conditions Conditions
	// Dirty is set when the database's schema is dirty at FromVersion.
	Dirty bool
	// FromVersion is the database's schema version, or -1 when no
	// migration has run. It isn't read when the migration lock is held.
	FromVersion int
	// TargetVersion is the version of the last pending migration, or
	// FromVersion when nothing is pending.
	TargetVersion int
	// PendingCount is the number of migrations Up would apply, including
	// those that change no table.
	PendingCount int
	// Changes are the table changes of the pending migrations, in order.
	Changes []TableChange
}

// Conditions are states of the database that can affect an upgrade.
type Conditions struct {
	MigrationLockHeld bool
	// ConnectedVersions are the distinct versions of the running coder
	// server replicas, empty when none were found.
	ConnectedVersions []string
}

// TableChange is a change of a pending migration with the size of its table
// before the upgrade.
type TableChange struct {
	Migration
	Change
	// Size is the total size of the table in bytes, including indexes and
	// TOAST. It is -1 when the table can't be looked up.
	Size int64
	// Rows is Postgres' row estimate. It is -1 when the table can't be
	// looked up or Postgres has no estimate.
	Rows int64
}

// Preflight reads which migrations Up would apply to db and the size of the
// tables they change. It only reads: it doesn't take the migration lock and
// stops if another process holds it. A table size it can't read is logged.
func Preflight(ctx context.Context, logger slog.Logger, db *sql.DB) (PreflightCheck, error) {
	var check PreflightCheck

	// Each read runs in its own short transaction, so the check holds a table
	// lock only while one query runs. A query that waits for a lock held by a
	// migration fails after lock_timeout instead of waiting for it to end.
	var (
		held, dirty bool
		version     int
	)
	err := inReadOnlyTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		held, err = migrationLockHeld(ctx, tx)
		if err != nil {
			return xerrors.Errorf("check migration lock: %w", err)
		}
		if held {
			return nil
		}
		version, dirty, err = scanVersion(tx.QueryRowContext(ctx, versionQuery))
		if err != nil {
			return xerrors.Errorf("read schema version: %w", err)
		}
		return nil
	})
	if err != nil {
		return check, err
	}
	if held {
		check.Conditions.MigrationLockHeld = true
		return check, nil
	}
	check.FromVersion = version
	if dirty {
		check.Dirty = true
		return check, nil
	}

	src, err := iofs.New(migrations, ".")
	if err != nil {
		return check, xerrors.Errorf("create iofs: %w", err)
	}
	if version != database.NilVersion {
		if _, ok := migrationName(src, version); !ok {
			return check, xerrors.Errorf("database schema is already at version %d, which is newer than this Coder version knows about", version)
		}
	}

	changes, err := loadChanges()
	if err != nil {
		return check, err
	}
	pending := pendingFrom(src, version)
	check.PendingCount = len(pending)
	check.TargetVersion = version
	if len(pending) > 0 {
		check.TargetVersion = pending[len(pending)-1].Version
	}
	names := tableNames{}
	type tableStats struct{ size, rows int64 }
	stats := map[string]tableStats{}
	for _, m := range pending {
		// Stop instead of logging a failed lookup for every remaining table.
		if err := ctx.Err(); err != nil {
			return check, err
		}
		for _, c := range changes[m.Version] {
			change := TableChange{Migration: m, Change: c, Size: -1, Rows: -1}
			if name := names.preUpgradeName(c); name != "" {
				s, ok := stats[name]
				if !ok {
					s.size, s.rows = tableSize(ctx, logger, db, name)
					stats[name] = s
				}
				change.Size, change.Rows = s.size, s.rows
			}
			check.Changes = append(check.Changes, change)
		}
	}

	check.Conditions.ConnectedVersions, err = connectedVersions(ctx, db)
	if err != nil {
		return check, xerrors.Errorf("read connected versions: %w", err)
	}
	return check, nil
}

// Render writes the check as text for administrators.
func (r PreflightCheck) Render(w io.Writer) error {
	var b strings.Builder
	switch {
	case r.Conditions.MigrationLockHeld:
		_, _ = b.WriteString("Migration lock: held. Another migration may be in progress.\n")
	case r.Dirty:
		_, _ = fmt.Fprintf(&b, "Cannot run preflight check: database schema is dirty at version %d. Contact Coder support.\n", r.FromVersion)
	case r.PendingCount == 0:
		_, _ = b.WriteString("No pending migrations.\n")
	default:
		from := "-"
		if r.FromVersion != database.NilVersion {
			from = strconv.Itoa(r.FromVersion)
		}
		_, _ = fmt.Fprintf(&b, "Schema: %s -> %d\n", from, r.TargetVersion)
		_, _ = fmt.Fprintf(&b, "Pending migrations: %d\n\n", r.PendingCount)

		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "VERSION\tMIGRATION\tTABLE\tCOLUMN\tCHANGE\tTABLE SIZE\tTABLE ROWS")
		for _, c := range r.Changes {
			table := c.Table
			if c.NewTable != "" {
				table = c.Table + " -> " + c.NewTable
			}
			column := c.Column
			if column == "" {
				column = "-"
			}
			size := "-"
			if c.Size >= 0 {
				size = humanize.IBytes(uint64(c.Size)) //nolint:gosec // Guarded by c.Size >= 0.
			}
			rows := "-"
			switch {
			case c.Rows == 0:
				rows = "0"
			case c.Rows > 0:
				rows = "~" + strconv.FormatInt(c.Rows, 10)
			}
			_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", c.Version, c.Name, table, column, c.Kind, size, rows)
		}
		_ = tw.Flush()

		_, _ = b.WriteString("\nMigration lock: not held\n")
		if len(r.Conditions.ConnectedVersions) > 1 {
			_, _ = fmt.Fprintf(&b, "Connected versions: mismatch (%s)\n", strings.Join(r.Conditions.ConnectedVersions, ", "))
		} else {
			_, _ = b.WriteString("Connected versions: no mismatch\n")
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// inReadOnlyTx runs function in a read-only transaction in which a query
// gives up waiting for a lock after 1s and runs for at most 5s.
func inReadOnlyTx(ctx context.Context, db *sql.DB, function func(tx *sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return xerrors.Errorf("begin transaction: %w", err)
	}
	defer func() {
		// Nothing is written, so a rollback ends the transaction. A commit would
		// fail after a handled error, such as a missing table.
		rerr := tx.Rollback()
		if err == nil && rerr != nil && !errors.Is(rerr, sql.ErrTxDone) {
			err = xerrors.Errorf("rollback: %w", rerr)
		}
	}()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '1s'; SET LOCAL statement_timeout = '5s'`); err != nil {
		return xerrors.Errorf("set transaction limits: %w", err)
	}
	return function(tx)
}

// migrationLockHeld reports whether a session holds the migration advisory
// lock in this database, without requesting it.
func migrationLockHeld(ctx context.Context, tx *sql.Tx) (bool, error) {
	// pg_locks stores a bigint advisory lock key as its high 32 bits in
	// classid and its low 32 bits in objid, with objsubid 1. The query puts
	// the halves back together to compare them with lockID.
	var held bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_locks
			WHERE locktype = 'advisory' AND granted AND objsubid = 1
				AND (classid::bigint << 32) | objid::bigint = $1
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		)`, lockID).Scan(&held)
	return held, err
}

// tableSize returns the total size and the row estimate of table, or -1 for
// both when the table doesn't exist or the lookup fails. It logs why.
func tableSize(ctx context.Context, logger slog.Logger, db *sql.DB, table string) (size int64, rows int64) {
	err := inReadOnlyTx(ctx, db, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `
			SELECT pg_total_relation_size(oid), reltuples::bigint
			FROM pg_class WHERE oid = to_regclass(quote_ident($1))`, table).Scan(&size, &rows)
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		logger.Warn(ctx, "table does not exist", slog.F("table", table))
	case err != nil:
		logger.Warn(ctx, "cannot read table size", slog.F("table", table), slog.Error(err))
	default:
		return size, rows
	}
	return -1, -1
}

// connectedVersions returns the distinct versions of the running coder server
// replicas, using replicasync's 15 second liveness window. Workspace proxies
// aren't primary replicas. primary is read through to_jsonb because it
// doesn't exist before migration 142.
func connectedVersions(ctx context.Context, db *sql.DB) (versions []string, err error) {
	err = inReadOnlyTx(ctx, db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT DISTINCT version FROM replicas
			WHERE stopped_at IS NULL AND updated_at > now() - interval '15 seconds'
				AND coalesce((to_jsonb(replicas) ->> 'primary')::boolean, true)
			ORDER BY version`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var version string
			if err := rows.Scan(&version); err != nil {
				return err
			}
			versions = append(versions, version)
		}
		return rows.Err()
	})
	if isUndefinedTable(err) {
		// The database is older than the replicas table.
		return nil, nil
	}
	return versions, err
}

// tableNames maps the name of a table during the upgrade to its name before
// the upgrade. A table that no pending migration renames or creates keeps its
// name.
type tableNames map[string]string

// preUpgradeName returns the name that the table of c has before the upgrade,
// or "" when a pending migration creates it. It records renames and creates,
// so call it for every pending change, in order.
func (n tableNames) preUpgradeName(c Change) string {
	name, ok := n[c.Table]
	if !ok {
		name = c.Table
	}
	switch c.Kind {
	case "CREATE TABLE":
		n[c.Table] = ""
		return ""
	case "RENAME TABLE":
		n[c.NewTable] = name
	}
	return name
}
