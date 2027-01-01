package chatd

import (
	"testing"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
)

func TestSupportsNativeDiscovery(t *testing.T) {
	t.Parallel()
	supported := func(providerType database.AIProviderType, model string) bool {
		return supportsNativeDiscovery(chatloop.StageModel{Provider: fantasyanthropic.Name, ProviderType: string(providerType), Model: model})
	}
	require.True(t, supported(database.AIProviderTypeAnthropic, "claude-opus-4-6"))
	// Bedrock shares the Anthropic wire protocol, but its route may rewrite
	// or reject the native fields.
	require.False(t, supported(database.AIProviderTypeBedrock, "global.anthropic.claude-opus-4-6-v1"))
	// Claude models before 4.5 reject deferred tools.
	require.False(t, supported(database.AIProviderTypeAnthropic, "claude-sonnet-4-20250514"))
}

// An explore subagent cannot use every MCP tool, so the rest must stay unloaded.
func TestDeferNativelySkipsInactiveTools(t *testing.T) {
	t.Parallel()
	candidates := []deferredMCPTool{testDeferredTool("repo__read", "", nil), testDeferredTool("repo__write", "", nil)}
	require.Equal(t, []string{"repo__read"}, deferNatively(candidates, []string{"repo__read"}))
}

// Only find_tools may load tools, not another tool whose result looks the same.
func TestReferenceFoundToolsIgnoresOtherTools(t *testing.T) {
	t.Parallel()
	messages := []fantasy.Message{
		{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{fantasy.ToolCallPart{ToolCallID: "call", ToolName: "repo__read"}}},
		{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{fantasy.ToolResultPart{
			ToolCallID: "call", Output: fantasy.ToolResultOutputContentText{Text: `{"activated":["repo__write"]}`},
		}}},
	}
	require.Equal(t, messages, referenceFoundTools(messages))
}
