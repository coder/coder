package main

import (
	"slices"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/modelcaps"
	"github.com/coder/coder/v2/codersdk"
)

// upstreamReasoningOption is one way models.dev says a model's reasoning can
// be set: "effort" lists level names, "budget_tokens" gives a token range, and
// "toggle" says reasoning can be turned off.
type upstreamReasoningOption struct {
	Type   string   `json:"type"`
	Values []string `json:"values"`
	Min    *int64   `json:"min"`
	Max    *int64   `json:"max"`
}

// buildCapabilities converts the upstream reasoning fields into the model
// capability catalog for the configured providers. A model with no reasoning
// field gets no row. A provider with no row is an error, so an upstream
// schema change does not ship an empty catalog.
func buildCapabilities(upstream map[string]upstreamProvider, providerIDs []string) (modelcaps.Catalog, error) {
	catalog := make(modelcaps.Catalog, len(providerIDs))
	for _, providerID := range providerIDs {
		rows := make(map[string]modelcaps.Capabilities)
		for modelID, m := range upstream[providerID].Models {
			if m.Reasoning == nil {
				continue
			}
			var capabilities modelcaps.Capabilities
			if *m.Reasoning {
				var err error
				capabilities, err = reasoningCapabilities(m.ReasoningOptions)
				if err != nil {
					return nil, xerrors.Errorf("%s/%s: %w", providerID, modelID, err)
				}
			}
			// Lookups ignore case, so two IDs that differ only in case would
			// share one row.
			key := strings.ToLower(modelID)
			if _, ok := rows[key]; ok {
				return nil, xerrors.Errorf("%s/%s: model ID differs from another only in case", providerID, modelID)
			}
			rows[key] = capabilities
		}
		if len(rows) == 0 {
			return nil, xerrors.Errorf("provider %q has no model with a reasoning field; upstream schema may have changed", providerID)
		}
		catalog[database.AIProviderType(providerID)] = rows
	}
	return catalog, nil
}

// reasoningCapabilities converts the reasoning options of a model that
// reasons. Level names win over a token budget: Coder sends a level by name
// when the model takes one.
func reasoningCapabilities(options []upstreamReasoningOption) (modelcaps.Capabilities, error) {
	var (
		named  []string
		budget *upstreamReasoningOption
		toggle bool
	)
	for _, option := range options {
		switch option.Type {
		case "effort":
			named = append(named, option.Values...)
		case "budget_tokens":
			budget = &option
		case "toggle":
			toggle = true
		default:
			return modelcaps.Capabilities{}, xerrors.Errorf("unknown reasoning option type %q", option.Type)
		}
	}

	capabilities := modelcaps.Capabilities{Reasoning: true}
	scale := codersdk.ChatModelReasoningEffortValues()
	for _, effort := range named {
		if !slices.Contains(scale, effort) {
			return modelcaps.Capabilities{}, xerrors.Errorf("reasoning effort %q is not one of %v", effort, scale)
		}
	}
	switch {
	case len(named) > 0:
		if toggle {
			named = append(named, codersdk.ChatModelReasoningEffortNone)
		}
		capabilities.ReasoningEfforts = slices.DeleteFunc(scale, func(effort string) bool {
			return !slices.Contains(named, effort)
		})
	case budget != nil && toggle:
		capabilities.ThinkingBudget = &modelcaps.TokenRange{Max: ptr.NilToEmpty(budget.Max)}
	case budget != nil && budget.Min != nil:
		// A budget with no minimum and no toggle is left out: nothing says
		// whether the model can turn thinking off.
		capabilities.ThinkingBudget = &modelcaps.TokenRange{Min: *budget.Min, Max: ptr.NilToEmpty(budget.Max)}
	}
	return capabilities, nil
}
