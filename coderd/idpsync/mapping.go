package idpsync

import (
	"slices"

	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/util/maps"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
)

// ApplyMappingDiff applies additions before removals to a copy of the mapping.
// Removing the last mapped value preserves the key with an empty slice.
// For example, removing {Given: "management", Gets: "organization-admin"}
// from {"management": ["organization-admin"]} leaves {"management": []}.
func ApplyMappingDiff[T uuid.UUID | string](previous map[string][]T, add, remove []codersdk.IDPSyncMapping[T]) map[string][]T {
	// Clone the map and its slices so removals leave the original intact.
	next := maps.Map(previous, slices.Clone[[]T])
	for _, m := range add {
		if !slices.Contains(next[m.Given], m.Gets) {
			next[m.Given] = append(next[m.Given], m.Gets)
		}
	}
	for _, m := range remove {
		next[m.Given] = slices.DeleteFunc(next[m.Given], func(value T) bool {
			return value == m.Gets
		})
	}
	return next
}

// MappingDiff returns the distinct targets added and removed across mapping keys.
// Moving a target between keys counts as both an addition and a removal.
func MappingDiff[T uuid.UUID | string](before, after map[string][]T) (added, removed []T) {
	keys := make(map[string]struct{})
	for given := range before {
		keys[given] = struct{}{}
	}
	for given := range after {
		keys[given] = struct{}{}
	}

	for given := range keys {
		add, remove := slice.SymmetricDifference(before[given], after[given])
		added = append(added, add...)
		removed = append(removed, remove...)
	}
	return slice.Unique(added), slice.Unique(removed)
}
