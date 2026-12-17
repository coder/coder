//go:build !slim

package config_test

import (
	"os"
	"path/filepath"
	"testing"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/config"
)

func TestBuiltinPostgresConfig(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		legacyDir     bool
		legacyVersion string
		newDir        bool
		newVersion    string
		wantVersion   embeddedpostgres.PostgresVersion
		wantData      string
		wantBin       string
		wantFresh     bool
		wantErr       string
		wantAdvice    string
	}{
		{name: "new", wantVersion: embeddedpostgres.V18, wantData: "data-v2", wantBin: "bin-" + string(embeddedpostgres.V18), wantFresh: true},
		{name: "existing 13", legacyDir: true, legacyVersion: "13\n", wantVersion: embeddedpostgres.V13, wantData: "data", wantBin: "bin"},
		{name: "existing 18", newDir: true, newVersion: "18\n", wantVersion: embeddedpostgres.V18, wantData: "data-v2", wantBin: "bin-" + string(embeddedpostgres.V18)},
		{name: "both directories", legacyDir: true, legacyVersion: "13\n", newDir: true, newVersion: "18\n", wantErr: "both built-in PostgreSQL data directories exist"},
		{name: "unsupported legacy", legacyDir: true, legacyVersion: "16\n", wantErr: "unsupported built-in PostgreSQL version"},
		{name: "18 in legacy directory", legacyDir: true, legacyVersion: "18\n", wantErr: "unsupported built-in PostgreSQL version"},
		{name: "13 in new directory", newDir: true, newVersion: "13\n", wantErr: "unsupported built-in PostgreSQL version"},
		{name: "missing legacy version", legacyDir: true, wantErr: "read built-in PostgreSQL version", wantAdvice: "Restore the data directory from a backup"},
		{name: "missing new version", newDir: true, wantErr: "read built-in PostgreSQL version", wantAdvice: "Restore the data directory from a backup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pgDir := t.TempDir()
			for _, dir := range []struct {
				name    string
				exists  bool
				version string
			}{
				{name: "data", exists: tc.legacyDir, version: tc.legacyVersion},
				{name: "data-v2", exists: tc.newDir, version: tc.newVersion},
			} {
				if !dir.exists {
					continue
				}
				dataDir := filepath.Join(pgDir, dir.name)
				require.NoError(t, os.Mkdir(dataDir, 0o700))
				if dir.version != "" {
					require.NoError(t, os.WriteFile(filepath.Join(dataDir, "PG_VERSION"), []byte(dir.version), 0o600))
				}
			}

			selection, err := config.BuiltinPostgresConfig(pgDir)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				if tc.wantAdvice != "" {
					require.ErrorContains(t, err, tc.wantAdvice)
					require.ErrorContains(t, err, "move it aside and restart Coder")
					require.ErrorContains(t, err, "Do not create PG_VERSION manually")
				}
				if tc.legacyDir && tc.newDir {
					require.ErrorContains(t, err, filepath.Join(pgDir, "data"))
					require.ErrorContains(t, err, filepath.Join(pgDir, "data-v2"))
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantVersion, selection.Version)
			require.Equal(t, filepath.Join(pgDir, tc.wantData), selection.DataPath)
			require.Equal(t, filepath.Join(pgDir, tc.wantBin), selection.BinariesPath)
			require.Equal(t, tc.wantFresh, selection.FreshData)
		})
	}
}
