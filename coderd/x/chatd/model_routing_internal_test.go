package chatd

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatopenai"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/codersdk"
)

type aibridgeTestFactory struct {
	mu           sync.Mutex
	providerName string
	source       aibridge.Source
	err          error
	rt           http.RoundTripper
}

func (f *aibridgeTestFactory) TransportFor(providerName string, source aibridge.Source) (http.RoundTripper, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.providerName, f.source = providerName, source
	if f.err != nil {
		return nil, f.err
	}
	return f.rt, nil
}

func (f *aibridgeTestFactory) recorded() (string, aibridge.Source) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.providerName, f.source
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func aibridgeTestFactoryPointer(factory aibridge.TransportFactory) *atomic.Pointer[aibridge.TransportFactory] {
	var ptr atomic.Pointer[aibridge.TransportFactory]
	ptr.Store(&factory)
	return &ptr
}

func expectAIProvider(db *dbmock.MockStore, p database.AIProviderSummary) {
	db.EXPECT().GetAIProviderSummaryByID(gomock.Any(), p.ID).Return(p, nil).AnyTimes()
}
func expectAIProviderWithKey(db *dbmock.MockStore, p database.AIProviderSummary) {
	p.HasKey = true
	expectAIProvider(db, p)
}
func aibridgeTestProvider(id uuid.UUID, name string, typ database.AIProviderType) database.AIProviderSummary {
	return database.AIProviderSummary{ID: id, Name: name, Type: typ, Enabled: true}
}
func aibridgeTestRoute(p database.AIProviderSummary) aiGatewayModelRoute {
	return newAIGatewayModelRoute(p, string(p.Type), aiGatewayProviderAuth{})
}
func aibridgeTestRequest(chat database.Chat, model string) modelClientRequest {
	return modelClientRequest{Chat: chat, ModelName: model, UserAgent: chatprovider.UserAgent()}
}

const (
	openaiResponseBody       = `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"gpt-4","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
	openaiChatCompletionBody = `{"id":"chatcmpl_test","object":"chat.completion","created":0,"model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
	anthropicResponseBody    = `{"id":"msg_test","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}`
)

func openaiRoundTrip(t *testing.T, fn func(*http.Request)) roundTripFunc {
	t.Helper()
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if fn != nil {
			fn(req)
		}
		body := openaiResponseBody
		switch {
		case strings.HasSuffix(req.URL.Path, "/chat/completions"):
			body = openaiChatCompletionBody
		case strings.HasSuffix(req.URL.Path, "/messages"):
			body = anthropicResponseBody
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
}

func TestAIBridgeProviderFormatMapping(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		typ          database.AIProviderType
		model        string
		wantProvider string
		wantURL      string
	}{
		{database.AIProviderTypeOpenai, "gpt-4o", "openai", "http://coder-aibridge/v1"},
		{database.AIProviderTypeOpenaiCompat, "qwen/qwen3", "openai-compat", "http://coder-aibridge/v1"},
		{database.AIProviderTypeAnthropic, "claude-opus-4-6", "anthropic", "http://coder-aibridge"},
		{database.AIProviderTypeGoogle, "gemini-2.5-flash", "openai-compat", "http://coder-aibridge/v1"},
		{database.AIProviderTypeAzure, "gpt-4o", "openai-compat", "http://coder-aibridge/v1"},
		{database.AIProviderTypeCopilot, "gpt-4o", "openai-compat", "http://coder-aibridge/v1"},
		{database.AIProviderTypeBedrock, "anthropic.claude-sonnet-5", "anthropic", "http://coder-aibridge"},
		{database.AIProviderTypeBedrock, "claude-sonnet-4-6", "anthropic", "http://coder-aibridge"},
		{database.AIProviderTypeBedrock, "us.anthropic.claude-sonnet-4-6", "anthropic", "http://coder-aibridge"},
		{database.AIProviderTypeBedrock, "openai.gpt-5.6-luna", "openai", "http://coder-aibridge/v1"},
		{database.AIProviderTypeBedrock, "mistral.ministral-3-3b-instruct", "openai", "http://coder-aibridge/v1"},
		{database.AIProviderTypeBedrock, "", "openai", "http://coder-aibridge/v1"},
	} {
		cfg := fantasyConfigForAIBridge(tc.typ, tc.model)
		require.Equal(t, tc.wantProvider, cfg.ProviderHint)
		require.Equal(t, tc.wantURL, cfg.Keys.BaseURL(cfg.ProviderHint))
		require.Equal(t, aibridgePlaceholderAPIKey, cfg.Keys.APIKey(cfg.ProviderHint))
	}
}

func TestAIGatewayProviderAuthAndRouteResolution(t *testing.T) {
	t.Parallel()

	// Redaction check.
	auth := aiGatewayProviderAuth{Headers: map[string]string{"Authorization": "Bearer sk-user", "X-Api-Key": "sk-user"}}
	for _, s := range []string{fmt.Sprint(auth), fmt.Sprintf("%+v", auth), fmt.Sprintf("%#v", auth)} {
		require.NotContains(t, s, "sk-user")
		require.Contains(t, s, "redacted")
	}

	ctx := t.Context()
	ownerID, provID := uuid.New(), uuid.New()
	for _, tc := range []struct {
		name      string
		typ       database.AIProviderType
		model     string
		allowBYOK bool
		keyErr    error
		wantHdrs  map[string]string
		wantHint  string
	}{
		{"OpenAIUserKey", database.AIProviderTypeOpenai, "gpt-4", true, nil, map[string]string{"Authorization": "Bearer sk-user"}, "openai"},
		{"AnthropicUserKey", database.AIProviderTypeAnthropic, "claude-4", true, nil, map[string]string{"X-Api-Key": "sk-user"}, "anthropic"},
		{"OpenAICompatUserKey", database.AIProviderTypeOpenaiCompat, "qwen/qwen3", true, nil, map[string]string{"Authorization": "Bearer sk-user"}, "openai-compat"},
		{"BedrockAnthropicUserKey", database.AIProviderTypeBedrock, "us.anthropic.claude-sonnet-4-6", true, nil, map[string]string{"X-Api-Key": "sk-user"}, "bedrock"},
		{"NoUserKey", database.AIProviderTypeOpenai, "gpt-4", true, sql.ErrNoRows, nil, "openai"},
		{"BYOKDisabled", database.AIProviderTypeOpenai, "gpt-4", false, nil, nil, "openai"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := dbmock.NewMockStore(gomock.NewController(t))
			expectAIProvider(db, aibridgeTestProvider(provID, "primary", tc.typ))
			if tc.allowBYOK {
				db.EXPECT().GetUserAIProviderKeyByProviderID(gomock.Any(), database.GetUserAIProviderKeyByProviderIDParams{UserID: ownerID, AIProviderID: provID}).Return(database.UserAIProviderKey{APIKey: "sk-user"}, tc.keyErr)
			}
			route, err := (&Server{db: db, allowBYOK: tc.allowBYOK}).resolveModelRouteForConfig(ctx, ownerID, database.ChatModelConfig{ID: uuid.New(), Model: tc.model, AIProviderID: uuid.NullUUID{UUID: provID, Valid: true}})
			require.NoError(t, err)
			require.Equal(t, tc.wantHint, route.ModelProviderHint)
			if tc.wantHdrs == nil {
				require.Empty(t, route.ProviderAuth.Headers)
			} else {
				require.Equal(t, tc.wantHdrs, route.ProviderAuth.Headers)
			}
		})
	}
}

func TestAIGatewayModel_RoutingHeadersAndPayload(t *testing.T) {
	t.Parallel()

	helloCall := fantasy.Call{Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}}}}

	t.Run("ForwardsAuthAndDelegatedContext", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, model, wantAuth, wantXKey, wantToken, wantPath string
			typ                                                  database.AIProviderType
			auth                                                 aiGatewayProviderAuth
		}{
			{"OpenAI", "gpt-4", "Bearer sk-user", "", aibridgeDelegatedBYOKMarker, "/v1/responses", database.AIProviderTypeOpenai, aiGatewayProviderAuth{Headers: map[string]string{"Authorization": "Bearer sk-user"}}},
			{"Anthropic", "claude-haiku-4-5", "", "sk-user", aibridgeDelegatedBYOKMarker, "/v1/messages", database.AIProviderTypeAnthropic, aiGatewayProviderAuth{Headers: map[string]string{"X-Api-Key": "sk-user"}}},
			{"Placeholder", "gpt-4", "Bearer " + aibridgePlaceholderAPIKey, "", "", "/v1/responses", database.AIProviderTypeOpenai, aiGatewayProviderAuth{}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var gotReq *http.Request
				var gotKey string
				factory := &aibridgeTestFactory{rt: openaiRoundTrip(t, func(r *http.Request) { gotReq = r; gotKey, _ = aibridge.DelegatedAPIKeyIDFromContext(r.Context()) })}
				srv := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
				prov := aibridgeTestProvider(uuid.New(), "primary", tc.typ)
				apiKeyID := uuid.NewString()
				ctx := aibridge.WithDelegatedAPIKeyID(t.Context(), "ignored")
				m, err := srv.newModel(ctx, aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tc.model), newAIGatewayModelRoute(prov, string(tc.typ), tc.auth), modelBuildOptions{ActiveAPIKeyID: apiKeyID, RecordHTTP: true})
				require.NoError(t, err)
				_, err = m.LanguageModel().Generate(t.Context(), helloCall)
				require.NoError(t, err)
				require.Equal(t, tc.wantAuth, gotReq.Header.Get("Authorization"))
				require.Equal(t, tc.wantXKey, gotReq.Header.Get("X-Api-Key"))
				require.Equal(t, tc.wantToken, gotReq.Header.Get(aibridge.HeaderCoderToken))
				require.Equal(t, apiKeyID, gotKey)
				require.Equal(t, tc.wantPath, gotReq.URL.Path)
			})
		}
	})

	t.Run("BedrockAndResponsesAPIOverride", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, model string
			typ         database.AIProviderType
			override    *bool
			wantPath    string
		}{
			{"BedrockUnknownDefaultsResponses", "mistral.ministral-3-3b-instruct", database.AIProviderTypeBedrock, nil, "/v1/responses"},
			{"ForceResponsesOnUnknown", "gpt-9-brand-new", database.AIProviderTypeOpenai, new(true), "/v1/responses"},
			{"ForceCompletionsOnKnown", "gpt-4o", database.AIProviderTypeOpenai, new(false), "/v1/chat/completions"},
			{"UnsetKnownUsesResponses", "gpt-4o", database.AIProviderTypeOpenai, nil, "/v1/responses"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var path string
				srv := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{rt: openaiRoundTrip(t, func(r *http.Request) { path = r.URL.Path })})}
				req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tc.model)
				if tc.override != nil {
					req.CallConfig = codersdk.ChatModelCallConfig{OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: tc.override}}
				}
				m, err := srv.newModel(t.Context(), req, aibridgeTestRoute(aibridgeTestProvider(uuid.New(), "p", tc.typ)), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
				require.NoError(t, err)
				_, err = m.LanguageModel().Generate(t.Context(), helloCall)
				require.NoError(t, err)
				require.Equal(t, tc.wantPath, path)
			})
		}
	})

	t.Run("BedrockReasoningModelOverride", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, model string
			reasoning   bool
		}{
			{"On", "openai.gpt-4o", true},
			{"Off", "openai.brand-new-model", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var raw []byte
				srv := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{rt: openaiRoundTrip(t, func(r *http.Request) { raw, _ = io.ReadAll(r.Body) })})}
				req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tc.model)
				req.CallConfig = codersdk.ChatModelCallConfig{
					Capabilities:    codersdk.ChatModelCapabilities{Reasoning: new(tc.reasoning)},
					ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new(codersdk.ChatModelReasoningEffortHigh), Max: new(codersdk.ChatModelReasoningEffortHigh)},
				}
				m, err := srv.newModel(t.Context(), req, aibridgeTestRoute(aibridgeTestProvider(uuid.New(), "p", database.AIProviderTypeBedrock)), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
				require.NoError(t, err)
				call := helloCall
				call.Temperature, call.TopP, call.ProviderOptions = new(0.7), new(0.9), chatprovider.ProviderOptionsForCall(m, req.CallConfig, nil)
				_, err = m.LanguageModel().Generate(t.Context(), call)
				require.NoError(t, err)
				var body map[string]any
				require.NoError(t, json.Unmarshal(raw, &body))
				if tc.reasoning {
					require.Equal(t, map[string]any{"effort": "high"}, body["reasoning"])
					require.NotContains(t, body, "temperature")
				} else {
					require.NotContains(t, body, "reasoning")
					require.Equal(t, 0.7, body["temperature"])
					require.Equal(t, 0.9, body["top_p"])
				}
			})
		}
	})

	t.Run("ChatCompletionsTokenLimitField", func(t *testing.T) {
		t.Parallel()
		const callLimit = int64(32000)
		for _, tc := range []struct {
			name, model, wantField, absentField string
			typ                                 database.AIProviderType
			cfg                                 codersdk.ChatModelCallConfig
			wantLimit                           float64
		}{
			{"OpenAINonReasoning", "gpt-4o", "max_completion_tokens", "max_tokens", database.AIProviderTypeOpenai, codersdk.ChatModelCallConfig{OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(false)}}, float64(callLimit)},
			{"OpenAIConfiguredMax", "gpt-4o", "max_completion_tokens", "max_tokens", database.AIProviderTypeOpenai, codersdk.ChatModelCallConfig{OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(false)}, ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{MaxCompletionTokens: new(int64(16384))}}}, 16384},
			{"OpenAICompatIgnoresReasoning", "qwen/qwen3", "max_tokens", "max_completion_tokens", database.AIProviderTypeOpenaiCompat, codersdk.ChatModelCallConfig{Capabilities: codersdk.ChatModelCapabilities{Reasoning: new(true)}}, float64(callLimit)},
			{"AzureGPT6", "gpt-6-luna", "max_completion_tokens", "max_tokens", database.AIProviderTypeAzure, codersdk.ChatModelCallConfig{}, float64(callLimit)},
			{"AzureReasoningOn", "my-deploy", "max_completion_tokens", "max_tokens", database.AIProviderTypeAzure, codersdk.ChatModelCallConfig{Capabilities: codersdk.ChatModelCapabilities{Reasoning: new(true)}}, float64(callLimit)},
			{"AzureReasoningOff", "gpt-6-luna", "max_tokens", "max_completion_tokens", database.AIProviderTypeAzure, codersdk.ChatModelCallConfig{Capabilities: codersdk.ChatModelCapabilities{Reasoning: new(false)}}, float64(callLimit)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var raw []byte
				srv := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{rt: openaiRoundTrip(t, func(r *http.Request) { raw, _ = io.ReadAll(r.Body) })})}
				req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tc.model)
				req.CallConfig = tc.cfg
				m, err := srv.newModel(t.Context(), req, aibridgeTestRoute(aibridgeTestProvider(uuid.New(), "p", tc.typ)), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
				require.NoError(t, err)
				call := helloCall
				call.MaxOutputTokens, call.ProviderOptions = new(callLimit), chatprovider.ProviderOptionsForCall(m, req.CallConfig, nil)
				_, err = m.LanguageModel().Generate(t.Context(), call)
				require.NoError(t, err)
				var body map[string]any
				require.NoError(t, json.Unmarshal(raw, &body))
				require.Equal(t, tc.wantLimit, body[tc.wantField])
				require.NotContains(t, body, tc.absentField)
			})
		}
	})

	t.Run("PreservesSlashModelID", func(t *testing.T) {
		t.Parallel()
		const modelName = "anthropic/claude-opus-4.6"
		for _, tc := range []struct {
			name string
			typ  database.AIProviderType
		}{
			{"openrouter", database.AIProviderTypeOpenrouter},
			{"openai-compatible-relay", database.AIProviderTypeOpenaiCompat},
			{"openrouter", database.AIProviderTypeOpenai},
		} {
			var raw []byte
			factory := &aibridgeTestFactory{rt: openaiRoundTrip(t, func(r *http.Request) { raw, _ = io.ReadAll(r.Body) })}
			srv := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
			m, err := srv.newModel(t.Context(), aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, modelName), aibridgeTestRoute(aibridgeTestProvider(uuid.New(), tc.name, tc.typ)), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
			require.NoError(t, err)
			_, err = m.LanguageModel().Generate(t.Context(), helloCall)
			require.NoError(t, err)
			var payload struct {
				Model string `json:"model"`
			}
			require.NoError(t, json.Unmarshal(raw, &payload))
			require.Equal(t, modelName, payload.Model)
			gp, gs := factory.recorded()
			require.Equal(t, tc.name, gp)
			require.Equal(t, aibridge.SourceAgents, gs)
		}
	})
}

func TestBedrockReasoningSummary(t *testing.T) {
	t.Parallel()

	for _, summary := range []*string{nil, new("auto"), new("concise"), new("detailed"), new(""), new("other")} {
		cfg := codersdk.ChatModelCallConfig{
			Temperature: new(0.5),
			ProviderOptions: &codersdk.ChatModelProviderOptions{
				OpenAI:    &codersdk.ChatModelOpenAIProviderOptions{ReasoningSummary: summary, User: new("u")},
				Anthropic: &codersdk.ChatModelAnthropicProviderOptions{SendReasoning: new(true)},
			},
		}
		before, _ := json.Marshal(cfg)
		got := coerceBedrockReasoningSummary(database.AIProviderTypeBedrock, "openai.gpt-5.6-luna", cfg)
		after, _ := json.Marshal(cfg)
		require.JSONEq(t, string(before), string(after))
		if summary == nil || *summary == "auto" {
			require.Same(t, cfg.ProviderOptions, got.ProviderOptions)
		} else {
			require.Equal(t, "auto", *got.ProviderOptions.OpenAI.ReasoningSummary)
		}
	}
	for _, cfg := range []codersdk.ChatModelCallConfig{{}, {ProviderOptions: &codersdk.ChatModelProviderOptions{}}} {
		require.Equal(t, cfg, coerceBedrockReasoningSummary(database.AIProviderTypeBedrock, "openai.gpt-5.6-luna", cfg))
	}

	for _, tc := range []struct {
		typ         database.AIProviderType
		model       string
		wantSummary string
		wantPath    string
	}{
		{database.AIProviderTypeBedrock, "openai.gpt-5.6-luna", "auto", "/v1/responses"},
		{database.AIProviderTypeBedrock, "anthropic.claude-sonnet-4", "detailed", "/v1/messages"},
		{database.AIProviderTypeOpenai, "openai.gpt-5.6-luna", "detailed", "/v1/responses"},
	} {
		var gotPath string
		var raw []byte
		factory := &aibridgeTestFactory{rt: openaiRoundTrip(t, func(r *http.Request) { gotPath = r.URL.Path; raw, _ = io.ReadAll(r.Body) })}
		prov := aibridgeTestProvider(uuid.New(), "p", tc.typ)
		db := dbmock.NewMockStore(gomock.NewController(t))
		expectAIProvider(db, prov)
		cfg := codersdk.ChatModelCallConfig{MaxOutputTokens: new(int64(64)), ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ReasoningSummary: new("detailed")}}}
		if tc.typ == database.AIProviderTypeOpenai {
			cfg.OpenAIConfig = &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(true)}
		}
		opts, _ := json.Marshal(cfg)
		srv := &Server{db: db, logger: slogtest.Make(t, nil), aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
		resolved, err := srv.resolveModelCall(t.Context(), modelCallSpec{
			chat:           database.Chat{ID: uuid.New(), OwnerID: uuid.New()},
			explicitConfig: &database.ChatModelConfig{ID: uuid.New(), Model: tc.model, AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, Options: opts},
			buildOptions:   modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
		})
		require.NoError(t, err)
		call := resolved.newCall()
		call.Prompt = []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}}}
		_, err = resolved.model.LanguageModel().Generate(t.Context(), call)
		require.NoError(t, err)
		require.Equal(t, tc.wantPath, gotPath)
		var body struct {
			Reasoning *struct {
				Summary string `json:"summary"`
			} `json:"reasoning"`
		}
		require.NoError(t, json.Unmarshal(raw, &body))
		if tc.wantPath == "/v1/messages" {
			require.Nil(t, body.Reasoning)
		} else {
			require.Equal(t, tc.wantSummary, body.Reasoning.Summary)
		}
		require.Equal(t, "detailed", *resolved.callConfig.ProviderOptions.OpenAI.ReasoningSummary)
	}
}

func TestResolveModelCall_CapabilitiesAndFailClosed(t *testing.T) {
	t.Parallel()

	t.Run("ReasoningCapability", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, model, opts  string
			typ                database.AIProviderType
			wantReasoningShape bool
			wantEffort         string
			wantThinking       map[string]any
		}{
			{"LegacyAzure", "my-deploy", `{"openai_config":{"reasoning_model":true}}`, database.AIProviderTypeAzure, true, "", nil},
			{"UnknownGemini", "gemini-robotics-er-2-preview", `{"capabilities":{"reasoning":true},"reasoning_effort":{"default":"none","max":"high"}}`, database.AIProviderTypeGoogle, false, "low", map[string]any{"include_thoughts": true, "thinking_level": "low"}},
		} {
			var raw []byte
			prov := aibridgeTestProvider(uuid.New(), "p", tc.typ)
			db := dbmock.NewMockStore(gomock.NewController(t))
			expectAIProvider(db, prov)
			srv := &Server{db: db, logger: slogtest.Make(t, nil), aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{rt: openaiRoundTrip(t, func(r *http.Request) { raw, _ = io.ReadAll(r.Body) })})}
			res, err := srv.resolveModelCall(t.Context(), modelCallSpec{
				chat:           database.Chat{ID: uuid.New(), OwnerID: uuid.New()},
				explicitConfig: &database.ChatModelConfig{ID: uuid.New(), Model: tc.model, AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, Options: json.RawMessage(tc.opts)},
				buildOptions:   modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			})
			require.NoError(t, err)
			call := res.newCall()
			call.Prompt = []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}}}
			_, err = res.model.LanguageModel().Generate(t.Context(), call)
			require.NoError(t, err)
			var body struct {
				MaxTokens           *int64 `json:"max_tokens"`
				MaxCompletionTokens *int64 `json:"max_completion_tokens"`
				ReasoningEffort     string `json:"reasoning_effort"`
				ExtraBody           struct {
					Google struct {
						ThinkingConfig map[string]any `json:"thinking_config"`
					} `json:"google"`
				} `json:"extra_body"`
			}
			require.NoError(t, json.Unmarshal(raw, &body))
			require.Equal(t, tc.wantReasoningShape, body.MaxCompletionTokens != nil)
			require.Equal(t, tc.wantEffort, body.ReasoningEffort)
			require.Equal(t, tc.wantThinking, body.ExtraBody.Google.ThinkingConfig)
		}
	})

	t.Run("RequireOpenAIResponses", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			typ     database.AIProviderType
			useResp *bool
			reqResp bool
			want    chatopenai.Transport
			wantErr string
		}{
			{"DefaultChatCompletions", database.AIProviderTypeOpenai, nil, false, chatopenai.TransportChatCompletions, ""},
			{"ForcedResponses", database.AIProviderTypeOpenai, nil, true, chatopenai.TransportResponses, ""},
			{"ExplicitResponses", database.AIProviderTypeOpenai, new(true), true, chatopenai.TransportResponses, ""},
			{"DisabledResponsesErrors", database.AIProviderTypeOpenai, new(false), true, 0, "disables the OpenAI Responses API, which computer use requires"},
			{"AnthropicUnaffected", database.AIProviderTypeAnthropic, new(false), true, chatopenai.TransportNotApplicable, ""},
		} {
			prov := aibridgeTestProvider(uuid.New(), "p", tc.typ)
			db := dbmock.NewMockStore(gomock.NewController(t))
			expectAIProvider(db, prov)
			srv := &Server{db: db, logger: slogtest.Make(t, nil), aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{})}
			var cfg codersdk.ChatModelCallConfig
			if tc.useResp != nil {
				cfg.OpenAIConfig = &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: tc.useResp}
			}
			opts, _ := json.Marshal(cfg)
			model := "custom-openai-model"
			if tc.typ == database.AIProviderTypeAnthropic {
				model = "claude-opus-5"
			}
			res, err := srv.resolveModelCall(t.Context(), modelCallSpec{
				chat:                   database.Chat{ID: uuid.New(), OwnerID: uuid.New()},
				explicitConfig:         &database.ChatModelConfig{ID: uuid.New(), Model: model, AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, Options: opts},
				requireOpenAIResponses: tc.reqResp, buildOptions: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.want, res.model.Transport())
			}
		}
	})

	t.Run("FailClosed", func(t *testing.T) {
		t.Parallel()
		chat := database.Chat{ID: uuid.New(), OwnerID: uuid.New()}
		prov := aibridgeTestProvider(uuid.New(), "primary-openai", database.AIProviderTypeOpenai)
		_, err := (&Server{}).newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(prov), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorContains(t, err, "transport factory")
		_, err = (&Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{err: xerrors.New("boom")})}).newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(prov), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorContains(t, err, "boom")
		_, err = (&Server{}).newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(aibridgeTestProvider(uuid.New(), "", database.AIProviderTypeOpenai)), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorContains(t, err, "AI provider name")
		_, err = (&Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{})}).newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(prov), modelBuildOptions{})
		require.ErrorContains(t, err, "active turn API key ID")
		cl := chaterror.Classify(err)
		require.Equal(t, codersdk.ChatErrorKindMissingKey, cl.Kind)
		require.False(t, cl.Retryable)
		_, err = (&Server{}).newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), newAIGatewayModelRoute(database.AIProviderSummary{}, "", aiGatewayProviderAuth{}), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorContains(t, err, "concrete AI provider")
	})

	t.Run("AttributionImmutablePerRequest", func(t *testing.T) {
		t.Parallel()
		const sharedKey = "shared-synthetic-key"
		prov := aibridgeTestProvider(uuid.New(), "primary-openai", database.AIProviderTypeOpenai)
		ws1, ws2, orgID := uuid.New(), uuid.New(), uuid.New()
		chat := database.Chat{ID: uuid.New(), OwnerID: uuid.New(), OrganizationID: orgID}
		type seen struct {
			key     string
			ws, org uuid.UUID
		}
		var got []seen
		srv := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{rt: openaiRoundTrip(t, func(r *http.Request) {
			k, _ := aibridge.DelegatedAPIKeyIDFromContext(r.Context())
			attr, _ := aibridge.DelegatedAttributionFromContext(r.Context())
			got = append(got, seen{k, attr.WorkspaceID, attr.DelegatedOrganizationID})
		})})}
		call := fantasy.Call{Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}}}}}
		for _, ws := range []uuid.NullUUID{{UUID: ws1, Valid: true}, {}, {UUID: ws2, Valid: true}} {
			chat.WorkspaceID = ws
			m, err := srv.newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(prov), modelBuildOptions{ActiveAPIKeyID: sharedKey})
			require.NoError(t, err)
			_, err = m.LanguageModel().Generate(t.Context(), call)
			require.NoError(t, err)
		}
		require.Equal(t, []seen{{sharedKey, ws1, orgID}, {sharedKey, uuid.Nil, orgID}, {sharedKey, ws2, orgID}}, got)
	})
}
