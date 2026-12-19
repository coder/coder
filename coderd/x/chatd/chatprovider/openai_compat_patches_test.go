package chatprovider_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/codersdk"
)

const aiGatewayBaseURL = "http://coder-aibridge/v1"

// generateOpenAICompatRequest returns the chat completions body an
// openai-compat client sends to AI Gateway.
func generateOpenAICompatRequest(t *testing.T, modelID string, callConfig codersdk.ChatModelCallConfig) map[string]any {
	t.Helper()

	transport := &captureChatCompletionTransport{}
	model, err := chatprovider.ModelFromConfig(
		fantasyopenaicompat.Name,
		modelID,
		chatprovider.ProviderAPIKeys{
			ByProvider: map[string]string{
				fantasyopenaicompat.Name: "test-key",
			},
			BaseURLByProvider: map[string]string{
				fantasyopenaicompat.Name: aiGatewayBaseURL,
			},
		},
		chatprovider.UserAgent(),
		nil,
		&http.Client{Transport: transport},
		nil,
	)
	require.NoError(t, err)

	_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{
		Prompt:          geminiOpenAICompatToolPrompt(),
		ProviderOptions: chatprovider.ProviderOptionsForCall(model, callConfig, nil),
	})
	require.NoError(t, err)
	require.NotNil(t, transport.body)
	return transport.body
}

type captureChatCompletionTransport struct {
	body map[string]any
}

func (ct *captureChatCompletionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	_ = req.Body.Close()
	if strings.HasSuffix(req.URL.Path, "/chat/completions") {
		ct.body = map[string]any{}
		if err := json.Unmarshal(body, &ct.body); err != nil {
			return nil, err
		}
	}

	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
		},
		Body: io.NopCloser(strings.NewReader(`{
			"id":"chatcmpl-test",
			"object":"chat.completion",
			"created":0,
			"model":"gemini-3.5-flash",
			"choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}
		}`)),
	}, nil
}

func geminiOpenAICompatToolPrompt() []fantasy.Message {
	return []fantasy.Message{
		{
			Role: fantasy.MessageRoleUser,
			Content: []fantasy.MessagePart{
				fantasy.TextPart{Text: "previous turn"},
			},
		},
		{
			Role: fantasy.MessageRoleAssistant,
			Content: []fantasy.MessagePart{
				fantasy.ToolCallPart{ToolCallID: "previous-call", ToolName: "previous_tool", Input: `{}`},
			},
		},
		{
			Role: fantasy.MessageRoleTool,
			Content: []fantasy.MessagePart{
				fantasy.ToolResultPart{
					ToolCallID: "previous-call",
					Output:     fantasy.ToolResultOutputContentText{Text: `{}`},
				},
			},
		},
		{
			Role: fantasy.MessageRoleUser,
			Content: []fantasy.MessagePart{
				fantasy.TextPart{Text: "current turn"},
			},
		},
		{
			Role: fantasy.MessageRoleAssistant,
			Content: []fantasy.MessagePart{
				fantasy.ToolCallPart{ToolCallID: "current-call-a", ToolName: "first_tool", Input: `{}`},
				fantasy.ToolCallPart{ToolCallID: "current-call-b", ToolName: "parallel_tool", Input: `{}`},
			},
		},
		{
			Role: fantasy.MessageRoleTool,
			Content: []fantasy.MessagePart{
				fantasy.ToolResultPart{
					ToolCallID: "current-call-a",
					Output:     fantasy.ToolResultOutputContentText{Text: `{}`},
				},
			},
		},
		{
			Role: fantasy.MessageRoleAssistant,
			Content: []fantasy.MessagePart{
				fantasy.ToolCallPart{
					ToolCallID: "current-call-c",
					ToolName:   "second_step_tool",
					Input:      `{}`,
				},
			},
		},
	}
}

func TestModelFromConfig_GeminiOpenAICompatThinkingConfig(t *testing.T) {
	t.Parallel()

	effortConfig := codersdk.ChatModelCallConfig{
		ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: ptr.Ref("medium"), Max: ptr.Ref("max")},
	}

	// Only AI Gateway knows the upstream, so the effort travels in both
	// forms: Google needs thinking_config, other upstreams reasoning_effort.
	t.Run("Gemini 3 states the effort as a thinking level too", func(t *testing.T) {
		t.Parallel()

		body := generateOpenAICompatRequest(t, "google/gemini-3-flash-preview", effortConfig)

		require.Equal(t, "medium", body["reasoning_effort"])
		extraBody := body["extra_body"].(map[string]any)
		google := extraBody["google"].(map[string]any)
		require.Equal(t, map[string]any{
			"include_thoughts": true,
			"thinking_level":   "medium",
		}, google["thinking_config"])
	})

	t.Run("A level the model refuses moves up in both forms", func(t *testing.T) {
		t.Parallel()

		config := effortConfig
		config.Capabilities.ReasoningEfforts = []string{"low", "high"}
		body := generateOpenAICompatRequest(t, "gemini-3-pro-preview", config)

		require.Equal(t, "high", body["reasoning_effort"])
		extraBody := body["extra_body"].(map[string]any)
		google := extraBody["google"].(map[string]any)
		require.Equal(t, map[string]any{
			"include_thoughts": true,
			"thinking_level":   "high",
		}, google["thinking_config"])
	})

	t.Run("A listed xhigh is stated as thinking_level xhigh", func(t *testing.T) {
		t.Parallel()

		body := generateOpenAICompatRequest(t, "google/gemini-4-neon", codersdk.ChatModelCallConfig{
			ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: ptr.Ref("xhigh"), Max: ptr.Ref("max")},
			Capabilities:    codersdk.ChatModelCapabilities{ReasoningEfforts: []string{"low", "medium", "high", "xhigh"}},
		})

		require.Equal(t, "xhigh", body["reasoning_effort"])
		extraBody := body["extra_body"].(map[string]any)
		google := extraBody["google"].(map[string]any)
		require.Equal(t, map[string]any{
			"include_thoughts": true,
			"thinking_level":   "xhigh",
		}, google["thinking_config"])
	})

	t.Run("Reasoning off sends neither form", func(t *testing.T) {
		t.Parallel()

		config := effortConfig
		config.Capabilities.Reasoning = ptr.Ref(false)
		config.ProviderOptions = &codersdk.ChatModelProviderOptions{
			Google: &codersdk.ChatModelGoogleProviderOptions{
				ThinkingConfig: &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: ptr.Ref("high")},
			},
		}
		body := generateOpenAICompatRequest(t, "gemini-3-flash-preview", chatprovider.DropReasoningSettingsWhenOff(config))

		require.NotContains(t, body, "reasoning_effort")
		require.NotContains(t, body, "extra_body")
	})
}

func TestModelFromConfig_GeminiOpenAICompatThoughtStreaming(t *testing.T) {
	t.Parallel()

	stream := strings.Join([]string{
		`data: {"choices":[{"delta":{"role":"assistant","content":"<thought>**Calculating**\n\nStep one.","extra_content":{"google":{"thought":true}}},"index":0}],"object":"chat.completion.chunk"}`,
		``,
		`data: {"choices":[{"delta":{"content":"More thinking.","extra_content":{"google":{"thought":true}}},"index":0}],"object":"chat.completion.chunk"}`,
		``,
		`data: {"choices":[{"delta":{"content":"</thought>The answer is "},"index":0}],"object":"chat.completion.chunk"}`,
		``,
		`data: {"choices":[{"delta":{"content":"391."},"index":0,"finish_reason":"stop"}],"object":"chat.completion.chunk"}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")
	transport := &sseChatCompletionTransport{stream: stream}
	model, err := chatprovider.ModelFromConfig(
		fantasyopenaicompat.Name,
		"gemini-3-flash-preview",
		chatprovider.ProviderAPIKeys{
			ByProvider: map[string]string{
				fantasyopenaicompat.Name: "test-key",
			},
			BaseURLByProvider: map[string]string{
				fantasyopenaicompat.Name: aiGatewayBaseURL,
			},
		},
		chatprovider.UserAgent(),
		nil,
		&http.Client{Transport: transport},
		nil,
	)
	require.NoError(t, err)

	parts, err := model.LanguageModel().Stream(t.Context(), fantasy.Call{
		Prompt: []fantasy.Message{{
			Role:    fantasy.MessageRoleUser,
			Content: []fantasy.MessagePart{fantasy.TextPart{Text: "What is 17*23?"}},
		}},
	})
	require.NoError(t, err)

	var reasoning, text strings.Builder
	sawReasoningEnd := false
	for part := range parts {
		switch part.Type {
		case fantasy.StreamPartTypeReasoningDelta:
			_, _ = reasoning.WriteString(part.Delta)
		case fantasy.StreamPartTypeReasoningEnd:
			sawReasoningEnd = true
		case fantasy.StreamPartTypeTextDelta:
			_, _ = text.WriteString(part.Delta)
		}
	}

	require.Equal(t, "**Calculating**\n\nStep one.More thinking.", reasoning.String())
	require.True(t, sawReasoningEnd)
	require.Equal(t, "The answer is 391.", text.String())
}

type sseChatCompletionTransport struct {
	stream string
}

func (st *sseChatCompletionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	_, _ = io.ReadAll(req.Body)
	_ = req.Body.Close()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type": []string{"text/event-stream"},
		},
		Body: io.NopCloser(strings.NewReader(st.stream)),
	}, nil
}

func TestModelFromConfig_GeminiOpenAICompatPinnedThinkingConfig(t *testing.T) {
	t.Parallel()

	transport := &captureChatCompletionTransport{}
	model, err := chatprovider.ModelFromConfig(
		fantasyopenaicompat.Name,
		"gemini-3-flash-preview",
		chatprovider.ProviderAPIKeys{
			ByProvider: map[string]string{
				fantasyopenaicompat.Name: "test-key",
			},
			BaseURLByProvider: map[string]string{
				fantasyopenaicompat.Name: aiGatewayBaseURL,
			},
		},
		chatprovider.UserAgent(),
		nil,
		&http.Client{Transport: transport},
		nil,
	)
	require.NoError(t, err)

	// A Google-configured pinned thinking level must reach the compat
	// request as extra_body, and the per-turn effort must override it.
	requestedEffort := "low"
	providerOptions := chatprovider.ProviderOptionsForCall(model, codersdk.ChatModelCallConfig{
		ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{
			Default: ptr.Ref("medium"),
			Max:     ptr.Ref("max"),
		},
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			Google: &codersdk.ChatModelGoogleProviderOptions{
				ThinkingConfig: &codersdk.ChatModelGoogleThinkingConfig{
					ThinkingLevel:   ptr.Ref("high"),
					IncludeThoughts: ptr.Ref(false),
				},
			},
		},
	}, &requestedEffort)

	_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{
		Prompt: []fantasy.Message{{
			Role:    fantasy.MessageRoleUser,
			Content: []fantasy.MessagePart{fantasy.TextPart{Text: "current turn"}},
		}},
		ProviderOptions: providerOptions,
	})
	require.NoError(t, err)
	require.NotNil(t, transport.body)

	require.Equal(t, "low", transport.body["reasoning_effort"])
	extraBody, ok := transport.body["extra_body"].(map[string]any)
	require.True(t, ok, "pinned Google thinking config must reach the request as extra_body")
	google := extraBody["google"].(map[string]any)
	require.Equal(t, map[string]any{
		"include_thoughts": false,
		"thinking_level":   "low",
	}, google["thinking_config"])
}

func TestProviderOptionsForCall_GoogleThinkingConfigSkipsNonCompatClients(t *testing.T) {
	t.Parallel()

	model, err := chatprovider.ModelFromConfig(fantasyopenai.Name, "gemini-3-flash-preview", chatprovider.ProviderAPIKeys{
		ByProvider: map[string]string{fantasyopenai.Name: "test-key"},
	}, chatprovider.UserAgent(), nil, nil, nil)
	require.NoError(t, err)

	providerOptions := chatprovider.ProviderOptionsForCall(model, codersdk.ChatModelCallConfig{
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			Google: &codersdk.ChatModelGoogleProviderOptions{
				ThinkingConfig: &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: ptr.Ref("high")},
			},
		},
	}, nil)
	require.NotContains(t, providerOptions, fantasyopenaicompat.Name)
}

// TestProviderOptionsForCall_ModelData checks that a call to each model in the
// model capability data that the OpenAI-compatible client serves reads the row
// of the model's own provider type: it sends the lowest level the row lists,
// and a call to a Gemini model states that level in the form the row gives.
func TestProviderOptionsForCall_ModelData(t *testing.T) {
	t.Parallel()

	config := codersdk.ChatModelCallConfig{
		ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: ptr.Ref("none"), Max: ptr.Ref("max")},
	}
	for providerType, models := range modelCapabilityData(t) {
		if !chatprovider.AgentsSupportsProvider(string(providerType)) {
			continue
		}
		for modelID, capabilities := range models {
			if chatprovider.ClientProvider(providerType, modelID) != fantasyopenaicompat.Name {
				continue
			}
			name := string(providerType) + "/" + modelID
			model, err := chatprovider.ModelFromConfig(fantasyopenaicompat.Name, modelID, chatprovider.ProviderAPIKeys{
				ByProvider:        map[string]string{fantasyopenaicompat.Name: "test-key"},
				BaseURLByProvider: map[string]string{fantasyopenaicompat.Name: aiGatewayBaseURL},
			}, chatprovider.UserAgent(), nil, nil, nil)
			require.NoError(t, err)
			model = model.WithConfiguredProvider(string(providerType))

			options, _ := chatprovider.ProviderOptionsForCall(model, config, nil)[fantasyopenaicompat.Name].(*fantasyopenaicompat.ProviderOptions)
			if !capabilities.Reasoning {
				require.Nil(t, options, name)
				continue
			}
			require.NotNil(t, options, name)
			require.NotNil(t, options.ReasoningEffort, name)
			if len(capabilities.ReasoningEfforts) > 0 {
				require.EqualValues(t, capabilities.ReasoningEfforts[0], *options.ReasoningEffort, name)
			}
			if providerType != database.AIProviderTypeGoogle || !strings.HasPrefix(modelID, "gemini-") {
				continue
			}
			extraBody, _ := options.ExtraBody["extra_body"].(map[string]any)
			google, _ := extraBody["google"].(map[string]any)
			form := "thinking_level"
			if capabilities.ThinkingBudget != nil {
				form = "thinking_budget"
			}
			require.Contains(t, google["thinking_config"], form, name)
		}
	}
}
