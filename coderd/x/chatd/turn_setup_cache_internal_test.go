package chatd

import (
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestTurnSetupCache(t *testing.T) {
	t.Parallel()

	newSetup := func(closed *atomic.Int32) *turnSetup {
		return &turnSetup{
			cleanup: func() { closed.Add(1) },
		}
	}

	t.Run("TakeTransfersOwnershipAndPutParks", func(t *testing.T) {
		t.Parallel()
		var cache turnSetupCache
		var closed atomic.Int32
		s := newSetup(&closed)

		got, gen := cache.Take()
		require.Nil(t, got)
		cache.Put(gen, s)
		require.Zero(t, closed.Load())

		got, gen2 := cache.Take()
		require.Same(t, s, got)
		require.Greater(t, gen2, gen, "each Take must advance the generation token")

		again, gen3 := cache.Take()
		require.Nil(t, again, "second Take must not observe an already checked-out setup")
		require.Greater(t, gen3, gen2)

		// A stale Put using gen2 after another caller already called Take(gen3)
		// must close instead of clobbering the newer caller's slot.
		cache.Put(gen2, got)
		require.Equal(t, int32(1), closed.Load())

		s2 := newSetup(&closed)
		cache.Put(gen3, s2)
		cache.Clear()
		require.Equal(t, int32(2), closed.Load())
	})

	t.Run("ClearInvalidatesInFlightPut", func(t *testing.T) {
		t.Parallel()
		var cache turnSetupCache
		var closed atomic.Int32

		_, gen := cache.Take()
		cache.Clear()
		cache.Put(gen, newSetup(&closed))
		require.Equal(t, int32(1), closed.Load(), "Put from an older generation must close immediately")

		got, _ := cache.Take()
		require.Nil(t, got)
	})

	t.Run("CloseRejectsFuturePuts", func(t *testing.T) {
		t.Parallel()
		var cache turnSetupCache
		var closed atomic.Int32

		cache.Close()
		_, gen := cache.Take()
		cache.Put(gen, newSetup(&closed))
		require.Equal(t, int32(1), closed.Load(), "closed cache must close any newly put setup")
	})

	t.Run("ClearIfGenOnlyClearsMatchingGen", func(t *testing.T) {
		t.Parallel()
		var cache turnSetupCache
		var closed1, closed2 atomic.Int32

		_, gen1 := cache.Take()
		cache.Put(gen1, newSetup(&closed1))
		cache.ClearIfGen(gen1 + 1)
		require.Zero(t, closed1.Load(), "ClearIfGen for a non-matching gen must leave parked setup intact")

		cache.ClearIfGen(gen1)
		require.Equal(t, int32(1), closed1.Load(), "ClearIfGen for matching gen must close parked setup")

		_, gen2 := cache.Take()
		cache.Put(gen2, newSetup(&closed2))
		cache.ClearIfGen(gen1)
		require.Zero(t, closed2.Load(), "stale ClearIfGen must not evict a newer task's setup")
		cache.Close()
		require.Equal(t, int32(1), closed2.Load())
	})

	t.Run("PutDisplacesExistingParkedSetup", func(t *testing.T) {
		t.Parallel()
		var cache turnSetupCache
		var closed1, closed2 atomic.Int32

		_, gen := cache.Take()
		cache.Put(gen, newSetup(&closed1))
		cache.Put(gen, newSetup(&closed2))
		require.Equal(t, int32(1), closed1.Load())
		require.Zero(t, closed2.Load())

		cache.Close()
		require.Equal(t, int32(1), closed2.Load())
	})

	t.Run("ConcurrentTakePutClearRaceFree", func(t *testing.T) {
		t.Parallel()
		var cache turnSetupCache
		var created, closed atomic.Int32

		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 50 {
					s, gen := cache.Take()
					if s == nil {
						created.Add(1)
						s = newSetup(&closed)
					}
					cache.Put(gen, s)
				}
			}()
		}
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 50 {
					cache.Clear()
				}
			}()
		}
		wg.Wait()
		cache.Close()
		require.Equal(t, created.Load(), closed.Load(), "every created setup must be closed exactly once")
	})
}

func TestTurnSetupReusableFor(t *testing.T) {
	t.Parallel()

	baseChat := database.Chat{
		ID:                   uuid.New(),
		OwnerID:              uuid.New(),
		OrganizationID:       uuid.New(),
		LastModelConfigID:    uuid.New(),
		LastReasoningEffort:  database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortMedium, Valid: true},
		Mode:                 database.NullChatMode{ChatMode: database.ChatModeComputerUse, Valid: true},
		PlanMode:             database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true},
		ProjectID:            uuid.NullUUID{UUID: uuid.New(), Valid: true},
		WorkspaceID:          uuid.NullUUID{UUID: uuid.New(), Valid: true},
		BuildID:              uuid.NullUUID{UUID: uuid.New(), Valid: true},
		AgentID:              uuid.NullUUID{UUID: uuid.New(), Valid: true},
		MCPServerIDs:         []uuid.UUID{uuid.New()},
		DynamicTools:         pqtype.NullRawMessage{RawMessage: []byte(`[{"name":"dyn"}]`), Valid: true},
		ContextAggregateHash: []byte("hash-1"),
	}
	baseMessages := []database.ChatMessage{
		textMessage(t, 10, database.ChatMessageRoleUser, "first prompt"),
		textMessage(t, 11, database.ChatMessageRoleAssistant, "step 1"),
	}
	newMatchingSetup := func() *turnSetup {
		return &turnSetup{
			turnKey:   turnPromptKey(baseMessages),
			configKey: turnSetupConfigKeyOf(baseChat),
			stale:     &atomic.Bool{},
			oauthTokens: []database.MCPServerUserToken{{
				MCPServerConfigID: uuid.New(),
				AccessToken:       "present",
				Expiry:            sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true},
			}},
		}
	}

	require.True(t, newMatchingSetup().reusableFor(baseChat, baseMessages))

	// Non-config chat columns (history version, compaction request, status) do not invalidate.
	nonConfigChat := baseChat
	nonConfigChat.HistoryVersion = 99
	nonConfigChat.CompactionRequestedAt = sql.NullTime{Time: time.Now(), Valid: true}
	nonConfigChat.Status = database.ChatStatusRunning
	require.True(t, newMatchingSetup().reusableFor(nonConfigChat, baseMessages))

	// New user prompt (new turn, steer, or edited message) invalidates.
	nextTurnMessages := append(append([]database.ChatMessage(nil), baseMessages...),
		textMessage(t, 12, database.ChatMessageRoleUser, "steer"),
	)
	require.False(t, newMatchingSetup().reusableFor(baseChat, nextTurnMessages))

	// Stale flag invalidates.
	staleSetup := newMatchingSetup()
	staleSetup.stale.Store(true)
	require.False(t, staleSetup.reusableFor(baseChat, baseMessages))

	// Expiring OAuth2 token invalidates.
	expiringSetup := newMatchingSetup()
	expiringSetup.oauthTokens[0].Expiry = sql.NullTime{Time: time.Now().Add(2 * time.Second), Valid: true}
	require.False(t, expiringSetup.reusableFor(baseChat, baseMessages))

	// Mutating any config key field invalidates.
	mutations := []struct {
		name   string
		mutate func(*database.Chat)
	}{
		{"ModelConfigID", func(c *database.Chat) { c.LastModelConfigID = uuid.New() }},
		{"ReasoningEffort", func(c *database.Chat) {
			c.LastReasoningEffort = database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortHigh, Valid: true}
		}},
		{"Mode", func(c *database.Chat) {
			c.Mode = database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}
		}},
		{"PlanMode", func(c *database.Chat) {
			c.PlanMode = database.NullChatPlanMode{}
		}},
		{"ProjectID", func(c *database.Chat) { c.ProjectID = uuid.NullUUID{UUID: uuid.New(), Valid: true} }},
		{"AutomationID", func(c *database.Chat) { c.AutomationID = uuid.NullUUID{UUID: uuid.New(), Valid: true} }},
		{"WorkspaceID", func(c *database.Chat) { c.WorkspaceID = uuid.NullUUID{UUID: uuid.New(), Valid: true} }},
		{"BuildID", func(c *database.Chat) { c.BuildID = uuid.NullUUID{UUID: uuid.New(), Valid: true} }},
		{"AgentID", func(c *database.Chat) { c.AgentID = uuid.NullUUID{UUID: uuid.New(), Valid: true} }},
		{"MCPServerIDs", func(c *database.Chat) { c.MCPServerIDs = []uuid.UUID{uuid.New()} }},
		{"DynamicTools", func(c *database.Chat) {
			c.DynamicTools = pqtype.NullRawMessage{RawMessage: []byte(`[{"name":"other"}]`), Valid: true}
		}},
		{"ContextAggregateHash", func(c *database.Chat) { c.ContextAggregateHash = []byte("hash-2") }},
		{"ContextAggregateHashNilVsEmpty", func(c *database.Chat) { c.ContextAggregateHash = nil }},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			changed := baseChat
			tc.mutate(&changed)
			require.False(t, newMatchingSetup().reusableFor(changed, baseMessages))
		})
	}
}

func TestTrackableOAuthTokens(t *testing.T) {
	t.Parallel()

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
	tokens := []database.MCPServerUserToken{
		{
			MCPServerConfigID: connectedValid,
			AccessToken:       "secret-token",
			RefreshToken:      "refresh-1",
			Expiry:            sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true},
		},
		{
			MCPServerConfigID: connectedExpired,
			AccessToken:       "expired-token",
			RefreshToken:      "refresh-2",
			Expiry:            sql.NullTime{Time: time.Now().Add(2 * time.Second), Valid: true},
		},
		{
			MCPServerConfigID: connectedNoRefresh,
			AccessToken:       "no-refresh-token",
			Expiry:            sql.NullTime{Time: time.Now().Add(-time.Minute), Valid: true},
		},
		{
			MCPServerConfigID:         connectedRefreshErr,
			AccessToken:               "stale-token",
			RefreshToken:              "refresh-3",
			Expiry:                    sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true},
			OauthRefreshFailureReason: "invalid_grant",
		},
		{
			MCPServerConfigID: failedServer,
			AccessToken:       "secret-token",
			RefreshToken:      "refresh-4",
			Expiry:            sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true},
		},
		{
			MCPServerConfigID: nonOAuthServer,
			AccessToken:       "secret-token",
			RefreshToken:      "refresh-5",
			Expiry:            sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true},
		},
	}

	tracked := trackableOAuthTokens(servers, summaries, tokens)
	require.Len(t, tracked, 2, "connected refreshable OAuth2 servers without refresh errors must stay tracked even if near expiry")
	require.Equal(t, connectedValid, tracked[0].MCPServerConfigID)
	require.NotEqual(t, "secret-token", tracked[0].AccessToken, "raw access token must not be retained on turnSetup")
	require.False(t, mcpclient.UserTokenExpired(tracked[0]))
	require.Equal(t, connectedExpired, tracked[1].MCPServerConfigID)
	require.True(t, mcpclient.UserTokenExpired(tracked[1]), "token near expiry at connect time must trigger rebuild on next step")
}

func TestExternalAgentPreflightRefreshesReconnectedSameIDAgent(t *testing.T) {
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
		Return(database.WorkspaceResource{
			ID:   resourceID,
			Type: chattool.ExternalAgentResourceType,
		}, nil).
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

	err := workspaceCtx.externalAgentPreflightError(testutil.Context(t, testutil.WaitShort), chat, offlineAgent)
	require.NoError(t, err, "external agent that reconnected with the same ID must not be rejected from cached offline snapshot")
	require.Equal(t, reconnectedAgent, workspaceCtx.agent)
}
