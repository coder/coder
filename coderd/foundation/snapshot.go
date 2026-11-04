package foundation

import (
	"encoding/json"
	"slices"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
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
