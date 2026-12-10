package chatd_test

import (
	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/safedial"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	io_prometheus_client "github.com/prometheus/client_model/go"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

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

type recordedOpenAIRequest struct {
	Messages []chattest.OpenAIMessage
	Tools    []string
	// Offered is Tools plus the deferred MCP tools listed in the
	// find_tools catalog.
	Offered       []string
	Store         *bool
	ContentLength int64
}

func testMCPHTTPClient() *http.Client {
	return safedial.NewHTTPClient(nil, safedial.WithAllowedPrefixes(
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("::1/128"),
	))
}

func chatAIGatewayTransportFactoryPointer(factory aibridge.TransportFactory) *atomic.Pointer[aibridge.TransportFactory] {
	var factoryPtr atomic.Pointer[aibridge.TransportFactory]
	factoryPtr.Store(&factory)
	return &factoryPtr
}

func openAIToolName(tool chattest.OpenAITool) string {
	return cmp.Or(tool.Function.Name, tool.Name, tool.Type)
}

// offeredToolNames returns the tools a request advertises plus the
// deferred MCP tools listed in its find_tools catalog, so tests of which
// tools a turn offers do not depend on schema deferral. It runs in mock
// server handler goroutines, so a body that does not parse fails the
// test through assert, not require.
func offeredToolNames(t testing.TB, req *chattest.OpenAIRequest) []string {
	t.Helper()
	names := make([]string, 0, len(req.Tools))
	for _, tool := range req.Tools {
		names = append(names, openAIToolName(tool))
	}
	// The typed request omits tool descriptions, which carry the catalog.
	var body struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Function    struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"function"`
		} `json:"tools"`
	}
	if !assert.NoError(t, json.Unmarshal(req.RawBody, &body), "parse the request body for the find_tools catalog") {
		return names
	}
	for _, tool := range body.Tools {
		if cmp.Or(tool.Function.Name, tool.Name) != chattool.FindToolsName {
			continue
		}
		for _, line := range strings.Split(cmp.Or(tool.Function.Description, tool.Description), "\n") {
			entry, ok := strings.CutPrefix(line, "- ")
			if !ok {
				continue
			}
			if name, _, ok := strings.Cut(entry, " - "); ok {
				names = append(names, name)
			}
		}
	}
	return names
}

func newTestMCPServer(name string) *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: name, Version: "1.0.0"}, nil)
}

func addTestMCPTextTool(server *mcp.Server, name, description, outputPrefix string) {
	server.AddTool(&mcp.Tool{
		Name:        name,
		Description: description,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"input": map[string]any{
					"type":        "string",
					"description": "The input string",
				},
			},
			"required": []string{"input"},
		},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var arguments map[string]any
		_ = json.Unmarshal(req.Params.Arguments, &arguments)
		input, _ := arguments["input"].(string)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: outputPrefix + input}},
		}, nil
	})
}

func testMCPHTTPHandler(server *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true})
}

func mustChatLastErrorRawMessage(t testing.TB, payload codersdk.ChatError) pqtype.NullRawMessage {
	t.Helper()

	encoded, err := json.Marshal(payload)
	require.NoError(t, err)
	return pqtype.NullRawMessage{RawMessage: encoded, Valid: true}
}

func requireChatLastErrorPayload(t testing.TB, raw pqtype.NullRawMessage) codersdk.ChatError {
	t.Helper()
	require.True(t, raw.Valid, "last error should be set")

	var payload codersdk.ChatError
	require.NoError(t, json.Unmarshal(raw.RawMessage, &payload))
	return payload
}

func chatLastErrorMessage(raw pqtype.NullRawMessage) string {
	if !raw.Valid {
		return ""
	}

	var payload codersdk.ChatError
	if err := json.Unmarshal(raw.RawMessage, &payload); err == nil && payload.Message != "" {
		return payload.Message
	}
	return string(raw.RawMessage)
}

func recordOpenAIRequest(t testing.TB, req *chattest.OpenAIRequest) recordedOpenAIRequest {
	t.Helper()
	messages := append([]chattest.OpenAIMessage(nil), req.Messages...)
	tools := make([]string, 0, len(req.Tools))
	for _, tool := range req.Tools {
		tools = append(tools, openAIToolName(tool))
	}

	var store *bool
	if req.Store != nil {
		value := *req.Store
		store = &value
	}

	var contentLength int64
	if req.Request != nil {
		contentLength = req.ContentLength
	}

	return recordedOpenAIRequest{
		Messages:      messages,
		Tools:         tools,
		Offered:       offeredToolNames(t, req),
		Store:         store,
		ContentLength: contentLength,
	}
}

func requestHasSystemSubstring(req recordedOpenAIRequest, want string) bool {
	for _, msg := range req.Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, want) {
			return true
		}
	}
	return false
}

func newWorkspaceToolTestServer(
	t *testing.T,
	db database.Store,
	ps dbpubsub.Pubsub,
	agentID uuid.UUID,
	planContent string,
	overrides ...func(cfg *chatd.Config),
) *chatd.Server {
	t.Helper()

	ctrl := gomock.NewController(t)
	mockConn := agentconnmock.NewMockAgentConn(ctrl)
	mockConn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
	mockConn.EXPECT().ContextConfig(gomock.Any()).
		Return(workspacesdk.ContextConfigResponse{}, xerrors.New("not supported")).AnyTimes()
	mockConn.EXPECT().LS(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(workspacesdk.LSResponse{AbsolutePathString: "/home/coder"}, nil).AnyTimes()
	mockConn.EXPECT().ReadFile(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, path string, _, _ int64) (io.ReadCloser, string, error) {
			if strings.HasPrefix(path, "/home/coder/.coder/plans/PLAN-") || path == "/home/coder/PLAN.md" {
				return io.NopCloser(strings.NewReader(planContent)), "", nil
			}
			return io.NopCloser(strings.NewReader("")), "", nil
		}).AnyTimes()

	configOverrides := append([]func(cfg *chatd.Config){
		func(cfg *chatd.Config) {
			cfg.AgentConn = func(_ context.Context, gotAgentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, agentID, gotAgentID)
				return mockConn, func() {}, nil
			}
		},
	}, overrides...)
	return newActiveTestServer(t, db, ps, configOverrides...)
}

type openAIRequestRecorder struct {
	mu       sync.Mutex
	requests [][]chattest.OpenAIMessage
}

func (r *openAIRequestRecorder) record(req *chattest.OpenAIRequest) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, append([]chattest.OpenAIMessage(nil), req.Messages...))
	return len(r.requests)
}

func (r *openAIRequestRecorder) messages() [][]chattest.OpenAIMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]chattest.OpenAIMessage(nil), r.requests...)
}

func (r *openAIRequestRecorder) userTexts() [][]string {
	var out [][]string
	for _, messages := range r.messages() {
		texts := []string{}
		for _, message := range messages {
			if message.Role == "user" {
				texts = append(texts, message.Content)
			}
		}
		out = append(out, texts)
	}
	return out
}

func chatUserTexts(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) []string {
	t.Helper()
	var texts []string
	for _, message := range chatMessages(ctx, t, db, chatID) {
		if message.Role != database.ChatMessageRoleUser {
			continue
		}
		parts, err := chatprompt.ParseContent(message)
		require.NoError(t, err)
		for _, part := range parts {
			if part.Type == codersdk.ChatMessagePartTypeText {
				texts = append(texts, part.Text)
			}
		}
	}
	return texts
}

// filterMessageEvents returns only the Message-type events from a
// snapshot slice, which is useful for ignoring status / queue events.
func filterMessageEvents(events []codersdk.ChatStreamEvent) []codersdk.ChatStreamEvent {
	return slice.Filter(events, func(e codersdk.ChatStreamEvent) bool {
		return e.Type == codersdk.ChatStreamEventTypeMessage
	})
}

type failChatBindStore struct{ database.Store }

func (s failChatBindStore) InTx(f func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error { return f(failChatBindStore{tx}) }, opts)
}

func (failChatBindStore) UpdateChatWorkspaceBinding(context.Context, database.UpdateChatWorkspaceBindingParams) (database.Chat, error) {
	return database.Chat{}, xerrors.New("bind fails")
}

// waitForChatProcessed waits for the chat worker to fully handle a
// wake for the given chat. It polls until the chat leaves the running
// state (the worker has finished the turn and updated the DB), then
// calls WaitUntilIdleForTest so tracked background work settles.
func waitForChatProcessed(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	server *chatd.Server,
) {
	t.Helper()
	require.Eventually(t, func() bool {
		c, err := db.GetChatByID(ctx, chatID)
		if err != nil {
			return false
		}
		// Wait until the chat reaches a settled state (not being
		// processed). This guarantees the wake was picked up and its
		// background work registered before WaitUntilIdleForTest
		// checks for idleness.
		return c.Status != database.ChatStatusRunning
	}, testutil.WaitShort, testutil.IntervalFast)
	require.NoError(t, chatd.WaitUntilIdleForTest(ctx, server))
}

func newChatdServer(t testing.TB, ps dbpubsub.Pubsub, cfg chatd.Config) *chatd.Server {
	t.Helper()
	server, err := chatd.New(ps, cfg)
	require.NoError(t, err)
	return server
}

// newTestServer creates a passive server whose periodic chat
// acquisition is effectively disabled, so chats are only processed in
// response to explicit wakes.
func newTestServer(
	t *testing.T,
	db database.Store,
	ps dbpubsub.Pubsub,
	replicaID uuid.UUID,
	overrides ...func(*chatd.Config),
) *chatd.Server {
	t.Helper()

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	cfg := chatd.Config{
		Logger:                     logger,
		Database:                   db,
		ReplicaID:                  replicaID,
		PendingChatAcquireInterval: testutil.WaitLong,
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

func highUsageTextResponse(text string) chattest.AnthropicResponse {
	return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{
		InputTokens:  80,
		OutputTokens: 5,
	}, text)...)
}

func anthropicCompactionResponse(t testing.TB, req *chattest.AnthropicRequest, text string) chattest.AnthropicResponse {
	t.Helper()
	require.True(t, req.Stream)
	// The summary cap is the configured cap bounded by the remaining
	// context window, so it varies per test fixture; exact
	// values are pinned in the chatloop unit tests and the hook test.
	require.Positive(t, req.MaxTokens)
	return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks(text)...)
}

func highUsageReadFileResponse(path string) chattest.AnthropicResponse {
	return readFileResponseWithInputTokens(path, 80)
}

func readFileResponseWithInputTokens(path string, inputTokens int) chattest.AnthropicResponse {
	chunks := chattest.AnthropicToolCallChunks("read_file", fmt.Sprintf(`{"path":%q}`, path))
	for i := range chunks {
		if chunks[i].Type == "message_start" {
			chunks[i].Message.Usage = map[string]int{"input_tokens": inputTokens}
		}
		if chunks[i].Type == "message_delta" {
			chunks[i].UsageMap = map[string]int{"output_tokens": 5}
		}
	}
	return chattest.AnthropicStreamingResponse(chunks...)
}

type compressedCompactionMessages struct {
	summaries []database.ChatMessage
	calls     []database.ChatMessage
	results   []database.ChatMessage
}

func compressedChatSummarizedMessages(t *testing.T, messages []database.ChatMessage) compressedCompactionMessages {
	t.Helper()
	seen := map[int64]bool{}
	var out compressedCompactionMessages
	for _, msg := range messages {
		if !msg.Compressed || seen[msg.ID] {
			continue
		}
		seen[msg.ID] = true
		parts, err := chatprompt.ParseContent(msg)
		require.NoError(t, err)
		for _, part := range parts {
			switch part.Type {
			case codersdk.ChatMessagePartTypeText:
				if msg.Role == database.ChatMessageRoleUser {
					out.summaries = append(out.summaries, msg)
				}
			case codersdk.ChatMessagePartTypeToolCall:
				if part.ToolName == "chat_summarized" {
					out.calls = append(out.calls, msg)
				}
			case codersdk.ChatMessagePartTypeToolResult:
				if part.ToolName == "chat_summarized" {
					out.results = append(out.results, msg)
				}
			}
		}
	}
	return out
}

func compressedChatClearedMessages(t *testing.T, messages []database.ChatMessage) compressedCompactionMessages {
	t.Helper()
	seen := map[int64]bool{}
	var out compressedCompactionMessages
	for _, msg := range messages {
		if !msg.Compressed || seen[msg.ID] {
			continue
		}
		seen[msg.ID] = true
		parts, err := chatprompt.ParseContent(msg)
		require.NoError(t, err)
		for _, part := range parts {
			switch part.Type {
			case codersdk.ChatMessagePartTypeText:
				if msg.Role == database.ChatMessageRoleUser {
					out.summaries = append(out.summaries, msg)
				}
			case codersdk.ChatMessagePartTypeToolCall:
				if part.ToolName == "chat_cleared" {
					out.calls = append(out.calls, msg)
				}
			case codersdk.ChatMessagePartTypeToolResult:
				if part.ToolName == "chat_cleared" {
					out.results = append(out.results, msg)
				}
			}
		}
	}
	return out
}

func messageText(t *testing.T, msg database.ChatMessage) string {
	t.Helper()
	parts, err := chatprompt.ParseContent(msg)
	require.NoError(t, err)
	var builder strings.Builder
	for _, part := range parts {
		if part.Type == codersdk.ChatMessagePartTypeText {
			_, _ = builder.WriteString(part.Text)
		}
	}
	return builder.String()
}

func singlePartOfType(t *testing.T, msg database.ChatMessage, typ codersdk.ChatMessagePartType) codersdk.ChatMessagePart {
	t.Helper()
	parts, err := chatprompt.ParseContent(msg)
	require.NoError(t, err)
	var matches []codersdk.ChatMessagePart
	for _, part := range parts {
		if part.Type == typ {
			matches = append(matches, part)
		}
	}
	require.Len(t, matches, 1)
	return matches[0]
}

func userMessageForTest(
	t *testing.T,
	text string,
	modelID uuid.UUID,
	createdBy uuid.UUID,
	apiKeyID string,
) chatstate.Message {
	t.Helper()
	content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	return chatstate.Message{
		Role:           database.ChatMessageRoleUser,
		Content:        content,
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		ModelConfigID:  uuid.NullUUID{UUID: modelID, Valid: true},
		CreatedBy:      uuid.NullUUID{UUID: createdBy, Valid: true},
	}
}

func assistantMessageForTest(
	t *testing.T,
	parts []codersdk.ChatMessagePart,
	modelID uuid.UUID,
) chatstate.Message {
	t.Helper()
	content, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	return chatstate.Message{
		Role:           database.ChatMessageRoleAssistant,
		Content:        content,
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		ModelConfigID:  uuid.NullUUID{UUID: modelID, Valid: true},
	}
}

func toolMessageForTest(
	t *testing.T,
	parts []codersdk.ChatMessagePart,
	modelID uuid.UUID,
) chatstate.Message {
	t.Helper()
	content, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	return chatstate.Message{
		Role:           database.ChatMessageRoleTool,
		Content:        content,
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		ModelConfigID:  uuid.NullUUID{UUID: modelID, Valid: true},
	}
}

func setupToolExecutionAgentConn(
	t *testing.T,
	mockConn *agentconnmock.MockAgentConn,
) {
	t.Helper()
	mockConn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
	mockConn.EXPECT().ContextConfig(gomock.Any()).
		Return(workspacesdk.ContextConfigResponse{}, xerrors.New("not supported")).AnyTimes()
	mockConn.EXPECT().LS(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(workspacesdk.LSResponse{AbsolutePathString: "/home/coder"}, nil).AnyTimes()
	mockConn.EXPECT().ReadFile(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(io.NopCloser(strings.NewReader("")), "", nil).AnyTimes()
}

func dynamicToolJSON(t *testing.T, name string) []byte {
	t.Helper()
	encoded, err := json.Marshal([]mcp.Tool{{
		Name:        name,
		Description: "A test dynamic tool.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string"},
			},
		},
	}})
	require.NoError(t, err)
	return encoded
}

func toolResultPartExists(parts []codersdk.ChatMessagePart, toolName string) bool {
	for _, part := range parts {
		if part.Type == codersdk.ChatMessagePartTypeToolResult && part.ToolName == toolName {
			return true
		}
	}
	return false
}

func chatToolParts(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
) []codersdk.ChatMessagePart {
	t.Helper()
	var parts []codersdk.ChatMessagePart
	for _, msg := range chatMessages(ctx, t, db, chatID) {
		parsed, err := chatprompt.ParseContent(msg)
		require.NoError(t, err)
		for _, part := range parsed {
			if part.Type == codersdk.ChatMessagePartTypeToolCall ||
				part.Type == codersdk.ChatMessagePartTypeToolResult {
				parts = append(parts, part)
			}
		}
	}
	return parts
}

func requireToolCallPart(
	t *testing.T,
	parts []codersdk.ChatMessagePart,
	toolName string,
) codersdk.ChatMessagePart {
	t.Helper()
	for _, part := range parts {
		if part.Type == codersdk.ChatMessagePartTypeToolCall && part.ToolName == toolName {
			return part
		}
	}
	t.Fatalf("missing tool-call part for %q", toolName)
	return codersdk.ChatMessagePart{}
}

func requireToolResultPart(
	t *testing.T,
	parts []codersdk.ChatMessagePart,
	toolName string,
) codersdk.ChatMessagePart {
	t.Helper()
	for _, part := range parts {
		if part.Type == codersdk.ChatMessagePartTypeToolResult && part.ToolName == toolName {
			return part
		}
	}
	t.Fatalf("missing tool-result part for %q", toolName)
	return codersdk.ChatMessagePart{}
}

func openAIMessagesContain(messages []chattest.OpenAIMessage, text string) bool {
	for _, msg := range messages {
		if strings.Contains(msg.Content, text) {
			return true
		}
	}
	return false
}

func requireChatdMetricCounter(
	t *testing.T,
	reg *prometheus.Registry,
	name string,
	wantValue float64,
	wantLabels map[string]string,
) {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := metricLabels(metric)
			if !metricLabelsMatch(labels, wantLabels) {
				continue
			}
			require.Equal(t, wantValue, metric.GetCounter().GetValue())
			return
		}
		t.Fatalf("metric %s with labels %v not found", name, wantLabels)
	}
	t.Fatalf("metric %s not found", name)
}

type chatdMetricHistogramRequirement struct {
	PositiveSum bool
}

func requireChatdMetricHistogram(
	t *testing.T,
	reg *prometheus.Registry,
	name string,
	wantSampleCount uint64,
	wantLabels map[string]string,
	requirement chatdMetricHistogramRequirement,
) {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := metricLabels(metric)
			if !metricLabelsMatch(labels, wantLabels) {
				continue
			}
			histogram := metric.GetHistogram()
			require.Equal(t, wantSampleCount, histogram.GetSampleCount())
			if requirement.PositiveSum {
				require.Positive(t, histogram.GetSampleSum())
			}
			return
		}
		t.Fatalf("metric %s with labels %v not found", name, wantLabels)
	}
	t.Fatalf("metric %s not found", name)
}

func metricLabels(metric interface {
	GetLabel() []*io_prometheus_client.LabelPair
},
) map[string]string {
	labels := map[string]string{}
	for _, label := range metric.GetLabel() {
		labels[label.GetName()] = label.GetValue()
	}
	return labels
}

func metricLabelsMatch(labels, wantLabels map[string]string) bool {
	for key, value := range wantLabels {
		if labels[key] != value {
			return false
		}
	}
	return true
}

func enableAnthropicWebSearchForTest(
	t *testing.T,
	db database.Store,
	model database.ChatModelConfig,
) database.ChatModelConfig {
	t.Helper()
	webSearchEnabled := true
	return updateChatModelCallConfig(t, db, model, codersdk.ChatModelCallConfig{
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			Anthropic: &codersdk.ChatModelAnthropicProviderOptions{
				WebSearchEnabled: &webSearchEnabled,
			},
		},
	})
}

func anthropicMessageStartChunk(messageID string) chattest.AnthropicChunk {
	return chattest.AnthropicChunk{
		Type: "message_start",
		Message: chattest.AnthropicChunkMessage{
			ID:    messageID,
			Type:  "message",
			Role:  "assistant",
			Model: "claude-3-opus-20240229",
		},
	}
}

func anthropicServerToolUseChunks(
	toolCallID string,
	toolName string,
	input json.RawMessage,
	stopReason string,
) []chattest.AnthropicChunk {
	chunks := []chattest.AnthropicChunk{
		anthropicMessageStartChunk("msg-" + toolCallID),
	}
	chunks = append(chunks, anthropicServerToolUseChunksWithoutMessageEnvelope(0, toolCallID, toolName, input)...)
	chunks = append(chunks,
		chattest.AnthropicChunk{
			Type:       "message_delta",
			StopReason: stopReason,
			Usage:      chattest.AnthropicUsage{InputTokens: 10, OutputTokens: 5},
		},
		chattest.AnthropicChunk{Type: "message_stop"},
	)
	return chunks
}

func anthropicServerToolUseChunksWithoutMessageEnvelope(
	index int,
	toolCallID string,
	toolName string,
	input json.RawMessage,
) []chattest.AnthropicChunk {
	return []chattest.AnthropicChunk{
		{
			Type:  "content_block_start",
			Index: index,
			ContentBlock: chattest.AnthropicContentBlock{
				Type:  "server_tool_use",
				ID:    toolCallID,
				Name:  toolName,
				Input: input,
			},
		},
		{
			Type:  "content_block_stop",
			Index: index,
		},
	}
}

func anthropicToolUseChunksWithoutMessageEnvelope(
	index int,
	toolCallID string,
	toolName string,
	input string,
) []chattest.AnthropicChunk {
	return []chattest.AnthropicChunk{
		{
			Type:  "content_block_start",
			Index: index,
			ContentBlock: chattest.AnthropicContentBlock{
				Type:  "tool_use",
				ID:    toolCallID,
				Name:  toolName,
				Input: json.RawMessage(`{}`),
			},
		},
		{
			Type:  "content_block_delta",
			Index: index,
			Delta: chattest.AnthropicDeltaBlock{
				Type:        "input_json_delta",
				PartialJSON: input,
			},
		},
		{
			Type:  "content_block_stop",
			Index: index,
		},
	}
}

func anthropicWebSearchPairChunks(
	toolCallID string,
	queryInput string,
	text string,
	stopReason string,
) []chattest.AnthropicChunk {
	resultContent := []map[string]any{{
		"type":              "web_search_result",
		"url":               "https://example.com/coder",
		"title":             "Coder",
		"encrypted_content": "encrypted-coder",
	}}
	chunks := []chattest.AnthropicChunk{
		anthropicMessageStartChunk("msg-" + toolCallID),
	}
	chunks = append(chunks, anthropicServerToolUseChunksWithoutMessageEnvelope(0, toolCallID, "web_search", json.RawMessage(queryInput))...)
	chunks = append(chunks,
		chattest.AnthropicChunk{
			Type:  "content_block_start",
			Index: 1,
			ContentBlock: chattest.AnthropicContentBlock{
				Type:      "web_search_tool_result",
				ToolUseID: toolCallID,
				Content:   resultContent,
			},
		},
		chattest.AnthropicChunk{Type: "content_block_stop", Index: 1},
		chattest.AnthropicChunk{
			Type:  "content_block_start",
			Index: 2,
			ContentBlock: chattest.AnthropicContentBlock{
				Type: "text",
			},
		},
		chattest.AnthropicChunk{
			Type:  "content_block_delta",
			Index: 2,
			Delta: chattest.AnthropicDeltaBlock{
				Type: "text_delta",
				Text: text,
			},
		},
		chattest.AnthropicChunk{Type: "content_block_stop", Index: 2},
		chattest.AnthropicChunk{
			Type:       "message_delta",
			StopReason: stopReason,
			Usage:      chattest.AnthropicUsage{InputTokens: 10, OutputTokens: 5},
		},
		chattest.AnthropicChunk{Type: "message_stop"},
	)
	return chunks
}

func toolPartExists(parts []codersdk.ChatMessagePart, toolName string) bool {
	for _, part := range parts {
		if (part.Type == codersdk.ChatMessagePartTypeToolCall || part.Type == codersdk.ChatMessagePartTypeToolResult) &&
			part.ToolName == toolName {
			return true
		}
	}
	return false
}

func updateChatModelCompressionThreshold(t *testing.T, db database.Store, model database.ChatModelConfig, contextLimit int64, threshold int32) database.ChatModelConfig {
	t.Helper()
	model.ContextLimit = contextLimit
	model.CompressionThreshold = threshold
	updated, err := db.UpdateChatModelConfig(context.Background(), database.UpdateChatModelConfigParams{
		ID:                   model.ID,
		DisplayName:          model.DisplayName,
		Model:                model.Model,
		Enabled:              model.Enabled,
		ContextLimit:         model.ContextLimit,
		CompressionThreshold: model.CompressionThreshold,
		Options:              model.Options,
		AIProviderID:         model.AIProviderID,
	})
	require.NoError(t, err)
	return updated
}

func updateChatModelContextLimit(t *testing.T, db database.Store, model database.ChatModelConfig) database.ChatModelConfig {
	t.Helper()
	updated, err := db.UpdateChatModelConfig(context.Background(), database.UpdateChatModelConfigParams{
		ID:                   model.ID,
		DisplayName:          model.DisplayName,
		Model:                model.Model,
		Enabled:              model.Enabled,
		ContextLimit:         model.ContextLimit,
		CompressionThreshold: model.CompressionThreshold,
		Options:              model.Options,
		AIProviderID:         model.AIProviderID,
	})
	require.NoError(t, err)
	return updated
}

func updateChatModelCallConfig(t *testing.T, db database.Store, model database.ChatModelConfig, callConfig codersdk.ChatModelCallConfig) database.ChatModelConfig {
	t.Helper()
	options, err := json.Marshal(callConfig)
	require.NoError(t, err)
	updated, err := db.UpdateChatModelConfig(context.Background(), database.UpdateChatModelConfigParams{
		ID:                   model.ID,
		DisplayName:          model.DisplayName,
		Model:                model.Model,
		Enabled:              model.Enabled,
		ContextLimit:         model.ContextLimit,
		CompressionThreshold: model.CompressionThreshold,
		Options:              options,
		AIProviderID:         model.AIProviderID,
	})
	require.NoError(t, err)
	return updated
}

func insertAssistantTextMessage(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	text string,
	modelID uuid.UUID,
) {
	t.Helper()
	insertChatMessageParts(ctx, t, db, chatID, database.ChatMessageRoleAssistant, modelID, uuid.Nil, []codersdk.ChatMessagePart{
		codersdk.ChatMessageText(text),
	})
}

func insertProviderToolPairMessageWithLocalTool(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	modelID uuid.UUID,
	toolCallID string,
) {
	t.Helper()
	metadata, err := json.Marshal(fantasy.ProviderMetadata{
		fantasyanthropic.Name: &fantasyanthropic.WebSearchResultMetadata{
			Results: []fantasyanthropic.WebSearchResultItem{{
				URL:              "https://example.com",
				Title:            "Example",
				EncryptedContent: "encrypted",
			}},
		},
	})
	require.NoError(t, err)
	parts := []codersdk.ChatMessagePart{
		{
			Type:             codersdk.ChatMessagePartTypeToolCall,
			ToolCallID:       toolCallID,
			ToolName:         "web_search",
			Args:             json.RawMessage(`{"query":"coder"}`),
			ProviderExecuted: true,
		},
		{
			Type:             codersdk.ChatMessagePartTypeToolResult,
			ToolCallID:       toolCallID,
			ToolName:         "web_search",
			Result:           json.RawMessage(`"ok"`),
			ProviderExecuted: true,
			ProviderMetadata: metadata,
		},
	}
	parts = append(parts, codersdk.ChatMessagePart{
		Type:       codersdk.ChatMessagePartTypeToolCall,
		ToolCallID: "tc-1",
		ToolName:   "read_file",
		Args:       json.RawMessage(`{"path":"main.go"}`),
	})
	insertChatMessageParts(ctx, t, db, chatID, database.ChatMessageRoleAssistant, modelID, uuid.Nil, parts)
	insertChatMessageParts(ctx, t, db, chatID, database.ChatMessageRoleTool, modelID, uuid.Nil, []codersdk.ChatMessagePart{
		{
			Type:       codersdk.ChatMessagePartTypeToolResult,
			ToolCallID: "tc-1",
			ToolName:   "read_file",
			Result:     json.RawMessage(`"file"`),
		},
	})
}

func insertChatMessageParts(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	role database.ChatMessageRole,
	modelID uuid.UUID,
	createdBy uuid.UUID,
	parts []codersdk.ChatMessagePart,
) database.ChatMessage {
	t.Helper()
	content, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	params := singleChatMessageInsertParams(
		chatID,
		role,
		content,
		modelID,
		createdBy,
	)
	messages, err := db.InsertChatMessages(ctx, params)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	return database.ChatMessage(messages[0])
}

func anthropicRequestToolNames(req chattest.AnthropicRequest) []string {
	names := make([]string, 0, len(req.Tools))
	for _, tool := range req.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func anthropicRequestContainsPromptSentinel(t *testing.T, req chattest.AnthropicRequest) bool {
	t.Helper()
	body := anthropicRequestBody(t, req)
	return strings.Contains(body, "__chatd_agent_prompt_sentinel_")
}

func reasoningPartsFromMessage(t *testing.T, msg database.ChatMessage) []codersdk.ChatMessagePart {
	t.Helper()
	parts, err := chatprompt.ParseContent(msg)
	require.NoError(t, err)
	var reasoning []codersdk.ChatMessagePart
	for _, part := range parts {
		if part.Type == codersdk.ChatMessagePartTypeReasoning {
			reasoning = append(reasoning, part)
		}
	}
	return reasoning
}

// newDebugEnabledTestServer creates a passive test server with
// AlwaysEnableDebugLogs=true so that IsEnabled(ctx, chatID, ownerID)
// always returns true regardless of runtime admin config. This lets
// chatd-level integration tests exercise the debug cleanup wiring
// without seeding the admin/user opt-in settings tables.
func newDebugEnabledTestServer(
	t *testing.T,
	db database.Store,
	ps dbpubsub.Pubsub,
	replicaID uuid.UUID,
) *chatd.Server {
	t.Helper()

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	server := newChatdServer(t, ps, chatd.Config{
		Logger:                     logger,
		Database:                   db,
		ReplicaID:                  replicaID,
		PendingChatAcquireInterval: testutil.WaitLong,
		AlwaysEnableDebugLogs:      true,
	})
	t.Cleanup(func() {
		require.NoError(t, server.Close())
	})
	return server
}

// newActiveTestServer creates a chatd server that actively polls for
// and processes pending chats. Use this instead of newTestServer when
// the test needs the chat loop to actually run. Optional config
// overrides are applied after the defaults.
func newActiveTestServer(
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
	server.Start()
	t.Cleanup(func() {
		require.NoError(t, server.Close())
	})
	return server
}

// sinkFieldValue returns the value of the named field from a captured log
// entry.
func sinkFieldValue(fields slog.Map, name string) (any, bool) {
	for _, f := range fields {
		if f.Name == name {
			return f.Value, true
		}
	}
	return nil, false
}

func seedChatDependencies(
	t *testing.T,
	db database.Store,
) (database.User, database.Organization, database.ChatModelConfig) {
	t.Helper()
	openAIURL := chattest.OpenAI(t)
	return seedChatDependenciesWithProvider(t, db, "openai", openAIURL)
}

// seedChatDependenciesWithProvider creates a user, organization,
// chat provider, and model config for the given provider type and
// base URL.
func seedChatDependenciesWithProvider(
	t *testing.T,
	db database.Store,
	provider string,
	baseURL string,
) (database.User, database.Organization, database.ChatModelConfig) {
	t.Helper()

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         user.ID,
		OrganizationID: org.ID,
	})
	providerConfig := dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:    provider,
		DisplayName: provider,
		BaseUrl:     baseURL,
	})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: providerConfig.ID, Valid: true},
		IsDefault:      true,
		OrganizationID: org.ID,
	})
	return user, org, model
}

func seedChatDependenciesWithProviderPolicy(
	t *testing.T,
	db database.Store,
	provider string,
	baseURL string,
	apiKey string,
	centralAPIKeyEnabled bool,
	allowUserAPIKey bool,
	allowCentralAPIKeyFallback bool,
) (database.User, database.Organization, database.ChatProvider, database.ChatModelConfig) {
	t.Helper()

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         user.ID,
		OrganizationID: org.ID,
	})
	providerConfig := dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:    provider,
		DisplayName: provider,
		BaseUrl:     baseURL,
		CreatedBy:   uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:     true,
	}, func(p *database.InsertChatProviderParams) {
		p.APIKey = apiKey
		p.CentralApiKeyEnabled = centralAPIKeyEnabled
		p.AllowUserApiKey = allowUserAPIKey
		p.AllowCentralApiKeyFallback = allowCentralAPIKeyFallback
	})

	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: providerConfig.ID, Valid: true},
		IsDefault:      true,
		OrganizationID: org.ID,
	})

	return user, org, providerConfig, model
}

func seedLastTurnSummary(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chat database.Chat,
	summary string,
) {
	t.Helper()

	affected, err := db.UpdateChatLastTurnSummary(ctx, database.UpdateChatLastTurnSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		LastTurnSummary:        sql.NullString{String: summary, Valid: true},
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)
}

func waitForTerminalChat(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
) database.Chat {
	t.Helper()

	var chatResult database.Chat
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		got, err := db.GetChatByID(ctx, chatID)
		if err != nil {
			return false
		}
		chatResult = got
		return got.Status == database.ChatStatusWaiting || got.Status == database.ChatStatusError
	}, testutil.IntervalFast)

	return chatResult
}

func insertChatModelConfigWithCallConfig(
	t *testing.T,
	db database.Store,
	userID uuid.UUID,
	provider string,
	model string,
	callConfig codersdk.ChatModelCallConfig,
) database.ChatModelConfig {
	t.Helper()

	options, err := json.Marshal(callConfig)
	require.NoError(t, err)

	// Reuse the newest AI provider of this type (creating a bare one only when
	// none exists) so the config links the seeded provider carrying the mock
	// base URL and API key rather than a fresh credential-less one.
	providers, err := db.GetAIProviders(context.Background(), database.GetAIProvidersParams{IncludeDisabled: true})
	require.NoError(t, err)
	var aiProvider database.AIProvider
	for _, candidate := range providers {
		if candidate.Type != database.AIProviderType(provider) {
			continue
		}
		if aiProvider.ID == uuid.Nil || candidate.CreatedAt.After(aiProvider.CreatedAt) {
			aiProvider = candidate
		}
	}
	if aiProvider.ID == uuid.Nil {
		aiProvider = dbgen.AIProvider(t, db, database.AIProvider{
			Type: database.AIProviderType(provider),
		})
	}
	organizations, err := db.GetOrganizationsByUserID(context.Background(), database.GetOrganizationsByUserIDParams{
		UserID: userID,
		Deleted: sql.NullBool{
			Bool:  false,
			Valid: true,
		},
	})
	require.NoError(t, err)
	require.Len(t, organizations, 1)
	return dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: aiProvider.ID, Valid: true},
		Model:          model,
		DisplayName:    model,
		CreatedBy:      uuid.NullUUID{UUID: userID, Valid: true},
		UpdatedBy:      uuid.NullUUID{UUID: userID, Valid: true},
		Options:        options,
		OrganizationID: organizations[0].ID,
	})
}

func insertUserTextMessage(
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	userID uuid.UUID,
	modelConfigID uuid.UUID,
	text string,
	contextLimit ...int64,
) database.ChatMessage {
	t.Helper()
	require.LessOrEqual(t, len(contextLimit), 1)

	contextLimitValue := int64(0)
	if len(contextLimit) == 1 {
		contextLimitValue = contextLimit[0]
	}
	content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)

	return dbgen.ChatMessage(t, db, database.ChatMessage{
		ChatID:        chatID,
		CreatedBy:     uuid.NullUUID{UUID: userID, Valid: true},
		ModelConfigID: uuid.NullUUID{UUID: modelConfigID, Valid: true},
		Role:          database.ChatMessageRoleUser,
		Content:       pqtype.NullRawMessage{RawMessage: content.RawMessage, Valid: true},
		ContextLimit:  sql.NullInt64{Int64: contextLimitValue, Valid: contextLimitValue != 0},
	})
}

// seedWorkspaceWithAgent creates a full workspace chain with a connected
// agent. This is the common setup needed by tests that exercise tool
// execution against a workspace.
func seedWorkspaceWithAgent(
	t *testing.T,
	db database.Store,
	userID uuid.UUID,
) (database.WorkspaceTable, database.WorkspaceAgent) {
	t.Helper()

	org := dbgen.Organization(t, db, database.Organization{})
	tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      userID,
	})
	tpl := dbgen.Template(t, db, database.Template{
		CreatedBy:       userID,
		OrganizationID:  org.ID,
		ActiveVersionID: tv.ID,
	})
	ws := dbgen.Workspace(t, db, database.WorkspaceTable{
		TemplateID:     tpl.ID,
		OwnerID:        userID,
		OrganizationID: org.ID,
	})
	pj := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		InitiatorID:    userID,
		OrganizationID: org.ID,
	})
	_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		TemplateVersionID: tv.ID,
		WorkspaceID:       ws.ID,
		JobID:             pj.ID,
	})
	res := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		Transition: database.WorkspaceTransitionStart,
		JobID:      pj.ID,
	})
	dbAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
		ResourceID:      res.ID,
		Directory:       "/home/coder/project",
		OperatingSystem: "linux",
	})
	require.NoError(t, db.UpdateWorkspaceAgentStartupByID(context.Background(), database.UpdateWorkspaceAgentStartupByIDParams{
		ID:                dbAgent.ID,
		Version:           "v1.0.0",
		ExpandedDirectory: "/home/coder/project",
	}))
	dbAgent, err := db.GetWorkspaceAgentByID(context.Background(), dbAgent.ID)
	require.NoError(t, err)
	return ws, dbAgent
}

func setOpenAIProviderBaseURL(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	baseURL string,
) {
	t.Helper()

	providers, err := db.GetAIProviders(ctx, database.GetAIProvidersParams{IncludeDisabled: true})
	require.NoError(t, err)
	for _, provider := range providers {
		if provider.Type != database.AIProviderTypeOpenai {
			continue
		}
		_, err = db.UpdateAIProvider(ctx, database.UpdateAIProviderParams{
			ID:            provider.ID,
			Type:          provider.Type,
			DisplayName:   provider.DisplayName,
			Icon:          provider.Icon,
			Enabled:       provider.Enabled,
			BaseUrl:       baseURL,
			Settings:      provider.Settings,
			SettingsKeyID: provider.SettingsKeyID,
		})
		require.NoError(t, err)
		return
	}
	require.Fail(t, "openai provider not found")
}

// mockWebpushDispatcher implements webpush.Dispatcher and records Dispatch calls.
type mockWebpushDispatcher struct {
	dispatchCount atomic.Int32
	mu            sync.Mutex
	lastMessage   codersdk.WebpushMessage
	lastUserID    uuid.UUID
}

func (m *mockWebpushDispatcher) Dispatch(_ context.Context, userID uuid.UUID, msg codersdk.WebpushMessage) error {
	m.dispatchCount.Add(1)
	m.mu.Lock()
	m.lastMessage = msg
	m.lastUserID = userID
	m.mu.Unlock()
	return nil
}

func (m *mockWebpushDispatcher) getLastMessage() codersdk.WebpushMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastMessage
}

func (*mockWebpushDispatcher) Test(_ context.Context, _ codersdk.WebpushSubscription) error {
	return nil
}

func (*mockWebpushDispatcher) PublicKey() string {
	return "test-vapid-public-key"
}

func seedAIGatewayOpenAITestDependencies(
	t *testing.T,
	db database.Store,
	openAIURL string,
) (database.User, database.Organization, database.AIProvider, database.ChatModelConfig) {
	t.Helper()

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         user.ID,
		OrganizationID: org.ID,
	})
	provider := dbgen.AIProvider(t, db, database.AIProvider{
		Type:    database.AIProviderTypeOpenai,
		Name:    "primary-openai-" + uuid.NewString(),
		BaseUrl: openAIURL,
	})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "gpt-4o-mini",
		IsDefault:      true,
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	})
	_, err := db.UpsertUserAIProviderKey(context.Background(), database.UpsertUserAIProviderKeyParams{
		ID:           uuid.New(),
		UserID:       user.ID,
		AIProviderID: provider.ID,
		APIKey:       "sk-user-aibridge",
	})
	require.NoError(t, err)

	return user, org, provider, model
}

// panicOnInTxDB wraps a database.Store and panics on the first InTx
// call after enablePanic is called. Subsequent calls pass through
// so the processChat cleanup defer can update the chat status.
type panicOnInTxDB struct {
	database.Store
	active   atomic.Bool
	panicked atomic.Bool
}

func (d *panicOnInTxDB) enablePanic() { d.active.Store(true) }

func (d *panicOnInTxDB) InTx(f func(database.Store) error, opts *database.TxOptions) error {
	if d.active.Load() && !d.panicked.Load() {
		d.panicked.Store(true)
		panic("intentional test panic")
	}
	return d.Store.InTx(f, opts)
}

// overrideReadFailStore wraps a database.Store so
// GetChatOrganizationModelOverride fails once the test arms it,
// making a later generation preparation fail after its MCP connect
// phase has already completed.
type overrideReadFailStore struct {
	database.Store
	fail *atomic.Bool
}

func (s *overrideReadFailStore) GetChatOrganizationModelOverride(ctx context.Context, arg database.GetChatOrganizationModelOverrideParams) (database.ChatOrganizationModelOverride, error) {
	if s.fail.Load() && arg.Context == "compaction" {
		return database.ChatOrganizationModelOverride{}, xerrors.New("injected compaction override read failure")
	}
	return s.Store.GetChatOrganizationModelOverride(ctx, arg)
}

func listTemplatesResultRequiresUserSelection(messages []chattest.OpenAIMessage) bool {
	for _, message := range messages {
		if message.Role != "tool" || !json.Valid([]byte(message.Content)) {
			continue
		}

		var result map[string]any
		if err := json.Unmarshal([]byte(message.Content), &result); err != nil {
			continue
		}
		if result["next_step"] == chattool.NextStepAskUser {
			return true
		}
	}
	return false
}

// dialAgentForChat dials the workspace agent and sends the chat ID header
// that chatd sends, so the agent scopes process requests to chatID.
func dialAgentForChat(ctx context.Context, t *testing.T, client *codersdk.Client, agentID, chatID uuid.UUID) workspacesdk.AgentConn {
	t.Helper()
	conn, err := workspacesdk.New(client).DialAgent(ctx, agentID, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetExtraHeaders(http.Header{workspacesdk.CoderChatIDHeader: {chatID.String()}})
	return conn
}

// awaitRunningChatProcess waits until the agent lists exactly one process
// for conn's chat and that process is running, and returns it.
func awaitRunningChatProcess(ctx context.Context, t *testing.T, conn workspacesdk.AgentConn) workspacesdk.ProcessInfo {
	t.Helper()
	var proc workspacesdk.ProcessInfo
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		list, err := conn.ListProcesses(ctx)
		if err != nil || len(list.Processes) != 1 || !list.Processes[0].Running {
			return false
		}
		proc = list.Processes[0]
		return true
	}, testutil.IntervalFast, "execute should start a process on the agent")
	return proc
}

func disableChatModelConfig(t *testing.T, db database.Store, model database.ChatModelConfig) {
	t.Helper()
	_, err := db.UpdateChatModelConfig(context.Background(), database.UpdateChatModelConfigParams{
		ID:                   model.ID,
		DisplayName:          model.DisplayName,
		Model:                model.Model,
		Enabled:              false,
		IsDefault:            model.IsDefault,
		ContextLimit:         model.ContextLimit,
		CompressionThreshold: model.CompressionThreshold,
		Options:              model.Options,
		AIProviderID:         model.AIProviderID,
	})
	require.NoError(t, err)
}

func insertQueuedMessage(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	createdBy uuid.UUID,
	modelConfigID uuid.UUID,
	text string,
) database.ChatQueuedMessage {
	t.Helper()
	content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	queued, err := db.InsertChatQueuedMessageWithCreator(ctx, database.InsertChatQueuedMessageWithCreatorParams{
		ChatID:        chatID,
		Content:       content.RawMessage,
		ModelConfigID: uuid.NullUUID{UUID: modelConfigID, Valid: true},
		CreatedBy:     createdBy,
		BusyBehavior:  database.ChatBusyBehaviorQueue,
	})
	require.NoError(t, err)
	return queued
}

func requireDeliveredQueuedMessage(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	queuedID int64,
) database.ChatMessage {
	t.Helper()
	for _, message := range chatMessages(ctx, t, db, chatID) {
		if message.QueuedMessageID.Valid && message.QueuedMessageID.Int64 == queuedID {
			return message
		}
	}
	require.FailNow(t, "queued message not delivered", "queued message %d", queuedID)
	return database.ChatMessage{}
}

// providerRoutedTransportFactory implements aibridge.TransportFactory by
// dispatching to a different mock transport per AI provider name. It
// exists for tests that exercise two providers in the same chat (e.g.
// switching models mid-conversation), where a single
// chattest.MockAIBridgeTransport's fixed target can't represent both.
type providerRoutedTransportFactory struct {
	routes map[string]aibridge.TransportFactory
}

func (f providerRoutedTransportFactory) TransportFor(providerName string, source aibridge.Source) (http.RoundTripper, error) {
	route, ok := f.routes[providerName]
	if !ok {
		return nil, xerrors.Errorf("no mock transport configured for provider %q", providerName)
	}
	return route.TransportFor(providerName, source)
}

func seedAdvisorConfig(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	cfg codersdk.AdvisorConfig,
) {
	t.Helper()

	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	err = db.UpsertChatAdvisorConfig(
		dbauthz.AsSystemRestricted(ctx),
		string(data),
	)
	require.NoError(t, err)
}

// nullRawMessage wraps raw JSON in a NullRawMessage. An empty input
// becomes the zero value (Valid=false).
func nullRawMessage(raw []byte) pqtype.NullRawMessage {
	if len(raw) == 0 {
		return pqtype.NullRawMessage{}
	}
	return pqtype.NullRawMessage{RawMessage: raw, Valid: true}
}

func setupWorkspaceContextAgentConn(
	t *testing.T,
	mockConn *agentconnmock.MockAgentConn,
	agent database.WorkspaceAgent,
	contextText string,
	contextConfigCalls *atomic.Int32,
) {
	t.Helper()
	directory := agent.ExpandedDirectory
	if directory == "" {
		directory = agent.Directory
	}
	if directory == "" {
		directory = "/home/coder/project"
	}
	operatingSystem := agent.OperatingSystem
	if operatingSystem == "" {
		operatingSystem = "linux"
	}
	mockConn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
	mockConn.EXPECT().ContextConfig(gomock.Any()).DoAndReturn(
		func(context.Context) (workspacesdk.ContextConfigResponse, error) {
			if contextConfigCalls != nil {
				contextConfigCalls.Add(1)
			}
			return workspacesdk.ContextConfigResponse{
				Parts: []codersdk.ChatMessagePart{{
					Type:                 codersdk.ChatMessagePartTypeContextFile,
					ContextFilePath:      directory + "/AGENTS.md",
					ContextFileContent:   contextText,
					ContextFileOS:        operatingSystem,
					ContextFileDirectory: directory,
				}},
			}, nil
		},
	).AnyTimes()
	mockConn.EXPECT().LS(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(workspacesdk.LSResponse{AbsolutePathString: "/home/coder"}, nil).AnyTimes()
	mockConn.EXPECT().ReadFile(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(io.NopCloser(strings.NewReader("")), "", nil).AnyTimes()
}

func newRecordingTracerProvider(t *testing.T) (*sdktrace.TracerProvider, *tracetest.SpanRecorder) {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	// t.Context is canceled before Cleanup runs.
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
	return provider, recorder
}

func spanAttr(t *testing.T, span sdktrace.ReadOnlySpan, key string) string {
	t.Helper()
	for _, attr := range span.Attributes() {
		if string(attr.Key) == key {
			return attr.Value.Emit()
		}
	}
	return ""
}

func requireCompactionSpan(t *testing.T, recorder *tracetest.SpanRecorder, model string, source chatloop.CompactionSource) {
	t.Helper()
	var compactions []sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if span.Name() == string(chatloop.StageCompaction) {
			compactions = append(compactions, span)
		}
	}
	require.Len(t, compactions, 1)
	require.Equal(t, model, spanAttr(t, compactions[0], chatloop.AttrModel))
	require.Equal(t, string(source), spanAttr(t, compactions[0], chatloop.AttrCompactionSource))
}
