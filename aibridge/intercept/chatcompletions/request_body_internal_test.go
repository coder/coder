package chatcompletions

import (
	"encoding/json"
	"testing"

	"github.com/openai/openai-go/v3/option"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/coderd/x/googleopenai"
)

func TestGoogleOpenAICompatThoughtSignaturePatchSurvivesParamRoundTrip(t *testing.T) {
	t.Parallel()

	const originalSignature = "SIG123"
	raw := []byte(`{
		"model":"gemini-3.5-flash",
		"stream":true,
		"messages":[
			{"role":"user","content":"write a file"},
			{
				"role":"assistant",
				"content":"I'll search for available workspace templates.",
				"tool_calls":[
					{
						"id":"pbk491lp",
						"function":{"arguments":"{}","name":"list_templates"},
						"type":"function",
						"extra_content":{"google":{"thought_signature":"` + originalSignature + `"}}
					},
					{"id":"unsigned","type":"function","function":{"name":"list_templates","arguments":"{}"}}
				]
			},
			{"role":"tool","tool_call_id":"pbk491lp","content":"{}"},
			{
				"role":"assistant",
				"tool_calls":[{"id":"other-model","type":"function","function":{"name":"list_templates","arguments":"{}"}}]
			}
		]
	}`)

	var req ChatCompletionNewParamsWrapper
	require.NoError(t, json.Unmarshal(raw, &req))

	body, err := (&interceptionBase{
		req: &req,
		cfg: intercept.Config{BaseURL: "https://example.com/v1/"},
	}).chatCompletionRequestBody()
	require.NoError(t, err)
	require.Empty(t, googleThoughtSignatureFromBody(t, body, 1, 0), "only Google accepts extra_content")

	body, err = (&interceptionBase{
		req: &req,
		cfg: intercept.Config{BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/"},
	}).chatCompletionRequestBody()
	require.NoError(t, err)
	require.Equal(t, originalSignature, googleThoughtSignatureFromBody(t, body, 1, 0))
	require.Empty(t, googleThoughtSignatureFromBody(t, body, 1, 1), "Google signs only the first parallel call")
	require.Equal(t, googleopenai.DummyThoughtSignature, googleThoughtSignatureFromBody(t, body, 3, 0), "an unsigned step gets the placeholder")
}

func TestGoogleOpenAICompatChatCompletionRequestOptions(t *testing.T) {
	t.Parallel()

	var req ChatCompletionNewParamsWrapper
	require.NoError(t, json.Unmarshal([]byte(`{
		"model":"gemini-3.5-flash",
		"messages":[
			{"role":"user","content":"current turn"},
			{
				"role":"assistant",
				"tool_calls":[{"id":"call-1","function":{"arguments":"{}","name":"list_templates"},"type":"function"}]
			}
		]
	}`), &req))

	opts := make([]option.RequestOption, 1)
	updated, overrideBody, err := (&interceptionBase{
		req: &req,
		cfg: intercept.Config{BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/"},
	}).chatCompletionRequestOptions(opts)
	require.NoError(t, err)
	require.True(t, overrideBody)
	require.Len(t, opts, 1)
	require.Len(t, updated, 2)
}

func googleThoughtSignatureFromBody(t *testing.T, body []byte, messageIndex int, toolCallIndex int) string {
	t.Helper()

	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	messages, ok := payload["messages"].([]any)
	require.True(t, ok)
	require.Greater(t, len(messages), messageIndex)
	message, ok := messages[messageIndex].(map[string]any)
	require.True(t, ok)
	toolCalls, ok := message["tool_calls"].([]any)
	require.True(t, ok)
	require.Greater(t, len(toolCalls), toolCallIndex)
	toolCall, ok := toolCalls[toolCallIndex].(map[string]any)
	require.True(t, ok)
	extraContent, _ := toolCall["extra_content"].(map[string]any)
	google, _ := extraContent["google"].(map[string]any)
	signature, _ := google["thought_signature"].(string)
	return signature
}

func TestGoogleOpenAICompatExtraBodySurvivesParamRoundTrip(t *testing.T) {
	t.Parallel()

	raw := []byte(`{
		"model":"gemini-3-flash-preview",
		"stream":true,
		"reasoning_effort":"high",
		"extra_body":{"google":{"thinking_config":{"include_thoughts":true,"thinking_level":"high"}}},
		"messages":[{"role":"user","content":"current turn"}]
	}`)

	var req ChatCompletionNewParamsWrapper
	require.NoError(t, json.Unmarshal(raw, &req))

	roundTripped, err := json.Marshal(req.ChatCompletionNewParams)
	require.NoError(t, err)
	require.NotContains(t, string(roundTripped), "extra_body",
		"openai-go drops extra_body during the typed param round-trip")

	body, err := (&interceptionBase{
		req: &req,
		cfg: intercept.Config{BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/"},
	}).chatCompletionRequestBody()
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, json.Unmarshal(body, &payload))
	require.Equal(t, map[string]any{
		"google": map[string]any{
			"thinking_config": map[string]any{
				"include_thoughts": true,
				"thinking_level":   "high",
			},
		},
	}, payload["extra_body"])
	require.NotContains(t, payload, "reasoning_effort",
		"Google rejects reasoning_effort next to a thinking_config")
}

func TestGoogleOpenAICompatExtraBodyAndCacheControlCoexist(t *testing.T) {
	t.Parallel()

	var req ChatCompletionNewParamsWrapper
	require.NoError(t, json.Unmarshal([]byte(`{
		"model":"gemini-3-flash-preview",
		"extra_body":{"google":{"thinking_config":{"include_thoughts":true}}},
		"messages":[{"role":"user","content":[{"type":"text","text":"current turn","cache_control":{"type":"ephemeral"}}]}]
	}`), &req))

	body, err := (&interceptionBase{
		req: &req,
		cfg: intercept.Config{BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/"},
	}).chatCompletionRequestBody()
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(body, "extra_body.google.thinking_config.include_thoughts").Bool())
	require.Equal(t, "ephemeral", gjson.GetBytes(body, "messages.0.content.0.cache_control.type").String())
}

func TestGoogleOpenAICompatExtraBodyNotForwardedToOtherUpstreams(t *testing.T) {
	t.Parallel()

	var req ChatCompletionNewParamsWrapper
	require.NoError(t, json.Unmarshal([]byte(`{
		"model":"gpt-4o",
		"reasoning_effort":"high",
		"extra_body":{"google":{"thinking_config":{"include_thoughts":true}}},
		"messages":[{"role":"user","content":"current turn"}]
	}`), &req))

	body, err := (&interceptionBase{
		req: &req,
		cfg: intercept.Config{BaseURL: "https://api.openai.com/v1"},
	}).chatCompletionRequestBody()
	require.NoError(t, err)
	require.NotContains(t, string(body), "extra_body")
	require.Equal(t, "high", gjson.GetBytes(body, "reasoning_effort").String())
}
