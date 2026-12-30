package chatd

import (
	"encoding/json"
	"maps"
	"slices"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
)

// supportsNativeDiscovery reports whether the model accepts Anthropic's
// deferred tools. Provider types other than Anthropic, such as Bedrock, can
// serve Claude over the same wire protocol but may rewrite or reject the
// request fields.
func supportsNativeDiscovery(model chatloop.StageModel) bool {
	return model.ProviderType == string(database.AIProviderTypeAnthropic) &&
		model.Provider == fantasyanthropic.Name &&
		fantasyanthropic.SupportsToolSearch(model.Model)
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
				text, ok := part.Output.(fantasy.ToolResultOutputContentText)
				if !ok || !searches[part.ToolCallID] {
					continue
				}
				var result chattool.FindToolsResult
				if json.Unmarshal([]byte(text.Text), &result) != nil || len(result.Activated) == 0 {
					continue
				}
				options := maps.Clone(part.ProviderOptions)
				if options == nil {
					options = fantasy.ProviderOptions{}
				}
				options[fantasyanthropic.Name] = &fantasyanthropic.ToolReferenceOptions{ToolNames: result.Activated}
				part.ProviderOptions = options
				content[j] = part
			}
		}
		projected[i].Content = content
	}
	return projected
}
