package terraform

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	tfjson "github.com/hashicorp/terraform-json"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/provisionersdk/proto"
)

// Environment variables that the coder_foundation data source of the Coder
// Terraform provider reads. Empty values mean no foundation applies.
const (
	foundationIDEnv          = "CODER_FOUNDATION_ID"
	foundationNameEnv        = "CODER_FOUNDATION_NAME"
	foundationTemplateIDsEnv = "CODER_FOUNDATION_TEMPLATE_IDS"
	foundationSnapshotIDEnv  = "CODER_FOUNDATION_SNAPSHOT_ID"
	foundationOutputsEnv     = "CODER_FOUNDATION_OUTPUTS"
)

// maxEnvStringSize is the Linux limit (MAX_ARG_STRLEN) on the length of one
// environment string, `KEY=VALUE` plus its terminating NUL byte. Terraform
// fails to start when a single string exceeds it.
const maxEnvStringSize = 128 << 10

// isFoundationBuild reports whether metadata describes a foundation's own
// Plan, Apply or Destroy. coderd sends such builds the foundation's identity
// but no workspace or template context, and never an output snapshot, so the
// metadata must reach the provisioner without those fields. Template imports
// always set template_version_id, workspace builds always set workspace_id,
// dry runs set the owner groups, and all of them receive a snapshot when a
// foundation is attached.
func isFoundationBuild(metadata *proto.Metadata) bool {
	return metadata.GetFoundationId() != "" &&
		metadata.GetFoundationSnapshotId() == "" &&
		len(metadata.GetFoundationOutputs()) == 0 &&
		metadata.GetWorkspaceId() == "" &&
		metadata.GetWorkspaceBuildId() == "" &&
		metadata.GetWorkspaceName() == "" &&
		metadata.GetWorkspaceOwner() == "" &&
		len(metadata.GetWorkspaceOwnerGroups()) == 0 &&
		metadata.GetTemplateId() == "" &&
		metadata.GetTemplateVersionId() == ""
}

// consumesFoundation reports whether metadata describes a workspace build,
// template import or dry run that reads the outputs of an attached
// foundation.
func consumesFoundation(metadata *proto.Metadata) bool {
	if isFoundationBuild(metadata) {
		return false
	}
	return metadata.GetFoundationId() != "" || metadata.GetFoundationSnapshotId() != ""
}

// foundationEnvOutput is one entry of CODER_FOUNDATION_OUTPUTS, keyed by
// output name. Value and Type use the JSON encodings of `terraform show
// -json`, which the provider decodes with go-cty.
type foundationEnvOutput struct {
	Value     json.RawMessage `json:"value"`
	Type      json.RawMessage `json:"type"`
	Sensitive bool            `json:"sensitive"`
}

// foundationEnv returns the CODER_FOUNDATION_* environment variables for a
// build. Every variable is set, with empty values when no foundation applies,
// so the provider reports no foundation. The result contains secrets and must
// never be logged.
func foundationEnv(metadata *proto.Metadata) ([]string, error) {
	templateIDs := metadata.GetFoundationTemplateIds()
	if templateIDs == nil {
		templateIDs = []string{}
	}
	templateIDsJSON, err := json.Marshal(templateIDs)
	if err != nil {
		return nil, xerrors.Errorf("marshal foundation template ids: %w", err)
	}
	outputs, err := encodeFoundationOutputs(metadata.GetFoundationOutputs())
	if err != nil {
		return nil, err
	}
	outputsEnv := foundationOutputsEnv + "=" + string(outputs)
	if len(outputsEnv) >= maxEnvStringSize {
		return nil, xerrors.Errorf(
			"foundation outputs take %d bytes in %s, which exceeds the limit of %d bytes (128 KiB) for one environment variable; reduce the size of the foundation's outputs",
			len(outputsEnv), foundationOutputsEnv, maxEnvStringSize-1,
		)
	}
	return []string{
		foundationIDEnv + "=" + metadata.GetFoundationId(),
		foundationNameEnv + "=" + metadata.GetFoundationName(),
		foundationTemplateIDsEnv + "=" + string(templateIDsJSON),
		foundationSnapshotIDEnv + "=" + metadata.GetFoundationSnapshotId(),
		outputsEnv,
	}, nil
}

// encodeFoundationOutputs encodes outputs as the JSON object the provider
// decodes from CODER_FOUNDATION_OUTPUTS. An output without a value is null.
// Errors name the offending output but never include values.
func encodeFoundationOutputs(outputs []*proto.FoundationOutput) ([]byte, error) {
	encoded := make(map[string]foundationEnvOutput, len(outputs))
	for _, output := range outputs {
		name := output.GetName()
		if name == "" {
			return nil, xerrors.New("a foundation output has no name")
		}
		if _, ok := encoded[name]; ok {
			return nil, xerrors.Errorf("foundation output %q is supplied more than once", name)
		}
		value := json.RawMessage(output.GetValue())
		if len(value) == 0 {
			value = json.RawMessage("null")
		}
		if !json.Valid(value) {
			return nil, xerrors.Errorf("foundation output %q has a value that is not JSON", name)
		}
		outputType := json.RawMessage(output.GetType())
		if !json.Valid(outputType) || string(outputType) == "null" {
			return nil, xerrors.Errorf("foundation output %q has no valid type", name)
		}
		encoded[name] = foundationEnvOutput{
			Value:     value,
			Type:      outputType,
			Sensitive: output.GetSensitive(),
		}
	}
	data, err := json.Marshal(encoded)
	if err != nil {
		// Marshal errors can quote the input, so do not wrap them.
		return nil, xerrors.New("encode foundation outputs")
	}
	return data, nil
}

// foundationPlanSummary summarizes a plan for a foundation build without any
// values: raw plan JSON holds sensitive values in clear text.
//
// Resource changes leave out no-op entries, which list every unchanged
// resource, and deferred data source reads, which change no infrastructure.
// No-op changes that import a resource are kept, since importing changes the
// state. Output changes keep every root output, including unchanged ones, so
// reviewers see the whole output contract and its sensitivity.
func foundationPlanSummary(plan *tfjson.Plan) *proto.FoundationPlanSummary {
	summary := &proto.FoundationPlanSummary{
		ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{},
		OutputChanges:   []*proto.FoundationPlanSummary_OutputChange{},
	}
	if plan == nil {
		return summary
	}
	for _, change := range plan.ResourceChanges {
		if change == nil || change.Change == nil {
			continue
		}
		actions := planActions(change.Change.Actions)
		imports := change.Change.Importing != nil
		if !imports && (slices.Equal(actions, []string{string(tfjson.ActionNoop)}) ||
			slices.Equal(actions, []string{string(tfjson.ActionRead)})) {
			continue
		}
		address := change.Address
		if change.DeposedKey != "" {
			address = fmt.Sprintf("%s (deposed object %s)", address, change.DeposedKey)
		}
		summary.ResourceChanges = append(summary.ResourceChanges, &proto.FoundationPlanSummary_ResourceChange{
			Address: address,
			Actions: actions,
		})
	}

	names := make([]string, 0, len(plan.OutputChanges))
	for name, change := range plan.OutputChanges {
		if change != nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		change := plan.OutputChanges[name]
		summary.OutputChanges = append(summary.OutputChanges, &proto.FoundationPlanSummary_OutputChange{
			Name:         name,
			Actions:      planActions(change.Actions),
			AfterUnknown: containsTrue(change.AfterUnknown),
			Sensitive:    containsTrue(change.AfterSensitive) || containsTrue(change.BeforeSensitive),
		})
	}
	return summary
}

func planActions(actions tfjson.Actions) []string {
	converted := make([]string, 0, len(actions))
	for _, action := range actions {
		converted = append(converted, string(action))
	}
	return converted
}

// containsTrue reports whether v, a value of a plan's after_unknown,
// after_sensitive or before_sensitive field, is true or has a true leaf.
// Those fields are true for a wholly unknown or sensitive value, and objects
// or arrays with true leaves for partially unknown or sensitive values.
func containsTrue(v any) bool {
	switch v := v.(type) {
	case bool:
		return v
	case map[string]any:
		for _, elem := range v {
			if containsTrue(elem) {
				return true
			}
		}
	case []any:
		for _, elem := range v {
			if containsTrue(elem) {
				return true
			}
		}
	}
	return false
}

// stateOutputsJSON is the part of `terraform show -json` output for a state
// that holds the root outputs. Values and types stay raw JSON so they pass
// through unchanged, including large numbers.
type stateOutputsJSON struct {
	Values *struct {
		Outputs map[string]struct {
			Sensitive bool            `json:"sensitive"`
			Value     json.RawMessage `json:"value"`
			Type      json.RawMessage `json:"type"`
		} `json:"outputs"`
	} `json:"values"`
}

// foundationOutputs lists the root outputs of a state, sorted by name. Values
// of sensitive outputs are secrets and must never be logged.
func foundationOutputs(state stateOutputsJSON) ([]*proto.FoundationOutput, error) {
	if state.Values == nil {
		return []*proto.FoundationOutput{}, nil
	}
	outputs := make([]*proto.FoundationOutput, 0, len(state.Values.Outputs))
	for name, output := range state.Values.Outputs {
		if len(output.Type) == 0 || string(output.Type) == "null" {
			return nil, xerrors.Errorf("output %q has no type in the Terraform state", name)
		}
		value := output.Value
		if len(value) == 0 {
			value = json.RawMessage("null")
		}
		outputs = append(outputs, &proto.FoundationOutput{
			Name:      name,
			Value:     value,
			Type:      output.Type,
			Sensitive: output.Sensitive,
		})
	}
	slices.SortFunc(outputs, func(a, b *proto.FoundationOutput) int {
		return strings.Compare(a.GetName(), b.GetName())
	})
	return outputs, nil
}

// applyExit describes how a `terraform apply` ended.
type applyExit struct {
	// err is the error from running Terraform. It is nil when Terraform
	// exited with status 0.
	err error
	// canceled is true when the graceful context ended, which interrupts
	// Terraform, or kills it on Windows.
	canceled bool
	// killed is true when the kill context ended, which interrupts Terraform
	// a second time and then kills it. Terraform exits on a second interrupt
	// without waiting for operations in progress, so its state may be stale.
	killed bool
}

// exitedNormally reports whether Terraform ran to completion on its own on
// the given GOOS: it exited with status 0, or with status 1 for an ordinary
// failure, including a failure caused by a graceful interrupt. Exit status 2
// is a Go panic, and signals, kills and exec errors mean Terraform may not
// have written its state.
func (e applyExit) exitedNormally(goos string) bool {
	if e.killed {
		return false
	}
	// Windows has no interrupts, so cancellation kills Terraform, and a
	// killed process exits with status 1.
	if e.canceled && goos == "windows" {
		return false
	}
	if e.err == nil {
		return true
	}
	var exitErr *exec.ExitError
	if !errors.As(e.err, &exitErr) {
		return false
	}
	return exitErr.ExitCode() == 1
}

// stateIsAuthoritative reports whether state is the state Terraform left
// behind after an apply that ran to completion on its own, so that it can
// replace the stored state.
func stateIsAuthoritative(exit applyExit, goos string, state []byte) bool {
	return exit.exitedNormally(goos) && isTerraformState(state)
}

// isTerraformState reports whether data is a Terraform state file. Terraform
// writes state as a JSON object with a positive format version, a lineage
// and a list of resources.
func isTerraformState(data []byte) bool {
	var state struct {
		Version   int               `json:"version"`
		Lineage   string            `json:"lineage"`
		Resources []json.RawMessage `json:"resources"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return false
	}
	return state.Version > 0 && state.Lineage != ""
}

// foundationPlanFailureMessage explains, after Terraform's diagnostics, that a
// failed plan read the outputs of a foundation and how to fix a mismatch. It
// contains no output values.
func foundationPlanFailureMessage(metadata *proto.Metadata) string {
	name := metadata.GetFoundationName()
	if name == "" {
		name = metadata.GetFoundationId()
	}
	if snapshotID := metadata.GetFoundationSnapshotId(); snapshotID != "" {
		return fmt.Sprintf(
			"This build reads outputs from foundation %q (snapshot %s). If the errors above involve coder_foundation, apply the foundation to publish the outputs the template expects, or update the template.",
			name, snapshotID,
		)
	}
	return fmt.Sprintf(
		"This build is attached to foundation %q, which has no outputs yet. If the errors above involve coder_foundation, apply the foundation to publish its outputs, or update the template.",
		name,
	)
}
