package terraform

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	tfjson "github.com/hashicorp/terraform-json"
	"github.com/zclconf/go-cty/cty"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/provisionersdk"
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

// suppliesSensitiveFoundationOutputs reports whether metadata gives a
// consumer build sensitive foundation outputs, which then appear in clear
// text in its plan.
func suppliesSensitiveFoundationOutputs(metadata *proto.Metadata) bool {
	if !consumesFoundation(metadata) {
		return false
	}
	return slices.ContainsFunc(metadata.GetFoundationOutputs(), (*proto.FoundationOutput).GetSensitive)
}

// redactSensitivePlanValues removes sensitive values from the JSON of a plan
// that read sensitive foundation outputs, so that the plan can leave the
// provisioner. Terraform reports sensitive values in clear text, next to
// masks that mark them sensitive, and it propagates the marks of the
// coder_foundation data source's sensitive_outputs to every value derived
// from them, such as resource attributes, other data sources' arguments and
// root outputs. Every value a mask marks sensitive becomes null, and the
// sensitive_outputs of each coder_foundation instance become an empty object.
// Public outputs stay, so the plan keeps what dynamic parameters read.
//
// Variables are left alone: they cannot reference data sources, and their
// values come from the template version rather than the foundation.
func redactSensitivePlanValues(planJSON []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(planJSON))
	dec.UseNumber()
	var plan map[string]any
	if err := dec.Decode(&plan); err != nil {
		// Decode errors can quote the input, so do not wrap them.
		return nil, xerrors.New("decode plan JSON")
	}

	if priorState, ok := plan["prior_state"].(map[string]any); ok {
		redactStateValues(priorState["values"])
	}
	redactStateValues(plan["planned_values"])
	for _, key := range []string{"resource_changes", "resource_drift"} {
		changes, _ := plan[key].([]any)
		for _, change := range changes {
			redactResourceChange(change)
		}
	}
	deferred, _ := plan["deferred_changes"].([]any)
	for _, change := range deferred {
		if change, ok := change.(map[string]any); ok {
			redactResourceChange(change["resource_change"])
		}
	}
	if outputChanges, ok := plan["output_changes"].(map[string]any); ok {
		for _, change := range outputChanges {
			if change, ok := change.(map[string]any); ok {
				redactMasked(change, "before", "before_sensitive", false)
				redactMasked(change, "after", "after_sensitive", false)
			}
		}
	}
	invocations, _ := plan["action_invocations"].([]any)
	for _, invocation := range invocations {
		if invocation, ok := invocation.(map[string]any); ok {
			redactMasked(invocation, "config_values", "config_sensitive", false)
		}
	}

	redacted, err := json.Marshal(plan)
	if err != nil {
		return nil, xerrors.New("encode plan JSON")
	}
	return redacted, nil
}

// redactStateValues redacts the outputs and resources of a state
// representation, such as a plan's prior_state values or planned_values.
func redactStateValues(v any) {
	values, ok := v.(map[string]any)
	if !ok {
		return
	}
	if outputs, ok := values["outputs"].(map[string]any); ok {
		for _, output := range outputs {
			output, ok := output.(map[string]any)
			if !ok {
				continue
			}
			if sensitive, _ := output["sensitive"].(bool); !sensitive {
				continue
			}
			if _, ok := output["value"]; ok {
				output["value"] = nil
			}
		}
	}
	redactStateModule(values["root_module"])
}

func redactStateModule(v any) {
	module, ok := v.(map[string]any)
	if !ok {
		return
	}
	resources, _ := module["resources"].([]any)
	for _, resource := range resources {
		if resource, ok := resource.(map[string]any); ok {
			redactMasked(resource, "values", "sensitive_values", isFoundationDataSource(resource))
		}
	}
	children, _ := module["child_modules"].([]any)
	for _, child := range children {
		redactStateModule(child)
	}
}

func redactResourceChange(v any) {
	resourceChange, ok := v.(map[string]any)
	if !ok {
		return
	}
	change, ok := resourceChange["change"].(map[string]any)
	if !ok {
		return
	}
	foundation := isFoundationDataSource(resourceChange)
	redactMasked(change, "before", "before_sensitive", foundation)
	redactMasked(change, "after", "after_sensitive", foundation)
}

// isFoundationDataSource reports whether a resource of a plan, in state or
// change representation, is an instance of the coder_foundation data source.
func isFoundationDataSource(resource map[string]any) bool {
	return resource["mode"] == "data" && resource["type"] == "coder_foundation"
}

// redactMasked redacts the value at valueKey of object with the mask at
// maskKey. For a coder_foundation instance, known sensitive_outputs become an
// empty object; unknown ones are absent or null and stay as they are.
func redactMasked(object map[string]any, valueKey, maskKey string, foundation bool) {
	value, ok := object[valueKey]
	if !ok {
		return
	}
	attributes, _ := value.(map[string]any)
	knownSensitiveOutputs := foundation && attributes != nil && attributes["sensitive_outputs"] != nil
	value = redactSensitive(value, object[maskKey])
	if attributes, ok := value.(map[string]any); ok && knownSensitiveOutputs {
		attributes["sensitive_outputs"] = map[string]any{}
	}
	object[valueKey] = value
}

// redactSensitive returns value with every part that mask marks sensitive
// replaced by null. A mask is true for a wholly sensitive value, or an object
// or array of masks for the attributes or elements of value.
func redactSensitive(value, mask any) any {
	switch mask := mask.(type) {
	case bool:
		if mask {
			return nil
		}
	case map[string]any:
		if object, ok := value.(map[string]any); ok {
			for key, elemMask := range mask {
				if elem, ok := object[key]; ok {
					object[key] = redactSensitive(elem, elemMask)
				}
			}
		}
	case []any:
		if list, ok := value.([]any); ok {
			for i := range min(len(list), len(mask)) {
				list[i] = redactSensitive(list[i], mask[i])
			}
		}
	}
	return value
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

// foundationPlanResult summarizes the plan of a foundation build for
// transition and checks the size of its known outputs. rawPlan is the JSON of
// plan from `terraform show`, and state is the Terraform state file the plan
// starts from. A destroy plan deletes every output, so it reports no type or
// sensitivity changes and its outputs are not checked. Errors never include
// values.
func foundationPlanResult(plan *tfjson.Plan, rawPlan, state []byte, transition proto.WorkspaceTransition) (*proto.FoundationPlanSummary, error) {
	if transition == proto.WorkspaceTransition_DESTROY {
		return foundationPlanSummary(plan, nil), nil
	}
	prior, err := priorStateOutputs(state)
	if err != nil {
		return nil, err
	}
	var planned plannedOutputsJSON
	if err := json.Unmarshal(rawPlan, &planned); err != nil {
		// Decode errors can quote the input, so do not wrap them.
		return nil, xerrors.New("decode the planned outputs")
	}
	if err := checkFoundationOutputsSize(plan, planned); err != nil {
		return nil, err
	}
	return foundationPlanSummary(plan, prior), nil
}

// priorStateOutput is a root output as recorded in the Terraform state file
// that a plan starts from.
type priorStateOutput struct {
	// Type is cty.NilType when the state records no type.
	Type      cty.Type `json:"type"`
	Sensitive bool     `json:"sensitive"`
}

// priorStateOutputs decodes the root outputs of the Terraform state file that
// a plan starts from, which is the state of the foundation's last Apply. An
// empty state, as before the first Apply, has no outputs. Errors never
// include values.
//
// The prior_state of the plan JSON cannot replace the state file: during the
// plan, Terraform writes every output value it knows into that refreshed
// state with its new type and the sensitivity of the new configuration, and
// adds new outputs to it. Only the state file still describes the outputs
// that consumers read today.
func priorStateOutputs(state []byte) (map[string]priorStateOutput, error) {
	if len(state) == 0 {
		return map[string]priorStateOutput{}, nil
	}
	var file struct {
		Outputs map[string]priorStateOutput `json:"outputs"`
	}
	if err := json.Unmarshal(state, &file); err != nil {
		// Decode errors can quote the input, so do not wrap them.
		return nil, xerrors.New("decode the outputs of the Terraform state")
	}
	if file.Outputs == nil {
		return map[string]priorStateOutput{}, nil
	}
	return file.Outputs, nil
}

// foundationPlanSummary summarizes a plan for a foundation build without any
// values: raw plan JSON holds sensitive values in clear text. prior holds the
// root outputs of the state the plan starts from, as priorStateOutputs
// decodes them.
//
// Resource changes leave out no-op entries, which list every unchanged
// resource, and deferred data source reads, which change no infrastructure.
// No-op changes that import a resource are kept, since importing changes the
// state. Output changes keep every root output, including unchanged ones, so
// reviewers see the whole output contract and its sensitivity. Outputs in
// prior that the plan keeps report whether their type or sensitivity
// changes, which breaks consumers; new and deleted outputs report neither.
func foundationPlanSummary(plan *tfjson.Plan, prior map[string]priorStateOutput) *proto.FoundationPlanSummary {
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
		outputChange := &proto.FoundationPlanSummary_OutputChange{
			Name:         name,
			Actions:      planActions(change.Actions),
			AfterUnknown: containsTrue(change.AfterUnknown),
			Sensitive:    containsTrue(change.AfterSensitive) || containsTrue(change.BeforeSensitive),
		}
		if before, ok := prior[name]; ok && !change.Actions.Delete() {
			after := plannedOutputType(plan, name)
			outputChange.TypeChanged = before.Type != cty.NilType && after != cty.NilType &&
				!before.Type.Equals(after)
			outputChange.SensitivityChanged = before.Sensitive != plannedOutputSensitive(plan, name)
		}
		summary.OutputChanges = append(summary.OutputChanges, outputChange)
	}
	return summary
}

// plannedOutputType returns the type of a root output's value after the plan,
// or cty.NilType when the value is not wholly known: Terraform reports types
// only for known values.
func plannedOutputType(plan *tfjson.Plan, name string) cty.Type {
	if change := plan.OutputChanges[name]; change == nil || containsTrue(change.AfterUnknown) {
		return cty.NilType
	}
	if plan.PlannedValues == nil || plan.PlannedValues.Outputs[name] == nil {
		return cty.NilType
	}
	return plan.PlannedValues.Outputs[name].Type
}

// plannedOutputSensitive reports whether a root output is sensitive once the
// plan is applied. Apply records the sensitivity of the configuration in the
// state. The plan's planned_values and output_changes cannot tell: they mark
// an output sensitive when either the prior state or the configuration does,
// so they only serve when the configuration does not list the output.
func plannedOutputSensitive(plan *tfjson.Plan, name string) bool {
	if plan.Config != nil && plan.Config.RootModule != nil {
		if output := plan.Config.RootModule.Outputs[name]; output != nil {
			return output.Sensitive
		}
	}
	if plan.PlannedValues != nil && plan.PlannedValues.Outputs[name] != nil {
		return plan.PlannedValues.Outputs[name].Sensitive
	}
	return false
}

// plannedOutputsJSON is the part of `terraform show -json` output for a plan
// that holds the planned root outputs. Values and types stay raw JSON, as in
// stateOutputsJSON, so they encode exactly as the outputs of the Apply will.
// Terraform omits both for a value that is not wholly known.
type plannedOutputsJSON struct {
	PlannedValues *struct {
		Outputs map[string]struct {
			Value json.RawMessage `json:"value"`
			Type  json.RawMessage `json:"type"`
		} `json:"outputs"`
	} `json:"planned_values"`
}

// checkFoundationOutputsSize fails a foundation plan whose known root outputs
// exceed provisionersdk.FoundationMaxOutputsSize once encoded as
// CODER_FOUNDATION_OUTPUTS, the encoding coderd checks when an Apply
// publishes them. plan and planned decode the same plan JSON. Outputs whose
// values are not known until Apply are not counted, and neither are null
// outputs, which Terraform does not record in the state. Errors never include
// values.
func checkFoundationOutputsSize(plan *tfjson.Plan, planned plannedOutputsJSON) error {
	if planned.PlannedValues == nil {
		return nil
	}
	outputs := make([]*proto.FoundationOutput, 0, len(planned.PlannedValues.Outputs))
	for name, output := range planned.PlannedValues.Outputs {
		change := plan.OutputChanges[name]
		if change != nil && (change.Actions.Delete() || containsTrue(change.AfterUnknown)) {
			continue
		}
		if len(output.Type) == 0 || string(output.Type) == "null" ||
			len(output.Value) == 0 || string(output.Value) == "null" {
			continue
		}
		outputs = append(outputs, &proto.FoundationOutput{
			Name:      name,
			Value:     output.Value,
			Type:      output.Type,
			Sensitive: plannedOutputSensitive(plan, name),
		})
	}
	encoded, err := encodeFoundationOutputs(outputs)
	if err != nil {
		return xerrors.Errorf("encode planned outputs: %w", err)
	}
	if len(encoded) <= provisionersdk.FoundationMaxOutputsSize {
		return nil
	}
	return xerrors.Errorf(
		"the foundation's outputs take %d bytes encoded, which exceeds the limit of %d bytes (64 KiB) without counting outputs whose values are not known until apply; reduce the size of the foundation's outputs",
		len(encoded), provisionersdk.FoundationMaxOutputsSize,
	)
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
	// It is never set for a foundation build, whose kill context only ends
	// after Terraform has exited.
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
