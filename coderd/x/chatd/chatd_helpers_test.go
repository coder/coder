package chatd_test

// Shared helpers for chatd tests.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/webpush"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

type envOpt func(*envBuilder)

type envBuilder struct {
	provider        string
	openAIHandler   chattest.OpenAIHandler
	anthropicHand   chattest.AnthropicHandler
	rawProvider     bool
	passive         bool
	unstarted       bool
	debugLogs       bool
	useWorkspace    bool
	workspaceSetup  func(*agentconnmock.MockAgentConn)
	hookConsumer    *hookConsumer
	storeWrap       func(database.Store) database.Store
	configOverrides []func(*chatd.Config)
}

func withOpenAI(handler chattest.OpenAIHandler) envOpt {
	return func(b *envBuilder) {
		b.provider = "openai-compat"
		b.openAIHandler = handler
	}
}

func withOpenAIProvider(provider string, handler chattest.OpenAIHandler) envOpt {
	return func(b *envBuilder) {
		b.provider = provider
		b.openAIHandler = handler
	}
}

func withRawOpenAI(provider string, handler chattest.OpenAIHandler) envOpt {
	return func(b *envBuilder) {
		b.provider = provider
		b.openAIHandler = handler
		b.rawProvider = true
	}
}

func withAnthropic(handler chattest.AnthropicHandler) envOpt {
	return func(b *envBuilder) {
		b.anthropicHand = handler
	}
}

func withRawAnthropic(handler chattest.AnthropicHandler) envOpt {
	return func(b *envBuilder) {
		b.anthropicHand = handler
		b.rawProvider = true
	}
}

func withWorkspace(setup func(*agentconnmock.MockAgentConn)) envOpt {
	return func(b *envBuilder) {
		b.useWorkspace = true
		b.workspaceSetup = setup
	}
}

func withHookConsumer(c *hookConsumer) envOpt {
	return func(b *envBuilder) {
		b.hookConsumer = c
	}
}

func withServerConfig(fn func(*chatd.Config)) envOpt {
	return func(b *envBuilder) {
		b.configOverrides = append(b.configOverrides, fn)
	}
}

func withPassiveServer() envOpt {
	return func(b *envBuilder) {
		b.passive = true
	}
}

func withUnstartedServer() envOpt {
	return func(b *envBuilder) {
		b.unstarted = true
	}
}

func withDebugLogs() envOpt {
	return func(b *envBuilder) {
		b.debugLogs = true
	}
}

func withStoreWrapper(wrap func(database.Store) database.Store) envOpt {
	return func(b *envBuilder) {
		b.storeWrap = wrap
	}
}

func withWebpush(dispatcher webpush.Dispatcher) envOpt {
	return withServerConfig(func(cfg *chatd.Config) {
		cfg.WebpushDispatcher = dispatcher
	})
}

func withPrometheusRegistry(reg *prometheus.Registry) envOpt {
	return withServerConfig(func(cfg *chatd.Config) {
		cfg.PrometheusRegistry = reg
	})
}

func withPlanWorkspace(planContent string) envOpt {
	return withWorkspace(func(conn *agentconnmock.MockAgentConn) {
		conn.EXPECT().ReadFile(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, path string, _, _ int64) (io.ReadCloser, string, error) {
				if strings.HasPrefix(path, "/home/coder/.coder/plans/PLAN-") || path == "/home/coder/PLAN.md" {
					return io.NopCloser(strings.NewReader(planContent)), "", nil
				}
				return io.NopCloser(strings.NewReader("")), "", nil
			}).AnyTimes()
	})
}

// chatTestEnv bundles the common DB, user/org/model, provider mock, optional
// workspace mock, and server dependencies shared across chatd_test tests.
type chatTestEnv struct {
	t      *testing.T
	ctx    context.Context
	db     database.Store
	ps     dbpubsub.Pubsub
	user   database.User
	org    database.Organization
	model  database.ChatModelConfig
	server *chatd.Server
	ws     database.WorkspaceTable
	agent  database.WorkspaceAgent
	conn   *agentconnmock.MockAgentConn
}

func newChatEnv(t *testing.T, opts ...envOpt) *chatTestEnv {
	t.Helper()
	var b envBuilder
	for _, opt := range opts {
		opt(&b)
	}
	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	e := &chatTestEnv{
		t:   t,
		ctx: ctx,
		db:  db,
		ps:  ps,
	}

	var overrides []func(*chatd.Config)
	switch {
	case b.anthropicHand != nil:
		handler := b.anthropicHand
		if !b.rawProvider {
			handler = func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
				if !req.Stream {
					return chattest.AnthropicNonStreamingResponse("title")
				}
				return b.anthropicHand(req)
			}
		}
		url := chattest.NewAnthropic(t, handler)
		e.user, e.org, e.model = seedAnthropicChatDependencies(t, db, url)
		overrides = append(overrides, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url, chattest.WithPreservePath()))
		})
	case b.openAIHandler != nil:
		handler := b.openAIHandler
		if !b.rawProvider {
			handler = func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				return b.openAIHandler(req)
			}
		}
		url := chattest.NewOpenAI(t, handler)
		e.user, e.org, e.model = seedChatDependenciesWithProvider(t, db, b.provider, url)
		overrides = append(overrides, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
		})
	default:
		e.user, e.org, e.model = seedChatDependencies(t, db)
	}

	if b.useWorkspace {
		e.ws, e.agent = seedWorkspaceWithAgent(t, db, e.user.ID)
		e.conn = agentconnmock.NewMockAgentConn(gomock.NewController(t))
		if b.workspaceSetup != nil {
			b.workspaceSetup(e.conn)
		}
		setupToolExecutionAgentConn(t, e.conn)
		overrides = append(overrides, func(cfg *chatd.Config) {
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, e.agent.ID, agentID)
				return e.conn, func() {}, nil
			}
		})
	}
	if b.hookConsumer != nil {
		c := b.hookConsumer
		overrides = append(overrides, func(cfg *chatd.Config) {
			cfg.HookDispatcher = newHookDispatcher(t, db, c)
		})
	}
	if b.debugLogs {
		overrides = append(overrides, func(cfg *chatd.Config) {
			cfg.AlwaysEnableDebugLogs = true
		})
	}
	overrides = append(overrides, b.configOverrides...)
	serverDB := db
	if b.storeWrap != nil {
		serverDB = b.storeWrap(db)
	}
	switch {
	case b.passive:
		e.server = newTestServer(t, serverDB, ps, uuid.New(), overrides...)
	case b.unstarted:
		e.server = newUnstartedActiveTestServer(t, serverDB, ps, overrides...)
	default:
		e.server = newActiveTestServer(t, serverDB, ps, overrides...)
	}
	return e
}

func (e *chatTestEnv) createChat(prompt string, opts ...func(*chatd.CreateOptions)) database.Chat {
	e.t.Helper()
	createOpts := chatd.CreateOptions{
		OrganizationID: e.org.ID,
		OwnerID:        e.user.ID,
		Title:          "test chat",
		ModelConfigID:  e.model.ID,
	}
	if prompt != "" {
		createOpts.InitialUserContent = []codersdk.ChatMessagePart{codersdk.ChatMessageText(prompt)}
	}
	if e.ws.ID != uuid.Nil {
		createOpts.WorkspaceID = uuid.NullUUID{UUID: e.ws.ID, Valid: true}
	}
	if e.agent.ID != uuid.Nil {
		createOpts.AgentID = uuid.NullUUID{UUID: e.agent.ID, Valid: true}
	}
	for _, opt := range opts {
		opt(&createOpts)
	}
	chat, err := e.server.CreateChat(e.ctx, createOpts)
	require.NoError(e.t, err)
	return chat
}

func (e *chatTestEnv) sendMessage(chatID uuid.UUID, text string, opts ...func(*chatd.SendMessageOptions)) chatd.SendMessageResult {
	e.t.Helper()
	sendOpts := chatd.SendMessageOptions{
		ChatID:        chatID,
		CreatedBy:     e.user.ID,
		ModelConfigID: e.model.ID,
		Content:       []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)},
	}
	for _, opt := range opts {
		opt(&sendOpts)
	}
	res, err := e.server.SendMessage(e.ctx, sendOpts)
	require.NoError(e.t, err)
	return res
}

func (e *chatTestEnv) waitWaiting(chatID uuid.UUID) database.Chat {
	e.t.Helper()
	return waitForChatStatus(e.ctx, e.t, e.db, chatID, database.ChatStatusWaiting)
}

func (e *chatTestEnv) waitStatus(chatID uuid.UUID, status database.ChatStatus) database.Chat {
	e.t.Helper()
	return waitForChatStatus(e.ctx, e.t, e.db, chatID, status)
}

func (e *chatTestEnv) waitTerminal(chatID uuid.UUID) database.Chat {
	e.t.Helper()
	return waitForTerminalChat(e.ctx, e.t, e.db, chatID)
}

func (e *chatTestEnv) waitRequiresAction(chatID uuid.UUID) database.Chat {
	e.t.Helper()
	var chatResult database.Chat
	require.Eventually(e.t, func() bool {
		got, err := e.db.GetChatByID(e.ctx, chatID)
		if err != nil {
			return false
		}
		chatResult = got
		return got.Status == database.ChatStatusRequiresAction || got.Status == database.ChatStatusError
	}, testutil.WaitLong, testutil.IntervalFast)
	require.Equal(e.t, database.ChatStatusRequiresAction, chatResult.Status,
		"expected requires_action, got %s (last_error=%q)",
		chatResult.Status, chatLastErrorMessage(chatResult.LastError))
	return chatResult
}

func (e *chatTestEnv) startEchoMCP(slug string, opts ...func(*database.MCPServerConfig)) database.MCPServerConfig {
	e.t.Helper()
	mcpSrv := newTestMCPServer(slug)
	addTestMCPTextTool(mcpSrv, "echo", "Echoes the input", "echo: ")
	mcpTS := httptest.NewServer(testMCPHTTPHandler(mcpSrv))
	e.t.Cleanup(mcpTS.Close)
	return e.insertMCPServer(slug, mcpTS.URL, opts...)
}

func (e *chatTestEnv) submitToolResult(chatID, modelConfigID uuid.UUID, toolCallID, output string) error {
	e.t.Helper()
	return e.server.SubmitToolResults(e.ctx, chatd.SubmitToolResultsOptions{
		ChatID:        chatID,
		UserID:        e.user.ID,
		ModelConfigID: modelConfigID,
		Results: []codersdk.ToolResult{{
			ToolCallID: toolCallID,
			Output:     json.RawMessage(output),
		}},
	})
}

func (e *chatTestEnv) finishChatError(chatID uuid.UUID, msg string) database.Chat {
	e.t.Helper()
	machine := chatstate.NewChatMachine(e.db, e.ps, chatID)
	_, err := machine.Update(e.ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishError(chatstate.FinishErrorInput{
			LastError: mustChatLastErrorRawMessage(e.t, codersdk.ChatError{
				Message: msg,
				Kind:    codersdk.ChatErrorKindGeneric,
			}),
		})
		return err
	})
	require.NoError(e.t, err)
	return e.getChat(chatID)
}

func (e *chatTestEnv) subscribeSnapshot(chatID uuid.UUID, afterMessageID int64) []codersdk.ChatStreamEvent {
	e.t.Helper()
	snapshot, _, cancel, ok := e.server.Subscribe(e.ctx, chatID, nil, afterMessageID, 0)
	require.True(e.t, ok)
	cancel()
	return snapshot
}

func (e *chatTestEnv) waitChatTurnDebugRun(chatID uuid.UUID, minSteps int) (database.ChatDebugRun, []database.ChatDebugStep) {
	e.t.Helper()
	require.NoError(e.t, e.server.Close())
	debugCtx := testutil.Context(e.t, testutil.WaitLong)
	run := waitForDebugRun(debugCtx, e.t, e.db, chatID, string(codersdk.ChatDebugRunKindChatTurn), minSteps)
	steps, err := e.db.GetChatDebugStepsByRunID(debugCtx, run.ID)
	require.NoError(e.t, err)
	return run, steps
}

func newUnstartedActiveTestServer(
	t *testing.T,
	db database.Store,
	ps dbpubsub.Pubsub,
	overrides ...func(*chatd.Config),
) *chatd.Server {
	t.Helper()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	cfg := chatd.Config{
		Logger:                     logger,
		Database:                   db,
		ReplicaID:                  uuid.New(),
		PendingChatAcquireInterval: 10 * time.Millisecond,
		InFlightChatStaleAfter:     testutil.WaitSuperLong,
		Experiments:                codersdk.ExperimentsKnown,
		MCPHTTPClient:              testMCPHTTPClient(),
	}
	for _, o := range overrides {
		o(&cfg)
	}
	server := newChatdServer(t, ps, cfg)
	t.Cleanup(func() {
		require.NoError(t, server.Close())
	})
	return server
}

func (e *chatTestEnv) messages(chatID uuid.UUID) []database.ChatMessage {
	e.t.Helper()
	return chatMessages(e.ctx, e.t, e.db, chatID)
}

func (e *chatTestEnv) promptMessages(chatID uuid.UUID) []database.ChatMessage {
	e.t.Helper()
	messages, err := e.db.GetChatMessagesForPromptByChatID(e.ctx, chatID)
	require.NoError(e.t, err)
	return messages
}

func (e *chatTestEnv) toolParts(chatID uuid.UUID) []codersdk.ChatMessagePart {
	e.t.Helper()
	return chatToolParts(e.ctx, e.t, e.db, chatID)
}

func (e *chatTestEnv) getChat(chatID uuid.UUID) database.Chat {
	e.t.Helper()
	chat, err := e.db.GetChatByID(e.ctx, chatID)
	require.NoError(e.t, err)
	return chat
}

func (e *chatTestEnv) dbChat(seed database.Chat) database.Chat {
	e.t.Helper()
	if seed.OrganizationID == uuid.Nil {
		seed.OrganizationID = e.org.ID
	}
	if seed.OwnerID == uuid.Nil {
		seed.OwnerID = e.user.ID
	}
	if seed.LastModelConfigID == uuid.Nil {
		seed.LastModelConfigID = e.model.ID
	}
	return dbgen.Chat(e.t, e.db, seed)
}

func (e *chatTestEnv) insertMCPServer(slug, url string, opts ...func(*database.MCPServerConfig)) database.MCPServerConfig {
	e.t.Helper()
	cfg := database.MCPServerConfig{
		OrganizationID: e.org.ID,
		DisplayName:    slug,
		Slug:           slug,
		Url:            url,
		CreatedBy:      uuid.NullUUID{UUID: e.user.ID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: e.user.ID, Valid: true},
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	return dbgen.MCPServerConfig(e.t, e.db, cfg)
}

type openAIToolCallSpec struct {
	id   string
	name string
	args string
}

func openAIToolCallsChunk(calls ...openAIToolCallSpec) chattest.OpenAIChunk {
	first := chattest.OpenAIToolCallChunk(calls[0].name, calls[0].args)
	if calls[0].id != "" {
		first.Choices[0].ToolCalls[0].ID = calls[0].id
	}
	for i, c := range calls[1:] {
		tc := chattest.OpenAIToolCallChunk(c.name, c.args).Choices[0].ToolCalls[0]
		if c.id != "" {
			tc.ID = c.id
		}
		tc.Index = i + 1
		first.Choices[0].ToolCalls = append(first.Choices[0].ToolCalls, tc)
	}
	return first
}

func openAIResponses(resps ...chattest.OpenAIResponse) chattest.OpenAIHandler {
	var i atomic.Int32
	return func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
		idx := int(i.Add(1)) - 1
		if idx < len(resps) {
			return resps[idx]
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
	}
}

func openAIToolCallThenText(id, name, args, finalText string) chattest.OpenAIHandler {
	return openAIResponses(
		chattest.OpenAIStreamingResponse(openAIToolCallsChunk(openAIToolCallSpec{id: id, name: name, args: args})),
		chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks(finalText)...),
	)
}

func expectReadFile(conn *agentconnmock.MockAgentConn, path any, times int) {
	conn.EXPECT().ReadFileLines(gomock.Any(), path, int64(1), int64(0), gomock.Any()).
		Return(workspacesdk.ReadFileLinesResponse{
			Success:    true,
			FileSize:   12,
			TotalLines: 1,
			LinesRead:  1,
			Content:    "1\tpackage main",
		}, nil).
		Times(times)
}

func withAnthropicCompaction(
	t *testing.T,
	onCompaction func(*chattest.AnthropicRequest, string) chattest.AnthropicResponse,
	onStream func(*chattest.AnthropicRequest, string) chattest.AnthropicResponse,
) envOpt {
	return withRawAnthropic(func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
		body := anthropicRequestBody(t, *req)
		if strings.Contains(body, "You are performing a context compaction") {
			return onCompaction(req, body)
		}
		if !req.Stream {
			return chattest.AnthropicNonStreamingResponse("title")
		}
		return onStream(req, body)
	})
}

func anthropicContinuedAfterCompaction(inputTokens int, text string) chattest.AnthropicResponse {
	return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{
		InputTokens:  inputTokens,
		OutputTokens: 5,
	}, text)...)
}

func waitForDebugRun(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	kind string,
	minSteps int,
) database.ChatDebugRun {
	t.Helper()
	var matched []database.ChatDebugRun
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		runs, err := db.GetChatDebugRunsByChatID(ctx, database.GetChatDebugRunsByChatIDParams{
			ChatID:   chatID,
			LimitVal: 100,
		})
		if err != nil {
			return false
		}
		matched = matched[:0]
		for _, run := range runs {
			if run.Kind == kind {
				matched = append(matched, run)
			}
		}
		if len(matched) != 1 || !matched[0].FinishedAt.Valid {
			return false
		}
		if minSteps == 0 {
			return true
		}
		steps, err := db.GetChatDebugStepsByRunID(ctx, matched[0].ID)
		return err == nil && len(steps) >= minSteps
	}, testutil.IntervalFast)
	require.Len(t, matched, 1)
	return matched[0]
}

func hookEventConsumer[T any](t *testing.T, eventType agenthooks.EventType, handle func(w http.ResponseWriter, req agenthooks.Request, data T)) *hookConsumer {
	t.Helper()
	return newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
		var req agenthooks.Request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		if req.Type != eventType {
			_, err := w.Write([]byte(`{}`))
			require.NoError(t, err)
			return
		}
		handle(w, req, decodeHookData[T](t, req))
	})
}

type anthropicRequestRecorder struct {
	mu       sync.Mutex
	requests []chattest.AnthropicRequest
}

func newAnthropicRequestRecorder() *anthropicRequestRecorder {
	return &anthropicRequestRecorder{}
}

func (r *anthropicRequestRecorder) record(req *chattest.AnthropicRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, *req)
}

func (r *anthropicRequestRecorder) all() []chattest.AnthropicRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]chattest.AnthropicRequest(nil), r.requests...)
}

func filterAnthropicStreamingRequests(requests []chattest.AnthropicRequest) []chattest.AnthropicRequest {
	out := make([]chattest.AnthropicRequest, 0, len(requests))
	for _, req := range requests {
		if req.Stream {
			out = append(out, req)
		}
	}
	return out
}

func seedAnthropicChatDependencies(t *testing.T, db database.Store, baseURL string) (database.User, database.Organization, database.ChatModelConfig) {
	t.Helper()
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic}, func(params *database.InsertAIProviderParams) {
		params.BaseUrl = baseURL
	})
	dbgen.AIProviderKey(t, db, database.AIProviderKey{ProviderID: provider.ID})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "claude-sonnet-4-20250514",
		IsDefault:      true,
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	})
	return user, org, model
}

func anthropicMessageHasEphemeralCacheControl(t *testing.T, message chattest.AnthropicRequestMessage) bool {
	t.Helper()
	return strings.Contains(string(message.Content), `"cache_control":{"type":"ephemeral"}`)
}

func anthropicRequestBody(t *testing.T, req chattest.AnthropicRequest) string {
	t.Helper()
	data, err := json.Marshal(req.Messages)
	require.NoError(t, err)
	return string(data)
}

func singleChatMessageInsertParams(
	chatID uuid.UUID,
	role database.ChatMessageRole,
	content pqtype.NullRawMessage,
	modelConfigID uuid.UUID,
	createdBy uuid.UUID,
) database.InsertChatMessagesParams {
	params := database.InsertChatMessagesParams{ChatID: chatID}
	appendChatMessageInsertParams(&params, role, content, modelConfigID, createdBy)
	return params
}

// appendChatMessageInsertParams adds one visible message with no usage
// data to params, so many messages can be written in a single
// InsertChatMessages call.
func appendChatMessageInsertParams(
	params *database.InsertChatMessagesParams,
	role database.ChatMessageRole,
	content pqtype.NullRawMessage,
	modelConfigID uuid.UUID,
	createdBy uuid.UUID,
) {
	params.CreatedBy = append(params.CreatedBy, createdBy)
	params.ModelConfigID = append(params.ModelConfigID, modelConfigID)
	params.ReasoningEffort = append(params.ReasoningEffort, "")
	params.Role = append(params.Role, role)
	params.Content = append(params.Content, string(content.RawMessage))
	params.ContentVersion = append(params.ContentVersion, chatprompt.CurrentContentVersion)
	params.Visibility = append(params.Visibility, database.ChatMessageVisibilityBoth)
	params.InputTokens = append(params.InputTokens, 0)
	params.OutputTokens = append(params.OutputTokens, 0)
	params.TotalTokens = append(params.TotalTokens, 0)
	params.ReasoningTokens = append(params.ReasoningTokens, 0)
	params.CacheCreationTokens = append(params.CacheCreationTokens, 0)
	params.CacheReadTokens = append(params.CacheReadTokens, 0)
	params.ContextLimit = append(params.ContextLimit, 0)
	params.Compressed = append(params.Compressed, false)
	params.RuntimeMs = append(params.RuntimeMs, 0)
}

func insertSystemTextMessage(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	text string,
	modelID uuid.UUID,
) {
	t.Helper()
	content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	params := singleChatMessageInsertParams(
		chatID,
		database.ChatMessageRoleSystem,
		content,
		modelID,
		uuid.Nil,
	)
	_, err = db.InsertChatMessages(ctx, params)
	require.NoError(t, err)
}

func insertOrphanProviderToolCall(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID, modelID uuid.UUID) {
	t.Helper()
	reasoningMetadata, err := json.Marshal(fantasy.ProviderMetadata{
		fantasyanthropic.Name: &fantasyanthropic.ReasoningOptionMetadata{RedactedData: "redacted-payload"},
	})
	require.NoError(t, err)
	parts := []codersdk.ChatMessagePart{
		{
			Type:             codersdk.ChatMessagePartTypeReasoning,
			ProviderMetadata: reasoningMetadata,
		},
		{
			Type:             codersdk.ChatMessagePartTypeToolCall,
			ToolCallID:       "ws-orphan",
			ToolName:         "web_search",
			Args:             json.RawMessage(`{"query":"coder"}`),
			ProviderExecuted: true,
		},
		codersdk.ChatMessageText("partial"),
	}
	content, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	params := singleChatMessageInsertParams(
		chatID,
		database.ChatMessageRoleAssistant,
		content,
		modelID,
		uuid.Nil,
	)
	_, err = db.InsertChatMessages(ctx, params)
	require.NoError(t, err)
}

func createChatThroughServer(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	server *chatd.Server,
	orgID uuid.UUID,
	userID uuid.UUID,
	modelID uuid.UUID,
	text string,
) database.Chat {
	t.Helper()
	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     orgID,
		OwnerID:            userID,
		Title:              "test chat",
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)},
		ModelConfigID:      modelID,
	})
	require.NoError(t, err)
	return chat
}

func waitForChatStatus(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID, status database.ChatStatus) database.Chat {
	t.Helper()
	var chat database.Chat
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		latest, err := db.GetChatByID(ctx, chatID)
		if err != nil {
			return false
		}
		chat = latest
		return latest.Status == status && !latest.WorkerID.Valid && !latest.RunnerID.Valid
	}, testutil.IntervalFast)
	return chat
}

func chatMessages(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) []database.ChatMessage {
	t.Helper()
	messages, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chatID})
	require.NoError(t, err)
	return messages
}

func requireTextPart(t *testing.T, msg database.ChatMessage, text string) {
	t.Helper()
	parts, err := chatprompt.ParseContent(msg)
	require.NoError(t, err)
	for _, part := range parts {
		if part.Type == codersdk.ChatMessagePartTypeText && part.Text == text {
			return
		}
	}
	t.Fatalf("missing text part %q in message %d", text, msg.ID)
}
