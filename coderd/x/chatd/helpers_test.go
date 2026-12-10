package chatd //nolint:testpackage // Uses unexported chatworker helpers.

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// internalTestEnv bundles the common DB, pubsub, user/org/model, and internal
// Server setup shared across package-chatd tests.
type internalTestEnv struct {
	t      *testing.T
	ctx    context.Context
	db     database.Store
	ps     dbpubsub.Pubsub
	user   database.User
	org    database.Organization
	model  database.ChatModelConfig
	server *Server
}

func withInternalTestServerStoreWrap(wrap func(database.Store) database.Store) internalTestServerOpt {
	return func(cfg *internalTestServerConfig) {
		cfg.storeWrap = wrap
	}
}

func newInternalTestEnv(t *testing.T, opts ...internalTestServerOpt) *internalTestEnv {
	t.Helper()
	var cfg internalTestServerConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	db, ps := dbtestutil.NewDB(t)
	user, org, model := seedInternalChatDeps(t, db)
	serverDB := db
	if cfg.storeWrap != nil {
		serverDB = cfg.storeWrap(db)
	}
	server := newInternalTestServer(t, serverDB, ps, opts...)
	return &internalTestEnv{
		t:      t,
		ctx:    dbauthz.AsChatd(testutil.Context(t, testutil.WaitLong)),
		db:     db,
		ps:     ps,
		user:   user,
		org:    org,
		model:  model,
		server: server,
	}
}

func (e *internalTestEnv) createChat(title string, opts ...func(*CreateOptions)) database.Chat {
	e.t.Helper()
	createOpts := CreateOptions{
		OrganizationID:     e.org.ID,
		OwnerID:            e.user.ID,
		Title:              title,
		ModelConfigID:      e.model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
	}
	for _, opt := range opts {
		opt(&createOpts)
	}
	created, err := e.server.CreateChat(e.ctx, createOpts)
	require.NoError(e.t, err)
	return e.getChat(created.ID)
}

func (e *internalTestEnv) getChat(chatID uuid.UUID) database.Chat {
	e.t.Helper()
	chat, err := e.db.GetChatByID(e.ctx, chatID)
	require.NoError(e.t, err)
	return chat
}

func (e *internalTestEnv) addModel(modelName string, enabled bool) database.ChatModelConfig {
	e.t.Helper()
	return insertInternalChatModelConfig(e.t, e.db, e.org.ID, modelName, enabled)
}

func (e *internalTestEnv) addProviderModel(provider, modelName string, enabled bool) database.ChatModelConfig {
	e.t.Helper()
	return insertInternalChatModelConfigForProvider(e.t, e.db, e.org.ID, provider, modelName, enabled)
}

type workerTestFixture struct {
	db database.Store
	// createRunningChat, createRequiresActionChat, acquireChat, and
	// forceExecutionState clear setup events so task assertions exclude them.
	// interruptChat keeps its own events for interruption assertions.
	pubsub *recordingPubsub
	sqlDB  *sql.DB
	user   database.User
	org    database.Organization
	model  database.ChatModelConfig
}

type publishedEvent struct {
	channel string
	payload []byte
}

type recordingPubsub struct {
	// Embed the full pubsub so a recordingPubsub can also stand in for a
	// Server's pubsub, recording every published event.
	dbpubsub.Pubsub
	mu        sync.Mutex
	events    []publishedEvent
	onPublish func(channel string)
}

func newRecordingPubsub(inner dbpubsub.Pubsub) *recordingPubsub {
	return &recordingPubsub{Pubsub: inner}
}

func (p *recordingPubsub) Publish(channel string, payload []byte) error {
	p.mu.Lock()
	p.events = append(p.events, publishedEvent{
		channel: channel,
		payload: append([]byte(nil), payload...),
	})
	onPublish := p.onPublish
	p.mu.Unlock()
	if onPublish != nil {
		onPublish(channel)
	}
	return p.Pubsub.Publish(channel, payload)
}

func (p *recordingPubsub) clear() {
	p.mu.Lock()
	p.events = nil
	p.mu.Unlock()
}

func (p *recordingPubsub) published() []publishedEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]publishedEvent(nil), p.events...)
}

func (p *recordingPubsub) ownershipMessages(t *testing.T) []coderdpubsub.ChatStateOwnershipMessage {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	messages := make([]coderdpubsub.ChatStateOwnershipMessage, 0)
	for _, event := range p.events {
		if event.channel != coderdpubsub.ChatStateOwnershipChannel {
			continue
		}
		var msg coderdpubsub.ChatStateOwnershipMessage
		require.NoError(t, json.Unmarshal(event.payload, &msg))
		messages = append(messages, msg)
	}
	return messages
}

func (p *recordingPubsub) watchEvents(t *testing.T) []codersdk.ChatWatchEvent {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	events := make([]codersdk.ChatWatchEvent, 0)
	for _, event := range p.events {
		var msg codersdk.ChatWatchEvent
		if err := json.Unmarshal(event.payload, &msg); err != nil {
			continue
		}
		if event.channel != coderdpubsub.ChatWatchEventChannel(msg.Chat.OwnerID) {
			continue
		}
		events = append(events, msg)
	}
	return events
}

func (p *recordingPubsub) stateUpdateMessages(t *testing.T, chatID uuid.UUID) []coderdpubsub.ChatStateUpdateMessage {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	messages := make([]coderdpubsub.ChatStateUpdateMessage, 0)
	for _, event := range p.events {
		if event.channel != coderdpubsub.ChatStateUpdateChannel(chatID) {
			continue
		}
		var msg coderdpubsub.ChatStateUpdateMessage
		require.NoError(t, json.Unmarshal(event.payload, &msg))
		messages = append(messages, msg)
	}
	return messages
}

func newWorkerTestFixture(t *testing.T) *workerTestFixture {
	t.Helper()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         user.ID,
		OrganizationID: org.ID,
	})
	dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:    "openai",
		DisplayName: "openai",
		BaseUrl:     "http://example.invalid",
	})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		IsDefault:      true,
		OrganizationID: org.ID,
	})
	return &workerTestFixture{db: db, pubsub: newRecordingPubsub(ps), sqlDB: sqlDB, user: user, org: org, model: model}
}

func (f *workerTestFixture) createRunningChat(t *testing.T) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	res, err := chatstate.CreateChat(ctx, f.db, f.pubsub, chatstate.CreateChatInput{
		OrganizationID:    f.org.ID,
		OwnerID:           f.user.ID,
		LastModelConfigID: f.model.ID,
		Title:             "test",
		ClientType:        database.ChatClientTypeApi,
		InitialStatus:     database.ChatStatusRunning,
		InitialMessages: []chatstate.Message{
			userTextMessage(t, "hello", f.user.ID, f.model.ID),
		},
	})
	require.NoError(t, err)
	f.pubsub.clear()
	return res.Chat
}

func (f *workerTestFixture) createRunningSubagentChat(t *testing.T, parentID uuid.UUID) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	res, err := chatstate.CreateChat(ctx, f.db, f.pubsub, chatstate.CreateChatInput{
		OrganizationID:    f.org.ID,
		OwnerID:           f.user.ID,
		LastModelConfigID: f.model.ID,
		Title:             "subagent",
		ClientType:        database.ChatClientTypeApi,
		ParentChatID:      uuid.NullUUID{UUID: parentID, Valid: true},
		RootChatID:        uuid.NullUUID{UUID: parentID, Valid: true},
		InitialMessages: []chatstate.Message{
			userTextMessage(t, "hello", f.user.ID, f.model.ID),
		},
	})
	require.NoError(t, err)
	return res.Chat
}

func (f *workerTestFixture) createRequiresActionChat(t *testing.T) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	toolName := "dynamic_" + uuid.NewString()
	dynamicTools, err := json.Marshal([]codersdk.DynamicTool{{
		Name:        toolName,
		Description: "test tool",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}})
	require.NoError(t, err)
	res, err := chatstate.CreateChat(ctx, f.db, f.pubsub, chatstate.CreateChatInput{
		OrganizationID:    f.org.ID,
		OwnerID:           f.user.ID,
		LastModelConfigID: f.model.ID,
		Title:             "test",
		ClientType:        database.ChatClientTypeApi,
		DynamicTools: pqtype.NullRawMessage{
			RawMessage: dynamicTools,
			Valid:      true,
		},
		InitialStatus: database.ChatStatusRunning,
		InitialMessages: []chatstate.Message{
			userTextMessage(t, "hello", f.user.ID, f.model.ID),
		},
	})
	require.NoError(t, err)
	machine := chatstate.NewChatMachine(f.db, f.pubsub, res.Chat.ID)
	_, err = machine.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.CommitStep(chatstate.CommitStepInput{
			Messages: []chatstate.Message{
				assistantToolCallMessage(t, f.model.ID, toolName),
			},
		})
		return err
	})
	require.NoError(t, err)
	_, err = machine.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.EnterRequiresAction(chatstate.EnterRequiresActionInput{})
		return err
	})
	require.NoError(t, err)
	chat, err := f.db.GetChatByID(ctx, res.Chat.ID)
	require.NoError(t, err)
	f.pubsub.clear()
	return chat
}

func userTextMessage(t *testing.T, text string, createdBy uuid.UUID, modelConfigID uuid.UUID) chatstate.Message {
	t.Helper()
	raw, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	return chatstate.Message{
		Role:           database.ChatMessageRoleUser,
		Content:        raw,
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		CreatedBy:      uuid.NullUUID{UUID: createdBy, Valid: true},
		ModelConfigID:  uuid.NullUUID{UUID: modelConfigID, Valid: true},
	}
}

func assistantTextMessage(t *testing.T, text string, modelConfigID uuid.UUID) chatstate.Message {
	t.Helper()
	raw, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	return chatstate.Message{
		Role:           database.ChatMessageRoleAssistant,
		Content:        raw,
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		ModelConfigID:  uuid.NullUUID{UUID: modelConfigID, Valid: true},
	}
}

func assistantToolCallMessage(t *testing.T, modelConfigID uuid.UUID, toolName string) chatstate.Message {
	t.Helper()
	raw, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{{
		Type:       codersdk.ChatMessagePartTypeToolCall,
		ToolCallID: "call_" + uuid.NewString(),
		ToolName:   toolName,
		Args:       json.RawMessage(`{}`),
	}})
	require.NoError(t, err)
	return chatstate.Message{
		Role:           database.ChatMessageRoleAssistant,
		Content:        raw,
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		ModelConfigID:  uuid.NullUUID{UUID: modelConfigID, Valid: true},
	}
}

func testOptions(t *testing.T, f *workerTestFixture, starter chatWorkerTaskStarter) chatWorkerOptions {
	t.Helper()
	if starter == nil {
		starter = newRecordingTaskStarter()
	}
	return chatWorkerOptions{
		WorkerID:                   uuid.New(),
		Store:                      f.db,
		Pubsub:                     f.pubsub,
		Logger:                     testutil.Logger(t),
		TaskStarter:                starter,
		AcquisitionInterval:        time.Hour,
		AcquisitionBatchSize:       10,
		RunnerSyncInterval:         time.Hour,
		HeartbeatInterval:          time.Hour,
		HeartbeatCleanupInterval:   time.Hour,
		HeartbeatStaleSeconds:      30,
		StateChannelSize:           16,
		RunnerManagerChannelSize:   16,
		AcquisitionWakeChannelSize: 1,
	}
}

// newUnstartedServer builds a real Server backed by the given pubsub and
// store. The server is never started; it only provides the dependencies
// that workers and task starters dereference.
func newUnstartedServer(t *testing.T, ps dbpubsub.Pubsub, db database.Store, opts ...internalTestServerOpt) *Server {
	t.Helper()
	var cfg internalTestServerConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	server, err := New(ps, Config{
		Logger:    testutil.Logger(t),
		Database:  db,
		ReplicaID: uuid.New(),
		Clock:     cfg.clock,
		Limits:    cfg.limits,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	return server
}

func startWorker(t *testing.T, opts chatWorkerOptions) *chatWorker {
	t.Helper()
	ps, ok := opts.Pubsub.(dbpubsub.Pubsub)
	require.True(t, ok, "worker pubsub must implement the full pubsub interface")
	worker, err := newChatWorker(newUnstartedServer(t, ps, opts.Store), opts)
	require.NoError(t, err)
	require.NoError(t, worker.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, worker.Close()) })
	return worker
}

type taskCall struct {
	kind  taskKind
	input chatWorkerTaskStartInput
	ctx   context.Context
}

type releaseGate struct {
	once sync.Once
	ch   chan struct{}
}

type recordingTaskStarter struct {
	mu           sync.Mutex
	calls        []taskCall
	callCh       chan taskCall
	releases     []*releaseGate
	block        bool
	ignoreCancel bool
}

func newRecordingTaskStarter() *recordingTaskStarter {
	return &recordingTaskStarter{callCh: make(chan taskCall, 128)}
}

func newBlockingTaskStarter(ignoreCancel bool) *recordingTaskStarter {
	return &recordingTaskStarter{
		callCh:       make(chan taskCall, 128),
		block:        true,
		ignoreCancel: ignoreCancel,
	}
}

func (s *recordingTaskStarter) StartGeneration(ctx context.Context, input chatWorkerTaskStartInput) error {
	return s.start(ctx, taskKindGeneration, input)
}

func (s *recordingTaskStarter) StartInterrupt(ctx context.Context, input chatWorkerTaskStartInput) error {
	return s.start(ctx, taskKindInterrupt, input)
}

func (s *recordingTaskStarter) StartRequiresActionTimeout(ctx context.Context, input chatWorkerTaskStartInput) error {
	return s.start(ctx, taskKindRequiresActionTimeout, input)
}

func (s *recordingTaskStarter) StartAbandon(ctx context.Context, input chatWorkerTaskStartInput) error {
	return s.start(ctx, taskKindAbandon, input)
}

func (s *recordingTaskStarter) start(ctx context.Context, kind taskKind, input chatWorkerTaskStartInput) error {
	call := taskCall{kind: kind, input: input, ctx: ctx}
	var gate *releaseGate
	s.mu.Lock()
	if s.block {
		gate = &releaseGate{ch: make(chan struct{})}
		s.releases = append(s.releases, gate)
	}
	s.calls = append(s.calls, call)
	s.mu.Unlock()
	s.callCh <- call
	if gate == nil {
		return nil
	}
	if s.ignoreCancel {
		<-gate.ch
		return nil
	}
	select {
	case <-gate.ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *recordingTaskStarter) waitCall(t *testing.T, kind taskKind, chatID uuid.UUID) taskCall {
	t.Helper()
	deadline := time.After(testutil.WaitLong)
	for {
		select {
		case call := <-s.callCh:
			if (kind == "" || call.kind == kind) && (chatID == uuid.Nil || call.input.ChatID == chatID) {
				return call
			}
		case <-deadline:
			t.Fatalf("timed out waiting for task call kind=%q chat_id=%s", kind, chatID)
			return taskCall{}
		}
	}
}

func (s *recordingTaskStarter) assertNoCall(t *testing.T) {
	t.Helper()
	select {
	case call := <-s.callCh:
		t.Fatalf("unexpected task call: %s for chat %s", call.kind, call.input.ChatID)
	case <-time.After(100 * time.Millisecond):
	}
}

func (s *recordingTaskStarter) release(t *testing.T, index int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Less(t, index, len(s.releases))
	s.releases[index].once.Do(func() { close(s.releases[index].ch) })
}

func (s *recordingTaskStarter) releaseAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, gate := range s.releases {
		gate.once.Do(func() { close(gate.ch) })
	}
}

func finishTurn(t *testing.T, f *workerTestFixture, chatID uuid.UUID) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	machine := chatstate.NewChatMachine(f.db, f.pubsub, chatID)
	_, err := machine.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	require.NoError(t, err)
	chat, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	return chat
}

func commitAssistantStep(t *testing.T, f *workerTestFixture, chatID uuid.UUID, text string) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	machine := chatstate.NewChatMachine(f.db, f.pubsub, chatID)
	_, err := machine.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.CommitStep(chatstate.CommitStepInput{
			Messages: []chatstate.Message{assistantTextMessage(t, text, f.model.ID)},
		})
		return err
	})
	require.NoError(t, err)
	chat, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	return chat
}

func interruptChat(t *testing.T, f *workerTestFixture, chatID uuid.UUID) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	f.pubsub.clear()
	machine := chatstate.NewChatMachine(f.db, f.pubsub, chatID)
	_, err := machine.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.Interrupt(chatstate.InterruptInput{}); err != nil {
			return err
		}
		_, err := tx.SendMessage(chatstate.SendMessageInput{
			Message:      userTextMessage(t, "interrupt", f.user.ID, f.model.ID),
			BusyBehavior: chatstate.BusyBehaviorSteer,
			MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
		})
		return err
	})
	require.NoError(t, err)
	chat, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	return chat
}

func acquireChat(t *testing.T, f *workerTestFixture, chatID uuid.UUID, workerID uuid.UUID, runnerID uuid.UUID) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	machine := chatstate.NewChatMachine(f.db, f.pubsub, chatID)
	_, err := machine.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: workerID, RunnerID: runnerID})
		return err
	})
	require.NoError(t, err)
	chat, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	f.pubsub.clear()
	return chat
}

func forceExecutionState(
	t *testing.T,
	f *workerTestFixture,
	chatID uuid.UUID,
	status database.ChatStatus,
	archived bool,
) database.Chat {
	t.Helper()
	return forceExecutionStateWithDeadline(t, f, chatID, status, archived, nil)
}

// forceExecutionStateWithDeadline keeps the chat's requires-action deadline
// when deadline is nil.
func forceExecutionStateWithDeadline(
	t *testing.T,
	f *workerTestFixture,
	chatID uuid.UUID,
	status database.ChatStatus,
	archived bool,
	deadline *sql.NullTime,
) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	var updated database.Chat
	require.NoError(t, f.db.InTx(func(store database.Store) error {
		if _, err := store.LockChatAndBumpSnapshotVersion(ctx, chatID); err != nil {
			return err
		}
		chat, err := store.GetChatByID(ctx, chatID)
		if err != nil {
			return err
		}
		requiresActionDeadlineAt := chat.RequiresActionDeadlineAt
		if deadline != nil {
			requiresActionDeadlineAt = *deadline
		}
		updated, err = store.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{
			ID:                       chat.ID,
			Status:                   status,
			Archived:                 archived,
			WorkerID:                 chat.WorkerID,
			RunnerID:                 chat.RunnerID,
			LastError:                chat.LastError,
			RequiresActionDeadlineAt: requiresActionDeadlineAt,
		})
		return err
	}, nil))
	f.pubsub.clear()
	return updated
}

func forceExecutionStateAndPublish(
	t *testing.T,
	f *workerTestFixture,
	chatID uuid.UUID,
	status database.ChatStatus,
	archived bool,
) database.Chat {
	t.Helper()
	updated := forceExecutionState(t, f, chatID, status, archived)
	publishChatUpdate(t, f, updated)
	return updated
}

func publishChatUpdate(t *testing.T, f *workerTestFixture, chat database.Chat) {
	t.Helper()
	msg := coderdpubsub.ChatStateUpdateMessage{
		SnapshotVersion:   chat.SnapshotVersion,
		HistoryVersion:    chat.HistoryVersion,
		QueueVersion:      chat.QueueVersion,
		RetryStateVersion: chat.RetryStateVersion,
		GenerationAttempt: chat.GenerationAttempt,
		Status:            string(chat.Status),
		Archived:          chat.Archived,
	}
	if chat.WorkerID.Valid {
		id := chat.WorkerID.UUID
		msg.WorkerID = &id
	}
	if chat.RunnerID.Valid {
		id := chat.RunnerID.UUID
		msg.RunnerID = &id
	}
	payload, err := json.Marshal(msg)
	require.NoError(t, err)
	require.NoError(t, f.pubsub.Publish(coderdpubsub.ChatStateUpdateChannel(chat.ID), payload))
}

func makeHeartbeatStale(t *testing.T, f *workerTestFixture, chatID uuid.UUID, runnerID uuid.UUID) time.Time {
	t.Helper()
	_, err := f.sqlDB.ExecContext(
		testutil.Context(t, testutil.WaitShort),
		`UPDATE chat_heartbeats SET heartbeat_at = NOW() - INTERVAL '1 hour' WHERE chat_id = $1 AND runner_id = $2`,
		chatID,
		runnerID,
	)
	require.NoError(t, err)
	heartbeat, err := f.db.GetChatHeartbeat(testutil.Context(t, testutil.WaitShort), database.GetChatHeartbeatParams{
		ChatID:   chatID,
		RunnerID: runnerID,
	})
	require.NoError(t, err)
	return heartbeat.HeartbeatAt
}
