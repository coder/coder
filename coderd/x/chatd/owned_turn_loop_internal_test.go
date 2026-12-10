package chatd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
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
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/safedial"
)

// countingHistoryStore wraps a database.Store (and every InTx store) to count
// history reads / lock transitions, run optional post-commit hooks, and
// optionally roll back a CommitStep transaction after its callback has already
// claimed SnapshotVersion.
type countingHistoryStore struct {
	database.Store
	userReads        *atomic.Int32
	promptReads      *atomic.Int32
	lockCount        *atomic.Int32
	afterInsertTx    func(context.Context, database.InsertChatMessagesParams)
	rollbackOnInsert func(database.InsertChatMessagesParams) bool
	afterRollback    func(rolledBackSnapshot int64)

	txSnapshotVersion int64
	txShouldRollback  bool
	txInsertedParams  *database.InsertChatMessagesParams
}

func (s *countingHistoryStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	var rolledBackVersion int64
	var didRollback bool
	var committedInsert *database.InsertChatMessagesParams
	err := s.Store.InTx(func(tx database.Store) error {
		inner := &countingHistoryStore{
			Store:            tx,
			userReads:        s.userReads,
			promptReads:      s.promptReads,
			lockCount:        s.lockCount,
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
		committedInsert = inner.txInsertedParams
		return nil
	}, opts)
	if didRollback && s.afterRollback != nil {
		s.afterRollback(rolledBackVersion)
	}
	if err == nil && committedInsert != nil && s.afterInsertTx != nil {
		s.afterInsertTx(context.Background(), *committedInsert)
	}
	return err
}

func (s *countingHistoryStore) LockChatAndBumpSnapshotVersion(ctx context.Context, id uuid.UUID) (database.Chat, error) {
	if s.lockCount != nil {
		s.lockCount.Add(1)
	}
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
	if err == nil {
		copied := arg
		s.txInsertedParams = &copied
		if s.rollbackOnInsert != nil && s.rollbackOnInsert(arg) {
			s.txShouldRollback = true
		}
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
	db        database.Store
	ps        *recordingPubsub
	server    *Server
	starter   *countingTaskStarter
	openAIURL string
	user      database.User
	org       database.Organization
	model     database.ChatModelConfig
	mcpCfg    database.MCPServerConfig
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
	server, err := New(ps, Config{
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

	return &ownedLoopHarness{db: db, ps: ps, server: server, starter: starter, openAIURL: openAIURL, user: user, org: org, model: model, mcpCfg: mcpCfg}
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

// TestOwnedTurnLoop_FusedStepCommit verifies fused CommitStep +
// RecordGenerationAttempt behavior across lock/pubsub update volume, steer
// delivery before model calls, pre-side-effect fence enforcement without
// pubsub, live stream subscription, interrupt on a prefused attempt, and crash
// recovery after a fused commit.
func TestOwnedTurnLoop_FusedStepCommit(t *testing.T) {
	t.Parallel()

	t.Run("SingleUpdateAndChatUpdatePerStep", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		const toolRounds = 5
		var streamCalls, lockCount atomic.Int32
		h := newOwnedLoopHarness(t,
			func(db database.Store) database.Store {
				return &countingHistoryStore{Store: db, lockCount: &lockCount}
			},
			func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if n := int(streamCalls.Add(1)); n <= toolRounds {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", fmt.Sprintf(`{"input":"r-%d"}`, n)))
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("all done")...)
			},
			nil,
		)

		chat := h.createChat(ctx, t, "fused-pubsub-count", "run 5 tools")
		h.waitWaiting(ctx, t, chat.ID)
		require.NoError(t, h.server.Close())

		got, err := h.db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status)

		// 5 tool rounds: Acquire(1) + step1 begin(1) + 5*(assistant commit(1) +
		// tool commit(1)) + final assistant commit(1) + FinishTurn(1) + Abandon(1) = 15.
		// Without fusion each intermediate round would take 4 locks (25 total).
		require.Equal(t, int32(15), lockCount.Load())

		// Collect chat:update events for this chat from the recording pubsub.
		// CreateChat publishes 1 initial chat:update (SnapshotVersion=1), and
		// each of the 15 ChatMachine.Update transactions publishes exactly 1
		// chat:update notification, for 16 total.
		var updates []coderdpubsub.ChatStateUpdateMessage
		channel := coderdpubsub.ChatStateUpdateChannel(chat.ID)
		for _, ev := range h.ps.published() {
			if ev.channel != channel {
				continue
			}
			var msg coderdpubsub.ChatStateUpdateMessage
			if json.Unmarshal(ev.payload, &msg) == nil {
				updates = append(updates, msg)
			}
		}
		require.Len(t, updates, 16)

		var fusedTransitions int
		for i := 1; i < len(updates); i++ {
			if updates[i].HistoryVersion > updates[i-1].HistoryVersion && updates[i].GenerationAttempt == 1 {
				fusedTransitions++
			}
		}
		// 5 assistant commits (fusing execute_local_tools attempt 1) +
		// 5 tool-result commits (fusing generate_assistant attempt 1) = 10 fused commits.
		require.Equal(t, 10, fusedTransitions)
	})

	t.Run("SteerQueuedBeforeModelCallDeliveredBeforeLLM", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		toolStarted := make(chan struct{})
		releaseTool := make(chan struct{})
		var startOnce, releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(releaseTool) }) }
		t.Cleanup(unblock)

		var reqMu sync.Mutex
		var secondReqMessages []chattest.OpenAIMessage
		var streamCalls atomic.Int32
		h := newOwnedLoopHarness(t, nil,
			func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if streamCalls.Add(1) == 1 {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", `{"input":"wait"}`))
				}
				reqMu.Lock()
				secondReqMessages = append([]chattest.OpenAIMessage(nil), req.Messages...)
				reqMu.Unlock()
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("saw steer")...)
			},
			func(toolCtx context.Context, in string) (string, error) {
				startOnce.Do(func() { close(toolStarted) })
				select {
				case <-releaseTool:
					return "echo:" + in, nil
				case <-toolCtx.Done():
					return "", toolCtx.Err()
				}
			},
		)

		chat := h.createChat(ctx, t, "fused-steer", "call echo")
		testutil.TryReceive(ctx, t, toolStarted)
		sent, err := h.server.SendMessage(ctx, SendMessageOptions{
			ChatID:    chat.ID,
			CreatedBy: h.user.ID,
			Content:   []codersdk.ChatMessagePart{codersdk.ChatMessageText("pivot now")},
		})
		require.NoError(t, err)
		require.True(t, sent.Queued)
		unblock()

		h.waitWaiting(ctx, t, chat.ID)
		require.NoError(t, h.server.Close())

		reqMu.Lock()
		gotSecond := append([]chattest.OpenAIMessage(nil), secondReqMessages...)
		reqMu.Unlock()
		require.GreaterOrEqual(t, len(gotSecond), 2)
		require.Equal(t, "tool", gotSecond[len(gotSecond)-2].Role)
		require.Equal(t, chattest.OpenAIMessage{Role: "user", Content: "pivot now"}, gotSecond[len(gotSecond)-1])
	})

	t.Run("PausedSteerKeepsPrefusedAttemptOne", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		toolStarted := make(chan struct{})
		releaseTool := make(chan struct{})
		var startOnce, releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(releaseTool) }) }
		defer unblock()

		var (
			streamCalls       atomic.Int32
			secondCallAttempt atomic.Int64
			chatID            atomic.Pointer[uuid.UUID]
			h                 *ownedLoopHarness
		)
		h = newOwnedLoopHarness(t, nil,
			func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if streamCalls.Add(1) == 1 {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", `{"input":"wait"}`))
				}
				if cur, err := h.db.GetChatByID(ctx, *chatID.Load()); err == nil {
					secondCallAttempt.Store(cur.GenerationAttempt)
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done with paused steer")...)
			},
			func(toolCtx context.Context, in string) (string, error) {
				startOnce.Do(func() { close(toolStarted) })
				select {
				case <-releaseTool:
					return "echo:" + in, nil
				case <-toolCtx.Done():
					return "", toolCtx.Err()
				}
			},
		)

		chat := h.createChat(ctx, t, "fused-paused-steer", "call echo")
		chatID.Store(&chat.ID)
		testutil.TryReceive(ctx, t, toolStarted)

		sent, err := h.server.SendMessage(ctx, SendMessageOptions{
			ChatID:    chat.ID,
			CreatedBy: h.user.ID,
			Content:   []codersdk.ChatMessagePart{codersdk.ChatMessageText("editing steer")},
		})
		require.NoError(t, err)
		require.True(t, sent.Queued)
		// Mark the queued steer row as under edit so the steer lane is paused.
		_, err = h.db.UpdateChatQueuedMessageEditing(ctx, database.UpdateChatQueuedMessageEditingParams{
			ID:      sent.QueuedMessage.ID,
			ChatID:  chat.ID,
			Editing: true,
		})
		require.NoError(t, err)
		unblock()

		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			latest, getErr := h.db.GetChatByID(ctx, chat.ID)
			return getErr == nil && latest.Status == database.ChatStatusPaused && !latest.WorkerID.Valid
		}, testutil.IntervalFast)
		require.Equal(t, int64(1), secondCallAttempt.Load(), "paused steer must not burn attempt 1 into attempt 2")
	})

	t.Run("InterruptDuringPrepareBlocksSideEffectsWithoutPubsub", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name            string
			triggerRole     database.ChatMessageRole
			wantToolCalls   int32
			wantStreamCalls int32
		}{
			{
				name:            "BeforeTool",
				triggerRole:     database.ChatMessageRoleAssistant,
				wantToolCalls:   0,
				wantStreamCalls: 1,
			},
			{
				name:            "BeforeAssistant",
				triggerRole:     database.ChatMessageRoleTool,
				wantToolCalls:   1,
				wantStreamCalls: 1,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				var toolCalls, streamCalls atomic.Int32
				var injectedInterrupt atomic.Bool
				var rawDB database.Store
				h := newOwnedLoopHarness(t,
					func(db database.Store) database.Store {
						rawDB = db
						return &countingHistoryStore{
							Store: db,
							afterInsertTx: func(hookCtx context.Context, arg database.InsertChatMessagesParams) {
								if !slices.Contains(arg.Role, tc.triggerRole) || !injectedInterrupt.CompareAndSwap(false, true) {
									return
								}
								current, getErr := rawDB.GetChatByID(hookCtx, arg.ChatID)
								if getErr != nil {
									return
								}
								_, _ = rawDB.UpdateChatExecutionState(hookCtx, database.UpdateChatExecutionStateParams{
									ID:       current.ID,
									Status:   database.ChatStatusInterrupting,
									WorkerID: current.WorkerID,
									RunnerID: current.RunnerID,
								})
							},
						}
					},
					func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
						if !req.Stream {
							return chattest.OpenAINonStreamingResponse("title")
						}
						streamCalls.Add(1)
						return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", `{"input":"call"}`))
					},
					func(_ context.Context, in string) (string, error) {
						toolCalls.Add(1)
						return "echo:" + in, nil
					},
				)

				chat := h.createChat(ctx, t, "fused-interrupt-"+tc.name, "call echo")
				select {
				case <-h.starter.genDone:
				case <-ctx.Done():
					t.Fatal("timed out waiting for generation task to exit on fence mismatch")
				}
				require.True(t, injectedInterrupt.Load())
				require.Equal(t, tc.wantToolCalls, toolCalls.Load())
				require.Equal(t, tc.wantStreamCalls, streamCalls.Load())
				latest, err := h.db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.Equal(t, database.ChatStatusInterrupting, latest.Status)
			})
		}
	})

	t.Run("StreamSubscriberReceivesFusedStepsCleanly", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		firstToolGate := make(chan struct{})
		var gateOnce sync.Once
		releaseGate := func() { gateOnce.Do(func() { close(firstToolGate) }) }
		t.Cleanup(releaseGate)

		var streamCalls atomic.Int32
		h := newOwnedLoopHarness(t, nil,
			func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if streamCalls.Add(1) == 1 {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", `{"input":"hi"}`))
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("streamed reply")...)
			},
			func(toolCtx context.Context, in string) (string, error) {
				select {
				case <-firstToolGate:
					return "echo:" + in, nil
				case <-toolCtx.Done():
					return "", toolCtx.Err()
				}
			},
		)

		chat := h.createChat(ctx, t, "fused-stream-subscriber", "hello stream")
		_, events, cancel, ok := h.server.Subscribe(ctx, chat.ID, nil, 0, 0)
		require.True(t, ok)

		var collectedMu sync.Mutex
		var collected []codersdk.ChatStreamEvent
		collectorDone := make(chan struct{})
		go func() {
			defer close(collectorDone)
			for ev := range events {
				collectedMu.Lock()
				collected = append(collected, ev)
				collectedMu.Unlock()
			}
		}()

		releaseGate()
		h.waitWaiting(ctx, t, chat.ID)
		require.Eventually(t, func() bool {
			collectedMu.Lock()
			defer collectedMu.Unlock()
			for _, ev := range collected {
				if ev.Type == codersdk.ChatStreamEventTypeStatus && ev.Status != nil && ev.Status.Status == codersdk.ChatStatusWaiting {
					return true
				}
			}
			return false
		}, testutil.WaitShort, testutil.IntervalFast)
		cancel()
		<-collectorDone
		require.NoError(t, h.server.Close())

		collectedMu.Lock()
		evs := append([]codersdk.ChatStreamEvent(nil), collected...)
		collectedMu.Unlock()

		seenMsgIDs := make(map[int64]int)
		var sawToolCall, sawToolResult, sawFinalAssistant bool
		var streamedText strings.Builder
		for _, ev := range evs {
			if ev.Type == codersdk.ChatStreamEventTypeMessage && ev.Message != nil {
				seenMsgIDs[ev.Message.ID]++
				for _, part := range ev.Message.Content {
					switch part.Type {
					case codersdk.ChatMessagePartTypeToolCall:
						if part.ToolName == "loop-mcp__echo" {
							sawToolCall = true
						}
					case codersdk.ChatMessagePartTypeToolResult:
						if part.ToolName == "loop-mcp__echo" {
							sawToolResult = true
						}
					case codersdk.ChatMessagePartTypeText:
						if ev.Message.Role == codersdk.ChatMessageRoleAssistant && strings.Contains(part.Text, "streamed reply") {
							sawFinalAssistant = true
						}
					}
				}
			}
			if ev.Type == codersdk.ChatStreamEventTypeMessagePart && ev.MessagePart != nil &&
				ev.MessagePart.Role == codersdk.ChatMessageRoleAssistant &&
				ev.MessagePart.Part.Type == codersdk.ChatMessagePartTypeText {
				streamedText.WriteString(ev.MessagePart.Part.Text)
			}
		}
		require.True(t, sawToolCall, "stream subscriber must receive tool call message")
		require.True(t, sawToolResult, "stream subscriber must receive tool result message")
		require.True(t, sawFinalAssistant, "stream subscriber must receive final assistant message")
		for id, count := range seenMsgIDs {
			require.Equal(t, 1, count, "message %d must not be duplicated on stream", id)
		}
		require.Contains(t, streamedText.String(), "streamed reply", "stream subscriber must receive live text parts from fused attempt")
	})

	t.Run("InterruptDuringFusedAttemptPreservesPartialText", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		secondStreamChunked := make(chan struct{})
		var streamCalls atomic.Int32
		h := newOwnedLoopHarness(t, nil,
			func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if streamCalls.Add(1) == 1 {
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", `{"input":"go"}`))
				}
				chunks := make(chan chattest.OpenAIChunk, 4)
				go func() {
					defer close(chunks)
					for _, c := range chattest.OpenAITextChunks("partial fused answer") {
						chunks <- c
					}
					close(secondStreamChunked)
					<-req.Context().Done()
				}()
				return chattest.OpenAIResponse{StreamingChunks: chunks}
			},
			nil,
		)

		chat := h.createChat(ctx, t, "fused-interrupt-partial", "tool then interrupt")
		testutil.TryReceive(ctx, t, secondStreamChunked)

		latest, err := h.db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, int64(1), latest.GenerationAttempt)

		// Wait until the stream consumer has buffered the partial text before interrupting.
		_, events, cancel, ok := h.server.Subscribe(ctx, chat.ID, nil, 0, 0)
		require.True(t, ok)
		var bufferedText strings.Builder
		bufferedDone := make(chan struct{})
		go func() {
			defer close(bufferedDone)
			for ev := range events {
				if ev.Type == codersdk.ChatStreamEventTypeMessagePart && ev.MessagePart != nil &&
					ev.MessagePart.Role == codersdk.ChatMessageRoleAssistant &&
					ev.MessagePart.Part.Type == codersdk.ChatMessagePartTypeText {
					bufferedText.WriteString(ev.MessagePart.Part.Text)
					if strings.Contains(bufferedText.String(), "partial fused answer") {
						return
					}
				}
			}
		}()
		testutil.TryReceive(ctx, t, bufferedDone)
		cancel()

		updated, interrupted, err := h.server.InterruptChat(ctx, latest)
		require.NoError(t, err)
		require.True(t, interrupted)
		require.Equal(t, database.ChatStatusInterrupting, updated.Status)

		h.waitWaiting(ctx, t, chat.ID)
		msgs, err := h.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		require.True(t, slices.ContainsFunc(msgs, func(m database.ChatMessage) bool {
			return m.Role == database.ChatMessageRoleAssistant && strings.Contains(string(m.Content.RawMessage), "partial fused answer")
		}), "interrupt during fused attempt must persist partial text from episode (H', 1)")
	})

	t.Run("CrashRecoveryAfterFusedCommitAdvancesToAttemptTwo", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		secondStreamStarted := make(chan struct{})
		var streamCalls atomic.Int32
		h := newOwnedLoopHarness(t, nil,
			func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				switch streamCalls.Add(1) {
				case 1:
					return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("loop-mcp__echo", `{"input":"crash"}`))
				case 2:
					close(secondStreamStarted)
					<-req.Context().Done()
					return chattest.OpenAIStreamingResponse()
				default:
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("recovered answer")...)
				}
			},
			nil,
		)

		chat := h.createChat(ctx, t, "fused-crash-recovery", "crash after fused commit")
		testutil.TryReceive(ctx, t, secondStreamStarted)

		beforeCrash, err := h.db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, int64(1), beforeCrash.GenerationAttempt)
		require.NoError(t, h.server.Close())

		// Clear stale ownership so server2 acquires immediately, simulating
		// takeover after worker 1 crashed with generation_attempt == 1 in DB.
		_, err = h.db.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{
			ID:     chat.ID,
			Status: database.ChatStatusRunning,
		})
		require.NoError(t, err)

		var observedAttemptTwo atomic.Bool
		unsub, err := h.ps.SubscribeWithErr(coderdpubsub.ChatStateUpdateChannel(chat.ID),
			coderdpubsub.HandleChatStateUpdate(func(_ context.Context, msg coderdpubsub.ChatStateUpdateMessage, err error) {
				if err == nil && msg.HistoryVersion == beforeCrash.HistoryVersion && msg.GenerationAttempt == 2 {
					observedAttemptTwo.Store(true)
				}
			}))
		require.NoError(t, err)
		defer unsub()

		var factory aibridge.TransportFactory = chattest.NewMockAIBridgeTransport(t, h.openAIURL)
		var factoryPtr atomic.Pointer[aibridge.TransportFactory]
		factoryPtr.Store(&factory)
		server2, err := New(h.ps.Pubsub, Config{
			Logger:                     slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
			Database:                   h.db,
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
		server2.Start()
		t.Cleanup(func() { require.NoError(t, server2.Close()) })

		h.waitWaiting(ctx, t, chat.ID)
		require.Eventually(t, observedAttemptTwo.Load, testutil.WaitShort, testutil.IntervalFast,
			"recovered worker must increment fused attempt 1 to attempt 2")
		msgs, err := h.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		require.True(t, slices.ContainsFunc(msgs, func(m database.ChatMessage) bool {
			return m.Role == database.ChatMessageRoleAssistant && strings.Contains(string(m.Content.RawMessage), "recovered answer")
		}))
	})
}
