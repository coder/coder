package chatd

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func modelCallSentinelOptions(t *testing.T, user string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(codersdk.ChatModelCallConfig{
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			OpenAI: &codersdk.ChatModelOpenAIProviderOptions{
				User: ptr.Ref(user),
			},
		},
	})
	require.NoError(t, err)
	return raw
}

// The transport decides which of the two OpenAI option shapes derivation
// produces, so both are accepted.
func requireOpenAIUserOption(t *testing.T, options fantasy.ProviderOptions, user string) {
	t.Helper()
	switch opts := options[fantasyopenai.Name].(type) {
	case *fantasyopenai.ResponsesProviderOptions:
		require.NotNil(t, opts.User)
		require.Equal(t, user, *opts.User)
	case *fantasyopenai.ProviderOptions:
		require.NotNil(t, opts.User)
		require.Equal(t, user, *opts.User)
	default:
		t.Fatalf("unexpected openai provider options type %T", opts)
	}
}

func requireOpenAIReasoningEffort(t *testing.T, options fantasy.ProviderOptions, effort string) {
	t.Helper()
	switch opts := options[fantasyopenai.Name].(type) {
	case *fantasyopenai.ResponsesProviderOptions:
		require.NotNil(t, opts.ReasoningEffort)
		require.Equal(t, fantasyopenai.ReasoningEffort(effort), *opts.ReasoningEffort)
	case *fantasyopenai.ProviderOptions:
		require.NotNil(t, opts.ReasoningEffort)
		require.Equal(t, fantasyopenai.ReasoningEffort(effort), *opts.ReasoningEffort)
	default:
		t.Fatalf("unexpected openai provider options type %T", opts)
	}
}

func TestResolvedModelCallFastModeWire(t *testing.T) {
	t.Parallel()
	for _, useResponses := range []bool{false, true} {
		t.Run(fmt.Sprintf("responses=%t", useResponses), func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name      string
				allowed   bool
				requested bool
				priceErr  error
				tier      string
				purpose   string
				wantTier  string
				wantErr   string
			}{
				{name: "enabled", allowed: true, requested: true, wantTier: "priority"},
				{name: "missing price", allowed: true, requested: true, priceErr: sql.ErrNoRows, wantErr: "Fast pricing is not configured"},
				{name: "price lookup failure", allowed: true, requested: true, priceErr: xerrors.New("catalog unavailable"), wantErr: "catalog unavailable"},
				{name: "disabled", allowed: false, requested: true, wantTier: "flex"},
				{name: "off", allowed: true, requested: false, wantTier: "flex"},
				{name: "configured priority background", tier: "priority", purpose: "chat_summary", wantTier: "priority"},
				{name: "configured priority missing price", tier: "priority", purpose: "chat_summary", priceErr: sql.ErrNoRows, wantErr: "Fast pricing is not configured"},
				{name: "disabled override preserves configured priority", tier: "priority", requested: true, priceErr: sql.ErrNoRows, wantErr: "Fast pricing is not configured"},
				{name: "configured default", tier: "default", purpose: "chat_summary", wantTier: "default"},
				{name: "configured fast", tier: "fast", purpose: "chat_summary", wantTier: "fast"},
				{name: "configured fast missing price", tier: "fast", purpose: "chat_summary", priceErr: sql.ErrNoRows, wantErr: "Fast pricing is not configured"},
			} {
				if useResponses && tc.tier == "fast" {
					continue // The Responses transport drops unknown service tiers.
				}
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					ctx := testutil.Context(t, testutil.WaitShort)
					db := dbmock.NewMockStore(gomock.NewController(t))
					chat, _ := titleOverrideTestChatAndMessages(t)
					providerID := uuid.New()
					config := titleOverrideModelConfig("gpt-4o-mini", true)
					config.AIProviderID = uuid.NullUUID{UUID: providerID, Valid: true}
					chat.LastModelConfigID = config.ID
					chat.LastFastMode = sql.NullBool{Bool: true, Valid: true}
					tier := tc.tier
					if tier == "" {
						tier = "flex"
					}
					callConfig := codersdk.ChatModelCallConfig{
						AllowFastMode:   ptr.Ref(tc.allowed),
						OpenAIConfig:    &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: ptr.Ref(useResponses)},
						ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{ServiceTier: ptr.Ref(tier)}},
					}
					var err error
					config.Options, err = json.Marshal(callConfig)
					require.NoError(t, err)
					db.EXPECT().GetEnabledChatModelConfigByID(gomock.Any(), config.ID).Return(config, nil)
					db.EXPECT().GetAIProviderByID(gomock.Any(), providerID).Return(aibridgeTestAIProvider(providerID, "primary-openai", database.AIProviderTypeOpenai), nil).AnyTimes()
					db.EXPECT().GetAIProviderKeysByProviderID(gomock.Any(), providerID).Return([]database.AIProviderKey{{ProviderID: providerID, APIKey: "test-key"}}, nil).AnyTimes()
					if (tc.allowed && tc.requested) || tc.tier == "priority" || tc.tier == "fast" {
						db.EXPECT().GetAIModelPriceForProvider(gomock.Any(), database.GetAIModelPriceForProviderParams{
							ProviderType: string(database.AIProviderTypeOpenai), ProviderID: providerID,
							OrganizationID: uuid.NullUUID{UUID: chat.OrganizationID, Valid: true},
							Model:          config.Model, ProviderModel: config.Model, ServiceTier: "fast",
						}).Return(database.GetAIModelPriceForProviderRow{
							Model:      config.Model,
							InputPrice: sql.NullInt64{Int64: 2, Valid: true}, OutputPrice: sql.NullInt64{Int64: 8, Valid: true},
							CacheReadPrice: sql.NullInt64{Int64: 1, Valid: true}, CacheWritePrice: sql.NullInt64{Int64: 1, Valid: true},
						}, tc.priceErr)
					}
					var requestBody map[string]any
					server := titleOverrideTestServer(db, slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}))
					server.aibridgeTransportFactory = aibridgeTestFactoryPointer(&aibridgeTestFactory{
						rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
							defer req.Body.Close()
							err := json.NewDecoder(req.Body).Decode(&requestBody)
							if err != nil {
								return nil, err
							}
							return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"rejected"}}`)), Request: req}, nil
						}),
					})
					resolved, err := server.resolveModelCall(ctx, modelCallSpec{
						purpose: tc.purpose, chat: chat, requestedFastMode: tc.requested,
						buildOptions: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
					})
					if tc.wantErr != "" {
						require.ErrorContains(t, err, tc.wantErr)
						require.Nil(t, requestBody)
						if errors.Is(tc.priceErr, sql.ErrNoRows) {
							classified := chaterror.Classify(err)
							require.Equal(t, codersdk.ChatErrorKindConfig, classified.Kind)
							require.False(t, classified.Retryable)
							require.Contains(t, classified.Detail, "complete Fast pricing")
						}
						return
					}
					require.NoError(t, err)
					call := resolved.newCall()
					call.Prompt = []fantasy.Message{{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}}}}
					_, err = resolved.model.LanguageModel().Generate(ctx, call)
					require.Error(t, err)
					require.Equal(t, tc.wantTier, requestBody["service_tier"])
					if tc.allowed && tc.requested {
						call.ProviderOptions = compactionSummaryCall(resolved).ProviderOptions
						_, err = resolved.model.LanguageModel().Generate(ctx, call)
						require.Error(t, err)
						require.Equal(t, tier, requestBody["service_tier"])
					}
				})
			}
		})
	}
}

func TestResolveModelCallDerivesProviderOptions(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	chat, _ := titleOverrideTestChatAndMessages(t)
	providerID := uuid.New()
	config := titleOverrideModelConfig("gpt-4o-mini", true)
	config.AIProviderID = uuid.NullUUID{UUID: providerID, Valid: true}
	config.Options = modelCallSentinelOptions(t, "summary-options-sentinel")
	chat.LastModelConfigID = config.ID

	db.EXPECT().GetEnabledChatModelConfigByID(gomock.Any(), config.ID).Return(config, nil)
	db.EXPECT().GetAIProviderByID(gomock.Any(), providerID).Return(aibridgeTestAIProvider(providerID, "primary-openai", database.AIProviderTypeOpenai), nil).AnyTimes()
	db.EXPECT().GetAIProviderKeysByProviderID(gomock.Any(), providerID).Return([]database.AIProviderKey{{
		ProviderID: providerID,
		APIKey:     "test-key",
	}}, nil).AnyTimes()

	server := titleOverrideTestServer(db, logger)
	resolved, err := server.resolveModelCall(ctx, modelCallSpec{
		purpose:      "chat_summary",
		chat:         chat,
		buildOptions: modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
	})
	require.NoError(t, err)
	requireOpenAIUserOption(t, resolved.providerOptions, "summary-options-sentinel")
	requireOpenAIUserOption(t, summaryObjectCall(resolved).ProviderOptions, "summary-options-sentinel")
}

func TestResolvedModelCallStageModelMarksBedrockSettings(t *testing.T) {
	t.Parallel()
	settings, err := json.Marshal(codersdk.AIProviderSettings{
		Bedrock: &codersdk.AIProviderBedrockSettings{Region: "us-east-1"},
	})
	require.NoError(t, err)
	resolved := resolvedModelCall{
		route: aiGatewayModelRoute{Provider: database.AIProvider{
			Type:     database.AIProviderTypeAnthropic,
			Settings: sql.NullString{String: string(settings), Valid: true},
		}},
		resolvedModel: "claude",
	}

	require.True(t, resolved.stageModel().Bedrock)
}

func TestResolveModelCallStageModel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		providerType    database.AIProviderType
		reasoningEffort *codersdk.ChatModelReasoningEffortConfig
		requestedEffort *string
		wantEffort      string
	}{
		{
			name:            "ClampedToMax",
			providerType:    database.AIProviderTypeOpenai,
			reasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: ptr.Ref("low"), Max: ptr.Ref("medium")},
			requestedEffort: ptr.Ref("high"),
			wantEffort:      "medium",
		},
		{
			name:         "EmptyWithoutConfig",
			providerType: database.AIProviderTypeOpenai,
			wantEffort:   "",
		},
		{
			// gpt-5 infers openai, so the provider type must come from the
			// configured provider.
			name:            "CopilotProviderType",
			providerType:    database.AIProviderTypeCopilot,
			reasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: ptr.Ref("low")},
			wantEffort:      "low",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
			ctrl := gomock.NewController(t)
			db := dbmock.NewMockStore(ctrl)
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
			chat, _ := titleOverrideTestChatAndMessages(t)
			providerID := uuid.New()
			config := titleOverrideModelConfig("gpt-5", true)
			config.AIProviderID = uuid.NullUUID{UUID: providerID, Valid: true}
			options, err := json.Marshal(codersdk.ChatModelCallConfig{ReasoningEffort: tt.reasoningEffort})
			require.NoError(t, err)
			config.Options = options
			chat.LastModelConfigID = config.ID

			db.EXPECT().GetEnabledChatModelConfigByID(gomock.Any(), config.ID).Return(config, nil)
			db.EXPECT().GetAIProviderByID(gomock.Any(), providerID).Return(aibridgeTestAIProvider(providerID, "primary", tt.providerType), nil).AnyTimes()
			db.EXPECT().GetAIProviderKeysByProviderID(gomock.Any(), providerID).Return([]database.AIProviderKey{{
				ProviderID: providerID,
				APIKey:     "test-key",
			}}, nil).AnyTimes()

			tracer, recorder := newStageTestTracer(t)
			server := titleOverrideTestServer(db, logger)
			server.stages = tracer
			server.aibridgeTransportFactory = aibridgeTestFactoryPointer(&aibridgeTestFactory{
				rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rejected"}}`)),
						Request:    req,
					}, nil
				}),
			})
			resolved, err := server.resolveModelCall(ctx, modelCallSpec{
				purpose:         "chat_turn",
				chat:            chat,
				requestedEffort: tt.requestedEffort,
				buildOptions:    modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			})
			require.NoError(t, err)
			require.Equal(t, tt.wantEffort, resolved.resolvedEffort)
			require.NotEmpty(t, resolved.model.Provider())
			wantStageModel := chatloop.StageModel{Provider: resolved.model.Provider(), ProviderType: string(tt.providerType), Model: "gpt-5", Effort: tt.wantEffort}
			require.Equal(t, wantStageModel, resolved.stageModel())
			if tt.providerType == database.AIProviderTypeOpenai && tt.wantEffort != "" {
				requireOpenAIReasoningEffort(t, resolved.providerOptions, tt.wantEffort)
			}

			_, err = resolved.model.LanguageModel().Generate(ctx, fantasy.Call{Prompt: []fantasy.Message{{
				Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hello"}},
			}}})
			require.Error(t, err)
			ended := recorder.Ended()
			require.Len(t, ended, 2)
			// The provider attempt ends inside the model call's chat span.
			attemptSpan, modelCall := ended[0], ended[1]
			require.Equal(t, chatloop.StageModelCall, spanStage(modelCall))
			require.Equal(t, modelCall.SpanContext().SpanID(), attemptSpan.Parent().SpanID())
			require.Contains(t, modelCall.Attributes(), attribute.String(chatloop.AttrProvider, wantStageModel.Provider))
			require.Equal(t, string(chatloop.StageProviderAttempt), attemptSpan.Name())
			require.Contains(t, attemptSpan.Attributes(), attribute.String(chatloop.AttrProvider, wantStageModel.Provider))
			require.Contains(t, attemptSpan.Attributes(), attribute.String(chatloop.AttrProviderType, wantStageModel.ProviderType))
			require.Contains(t, attemptSpan.Attributes(), attribute.String(chatloop.AttrModel, wantStageModel.Model))
			if wantStageModel.Effort != "" {
				require.Contains(t, attemptSpan.Attributes(), attribute.String(chatloop.AttrReasoningEffort, wantStageModel.Effort))
			}
		})
	}
}
