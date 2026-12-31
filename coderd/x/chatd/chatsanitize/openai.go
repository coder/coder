package chatsanitize

import (
	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
)

// HasOpenAIReasoningOptions reports whether options carry finalized encrypted
// reasoning that can be replayed without server-side storage.
func HasOpenAIReasoningOptions(options fantasy.ProviderOptions) bool {
	return encryptedReplaySize(options) > 0
}

func encryptedReplaySize(options fantasy.ProviderOptions) int {
	metadata := fantasyopenai.GetReasoningMetadata(options)
	if metadata == nil || metadata.ItemID == "" || !metadata.Finalized || metadata.EncryptedContent == nil {
		return 0
	}
	return len(*metadata.EncryptedContent)
}

// EncryptedReasoningBytes returns the size of inline Responses reasoning
// replay, which isn't included in the visible text of a reasoning part.
func EncryptedReasoningBytes(part fantasy.MessagePart) int {
	reasoning, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](part)
	if !ok {
		return 0
	}
	return encryptedReplaySize(reasoning.ProviderOptions)
}

// FilterReasoning removes matching reasoning parts and any messages they
// empty, without modifying the caller's prompt.
func FilterReasoning(messages []fantasy.Message, drop func(fantasy.ProviderOptions) bool) ([]fantasy.Message, int) {
	dropped := 0
	out := make([]fantasy.Message, 0, len(messages))
	for _, msg := range messages {
		parts := make([]fantasy.MessagePart, 0, len(msg.Content))
		for _, part := range msg.Content {
			if reasoning, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](part); ok && drop(reasoning.ProviderOptions) {
				dropped++
				continue
			}
			parts = append(parts, part)
		}
		if len(parts) == 0 && len(msg.Content) > 0 {
			continue
		}
		msg.Content = parts
		out = append(out, msg)
	}
	return out, dropped
}

// HasOpenAIReasoningState reports whether options carry an OpenAI reasoning
// item. Its item ID and encrypted content only resolve on the provider
// instance that issued them.
func HasOpenAIReasoningState(options fantasy.ProviderOptions) bool {
	metadata := fantasyopenai.GetReasoningMetadata(options)
	return metadata != nil && metadata.ItemID != ""
}
