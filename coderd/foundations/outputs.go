package foundations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// MaxOutputsBytes is the size of the largest outputs that an Apply stores,
// as a build stores them.
const MaxOutputsBytes = 256 << 10

// Output is a Terraform output of an Apply.
type Output struct {
	Name string
	// Type is the Terraform type of the output, as JSON.
	Type      json.RawMessage
	Sensitive bool
	// Value is the output's value, as JSON. It is not set when the output
	// is sensitive.
	Value json.RawMessage
}

// storedOutput is an output as a build stores it. A build stores a JSON
// object that maps each output's name to one of these.
type storedOutput struct {
	Type      json.RawMessage `json:"type"`
	Sensitive bool            `json:"sensitive"`
	Value     json.RawMessage `json:"value"`
}

// ParseOutputs decodes the outputs a build stores, ordered by name, without
// the values of sensitive outputs. A build that stores none has no outputs.
func ParseOutputs(raw []byte) ([]Output, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var stored map[string]storedOutput
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, xerrors.Errorf("unmarshal outputs: %w", err)
	}
	outputs := make([]Output, 0, len(stored))
	for name, output := range stored {
		value := output.Value
		if output.Sensitive {
			value = nil
		}
		outputs = append(outputs, Output{
			Name:      name,
			Type:      output.Type,
			Sensitive: output.Sensitive,
			Value:     value,
		})
	}
	slices.SortFunc(outputs, func(a, b Output) int {
		return strings.Compare(a.Name, b.Name)
	})
	return outputs, nil
}

// JobOutputs returns the outputs that a build of the foundation stores, as a
// workspace build's job carries them: ordered by name, each with its type and
// its value, sensitive ones included. A build that stores none has none.
//
// It first asks auth whether the subject of ctx may apply the foundation. The
// error says that the caller is not authorized when it may not.
func JobOutputs(ctx context.Context, db database.Store, auth rbac.Authorizer, foundation database.Foundation, foundationBuildID uuid.UUID) ([]*sdkproto.FoundationOutput, error) {
	if err := authorize(ctx, auth, policy.ActionApply, foundation); err != nil {
		return nil, xerrors.Errorf("apply foundation %s: %w", foundation.ID, err)
	}
	row, err := db.GetFoundationBuildOutputsByID(ctx, foundationBuildID)
	if err != nil {
		return nil, xerrors.Errorf("get outputs of build %s: %w", foundationBuildID, err)
	}
	if row.FoundationID != foundation.ID {
		return nil, xerrors.Errorf("build %s is not a build of foundation %s", foundationBuildID, foundation.ID)
	}
	if len(row.Outputs) == 0 {
		return nil, nil
	}
	var stored map[string]storedOutput
	if err := json.Unmarshal(row.Outputs, &stored); err != nil {
		return nil, xerrors.Errorf("unmarshal outputs of build %s: %w", foundationBuildID, err)
	}
	outputs := make([]*sdkproto.FoundationOutput, 0, len(stored))
	for name, output := range stored {
		outputs = append(outputs, &sdkproto.FoundationOutput{
			Name:      name,
			Type:      output.Type,
			Sensitive: output.Sensitive,
			Value:     output.Value,
		})
	}
	slices.SortFunc(outputs, func(a, b *sdkproto.FoundationOutput) int {
		return strings.Compare(a.GetName(), b.GetName())
	})
	return outputs, nil
}

// EncodeOutputs encodes the outputs that a provisioner sent with the result
// of an Apply as a build stores them. No outputs encode as no bytes. The
// name of an output is cleaned with CleanText. It refuses with:
//   - OutputInvalidError for an output with no name, with the name of
//     another, or with a type or a value that is not JSON.
//   - OutputsTooLargeError when the encoded outputs are larger than
//     MaxOutputsBytes.
func EncodeOutputs(outputs []*sdkproto.FoundationOutput) ([]byte, error) {
	if len(outputs) == 0 {
		return nil, nil
	}
	stored := make(map[string]storedOutput, len(outputs))
	for _, output := range outputs {
		name := CleanText(output.GetName())
		if name == "" {
			return nil, OutputInvalidError{Reason: "an output has no name"}
		}
		if _, ok := stored[name]; ok {
			return nil, OutputInvalidError{Reason: "two outputs have one name"}
		}
		if !json.Valid(output.GetType()) {
			return nil, OutputInvalidError{Reason: "the type of an output is not JSON"}
		}
		if !json.Valid(output.GetValue()) {
			return nil, OutputInvalidError{Reason: "the value of an output is not JSON"}
		}
		stored[name] = storedOutput{
			Type:      output.GetType(),
			Sensitive: output.GetSensitive(),
			Value:     output.GetValue(),
		}
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return nil, xerrors.Errorf("marshal outputs: %w", err)
	}
	if len(raw) > MaxOutputsBytes {
		return nil, OutputsTooLargeError{Size: len(raw)}
	}
	return raw, nil
}

// OutputsRefusal returns why the outputs that an Apply returned are not
// stored, as the build's job and its log say it, and false when err is no
// refusal of EncodeOutputs.
func OutputsRefusal(err error) (string, bool) {
	var (
		invalid  OutputInvalidError
		tooLarge OutputsTooLargeError
	)
	switch {
	case errors.As(err, &tooLarge):
		return fmt.Sprintf("The build's outputs were not stored: they are %d bytes, and at most %d are stored.", tooLarge.Size, MaxOutputsBytes), true
	case errors.As(err, &invalid):
		return fmt.Sprintf("The build's outputs were not stored: %s.", invalid.Reason), true
	default:
		return "", false
	}
}

// DroppedOutputs returns the names of the outputs in current that next does
// not hold under the same name, type and sensitivity, in order.
func DroppedOutputs(current, next []Output) []string {
	kept := make(map[string]Output, len(next))
	for _, output := range next {
		kept[output.Name] = output
	}
	var dropped []string
	for _, output := range current {
		replacement, ok := kept[output.Name]
		if ok && replacement.Sensitive == output.Sensitive && sameJSON(replacement.Type, output.Type) {
			continue
		}
		dropped = append(dropped, output.Name)
	}
	slices.Sort(dropped)
	return dropped
}

// sameJSON compares two JSON documents by value, so that spacing and the
// order of object keys do not count. Documents that are not JSON are the
// same when their bytes are.
func sameJSON(a, b json.RawMessage) bool {
	var decodedA, decodedB any
	if json.Unmarshal(a, &decodedA) != nil || json.Unmarshal(b, &decodedB) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(decodedA, decodedB)
}

// PublishedOutputs returns the outputs that the foundation publishes, as
// Summary.PublishedOutputs does for the foundation's summary.
func PublishedOutputs(ctx context.Context, db database.Store, foundationID uuid.UUID) ([]Output, error) {
	summary, err := SummaryByID(ctx, db, foundationID)
	if err != nil {
		return nil, err
	}
	return summary.PublishedOutputs(ctx, db)
}

// PublishedOutputs returns the outputs that the API returns for the
// foundation: those of its applied build, ordered by name, without the values
// of sensitive outputs. A foundation with no applied build publishes none.
func (s Summary) PublishedOutputs(ctx context.Context, db database.Store) ([]Output, error) {
	if !s.AppliedBuildID.Valid {
		return nil, nil
	}
	row, err := db.GetFoundationBuildOutputsByID(ctx, s.AppliedBuildID.UUID)
	if err != nil {
		return nil, xerrors.Errorf("get outputs of build %s: %w", s.AppliedBuildID.UUID, err)
	}
	outputs, err := ParseOutputs(row.Outputs)
	if err != nil {
		return nil, xerrors.Errorf("parse outputs of build %s: %w", s.AppliedBuildID.UUID, err)
	}
	return outputs, nil
}

// CheckOutputsKept refuses, with a DroppedOutputsError, to move a template
// from one foundation to another when the first publishes an output that the
// second does not publish under the same name, type and sensitivity. A
// template that is detached moves to no foundation, which publishes nothing.
// A template that is attached for the first time moves from no foundation,
// and is not refused.
func CheckOutputsKept(ctx context.Context, db database.Store, from, to uuid.NullUUID) error {
	if !from.Valid {
		return nil
	}
	current, err := PublishedOutputs(ctx, db, from.UUID)
	if err != nil {
		return err
	}
	var next []Output
	if to.Valid {
		next, err = PublishedOutputs(ctx, db, to.UUID)
		if err != nil {
			return err
		}
	}
	dropped := DroppedOutputs(current, next)
	if len(dropped) > 0 {
		return DroppedOutputsError{Outputs: dropped}
	}
	return nil
}
