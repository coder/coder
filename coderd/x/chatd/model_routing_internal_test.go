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

func aibridgeTestAIProvider(providerID uuid.UUID, providerName string, providerType database.AIProviderType) database.AIProvider {
	return database.AIProvider{
		ID:      providerID,
		Name:    providerName,
		Type:    providerType,
		Enabled: true,
	}
}

func aibridgeTestRoute(aiProvider database.AIProvider) aiGatewayModelRoute {
	return newAIGatewayModelRoute(aiProvider, string(aiProvider.Type), aiGatewayProviderAuth{})
}

func aibridgeTestRequest(chat database.Chat, model string) modelClientRequest {
	return modelClientRequest{
		Chat:      chat,
		ModelName: model,
		UserAgent: chatprovider.UserAgent(),
	}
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

func TestResolveModelRouteForConfigPreservesBaseURL(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	ownerID := uuid.New()
	providerID := uuid.New()
	baseURL := "https://openai.example.com/v1"

	db.EXPECT().GetAIProviderByID(gomock.Any(), providerID).Return(database.AIProvider{
		ID:      providerID,
		Type:    database.AIProviderTypeOpenai,
		Name:    "primary-openai",
		Enabled: true,
		BaseUrl: baseURL,
	}, nil)

	server := &Server{db: db}
	route, err := server.resolveModelRouteForConfig(ctx, ownerID, database.ChatModelConfig{
		AIProviderID: uuid.NullUUID{UUID: providerID, Valid: true},
	})
	require.NoError(t, err)
	require.Equal(t, "openai", route.ModelProviderHint)
	require.Equal(t, providerID, route.Provider.ID)
	require.Equal(t, baseURL, route.Provider.BaseUrl)
}

func TestUserProviderAvailability(t *testing.T) {
	t.Parallel()

	available := chatprovider.ProviderAvailability{Available: true}
	missingKey := chatprovider.ProviderAvailability{UnavailableReason: codersdk.ChatModelProviderUnavailableMissingAPIKey}
	userKeyRequired := chatprovider.ProviderAvailability{UnavailableReason: codersdk.ChatModelProviderUnavailableReasonUserAPIKeyRequired}

	for _, tt := range []struct {
		name          string
		provider      database.AIProviderSummary
		userHasKey    bool
		allowUserKeys bool
		want          chatprovider.ProviderAvailability
	}{
		{name: "GatewayKey", provider: database.AIProviderSummary{HasKey: true}, want: available},
		{name: "KeylessAuth", provider: database.AIProviderSummary{KeylessAuth: true}, want: available},
		{name: "UserKey", userHasKey: true, allowUserKeys: true, want: available},
		{name: "UserKeyNotAllowed", userHasKey: true, want: missingKey},
		{name: "NoCredentials", want: missingKey},
		{name: "NoCredentialsUserKeysAllowed", allowUserKeys: true, want: userKeyRequired},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, UserProviderAvailability(tt.provider, tt.userHasKey, tt.allowUserKeys))
		})
	}
}

func TestAIGatewayProviderAuthForUser(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	ownerID := uuid.New()
	providerID := uuid.New()
	provider := database.AIProvider{ID: providerID, Type: database.AIProviderTypeOpenai, Enabled: true}

	t.Run("OpenAIUserKey", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		db := dbmock.NewMockStore(ctrl)
		db.EXPECT().GetUserAIProviderKeyByProviderID(gomock.Any(), database.GetUserAIProviderKeyByProviderIDParams{
			UserID:       ownerID,
			AIProviderID: providerID,
		}).Return(database.UserAIProviderKey{APIKey: "sk-user"}, nil)

		server := &Server{db: db, allowBYOK: true}
		auth, err := server.aiGatewayProviderAuthForUser(ctx, ownerID, provider, "openai")
		require.NoError(t, err)
		require.Equal(t, "Bearer sk-user", auth.Headers["Authorization"])
		require.Empty(t, auth.Headers["X-Api-Key"])
	})

	t.Run("AnthropicUserKey", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		db := dbmock.NewMockStore(ctrl)
		db.EXPECT().GetUserAIProviderKeyByProviderID(gomock.Any(), database.GetUserAIProviderKeyByProviderIDParams{
			UserID:       ownerID,
			AIProviderID: providerID,
		}).Return(database.UserAIProviderKey{APIKey: "sk-user"}, nil)

		server := &Server{db: db, allowBYOK: true}
		auth, err := server.aiGatewayProviderAuthForUser(ctx, ownerID, provider, "anthropic")
		require.NoError(t, err)
		require.Equal(t, "sk-user", auth.Headers["X-Api-Key"])
		require.Empty(t, auth.Headers["Authorization"])
	})

	t.Run("NoUserKey", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		db := dbmock.NewMockStore(ctrl)
		db.EXPECT().GetUserAIProviderKeyByProviderID(gomock.Any(), database.GetUserAIProviderKeyByProviderIDParams{
			UserID:       ownerID,
			AIProviderID: providerID,
		}).Return(database.UserAIProviderKey{}, sql.ErrNoRows)

		server := &Server{db: db, allowBYOK: true}
		auth, err := server.aiGatewayProviderAuthForUser(ctx, ownerID, provider, "openai")
		require.NoError(t, err)
		require.Empty(t, auth.Headers)
	})

	t.Run("BYOKDisabled", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		db := dbmock.NewMockStore(ctrl)
		server := &Server{db: db, allowBYOK: false}
		auth, err := server.aiGatewayProviderAuthForUser(ctx, ownerID, provider, "openai")
		require.NoError(t, err)
		require.Empty(t, auth.Headers)
	})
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

	ctx := t.Context()
	ownerID := uuid.New()
	providerID := uuid.New()
	provider := database.AIProvider{
		ID:      providerID,
		Type:    database.AIProviderTypeOpenai,
		Name:    "primary-openai",
		Enabled: true,
	}
	modelConfig := database.ChatModelConfig{
		ID:           uuid.New(),
		Model:        "gpt-4",
		AIProviderID: uuid.NullUUID{UUID: providerID, Valid: true},
	}

	t.Run("UserKey", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		db := dbmock.NewMockStore(ctrl)
		db.EXPECT().GetAIProviderByID(gomock.Any(), providerID).Return(provider, nil)
		db.EXPECT().GetUserAIProviderKeyByProviderID(gomock.Any(), database.GetUserAIProviderKeyByProviderIDParams{
			UserID:       ownerID,
			AIProviderID: providerID,
		}).Return(database.UserAIProviderKey{APIKey: "sk-user"}, nil)

		server := &Server{db: db, allowBYOK: true}
		route, err := server.resolveModelRouteForConfig(ctx, ownerID, modelConfig)
		require.NoError(t, err)
		require.Equal(t, "Bearer sk-user", route.ProviderAuth.Headers["Authorization"])
	})

	t.Run("UserKeyHeaderFollowsProviderAndModel", func(t *testing.T) {
		t.Parallel()

		for _, tt := range []struct {
			providerType database.AIProviderType
			model        string
			wantHeaders  map[string]string
		}{
			{providerType: database.AIProviderTypeOpenaiCompat, model: "qwen/qwen3", wantHeaders: map[string]string{"Authorization": "Bearer sk-user"}},
			{providerType: database.AIProviderTypeBedrock, model: "us.anthropic.claude-sonnet-4-6", wantHeaders: map[string]string{"X-Api-Key": "sk-user"}},
		} {
			typedProvider := provider
			typedProvider.Type = tt.providerType
			typedConfig := modelConfig
			typedConfig.Model = tt.model

			ctrl := gomock.NewController(t)
			db := dbmock.NewMockStore(ctrl)
			db.EXPECT().GetAIProviderByID(gomock.Any(), providerID).Return(typedProvider, nil)
			db.EXPECT().GetUserAIProviderKeyByProviderID(gomock.Any(), database.GetUserAIProviderKeyByProviderIDParams{
				UserID:       ownerID,
				AIProviderID: providerID,
			}).Return(database.UserAIProviderKey{APIKey: "sk-user"}, nil)

			server := &Server{db: db, allowBYOK: true}
			route, err := server.resolveModelRouteForConfig(ctx, ownerID, typedConfig)
			require.NoError(t, err)
			require.Equal(t, tt.wantHeaders, route.ProviderAuth.Headers, "%s %s", tt.providerType, tt.model)
		}
	})

	t.Run("CentralProviderCredentialsNotForwarded", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		db := dbmock.NewMockStore(ctrl)
		db.EXPECT().GetAIProviderByID(gomock.Any(), providerID).Return(provider, nil)

		server := &Server{db: db, allowBYOK: false}
		route, err := server.resolveModelRouteForConfig(ctx, ownerID, modelConfig)
		require.NoError(t, err)
		require.Empty(t, route.ProviderAuth.Headers)
	})
}

func TestAIGatewayModelForwardsProviderAuth(t *testing.T) {
	t.Parallel()

	type seenRequest struct {
		authorization string
		xAPIKey       string
		coderToken    string
		apiKeyID      string
		path          string
	}
	newServer := func(t *testing.T, provider database.AIProvider, auth aiGatewayProviderAuth, seen chan seenRequest) (*Server, aiGatewayModelRoute) {
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			apiKeyID, _ := aibridge.DelegatedAPIKeyIDFromContext(req.Context())
			seen <- seenRequest{
				authorization: req.Header.Get("Authorization"),
				xAPIKey:       req.Header.Get("X-Api-Key"),
				coderToken:    req.Header.Get(aibridge.HeaderCoderToken),
				apiKeyID:      apiKeyID,
				path:          req.URL.Path,
			}
			body := `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"gpt-4","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
			if provider.Type == database.AIProviderTypeAnthropic {
				body = `{"id":"msg_test","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		})}
		server := &Server{
			aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
		}
		route := newAIGatewayModelRoute(provider, string(provider.Type), auth)
		return server, route
	}

	t.Run("OpenAI", func(t *testing.T) {
		t.Parallel()

		seen := make(chan seenRequest, 1)
		provider := aibridgeTestAIProvider(uuid.New(), "primary-openai", database.AIProviderTypeOpenai)
		server, route := newServer(t, provider, aiGatewayProviderAuth{
			Headers: map[string]string{"Authorization": "Bearer sk-user"},
		}, seen)
		apiKeyID := uuid.NewString()
		model, err := server.newModel(t.Context(), aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, "gpt-4"), route, modelBuildOptions{ActiveAPIKeyID: apiKeyID, RecordHTTP: true})
		require.NoError(t, err)
		_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}}}})
		require.NoError(t, err)

		got := <-seen
		require.Equal(t, "Bearer sk-user", got.authorization)
		require.Empty(t, got.xAPIKey)
		require.Equal(t, aibridgeDelegatedBYOKMarker, got.coderToken)
		require.Equal(t, apiKeyID, got.apiKeyID)
		require.Equal(t, "/v1/responses", got.path)
	})

	t.Run("Anthropic", func(t *testing.T) {
		t.Parallel()

		seen := make(chan seenRequest, 1)
		provider := aibridgeTestAIProvider(uuid.New(), "primary-anthropic", database.AIProviderTypeAnthropic)
		server, route := newServer(t, provider, aiGatewayProviderAuth{
			Headers: map[string]string{"X-Api-Key": "sk-user"},
		}, seen)
		apiKeyID := uuid.NewString()
		model, err := server.newModel(t.Context(), aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, "claude-haiku-4-5"), route, modelBuildOptions{ActiveAPIKeyID: apiKeyID})
		require.NoError(t, err)
		_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}}}})
		require.NoError(t, err)

		got := <-seen
		require.Equal(t, "sk-user", got.xAPIKey)
		require.Equal(t, aibridgeDelegatedBYOKMarker, got.coderToken)
		require.Equal(t, apiKeyID, got.apiKeyID)
		require.Equal(t, "/v1/messages", got.path)
	})

	t.Run("NoUserKeyLeavesPlaceholderForAIBridged", func(t *testing.T) {
		t.Parallel()

		seen := make(chan seenRequest, 1)
		provider := aibridgeTestAIProvider(uuid.New(), "primary-openai", database.AIProviderTypeOpenai)
		server, route := newServer(t, provider, aiGatewayProviderAuth{}, seen)
		apiKeyID := uuid.NewString()
		model, err := server.newModel(t.Context(), aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, "gpt-4"), route, modelBuildOptions{ActiveAPIKeyID: apiKeyID})
		require.NoError(t, err)
		_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Prompt: []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}}}})
		require.NoError(t, err)

		got := <-seen
		require.Equal(t, "Bearer "+aibridgePlaceholderAPIKey, got.authorization)
		require.Empty(t, got.xAPIKey)
		require.Empty(t, got.coderToken)
		require.Equal(t, apiKeyID, got.apiKeyID)
	})
}

// TestAIGatewayModelBedrockInferredOpenAIDefaultsToResponses verifies that a
// bedrock provider with a non-anthropic model ID infers the OpenAI Responses
// wire shape even for models absent from the provider SDK's known-model list.
// The Mantle bridge only serves /v1/responses for non-anthropic bedrock
// models, so Chat Completions would fail at the bridge.
func TestAIGatewayModelBedrockInferredOpenAIDefaultsToResponses(t *testing.T) {
	t.Parallel()

	paths := make(chan string, 1)
	factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		paths <- req.URL.Path
		body := `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"mistral.ministral-3-3b-instruct","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
		if strings.HasSuffix(req.URL.Path, "/chat/completions") {
			body = `{"id":"chatcmpl_test","object":"chat.completion","created":0,"model":"mistral.ministral-3-3b-instruct","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})}
	server := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
	provider := aibridgeTestAIProvider(uuid.New(), "primary-bedrock", database.AIProviderTypeBedrock)
	route := newAIGatewayModelRoute(provider, string(provider.Type), aiGatewayProviderAuth{})
	req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, "mistral.ministral-3-3b-instruct")
	model, err := server.newModel(t.Context(), req, route, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
	require.NoError(t, err)
	_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Prompt: []fantasy.Message{{
		Role:    fantasy.MessageRoleUser,
		Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
	}}})
	require.NoError(t, err)

	require.Equal(t, "/v1/responses", <-paths)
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

			bodies := make(chan []byte, 1)
			factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				bodyBytes, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				bodies <- bodyBytes
				body := `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"openai.brand-new-model","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
				if strings.HasSuffix(req.URL.Path, "/chat/completions") {
					body = `{"id":"chatcmpl_test","object":"chat.completion","created":0,"model":"openai.brand-new-model","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})}
			server := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
			provider := aibridgeTestAIProvider(uuid.New(), "primary-bedrock", database.AIProviderTypeBedrock)
			route := newAIGatewayModelRoute(provider, string(provider.Type), aiGatewayProviderAuth{})
			req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tt.model)
			req.CallConfig = codersdk.ChatModelCallConfig{
				Capabilities:    codersdk.ChatModelCapabilities{Reasoning: new(tt.reasoning)},
				ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new(codersdk.ChatModelReasoningEffortHigh), Max: new(codersdk.ChatModelReasoningEffortHigh)},
			}
			model, err := server.newModel(t.Context(), req, route, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
			require.NoError(t, err)
			_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Temperature: new(0.7), TopP: new(0.9), ProviderOptions: chatprovider.ProviderOptionsForCall(model, req.CallConfig, nil), Prompt: []fantasy.Message{{
				Role:    fantasy.MessageRoleUser,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
			}}})
			require.NoError(t, err)

			var body map[string]any
			require.NoError(t, json.Unmarshal(<-bodies, &body))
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
			requests := make(chan *http.Request, 1)
			factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests <- req
				body := `{"id":"resp_test","object":"response","created_at":0,"status":"completed","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
				if tt.wantPath == "/v1/messages" {
					body = `{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})}
			provider := aibridgeTestAIProvider(uuid.New(), "test-provider", tt.providerType)
			db := dbmock.NewMockStore(gomock.NewController(t))
			db.EXPECT().GetAIProviderByID(gomock.Any(), provider.ID).Return(provider, nil)
			server := &Server{
				db:                       db,
				logger:                   slogtest.Make(t, nil),
				aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
			}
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
			resolved, err := server.resolveModelCall(t.Context(), modelCallSpec{
				chat: database.Chat{ID: uuid.New(), OwnerID: uuid.New()},
				explicitConfig: &database.ChatModelConfig{
					ID:           uuid.New(),
					Model:        tt.model,
					AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true},
					Options:      options,
				},
				buildOptions: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			})
			require.NoError(t, err)
			call := resolved.newCall()
			call.Prompt = []fantasy.Message{{
				Role:    fantasy.MessageRoleUser,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
			}}
			_, err = resolved.model.LanguageModel().Generate(t.Context(), call)
			require.NoError(t, err)
			request := <-requests
			require.Equal(t, tt.wantPath, request.URL.Path)
			var body struct {
				Reasoning *struct {
					Summary string `json:"summary"`
				} `json:"reasoning"`
			}
			require.NoError(t, json.NewDecoder(request.Body).Decode(&body))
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

	newServer := func(t *testing.T, paths chan string) *Server {
		t.Helper()
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			paths <- req.URL.Path
			body := `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"gpt-4","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
			if strings.HasSuffix(req.URL.Path, "/chat/completions") {
				body = `{"id":"chatcmpl_test","object":"chat.completion","created":0,"model":"gpt-4","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		})}
		return &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
	}

	callConfig := func(useResponsesAPI *bool) codersdk.ChatModelCallConfig {
		return codersdk.ChatModelCallConfig{
			OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: useResponsesAPI},
		}
	}

	forceResponses := true
	forceCompletions := false

	tests := []struct {
		name     string
		model    string
		override *bool
		wantPath string
	}{
		{name: "ForceResponsesOnUnknownModel", model: "gpt-9-brand-new", override: &forceResponses, wantPath: "/v1/responses"},
		{name: "ForceCompletionsOnKnownModel", model: "gpt-4o", override: &forceCompletions, wantPath: "/v1/chat/completions"},
		{name: "UnsetKeepsKnownModelList", model: "gpt-4o", override: nil, wantPath: "/v1/responses"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			paths := make(chan string, 1)
			server := newServer(t, paths)
			provider := aibridgeTestAIProvider(uuid.New(), "primary-openai", database.AIProviderTypeOpenai)
			req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tt.model)
			req.CallConfig = callConfig(tt.override)

			model, err := server.newModel(
				t.Context(),
				req,
				aibridgeTestRoute(provider),
				modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			)
			require.NoError(t, err)
			_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Prompt: []fantasy.Message{{
				Role:    fantasy.MessageRoleUser,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
			}}})
			require.NoError(t, err)

			require.Equal(t, tt.wantPath, <-paths)
		})
	}
}

func TestAIGatewayModelChatCompletionsTokenLimitField(t *testing.T) {
	t.Parallel()

	const callLimit = int64(32000)
	forceCompletions := false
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
				OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: &forceCompletions},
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
				OpenAIConfig: &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: &forceCompletions},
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

			bodies := make(chan []byte, 1)
			factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				bodyBytes, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				bodies <- bodyBytes
				body := `{"id":"chatcmpl_test","object":"chat.completion","created":0,"model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})}
			server := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
			provider := aibridgeTestAIProvider(uuid.New(), "primary", tt.providerType)
			req := aibridgeTestRequest(database.Chat{ID: uuid.New(), OwnerID: uuid.New()}, tt.model)
			req.CallConfig = tt.callConfig
			model, err := server.newModel(t.Context(), req, aibridgeTestRoute(provider), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
			require.NoError(t, err)
			_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{
				MaxOutputTokens: new(callLimit),
				ProviderOptions: chatprovider.ProviderOptionsForCall(model, req.CallConfig, nil),
				Prompt: []fantasy.Message{{
					Role:    fantasy.MessageRoleUser,
					Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
				}},
			})
			require.NoError(t, err)

			var body map[string]any
			require.NoError(t, json.Unmarshal(<-bodies, &body))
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
			factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				bodyBytes, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				bodies <- bodyBytes
				body := `{"id":"chatcmpl_test","object":"chat.completion","created":0,"model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})}
			provider := aibridgeTestAIProvider(uuid.New(), "test-provider", tt.providerType)
			db := dbmock.NewMockStore(gomock.NewController(t))
			db.EXPECT().GetAIProviderByID(gomock.Any(), provider.ID).Return(provider, nil)
			server := &Server{
				db:                       db,
				logger:                   slogtest.Make(t, nil),
				aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
			}
			resolved, err := server.resolveModelCall(t.Context(), modelCallSpec{
				chat: database.Chat{ID: uuid.New(), OwnerID: uuid.New()},
				explicitConfig: &database.ChatModelConfig{
					ID:           uuid.New(),
					Model:        tt.model,
					AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true},
					Options:      json.RawMessage(tt.options),
				},
				buildOptions: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			})
			require.NoError(t, err)
			call := resolved.newCall()
			call.Prompt = []fantasy.Message{{
				Role:    fantasy.MessageRoleUser,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
			}}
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
	aiProvider := aibridgeTestAIProvider(providerID, "primary-openai", database.AIProviderTypeOpenai)

	t.Run("NilFactory", func(t *testing.T) {
		t.Parallel()
		server := &Server{}
		_, err := server.newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(aiProvider), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorContains(t, err, "transport factory")
	})

	t.Run("FactoryError", func(t *testing.T) {
		t.Parallel()
		factory := &aibridgeTestFactory{err: xerrors.New("boom")}
		server := &Server{
			aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
		}
		_, err := server.newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(aiProvider), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorContains(t, err, "boom")
	})

	t.Run("MissingProviderName", func(t *testing.T) {
		t.Parallel()
		server := &Server{}
		missingNameProvider := aibridgeTestAIProvider(providerID, "", database.AIProviderTypeOpenai)
		_, err := server.newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(missingNameProvider), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorContains(t, err, "AI provider name")
	})

	t.Run("MissingAPIKeyID", func(t *testing.T) {
		t.Parallel()
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("transport must not be used without an API key ID")
			return nil, xerrors.New("unreachable")
		})}
		server := &Server{
			aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
		}
		_, err := server.newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(aiProvider), modelBuildOptions{})
		require.ErrorContains(t, err, "active turn API key ID")

		classified := chaterror.Classify(err)
		require.Equal(t, codersdk.ChatErrorKindMissingKey, classified.Kind,
			"production path must return a pre-classified missing_key error")
		require.False(t, classified.Retryable)
	})

	t.Run("StaticModel", func(t *testing.T) {
		t.Parallel()
		server := &Server{}
		_, err := server.newModel(t.Context(), aibridgeTestRequest(chat, "gpt-4"), newAIGatewayModelRoute(database.AIProvider{}, "", aiGatewayProviderAuth{}), modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorContains(t, err, "concrete AI provider")
	})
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

			type seenRequest struct {
				model string
				path  string
			}
			seen := make(chan seenRequest, 1)
			factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				var payload struct {
					Model string `json:"model"`
				}
				require.NoError(t, json.Unmarshal(body, &payload))
				seen <- seenRequest{model: payload.Model, path: req.URL.Path}

				var responsePayload map[string]any
				if strings.Contains(req.URL.Path, "/responses") {
					responsePayload = map[string]any{
						"id":         "resp_test",
						"object":     "response",
						"created_at": 0,
						"status":     "completed",
						"model":      modelName,
						"output": []map[string]any{{
							"id":      "msg_test",
							"type":    "message",
							"role":    "assistant",
							"content": []map[string]any{{"type": "output_text", "text": "hello"}},
						}},
						"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
					}
				} else {
					responsePayload = map[string]any{
						"id":      "chatcmpl-test",
						"object":  "chat.completion",
						"created": 0,
						"model":   modelName,
						"choices": []map[string]any{{
							"index":         0,
							"message":       map[string]any{"role": "assistant", "content": "hello"},
							"finish_reason": "stop",
						}},
						"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
					}
				}
				responseBody, err := json.Marshal(responsePayload)
				require.NoError(t, err)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(string(responseBody))),
					Request:    req,
				}, nil
			})}
			chat := database.Chat{ID: uuid.New(), OwnerID: uuid.New()}
			server := &Server{
				aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
			}

			model, err := server.newModel(
				t.Context(),
				aibridgeTestRequest(chat, modelName),
				aibridgeTestRoute(aibridgeTestAIProvider(uuid.New(), tt.providerName, tt.providerType)),
				modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			)
			require.NoError(t, err)
			_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Prompt: []fantasy.Message{{
				Role:    fantasy.MessageRoleUser,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
			}}})
			require.NoError(t, err)

			got := <-seen
			require.NotEmpty(t, got.path)
			require.Equal(t, modelName, got.model)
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

			factory := &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("model construction must not send a request")
				return nil, xerrors.New("unreachable")
			})}
			provider := aibridgeTestAIProvider(uuid.New(), "test-provider", tt.providerType)
			db := dbmock.NewMockStore(gomock.NewController(t))
			db.EXPECT().GetAIProviderByID(gomock.Any(), provider.ID).Return(provider, nil)
			server := &Server{
				db:                       db,
				logger:                   slogtest.Make(t, nil),
				aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
			}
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
			resolved, err := server.resolveModelCall(t.Context(), modelCallSpec{
				chat: database.Chat{ID: uuid.New(), OwnerID: uuid.New()},
				explicitConfig: &database.ChatModelConfig{
					ID:           uuid.New(),
					Model:        model,
					AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true},
					Options:      options,
				},
				requireOpenAIResponses: tt.require,
				buildOptions:           modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			})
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
	factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotAPIKeyID, ok := aibridge.DelegatedAPIKeyIDFromContext(req.Context())
		seen <- seenRequest{
			apiKeyID: gotAPIKeyID,
			ok:       ok,
			path:     req.URL.Path,
		}
		body := `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"gpt-4","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})}
	chat := database.Chat{ID: uuid.New(), OwnerID: uuid.New()}
	server := &Server{
		aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
	}

	ctx := aibridge.WithDelegatedAPIKeyID(t.Context(), "context-key-must-be-ignored")
	model, err := server.newModel(ctx, aibridgeTestRequest(chat, "gpt-4"), aibridgeTestRoute(aibridgeTestAIProvider(providerID, "primary-openai", database.AIProviderTypeOpenai)), modelBuildOptions{ActiveAPIKeyID: apiKeyID, RecordHTTP: true})
	require.NoError(t, err)
	_, err = model.LanguageModel().Generate(t.Context(), fantasy.Call{Prompt: []fantasy.Message{{
		Role:    fantasy.MessageRoleUser,
		Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
	}}})
	require.NoError(t, err)

	got := <-seen
	gotProvider, gotSource := factory.recorded()
	require.Equal(t, "primary-openai", gotProvider)
	require.Equal(t, aibridge.SourceAgents, gotSource)
	require.True(t, got.ok)
	require.Equal(t, "/v1/responses", got.path)
	require.Equal(t, apiKeyID, got.apiKeyID)
}

const openaiResponseBody = `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"gpt-4","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`

func openaiRoundTrip(t *testing.T, fn func(*http.Request)) roundTripFunc {
	t.Helper()
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if fn != nil {
			fn(req)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(openaiResponseBody)),
			Request:    req,
		}, nil
	})
}

// TestNewModelAttributionImmutablePerRequest verifies that a chat retaining the
// same synthetic API key receives attribution from its current workspace
// binding and its organization. Detaching and reattaching must not retain an
// earlier workspace ID.
func TestNewModelAttributionImmutablePerRequest(t *testing.T) {
	t.Parallel()

	const sharedAPIKeyID = "shared-synthetic-key"
	provider := aibridgeTestAIProvider(uuid.New(), "primary-openai", database.AIProviderTypeOpenai)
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
	factory := &aibridgeTestFactory{rt: openaiRoundTrip(t, func(req *http.Request) {
		apiKeyID, _ := aibridge.DelegatedAPIKeyIDFromContext(req.Context())
		attr, _ := aibridge.DelegatedAttributionFromContext(req.Context())
		seen <- seenRequest{apiKeyID: apiKeyID, workspaceID: attr.WorkspaceID, organizationID: attr.DelegatedOrganizationID}
	})}
	server := &Server{aibridgeTransportFactory: aibridgeTestFactoryPointer(factory)}
	call := fantasy.Call{Prompt: []fantasy.Message{{
		Role:    fantasy.MessageRoleUser,
		Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
	}}}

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
