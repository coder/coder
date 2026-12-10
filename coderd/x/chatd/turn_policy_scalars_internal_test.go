package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type policyScalarCountingStore struct {
	database.Store

	batchedCalls             atomic.Int32
	debugAllowUsersCalls     atomic.Int32
	userDebugEnabledCalls    atomic.Int32
	compactionThresholdCalls atomic.Int32
	advisorOverrideCalls     atomic.Int32
	compactionOverrideCalls  atomic.Int32
}

func (s *policyScalarCountingStore) GetChatTurnPolicyScalars(ctx context.Context, arg database.GetChatTurnPolicyScalarsParams) (database.GetChatTurnPolicyScalarsRow, error) {
	s.batchedCalls.Add(1)
	return s.Store.GetChatTurnPolicyScalars(ctx, arg)
}

func (s *policyScalarCountingStore) GetChatDebugLoggingAllowUsers(ctx context.Context) (bool, error) {
	s.debugAllowUsersCalls.Add(1)
	return s.Store.GetChatDebugLoggingAllowUsers(ctx)
}

func (s *policyScalarCountingStore) GetUserChatDebugLoggingEnabled(ctx context.Context, userID uuid.UUID) (bool, error) {
	s.userDebugEnabledCalls.Add(1)
	return s.Store.GetUserChatDebugLoggingEnabled(ctx, userID)
}

func (s *policyScalarCountingStore) GetUserChatCompactionThreshold(ctx context.Context, arg database.GetUserChatCompactionThresholdParams) (string, error) {
	s.compactionThresholdCalls.Add(1)
	return s.Store.GetUserChatCompactionThreshold(ctx, arg)
}

func (s *policyScalarCountingStore) GetChatOrganizationModelOverride(ctx context.Context, arg database.GetChatOrganizationModelOverrideParams) (database.ChatOrganizationModelOverride, error) {
	switch arg.Context {
	case advisorOverrideContext:
		s.advisorOverrideCalls.Add(1)
	case compactionOverrideContext:
		s.compactionOverrideCalls.Add(1)
	}
	return s.Store.GetChatOrganizationModelOverride(ctx, arg)
}

func TestGetChatTurnPolicyScalarsMatchesIndividualQueries(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeOpenai}, "test-key")

	chatModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-4o-mini",
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})
	advisorModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-5.2",
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})
	compactionModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-4o",
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})

	thresholdKey := codersdk.CompactionThresholdKey(chatModel.ID)
	assertParity := func(t *testing.T) database.GetChatTurnPolicyScalarsRow {
		t.Helper()
		batched, err := db.GetChatTurnPolicyScalars(ctx, database.GetChatTurnPolicyScalarsParams{
			UserID:                 user.ID,
			CompactionThresholdKey: thresholdKey,
			OrganizationID:         org.ID,
		})
		require.NoError(t, err)

		allowUsers, err := db.GetChatDebugLoggingAllowUsers(ctx)
		require.NoError(t, err)
		require.Equal(t, allowUsers, batched.DebugLoggingAllowUsers)

		userDebug, err := db.GetUserChatDebugLoggingEnabled(ctx, user.ID)
		require.NoError(t, err)
		require.Equal(t, userDebug, batched.UserDebugLoggingEnabled)

		thresholdRaw, err := db.GetUserChatCompactionThreshold(ctx, database.GetUserChatCompactionThresholdParams{
			UserID: user.ID,
			Key:    thresholdKey,
		})
		if err != nil {
			require.ErrorIs(t, err, sql.ErrNoRows)
			require.Empty(t, batched.UserCompactionThreshold)
		} else {
			require.Equal(t, thresholdRaw, batched.UserCompactionThreshold)
		}

		advisorOverride, err := db.GetChatOrganizationModelOverride(ctx, database.GetChatOrganizationModelOverrideParams{
			OrganizationID: org.ID,
			Context:        advisorOverrideContext,
		})
		if err != nil {
			require.ErrorIs(t, err, sql.ErrNoRows)
			require.False(t, batched.AdvisorOverrideModelConfigID.Valid)
			require.False(t, batched.AdvisorOverrideReasoningEffort.Valid)
		} else {
			require.True(t, batched.AdvisorOverrideModelConfigID.Valid)
			require.Equal(t, advisorOverride.ModelConfigID, batched.AdvisorOverrideModelConfigID.UUID)
			require.Equal(t, advisorOverride.ReasoningEffort, batched.AdvisorOverrideReasoningEffort)
		}

		compactionOverride, err := db.GetChatOrganizationModelOverride(ctx, database.GetChatOrganizationModelOverrideParams{
			OrganizationID: org.ID,
			Context:        compactionOverrideContext,
		})
		if err != nil {
			require.ErrorIs(t, err, sql.ErrNoRows)
			require.False(t, batched.CompactionOverrideModelConfigID.Valid)
			require.False(t, batched.CompactionOverrideReasoningEffort.Valid)
		} else {
			require.True(t, batched.CompactionOverrideModelConfigID.Valid)
			require.Equal(t, compactionOverride.ModelConfigID, batched.CompactionOverrideModelConfigID.UUID)
			require.Equal(t, compactionOverride.ReasoningEffort, batched.CompactionOverrideReasoningEffort)
		}

		return batched
	}

	// Seed a second user and organization with populated policy rows so the
	// unset-state check below proves user_id and organization_id predicates
	// isolate rows across users and organizations.
	otherUser := dbgen.User(t, db, database.User{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: otherUser.ID, OrganizationID: otherOrg.ID})
	otherModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-5.2",
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: otherOrg.ID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})
	require.NoError(t, db.UpsertUserChatDebugLoggingEnabled(ctx, database.UpsertUserChatDebugLoggingEnabledParams{
		UserID:              otherUser.ID,
		DebugLoggingEnabled: true,
	}))
	_, err := db.UpdateUserChatCompactionThreshold(ctx, database.UpdateUserChatCompactionThresholdParams{
		UserID:           otherUser.ID,
		Key:              thresholdKey,
		ThresholdPercent: 55,
	})
	require.NoError(t, err)
	_, err = db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID:  otherOrg.ID,
		Context:         advisorOverrideContext,
		ModelConfigID:   otherModel.ID,
		ReasoningEffort: sql.NullString{String: "max", Valid: true},
	})
	require.NoError(t, err)
	_, err = db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID:  otherOrg.ID,
		Context:         compactionOverrideContext,
		ModelConfigID:   otherModel.ID,
		ReasoningEffort: sql.NullString{String: "medium", Valid: true},
	})
	require.NoError(t, err)

	// Default / unset state for user + org (must not see otherUser/otherOrg).
	gotUnset := assertParity(t)
	require.False(t, gotUnset.DebugLoggingAllowUsers)
	require.False(t, gotUnset.UserDebugLoggingEnabled)
	require.Empty(t, gotUnset.UserCompactionThreshold)
	require.False(t, gotUnset.AdvisorOverrideModelConfigID.Valid)
	require.False(t, gotUnset.CompactionOverrideModelConfigID.Valid)

	// Populated state with all five scalar policy domains configured.
	require.NoError(t, db.UpsertChatDebugLoggingAllowUsers(ctx, true))
	require.NoError(t, db.UpsertUserChatDebugLoggingEnabled(ctx, database.UpsertUserChatDebugLoggingEnabledParams{
		UserID:              user.ID,
		DebugLoggingEnabled: true,
	}))
	_, err = db.UpdateUserChatCompactionThreshold(ctx, database.UpdateUserChatCompactionThresholdParams{
		UserID:           user.ID,
		Key:              thresholdKey,
		ThresholdPercent: 62,
	})
	require.NoError(t, err)
	_, err = db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID:  org.ID,
		Context:         advisorOverrideContext,
		ModelConfigID:   advisorModel.ID,
		ReasoningEffort: sql.NullString{String: "high", Valid: true},
	})
	require.NoError(t, err)
	_, err = db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID:  org.ID,
		Context:         compactionOverrideContext,
		ModelConfigID:   compactionModel.ID,
		ReasoningEffort: sql.NullString{String: "low", Valid: true},
	})
	require.NoError(t, err)

	gotSet := assertParity(t)
	require.True(t, gotSet.DebugLoggingAllowUsers)
	require.True(t, gotSet.UserDebugLoggingEnabled)
	require.Equal(t, "62", gotSet.UserCompactionThreshold)
	require.Equal(t, uuid.NullUUID{UUID: advisorModel.ID, Valid: true}, gotSet.AdvisorOverrideModelConfigID)
	require.Equal(t, sql.NullString{String: "high", Valid: true}, gotSet.AdvisorOverrideReasoningEffort)
	require.Equal(t, uuid.NullUUID{UUID: compactionModel.ID, Valid: true}, gotSet.CompactionOverrideModelConfigID)
	require.Equal(t, sql.NullString{String: "low", Valid: true}, gotSet.CompactionOverrideReasoningEffort)
}

func TestBuildTurnEnvironmentBatchesPolicyScalars(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeOpenai}, "test-key")

	chatModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "gpt-4o-mini",
		AIProviderID:         uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID:       org.ID,
		ContextLimit:         100_000,
		CompressionThreshold: 80,
		IsDefault:            true,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})
	advisorModelOptions, err := json.Marshal(codersdk.ChatModelCallConfig{
		ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{
			Default: new(codersdk.ChatModelReasoningEffortLow),
			Max:     new(codersdk.ChatModelReasoningEffortHigh),
		},
	})
	require.NoError(t, err)
	advisorModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-5.2",
		Options:        advisorModelOptions,
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
		ContextLimit:   200_000,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})
	compactionModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-4o",
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
		ContextLimit:   50_000,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})

	require.NoError(t, db.UpsertChatDebugLoggingAllowUsers(ctx, true))
	require.NoError(t, db.UpsertUserChatDebugLoggingEnabled(ctx, database.UpsertUserChatDebugLoggingEnabledParams{
		UserID:              user.ID,
		DebugLoggingEnabled: true,
	}))
	_, err = db.UpdateUserChatCompactionThreshold(ctx, database.UpdateUserChatCompactionThresholdParams{
		UserID:           user.ID,
		Key:              codersdk.CompactionThresholdKey(chatModel.ID),
		ThresholdPercent: 55,
	})
	require.NoError(t, err)
	_, err = db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID:  org.ID,
		Context:         advisorOverrideContext,
		ModelConfigID:   advisorModel.ID,
		ReasoningEffort: sql.NullString{String: "high", Valid: true},
	})
	require.NoError(t, err)
	_, err = db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID:  org.ID,
		Context:         compactionOverrideContext,
		ModelConfigID:   compactionModel.ID,
		ReasoningEffort: sql.NullString{String: "low", Valid: true},
	})
	require.NoError(t, err)

	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: chatModel.ID,
		Title:             "batched policy scalars",
		ClientType:        database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{
			{
				Role:           database.ChatMessageRoleUser,
				Content:        mustMarshalText(t, "hello"),
				Visibility:     database.ChatMessageVisibilityBoth,
				ModelConfigID:  uuid.NullUUID{UUID: chatModel.ID, Valid: true},
				CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
				ContentVersion: chatprompt.CurrentContentVersion,
			},
		},
	})
	require.NoError(t, err)

	countingDB := &policyScalarCountingStore{Store: db}
	debugSvc := chatdebug.NewService(countingDB, testutil.Logger(t), ps)
	var advisorRequestBody atomic.Pointer[[]byte]
	server := newInternalTestServer(t, countingDB, ps,
		withInternalTestServerTransportFactory(&aibridgeTestFactory{
			rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				raw, readErr := io.ReadAll(req.Body)
				if readErr != nil {
					return nil, readErr
				}
				advisorRequestBody.Store(&raw)
				return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody}, nil
			}),
		}),
	)
	server.debugSvc = debugSvc

	env, err := server.buildTurnEnvironment(ctx, generationPrepareInput{
		Chat:     created.Chat,
		Messages: created.InitialMessages,
	})
	require.NoError(t, err)
	t.Cleanup(env.Close)

	// Verify batched query ran once and none of the individual batched scalar queries ran.
	require.EqualValues(t, 1, countingDB.batchedCalls.Load())
	require.Zero(t, countingDB.debugAllowUsersCalls.Load())
	require.Zero(t, countingDB.userDebugEnabledCalls.Load())
	require.Zero(t, countingDB.compactionThresholdCalls.Load())
	require.Zero(t, countingDB.advisorOverrideCalls.Load())
	require.Zero(t, countingDB.compactionOverrideCalls.Load())

	// Verify all preloaded policy decisions took effect.
	require.NotNil(t, env.Debug)
	require.True(t, env.Debug.Enabled)
	require.NotNil(t, env.Compaction)
	require.NotNil(t, env.Compaction.Override)
	require.Equal(t, compactionModel.ID, env.Compaction.Override.Config.ID)
	require.Equal(t, "low", *env.Compaction.Override.ReasoningEffort)
	// Compaction override window is 80% of 50_000 = 40_000 < chat trigger 55% of 100_000 = 55_000,
	// so the chat trigger lands in OtherTrigger with the user's overridden threshold 55.
	require.Equal(t, int32(55), env.Compaction.OtherTrigger.thresholdPercent)

	// Invoke the registered advisor tool to verify it picked up advisorModel with effort "high".
	var advisorTool fantasy.AgentTool
	for _, tool := range env.Tools {
		if tool.Info().Name == chatadvisor.ToolName {
			advisorTool = tool
			break
		}
	}
	require.NotNil(t, advisorTool)
	advisorCtx := chatloop.WithMessagePartPublisher(ctx, func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {})
	_, err = advisorTool.Run(advisorCtx, fantasy.ToolCall{
		ID:    "advisor-call-1",
		Name:  chatadvisor.ToolName,
		Input: `{"question":"sanity check"}`,
	})
	require.NoError(t, err)
	require.NotNil(t, advisorRequestBody.Load())
	var advisorReq struct {
		Model     string `json:"model"`
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	require.NoError(t, json.Unmarshal(*advisorRequestBody.Load(), &advisorReq))
	require.Equal(t, advisorModel.Model, advisorReq.Model)
	require.Equal(t, "high", advisorReq.Reasoning.Effort)

	// When chat.LastModelConfigID is empty and resolveModelConfig falls back
	// to the org default model, buildTurnEnvironment must fall back to loading
	// the user's compaction threshold for the resolved default model.
	fallbackChat := created.Chat
	fallbackChat.LastModelConfigID = uuid.Nil
	fallbackDB := &policyScalarCountingStore{Store: db}
	fallbackServer := newInternalTestServer(t, fallbackDB, ps,
		withInternalTestServerTransportFactory(&aibridgeTestFactory{}),
	)
	fallbackServer.debugSvc = chatdebug.NewService(fallbackDB, testutil.Logger(t), ps)
	fallbackEnv, err := fallbackServer.buildTurnEnvironment(ctx, generationPrepareInput{
		Chat:     fallbackChat,
		Messages: created.InitialMessages,
	})
	require.NoError(t, err)
	t.Cleanup(fallbackEnv.Close)
	require.EqualValues(t, 1, fallbackDB.batchedCalls.Load())
	require.EqualValues(t, 1, fallbackDB.compactionThresholdCalls.Load())
	require.Zero(t, fallbackDB.debugAllowUsersCalls.Load())
	require.Zero(t, fallbackDB.userDebugEnabledCalls.Load())
	require.Zero(t, fallbackDB.advisorOverrideCalls.Load())
	require.Zero(t, fallbackDB.compactionOverrideCalls.Load())
	require.Equal(t, int32(55), fallbackEnv.Compaction.OtherTrigger.thresholdPercent)

	// Allow-users enabled with the owner opted out must leave debug disabled
	// (guards against dropping UserDebugLoggingEnabled from the batched flags).
	require.NoError(t, db.UpsertUserChatDebugLoggingEnabled(ctx, database.UpsertUserChatDebugLoggingEnabledParams{
		UserID:              user.ID,
		DebugLoggingEnabled: false,
	}))
	optedOutEnv, err := server.buildTurnEnvironment(ctx, generationPrepareInput{
		Chat:     created.Chat,
		Messages: created.InitialMessages,
	})
	require.NoError(t, err)
	t.Cleanup(optedOutEnv.Close)
	require.True(t, optedOutEnv.Debug == nil || !optedOutEnv.Debug.Enabled)
}
