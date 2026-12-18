package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/safedial"
)

func TestDecidePreBuildFinishAction(t *testing.T) {
	t.Parallel()

	toolCallMsg := func(id int64, callID, name string) database.ChatMessage {
		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall(callID, name, json.RawMessage(`{}`)),
		})
		require.NoError(t, err)
		return database.ChatMessage{
			ID:             id,
			Role:           database.ChatMessageRoleAssistant,
			Visibility:     database.ChatMessageVisibilityBoth,
			Content:        content,
			ContentVersion: chatprompt.CurrentContentVersion,
		}
	}
	toolResultMsg := func(id int64, callID, name string) database.ChatMessage {
		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
			codersdk.ChatMessageToolResult(callID, name, json.RawMessage(`{"ok":true}`), false, false),
		})
		require.NoError(t, err)
		return database.ChatMessage{
			ID:             id,
			Role:           database.ChatMessageRoleTool,
			Visibility:     database.ChatMessageVisibilityBoth,
			Content:        content,
			ContentVersion: chatprompt.CurrentContentVersion,
		}
	}

	t.Run("CompleteAssistantTextFinishesWithoutSetup", func(t *testing.T) {
		t.Parallel()
		messages := []database.ChatMessage{
			textMessage(t, 1, database.ChatMessageRoleUser, "hi"),
			textMessage(t, 2, database.ChatMessageRoleAssistant, "done"),
		}
		decision, ok, err := decidePreBuildFinishAction(database.Chat{}, messages, 10)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, generationActionFinishTurn, decision.kind)
		require.Equal(t, generationFinishReasonComplete, decision.finishReason)
	})

	t.Run("UnansweredToolCallRequiresSetup", func(t *testing.T) {
		t.Parallel()
		messages := []database.ChatMessage{
			textMessage(t, 1, database.ChatMessageRoleUser, "run tool"),
			toolCallMsg(2, "call-1", "read_file"),
		}
		_, ok, err := decidePreBuildFinishAction(database.Chat{}, messages, 10)
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("ManualCompactionOverridesComplete", func(t *testing.T) {
		t.Parallel()
		chat := database.Chat{}
		chat.CompactionRequestedAt.Valid = true
		messages := []database.ChatMessage{
			textMessage(t, 1, database.ChatMessageRoleUser, "hi"),
			textMessage(t, 2, database.ChatMessageRoleAssistant, "done"),
		}
		_, ok, err := decidePreBuildFinishAction(chat, messages, 10)
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("MaxStepsReachedFinishes", func(t *testing.T) {
		t.Parallel()
		messages := []database.ChatMessage{
			textMessage(t, 1, database.ChatMessageRoleUser, "work"),
			toolCallMsg(2, "call-1", "read_file"),
			toolResultMsg(3, "call-1", "read_file"),
		}
		decision, ok, err := decidePreBuildFinishAction(database.Chat{}, messages, 1)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, generationActionFinishTurn, decision.kind)
		require.Equal(t, generationFinishReasonMaxSteps, decision.finishReason)
	})

	t.Run("StopAfterToolInPlanModeFinishes", func(t *testing.T) {
		t.Parallel()
		chat := database.Chat{
			PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true},
		}
		messages := []database.ChatMessage{
			textMessage(t, 1, database.ChatMessageRoleUser, "plan"),
			toolCallMsg(2, "call-1", "propose_plan"),
			toolResultMsg(3, "call-1", "propose_plan"),
		}
		decision, ok, err := decidePreBuildFinishAction(chat, messages, 10)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, generationActionFinishTurn, decision.kind)
		require.Equal(t, generationFinishReasonStopAfterTool, decision.finishReason)
	})
}

func TestTurnSetupRenderStepFreshPerStepState(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeOpenai}, "test-key")
	modelConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-4o-mini",
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})

	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "test-mcp", Version: "1.0.0"}, nil)
	for _, toolName := range []string{"alpha", "beta"} {
		mcpSrv.AddTool(&mcp.Tool{Name: toolName, InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
	}
	mcpTS := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpSrv
	}, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(mcpTS.Close)

	mcpCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: org.ID,
		DisplayName:    "Test MCP",
		Slug:           "test-mcp",
		Url:            mcpTS.URL,
		CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
	})

	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: modelConfig.ID,
		MCPServerIDs:      []uuid.UUID{mcpCfg.ID},
		Title:             "render-step-test",
		ClientType:        database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{
			{
				Role:           database.ChatMessageRoleUser,
				Content:        mustMarshalText(t, "hello"),
				Visibility:     database.ChatMessageVisibilityBoth,
				ModelConfigID:  uuid.NullUUID{UUID: modelConfig.ID, Valid: true},
				CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
				ContentVersion: chatprompt.CurrentContentVersion,
			},
		},
	})
	require.NoError(t, err)

	promptRows, err := db.GetChatMessagesForPromptByChatID(ctx, created.Chat.ID)
	require.NoError(t, err)

	server := newInternalTestServer(t, db, ps,
		withInternalTestServerTransportFactory(&aibridgeTestFactory{}),
	)
	server.mcpHTTPClient = mcpclient.NewHTTPClient(nil, safedial.WithAllowedPrefixes(netip.MustParsePrefix("127.0.0.0/8")))
	setup, err := server.buildTurnSetup(ctx, generationPrepareInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
	})
	require.NoError(t, err)
	t.Cleanup(setup.Close)

	// Step 1: full prompt render.
	step1, err := setup.renderStep(ctx, stepRenderInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
		FullPrompt: true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, step1.Prompt)
	require.NotNil(t, step1.Compaction)
	require.Contains(t, step1.ActiveTools, chattool.FindToolsName)

	// Simulate an encrypted reasoning rejection on step 1.
	step1.ReasoningRejected.Store(true)

	// Step 2: fresh model call resets ReasoningRejected and mints a new compaction ID.
	step2, err := setup.renderStep(ctx, stepRenderInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
		FullPrompt: true,
		FreshModel: true,
	})
	require.NoError(t, err)
	require.False(t, step2.ReasoningRejected.Load(), "fresh model call must start with unrejected reasoning state")
	require.NotEqual(t, step1.Compaction.Options.ToolCallID, step2.Compaction.Options.ToolCallID)
	// Repeated renders must not duplicate find_tools or mutate baseActiveToolNames.
	findToolsCount := 0
	for _, name := range step2.ActiveTools {
		if name == chattool.FindToolsName {
			findToolsCount++
		}
	}
	require.Equal(t, 1, findToolsCount)

	// Tool-only render skips prompt conversion and compaction options while still
	// rebuilding FindTools so per-batch search budget state is isolated.
	// Tight budget: enough for one tool, not a second distinct tool if
	// claimedBySearch/searchClaimed leaked across steps.
	setup.activationBudget = setup.deferredEntries[0].SchemaTokens
	toolStep1, err := setup.renderStep(ctx, stepRenderInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
		FullPrompt: false,
	})
	require.NoError(t, err)
	require.Empty(t, toolStep1.Prompt)
	require.Nil(t, toolStep1.Compaction)
	ft1 := findToolByName(toolStep1.Tools, chattool.FindToolsName)
	require.NotNil(t, ft1)

	// Calling find_tools on toolStep1 claims the full schema budget inside its
	// closure for alpha. Calling for beta on ft1 hits the budget limit, while
	// toolStep2 must get a fresh find_tools instance whose budget starts clean.
	res1, err := ft1.Run(ctx, fantasy.ToolCall{ID: "ft-1", Name: chattool.FindToolsName, Input: `{"names":["test-mcp__alpha"]}`})
	require.NoError(t, err)
	require.False(t, res1.IsError, res1.Content)
	res1Second, err := ft1.Run(ctx, fantasy.ToolCall{ID: "ft-1b", Name: chattool.FindToolsName, Input: `{"names":["test-mcp__beta"]}`})
	require.NoError(t, err)
	require.NotContains(t, res1Second.Content, `"activated":["test-mcp__beta"]`)

	toolStep2, err := setup.renderStep(ctx, stepRenderInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
		FullPrompt: false,
	})
	require.NoError(t, err)
	ft2 := findToolByName(toolStep2.Tools, chattool.FindToolsName)
	require.NotNil(t, ft2)
	res2, err := ft2.Run(ctx, fantasy.ToolCall{ID: "ft-2", Name: chattool.FindToolsName, Input: `{"names":["test-mcp__beta"]}`})
	require.NoError(t, err)
	require.False(t, res2.IsError, res2.Content)
	require.Contains(t, res2.Content, `"activated":["test-mcp__beta"]`)
}

func TestBuildTurnSetupDeduplicatesContextResourceReads(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeOpenai}, "test-key")
	modelConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-4o-mini",
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{OrganizationID: org.ID})
	tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, JobID: job.ID, CreatedBy: user.ID})
	tmpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, ActiveVersionID: tv.ID, CreatedBy: user.ID})
	ws := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		TemplateID:     tmpl.ID,
	})

	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
		LastModelConfigID: modelConfig.ID,
		Title:             "dedup-context-resources",
		ClientType:        database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{
			{
				Role:           database.ChatMessageRoleUser,
				Content:        mustMarshalText(t, "hello"),
				Visibility:     database.ChatMessageVisibilityBoth,
				ModelConfigID:  uuid.NullUUID{UUID: modelConfig.ID, Valid: true},
				CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
				ContentVersion: chatprompt.CurrentContentVersion,
			},
		},
	})
	require.NoError(t, err)

	var listReads atomic.Int32
	countingDB := &countingContextResourceStore{Store: db, reads: &listReads}
	server := newInternalTestServer(t, countingDB, ps,
		withInternalTestServerTransportFactory(&aibridgeTestFactory{}),
	)
	server.experiments = codersdk.Experiments{codersdk.ExperimentChatACPSubagents}

	promptRows, err := db.GetChatMessagesForPromptByChatID(ctx, created.Chat.ID)
	require.NoError(t, err)

	setup, err := server.buildTurnSetup(ctx, generationPrepareInput{
		Chat:       created.Chat,
		Messages:   created.InitialMessages,
		PromptRows: promptRows,
	})
	require.NoError(t, err)
	t.Cleanup(setup.Close)

	require.Equal(t, int32(1), listReads.Load(), "buildTurnSetup should read chat_context_resources once across prompt, workspace MCP, and ACP")

	// A chat with no bound workspace should not query chat_context_resources at all.
	noWSChat, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: modelConfig.ID,
		Title:             "no-workspace-context-resources",
		ClientType:        database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{
			{
				Role:           database.ChatMessageRoleUser,
				Content:        mustMarshalText(t, "hello"),
				Visibility:     database.ChatMessageVisibilityBoth,
				ModelConfigID:  uuid.NullUUID{UUID: modelConfig.ID, Valid: true},
				CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
				ContentVersion: chatprompt.CurrentContentVersion,
			},
		},
	})
	require.NoError(t, err)
	listReads.Store(0)
	noWSPromptRows, err := db.GetChatMessagesForPromptByChatID(ctx, noWSChat.Chat.ID)
	require.NoError(t, err)
	noWSSetup, err := server.buildTurnSetup(ctx, generationPrepareInput{
		Chat:       noWSChat.Chat,
		Messages:   noWSChat.InitialMessages,
		PromptRows: noWSPromptRows,
	})
	require.NoError(t, err)
	t.Cleanup(noWSSetup.Close)
	require.Zero(t, listReads.Load(), "buildTurnSetup should not query chat_context_resources when no workspace is bound")
}

func TestTurnSetupSanitizePromptRowsMatchesCompactionUsage(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	var streamCalls atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		streamCalls.Add(1)
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("switched ok")...)
	})

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	anthropicProvider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic}, "anth-key")
	openAIProvider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
		Type:    database.AIProviderTypeOpenaiCompat,
		BaseUrl: openAIURL,
	}, "openai-key")
	anthModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "claude-sonnet-4-5",
		AIProviderID:         uuid.NullUUID{UUID: anthropicProvider.ID, Valid: true},
		OrganizationID:       org.ID,
		ContextLimit:         100,
		CompressionThreshold: 70,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})
	openAIModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "gpt-4o-mini",
		AIProviderID:         uuid.NullUUID{UUID: openAIProvider.ID, Valid: true},
		OrganizationID:       org.ID,
		ContextLimit:         100,
		CompressionThreshold: 70,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})

	// Previous assistant row on Anthropic contains only a provider-executed
	// tool call + result with usage above the compaction threshold.
	providerOnlyContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
		{
			Type:             codersdk.ChatMessagePartTypeToolCall,
			ToolCallID:       "srv-call-1",
			ToolName:         "web_search",
			Args:             json.RawMessage(`{"q":"test"}`),
			ProviderExecuted: true,
		},
		{
			Type:             codersdk.ChatMessagePartTypeToolResult,
			ToolCallID:       "srv-call-1",
			ToolName:         "web_search",
			Result:           json.RawMessage(`{"ok":true}`),
			ProviderExecuted: true,
		},
	})
	require.NoError(t, err)

	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: openAIModel.ID,
		Title:             "provider-switch-compaction-usage",
		ClientType:        database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{
			{
				Role:           database.ChatMessageRoleUser,
				Content:        mustMarshalText(t, "first"),
				Visibility:     database.ChatMessageVisibilityBoth,
				ModelConfigID:  uuid.NullUUID{UUID: anthModel.ID, Valid: true},
				CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
				ContentVersion: chatprompt.CurrentContentVersion,
			},
			{
				Role:           database.ChatMessageRoleAssistant,
				Content:        providerOnlyContent,
				Visibility:     database.ChatMessageVisibilityBoth,
				ModelConfigID:  uuid.NullUUID{UUID: anthModel.ID, Valid: true},
				InputTokens:    sql.NullInt64{Int64: 90, Valid: true},
				ContentVersion: chatprompt.CurrentContentVersion,
			},
			{
				Role:           database.ChatMessageRoleUser,
				Content:        mustMarshalText(t, "switch to openai"),
				Visibility:     database.ChatMessageVisibilityBoth,
				ModelConfigID:  uuid.NullUUID{UUID: openAIModel.ID, Valid: true},
				CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
				ContentVersion: chatprompt.CurrentContentVersion,
			},
		},
	})
	require.NoError(t, err)

	promptRows, err := db.GetChatMessagesForPromptByChatID(ctx, created.Chat.ID)
	require.NoError(t, err)
	// Raw promptRows carry the 90-token foreign provider-only row.
	require.Equal(t, int64(90), latestPromptUsage(promptRows).InputTokens)

	// Acquire the chat and drive StartGeneration through runGenerationStep:
	// sanitizing before the compaction decision drops the foreign row so
	// runGenerationStep generates an assistant reply instead of trying to
	// compact with zero post-sanitization usage (which would fail the turn).
	workerID := uuid.New()
	runnerID := uuid.New()
	machine := chatstate.NewChatMachine(db, ps, created.Chat.ID)
	acquired, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		_, err := tx.Acquire(chatstate.AcquireInput{
			Snapshot: snapshot,
			WorkerID: workerID,
			RunnerID: runnerID,
		})
		return err
	})
	require.NoError(t, err)

	server := newInternalTestServer(t, db, ps,
		withInternalTestServerTransportFactory(chattest.NewMockAIBridgeTransport(t, openAIURL)),
	)
	starter, err := newTaskStarter(server, chatWorkerOptions{
		Store:             db,
		Pubsub:            ps,
		Logger:            server.logger,
		Clock:             server.clock,
		MessagePartBuffer: server.messagePartBuffer,
	}, func(context.Context, runnerStateUpdate) {}, func(context.Context, runnerKey) {})
	require.NoError(t, err)
	debugTurn := newRunnerDebugTurn(server.logger)
	defer debugTurn.Finalize(ctx)

	_, err = starter.StartGeneration(ctx, chatWorkerTaskStartInput{
		ChatID:            acquired.ID,
		WorkerID:          workerID,
		RunnerID:          runnerID,
		HistoryVersion:    acquired.HistoryVersion,
		GenerationAttempt: acquired.GenerationAttempt,
		Status:            database.ChatStatusRunning,
		DebugTurn:         debugTurn,
	})
	require.NoError(t, err)
	require.Equal(t, int32(1), streamCalls.Load(), "runGenerationStep must generate instead of compacting on the dropped foreign row")

	after, err := db.GetChatByID(ctx, acquired.ID)
	require.NoError(t, err)
	require.Equal(t, database.ChatStatusRunning, after.Status)
	require.False(t, after.LastError.Valid, "turn must not fail with empty compaction summary")
}

type countingContextResourceStore struct {
	database.Store
	reads *atomic.Int32
}

func (s *countingContextResourceStore) ListChatContextResourcesByChatID(
	ctx context.Context,
	chatID uuid.UUID,
) ([]database.ChatContextResource, error) {
	s.reads.Add(1)
	return s.Store.ListChatContextResourcesByChatID(ctx, chatID)
}
