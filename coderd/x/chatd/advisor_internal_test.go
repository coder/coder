package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type advisorOverrideStubStore struct {
	database.Store

	advisorModelConfigID          uuid.UUID
	advisorReasoningEffort        *string
	getEnabledChatModelConfigByID func(context.Context, uuid.UUID) (database.ChatModelConfig, error)
	getChatModelConfigByID        func(context.Context, uuid.UUID) (database.ChatModelConfig, error)
	getAIProviderSummaryByID      func(context.Context, uuid.UUID) (database.AIProviderSummary, error)
}

func (s *advisorOverrideStubStore) GetChatOrganizationModelOverride(
	_ context.Context,
	params database.GetChatOrganizationModelOverrideParams,
) (database.ChatOrganizationModelOverride, error) {
	if s.advisorModelConfigID == uuid.Nil {
		return database.ChatOrganizationModelOverride{}, sql.ErrNoRows
	}
	override := database.ChatOrganizationModelOverride{
		OrganizationID: params.OrganizationID,
		Context:        params.Context,
		ModelConfigID:  s.advisorModelConfigID,
	}
	if s.advisorReasoningEffort != nil {
		override.ReasoningEffort = sql.NullString{String: *s.advisorReasoningEffort, Valid: true}
	}
	return override, nil
}

func (s *advisorOverrideStubStore) GetEnabledChatModelConfigByID(ctx context.Context, id uuid.UUID) (database.ChatModelConfig, error) {
	if s.getEnabledChatModelConfigByID == nil {
		return database.ChatModelConfig{}, xerrors.New("unexpected GetEnabledChatModelConfigByID call")
	}
	return s.getEnabledChatModelConfigByID(ctx, id)
}

func (s *advisorOverrideStubStore) GetChatModelConfigByID(ctx context.Context, id uuid.UUID) (database.ChatModelConfig, error) {
	if s.getChatModelConfigByID != nil {
		return s.getChatModelConfigByID(ctx, id)
	}
	return database.ChatModelConfig{}, xerrors.New("unexpected GetChatModelConfigByID call")
}

func (s *advisorOverrideStubStore) GetAIProviderSummaryByID(ctx context.Context, id uuid.UUID) (database.AIProviderSummary, error) {
	if s.getAIProviderSummaryByID == nil {
		return database.AIProviderSummary{}, xerrors.New("unexpected GetAIProviderSummaryByID call")
	}
	return s.getAIProviderSummaryByID(ctx, id)
}

// newAdvisorTestServer builds a Server literal instead of calling New because
// New wires services (debug logging, BYOK) that query the stub store.
func newAdvisorTestServer(
	ctx context.Context,
	t *testing.T,
	store database.Store,
	opts ...internalTestServerOpt,
) *Server {
	t.Helper()
	var cfg internalTestServerConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	return &Server{
		db:                       store,
		logger:                   slog.Make(),
		configCache:              newChatConfigCache(ctx, store, quartz.NewMock(t)),
		aibridgeTransportFactory: cfg.transportFactory,
		chatLimits:               cfg.limits.withDefaults(),
	}
}

const advisorTestMaxOutputTokens = int64(16384)

// newAdvisorModelStub wires an advisorOverrideStubStore whose model config
// (for both enabled and by-ID lookups) points at an OpenAI AI-bridge provider.
func newAdvisorModelStub(options json.RawMessage) (uuid.UUID, database.Chat, *advisorOverrideStubStore) {
	configID := uuid.New()
	providerID := uuid.New()
	organizationID := uuid.New()
	modelCfg := database.ChatModelConfig{
		ID:             configID,
		Model:          "gpt-5.2",
		Enabled:        true,
		Options:        options,
		DisplayName:    "gpt-5.2",
		AIProviderID:   uuid.NullUUID{UUID: providerID, Valid: true},
		OrganizationID: organizationID,
	}
	getCfg := func(context.Context, uuid.UUID) (database.ChatModelConfig, error) {
		return modelCfg, nil
	}
	store := &advisorOverrideStubStore{
		getEnabledChatModelConfigByID: getCfg,
		getChatModelConfigByID:        getCfg,
		getAIProviderSummaryByID: func(context.Context, uuid.UUID) (database.AIProviderSummary, error) {
			return database.AIProviderSummary{
				ID:      providerID,
				Type:    database.AIProviderTypeOpenai,
				Name:    "primary-openai",
				Enabled: true,
				HasKey:  true,
			}, nil
		},
	}
	return configID, database.Chat{ID: uuid.New(), LastModelConfigID: configID, OrganizationID: organizationID}, store
}

func advisorTestTransportFactory() *aibridgeTestFactory {
	return &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
}

func TestResolveAdvisorModelOverride(t *testing.T) {
	t.Parallel()

	t.Run("ValidOverride", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		rawOptions, err := json.Marshal(codersdk.ChatModelCallConfig{
			Temperature: ptr.Ref(0.42),
			ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{
				Default: ptr.Ref(codersdk.ChatModelReasoningEffortLow),
				Max:     ptr.Ref(codersdk.ChatModelReasoningEffortXHigh),
			},
		})
		require.NoError(t, err)
		configID, chat, store := newAdvisorModelStub(rawOptions)
		store.advisorModelConfigID = configID
		store.advisorReasoningEffort = ptr.Ref(codersdk.ChatModelReasoningEffortHigh)
		p := newAdvisorTestServer(ctx, t, store, withInternalTestServerTransportFactory(advisorTestTransportFactory()))

		resolved, ok, err := p.resolveAdvisorModelOverride(
			ctx,
			chat,
			advisorTestMaxOutputTokens,
			modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			slog.Make(),
		)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "openai", resolved.model.Provider())
		require.Equal(t, "gpt-5.2", resolved.model.ModelID())
		require.InDelta(t, 0.42, *resolved.callConfig.Temperature, 1e-9)
		require.Equal(t, ptr.Ref(advisorTestMaxOutputTokens), resolved.callConfig.MaxOutputTokens)
		requireOpenAIReasoningEffort(t, resolved.providerOptions, codersdk.ChatModelReasoningEffortHigh)
	})

	for _, tc := range []struct {
		name           string
		options        json.RawMessage
		delegateAPIKey bool
		wantErr        string
	}{
		{
			name:    "InvalidOptionsUsesChatModel",
			options: []byte("not valid json"),
		},
		{
			name:           "PromotesAIBridgeErrors",
			delegateAPIKey: true,
			wantErr:        "AI Gateway transport factory",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			configID, chat, store := newAdvisorModelStub(tc.options)
			store.advisorModelConfigID = configID
			p := newAdvisorTestServer(ctx, t, store)

			var buildOpts modelBuildOptions
			if tc.delegateAPIKey {
				ctx = aibridge.WithDelegatedAPIKeyID(ctx, uuid.NewString())
				buildOpts.ActiveAPIKeyID = uuid.NewString()
			}
			resolved, ok, err := p.resolveAdvisorModelOverride(ctx, chat, advisorTestMaxOutputTokens, buildOpts, slog.Make())
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.False(t, ok)
			require.False(t, resolved.model.Valid())
		})
	}
}

// TestStripAdvisorGuidanceBlock exercises the filter that keeps the advisor
// from receiving the parent-facing advisor-guidance instruction in its nested
// context. The block references a tool the advisor cannot use, so forwarding
// it wastes context tokens and risks steering the advisor's reply.
func TestStripAdvisorGuidanceBlock(t *testing.T) {
	t.Parallel()

	textMsg := func(role fantasy.MessageRole, text string) fantasy.Message {
		return fantasy.Message{
			Role:    role,
			Content: []fantasy.MessagePart{fantasy.TextPart{Text: text}},
		}
	}

	for _, tc := range []struct {
		name        string
		msgs        []fantasy.Message
		wantLen     int
		forbidBlock bool
	}{
		{
			name: "RemovesGuidanceSystemMessage",
			msgs: []fantasy.Message{
				textMsg(fantasy.MessageRoleSystem, "You are a helpful assistant."),
				textMsg(fantasy.MessageRoleSystem, chatadvisor.ParentGuidanceBlock),
				textMsg(fantasy.MessageRoleUser, "Help me plan."),
			},
			wantLen:     2,
			forbidBlock: true,
		},
		{
			name: "LeavesOtherSystemMessagesIntact",
			msgs: []fantasy.Message{
				textMsg(fantasy.MessageRoleSystem, "instruction file"),
				textMsg(fantasy.MessageRoleUser, "hi"),
			},
			wantLen: 2,
		},
		{
			// A user message echoing the guidance block must not be stripped:
			// the filter only targets the system-role injection.
			name: "IgnoresNonSystemRoleWithMatchingText",
			msgs: []fantasy.Message{
				textMsg(fantasy.MessageRoleUser, chatadvisor.ParentGuidanceBlock),
			},
			wantLen: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			filtered := stripAdvisorGuidanceBlock(tc.msgs)
			require.Len(t, filtered, tc.wantLen)
			if tc.forbidBlock {
				for _, msg := range filtered {
					for _, part := range msg.Content {
						if text, ok := part.(fantasy.TextPart); ok {
							require.NotEqual(t, chatadvisor.ParentGuidanceBlock, text.Text,
								"guidance block must not survive the filter")
						}
					}
				}
			}
		})
	}
}

// TestNewAdvisorRuntime covers the defensive branches in newAdvisorRuntime
// that gate whether the runtime is created and with what bounds, plus the
// chat-model path that resolves the advisor call when no override is
// configured. Without this coverage a regression in any branch ships
// silently.
func TestNewAdvisorRuntime(t *testing.T) {
	t.Parallel()

	logger := slog.Make()

	newChatModelRuntime := func(
		t *testing.T,
		advisorCfg advisorRuntimeConfig,
		options json.RawMessage,
		opts ...internalTestServerOpt,
	) *chatadvisor.Runtime {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitShort)
		_, chat, store := newAdvisorModelStub(options)
		opts = append([]internalTestServerOpt{
			withInternalTestServerTransportFactory(advisorTestTransportFactory()),
		}, opts...)
		p := newAdvisorTestServer(ctx, t, store, opts...)

		rt, err := p.newAdvisorRuntime(
			ctx,
			chat,
			advisorCfg,
			0,
			modelBuildOptions{ActiveAPIKeyID: uuid.NewString()},
			logger,
		)
		require.NoError(t, err)
		return rt
	}

	// rejectRequests stores each provider request body in body and rejects
	// the request, so an advisor call ends after one request.
	rejectRequests := func(body *atomic.Pointer[[]byte]) internalTestServerOpt {
		return withInternalTestServerTransportFactory(&aibridgeTestFactory{
			rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				raw, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				body.Store(&raw)
				return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody}, nil
			}),
		})
	}

	type advisorRequest struct {
		MaxOutputTokens int64  `json:"max_output_tokens"`
		User            string `json:"user"`
		Reasoning       struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}

	sendAdvisorRequest := func(t *testing.T, rt *chatadvisor.Runtime, body *atomic.Pointer[[]byte]) advisorRequest {
		t.Helper()
		_, err := rt.RunAdvisor(testutil.Context(t, testutil.WaitMedium), "advice?", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, body.Load(), "the advisor call must reach the provider")
		var req advisorRequest
		require.NoError(t, json.Unmarshal(*body.Load(), &req))
		return req
	}

	t.Run("ZeroMaxUsesFollowsStepLimit", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name   string
			limits Limits
			want   int
		}{
			{name: "Default", want: codersdk.DefaultChatMaxStepsPerTurn},
			{name: "Configured", limits: Limits{MaxStepsPerTurn: 7}, want: 7},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				rt := newChatModelRuntime(t, advisorRuntimeConfig{
					MaxUsesPerRun:   0,
					MaxOutputTokens: advisorTestMaxOutputTokens,
				}, nil, withInternalTestServerLimits(tt.limits))
				require.NotNil(t, rt, "zero max uses must default rather than bail out")
				require.Equal(t, tt.want, rt.RemainingUses())
			})
		}
	})

	t.Run("NestedCallsFollowConfiguredRetries", func(t *testing.T) {
		t.Parallel()
		var requests atomic.Int32
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
			requests.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`)),
			}, nil
		})}
		rt := newChatModelRuntime(t, advisorRuntimeConfig{
			MaxUsesPerRun:   1,
			MaxOutputTokens: advisorTestMaxOutputTokens,
		}, nil,
			withInternalTestServerTransportFactory(factory),
			withInternalTestServerLimits(Limits{MaxGenerationRetries: 1}),
		)
		require.NotNil(t, rt)

		ctx := testutil.Context(t, testutil.WaitMedium)
		result, err := rt.RunAdvisor(ctx, "flaky?", nil, nil)
		require.NoError(t, err)
		require.Equal(t, chatadvisor.ResultTypeError, result.Type)
		require.EqualValues(t, 2, requests.Load(), "one configured retry allows exactly two provider requests")
	})

	for _, tc := range []struct {
		name  string
		cfg   advisorRuntimeConfig
		chat  database.Chat
		store *advisorOverrideStubStore
		msg   string
	}{
		{
			// Error if any resolution is attempted; the bounds check must
			// disable the advisor before model resolution starts.
			name:  "NegativeMaxUsesReturnsNil",
			cfg:   advisorRuntimeConfig{MaxUsesPerRun: -1, MaxOutputTokens: advisorTestMaxOutputTokens},
			store: &advisorOverrideStubStore{},
			msg:   "negative max uses must disable the advisor",
		},
		{
			name: "ChatModelResolutionFailureSkipsAdvisor",
			cfg:  advisorRuntimeConfig{MaxUsesPerRun: 3, MaxOutputTokens: advisorTestMaxOutputTokens},
			chat: database.Chat{LastModelConfigID: uuid.New()},
			store: &advisorOverrideStubStore{
				getEnabledChatModelConfigByID: func(context.Context, uuid.UUID) (database.ChatModelConfig, error) {
					return database.ChatModelConfig{}, xerrors.New("lookup failed")
				},
			},
			msg: "a failed chat-model resolution must skip the advisor, not fail the turn",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			p := newAdvisorTestServer(ctx, t, tc.store)
			rt, err := p.newAdvisorRuntime(ctx, tc.chat, tc.cfg, 0, modelBuildOptions{}, logger)
			require.NoError(t, err, tc.msg)
			require.Nil(t, rt, tc.msg)
		})
	}

	t.Run("ZeroMaxOutputTokensDefaults", func(t *testing.T) {
		t.Parallel()
		var body atomic.Pointer[[]byte]
		rt := newChatModelRuntime(t, advisorRuntimeConfig{
			MaxUsesPerRun:   3,
			MaxOutputTokens: 0,
		}, nil, rejectRequests(&body))
		require.NotNil(t, rt,
			"zero max output tokens must default to defaultAdvisorMaxOutputTokens, not disable the advisor")
		require.Equal(t, 3, rt.RemainingUses())
		require.EqualValues(t, defaultAdvisorMaxOutputTokens, sendAdvisorRequest(t, rt, &body).MaxOutputTokens,
			"zero max output tokens must be replaced with defaultAdvisorMaxOutputTokens")
	})

	t.Run("AppliesChatModelEffortToProviderOptions", func(t *testing.T) {
		t.Parallel()
		options, err := json.Marshal(codersdk.ChatModelCallConfig{
			ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{
				Default: new(codersdk.ChatModelReasoningEffortHigh),
				Max:     new(codersdk.ChatModelReasoningEffortXHigh),
			},
			ProviderOptions: &codersdk.ChatModelProviderOptions{
				OpenAI: &codersdk.ChatModelOpenAIProviderOptions{
					User: new("advisor-user"),
				},
			},
		})
		require.NoError(t, err)

		var body atomic.Pointer[[]byte]
		rt := newChatModelRuntime(t, advisorRuntimeConfig{
			MaxUsesPerRun:   3,
			MaxOutputTokens: advisorTestMaxOutputTokens,
		}, options, rejectRequests(&body))
		require.NotNil(t, rt)
		req := sendAdvisorRequest(t, rt, &body)
		require.Equal(t, "advisor-user", req.User)
		require.Equal(t, codersdk.ChatModelReasoningEffortHigh, req.Reasoning.Effort)
	})
}
