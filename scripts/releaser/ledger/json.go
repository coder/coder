package ledger

import (
	"bytes"
	"encoding/json"
	"io"

	"golang.org/x/xerrors"
)

// Marshal serializes a ledger file. Keys are sorted and the output ends with a
// newline, so the same content always produces the same bytes.
func Marshal(f File) ([]byte, error) {
	b, err := json.MarshalIndent(f.clone(), "", "  ")
	if err != nil {
		return nil, xerrors.Errorf("marshal %s ledger: %w", f.Channel, err)
	}
	return append(b, '\n'), nil
}

// Parse reads the ledger file of a channel. Unknown fields are rejected, so a
// file written with a newer schema is never rewritten with fields dropped.
func Parse(ch Channel, data []byte) (File, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f File
	if err := dec.Decode(&f); err != nil {
		return File{}, xerrors.Errorf("parse %s ledger: %w", ch, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return File{}, xerrors.Errorf("parse %s ledger: unexpected data after the JSON document", ch)
	}
	if f.Schema != SchemaVersion {
		return File{}, xerrors.Errorf("parse %s ledger: unsupported schema %d, want %d", ch, f.Schema, SchemaVersion)
	}
	if f.Channel != ch {
		return File{}, xerrors.Errorf("parse %s ledger: file is for channel %q", ch, f.Channel)
	}
	return f.clone(), nil
}
