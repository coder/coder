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

func (s *advisorOverrideStubStore) GetChatOrganizationModelOverride(_ context.Context, p database.GetChatOrganizationModelOverrideParams) (database.ChatOrganizationModelOverride, error) {
	if s.advisorModelConfigID == uuid.Nil {
		return database.ChatOrganizationModelOverride{}, sql.ErrNoRows
	}
	o := database.ChatOrganizationModelOverride{OrganizationID: p.OrganizationID, Context: p.Context, ModelConfigID: s.advisorModelConfigID}
	if s.advisorReasoningEffort != nil {
		o.ReasoningEffort = sql.NullString{String: *s.advisorReasoningEffort, Valid: true}
	}
	return o, nil
}

func (s *advisorOverrideStubStore) GetEnabledChatModelConfigByID(ctx context.Context, id uuid.UUID) (database.ChatModelConfig, error) {
	if s.getEnabledChatModelConfigByID == nil {
		return database.ChatModelConfig{}, xerrors.New("unexpected GetEnabledChatModelConfigByID")
	}
	return s.getEnabledChatModelConfigByID(ctx, id)
}

func (s *advisorOverrideStubStore) GetChatModelConfigByID(ctx context.Context, id uuid.UUID) (database.ChatModelConfig, error) {
	if s.getChatModelConfigByID == nil {
		return database.ChatModelConfig{}, xerrors.New("unexpected GetChatModelConfigByID")
	}
	return s.getChatModelConfigByID(ctx, id)
}

func (s *advisorOverrideStubStore) GetAIProviderSummaryByID(ctx context.Context, id uuid.UUID) (database.AIProviderSummary, error) {
	if s.getAIProviderSummaryByID == nil {
		return database.AIProviderSummary{}, xerrors.New("unexpected GetAIProviderSummaryByID")
	}
	return s.getAIProviderSummaryByID(ctx, id)
}

func newAdvisorTestServer(ctx context.Context, t *testing.T, store database.Store, opts ...internalTestServerOpt) *Server {
	t.Helper()
	var cfg internalTestServerConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	return &Server{
		db: store, logger: slog.Make(), configCache: newChatConfigCache(ctx, store, quartz.NewMock(t)),
		aibridgeTransportFactory: cfg.transportFactory, chatLimits: cfg.limits.withDefaults(),
	}
}

func advisorChatModelFixture(options json.RawMessage) (database.Chat, *advisorOverrideStubStore) {
	cfgID, provID, orgID := uuid.New(), uuid.New(), uuid.New()
	model := database.ChatModelConfig{
		ID: cfgID, Model: "gpt-5.2", Enabled: true, Options: options, DisplayName: "gpt-5.2",
		AIProviderID: uuid.NullUUID{UUID: provID, Valid: true}, OrganizationID: orgID,
	}
	store := &advisorOverrideStubStore{
		getEnabledChatModelConfigByID: func(context.Context, uuid.UUID) (database.ChatModelConfig, error) { return model, nil },
		getChatModelConfigByID:        func(context.Context, uuid.UUID) (database.ChatModelConfig, error) { return model, nil },
		getAIProviderSummaryByID: func(context.Context, uuid.UUID) (database.AIProviderSummary, error) {
			p := aibridgeTestProvider(provID, "primary-openai", database.AIProviderTypeOpenai)
			p.HasKey = true
			return p, nil
		},
	}
	return database.Chat{ID: uuid.New(), LastModelConfigID: cfgID, OrganizationID: orgID}, store
}

func advisorTestTransportFactory() *aibridgeTestFactory {
	return &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
}

func TestResolveAdvisorModelOverride(t *testing.T) {
	t.Parallel()
	const maxOut = int64(16384)

	t.Run("ValidOverride", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		rawOpts, err := json.Marshal(codersdk.ChatModelCallConfig{
			Temperature:     ptr.Ref(0.42),
			ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: ptr.Ref(codersdk.ChatModelReasoningEffortLow), Max: ptr.Ref(codersdk.ChatModelReasoningEffortXHigh)},
		})
		require.NoError(t, err)
		chat, store := advisorChatModelFixture(rawOpts)
		store.advisorModelConfigID, store.advisorReasoningEffort = chat.LastModelConfigID, ptr.Ref(codersdk.ChatModelReasoningEffortHigh)
		p := newAdvisorTestServer(ctx, t, store, withInternalTestServerTransportFactory(advisorTestTransportFactory()))

		resolved, ok, err := p.resolveAdvisorModelOverride(ctx, chat, maxOut, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()}, slog.Make())
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "openai", resolved.model.Provider())
		require.Equal(t, "gpt-5.2", resolved.model.ModelID())
		require.InDelta(t, 0.42, *resolved.callConfig.Temperature, 1e-9)
		require.Equal(t, ptr.Ref(maxOut), resolved.callConfig.MaxOutputTokens)
		requireOpenAIReasoningEffort(t, resolved.providerOptions, codersdk.ChatModelReasoningEffortHigh)
	})

	t.Run("InvalidOptionsFallsBackAndPromotesAIBridgeErr", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		chat, store := advisorChatModelFixture([]byte("not valid json"))
		store.advisorModelConfigID = chat.LastModelConfigID
		p := newAdvisorTestServer(ctx, t, store)
		resolved, ok, err := p.resolveAdvisorModelOverride(ctx, chat, maxOut, modelBuildOptions{}, slog.Make())
		require.NoError(t, err)
		require.False(t, ok)
		require.False(t, resolved.model.Valid())

		chat2, store2 := advisorChatModelFixture(nil)
		store2.advisorModelConfigID = chat2.LastModelConfigID
		p2 := newAdvisorTestServer(ctx, t, store2)
		ctx2 := aibridge.WithDelegatedAPIKeyID(ctx, uuid.NewString())
		resolved2, ok2, err2 := p2.resolveAdvisorModelOverride(ctx2, chat2, maxOut, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()}, slog.Make())
		require.ErrorContains(t, err2, "AI Gateway transport factory")
		require.False(t, ok2)
		require.False(t, resolved2.model.Valid())
	})
}

func TestStripAdvisorGuidanceBlock(t *testing.T) {
	t.Parallel()
	sys := func(s string) fantasy.Message {
		return fantasy.Message{Role: fantasy.MessageRoleSystem, Content: []fantasy.MessagePart{fantasy.TextPart{Text: s}}}
	}
	usr := func(s string) fantasy.Message {
		return fantasy.Message{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: s}}}
	}

	got := stripAdvisorGuidanceBlock([]fantasy.Message{sys("helpful"), sys(chatadvisor.ParentGuidanceBlock), usr("plan")})
	require.Len(t, got, 2)
	for _, m := range got {
		require.NotEqual(t, chatadvisor.ParentGuidanceBlock, m.Content[0].(fantasy.TextPart).Text)
	}
	require.Len(t, stripAdvisorGuidanceBlock([]fantasy.Message{sys("instr"), usr("hi")}), 2)
	require.Len(t, stripAdvisorGuidanceBlock([]fantasy.Message{usr(chatadvisor.ParentGuidanceBlock)}), 1)
}

func TestNewAdvisorRuntime(t *testing.T) {
	t.Parallel()
	logger := slog.Make()

	newRT := func(t *testing.T, cfg advisorRuntimeConfig, options json.RawMessage, opts ...internalTestServerOpt) *chatadvisor.Runtime {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitShort)
		chat, store := advisorChatModelFixture(options)
		opts = append([]internalTestServerOpt{withInternalTestServerTransportFactory(advisorTestTransportFactory())}, opts...)
		rt, err := newAdvisorTestServer(ctx, t, store, opts...).newAdvisorRuntime(ctx, chat, cfg, 0, modelBuildOptions{ActiveAPIKeyID: uuid.NewString()}, logger)
		require.NoError(t, err)
		return rt
	}
	rejectAndCapture := func(body *atomic.Pointer[[]byte]) internalTestServerOpt {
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
	type advisorReq struct {
		MaxOutputTokens int64  `json:"max_output_tokens"`
		User            string `json:"user"`
		Reasoning       struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	sendReq := func(t *testing.T, rt *chatadvisor.Runtime, body *atomic.Pointer[[]byte]) advisorReq {
		t.Helper()
		_, err := rt.RunAdvisor(testutil.Context(t, testutil.WaitMedium), "advice?", nil, nil)
		require.NoError(t, err)
		require.NotNil(t, body.Load())
		var req advisorReq
		require.NoError(t, json.Unmarshal(*body.Load(), &req))
		return req
	}

	t.Run("BoundsAndDefaults", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, codersdk.DefaultChatMaxStepsPerTurn, newRT(t, advisorRuntimeConfig{MaxOutputTokens: 16384}, nil).RemainingUses())
		require.Equal(t, 7, newRT(t, advisorRuntimeConfig{MaxOutputTokens: 16384}, nil, withInternalTestServerLimits(Limits{MaxStepsPerTurn: 7})).RemainingUses())

		// Negative max uses returns nil without querying store.
		ctx := testutil.Context(t, testutil.WaitShort)
		rt, err := newAdvisorTestServer(ctx, t, &advisorOverrideStubStore{}).newAdvisorRuntime(ctx, database.Chat{}, advisorRuntimeConfig{MaxUsesPerRun: -1, MaxOutputTokens: 16384}, 0, modelBuildOptions{}, logger)
		require.NoError(t, err)
		require.Nil(t, rt)

		// Failed chat-model lookup skips advisor instead of failing turn.
		rt, err = newAdvisorTestServer(ctx, t, &advisorOverrideStubStore{
			getEnabledChatModelConfigByID: func(context.Context, uuid.UUID) (database.ChatModelConfig, error) {
				return database.ChatModelConfig{}, xerrors.New("fail")
			},
		}).newAdvisorRuntime(ctx, database.Chat{LastModelConfigID: uuid.New()}, advisorRuntimeConfig{MaxUsesPerRun: 3, MaxOutputTokens: 16384}, 0, modelBuildOptions{}, logger)
		require.NoError(t, err)
		require.Nil(t, rt)

		// Zero max output tokens defaults; chat model effort & provider options propagate.
		var body atomic.Pointer[[]byte]
		rtZero := newRT(t, advisorRuntimeConfig{MaxUsesPerRun: 3, MaxOutputTokens: 0}, nil, rejectAndCapture(&body))
		require.Equal(t, 3, rtZero.RemainingUses())
		require.EqualValues(t, defaultAdvisorMaxOutputTokens, sendReq(t, rtZero, &body).MaxOutputTokens)

		opts, err := json.Marshal(codersdk.ChatModelCallConfig{
			ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new(codersdk.ChatModelReasoningEffortHigh), Max: new(codersdk.ChatModelReasoningEffortXHigh)},
			ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{User: new("advisor-user")}},
		})
		require.NoError(t, err)
		var body2 atomic.Pointer[[]byte]
		req := sendReq(t, newRT(t, advisorRuntimeConfig{MaxUsesPerRun: 3, MaxOutputTokens: 16384}, opts, rejectAndCapture(&body2)), &body2)
		require.Equal(t, "advisor-user", req.User)
		require.Equal(t, codersdk.ChatModelReasoningEffortHigh, req.Reasoning.Effort)
	})

	t.Run("NestedCallsFollowConfiguredRetries", func(t *testing.T) {
		t.Parallel()
		var requests atomic.Int32
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
			requests.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`)),
			}, nil
		})}
		rt := newRT(t, advisorRuntimeConfig{MaxUsesPerRun: 1, MaxOutputTokens: 16384}, nil, withInternalTestServerTransportFactory(factory), withInternalTestServerLimits(Limits{MaxGenerationRetries: 1}))
		res, err := rt.RunAdvisor(testutil.Context(t, testutil.WaitMedium), "flaky?", nil, nil)
		require.NoError(t, err)
		require.Equal(t, chatadvisor.ResultTypeError, res.Type)
		require.EqualValues(t, 2, requests.Load())
	})
}
