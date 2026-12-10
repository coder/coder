package chatd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/safedial"
)

// countingHistoryStore wraps a database.Store (and every InTx store) to count
// history reads and optionally roll back a CommitStep transaction after its
// callback has already claimed SnapshotVersion.
type countingHistoryStore struct {
	database.Store
	userReads        *atomic.Int32
	promptReads      *atomic.Int32
	rollbackOnInsert func(database.InsertChatMessagesParams) bool
	afterRollback    func(rolledBackSnapshot int64)

	txSnapshotVersion int64
	txShouldRollback  bool
}

func (s *countingHistoryStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	var rolledBackVersion int64
	var didRollback bool
	err := s.Store.InTx(func(tx database.Store) error {
		inner := &countingHistoryStore{
			Store:            tx,
			userReads:        s.userReads,
			promptReads:      s.promptReads,
			rollbackOnInsert: s.rollbackOnInsert,
		}
		if err := fn(inner); err != nil {
			return err
		}
		if inner.txShouldRollback {
			rolledBackVersion = inner.txSnapshotVersion
			didRollback = true
			return xerrors.New("injected rollback after CommitStep callback")
		}
		return nil
	}, opts)
	if didRollback && s.afterRollback != nil {
		s.afterRollback(rolledBackVersion)
	}
	return err
}

func (s *countingHistoryStore) LockChatAndBumpSnapshotVersion(ctx context.Context, id uuid.UUID) (database.Chat, error) {
	chat, err := s.Store.LockChatAndBumpSnapshotVersion(ctx, id)
	if err == nil {
		s.txSnapshotVersion = chat.SnapshotVersion
	}
	return chat, err
}

func (s *countingHistoryStore) GetChatMessagesByChatID(ctx context.Context, arg database.GetChatMessagesByChatIDParams) ([]database.ChatMessage, error) {
	if s.userReads != nil {
		s.userReads.Add(1)
	}
	return s.Store.GetChatMessagesByChatID(ctx, arg)
}

func (s *countingHistoryStore) GetChatMessagesForPromptByChatID(ctx context.Context, chatID uuid.UUID) ([]database.ChatMessage, error) {
	if s.promptReads != nil {
		s.promptReads.Add(1)
	}
	return s.Store.GetChatMessagesForPromptByChatID(ctx, chatID)
}

func (s *countingHistoryStore) InsertChatMessages(ctx context.Context, arg database.InsertChatMessagesParams) ([]database.InsertChatMessagesRow, error) {
	rows, err := s.Store.InsertChatMessages(ctx, arg)
	if err == nil && s.rollbackOnInsert != nil && s.rollbackOnInsert(arg) {
		s.txShouldRollback = true
	}
	return rows, err
}

type countingTaskStarter struct {
	chatWorkerTaskStarter
	genCalls atomic.Int32
	genDone  chan error
}

func (s *countingTaskStarter) StartGeneration(ctx context.Context, input chatWorkerTaskStartInput) error {
	s.genCalls.Add(1)
	err := s.chatWorkerTaskStarter.StartGeneration(ctx, input)
	if s.genDone != nil {
		select {
		case s.genDone <- ctx.Err():
		default:
		}
	}
	return err
}

type ownedLoopHarness struct {
	db      database.Store
	ps      *recordingPubsub
	server  *Server
	starter *countingTaskStarter
	user    database.User
	org     database.Organization
	model   database.ChatModelConfig
	mcpCfg  database.MCPServerConfig
}

func newOwnedLoopHarness(
	t *testing.T,
	wrapDB func(database.Store) database.Store,
	onModel func(*chattest.OpenAIRequest) chattest.OpenAIResponse,
	onTool func(context.Context, string) (string, error),
) *ownedLoopHarness {
	t.Helper()
	db, rawPS := dbtestutil.NewDB(t)
	ps := newRecordingPubsub(rawPS)

	openAIURL := chattest.NewOpenAI(t, onModel)
	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "loop-mcp", Version: "1.0.0"}, nil)
	mcpSrv.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: "Echoes input",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"input": map[string]any{"type": "string"}},
			"required":   []string{"input"},
		},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args map[string]any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		in, _ := args["input"].(string)
		out := "echo:" + in
		if onTool != nil {
			var err error
			if out, err = onTool(ctx, in); err != nil {
				return nil, err
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}, nil
	})
	mcpTS := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(mcpTS.Close)

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	prov := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai-compat", DisplayName: "openai-compat", BaseUrl: openAIURL})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, IsDefault: true, OrganizationID: org.ID})
	mcpCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: org.ID, DisplayName: "Loop MCP", Slug: "loop-mcp", Url: mcpTS.URL,
		CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
	})

	serverDB := db
	if wrapDB != nil {
		serverDB = wrapDB(db)
	}
	var factory aibridge.TransportFactory = chattest.NewMockAIBridgeTransport(t, openAIURL)
	var factoryPtr atomic.Pointer[aibridge.TransportFactory]
	factoryPtr.Store(&factory)
	server, err := New(ps.Pubsub, Config{
		Logger:                     slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		Database:                   serverDB,
		ReplicaID:                  uuid.New(),
		PendingChatAcquireInterval: 10 * time.Millisecond,
		InFlightChatStaleAfter:     testutil.WaitSuperLong,
		Experiments:                codersdk.ExperimentsKnown,
		AIBridgeTransportFactory:   &factoryPtr,
		MCPHTTPClient: safedial.NewHTTPClient(nil, safedial.WithAllowedPrefixes(
			netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
		)),
	})
	require.NoError(t, err)
	baseStarter, err := newTaskStarter(
		server,
		server.chatWorker.opts,
		func(ctx context.Context, state runnerStateUpdate) {
			server.chatWorker.mu.Lock()
			mgr := server.chatWorker.manager
			server.chatWorker.mu.Unlock()
			if mgr != nil {
				mgr.RouteStateHint(ctx, state)
			}
		},
		func(ctx context.Context, key runnerKey) {
			server.chatWorker.mu.Lock()
			mgr := server.chatWorker.manager
			server.chatWorker.mu.Unlock()
			if mgr != nil {
				mgr.requestCleanup(ctx, key)
			}
		},
	)
	require.NoError(t, err)
	starter := &countingTaskStarter{chatWorkerTaskStarter: baseStarter, genDone: make(chan error, 8)}
	server.chatWorker.opts.TaskStarter = starter
	server.Start()
	t.Cleanup(func() { require.NoError(t, server.Close()) })

	return &ownedLoopHarness{db: db, ps: ps, server: server, starter: starter, user: user, org: org, model: model, mcpCfg: mcpCfg}
}

func (h *ownedLoopHarness) createChat(ctx context.Context, t *testing.T, title, prompt string) database.Chat {
	t.Helper()
	chat, err := h.server.CreateChat(ctx, CreateOptions{
		OrganizationID:     h.org.ID,
		OwnerID:            h.user.ID,
		Title:              title,
		ModelConfigID:      h.model.ID,
		MCPServerIDs:       []uuid.UUID{h.mcpCfg.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText(prompt)},
	})
	require.NoError(t, err)
	return chat
}

func (h *ownedLoopHarness) firstUserMessageID(ctx context.Context, t *testing.T, chatID uuid.UUID) int64 {
	t.Helper()
	msgs, err := h.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chatID})
	require.NoError(t, err)
	for _, m := range msgs {
		if m.Role == database.ChatMessageRoleUser {
			return m.ID
		}
	}
	t.Fatalf("no initial user message found for chat %s", chatID)
	return 0
}

func (h *ownedLoopHarness) waitWaiting(ctx context.Context, t *testing.T, chatID uuid.UUID) {
	t.Helper()
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		latest, err := h.db.GetChatByID(ctx, chatID)
		return err == nil && latest.Status == database.ChatStatusWaiting && !latest.WorkerID.Valid && !latest.RunnerID.Valid
	}, testutil.IntervalFast)
}

func TestOwnedTurnLoop_FiveToolCallsSingleTaskAndSingleHistoryRead(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	const toolSteps = 5
	var streamCalls, userReads, promptReads atomic.Int32
	h := newOwnedLoopHarness(t,
		func(db database.Store) database.Store {
			return &countingHistoryStore{Store: db, userReads: &userReads, promptReads: &promptReads}
		},
		func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if n := int(streamCalls.Add(1)); n <= toolSteps {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", fmt.Sprintf(`{"input":"step-%d"}`, n)))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("all five steps complete")...)
		},
		nil,
	)

	chat := h.createChat(ctx, t, "owned-loop-five-tools", "run 5 tools")
	h.waitWaiting(ctx, t, chat.ID)
	require.NoError(t, h.server.Close())

	require.Equal(t, int32(toolSteps+1), streamCalls.Load())
	require.Equal(t, int32(1), h.starter.genCalls.Load(), "all steps must execute in a single StartGeneration task")
	require.Equal(t, int32(1), userReads.Load(), "GetChatMessagesByChatID must run once at turn start")
	require.LessOrEqual(t, promptReads.Load(), int32(2), "GetChatMessagesForPromptByChatID must be <= 2 (1 turn + at most 1 async summary)")
}

func TestOwnedTurnLoop_RollbackAndCompetingEditVersionReuse(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	var streamCalls, assistantInserts atomic.Int32
	var rolledBack atomic.Bool
	rolledBackVerCh := make(chan int64, 1)
	releaseAfterEdit := make(chan struct{})

	h := newOwnedLoopHarness(t,
		func(db database.Store) database.Store {
			return &countingHistoryStore{
				Store: db,
				rollbackOnInsert: func(params database.InsertChatMessagesParams) bool {
					for _, role := range params.Role {
						if role == database.ChatMessageRoleAssistant && assistantInserts.Add(1) == 2 {
							return rolledBack.CompareAndSwap(false, true)
						}
					}
					return false
				},
				afterRollback: func(rolledBackSnapshot int64) {
					rolledBackVerCh <- rolledBackSnapshot
					<-releaseAfterEdit
				},
			}
		},
		func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "edited prompt") {
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("answered edited prompt")...)
				}
			}
			if streamCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", `{"input":"first"}`))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("ghost answer that must roll back")...)
		},
		nil,
	)

	chat := h.createChat(ctx, t, "rollback-version-reuse", "original prompt")
	initialUserMsgID := h.firstUserMessageID(ctx, t, chat.ID)

	var rolledBackVersion int64
	select {
	case rolledBackVersion = <-rolledBackVerCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for rollback injection")
	}

	editRes, err := h.server.EditMessage(ctx, EditMessageOptions{
		ChatID:          chat.ID,
		EditedMessageID: initialUserMsgID,
		Content:         []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited prompt")},
	})
	close(releaseAfterEdit)
	require.NoError(t, err)
	require.Equal(t, rolledBackVersion, editRes.Chat.SnapshotVersion, "EditMessage must reuse the rolled-back SnapshotVersion")

	h.waitWaiting(ctx, t, chat.ID)
	finalMsgs, err := h.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	var texts []string
	for _, m := range finalMsgs {
		parts, parseErr := chatprompt.ParseContent(m)
		require.NoError(t, parseErr)
		for _, p := range parts {
			if p.Type == codersdk.ChatMessagePartTypeText {
				texts = append(texts, p.Text)
			}
		}
	}
	require.Contains(t, texts, "edited prompt")
	require.Contains(t, texts, "answered edited prompt")
	require.NotContains(t, texts, "ghost answer that must roll back")
}

func TestOwnedTurnLoop_ExternalPreemptionMidToolCancelsImmediately(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		preempt func(context.Context, *testing.T, *ownedLoopHarness, database.Chat, int64)
	}{
		{
			name: "Interrupt",
			preempt: func(ctx context.Context, t *testing.T, h *ownedLoopHarness, chat database.Chat, _ int64) {
				_, _, err := h.server.InterruptChat(ctx, chat)
				require.NoError(t, err)
			},
		},
		{
			name: "Edit",
			preempt: func(ctx context.Context, t *testing.T, h *ownedLoopHarness, chat database.Chat, userMsgID int64) {
				_, err := h.server.EditMessage(ctx, EditMessageOptions{
					ChatID: chat.ID, EditedMessageID: userMsgID,
					Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited mid-tool")},
				})
				require.NoError(t, err)
			},
		},
		{
			name: "Archive",
			preempt: func(_ context.Context, t *testing.T, h *ownedLoopHarness, chat database.Chat, _ int64) {
				forceExecutionStateAndPublish(t, &workerTestFixture{db: h.db, pubsub: h.ps}, chat.ID, database.ChatStatusRunning, true)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			toolStarted := make(chan struct{})
			unblockTool := make(chan struct{})
			var startedOnce, unblockOnce sync.Once
			releaseTool := func() { unblockOnce.Do(func() { close(unblockTool) }) }
			defer releaseTool()

			var streamCalls atomic.Int32
			h := newOwnedLoopHarness(t, nil,
				func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					if !req.Stream {
						return chattest.OpenAINonStreamingResponse("title")
					}
					if streamCalls.Add(1) == 1 {
						return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", `{"input":"block"}`))
					}
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done after preemption")...)
				},
				func(toolCtx context.Context, _ string) (string, error) {
					startedOnce.Do(func() { close(toolStarted) })
					select {
					case <-toolCtx.Done():
						return "", toolCtx.Err()
					case <-unblockTool:
						return "unblocked", nil
					}
				},
			)

			chat := h.createChat(ctx, t, "preempt-"+tc.name, "call blocking tool")
			initialUserMsgID := h.firstUserMessageID(ctx, t, chat.ID)

			select {
			case <-toolStarted:
			case <-ctx.Done():
				t.Fatal("timed out waiting for tool call to start")
			}

			tc.preempt(ctx, t, h, chat, initialUserMsgID)

			select {
			case cancelErr := <-h.starter.genDone:
				require.True(t, errors.Is(cancelErr, context.Canceled), "expected context.Canceled, got %v", cancelErr)
			case <-ctx.Done():
				t.Fatal("timed out waiting for generation cancellation")
			}
			releaseTool()
		})
	}
}

func TestTurnHistory_MatchesSQLCompactionAndStopNudgeCap(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitMedium)
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	machine := chatstate.NewChatMachine(f.db, f.pubsub, chat.ID)

	initialUser, err := f.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	initialPrompt, err := f.db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
	require.NoError(t, err)
	history := turnHistory{userMsgs: initialUser, promptMsgs: initialPrompt}

	msg := func(role database.ChatMessageRole, vis database.ChatMessageVisibility, compressed bool, text string) chatstate.Message {
		t.Helper()
		raw, marshalErr := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
		require.NoError(t, marshalErr)
		return chatstate.Message{Role: role, Content: raw, Visibility: vis, Compressed: compressed, ContentVersion: chatprompt.CurrentContentVersion}
	}
	commitAndVerify := func(msgs ...chatstate.Message) {
		t.Helper()
		var inserted []database.ChatMessage
		_, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			res, stepErr := tx.CommitStep(chatstate.CommitStepInput{Messages: msgs})
			inserted = res.InsertedMessages
			return stepErr
		})
		require.NoError(t, err)
		history.appendMessages(inserted)

		sqlUser, err := f.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		sqlPrompt, err := f.db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, messageIDs(sqlUser), messageIDs(history.userMsgs))
		require.Equal(t, messageIDs(sqlPrompt), messageIDs(history.promptMsgs))
	}

	commitAndVerify(
		msg(database.ChatMessageRoleSystem, database.ChatMessageVisibilityModel, false, "sys"),
		msg(database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, false, "a1"),
		msg(database.ChatMessageRoleTool, database.ChatMessageVisibilityModel, false, "t1"),
		msg(database.ChatMessageRoleSystem, database.ChatMessageVisibilityUser, false, "notice"),
	)
	commitAndVerify(
		msg(database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, true, "summary"),
		msg(database.ChatMessageRoleAssistant, database.ChatMessageVisibilityUser, true, "compacted ui"),
		msg(database.ChatMessageRoleTool, database.ChatMessageVisibilityBoth, true, "compacted tool"),
		msg(database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, false, "replayed pending"),
	)
	commitAndVerify(
		msg(database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, false, "a2"),
	)

	var tracker stopNudgeTracker
	turnKey := stopNudgeKey(history.userMsgs)
	require.NotZero(t, turnKey)
	require.True(t, tracker.claim(turnKey))
	require.True(t, tracker.isPending(turnKey))
	require.True(t, tracker.consume(turnKey))
	require.False(t, tracker.claim(turnKey), "stop nudge cap must survive task restarts")
	tracker.reset()
	require.True(t, tracker.claim(turnKey))
}

func messageIDs(msgs []database.ChatMessage) []int64 {
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	return ids
}
