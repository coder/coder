package chatprovider

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/fantasy"
	fantasygoogle "charm.land/fantasy/providers/google"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"

	"github.com/coder/coder/v2/codersdk"
)

// applyGoogleCompatThinkingConfig states the call's reasoning effort a second
// time as a Google thinking_config, for thinking-capable Gemini models.
// Google's OpenAI-compatible endpoint never emits thought text unless
// include_thoughts is requested through thinking_config, and it rejects a
// request carrying both fields. Only AI Gateway knows the upstream: it
// forwards extra_body to Google alone and drops reasoning_effort there, so
// other upstreams still receive the effort.
func applyGoogleCompatThinkingConfig(
	model Model,
	options fantasy.ProviderOptions,
	config codersdk.ChatModelCallConfig,
	effort *string,
) fantasy.ProviderOptions {
	if !model.Valid() || NormalizeProvider(model.Provider()) != fantasyopenaicompat.Name {
		return options
	}
	var pinned *codersdk.ChatModelGoogleThinkingConfig
	if config.ProviderOptions != nil && config.ProviderOptions.Google != nil {
		pinned = config.ProviderOptions.Google.ThinkingConfig
	}
	thinkingConfig := googleCompatThinkingConfig(model.ModelID(), config.Capabilities.Reasoning, effort, pinned)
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

// googleCompatThinkingSupport reports whether a model ID on the
// OpenAI-compatible path is a thinking-capable Gemini model, returning the
// normalized model ID and its supported thinking levels (empty for the
// budget-based 2.5 families). reasoning is the admin's answer: false makes no
// Gemini model capable.
func googleCompatThinkingSupport(modelID string, reasoning *bool) (string, []fantasygoogle.ThinkingLevel, bool) {
	normalized := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(modelID)), "models/")
	normalized = strings.TrimPrefix(normalized, "google/")
	if !strings.HasPrefix(normalized, "gemini-") || (reasoning != nil && !*reasoning) {
		return "", nil, false
	}
	supported := googleCompatThinkingLevels(normalized, reasoning)
	if len(supported) == 0 && !googleSupportsThinkingBudget(normalized) {
		return "", nil, false
	}
	return normalized, supported, true
}

// googleCompatThinkingLevels returns the thinking levels of a normalized
// Gemini model ID. When the admin's answer is that the model reasons, a model
// the name rules do not know takes the levels every thinking Gemini 3+ model
// accepts.
func googleCompatThinkingLevels(normalized string, reasoning *bool) []fantasygoogle.ThinkingLevel {
	supported := googleSupportedThinkingLevels(normalized)
	if len(supported) > 0 || reasoning == nil || !*reasoning || googleSupportsThinkingBudget(normalized) {
		return supported
	}
	return []fantasygoogle.ThinkingLevel{
		fantasygoogle.ThinkingLevelLow,
		fantasygoogle.ThinkingLevelMedium,
		fantasygoogle.ThinkingLevelHigh,
	}
}

// googleCompatThinkingConfig returns the thinking_config for a call, or nil
// when the model is not a thinking-capable Gemini model. It defaults
// include_thoughts to enabled so Gemini models surface thinking in the chat
// UI. A pinned thinking_budget wins over effort; effort overrides a pinned
// thinking_level.
func googleCompatThinkingConfig(
	modelID string,
	reasoning *bool,
	effort *string,
	pinned *codersdk.ChatModelGoogleThinkingConfig,
) map[string]any {
	normalized, supported, capable := googleCompatThinkingSupport(modelID, reasoning)
	if !capable {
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
	pinnedLevel := GoogleThinkingLevelFromChat(pinned.ThinkingLevel)
	switch {
	case pinned.ThinkingBudget != nil:
		thinkingConfig["thinking_budget"] = *pinned.ThinkingBudget
	case effort != nil && len(supported) > 0:
		level := clampGoogleThinkingLevel(googleThinkingLevel(*effort), supported)
		thinkingConfig["thinking_level"] = strings.ToLower(level)
	case effort != nil:
		thinkingConfig["thinking_budget"] = googleCompatThinkingBudget(normalized, *effort)
	case pinnedLevel != nil && len(supported) > 0:
		level := clampGoogleThinkingLevel(*pinnedLevel, supported)
		thinkingConfig["thinking_level"] = strings.ToLower(level)
	}
	return thinkingConfig
}

// googleSupportsThinkingBudget reports whether a Gemini model predating
// thinking_level thinks via thinking_budget. Only the Gemini 2.5 Pro, Flash,
// and Flash-Lite chat families qualify; specialized 2.5 variants such as
// image and TTS models reject thinking_config outright ("Thinking is not
// enabled for this model", verified live). Unrecognized name tokens fail
// closed so new specialized variants keep their previous request shape.
func googleSupportsThinkingBudget(normalized string) bool {
	rest, ok := strings.CutPrefix(normalized, "gemini-")
	if !ok {
		return false
	}
	segments := strings.Split(rest, "-")
	major, minor, hasVersion := parseGoogleModelVersion(segments[0])
	if !hasVersion || major != 2 || minor != 5 {
		return false
	}
	family := false
	for _, segment := range segments[1:] {
		switch segment {
		case "pro", "flash":
			family = true
		case "lite", "preview", "exp", "latest":
		default:
			if _, err := strconv.Atoi(segment); err != nil {
				return false
			}
		}
	}
	return family
}

// googleCompatThinkingBudget maps the global reasoning effort scale onto the
// thinking budgets Google's OpenAI-compatible endpoint uses when translating
// reasoning_effort for pre-Gemini-3 models, keeping effort semantics intact
// when reasoning_effort is replaced by an explicit thinking_config. Pro
// models cannot disable thinking (budget 0 is rejected: "This model only
// works in thinking mode"), so "none" clamps up to the low budget for them.
func googleCompatThinkingBudget(modelID string, effort string) int {
	switch effort {
	case codersdk.ChatModelReasoningEffortNone:
		if slices.Contains(strings.Split(strings.TrimPrefix(modelID, "gemini-"), "-"), "pro") {
			return 1024
		}
		return 0
	case codersdk.ChatModelReasoningEffortMinimal, codersdk.ChatModelReasoningEffortLow:
		return 1024
	case codersdk.ChatModelReasoningEffortMedium:
		return 8192
	default:
		return 24576
	}
}
