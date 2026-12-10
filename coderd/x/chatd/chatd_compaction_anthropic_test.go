package chatd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"

	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
)

func isCompactionPrompt(t *testing.T, req *chattest.AnthropicRequest) bool {
	t.Helper()
	return strings.Contains(anthropicRequestBody(t, *req), "You are performing a context compaction")
}

type anthropicTestEnv struct {
	ctx    context.Context
	db     database.Store
	ps     dbpubsub.Pubsub
	user   database.User
	org    database.Organization
	model  database.ChatModelConfig
	url    string
	reqs   *anthropicRequestRecorder
	server *chatd.Server
	ws     database.WorkspaceTable
	agent  database.WorkspaceAgent
	hasWS  bool
}

func newAnthropicTestEnv(
	t *testing.T,
	handler chattest.AnthropicHandler,
	modelMut func(database.Store, database.ChatModelConfig) database.ChatModelConfig,
	readFiles map[string]string,
	cfgMuts ...func(*chatd.Config),
) *anthropicTestEnv {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	reqs := newAnthropicRequestRecorder()
	url := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
		reqs.record(req)
		return handler(req)
	})
	user, org, model := seedAnthropicChatDependencies(t, db, url)
	if modelMut != nil {
		model = modelMut(db, model)
	}
	env := &anthropicTestEnv{ctx: ctx, db: db, ps: ps, user: user, org: org, model: model, url: url, reqs: reqs}
	muts := []func(*chatd.Config){func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url, chattest.WithPreservePath()))
	}}
	if len(readFiles) > 0 {
		ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
		env.ws, env.agent, env.hasWS = ws, ag, true
		mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		setupToolExecutionAgentConn(t, mc)
		for path, content := range readFiles {
			mc.EXPECT().ReadFileLines(gomock.Any(), path, int64(1), int64(0), gomock.Any()).
				Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: int64(len(content)), TotalLines: 1, LinesRead: 1, Content: content}, nil).Times(1)
		}
		muts = append(muts, func(cfg *chatd.Config) {
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, ag.ID, agentID)
				return mc, func() {}, nil
			}
		})
	}
	muts = append(muts, cfgMuts...)
	env.server = newActiveTestServer(t, db, ps, muts...)
	return env
}

func (e *anthropicTestEnv) create(t *testing.T, title, text string) database.Chat {
	t.Helper()
	opts := chatd.CreateOptions{
		OrganizationID: e.org.ID, OwnerID: e.user.ID, Title: title, ModelConfigID: e.model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)},
	}
	if e.hasWS {
		opts.WorkspaceID = uuid.NullUUID{UUID: e.ws.ID, Valid: true}
		opts.AgentID = uuid.NullUUID{UUID: e.agent.ID, Valid: true}
	}
	chat, err := e.server.CreateChat(e.ctx, opts)
	require.NoError(t, err)
	return chat
}

func (e *anthropicTestEnv) send(t *testing.T, chatID uuid.UUID, text string) {
	t.Helper()
	_, err := e.server.SendMessage(e.ctx, chatd.SendMessageOptions{
		ChatID: chatID, CreatedBy: e.user.ID, ModelConfigID: e.model.ID,
		Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
	})
	require.NoError(t, err)
}

func (e *anthropicTestEnv) allCompressed(t *testing.T, chatID uuid.UUID, cleared bool) compressedCompactionMessages {
	t.Helper()
	msgs := chatMessages(e.ctx, t, e.db, chatID)
	promptMsgs, err := e.db.GetChatMessagesForPromptByChatID(e.ctx, chatID)
	require.NoError(t, err)
	if cleared {
		return compressedChatClearedMessages(t, append(promptMsgs, msgs...))
	}
	return compressedChatSummarizedMessages(t, append(promptMsgs, msgs...))
}

func markChatErroredForTest(ctx context.Context, t *testing.T, db database.Store, ps dbpubsub.Pubsub, chatID uuid.UUID) database.Chat {
	t.Helper()
	_, err := chatstate.NewChatMachine(db, ps, chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishError(chatstate.FinishErrorInput{
			LastError: mustChatLastErrorRawMessage(t, codersdk.ChatError{
				Message: "input length exceeds the maximum allowed input length",
				Kind:    codersdk.ChatErrorKindGeneric,
			}),
		})
		return err
	})
	require.NoError(t, err)
	chat, err := db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	require.Equal(t, database.ChatStatusError, chat.Status)
	require.True(t, chat.LastError.Valid)
	return chat
}

func waitForFinishedDebugRun(t *testing.T, db database.Store, chatID uuid.UUID, kind string, wantSteps int) (database.ChatDebugRun, []database.ChatDebugStep) {
	t.Helper()
	debugCtx := testutil.Context(t, testutil.WaitLong)
	var found database.ChatDebugRun
	var foundSteps []database.ChatDebugStep
	testutil.Eventually(debugCtx, t, func(ctx context.Context) bool {
		runs, err := db.GetChatDebugRunsByChatID(ctx, database.GetChatDebugRunsByChatIDParams{ChatID: chatID, LimitVal: 100})
		if err != nil {
			return false
		}
		var matches []database.ChatDebugRun
		for _, r := range runs {
			if r.Kind == kind {
				matches = append(matches, r)
			}
		}
		if len(matches) != 1 || !matches[0].FinishedAt.Valid {
			return false
		}
		if wantSteps > 0 {
			steps, err := db.GetChatDebugStepsByRunID(ctx, matches[0].ID)
			if err != nil || len(steps) != wantSteps {
				return false
			}
			foundSteps = steps
		}
		found = matches[0]
		return true
	}, testutil.IntervalFast)
	return found, foundSteps
}

func TestActiveServer_AnthropicStreamAndConfig(t *testing.T) {
	t.Parallel()

	t.Run("PersistsMessageID", func(t *testing.T) {
		t.Parallel()
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			chunks := chattest.AnthropicTextChunks("answer")
			chunks[0].Message.ID = "msg_persisted"
			return chattest.AnthropicStreamingResponse(chunks...)
		}, nil, nil)
		chat := env.create(t, "msg-id", "hello")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		respIDs := map[database.ChatMessageRole]sql.NullString{}
		for _, m := range chatMessages(env.ctx, t, env.db, chat.ID) {
			respIDs[m.Role] = m.ProviderResponseID
		}
		require.Equal(t, sql.NullString{String: "msg_persisted", Valid: true}, respIDs[database.ChatMessageRoleAssistant])
		require.False(t, respIDs[database.ChatMessageRoleUser].Valid)
	})

	t.Run("UsageMatchesFinalDelta", func(t *testing.T) {
		t.Parallel()
		env := newAnthropicTestEnv(t, func(_ *chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{
				InputTokens: 200, OutputTokens: 75, CacheCreationInputTokens: 30, CacheReadInputTokens: 150,
			}, "cached response")...)
		}, nil, nil)
		chat := env.create(t, "usage-delta", "hello")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		msgs := chatMessages(env.ctx, t, env.db, chat.ID)
		last := msgs[len(msgs)-1]
		require.Equal(t, database.ChatMessageRoleAssistant, last.Role)
		require.Equal(t, sql.NullInt64{Int64: 200, Valid: true}, last.InputTokens)
		require.Equal(t, sql.NullInt64{Int64: 75, Valid: true}, last.OutputTokens)
		require.Equal(t, sql.NullInt64{Int64: 455, Valid: true}, last.TotalTokens)
		require.Equal(t, sql.NullInt64{Int64: 30, Valid: true}, last.CacheCreationTokens)
		require.Equal(t, sql.NullInt64{Int64: 150, Valid: true}, last.CacheReadTokens)
	})

	t.Run("PersistsPerRequestUsage", func(t *testing.T) {
		t.Parallel()
		env := newAnthropicTestEnv(t, func(_ *chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithMessageUsages(
				chattest.AnthropicUsage{InputTokens: 2, CacheReadInputTokens: 139956, CacheCreationInputTokens: 7770},
				chattest.AnthropicUsage{InputTokens: 4, CacheReadInputTokens: 287682, CacheCreationInputTokens: 15556, OutputTokens: 4996},
				"cached response",
			)...)
		}, nil, nil)
		chat := env.create(t, "per-req-usage", "hello")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		msgs := chatMessages(env.ctx, t, env.db, chat.ID)
		last := msgs[len(msgs)-1]
		require.Equal(t, sql.NullInt64{Int64: 139956, Valid: true}, last.CacheReadTokens)
		require.Equal(t, sql.NullInt64{Int64: 7770, Valid: true}, last.CacheCreationTokens)
		require.Equal(t, sql.NullInt64{Int64: 2, Valid: true}, last.InputTokens)
		require.Equal(t, sql.NullInt64{Int64: 4996, Valid: true}, last.OutputTokens)
		require.Equal(t, sql.NullInt64{Int64: 152724, Valid: true}, last.TotalTokens)
	})

	t.Run("ReasoningTimestamps", func(t *testing.T) {
		t.Parallel()
		env := newAnthropicTestEnv(t, func(_ *chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicReasoningTextChunks(
				[]chattest.AnthropicReasoningBlock{{Text: "first thought", Signature: "sig_1"}, {Text: "second thought", Signature: "sig_2"}},
				"answer",
			)...)
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return updateChatModelCallConfig(t, db, m, codersdk.ChatModelCallConfig{
				ProviderOptions: &codersdk.ChatModelProviderOptions{
					Anthropic: &codersdk.ChatModelAnthropicProviderOptions{
						SendReasoning: ptr.Ref(true),
						Thinking:      &codersdk.ChatModelAnthropicThinkingOptions{BudgetTokens: ptr.Ref(int64(1024))},
					},
				},
			})
		}, nil)
		chat := env.create(t, "reasoning-ts", "think")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		msgs := chatMessages(env.ctx, t, env.db, chat.ID)
		rp := reasoningPartsFromMessage(t, msgs[len(msgs)-1])
		require.Len(t, rp, 2)
		require.Equal(t, []string{"first thought", "second thought"}, []string{strings.TrimSpace(rp[0].Text), strings.TrimSpace(rp[1].Text)})
		for i := range rp {
			require.NotNil(t, rp[i].CreatedAt)
			require.NotNil(t, rp[i].CompletedAt)
			require.False(t, rp[i].CreatedAt.IsZero())
			require.False(t, rp[i].CompletedAt.Before(*rp[i].CreatedAt))
		}
		require.False(t, rp[1].CreatedAt.Before(*rp[0].CompletedAt))
	})

	for _, tt := range []struct {
		name, model, effort string
		wantThinking        []string
	}{
		{name: "ReasoningEffort/LegacyModelEffortHigh", model: "claude-haiku-4-5", effort: "high", wantThinking: []string{`"type":"enabled"`, `"budget_tokens":3276`}},
		{name: "ReasoningEffort/AdaptiveDefaultModelEffortNone", model: "claude-sonnet-5", effort: "none", wantThinking: []string{`"type":"disabled"`}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
				if !req.Stream {
					return chattest.AnthropicNonStreamingResponse("title")
				}
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
			}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
				m.Model = tt.model
				m = updateChatModelContextLimit(t, db, m)
				return updateChatModelCallConfig(t, db, m, codersdk.ChatModelCallConfig{
					MaxOutputTokens: ptr.Ref(int64(4096)),
					ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: &tt.effort, Max: &tt.effort},
				})
			}, nil)
			chat := env.create(t, "effort", "hello")
			waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			msgs := chatMessages(env.ctx, t, env.db, chat.ID)
			requireTextPart(t, msgs[len(msgs)-1], "done")
			genReqs := filterAnthropicStreamingRequests(env.reqs.all())
			require.Len(t, genReqs, 1)
			require.Equal(t, tt.model, genReqs[0].Model)
			require.Empty(t, string(genReqs[0].OutputConfig))
			for _, sub := range tt.wantThinking {
				require.Contains(t, string(genReqs[0].Thinking), sub)
			}
		})
	}

	for _, enabled := range []bool{true, false} {
		name := "Context1MBetaHeader/Unset"
		if enabled {
			name = "Context1MBetaHeader/Enabled"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
				if !req.Stream {
					return chattest.AnthropicNonStreamingResponse("title")
				}
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
			}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
				if !enabled {
					return m
				}
				return updateChatModelCallConfig(t, db, m, codersdk.ChatModelCallConfig{
					ProviderOptions: &codersdk.ChatModelProviderOptions{
						Anthropic: &codersdk.ChatModelAnthropicProviderOptions{Context1MEnabled: ptr.Ref(true)},
					},
				})
			}, nil)
			chat := env.create(t, "beta", "hello")
			waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			genReqs := filterAnthropicStreamingRequests(env.reqs.all())
			require.NotEmpty(t, genReqs)
			for _, req := range genReqs {
				if enabled {
					require.Equal(t, chatprovider.AnthropicBetaContext1M, req.Header.Get(chatprovider.HeaderAnthropicBeta))
				} else {
					require.Empty(t, req.Header.Get(chatprovider.HeaderAnthropicBeta))
				}
			}
		})
	}

	t.Run("BasicAssistantGenerationAndPromptPreparation", func(t *testing.T) {
		t.Parallel()
		env := newAnthropicTestEnv(t, func(_ *chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			m.ContextLimit = 4096
			return updateChatModelContextLimit(t, db, m)
		}, nil)
		chat := env.create(t, "prompt-prep", "hello")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		insertSystemTextMessage(env.ctx, t, env.db, chat.ID, "sys-2", env.model.ID)
		insertAssistantTextMessage(env.ctx, t, env.db, chat.ID, "working", env.model.ID)
		env.send(t, chat.ID, "continue")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)

		genReqs := filterAnthropicStreamingRequests(env.reqs.all())
		require.Len(t, genReqs, 2)
		rec := genReqs[1]
		require.Contains(t, string(rec.System), `"cache_control":{"type":"ephemeral"}`)
		require.Len(t, rec.Messages, 4)
		require.False(t, anthropicMessageHasEphemeralCacheControl(t, rec.Messages[0]))
		require.False(t, anthropicMessageHasEphemeralCacheControl(t, rec.Messages[1]))
		require.True(t, anthropicMessageHasEphemeralCacheControl(t, rec.Messages[2]))
		require.True(t, anthropicMessageHasEphemeralCacheControl(t, rec.Messages[3]))
		require.False(t, anthropicRequestContainsPromptSentinel(t, rec))
		toolNames := anthropicRequestToolNames(rec)
		require.Contains(t, toolNames, "read_file")
		require.Contains(t, toolNames, "write_file")
		msgs := chatMessages(env.ctx, t, env.db, chat.ID)
		last := msgs[len(msgs)-1]
		require.Equal(t, sql.NullInt64{Int64: 4096, Valid: true}, last.ContextLimit)
		requireTextPart(t, last, "done")
	})

	for _, tt := range []struct {
		name, modelID string
		wantCaching   bool
	}{
		{name: "OpenRouterPromptCaching/Claude", modelID: "anthropic/claude-haiku-4.5", wantCaching: true},
		{name: "OpenRouterPromptCaching/GPT", modelID: "openai/gpt-5-mini", wantCaching: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			db, ps := dbtestutil.NewDB(t)
			var mu sync.Mutex
			var streaming [][]byte
			openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse(`{"title":"caching"}`)
				}
				mu.Lock()
				streaming = append(streaming, req.RawBody)
				mu.Unlock()
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			})
			user := dbgen.User(t, db, database.User{})
			org := dbgen.Organization(t, db, database.Organization{})
			dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
			provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeOpenrouter}, func(p *database.InsertAIProviderParams) { p.BaseUrl = openAIURL })
			dbgen.AIProviderKey(t, db, database.AIProviderKey{ProviderID: provider.ID})
			model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: tt.modelID, IsDefault: true, AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true}, OrganizationID: org.ID})
			srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			})
			chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "hello")
			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
			_, err := srv.SendMessage(ctx, chatd.SendMessageOptions{
				ChatID: chat.ID, CreatedBy: user.ID, ModelConfigID: model.ID,
				Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
			})
			require.NoError(t, err)
			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

			mu.Lock()
			defer mu.Unlock()
			require.Len(t, streaming, 2)
			body := streaming[1]
			require.Equal(t, tt.modelID, gjson.GetBytes(body, "model").String())
			messages := gjson.GetBytes(body, "messages").Array()
			firstUser := slices.IndexFunc(messages, func(m gjson.Result) bool { return m.Get("role").String() == "user" })
			require.Positive(t, firstUser)
			require.Equal(t, "hello", messages[firstUser].Get("content").String())
			require.NotContains(t, messages[firstUser].Raw, "cache_control")
			last := messages[len(messages)-1]
			if !tt.wantCaching {
				require.NotContains(t, string(body), "cache_control")
				require.Equal(t, "continue", last.Get("content").String())
				return
			}
			for _, m := range messages[:firstUser-1] {
				require.NotContains(t, m.Raw, "cache_control")
			}
			sysParts := messages[firstUser-1].Get("content").Array()
			require.True(t, messages[firstUser-1].Get("content").IsArray())
			require.Equal(t, "ephemeral", sysParts[len(sysParts)-1].Get("cache_control.type").String())
			userParts := last.Get("content").Array()
			require.True(t, last.Get("content").IsArray())
			require.Equal(t, "continue", userParts[len(userParts)-1].Get("text").String())
			require.Equal(t, "ephemeral", userParts[len(userParts)-1].Get("cache_control.type").String())
		})
	}
}

func TestActiveServer_AnthropicProviderToolSanitization(t *testing.T) {
	t.Parallel()

	t.Run("DropsOrphanBeforeRequest", func(t *testing.T) {
		t.Parallel()
		env := newAnthropicTestEnv(t, func(_ *chattest.AnthropicRequest) chattest.AnthropicResponse {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
		}, nil, nil)
		chat := env.create(t, "orphan", "search for coder")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		insertOrphanProviderToolCall(env.ctx, t, env.db, chat.ID, env.model.ID)
		env.send(t, chat.ID, "continue")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		genReqs := filterAnthropicStreamingRequests(env.reqs.all())
		require.Len(t, genReqs, 2)
		body := anthropicRequestBody(t, genReqs[1])
		require.NotContains(t, body, "web_search")
		require.Contains(t, body, "partial")
		require.Contains(t, body, "continue")
		require.Contains(t, body, "redacted-payload")
	})

	for _, tc := range []struct {
		name, id string
		enabled  bool
		wants    []string
	}{
		{name: "PreRequestGuard/Enabled", id: "ws-allowed", enabled: true, wants: []string{"ws-allowed", "web_search"}},
		{name: "PreRequestGuard/Disabled", id: "ws-disabled", enabled: false, wants: []string{"ws-disabled", "web_search", "tc-1", "file"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newAnthropicTestEnv(t, func(_ *chattest.AnthropicRequest) chattest.AnthropicResponse {
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
			}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
				if !tc.enabled {
					return m
				}
				return enableAnthropicWebSearchForTest(t, db, m)
			}, nil)
			chat := env.create(t, "guard", "search")
			waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			insertProviderToolPairMessageWithLocalTool(env.ctx, t, env.db, chat.ID, env.model.ID, tc.id)
			env.send(t, chat.ID, "continue")
			waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			genReqs := filterAnthropicStreamingRequests(env.reqs.all())
			require.Len(t, genReqs, 2)
			body := anthropicRequestBody(t, genReqs[1])
			for _, w := range tc.wants {
				require.Contains(t, body, w)
			}
		})
	}

	for _, tt := range []struct {
		toolName  string
		toolInput json.RawMessage
	}{
		{"web_search", json.RawMessage(`{"query":"coder"}`)},
		{"code_execution", json.RawMessage(`{"code":"print(1)"}`)},
	} {
		t.Run("DropsUnpairedBeforePersist/"+tt.toolName, func(t *testing.T) {
			t.Parallel()
			var count atomic.Int32
			env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
				if !req.Stream {
					return chattest.AnthropicNonStreamingResponse("title")
				}
				if count.Add(1) == 1 {
					return chattest.AnthropicStreamingResponse(anthropicServerToolUseChunks("pt-1", tt.toolName, tt.toolInput, "tool_use")...)
				}
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("after")...)
			}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
				return enableAnthropicWebSearchForTest(t, db, m)
			}, nil)
			chat := env.create(t, "unpaired", "run provider tool")
			waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			require.Len(t, filterAnthropicStreamingRequests(env.reqs.all()), 1)
			msgs := chatMessages(env.ctx, t, env.db, chat.ID)
			require.Equal(t, database.ChatMessageRoleUser, msgs[len(msgs)-1].Role)
			require.False(t, toolPartExists(chatToolParts(env.ctx, t, env.db, chat.ID), tt.toolName))
		})
	}

	for _, noResults := range []bool{false, true} {
		name := "KeepsPairedWebSearch/WithResults"
		if noResults {
			name = "KeepsPairedWebSearch/NoResults"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			chunks := anthropicWebSearchPairChunks("ws-1", `{"query":"coder"}`, "search done", "end_turn")
			if noResults {
				for i := range chunks {
					if chunks[i].ContentBlock.Type == "web_search_tool_result" {
						chunks[i].ContentBlock.Content = []map[string]any{}
					}
				}
			}
			env := newAnthropicTestEnv(t, func(_ *chattest.AnthropicRequest) chattest.AnthropicResponse {
				return chattest.AnthropicStreamingResponse(chunks...)
			}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
				return enableAnthropicWebSearchForTest(t, db, m)
			}, nil)
			chat := env.create(t, "paired-ws", "search for coder")
			waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			require.Len(t, filterAnthropicStreamingRequests(env.reqs.all()), 1)
			parts := chatToolParts(env.ctx, t, env.db, chat.ID)
			tc := requireToolCallPart(t, parts, "web_search")
			tr := requireToolResultPart(t, parts, "web_search")
			require.Equal(t, "ws-1", tc.ToolCallID)
			require.True(t, tc.ProviderExecuted)
			require.Equal(t, "ws-1", tr.ToolCallID)
			require.True(t, tr.ProviderExecuted)
			require.NotEmpty(t, tr.ProviderMetadata)
			msgs := chatMessages(env.ctx, t, env.db, chat.ID)
			requireTextPart(t, msgs[len(msgs)-1], "search done")
		})
	}

	t.Run("WebSearchFollowUpHasNoSyntheticCancellation", func(t *testing.T) {
		t.Parallel()
		var count atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if count.Add(1) == 1 {
				return chattest.AnthropicStreamingResponse(anthropicWebSearchPairChunks("srvtoolu_ws1", `{"query":"coder"}`, "search done", "end_turn")...)
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("follow-up done")...)
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return enableAnthropicWebSearchForTest(t, db, m)
		}, nil)
		chat := env.create(t, "ws-followup", "search for coder")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		_, err := env.server.SendMessage(env.ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, CreatedBy: env.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("thanks, tell me more")},
		})
		require.NoError(t, err)
		testutil.Eventually(env.ctx, t, func(context.Context) bool { return count.Load() >= 2 }, testutil.IntervalFast)
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		for _, msg := range chatMessages(env.ctx, t, env.db, chat.ID) {
			if msg.Role != database.ChatMessageRoleTool {
				continue
			}
			parts, err := chatprompt.ParseContent(msg)
			require.NoError(t, err)
			for _, p := range parts {
				if p.Type == codersdk.ChatMessagePartTypeToolResult {
					require.NotEqual(t, "srvtoolu_ws1", p.ToolCallID)
				}
			}
		}
	})

	t.Run("SanitizesWebSearchBeforeContinuation", func(t *testing.T) {
		t.Parallel()
		var count atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if count.Add(1) == 1 {
				chunks := anthropicServerToolUseChunks("ws-1", "web_search", json.RawMessage(`{"query":"coder"}`), "tool_use")
				chunks = append(chunks[:len(chunks)-2], anthropicToolUseChunksWithoutMessageEnvelope(1, "tc-1", "read_file", `{"path":"main.go"}`)...)
				chunks = append(chunks,
					chattest.AnthropicChunk{Type: "message_delta", StopReason: "tool_use", Usage: chattest.AnthropicUsage{InputTokens: 10, OutputTokens: 5}},
					chattest.AnthropicChunk{Type: "message_stop"},
				)
				return chattest.AnthropicStreamingResponse(chunks...)
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return enableAnthropicWebSearchForTest(t, db, m)
		}, map[string]string{"main.go": "package main"})
		chat := env.create(t, "ws-continuation", "search and read")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		genReqs := filterAnthropicStreamingRequests(env.reqs.all())
		require.Len(t, genReqs, 2)
		body := anthropicRequestBody(t, genReqs[1])
		require.NotContains(t, body, "server_tool_use")
		require.NotContains(t, body, "web_search_tool_result")
		require.NotContains(t, body, "ws-1")
		require.Contains(t, body, "tc-1")
		require.Contains(t, body, "package main")
		parts := chatToolParts(env.ctx, t, env.db, chat.ID)
		require.False(t, toolPartExists(parts, "web_search"))
		require.Equal(t, "tc-1", requireToolCallPart(t, parts, "read_file").ToolCallID)
		require.Equal(t, "tc-1", requireToolResultPart(t, parts, "read_file").ToolCallID)
	})
}

func TestActiveServer_Compaction(t *testing.T) {
	t.Parallel()
	const compactionSummary = "summary text for compaction"

	t.Run("CommitsSummaryRecordsMetricAndSpanAndContinues", func(t *testing.T) {
		t.Parallel()
		reg := prometheus.NewRegistry()
		tp, spans := newRecordingTracerProvider(t)
		var streamCount atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			body := anthropicRequestBody(t, *req)
			if strings.Contains(body, "You are performing a context compaction") {
				require.Contains(t, body, "read_file")
				require.Contains(t, body, "package main")
				return anthropicCompactionResponse(t, req, compactionSummary)
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if streamCount.Add(1) == 1 {
				return highUsageReadFileResponse("/tmp/a.txt")
			}
			require.Contains(t, body, compactionSummary)
			require.Contains(t, body, "The following is a summary of the earlier conversation")
			require.Contains(t, body, `"role":"user"`)
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 20, OutputTokens: 5}, "continued after compaction")...)
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return updateChatModelCompressionThreshold(t, db, m, 100, 70)
		}, map[string]string{"/tmp/a.txt": "1\tpackage main"}, func(cfg *chatd.Config) {
			cfg.PrometheusRegistry = reg
			cfg.TracerProvider = tp
		})
		chat := env.create(t, "compaction-continues", "read the file and continue")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.False(t, chat.WorkerID.Valid)
		require.False(t, chat.RunnerID.Valid)
		require.Equal(t, int32(2), streamCount.Load())

		comp := env.allCompressed(t, chat.ID, false)
		require.Len(t, comp.summaries, 1)
		require.Len(t, comp.calls, 1)
		require.Len(t, comp.results, 1)
		require.Equal(t, database.ChatMessageRoleUser, comp.summaries[0].Role)
		require.Equal(t, database.ChatMessageVisibilityModel, comp.summaries[0].Visibility)
		summaryText := messageText(t, comp.summaries[0])
		require.Contains(t, summaryText, compactionSummary)
		callPart := singlePartOfType(t, comp.calls[0], codersdk.ChatMessagePartTypeToolCall)
		resPart := singlePartOfType(t, comp.results[0], codersdk.ChatMessagePartTypeToolResult)
		require.Equal(t, callPart.ToolCallID, resPart.ToolCallID)
		require.Equal(t, "chat_summarized", resPart.ToolName)
		require.JSONEq(t, fmt.Sprintf(`{"summary":"summary text for compaction","source":"automatic","threshold_percent":70,"usage_percent":80,"context_tokens":80,"context_limit_tokens":100,"estimated_context_tokens":%d,"trigger_context_limit_tokens":100}`, (len(summaryText)+2)/3), string(resPart.Result))
		for _, m := range []database.ChatMessage{comp.summaries[0], comp.calls[0], comp.results[0]} {
			require.False(t, m.InputTokens.Valid)
			require.False(t, m.OutputTokens.Valid)
		}
		msgs := chatMessages(env.ctx, t, env.db, chat.ID)
		requireTextPart(t, msgs[len(msgs)-1], "continued after compaction")
		requireChatdMetricCounter(t, reg, "coderd_chatd_compaction_total", 1, map[string]string{
			"provider": "anthropic", "model": "claude-sonnet-4-20250514", "result": "success",
		})
		requireCompactionSpan(t, spans, "claude-sonnet-4-20250514", chatloop.CompactionSourceAutomatic)
	})

	t.Run("RoutingPreservesAPIKeyAfterCompaction", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var streamCount atomic.Int32
		anthropicURL := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				return anthropicCompactionResponse(t, req, "summary text for AI Gateway compaction")
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("AI Gateway Compaction")
			}
			if streamCount.Add(1) == 1 {
				return highUsageReadFileResponse("/tmp/a.txt")
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 20, OutputTokens: 5}, "continued")...)
		})
		factory := chattest.NewMockAIBridgeTransport(t, anthropicURL, chattest.WithPreservePath())
		user, org, model := seedAnthropicChatDependencies(t, db, anthropicURL)
		model = updateChatModelCompressionThreshold(t, db, model, 100, 70)
		provider, err := db.GetAIProviderByID(ctx, model.AIProviderID.UUID)
		require.NoError(t, err)
		_, err = db.UpsertUserAIProviderKey(ctx, database.UpsertUserAIProviderKeyParams{ID: uuid.New(), UserID: user.ID, AIProviderID: provider.ID, APIKey: "sk-user-aibridge"})
		require.NoError(t, err)
		ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
		mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		setupToolExecutionAgentConn(t, mc)
		mc.EXPECT().ReadFileLines(gomock.Any(), "/tmp/a.txt", int64(1), int64(0), gomock.Any()).Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 12, TotalLines: 1, LinesRead: 1, Content: "1\tpackage main"}, nil).Times(1)

		creator := newTestServer(t, db, ps, uuid.New())
		chat, err := creator.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "aigateway-compaction", ModelConfigID: model.ID,
			WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: ag.ID, Valid: true},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("trigger compaction")},
		})
		require.NoError(t, err)
		ctxContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{{
			Type: codersdk.ChatMessagePartTypeContextFile, ContextFileAgentID: uuid.NullUUID{UUID: ag.ID, Valid: true},
			ContextFilePath: "/home/coder/project/AGENTS.md", ContextFileContent: "# Project instructions", ContextFileOS: "linux", ContextFileDirectory: "/home/coder/project",
		}})
		require.NoError(t, err)
		_, err = db.InsertChatMessages(ctx, singleChatMessageInsertParams(chat.ID, database.ChatMessageRoleUser, ctxContent, model.ID, user.ID))
		require.NoError(t, err)

		_ = newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(factory)
			cfg.AllowBYOK, cfg.AllowBYOKSet = true, true
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, ag.ID, agentID)
				return mc, func() {}, nil
			}
		})
		got := waitForTerminalChat(ctx, t, db, chat.ID)
		require.Equal(t, database.ChatStatusWaiting, got.Status)
		gatewayKey, err := db.GetChatGatewayAPIKey(ctx, database.GetChatGatewayAPIKeyParams{UserID: user.ID, TokenName: chatd.GatewayTokenName(user.ID)})
		require.NoError(t, err)
		promptMsgs, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		require.Len(t, compressedChatSummarizedMessages(t, append(promptMsgs, chatMessages(ctx, t, db, chat.ID)...)).summaries, 1)
		reqs := factory.RequestsSnapshot()
		require.NotEmpty(t, reqs)
		for _, req := range reqs {
			require.Equal(t, provider.Name, req.ProviderName)
			require.Equal(t, aibridge.SourceAgents, req.Source)
			require.Equal(t, gatewayKey.ID, req.APIKeyID)
			require.Equal(t, "sk-user-aibridge", req.Request.Header.Get("X-Api-Key"))
			require.Equal(t, "delegated", req.Request.Header.Get(aibridge.HeaderCoderToken))
		}
	})

	t.Run("DoesNotCompactWhenHighUsageFinishesTurn", func(t *testing.T) {
		t.Parallel()
		var streamCount, compCount atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				compCount.Add(1)
				return anthropicCompactionResponse(t, req, compactionSummary)
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			streamCount.Add(1)
			return highUsageTextResponse("done without compaction")
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return updateChatModelCompressionThreshold(t, db, m, 100, 70)
		}, nil)
		chat := env.create(t, "no-compact-finish", "finish with high usage")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(1), streamCount.Load())
		require.Zero(t, compCount.Load())
		msgs := chatMessages(env.ctx, t, env.db, chat.ID)
		for _, m := range msgs {
			require.False(t, m.Compressed)
		}
		requireTextPart(t, msgs[len(msgs)-1], "done without compaction")
	})

	t.Run("NextMessageFailsWhenContinuationStayedOverLimit", func(t *testing.T) {
		t.Parallel()
		logSink := testutil.NewFakeSink(t)
		reg := prometheus.NewRegistry()
		var streamCount atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				return anthropicCompactionResponse(t, req, compactionSummary)
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if streamCount.Add(1) == 1 {
				return highUsageReadFileResponse("/tmp/a.txt")
			}
			return highUsageTextResponse("still too large")
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return updateChatModelCompressionThreshold(t, db, m, 100, 70)
		}, map[string]string{"/tmp/a.txt": "1\tpackage main"}, func(cfg *chatd.Config) {
			cfg.Logger = logSink.Logger()
			cfg.PrometheusRegistry = reg
		})
		chat := env.create(t, "over-limit", "read and stay large")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(2), streamCount.Load())
		env.send(t, chat.ID, "continue")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusError)
		require.Equal(t, "Conversation compaction could not reduce the history below your compaction threshold. Raise the compaction threshold in settings, or start a new conversation.", chatLastErrorMessage(chat.LastError))
		require.Equal(t, int32(2), streamCount.Load())
		requireChatdMetricCounter(t, reg, "coderd_chatd_compaction_total", 1, map[string]string{
			"provider": "anthropic", "model": "claude-sonnet-4-20250514", "result": "error",
		})
		testutil.Eventually(env.ctx, t, func(context.Context) bool {
			return len(logSink.Entries(func(e slog.SinkEntry) bool {
				v, ok := sinkFieldValue(e.Fields, "error")
				return e.Level == slog.LevelWarn && e.Message == "chat generation failed" && ok && strings.Contains(fmt.Sprintf("%v", v), "compaction left the chat above the compaction limit")
			})) > 0
		}, testutil.IntervalFast)
	})
}

func TestActiveServer_ManualCompactionAndClear(t *testing.T) {
	t.Parallel()
	const compactionSummary = "manual compaction summary"
	const clearSentinel = "Previous conversation context was cleared by the user."

	t.Run("ManualCompaction/BelowThreshold", func(t *testing.T) {
		t.Parallel()
		var streamCount, compCount atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				compCount.Add(1)
				require.Contains(t, anthropicRequestBody(t, *req), "hello from the user")
				require.True(t, anthropicMessageHasEphemeralCacheControl(t, req.Messages[len(req.Messages)-1]))
				return anthropicCompactionResponse(t, req, compactionSummary)
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			streamCount.Add(1)
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 10, OutputTokens: 5}, "assistant answer")...)
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return updateChatModelCompressionThreshold(t, db, m, 100, 70)
		}, nil)
		chat := env.create(t, "manual-compact", "hello from the user")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		preCount := len(chatMessages(env.ctx, t, env.db, chat.ID))

		compacted, err := env.server.CompactChat(env.ctx, chat)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusRunning, compacted.Status)
		require.True(t, compacted.CompactionRequestedAt.Valid)
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.False(t, chat.CompactionRequestedAt.Valid)
		require.Equal(t, int32(1), compCount.Load())
		require.Equal(t, int32(1), streamCount.Load())
		require.Len(t, chatMessages(env.ctx, t, env.db, chat.ID), preCount+2)
		comp := env.allCompressed(t, chat.ID, false)
		require.Len(t, comp.summaries, 1)
		var res map[string]any
		require.NoError(t, json.Unmarshal(singlePartOfType(t, comp.results[0], codersdk.ChatMessagePartTypeToolResult).Result, &res))
		require.Equal(t, "manual", res["source"])
		require.Equal(t, compactionSummary, res["summary"])

		_, err = env.server.CompactChat(env.ctx, chat)
		require.ErrorIs(t, err, chatd.ErrNothingToCompact)
		env.send(t, chat.ID, "continue after manual compaction")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(2), streamCount.Load())
	})

	t.Run("ManualCompaction/KeepsOutputCap", func(t *testing.T) {
		t.Parallel()
		const maxOut = int64(128_000)
		var mu sync.Mutex
		var maxTokensSeen []int
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				mu.Lock()
				maxTokensSeen = append(maxTokensSeen, req.MaxTokens)
				mu.Unlock()
				return anthropicCompactionResponse(t, req, compactionSummary)
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			mu.Lock()
			maxTokensSeen = append(maxTokensSeen, req.MaxTokens)
			mu.Unlock()
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 10, OutputTokens: 5}, "answer")...)
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			m = updateChatModelCompressionThreshold(t, db, m, 1_000_000, 80)
			return updateChatModelCallConfig(t, db, m, codersdk.ChatModelCallConfig{MaxOutputTokens: ptr.Ref(maxOut)})
		}, nil)
		chat := env.create(t, "cap", "hello")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		_, err := env.server.CompactChat(env.ctx, chat)
		require.NoError(t, err)
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.False(t, chat.CompactionRequestedAt.Valid)
		mu.Lock()
		require.Equal(t, []int{int(maxOut), int(maxOut)}, maxTokensSeen)
		mu.Unlock()
	})

	t.Run("ManualCompaction/ErroredChatAndToollessRetry", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		var toolCounts []int
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				mu.Lock()
				toolCounts = append(toolCounts, len(req.Tools))
				mu.Unlock()
				if len(req.Tools) > 0 {
					return chattest.AnthropicResponse{Error: &chattest.ErrorResponse{
						StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "prompt is too long: 20000 tokens > 16385 maximum",
					}}
				}
				return anthropicCompactionResponse(t, req, compactionSummary)
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("answer")...)
		}, nil, nil)
		chat := env.create(t, "err-retry", "hello")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		chat = markChatErroredForTest(env.ctx, t, env.db, env.ps, chat.ID)
		compacted, err := env.server.CompactChat(env.ctx, chat)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusRunning, compacted.Status)
		require.False(t, compacted.LastError.Valid)
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.False(t, chat.LastError.Valid)
		mu.Lock()
		require.Len(t, toolCounts, 2)
		require.Positive(t, toolCounts[0])
		require.Zero(t, toolCounts[1])
		mu.Unlock()
		require.Len(t, env.allCompressed(t, chat.ID, false).summaries, 1)
	})

	t.Run("ManualClear/ClearsSynchronouslyAndFreshPrompt", func(t *testing.T) {
		t.Parallel()
		var streamCount atomic.Int32
		var secondBody atomic.Value
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if streamCount.Add(1) == 2 {
				secondBody.Store(anthropicRequestBody(t, *req))
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("assistant answer")...)
		}, nil, nil)
		chat := env.create(t, "clear-sync", "hello from the user")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		preCount := len(chatMessages(env.ctx, t, env.db, chat.ID))

		cleared, err := env.server.ClearChat(env.ctx, chat)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, cleared.Status)
		require.Equal(t, int32(1), streamCount.Load())
		require.Len(t, chatMessages(env.ctx, t, env.db, chat.ID), preCount+2)
		comp := env.allCompressed(t, chat.ID, true)
		require.Len(t, comp.summaries, 1)
		require.Equal(t, clearSentinel, messageText(t, comp.summaries[0]))
		resPart := singlePartOfType(t, comp.results[0], codersdk.ChatMessagePartTypeToolResult)
		require.Equal(t, "chat_cleared", resPart.ToolName)
		var res map[string]any
		require.NoError(t, json.Unmarshal(resPart.Result, &res))
		require.Equal(t, "manual", res["source"])

		_, err = env.server.ClearChat(env.ctx, chat)
		require.ErrorIs(t, err, chatd.ErrNothingToClear)
		_, err = env.server.CompactChat(env.ctx, chat)
		require.ErrorIs(t, err, chatd.ErrNothingToCompact)

		env.send(t, chat.ID, "continue after clear")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		body, _ := secondBody.Load().(string)
		require.Contains(t, body, clearSentinel)
		require.Contains(t, body, "continue after clear")
		require.NotContains(t, body, "hello from the user")
		require.NotContains(t, body, "assistant answer")
		_, err = env.server.ClearChat(env.ctx, chat)
		require.NoError(t, err)
	})

	t.Run("ManualClear/ErroredAndStaleUsageAndCompactionBoundary", func(t *testing.T) {
		t.Parallel()
		var streamCount, compCount atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				compCount.Add(1)
				return anthropicCompactionResponse(t, req, "compaction summary")
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			usage := chattest.AnthropicUsage{InputTokens: 90, OutputTokens: 5}
			if streamCount.Add(1) > 1 {
				usage = chattest.AnthropicUsage{InputTokens: 10, OutputTokens: 5}
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(usage, "answer")...)
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return updateChatModelCompressionThreshold(t, db, m, 100, 70)
		}, nil)
		chat := env.create(t, "clear-edges", "hello")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		chat = markChatErroredForTest(env.ctx, t, env.db, env.ps, chat.ID)
		cleared, err := env.server.ClearChat(env.ctx, chat)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, cleared.Status)
		require.False(t, cleared.LastError.Valid)

		env.send(t, chat.ID, "continue after clear")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.Zero(t, compCount.Load())

		_, err = env.server.CompactChat(env.ctx, chat)
		require.NoError(t, err)
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		_, err = env.server.ClearChat(env.ctx, chat)
		require.ErrorIs(t, err, chatd.ErrNothingToClear)
		env.send(t, chat.ID, "continue after compaction")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		_, err = env.server.ClearChat(env.ctx, chat)
		require.NoError(t, err)
	})

	t.Run("BusyChatRejectsManualCompactAndClear", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		releaseOnce := sync.OnceFunc(func() { close(release) })
		started := make(chan struct{}, 1)
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
		}, nil, nil)
		t.Cleanup(releaseOnce)
		chat := env.create(t, "busy", "stay busy")
		testutil.TryReceive(env.ctx, t, started)
		_, err := env.server.CompactChat(env.ctx, chat)
		require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
		_, err = env.server.ClearChat(env.ctx, chat)
		require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
		releaseOnce()
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
	})
}

func TestActiveServer_CompactionModelOverride(t *testing.T) {
	t.Parallel()
	const (
		compactionSummary = "summary text for compaction"
		chatModelName     = "claude-sonnet-4-20250514"
		overrideModelName = "claude-3-5-haiku-latest"
		thresholdPercent  = int32(70)
	)
	seedOverride := func(ctx context.Context, t *testing.T, db database.Store, chatModel database.ChatModelConfig, modelName, effort string, contextLimit int64) database.ChatModelConfig {
		t.Helper()
		m := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: modelName, AIProviderID: chatModel.AIProviderID, ContextLimit: contextLimit, OrganizationID: chatModel.OrganizationID})
		m = updateChatModelCallConfig(t, db, m, codersdk.ChatModelCallConfig{ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: &effort, Max: &effort}})
		require.NoError(t, db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
			OrganizationID: m.OrganizationID, Context: string(codersdk.ChatModelOverrideContextCompaction), ModelConfigID: m.ID,
		}))
		return m
	}

	for _, tc := range []struct {
		name, overrideModel, effort string
		keepsTools                  bool
		assertSummary               func(*testing.T, *chattest.AnthropicRequest)
	}{
		{
			name: "pre-thinking", overrideModel: overrideModelName, effort: "high",
			assertSummary: func(t *testing.T, req *chattest.AnthropicRequest) {
				require.Empty(t, string(req.OutputConfig))
				require.Empty(t, string(req.Thinking))
			},
		},
		{
			name: "legacy-budget", overrideModel: "claude-haiku-4-5", effort: "high",
			assertSummary: func(t *testing.T, req *chattest.AnthropicRequest) {
				require.Empty(t, string(req.OutputConfig))
				require.Contains(t, string(req.Thinking), `"type":"enabled"`)
				require.Contains(t, string(req.Thinking), fmt.Sprintf(`"budget_tokens":%d`, int64(float64(req.MaxTokens)*0.8)))
			},
		},
		{
			name: "adaptive", overrideModel: "claude-sonnet-4-6", effort: "low",
			assertSummary: func(t *testing.T, req *chattest.AnthropicRequest) {
				require.Contains(t, string(req.OutputConfig), `"effort":"low"`)
				require.Contains(t, string(req.Thinking), `"type":"adaptive"`)
			},
		},
		{
			name: "same-as-chat-model", overrideModel: chatModelName, effort: "low", keepsTools: true,
			assertSummary: func(*testing.T, *chattest.AnthropicRequest) {},
		},
	} {
		t.Run("Routing/"+tc.name, func(t *testing.T) {
			t.Parallel()
			reg := prometheus.NewRegistry()
			tp, spans := newRecordingTracerProvider(t)
			var streamCount atomic.Int32
			var overrideModel database.ChatModelConfig
			env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
				if isCompactionPrompt(t, req) {
					require.Equal(t, tc.overrideModel, req.Model)
					if tc.keepsTools {
						require.NotEmpty(t, req.Tools)
					} else {
						require.Empty(t, req.Tools)
					}
					tc.assertSummary(t, req)
					return anthropicCompactionResponse(t, req, compactionSummary)
				}
				if !req.Stream {
					return chattest.AnthropicNonStreamingResponse("title")
				}
				require.Equal(t, chatModelName, req.Model)
				if streamCount.Add(1) == 1 {
					return readFileResponseWithInputTokens("/tmp/a.txt", 80_000)
				}
				require.Empty(t, string(req.OutputConfig))
				require.Empty(t, string(req.Thinking))
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 20, OutputTokens: 5}, "continued")...)
			}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
				m = updateChatModelCompressionThreshold(t, db, m, 100_000, thresholdPercent)
				overrideModel = seedOverride(testutil.Context(t, testutil.WaitLong), t, db, m, tc.overrideModel, tc.effort, 1_000_000)
				return m
			}, map[string]string{"/tmp/a.txt": "1\tpackage main"}, func(cfg *chatd.Config) {
				cfg.PrometheusRegistry = reg
				cfg.TracerProvider = tp
				cfg.AlwaysEnableDebugLogs = true
			})
			chat := env.create(t, "override", "read and continue")
			waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			require.Len(t, env.allCompressed(t, chat.ID, false).summaries, 1)
			requireChatdMetricCounter(t, reg, "coderd_chatd_compaction_total", 1, map[string]string{
				"provider": "anthropic", "model": tc.overrideModel, "result": "success",
			})
			requireCompactionSpan(t, spans, tc.overrideModel, chatloop.CompactionSourceAutomatic)
			require.NoError(t, env.server.Close())
			run, _ := waitForFinishedDebugRun(t, env.db, chat.ID, string(chatdebug.KindCompaction), 0)
			require.Equal(t, sql.NullString{String: "anthropic", Valid: true}, run.Provider)
			require.Equal(t, sql.NullString{String: tc.overrideModel, Valid: true}, run.Model)
			require.Equal(t, uuid.NullUUID{UUID: overrideModel.ID, Valid: true}, run.ModelConfigID)
			require.Equal(t, string(chatdebug.StatusCompleted), run.Status)
		})
	}

	t.Run("TriggersAt80PercentOfOverrideWindowAndUserThreshold100DoesNotDisable", func(t *testing.T) {
		t.Parallel()
		for _, userDisabled := range []bool{false, true} {
			name := "OverrideIgnoresOwnThreshold"
			if userDisabled {
				name = "UserThreshold100"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				var streamCount atomic.Int32
				env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
					if isCompactionPrompt(t, req) {
						require.Equal(t, overrideModelName, req.Model)
						return anthropicCompactionResponse(t, req, compactionSummary)
					}
					if !req.Stream {
						return chattest.AnthropicNonStreamingResponse("title")
					}
					if streamCount.Add(1) == 1 {
						return highUsageReadFileResponse("/tmp/a.txt")
					}
					return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 20, OutputTokens: 5}, "continued")...)
				}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
					ctx := testutil.Context(t, testutil.WaitLong)
					if userDisabled {
						m = updateChatModelCompressionThreshold(t, db, m, 1_000, thresholdPercent)
						seedOverride(ctx, t, db, m, overrideModelName, "high", 100)
					} else {
						m = updateChatModelCompressionThreshold(t, db, m, 1_000, 90)
						ov := seedOverride(ctx, t, db, m, overrideModelName, "high", 100)
						updateChatModelCompressionThreshold(t, db, ov, 100, 100)
					}
					return m
				}, map[string]string{"/tmp/a.txt": "1\tpackage main"})
				if userDisabled {
					_, err := env.db.UpdateUserChatCompactionThreshold(env.ctx, database.UpdateUserChatCompactionThresholdParams{
						UserID: env.user.ID, Key: codersdk.CompactionThresholdKey(env.model.ID), ThresholdPercent: 100,
					})
					require.NoError(t, err)
				}
				chat := env.create(t, name, "read")
				waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
				comp := env.allCompressed(t, chat.ID, false)
				require.Len(t, comp.summaries, 1)
				var rec chatloop.CompactionToolResult
				require.NoError(t, json.Unmarshal(singlePartOfType(t, comp.results[0], codersdk.ChatMessagePartTypeToolResult).Result, &rec))
				require.Equal(t, int64(1_000), rec.ContextLimitTokens)
				require.Equal(t, int64(100), rec.TriggerContextLimitTokens)
			})
		}
	})

	for _, tc := range []struct {
		name          string
		manual        bool
		promptTokens  int
		chatThreshold int32
		overrideLimit int64
	}{
		{name: "SummaryCap/Automatic", promptTokens: 170_000, chatThreshold: 10, overrideLimit: 200_000},
		{name: "SummaryCap/Manual", manual: true, promptTokens: 140_000, chatThreshold: 15, overrideLimit: 200_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var streamCount atomic.Int32
			var summaryMax atomic.Int64
			var files map[string]string
			if !tc.manual {
				files = map[string]string{"/tmp/a.txt": "1\tpackage main"}
			}
			env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
				if isCompactionPrompt(t, req) {
					require.Equal(t, overrideModelName, req.Model)
					summaryMax.Store(int64(req.MaxTokens))
					return anthropicCompactionResponse(t, req, compactionSummary)
				}
				if !req.Stream {
					return chattest.AnthropicNonStreamingResponse("title")
				}
				if tc.manual {
					return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: tc.promptTokens, OutputTokens: 5}, "answer")...)
				}
				if streamCount.Add(1) == 1 {
					return readFileResponseWithInputTokens("/tmp/a.txt", tc.promptTokens)
				}
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 20, OutputTokens: 5}, "continued")...)
			}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
				m = updateChatModelCompressionThreshold(t, db, m, 1_000_000, tc.chatThreshold)
				seedOverride(testutil.Context(t, testutil.WaitLong), t, db, m, overrideModelName, "high", tc.overrideLimit)
				return m
			}, files)
			chat := env.create(t, tc.name, "go")
			chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			if tc.manual {
				require.Zero(t, summaryMax.Load())
				_, err := env.server.CompactChat(env.ctx, chat)
				require.NoError(t, err)
				waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			}
			require.Positive(t, summaryMax.Load())
			require.LessOrEqual(t, int64(tc.promptTokens)+summaryMax.Load(), tc.overrideLimit)
		})
	}

	const (
		chatOverLimit     = "Conversation compaction could not reduce the history below your compaction threshold. Raise the compaction threshold in settings, or start a new conversation."
		overrideOverLimit = "Conversation compaction could not reduce the history below 80% of the organization override's context window. Start a new conversation, or ask an administrator to choose an override model with a larger context window."
		bothOverLimit     = "Conversation compaction could not reduce the history below your compaction threshold or 80% of the organization override's context window. Start a new conversation, or raise your compaction threshold in settings and ask an administrator to choose an override model with a larger context window."
	)
	for _, tc := range []struct {
		name                     string
		chatLimit, overrideLimit int64
		wantMessage              string
	}{
		{"override-only", 1_000, 90, overrideOverLimit},
		{"override-and-chat", 110, 90, bothOverLimit},
		{"chat-only", 100, 1_000, chatOverLimit},
		{"chat-and-override", 100, 100, bothOverLimit},
	} {
		t.Run("OverLimit/"+tc.name, func(t *testing.T) {
			t.Parallel()
			var streamCount atomic.Int32
			env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
				if isCompactionPrompt(t, req) {
					return anthropicCompactionResponse(t, req, compactionSummary)
				}
				if !req.Stream {
					return chattest.AnthropicNonStreamingResponse("title")
				}
				if streamCount.Add(1) == 1 {
					return highUsageReadFileResponse("/tmp/a.txt")
				}
				return highUsageTextResponse("still too large")
			}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
				m = updateChatModelCompressionThreshold(t, db, m, tc.chatLimit, thresholdPercent)
				seedOverride(testutil.Context(t, testutil.WaitLong), t, db, m, overrideModelName, "high", tc.overrideLimit)
				return m
			}, map[string]string{"/tmp/a.txt": "1\tpackage main"})
			chat := env.create(t, tc.name, "read")
			waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
			env.send(t, chat.ID, "continue")
			chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusError)
			require.Equal(t, tc.wantMessage, chatLastErrorMessage(chat.LastError))
			require.Equal(t, int32(2), streamCount.Load())
		})
	}

	t.Run("NewLowerOverrideCompactsUnderOldTrigger", func(t *testing.T) {
		t.Parallel()
		var streamCount, chatSums, overrideSums atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				if req.Model == overrideModelName {
					overrideSums.Add(1)
				} else {
					chatSums.Add(1)
				}
				return anthropicCompactionResponse(t, req, compactionSummary)
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			switch streamCount.Add(1) {
			case 1:
				return highUsageReadFileResponse("/tmp/a.txt")
			case 2:
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 50, OutputTokens: 5}, "continued")...)
			default:
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 20, OutputTokens: 5}, "second turn")...)
			}
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return updateChatModelCompressionThreshold(t, db, m, 100, thresholdPercent)
		}, map[string]string{"/tmp/a.txt": "1\tpackage main"})
		chat := env.create(t, "lower-override", "read")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(1), chatSums.Load())
		seedOverride(env.ctx, t, env.db, env.model, overrideModelName, "high", 60)
		env.send(t, chat.ID, "continue")
		chat = waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.False(t, chat.LastError.Valid)
		require.Equal(t, int32(1), overrideSums.Load())
		msgs := chatMessages(env.ctx, t, env.db, chat.ID)
		requireTextPart(t, msgs[len(msgs)-1], "second turn")
	})
}

func TestActiveServer_ToolExecutionAndPolicy(t *testing.T) {
	t.Parallel()

	t.Run("RejectsDisallowedExploreTool", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		var count atomic.Int32
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if count.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("write_file", `{"path":"/tmp/nope","content":"blocked"}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
		mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		setupToolExecutionAgentConn(t, mc)
		mc.EXPECT().WriteFile(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return mc, func() {}, nil }
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: ag.ID, Valid: true},
			Title: "explore-reject", ModelConfigID: model.ID, ChatMode: database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("write")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		res := requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), "write_file")
		require.True(t, res.IsError)
		require.JSONEq(t, `{"error":"Tool not active in this turn: write_file"}`, string(res.Result))
	})

	t.Run("ProviderRunnerPreservesMetadata", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		var count atomic.Int32
		var rawBody []byte
		var mu sync.Mutex
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if count.Add(1) == 1 {
				mu.Lock()
				rawBody = append([]byte(nil), req.RawBody...)
				mu.Unlock()
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})
		user, org, _, model := seedChatDependenciesWithProviderPolicy(t, db, "openai", url, "test-key", true, false, true)
		apiKey, _ := dbgen.APIKey(t, db, database.APIKey{UserID: user.ID})
		model.Model = "gpt-5.5"
		model = updateChatModelContextLimit(t, db, model)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.AllowBYOKSet, cfg.AllowBYOK = true, false
		})
		res := codersdk.ChatMessageToolResult("computer-call", "computer", json.RawMessage(`{"data":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4n539HwAHFwLVF8kc1wAAAABJRU5ErkJggg==","mime_type":"image/png"}`), false, true)
		res.ProviderMetadata = json.RawMessage(`{"openai":{"type":"openai.responses.computer_call_output_options","data":{"detail":"original"}}}`)
		call := codersdk.ChatMessageToolCall("computer-call", "computer", json.RawMessage(`{"type":"screenshot"}`))
		call.ProviderExecuted = true
		created, err := chatstate.CreateChat(dbauthz.AsSystemRestricted(ctx), db, ps, chatstate.CreateChatInput{
			OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Title: "provider-runner", MCPServerIDs: []uuid.UUID{},
			ClientType: database.ChatClientTypeApi, InitialStatus: database.ChatStatusRunning,
			InitialMessages: []chatstate.Message{
				userMessageForTest(t, "use provider runner", model.ID, user.ID, apiKey.ID),
				assistantMessageForTest(t, []codersdk.ChatMessagePart{call}, model.ID),
				toolMessageForTest(t, []codersdk.ChatMessagePart{res}, model.ID),
			},
		})
		require.NoError(t, err)
		_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID: created.Chat.ID, CreatedBy: user.ID, ModelConfigID: model.ID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
		})
		require.NoError(t, err)
		waitForTerminalChat(ctx, t, db, created.Chat.ID)
		require.Eventually(t, func() bool { return count.Load() >= 1 }, testutil.WaitShort, testutil.IntervalFast)
		mu.Lock()
		body := string(rawBody)
		mu.Unlock()
		require.Contains(t, body, "computer_call_output")
		require.Contains(t, body, `"detail":"original"`)
	})

	t.Run("MultiStepLocalAndParallelProviderTimestamps", func(t *testing.T) {
		t.Parallel()
		for _, withWebSearch := range []bool{false, true} {
			name := "MultiStepLocal"
			if withWebSearch {
				name = "ParallelLocalAndProvider"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				db, ps := dbtestutil.NewDB(t)
				var count atomic.Int32
				var secondMsgs []chattest.OpenAIMessage
				var mu sync.Mutex
				url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					if !req.Stream {
						return chattest.OpenAINonStreamingResponse("title")
					}
					if count.Add(1) == 1 {
						c := chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/a.txt"}`)
						if withWebSearch {
							b := chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/b.txt"}`).Choices[0].ToolCalls[0]
							b.Index = 1
							c.Choices[0].ToolCalls = append(c.Choices[0].ToolCalls, b)
							return chattest.OpenAIResponse{
								StreamingChunks: chattest.OpenAIStreamingResponse(c).StreamingChunks,
								WebSearch:       &chattest.OpenAIWebSearchCall{ID: "ws-timestamps", Query: "coder"},
							}
						}
						return chattest.OpenAIStreamingResponse(c)
					}
					mu.Lock()
					secondMsgs = append([]chattest.OpenAIMessage(nil), req.Messages...)
					mu.Unlock()
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("all done")...)
				})
				provType := "openai-compat"
				if withWebSearch {
					provType = "openai"
				}
				user, org, model := seedChatDependenciesWithProvider(t, db, provType, url)
				if withWebSearch {
					model = updateChatModelCallConfig(t, db, model, codersdk.ChatModelCallConfig{
						ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{WebSearchEnabled: ptr.Ref(true)}},
					})
				}
				ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
				mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
				setupToolExecutionAgentConn(t, mc)
				mc.EXPECT().ReadFileLines(gomock.Any(), "/tmp/a.txt", int64(1), int64(0), gomock.Any()).Return(workspacesdk.ReadFileLinesResponse{Success: true, Content: "1\tpackage main", FileSize: 12, TotalLines: 1, LinesRead: 1}, nil).Times(1)
				if withWebSearch {
					mc.EXPECT().ReadFileLines(gomock.Any(), "/tmp/b.txt", int64(1), int64(0), gomock.Any()).Return(workspacesdk.ReadFileLinesResponse{Success: true, Content: "b", FileSize: 1, TotalLines: 1, LinesRead: 1}, nil).Times(1)
				}
				srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
					cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
					cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return mc, func() {}, nil }
				})
				chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
					OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: ag.ID, Valid: true},
					Title: name, ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("read")},
				})
				require.NoError(t, err)
				waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
				parts := chatToolParts(ctx, t, db, chat.ID)
				tools := []string{"read_file"}
				if withWebSearch {
					tools = append(tools, "web_search")
				}
				for _, tn := range tools {
					c := requireToolCallPart(t, parts, tn)
					r := requireToolResultPart(t, parts, tn)
					require.NotNil(t, c.CreatedAt)
					require.NotNil(t, r.CreatedAt)
					require.False(t, r.CreatedAt.Before(*c.CreatedAt))
					require.Equal(t, tn == "web_search", c.ProviderExecuted)
					require.Equal(t, tn == "web_search", r.ProviderExecuted)
				}
				msgs := chatMessages(ctx, t, db, chat.ID)
				requireTextPart(t, msgs[len(msgs)-1], "all done")
				for _, m := range msgs {
					if m.Role == database.ChatMessageRoleTool {
						require.False(t, m.RuntimeMs.Valid)
					}
				}
				if !withWebSearch {
					mu.Lock()
					require.True(t, openAIMessagesContain(secondMsgs, "1\\tpackage main"))
					mu.Unlock()
				}
			})
		}
	})

	t.Run("ParallelToolCallsWithoutStreamIndex", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		calls := []struct{ id, path, out string }{
			{"call_6886726613787760133", "/tmp/paris.txt", "paris contents"},
			{"call_6886726613787759528", "/tmp/tokyo.txt", "tokyo contents"},
			{"call_6886726613787761809", "/tmp/lima.txt", "lima contents"},
		}
		wantArgs, wantOut := map[string]string{}, map[string]string{}
		var callIDs []string
		chunks := make([]chattest.OpenAIChunk, 0, len(calls)+1)
		for _, c := range calls {
			callIDs = append(callIDs, c.id)
			wantArgs[c.id] = `{"path":"` + c.path + `"}`
			wantOut[c.id] = c.out
			ch := chattest.OpenAIToolCallChunk("read_file", wantArgs[c.id])
			ch.ID = "gemini-parallel"
			ch.Choices[0].ToolCalls[0].ID = c.id
			ch.Choices[0].ToolCalls[0].OmitIndex = true
			wire, err := json.Marshal(ch.Choices[0].ToolCalls)
			require.NoError(t, err)
			require.NotContains(t, string(wire), `"index"`)
			chunks = append(chunks, ch)
		}
		chunks = append(chunks, chattest.OpenAIChunk{ID: "gemini-parallel", Object: "chat.completion.chunk", Created: chunks[0].Created, Model: chunks[0].Model, Choices: []chattest.OpenAIChunkChoice{{Index: 0, FinishReason: "stop"}}})

		var count atomic.Int32
		var secondBody []byte
		var mu sync.Mutex
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if count.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chunks...)
			}
			mu.Lock()
			if secondBody == nil {
				secondBody = append([]byte(nil), req.RawBody...)
			}
			mu.Unlock()
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "google", url)
		ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
		mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		setupToolExecutionAgentConn(t, mc)
		for _, c := range calls {
			mc.EXPECT().ReadFileLines(gomock.Any(), c.path, int64(1), int64(0), gomock.Any()).Return(workspacesdk.ReadFileLinesResponse{Success: true, Content: c.out, FileSize: int64(len(c.out)), TotalLines: 1, LinesRead: 1}, nil).Times(1)
		}
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				if agentID != ag.ID {
					return nil, nil, xerrors.Errorf("wrong agent %s", agentID)
				}
				return mc, func() {}, nil
			}
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: ag.ID, Valid: true},
			Title: "parallel-unindexed", ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("read three")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		gotCalls := map[string]string{}
		var gotResults []string
		for _, p := range chatToolParts(ctx, t, db, chat.ID) {
			if p.Type == codersdk.ChatMessagePartTypeToolCall {
				gotCalls[p.ToolCallID] = string(p.Args)
			} else if p.Type == codersdk.ChatMessagePartTypeToolResult {
				require.False(t, p.IsError)
				gotResults = append(gotResults, p.ToolCallID)
			}
		}
		require.ElementsMatch(t, callIDs, gotResults)
		for id, args := range wantArgs {
			require.JSONEq(t, args, gotCalls[id])
		}
		mu.Lock()
		body := secondBody
		mu.Unlock()
		require.NotNil(t, body)
		require.NotContains(t, string(body), "not valid JSON")
		var replay struct {
			Messages []struct {
				Role       string `json:"role"`
				Content    string `json:"content"`
				ToolCallID string `json:"tool_call_id"`
				ToolCalls  []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"messages"`
		}
		require.NoError(t, json.Unmarshal(body, &replay))
		replayedCalls := map[string]string{}
		var replayedResults []string
		for _, m := range replay.Messages {
			for _, tc := range m.ToolCalls {
				replayedCalls[tc.ID] = tc.Function.Arguments
			}
			if m.Role == "tool" {
				var out struct{ Content string }
				require.NoError(t, json.Unmarshal([]byte(m.Content), &out))
				require.Equal(t, wantOut[m.ToolCallID], out.Content)
				replayedResults = append(replayedResults, m.ToolCallID)
			}
		}
		require.ElementsMatch(t, callIDs, replayedResults)
		for id, args := range wantArgs {
			require.JSONEq(t, args, replayedCalls[id])
		}
	})
}

func TestActiveServer_ExclusiveToolPolicy(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, secondTool, secondArgs string
		isDynamic, withWS            bool
	}{
		{name: "MixedWithLocalTool", secondTool: "read_file", secondArgs: `{"path":"/tmp/a.txt"}`, withWS: true},
		{name: "MixedWithDynamicTool", secondTool: "mcp_tool", secondArgs: `{"q":"docs"}`, isDynamic: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			db, ps := dbtestutil.NewDB(t)
			var count atomic.Int32
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if count.Add(1) == 1 {
					adv := chattest.OpenAIToolCallChunk("advisor", `{"question":"help"}`)
					other := chattest.OpenAIToolCallChunk(tc.secondTool, tc.secondArgs).Choices[0].ToolCalls[0]
					other.Index = 1
					adv.Choices[0].ToolCalls = append(adv.Choices[0].ToolCalls, other)
					return chattest.OpenAIStreamingResponse(adv)
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			})
			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
			seedAdvisorConfig(ctx, t, db, codersdk.AdvisorConfig{Enabled: true, MaxUsesPerRun: 3, MaxOutputTokens: 1024})
			opts := chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: tc.name, ModelConfigID: model.ID,
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("advise")},
			}
			var cfgMuts []func(*chatd.Config)
			cfgMuts = append(cfgMuts, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			})
			if tc.withWS {
				ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
				opts.WorkspaceID, opts.AgentID = uuid.NullUUID{UUID: ws.ID, Valid: true}, uuid.NullUUID{UUID: ag.ID, Valid: true}
				mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
				setupToolExecutionAgentConn(t, mc)
				mc.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
				cfgMuts = append(cfgMuts, func(cfg *chatd.Config) {
					cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return mc, func() {}, nil }
				})
			}
			if tc.isDynamic {
				dyn, err := json.Marshal([]mcp.Tool{{Name: tc.secondTool, Description: "dynamic", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}}})
				require.NoError(t, err)
				opts.DynamicTools = dyn
			}
			srv := newActiveTestServer(t, db, ps, cfgMuts...)
			chat, err := srv.CreateChat(ctx, opts)
			require.NoError(t, err)
			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
			parts := chatToolParts(ctx, t, db, chat.ID)
			advRes := requireToolResultPart(t, parts, "advisor")
			secRes := requireToolResultPart(t, parts, tc.secondTool)
			require.True(t, advRes.IsError)
			require.True(t, secRes.IsError)
			require.Contains(t, string(advRes.Result), "advisor must be called alone, without other tools in the same batch")
			require.Contains(t, string(secRes.Result), "this tool was skipped because advisor must run alone in its batch")
			require.Equal(t, int32(2), count.Load())
		})
	}

	t.Run("WithProviderExecutedToolExecutes", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		var count atomic.Int32
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch count.Add(1) {
			case 1:
				return chattest.OpenAIResponse{
					StreamingChunks: chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("advisor", `{"question":"search informed"}`)).StreamingChunks,
					WebSearch:       &chattest.OpenAIWebSearchCall{ID: "ws-advisor", Query: "coder"},
				}
			case 2:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("nested advice")...)
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			}
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai", url)
		model = updateChatModelCallConfig(t, db, model, codersdk.ChatModelCallConfig{
			ProviderOptions: &codersdk.ChatModelProviderOptions{OpenAI: &codersdk.ChatModelOpenAIProviderOptions{WebSearchEnabled: ptr.Ref(true)}},
		})
		seedAdvisorConfig(ctx, t, db, codersdk.AdvisorConfig{Enabled: true, MaxUsesPerRun: 3, MaxOutputTokens: 1024})
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
		})
		chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "search then advise")
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		parts := chatToolParts(ctx, t, db, chat.ID)
		require.False(t, requireToolResultPart(t, parts, "advisor").IsError)
		require.True(t, requireToolResultPart(t, parts, "web_search").ProviderExecuted)
		require.GreaterOrEqual(t, count.Load(), int32(3))
	})
}

func TestActiveServer_Metrics(t *testing.T) {
	t.Parallel()

	t.Run("GenerationMetrics", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		reg := prometheus.NewRegistry()
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			return chattest.OpenAIStreamingResponse(openAITextChunksWithStop("hello")...)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai", url)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.PrometheusRegistry = reg
		})
		chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "hello")
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		labels := map[string]string{"provider": "openai", "model": "gpt-4o-mini"}
		requireChatdMetricCounter(t, reg, "coderd_chatd_steps_total", 1, labels)
		requireChatdMetricHistogram(t, reg, "coderd_chatd_message_count", 1, labels, chatdMetricHistogramRequirement{})
		requireChatdMetricHistogram(t, reg, "coderd_chatd_prompt_size_bytes", 1, labels, chatdMetricHistogramRequirement{PositiveSum: true})
		requireChatdMetricHistogram(t, reg, "coderd_chatd_response_size_bytes", 1, labels, chatdMetricHistogramRequirement{PositiveSum: true})
		requireChatdMetricHistogram(t, reg, "coderd_chatd_ttft_seconds", 1, labels, chatdMetricHistogramRequirement{})
	})

	for _, tt := range []struct {
		name, toolName, toolArgs string
		setupAgent               func(*agentconnmock.MockAgentConn)
		seedContext              func(context.Context, *testing.T, database.Store, uuid.UUID)
	}{
		{
			name: "ToolError/BuiltinIsError", toolName: "read_file", toolArgs: `{"path":"/tmp/missing.txt"}`,
			setupAgent: func(mc *agentconnmock.MockAgentConn) {
				mc.EXPECT().ReadFileLines(gomock.Any(), "/tmp/missing.txt", int64(1), int64(0), gomock.Any()).Return(workspacesdk.ReadFileLinesResponse{Success: false, Error: "file not found"}, nil).Times(1)
			},
		},
		{
			name: "ToolError/MCPStyleIsError", toolName: "dynamic__error_tool", toolArgs: `{"input":"hello"}`,
			setupAgent: func(mc *agentconnmock.MockAgentConn) {
				mc.EXPECT().CallMCPTool(gomock.Any(), gomock.Any()).Return(workspacesdk.CallMCPToolResponse{IsError: true, Content: []workspacesdk.MCPToolContent{{Type: "text", Text: "dynamic failed"}}}, nil).Times(1)
			},
			seedContext: func(ctx context.Context, t *testing.T, db database.Store, agentID uuid.UUID) {
				seedAgentMCPToolContext(ctx, t, db, agentMCPToolContext{AgentID: agentID, ServerName: "dynamic", ToolName: "error_tool", ToolDescription: "dynamic error tool"})
			},
		},
		{
			name: "ToolError/RunReturnsError", toolName: "read_file", toolArgs: `{"path":"/tmp/error.txt"}`,
			setupAgent: func(mc *agentconnmock.MockAgentConn) {
				mc.EXPECT().ReadFileLines(gomock.Any(), "/tmp/error.txt", int64(1), int64(0), gomock.Any()).Return(workspacesdk.ReadFileLinesResponse{}, xerrors.New("connection refused")).Times(1)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			db, ps := dbtestutil.NewDB(t)
			reg := prometheus.NewRegistry()
			var count atomic.Int32
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if count.Add(1) == 1 {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(tt.toolName, tt.toolArgs))
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			})
			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
			model.Model = "test-model"
			model = updateChatModelContextLimit(t, db, model)
			ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
			mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
			setupToolExecutionAgentConn(t, mc)
			tt.setupAgent(mc)
			if tt.seedContext != nil {
				tt.seedContext(ctx, t, db, ag.ID)
			}
			srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
				cfg.PrometheusRegistry = reg
				cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return mc, func() {}, nil }
			})
			chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: ag.ID, Valid: true},
				Title: tt.name, ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("run")},
			})
			require.NoError(t, err)
			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
			require.True(t, requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), tt.toolName).IsError)
			requireChatdMetricCounter(t, reg, "coderd_chatd_tool_errors_total", 1, map[string]string{
				"provider": "openai-compat", "model": "test-model", "tool_name": tt.toolName,
			})
		})
	}
}

func TestActiveServer_DebugRuns(t *testing.T) {
	t.Parallel()

	t.Run("SingleStreamStep", func(t *testing.T) {
		t.Parallel()
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse(`{"label":"Debug response"}`)
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{
				InputTokens: 200, OutputTokens: 75, CacheCreationInputTokens: 30, CacheReadInputTokens: 150,
			}, "debug response")...)
		}, nil, nil, func(cfg *chatd.Config) { cfg.AlwaysEnableDebugLogs = true })
		chat := env.create(t, "debug-1", "hello debug")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.NoError(t, env.server.Close())
		run, steps := waitForFinishedDebugRun(t, env.db, chat.ID, string(codersdk.ChatDebugRunKindChatTurn), 1)
		require.Equal(t, string(codersdk.ChatDebugStatusCompleted), run.Status)
		step := steps[0]
		require.Equal(t, string(codersdk.ChatDebugStepOperationStream), step.Operation)
		var normReq, normResp, usage, summary map[string]any
		require.NoError(t, json.Unmarshal(step.NormalizedRequest, &normReq))
		require.NotEmpty(t, normReq["messages"])
		require.NoError(t, json.Unmarshal(step.NormalizedResponse.RawMessage, &normResp))
		require.NotEmpty(t, normResp["content"])
		require.NoError(t, json.Unmarshal(step.Usage.RawMessage, &usage))
		require.EqualValues(t, 200, usage["input_tokens"])
		require.EqualValues(t, 75, usage["output_tokens"])
		require.EqualValues(t, 30, usage["cache_creation_tokens"])
		require.EqualValues(t, 150, usage["cache_read_tokens"])
		var attempts []map[string]any
		require.NoError(t, json.Unmarshal(step.Attempts, &attempts))
		require.Len(t, attempts, 1)
		require.NotEmpty(t, attempts[0]["request_body"])
		require.NotEmpty(t, attempts[0]["response_body"])
		require.NoError(t, json.Unmarshal(run.Summary, &summary))
		require.Equal(t, "POST /v1/messages", summary["endpoint_label"])
		require.Equal(t, "hello debug", summary["first_message"])
		require.EqualValues(t, 1, summary["step_count"])
		require.EqualValues(t, 200, summary["total_input_tokens"])
	})

	t.Run("MultipleStreamSteps", func(t *testing.T) {
		t.Parallel()
		var count atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse(`{"label":"Read file"}`)
			}
			if count.Add(1) == 1 {
				return chattest.AnthropicStreamingResponse(chattest.AnthropicToolCallChunks("read_file", `{"path":"/tmp/a.txt"}`)...)
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 20, OutputTokens: 7}, "final")...)
		}, nil, map[string]string{"/tmp/a.txt": "1\tpackage main"}, func(cfg *chatd.Config) { cfg.AlwaysEnableDebugLogs = true })
		chat := env.create(t, "debug-multi", "read and continue")
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusWaiting)
		require.NoError(t, env.server.Close())
		run, steps := waitForFinishedDebugRun(t, env.db, chat.ID, string(codersdk.ChatDebugRunKindChatTurn), 2)
		require.Equal(t, string(codersdk.ChatDebugStatusCompleted), run.Status)
		for i, step := range steps {
			require.EqualValues(t, i+1, step.StepNumber)
			require.Equal(t, string(codersdk.ChatDebugStepOperationStream), step.Operation)
			require.True(t, step.FinishedAt.Valid)
		}
		var summary map[string]any
		require.NoError(t, json.Unmarshal(run.Summary, &summary))
		require.Equal(t, "POST /v1/messages", summary["endpoint_label"])
		require.EqualValues(t, 2, summary["step_count"])
		require.EqualValues(t, 30, summary["total_input_tokens"])
		require.EqualValues(t, 12, summary["total_output_tokens"])
	})

	for _, tt := range []struct {
		name, respBody string
		enabled, err   bool
		wantRuns       int
		wantStatus     codersdk.ChatDebugStatus
	}{
		{name: "ProposeTitle/Enabled", enabled: true, respBody: `{"title":"Debug proposal title"}`, wantRuns: 1, wantStatus: codersdk.ChatDebugStatusCompleted},
		{name: "ProposeTitle/Disabled", enabled: false, respBody: `{"title":"Debug proposal title"}`, wantRuns: 0},
		{name: "ProposeTitle/Error", enabled: true, respBody: "not json", err: true, wantRuns: 1, wantStatus: codersdk.ChatDebugStatusError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			db, ps, rawDB := dbtestutil.NewDBWithSQLDB(t)
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				require.False(t, req.Stream)
				return chattest.OpenAINonStreamingResponse(tt.respBody)
			})
			user, org, model := seedChatDependenciesWithProvider(t, db, "openai", url)
			srv := newChatdServer(t, ps, chatd.Config{
				Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New(),
				PendingChatAcquireInterval: testutil.WaitLong, AlwaysEnableDebugLogs: tt.enabled,
				AIBridgeTransportFactory: chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url)),
			})
			t.Cleanup(func() { require.NoError(t, srv.Close()) })
			chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, Status: database.ChatStatusWaiting, ClientType: database.ChatClientTypeUi, OwnerID: user.ID, Title: "original", LastModelConfigID: model.ID})
			msg := insertUserTextMessage(t, db, chat.ID, user.ID, model.ID, "summarize debug title generation", model.ContextLimit)

			got, err := srv.ProposeChatTitle(ctx, chat)
			if tt.err {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, "Debug proposal title", got)
				var usageRows int
				require.NoError(t, rawDB.QueryRowContext(ctx, `SELECT count(*) FROM chat_messages WHERE chat_id = $1 AND visibility = 'model' AND deleted = true`, chat.ID).Scan(&usageRows))
				require.Zero(t, usageRows)
			}
			runs, err := db.GetChatDebugRunsByChatID(ctx, database.GetChatDebugRunsByChatIDParams{ChatID: chat.ID, LimitVal: 100})
			require.NoError(t, err)
			require.Len(t, runs, tt.wantRuns)
			if tt.wantRuns > 0 {
				require.Equal(t, string(codersdk.ChatDebugRunKindTitleGeneration), runs[0].Kind)
				require.Equal(t, string(tt.wantStatus), runs[0].Status)
				require.Equal(t, sql.NullInt64{Int64: msg.ID, Valid: true}, runs[0].HistoryTipMessageID)
				require.False(t, runs[0].TriggerMessageID.Valid)
				steps, err := db.GetChatDebugStepsByRunID(ctx, runs[0].ID)
				require.NoError(t, err)
				require.NotEmpty(t, steps)
			}
		})
	}
}

func TestPassiveAndErrorAndInterruptMisc(t *testing.T) {
	t.Parallel()

	t.Run("PassiveServerDoesNotProcess", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedChatDependencies(t, db)
		srv := newTestServer(t, db, ps, uuid.New())
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "pending", ModelConfigID: model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
		})
		require.NoError(t, err)
		require.NoError(t, chatd.WaitUntilIdleForTest(ctx, srv))
		stored, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusRunning, stored.Status)
		require.False(t, stored.WorkerID.Valid)
		require.False(t, stored.RunnerID.Valid)
	})

	t.Run("GenerationErrorLogged", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		sink := testutil.NewFakeSink(t)
		const errMsg = "synthetic provider failure for logging test"
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			return chattest.OpenAIErrorResponse(http.StatusBadRequest, "invalid_request_error", errMsg)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai", url)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.Logger = sink.Logger()
		})
		chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "hello")
		failed := waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusError)
		var entry slog.SinkEntry
		testutil.Eventually(ctx, t, func(context.Context) bool {
			es := sink.Entries(func(e slog.SinkEntry) bool { return e.Level == slog.LevelWarn && e.Message == "chat generation failed" })
			if len(es) == 0 {
				return false
			}
			entry = es[0]
			return true
		}, testutil.IntervalFast)
		v, ok := sinkFieldValue(entry.Fields, "chat_id")
		require.True(t, ok)
		require.Equal(t, chat.ID, v)
		v, _ = sinkFieldValue(entry.Fields, "provider")
		require.Equal(t, "openai", v)
		v, _ = sinkFieldValue(entry.Fields, "status_code")
		require.Equal(t, http.StatusBadRequest, v)
		v, _ = sinkFieldValue(entry.Fields, "error")
		require.Contains(t, fmt.Sprintf("%v", v), errMsg)
		require.NotContains(t, chatLastErrorMessage(failed.LastError), errMsg)
	})

	for _, interrupting := range []bool{false, true} {
		name := "InterruptUnowned/Running"
		if interrupting {
			name = "InterruptUnowned/Interrupting"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			srv := newChatdServer(t, ps, chatd.Config{Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New()})
			t.Cleanup(func() { require.NoError(t, srv.Close()) })
			user, org, model := seedChatDependencies(t, db)
			chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: "unowned", ModelConfigID: model.ID,
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
			})
			require.NoError(t, err)
			if interrupting {
				_, err = chatstate.NewChatMachine(db, ps, chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
					if _, err := tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()}); err != nil {
						return err
					}
					if _, err := tx.Interrupt(chatstate.InterruptInput{}); err != nil {
						return err
					}
					_, err := tx.Abandon(chatstate.AbandonInput{})
					return err
				})
				require.NoError(t, err)
			}
			chat, err = db.GetChatByID(ctx, chat.ID)
			require.NoError(t, err)
			seedLastTurnSummary(ctx, t, db, chat, "previous summary")
			updated, interrupted, err := srv.InterruptChat(ctx, chat)
			require.NoError(t, err)
			require.True(t, interrupted)
			require.Equal(t, database.ChatStatusWaiting, updated.Status)
			testutil.Eventually(ctx, t, func(ctx context.Context) bool {
				c, err := db.GetChatByID(ctx, chat.ID)
				return err == nil && !c.LastTurnSummary.Valid
			}, testutil.IntervalFast)
		})
	}

	t.Run("InterruptChatDoesNotSendWebPushNotification", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		started := make(chan struct{})
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			ch := make(chan chattest.OpenAIChunk, 1)
			go func() {
				defer close(ch)
				ch <- chattest.OpenAITextChunks("partial")[0]
				select {
				case <-started:
				default:
					close(started)
				}
				<-req.Context().Done()
			}()
			return chattest.OpenAIResponse{StreamingChunks: ch}
		})
		mockPush := &mockWebpushDispatcher{}
		srv := newChatdServer(t, ps, chatd.Config{
			Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New(),
			PendingChatAcquireInterval: 10 * time.Millisecond, InFlightChatStaleAfter: testutil.WaitSuperLong,
			WebpushDispatcher:        mockPush,
			AIBridgeTransportFactory: chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url)),
		})
		t.Cleanup(func() { require.NoError(t, srv.Close()) })
		user, org, model := seedChatDependencies(t, db)
		setOpenAIProviderBaseURL(ctx, t, db, url)
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "no-push", ModelConfigID: model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
		})
		require.NoError(t, err)
		seedLastTurnSummary(ctx, t, db, chat, "previous summary")
		srv.Start()
		testutil.TryReceive(ctx, t, started)
		updated, _, _ := srv.InterruptChat(ctx, chat)
		require.Equal(t, database.ChatStatusInterrupting, updated.Status)
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			c, err := db.GetChatByID(ctx, chat.ID)
			return err == nil && c.Status == database.ChatStatusWaiting && !c.WorkerID.Valid
		}, testutil.IntervalFast)
		require.NoError(t, chatd.WaitUntilIdleForTest(ctx, srv))
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, got.LastTurnSummary.Valid)
		require.Zero(t, mockPush.dispatchCount.Load())
	})
}
