package chatprovider_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
)

func captureOpenAI(t *testing.T, modelID string, cfg *codersdk.ChatModelCallConfig, call fantasy.Call) (chatprovider.Model, string, map[string]any) {
	t.Helper()
	type rec struct {
		path string
		body []byte
	}
	ch := make(chan rec, 1)
	url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		ch <- rec{req.URL.Path, req.RawBody}
		return chattest.OpenAINonStreamingResponse("ok")
	})
	m, err := chatprovider.ModelFromConfig(fantasyopenai.Name, modelID, chatprovider.ProviderAPIKeys{
		ByProvider: map[string]string{fantasyopenai.Name: "k"}, BaseURLByProvider: map[string]string{fantasyopenai.Name: url},
	}, chatprovider.UserAgent(), nil, nil, cfg)
	require.NoError(t, err)
	if len(call.Prompt) == 0 {
		call.Prompt = []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}}}
	}
	_, err = m.LanguageModel().Generate(context.Background(), call)
	require.NoError(t, err)
	r := <-ch
	var body map[string]any
	require.NoError(t, json.Unmarshal(r.body, &body))
	return m, r.path, body
}

func TestOpenAITransportAndReasoningModes(t *testing.T) {
	t.Parallel()

	t.Run("TransportConsumersAgree", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			model     string
			override  *bool
			wantPath  string
			wantOpts  fantasy.ProviderOptionsData
			wantAudio bool
		}{
			{"gpt-4o", nil, "/responses", &fantasyopenai.ResponsesProviderOptions{}, false},
			{"babbage-002", nil, "/chat/completions", &fantasyopenai.ProviderOptions{}, true},
			{"babbage-002", new(true), "/responses", &fantasyopenai.ResponsesProviderOptions{}, false},
			{"gpt-4o", new(false), "/chat/completions", &fantasyopenai.ProviderOptions{}, true},
			{"gpt-6-astra", nil, "/responses", &fantasyopenai.ResponsesProviderOptions{}, false},
			{"gpt-6-astra", new(false), "/chat/completions", &fantasyopenai.ProviderOptions{}, true},
		} {
			m, path, _ := captureOpenAI(t, tc.model, &codersdk.ChatModelCallConfig{OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: tc.override}}, fantasy.Call{})
			require.Equal(t, tc.wantPath, path, tc.model)
			opts := chatprovider.ProviderOptionsForCall(m, codersdk.ChatModelCallConfig{ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ServiceTier: new("auto")}}}, nil)
			require.IsType(t, tc.wantOpts, opts[fantasyopenai.Name])
			effOpts := chatprovider.ProviderOptionsForCall(m, codersdk.ChatModelCallConfig{ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("high"), Max: new("high")}}, nil)
			require.IsType(t, tc.wantOpts, effOpts[fantasyopenai.Name])
			require.Equal(t, tc.wantAudio, m.AcceptsFilePartMediaType("audio/mpeg"))
		}
	})

	t.Run("ReasoningModeAndOverrides", func(t *testing.T) {
		t.Parallel()

		// ReasoningMode alone snapshots config and selects Responses API.
		for _, id := range []string{"gpt-5.6", "gpt-4o", "gpt-daybreak-blue-latest"} {
			cfg := &codersdk.ChatModelCallConfig{ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ReasoningMode: new("pro")}}}
			ch := make(chan []byte, 1)
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				ch <- req.RawBody
				return chattest.OpenAINonStreamingResponse("ok")
			})
			m, err := chatprovider.ModelFromConfig("openai", id, chatprovider.ProviderAPIKeys{ByProvider: map[string]string{"openai": "k"}, BaseURLByProvider: map[string]string{"openai": url}}, chatprovider.UserAgent(), nil, nil, cfg)
			require.NoError(t, err)
			require.True(t, m.Transport().UsesResponses())
			*cfg.ProviderOptions.OpenAI.ReasoningMode = "standard" // mutating after construction must not affect client
			require.NoError(t, generateHello(t.Context(), m))
			var body map[string]any
			require.NoError(t, json.Unmarshal(<-ch, &body))
			require.Equal(t, map[string]any{"mode": "pro"}, body["reasoning"])
			require.NotContains(t, body, "reasoning.mode")
		}

		// ReasoningMode implies Responses reasoning model (drops temperature, keeps effort+summary+mode).
		proCfg := codersdk.ChatModelCallConfig{
			ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("high"), Max: new("high")},
			ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ReasoningMode: new("pro"), ReasoningSummary: new("auto")}},
		}
		ch := make(chan []byte, 1)
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			ch <- req.RawBody
			return chattest.OpenAINonStreamingResponse("ok")
		})
		pm, err := chatprovider.ModelFromConfig(fantasyopenai.Name, "gpt-daybreak-blue-latest", chatprovider.ProviderAPIKeys{ByProvider: map[string]string{fantasyopenai.Name: "k"}, BaseURLByProvider: map[string]string{fantasyopenai.Name: url}}, chatprovider.UserAgent(), nil, nil, &proCfg)
		require.NoError(t, err)
		_, err = pm.LanguageModel().Generate(t.Context(), fantasy.Call{
			Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}}}, Temperature: new(0.7),
			ProviderOptions: chatprovider.ProviderOptionsForCall(pm, proCfg, nil),
		})
		require.NoError(t, err)
		var proBody map[string]any
		require.NoError(t, json.Unmarshal(<-ch, &proBody))
		require.Equal(t, map[string]any{"effort": "high", "summary": "auto", "mode": "pro"}, proBody["reasoning"])
		require.NotContains(t, proBody, "temperature")

		// Capabilities.Reasoning override matrix + snapshot safety.
		for _, tc := range []struct {
			model         string
			ovr           *bool
			wantReasoning bool
		}{
			{"gpt-4o", new(true), true}, {"gpt-5", new(false), false}, {"gpt-5", nil, true},
			{"brand-new-model", nil, true}, {"gpt-4o", nil, false}, {"gpt-6-astra", nil, true},
		} {
			bch := make(chan []byte, 1)
			u := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				bch <- req.RawBody
				return chattest.OpenAINonStreamingResponse("ok")
			})
			var ovrCopy *bool
			if tc.ovr != nil {
				ovrCopy = new(*tc.ovr)
			}
			m, err := chatprovider.ModelFromConfig(fantasyopenai.Name, tc.model, chatprovider.ProviderAPIKeys{ByProvider: map[string]string{fantasyopenai.Name: "k"}, BaseURLByProvider: map[string]string{fantasyopenai.Name: u}}, chatprovider.UserAgent(), nil, nil, &codersdk.ChatModelCallConfig{
				OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(true)}, Capabilities: codersdk.ChatModelCapabilities{Reasoning: ovrCopy},
			})
			require.NoError(t, err)
			if ovrCopy != nil {
				*ovrCopy = !*ovrCopy
			}
			_, err = m.LanguageModel().Generate(t.Context(), fantasy.Call{
				Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}}}, Temperature: new(0.7), TopP: new(0.9),
				ProviderOptions: chatprovider.ProviderOptionsForCall(m, codersdk.ChatModelCallConfig{
					ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("high"), Max: new("high")},
					ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ReasoningSummary: new("auto")}},
				}, nil),
			})
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, json.Unmarshal(<-bch, &body))
			if tc.wantReasoning {
				require.Equal(t, map[string]any{"effort": "high", "summary": "auto"}, body["reasoning"])
				require.NotContains(t, body, "temperature")
			} else {
				require.NotContains(t, body, "reasoning")
				require.Equal(t, 0.7, body["temperature"])
				require.Equal(t, 0.9, body["top_p"])
			}
		}
	})

	t.Run("EncryptedReasoningInclude", func(t *testing.T) {
		t.Parallel()
		const enc = string(fantasyopenai.IncludeReasoningEncryptedContent)
		const fs = string(fantasyopenai.IncludeFileSearchCallResults)
		eff := &codersdk.ChatModelReasoningEffortConfig{Default: new("high"), Max: new("high")}
		for _, tc := range []struct {
			useResp   bool
			cfg       codersdk.ChatModelCallConfig
			wantInc   []any
			wantStore any
		}{
			{true, codersdk.ChatModelCallConfig{}, []any{enc}, false},
			{true, codersdk.ChatModelCallConfig{ReasoningEffort: eff}, []any{enc}, false},
			{true, codersdk.ChatModelCallConfig{ReasoningEffort: eff, ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{Store: new(true), Include: []string{fs}}}}, []any{fs, enc}, true},
			{false, codersdk.ChatModelCallConfig{ReasoningEffort: eff}, nil, nil},
		} {
			bch := make(chan []byte, 1)
			u := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				bch <- req.RawBody
				return chattest.OpenAINonStreamingResponse("ok")
			})
			m, err := chatprovider.ModelFromConfig(fantasyopenai.Name, "gpt-5", chatprovider.ProviderAPIKeys{ByProvider: map[string]string{fantasyopenai.Name: "k"}, BaseURLByProvider: map[string]string{fantasyopenai.Name: u}}, chatprovider.UserAgent(), nil, nil, &codersdk.ChatModelCallConfig{OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: &tc.useResp}})
			require.NoError(t, err)
			_, err = m.LanguageModel().Generate(t.Context(), fantasy.Call{
				Prompt:          []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}}},
				ProviderOptions: chatprovider.ProviderOptionsForCall(m, tc.cfg, nil),
			})
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, json.Unmarshal(<-bch, &body))
			if !tc.useResp {
				require.NotContains(t, body, "include")
			} else {
				require.Equal(t, tc.wantInc, body["include"])
				require.Equal(t, tc.wantStore, body["store"])
			}
		}
	})
}

func TestGeminiOpenAICompatWireBehavior(t *testing.T) {
	t.Parallel()

	genCompat := func(modelID string, cfg codersdk.ChatModelCallConfig, reqEff *string) map[string]any {
		var captured map[string]any
		hc := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			b, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			_ = req.Body.Close()
			if strings.HasSuffix(req.URL.Path, "/chat/completions") {
				require.NoError(t, json.Unmarshal(b, &captured))
			}
			return &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"id":"c","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)),
			}, nil
		})}
		m, err := chatprovider.ModelFromConfig(fantasyopenaicompat.Name, modelID, chatprovider.ProviderAPIKeys{
			ByProvider: map[string]string{fantasyopenaicompat.Name: "k"}, BaseURLByProvider: map[string]string{fantasyopenaicompat.Name: "http://coder-aibridge/v1"},
		}, chatprovider.UserAgent(), nil, hc, nil)
		require.NoError(t, err)
		_, err = m.LanguageModel().Generate(t.Context(), fantasy.Call{
			Prompt:          []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}}},
			ProviderOptions: chatprovider.ProviderOptionsForCall(m, cfg, reqEff),
		})
		require.NoError(t, err)
		return captured
	}

	medCfg := codersdk.ChatModelCallConfig{ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("medium"), Max: new("max")}}
	for _, tc := range []struct {
		model, wantEff string
		cfg            codersdk.ChatModelCallConfig
		reqEff         *string
		wantTC         map[string]any
	}{
		{"google/gemini-3-flash-preview", "medium", medCfg, nil, map[string]any{"include_thoughts": true, "thinking_level": "medium"}},
		{"gemini-2.5-flash", "medium", medCfg, nil, map[string]any{"include_thoughts": true, "thinking_budget": float64(8192)}},
		{"google/gemini-4-neon", "xhigh", codersdk.ChatModelCallConfig{ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("xhigh"), Max: new("max")}}, nil, map[string]any{"include_thoughts": true, "thinking_level": "xhigh"}},
		{"gemini-3-flash-preview", "low", codersdk.ChatModelCallConfig{
			ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("low"), Max: new("max")},
			ProviderOptions: &codersdk.ChatModelProviderOptions{Google: &codersdk.ChatModelGoogleProviderOptions{ThinkingConfig: &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high"), IncludeThoughts: new(false)}}},
		}, new("low"), map[string]any{"include_thoughts": false, "thinking_level": "low"}},
	} {
		body := genCompat(tc.model, tc.cfg, tc.reqEff)
		require.Equal(t, tc.wantEff, body["reasoning_effort"], tc.model)
		require.Equal(t, tc.wantTC, body["extra_body"].(map[string]any)["google"].(map[string]any)["thinking_config"], tc.model)
	}

	// Reasoning off omits both reasoning_effort and extra_body.
	offCfg := medCfg
	offCfg.Capabilities.Reasoning = new(false)
	offCfg.ProviderOptions = &codersdk.ChatModelProviderOptions{Google: &codersdk.ChatModelGoogleProviderOptions{ThinkingConfig: &codersdk.ChatModelGoogleThinkingConfig{ThinkingLevel: new("high")}}}
	offBody := genCompat("gemini-3-flash-preview", chatprovider.DropReasoningSettingsWhenOff(offCfg), nil)
	require.NotContains(t, offBody, "reasoning_effort")
	require.NotContains(t, offBody, "extra_body")

	// SSE thought streaming strips <thought> tags into ReasoningDelta + ReasoningEnd.
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"role":"assistant","content":"<thought>**Calculating**\n\nStep one.","extra_content":{"google":{"thought":true}}},"index":0}],"object":"chat.completion.chunk"}`, ``,
		`data: {"choices":[{"delta":{"content":"More thinking.","extra_content":{"google":{"thought":true}}},"index":0}],"object":"chat.completion.chunk"}`, ``,
		`data: {"choices":[{"delta":{"content":"</thought>The answer is "},"index":0}],"object":"chat.completion.chunk"}`, ``,
		`data: {"choices":[{"delta":{"content":"391."},"index":0,"finish_reason":"stop"}],"object":"chat.completion.chunk"}`, ``,
		`data: [DONE]`, ``,
	}, "\n")
	hc := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		_, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})}
	m, err := chatprovider.ModelFromConfig(fantasyopenaicompat.Name, "gemini-3-flash-preview", chatprovider.ProviderAPIKeys{
		ByProvider: map[string]string{fantasyopenaicompat.Name: "k"}, BaseURLByProvider: map[string]string{fantasyopenaicompat.Name: "http://coder-aibridge/v1"},
	}, chatprovider.UserAgent(), nil, hc, nil)
	require.NoError(t, err)
	parts, err := m.LanguageModel().Stream(t.Context(), fantasy.Call{Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "17*23?"}}}}})
	require.NoError(t, err)
	var reasoning, text strings.Builder
	var ended bool
	for p := range parts {
		switch p.Type {
		case fantasy.StreamPartTypeReasoningDelta:
			reasoning.WriteString(p.Delta)
		case fantasy.StreamPartTypeReasoningEnd:
			ended = true
		case fantasy.StreamPartTypeTextDelta:
			text.WriteString(p.Delta)
		}
	}
	require.Equal(t, "**Calculating**\n\nStep one.More thinking.", reasoning.String())
	require.True(t, ended)
	require.Equal(t, "The answer is 391.", text.String())
}
