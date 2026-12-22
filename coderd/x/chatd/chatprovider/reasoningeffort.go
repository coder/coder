package chatprovider

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasygoogle "charm.land/fantasy/providers/google"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
)

func reasoningEffortRank(value string) (int, bool) {
	rank := slices.Index(codersdk.ChatModelReasoningEffortValues(), value)
	return rank, rank >= 0
}

func IsValidReasoningEffort(value string) bool {
	_, ok := reasoningEffortRank(value)
	return ok
}

// ReasoningEffortLessOrEqual reports whether a is lower than or equal
// to b on the global effort scale. Unknown values return false.
func ReasoningEffortLessOrEqual(a, b string) bool {
	aRank, aOK := reasoningEffortRank(a)
	bRank, bOK := reasoningEffortRank(b)
	return aOK && bOK && aRank <= bRank
}

// ReasoningEfforts is the reasoning effort setting of one model, as calls
// use it.
type ReasoningEfforts struct {
	// Selectable lists the levels a user may select, lowest first: the
	// levels the model accepts, through the configured maximum.
	Selectable []string
	// Default is the level a call sends when the user selects no level. It
	// is one of Selectable.
	Default string
}

// ReasoningEffortsForModel returns the reasoning effort setting of a model on
// an AI provider of the given type. The setting is empty, and calls send no
// effort, unless the config sets a default and a maximum and leaves reasoning
// on.
func ReasoningEffortsForModel(
	providerType database.AIProviderType,
	model string,
	config codersdk.ChatModelCallConfig,
) ReasoningEfforts {
	return reasoningEfforts(ClientProvider(providerType, model), model, config)
}

func reasoningEfforts(provider, modelID string, config codersdk.ChatModelCallConfig) ReasoningEfforts {
	bounds := DropReasoningSettingsWhenOff(config).ReasoningEffort
	if bounds == nil || bounds.Default == nil || bounds.Max == nil ||
		!IsValidReasoningEffort(*bounds.Default) || !IsValidReasoningEffort(*bounds.Max) {
		return ReasoningEfforts{}
	}
	accepted := acceptedReasoningEfforts(provider, modelID, config.Capabilities)
	selectable := slices.DeleteFunc(slices.Clone(accepted), func(effort string) bool {
		return !ReasoningEffortLessOrEqual(effort, *bounds.Max)
	})
	if len(selectable) == 0 {
		// A call must send a level the model accepts, so the lowest one
		// passes a maximum that sits below all of them.
		selectable = accepted[:1]
	}
	return ReasoningEfforts{
		Selectable: selectable,
		Default:    nearestReasoningEffort(*bounds.Default, selectable),
	}
}

// Resolve returns the level a call sends: the requested level, else the
// default, moved to the nearest selectable level. It returns nil when the
// model has no reasoning effort setting.
func (e ReasoningEfforts) Resolve(requested *string) *string {
	if len(e.Selectable) == 0 {
		return nil
	}
	effort := e.Default
	if requested != nil && IsValidReasoningEffort(*requested) {
		effort = nearestReasoningEffort(*requested, e.Selectable)
	}
	return &effort
}

// nearestReasoningEffort returns the lowest of levels at or above effort, else
// the highest, so a level the model refuses keeps at least the depth asked
// for where it can. levels is ascending and not empty.
func nearestReasoningEffort(effort string, levels []string) string {
	for _, level := range levels {
		if ReasoningEffortLessOrEqual(effort, level) {
			return level
		}
	}
	return levels[len(levels)-1]
}

// acceptedReasoningEfforts returns the levels a model accepts, lowest first:
// the levels capabilities.reasoning_efforts lists, else the levels detected
// from the model ID. It is never empty.
func acceptedReasoningEfforts(
	provider, modelID string,
	capabilities codersdk.ChatModelCapabilities,
) []string {
	listed := slices.DeleteFunc(codersdk.ChatModelReasoningEffortValues(), func(effort string) bool {
		return !slices.Contains(capabilities.ReasoningEfforts, effort)
	})
	if len(listed) > 0 {
		return listed
	}
	return detectedReasoningEfforts(provider, modelID, capabilities.Reasoning)
}

// openAILowFloorPrefixes lists the OpenAI models that reject none and minimal
// with HTTP 400, so they start at low. Each entry is a lowercase model ID
// prefix, which also matches the model's dated snapshots.
var openAILowFloorPrefixes = []string{
	"gpt-6-astra",
	"gpt-6.1-sol",
	"gpt-6.2-astra",
	"gpt-6.2-sol",
	"gpt-6.3-astra",
}

// detectedReasoningEfforts returns the levels a model is known to accept on
// the client chatd builds for it, lowest first. A model that no rule names
// takes the whole scale.
func detectedReasoningEfforts(provider, modelID string, reasoning *bool) []string {
	scale := codersdk.ChatModelReasoningEffortValues()
	fromLow := scale[slices.Index(scale, codersdk.ChatModelReasoningEffortLow):]
	id := strings.ToLower(modelID)
	switch provider {
	case fantasyopenai.Name:
		if slices.ContainsFunc(openAILowFloorPrefixes, func(prefix string) bool {
			return strings.HasPrefix(id, prefix)
		}) {
			return fromLow
		}
	case fantasyanthropic.Name:
		// These models reject the disabled thinking that fantasy sends for
		// none. Anthropic has no minimal: fantasy sends it as low.
		if strings.Contains(id, "claude-opus-5-5") || strings.Contains(id, "claude-sonnet-5-5") ||
			strings.Contains(id, "claude-opus-5-6") || strings.Contains(id, "claude-sonnet-5-6") {
			return fromLow
		}
	case fantasyopenaicompat.Name:
		if efforts, ok := googleCompatReasoningEfforts(modelID, reasoning); ok {
			return efforts
		}
	}
	return scale
}

func applyReasoningEffort(
	model Model,
	options fantasy.ProviderOptions,
	effort *string,
) fantasy.ProviderOptions {
	if effort == nil {
		return options
	}
	if options == nil {
		options = fantasy.ProviderOptions{}
	}

	switch NormalizeProvider(model.Provider()) {
	case fantasyopenai.Name:
		providerEffort := fantasyopenai.ReasoningEffort(*effort)
		switch opts := options[fantasyopenai.Name].(type) {
		case *fantasyopenai.ResponsesProviderOptions:
			opts.ReasoningEffort = &providerEffort
		case *fantasyopenai.ProviderOptions:
			opts.ReasoningEffort = &providerEffort
		default:
			if model.transport.UsesResponses() {
				options[fantasyopenai.Name] = &fantasyopenai.ResponsesProviderOptions{
					ReasoningEffort: &providerEffort,
				}
				return options
			}
			options[fantasyopenai.Name] = &fantasyopenai.ProviderOptions{
				ReasoningEffort: &providerEffort,
			}
		}
	case fantasyanthropic.Name:
		providerEffort := fantasyanthropic.Effort(*effort)
		providerOptions := ensureProviderOptions[fantasyanthropic.ProviderOptions](options, fantasyanthropic.Name)
		providerOptions.Effort = &providerEffort
	case fantasyopenaicompat.Name:
		providerEffort := fantasyopenai.ReasoningEffort(*effort)
		providerOptions := ensureProviderOptions[fantasyopenaicompat.ProviderOptions](options, fantasyopenaicompat.Name)
		providerOptions.ReasoningEffort = &providerEffort
	}
	return options
}

// googleCompatReasoningEfforts returns the reasoning_effort values a Gemini
// model accepts behind an OpenAI-compatible endpoint, reporting ok=false for
// non-Gemini model IDs. Google's compat layer translates reasoning_effort into
// the model's thinking configuration but validates instead of clamping, so a
// value the model does not accept (such as Coder's max) fails the whole
// request with HTTP 400.
func googleCompatReasoningEfforts(modelID string, reasoning *bool) ([]string, bool) {
	normalized := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(modelID)), "models/")
	normalized = strings.TrimPrefix(normalized, "google/")
	if !strings.HasPrefix(normalized, "gemini-") {
		return nil, false
	}
	if levels := googleCompatThinkingLevels(normalized, reasoning); len(levels) > 0 {
		efforts := make([]string, len(levels))
		for i, level := range levels {
			efforts[i] = strings.ToLower(level)
		}
		return efforts, true
	}
	// Pre-Gemini-3 models translate reasoning_effort into a thinking budget
	// and accept only none/low/medium/high. Pro models cannot disable
	// thinking, so they reject none.
	efforts := []string{
		codersdk.ChatModelReasoningEffortNone,
		codersdk.ChatModelReasoningEffortLow,
		codersdk.ChatModelReasoningEffortMedium,
		codersdk.ChatModelReasoningEffortHigh,
	}
	if slices.Contains(strings.Split(strings.TrimPrefix(normalized, "gemini-"), "-"), "pro") {
		efforts = efforts[1:]
	}
	return efforts, true
}

// googleSupportedThinkingLevels returns the thinking_level values Coder sends
// to the Google model in ascending order, or nil when the model does not
// accept thinking_level at all. Gemini introduced thinking_level in version
// 3, and each model supports a different subset: Gemini 3 Pro launched with
// LOW and HIGH, 3.1 Pro added MEDIUM, the Flash family accepted all four
// through 3.6 but 3.7 dropped MINIMAL, and image models accept only HIGH
// (plus MINIMAL for flash). Versionless "-latest" aliases track the newest
// release of their family, which has been Gemini 3+ since the aliases were
// introduced. Gemini 4 Argon, Carbon, Neon, and Hydrogen accept the same
// levels as 3.1 Pro, and Neon and Hydrogen also accept XHIGH (verified live).
// A Gemini 3+ name with no known family word takes the Pro levels of its
// version, so a model released after this code still thinks. Speech, live,
// and embedding variants reject thinking_level or generateContent entirely
// (verified live), so their name tokens keep the previous request shape.
func googleSupportedThinkingLevels(modelID string) []fantasygoogle.ThinkingLevel {
	normalized := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(modelID)), "models/")
	rest, ok := strings.CutPrefix(normalized, "gemini-")
	if !ok {
		return nil
	}
	segments := strings.Split(rest, "-")

	major, minor, hasVersion := parseGoogleModelVersion(segments[0])
	isLatestAlias := !hasVersion && segments[len(segments)-1] == "latest"
	if hasVersion && major < 3 {
		return nil
	}
	if !hasVersion && !isLatestAlias {
		return nil
	}

	isFlash, isImage, hasXHigh := false, false, false
	for _, segment := range segments {
		switch segment {
		case "tts", "live", "audio", "transcribe", "translate", "embedding":
			return nil
		case "neon", "hydrogen":
			hasXHigh = true
		case "flash":
			isFlash = true
		case "image":
			isImage = true
		}
	}

	switch {
	case isImage && isFlash:
		return []fantasygoogle.ThinkingLevel{
			fantasygoogle.ThinkingLevelMinimal,
			fantasygoogle.ThinkingLevelHigh,
		}
	case isImage:
		return []fantasygoogle.ThinkingLevel{fantasygoogle.ThinkingLevelHigh}
	case isFlash:
		// Gemini 3.7 Flash rejects MINIMAL with HTTP 400 while 3 through
		// 3.6 flash and flash-lite models accept it (live-verified
		// 2026-08-20). Latest aliases and unknown future versions stay
		// off MINIMAL too: gemini-flash-latest already tracks 3.7 and
		// rejects it, and clamping up to LOW is accepted everywhere
		// while an unsupported level fails the whole request.
		if isLatestAlias || major > 3 || minor >= 7 {
			return []fantasygoogle.ThinkingLevel{
				fantasygoogle.ThinkingLevelLow,
				fantasygoogle.ThinkingLevelMedium,
				fantasygoogle.ThinkingLevelHigh,
			}
		}
		return []fantasygoogle.ThinkingLevel{
			fantasygoogle.ThinkingLevelMinimal,
			fantasygoogle.ThinkingLevelLow,
			fantasygoogle.ThinkingLevelMedium,
			fantasygoogle.ThinkingLevelHigh,
		}
	case hasVersion && major == 3 && minor == 0:
		return []fantasygoogle.ThinkingLevel{
			fantasygoogle.ThinkingLevelLow,
			fantasygoogle.ThinkingLevelHigh,
		}
	case hasXHigh:
		return []fantasygoogle.ThinkingLevel{
			fantasygoogle.ThinkingLevelLow,
			fantasygoogle.ThinkingLevelMedium,
			fantasygoogle.ThinkingLevelHigh,
			fantasygoogle.ThinkingLevelXHigh,
		}
	default:
		return []fantasygoogle.ThinkingLevel{
			fantasygoogle.ThinkingLevelLow,
			fantasygoogle.ThinkingLevelMedium,
			fantasygoogle.ThinkingLevelHigh,
		}
	}
}

// parseGoogleModelVersion parses a Gemini version segment such as "3" or
// "3.7" into major and minor components.
func parseGoogleModelVersion(segment string) (major, minor int, ok bool) {
	majorText, minorText, hasMinor := strings.Cut(segment, ".")
	major, err := strconv.Atoi(majorText)
	if err != nil {
		return 0, 0, false
	}
	if hasMinor {
		minor, err = strconv.Atoi(minorText)
		if err != nil {
			return 0, 0, false
		}
	}
	return major, minor, true
}

// googleThinkingLevel maps the global reasoning effort scale to Google
// thinking levels. Google offers no way to disable thinking on Gemini 3+
// models and no level above XHIGH, so the scale clamps at both ends.
func googleThinkingLevel(effort string) fantasygoogle.ThinkingLevel {
	switch effort {
	case codersdk.ChatModelReasoningEffortNone, codersdk.ChatModelReasoningEffortMinimal:
		return fantasygoogle.ThinkingLevelMinimal
	case codersdk.ChatModelReasoningEffortLow:
		return fantasygoogle.ThinkingLevelLow
	case codersdk.ChatModelReasoningEffortMedium:
		return fantasygoogle.ThinkingLevelMedium
	case codersdk.ChatModelReasoningEffortHigh:
		return fantasygoogle.ThinkingLevelHigh
	case codersdk.ChatModelReasoningEffortXHigh, codersdk.ChatModelReasoningEffortMax:
		return fantasygoogle.ThinkingLevelXHigh
	default:
		return fantasygoogle.ThinkingLevelHigh
	}
}

func ensureProviderOptions[T any, PT interface {
	*T
	fantasy.ProviderOptionsData
}](options fantasy.ProviderOptions, name string) PT {
	providerOptions, _ := options[name].(PT)
	if providerOptions == nil {
		providerOptions = PT(new(T))
		options[name] = providerOptions
	}
	return providerOptions
}
