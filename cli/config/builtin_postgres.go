//go:build !slim

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"golang.org/x/xerrors"
)

// BuiltinPostgresSelection identifies a built-in database and its matching binaries.
type BuiltinPostgresSelection struct {
	Version      embeddedpostgres.PostgresVersion
	DataPath     string
	BinariesPath string
	FreshData    bool
}

// BuiltinPostgresConfig selects the data directory and matching binaries.
// Older Coder releases only access data, so new databases use data-v2 to keep
// PostgreSQL 18 data safe from an older release's PostgreSQL 13 initialization.
func BuiltinPostgresConfig(postgresPath string) (BuiltinPostgresSelection, error) {
	legacyPath := filepath.Join(postgresPath, "data")
	newPath := filepath.Join(postgresPath, "data-v2")
	legacyExists, err := builtinPostgresDataDirExists(legacyPath)
	if err != nil {
		return BuiltinPostgresSelection{}, err
	}
	newExists, err := builtinPostgresDataDirExists(newPath)
	if err != nil {
		return BuiltinPostgresSelection{}, err
	}
	if legacyExists && newExists {
		return BuiltinPostgresSelection{}, xerrors.Errorf("both built-in PostgreSQL data directories exist (%s and %s); back up both directories and move aside the one you do not intend to use before restarting Coder", legacyPath, newPath)
	}

	selection := BuiltinPostgresSelection{
		Version:      embeddedpostgres.V18,
		DataPath:     newPath,
		BinariesPath: filepath.Join(postgresPath, "bin-"+string(embeddedpostgres.V18)),
		FreshData:    !newExists && !legacyExists,
	}
	expectedVersion := "18"
	if legacyExists {
		selection.Version = embeddedpostgres.V13
		selection.DataPath = legacyPath
		selection.BinariesPath = filepath.Join(postgresPath, "bin")
		expectedVersion = "13"
	}
	if selection.FreshData {
		return selection, nil
	}

	versionPath := filepath.Join(selection.DataPath, "PG_VERSION")
	version, err := os.ReadFile(versionPath)
	if err != nil {
		advice := "Check that Coder can read PG_VERSION and the data directory before retrying."
		if errors.Is(err, os.ErrNotExist) {
			advice = "Restore the data directory from a backup, or if this is a new deployment, move it aside and restart Coder. Do not create PG_VERSION manually."
		}
		return BuiltinPostgresSelection{}, xerrors.Errorf("read built-in PostgreSQL version in %s: %w; data was not changed. %s", selection.DataPath, err, advice)
	}
	marker := strings.TrimSuffix(string(version), "\n")
	if marker != expectedVersion {
		return BuiltinPostgresSelection{}, xerrors.Errorf("unsupported built-in PostgreSQL version %q in %s; data was not changed", marker, versionPath)
	}
	return selection, nil
}

func builtinPostgresDataDirExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, xerrors.Errorf("inspect built-in PostgreSQL data directory %s: %w", path, err)
	}
	return true, nil
}
