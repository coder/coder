package dbtestutil

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database/migrations"
)

// migrationTemplateLockID is the advisory lock held while creating a
// migration template. It differs from templateCreateLockID so that building
// migration templates does not delay the fully migrated template other test
// packages wait for.
const migrationTemplateLockID = 2138

// migrationCheckpointInterval is how many versions apart migration templates
// are kept besides the requested ones, so that a template for a new version
// is stepped from a nearby one instead of from an empty database.
const migrationCheckpointInterval = 50

// WithMigrationVersion makes Open create a database migrated up to and
// including version, one migration at a time with migrations.Stepper, so a
// migration test can continue stepping from there. Version 0 is an empty
// database. The migrated states are cached in template databases, keyed by the
// version and the migrations hash, that later tests and processes copy.
// Overrides WithDBFrom.
func WithMigrationVersion(version uint) OpenOption {
	return func(o *OpenOptions) {
		o.migrationVersion = &version
	}
}

// migrationTemplatePrefix is the name prefix of the migration templates for
// the current migrations.
func migrationTemplatePrefix() string {
	return fmt.Sprintf("tplm_%s_", migrations.GetMigrationsHash()[:16])
}

// migrationTemplate returns the name of a template database migrated to
// version, creating it and any missing checkpoints before it first.
func migrationTemplate(t TBSubset, connParams ConnectionParams, db *sql.DB, version uint) (string, error) {
	t.Helper()

	if version == 0 {
		return "template1", nil
	}
	prefix := migrationTemplatePrefix()
	name := func(v uint) string { return fmt.Sprintf("%s%06d", prefix, v) }

	// Start from the closest existing template at or below version. Another
	// test may create a closer one meanwhile, which only costs extra steps.
	base, baseVersion := "template1", uint(0)
	rows, err := db.Query("SELECT datname FROM pg_database WHERE starts_with(datname, $1)", prefix)
	if err != nil {
		return "", xerrors.Errorf("list migration templates: %w", err)
	}
	for rows.Next() {
		var datname string
		if err := rows.Scan(&datname); err != nil {
			_ = rows.Close()
			return "", xerrors.Errorf("scan migration template: %w", err)
		}
		v, err := strconv.ParseUint(strings.TrimPrefix(datname, prefix), 10, 0)
		if err != nil || uint(v) > version || uint(v) < baseVersion {
			continue
		}
		base, baseVersion = datname, uint(v)
	}
	if err := rows.Close(); err != nil {
		return "", xerrors.Errorf("close migration templates: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", xerrors.Errorf("list migration templates: %w", err)
	}
	if baseVersion == version {
		return base, nil
	}

	var targets []uint
	for v := (baseVersion/migrationCheckpointInterval + 1) * migrationCheckpointInterval; v < version; v += migrationCheckpointInterval {
		targets = append(targets, v)
	}
	targets = append(targets, version)
	for _, target := range targets {
		err := createAndInitDatabaseFrom(t, connParams, db, migrationTemplateLockID, name(target), base, func(tplDB *sql.DB) error {
			return stepToVersion(tplDB, target)
		})
		if errors.Is(err, errMigrationNotFound) && target != version {
			// The checkpoint falls in a gap in the migration versions.
			continue
		}
		if err != nil {
			return "", xerrors.Errorf("create migration template for version %d: %w", target, err)
		}
		base = name(target)
	}
	return base, nil
}

var errMigrationNotFound = xerrors.New("migration not found")

// stepToVersion applies migrations one at a time until db is at version.
func stepToVersion(db *sql.DB, version uint) error {
	next, err := migrations.Stepper(db)
	if err != nil {
		return xerrors.Errorf("create stepper: %w", err)
	}
	for {
		got, more, err := next()
		if err != nil {
			return xerrors.Errorf("step: %w", err)
		}
		if got == version && more {
			return nil
		}
		if !more || got > version {
			return xerrors.Errorf("version %d: %w", version, errMigrationNotFound)
		}
	}
}
