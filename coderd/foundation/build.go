package foundation

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
)

// RequiredAPIMinor is the provisionerd API minor version that added
// foundation builds. Foundation build jobs require it so that older daemons
// never acquire them.
const RequiredAPIMinor int32 = 21

// StateError explains why Terraform state was rejected.
type StateError struct {
	Reason string
}

func (e *StateError) Error() string {
	return e.Reason
}

// IsStateError reports whether err rejects the contents of Terraform state.
func IsStateError(err error) bool {
	var stateErr *StateError
	return errors.As(err, &stateErr)
}

// StateHeader is the part of a Terraform state file that identifies it.
type StateHeader struct {
	// Version is the version of the state file format.
	Version int64
	// Lineage is assigned when the state is first created and kept by every
	// later write, so two states with different lineages describe different
	// deployments.
	Lineage string
	// Serial increases with every write of the state.
	Serial int64
}

// ParseStateHeader checks that state is a Terraform state file, at least a
// JSON object with a format version and a lineage, and returns its header.
func ParseStateHeader(state []byte) (StateHeader, error) {
	var raw struct {
		Version *int64  `json:"version"`
		Lineage *string `json:"lineage"`
		Serial  int64   `json:"serial"`
	}
	if err := json.Unmarshal(state, &raw); err != nil {
		return StateHeader{}, &StateError{Reason: "state is not a Terraform state JSON object"}
	}
	if raw.Version == nil || *raw.Version <= 0 {
		return StateHeader{}, &StateError{Reason: `state has no "version"`}
	}
	if raw.Lineage == nil || *raw.Lineage == "" {
		return StateHeader{}, &StateError{Reason: `state has no "lineage"`}
	}
	return StateHeader{
		Version: *raw.Version,
		Lineage: *raw.Lineage,
		Serial:  raw.Serial,
	}, nil
}

// SameTemplateIDs reports whether two lists of template IDs hold the same
// templates, ignoring order and duplicates.
func SameTemplateIDs(a, b []uuid.UUID) bool {
	return slices.Equal(sortedUniqueIDs(a), sortedUniqueIDs(b))
}

// SortedTemplateIDs returns the unique template IDs in a stable order, for
// storing on a build.
func SortedTemplateIDs(ids []uuid.UUID) []uuid.UUID {
	return sortedUniqueIDs(ids)
}

func sortedUniqueIDs(ids []uuid.UUID) []uuid.UUID {
	sorted := slices.Clone(ids)
	slices.SortFunc(sorted, func(a, b uuid.UUID) int {
		return slices.Compare(a[:], b[:])
	})
	sorted = slices.Compact(sorted)
	if sorted == nil {
		sorted = []uuid.UUID{}
	}
	return sorted
}
