package chatd

import (
	"encoding/json"
	"maps"
	"slices"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
)

// The variants of the chat-stable-tool-prefix experiment. Each one lets the
// model call the MCP tools it finds without changing the cached tool prefix.
const (
	// mcpDiscoveryNative uses Anthropic deferred loading.
	mcpDiscoveryNative = "native"
	// mcpDiscoveryOpenAINative declares found tools inline with OpenAI
	// Responses additional_tools items.
	mcpDiscoveryOpenAINative = "openai_native"
	// mcpDiscoveryPortable routes calls through call_discovered.
	mcpDiscoveryPortable = "portable"
)

// stableMCPDiscovery returns the best variant that the turn supports, or an
// empty string when it supports none.
func stableMCPDiscovery(
	model chatloop.StageModel,
	providerModel chatprovider.Model,
	tools []fantasy.AgentTool,
	dynamicToolNames map[string]bool,
	providerTools []chatloop.ProviderTool,
) string {
	switch {
	case supportsNativeDiscovery(model):
		return mcpDiscoveryNative
	case supportsOpenAINativeDiscovery(model, providerModel):
		return mcpDiscoveryOpenAINative
	case canUsePortableDiscovery(tools, dynamicToolNames, providerTools):
		return mcpDiscoveryPortable
	default:
		return ""
	}
}

// supportsNativeDiscovery reports whether the model accepts Anthropic's
// deferred tools. Provider types other than Anthropic, such as Bedrock, can
// serve Claude over the same wire protocol but may rewrite or reject the
// request fields.
func supportsNativeDiscovery(model chatloop.StageModel) bool {
	return model.ProviderType == string(database.AIProviderTypeAnthropic) &&
		model.Provider == fantasyanthropic.Name &&
		fantasyanthropic.SupportsToolSearch(model.Model)
}

// supportsOpenAINativeDiscovery reports whether the model accepts OpenAI
// Responses inline additional_tools items. Only OpenAI providers on the
// Responses API with GPT-5.4 or later are eligible; other providers (such as
// Bedrock Mantle or Chat Completions) fall back to portable discovery.
func supportsOpenAINativeDiscovery(model chatloop.StageModel, providerModel chatprovider.Model) bool {
	return model.ProviderType == string(database.AIProviderTypeOpenai) &&
		model.Provider == fantasyopenai.Name &&
		providerModel.Valid() &&
		providerModel.Transport().UsesResponses() &&
		fantasyopenai.ResponsesSupportsAdditionalTools(model.Model)
}

// deferNatively marks the active candidates for Anthropic deferred loading and
// returns their names. Requests define these tools, but the definitions stay
// out of the prompt until a find_tools result references them. The tools must
// belong to this turn, because their provider options change.
func deferNatively(candidates []deferredMCPTool, activeToolNames []string) []string {
	var names []string
	for _, candidate := range candidates {
		name := candidate.tool.Info().Name
		if !slices.Contains(activeToolNames, name) {
			continue
		}
		candidate.tool.SetProviderOptions(fantasyanthropic.NewToolOptions(&fantasyanthropic.ToolOptions{DeferLoading: true}))
		names = append(names, name)
	}
	return names
}

// findToolsActivations returns the activated tool names of part if it is a
// find_tools result whose call ID is tracked in searches.
func findToolsActivations(part fantasy.ToolResultPart, searches map[string]bool) []string {
	text, ok := part.Output.(fantasy.ToolResultOutputContentText)
	if !ok || !searches[part.ToolCallID] {
		return nil
	}
	var result chattool.FindToolsResult
	if json.Unmarshal([]byte(text.Text), &result) != nil {
		return nil
	}
	return result.Activated
}

// withProviderOption returns a cloned copy of options with key set to value.
func withProviderOption(options fantasy.ProviderOptions, key string, value fantasy.ProviderOptionsData) fantasy.ProviderOptions {
	cloned := maps.Clone(options)
	if cloned == nil {
		cloned = fantasy.ProviderOptions{}
	}
	cloned[key] = value
	return cloned
}

// referenceFoundTools returns a copy of messages whose find_tools results
// carry references to the tools they activated, so Anthropic loads those
// definitions at that point in the conversation. Other providers, and requests
// that do not define the tools, send the result text.
func referenceFoundTools(messages []fantasy.Message) []fantasy.Message {
	projected := slices.Clone(messages)
	searches := make(map[string]bool)
	for i := range projected {
		content := slices.Clone(projected[i].Content)
		for j, part := range content {
			switch part := part.(type) {
			case fantasy.ToolCallPart:
				// Providers may reuse an ID, so the newest call owns it.
				searches[part.ToolCallID] = part.ToolName == chattool.FindToolsName
			case fantasy.ToolResultPart:
				activated := findToolsActivations(part, searches)
				if len(activated) == 0 {
					continue
				}
				part.ProviderOptions = withProviderOption(part.ProviderOptions, fantasyanthropic.Name, &fantasyanthropic.ToolReferenceOptions{ToolNames: activated})
				content[j] = part
			}
		}
		projected[i].Content = content
	}
	return projected
}

// attachOpenAIAdditionalTools returns a copy of messages where each tool
// message containing find_tools results carries ResponsesAdditionalToolsOptions
// for the tools those results activated (limited to allowed). The OpenAI
// Responses provider emits an additional_tools input item right after the tool
// message and omits those tools from the top-level tools array, keeping the
// cached prefix stable.
func attachOpenAIAdditionalTools(messages []fantasy.Message, allowed []string) []fantasy.Message {
	if len(allowed) == 0 {
		return messages
	}
	projected := slices.Clone(messages)
	searches := make(map[string]bool)
	for i := range projected {
		var activated []string
		for _, part := range projected[i].Content {
			switch part := part.(type) {
			case fantasy.ToolCallPart:
				searches[part.ToolCallID] = part.ToolName == chattool.FindToolsName
			case fantasy.ToolResultPart:
				for _, name := range findToolsActivations(part, searches) {
					if slices.Contains(allowed, name) && !slices.Contains(activated, name) {
						activated = append(activated, name)
					}
				}
			}
		}
		if len(activated) == 0 || projected[i].Role != fantasy.MessageRoleTool {
			continue
		}
		projected[i].ProviderOptions = withProviderOption(projected[i].ProviderOptions, fantasyopenai.Name, &fantasyopenai.ResponsesAdditionalToolsOptions{ToolNames: activated})
	}
	return projected
}
