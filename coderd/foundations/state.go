package foundations

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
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

// coderResourceTypePrefix begins the type of every resource of the Coder
// provider.
const coderResourceTypePrefix = "coder_"

// managedResourcesEqual reports whether two Terraform state files hold the
// same managed resources: their resources whose mode is managed, whose type
// does not begin with coderResourceTypePrefix and that have an instance are
// the same JSON values in the same order, where numbers compare by their
// text. A state that is no Terraform state file equals none.
func managedResourcesEqual(a, b []byte) bool {
	resourcesA, ok := managedResources(a)
	if !ok {
		return false
	}
	resourcesB, ok := managedResources(b)
	if !ok {
		return false
	}
	if len(resourcesA) != len(resourcesB) {
		return false
	}
	for i := range resourcesA {
		if !sameJSONWithNumbersAsText(resourcesA[i], resourcesB[i]) {
			return false
		}
	}
	return true
}

// sameJSONWithNumbersAsText reports whether a and b are the same JSON value,
// where two numbers are the same when their text is.
func sameJSONWithNumbersAsText(a, b json.RawMessage) bool {
	decodedA, errA := decodeJSONWithNumbersAsText(a)
	decodedB, errB := decodeJSONWithNumbersAsText(b)
	if errA != nil || errB != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(decodedA, decodedB)
}

// decodeJSONWithNumbersAsText decodes a JSON value, with each number as its
// text.
func decodeJSONWithNumbersAsText(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

// managedResources returns the resources of a Terraform state file whose
// mode is managed, whose type does not begin with coderResourceTypePrefix and
// that have an instance, in order, and false when raw is no Terraform state
// file.
func managedResources(raw []byte) ([]json.RawMessage, bool) {
	if _, err := ParseState(raw); err != nil {
		return nil, false
	}
	var parsed struct {
		Resources []json.RawMessage `json:"resources"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, false
	}
	managed := make([]json.RawMessage, 0, len(parsed.Resources))
	for _, resource := range parsed.Resources {
		var header struct {
			Mode      string            `json:"mode"`
			Type      string            `json:"type"`
			Instances []json.RawMessage `json:"instances"`
		}
		if err := json.Unmarshal(resource, &header); err != nil {
			return nil, false
		}
		if header.Mode == terraformResourceModeManaged && !strings.HasPrefix(header.Type, coderResourceTypePrefix) && len(header.Instances) > 0 {
			managed = append(managed, resource)
		}
	}
	return managed, true
}
