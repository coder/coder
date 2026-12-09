package foundations

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// State is what coderd reads from a Terraform state file.
type State struct {
	// Lineage is the same for every state that continues another.
	Lineage string
	// Serial counts the writes of the state.
	Serial int64
	// ManagedResources is the number of managed resources the state holds.
	// Data sources are not counted.
	ManagedResources int
}

// terraformState is the part of a Terraform state file that State is read
// from.
type terraformState struct {
	Version   *int64  `json:"version"`
	Lineage   *string `json:"lineage"`
	Serial    *int64  `json:"serial"`
	Resources []struct {
		Mode string `json:"mode"`
	} `json:"resources"`
}

const terraformResourceModeManaged = "managed"

// terraformStateVersion is the version of the state file layout that
// ParseState reads, which Terraform has written since 0.12. Older layouts
// keep their resources elsewhere, so ParseState could not count them.
const terraformStateVersion = 4

// MaxStateBytes is the size of the largest Terraform state file that a
// foundation stores.
const MaxStateBytes = 32 << 20

// CheckStateSize refuses, with a StateTooLargeError, a Terraform state file
// that is larger than MaxStateBytes.
func CheckStateSize(raw []byte) error {
	if len(raw) > MaxStateBytes {
		return StateTooLargeError{Size: len(raw)}
	}
	return nil
}

// ParseState reads a Terraform state file. The error is a StateInvalidError
// when raw is not one.
func ParseState(raw []byte) (State, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return State{}, StateInvalidError{Reason: "it is empty"}
	}
	if !json.Valid(raw) {
		return State{}, StateInvalidError{Reason: "it is not JSON"}
	}
	var parsed terraformState
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return State{}, StateInvalidError{Reason: "its version, lineage, serial or resources have another form than a state file's"}
	}
	if parsed.Version == nil {
		return State{}, StateInvalidError{Reason: "it has no version"}
	}
	if *parsed.Version != terraformStateVersion {
		return State{}, StateInvalidError{Reason: fmt.Sprintf("its version is %d, and only version %d can be read", *parsed.Version, terraformStateVersion)}
	}
	if parsed.Lineage == nil || *parsed.Lineage == "" {
		return State{}, StateInvalidError{Reason: "it has no lineage"}
	}
	if parsed.Serial == nil {
		return State{}, StateInvalidError{Reason: "it has no serial"}
	}
	if *parsed.Serial < 0 {
		return State{}, StateInvalidError{Reason: "its serial is negative"}
	}
	state := State{
		Lineage: *parsed.Lineage,
		Serial:  *parsed.Serial,
	}
	for _, resource := range parsed.Resources {
		if resource.Mode == terraformResourceModeManaged {
			state.ManagedResources++
		}
	}
	return state, nil
}

// CheckStateContinues refuses a state that does not continue the one before
// it: next must have the lineage of previous and a serial that is not lower.
// An equal serial passes. previous is nil when there is no state before next,
// and next may then have any lineage.
func CheckStateContinues(previous *State, next State) error {
	if previous == nil {
		return nil
	}
	if next.Lineage != previous.Lineage {
		return StateLineageError{Previous: previous.Lineage, Next: next.Lineage}
	}
	if next.Serial < previous.Serial {
		return StateSerialError{Previous: previous.Serial, Next: next.Serial}
	}
	return nil
}
