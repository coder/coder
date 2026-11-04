package foundation

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// OutputMetadata is the type and sensitivity of one root output. Snapshots
// store it in output_metadata as a JSON object keyed by output name.
type OutputMetadata struct {
	// Type is the Terraform type, JSON encoded.
	Type      json.RawMessage `json:"type"`
	Sensitive bool            `json:"sensitive"`
}

// PublicOutputs lists a snapshot's outputs by name from its output metadata
// and public values. public_values holds the JSON encoded value of every
// output that is not sensitive, keyed by output name. Sensitive outputs are
// listed without a value, even if public_values has one.
func PublicOutputs(publicValues, outputMetadata json.RawMessage) ([]codersdk.FoundationOutput, error) {
	var metadata map[string]OutputMetadata
	if err := json.Unmarshal(outputMetadata, &metadata); err != nil {
		return nil, xerrors.Errorf("decode output metadata: %w", err)
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(publicValues, &values); err != nil {
		return nil, xerrors.Errorf("decode public values: %w", err)
	}

	outputs := make([]codersdk.FoundationOutput, 0, len(metadata))
	for name, meta := range metadata {
		output := codersdk.FoundationOutput{
			Name:      name,
			Type:      meta.Type,
			Sensitive: meta.Sensitive,
		}
		if !meta.Sensitive {
			output.Value = values[name]
		}
		outputs = append(outputs, output)
	}
	slices.SortFunc(outputs, func(a, b codersdk.FoundationOutput) int {
		return strings.Compare(a.Name, b.Name)
	})
	return outputs, nil
}

// MaxOutputsSize is the largest size, in bytes, of a foundation's encoded
// outputs. Provisioners pass every output to Terraform in one environment
// variable, CODER_FOUNDATION_OUTPUTS, and Linux limits a single environment
// string to 128 KiB. The Terraform provisioner checks known values against the
// same limit at Plan.
const MaxOutputsSize = provisionersdk.FoundationMaxOutputsSize

// Snapshot holds an Apply's root outputs encoded for an output snapshot.
type Snapshot struct {
	// PublicValues is a JSON object of the values of the outputs that are
	// not sensitive, keyed by output name.
	PublicValues json.RawMessage
	// SensitiveValues is a JSON object of the values of the sensitive
	// outputs, keyed by output name.
	SensitiveValues []byte
	// OutputMetadata is a JSON object of every output's OutputMetadata,
	// keyed by output name.
	OutputMetadata json.RawMessage
}

// OutputsError explains why an Apply's outputs cannot be published.
type OutputsError struct {
	Reason string
}

func (e *OutputsError) Error() string {
	return e.Reason
}

// IsOutputsError reports whether err rejects the outputs of an Apply.
func IsOutputsError(err error) bool {
	var outputsErr *OutputsError
	return errors.As(err, &outputsErr)
}

// encodedOutput is one entry of the JSON object that provisioners pass to
// Terraform as CODER_FOUNDATION_OUTPUTS, keyed by output name.
type encodedOutput struct {
	Value     json.RawMessage `json:"value"`
	Type      json.RawMessage `json:"type"`
	Sensitive bool            `json:"sensitive"`
}

// EncodeSnapshot validates the root outputs of an Apply and encodes them for
// an output snapshot. Values and types must be JSON, and every output needs a
// unique name and a type; an output without a value is null. It returns an
// OutputsError when the outputs are invalid or their encoding as
// CODER_FOUNDATION_OUTPUTS exceeds MaxOutputsSize.
func EncodeSnapshot(outputs []*sdkproto.FoundationOutput) (Snapshot, error) {
	encoded := make(map[string]encodedOutput, len(outputs))
	publicValues := map[string]json.RawMessage{}
	sensitiveValues := map[string]json.RawMessage{}
	metadata := make(map[string]OutputMetadata, len(outputs))
	for _, output := range outputs {
		name := output.GetName()
		if name == "" {
			return Snapshot{}, &OutputsError{Reason: "an output has no name"}
		}
		if _, ok := encoded[name]; ok {
			return Snapshot{}, &OutputsError{Reason: fmt.Sprintf("output %q is reported more than once", name)}
		}
		value := json.RawMessage(output.GetValue())
		if len(value) == 0 {
			value = json.RawMessage("null")
		}
		if !json.Valid(value) {
			return Snapshot{}, &OutputsError{Reason: fmt.Sprintf("output %q has a value that is not JSON", name)}
		}
		outputType := json.RawMessage(output.GetType())
		if !json.Valid(outputType) || string(outputType) == "null" {
			return Snapshot{}, &OutputsError{Reason: fmt.Sprintf("output %q has no valid type", name)}
		}

		encoded[name] = encodedOutput{
			Value:     value,
			Type:      outputType,
			Sensitive: output.GetSensitive(),
		}
		metadata[name] = OutputMetadata{
			Type:      outputType,
			Sensitive: output.GetSensitive(),
		}
		if output.GetSensitive() {
			sensitiveValues[name] = value
		} else {
			publicValues[name] = value
		}
	}

	env, err := json.Marshal(encoded)
	if err != nil {
		return Snapshot{}, xerrors.Errorf("encode outputs: %w", err)
	}
	if len(env) > MaxOutputsSize {
		return Snapshot{}, &OutputsError{Reason: fmt.Sprintf(
			"the outputs take %d bytes encoded, which exceeds the limit of %d bytes (64 KiB)",
			len(env), MaxOutputsSize,
		)}
	}

	var snapshot Snapshot
	snapshot.PublicValues, err = json.Marshal(publicValues)
	if err != nil {
		return Snapshot{}, xerrors.Errorf("encode public values: %w", err)
	}
	snapshot.SensitiveValues, err = json.Marshal(sensitiveValues)
	if err != nil {
		return Snapshot{}, xerrors.Errorf("encode sensitive values: %w", err)
	}
	snapshot.OutputMetadata, err = json.Marshal(metadata)
	if err != nil {
		return Snapshot{}, xerrors.Errorf("encode output metadata: %w", err)
	}
	return snapshot, nil
}

// DecodeSnapshot lists every output of a snapshot, sensitive or not, with its
// value, type and sensitivity, sorted by name. It is the inverse of
// EncodeSnapshot, and its result is what provisioners receive. An output
// without a stored value is null. Errors never include output values.
func DecodeSnapshot(snapshot Snapshot) ([]*sdkproto.FoundationOutput, error) {
	var metadata map[string]OutputMetadata
	if err := json.Unmarshal(snapshot.OutputMetadata, &metadata); err != nil {
		return nil, xerrors.Errorf("decode output metadata: %w", err)
	}
	var publicValues map[string]json.RawMessage
	if err := json.Unmarshal(snapshot.PublicValues, &publicValues); err != nil {
		return nil, xerrors.New("decode public values: the stored values are not a JSON object")
	}
	var sensitiveValues map[string]json.RawMessage
	if err := json.Unmarshal(snapshot.SensitiveValues, &sensitiveValues); err != nil {
		return nil, xerrors.New("decode sensitive values: the stored values are not a JSON object")
	}

	outputs := make([]*sdkproto.FoundationOutput, 0, len(metadata))
	for name, meta := range metadata {
		values := publicValues
		if meta.Sensitive {
			values = sensitiveValues
		}
		value, ok := values[name]
		if !ok || len(value) == 0 {
			value = json.RawMessage("null")
		}
		outputs = append(outputs, &sdkproto.FoundationOutput{
			Name:      name,
			Value:     value,
			Type:      meta.Type,
			Sensitive: meta.Sensitive,
		})
	}
	slices.SortFunc(outputs, func(a, b *sdkproto.FoundationOutput) int {
		return strings.Compare(a.GetName(), b.GetName())
	})
	return outputs, nil
}
