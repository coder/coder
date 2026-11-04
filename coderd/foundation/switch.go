package foundation

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"

	"golang.org/x/xerrors"
)

// DecodeOutputMetadata decodes a snapshot's output_metadata, keyed by output
// name.
func DecodeOutputMetadata(raw json.RawMessage) (map[string]OutputMetadata, error) {
	var metadata map[string]OutputMetadata
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return nil, xerrors.Errorf("decode output metadata: %w", err)
	}
	if metadata == nil {
		metadata = map[string]OutputMetadata{}
	}
	return metadata, nil
}

// BreakingOutputNames returns the sorted names of the outputs in current that
// target lacks or publishes with a different type or sensitivity. Moving the
// consumers of current to target breaks the ones that read these outputs.
// Outputs only target publishes cannot break a consumer, so they are left
// out.
func BreakingOutputNames(current, target map[string]OutputMetadata) []string {
	names := []string{}
	for name, meta := range current {
		other, ok := target[name]
		if !ok || other.Sensitive != meta.Sensitive || !sameOutputType(meta.Type, other.Type) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// sameOutputType reports whether two JSON encoded Terraform types are equal,
// ignoring formatting and the order of object attributes.
func sameOutputType(a, b json.RawMessage) bool {
	var decodedA, decodedB any
	if json.Unmarshal(a, &decodedA) != nil || json.Unmarshal(b, &decodedB) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(decodedA, decodedB)
}
