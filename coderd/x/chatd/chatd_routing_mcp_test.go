package chatd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"

	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

func newMockMCPConfig(t *testing.T, db database.Store, orgID, userID uuid.UUID, slug string, tools map[string][2]string, wrap func(http.Handler) http.Handler, mut func(*database.MCPServerConfig)) database.MCPServerConfig {
	t.Helper()
	srv := newTestMCPServer(slug)
	for name, descPrefix := range tools {
		addTestMCPTextTool(srv, name, descPrefix[0], descPrefix[1])
	}
	h := testMCPHTTPHandler(srv)
	if wrap != nil {
		h = wrap(h)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	seed := database.MCPServerConfig{
		OrganizationID: orgID, DisplayName: slug, Slug: slug, Url: ts.URL,
		CreatedBy: uuid.NullUUID{UUID: userID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: userID, Valid: true},
	}
	if mut != nil {
		mut(&seed)
	}
	return dbgen.MCPServerConfig(t, db, seed)
}

func newNoopAgentConn(t *testing.T, readFile func(context.Context, string, int64, int64) (io.ReadCloser, string, error)) *agentconnmock.MockAgentConn {
	t.Helper()
	mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
	mc.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
	mc.EXPECT().ContextConfig(gomock.Any()).Return(workspacesdk.ContextConfigResponse{}, xerrors.New("not supported")).AnyTimes()
	mc.EXPECT().LS(gomock.Any(), gomock.Any(), gomock.Any()).Return(workspacesdk.LSResponse{AbsolutePathString: "/home/coder"}, nil).AnyTimes()
	if readFile != nil {
		mc.EXPECT().ReadFile(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(readFile).AnyTimes()
	} else {
		mc.EXPECT().ReadFile(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(io.NopCloser(strings.NewReader("")), "", nil).AnyTimes()
	}
	return mc
}

func assertMCPConnectDebugRun(t *testing.T, db database.Store, chatID uuid.UUID, minCount int) {
	t.Helper()
	run, _ := waitForFinishedDebugRun(t, db, chatID, string(codersdk.ChatDebugRunKindChatTurn), 0)
	var summary struct {
		MCPConnect []struct {
			Slug    string `json:"slug"`
			Outcome string `json:"outcome"`
		} `json:"mcp_connect"`
	}
	require.NoError(t, json.Unmarshal(run.Summary, &summary))
	require.GreaterOrEqual(t, len(summary.MCPConnect), minCount)
	for _, entry := range summary.MCPConnect {
		require.Equal(t, "test-mcp", entry.Slug)
		require.Equal(t, "connected", entry.Outcome)
	}
}

func TestChatWebPushAndTurnSummary(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		withPush       bool
		seedPrev       bool
		streamResp     func() chattest.OpenAIResponse
		labelText      string
		wantLabelCalls int32
		wantStatus     database.ChatStatus
		wantSummary    sql.NullString
		checkPush      func(*testing.T, database.Chat, uuid.UUID, *mockWebpushDispatcher)
	}{
		{
			name: "NavigationData", withPush: true, wantStatus: database.ChatStatusWaiting,
			streamResp: func() chattest.OpenAIResponse {
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			},
			checkPush: func(t *testing.T, c database.Chat, userID uuid.UUID, mp *mockWebpushDispatcher) {
				require.Equal(t, int32(1), mp.dispatchCount.Load())
				mp.mu.Lock()
				msg, uid := mp.lastMessage, mp.lastUserID
				mp.mu.Unlock()
				require.Equal(t, userID, uid)
				require.Equal(t, fmt.Sprintf("/agents/%s", c.ID), msg.Data["url"])
			},
		},
		{
			name: "WithSummary", withPush: true, labelText: "Finished unit tests", wantLabelCalls: 1,
			wantStatus: database.ChatStatusWaiting, wantSummary: sql.NullString{String: "Finished unit tests", Valid: true},
			streamResp: func() chattest.OpenAIResponse {
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("All tests passing.")...)
			},
			checkPush: func(t *testing.T, _ database.Chat, _ uuid.UUID, mp *mockWebpushDispatcher) {
				require.Equal(t, "Finished unit tests", mp.getLastMessage().Body)
			},
		},
		{
			name: "PersistsWithoutWebPush", labelText: "Fixed regression bug", wantLabelCalls: 1,
			wantStatus: database.ChatStatusWaiting, wantSummary: sql.NullString{String: "Fixed regression bug", Valid: true},
			streamResp: func() chattest.OpenAIResponse {
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Fixed the bug.")...)
			},
		},
		{
			name: "EmptyAssistantTextFallback", withPush: true, seedPrev: true, labelText: "Unexpected label", wantLabelCalls: 0,
			wantStatus: database.ChatStatusWaiting, wantSummary: sql.NullString{String: "Finished latest turn", Valid: true},
			streamResp: func() chattest.OpenAIResponse {
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("   ")...)
			},
			checkPush: func(t *testing.T, _ database.Chat, _ uuid.UUID, mp *mockWebpushDispatcher) {
				require.Equal(t, "Finished latest turn", mp.getLastMessage().Body)
			},
		},
		{
			name: "ErroredChatClearsSummary", withPush: true, seedPrev: true, wantStatus: database.ChatStatusError,
			streamResp: func() chattest.OpenAIResponse {
				return chattest.OpenAIErrorResponse(http.StatusBadRequest, "invalid_request_error", "Bad request")
			},
			checkPush: func(t *testing.T, _ database.Chat, _ uuid.UUID, mp *mockWebpushDispatcher) {
				body := mp.getLastMessage().Body
				require.NotEqual(t, "Hit an error", body)
				require.Contains(t, body, "OpenAI returned an unexpected error")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			var labelCalls atomic.Int32
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					if tc.labelText != "" && strings.Contains(string(req.RawBody), "propose_turn_status_label") {
						labelCalls.Add(1)
						return chattest.OpenAINonStreamingResponse(fmt.Sprintf(`{"label":%q}`, tc.labelText))
					}
					return chattest.OpenAINonStreamingResponse(`{"title":"test"}`)
				}
				return tc.streamResp()
			})
			var mockPush *mockWebpushDispatcher
			cfg := chatd.Config{
				Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New(),
				PendingChatAcquireInterval: 10 * time.Millisecond, InFlightChatStaleAfter: testutil.WaitSuperLong,
				AIBridgeTransportFactory: chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url)),
			}
			if tc.withPush {
				mockPush = &mockWebpushDispatcher{}
				cfg.WebpushDispatcher = mockPush
			}
			srv := newChatdServer(t, ps, cfg)
			t.Cleanup(func() { require.NoError(t, srv.Close()) })
			user, org, model := seedChatDependencies(t, db)
			setOpenAIProviderBaseURL(ctx, t, db, url)
			chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: tc.name, ModelConfigID: model.ID,
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("do the thing")},
			})
			require.NoError(t, err)
			if tc.seedPrev {
				seedLastTurnSummary(ctx, t, db, chat, "previous summary")
			}
			srv.Start()
			var fromDB database.Chat
			testutil.Eventually(ctx, t, func(ctx context.Context) bool {
				c, err := db.GetChatByID(ctx, chat.ID)
				if err != nil || c.Status != tc.wantStatus || c.WorkerID.Valid {
					return false
				}
				fromDB = c
				if tc.withPush && mockPush.dispatchCount.Load() < 1 {
					return false
				}
				if tc.wantSummary.Valid && !c.LastTurnSummary.Valid {
					return false
				}
				return true
			}, testutil.IntervalFast)
			require.NoError(t, chatd.WaitUntilIdleForTest(ctx, srv))
			fromDB, err = db.GetChatByID(ctx, chat.ID)
			require.NoError(t, err)
			if tc.wantSummary.Valid || tc.wantStatus == database.ChatStatusError {
				require.Equal(t, tc.wantSummary, fromDB.LastTurnSummary)
			}
			if tc.labelText != "" {
				require.Equal(t, tc.wantLabelCalls, labelCalls.Load())
			}
			if tc.checkPush != nil {
				tc.checkPush(t, chat, user.ID, mockPush)
			}
		})
	}
}

func TestChatStreamLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("CloseDuringShutdownRetriesOnNewReplica", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var reqCount atomic.Int32
		started := make(chan struct{})
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("shutdown-retry")
			}
			if reqCount.Add(1) == 1 {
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
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("retry", " complete")...)
		})
		factory := chattest.NewMockAIBridgeTransport(t, url)
		newReplica := func() *chatd.Server {
			s := newChatdServer(t, ps, chatd.Config{
				Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New(),
				PendingChatAcquireInterval: 10 * time.Millisecond, InFlightChatStaleAfter: testutil.WaitLong,
				AIBridgeTransportFactory: chatAIGatewayTransportFactoryPointer(factory),
			})
			s.Start()
			t.Cleanup(func() { require.NoError(t, s.Close()) })
			return s
		}
		serverA := newReplica()
		user, org, model := seedChatDependencies(t, db)
		setOpenAIProviderBaseURL(ctx, t, db, url)
		chat := createChatThroughServer(ctx, t, db, serverA, org.ID, user.ID, model.ID, "hello")
		testutil.TryReceive(ctx, t, started)
		require.NoError(t, serverA.Close())
		_ = newReplica()
		require.Eventually(t, func() bool {
			c, err := db.GetChatByID(ctx, chat.ID)
			return err == nil && reqCount.Load() >= 2 && c.Status == database.ChatStatusWaiting && !c.WorkerID.Valid && !c.LastError.Valid
		}, testutil.WaitMedium, testutil.IntervalFast)
	})

	t.Run("InterruptPersistsPartialResponse", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		delivered := make(chan struct{})
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			ch := make(chan chattest.OpenAIChunk, 1)
			go func() {
				defer close(ch)
				for _, c := range chattest.OpenAITextChunks("hello world") {
					ch <- c
				}
				select {
				case <-delivered:
				default:
					close(delivered)
				}
				<-req.Context().Done()
			}()
			return chattest.OpenAIResponse{StreamingChunks: ch}
		})
		srv := newChatdServer(t, ps, chatd.Config{
			Logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), Database: db, ReplicaID: uuid.New(),
			PendingChatAcquireInterval: 10 * time.Millisecond, InFlightChatStaleAfter: testutil.WaitSuperLong,
			Experiments:              codersdk.ExperimentsKnown,
			AIBridgeTransportFactory: chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url)),
		})
		srv.Start()
		t.Cleanup(func() { require.NoError(t, srv.Close()) })
		user, org, model := seedChatDependencies(t, db)
		setOpenAIProviderBaseURL(ctx, t, db, url)
		chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "hello")
		testutil.TryReceive(ctx, t, delivered)
		updated, _, _ := srv.InterruptChat(ctx, chat)
		require.Equal(t, database.ChatStatusInterrupting, updated.Status)
		var asst *database.ChatMessage
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			for _, m := range chatMessages(ctx, t, db, chat.ID) {
				if m.Role == database.ChatMessageRoleAssistant {
					mCopy := m
					asst = &mCopy
					return true
				}
			}
			return false
		}, testutil.IntervalFast)
		require.Contains(t, messageText(t, *asst), "hello world")
	})
}

func TestComputerUseSubagentToolsAndModel(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	const cuModel = "claude-opus-5-5"
	type anthropicTool struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	type anthropicCall struct {
		Model    string
		Tools    []string
		RawTools []anthropicTool
		Beta     string
		Stream   bool
		System   []string
		Messages []json.RawMessage
	}
	var anthropicMu sync.Mutex
	var anthropicCalls []anthropicCall
	var sentBatch bool
	writeSSE := func(w http.ResponseWriter, chunks []map[string]any) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, ch := range chunks {
			b, _ := json.Marshal(ch)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ch["type"], b)
			flusher.Flush()
		}
	}
	msgStart := map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-test", "type": "message", "role": "assistant", "model": cuModel}}
	memberChunks := func(idx int, id, member, input string) []map[string]any {
		return []map[string]any{
			{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "tool_use", "id": id, "name": member, "toolset_name": "computer", "input": map[string]any{}}},
			{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "input_json_delta", "partial_json": input}},
			{"type": "content_block_stop", "index": idx},
		}
	}
	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			Model    string                  `json:"model"`
			Stream   bool                    `json:"stream"`
			Tools    []anthropicTool         `json:"tools"`
			Messages []json.RawMessage       `json:"messages"`
			System   []struct{ Text string } `json:"system"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		names := make([]string, len(req.Tools))
		hasToolset := false
		for i, tl := range req.Tools {
			names[i] = tl.Name
			if tl.Type == "computer_toolset_20260801" {
				hasToolset = true
			}
		}
		sys := make([]string, len(req.System))
		for i, b := range req.System {
			sys[i] = b.Text
		}
		anthropicMu.Lock()
		anthropicCalls = append(anthropicCalls, anthropicCall{Model: req.Model, Tools: names, RawTools: req.Tools, Beta: r.Header.Get("anthropic-beta"), Stream: req.Stream, System: sys, Messages: req.Messages})
		sendBatch := req.Stream && hasToolset && !sentBatch
		if sendBatch {
			sentBatch = true
		}
		anthropicMu.Unlock()
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "msg-test", "type": "message", "role": "assistant", "model": cuModel, "content": []map[string]any{{"type": "text", "text": "Done."}}, "stop_reason": "end_turn", "usage": map[string]any{"input_tokens": 10, "output_tokens": 5}})
			return
		}
		if sendBatch {
			chunks := append([]map[string]any{msgStart}, memberChunks(0, "toolu_click", "left_click", `{"coordinate":[100,200]}`)...)
			chunks = append(chunks, memberChunks(1, "toolu_type", "type", `{"text":"hello"}`)...)
			chunks = append(chunks, map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use"}, "usage": map[string]any{"output_tokens": 5}}, map[string]any{"type": "message_stop"})
			writeSSE(w, chunks)
			return
		}
		writeSSE(w, []map[string]any{
			msgStart,
			{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}},
			{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "Done."}},
			{"type": "content_block_stop", "index": 0},
			{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]any{"output_tokens": 5}},
			{"type": "message_stop"},
		})
	}))
	t.Cleanup(anthropicSrv.Close)

	var oaiCalls atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if oaiCalls.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("spawn_agent", `{"type":"computer_use","prompt":"do the desktop thing","title":"cu-sub"}`))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("The file contains \\u0000 null bytes.")...)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	anthProv := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "anthropic", DisplayName: "Anthropic", APIKey: "test-anthropic-key", BaseUrl: anthropicSrv.URL})
	cuModelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: anthProv.ID, Valid: true}, Model: cuModel, OrganizationID: org.ID})
	require.NoError(t, db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID: org.ID, Context: string(codersdk.ChatModelOverrideContextComputerUse), ModelConfigID: cuModelCfg.ID,
	}))
	ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
	mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
	var desktopMu sync.Mutex
	var desktopActions []string
	mc.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, a workspacesdk.DesktopAction) (workspacesdk.DesktopActionResponse, error) {
		desktopMu.Lock()
		desktopActions = append(desktopActions, a.Action)
		desktopMu.Unlock()
		return workspacesdk.DesktopActionResponse{Output: a.Action + " action performed", ScreenshotWidth: 1920, ScreenshotHeight: 1080, ScreenshotData: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4n539HwAHFwLVF8kc1wAAAABJRU5ErkJggg=="}, nil
	}).AnyTimes()
	mc.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
	mc.EXPECT().ContextConfig(gomock.Any()).Return(workspacesdk.ContextConfigResponse{}, xerrors.New("not supported")).AnyTimes()
	mc.EXPECT().LS(gomock.Any(), gomock.Any(), gomock.Any()).Return(workspacesdk.LSResponse{}, xerrors.New("not found")).AnyTimes()

	srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		providers, err := db.GetAIProviders(ctx, database.GetAIProvidersParams{})
		require.NoError(t, err)
		routes := map[string]aibridge.TransportFactory{}
		for _, p := range providers {
			if p.Type == database.AIProviderTypeOpenaiCompat {
				routes[p.Name] = chattest.NewMockAIBridgeTransport(t, openAIURL)
			} else if p.Type == database.AIProviderTypeAnthropic {
				routes[p.Name] = chattest.NewMockAIBridgeTransport(t, anthropicSrv.URL)
			}
		}
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(providerRoutedTransportFactory{routes: routes})
		cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			require.Equal(t, ag.ID, agentID)
			return mc, func() {}, nil
		}
	})
	chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "cu-detect", ModelConfigID: model.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Use desktop")},
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		got, err := db.GetChatByID(ctx, chat.ID)
		if err != nil || (got.Status != database.ChatStatusWaiting && got.Status != database.ChatStatusError) {
			return false
		}
		anthropicMu.Lock()
		defer anthropicMu.Unlock()
		n := 0
		for _, c := range anthropicCalls {
			if c.Stream && slices.Contains(c.RawTools, anthropicTool{Type: "computer_toolset_20260801"}) {
				n++
			}
		}
		return n >= 2
	}, testutil.WaitLong, testutil.IntervalFast)

	anthropicMu.Lock()
	calls := slices.Clone(anthropicCalls)
	anthropicMu.Unlock()
	var childCall anthropicCall
	var followUp *anthropicCall
	for i := range calls {
		if calls[i].Stream && childCall.Model == "" {
			childCall = calls[i]
		}
		if calls[i].Stream && slices.Contains(calls[i].RawTools, anthropicTool{Type: "computer_toolset_20260801"}) {
			followUp = &calls[i]
		}
	}
	require.Equal(t, cuModel, childCall.Model)
	require.Contains(t, childCall.RawTools, anthropicTool{Type: "computer_toolset_20260801"})
	require.NotContains(t, childCall.Beta, "computer-use")
	for _, want := range []string{"read_file", "write_file", "edit_files", "execute", "process_output", "process_list", "process_signal"} {
		require.Contains(t, childCall.Tools, want)
	}
	for _, forbid := range []string{"list_templates", "read_template", "create_workspace", "start_workspace", "stop_workspace", "spawn_agent", "wait_agent", "message_agent", "interrupt_agent", "list_agents", chatadvisor.ToolName} {
		require.NotContains(t, childCall.Tools, forbid)
	}
	for _, s := range childCall.System {
		require.NotContains(t, s, chatadvisor.ParentGuidanceBlock)
	}
	desktopMu.Lock()
	idx := slices.Index(desktopActions, "left_click")
	require.GreaterOrEqual(t, idx, 0)
	require.Equal(t, []string{"left_click", "type"}, desktopActions[idx:])
	desktopMu.Unlock()

	type replayedBlock struct {
		Type        string          `json:"type"`
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		ToolsetName string          `json:"toolset_name"`
		ToolUseID   string          `json:"tool_use_id"`
		Content     json.RawMessage `json:"content"`
	}
	require.NotNil(t, followUp)
	var memberCalls []string
	results := map[string]replayedBlock{}
	for _, raw := range followUp.Messages {
		var msg struct {
			Content json.RawMessage `json:"content"`
		}
		require.NoError(t, json.Unmarshal(raw, &msg))
		var blocks []replayedBlock
		if json.Unmarshal(msg.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			if b.Type == "tool_use" && b.ToolsetName == "computer" {
				memberCalls = append(memberCalls, b.ID+":"+b.Name)
			} else if b.Type == "tool_result" {
				results[b.ToolUseID] = b
			}
		}
	}
	require.Equal(t, []string{"toolu_click:left_click", "toolu_type:type"}, memberCalls)
	for id, act := range map[string]string{"toolu_click": "left_click", "toolu_type": "type"} {
		require.Equal(t, "computer", results[id].ToolsetName)
		require.Contains(t, string(results[id].Content), act+" action performed")
		require.NotContains(t, string(results[id].Content), `"image"`)
	}
	children, err := db.GetChildChatsByParentIDs(ctx, database.GetChildChatsByParentIDsParams{ParentIds: []uuid.UUID{chat.ID}})
	require.NoError(t, err)
	require.Len(t, children, 1)
	require.Equal(t, database.NullChatMode{ChatMode: database.ChatModeComputerUse, Valid: true}, children[0].Chat.Mode)
}

func TestProcessChat_UserProviderKeyAndRouting(t *testing.T) {
	t.Parallel()

	t.Run("UserKeySuccessAndMissingKeyError", func(t *testing.T) {
		t.Parallel()
		for _, hasKey := range []bool{true, false} {
			name := "MissingKeyError"
			if hasKey {
				name = "UserKeySuccess"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				db, ps := dbtestutil.NewDB(t)
				ctx := testutil.Context(t, testutil.WaitLong)
				var mu sync.Mutex
				var authHeaders []string
				url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					mu.Lock()
					authHeaders = append(authHeaders, req.Header.Get("Authorization"))
					mu.Unlock()
					if !req.Stream {
						return chattest.OpenAINonStreamingResponse("title")
					}
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("hello")...)
				})
				user, org, provider, model := seedChatDependenciesWithProviderPolicy(t, db, "openai-compat", url, "", false, true, false)
				if hasKey {
					_, err := db.UpsertUserAIProviderKey(ctx, database.UpsertUserAIProviderKeyParams{ID: uuid.New(), UserID: user.ID, AIProviderID: provider.ID, APIKey: "user-test-key"})
					require.NoError(t, err)
				}
				creator := newTestServer(t, db, ps, uuid.New())
				chat := createChatThroughServer(ctx, t, db, creator, org.ID, user.ID, model.ID, "say hello")
				if hasKey {
					_ = newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
						cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
					})
				} else {
					_ = newActiveTestServer(t, db, ps)
				}
				got := waitForTerminalChat(ctx, t, db, chat.ID)
				mu.Lock()
				headers := slices.Clone(authHeaders)
				mu.Unlock()
				if hasKey {
					require.Equal(t, database.ChatStatusWaiting, got.Status)
					require.False(t, got.LastError.Valid)
					require.Contains(t, headers, "Bearer user-test-key")
				} else {
					require.Equal(t, database.ChatStatusError, got.Status)
					pe := requireChatLastErrorPayload(t, got.LastError)
					require.NotEmpty(t, pe.Message)
					require.NotContains(t, pe.Message, "panicked")
					require.Equal(t, codersdk.ChatErrorKindGeneric, pe.Kind)
					require.Empty(t, headers)
				}
			})
		}
	})

	for _, withWS := range []bool{false, true} {
		name := "DelegatedAPIKeyRouting"
		if withWS {
			name = "PreservesAPIKeyAfterWorkspaceContext"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if req.Stream {
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("hello through gateway")...)
				}
				return chattest.OpenAINonStreamingResponse(`{"title":"AI Gateway"}`)
			})
			factory := chattest.NewMockAIBridgeTransport(t, url)
			user, org, provider, model := seedAIGatewayOpenAITestDependencies(t, db, url)
			creator := newTestServer(t, db, ps, uuid.New())
			opts := chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: name, ModelConfigID: model.ID,
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("say hello")},
			}
			var cfgMuts []func(*chatd.Config)
			cfgMuts = append(cfgMuts, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(factory)
				cfg.AllowBYOK, cfg.AllowBYOKSet = true, true
			})
			if withWS {
				ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
				opts.WorkspaceID = uuid.NullUUID{UUID: ws.ID, Valid: true}
				const contextText = "# Project instructions\nAlways keep routing metadata."
				seedAgentInstructionContext(ctx, t, db, ag.ID, "/home/coder/project/AGENTS.md", contextText)
				cfgMuts = append(cfgMuts, func(cfg *chatd.Config) {
					cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
						require.Equal(t, ag.ID, agentID)
						mc := agentconnmock.NewMockAgentConn(gomock.NewController(t))
						setupWorkspaceContextAgentConn(t, mc, ag, contextText, nil)
						return mc, func() {}, nil
					}
				})
			}
			chat, err := creator.CreateChat(ctx, opts)
			require.NoError(t, err)
			_ = newActiveTestServer(t, db, ps, cfgMuts...)
			got := waitForTerminalChat(ctx, t, db, chat.ID)
			require.Equal(t, database.ChatStatusWaiting, got.Status)
			if withWS {
				pinned, err := db.ListChatContextResourcesByChatID(ctx, chat.ID)
				require.NoError(t, err)
				require.NotEmpty(t, pinned)
			}
			gwKey, err := db.GetChatGatewayAPIKey(ctx, database.GetChatGatewayAPIKeyParams{UserID: user.ID, TokenName: chatd.GatewayTokenName(user.ID)})
			require.NoError(t, err)
			reqs := factory.RequestsSnapshot()
			require.NotEmpty(t, reqs)
			if !withWS {
				require.True(t, slices.ContainsFunc(reqs, func(r chattest.RecordedRequest) bool { return r.Request.URL.Path == "/v1/responses" }))
			}
			for _, r := range reqs {
				require.Equal(t, provider.Name, r.ProviderName)
				require.Equal(t, aibridge.SourceAgents, r.Source)
				require.Equal(t, gwKey.ID, r.APIKeyID)
				require.Equal(t, "Bearer sk-user-aibridge", r.Request.Header.Get("Authorization"))
				require.Empty(t, r.Request.Header.Get("X-Api-Key"))
				require.Equal(t, "delegated", r.Request.Header.Get(aibridge.HeaderCoderToken))
			}
		})
	}
}

func TestProcessChatPanicRecovery(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	panicWrapper := &panicOnInTxDB{Store: db}
	started, cont := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("Panic recovery")
		}
		if calls.Add(1) == 1 {
			close(started)
			<-cont
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("hello")...)
	})
	ctx := testutil.Context(t, testutil.WaitLong)
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
	srv := newActiveTestServer(t, panicWrapper, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
	})
	chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "hello")
	testutil.TryReceive(ctx, t, started)
	panicWrapper.enablePanic()
	close(cont)
	got := waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(2), calls.Load())
	require.False(t, got.LastError.Valid)
	msgs := chatMessages(ctx, t, db, chat.ID)
	requireTextPart(t, msgs[len(msgs)-1], "hello")
}

func TestMCPToolSearchGenerationFlows(t *testing.T) {
	t.Parallel()

	t.Run("SearchActivatesAcrossTurns", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var count atomic.Int32
		var mu sync.Mutex
		var reqs []recordedOpenAIRequest
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			mu.Lock()
			reqs = append(reqs, recordOpenAIRequest(t, req))
			mu.Unlock()
			if count.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(chattool.FindToolsName, `{"names":["search-mcp__alpha","search-mcp__beta"]}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		mcpCfg := newMockMCPConfig(t, db, org.ID, user.ID, "search-mcp", map[string][2]string{"alpha": {"Alpha", "alpha: "}, "beta": {"Beta", "beta: "}}, nil, nil)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "search", ModelConfigID: model.ID, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("find")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, CreatedBy: user.ID, ModelConfigID: model.ID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		mu.Lock()
		rec := slices.Clone(reqs)
		mu.Unlock()
		require.Len(t, rec, 3)
		require.Contains(t, rec[0].Tools, chattool.FindToolsName)
		require.NotContains(t, rec[0].Tools, "search-mcp__alpha")
		for _, r := range rec[1:] {
			require.Contains(t, r.Tools, "search-mcp__alpha")
			require.Contains(t, r.Tools, "search-mcp__beta")
			require.Less(t, slices.Index(r.Tools, "search-mcp__alpha"), slices.Index(r.Tools, "search-mcp__beta"))
		}
	})

	t.Run("DirectCallActivatesSchemaOnNextStep", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var count atomic.Int32
		var mu sync.Mutex
		var reqs []recordedOpenAIRequest
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			mu.Lock()
			reqs = append(reqs, recordOpenAIRequest(t, req))
			mu.Unlock()
			if count.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("direct-mcp__echo", `{"input":"hello"}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		mcpCfg := newMockMCPConfig(t, db, org.ID, user.ID, "direct-mcp", map[string][2]string{"echo": {"Echo", "echo: "}}, nil, nil)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "direct", ModelConfigID: model.ID, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("call")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		mu.Lock()
		rec := slices.Clone(reqs)
		mu.Unlock()
		require.Len(t, rec, 2)
		require.NotContains(t, rec[0].Tools, "direct-mcp__echo")
		require.Contains(t, rec[1].Tools, "direct-mcp__echo")
		require.True(t, openAIMessagesContain(rec[1].Messages, "echo: hello"))
	})

	for _, tc := range []struct {
		name       string
		args       string
		wantStatus database.ChatStatus
		hook       func(*testing.T) *hookConsumer
	}{
		{name: "FindToolsCount/PartitionDenied", args: `{"queries":["echo"`, wantStatus: database.ChatStatusWaiting},
		{
			name: "FindToolsCount/HookDenied", args: `{"queries":["echo"]}`, wantStatus: database.ChatStatusWaiting,
			hook: func(t *testing.T) *hookConsumer {
				return preToolUseConsumer(t, func(d agenthooks.PreToolUseData) string {
					require.Equal(t, chattool.FindToolsName, d.ToolName)
					return `{"permission":{"decision":"deny","reason":"blocked"}}`
				})
			},
		},
		{
			name: "FindToolsCount/AdmissionFailed", args: `{"queries":["echo"]}`, wantStatus: database.ChatStatusError,
			hook: func(t *testing.T) *hookConsumer {
				return newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
					var req agenthooks.Request
					require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
					if req.Type != agenthooks.EventPreToolUse {
						_, _ = w.Write([]byte(`{}`))
						return
					}
					w.WriteHeader(http.StatusInternalServerError)
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			var count atomic.Int32
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if count.Add(1) == 1 || tc.wantStatus == database.ChatStatusError {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(chattool.FindToolsName, tc.args))
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			})
			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
			mcpCfg := newMockMCPConfig(t, db, org.ID, user.ID, "count-mcp", map[string][2]string{"echo": {"Echo", "echo: "}}, nil, nil)
			reg := prometheus.NewRegistry()
			srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
				cfg.PrometheusRegistry = reg
				if tc.hook != nil {
					cfg.HookDispatcher = newHookDispatcher(t, db, tc.hook(t))
				}
			})
			chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: tc.name, ModelConfigID: model.ID, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("search")},
			})
			require.NoError(t, err)
			waitForChatStatus(ctx, t, db, chat.ID, tc.wantStatus)
			requireChatdMetricCounter(t, reg, "coderd_chatd_find_tools_calls_total", 1, nil)
		})
	}
}

func TestMCPServerIntegration(t *testing.T) {
	t.Parallel()

	t.Run("ToolInvocation", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var count atomic.Int32
		var offered []string
		var mu sync.Mutex
		var sawResult atomic.Bool
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if count.Add(1) == 1 {
				mu.Lock()
				offered = offeredToolNames(t, req)
				mu.Unlock()
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("test-mcp__echo", `{"input":"hello from LLM"}`))
			}
			for _, m := range req.Messages {
				if m.Role == "tool" && strings.Contains(m.Content, "echo: hello from LLM") {
					sawResult.Store(true)
				}
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Got it!")...)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		mcpCfg := newMockMCPConfig(t, db, org.ID, user.ID, "test-mcp", map[string][2]string{"echo": {"Echo", "echo: "}}, nil, nil)
		ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
		mc := newNoopAgentConn(t, nil)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, ag.ID, agentID)
				return mc, func() {}, nil
			}
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "mcp-tool", ModelConfigID: model.ID,
			WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Echo via MCP")},
		})
		require.NoError(t, err)
		dbChat, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{mcpCfg.ID}, dbChat.MCPServerIDs)
		got := waitForTerminalChat(ctx, t, db, chat.ID)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))
		mu.Lock()
		require.Contains(t, offered, "test-mcp__echo")
		mu.Unlock()
		require.True(t, sawResult.Load())
		require.Contains(t, string(requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), "test-mcp__echo").Result), "echo: hello from LLM")
	})

	t.Run("PlanModeApprovedExternalMCPReachesProposePlan", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var count atomic.Int32
		var offered []string
		var mu sync.Mutex
		var sawResult, reachedPlan atomic.Bool
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch count.Add(1) {
			case 1:
				mu.Lock()
				offered = offeredToolNames(t, req)
				mu.Unlock()
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("plan-workflow-mcp__echo", `{"input":"prepare the plan"}`))
			case 2:
				for _, m := range req.Messages {
					if m.Role == "tool" && strings.Contains(m.Content, "echo: prepare the plan") {
						sawResult.Store(true)
					}
				}
				reachedPlan.Store(true)
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("propose_plan", `{"path":""}`))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("should not continue")...)
			}
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		mcpCfg := newMockMCPConfig(t, db, org.ID, user.ID, "plan-workflow-mcp", map[string][2]string{"echo": {"Echo", "echo: "}}, nil, func(c *database.MCPServerConfig) { c.AllowInPlanMode = true })
		ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
		mc := newNoopAgentConn(t, func(_ context.Context, path string, _, _ int64) (io.ReadCloser, string, error) {
			if strings.HasSuffix(path, ".md") {
				return io.NopCloser(strings.NewReader("# Plan\n- Use MCP.\n")), "", nil
			}
			return io.NopCloser(strings.NewReader("")), "", nil
		})
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, ag.ID, agentID)
				return mc, func() {}, nil
			}
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "plan-mcp", ModelConfigID: model.ID,
			WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true},
			MCPServerIDs: []uuid.UUID{mcpCfg.ID}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Plan")},
		})
		require.NoError(t, err)
		waitForChatProcessed(ctx, t, db, chat.ID, srv)
		mu.Lock()
		require.Contains(t, offered, "plan-workflow-mcp__echo")
		mu.Unlock()
		require.True(t, sawResult.Load())
		require.True(t, reachedPlan.Load())
		require.Equal(t, int32(2), count.Load())
		requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), "propose_plan")
	})

	t.Run("OAuth2TokenRefreshAndGracefulFailure", func(t *testing.T) {
		t.Parallel()
		for _, failRefresh := range []bool{false, true} {
			name := "RefreshSuccess"
			if failRefresh {
				name = "RefreshFailureGraceful"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				db, ps := dbtestutil.NewDB(t)
				ctx := testutil.Context(t, testutil.WaitLong)
				freshToken := "fresh-access-token-" + uuid.NewString()
				var refreshCalls, llmCalls atomic.Int32
				var sawResult atomic.Bool
				tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					refreshCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					if failRefresh {
						w.WriteHeader(http.StatusBadGateway)
						_, _ = w.Write([]byte(`{"error":"server_error"}`))
						return
					}
					require.Equal(t, "refresh_token", r.FormValue("grant_type"))
					_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600,"refresh_token":"rotated-refresh-token"}`, freshToken)
				}))
				t.Cleanup(tokenSrv.Close)

				url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					if !req.Stream {
						return chattest.OpenAINonStreamingResponse("title")
					}
					if !failRefresh && llmCalls.Add(1) == 1 {
						return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("authed-mcp__echo", `{"input":"hello via refreshed token"}`))
					}
					if failRefresh {
						llmCalls.Add(1)
					}
					for _, m := range req.Messages {
						if m.Role == "tool" && strings.Contains(m.Content, "echo: hello via refreshed token") {
							sawResult.Store(true)
						}
					}
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Done!")...)
				})
				user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
				var mcpCfg database.MCPServerConfig
				if failRefresh {
					mcpCfg = dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
						OrganizationID: org.ID, DisplayName: "Broken", Slug: "broken-mcp", Url: "http://127.0.0.1:0/does-not-exist",
						AuthType: "oauth2", OAuth2ClientID: "test-client-id", OAuth2TokenURL: tokenSrv.URL,
						CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
					})
				} else {
					mcpCfg = newMockMCPConfig(t, db, org.ID, user.ID, "authed-mcp", map[string][2]string{"echo": {"Echo", "echo: "}}, func(next http.Handler) http.Handler {
						return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							if r.Header.Get("Authorization") != "Bearer "+freshToken {
								w.WriteHeader(http.StatusUnauthorized)
								return
							}
							next.ServeHTTP(w, r)
						})
					}, func(c *database.MCPServerConfig) {
						c.AuthType, c.OAuth2ClientID, c.OAuth2TokenURL = "oauth2", "test-client-id", tokenSrv.URL
					})
				}
				_, err := db.UpsertMCPServerUserToken(ctx, database.UpsertMCPServerUserTokenParams{
					MCPServerConfigID: mcpCfg.ID, UserID: user.ID, AccessToken: "old-expired-token", RefreshToken: "old-refresh-token",
					TokenType: "Bearer", Expiry: sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true},
				})
				require.NoError(t, err)
				var cfgMuts []func(*chatd.Config)
				cfgMuts = append(cfgMuts, func(cfg *chatd.Config) {
					cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
				})
				opts := chatd.CreateOptions{
					OrganizationID: org.ID, OwnerID: user.ID, Title: name, ModelConfigID: model.ID, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
					InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("go")},
				}
				if !failRefresh {
					ws, ag := seedWorkspaceWithAgent(t, db, user.ID)
					opts.WorkspaceID = uuid.NullUUID{UUID: ws.ID, Valid: true}
					mc := newNoopAgentConn(t, nil)
					cfgMuts = append(cfgMuts, func(cfg *chatd.Config) {
						cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
							require.Equal(t, ag.ID, agentID)
							return mc, func() {}, nil
						}
					})
				}
				srv := newActiveTestServer(t, db, ps, cfgMuts...)
				chat, err := srv.CreateChat(ctx, opts)
				require.NoError(t, err)
				got := waitForTerminalChat(ctx, t, db, chat.ID)
				require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))
				dbTok, err := db.GetMCPServerUserToken(ctx, database.GetMCPServerUserTokenParams{MCPServerConfigID: mcpCfg.ID, UserID: user.ID})
				require.NoError(t, err)
				if failRefresh {
					require.Greater(t, llmCalls.Load(), int32(0))
					require.Equal(t, "old-expired-token", dbTok.AccessToken)
				} else {
					require.Greater(t, refreshCalls.Load(), int32(0))
					require.True(t, sawResult.Load())
					require.Equal(t, freshToken, dbTok.AccessToken)
					require.Equal(t, "rotated-refresh-token", dbTok.RefreshToken)
				}
			})
		}
	})
}

func TestActiveServer_ChatTurnDebugRunRecordsMCPConnect(t *testing.T) {
	t.Parallel()

	t.Run("PerPreparation", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		var calls atomic.Int32
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if calls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("test-mcp__echo", `{"input":"hi"}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Got it!")...)
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		mcpCfg := newMockMCPConfig(t, db, org.ID, user.ID, "test-mcp", map[string][2]string{"echo": {"Echo", "echo: "}}, nil, nil)
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.AlwaysEnableDebugLogs = true
		})
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "mcp-debug", ModelConfigID: model.ID, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Echo")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		require.NoError(t, srv.Close())
		assertMCPConnectDebugRun(t, db, chat.ID, 3)
	})

	t.Run("OnDecisionError", func(t *testing.T) {
		t.Parallel()
		var streamCount atomic.Int32
		env := newAnthropicTestEnv(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if isCompactionPrompt(t, req) {
				return anthropicCompactionResponse(t, req, "summary")
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if streamCount.Add(1) == 1 {
				return highUsageReadFileResponse("/tmp/a.txt")
			}
			return highUsageReadFileResponse("/tmp/b.txt")
		}, func(db database.Store, m database.ChatModelConfig) database.ChatModelConfig {
			return updateChatModelCompressionThreshold(t, db, m, 100, 70)
		}, map[string]string{"/tmp/a.txt": "1\tpackage main", "/tmp/b.txt": "1\tpackage main"}, func(cfg *chatd.Config) {
			cfg.AlwaysEnableDebugLogs = true
		})
		mcpCfg := newMockMCPConfig(t, env.db, env.org.ID, env.user.ID, "test-mcp", map[string][2]string{"echo": {"Echo", "echo: "}}, nil, nil)
		chat, err := env.server.CreateChat(env.ctx, chatd.CreateOptions{
			OrganizationID: env.org.ID, OwnerID: env.user.ID, WorkspaceID: uuid.NullUUID{UUID: env.ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: env.agent.ID, Valid: true},
			Title: "mcp-decision-err", ModelConfigID: env.model.ID, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("read files")},
		})
		require.NoError(t, err)
		waitForChatStatus(env.ctx, t, env.db, chat.ID, database.ChatStatusError)
		require.NoError(t, env.server.Close())
		assertMCPConnectDebugRun(t, env.db, chat.ID, 6)
	})

	for _, tc := range []struct {
		name        string
		failOnFirst bool
		minConnects int
	}{
		{name: "OnPrepareError", failOnFirst: false, minConnects: 2},
		{name: "OnFirstPrepareError", failOnFirst: true, minConnects: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			var failOverride atomic.Bool
			failOverride.Store(tc.failOnFirst)
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				failOverride.Store(true)
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Done!")...)
			})
			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
			mcpCfg := newMockMCPConfig(t, db, org.ID, user.ID, "test-mcp", map[string][2]string{"echo": {"Echo", "echo: "}}, nil, nil)
			srv := newActiveTestServer(t, &overrideReadFailStore{Store: db, fail: &failOverride}, ps, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
				cfg.AlwaysEnableDebugLogs = true
			})
			chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: tc.name, ModelConfigID: model.ID, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Say done.")},
			})
			require.NoError(t, err)
			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusError)
			require.NoError(t, srv.Close())
			assertMCPConnectDebugRun(t, db, chat.ID, tc.minConnects)
		})
	}
}
