package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type titleOverrideFixture struct {
	ctx      context.Context
	db       *dbmock.MockStore
	logger   slog.Logger
	server   *Server
	chat     database.Chat
	messages []database.ChatMessage
}

func newTitleOverrideFixture(t *testing.T) *titleOverrideFixture {
	t.Helper()
	db := dbmock.NewMockStore(gomock.NewController(t))
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	chat, messages := titleOverrideTestChatAndMessages(t)
	return &titleOverrideFixture{
		ctx:      testutil.Context(t, testutil.WaitShort),
		db:       db,
		logger:   logger,
		server:   titleOverrideTestServer(db, logger),
		chat:     chat,
		messages: messages,
	}
}

func (f *titleOverrideFixture) expectOverride(cfg database.ChatModelConfig, effort string, provider database.AIProviderSummary, withKey bool) {
	f.db.EXPECT().GetChatOrganizationModelOverride(
		gomock.Any(),
		modelOverrideParams(f.chat, titleGenerationOverrideContext),
	).Return(orgModelOverride(f.chat, titleGenerationOverrideContext, cfg.ID, effort), nil)
	f.db.EXPECT().GetChatModelConfigByID(gomock.Any(), cfg.ID).Return(cfg, nil)
	if withKey {
		expectAIProviderWithKey(f.db, provider)
	} else {
		expectAIProvider(f.db, provider)
	}
}

func openAIResponsesTitleResponse(req *http.Request, model, title string) *http.Response {
	text := strconv.Quote(`{"title":"` + title + `"}`)
	body := `{"id":"resp_test","object":"response","created_at":0,"status":"completed","model":"` + model + `","output":[{"id":"msg_test","type":"message","role":"assistant","content":[{"type":"output_text","text":` + text + `}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestMaybeGenerateChatTitle_TitleGenerationOverride(t *testing.T) {
	t.Parallel()

	t.Run("SetUsable", func(t *testing.T) {
		t.Parallel()

		f := newTitleOverrideFixture(t)
		overrideConfig := titleOverrideModelConfig("gpt-5", true)
		providerID := uuid.New()
		overrideConfig.AIProviderID = uuid.NullUUID{UUID: providerID, Valid: true}
		options, err := json.Marshal(codersdk.ChatModelCallConfig{
			ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{
				Default: new(codersdk.ChatModelReasoningEffortLow),
				Max:     new(codersdk.ChatModelReasoningEffortHigh),
			},
		})
		require.NoError(t, err)
		overrideConfig.Options = options
		wantTitle := "Override title"

		var requestCount atomic.Int32
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requestCount.Add(1)
			bodyBytes, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			var raw map[string]any
			require.NoError(t, json.Unmarshal(bodyBytes, &raw))
			require.Equal(t, string(fantasyopenai.ReasoningEffortHigh), raw["reasoning"].(map[string]any)["effort"])
			return openAIResponsesTitleResponse(req, "gpt-5", wantTitle), nil
		})}

		f.expectOverride(overrideConfig, "xhigh", aibridgeTestProvider(providerID, "primary-openai", database.AIProviderTypeOpenai), true)
		f.db.EXPECT().UpdateChatTitleByID(gomock.Any(), database.UpdateChatTitleByIDParams{
			ID:          f.chat.ID,
			Title:       wantTitle,
			TitleSource: database.ChatTitleSourceGenerated,
		}).Return(chatWithGeneratedTitle(f.chat, wantTitle), nil)

		f.server.aibridgeTransportFactory = aibridgeTestFactoryPointer(factory)
		resolved, err := f.server.resolveQuickgenModel(f.ctx, "title", f.chat, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.NoError(t, err)
		require.Equal(t, overrideConfig, resolved.dbConfig)
		f.server.maybeGenerateChatTitle(f.ctx, f.chat, f.messages, nil, resolved, f.logger, nil)

		require.Equal(t, int32(1), requestCount.Load())
	})

	t.Run("CallFailure", func(t *testing.T) {
		t.Parallel()

		f := newTitleOverrideFixture(t)
		overrideConfig := titleOverrideModelConfig("gpt-4.1", true)
		providerID := uuid.New()
		overrideConfig.AIProviderID = uuid.NullUUID{UUID: providerID, Valid: true}

		var requestCount atomic.Int32
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
			requestCount.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})}

		f.expectOverride(overrideConfig, "", aibridgeTestProvider(providerID, "primary-openai", database.AIProviderTypeOpenai), true)

		f.server.aibridgeTransportFactory = aibridgeTestFactoryPointer(factory)
		resolved, err := f.server.resolveQuickgenModel(f.ctx, "title", f.chat, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.NoError(t, err)
		f.server.maybeGenerateChatTitle(f.ctx, f.chat, f.messages, nil, resolved, f.logger, nil)

		require.Equal(t, int32(1), requestCount.Load())
	})
}

func TestResolveQuickgenModel_TitleGenerationOverride(t *testing.T) {
	t.Parallel()

	t.Run("Unset", func(t *testing.T) {
		t.Parallel()

		f := newTitleOverrideFixture(t)
		providerID := uuid.New()
		preferredConfig := database.ChatModelConfig{
			ID:           uuid.New(),
			AIProviderID: uuid.NullUUID{UUID: providerID, Valid: true},
			Model:        preferredTitleModels[1].model,
			Enabled:      true,
		}

		f.db.EXPECT().GetChatOrganizationModelOverride(gomock.Any(), modelOverrideParams(f.chat, titleGenerationOverrideContext)).Return(database.ChatOrganizationModelOverride{}, sql.ErrNoRows)
		f.db.EXPECT().GetEnabledChatModelConfigsByOrganization(gomock.Any(), f.chat.OrganizationID).Return([]database.GetEnabledChatModelConfigsByOrganizationRow{
			{ChatModelConfig: database.ChatModelConfig{Model: "gpt-4.1", Enabled: true}, Provider: "openai"},
			{ChatModelConfig: preferredConfig, Provider: preferredTitleModels[1].provider},
		}, nil)
		expectAIProvider(f.db, aibridgeTestProvider(providerID, "primary-openai", database.AIProviderTypeOpenai))

		resolved, err := f.server.resolveQuickgenModel(f.ctx, "title", f.chat, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.NoError(t, err)
		require.True(t, resolved.model.Valid())
		require.Equal(t, preferredConfig, resolved.dbConfig)
	})

	t.Run("NonDefaultOrgDoesNotUseDefaultOrgConfigs", func(t *testing.T) {
		t.Parallel()

		f := newTitleOverrideFixture(t)
		f.chat.OrganizationID = uuid.New()

		f.db.EXPECT().GetChatOrganizationModelOverride(gomock.Any(), modelOverrideParams(f.chat, titleGenerationOverrideContext)).Return(database.ChatOrganizationModelOverride{}, sql.ErrNoRows)
		f.db.EXPECT().GetEnabledChatModelConfigsByOrganization(gomock.Any(), f.chat.OrganizationID).Return(nil, nil).AnyTimes()

		resolved, err := f.server.resolveQuickgenModel(f.ctx, "title", f.chat, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
		require.ErrorIs(t, err, ErrNoDefaultChatModelConfig)
		require.Equal(t, resolvedModelCall{}, resolved)
	})

	overrideCases := []struct {
		name         string
		model        string
		providerName string
		providerType database.AIProviderType
		keylessAuth  bool
	}{
		{
			name:         "SetUsable",
			model:        "gpt-4.1",
			providerName: "primary-openai",
			providerType: database.AIProviderTypeOpenai,
		},
		{
			// Claude Platform on AWS authenticates with ambient AWS credentials and
			// stores no API keys.
			name:         "AmbientCredentials",
			model:        "claude-haiku-4-5",
			providerName: "claude-platform-aws",
			providerType: database.AIProviderTypeAnthropic,
			keylessAuth:  true,
		},
	}
	for _, tc := range overrideCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newTitleOverrideFixture(t)
			overrideConfig := titleOverrideModelConfig(tc.model, true)
			providerID := uuid.New()
			overrideConfig.AIProviderID = uuid.NullUUID{UUID: providerID, Valid: true}
			provider := aibridgeTestProvider(providerID, tc.providerName, tc.providerType)
			provider.KeylessAuth = tc.keylessAuth

			f.expectOverride(overrideConfig, "", provider, !tc.keylessAuth)

			resolved, err := f.server.resolveQuickgenModel(f.ctx, "title", f.chat, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()})
			require.NoError(t, err)
			require.True(t, resolved.model.Valid())
			require.Equal(t, overrideConfig, resolved.dbConfig)
		})
	}
}

func TestGenerateManualTitleCandidate_UsesSyntheticAPIKey(t *testing.T) {
	t.Parallel()

	f := newTitleOverrideFixture(t)
	f.chat.OrganizationID = uuid.New()
	overrideConfig := titleOverrideModelConfig("gpt-4.1", true)
	overrideConfig.OrganizationID = f.chat.OrganizationID
	providerID := uuid.New()
	overrideConfig.AIProviderID = uuid.NullUUID{UUID: providerID, Valid: true}
	overrideConfig.Options = modelCallSentinelOptions(t, "title-options-sentinel")
	apiKeyID := uuid.NewString()
	wantTitle := "Synthetic title"
	seenAPIKeyID := make(chan string, 1)
	seenBody := make(chan []byte, 1)
	factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		delegatedID, _ := aibridge.DelegatedAPIKeyIDFromContext(req.Context())
		seenAPIKeyID <- delegatedID
		bodyBytes, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		seenBody <- bodyBytes
		return openAIResponsesTitleResponse(req, "gpt-4.1", wantTitle), nil
	})}

	f.db.EXPECT().GetChatMessagesByChatIDAscPaginated(gomock.Any(), database.GetChatMessagesByChatIDAscPaginatedParams{
		ChatID:   f.chat.ID,
		AfterID:  0,
		LimitVal: manualTitleMessageWindowLimit,
	}).Return(f.messages, nil)
	f.db.EXPECT().GetChatMessagesByChatIDDescPaginated(gomock.Any(), database.GetChatMessagesByChatIDDescPaginatedParams{
		ChatID:   f.chat.ID,
		BeforeID: 0,
		LimitVal: manualTitleMessageWindowLimit,
	}).Return(nil, nil)
	f.db.EXPECT().GetChatGatewayAPIKey(gomock.Any(), database.GetChatGatewayAPIKeyParams{
		UserID:    f.chat.OwnerID,
		TokenName: GatewayTokenName(f.chat.OwnerID),
	}).Return(database.APIKey{
		ID:        apiKeyID,
		UserID:    f.chat.OwnerID,
		ExpiresAt: time.Now().Add(48 * time.Hour),
	}, nil)
	f.expectOverride(overrideConfig, "", aibridgeTestProvider(providerID, "primary-openai", database.AIProviderTypeOpenai), true)

	f.server.clock = quartz.NewReal()
	f.server.aibridgeTransportFactory = aibridgeTestFactoryPointer(factory)
	title, err := f.server.generateManualTitleCandidate(f.ctx, f.chat)
	require.NoError(t, err)
	require.Equal(t, wantTitle, title)
	require.Equal(t, apiKeyID, testutil.RequireReceive(f.ctx, t, seenAPIKeyID))

	var raw map[string]any
	require.NoError(t, json.Unmarshal(testutil.RequireReceive(f.ctx, t, seenBody), &raw))
	require.Equal(t, "title-options-sentinel", raw["user"])
}

func titleOverrideTestChatAndMessages(t *testing.T) (database.Chat, []database.ChatMessage) {
	t.Helper()

	userPrompt := "review pull request 123 and fix comments"
	chat := database.Chat{
		ID:          uuid.New(),
		OwnerID:     uuid.New(),
		Title:       chatprompt.FallbackTitle(userPrompt),
		TitleSource: database.ChatTitleSourceFallback,
	}
	message := mustChatMessage(
		t,
		database.ChatMessageRoleUser,
		database.ChatMessageVisibilityBoth,
		codersdk.ChatMessageText(userPrompt),
	)
	message.ID = 1
	return chat, []database.ChatMessage{message}
}

func titleOverrideTestServer(db database.Store, logger slog.Logger) *Server {
	factory := &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	return &Server{
		db:                       db,
		pubsub:                   dbpubsub.NewInMemory(),
		logger:                   logger,
		configCache:              newChatConfigCache(context.Background(), db, quartz.NewReal()),
		aibridgeTransportFactory: aibridgeTestFactoryPointer(factory),
		chatLimits:               Limits{}.withDefaults(),
	}
}

func titleOverrideModelConfig(model string, enabled bool) database.ChatModelConfig {
	return database.ChatModelConfig{
		ID:      uuid.New(),
		Model:   model,
		Enabled: enabled,
	}
}

func chatWithGeneratedTitle(chat database.Chat, title string) database.Chat {
	chat.Title = title
	chat.TitleSource = database.ChatTitleSourceGenerated
	return chat
}
