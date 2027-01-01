package chatd

import (
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/codersdk"
)

func TestPortableDiscoveryBoundary(t *testing.T) {
	t.Parallel()
	const name = "repo__read"
	candidate := testDeferredTool(name, "Read file", map[string]any{
		"path": map[string]any{"type": "string"},
	})
	tools := []fantasy.AgentTool{candidate.tool}

	// portableDiscovery is only active when tools have no dynamic/provider tools
	// or call_discovered collision, and translates only at the provider boundary.
	// See TestPortableDiscovery for the end-to-end flow (hooks, metrics,
	// persistence, compaction, and prompt stability).
	portable := portableDiscovery{name: true}

	// translate rewrites valid envelopes and paired output-limit tool results.
	content := []fantasy.Content{
		fantasy.ToolCallContent{ToolCallID: "run-ok", ToolName: discoveryCall, Input: `{"name":"repo__read","arguments":"{\"path\":\"a.go\"}"}`},
		fantasy.ToolResultContent{ToolCallID: "run-ok", ToolName: discoveryCall, Result: fantasy.ToolResultOutputContentText{Text: "output limit"}},
	}
	portable.translate(content)
	require.Equal(t, name, content[0].(fantasy.ToolCallContent).ToolName)
	require.Equal(t, `{"path":"a.go"}`, content[0].(fantasy.ToolCallContent).Input)
	require.Equal(t, name, content[1].(fantasy.ToolResultContent).ToolName)

	// Malformed or unauthorized envelopes stay call_discovered and fail validation before hooks/execution.
	env := turnEnvironment{Tools: tools, portable: portable}
	for _, raw := range []string{
		`{"name":"repo__read","name":"repo__read","arguments":"{}"}`,
		`{"Name":"repo__read","arguments":"{}"}`,
		`{"name":"repo__read","arguments":"{}","extra":true}`,
		`{"name":"repo__read","arguments":"{}","extra":"x"}`,
		`{"name":"repo__read"}`,
		`{"name":"repo__read","arguments":"null"}`,
		`{"name":"repo__read","arguments":"[]"}`,
		`{"name":"repo__read","arguments":"{\"a\":1,\"a\":2}"}`,
		`{"name":"repo__read","arguments":"{}"}{}`,
		`{"name":"execute","arguments":"{}"}`,
		`{"name":"call_discovered","arguments":"{}"}`,
		`{"name":"repo__missing","arguments":"{}"}`,
	} {
		invalid := []fantasy.Content{fantasy.ToolCallContent{ToolName: discoveryCall, ToolCallID: "run", Input: raw}}
		portable.translate(invalid)
		allowed, _, rejected := partitionInvalidToolCalls(env, []fantasy.ToolCallContent{invalid[0].(fantasy.ToolCallContent)})
		require.Empty(t, allowed, "raw=%s", raw)
		require.Len(t, rejected, 1, "raw=%s", raw)
	}

	// publisher suppresses wrapper deltas, wrapper results, and unresolved calls; valid calls stream canonically.
	var streamed []codersdk.ChatMessagePart
	publish := portable.publisher(func(_ codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
		streamed = append(streamed, part)
	})
	publish(codersdk.ChatMessageRoleAssistant, codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolName: discoveryCall, ToolCallID: "run", ArgsDelta: `{"name":"repo`})
	publish(codersdk.ChatMessageRoleAssistant, codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolResult, ToolName: discoveryCall, ToolCallID: "run", Result: json.RawMessage(`"err"`)})
	publish(codersdk.ChatMessageRoleAssistant, codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolName: discoveryCall, ToolCallID: "run", Args: json.RawMessage(`{"name":"repo__missing","arguments":"{}"}`)})
	require.Empty(t, streamed)

	publish(codersdk.ChatMessageRoleAssistant, codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolName: discoveryCall, ToolCallID: "run", Args: json.RawMessage(`{"name":"repo__read","arguments":"{\"path\":\"a.go\"}"}`)})
	require.Len(t, streamed, 1)
	require.Equal(t, name, streamed[0].ToolName)
	require.JSONEq(t, `{"path":"a.go"}`, string(streamed[0].Args))
}

func TestStableMCPDiscovery(t *testing.T) {
	t.Parallel()
	claude := chatloop.StageModel{Provider: fantasyanthropic.Name, ProviderType: string(database.AIProviderTypeAnthropic), Model: "claude-opus-4-6"}
	bedrock := claude
	bedrock.ProviderType = string(database.AIProviderTypeBedrock)
	gpt54 := chatloop.StageModel{Provider: fantasyopenai.Name, ProviderType: string(database.AIProviderTypeOpenai), Model: "gpt-5.4"}
	gpt4o := chatloop.StageModel{Provider: fantasyopenai.Name, ProviderType: string(database.AIProviderTypeOpenai), Model: "gpt-4o"}
	responsesModel := chatprovider.NewModel(discoveryStubModel{provider: fantasyopenai.Name, model: "gpt-5.4"}, &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(true)})
	chatCompModel := chatprovider.NewModel(discoveryStubModel{provider: fantasyopenai.Name, model: "gpt-5.4"}, &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(false)})
	webSearch := []chatloop.ProviderTool{{Definition: fantasy.ProviderDefinedTool{Name: "web_search"}}}
	collidingTool := []fantasy.AgentTool{testDeferredTool(discoveryCall, "Other", nil).tool}

	require.Equal(t, mcpDiscoveryNative, stableMCPDiscovery(claude, chatprovider.Model{}, nil, nil, nil), "native wins when both would work")
	require.Equal(t, mcpDiscoveryOpenAINative, stableMCPDiscovery(gpt54, responsesModel, nil, nil, webSearch), "OpenAI native works alongside provider tools")
	require.Equal(t, mcpDiscoveryPortable, stableMCPDiscovery(gpt54, chatCompModel, nil, nil, nil), "Chat Completions falls back to portable")
	require.Equal(t, mcpDiscoveryPortable, stableMCPDiscovery(gpt4o, responsesModel, nil, nil, nil), "older GPT models fall back to portable")
	require.Equal(t, mcpDiscoveryPortable, stableMCPDiscovery(bedrock, chatprovider.Model{}, nil, nil, nil))
	require.Empty(t, stableMCPDiscovery(bedrock, chatprovider.Model{}, nil, nil, webSearch), "provider tools disable portable")
	require.Empty(t, stableMCPDiscovery(bedrock, chatprovider.Model{}, nil, map[string]bool{"dyn": true}, nil), "dynamic tools disable portable")
	require.Empty(t, stableMCPDiscovery(bedrock, chatprovider.Model{}, collidingTool, nil, nil), "call_discovered name collision disables portable")
}

type discoveryStubModel struct {
	fantasy.LanguageModel
	provider, model string
}

func (m discoveryStubModel) Provider() string { return m.provider }
func (m discoveryStubModel) Model() string    { return m.model }
