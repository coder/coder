package chatd

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestTurnSetupReusableFor(t *testing.T) {
	t.Parallel()

	mockClock := quartz.NewMock(t)
	now := mockClock.Now()
	baseChat := database.Chat{
		ID:                   uuid.New(),
		OwnerID:              uuid.New(),
		OrganizationID:       uuid.New(),
		ParentChatID:         uuid.NullUUID{UUID: uuid.New(), Valid: true},
		LastModelConfigID:    uuid.New(),
		LastReasoningEffort:  database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortMedium, Valid: true},
		Mode:                 database.NullChatMode{ChatMode: database.ChatModeComputerUse, Valid: true},
		PlanMode:             database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true},
		ProjectID:            uuid.NullUUID{UUID: uuid.New(), Valid: true},
		AutomationID:         uuid.NullUUID{UUID: uuid.New(), Valid: true},
		WorkspaceID:          uuid.NullUUID{UUID: uuid.New(), Valid: true},
		BuildID:              uuid.NullUUID{UUID: uuid.New(), Valid: true},
		AgentID:              uuid.NullUUID{UUID: uuid.New(), Valid: true},
		MCPServerIDs:         []uuid.UUID{uuid.New()},
		DynamicTools:         pqtype.NullRawMessage{RawMessage: []byte(`[{"name":"dyn"}]`), Valid: true},
		ContextAggregateHash: []byte("hash-1"),
	}
	newSetup := func() *turnSetup {
		return &turnSetup{
			server:             &Server{clock: mockClock},
			configBaseline:     cloneChatSetupConfigBaseline(baseChat),
			stale:              &atomic.Bool{},
			oauthTokenExpiries: []time.Time{now.Add(time.Hour)},
		}
	}

	require.True(t, newSetup().reusableFor(baseChat))

	// Stale bit invalidates.
	staleSetup := newSetup()
	staleSetup.stale.Store(true)
	require.False(t, staleSetup.reusableFor(baseChat))

	// Expiring OAuth2 token invalidates against server.clock + oauthTokenExpiryMargin.
	expiringSetup := newSetup()
	expiringSetup.oauthTokenExpiries = []time.Time{now.Add(oauthTokenExpiryMargin)}
	require.False(t, expiringSetup.reusableFor(baseChat))
	justFreshSetup := newSetup()
	justFreshSetup.oauthTokenExpiries = []time.Time{now.Add(oauthTokenExpiryMargin + time.Second)}
	require.True(t, justFreshSetup.reusableFor(baseChat))

	// Baseline clones slices so mutating the source backing arrays does not mutate the baseline.
	source := baseChat
	source.MCPServerIDs = []uuid.UUID{baseChat.MCPServerIDs[0]}
	source.ContextAggregateHash = []byte("hash-1")
	cloned := &turnSetup{configBaseline: cloneChatSetupConfigBaseline(source), stale: &atomic.Bool{}}
	source.MCPServerIDs[0] = uuid.New()
	source.ContextAggregateHash[0] = 'X'
	require.True(t, cloned.reusableFor(baseChat), "mutating source backing slices must not mutate baseline")
	require.False(t, cloned.reusableFor(source))

	// Nil vs non-nil empty ContextAggregateHash must be distinct (unpinned vs empty snapshot).
	nilHashChat := baseChat
	nilHashChat.ContextAggregateHash = nil
	emptyHashChat := baseChat
	emptyHashChat.ContextAggregateHash = []byte{}
	nilHashSetup := &turnSetup{configBaseline: cloneChatSetupConfigBaseline(nilHashChat), stale: &atomic.Bool{}}
	require.False(t, nilHashSetup.reusableFor(emptyHashChat), "nil and non-nil empty ContextAggregateHash must not match")

	// Classify every database.Chat column explicitly so adding a new column to
	// chats forces a decision about whether it invalidates turnSetup reuse.
	setupConfigMutators := map[string]func(*database.Chat){
		"OwnerID":           func(c *database.Chat) { c.OwnerID = uuid.New() },
		"OrganizationID":    func(c *database.Chat) { c.OrganizationID = uuid.New() },
		"ParentChatID":      func(c *database.Chat) { c.ParentChatID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"LastModelConfigID": func(c *database.Chat) { c.LastModelConfigID = uuid.New() },
		"LastReasoningEffort": func(c *database.Chat) {
			c.LastReasoningEffort = database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortHigh, Valid: true}
		},
		"Mode": func(c *database.Chat) {
			c.Mode = database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}
		},
		"PlanMode":             func(c *database.Chat) { c.PlanMode = database.NullChatPlanMode{} },
		"ProjectID":            func(c *database.Chat) { c.ProjectID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"AutomationID":         func(c *database.Chat) { c.AutomationID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"WorkspaceID":          func(c *database.Chat) { c.WorkspaceID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"BuildID":              func(c *database.Chat) { c.BuildID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"AgentID":              func(c *database.Chat) { c.AgentID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"MCPServerIDs":         func(c *database.Chat) { c.MCPServerIDs = []uuid.UUID{uuid.New()} },
		"DynamicTools":         func(c *database.Chat) { c.DynamicTools = pqtype.NullRawMessage{} },
		"ContextAggregateHash": func(c *database.Chat) { c.ContextAggregateHash = nil },
	}
	nonSetupMutators := map[string]func(*database.Chat){
		"ID":                       func(c *database.Chat) { c.ID = uuid.New() },
		"Title":                    func(c *database.Chat) { c.Title = "renamed" },
		"Status":                   func(c *database.Chat) { c.Status = database.ChatStatusRunning },
		"WorkerID":                 func(c *database.Chat) { c.WorkerID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"StartedAt":                func(c *database.Chat) { c.StartedAt = sql.NullTime{Time: now, Valid: true} },
		"HeartbeatAt":              func(c *database.Chat) { c.HeartbeatAt = sql.NullTime{Time: now, Valid: true} },
		"CreatedAt":                func(c *database.Chat) { c.CreatedAt = now },
		"UpdatedAt":                func(c *database.Chat) { c.UpdatedAt = now },
		"RootChatID":               func(c *database.Chat) { c.RootChatID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"Archived":                 func(c *database.Chat) { c.Archived = true },
		"LastError":                func(c *database.Chat) { c.LastError = pqtype.NullRawMessage{RawMessage: []byte(`{}`), Valid: true} },
		"Labels":                   func(c *database.Chat) { c.Labels = database.StringMap{"k": "v"} },
		"PinOrder":                 func(c *database.Chat) { c.PinOrder = 7 },
		"LastReadMessageID":        func(c *database.Chat) { c.LastReadMessageID = sql.NullInt64{Int64: 5, Valid: true} },
		"ClientType":               func(c *database.Chat) { c.ClientType = database.ChatClientTypeApi },
		"LastTurnSummary":          func(c *database.Chat) { c.LastTurnSummary = sql.NullString{String: "sum", Valid: true} },
		"Summary":                  func(c *database.Chat) { c.Summary = sql.NullString{String: "sum", Valid: true} },
		"SummaryGeneratedAt":       func(c *database.Chat) { c.SummaryGeneratedAt = sql.NullTime{Time: now, Valid: true} },
		"SnapshotVersion":          func(c *database.Chat) { c.SnapshotVersion = 10 },
		"HistoryVersion":           func(c *database.Chat) { c.HistoryVersion = 10 },
		"QueueVersion":             func(c *database.Chat) { c.QueueVersion = 10 },
		"GenerationAttempt":        func(c *database.Chat) { c.GenerationAttempt = 3 },
		"RetryState":               func(c *database.Chat) { c.RetryState = pqtype.NullRawMessage{RawMessage: []byte(`{}`), Valid: true} },
		"RetryStateVersion":        func(c *database.Chat) { c.RetryStateVersion = 2 },
		"RunnerID":                 func(c *database.Chat) { c.RunnerID = uuid.NullUUID{UUID: uuid.New(), Valid: true} },
		"RequiresActionDeadlineAt": func(c *database.Chat) { c.RequiresActionDeadlineAt = sql.NullTime{Time: now, Valid: true} },
		"UserACL":                  func(c *database.Chat) { c.UserACL = database.ChatACL{"u": {}} },
		"GroupACL":                 func(c *database.Chat) { c.GroupACL = database.ChatACL{"g": {}} },
		"OwnerUsername":            func(c *database.Chat) { c.OwnerUsername = "alice" },
		"OwnerName":                func(c *database.Chat) { c.OwnerName = "Alice" },
		"ContextDirtySince":        func(c *database.Chat) { c.ContextDirtySince = sql.NullTime{Time: now, Valid: true} },
		"ContextDirtyResources": func(c *database.Chat) {
			c.ContextDirtyResources = pqtype.NullRawMessage{RawMessage: []byte(`[]`), Valid: true}
		},
		"ContextError":          func(c *database.Chat) { c.ContextError = "err" },
		"CompactionRequestedAt": func(c *database.Chat) { c.CompactionRequestedAt = sql.NullTime{Time: now, Valid: true} },
		"TitleSource":           func(c *database.Chat) { c.TitleSource = database.ChatTitleSourceUser },
		"TitleUpdatedAt":        func(c *database.Chat) { c.TitleUpdatedAt = now },
	}

	chatType := reflect.TypeOf(database.Chat{})
	for i := range chatType.NumField() {
		name := chatType.Field(i).Name
		cfgMut, isCfg := setupConfigMutators[name]
		nonMut, isNon := nonSetupMutators[name]
		require.True(t, isCfg != isNon, "database.Chat.%s must be classified in exactly one of setupConfigMutators or nonSetupMutators", name)
		changed := baseChat
		if isCfg {
			cfgMut(&changed)
			require.False(t, newSetup().reusableFor(changed), "changing setup-config column %s must invalidate reuse", name)
		} else {
			nonMut(&changed)
			require.True(t, newSetup().reusableFor(changed), "changing non-setup column %s must not invalidate reuse", name)
		}
	}
}

func TestTrackableOAuthTokenExpiries(t *testing.T) {
	t.Parallel()

	now := time.Now()
	connectedValid := uuid.New()
	connectedExpired := uuid.New()
	connectedNoRefresh := uuid.New()
	connectedRefreshErr := uuid.New()
	failedServer := uuid.New()
	nonOAuthServer := uuid.New()

	servers := []mcpclient.Server{
		{ID: connectedValid, UserAuth: mcpclient.UserAuthOAuth2},
		{ID: connectedExpired, UserAuth: mcpclient.UserAuthOAuth2},
		{ID: connectedNoRefresh, UserAuth: mcpclient.UserAuthOAuth2},
		{ID: connectedRefreshErr, UserAuth: mcpclient.UserAuthOAuth2},
		{ID: failedServer, UserAuth: mcpclient.UserAuthOAuth2},
		{ID: nonOAuthServer, UserAuth: mcpclient.UserAuthNone},
	}
	summaries := []mcpclient.ConnectSummary{
		{ConfigID: connectedValid, Outcome: mcpclient.ConnectOutcomeConnected},
		{ConfigID: connectedExpired, Outcome: mcpclient.ConnectOutcomeConnected},
		{ConfigID: connectedNoRefresh, Outcome: mcpclient.ConnectOutcomeConnected},
		{ConfigID: connectedRefreshErr, Outcome: mcpclient.ConnectOutcomeConnected},
		{ConfigID: failedServer, Outcome: mcpclient.ConnectOutcomeError},
		{ConfigID: nonOAuthServer, Outcome: mcpclient.ConnectOutcomeConnected},
	}
	validExpiry := now.Add(time.Hour)
	nearExpiry := now.Add(2 * time.Second)
	tokens := []database.MCPServerUserToken{
		{MCPServerConfigID: connectedValid, AccessToken: "secret-token", RefreshToken: "r1", Expiry: sql.NullTime{Time: validExpiry, Valid: true}},
		{MCPServerConfigID: connectedExpired, AccessToken: "expired-token", RefreshToken: "r2", Expiry: sql.NullTime{Time: nearExpiry, Valid: true}},
		{MCPServerConfigID: connectedNoRefresh, AccessToken: "no-refresh", Expiry: sql.NullTime{Time: now.Add(-time.Minute), Valid: true}},
		{MCPServerConfigID: connectedRefreshErr, AccessToken: "stale", RefreshToken: "r3", Expiry: sql.NullTime{Time: validExpiry, Valid: true}, OauthRefreshFailureReason: "invalid_grant"},
		{MCPServerConfigID: failedServer, AccessToken: "secret-token", RefreshToken: "r4", Expiry: sql.NullTime{Time: validExpiry, Valid: true}},
		{MCPServerConfigID: nonOAuthServer, AccessToken: "secret-token", RefreshToken: "r5", Expiry: sql.NullTime{Time: validExpiry, Valid: true}},
	}

	expiries := trackableOAuthTokenExpiries(servers, summaries, tokens)
	require.Equal(t, []time.Time{validExpiry, nearExpiry}, expiries, "only connected refreshable OAuth2 servers without refresh errors must be tracked")
}

func TestRefreshExternalAgentForDialReconnectedSameIDAgent(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)

	workspaceID := uuid.New()
	agentID := uuid.New()
	resourceID := uuid.New()
	now := time.Now()
	offlineAgent := database.WorkspaceAgent{
		ID:                       agentID,
		Name:                     "main",
		ResourceID:               resourceID,
		CreatedAt:                now.Add(-10 * time.Minute),
		ConnectionTimeoutSeconds: 60,
	}
	reconnectedAgent := offlineAgent
	reconnectedAgent.FirstConnectedAt = sql.NullTime{Time: now.Add(-1 * time.Minute), Valid: true}
	reconnectedAgent.LastConnectedAt = sql.NullTime{Time: now, Valid: true}

	chat := database.Chat{
		ID:          uuid.New(),
		WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
		AgentID:     uuid.NullUUID{UUID: agentID, Valid: true},
	}

	db.EXPECT().GetWorkspaceResourceByID(gomock.Any(), resourceID).
		Return(database.WorkspaceResource{ID: resourceID, Type: chattool.ExternalAgentResourceType}, nil).
		Times(1)
	db.EXPECT().GetWorkspaceAgentsInLatestBuildByWorkspaceID(gomock.Any(), workspaceID).
		Return([]database.WorkspaceAgent{reconnectedAgent}, nil).
		Times(1)

	server := &Server{
		db:                             db,
		logger:                         slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		clock:                          quartz.NewReal(),
		agentInactiveDisconnectTimeout: 30 * time.Second,
	}
	chatStateMu := &sync.Mutex{}
	currentChat := chat
	workspaceCtx := &turnWorkspaceContext{
		server:            server,
		chatStateMu:       chatStateMu,
		currentChat:       &currentChat,
		agent:             offlineAgent,
		agentLoaded:       true,
		cachedWorkspaceID: chat.WorkspaceID,
	}

	gotAgent, err := workspaceCtx.refreshExternalAgentForDial(testutil.Context(t, testutil.WaitShort), chat, offlineAgent)
	require.NoError(t, err, "external agent that reconnected with the same ID must not be rejected from cached offline snapshot")
	require.Equal(t, reconnectedAgent, gotAgent)
	require.Equal(t, reconnectedAgent, workspaceCtx.agent)
}

func TestRenderStepFreshModelRefreshesCredentials(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeOpenai}, "deployment-key")
	modelConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-4o-mini",
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})

	_, err := db.UpsertUserAIProviderKey(ctx, database.UpsertUserAIProviderKeyParams{
		UserID:       user.ID,
		AIProviderID: provider.ID,
		APIKey:       "personal-key-v1",
	})
	require.NoError(t, err)

	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: modelConfig.ID,
		Title:             "fresh-creds-test",
		ClientType:        database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{{
			Role:           database.ChatMessageRoleUser,
			Content:        mustMarshalText(t, "hello"),
			Visibility:     database.ChatMessageVisibilityBoth,
			ModelConfigID:  uuid.NullUUID{UUID: modelConfig.ID, Valid: true},
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			ContentVersion: chatprompt.CurrentContentVersion,
		}},
	})
	require.NoError(t, err)

	var seenAuthHeaders []string
	var authMu sync.Mutex
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("ok")...)
	})
	baseTransport := chattest.NewMockAIBridgeTransport(t, openAIURL)
	capturingFactory := &headerCapturingAIBridgeFactory{
		inner: baseTransport,
		onReq: func(req *http.Request) {
			authMu.Lock()
			seenAuthHeaders = append(seenAuthHeaders, req.Header.Get("Authorization"))
			authMu.Unlock()
		},
	}

	server := newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(capturingFactory))
	promptRows, err := db.GetChatMessagesForPromptByChatID(ctx, created.Chat.ID)
	require.NoError(t, err)
	setup, err := server.buildTurnSetup(ctx, generationPrepareInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
	})
	require.NoError(t, err)
	t.Cleanup(setup.Close)

	// Step 1 uses the initial synthetic gateway key and personal BYOK key.
	step1, err := setup.renderStep(ctx, stepRenderInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
		FullPrompt: true,
	})
	require.NoError(t, err)
	firstKeyID := step1.ModelBuildOptions.ActiveAPIKeyID
	require.NotEmpty(t, firstKeyID)

	// Delete the synthetic gateway key and rotate then delete the BYOK key.
	require.NoError(t, db.DeleteAPIKeyByID(ctx, firstKeyID))
	_, err = db.UpsertUserAIProviderKey(ctx, database.UpsertUserAIProviderKeyParams{
		UserID:       user.ID,
		AIProviderID: provider.ID,
		APIKey:       "personal-key-v2",
	})
	require.NoError(t, err)

	step2, err := setup.renderStep(ctx, stepRenderInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
		FullPrompt: true,
		FreshModel: true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, step2.ModelBuildOptions.ActiveAPIKeyID)
	require.NotEqual(t, firstKeyID, step2.ModelBuildOptions.ActiveAPIKeyID, "deleted synthetic gateway key must be re-minted on reused setup")
	require.Equal(t, reasoningCredentialUser, step2.ReasoningProvenance.Credential)

	// Invoke step2's model to verify the rotated key is actually sent.
	stream, err := step2.Model.LanguageModel().Stream(ctx, step2.CallTemplate)
	require.NoError(t, err)
	for range stream { //nolint:revive // drain stream
	}

	// Now delete the personal key and verify step3 stops sending it, switches
	// reasoning provenance back to deployment credentials, and strips user-key
	// stamped OpenAI encrypted reasoning even if caller passed a pre-sanitized
	// snapshot computed under the old user credential.
	encryptedReasoning := "enc-user-blob"
	metaBytes, err := json.Marshal(fantasy.ProviderMetadata{
		fantasyopenai.Name: &fantasyopenai.ResponsesReasoningMetadata{
			ItemID:           "rs_1",
			EncryptedContent: &encryptedReasoning,
			Summary:          []string{},
			Finalized:        true,
		},
	})
	require.NoError(t, err)
	userStampedReasoning := codersdk.ChatMessagePart{
		Type:               codersdk.ChatMessagePartTypeReasoning,
		Text:               "secret thought",
		ProviderMetadata:   metaBytes,
		ProviderIdentity:   provider.ID.String(),
		ProviderModel:      modelConfig.Model,
		ProviderCredential: reasoningCredentialUser,
		ReasoningEpoch:     0,
	}
	userStampedContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
		userStampedReasoning,
		{Type: codersdk.ChatMessagePartTypeText, Text: "prior assistant reply"},
	})
	require.NoError(t, err)
	userStampedRow := database.ChatMessage{
		ID:             1,
		ChatID:         created.Chat.ID,
		Role:           database.ChatMessageRoleAssistant,
		Content:        userStampedContent,
		Visibility:     database.ChatMessageVisibilityBoth,
		ModelConfigID:  uuid.NullUUID{UUID: modelConfig.ID, Valid: true},
		ContentVersion: chatprompt.CurrentContentVersion,
	}
	rowsWithReasoning := append([]database.ChatMessage{userStampedRow}, promptRows...)
	preSanitizedWithUserCred, err := setup.sanitizePromptRows(ctx, created.Chat, rowsWithReasoning)
	require.NoError(t, err)
	require.Equal(t, reasoningCredentialUser, preSanitizedWithUserCred.credential)

	require.NoError(t, db.DeleteUserAIProviderKey(ctx, database.DeleteUserAIProviderKeyParams{
		UserID:       user.ID,
		AIProviderID: provider.ID,
	}))
	step3, err := setup.renderStep(ctx, stepRenderInput{
		Chat:       created.Chat,
		Messages:   rowsWithReasoning,
		PromptRows: rowsWithReasoning,
		FullPrompt: true,
		FreshModel: true,
		Sanitized:  &preSanitizedWithUserCred,
	})
	require.NoError(t, err)
	require.Equal(t, reasoningCredentialDeployment, step3.ReasoningProvenance.Credential, "deleted BYOK key must switch reasoning credential to deployment")
	for _, msg := range step3.Prompt {
		for _, part := range msg.Content {
			_, isReasoning := part.(fantasy.ReasoningPart)
			require.False(t, isReasoning, "encrypted reasoning stamped for deleted BYOK credential must not be replayed under deployment credential")
		}
	}
	stream3, err := step3.Model.LanguageModel().Stream(ctx, step3.CallTemplate)
	require.NoError(t, err)
	for range stream3 { //nolint:revive // drain stream
	}

	authMu.Lock()
	defer authMu.Unlock()
	require.Len(t, seenAuthHeaders, 2)
	require.Equal(t, "Bearer personal-key-v2", seenAuthHeaders[0])
	require.NotContains(t, seenAuthHeaders[1], "personal-key")
}

type headerCapturingAIBridgeFactory struct {
	inner aibridge.TransportFactory
	onReq func(*http.Request)
}

func (f *headerCapturingAIBridgeFactory) TransportFor(providerName string, source aibridge.Source) (http.RoundTripper, error) {
	base, err := f.inner.TransportFor(providerName, source)
	if err != nil {
		return nil, err
	}
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		f.onReq(req)
		return base.RoundTrip(req)
	}), nil
}

type failingPublishPubsub struct {
	chatWorkerPubsub
	err error
}

func (p failingPublishPubsub) Publish(string, []byte) error {
	return p.err
}

func TestStartGeneration_BestEffortPublisherDoesNotFailCommittedStep(t *testing.T) {
	t.Parallel()

	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	workerID := uuid.New()
	runnerID := uuid.New()
	chat = acquireChat(t, f, chat.ID, workerID, runnerID)
	ctx := testutil.Context(t, testutil.WaitLong)

	// Configure a failing pubsub publisher on the starter while keeping
	// real DB commits; an assistant step that commits via hooks or error
	// transition must return the committed chat and nil error.
	consumer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model_context":"session greeting"}`))
	}))
	t.Cleanup(consumer.Close)
	dispatcher := dispatch.New(
		slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		consumer.Client(),
		consumer.URL,
		false,
		"test-hook-secret-32-bytes-minimum!!",
		time.Second,
		"test-deployment",
		"test-version",
		prometheus.NewRegistry(),
	)

	starter := newTestTaskStarter(t, f, newTaskSideEffectRecorder())
	starter.opts.Pubsub = failingPublishPubsub{
		chatWorkerPubsub: starter.opts.Pubsub,
		err:              xerrors.New("pubsub unavailable"),
	}
	starter.server.hooks = chathooks.NewTrigger(dispatcher)
	debugTurn := newRunnerDebugTurn(starter.opts.Logger)
	defer debugTurn.Finalize(ctx)

	res, err := starter.StartGeneration(ctx, chatWorkerTaskStartInput{
		ChatID:            chat.ID,
		WorkerID:          workerID,
		RunnerID:          runnerID,
		HistoryVersion:    chat.HistoryVersion,
		GenerationAttempt: chat.GenerationAttempt,
		Status:            database.ChatStatusRunning,
		DebugTurn:         debugTurn,
		SessionStart:      &sessionStartTracker{},
	})
	require.NoError(t, err)
	require.True(t, res.wantNext, "session_start commit must request runner continuation")
	require.Equal(t, chat.ID, res.committed.ID)
	require.Greater(t, res.committed.HistoryVersion, chat.HistoryVersion)
}
