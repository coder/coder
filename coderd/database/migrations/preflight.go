package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/dustin/go-humanize"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
)

// PreflightReport is what Up would apply to a database.
type PreflightReport struct {
	Conditions Conditions
	// Dirty is set when the database's schema is dirty at FromVersion.
	Dirty bool
	// FromVersion is the database's schema version, or -1 when no
	// migration has run. It isn't read when the migration lock is held.
	FromVersion int
	// Pending are the migrations Up would apply, in order.
	Pending []PendingMigration
}

// Conditions are states of the database that can affect an upgrade.
type Conditions struct {
	MigrationLockHeld bool
	// ConnectedVersions are the distinct versions of the running coder
	// server replicas, empty when none were found.
	ConnectedVersions []string
}

// PendingMigration is a migration Up would apply.
type PendingMigration struct {
	Version int
	Name    string
	Changes []TableChange
}

// TableChange is a change with the size of its table before the upgrade.
type TableChange struct {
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
func Preflight(ctx context.Context, logger slog.Logger, db *sql.DB) (PreflightReport, error) {
	var report PreflightReport

	// Every query runs in its own transaction, so the check holds a table
	// lock only while one query runs. A query that waits for a lock held by
	// a migration fails after lock_timeout instead of waiting for the
	// migration to end.
	conn, err := db.Conn(ctx)
	if err != nil {
		return report, xerrors.Errorf("get connection: %w", err)
	}
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `SET default_transaction_read_only = on; SET lock_timeout = '1s'; SET statement_timeout = '5s'`)
	if err != nil {
		return report, xerrors.Errorf("set session limits: %w", err)
	}
	// The connection goes back to db's pool.
	defer func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), `RESET ALL`); err != nil {
			logger.Debug(ctx, "reset preflight session settings", slog.Error(err))
		}
	}()

	held, err := migrationLockHeld(ctx, conn)
	if err != nil {
		return report, xerrors.Errorf("check migration lock: %w", err)
	}
	if held {
		report.Conditions.MigrationLockHeld = true
		return report, nil
	}

	version, dirty, err := scanVersion(conn.QueryRowContext(ctx, versionQuery))
	if err != nil {
		return report, xerrors.Errorf("read schema version: %w", err)
	}
	report.FromVersion = version
	if dirty {
		report.Dirty = true
		return report, nil
	}

	src, err := iofs.New(migrations, ".")
	if err != nil {
		return report, xerrors.Errorf("create iofs: %w", err)
	}
	if version != database.NilVersion {
		if _, ok := migrationName(src, version); !ok {
			return report, xerrors.Errorf("database schema version %d is not a migration of this Coder version", version)
		}
	}

	changes, err := loadChanges()
	if err != nil {
		return report, err
	}
	names := newNameHistory(changes)
	type tableStats struct{ size, rows int64 }
	stats := map[string]tableStats{}
	for _, m := range pendingFrom(src, version) {
		// Stop instead of logging a failed lookup for every remaining table.
		if err := ctx.Err(); err != nil {
			return report, err
		}
		pending := PendingMigration{Version: m.version, Name: m.name}
		for i, c := range changes[m.version] {
			change := TableChange{Change: c, Size: -1, Rows: -1}
			if name := names.preUpgradeName(m.version, i, version); name != "" {
				s, ok := stats[name]
				if !ok {
					s.size, s.rows = tableSize(ctx, logger, conn, name)
					stats[name] = s
				}
				change.Size, change.Rows = s.size, s.rows
			}
			pending.Changes = append(pending.Changes, change)
		}
		report.Pending = append(report.Pending, pending)
	}

	report.Conditions.ConnectedVersions, err = connectedVersions(ctx, conn)
	if err != nil {
		return report, xerrors.Errorf("read connected versions: %w", err)
	}
	return report, nil
}

// TargetVersion is the version of the last pending migration, or FromVersion
// when nothing is pending.
func (r PreflightReport) TargetVersion() int {
	if len(r.Pending) == 0 {
		return r.FromVersion
	}
	return r.Pending[len(r.Pending)-1].Version
}

// Render writes the report as text for administrators.
func (r PreflightReport) Render(w io.Writer) error {
	var b strings.Builder
	switch {
	case r.Conditions.MigrationLockHeld:
		_, _ = b.WriteString("Migration lock: held. Another migration may be in progress.\n")
	case r.Dirty:
		_, _ = fmt.Fprintf(&b, "Cannot run preflight check: database schema is dirty at version %d. Contact Coder support.\n", r.FromVersion)
	case len(r.Pending) == 0:
		_, _ = b.WriteString("No pending migrations.\n")
	default:
		from := "-"
		if r.FromVersion != database.NilVersion {
			from = strconv.Itoa(r.FromVersion)
		}
		_, _ = fmt.Fprintf(&b, "Schema: %s -> %d\n", from, r.TargetVersion())
		_, _ = fmt.Fprintf(&b, "Pending migrations: %d\n\n", len(r.Pending))

		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "VERSION\tMIGRATION\tTABLE\tCOLUMN\tCHANGE\tTABLE SIZE\tTABLE ROWS")
		for _, m := range r.Pending {
			for _, c := range m.Changes {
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
				_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", m.Version, m.Name, table, column, c.Kind, size, rows)
			}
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

// migrationLockHeld reports whether a session holds the migration advisory
// lock in this database, without requesting it.
func migrationLockHeld(ctx context.Context, conn *sql.Conn) (bool, error) {
	// pg_locks stores a bigint advisory lock key as its high 32 bits in
	// classid and its low 32 bits in objid, with objsubid 1. The query puts
	// the halves back together to compare them with lockID.
	var held bool
	err := conn.QueryRowContext(ctx, `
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
func tableSize(ctx context.Context, logger slog.Logger, conn *sql.Conn, table string) (size int64, rows int64) {
	err := conn.QueryRowContext(ctx, `
		SELECT pg_total_relation_size(oid), reltuples::bigint
		FROM pg_class WHERE oid = to_regclass(quote_ident($1))`, table).Scan(&size, &rows)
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
// replicas. Like replicasync, it counts a replica as running while it updated
// within the last three update intervals of 5 seconds. Workspace proxies
// aren't primary replicas. Before migration 142 replicas has no primary column
// and every replica is a coder server, so the column is read through to_jsonb.
func connectedVersions(ctx context.Context, conn *sql.Conn) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `
		SELECT DISTINCT version FROM replicas
		WHERE stopped_at IS NULL AND updated_at > now() - interval '15 seconds'
			AND coalesce((to_jsonb(replicas) ->> 'primary')::boolean, true)
		ORDER BY version`)
	if isUndefinedTable(err) {
		// The database is older than the replicas table.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var versions []string
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		versions = append(versions, version)
	}
	return versions, rows.Err()
}

// nameHistory resolves the table of each change in changes.json to the name
// the table had at an earlier version. Changes after a table rename use the
// new name, but the database before the upgrade still has an older one.
type nameHistory struct {
	// names are the names of each table ID in migration order. An empty
	// name means the table was dropped.
	names [][]versionedName
	// refs are the table IDs of the changes of each version, -1 when the
	// table is unknown.
	refs map[int][]int
}

type versionedName struct {
	version int
	name    string
}

func newNameHistory(changes map[int][]Change) nameHistory {
	versions := make([]int, 0, len(changes))
	for v := range changes {
		versions = append(versions, v)
	}
	sort.Ints(versions)

	h := nameHistory{refs: make(map[int][]int, len(changes))}
	active := map[string]int{}
	idOf := func(table string) int {
		if id, ok := active[table]; ok {
			return id
		}
		return -1
	}
	for _, v := range versions {
		refs := make([]int, len(changes[v]))
		for i, c := range changes[v] {
			id := idOf(c.Table)
			switch c.Kind {
			case "CREATE TABLE":
				id = len(h.names)
				active[c.Table] = id
				h.names = append(h.names, []versionedName{{v, c.Table}})
			case "RENAME TABLE":
				delete(active, c.Table)
				active[c.NewTable] = id
				if id != -1 {
					h.names[id] = append(h.names[id], versionedName{v, c.NewTable})
				}
			case "DROP TABLE":
				delete(active, c.Table)
				if id != -1 {
					h.names[id] = append(h.names[id], versionedName{v, ""})
				}
			}
			refs[i] = id
		}
		h.refs[v] = refs
	}
	return h
}

// preUpgradeName returns the name that the table of change i of migration
// version had at dbVersion, or "" when the table is unknown or didn't exist at dbVersion.
func (h nameHistory) preUpgradeName(version, i, dbVersion int) string {
	id := h.refs[version][i]
	if id == -1 {
		return ""
	}
	var name string
	for _, n := range h.names[id] {
		if n.version > dbVersion {
			break
		}
		name = n.name
	}
	return name
}
