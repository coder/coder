package chatsanitize

import (
	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
)

// HasOpenAIReasoningOptions reports whether options carry finalized encrypted
// reasoning that can be replayed without server-side storage.
func HasOpenAIReasoningOptions(options fantasy.ProviderOptions) bool {
	metadata := fantasyopenai.GetReasoningMetadata(options)
	return metadata != nil && metadata.ItemID != "" && metadata.Finalized &&
		metadata.EncryptedContent != nil && *metadata.EncryptedContent != ""
}

// HasOpenAIReasoningState reports whether options carry an OpenAI reasoning
// item or, on a tool call, a Gemini thought signature. Both are only valid for
// the provider instance and model that issued them.
func HasOpenAIReasoningState(options fantasy.ProviderOptions) bool {
	if _, ok := options[fantasyopenai.Name].(*fantasyopenai.ToolCallExtraContent); ok {
		return true
	}
	metadata := fantasyopenai.GetReasoningMetadata(options)
	return metadata != nil && metadata.ItemID != ""
}
