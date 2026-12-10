package chatd

import (
	"testing"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/testutil"
)

func TestSameCompactionProviderIdentity(t *testing.T) {
	t.Parallel()

	providerID := uuid.New()

	require.True(t, sameCompactionProviderIdentity(configWithProvider(providerID), configWithProvider(providerID)))
	require.False(t, sameCompactionProviderIdentity(configWithProvider(providerID), configWithProvider(uuid.New())))
	// Legacy configs without a provider FK compare as different (fail closed).
	require.False(t, sameCompactionProviderIdentity(database.ChatModelConfig{}, configWithProvider(providerID)))
	require.False(t, sameCompactionProviderIdentity(database.ChatModelConfig{}, database.ChatModelConfig{}))
}

func configWithProvider(id uuid.UUID) database.ChatModelConfig {
	return database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: id, Valid: true}}
}

func runSanitizeCompactionPrompt(
	t *testing.T,
	prompt []fantasy.Message,
	compactionModel chatprovider.Model,
	chatProviderID uuid.UUID,
	compactionProviderID uuid.UUID,
	chatModelID string,
) []fantasy.Message {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	return sanitizeCompactionPrompt(ctx, logger, prompt, compactionModel, configWithProvider(chatProviderID), configWithProvider(compactionProviderID), chatModelID)
}

func TestSanitizeCompactionPrompt_ProviderExecutedParts(t *testing.T) {
	t.Parallel()

	webSearchCall := fantasy.ToolCallPart{
		ToolCallID:       "ws-1",
		ToolName:         "web_search",
		Input:            `{"query":"coder"}`,
		ProviderExecuted: true,
	}
	webSearchResult := fantasy.ToolResultPart{
		ToolCallID:       "ws-1",
		Output:           fantasy.ToolResultOutputContentText{Text: "results"},
		ProviderExecuted: true,
	}
	compactionModel := chatprovider.NewModel(&chattest.FakeModel{ProviderName: "openai", ModelName: "gpt-4.1-mini"}, nil)

	t.Run("ForeignProviderFlattens", func(t *testing.T) {
		t.Parallel()
		prompt := []fantasy.Message{
			{
				Role:    fantasy.MessageRoleUser,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "search the web"}},
			},
			{
				Role: fantasy.MessageRoleAssistant,
				Content: []fantasy.MessagePart{
					fantasy.TextPart{Text: "searching"},
					webSearchCall,
					webSearchResult,
				},
			},
			{
				Role: fantasy.MessageRoleAssistant,
				Content: []fantasy.MessagePart{
					fantasy.ToolCallPart{
						ToolCallID: "local-1",
						ToolName:   "read_file",
						Input:      `{"path":"/tmp/a.txt"}`,
					},
				},
			},
		}

		sanitized := runSanitizeCompactionPrompt(t, prompt, compactionModel, uuid.New(), uuid.New(), compactionModel.ModelID())

		require.Len(t, sanitized, 3)
		// Provider-executed parts are flattened to text so the summary keeps
		// their content without the provider-specific wire shape.
		require.Equal(t, []fantasy.MessagePart{
			fantasy.TextPart{Text: "searching"},
			fantasy.TextPart{Text: `[Server tool call: web_search] {"query":"coder"}`},
			fantasy.TextPart{Text: "[Server tool result: web_search] results"},
		}, sanitized[1].Content)
		// Local tool calls replay fine across providers and must survive.
		require.Len(t, sanitized[2].Content, 1)
		require.Equal(t, "read_file", sanitized[2].Content[0].(fantasy.ToolCallPart).ToolName)
		// The original prompt used for assistant generation is untouched.
		require.Equal(t, webSearchCall, prompt[1].Content[1])
	})

	t.Run("DropsNonAssistantParts", func(t *testing.T) {
		t.Parallel()
		// Provider-executed parts outside assistant messages are anomalous; a
		// flattened text part is not valid tool-message content, so they drop.
		prompt := []fantasy.Message{
			{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{webSearchResult}},
			{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}},
		}

		sanitized := runSanitizeCompactionPrompt(t, prompt, compactionModel, uuid.New(), uuid.New(), compactionModel.ModelID())

		require.Len(t, sanitized, 1)
		require.Equal(t, fantasy.MessageRoleUser, sanitized[0].Role)
		require.Len(t, prompt, 2)
	})

	t.Run("SameProviderKeeps", func(t *testing.T) {
		t.Parallel()
		prompt := []fantasy.Message{
			{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{webSearchCall, webSearchResult}},
		}

		providerID := uuid.New()
		sanitized := runSanitizeCompactionPrompt(t, prompt, compactionModel, providerID, providerID, compactionModel.ModelID())

		require.Len(t, sanitized, 1)
		require.Len(t, sanitized[0].Content, 2)
	})
}

func TestSanitizeCompactionPrompt_OpenAIReasoning(t *testing.T) {
	t.Parallel()

	encrypted := "encrypted-blob"
	finalized := fantasy.ReasoningPart{ProviderOptions: fantasy.ProviderOptions{
		fantasyopenai.Name: &fantasyopenai.ResponsesReasoningMetadata{ItemID: "rs_final", EncryptedContent: &encrypted, Finalized: true},
	}}
	legacy := fantasy.ReasoningPart{Text: "summary", ProviderOptions: fantasy.ProviderOptions{
		fantasyopenai.Name: &fantasyopenai.ResponsesReasoningMetadata{ItemID: "rs_legacy", Summary: []string{"summary"}},
	}}
	prompt := []fantasy.Message{
		{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}},
		{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{finalized, fantasy.TextPart{Text: "answer"}}},
		{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{legacy}},
	}
	compactionModel := chatprovider.NewModel(&chattest.FakeModel{ProviderName: "openai", ModelName: "gpt-5-mini"}, nil)

	for _, tc := range []struct {
		name         string
		sameProvider bool
		chatModelID  string
		keepAll      bool
	}{
		// Reasoning IDs and encrypted content only resolve on the provider
		// instance that issued them.
		{name: "ForeignProviderDropsReasoning", sameProvider: false, chatModelID: compactionModel.ModelID()},
		{name: "SameModelKeepsReasoning", sameProvider: true, chatModelID: compactionModel.ModelID(), keepAll: true},
		{name: "SameProviderDifferentModelDropsReasoning", sameProvider: true, chatModelID: "gpt-5.4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			chatProviderID := uuid.New()
			compactionProviderID := uuid.New()
			if tc.sameProvider {
				compactionProviderID = chatProviderID
			}
			sanitized := runSanitizeCompactionPrompt(t, prompt, compactionModel, chatProviderID, compactionProviderID, tc.chatModelID)
			if tc.keepAll {
				require.Equal(t, prompt, sanitized)
				return
			}
			require.Len(t, sanitized, 2)
			require.Equal(t, []fantasy.MessagePart{fantasy.TextPart{Text: "answer"}}, sanitized[1].Content)
			require.Equal(t, finalized, prompt[1].Content[0])
		})
	}
}

func TestSanitizeCompactionPrompt_ReplacesUnsupportedToolMedia(t *testing.T) {
	t.Parallel()

	prompt := []fantasy.Message{{
		Role: fantasy.MessageRoleTool,
		Content: []fantasy.MessagePart{fantasy.ToolResultPart{
			ToolCallID: "call-1",
			Output:     fantasy.ToolResultOutputContentMedia{Data: "AAAA", MediaType: "image/gif", Text: "Tool output"},
		}},
	}}

	// The shared transport accepts GIF but the configured Google provider does
	// not, and the filter must run even when both models share a provider.
	compactionModel := chatprovider.NewModel(&chattest.FakeModel{ProviderName: "openai-compat", ModelName: "model"}, nil).
		WithConfiguredProvider("google")
	providerID := uuid.New()
	sanitized := runSanitizeCompactionPrompt(t, prompt, compactionModel, providerID, providerID, compactionModel.ModelID())

	require.Len(t, sanitized, 1)
	result, ok := sanitized[0].Content[0].(fantasy.ToolResultPart)
	require.True(t, ok)
	text, ok := result.Output.(fantasy.ToolResultOutputContentText)
	require.True(t, ok, "expected text output, got %T", result.Output)
	require.Equal(t, "The tool returned image/gif content, which cannot be displayed.\n\nTool output", text.Text)
}
