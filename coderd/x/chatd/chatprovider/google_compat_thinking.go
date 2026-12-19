package chatprovider

import (
	"strings"

	"charm.land/fantasy"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"

	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
)

// applyGoogleCompatThinkingConfig states the call's reasoning effort a second
// time as a Google thinking_config, for Gemini models that reason.
// Google's OpenAI-compatible endpoint never emits thought text unless
// include_thoughts is requested through thinking_config, and it rejects a
// request carrying both fields. Only AI Gateway knows the upstream: it
// forwards extra_body to Google alone and drops reasoning_effort there, so
// other upstreams still receive the effort.
func applyGoogleCompatThinkingConfig(
	model modelReasoning,
	options fantasy.ProviderOptions,
	config codersdk.ChatModelCallConfig,
	effort *string,
) fantasy.ProviderOptions {
	var pinned *codersdk.ChatModelGoogleThinkingConfig
	if config.ProviderOptions != nil && config.ProviderOptions.Google != nil {
		pinned = config.ProviderOptions.Google.ThinkingConfig
	}
	thinkingConfig := googleCompatThinkingConfig(model, config.Capabilities, effort, pinned)
	if thinkingConfig == nil {
		return options
	}
	if options == nil {
		options = fantasy.ProviderOptions{}
	}
	compatOptions := ensureProviderOptions[fantasyopenaicompat.ProviderOptions](options, fantasyopenaicompat.Name)
	compatOptions.ExtraBody = map[string]any{
		"extra_body": map[string]any{
			"google": map[string]any{"thinking_config": thinkingConfig},
		},
	}
	return options
}

// googleCompatThinkingConfig returns the thinking_config for a call, or nil
// when the model is not a Gemini model that reasons. It defaults
// include_thoughts to enabled so Gemini models surface thinking in the chat
// UI. A model whose capability data gives a thinking budget takes the effort
// as a budget, and each other model takes it as a thinking level. A pinned
// thinking_budget wins over effort; effort overrides a pinned thinking_level,
// which otherwise moves to the nearest level the model accepts.
func googleCompatThinkingConfig(
	model modelReasoning,
	capabilities codersdk.ChatModelCapabilities,
	effort *string,
	pinned *codersdk.ChatModelGoogleThinkingConfig,
) map[string]any {
	accepted := acceptedReasoningEfforts(model, capabilities)
	if !model.Gemini || len(accepted) == 0 || !ptr.NilToDefault(capabilities.Reasoning, true) {
		return nil
	}
	if pinned == nil {
		pinned = &codersdk.ChatModelGoogleThinkingConfig{}
	}

	includeThoughts := true
	if pinned.IncludeThoughts != nil {
		includeThoughts = *pinned.IncludeThoughts
	}
	thinkingConfig := map[string]any{"include_thoughts": includeThoughts}
	takesLevel := model.ThinkingBudget == nil
	pinnedLevel := GoogleThinkingLevelFromChat(pinned.ThinkingLevel)
	switch {
	case pinned.ThinkingBudget != nil:
		thinkingConfig["thinking_budget"] = *pinned.ThinkingBudget
	case effort != nil && takesLevel:
		thinkingConfig["thinking_level"] = strings.ToLower(googleThinkingLevel(*effort))
	case effort != nil:
		thinkingConfig["thinking_budget"] = googleCompatThinkingBudget(*effort)
	case pinnedLevel != nil && takesLevel:
		level := nearestReasoningEffort(strings.ToLower(*pinnedLevel), accepted)
		thinkingConfig["thinking_level"] = strings.ToLower(googleThinkingLevel(level))
	}
	return thinkingConfig
}

// googleCompatThinkingBudget maps the global reasoning effort scale onto the
// thinking budgets Google's OpenAI-compatible endpoint uses when translating
// reasoning_effort for a model that takes a budget, keeping effort semantics
// intact when reasoning_effort is replaced by an explicit thinking_config.
func googleCompatThinkingBudget(effort string) int {
	switch effort {
	case codersdk.ChatModelReasoningEffortNone:
		return 0
	case codersdk.ChatModelReasoningEffortMinimal, codersdk.ChatModelReasoningEffortLow:
		return 1024
	case codersdk.ChatModelReasoningEffortMedium:
		return 8192
	default:
		return 24576
	}
}
