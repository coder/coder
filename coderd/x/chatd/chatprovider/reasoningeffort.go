package chatprovider

import (
	"slices"
	"strings"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasygoogle "charm.land/fantasy/providers/google"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/modelcaps"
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

// reasoningEffortLessOrEqual reports whether a is lower than or equal
// to b on the global effort scale. Unknown values return false.
func reasoningEffortLessOrEqual(a, b string) bool {
	aRank, aOK := reasoningEffortRank(a)
	bRank, bOK := reasoningEffortRank(b)
	return aOK && bOK && aRank <= bRank
}

// ReasoningEfforts is the reasoning effort setting of one model, as calls
// use it.
type ReasoningEfforts struct {
	// Selectable lists the levels a user may select, lowest first: the
	// levels the model accepts.
	Selectable []string
	// Default is the level a call sends when the user selects no level. It
	// is one of Selectable.
	Default string
}

// ReasoningEffortsForModel returns the reasoning effort setting of a model on
// an AI provider of the given type. The default level is the one the config
// sets, else the one the model capability data gives the model. The setting is
// empty, and calls send no effort, when neither gives a level, when the config
// turns reasoning off, and when the data says the model does not reason.
func ReasoningEffortsForModel(
	providerType database.AIProviderType,
	model string,
	config codersdk.ChatModelCallConfig,
) ReasoningEfforts {
	return reasoningEfforts(lookupModelReasoning(providerType, model), config)
}

func reasoningEfforts(model modelReasoning, config codersdk.ChatModelCallConfig) ReasoningEfforts {
	if !ptr.NilToDefault(config.Capabilities.Reasoning, true) {
		return ReasoningEfforts{}
	}
	effort := model.DefaultReasoningEffort
	switch {
	case config.ReasoningEffort != nil && config.ReasoningEffort.Default != nil:
		effort = *config.ReasoningEffort.Default
	case pinsThinkingDepth(config.ProviderOptions):
		effort = ""
	}
	selectable := acceptedReasoningEfforts(model, config.Capabilities)
	if !IsValidReasoningEffort(effort) || len(selectable) == 0 {
		return ReasoningEfforts{}
	}
	return ReasoningEfforts{
		Selectable: selectable,
		Default:    nearestReasoningEffort(effort, selectable),
	}
}

// pinsThinkingDepth reports whether options state how deep the model thinks
// in a provider's own terms. The model capability data's default stays out of
// such a config: an effort replaces an Anthropic thinking budget and a Google
// thinking level, and a Google thinking budget wins over it.
func pinsThinkingDepth(options *codersdk.ChatModelProviderOptions) bool {
	if options == nil {
		return false
	}
	if options.Anthropic != nil && options.Anthropic.Thinking != nil &&
		options.Anthropic.Thinking.BudgetTokens != nil {
		return true
	}
	if options.Google == nil || options.Google.ThinkingConfig == nil {
		return false
	}
	thinking := options.Google.ThinkingConfig
	return thinking.ThinkingBudget != nil || thinking.ThinkingLevel != nil
}

// moveReasoningEffortMax returns config with the deprecated
// reasoning_effort.max moved to capabilities.reasoning_efforts: the levels the
// model accepts at or below the maximum. A call must send a level the model
// accepts, so the lowest one stays when all of them are above the maximum. The
// list is left as it is when the maximum removes no level.
func moveReasoningEffortMax(config codersdk.ChatModelCallConfig, model modelReasoning) codersdk.ChatModelCallConfig {
	if config.ReasoningEffort == nil || config.ReasoningEffort.Max == nil {
		return config
	}
	maxEffort := *config.ReasoningEffort.Max
	config.ReasoningEffort = &codersdk.ChatModelReasoningEffortConfig{Default: config.ReasoningEffort.Default}
	if config.ReasoningEffort.Default == nil {
		config.ReasoningEffort = nil
	}

	accepted := acceptedReasoningEfforts(model, config.Capabilities)
	if len(accepted) == 0 || !IsValidReasoningEffort(maxEffort) {
		return config
	}
	within := slices.DeleteFunc(slices.Clone(accepted), func(effort string) bool {
		return !reasoningEffortLessOrEqual(effort, maxEffort)
	})
	if len(within) == 0 {
		within = accepted[:1]
	}
	if len(within) < len(accepted) {
		config.Capabilities.ReasoningEfforts = within
	}
	return config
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
		if reasoningEffortLessOrEqual(effort, level) {
			return level
		}
	}
	return levels[len(levels)-1]
}

// modelReasoning is what the model capability data says about how a model
// reasons.
type modelReasoning struct {
	modelcaps.Capabilities
	// Known is false when the data has no row for the model.
	Known bool
	// Gemini reports a Gemini model on the OpenAI-compatible client, which
	// takes its reasoning effort as a Google thinking config.
	Gemini bool
}

func lookupModelReasoning(providerType database.AIProviderType, modelID string) modelReasoning {
	capabilities, known := modelcaps.Lookup(providerType, modelID)
	id := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(modelID)), "models/")
	return modelReasoning{
		Capabilities: capabilities,
		Known:        known,
		Gemini: ClientProvider(providerType, modelID) == fantasyopenaicompat.Name &&
			strings.HasPrefix(strings.TrimPrefix(id, "google/"), "gemini-"),
	}
}

// acceptedReasoningEfforts returns the levels a model accepts, lowest first:
// the levels capabilities.reasoning_efforts lists, else the levels the model
// capability data lists. It is empty for a model that the data says does not
// reason, unless capabilities.reasoning says it does.
func acceptedReasoningEfforts(
	model modelReasoning,
	capabilities codersdk.ChatModelCapabilities,
) []string {
	scale := codersdk.ChatModelReasoningEffortValues()
	listed := slices.DeleteFunc(slices.Clone(scale), func(effort string) bool {
		return !slices.Contains(capabilities.ReasoningEfforts, effort)
	})
	switch {
	case len(listed) > 0:
		return listed
	case len(model.ReasoningEfforts) > 0:
		return slices.Clone(model.ReasoningEfforts)
	case model.Known && !model.Reasoning && !ptr.NilToEmpty(capabilities.Reasoning):
		return nil
	case !model.Gemini:
		return scale
	}
	// Google refuses a level the model does not accept with HTTP 400, so a
	// Gemini model with no listed levels gets the three that each thinking
	// Gemini model accepts. A model that takes a thinking budget gets the
	// same three as budgets, and none when its budget can be 0.
	efforts := []string{
		codersdk.ChatModelReasoningEffortLow,
		codersdk.ChatModelReasoningEffortMedium,
		codersdk.ChatModelReasoningEffortHigh,
	}
	if model.ThinkingBudget != nil && model.ThinkingBudget.Min == 0 {
		efforts = slices.Insert(efforts, 0, codersdk.ChatModelReasoningEffortNone)
	}
	return efforts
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
