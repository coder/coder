// Package chatmodel describes model capabilities without loading provider SDKs.
package chatmodel

import (
	"strings"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
)

// UsesAnthropicMessages reports whether the model uses the Anthropic wire
// format. Bedrock accepts both client-facing Claude aliases and AWS model IDs.
func UsesAnthropicMessages(providerType database.AIProviderType, model string) bool {
	if providerType != database.AIProviderTypeBedrock {
		return providerType == database.AIProviderTypeAnthropic
	}
	return strings.HasPrefix(model, "claude-") ||
		strings.HasPrefix(model, "anthropic.") ||
		strings.Contains(model, ".anthropic.") ||
		strings.Contains(model, "/anthropic.")
}

// ComputerUseProvider returns the computer use tool flavor for a model.
// Only Claude models on Bedrock are supported. The OpenAI hosted tool is
// untested on Bedrock Mantle, and the function tool is only verified on
// providers explicitly configured as OpenAI-compatible.
func ComputerUseProvider(providerType database.AIProviderType, model string) (codersdk.ChatComputerUseProvider, bool) {
	switch {
	case UsesAnthropicMessages(providerType, model):
		return codersdk.ChatComputerUseProviderAnthropic, true
	case providerType == database.AIProviderTypeOpenai:
		return codersdk.ChatComputerUseProviderOpenAI, true
	case providerType == database.AIProviderTypeOpenaiCompat:
		return codersdk.ChatComputerUseProviderOpenAICompat, true
	default:
		return "", false
	}
}
