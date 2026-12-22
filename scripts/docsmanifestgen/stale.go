package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/scripts/docgenenv"
)

// staleManifest reports a manifest.json in docsDir that differs from m, the
// manifest its sources compile to. The Makefile formats the file after
// docsmanifestgen writes it, so whitespace is not compared.
func staleManifest(docsDir string, m *docgenenv.Manifest) error {
	want, err := docgenenv.MarshalJSON(m)
	if err != nil {
		return err
	}
	have, err := os.ReadFile(filepath.Join(docsDir, "manifest.json"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var haveCompact, wantCompact bytes.Buffer
	if err := json.Compact(&wantCompact, want); err != nil {
		return err
	}
	if json.Compact(&haveCompact, have) != nil || !bytes.Equal(haveCompact.Bytes(), wantCompact.Bytes()) {
		return xerrors.New("manifest.json: out of date; run make gen/docs-manifest")
	}
	return nil
}
