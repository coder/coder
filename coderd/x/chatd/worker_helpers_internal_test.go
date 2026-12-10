package chatd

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
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type workerTestFixture struct {
	db     database.Store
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
	p.events = append(p.events, publishedEvent{channel: channel, payload: append([]byte(nil), payload...)})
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
	var out []coderdpubsub.ChatStateOwnershipMessage
	for _, ev := range p.events {
		if ev.channel != coderdpubsub.ChatStateOwnershipChannel {
			continue
		}
		var msg coderdpubsub.ChatStateOwnershipMessage
		require.NoError(t, json.Unmarshal(ev.payload, &msg))
		out = append(out, msg)
	}
	return out
}

func (p *recordingPubsub) watchEvents(t *testing.T) []codersdk.ChatWatchEvent {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []codersdk.ChatWatchEvent
	for _, ev := range p.events {
		var msg codersdk.ChatWatchEvent
		if json.Unmarshal(ev.payload, &msg) == nil && ev.channel == coderdpubsub.ChatWatchEventChannel(msg.Chat.OwnerID) {
			out = append(out, msg)
		}
	}
	return out
}

func (p *recordingPubsub) stateUpdateMessages(t *testing.T, chatID uuid.UUID) []coderdpubsub.ChatStateUpdateMessage {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []coderdpubsub.ChatStateUpdateMessage
	for _, ev := range p.events {
		if ev.channel != coderdpubsub.ChatStateUpdateChannel(chatID) {
			continue
		}
		var msg coderdpubsub.ChatStateUpdateMessage
		require.NoError(t, json.Unmarshal(ev.payload, &msg))
		out = append(out, msg)
	}
	return out
}

func newWorkerTestFixture(t *testing.T) *workerTestFixture {
	t.Helper()
	db, ps, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "openai", BaseUrl: "http://example.invalid"})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{IsDefault: true, OrganizationID: org.ID})
	return &workerTestFixture{db: db, pubsub: newRecordingPubsub(ps), sqlDB: sqlDB, user: user, org: org, model: model}
}

func (f *workerTestFixture) createRunningChat(t *testing.T) database.Chat {
	t.Helper()
	res, err := chatstate.CreateChat(testutil.Context(t, testutil.WaitShort), f.db, f.pubsub, chatstate.CreateChatInput{
		OrganizationID: f.org.ID, OwnerID: f.user.ID, LastModelConfigID: f.model.ID, Title: "test",
		ClientType: database.ChatClientTypeApi, InitialStatus: database.ChatStatusRunning,
		InitialMessages: []chatstate.Message{userTextMessage(t, "hello", f.user.ID, f.model.ID)},
	})
	require.NoError(t, err)
	f.pubsub.clear()
	return res.Chat
}

func (f *workerTestFixture) createRunningSubagentChat(t *testing.T, parentID uuid.UUID) database.Chat {
	t.Helper()
	res, err := chatstate.CreateChat(testutil.Context(t, testutil.WaitShort), f.db, f.pubsub, chatstate.CreateChatInput{
		OrganizationID: f.org.ID, OwnerID: f.user.ID, LastModelConfigID: f.model.ID, Title: "subagent",
		ClientType: database.ChatClientTypeApi, ParentChatID: uuid.NullUUID{UUID: parentID, Valid: true}, RootChatID: uuid.NullUUID{UUID: parentID, Valid: true},
		InitialMessages: []chatstate.Message{userTextMessage(t, "hello", f.user.ID, f.model.ID)},
	})
	require.NoError(t, err)
	return res.Chat
}

func (f *workerTestFixture) createRequiresActionChat(t *testing.T) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	toolName := "dynamic_" + uuid.NewString()
	dyn, err := json.Marshal([]codersdk.DynamicTool{{Name: toolName, Description: "test tool", InputSchema: json.RawMessage(`{"type":"object"}`)}})
	require.NoError(t, err)
	res, err := chatstate.CreateChat(ctx, f.db, f.pubsub, chatstate.CreateChatInput{
		OrganizationID: f.org.ID, OwnerID: f.user.ID, LastModelConfigID: f.model.ID, Title: "test",
		ClientType: database.ChatClientTypeApi, DynamicTools: pqtype.NullRawMessage{RawMessage: dyn, Valid: true},
		InitialStatus: database.ChatStatusRunning, InitialMessages: []chatstate.Message{userTextMessage(t, "hello", f.user.ID, f.model.ID)},
	})
	require.NoError(t, err)
	m := chatstate.NewChatMachine(f.db, f.pubsub, res.Chat.ID)
	_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{assistantToolCallMessage(t, f.model.ID, toolName)}})
		return err
	})
	require.NoError(t, err)
	_, err = m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.EnterRequiresAction(chatstate.EnterRequiresActionInput{})
		return err
	})
	require.NoError(t, err)
	chat, err := f.db.GetChatByID(ctx, res.Chat.ID)
	require.NoError(t, err)
	f.pubsub.clear()
	return chat
}

func userTextMessage(t *testing.T, text string, createdBy, modelConfigID uuid.UUID) chatstate.Message {
	t.Helper()
	raw, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	return chatstate.Message{
		Role: database.ChatMessageRoleUser, Content: raw, Visibility: database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion, CreatedBy: uuid.NullUUID{UUID: createdBy, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: modelConfigID, Valid: true},
	}
}

func assistantTextMessage(t *testing.T, text string, modelConfigID uuid.UUID) chatstate.Message {
	t.Helper()
	raw, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	return chatstate.Message{
		Role: database.ChatMessageRoleAssistant, Content: raw, Visibility: database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion, ModelConfigID: uuid.NullUUID{UUID: modelConfigID, Valid: true},
	}
}

func assistantToolCallMessage(t *testing.T, modelConfigID uuid.UUID, toolName string) chatstate.Message {
	t.Helper()
	raw, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "call_" + uuid.NewString(), ToolName: toolName, Args: json.RawMessage(`{}`)}})
	require.NoError(t, err)
	return chatstate.Message{
		Role: database.ChatMessageRoleAssistant, Content: raw, Visibility: database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion, ModelConfigID: uuid.NullUUID{UUID: modelConfigID, Valid: true},
	}
}

func testOptions(t *testing.T, f *workerTestFixture, starter chatWorkerTaskStarter) chatWorkerOptions {
	t.Helper()
	if starter == nil {
		starter = newRecordingTaskStarter()
	}
	return chatWorkerOptions{
		WorkerID: uuid.New(), Store: f.db, Pubsub: f.pubsub, Logger: testutil.Logger(t), TaskStarter: starter,
		AcquisitionInterval: time.Hour, AcquisitionBatchSize: 10, RunnerSyncInterval: time.Hour,
		HeartbeatInterval: time.Hour, HeartbeatCleanupInterval: time.Hour, HeartbeatStaleSeconds: 30,
		StateChannelSize: 16, RunnerManagerChannelSize: 16, AcquisitionWakeChannelSize: 1,
	}
}

func newUnstartedServer(t *testing.T, ps dbpubsub.Pubsub, db database.Store, opts ...internalTestServerOpt) *Server {
	t.Helper()
	var cfg internalTestServerConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	server, err := New(ps, Config{Logger: testutil.Logger(t), Database: db, ReplicaID: uuid.New(), Clock: cfg.clock, Limits: cfg.limits})
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	return server
}

func startWorker(t *testing.T, opts chatWorkerOptions) *chatWorker {
	t.Helper()
	ps, ok := opts.Pubsub.(dbpubsub.Pubsub)
	require.True(t, ok)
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
	return &recordingTaskStarter{callCh: make(chan taskCall, 128), block: true, ignoreCancel: ignoreCancel}
}

func (s *recordingTaskStarter) StartGeneration(ctx context.Context, in chatWorkerTaskStartInput) error {
	return s.start(ctx, taskKindGeneration, in)
}
func (s *recordingTaskStarter) StartInterrupt(ctx context.Context, in chatWorkerTaskStartInput) error {
	return s.start(ctx, taskKindInterrupt, in)
}
func (s *recordingTaskStarter) StartRequiresActionTimeout(ctx context.Context, in chatWorkerTaskStartInput) error {
	return s.start(ctx, taskKindRequiresActionTimeout, in)
}
func (s *recordingTaskStarter) StartAbandon(ctx context.Context, in chatWorkerTaskStartInput) error {
	return s.start(ctx, taskKindAbandon, in)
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
	for _, g := range s.releases {
		g.once.Do(func() { close(g.ch) })
	}
}

func finishTurn(t *testing.T, f *workerTestFixture, chatID uuid.UUID) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	_, err := chatstate.NewChatMachine(f.db, f.pubsub, chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	require.NoError(t, err)
	c, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	return c
}

func commitAssistantStep(t *testing.T, f *workerTestFixture, chatID uuid.UUID, text string) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	_, err := chatstate.NewChatMachine(f.db, f.pubsub, chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{assistantTextMessage(t, text, f.model.ID)}})
		return err
	})
	require.NoError(t, err)
	c, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	return c
}

func interruptChat(t *testing.T, f *workerTestFixture, chatID uuid.UUID) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	f.pubsub.clear()
	_, err := chatstate.NewChatMachine(f.db, f.pubsub, chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.Interrupt(chatstate.InterruptInput{}); err != nil {
			return err
		}
		_, err := tx.SendMessage(chatstate.SendMessageInput{
			Message: userTextMessage(t, "interrupt", f.user.ID, f.model.ID), BusyBehavior: chatstate.BusyBehaviorSteer,
			MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
		})
		return err
	})
	require.NoError(t, err)
	c, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	return c
}

func acquireChat(t *testing.T, f *workerTestFixture, chatID, workerID, runnerID uuid.UUID) database.Chat {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	_, err := chatstate.NewChatMachine(f.db, f.pubsub, chatID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: workerID, RunnerID: runnerID})
		return err
	})
	require.NoError(t, err)
	c, err := f.db.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	f.pubsub.clear()
	return c
}

func forceExecutionState(t *testing.T, f *workerTestFixture, chatID uuid.UUID, status database.ChatStatus, archived bool) database.Chat {
	t.Helper()
	return forceExecutionStateWithDeadline(t, f, chatID, status, archived, nil)
}

func forceExecutionStateWithDeadline(t *testing.T, f *workerTestFixture, chatID uuid.UUID, status database.ChatStatus, archived bool, deadline *sql.NullTime) database.Chat {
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
		dl := chat.RequiresActionDeadlineAt
		if deadline != nil {
			dl = *deadline
		}
		updated, err = store.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{
			ID: chat.ID, Status: status, Archived: archived, WorkerID: chat.WorkerID, RunnerID: chat.RunnerID,
			LastError: chat.LastError, RequiresActionDeadlineAt: dl,
		})
		return err
	}, nil))
	f.pubsub.clear()
	return updated
}

func forceExecutionStateAndPublish(t *testing.T, f *workerTestFixture, chatID uuid.UUID, status database.ChatStatus, archived bool) database.Chat {
	t.Helper()
	u := forceExecutionState(t, f, chatID, status, archived)
	publishChatUpdate(t, f, u)
	return u
}

func publishChatUpdate(t *testing.T, f *workerTestFixture, chat database.Chat) {
	t.Helper()
	msg := coderdpubsub.ChatStateUpdateMessage{
		SnapshotVersion: chat.SnapshotVersion, HistoryVersion: chat.HistoryVersion, QueueVersion: chat.QueueVersion,
		RetryStateVersion: chat.RetryStateVersion, GenerationAttempt: chat.GenerationAttempt, Status: string(chat.Status), Archived: chat.Archived,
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

func makeHeartbeatStale(t *testing.T, f *workerTestFixture, chatID, runnerID uuid.UUID) time.Time {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	_, err := f.sqlDB.ExecContext(ctx, `UPDATE chat_heartbeats SET heartbeat_at = NOW() - INTERVAL '1 hour' WHERE chat_id = $1 AND runner_id = $2`, chatID, runnerID)
	require.NoError(t, err)
	hb, err := f.db.GetChatHeartbeat(ctx, database.GetChatHeartbeatParams{ChatID: chatID, RunnerID: runnerID})
	require.NoError(t, err)
	return hb.HeartbeatAt
}
