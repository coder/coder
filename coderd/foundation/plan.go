package foundation

import (
	"github.com/coder/coder/v2/codersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// PlanSummaryFromProto converts the plan summary a provisioner reports into
// the shape stored in foundation_builds.plan_summary. A nil summary converts
// to an empty one.
func PlanSummaryFromProto(summary *sdkproto.FoundationPlanSummary) codersdk.FoundationPlanSummary {
	converted := codersdk.FoundationPlanSummary{
		ResourceChanges: make([]codersdk.FoundationResourceChange, 0, len(summary.GetResourceChanges())),
		OutputChanges:   make([]codersdk.FoundationOutputChange, 0, len(summary.GetOutputChanges())),
	}
	for _, change := range summary.GetResourceChanges() {
		converted.ResourceChanges = append(converted.ResourceChanges, codersdk.FoundationResourceChange{
			Address: change.GetAddress(),
			Actions: nonNilStrings(change.GetActions()),
		})
	}
	for _, change := range summary.GetOutputChanges() {
		converted.OutputChanges = append(converted.OutputChanges, codersdk.FoundationOutputChange{
			Name:               change.GetName(),
			Actions:            nonNilStrings(change.GetActions()),
			AfterUnknown:       change.GetAfterUnknown(),
			Sensitive:          change.GetSensitive(),
			TypeChanged:        change.GetTypeChanged(),
			SensitivityChanged: change.GetSensitivityChanged(),
		})
	}
	return converted
}

// PlanSummaryToProto converts a stored plan summary for a provisioner, which
// compares it with the plan of the Apply that the summary was reviewed for.
func PlanSummaryToProto(summary codersdk.FoundationPlanSummary) *sdkproto.FoundationPlanSummary {
	converted := &sdkproto.FoundationPlanSummary{
		ResourceChanges: make([]*sdkproto.FoundationPlanSummary_ResourceChange, 0, len(summary.ResourceChanges)),
		OutputChanges:   make([]*sdkproto.FoundationPlanSummary_OutputChange, 0, len(summary.OutputChanges)),
	}
	for _, change := range summary.ResourceChanges {
		converted.ResourceChanges = append(converted.ResourceChanges, &sdkproto.FoundationPlanSummary_ResourceChange{
			Address: change.Address,
			Actions: change.Actions,
		})
	}
	for _, change := range summary.OutputChanges {
		converted.OutputChanges = append(converted.OutputChanges, &sdkproto.FoundationPlanSummary_OutputChange{
			Name:               change.Name,
			Actions:            change.Actions,
			AfterUnknown:       change.AfterUnknown,
			Sensitive:          change.Sensitive,
			TypeChanged:        change.TypeChanged,
			SensitivityChanged: change.SensitivityChanged,
		})
	}
	return converted
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
