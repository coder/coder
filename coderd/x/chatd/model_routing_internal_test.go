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
	f.providerName = providerName
	f.source = source
	if f.err != nil {
		return nil, f.err
	}
	return f.rt, nil
}

func (f *aibridgeTestFactory) recorded() (providerName string, source aibridge.Source) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.providerName, f.source
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func aibridgeTestFactoryPointer(factory aibridge.TransportFactory) *atomic.Pointer[aibridge.TransportFactory] {
	var ptr atomic.Pointer[aibridge.TransportFactory]
	ptr.Store(&factory)
	return &ptr
}

func expectAIProvider(db *dbmock.MockStore, provider database.AIProviderSummary) {
	db.EXPECT().GetAIProviderSummaryByID(gomock.Any(), provider.ID).Return(provider, nil).AnyTimes()
}

func expectAIProviderWithKey(db *dbmock.MockStore, provider database.AIProviderSummary) {
	provider.HasKey = true
	expectAIProvider(db, provider)
}

func expectUserAIProviderKey(db *dbmock.MockStore, userID, providerID uuid.UUID, apiKey string, err error) {
	db.EXPECT().GetUserAIProviderKeyByProviderID(gomock.Any(), database.GetUserAIProviderKeyByProviderIDParams{
		UserID:       userID,
		AIProviderID: providerID,
	}).Return(database.UserAIProviderKey{APIKey: apiKey}, err)
}

func aibridgeTestProvider(providerID uuid.UUID, providerName string, providerType database.AIProviderType) database.AIProviderSummary {
	return database.AIProviderSummary{
		ID:      providerID,
		Name:    providerName,
		Type:    providerType,
		Enabled: true,
	}
}

func aibridgeTestRoute(provider database.AIProviderSummary) aiGatewayModelRoute {
	return newAIGatewayModelRoute(provider, string(provider.Type), aiGatewayProviderAuth{})
}

func aibridgeTestRequest(chat database.Chat, model string) modelClientRequest {
	return modelClientRequest{
		Chat:      chat,
		ModelName: model,
		UserAgent: chatprovider.UserAgent(),
	}
}

const (
	openaiResponseBody       = `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"gpt-4","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
	chatCompletionRespBody   = `{"id":"chatcmpl_test","object":"chat.completion","created":0,"model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
	anthropicMessageRespBody = `{"id":"msg_test","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}`
)

func aibridgeStubResponse(req *http.Request) *http.Response {
	body := openaiResponseBody
	switch {
	case strings.HasSuffix(req.URL.Path, "/chat/completions"):
		body = chatCompletionRespBody
	case strings.HasSuffix(req.URL.Path, "/messages"):
		body = anthropicMessageRespBody
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func aibridgeCaptureServer(t *testing.T, onReq func(*http.Request, []byte)) (*Server, *aibridgeTestFactory) {
	t.Helper()
	factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body []byte
		if req.Body != nil {
			var err error
			body, err = io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
		}
		if onReq != nil {
			onReq(req, body)
		}
		return aibridgeStubResponse(req), nil
	})}
	return &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}, factory
}

func aibridgeHelloPrompt() fantasy.Prompt {
	return fantasy.Prompt{fantasy.NewUserMessage("hello")}
}

// aibridgeGenerateModel builds a model through server.newModel and executes a
// single Generate call, returning the captured request and body.
func aibridgeGenerateModel(
	t *testing.T,
	provider database.AIProviderSummary,
	route aiGatewayModelRoute,
	req modelClientRequest,
	buildOpts modelBuildOptions,
	call fantasy.Call,
) (*http.Request, []byte, *aibridgeTestFactory) {
	t.Helper()
	type captured struct {
		req  *http.Request
		body []byte
	}
	ch := make(chan captured, 1)
	server, factory := aibridgeCaptureServer(t, func(r *http.Request, body []byte) {
		ch <- captured{req: r, body: body}
	})
	if route.Provider.ID == uuid.Nil {
		route = aibridgeTestRoute(provider)
	}
	if buildOpts.ActiveAPIKeyID == "" {
		buildOpts.ActiveAPIKeyID = uuid.NewString()
	}
	model, err := server.newModel(t.Context(), req, route, buildOpts)
	require.NoError(t, err)
	if call.Prompt == nil {
		call.Prompt = aibridgeHelloPrompt()
	}
	if call.ProviderOptions == nil && (req.CallConfig.ProviderOptions != nil || req.CallConfig.ReasoningEffort != nil) {
		call.ProviderOptions = chatprovider.ProviderOptionsForCall(model, req.CallConfig, nil)
	}
	_, err = model.LanguageModel().Generate(t.Context(), call)
	require.NoError(t, err)
	got := <-ch
	return got.req, got.body, factory
}

func resolveExplicitModelCall(
	t *testing.T,
	providerType database.AIProviderType,
	modelName string,
	options json.RawMessage,
	requireResponses bool,
	rt http.RoundTripper,
) (resolvedModelCall, error) {
	t.Helper()
	provider := aibridgeTestProvider(uuid.New(), "test-provider", providerType)
	db := dbmock.NewMockStore(gomock.NewController(t))
	expectAIProvider(db, provider)
	server := &Server{
		db:                       db,
		logger:                   slogtest.Make(t, nil),
		aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{rt: rt}),
	}
	return server.resolveModelCall(t.Context(), modelCallSpec{
		chat: database.Chat{ID: uuid.New(), OwnerID: uuid.New()},
		explicitConfig: &database.ChatModelConfig{
			ID:           uuid.New(),
			Model:        modelName,
			AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true},
			Options:      options,
		},
		requireOpenAIResponses: requireResponses,
		buildOptions:           modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
	})
}

func TestAIBridgeProviderFormatMapping(t *testing.T) {
	t.Parallel()

	// bedrock is the only provider type whose fantasy client depends on the
	// model ID: anthropic.* models keep the Anthropic Messages wire shape, and
	// everything else routes through the OpenAI Responses client. Non-bedrock
	// provider types ignore the model parameter entirely.
	tests := []struct {
		name         string
		providerType database.AIProviderType
		model        string
		wantProvider string
		wantBaseURL  string
	}{
		{name: "OpenAI", providerType: database.AIProviderTypeOpenai, model: "gpt-4o", wantProvider: "openai", wantBaseURL: "http://coder-aibridge/v1"},
		{name: "OpenAICompat", providerType: database.AIProviderTypeOpenaiCompat, model: "qwen/qwen3", wantProvider: "openai-compat", wantBaseURL: "http://coder-aibridge/v1"},
		{name: "Anthropic", providerType: database.AIProviderTypeAnthropic, model: "claude-opus-4-6", wantProvider: "anthropic", wantBaseURL: "http://coder-aibridge"},
		{name: "Google", providerType: database.AIProviderTypeGoogle, model: "gemini-2.5-flash", wantProvider: "openai-compat", wantBaseURL: "http://coder-aibridge/v1"},
		{name: "Azure", providerType: database.AIProviderTypeAzure, model: "gpt-4o", wantProvider: "openai-compat", wantBaseURL: "http://coder-aibridge/v1"},
		{name: "Copilot", providerType: database.AIProviderTypeCopilot, model: "gpt-4o", wantProvider: "openai-compat", wantBaseURL: "http://coder-aibridge/v1"},
		{name: "BedrockAnthropicModel", providerType: database.AIProviderTypeBedrock, model: "anthropic.claude-sonnet-5", wantProvider: "anthropic", wantBaseURL: "http://coder-aibridge"},
		{name: "BedrockClaudeAlias", providerType: database.AIProviderTypeBedrock, model: "claude-sonnet-4-6", wantProvider: "anthropic", wantBaseURL: "http://coder-aibridge"},
		{name: "BedrockRegionalAnthropicModel", providerType: database.AIProviderTypeBedrock, model: "us.anthropic.claude-sonnet-4-6", wantProvider: "anthropic", wantBaseURL: "http://coder-aibridge"},
		{name: "BedrockOpenAIModel", providerType: database.AIProviderTypeBedrock, model: "openai.gpt-5.6-luna", wantProvider: "openai", wantBaseURL: "http://coder-aibridge/v1"},
		{name: "BedrockMistralModel", providerType: database.AIProviderTypeBedrock, model: "mistral.ministral-3-3b-instruct", wantProvider: "openai", wantBaseURL: "http://coder-aibridge/v1"},
		{name: "BedrockEmptyModel", providerType: database.AIProviderTypeBedrock, model: "", wantProvider: "openai", wantBaseURL: "http://coder-aibridge/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			config := fantasyConfigForAIBridge(tt.providerType, tt.model)
			require.Equal(t, tt.wantProvider, config.ProviderHint)
			require.Equal(t, tt.wantBaseURL, config.Keys.BaseURL(config.ProviderHint))
			require.Equal(t, aibridgePlaceholderAPIKey, config.Keys.APIKey(config.ProviderHint))
		})
	}
}

func TestResolveModelRouteForConfigProvider(t *testing.T) {
	t.Parallel()

	db := dbmock.NewMockStore(gomock.NewController(t))
	ownerID := uuid.New()
	providerID := uuid.New()

	expectAIProvider(db, aibridgeTestProvider(providerID, "primary-openai", database.AIProviderTypeOpenai))

	server := &Server{db: db}
	route, err := server.resolveModelRouteForConfig(t.Context(), ownerID, database.ChatModelConfig{
		AIProviderID: uuid.NullUUID{UUID: providerID, Valid: true},
	})
	require.NoError(t, err)
	require.Equal(t, "openai", route.ModelProviderHint)
	require.Equal(t, providerID, route.Provider.ID)
}

func TestAIGatewayProviderAuthForUser(t *testing.T) {
	t.Parallel()

	ownerID := uuid.New()
	providerID := uuid.New()

	tests := []struct {
		name         string
		providerHint string
		allowBYOK    bool
		key          string
		keyErr       error
		wantHeaders  map[string]string
	}{
		{
			name:         "OpenAIUserKey",
			providerHint: "openai",
			allowBYOK:    true,
			key:          "sk-user",
			wantHeaders:  map[string]string{"Authorization": "Bearer sk-user"},
		},
		{
			name:         "AnthropicUserKey",
			providerHint: "anthropic",
			allowBYOK:    true,
			key:          "sk-user",
			wantHeaders:  map[string]string{"X-Api-Key": "sk-user"},
		},
		{
			name:         "NoUserKey",
			providerHint: "openai",
			allowBYOK:    true,
			keyErr:       sql.ErrNoRows,
		},
		{
			name:         "BYOKDisabled",
			providerHint: "openai",
			allowBYOK:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db := dbmock.NewMockStore(gomock.NewController(t))
			if tt.allowBYOK {
				expectUserAIProviderKey(db, ownerID, providerID, tt.key, tt.keyErr)
			}
			server := &Server{db: db, allowBYOK: tt.allowBYOK}
			auth, err := server.aiGatewayProviderAuthForUser(t.Context(), ownerID, providerID, tt.providerHint)
			require.NoError(t, err)
			if len(tt.wantHeaders) == 0 {
				require.Empty(t, auth.Headers)
				return
			}
			require.Equal(t, tt.wantHeaders, auth.Headers)
		})
	}
}

func TestAIGatewayProviderAuthRedactsFormatting(t *testing.T) {
	t.Parallel()

	auth := aiGatewayProviderAuth{Headers: map[string]string{
		"Authorization": "Bearer sk-user",
		"X-Api-Key":     "sk-user",
	}}
	for _, formatted := range []string{
		fmt.Sprint(auth),
		fmt.Sprintf("%+v", auth),
		fmt.Sprintf("%#v", auth),
	} {
		require.NotContains(t, formatted, "sk-user")
		require.NotContains(t, formatted, "Bearer sk-user")
		require.Contains(t, formatted, "redacted")
	}
}

func TestResolveModelRouteForConfigAIGatewayProviderAuth(t *testing.T) {
	t.Parallel()

	ownerID := uuid.New()
	providerID := uuid.New()

	tests := []struct {
		name         string
		providerType database.AIProviderType
		model        string
		allowBYOK    bool
		wantHeaders  map[string]string
	}{
		{
			name:         "UserKey",
			providerType: database.AIProviderTypeOpenai,
			model:        "gpt-4",
			allowBYOK:    true,
			wantHeaders:  map[string]string{"Authorization": "Bearer sk-user"},
		},
		{
			name:         "UserKeyHeaderFollowsProviderAndModel/OpenAICompat",
			providerType: database.AIProviderTypeOpenaiCompat,
			model:        "qwen/qwen3",
			allowBYOK:    true,
			wantHeaders:  map[string]string{"Authorization": "Bearer sk-user"},
		},
		{
			name:         "UserKeyHeaderFollowsProviderAndModel/BedrockAnthropic",
			providerType: database.AIProviderTypeBedrock,
			model:        "us.anthropic.claude-sonnet-4-6",
			allowBYOK:    true,
			wantHeaders:  map[string]string{"X-Api-Key": "sk-user"},
		},
		{
			name:         "CentralProviderCredentialsNotForwarded",
			providerType: database.AIProviderTypeOpenai,
			model:        "gpt-4",
			allowBYOK:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db := dbmock.NewMockStore(gomock.NewController(t))
			expectAIProvider(db, aibridgeTestProvider(providerID, "primary-openai", tt.providerType))
			if tt.allowBYOK {
				expectUserAIProviderKey(db, ownerID, providerID, "sk-user", nil)
			}
			server := &Server{db: db, allowBYOK: tt.allowBYOK}
			route, err := server.resolveModelRouteForConfig(t.Context(), ownerID, database.ChatModelConfig{
				ID:           uuid.New(),
				Model:        tt.model,
				AIProviderID: uuid.NullUUID{UUID: providerID, Valid: true},
			})
			require.NoError(t, err)
			if len(tt.wantHeaders) == 0 {
				require.Empty(t, route.ProviderAuth.Headers)
				return
			}
			require.Equal(t, tt.wantHeaders, route.ProviderAuth.Headers)
		})
	}
}

func TestAIGatewayModelForwardsProviderAuth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		providerName   string
		providerType   database.AIProviderType
		model          string
		auth           aiGatewayProviderAuth
		recordHTTP     bool
		wantAuth       string
		wantXAPIKey    string
		wantCoderToken string
		wantPath       string
	}{
		{
			name:           "OpenAI",
			providerName:   "primary-openai",
			providerType:   database.AIProviderTypeOpenai,
			model:          "gpt-4",
			auth:           aiGatewayProviderAuth{Headers: map[string]string{"Authorization": "Bearer sk-user"}},
			recordHTTP:     true,
			wantAuth:       "Bearer sk-user",
			wantCoderToken: aibridgeDelegatedBYOKMarker,
			wantPath:       "/v1/responses",
		},
		{
			name:           "Anthropic",
			providerName:   "primary-anthropic",
			providerType:   database.AIProviderTypeAnthropic,
			model:          "claude-haiku-4-5",
			auth:           aiGatewayProviderAuth{Headers: map[string]string{"X-Api-Key": "sk-user"}},
			wantXAPIKey:    "sk-user",
			wantCoderToken: aibridgeDelegatedBYOKMarker,
			wantPath:       "/v1/messages",
		},
		{
			name:         "NoUserKeyLeavesPlaceholderForAIBridged",
			providerName: "primary-openai",
			providerType: database.AIProviderTypeOpenai,
			model:        "gpt-4",
			wantAuth:     "Bearer " + aibridgePlaceholderAPIKey,
			wantPath:     "/v1/responses",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider := aibridgeTestProvider(uuid.New(), tt.providerName, tt.providerType)
			route := newAIGatewayModelRoute(provider, string(provider.Type), tt.auth)
			apiKeyID := uuid.NewString()
			gotReq, _, _ := aibridgeGenerateModel(
				t,
				provider,
				route,
				aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tt.model),
				modelBuildOptions{ActiveAPIKeyID: apiKeyID, RecordHTTP: tt.recordHTTP},
				fantasy.Call{},
			)
			gotKeyID, _ := aibridge.DelegatedAPIKeyIDFromContext(gotReq.Context())
			if tt.wantAuth != "" {
				require.Equal(t, tt.wantAuth, gotReq.Header.Get("Authorization"))
			}
			require.Equal(t, tt.wantXAPIKey, gotReq.Header.Get("X-Api-Key"))
			require.Equal(t, tt.wantCoderToken, gotReq.Header.Get(aibridge.HeaderCoderToken))
			require.Equal(t, apiKeyID, gotKeyID)
			require.Equal(t, tt.wantPath, gotReq.URL.Path)
		})
	}
}

// TestAIGatewayModelBedrockInferredOpenAIDefaultsToResponses verifies that a
// bedrock provider with a non-anthropic model ID infers the OpenAI Responses
// wire shape even for models absent from the provider SDK's known-model list.
// The Mantle bridge only serves /v1/responses for non-anthropic bedrock
// models, so Chat Completions would fail at the bridge.
func TestAIGatewayModelBedrockInferredOpenAIDefaultsToResponses(t *testing.T) {
	t.Parallel()

	provider := aibridgeTestProvider(uuid.New(), "primary-bedrock", database.AIProviderTypeBedrock)
	req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, "mistral.ministral-3-3b-instruct")
	gotReq, _, _ := aibridgeGenerateModel(t, provider, aiGatewayModelRoute{}, req, modelBuildOptions{}, fantasy.Call{})
	require.Equal(t, "/v1/responses", gotReq.URL.Path)
}

func TestAIGatewayModelBedrockReasoningModelOverride(t *testing.T) {
	t.Parallel()

	// Each row overrides what the SDK decides from the model name.
	for _, tt := range []struct {
		name      string
		model     string
		reasoning bool
	}{
		{name: "On", model: "openai.gpt-4o", reasoning: true},
		{name: "Off", model: "openai.brand-new-model", reasoning: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider := aibridgeTestProvider(uuid.New(), "primary-bedrock", database.AIProviderTypeBedrock)
			req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tt.model)
			req.CallConfig = codersdk.ChatModelCallConfig{
				Capabilities:    codersdk.ChatModelCapabilities{Reasoning: new(tt.reasoning)},
				ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new(codersdk.ChatModelReasoningEffortHigh), Max: new(codersdk.ChatModelReasoningEffortHigh)},
			}
			_, rawBody, _ := aibridgeGenerateModel(t, provider, aiGatewayModelRoute{}, req, modelBuildOptions{}, fantasy.Call{
				Temperature: new(0.7),
				TopP:        new(0.9),
			})

			var body map[string]any
			require.NoError(t, json.Unmarshal(rawBody, &body))
			if !tt.reasoning {
				require.NotContains(t, body, "reasoning")
				require.Equal(t, 0.7, body["temperature"])
				require.Equal(t, 0.9, body["top_p"])
				return
			}
			require.Equal(t, map[string]any{"effort": "high"}, body["reasoning"])
			require.NotContains(t, body, "temperature")
			require.NotContains(t, body, "top_p")
		})
	}
}

func TestBedrockReasoningSummary(t *testing.T) {
	t.Parallel()

	for _, summary := range []*string{nil, new("auto"), new("concise"), new("detailed"), new(""), new("other")} {
		name := "Unset"
		if summary != nil {
			name = "Set_" + *summary
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			config := codersdk.ChatModelCallConfig{
				Temperature: new(0.5),
				ProviderOptions: &codersdk.ChatModelProviderOptions{
					OpenAI: &codersdk.ChatModelOpenAIProviderOptions{
						ReasoningSummary: summary,
						User:             new("test-user"),
					},
					Anthropic: &codersdk.ChatModelAnthropicProviderOptions{SendReasoning: new(true)},
				},
			}
			before, err := json.Marshal(config)
			require.NoError(t, err)
			got := coerceBedrockReasoningSummary(database.AIProviderTypeBedrock, "openai.gpt-5.6-luna", config)
			after, err := json.Marshal(config)
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after), "input config must not be mutated")
			require.Equal(t, config.Temperature, got.Temperature)
			require.Equal(t, config.ProviderOptions.OpenAI.User, got.ProviderOptions.OpenAI.User)
			require.Same(t, config.ProviderOptions.Anthropic, got.ProviderOptions.Anthropic)
			if summary == nil || *summary == "auto" {
				require.Same(t, config.ProviderOptions, got.ProviderOptions)
			} else {
				require.NotSame(t, config.ProviderOptions, got.ProviderOptions)
				require.NotSame(t, config.ProviderOptions.OpenAI, got.ProviderOptions.OpenAI)
				require.Equal(t, "auto", *got.ProviderOptions.OpenAI.ReasoningSummary)
			}
		})
	}

	for _, config := range []codersdk.ChatModelCallConfig{{}, {ProviderOptions: &codersdk.ChatModelProviderOptions{}}} {
		got := coerceBedrockReasoningSummary(database.AIProviderTypeBedrock, "openai.gpt-5.6-luna", config)
		require.Equal(t, config, got)
	}
}

func TestAIGatewayModelBedrockReasoningSummary(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name         string
		providerType database.AIProviderType
		model        string
		wantSummary  string
		wantPath     string
	}{
		{name: "BedrockOpenAI", providerType: database.AIProviderTypeBedrock, model: "openai.gpt-5.6-luna", wantSummary: "auto", wantPath: "/v1/responses"},
		{name: "BedrockAnthropic", providerType: database.AIProviderTypeBedrock, model: "anthropic.claude-sonnet-4", wantSummary: "detailed", wantPath: "/v1/messages"},
		{name: "OpenAI", providerType: database.AIProviderTypeOpenai, model: "openai.gpt-5.6-luna", wantSummary: "detailed", wantPath: "/v1/responses"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			type seenRequest struct {
				path string
				body []byte
			}
			seen := make(chan seenRequest, 1)
			config := codersdk.ChatModelCallConfig{
				MaxOutputTokens: new(int64(64)),
				ProviderOptions: &codersdk.ChatModelProviderOptions{
					OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ReasoningSummary: new("detailed")},
				},
			}
			if tt.providerType == database.AIProviderTypeOpenai {
				config.OpenAIConfig = &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(true)}
			}
			options, err := json.Marshal(config)
			require.NoError(t, err)
			resolved, err := resolveExplicitModelCall(t, tt.providerType, tt.model, options, false, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				bodyBytes, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				seen <- seenRequest{path: req.URL.Path, body: bodyBytes}
				return aibridgeStubResponse(req), nil
			}))
			require.NoError(t, err)
			call := resolved.newCall()
			call.Prompt = aibridgeHelloPrompt()
			_, err = resolved.model.LanguageModel().Generate(t.Context(), call)
			require.NoError(t, err)
			got := <-seen
			require.Equal(t, tt.wantPath, got.path)
			var body struct {
				Reasoning *struct {
					Summary string `json:"summary"`
				} `json:"reasoning"`
			}
			require.NoError(t, json.Unmarshal(got.body, &body))
			if tt.wantPath == "/v1/messages" {
				require.Nil(t, body.Reasoning)
				require.Equal(t, config.ProviderOptions, resolved.callConfig.ProviderOptions)
			} else {
				require.NotNil(t, body.Reasoning)
				require.Equal(t, tt.wantSummary, body.Reasoning.Summary)
			}
			// Only the derived provider options see the Bedrock coercion.
			require.Equal(t, "detailed", *resolved.callConfig.ProviderOptions.OpenAI.ReasoningSummary)
		})
	}
}

func TestAIGatewayModelAppliesResponsesAPIOverride(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		model    string
		override *bool
		wantPath string
	}{
		{name: "ForceResponsesOnUnknownModel", model: "gpt-9-brand-new", override: new(true), wantPath: "/v1/responses"},
		{name: "ForceCompletionsOnKnownModel", model: "gpt-4o", override: new(false), wantPath: "/v1/chat/completions"},
		{name: "UnsetKeepsKnownModelList", model: "gpt-4o", override: nil, wantPath: "/v1/responses"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider := aibridgeTestProvider(uuid.New(), "primary-openai", database.AIProviderTypeOpenai)
			req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tt.model)
			req.CallConfig = codersdk.ChatModelCallConfig{
				OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: tt.override},
			}
			gotReq, _, _ := aibridgeGenerateModel(t, provider, aiGatewayModelRoute{}, req, modelBuildOptions{}, fantasy.Call{})
			require.Equal(t, tt.wantPath, gotReq.URL.Path)
		})
	}
}

func TestAIGatewayModelChatCompletionsTokenLimitField(t *testing.T) {
	t.Parallel()

	const callLimit = int64(32000)
	tests := []struct {
		name         string
		providerType database.AIProviderType
		model        string
		callConfig   codersdk.ChatModelCallConfig
		wantField    string
		wantLimit    float64
		absentField  string
	}{
		{
			name:         "OpenAINonReasoningModel",
			providerType: database.AIProviderTypeOpenai,
			model:        "gpt-4o",
			callConfig: codersdk.ChatModelCallConfig{
				OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(false)},
			},
			wantField:   "max_completion_tokens",
			wantLimit:   float64(callLimit),
			absentField: "max_tokens",
		},
		{
			name:         "OpenAINonReasoningModelWithConfiguredMaxCompletionTokens",
			providerType: database.AIProviderTypeOpenai,
			model:        "gpt-4o",
			callConfig: codersdk.ChatModelCallConfig{
				OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: new(false)},
				ProviderOptions: &codersdk.ChatModelProviderOptions{
					OpenAI: &codersdk.ChatModelOpenAIProviderOptions{MaxCompletionTokens: new(int64(16384))},
				},
			},
			wantField:   "max_completion_tokens",
			wantLimit:   16384,
			absentField: "max_tokens",
		},
		{
			name:         "OpenAICompatIgnoresReasoningModel",
			providerType: database.AIProviderTypeOpenaiCompat,
			model:        "qwen/qwen3",
			callConfig: codersdk.ChatModelCallConfig{
				Capabilities: codersdk.ChatModelCapabilities{Reasoning: new(true)},
			},
			wantField:   "max_tokens",
			wantLimit:   float64(callLimit),
			absentField: "max_completion_tokens",
		},
		{
			name:         "AzureGPT6",
			providerType: database.AIProviderTypeAzure,
			model:        "gpt-6-luna",
			wantField:    "max_completion_tokens",
			wantLimit:    float64(callLimit),
			absentField:  "max_tokens",
		},
		{
			name:         "AzureReasoningModelOn",
			providerType: database.AIProviderTypeAzure,
			model:        "my-deployment",
			callConfig: codersdk.ChatModelCallConfig{
				Capabilities: codersdk.ChatModelCapabilities{Reasoning: new(true)},
			},
			wantField:   "max_completion_tokens",
			wantLimit:   float64(callLimit),
			absentField: "max_tokens",
		},
		{
			name:         "AzureReasoningModelOff",
			providerType: database.AIProviderTypeAzure,
			model:        "gpt-6-luna",
			callConfig: codersdk.ChatModelCallConfig{
				Capabilities: codersdk.ChatModelCapabilities{Reasoning: new(false)},
			},
			wantField:   "max_tokens",
			wantLimit:   float64(callLimit),
			absentField: "max_completion_tokens",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider := aibridgeTestProvider(uuid.New(), "primary", tt.providerType)
			req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tt.model)
			req.CallConfig = tt.callConfig
			_, rawBody, _ := aibridgeGenerateModel(t, provider, aiGatewayModelRoute{}, req, modelBuildOptions{}, fantasy.Call{
				MaxOutputTokens: new(callLimit),
			})

			var body map[string]any
			require.NoError(t, json.Unmarshal(rawBody, &body))
			require.Equal(t, tt.wantLimit, body[tt.wantField])
			require.NotContains(t, body, tt.absentField)
		})
	}
}

func TestResolveModelCallReasoningCapability(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name               string
		providerType       database.AIProviderType
		model              string
		options            string
		wantReasoningShape bool
		wantEffort         string
		wantThinkingConfig map[string]any
	}{
		{
			// Stored by a release that only had the OpenAI override.
			name:               "LegacyReasoningModelOnAzure",
			providerType:       database.AIProviderTypeAzure,
			model:              "my-deployment",
			options:            `{"openai_config":{"reasoning_model":true}}`,
			wantReasoningShape: true,
		},
		{
			// The name rules do not know this model, so only the admin's
			// answer makes it think. It must not change the sampling shape.
			name:               "ReasoningOnUnknownGemini",
			providerType:       database.AIProviderTypeGoogle,
			model:              "gemini-robotics-er-2-preview",
			options:            `{"capabilities":{"reasoning":true},"reasoning_effort":{"default":"none","max":"high"}}`,
			wantEffort:         "low",
			wantThinkingConfig: map[string]any{"include_thoughts": true, "thinking_level": "low"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			bodies := make(chan []byte, 1)
			resolved, err := resolveExplicitModelCall(t, tt.providerType, tt.model, json.RawMessage(tt.options), false, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				bodyBytes, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				bodies <- bodyBytes
				return aibridgeStubResponse(req), nil
			}))
			require.NoError(t, err)
			call := resolved.newCall()
			call.Prompt = aibridgeHelloPrompt()
			_, err = resolved.model.LanguageModel().Generate(t.Context(), call)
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
			require.NoError(t, json.Unmarshal(<-bodies, &body))
			require.Equal(t, tt.wantReasoningShape, body.MaxCompletionTokens != nil)
			require.Equal(t, !tt.wantReasoningShape, body.MaxTokens != nil)
			require.Equal(t, tt.wantEffort, body.ReasoningEffort)
			require.Equal(t, tt.wantThinkingConfig, body.ExtraBody.Google.ThinkingConfig)
		})
	}
}

func TestAIBridgeRoutingFailClosed(t *testing.T) {
	t.Parallel()

	providerID := uuid.New()
	chat := database.Chat{ID: uuid.New(), OwnerID: uuid.New()}
	aiProvider := aibridgeTestProvider(providerID, "primary-openai", database.AIProviderTypeOpenai)

	tests := []struct {
		name           string
		server         func(t *testing.T) *Server
		route          aiGatewayModelRoute
		buildOpts      modelBuildOptions
		wantErr        string
		wantMissingKey bool
	}{
		{
			name:      "NilFactory",
			server:    func(*testing.T) *Server { return &Server{} },
			route:     aibridgeTestRoute(aiProvider),
			buildOpts: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			wantErr:   "transport factory",
		},
		{
			name: "FactoryError",
			server: func(*testing.T) *Server {
				return &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(&aibridgeTestFactory{err: xerrors.New("boom")})}
			},
			route:     aibridgeTestRoute(aiProvider),
			buildOpts: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			wantErr:   "boom",
		},
		{
			name:      "MissingProviderName",
			server:    func(*testing.T) *Server { return &Server{} },
			route:     aibridgeTestRoute(aibridgeTestProvider(providerID, "", database.AIProviderTypeOpenai)),
			buildOpts: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			wantErr:   "AI provider name",
		},
		{
			name: "MissingAPIKeyID",
			server: func(t *testing.T) *Server {
				factory := &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
					t.Fatal("transport must not be used without an API key ID")
					return nil, xerrors.New("unreachable")
				})}
				return &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
			},
			route:          aibridgeTestRoute(aiProvider),
			wantErr:        "active turn API key ID",
			wantMissingKey: true,
		},
		{
			name:      "StaticModel",
			server:    func(*testing.T) *Server { return &Server{} },
			route:     newAIGatewayModelRoute(database.AIProviderSummary{}, "", aiGatewayProviderAuth{}),
			buildOpts: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			wantErr:   "concrete AI provider",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := tt.server(t).newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), tt.route, tt.buildOpts)
			require.ErrorContains(t, err, tt.wantErr)
			if tt.wantMissingKey {
				classified := chaterror.Classify(err)
				require.Equal(t, codersdk.ChatErrorKindMissingKey, classified.Kind,
					"production path must return a pre-classified missing_key error")
				require.False(t, classified.Retryable)
			}
		})
	}
}

func TestAIBridgeGatewayProviderTypesPreserveSlashModelID(t *testing.T) {
	t.Parallel()

	const modelName = "anthropic/claude-opus-4.6"
	tests := []struct {
		name         string
		providerName string
		providerType database.AIProviderType
	}{
		{
			name:         "OpenRouter",
			providerName: "openrouter",
			providerType: database.AIProviderTypeOpenrouter,
		},
		{
			name:         "OpenAICompat",
			providerName: "openai-compatible-relay",
			providerType: database.AIProviderTypeOpenaiCompat,
		},
		{
			name:         "OpenRouterTypedOpenAI",
			providerName: "openrouter",
			providerType: database.AIProviderTypeOpenai,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider := aibridgeTestProvider(uuid.New(), tt.providerName, tt.providerType)
			req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, modelName)
			gotReq, rawBody, factory := aibridgeGenerateModel(t, provider, aiGatewayModelRoute{}, req, modelBuildOptions{}, fantasy.Call{})

			var payload struct {
				Model string `json:"model"`
			}
			require.NoError(t, json.Unmarshal(rawBody, &payload))
			require.NotEmpty(t, gotReq.URL.Path)
			require.Equal(t, modelName, payload.Model)
			gotProvider, gotSource := factory.recorded()
			require.Equal(t, tt.providerName, gotProvider)
			require.Equal(t, aibridge.SourceAgents, gotSource)
		})
	}
}

// Computer use chats run on their own model config, and the OpenAI computer
// tool exists only on the Responses API.
func TestResolveModelCallRequireOpenAIResponses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		providerType    database.AIProviderType
		useResponsesAPI *bool
		require         bool
		wantTransport   chatopenai.Transport
		wantErr         string
	}{
		{
			// Control: without the requirement, this model speaks Chat
			// Completions, so the next case proves the requirement applies.
			name:          "OpenAIDefaultsToChatCompletions",
			providerType:  database.AIProviderTypeOpenai,
			wantTransport: chatopenai.TransportChatCompletions,
		},
		{
			name:          "OpenAIForcedToResponses",
			providerType:  database.AIProviderTypeOpenai,
			require:       true,
			wantTransport: chatopenai.TransportResponses,
		},
		{
			name:            "OpenAIExplicitResponses",
			providerType:    database.AIProviderTypeOpenai,
			useResponsesAPI: new(true),
			require:         true,
			wantTransport:   chatopenai.TransportResponses,
		},
		{
			name:            "OpenAIResponsesDisabled",
			providerType:    database.AIProviderTypeOpenai,
			useResponsesAPI: new(false),
			require:         true,
			wantErr:         "disables the OpenAI Responses API, which computer use requires",
		},
		{
			name:            "AnthropicUnaffected",
			providerType:    database.AIProviderTypeAnthropic,
			useResponsesAPI: new(false),
			require:         true,
			wantTransport:   chatopenai.TransportNotApplicable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var config codersdk.ChatModelCallConfig
			if tt.useResponsesAPI != nil {
				config.OpenAIConfig = &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: tt.useResponsesAPI}
			}
			options, err := json.Marshal(config)
			require.NoError(t, err)
			// Absent from the SDK's known Responses models.
			model := "custom-openai-model"
			if tt.providerType == database.AIProviderTypeAnthropic {
				model = "claude-opus-5"
			}
			resolved, err := resolveExplicitModelCall(t, tt.providerType, model, options, tt.require, roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("model construction must not send a request")
				return nil, xerrors.New("unreachable")
			}))
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantTransport, resolved.model.Transport())
		})
	}
}

func TestAIBridgeDelegatedContextPropagation(t *testing.T) {
	t.Parallel()

	providerID := uuid.New()
	apiKeyID := uuid.NewString()
	type seenRequest struct {
		apiKeyID string
		ok       bool
		path     string
	}
	seen := make(chan seenRequest, 1)
	server, factory := aibridgeCaptureServer(t, func(req *http.Request, _ []byte) {
		gotAPIKeyID, ok := aibridge.DelegatedAPIKeyIDFromContext(req.Context())
		seen <- seenRequest{
			apiKeyID: gotAPIKeyID,
			ok:       ok,
			path:     req.URL.Path,
		}
	})
	chat := database.Chat{ID: uuid.New(), OwnerID: uuid.New()}

	ctx := aibridge.WithDelegatedAPIKeyID(t.Context(), "context-key-must-be-ignored")
	model, err := server.newModel(ctx, aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(aibridgeTestProvider(providerID, "primary-openai", database.AIProviderTypeOpenai)), modelBuildOptions{ActiveAPIKeyID: apiKeyID, RecordHTTP: true})
	require.NoError(t, err)
	_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Prompt: aibridgeHelloPrompt()})
	require.NoError(t, err)

	got := <-seen
	gotProvider, gotSource := factory.recorded()
	require.Equal(t, "primary-openai", gotProvider)
	require.Equal(t, aibridge.SourceAgents, gotSource)
	require.True(t, got.ok)
	require.Equal(t, "/v1/responses", got.path)
	require.Equal(t, apiKeyID, got.apiKeyID)
}

// TestNewModelAttributionImmutablePerRequest verifies that a chat retaining the
// same synthetic API key receives attribution from its current workspace
// binding and its organization. Detaching and reattaching must not retain an
// earlier workspace ID.
func TestNewModelAttributionImmutablePerRequest(t *testing.T) {
	t.Parallel()

	const sharedAPIKeyID = "shared-synthetic-key"
	provider := aibridgeTestProvider(uuid.New(), "primary-openai", database.AIProviderTypeOpenai)
	wsID1 := uuid.New()
	wsID2 := uuid.New()
	orgID := uuid.New()
	chat := database.Chat{ID: uuid.New(), OwnerID: uuid.New(), OrganizationID: orgID}
	workspaceBindings := []uuid.NullUUID{
		{UUID: wsID1, Valid: true},
		{},
		{UUID: wsID2, Valid: true},
	}

	type seenRequest struct {
		apiKeyID       string
		workspaceID    uuid.UUID
		organizationID uuid.UUID
	}
	seen := make(chan seenRequest, len(workspaceBindings))
	server, _ := aibridgeCaptureServer(t, func(req *http.Request, _ []byte) {
		apiKeyID, _ := aibridge.DelegatedAPIKeyIDFromContext(req.Context())
		attr, _ := aibridge.DelegatedAttributionFromContext(req.Context())
		seen <- seenRequest{apiKeyID: apiKeyID, workspaceID: attr.WorkspaceID, organizationID: attr.DelegatedOrganizationID}
	})
	call := fantasy.Call{Prompt: aibridgeHelloPrompt()}

	for _, workspaceID := range workspaceBindings {
		chat.WorkspaceID = workspaceID
		model, err := server.newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(provider), modelBuildOptions{ActiveAPIKeyID: sharedAPIKeyID})
		require.NoError(t, err)
		_, err = model.LanguageModel().Generate(t.Context(), call)
		require.NoError(t, err)
	}

	got := make([]seenRequest, 0, len(workspaceBindings))
	for range workspaceBindings {
		got = append(got, <-seen)
	}
	require.Equal(t, []seenRequest{
		{apiKeyID: sharedAPIKeyID, workspaceID: wsID1, organizationID: orgID},
		{apiKeyID: sharedAPIKeyID, workspaceID: uuid.Nil, organizationID: orgID},
		{apiKeyID: sharedAPIKeyID, workspaceID: wsID2, organizationID: orgID},
	}, got)
}
